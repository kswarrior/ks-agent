package mcp

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"ks-agent/internal/apperr"
	"ks-agent/internal/config"
	"ks-agent/internal/model"
	"ks-agent/internal/skills"
)

var nameRE = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,40}$`)

type ServerConfig struct {
	Name           string            `json:"-"`
	Transport      string            `json:"transport"`
	Command        string            `json:"command,omitempty"`
	Args           []string          `json:"args,omitempty"`
	Env            map[string]string `json:"env,omitempty"`
	Cwd            string            `json:"cwd,omitempty"`
	URL            string            `json:"url,omitempty"`
	Headers        map[string]string `json:"headers,omitempty"`
	InstallCommand string            `json:"installCommand,omitempty"`
	Enabled        *bool             `json:"enabled,omitempty"`
	TimeoutMS      int64             `json:"timeoutMs,omitempty"`
	Projects       []string          `json:"projects,omitempty"`
}

type Manager struct {
	cfg     *config.Config
	mu      sync.Mutex
	servers map[string]ServerConfig
	tools   map[string][]model.McpToolInfo
	status  map[string]string
	errs    map[string]string
}

func New(cfg *config.Config) *Manager {
	m := &Manager{cfg: cfg, servers: map[string]ServerConfig{}, tools: map[string][]model.McpToolInfo{}, status: map[string]string{}, errs: map[string]string{}}
	m.Reload()
	return m
}

func (m *Manager) Reload() []model.McpServerInfo {
	servers, err := readConfig(m.cfg.MCPFile)
	m.mu.Lock()
	if err != nil {
		m.servers = map[string]ServerConfig{}
		m.mu.Unlock()
		return []model.McpServerInfo{}
	}
	m.servers = servers
	m.tools = map[string][]model.McpToolInfo{}
	m.status = map[string]string{}
	m.errs = map[string]string{}
	m.mu.Unlock()
	return m.List()
}

func readConfig(file string) (map[string]ServerConfig, error) {
	raw, err := os.ReadFile(file)
	if err != nil {
		if os.IsNotExist(err) {
			return map[string]ServerConfig{}, nil
		}
		return nil, err
	}
	var root map[string]any
	if err := json.Unmarshal(raw, &root); err != nil {
		return nil, err
	}
	source := root["mcpServers"]
	if source == nil {
		source = root["servers"]
	}
	out := map[string]ServerConfig{}
	add := func(name string, obj map[string]any) {
		cfg := parseServer(name, obj)
		if cfg.Transport != "" {
			out[name] = cfg
		}
	}
	if list, ok := source.([]any); ok {
		for _, rawCfg := range list {
			obj, ok := rawCfg.(map[string]any)
			if !ok {
				continue
			}
			add(strings.ToLower(strings.TrimSpace(str(obj["name"]))), obj)
		}
		return out, nil
	}
	if sourceMap, ok := source.(map[string]any); ok {
		for name, rawCfg := range sourceMap {
			obj, ok := rawCfg.(map[string]any)
			if !ok {
				continue
			}
			add(name, obj)
		}
		return out, nil
	}
	for name, rawCfg := range root {
		obj, ok := rawCfg.(map[string]any)
		if !ok {
			continue
		}
		add(name, obj)
	}
	return out, nil
}

func parseServer(name string, obj map[string]any) ServerConfig {
	if !nameRE.MatchString(name) {
		return ServerConfig{}
	}
	command := strings.TrimSpace(str(obj["command"]))
	url := strings.TrimSpace(str(obj["url"]))
	transport := strings.ToLower(str(obj["transport"]))
	if transport == "" {
		transport = strings.ToLower(str(obj["type"]))
	}
	transport = strings.ReplaceAll(strings.ReplaceAll(transport, "_", "-"), " ", "-")
	switch transport {
	case "stdio", "http", "sse":
	case "legacy-sse":
		transport = "sse"
	case "streamable-http", "streamable":
		transport = "http"
	default:
		if command != "" {
			transport = "stdio"
		} else if strings.HasSuffix(strings.TrimRight(url, "/"), "/sse") {
			transport = "sse"
		} else {
			transport = "http"
		}
	}
	timeout := int64(300000)
	if v, ok := obj["timeoutMs"].(float64); ok && v > 0 {
		timeout = int64(v)
	}
	if timeout < 1000 {
		timeout = 1000
	}
	if timeout > 900000 {
		timeout = 900000
	}
	enabled := true
	if v, ok := obj["enabled"].(bool); ok {
		enabled = v
	}
	installCommand := str(obj["installCommand"])
	if installCommand == "" {
		installCommand = str(obj["install"])
	}
	return ServerConfig{
		Name: name, Transport: transport, Command: command,
		Args: strSlice(obj["args"]), Env: strMap(obj["env"]),
		Cwd: str(obj["cwd"]), URL: url, Headers: strMap(obj["headers"]),
		InstallCommand: strings.TrimSpace(installCommand), Enabled: &enabled,
		TimeoutMS: timeout, Projects: skills.NormalizeProjects(obj["projects"]),
	}
}

func (m *Manager) List() []model.McpServerInfo {
	m.mu.Lock()
	defer m.mu.Unlock()
	names := make([]string, 0, len(m.servers))
	for name := range m.servers {
		names = append(names, name)
	}
	sort.Strings(names)
	out := []model.McpServerInfo{}
	for _, name := range names {
		out = append(out, m.infoLocked(name, m.servers[name]))
	}
	return out
}

func (m *Manager) infoLocked(name string, cfg ServerConfig) model.McpServerInfo {
	info := model.McpServerInfo{
		Name: name, Transport: cfg.Transport, Tools: m.tools[name],
		Status: m.status[name], Error: m.errs[name],
		InstallCommand: cfg.InstallCommand, Projects: cfg.Projects,
	}
	if info.Tools == nil {
		info.Tools = []model.McpToolInfo{}
	}
	if info.Status == "" {
		info.Status = "stopped"
	}
	if cfg.Enabled != nil && !*cfg.Enabled {
		info.Status = "stopped"
	}
	return info
}

func (m *Manager) ListForProject(projectID string) []model.McpServerInfo {
	out := []model.McpServerInfo{}
	for _, server := range m.List() {
		if skills.Enabled(server.Projects, projectID) {
			out = append(out, server)
		}
	}
	return out
}

func (m *Manager) Get(name string) (*model.McpServerDetail, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	cfg, ok := m.servers[name]
	if !ok {
		return nil, apperr.NotFound("MCP server not found")
	}
	info := m.infoLocked(name, cfg)
	return &model.McpServerDetail{
		McpServerInfo: info, Command: cfg.Command, Args: nonNil(cfg.Args), Env: nonNilMap(cfg.Env),
		Cwd: cfg.Cwd, URL: cfg.URL, Headers: nonNilMap(cfg.Headers), TimeoutMS: cfg.TimeoutMS,
	}, nil
}

func (m *Manager) Ready(projectID string) {
	m.mu.Lock()
	names := []string{}
	for name, cfg := range m.servers {
		if cfg.Enabled != nil && !*cfg.Enabled {
			continue
		}
		if cfg.Transport == "stdio" && strings.TrimSpace(cfg.Command) == "" {
			m.status[name] = "error"
			m.errs[name] = "stdio server requires command"
			continue
		}
		if cfg.Transport != "stdio" && strings.TrimSpace(cfg.URL) == "" {
			m.status[name] = "error"
			m.errs[name] = "remote server requires url"
			continue
		}
		names = append(names, name)
	}
	m.mu.Unlock()
	for _, name := range names {
		go m.ensureTools(name)
	}
}

func (m *Manager) ensureTools(name string) {
	m.mu.Lock()
	cfg, ok := m.servers[name]
	m.mu.Unlock()
	if !ok || (cfg.Enabled != nil && !*cfg.Enabled) {
		return
	}
	m.mu.Lock()
	if m.status[name] == "starting" || m.status[name] == "ready" {
		m.mu.Unlock()
		return
	}
	m.status[name] = "starting"
	m.errs[name] = ""
	m.mu.Unlock()
	tools, err := fetchTools(cfg)
	m.mu.Lock()
	defer m.mu.Unlock()
	if err != nil {
		m.status[name] = "error"
		m.errs[name] = err.Error()
		m.tools[name] = []model.McpToolInfo{}
		return
	}
	m.status[name] = "ready"
	delete(m.errs, name)
	m.tools[name] = tools
}

func (m *Manager) ToolDefs(projectID string, disabled map[string]bool) []model.ToolDef {
	m.mu.Lock()
	defer m.mu.Unlock()
	defs := []model.ToolDef{}
	for name, cfg := range m.servers {
		if cfg.Enabled != nil && !*cfg.Enabled {
			continue
		}
		if disabled[name] || !skills.Enabled(cfg.Projects, projectID) {
			continue
		}
		for _, tool := range m.tools[name] {
			defs = append(defs, model.ToolDef{Type: "function", Function: model.ToolFunction{
				Name: ToolName(name, tool.Name), Description: "[mcp:" + name + "] " + tool.Description,
				Parameters: tool.InputSchema,
			}})
		}
	}
	sort.Slice(defs, func(i, j int) bool { return defs[i].Function.Name < defs[j].Function.Name })
	return defs
}

func ToolName(server, tool string) string {
	repl := regexp.MustCompile(`[^a-zA-Z0-9_-]+`)
	return "mcp_" + repl.ReplaceAllString(server, "_") + "_" + repl.ReplaceAllString(tool, "_")
}

func (m *Manager) Call(fullName string, args map[string]any, projectID string, disabled map[string]bool) (model.ToolResult, bool) {
	serverName, toolName := "", ""
	m.mu.Lock()
	for name, cfg := range m.servers {
		if cfg.Enabled != nil && !*cfg.Enabled {
			continue
		}
		if disabled[name] || !skills.Enabled(cfg.Projects, projectID) {
			continue
		}
		for _, tool := range m.tools[name] {
			if ToolName(name, tool.Name) == fullName {
				serverName, toolName = name, tool.Name
				break
			}
		}
	}
	cfg := m.servers[serverName]
	m.mu.Unlock()
	if serverName == "" {
		return model.ToolResult{}, false
	}
	result, err := call(cfg, toolName, args)
	if err != nil {
		return model.ToolResult{OK: false, Output: "MCP " + serverName + " failed: " + err.Error()}, true
	}
	return result, true
}

type rpcResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      any             `json:"id"`
	Result  json.RawMessage `json:"result"`
	Error   *struct {
		Message string `json:"message"`
	} `json:"error"`
}

func fetchTools(cfg ServerConfig) ([]model.McpToolInfo, error) {
	var result struct {
		Tools []struct {
			Name        string         `json:"name"`
			Description string         `json:"description"`
			InputSchema map[string]any `json:"inputSchema"`
		} `json:"tools"`
	}
	if err := request(cfg, "tools/list", map[string]any{}, &result); err != nil {
		return nil, err
	}
	out := []model.McpToolInfo{}
	for _, tool := range result.Tools {
		schema := tool.InputSchema
		if len(schema) == 0 {
			schema = map[string]any{"type": "object", "properties": map[string]any{}}
		}
		out = append(out, model.McpToolInfo{Name: tool.Name, Description: tool.Description, InputSchema: schema})
	}
	return out, nil
}

func call(cfg ServerConfig, tool string, args map[string]any) (model.ToolResult, error) {
	var result struct {
		Content []struct {
			Type string `json:"type"`
			Text string `json:"text"`
		} `json:"content"`
		IsError bool `json:"isError"`
	}
	if args == nil {
		args = map[string]any{}
	}
	if err := request(cfg, "tools/call", map[string]any{"name": tool, "arguments": args}, &result); err != nil {
		return model.ToolResult{}, err
	}
	parts := []string{}
	for _, item := range result.Content {
		if item.Text != "" {
			parts = append(parts, item.Text)
		}
	}
	return model.ToolResult{OK: !result.IsError, Output: strings.Join(parts, "\n")}, nil
}

func request(cfg ServerConfig, method string, params map[string]any, out any) error {
	timeout := time.Duration(cfg.TimeoutMS) * time.Millisecond
	if timeout <= 0 {
		timeout = 300 * time.Second
	}
	if cfg.Transport == "stdio" {
		return stdioRequest(cfg, method, params, out, timeout)
	}
	return httpRequest(cfg, method, params, out, timeout)
}

func initializeParams() map[string]any {
	return map[string]any{
		"protocolVersion": "2024-11-05",
		"capabilities":    map[string]any{},
		"clientInfo":      map[string]any{"name": "ks-agent", "version": "0.3.0"},
	}
}

func stdioRequest(cfg ServerConfig, method string, params map[string]any, out any, timeout time.Duration) error {
	if strings.TrimSpace(cfg.Command) == "" {
		return fmt.Errorf("stdio server requires command")
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, cfg.Command, cfg.Args...)
	if cfg.Cwd != "" {
		cmd.Dir = cfg.Cwd
	}
	cmd.Env = os.Environ()
	for k, v := range cfg.Env {
		cmd.Env = append(cmd.Env, k+"="+v)
	}
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		return err
	}
	defer func() {
		_ = cmd.Process.Kill()
		_, _ = cmd.Process.Wait()
	}()
	enc := json.NewEncoder(stdin)
	dec := json.NewDecoder(bufio.NewReader(stdout))
	send := func(id int, name string, p map[string]any) error {
		return enc.Encode(map[string]any{"jsonrpc": "2.0", "id": id, "method": name, "params": p})
	}
	if err := send(1, "initialize", initializeParams()); err != nil {
		return err
	}
	readUntil := func(id int) (json.RawMessage, error) {
		for {
			var msg rpcResponse
			if err := dec.Decode(&msg); err != nil {
				return nil, fmt.Errorf("%w%s", err, tail(stderr.String()))
			}
			if fmt.Sprint(msg.ID) != fmt.Sprint(id) {
				continue
			}
			if msg.Error != nil {
				return nil, fmt.Errorf("%s", msg.Error.Message)
			}
			return msg.Result, nil
		}
	}
	resp, err := readUntil(1)
	if err != nil {
		return err
	}
	_ = resp
	if err := send(2, "notifications/initialized", map[string]any{}); err != nil {
		return err
	}
	if err := send(3, method, params); err != nil {
		return err
	}
	resp, err = readUntil(3)
	if err != nil {
		return err
	}
	return json.Unmarshal(resp, out)
}

func httpRequest(cfg ServerConfig, method string, params map[string]any, out any, timeout time.Duration) error {
	payload, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": method, "params": params})
	req, err := http.NewRequest(http.MethodPost, cfg.URL, bytes.NewReader(payload))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	for k, v := range cfg.Headers {
		req.Header.Set(k, v)
	}
	client := &http.Client{Timeout: timeout}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 400 {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return fmt.Errorf("HTTP %d: %s", resp.StatusCode, strings.TrimSpace(string(body)))
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 16*1024*1024))
	if err != nil {
		return err
	}
	data := body
	if strings.Contains(resp.Header.Get("Content-Type"), "text/event-stream") {
		data = sseData(body)
	}
	var msg rpcResponse
	if err := json.Unmarshal(data, &msg); err != nil {
		return fmt.Errorf("invalid MCP response: %w", err)
	}
	if msg.Error != nil {
		return fmt.Errorf("%s", msg.Error.Message)
	}
	return json.Unmarshal(msg.Result, out)
}

func sseData(body []byte) []byte {
	var last []byte
	scanner := bufio.NewScanner(bytes.NewReader(body))
	for scanner.Scan() {
		line := scanner.Text()
		if strings.HasPrefix(line, "data:") {
			last = []byte(strings.TrimSpace(strings.TrimPrefix(line, "data:")))
		}
	}
	return last
}

func (m *Manager) Add(input map[string]any) (*model.McpServerDetail, error) {
	name := strings.ToLower(strings.TrimSpace(str(input["name"])))
	if !nameRE.MatchString(name) {
		return nil, apperr.BadRequest("invalid MCP server name")
	}
	if err := validateInput(input); err != nil {
		return nil, err
	}
	m.mu.Lock()
	if _, exists := m.servers[name]; exists {
		m.mu.Unlock()
		return nil, apperr.Conflict("MCP server %q already exists", name)
	}
	obj := map[string]any{}
	for k, v := range input {
		obj[k] = v
	}
	cfg := parseServer(name, obj)
	if err := validateServer(cfg); err != nil {
		m.mu.Unlock()
		return nil, err
	}
	m.servers[name] = cfg
	err := m.writeLocked()
	m.mu.Unlock()
	if err != nil {
		return nil, err
	}
	return m.Get(name)
}

func (m *Manager) Update(name string, input map[string]any) (*model.McpServerDetail, error) {
	name = strings.ToLower(strings.TrimSpace(name))
	if !nameRE.MatchString(name) {
		return nil, apperr.BadRequest("invalid MCP server name")
	}
	if err := validateInput(input); err != nil {
		return nil, err
	}
	m.mu.Lock()
	old, ok := m.servers[name]
	if !ok {
		m.mu.Unlock()
		return nil, apperr.NotFound("MCP server not found")
	}
	merged := map[string]any{"command": old.Command, "url": old.URL, "transport": old.Transport, "args": old.Args, "env": old.Env, "cwd": old.Cwd, "headers": old.Headers, "timeoutMs": old.TimeoutMS, "projects": old.Projects, "installCommand": old.InstallCommand}
	for k, v := range input {
		merged[k] = v
	}
	cfg := parseServer(name, merged)
	cfg.Projects = skills.NormalizeProjects(merged["projects"])
	if err := validateServer(cfg); err != nil {
		m.mu.Unlock()
		return nil, err
	}
	m.servers[name] = cfg
	err := m.writeLocked()
	m.mu.Unlock()
	if err != nil {
		return nil, err
	}
	return m.Get(name)
}

func (m *Manager) Delete(name string) error {
	name = strings.ToLower(strings.TrimSpace(name))
	m.mu.Lock()
	if _, ok := m.servers[name]; !ok {
		m.mu.Unlock()
		return apperr.NotFound("MCP server not found")
	}
	delete(m.servers, name)
	delete(m.tools, name)
	err := m.writeLocked()
	m.mu.Unlock()
	return err
}

func (m *Manager) Install(name string, background bool) (map[string]any, error) {
	name = strings.ToLower(strings.TrimSpace(name))
	m.mu.Lock()
	cfg, ok := m.servers[name]
	m.mu.Unlock()
	if !ok {
		return nil, apperr.NotFound("MCP server not found")
	}
	if cfg.InstallCommand == "" {
		return nil, apperr.BadRequest("MCP server has no install command")
	}
	if background {
		go runInstall(cfg.InstallCommand, cfg.Cwd)
		return map[string]any{"ok": true, "output": "install started"}, nil
	}
	out, err := runInstall(cfg.InstallCommand, cfg.Cwd)
	if err != nil {
		return map[string]any{"ok": false, "output": out}, nil
	}
	return map[string]any{"ok": true, "output": out}, nil
}

func validateInput(obj map[string]any) error {
	if raw, present := obj["args"]; present {
		list, ok := listOfStrings(raw)
		if !ok || len(list) > 100 {
			return apperr.BadRequest("args must be an array of up to 100 strings")
		}
		for _, item := range list {
			if len(item) > 4000 {
				return apperr.BadRequest("args must be an array of up to 100 strings")
			}
		}
	}
	if raw, present := obj["env"]; present {
		if err := validateStringMap(raw, "env"); err != nil {
			return err
		}
	}
	if raw, present := obj["headers"]; present {
		if err := validateStringMap(raw, "headers"); err != nil {
			return err
		}
	}
	rawInstall := obj["installCommand"]
	if rawInstall == nil {
		rawInstall = obj["install"]
	}
	if rawInstall != nil {
		text, ok := rawInstall.(string)
		if !ok || len(text) > 2000 {
			return apperr.BadRequest("installCommand must be a string of at most 2000 characters")
		}
	}
	if len(strings.TrimSpace(str(obj["command"]))) > 2000 || len(strings.TrimSpace(str(obj["url"]))) > 4000 {
		return apperr.BadRequest("command or url is too long")
	}
	return nil
}

func listOfStrings(value any) ([]string, bool) {
	switch list := value.(type) {
	case []string:
		return list, true
	case []any:
		out := make([]string, 0, len(list))
		for _, item := range list {
			text, ok := item.(string)
			if !ok {
				return nil, false
			}
			out = append(out, text)
		}
		return out, true
	}
	return nil, false
}

func validateStringMap(value any, label string) error {
	var items map[string]any
	switch m := value.(type) {
	case map[string]any:
		items = m
	case map[string]string:
		for key, text := range m {
			if strings.TrimSpace(key) == "" || len(key) > 200 || len(text) > 4000 {
				return apperr.BadRequest("%s must use non-empty string keys and values", label)
			}
		}
		return nil
	default:
		return apperr.BadRequest("%s must be an object of string values", label)
	}
	for key, raw := range items {
		text, ok := raw.(string)
		if !ok || strings.TrimSpace(key) == "" || len(key) > 200 || len(text) > 4000 {
			return apperr.BadRequest("%s must use non-empty string keys and values", label)
		}
	}
	return nil
}

func validateServer(cfg ServerConfig) error {
	if cfg.Transport == "stdio" {
		if strings.TrimSpace(cfg.Command) == "" {
			return apperr.BadRequest("stdio MCP server requires command")
		}
		return nil
	}
	if strings.TrimSpace(cfg.URL) == "" {
		return apperr.BadRequest("%s MCP server requires url", cfg.Transport)
	}
	lowerURL := strings.ToLower(cfg.URL)
	if !strings.HasPrefix(lowerURL, "http://") && !strings.HasPrefix(lowerURL, "https://") {
		return apperr.BadRequest("MCP server url must start with http:// or https://")
	}
	return nil
}

func (m *Manager) writeLocked() error {
	root := map[string]any{"mcpServers": m.servers}
	data, _ := json.MarshalIndent(root, "", "  ")
	if err := os.MkdirAll(filepath.Dir(m.cfg.MCPFile), 0o755); err != nil {
		return err
	}
	return os.WriteFile(m.cfg.MCPFile, append(data, '\n'), 0o644)
}

func runInstall(command, cwd string) (string, error) {
	cmd := exec.Command("sh", "-lc", command)
	if cwd != "" {
		cmd.Dir = cwd
	}
	out, err := cmd.CombinedOutput()
	text := string(out)
	if len(text) > 4000 {
		text = text[len(text)-4000:]
	}
	return text, err
}

func str(v any) string {
	if s, ok := v.(string); ok {
		return s
	}
	return ""
}

func strSlice(v any) []string {
	out := []string{}
	if list, ok := v.([]any); ok {
		for _, item := range list {
			if s, ok := item.(string); ok {
				out = append(out, s)
			}
		}
	}
	return out
}

func strMap(v any) map[string]string {
	out := map[string]string{}
	if obj, ok := v.(map[string]any); ok {
		for k, item := range obj {
			if s, ok := item.(string); ok {
				out[k] = s
			}
		}
	}
	return out
}

func nonNil(v []string) []string {
	if v == nil {
		return []string{}
	}
	return v
}

func nonNilMap(v map[string]string) map[string]string {
	if v == nil {
		return map[string]string{}
	}
	return v
}

func tail(s string) string {
	s = strings.TrimSpace(s)
	if len(s) > 500 {
		s = s[len(s)-500:]
	}
	if s == "" {
		return ""
	}
	return ": " + s
}
