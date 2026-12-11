package lsp

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"ks-agent/internal/fsx"
	"ks-agent/internal/model"
	"ks-agent/internal/skills"
)

const (
	initTimeout        = 30 * time.Second
	diagnosticsTimeout = 20 * time.Second
	maxFileBytes       = 2 * 1024 * 1024
)

type rpcError struct {
	Message string `json:"message"`
}

type rpcResult struct {
	result json.RawMessage
	err    error
}

type diagnosticsWaiter struct {
	ch chan []map[string]any
}

type lspClient struct {
	cfg  ServerConfig
	root string

	mu       sync.Mutex
	writeMu  sync.Mutex
	cmd      *exec.Cmd
	stdin    io.WriteCloser
	status   string
	errText  string
	seq      int64
	pending  map[int64]chan rpcResult
	waiters  map[string][]*diagnosticsWaiter
	openDocs map[string]int
	stopping bool
	stderr   []string
}

func newClient(cfg ServerConfig, root string) *lspClient {
	return &lspClient{
		cfg: cfg, root: root, status: "stopped",
		pending: map[int64]chan rpcResult{}, waiters: map[string][]*diagnosticsWaiter{},
		openDocs: map[string]int{},
	}
}

func (c *lspClient) isReady() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.status == "ready"
}

func (c *lspClient) state() (string, string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.status, c.errText
}

func (c *lspClient) start() error {
	c.mu.Lock()
	if c.status == "ready" {
		c.mu.Unlock()
		return nil
	}
	c.status = "starting"
	c.errText = ""
	c.stopping = false
	c.mu.Unlock()

	env := os.Environ()
	for key, value := range c.cfg.Env {
		env = append(env, key+"="+value)
	}
	env = append(env, "KS_PROJECT_DIR="+c.root)
	cmd := exec.Command(c.cfg.Command, c.cfg.Args...)
	cmd.Dir = c.root
	cmd.Env = env
	stdin, err := cmd.StdinPipe()
	if err != nil {
		c.setError(err)
		return err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		c.setError(err)
		return err
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		c.setError(err)
		return err
	}
	if err := cmd.Start(); err != nil {
		c.setError(err)
		return err
	}
	c.mu.Lock()
	c.cmd = cmd
	c.stdin = stdin
	c.mu.Unlock()
	go c.readLoop(stdout)
	go c.readStderr(stderr)
	go func() {
		waitErr := cmd.Wait()
		c.onExit(cmd, waitErr)
	}()

	rootURI := fileURIPath(c.root)
	params := map[string]any{
		"processId":  os.Getpid(),
		"clientInfo": map[string]any{"name": "ks-agent", "version": "0.3.0"},
		"rootUri":    rootURI,
		"rootPath":   c.root,
		"workspaceFolders": []any{
			map[string]any{"uri": rootURI, "name": filepath.Base(c.root)},
		},
		"capabilities": map[string]any{
			"workspace": map[string]any{"configuration": true, "workspaceFolders": true},
			"textDocument": map[string]any{
				"publishDiagnostics": map[string]any{"relatedInformation": true},
				"hover":              map[string]any{"contentFormat": []string{"markdown", "plaintext"}},
				"definition":         map[string]any{"linkSupport": true},
			},
		},
	}
	if c.cfg.InitializationOptions != nil {
		params["initializationOptions"] = c.cfg.InitializationOptions
	}
	if _, err := c.request("initialize", params, initTimeout); err != nil {
		c.stop()
		c.setError(err)
		return err
	}
	if err := c.notify("initialized", map[string]any{}); err != nil {
		c.stop()
		c.setError(err)
		return err
	}
	c.mu.Lock()
	if !c.stopping {
		c.status = "ready"
		c.errText = ""
	}
	c.mu.Unlock()
	return nil
}

func (c *lspClient) setError(err error) {
	c.mu.Lock()
	c.status = "error"
	c.errText = err.Error()
	c.mu.Unlock()
}

