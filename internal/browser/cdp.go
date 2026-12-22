package browser

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/gorilla/websocket"
)

// cdpClient is a small, dependency-light Chrome DevTools Protocol client. It
// speaks the flattened-session protocol over the browser websocket, so one
// connection controls the browser and every attached tab.
type cdpClient struct {
	ws      *websocket.Conn
	writeMu sync.Mutex

	mu      sync.Mutex
	pending map[int64]chan cdpResponse
	nextID  atomic.Int64
	closed  bool

	onEvent func(method, sessionID string, params json.RawMessage)
}

type cdpResponse struct {
	ID     int64           `json:"id"`
	Result json.RawMessage `json:"result"`
	Error  *cdpError       `json:"error"`
}

type cdpError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
	Data    string `json:"data,omitempty"`
}

func (e *cdpError) Error() string {
	if e == nil {
		return ""
	}
	if e.Data != "" {
		return fmt.Sprintf("CDP error %d: %s (%s)", e.Code, e.Message, e.Data)
	}
	return fmt.Sprintf("CDP error %d: %s", e.Code, e.Message)
}

type cdpMessage struct {
	ID        int64           `json:"id,omitempty"`
	Method    string          `json:"method,omitempty"`
	Params    json.RawMessage `json:"params,omitempty"`
	Result    json.RawMessage `json:"result,omitempty"`
	Error     *cdpError       `json:"error,omitempty"`
	SessionID string          `json:"sessionId,omitempty"`
}

func dialCDP(ctx context.Context, wsURL string, onEvent func(method, sessionID string, params json.RawMessage)) (*cdpClient, error) {
	dialer := *websocket.DefaultDialer
	dialer.HandshakeTimeout = 15 * time.Second
	dialer.ReadBufferSize = 4 << 20
	dialer.WriteBufferSize = 1 << 20
	ws, _, err := dialer.DialContext(ctx, wsURL, nil)
	if err != nil {
		return nil, fmt.Errorf("connect to Chromium DevTools: %w", err)
	}
	ws.SetReadLimit(64 << 20)
	client := &cdpClient{
		ws:      ws,
		pending: map[int64]chan cdpResponse{},
		onEvent: onEvent,
	}
	go client.readLoop()
	return client, nil
}

func (c *cdpClient) readLoop() {
	for {
		_, data, err := c.ws.ReadMessage()
		if err != nil {
			c.failAll(err)
			return
		}
		var msg cdpMessage
		if err := json.Unmarshal(data, &msg); err != nil {
			continue
		}
		if msg.ID != 0 {
			c.mu.Lock()
			ch := c.pending[msg.ID]
			if ch != nil {
				delete(c.pending, msg.ID)
			}
			c.mu.Unlock()
			if ch != nil {
				ch <- cdpResponse{ID: msg.ID, Result: msg.Result, Error: msg.Error}
			}
			continue
		}
		if msg.Method != "" && c.onEvent != nil {
			c.onEvent(msg.Method, msg.SessionID, msg.Params)
		}
	}
}

func (c *cdpClient) failAll(err error) {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return
	}
	c.closed = true
	pending := c.pending
	c.pending = map[int64]chan cdpResponse{}
	c.mu.Unlock()
	for _, ch := range pending {
		select {
		case ch <- cdpResponse{Error: &cdpError{Code: -1, Message: "DevTools connection closed: " + err.Error()}}:
		default:
		}
	}
}

func (c *cdpClient) close() {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return
	}
	c.closed = true
	c.mu.Unlock()
	_ = c.ws.Close()
}

func (c *cdpClient) call(ctx context.Context, method, sessionID string, params any, out any) error {
	if ctx == nil {
		ctx = context.Background()
	}
	id := c.nextID.Add(1)
	payload := map[string]any{"id": id, "method": method}
	if sessionID != "" {
		payload["sessionId"] = sessionID
	}
	if params != nil {
		payload["params"] = params
	}
	data, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	ch := make(chan cdpResponse, 1)
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()
		return errors.New("browser DevTools connection is closed")
	}
	c.pending[id] = ch
	c.mu.Unlock()

	c.writeMu.Lock()
	_ = c.ws.SetWriteDeadline(time.Now().Add(30 * time.Second))
	err = c.ws.WriteMessage(websocket.TextMessage, data)
	c.writeMu.Unlock()
	if err != nil {
		c.mu.Lock()
		delete(c.pending, id)
		c.mu.Unlock()
		return fmt.Errorf("send %s: %w", method, err)
	}

	select {
	case <-ctx.Done():
		c.mu.Lock()
		delete(c.pending, id)
		c.mu.Unlock()
		return fmt.Errorf("%s: %w", method, ctx.Err())
	case resp := <-ch:
		if resp.Error != nil {
			return resp.Error
		}
		if out != nil && len(resp.Result) > 0 {
			if err := json.Unmarshal(resp.Result, out); err != nil {
				return fmt.Errorf("decode %s response: %w", method, err)
			}
		}
		return nil
	}
}

