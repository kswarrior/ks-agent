package android

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"ks-agent/internal/apperr"
	"ks-agent/internal/fsx"
	"ks-agent/internal/media"
)

// ConfirmPrompt describes a confirmation card shown before a consequential
// Android action such as uninstalling an app or clearing app data.
type ConfirmPrompt struct {
	Header            string
	Question          string
	Options           []string
	CustomPlaceholder string
}

// ToolOptions carries per-call context into the Android toolkit.
type ToolOptions struct {
	ProjectID   string
	ProjectPath string
	RunID       string
	Args        map[string]any
	Confirm     func(ctx context.Context, prompt ConfirmPrompt) (bool, error)
	Vision      media.VisionModel
}

// ToolOutcome is the result of an Android toolkit tool call. Tool-level
// failures (missing UI nodes, failed assertions, denied confirmations) are
// reported with OK=false so they do not mark the live emulator session as
// crashed.
type ToolOutcome struct {
	OK     bool
	Output string
}

func okOut(output string) ToolOutcome { return ToolOutcome{OK: true, Output: output} }
func failOut(format string, a ...any) ToolOutcome {
	return ToolOutcome{OK: false, Output: fmt.Sprintf(format, a...)}
}

// ToolkitToolNames returns the Android toolkit tool names in definition order.
func ToolkitToolNames() []string {
	return []string{
		"android_preview",
		"android_apps",
		"android_screen",
		"android_input",
		"android_ui",
		"android_logs",
		"android_device",
		"android_test",
	}
}

// IsToolkitTool reports whether name is handled by the Android toolkit.
func IsToolkitTool(name string) bool {
	switch name {
	case "android_apps", "android_screen", "android_input", "android_ui", "android_logs", "android_device", "android_test":
		return true
	default:
		return false
	}
}

// ExecuteTool dispatches one Android toolkit tool action. The emulator is
// started lazily on the first action that needs a device and remains subject
// to the Manager's idle reaper.
func (m *Manager) ExecuteTool(ctx context.Context, name string, opts ToolOptions) ToolOutcome {
	if opts.Args == nil {
		opts.Args = map[string]any{}
	}
	switch name {
	case "android_apps":
		return m.toolApps(ctx, opts)
	case "android_screen":
		return m.toolScreen(ctx, opts)
	case "android_input":
		return m.toolInput(ctx, opts)
	case "android_ui":
		return m.toolUI(ctx, opts)
	case "android_logs":
		return m.toolLogs(ctx, opts)
	case "android_device":
		return m.toolDevice(ctx, opts)
	case "android_test":
		return m.toolTest(ctx, opts)
	default:
		return failOut("Unknown Android tool: %s", name)
	}
}

// withToolDevice runs fn with a ready emulator, lazily booting it when
// necessary. Only emulator startup errors mark the preview session as failed;
// fn's errors are tool-level results handled by the caller.
func (m *Manager) withToolDevice(projectID, projectPath, runID string, fn func(ctx context.Context, s *session, info sdkInfo, serial string) error) error {
	for attempt := 0; attempt < 4; attempt++ {
		s, err := m.sessionFor(projectID, projectPath, runID)
		if err != nil {
			return err
		}
		s.opMu.Lock()
		m.mu.Lock()
		current := m.sessions[projectID] == s && !m.closed
		m.mu.Unlock()
		if !current || s.ctx.Err() != nil {
			s.opMu.Unlock()
			continue
		}
		s.mu.Lock()
		s.busy++
		s.lastActive = time.Now()
		s.mu.Unlock()

		startErr := m.ensureToolEmulator(s)
		var runErr error
		if startErr == nil {
			info, serial, ready := m.readyEmulator()
			if !ready {
				startErr = apperr.Conflict("Android emulator is not running. Start Android Preview first.")
			} else {
				m.attachSessionToEmu(s, m.currentEmu())
				runErr = fn(s.ctx, s, info, serial)
			}
		}

		s.mu.Lock()
		if s.busy > 0 {
			s.busy--
		}
		s.lastActive = time.Now()
		if startErr != nil && s.ctx.Err() == nil {
			s.status = "error"
			s.stage = "error"
			s.errText = startErr.Error()
		}
		s.mu.Unlock()
		s.opMu.Unlock()
		if startErr != nil {
			return startErr
		}
		return runErr
	}
	return context.Canceled
}

func (m *Manager) currentEmu() *emulator {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.emu
}

func (m *Manager) readyEmulator() (sdkInfo, string, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	emu := m.emu
	if emu == nil || !emu.ready || strings.TrimSpace(emu.serial) == "" {
		return sdkInfo{}, "", false
	}
	return emu.info, emu.serial, true
}