func (c *lspClient) readStderr(r io.Reader) {
	scanner := bufio.NewScanner(r)
	scanner.Buffer(make([]byte, 1024), 64*1024)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		c.mu.Lock()
		c.stderr = append(c.stderr, line)
		if len(c.stderr) > 30 {
			c.stderr = c.stderr[1:]
		}
		c.mu.Unlock()
	}
}

func (c *lspClient) readLoop(r io.Reader) {
	reader := bufio.NewReader(r)
	for {
		length := -1
		for {
			line, err := reader.ReadString('\n')
			if err != nil {
				return
			}
			line = strings.TrimRight(line, "\r\n")
			if line == "" {
				break
			}
			if strings.HasPrefix(strings.ToLower(line), "content-length:") {
				fmt.Sscanf(strings.TrimSpace(line[len("content-length:"):]), "%d", &length)
			}
		}
		if length < 0 {
			continue
		}
		body := make([]byte, length)
		if _, err := io.ReadFull(reader, body); err != nil {
			return
		}
		var message struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
			Params json.RawMessage `json:"params"`
			Result json.RawMessage `json:"result"`
			Error  *rpcError       `json:"error"`
		}
		if err := json.Unmarshal(body, &message); err != nil {
			continue
		}
		c.handleMessage(message.ID, message.Method, message.Params, message.Result, message.Error)
	}
}

func (c *lspClient) handleMessage(id json.RawMessage, method string, params, result json.RawMessage, rpcErr *rpcError) {
	if len(id) > 0 {
		var numericID int64
		if json.Unmarshal(id, &numericID) == nil {
			c.mu.Lock()
			ch, ok := c.pending[numericID]
			if ok {
				delete(c.pending, numericID)
			}
			c.mu.Unlock()
			if ok {
				response := rpcResult{result: result}
				if rpcErr != nil {
					response.err = errors.New(rpcErr.Message)
				}
				ch <- response
				return
			}
		}
		if method != "" {
			c.respondToServerRequest(id, method, params)
			return
		}
	}
	if method == "textDocument/publishDiagnostics" {
		var payload struct {
			URI         string           `json:"uri"`
			Diagnostics []map[string]any `json:"diagnostics"`
		}
		if json.Unmarshal(params, &payload) != nil {
			return
		}
		if payload.Diagnostics == nil {
			payload.Diagnostics = []map[string]any{}
		}
		c.mu.Lock()
		waiters := c.waiters[payload.URI]
		delete(c.waiters, payload.URI)
		c.mu.Unlock()
		for _, waiter := range waiters {
			select {
			case waiter.ch <- payload.Diagnostics:
			default:
			}
		}
	}
}

func (c *lspClient) respondToServerRequest(id json.RawMessage, method string, params json.RawMessage) {
	var result any = nil
	if method == "workspace/configuration" {
		var payload struct {
			Items []any `json:"items"`
		}
		_ = json.Unmarshal(params, &payload)
		values := make([]any, len(payload.Items))
		result = values
	}
	response := map[string]any{"jsonrpc": "2.0", "id": id, "result": result}
	_ = c.send(response)
}

func (c *lspClient) send(message any) error {
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	c.mu.Lock()
	stdin := c.stdin
	errText := c.errText
	stopping := c.stopping
	c.mu.Unlock()
	if stdin == nil || stopping {
		if errText != "" {
			return errors.New(errText)
		}
		return fmt.Errorf("language server %s is not running", c.cfg.Name)
	}
	body, err := json.Marshal(message)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(stdin, "Content-Length: %d\r\n\r\n%s", len(body), body)
	return err
}

