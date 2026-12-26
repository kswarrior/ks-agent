package android

import (
	"context"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	"ks-agent/internal/media"
)

var (
	wmSizePattern    = regexp.MustCompile(`(?i)(?:physical|override)\s+size:\s*(\d+)\s*x\s*(\d+)`)
	wmDensityPattern = regexp.MustCompile(`(?i)(?:physical|override)\s+density:\s*(\d+)`)
	rotationFieldRe  = regexp.MustCompile(`(?i)(?:mCurrentRotation|mRotation|rotation)\s*[=:]\s*(?:ROTATION_)?(-?\d+)`)
)

// parseWMSize parses `wm size` output. An override size wins over the
// physical size, matching Android's effective display dimensions.
func parseWMSize(out string) (int, int, bool) {
	var width, height int
	found := false
	for _, match := range wmSizePattern.FindAllStringSubmatch(out, -1) {
		w, errW := strconv.Atoi(match[1])
		h, errH := strconv.Atoi(match[2])
		if errW != nil || errH != nil || w <= 0 || h <= 0 || w > 16384 || h > 16384 {
			continue
		}
		if strings.Contains(strings.ToLower(match[0]), "override") || !found {
			width, height, found = w, h, true
		}
	}
	return width, height, found
}

func parseWMDensity(out string) (int, bool) {
	value := 0
	found := false
	for _, match := range wmDensityPattern.FindAllStringSubmatch(out, -1) {
		density, err := strconv.Atoi(match[1])
		if err != nil || density <= 0 {
			continue
		}
		if strings.Contains(strings.ToLower(match[0]), "override") || !found {
			value, found = density, true
		}
	}
	return value, found
}

// parseForegroundActivity extracts the resumed/foreground package and
// activity from `dumpsys activity activities` or `dumpsys window windows`.
func parseForegroundActivity(out string) (string, string, string, bool) {
	for _, raw := range strings.Split(out, "\n") {
		line := strings.TrimSpace(raw)
		lower := strings.ToLower(line)
		if !strings.Contains(lower, "resumedactivity") &&
			!strings.Contains(lower, "currentfocus") &&
			!strings.Contains(lower, "focusedapp") &&
			!strings.Contains(lower, "mresumedactivity") {
			continue
		}
		fields := strings.Fields(line)
		for _, field := range fields {
			token := strings.Trim(field, "{}[](),;\"'")
			if !strings.Contains(token, "/") {
				continue
			}
			parts := strings.SplitN(token, "/", 2)
			pkg := parts[0]
			if !validPackageName(pkg) {
				continue
			}
			activity := parts[1]
			if idx := strings.IndexAny(activity, "} ,\t"); idx >= 0 {
				activity = activity[:idx]
			}
			normalized := ""
			if act, ok := normalizeActivityName(activity); ok {
				normalized = act
			} else {
				normalized = activity
			}
			component := pkg + "/" + normalized
			return pkg, normalized, component, true
		}
	}
	return "", "", "", false
}

func parseRotation(out string) (int, bool) {
	match := rotationFieldRe.FindStringSubmatch(out)
	if match == nil {
		// Some builds print ROTATION_90 / ROTATION_180 / ROTATION_270.
		rot := regexp.MustCompile(`ROTATION_(0|90|180|270)`).FindStringSubmatch(out)
		if rot == nil {
			return 0, false
		}
		deg, _ := strconv.Atoi(rot[1])
		return deg / 90, true
	}
	value, err := strconv.Atoi(match[1])
	if err != nil || value < 0 || value > 3 {
		// A degree rotation such as 90/180/270.
		if value == 90 || value == 180 || value == 270 {
			return value / 90, true
		}
		return 0, false
	}
	return value, true
}

func (m *Manager) runDeviceOptional(ctx context.Context, info sdkInfo, serial string, args ...string) string {
	out, err := m.runDeviceADB(ctx, 15*time.Second, info, serial, args...)
	if err != nil {
		return ""
	}
	return strings.TrimSpace(out)
}

func (m *Manager) toolScreen(ctx context.Context, opts ToolOptions) ToolOutcome {
	action := strings.ToLower(strings.TrimSpace(toolStrAny(opts.Args, "action", "command")))
	if action == "" {
		action = "screenshot"
	}
	switch action {
	case "screenshot", "capture":
		return m.screenScreenshot(ctx, opts, toolBool(opts.Args, "analyze", false))
	case "analyze":
		return m.screenScreenshot(ctx, opts, true)
	case "state", "info", "status":
		return m.screenState(ctx, opts)
	case "rotate":
		return m.rotateScreen(ctx, opts)
	default:
		return failOut("Unknown android_screen action %q. Use screenshot, analyze, state or rotate.", action)
	}
}

