package extensions

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"ks-agent/internal/config"
	"ks-agent/internal/model"
)

const (
	defaultTimeoutMS = 300_000
	processTimeoutMS = 20_000
	hookTimeoutMS    = 60_000
	maxStderrLines   = 30
	stopGracePeriod  = 250 * time.Millisecond
)

var fullToolSanitizer = regexp.MustCompile(`[^a-zA-Z0-9_-]`)

type Entry struct {
	manifest *Manifest
	dir      string
	err      string
}

type Host struct {
	cfg *config.Config

	mu       sync.Mutex
	entries  map[string]*Entry
	running  map[string]*Running
	starting map[string]*startCall
	seq      atomic.Uint64
	stopping atomic.Bool
}

type startCall struct {
	done    chan struct{}
	running *Running
	err     error
}

type pendingRequest struct {
	ch    chan rpcOutcome
	timer *time.Timer
}

type rpcOutcome struct {
	result any
	err    error
}

type Running struct {
	name       string
	cmd        *exec.Cmd
	stdin      io.WriteCloser
	writeMu    sync.Mutex
	mu         sync.Mutex
	pending    map[uint64]*pendingRequest
	stderr     []string
	status     string
	err        string
	exited     bool
	stopWanted atomic.Bool
}

// New discovers extensions in cfg's extensions directory. Processes are
// spawned lazily on the first tool call or hook.
func New(cfg *config.Config) *Host {
	h := &Host{
		cfg:      cfg,
		entries:  map[string]*Entry{},
		running:  map[string]*Running{},
		starting: map[string]*startCall{},
	}
	h.Discover()
	return h
}

func (h *Host) extensionsDir() string {
	if h.cfg != nil && strings.TrimSpace(h.cfg.ExtensionsDir) != "" {
		return absPath(h.cfg.ExtensionsDir)
	}
	root := ""
	if h.cfg != nil {
		root = strings.TrimSpace(h.cfg.Root)
	}
	return absPath(filepath.Join(root, "extensions"))
}

func (h *Host) projectsDir() string {
	if h.cfg == nil {
		return ""
	}
	if strings.TrimSpace(h.cfg.Workspace) != "" {
		return absPath(h.cfg.Workspace)
	}
	return absPath(filepath.Join(h.cfg.Root, "project"))
}

func absPath(path string) string {
	if path == "" {
		return ""
	}
	if abs, err := filepath.Abs(path); err == nil {
		return abs
	}
	return path
}

func isInside(root, child string) bool {
	if strings.TrimSpace(root) == "" || strings.TrimSpace(child) == "" {
		return false
	}
	rootAbs := absPath(root)
	childAbs := absPath(child)
	rel, err := filepath.Rel(rootAbs, childAbs)
	if err != nil {
		return false
	}
	return rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)))
}

// Discover rescans the extensions directory. Invalid manifests are kept as
// error entries so the UI can report them.
func (h *Host) Discover() {
	entries := map[string]*Entry{}
	dir := h.extensionsDir()
	if dirs, err := os.ReadDir(dir); err == nil {
		for _, item := range dirs {
			if !item.IsDir() {
				continue
			}
			dirName := item.Name()
			if strings.HasPrefix(dirName, ".") || dirName == "sdk" {
				continue
			}
			extDir := filepath.Join(dir, dirName)
			manifestPath := filepath.Join(extDir, "extension.json")
			info, err := os.Stat(manifestPath)
			if err != nil || info.IsDir() {
				continue
			}
			data, err := os.ReadFile(manifestPath)
			if err != nil {
				entries[dirName] = &Entry{dir: extDir, err: err.Error()}
				continue
			}
			var raw any
			if err := json.Unmarshal(data, &raw); err != nil {
				entries[dirName] = &Entry{dir: extDir, err: err.Error()}
				continue
			}
			manifest, err := normalizeManifest(raw, dirName)
			if err != nil {
				entries[dirName] = &Entry{dir: extDir, err: err.Error()}
				continue
			}
			entries[manifest.Name] = &Entry{manifest: manifest, dir: extDir}
		}
	}
	h.mu.Lock()
	h.entries = entries
	h.mu.Unlock()
}