// ---------------------------------------------------------------------------
// Chromium discovery and process launch
// ---------------------------------------------------------------------------

var devtoolsURLRE = regexp.MustCompile(`DevTools listening on (ws://[^\s]+)`)

func chromiumCandidates(configured string) []string {
	var out []string
	add := func(value string) {
		value = strings.TrimSpace(value)
		if value == "" {
			return
		}
		for _, existing := range out {
			if existing == value {
				return
			}
		}
		out = append(out, value)
	}
	add(configured)
	add(os.Getenv("KS_BROWSER_BIN"))
	add("chromium")
	add("chromium-browser")
	add("google-chrome")
	add("google-chrome-stable")
	add("chrome")
	add("microsoft-edge")
	add("microsoft-edge-stable")
	add("brave-browser")
	if runtime.GOOS == "darwin" {
		add("/Applications/Google Chrome.app/Contents/MacOS/Google Chrome")
		add("/Applications/Chromium.app/Contents/MacOS/Chromium")
		add("/Applications/Microsoft Edge.app/Contents/MacOS/Microsoft Edge")
	}
	if runtime.GOOS == "windows" {
		add(`C:\Program Files\Google\Chrome\Application\chrome.exe`)
		add(`C:\Program Files (x86)\Google\Chrome\Application\chrome.exe`)
		add(`C:\Program Files (x86)\Microsoft\Edge\Application\msedge.exe`)
	}
	add("/usr/bin/chromium")
	add("/usr/bin/chromium-browser")
	add("/usr/bin/google-chrome")
	add("/usr/bin/google-chrome-stable")
	add("/snap/bin/chromium")
	return out
}

func findChromium(configured string) (string, error) {
	for _, candidate := range chromiumCandidates(configured) {
		if strings.ContainsRune(candidate, filepath.Separator) || strings.Contains(candidate, "/") {
			if st, err := os.Stat(candidate); err == nil && !st.IsDir() {
				return candidate, nil
			}
			continue
		}
		if path, err := exec.LookPath(candidate); err == nil {
			return path, nil
		}
	}
	return "", errors.New("no Chromium/Chrome executable found. Install Chromium or Google Chrome, or set KS_BROWSER_BIN to the browser executable path")
}

func needsNoSandbox() bool {
	if strings.EqualFold(strings.TrimSpace(os.Getenv("KS_BROWSER_NO_SANDBOX")), "0") ||
		strings.EqualFold(strings.TrimSpace(os.Getenv("KS_BROWSER_NO_SANDBOX")), "false") {
		return false
	}
	if os.Geteuid() == 0 {
		return true
	}
	if _, err := os.Stat("/.dockerenv"); err == nil {
		return true
	}
	if _, err := os.Stat("/run/.containerenv"); err == nil {
		return true
	}
	return strings.EqualFold(strings.TrimSpace(os.Getenv("KS_BROWSER_NO_SANDBOX")), "1")
}

// uaPlatform returns the navigator.platform value matching the host OS so
// client-hints platform does not contradict the UA string on macOS/Windows.
func uaPlatform() string {
	switch runtime.GOOS {
	case "darwin":
		return "MacIntel"
	case "windows":
		return "Win32"
	default:
		return "Linux x86_64"
	}
}

func defaultUserAgent(version string) string {
	platform := "X11; Linux x86_64"
	switch runtime.GOOS {
	case "darwin":
		platform = "Macintosh; Intel Mac OS X 10_15_7"
	case "windows":
		platform = "Windows NT 10.0; Win64; x64"
	}
	ver := "131.0.0.0"
	if match := regexp.MustCompile(`Chrome/([0-9]+(?:\.[0-9]+)*)`).FindStringSubmatch(version); len(match) == 2 {
		ver = match[1]
	}
	return fmt.Sprintf("Mozilla/5.0 (%s) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/%s Safari/537.36", platform, ver)
}

