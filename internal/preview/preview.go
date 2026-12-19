package preview

import (
	"bufio"
	"bytes"
	"context"
	_ "embed"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"ks-agent/internal/apperr"
	"ks-agent/internal/config"
	"ks-agent/internal/model"
)

const outputLimit = 40000

var candidateDirs = []string{"", "frontend", "web", "client", "app", "ui", "site", "www", "packages/web", "packages/frontend", "apps/web"}
var preferredScripts = []string{"dev", "start", "serve", "preview", "dev:web", "dev:client", "start:dev", "develop"}

type framework struct {
	name       string
	dependency string
	port       int
	args       func(int) []string
}

var frameworks = []framework{
	{"Next.js", "next", 3000, func(p int) []string { return []string{"-p", strconv.Itoa(p), "-H", "0.0.0.0"} }},
	{"Nuxt", "nuxt", 3000, func(p int) []string { return []string{"--port", strconv.Itoa(p), "--host", "0.0.0.0"} }},
	{"SvelteKit", "@sveltejs/kit", 5173, func(p int) []string { return []string{"--port", strconv.Itoa(p), "--host", "0.0.0.0"} }},
	{"Astro", "astro", 4321, func(p int) []string { return []string{"--port", strconv.Itoa(p), "--host", "0.0.0.0"} }},
	{"Angular", "@angular/cli", 4200, func(p int) []string { return []string{"--port", strconv.Itoa(p), "--host", "0.0.0.0"} }},
	{"Vite", "vite", 5173, func(p int) []string { return []string{"--port", strconv.Itoa(p), "--host", "0.0.0.0"} }},
	{"React (Create React App)", "react-scripts", 3000, func(int) []string { return nil }},
	{"Vue CLI", "@vue/cli-service", 8080, func(int) []string { return nil }},
	{"Express", "express", 3000, func(int) []string { return nil }},
}

type detection struct {
	model.PreviewDetection
	build func(int) string
}

type session struct {
	mu          sync.Mutex
	projectID   string
	projectPath string
	detected    model.PreviewDetection
	status      string
	command     string
	port        int
	cwd         string
	framework   string
	output      strings.Builder
	errText     string
	owned       bool
	startedAt   *int64
	readyAt     *int64
	cmd         *exec.Cmd
	proxy       *http.Server
	proxyPort   int
	cancel      context.CancelFunc
}

type Manager struct {
	cfg      *config.Config
	mu       sync.Mutex
	sessions map[string]*session
}

func New(cfg *config.Config) *Manager {
	return &Manager{cfg: cfg, sessions: map[string]*session{}}
}

func Detect(projectPath string) model.PreviewDetection {
	return detect(projectPath).PreviewDetection
}