func (c *lspClient) request(method string, params any, timeout time.Duration) (json.RawMessage, error) {
	c.mu.Lock()
	c.seq++
	id := c.seq
	ch := make(chan rpcResult, 1)
	c.pending[id] = ch
	c.mu.Unlock()
	if err := c.send(map[string]any{"jsonrpc": "2.0", "id": id, "method": method, "params": params}); err != nil {
		c.mu.Lock()
		delete(c.pending, id)
		c.mu.Unlock()
		return nil, err
	}
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	select {
	case response := <-ch:
		return response.result, response.err
	case <-timer.C:
		c.mu.Lock()
		_, stillPending := c.pending[id]
		delete(c.pending, id)
		c.mu.Unlock()
		if stillPending {
			return nil, fmt.Errorf("LSP request timed out after %ds (%s)", int(timeout/time.Second), method)
		}
		response := <-ch
		return response.result, response.err
	}
}

func (c *lspClient) notify(method string, params any) error {
	return c.send(map[string]any{"jsonrpc": "2.0", "method": method, "params": params})
}

func (c *lspClient) diagnostics(absPath, relPath string) model.ToolResult {
	info, err := os.Stat(absPath)
	if err != nil {
		return model.ToolResult{OK: false, Output: "File not found: " + relPath}
	}
	if info.Size() > maxFileBytes {
		return model.ToolResult{OK: false, Output: relPath + " is larger than 2 MB"}
	}
	data, err := os.ReadFile(absPath)
	if err != nil {
		return model.ToolResult{OK: false, Output: "Could not read " + relPath + ": " + err.Error()}
	}
	uri := fileURIPath(absPath)
	c.mu.Lock()
	version := c.openDocs[uri] + 1
	c.openDocs[uri] = version
	waiter := &diagnosticsWaiter{ch: make(chan []map[string]any, 1)}
	c.waiters[uri] = append(c.waiters[uri], waiter)
	c.mu.Unlock()

	removeWaiter := func() {
		c.mu.Lock()
		defer c.mu.Unlock()
		list := c.waiters[uri]
		for i, item := range list {
			if item == waiter {
				list = append(list[:i], list[i+1:]...)
				break
			}
		}
		if len(list) == 0 {
			delete(c.waiters, uri)
		} else {
			c.waiters[uri] = list
		}
	}

	var sendErr error
	if version == 1 {
		sendErr = c.notify("textDocument/didOpen", map[string]any{
			"textDocument": map[string]any{"uri": uri, "languageId": c.cfg.LanguageID, "version": version, "text": string(data)},
		})
	} else {
		sendErr = c.notify("textDocument/didChange", map[string]any{
			"textDocument":   map[string]any{"uri": uri, "version": version},
			"contentChanges": []any{map[string]any{"text": string(data)}},
		})
	}
	if sendErr != nil {
		removeWaiter()
		return model.ToolResult{OK: false, Output: fmt.Sprintf("Language server %s failed: %v", c.cfg.Name, sendErr)}
	}
	timer := time.NewTimer(diagnosticsTimeout)
	defer timer.Stop()
	select {
	case diagnostics := <-waiter.ch:
		return formatDiagnostics(relPath, diagnostics)
	case <-timer.C:
		removeWaiter()
		return model.ToolResult{OK: true, Output: fmt.Sprintf("%s: no diagnostics reported by %s within %ds", relPath, c.cfg.Name, int(diagnosticsTimeout/time.Second))}
	}
}

func formatDiagnostics(rel string, diagnostics []map[string]any) model.ToolResult {
	if len(diagnostics) == 0 {
		return model.ToolResult{OK: true, Output: rel + ": no diagnostics"}
	}
	lines := make([]string, 0, len(diagnostics))
	hasError := false
	for _, diagnostic := range diagnostics {
		line, column := 0, 0
		if rng, ok := diagnostic["range"].(map[string]any); ok {
			if start, ok := rng["start"].(map[string]any); ok {
				line = int(numberValue(start["line"]))
				column = int(numberValue(start["character"]))
			}
		}
		severity := int(numberValue(diagnostic["severity"]))
		if severity == 1 {
			hasError = true
		}
		text := fmt.Sprintf("%s:%d:%d %s: %v", rel, line+1, column+1, severityLabel(severity), diagnostic["message"])
		if diagnostic["code"] != nil {
			text += fmt.Sprintf(" (%v)", diagnostic["code"])
		}
		if source, ok := diagnostic["source"].(string); ok && source != "" {
			text += " [" + source + "]"
		}
		lines = append(lines, strings.TrimRight(text, " "))
	}
	return model.ToolResult{OK: !hasError, Output: strings.Join(lines, "\n")}
}