type processLog struct {
	mu    sync.Mutex
	lines []string
	limit int
}

func (p *processLog) add(line string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.limit <= 0 {
		p.limit = 120
	}
	p.lines = append(p.lines, line)
	if len(p.lines) > p.limit {
		p.lines = p.lines[len(p.lines)-p.limit:]
	}
}

func (p *processLog) tail(n int) string {
	p.mu.Lock()
	defer p.mu.Unlock()
	if n <= 0 || n > len(p.lines) {
		n = len(p.lines)
	}
	return strings.Join(p.lines[len(p.lines)-n:], "\n")
}

type launchEarlyExitError struct {
	waitErr error
	log     *processLog
}

func (e *launchEarlyExitError) Error() string {
	return fmt.Sprintf("Chromium exited before DevTools was ready: %v\n%s", e.waitErr, lastLines(e.log.diagnostic(), 12))
}

func (p *processLog) contains(substr string) bool {
	if p == nil {
		return false
	}
	needle := strings.ToLower(substr)
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, line := range p.lines {
		if strings.Contains(strings.ToLower(line), needle) {
			return true
		}
	}
	return false
}

// diagnostic returns the most relevant startup failure lines (fatal/sandbox
// errors) plus the tail of the log so errors stay concise but actionable.
func (p *processLog) diagnostic() string {
	if p == nil {
		return ""
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	var picked []string
	for _, line := range p.lines {
		lower := strings.ToLower(line)
		if strings.Contains(lower, "fatal") || strings.Contains(lower, "sandbox") || strings.Contains(lower, "missing") || strings.Contains(lower, "error:") {
			if len(picked) < 12 {
				picked = append(picked, line)
			}
		}
	}
	tailStart := len(p.lines) - 6
	if tailStart < 0 {
		tailStart = 0
	}
	if len(picked) > 0 {
		picked = append(picked, "...")
	}
	picked = append(picked, p.lines[tailStart:]...)
	return strings.Join(picked, "\n")
}

func isSandboxFailure(err error) bool {
	var early *launchEarlyExitError
	if errors.As(err, &early) {
		return early.log.contains("sandbox") || early.log.contains("zygote_host")
	}
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "no usable sandbox") || strings.Contains(msg, "suid sandbox")
}

func (m *Manager) launchProcess(ctx context.Context) error {
	executable, err := findChromium(m.cfg.BrowserBin)
	if err != nil {
		return err
	}
	profileDir := strings.TrimSpace(m.cfg.BrowserProfileDir)
	if profileDir == "" {
		profileDir = filepath.Join(m.cfg.ConfigDir, "browser", "profile")
	}
	if err := os.MkdirAll(profileDir, 0o700); err != nil {
		return fmt.Errorf("create browser profile directory: %w", err)
	}
	m.mu.Lock()
	noSandbox := m.noSandbox
	m.mu.Unlock()
	if needsNoSandbox() {
		noSandbox = true
	}
	err = m.launchAttempt(ctx, executable, profileDir, m.launchHeadless, noSandbox)
	if err == nil {
		return nil
	}
	// Some containers/systems disable unprivileged user namespaces so Chromium
	// aborts before DevTools starts. Retry once with --no-sandbox and remember
	// that choice for subsequent launches.
	if !noSandbox && isSandboxFailure(err) {
		if retryErr := m.launchAttempt(ctx, executable, profileDir, m.launchHeadless, true); retryErr == nil {
			m.mu.Lock()
			m.noSandbox = true
			m.mu.Unlock()
			return nil
		} else {
			return retryErr
		}
	}
	return err
}