func detect(projectPath string) detection {
	bestScore := -1
	var bestCwd string
	var bestScripts map[string]string
	var bestDeps []string
	for _, rel := range candidates(projectPath) {
		cwd := filepath.Join(projectPath, rel)
		pkg := readJSON(filepath.Join(cwd, "package.json"))
		if pkg == nil {
			continue
		}
		scripts := stringMap(pkg["scripts"])
		deps := depsOf(pkg)
		score := 0
		if rel == "" {
			score++
		}
		if scripts["dev"] != "" {
			score += 6
		}
		if scripts["start"] != "" {
			score += 3
		}
		if scripts["serve"] != "" {
			score += 2
		}
		if scripts["preview"] != "" {
			score++
		}
		if findFramework(deps) != nil {
			score += 4
		}
		if fileExists(filepath.Join(projectPath, rel, "index.html")) {
			score += 2
		}
		if score > bestScore {
			bestScore, bestCwd, bestScripts, bestDeps = score, rel, scripts, deps
		}
	}
	if bestScore >= 0 {
		script := ""
		for _, name := range preferredScripts {
			if strings.TrimSpace(bestScripts[name]) != "" {
				script = name
				break
			}
		}
		if script != "" {
			fw := findFramework(bestDeps)
			fwk := framework{name: "Node app", port: 3000, args: func(int) []string { return nil }}
			if fw != nil {
				fwk = *fw
			}
			port := scriptPort(bestScripts[script])
			if port == 0 {
				port = fwk.port
			}
			pm := packageManager(filepath.Join(projectPath, bestCwd))
			args := fwk.args(port)
			return detection{
				PreviewDetection: model.PreviewDetection{
					Command: runCommand(pm, script, args), Port: port, Framework: fwk.name,
					Cwd: bestCwd, Script: &script, PackageManager: &pm,
					Note: fmt.Sprintf("Detected %s in %s using %s run %s.", fwk.name, displayDir(bestCwd), pm, script),
				},
				build: func(p int) string { return runCommand(pm, script, fwk.args(p)) },
			}
		}
		viteBin := filepath.Join(projectPath, bestCwd, "node_modules", ".bin", "vite")
		if fileExists(viteBin) {
			return detection{
				PreviewDetection: model.PreviewDetection{
					Command: "./node_modules/.bin/vite --port 5173 --host 0.0.0.0", Port: 5173,
					Framework: "Vite", Cwd: bestCwd, Note: "Detected a local Vite binary.",
				},
				build: func(p int) string { return fmt.Sprintf("./node_modules/.bin/vite --port %d --host 0.0.0.0", p) },
			}
		}
	}
	for _, rel := range candidates(projectPath) {
		cwd := filepath.Join(projectPath, rel)
		if fileExists(filepath.Join(cwd, "manage.py")) {
			return detection{
				PreviewDetection: model.PreviewDetection{
					Command: "python3 manage.py runserver 0.0.0.0:8000", Port: 8000,
					Framework: "Django", Cwd: rel, Note: "Detected manage.py.",
				},
				build: func(p int) string { return fmt.Sprintf("python3 manage.py runserver 0.0.0.0:%d", p) },
			}
		}
		if fileExists(filepath.Join(cwd, "index.html")) {
			return detection{
				PreviewDetection: model.PreviewDetection{
					Command: "python3 -m http.server 8000 --bind 0.0.0.0", Port: 8000,
					Framework: "Static site", Cwd: rel, Note: "Detected index.html.",
				},
				build: func(p int) string { return fmt.Sprintf("python3 -m http.server %d --bind 0.0.0.0", p) },
			}
		}
	}
	return detection{
		PreviewDetection: model.PreviewDetection{
			Command: "", Port: 3000, Framework: "Web app",
			Note: "No web dev script was detected. Enter the command (for example \"npm run dev\") or ask the AI to start the app.",
		},
		build: func(int) string { return "" },
	}
}

func candidates(projectPath string) []string {
	seen := map[string]bool{}
	out := []string{}
	for _, rel := range candidateDirs {
		abs := filepath.Join(projectPath, rel)
		if rel == "" || fileExists(filepath.Join(abs, "package.json")) {
			if !seen[rel] {
				seen[rel] = true
				out = append(out, rel)
			}
		}
	}
	entries, _ := os.ReadDir(projectPath)
	for _, entry := range entries {
		if !entry.IsDir() || excluded[entry.Name()] {
			continue
		}
		if fileExists(filepath.Join(projectPath, entry.Name(), "package.json")) && !seen[entry.Name()] {
			seen[entry.Name()] = true
			out = append(out, entry.Name())
		}
	}
	return out
}

var excluded = map[string]bool{"node_modules": true, ".git": true, "dist": true, "build": true, "target": true, ".next": true, ".nuxt": true}

func (m *Manager) Status(projectID, projectPath string) model.PreviewStatus {
	m.mu.Lock()
	s := m.sessions[projectID]
	m.mu.Unlock()
	if s == nil {
		d := detect(projectPath)
		return model.PreviewStatus{
			ProjectID: projectID, Status: "stopped", Command: d.Command, Port: d.Port,
			Cwd: d.Cwd, Framework: d.Framework, Detected: d.PreviewDetection,
			Output: "", Owned: false,
		}
	}
	return m.public(s)
}

func (m *Manager) public(s *session) model.PreviewStatus {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := model.PreviewStatus{
		ProjectID: s.projectID, Status: s.status, Command: s.command, Port: s.port,
		Cwd: s.cwd, Framework: s.framework, Output: s.output.String(), Owned: s.owned,
		Detected: s.detected, StartedAt: s.startedAt, ReadyAt: s.readyAt,
	}
	if s.errText != "" {
		e := s.errText
		out.Error = &e
	}
	if s.proxyPort > 0 {
		pp := s.proxyPort
		path := "/preview/" + s.projectID
		url := fmt.Sprintf("http://localhost:%d/", s.proxyPort)
		out.ProxyPort = &pp
		out.ProxyPath = &path
		out.URL = &url
	}
	return out
}

type StartOptions struct {
	Command string `json:"command"`
	Port    int    `json:"port"`
	Cwd     string `json:"cwd"`
}