// List reports discovered extensions in deterministic name order.
func (h *Host) List() []model.ExtensionInfo {
	h.mu.Lock()
	defer h.mu.Unlock()
	names := make([]string, 0, len(h.entries))
	for name := range h.entries {
		names = append(names, name)
	}
	sort.Strings(names)
	out := make([]model.ExtensionInfo, 0, len(names))
	for _, name := range names {
		entry := h.entries[name]
		if entry == nil {
			continue
		}
		info := model.ExtensionInfo{
			Name: name, Version: "0.0.0", Description: "",
			Tools: []model.ExtensionTool{}, Hooks: []string{}, Status: "stopped",
		}
		if entry.manifest != nil {
			info.Version = entry.manifest.Version
			info.Description = entry.manifest.Description
			info.Tools = append(info.Tools, entry.manifest.Tools...)
			info.Hooks = append(info.Hooks, entry.manifest.Hooks...)
		}
		running := h.running[name]
		if entry.err != "" {
			info.Status = "error"
			info.Error = entry.err
		} else if running != nil {
			status, runErr := running.snapshot()
			info.Status = status
			if runErr != "" {
				info.Error = runErr
			}
		}
		out = append(out, info)
	}
	return out
}

// ToolDefs returns OpenAI-style tool definitions for all discovered extension
// tools, named ext_<extension>_<tool>.
func (h *Host) ToolDefs() []model.ToolDef {
	h.mu.Lock()
	defer h.mu.Unlock()
	names := h.sortedEntryNamesLocked()
	defs := make([]model.ToolDef, 0)
	for _, key := range names {
		entry := h.entries[key]
		if entry == nil || entry.manifest == nil {
			continue
		}
		for _, tool := range entry.manifest.Tools {
			parameters := tool.Parameters
			if parameters == nil {
				parameters = defaultParameters()
			}
			defs = append(defs, model.ToolDef{
				Type: "function",
				Function: model.ToolFunction{
					Name:        fullToolName(entry.manifest.Name, tool.Name),
					Description: fmt.Sprintf("[extension:%s] %s", entry.manifest.Name, tool.Description),
					Parameters:  parameters,
				},
			})
		}
	}
	return defs
}