func severityLabel(severity int) string {
	switch severity {
	case 1:
		return "error"
	case 2:
		return "warning"
	case 3:
		return "info"
	case 4:
		return "hint"
	default:
		return "diagnostic"
	}
}

func numberValue(value any) float64 {
	if number, ok := value.(float64); ok {
		return number
	}
	return 0
}

func (c *lspClient) onExit(cmd *exec.Cmd, waitErr error) {
	c.mu.Lock()
	if c.stopping {
		c.mu.Unlock()
		return
	}
	code := -1
	if cmd.ProcessState != nil {
		code = cmd.ProcessState.ExitCode()
	}
	last := ""
	if len(c.stderr) > 0 {
		last = c.stderr[len(c.stderr)-1]
	}
	message := fmt.Sprintf("exited (code=%d)", code)
	if waitErr != nil && code < 0 {
		message = waitErr.Error()
	}
	if last != "" {
		message += ": " + last
	}
	c.status = "error"
	c.errText = message
	c.cmd = nil
	c.stdin = nil
	c.failPendingLocked(errors.New("language server " + c.cfg.Name + " exited"))
	c.mu.Unlock()
}

func (c *lspClient) failPendingLocked(err error) {
	for id, ch := range c.pending {
		delete(c.pending, id)
		ch <- rpcResult{err: err}
	}
	for uri, waiters := range c.waiters {
		delete(c.waiters, uri)
		for _, waiter := range waiters {
			select {
			case waiter.ch <- nil:
			default:
			}
		}
	}
}

func (c *lspClient) stop() {
	c.mu.Lock()
	if c.stopping {
		c.mu.Unlock()
		return
	}
	c.stopping = true
	c.status = "stopped"
	cmd := c.cmd
	c.failPendingLocked(errors.New("language server stopped"))
	c.mu.Unlock()
	if cmd == nil || cmd.Process == nil {
		c.mu.Lock()
		c.stdin = nil
		c.mu.Unlock()
		return
	}
	_ = c.send(map[string]any{"jsonrpc": "2.0", "id": c.nextID(), "method": "shutdown", "params": nil})
	_ = c.send(map[string]any{"jsonrpc": "2.0", "method": "exit", "params": nil})
	go func() {
		time.Sleep(time.Second)
		if cmd.Process != nil {
			_ = cmd.Process.Kill()
		}
	}()
}

func (c *lspClient) nextID() int64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.seq++
	return c.seq
}

func fileURIPath(path string) string {
	absolute, err := filepath.Abs(path)
	if err != nil {
		absolute = path
	}
	return (&url.URL{Scheme: "file", Path: filepath.ToSlash(absolute)}).String()
}

type startEntry struct {
	done   chan struct{}
	client *lspClient
	err    error
}

func (m *Manager) ensureClient(cfg ServerConfig, root string) (*lspClient, error) {
	key := cfg.Name + "\x00" + root
	m.mu.Lock()
	if client := m.clients[key]; client != nil && client.isReady() {
		m.mu.Unlock()
		return client, nil
	}
	if entry := m.starting[key]; entry != nil {
		done := entry.done
		m.mu.Unlock()
		<-done
		return entry.client, entry.err
	}
	entry := &startEntry{done: make(chan struct{})}
	m.starting[key] = entry
	m.mu.Unlock()

	client := newClient(cfg, root)
	err := client.start()
	m.mu.Lock()
	if err == nil {
		m.clients[key] = client
	} else {
		delete(m.clients, key)
	}
	entry.client = client
	entry.err = err
	delete(m.starting, key)
	close(entry.done)
	m.mu.Unlock()
	return client, err
}