func (m *Manager) Start(projectID, projectPath string, opts StartOptions) (model.PreviewStatus, error) {
	m.mu.Lock()
	if existing := m.sessions[projectID]; existing != nil {
		m.mu.Unlock()
		m.Stop(projectID)
		m.mu.Lock()
	}
	d := detect(projectPath)
	cwd := d.Cwd
	if strings.TrimSpace(opts.Cwd) != "" {
		cwd = strings.TrimSpace(strings.ReplaceAll(opts.Cwd, "\\", "/"))
	}
	abs := filepath.Join(projectPath, cwd)
	rel, err := filepath.Rel(projectPath, abs)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		m.mu.Unlock()
		return model.PreviewStatus{}, apperr.BadRequest("cwd must be inside the project")
	}
	if st, err := os.Stat(abs); err != nil || !st.IsDir() {
		m.mu.Unlock()
		return model.PreviewStatus{}, apperr.BadRequest("preview folder not found")
	}
	port := opts.Port
	if port == 0 {
		port = d.Port
	}
	if port < 1024 || port > 65535 {
		m.mu.Unlock()
		return model.PreviewStatus{}, apperr.BadRequest("port must be an integer between 1024 and 65535")
	}
	command := strings.TrimSpace(opts.Command)
	if command == "" {
		command = d.build(port)
	}
	if command == "" {
		m.mu.Unlock()
		return model.PreviewStatus{}, apperr.BadRequest("no preview command was detected; provide a command")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cmd := exec.CommandContext(ctx, "sh", "-lc", command)
	cmd.Dir = abs
	cmd.Env = append(os.Environ(), fmt.Sprintf("PORT=%d", port), fmt.Sprintf("HOST=0.0.0.0"))
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	pipe, err := cmd.StdoutPipe()
	if err != nil {
		cancel()
		m.mu.Unlock()
		return model.PreviewStatus{}, err
	}
	cmd.Stderr = cmd.Stdout
	if err := cmd.Start(); err != nil {
		cancel()
		m.mu.Unlock()
		return model.PreviewStatus{}, apperr.BadRequest("cannot start preview: %v", err)
	}
	now := time.Now().UnixMilli()
	s := &session{
		projectID: projectID, projectPath: projectPath, detected: d.PreviewDetection,
		status: "starting", command: command, port: port, cwd: cwd, framework: d.Framework,
		owned: true, startedAt: &now, cmd: cmd, cancel: cancel,
	}
	m.sessions[projectID] = s
	m.mu.Unlock()

	go func() {
		scanner := bufio.NewScanner(pipe)
		scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)
		for scanner.Scan() {
			line := scanner.Text()
			s.mu.Lock()
			s.output.WriteString(line + "\n")
			if s.output.Len() > outputLimit {
				text := s.output.String()
				s.output.Reset()
				s.output.WriteString(text[len(text)-outputLimit:])
			}
			s.mu.Unlock()
		}
	}()

	go func() {
		deadline := time.Now().Add(45 * time.Second)
		for time.Now().Before(deadline) {
			if portOpen(port) {
				s.mu.Lock()
				if s.status == "starting" {
					s.status = "running"
					ready := time.Now().UnixMilli()
					s.readyAt = &ready
				}
				s.mu.Unlock()
				return
			}
			s.mu.Lock()
			exited := s.status != "starting"
			s.mu.Unlock()
			if exited {
				return
			}
			time.Sleep(400 * time.Millisecond)
		}
		s.mu.Lock()
		if s.status == "starting" {
			s.status = "error"
			s.errText = fmt.Sprintf("Preview did not start listening on port %d within 45s", port)
		}
		s.mu.Unlock()
	}()

	go func() {
		err := cmd.Wait()
		s.mu.Lock()
		if s.status != "stopped" {
			if err != nil {
				s.status = "error"
				if s.errText == "" {
					s.errText = err.Error()
				}
			} else if s.status == "starting" {
				s.status = "error"
				s.errText = "Preview process exited before listening"
			}
		}
		s.mu.Unlock()
	}()

	m.startProxy(s)
	return m.public(s), nil
}