func (m *Manager) launchAttempt(ctx context.Context, executable, profileDir string, headless, noSandbox bool) error {
	args := []string{
		"--remote-debugging-port=0",
		"--user-data-dir=" + profileDir,
		"--no-first-run",
		"--no-default-browser-check",
		"--disable-background-timer-throttling",
		"--disable-backgrounding-occluded-windows",
		"--disable-renderer-backgrounding",
		"--disable-dev-shm-usage",
		"--disable-gpu",
		"--disable-features=Translate,MediaRouter",
		"--remote-allow-origins=*",
		"--window-size=1440,900",
		"--lang=en-US",
		"--password-store=basic",
		"--use-mock-keychain",
	}
	if headless {
		args = append(args, "--headless=new", "--hide-scrollbars")
	}
	if noSandbox {
		args = append(args, "--no-sandbox")
	}
	args = append(args, "about:blank")

	cmd := exec.Command(executable, args...)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		return fmt.Errorf("attach browser stderr: %w", err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return fmt.Errorf("attach browser stdout: %w", err)
	}
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("launch Chromium: %w", err)
	}

	log := &processLog{limit: 400}
	wsChan := make(chan string, 1)
	done := make(chan error, 1)
	var scanWG sync.WaitGroup
	scanWG.Add(2)
	scan := func(reader io.Reader) {
		defer scanWG.Done()
		scanner := bufio.NewScanner(reader)
		scanner.Buffer(make([]byte, 0, 16*1024), 1<<20)
		for scanner.Scan() {
			line := scanner.Text()
			log.add(line)
			if match := devtoolsURLRE.FindStringSubmatch(line); len(match) == 2 {
				select {
				case wsChan <- match[1]:
				default:
				}
			}
		}
	}
	go scan(stderr)
	go scan(stdout)
	go func() {
		// Wait for the pipe readers to drain so logs and the DevTools URL are
		// not lost to a Wait-induced pipe close.
		scanWG.Wait()
		done <- cmd.Wait()
	}()

	launchCtx, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	var wsURL string
	select {
	case wsURL = <-wsChan:
	case err := <-done:
		return &launchEarlyExitError{waitErr: err, log: log}
	case <-launchCtx.Done():
		killProcessGroup(cmd)
		select {
		case <-done:
		case <-time.After(3 * time.Second):
		}
		return fmt.Errorf("Chromium did not expose DevTools in time: %s", lastLines(log.diagnostic(), 12))
	}

	m.mu.Lock()
	m.executable = executable
	m.profileDir = profileDir
	m.pid = cmd.Process.Pid
	m.proc = cmd
	m.procDone = done
	m.procLog = log
	m.mu.Unlock()

	client, err := dialCDP(ctx, wsURL, m.handleEvent)
	if err != nil {
		killProcessGroup(cmd)
		select {
		case <-done:
		case <-time.After(3 * time.Second):
		}
		m.mu.Lock()
		if m.proc == cmd {
			m.executable = ""
			m.pid = 0
			m.proc = nil
			m.procDone = nil
			m.procLog = nil
		}
		m.mu.Unlock()
		return err
	}
	m.mu.Lock()
	m.conn = client
	m.mu.Unlock()

	var version struct {
		Browser         string `json:"browser"`
		ProtocolVersion string `json:"protocolVersion"`
		Product         string `json:"product"`
		Revision        string `json:"revision"`
		UserAgent       string `json:"userAgent"`
		JSVersion       string `json:"jsVersion"`
	}
	if err := client.call(ctx, "Browser.getVersion", "", nil, &version); err == nil {
		m.mu.Lock()
		m.browserInfo = BrowserInfo{
			Browser:         version.Browser,
			Product:         version.Product,
			ProtocolVersion: version.ProtocolVersion,
			Revision:        version.Revision,
			JSVersion:       version.JSVersion,
		}
		m.defaultUA = defaultUserAgent(version.Product)
		if strings.TrimSpace(m.userAgent) == "" {
			m.userAgent = m.defaultUA
		}
		m.mu.Unlock()
	}
	// Enable browser-wide download events. Downloads are saved into a
	// controlled directory per tool call; this default stays inside config.
	downloadRoot := strings.TrimSpace(m.cfg.BrowserDownloadRoot)
	if downloadRoot == "" {
		downloadRoot = filepath.Join(m.cfg.ConfigDir, "browser", "downloads")
	}
	_ = os.MkdirAll(downloadRoot, 0o700)
	_ = client.call(ctx, "Browser.setDownloadBehavior", "", map[string]any{
		"behavior":      "allow",
		"downloadPath":  downloadRoot,
		"eventsEnabled": true,
	}, nil)
	return nil
}

func lastLines(text string, n int) string {
	lines := strings.Split(strings.TrimSpace(text), "\n")
	if n > 0 && len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return strings.Join(lines, "\n")
}

func killProcessGroup(cmd *exec.Cmd) {
	if cmd == nil || cmd.Process == nil {
		return
	}
	pid := cmd.Process.Pid
	_ = syscall.Kill(-pid, syscall.SIGTERM)
	_ = syscall.Kill(pid, syscall.SIGTERM)
	go func() {
		time.Sleep(3 * time.Second)
		_ = syscall.Kill(-pid, syscall.SIGKILL)
		_ = syscall.Kill(pid, syscall.SIGKILL)
	}()
}