func (m *Manager) ensureToolEmulator(s *session) error {
	m.mu.Lock()
	emu := m.emu
	ready := emu != nil && emu.ready && strings.TrimSpace(emu.serial) != ""
	m.mu.Unlock()
	if ready {
		m.attachSessionToEmu(s, emu)
		now := time.Now().UnixMilli()
		s.mu.Lock()
		wasReady := s.status == "running" && s.stage == "emulator ready"
		s.status = "running"
		s.stage = "emulator ready"
		s.errText = ""
		if s.readyAt == nil {
			s.readyAt = &now
		}
		s.lastActive = time.Now()
		s.mu.Unlock()
		if !wasReady {
			m.sessionLog(s, "Android emulator ready.")
		}
		return nil
	}
	logf := func(line string) { m.sessionLog(s, line) }
	if err := m.startEmulator(s, s.ctx, logf); err != nil {
		return err
	}
	return nil
}

func (m *Manager) captureToolFrame(ctx context.Context, s *session, info sdkInfo, serial string) ([]byte, int, int, error) {
	return m.captureFrame(ctx, s.ctx, info, serial)
}

// --- argument helpers -------------------------------------------------------

func toolStr(args map[string]any, key string) string {
	if args == nil {
		return ""
	}
	switch v := args[key].(type) {
	case string:
		return strings.TrimSpace(v)
	case json.Number:
		return v.String()
	case float64:
		if math.Trunc(v) == v {
			return strconv.FormatInt(int64(v), 10)
		}
		return strconv.FormatFloat(v, 'f', -1, 64)
	case int:
		return strconv.Itoa(v)
	case int64:
		return strconv.FormatInt(v, 10)
	default:
		return ""
	}
}

func toolStrAny(args map[string]any, keys ...string) string {
	for _, key := range keys {
		if v := toolStr(args, key); v != "" {
			return v
		}
	}
	return ""
}

func toolBool(args map[string]any, key string, fallback bool) bool {
	if args == nil {
		return fallback
	}
	switch v := args[key].(type) {
	case bool:
		return v
	case string:
		switch strings.ToLower(strings.TrimSpace(v)) {
		case "1", "true", "yes", "on":
			return true
		case "0", "false", "no", "off":
			return false
		}
	case float64:
		return v != 0
	case int:
		return v != 0
	}
	return fallback
}

func toolInt(args map[string]any, key string, fallback int) int {
	if args == nil {
		return fallback
	}
	raw, ok := args[key]
	if !ok || raw == nil {
		return fallback
	}
	switch v := raw.(type) {
	case float64:
		if math.IsNaN(v) || math.IsInf(v, 0) {
			return fallback
		}
		return int(v)
	case float32:
		return int(v)
	case int:
		return v
	case int64:
		return int(v)
	case json.Number:
		n, err := v.Int64()
		if err == nil {
			return int(n)
		}
	case string:
		n, err := strconv.Atoi(strings.TrimSpace(v))
		if err == nil {
			return n
		}
	}
	return fallback
}

func toolFloat(args map[string]any, key string, fallback float64) float64 {
	if args == nil {
		return fallback
	}
	switch v := args[key].(type) {
	case float64:
		return v
	case float32:
		return float64(v)
	case int:
		return float64(v)
	case int64:
		return float64(v)
	case json.Number:
		if n, err := v.Float64(); err == nil {
			return n
		}
	case string:
		if n, err := strconv.ParseFloat(strings.TrimSpace(v), 64); err == nil {
			return n
		}
	}
	return fallback
}

func toolStringList(args map[string]any, key string) []string {
	raw, ok := args[key]
	if !ok || raw == nil {
		return nil
	}
	var out []string
	switch list := raw.(type) {
	case []any:
		for _, item := range list {
			if text, ok := item.(string); ok && strings.TrimSpace(text) != "" {
				out = append(out, strings.TrimSpace(text))
			}
		}
	case []string:
		for _, item := range list {
			if strings.TrimSpace(item) != "" {
				out = append(out, strings.TrimSpace(item))
			}
		}
	case string:
		if strings.TrimSpace(list) != "" {
			out = append(out, strings.TrimSpace(list))
		}
	}
	return out
}

func toolMap(args map[string]any, key string) map[string]any {
	if args == nil {
		return nil
	}
	if nested, ok := args[key].(map[string]any); ok {
		return nested
	}
	return nil
}

func truncateOutput(text string, max int) string {
	text = strings.TrimRight(text, "\r\n")
	if max > 0 && len(text) > max {
		text = text[:max] + "\n[... output truncated]"
	}
	return text
}

// --- confirmations ----------------------------------------------------------