func (m *Manager) Stop(projectID string) model.PreviewStatus {
	m.mu.Lock()
	s := m.sessions[projectID]
	delete(m.sessions, projectID)
	m.mu.Unlock()
	if s == nil {
		return model.PreviewStatus{ProjectID: projectID, Status: "stopped"}
	}
	s.mu.Lock()
	s.status = "stopped"
	cmd, proxy, cancel := s.cmd, s.proxy, s.cancel
	s.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	if cmd != nil && cmd.Process != nil {
		_ = syscall.Kill(-cmd.Process.Pid, syscall.SIGTERM)
		go func(pid int) {
			time.Sleep(2 * time.Second)
			_ = syscall.Kill(-pid, syscall.SIGKILL)
		}(cmd.Process.Pid)
	}
	if proxy != nil {
		ctx, stop := context.WithTimeout(context.Background(), 2*time.Second)
		_ = proxy.Shutdown(ctx)
		stop()
	}
	return m.public(s)
}

func (m *Manager) StopAll() {
	m.mu.Lock()
	ids := make([]string, 0, len(m.sessions))
	for id := range m.sessions {
		ids = append(ids, id)
	}
	m.mu.Unlock()
	for _, id := range ids {
		m.Stop(id)
	}
}

func (m *Manager) Session(id string) (*session, int, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	s := m.sessions[id]
	if s == nil {
		return nil, 0, false
	}
	return s, s.port, true
}

func (m *Manager) startProxy(s *session) {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		s.mu.Lock()
		s.errText = "Preview proxy failed: " + err.Error()
		s.mu.Unlock()
		return
	}
	port := listener.Addr().(*net.TCPAddr).Port
	proxy := &http.Server{Handler: &proxyHandler{manager: m, defaultID: s.projectID}}
	go func() { _ = proxy.Serve(listener) }()
	s.mu.Lock()
	s.proxy = proxy
	s.proxyPort = port
	s.mu.Unlock()
}

type proxyHandler struct {
	manager   *Manager
	defaultID string
}

var (
	tagAttrRE    = regexp.MustCompile(`(?i)((?:src|href|action|poster)\s*=\s*["'])/([^/])`)
	cssURLRE     = regexp.MustCompile(`url\((['"]?)/([^/])`)
	baseTagRE    = regexp.MustCompile(`(?i)<base\s[^>]*>`)
	headOpenRE   = regexp.MustCompile(`(?is)<head(?:\s[^>]*)?>`)
	htmlOpenRE   = regexp.MustCompile(`(?is)<html(?:\s[^>]*)?>`)
	doctypeTagRE = regexp.MustCompile(`(?is)<!doctype[^>]*>`)
)

const pickerScriptPath = "/__ks-preview-picker.js"

//go:embed picker.js
var pickerScript []byte

func (h *proxyHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	path := r.URL.Path
	projectID := h.defaultID
	if strings.HasPrefix(path, "/preview/") {
		rest := strings.TrimPrefix(path, "/preview/")
		if slash := strings.Index(rest, "/"); slash >= 0 {
			projectID, rest = rest[:slash], rest[slash:]
		} else {
			projectID, rest = rest, "/"
		}
		path = rest
	}
	if path == pickerScriptPath {
		w.Header().Set("Content-Type", "application/javascript; charset=utf-8")
		w.Header().Set("Cache-Control", "no-store")
		_, _ = w.Write(pickerScript)
		return
	}
	s, targetPort, ok := h.manager.Session(projectID)
	if !ok {
		http.Error(w, "preview is not running", http.StatusBadGateway)
		return
	}
	target, _ := url.Parse(fmt.Sprintf("http://127.0.0.1:%d", targetPort))
	prefix := "/preview/" + s.projectID
	proxy := httputil.NewSingleHostReverseProxy(target)
	origDirector := proxy.Director
	proxy.Director = func(req *http.Request) {
		origDirector(req)
		req.URL.Path = path
		req.URL.RawQuery = r.URL.RawQuery
		req.Host = fmt.Sprintf("127.0.0.1:%d", targetPort)
		req.Header.Set("X-Forwarded-Prefix", prefix)
		// Let Go negotiate and transparently decompress gzip so HTML/CSS
		// rewriting and picker script injection always see plain text.
		req.Header.Del("Accept-Encoding")
	}
	proxy.ModifyResponse = func(resp *http.Response) error {
		if loc := resp.Header.Get("Location"); strings.HasPrefix(loc, "/") && !strings.HasPrefix(loc, "//") {
			resp.Header.Set("Location", prefix+loc)
		}
		for _, cookie := range resp.Header.Values("Set-Cookie") {
			_ = cookie
		}
		resp.Header.Del("Set-Cookie")
		contentType := resp.Header.Get("Content-Type")
		if strings.Contains(contentType, "text/html") || strings.Contains(contentType, "text/css") {
			body, err := io.ReadAll(io.LimitReader(resp.Body, 8*1024*1024))
			resp.Body.Close()
			if err != nil {
				return err
			}
			text := string(body)
			if strings.Contains(contentType, "text/html") {
				text = rewriteHTML(text, prefix)
			} else {
				text = rewriteCSS(text, prefix)
			}
			resp.Body = io.NopCloser(bytes.NewReader([]byte(text)))
			resp.ContentLength = int64(len(text))
			resp.Header.Set("Content-Length", strconv.Itoa(len(text)))
		}
		return nil
	}
	proxy.ServeHTTP(w, r)
}