func (m *Manager) screenScreenshot(ctx context.Context, opts ToolOptions, analyze bool) ToolOutcome {
	prompt := toolStrAny(opts.Args, "prompt", "question")
	if analyze {
		// Fail fast without booting or consuming the emulator when the current
		// model cannot see images; never guess visual content.
		if err := opts.Vision.RequireVision(); err != nil {
			return failOut("%v", err)
		}
	}
	var data []byte
	var width, height int
	err := m.withToolDevice(opts.ProjectID, opts.ProjectPath, opts.RunID, func(callCtx context.Context, s *session, info sdkInfo, serial string) error {
		var capErr error
		data, width, height, capErr = m.captureToolFrame(callCtx, s, info, serial)
		return capErr
	})
	if err != nil {
		return failOut("Android screenshot failed: %v", err)
	}
	dir := toolStr(opts.Args, "output_dir")
	if dir == "" {
		dir = ".ks-agent/media/android"
	}
	rel, err := m.saveProjectMedia(opts.ProjectPath, dir, "android-screen", ".jpg", data)
	if err != nil {
		return failOut("Cannot save Android screenshot: %v", err)
	}
	lines := []string{fmt.Sprintf("Android screenshot saved: %s (%dx%d, %d bytes)", rel, width, height, len(data))}
	markers := []media.Marker{screenshotMarker(rel, "Android screenshot", "")}
	if analyze {
		analysis, analyzeErr := analyzeScreenshot(ctx, opts.Vision, data, prompt)
		if analyzeErr != nil {
			output := media.WithMarkers(strings.Join(append(lines, "Vision analysis failed: "+analyzeErr.Error()), "\n"), markers...)
			return ToolOutcome{OK: false, Output: output}
		}
		lines = append(lines, "Vision analysis:\n"+analysis)
	}
	return okOut(media.WithMarkers(strings.Join(lines, "\n"), markers...))
}

func (m *Manager) screenState(ctx context.Context, opts ToolOptions) ToolOutcome {
	var lines []string
	err := m.withToolDevice(opts.ProjectID, opts.ProjectPath, opts.RunID, func(callCtx context.Context, s *session, info sdkInfo, serial string) error {
		sizeOut := m.runDeviceOptional(callCtx, info, serial, "shell", "wm", "size")
		w, h, sizeOK := parseWMSize(sizeOut)
		if sizeOK {
			s.mu.Lock()
			s.width, s.height = w, h
			s.lastActive = time.Now()
			s.mu.Unlock()
		}
		densityOut := m.runDeviceOptional(callCtx, info, serial, "shell", "wm", "density")
		density, _ := parseWMDensity(densityOut)
		windowOut := m.runDeviceOptional(callCtx, info, serial, "shell", "dumpsys", "window", "displays")
		activityOut := m.runDeviceOptional(callCtx, info, serial, "shell", "dumpsys", "activity", "activities")
		release := m.runDeviceOptional(callCtx, info, serial, "shell", "getprop", "ro.build.version.release")
		sdk := m.runDeviceOptional(callCtx, info, serial, "shell", "getprop", "ro.build.version.sdk")
		model := m.runDeviceOptional(callCtx, info, serial, "shell", "getprop", "ro.product.model")

		s.mu.Lock()
		rotation := s.rotation
		sw, sh := s.bounds()
		avd := s.avd
		status, stage := s.status, s.stage
		s.mu.Unlock()
		if parsedRotation, ok := parseRotation(windowOut); ok {
			rotation = parsedRotation
			s.mu.Lock()
			s.rotation = parsedRotation
			s.mu.Unlock()
		}
		pkg, activity, component, hasForeground := parseForegroundActivity(activityOut)
		if !hasForeground {
			pkg, activity, component, hasForeground = parseForegroundActivity(windowOut)
		}
		lines = append(lines, fmt.Sprintf("Emulator: %s (AVD %s, %dx%d, rotation %d)", serial, avd, sw, sh, rotation))
		if release != "" || sdk != "" {
			lines = append(lines, fmt.Sprintf("Android: %s (API %s)", b2s(release), b2s(sdk)))
		}
		if model != "" {
			lines = append(lines, "Device: "+model)
		}
		if density > 0 {
			lines = append(lines, fmt.Sprintf("Density: %d dpi", density))
		}
		if hasForeground {
			lines = append(lines, fmt.Sprintf("Foreground: %s (%s)", component, pkg))
			if activity != "" {
				lines = append(lines, "Activity: "+activity)
			}
		} else {
			lines = append(lines, "Foreground: unknown (home screen or no resumed activity)")
		}
		lines = append(lines, fmt.Sprintf("Session: %s (%s)", status, stage))
		return nil
	})
	if err != nil {
		return failOut("Cannot read Android screen state: %v", err)
	}
	return okOut(strings.Join(lines, "\n"))
}

func b2s(value string) string {
	if strings.TrimSpace(value) == "" {
		return "?"
	}
	return strings.TrimSpace(value)
}

func (m *Manager) rotateScreen(ctx context.Context, opts ToolOptions) ToolOutcome {
	var next int
	hasNext := false
	if _, ok := opts.Args["rotation"]; ok {
		next = toolInt(opts.Args, "rotation", 0)
		hasNext = true
	}
	var lines string
	err := m.withToolDevice(opts.ProjectID, opts.ProjectPath, opts.RunID, func(callCtx context.Context, s *session, info sdkInfo, serial string) error {
		if !hasNext {
			s.mu.Lock()
			next = (s.rotation + 1) % 4
			s.mu.Unlock()
		}
		if next < 0 || next > 3 {
			return fmt.Errorf("rotation must be between 0 and 3")
		}
		cmd := fmt.Sprintf("settings put system accelerometer_rotation 0; settings put system user_rotation %d; wm user-rotation lock %d >/dev/null 2>&1 || true", next, next)
		out, err := m.runDeviceADB(callCtx, 20*time.Second, info, serial, "shell", cmd)
		if err != nil {
			return fmt.Errorf("%v%s", err, formatTail(out, 400))
		}
		s.mu.Lock()
		if (s.rotation % 2) != (next % 2) {
			s.width, s.height = s.height, s.width
		}
		s.rotation = next
		s.lastActive = time.Now()
		w, h := s.bounds()
		s.mu.Unlock()
		lines = fmt.Sprintf("Android display rotated to rotation %d (%dx%d).", next, w, h)
		return nil
	})
	if err != nil {
		return failOut("Android rotate failed: %v", err)
	}
	return okOut(lines)
}