func toolConfirm(ctx context.Context, opts ToolOptions, header, question string, options ...string) (bool, error) {
	if opts.Confirm == nil {
		return false, errors.New("confirmation is unavailable, so the action was not performed")
	}
	if len(options) < 2 {
		options = []string{"Confirm", "Cancel"}
	}
	header = strings.TrimSpace(header)
	if header == "" {
		header = "Confirm Android action"
	}
	allowed, err := opts.Confirm(ctx, ConfirmPrompt{
		Header:   header,
		Question: question,
		Options:  options,
	})
	if err != nil {
		return false, err
	}
	if !allowed {
		return false, errors.New("the user declined the action")
	}
	return true, nil
}

// --- screenshots, inline media and vision -----------------------------------

func (m *Manager) saveProjectMedia(root, relDir, prefix, ext string, data []byte) (string, error) {
	root = strings.TrimSpace(root)
	if root == "" {
		return "", errors.New("project path is unavailable")
	}
	relDir = strings.TrimSpace(relDir)
	if relDir == "" {
		relDir = ".ks-agent/media/android"
	}
	cleanDir, err := fsx.CleanRelative(relDir)
	if err != nil || cleanDir == "" || cleanDir == "." {
		return "", errors.New("media output directory must stay inside the project")
	}
	dirFull, err := fsx.Resolve(root, cleanDir)
	if err != nil {
		return "", errors.New("media output directory must stay inside the project")
	}
	if err := os.MkdirAll(dirFull, 0o755); err != nil {
		return "", fmt.Errorf("cannot create media directory: %w", err)
	}
	slug := sanitizeSlug(prefix)
	if slug == "" {
		slug = "image"
	}
	if !strings.HasPrefix(ext, ".") {
		ext = "." + ext
	}
	name := fmt.Sprintf("%s-%d%s", slug, time.Now().UnixNano(), ext)
	full := filepath.Join(dirFull, name)
	if err := os.WriteFile(full, data, 0o644); err != nil {
		return "", fmt.Errorf("cannot save image: %w", err)
	}
	return filepath.ToSlash(filepath.Join(cleanDir, name)), nil
}

func sanitizeSlug(value string) string {
	value = strings.TrimSpace(value)
	var b strings.Builder
	lastDash := false
	for _, r := range value {
		valid := (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_'
		if valid {
			b.WriteRune(r)
			lastDash = false
		} else if !lastDash {
			b.WriteByte('-')
			lastDash = true
		}
	}
	out := strings.Trim(b.String(), "-")
	if len(out) > 48 {
		out = out[:48]
	}
	return out
}

func screenshotMarker(relPath, title, caption string) media.Marker {
	return media.Marker{Type: "image", Path: relPath, Title: title, Alt: title, Caption: caption}
}

func analyzeScreenshot(ctx context.Context, vision media.VisionModel, jpegData []byte, prompt string) (string, error) {
	if err := vision.RequireVision(); err != nil {
		return "", err
	}
	prompt = strings.TrimSpace(prompt)
	if prompt == "" {
		prompt = "Describe what is visible on this Android screen. Note the current app or screen, important UI elements, any dialogs, error messages or crashes, and anything unusual."
	}
	dataURL := "data:image/jpeg;base64," + base64.StdEncoding.EncodeToString(jpegData)
	content := []map[string]any{
		{"type": "text", "text": prompt},
		{"type": "image_url", "image_url": map[string]any{"url": dataURL}},
	}
	system := "You are analyzing a screenshot from a live Android emulator. Only report what is visibly present; do not invent details that are not shown."
	out, err := vision.Caller(ctx, system, content)
	if err != nil {
		return "", err
	}
	if strings.TrimSpace(out) == "" {
		return "", errors.New("vision model returned an empty response")
	}
	return strings.TrimSpace(out), nil
}

// --- misc shared helpers ----------------------------------------------------

func validatePackageArg(raw string) (string, error) {
	pkg := strings.TrimSpace(raw)
	if !validPackageName(pkg) {
		return "", fmt.Errorf("invalid Android package name %q", raw)
	}
	return pkg, nil
}

func shellQuoteSimple(value string) (string, error) {
	if len(value) > 4096 {
		return "", errors.New("value is too long")
	}
	for _, r := range value {
		if r < 0x20 || r == 0x7f {
			return "", errors.New("value contains control characters")
		}
	}
	return "'" + strings.ReplaceAll(value, "'", `'\''`) + "'", nil
}

func screenBounds(s *session) (int, int, int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	w, h := s.bounds()
	return w, h, s.rotation
}

func adbResultSummary(out string, err error) string {
	if err == nil {
		if strings.TrimSpace(out) == "" {
			return "ok"
		}
		return strings.TrimSpace(out)
	}
	if strings.TrimSpace(out) != "" {
		return fmt.Sprintf("%v: %s", err, strings.TrimSpace(out))
	}
	return err.Error()
}