func rewriteHTML(html, prefix string) string {
	html = baseTagRE.ReplaceAllString(html, "")
	html = tagAttrRE.ReplaceAllString(html, "${1}"+prefix+"/${2}")
	html = cssURLRE.ReplaceAllString(html, "url(${1}"+prefix+"/${2}")
	inject := `<base href="` + prefix + `/"><script>(function(){var p="` + prefix + `";var f=window.fetch;window.fetch=function(u,o){if(typeof u==="string"&&u.charAt(0)==="/"&&u.indexOf(p+"/")!==0)u=p+u;return f.call(this,u,o)};var W=window.WebSocket;window.WebSocket=function(u,o){if(typeof u==="string"&&u.charAt(0)==="/")u=(location.protocol==="https:"?"wss:":"ws:")+"//"+location.host+p+u;return new W(u,o)};window.WebSocket.prototype=W.prototype})()</script>` +
		`<script src="` + prefix + pickerScriptPath + `" data-ks-prefix="` + prefix + `" defer></script>`
	if loc := headOpenRE.FindStringIndex(html); loc != nil {
		return html[:loc[1]] + inject + html[loc[1]:]
	}
	if loc := htmlOpenRE.FindStringIndex(html); loc != nil {
		return html[:loc[1]] + inject + html[loc[1]:]
	}
	if loc := doctypeTagRE.FindStringIndex(html); loc != nil {
		return html[:loc[1]] + inject + html[loc[1]:]
	}
	return inject + html
}

func rewriteCSS(css, prefix string) string {
	return cssURLRE.ReplaceAllString(css, "url(${1}"+prefix+"/${2}")
}

func runInstall() {}

func portOpen(port int) bool {
	conn, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", port), 500*time.Millisecond)
	if err != nil {
		return false
	}
	conn.Close()
	return true
}

func readJSON(file string) map[string]any {
	data, err := os.ReadFile(file)
	if err != nil {
		return nil
	}
	var out map[string]any
	if json.Unmarshal(data, &out) != nil {
		return nil
	}
	return out
}

func stringMap(v any) map[string]string {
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

func depsOf(pkg map[string]any) []string {
	out := []string{}
	for _, key := range []string{"dependencies", "devDependencies"} {
		for dep := range stringMap(pkg[key]) {
			out = append(out, dep)
		}
	}
	return out
}

func findFramework(deps []string) *framework {
	for i := range frameworks {
		for _, dep := range deps {
			if dep == frameworks[i].dependency {
				return &frameworks[i]
			}
		}
	}
	return nil
}

func packageManager(cwd string) string {
	for _, item := range []struct{ file, name string }{
		{"pnpm-lock.yaml", "pnpm"}, {"yarn.lock", "yarn"}, {"bun.lockb", "bun"}, {"bun.lock", "bun"},
	} {
		if fileExists(filepath.Join(cwd, item.file)) {
			return item.name
		}
	}
	return "npm"
}

func scriptPort(script string) int {
	re := regexp.MustCompile(`(?:--port[=\s]+|-p[=\s]+|PORT=)(\d{2,5})`)
	match := re.FindStringSubmatch(script)
	if len(match) < 2 {
		return 0
	}
	port, _ := strconv.Atoi(match[1])
	if port >= 1024 && port <= 65535 {
		return port
	}
	return 0
}

func runCommand(pm, script string, args []string) string {
	if pm == "yarn" {
		if len(args) > 0 {
			return "yarn " + script + " " + strings.Join(args, " ")
		}
		return "yarn " + script
	}
	command := pm + " run " + script
	if len(args) > 0 {
		command += " -- " + strings.Join(args, " ")
	}
	return command
}

func displayDir(rel string) string {
	if rel == "" {
		return "the project root"
	}
	return rel
}

func fileExists(file string) bool {
	st, err := os.Stat(file)
	return err == nil && !st.IsDir()
}

func (m *Manager) Proxy() http.Handler {
	return &proxyHandler{manager: m}
}