func (m *Manager) stopAll() {
	m.mu.Lock()
	clients := make([]*lspClient, 0, len(m.clients))
	for _, client := range m.clients {
		clients = append(clients, client)
	}
	m.clients = map[string]*lspClient{}
	m.mu.Unlock()
	for _, client := range clients {
		client.stop()
	}
}

// CallTool runs the lsp_diagnostics tool against a project file.
func (m *Manager) CallTool(name string, args map[string]any, projectPath, projectID string, disabled []string) model.ToolResult {
	if name != "lsp_diagnostics" {
		return model.ToolResult{OK: false, Output: "Unknown LSP tool: " + name}
	}
	rel := strings.TrimSpace(str(args["path"]))
	if rel == "" {
		return model.ToolResult{OK: false, Output: "path is required"}
	}
	abs, err := fsx.Resolve(projectPath, rel)
	if err != nil {
		return model.ToolResult{OK: false, Output: "Refusing path outside project: " + rel}
	}
	info, err := os.Stat(abs)
	if err != nil {
		return model.ToolResult{OK: false, Output: "File not found: " + rel}
	}
	if !info.Mode().IsRegular() {
		return model.ToolResult{OK: false, Output: rel + " is not a file"}
	}
	extension := strings.ToLower(filepath.Ext(rel))
	disabledSet := map[string]bool{}
	for _, item := range disabled {
		disabledSet[item] = true
	}
	m.mu.Lock()
	names := make([]string, 0, len(m.servers))
	for name := range m.servers {
		names = append(names, name)
	}
	sort.Strings(names)
	candidates := make([]ServerConfig, 0, len(names))
	for _, name := range names {
		cfg := m.servers[name]
		if projectID != "" && !skills.Enabled(cfg.Projects, projectID) {
			continue
		}
		for _, candidate := range cfg.Extensions {
			if candidate == extension {
				candidates = append(candidates, cfg)
				break
			}
		}
	}
	m.mu.Unlock()

	enabled := []ServerConfig{}
	blocked := []string{}
	for _, cfg := range candidates {
		if disabledSet[cfg.Name] {
			blocked = append(blocked, cfg.Name)
			continue
		}
		enabled = append(enabled, cfg)
	}
	usable := []ServerConfig{}
	unavailable := []string{}
	for _, cfg := range enabled {
		status, errText := statusFor(cfg.Command)
		if status == "error" {
			if errText == "" {
				errText = "unavailable"
			}
			unavailable = append(unavailable, fmt.Sprintf("%s (%s)", cfg.Name, errText))
			continue
		}
		usable = append(usable, cfg)
	}
	if len(usable) == 0 {
		if len(enabled) > 0 {
			return model.ToolResult{OK: false, Output: "Language server" + plural(len(enabled)) + " unavailable: " + strings.Join(unavailable, "; ")}
		}
		if len(blocked) > 0 {
			return model.ToolResult{OK: false, Output: fmt.Sprintf("Language server %q is disabled in this chat.", blocked[0])}
		}
		configured := []string{}
		for _, info := range m.List() {
			if projectID != "" && !skills.Enabled(info.Projects, projectID) {
				continue
			}
			if len(info.Extensions) == 0 {
				continue
			}
			suffix := ""
			if info.Status == "error" {
				suffix = ", unavailable"
			}
			configured = append(configured, fmt.Sprintf("%s (%s%s)", info.Name, strings.Join(info.Extensions, ", "), suffix))
		}
		label := extension
		if label == "" {
			label = "this file"
		}
		if len(configured) == 0 {
			configured = []string{"(none)"}
		}
		return model.ToolResult{OK: false, Output: fmt.Sprintf("No language server is enabled for %s. Configured: %s", label, strings.Join(configured, "; "))}
	}
	server := usable[0]
	client, err := m.ensureClient(server, projectPath)
	if err != nil {
		return model.ToolResult{OK: false, Output: fmt.Sprintf("Language server %s failed: %v", server.Name, err)}
	}
	return client.diagnostics(abs, rel)
}

func plural(count int) string {
	if count == 1 {
		return ""
	}
	return "s"
}
