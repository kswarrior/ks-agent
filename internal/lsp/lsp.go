package lsp

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"

	"ks-agent/internal/apperr"
	"ks-agent/internal/config"
	"ks-agent/internal/model"
	"ks-agent/internal/skills"
)

var nameRE = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,40}$`)

type ServerConfig struct {
	Name                  string            `json:"-"`
	Command               string            `json:"command"`
	Args                  []string          `json:"args,omitempty"`
	Extensions            []string          `json:"extensions"`
	LanguageID            string            `json:"languageId,omitempty"`
	Env                   map[string]string `json:"env,omitempty"`
	InitializationOptions map[string]any    `json:"initializationOptions,omitempty"`
	InstallCommand        string            `json:"installCommand,omitempty"`
	Projects              []string          `json:"projects,omitempty"`
}

type Manager struct {
	cfg      *config.Config
	mu       sync.Mutex
	servers  map[string]ServerConfig
	clients  map[string]*lspClient
	starting map[string]*startEntry
}

func New(cfg *config.Config) *Manager {
	m := &Manager{cfg: cfg, servers: map[string]ServerConfig{}, clients: map[string]*lspClient{}, starting: map[string]*startEntry{}}
	m.Reload()
	return m
}

func (m *Manager) Reload() []model.LspServerInfo {
	servers, err := readConfig(m.cfg.LSPFile)
	var clients []*lspClient
	m.mu.Lock()
	for _, client := range m.clients {
		clients = append(clients, client)
	}
	m.clients = map[string]*lspClient{}
	m.starting = map[string]*startEntry{}
	if err != nil {
		m.servers = map[string]ServerConfig{}
	} else {
		m.servers = servers
	}
	list := m.listLocked()
	m.mu.Unlock()
	for _, client := range clients {
		client.stop()
	}
	return list
}

func (m *Manager) StopAll() {
	m.stopAll()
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
	source, _ := root["languageServers"].(map[string]any)
	if source == nil {
		source, _ = root["lspServers"].(map[string]any)
	}
	if source == nil {
		source, _ = root["servers"].(map[string]any)
	}
	if source == nil {
		source = root
	}
	out := map[string]ServerConfig{}
	for name, rawCfg := range source {
		if !nameRE.MatchString(name) {
			continue
		}
		obj, ok := rawCfg.(map[string]any)
		if !ok {
			continue
		}
		cfg := parseServer(name, obj)
		if cfg.Command != "" {
			out[name] = cfg
		}
	}
	return out, nil
}

func parseServer(name string, obj map[string]any) ServerConfig {
	rawExtensions := obj["extensions"]
	if rawExtensions == nil {
		rawExtensions = obj["fileExtensions"]
	}
	extensions := normalizeExtensions(rawExtensions)
	languageID := strings.TrimSpace(str(obj["languageId"]))
	if languageID == "" && len(extensions) > 0 {
		languageID = strings.TrimPrefix(extensions[0], ".")
	}
	installCommand := str(obj["installCommand"])
	if installCommand == "" {
		installCommand = str(obj["install"])
	}
	return ServerConfig{
		Name: name, Command: strings.TrimSpace(str(obj["command"])), Args: strSlice(obj["args"]),
		Extensions: extensions, LanguageID: languageID,
		Env: strMap(obj["env"]), InitializationOptions: mapAny(obj["initializationOptions"]),
		InstallCommand: strings.TrimSpace(installCommand), Projects: skills.NormalizeProjects(obj["projects"]),
	}
}

func normalizeExtensions(v any) []string {
	out := []string{}
	for _, item := range strSlice(v) {
		item = strings.ToLower(strings.TrimSpace(item))
		if item == "" {
			continue
		}
		if !strings.HasPrefix(item, ".") {
			item = "." + item
		}
		out = append(out, item)
	}
	return out
}

func (m *Manager) List() []model.LspServerInfo {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.listLocked()
}

func (m *Manager) listLocked() []model.LspServerInfo {
	names := make([]string, 0, len(m.servers))
	for name := range m.servers {
		names = append(names, name)
	}
	sort.Strings(names)
	out := []model.LspServerInfo{}
	for _, name := range names {
		cfg := m.servers[name]
		status, errText := statusFor(cfg.Command)
		if status != "error" {
			ready, starting, clientErr := false, false, ""
			for key, client := range m.clients {
				if !strings.HasPrefix(key, name+"\x00") {
					continue
				}
				clientStatus, clientErrText := client.state()
				switch clientStatus {
				case "ready":
					ready = true
				case "starting":
					starting = true
				case "error":
					if clientErr == "" {
						clientErr = clientErrText
					}
				}
			}
			switch {
			case ready:
				status, errText = "ready", ""
			case starting:
				status, errText = "starting", ""
			case clientErr != "":
				status, errText = "error", clientErr
			}
		}
		out = append(out, model.LspServerInfo{
			Name: name, Command: displayCommand(cfg), Extensions: cfg.Extensions,
			LanguageID: cfg.LanguageID, InstallCommand: cfg.InstallCommand,
			Status: status, Error: errText, Projects: cfg.Projects,
		})
	}
	return out
}

func statusFor(command string) (string, string) {
	if command == "" {
		return "error", "command is required"
	}
	if _, err := exec.LookPath(command); err != nil {
		if filepath.IsAbs(command) {
			if st, statErr := os.Stat(command); statErr == nil && !st.IsDir() {
				return "stopped", ""
			}
		}
		return "error", "Command not found: " + command
	}
	return "stopped", ""
}

func (m *Manager) ListForProject(projectID string) []model.LspServerInfo {
	out := []model.LspServerInfo{}
	for _, server := range m.List() {
		if skills.Enabled(server.Projects, projectID) {
			out = append(out, server)
		}
	}
	return out
}

func (m *Manager) Get(name string) (*model.LspServerDetail, error) {
	name = strings.ToLower(strings.TrimSpace(name))
	m.mu.Lock()
	defer m.mu.Unlock()
	cfg, ok := m.servers[name]
	if !ok {
		return nil, apperr.NotFound("language server not found")
	}
	status, errText := statusFor(cfg.Command)
	for key, client := range m.clients {
		if !strings.HasPrefix(key, name+"\x00") {
			continue
		}
		clientStatus, clientErrText := client.state()
		if clientStatus == "ready" {
			status, errText = "ready", ""
			break
		}
		if clientStatus == "starting" && status != "error" {
			status, errText = "starting", ""
		}
		if clientStatus == "error" && status != "ready" {
			status, errText = "error", clientErrText
		}
	}
	return &model.LspServerDetail{
		LspServerInfo: model.LspServerInfo{
			Name: name, Command: displayCommand(cfg), Extensions: cfg.Extensions,
			LanguageID: cfg.LanguageID, InstallCommand: cfg.InstallCommand,
			Status: status, Error: errText, Projects: cfg.Projects,
		},
		Args: nonNil(cfg.Args), Env: nonNilMap(cfg.Env),
		InitializationOptions: cfg.InitializationOptions,
	}, nil
}

func (m *Manager) Add(input map[string]any) (*model.LspServerDetail, error) {
	name := strings.ToLower(strings.TrimSpace(str(input["name"])))
	if !nameRE.MatchString(name) {
		return nil, apperr.BadRequest("invalid language server name")
	}
	m.mu.Lock()
	if _, exists := m.servers[name]; exists {
		m.mu.Unlock()
		return nil, apperr.Conflict("language server %q already exists", name)
	}
	cfg := parseServer(name, input)
	if cfg.Command == "" || len(cfg.Command) > 2000 {
		m.mu.Unlock()
		return nil, apperr.BadRequest("language server requires command")
	}
	if len(cfg.Extensions) == 0 {
		m.mu.Unlock()
		return nil, apperr.BadRequest("language server requires extensions")
	}
	if err := validateInput(input); err != nil {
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

func (m *Manager) Update(name string, input map[string]any) (*model.LspServerDetail, error) {
	name = strings.ToLower(strings.TrimSpace(name))
	m.mu.Lock()
	old, ok := m.servers[name]
	if !ok {
		m.mu.Unlock()
		return nil, apperr.NotFound("language server not found")
	}
	merged := map[string]any{
		"command": old.Command, "args": old.Args, "extensions": old.Extensions,
		"languageId": old.LanguageID, "env": old.Env, "initializationOptions": old.InitializationOptions,
		"installCommand": old.InstallCommand, "projects": old.Projects,
	}
	for k, v := range input {
		merged[k] = v
	}
	if err := validateInput(merged); err != nil {
		m.mu.Unlock()
		return nil, err
	}
	cfg := parseServer(name, merged)
	if cfg.Command == "" || len(cfg.Command) > 2000 {
		m.mu.Unlock()
		return nil, apperr.BadRequest("language server requires command")
	}
	if len(cfg.Extensions) == 0 {
		m.mu.Unlock()
		return nil, apperr.BadRequest("language server requires extensions")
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
		return apperr.NotFound("language server not found")
	}
	delete(m.servers, name)
	err := m.writeLocked()
	m.mu.Unlock()
	return err
}

func (m *Manager) Install(name string) (map[string]any, error) {
	name = strings.ToLower(strings.TrimSpace(name))
	m.mu.Lock()
	cfg, ok := m.servers[name]
	m.mu.Unlock()
	if !ok {
		return nil, apperr.NotFound("language server not found")
	}
	if cfg.InstallCommand == "" {
		return nil, apperr.BadRequest("language server has no install command")
	}
	cmd := exec.Command("sh", "-lc", cfg.InstallCommand)
	out, err := cmd.CombinedOutput()
	text := string(out)
	if len(text) > 4000 {
		text = text[len(text)-4000:]
	}
	if err != nil {
		return map[string]any{"ok": false, "output": text}, nil
	}
	return map[string]any{"ok": true, "output": text}, nil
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
	rawExtensions := obj["extensions"]
	if rawExtensions == nil {
		rawExtensions = obj["fileExtensions"]
	}
	if list, ok := listOfStrings(rawExtensions); !ok || len(list) == 0 || len(list) > 50 {
		return apperr.BadRequest("extensions must be a non-empty array")
	}
	if raw, present := obj["env"]; present {
		if err := validateStringMap(raw, "env"); err != nil {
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

func displayCommand(cfg ServerConfig) string {
	parts := append([]string{cfg.Command}, cfg.Args...)
	return strings.Join(parts, " ")
}

func (m *Manager) writeLocked() error {
	root := map[string]any{"languageServers": m.servers}
	data, _ := json.MarshalIndent(root, "", "  ")
	if err := os.MkdirAll(filepath.Dir(m.cfg.LSPFile), 0o755); err != nil {
		return err
	}
	return os.WriteFile(m.cfg.LSPFile, append(data, '\n'), 0o644)
}

func str(v any) string {
	if s, ok := v.(string); ok {
		return s
	}
	return ""
}

func strSlice(v any) []string {
	switch list := v.(type) {
	case []string:
		return list
	case []any:
		out := []string{}
		for _, item := range list {
			if s, ok := item.(string); ok {
				out = append(out, s)
			}
		}
		return out
	}
	return []string{}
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

func mapAny(v any) map[string]any {
	if obj, ok := v.(map[string]any); ok {
		return obj
	}
	return nil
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