func (h *Host) sortedEntryNamesLocked() []string {
	names := make([]string, 0, len(h.entries))
	for name := range h.entries {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

func fullToolName(extension, tool string) string {
	return fullToolSanitizer.ReplaceAllString("ext_"+extension+"_"+tool, "_")
}

// FindTool resolves a full ext_* name to its extension and manifest tool name.
func (h *Host) FindTool(fullName string) (extension string, tool string, ok bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, key := range h.sortedEntryNamesLocked() {
		entry := h.entries[key]
		if entry == nil || entry.manifest == nil {
			continue
		}
		for _, item := range entry.manifest.Tools {
			if fullToolName(entry.manifest.Name, item.Name) == fullName {
				return entry.manifest.Name, item.Name, true
			}
		}
	}
	return "", "", false
}

// CallTool invokes a manifest-declared extension tool for a project. The
// extension process only receives the project path, never provider secrets.
func (h *Host) CallTool(ctx context.Context, fullName string, args map[string]any, projectPath string) model.ToolResult {
	if ctx == nil {
		ctx = context.Background()
	}
	h.mu.Lock()
	var foundExt, foundTool string
	var entry *Entry
	for _, key := range h.sortedEntryNamesLocked() {
		candidate := h.entries[key]
		if candidate == nil || candidate.manifest == nil {
			continue
		}
		for _, item := range candidate.manifest.Tools {
			if fullToolName(candidate.manifest.Name, item.Name) == fullName {
				foundExt = candidate.manifest.Name
				foundTool = item.Name
				entry = candidate
				break
			}
		}
		if entry != nil {
			break
		}
	}
	h.mu.Unlock()
	if foundExt == "" || entry == nil {
		return model.ToolResult{OK: false, Output: "Unknown extension tool: " + fullName}
	}
	if entry.manifest == nil {
		return model.ToolResult{OK: false, Output: "Extension unavailable: " + foundExt}
	}
	if !isInside(h.projectsDir(), projectPath) {
		return model.ToolResult{OK: false, Output: "Project path is outside the KS Agent projects directory"}
	}
	if args == nil {
		args = map[string]any{}
	}
	running, err := h.ensureStarted(foundExt, entry)
	if err != nil {
		return model.ToolResult{OK: false, Output: fmt.Sprintf("Extension %s failed: %v", foundExt, err)}
	}
	result, err := h.request(ctx, running, "tools/call", map[string]any{
		"name":        foundTool,
		"arguments":   args,
		"projectPath": projectPath,
	}, entry.manifest.TimeoutMS)
	if err != nil {
		return model.ToolResult{OK: false, Output: fmt.Sprintf("Extension %s failed: %v", foundExt, err)}
	}
	output, isError := extractText(result)
	limit := 50_000
	if h.cfg != nil && h.cfg.ToolOutputLimit > 0 {
		limit = h.cfg.ToolOutputLimit
	}
	if len(output) > limit {
		output = output[:limit]
	}
	return model.ToolResult{OK: !isError, Output: output}
}

// RunHook invokes a lifecycle hook on every extension that declares it.
func (h *Host) RunHook(ctx context.Context, name, projectPath string, data map[string]any) {
	if ctx == nil {
		ctx = context.Background()
	}
	if data == nil {
		data = map[string]any{}
	}
	if !isInside(h.projectsDir(), projectPath) {
		return
	}
	type target struct {
		name  string
		entry *Entry
	}
	targets := make([]target, 0)
	h.mu.Lock()
	for _, key := range h.sortedEntryNamesLocked() {
		entry := h.entries[key]
		if entry == nil || entry.manifest == nil || !hasHook(entry.manifest.Hooks, name) {
			continue
		}
		targets = append(targets, target{name: key, entry: entry})
	}
	h.mu.Unlock()
	for _, item := range targets {
		running, err := h.ensureStarted(item.name, item.entry)
		if err != nil {
			log.Printf("[extension:%s] hook %s failed: %v", item.name, name, err)
			continue
		}
		if _, err := h.request(ctx, running, "hook", map[string]any{
			"name": name, "projectPath": projectPath, "data": data,
		}, hookTimeoutMS); err != nil {
			log.Printf("[extension:%s] hook %s failed: %v", item.name, name, err)
		}
	}
}

func hasHook(hooks []string, name string) bool {
	for _, hook := range hooks {
		if hook == name {
			return true
		}
	}
	return false
}

// Reload stops running extension processes, rediscovers manifests and returns
// the new status list.
func (h *Host) Reload() []model.ExtensionInfo {
	h.StopAll()
	h.Discover()
	return h.List()
}

// StopAll terminates every running extension process and rejects pending
// requests.
func (h *Host) StopAll() {
	h.stopping.Store(true)
	defer h.stopping.Store(false)

	h.mu.Lock()
	children := make([]*Running, 0, len(h.running))
	for _, running := range h.running {
		children = append(children, running)
	}
	h.running = map[string]*Running{}
	h.starting = map[string]*startCall{}
	h.mu.Unlock()

	for _, running := range children {
		running.stopWanted.Store(true)
		running.mu.Lock()
		stdin := running.stdin
		exited := running.exited
		running.mu.Unlock()
		if stdin != nil {
			_ = stdin.Close()
		}
		if !exited && running.cmd != nil && running.cmd.Process != nil {
			_ = running.cmd.Process.Signal(syscall.SIGTERM)
		}
	}
	if len(children) == 0 {
		return
	}
	time.Sleep(stopGracePeriod)
	for _, running := range children {
		running.mu.Lock()
		exited := running.exited
		running.mu.Unlock()
		if !exited && running.cmd != nil && running.cmd.Process != nil {
			_ = running.cmd.Process.Kill()
		}
		running.failPending(errors.New("Extension stopped"))
	}
}

func (h *Host) ensureStarted(name string, entry *Entry) (*Running, error) {
	h.mu.Lock()
	if existing := h.running[name]; existing != nil {
		status, _ := existing.snapshot()
		if status == "ready" {
			h.mu.Unlock()
			return existing, nil
		}
	}
	if call := h.starting[name]; call != nil {
		h.mu.Unlock()
		<-call.done
		return call.running, call.err
	}
	if entry == nil || entry.manifest == nil {
		message := "Invalid extension"
		if entry != nil && entry.err != "" {
			message = entry.err
		}
		h.mu.Unlock()
		return nil, errors.New(message)
	}
	call := &startCall{done: make(chan struct{})}
	h.starting[name] = call
	h.mu.Unlock()

	running, err := h.spawnAndInitialize(name, entry)

	h.mu.Lock()
	if h.starting[name] == call {
		delete(h.starting, name)
	}
	call.running = running
	call.err = err
	h.mu.Unlock()
	close(call.done)
	return running, err
}

func (h *Host) spawnAndInitialize(name string, entry *Entry) (*Running, error) {
	manifest := entry.manifest
	if manifest == nil || len(manifest.Command) == 0 {
		return nil, errors.New("Invalid extension")
	}
	command := manifest.Command[0]
	args := append([]string(nil), manifest.Command[1:]...)
	cmd := exec.Command(command, args...)
	cmd.Dir = entry.dir
	lang := os.Getenv("LANG")
	if lang == "" {
		lang = "C.UTF-8"
	}
	cmd.Env = []string{
		"PATH=" + os.Getenv("PATH"),
		"HOME=" + entry.dir,
		"LANG=" + lang,
		"NODE_ENV=production",
		"KS_EXTENSION=" + name,
		"KS_EXTENSION_DIR=" + entry.dir,
	}
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		_ = stdin.Close()
		return nil, err
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		_ = stdin.Close()
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	running := &Running{
		name: name, cmd: cmd, stdin: stdin,
		pending: map[uint64]*pendingRequest{},
		status:  "starting",
	}
	h.mu.Lock()
	h.running[name] = running
	h.mu.Unlock()

	go running.readStdout(h, stdout)
	go running.readStderr(stderr)
	go running.wait(h)

	if _, err := h.request(context.Background(), running, "initialize", map[string]any{
		"protocolVersion": 1, "name": name,
	}, processTimeoutMS); err != nil {
		running.markError(err)
		running.terminate()
		return nil, err
	}
	listed, listErr := h.request(context.Background(), running, "tools/list", map[string]any{}, processTimeoutMS)
	if listErr == nil {
		if dynamic := parseDynamicTools(listed); len(dynamic) > 0 {
			h.mu.Lock()
			if entry.manifest != nil {
				entry.manifest.Tools = dynamic
			}
			h.mu.Unlock()
		}
	}

	h.mu.Lock()
	running.mu.Lock()
	stillCurrent := h.running[name] == running && !running.exited
	if stillCurrent {
		running.status = "ready"
		running.err = ""
	}
	_, runErr := running.status, running.err
	running.mu.Unlock()
	h.mu.Unlock()
	if !stillCurrent {
		if runErr == "" {
			runErr = "Extension process is not running"
		}
		return nil, errors.New(runErr)
	}
	return running, nil
}

func parseDynamicTools(value any) []model.ExtensionTool {
	obj, ok := value.(map[string]any)
	if !ok || obj == nil {
		return nil
	}
	items, ok := obj["tools"].([]any)
	if !ok {
		return nil
	}
	dynamic := make([]model.ExtensionTool, 0, len(items))
	for _, item := range items {
		tool, ok := item.(map[string]any)
		if !ok || tool == nil {
			continue
		}
		toolName := asString(tool["name"], "")
		if !toolRE.MatchString(toolName) {
			continue
		}
		parameters := defaultParameters()
		if params, ok := tool["parameters"].(map[string]any); ok && params != nil {
			parameters = params
		} else if schema, ok := tool["inputSchema"].(map[string]any); ok && schema != nil {
			parameters = schema
		}
		dynamic = append(dynamic, model.ExtensionTool{
			Name: toolName, Description: asString(tool["description"], ""), Parameters: parameters,
		})
	}
	return dynamic
}

func (r *Running) snapshot() (status, errText string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	status = r.status
	if status == "" {
		status = "stopped"
	}
	return status, r.err
}

func (r *Running) markError(err error) {
	r.mu.Lock()
	r.status = "error"
	if err != nil {
		r.err = err.Error()
	}
	r.mu.Unlock()
}

func (r *Running) terminate() {
	if r.cmd != nil && r.cmd.Process != nil {
		_ = r.cmd.Process.Signal(syscall.SIGTERM)
	}
}

func (r *Running) readStdout(host *Host, stdout io.Reader) {
	scanner := bufio.NewScanner(stdout)
	scanner.Buffer(make([]byte, 0, 256*1024), 16*1024*1024)
	for scanner.Scan() {
		line := scanner.Text()
		if strings.TrimSpace(line) == "" {
			continue
		}
		var message map[string]json.RawMessage
		if err := json.Unmarshal([]byte(line), &message); err != nil {
			preview := line
			if len(preview) > 300 {
				preview = preview[:300]
			}
			log.Printf("[extension:%s] non-JSON stdout: %s", r.name, preview)
			continue
		}
		idRaw, hasID := message["id"]
		if !hasID {
			continue
		}
		id, err := strconv.ParseUint(strings.TrimSpace(string(idRaw)), 10, 64)
		if err != nil {
			continue
		}
		r.mu.Lock()
		pending := r.pending[id]
		if pending != nil {
			delete(r.pending, id)
			if pending.timer != nil {
				pending.timer.Stop()
			}
		}
		r.mu.Unlock()
		if pending == nil {
			continue
		}
		errRaw, hasErr := message["error"]
		errText := strings.TrimSpace(string(errRaw))
		if hasErr && errText != "" && errText != "null" && (errText[0] == '{' || errText[0] == '[') {
			text := "Extension error"
			var errObj map[string]any
			if json.Unmarshal(errRaw, &errObj) == nil && errObj != nil {
				text = asString(errObj["message"], "Extension error")
			}
			pending.ch <- rpcOutcome{err: errors.New(text)}
			continue
		}
		result, err := decodeResult(message["result"])
		if err != nil {
			pending.ch <- rpcOutcome{err: err}
			continue
		}
		pending.ch <- rpcOutcome{result: result}
	}
}

func decodeResult(raw json.RawMessage) (any, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || string(trimmed) == "null" {
		return nil, nil
	}
	dec := json.NewDecoder(bytes.NewReader(trimmed))
	dec.UseNumber()
	var out any
	if err := dec.Decode(&out); err != nil {
		return nil, err
	}
	return out, nil
}

func (r *Running) readStderr(stderr io.Reader) {
	scanner := bufio.NewScanner(stderr)
	scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		r.mu.Lock()
		if len(r.stderr) >= maxStderrLines {
			r.stderr = append(r.stderr[1:], line)
		} else {
			r.stderr = append(r.stderr, line)
		}
		r.mu.Unlock()
		log.Printf("[extension:%s] %s", r.name, line)
	}
}

func (r *Running) wait(host *Host) {
	_ = r.cmd.Wait()
	r.mu.Lock()
	r.exited = true
	r.status = "error"
	expected := r.stopWanted.Load() || host.stopping.Load()
	message := ""
	if !expected {
		code := "null"
		signal := "none"
		if state := r.cmd.ProcessState; state != nil {
			if status, ok := state.Sys().(syscall.WaitStatus); ok && status.Signaled() {
				signal = signalName(status.Signal())
			} else {
				code = strconv.Itoa(state.ExitCode())
			}
		}
		message = fmt.Sprintf("exited (code=%s, signal=%s)", code, signal)
		if len(r.stderr) > 0 {
			message += ": " + r.stderr[len(r.stderr)-1]
		}
		r.err = message
	}
	r.mu.Unlock()

	host.mu.Lock()
	if host.running[r.name] == r {
		delete(host.running, r.name)
	}
	host.mu.Unlock()
	r.failPending(fmt.Errorf("Extension %s exited", r.name))
	if !expected && message != "" {
		log.Printf("[extension:%s] %s", r.name, message)
	}
}

func signalName(sig syscall.Signal) string {
	switch sig {
	case syscall.SIGTERM:
		return "SIGTERM"
	case syscall.SIGKILL:
		return "SIGKILL"
	case syscall.SIGINT:
		return "SIGINT"
	case syscall.SIGHUP:
		return "SIGHUP"
	case syscall.SIGSEGV:
		return "SIGSEGV"
	default:
		return sig.String()
	}
}

func (r *Running) failPending(err error) {
	r.mu.Lock()
	pending := r.pending
	r.pending = map[uint64]*pendingRequest{}
	for _, item := range pending {
		if item.timer != nil {
			item.timer.Stop()
		}
	}
	r.mu.Unlock()
	for _, item := range pending {
		item.ch <- rpcOutcome{err: err}
	}
}

func (h *Host) request(ctx context.Context, running *Running, method string, params map[string]any, timeoutMS int) (any, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if timeoutMS <= 0 {
		timeoutMS = defaultTimeoutMS
	}
	running.mu.Lock()
	exited := running.exited
	running.mu.Unlock()
	if exited {
		return nil, errors.New("Extension process is not running")
	}
	id := h.seq.Add(1)
	payload, err := json.Marshal(map[string]any{
		"jsonrpc": "2.0", "id": id, "method": method, "params": params,
	})
	if err != nil {
		return nil, err
	}
	payload = append(payload, '\n')
	pending := &pendingRequest{ch: make(chan rpcOutcome, 1)}
	timeout := time.Duration(timeoutMS) * time.Millisecond
	pending.timer = time.AfterFunc(timeout, func() {
		running.mu.Lock()
		current := running.pending[id]
		if current == pending {
			delete(running.pending, id)
		}
		running.mu.Unlock()
		if current == pending {
			seconds := int(math.Round(float64(timeoutMS) / 1000))
			pending.ch <- rpcOutcome{err: fmt.Errorf("Extension request timed out after %ds (%s)", seconds, method)}
		}
	})
	running.mu.Lock()
	if running.exited {
		running.mu.Unlock()
		pending.timer.Stop()
		return nil, errors.New("Extension process is not running")
	}
	running.pending[id] = pending
	stdin := running.stdin
	running.mu.Unlock()

	running.writeMu.Lock()
	_, writeErr := stdin.Write(payload)
	running.writeMu.Unlock()
	if writeErr != nil {
		running.mu.Lock()
		if running.pending[id] == pending {
			delete(running.pending, id)
		}
		running.mu.Unlock()
		pending.timer.Stop()
		return nil, writeErr
	}

	select {
	case outcome := <-pending.ch:
		return outcome.result, outcome.err
	case <-ctx.Done():
		running.mu.Lock()
		stillPending := running.pending[id] == pending
		if stillPending {
			delete(running.pending, id)
		}
		running.mu.Unlock()
		if stillPending {
			pending.timer.Stop()
		}
		return nil, ctx.Err()
	}
}
