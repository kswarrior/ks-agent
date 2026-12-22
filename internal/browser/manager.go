package browser

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"

	"ks-agent/internal/config"
)

type BrowserInfo struct {
	Browser         string `json:"browser"`
	Product         string `json:"product"`
	ProtocolVersion string `json:"protocolVersion"`
	Revision        string `json:"revision"`
	JSVersion       string `json:"jsVersion"`
}

type Viewport struct {
	Width             int     `json:"width"`
	Height            int     `json:"height"`
	DeviceScaleFactor float64 `json:"deviceScaleFactor"`
	Mobile            bool    `json:"mobile"`
}

type HistoryEntry struct {
	URL       string `json:"url"`
	Title     string `json:"title,omitempty"`
	Action    string `json:"action"`
	Timestamp int64  `json:"timestamp"`
}

type ConsoleEntry struct {
	Type      string `json:"type"`
	Text      string `json:"text"`
	URL       string `json:"url,omitempty"`
	Line      int    `json:"line,omitempty"`
	Timestamp int64  `json:"timestamp"`
}

type PageError struct {
	Message   string `json:"message"`
	URL       string `json:"url,omitempty"`
	Line      int    `json:"line,omitempty"`
	Column    int    `json:"column,omitempty"`
	Stack     string `json:"stack,omitempty"`
	Timestamp int64  `json:"timestamp"`
}

type NetworkRequest struct {
	ID                string  `json:"id"`
	URL               string  `json:"url"`
	Method            string  `json:"method"`
	ResourceType      string  `json:"resourceType,omitempty"`
	Status            int     `json:"status,omitempty"`
	StatusText        string  `json:"statusText,omitempty"`
	MimeType          string  `json:"mimeType,omitempty"`
	Failed            bool    `json:"failed,omitempty"`
	ErrorText         string  `json:"errorText,omitempty"`
	StartedAt         int64   `json:"startedAt"`
	FinishedAt        int64   `json:"finishedAt,omitempty"`
	DurationMS        int64   `json:"durationMs,omitempty"`
	EncodedDataLength float64 `json:"encodedDataLength,omitempty"`
}

type DialogInfo struct {
	Type          string `json:"type"`
	Message       string `json:"message"`
	DefaultPrompt string `json:"defaultPrompt,omitempty"`
	URL           string `json:"url,omitempty"`
	OpenedAt      int64  `json:"openedAt"`
}

type Download struct {
	ID                string `json:"id"`
	URL               string `json:"url"`
	SuggestedFilename string `json:"suggestedFilename"`
	Path              string `json:"path,omitempty"`
	State             string `json:"state"`
	ReceivedBytes     int64  `json:"receivedBytes"`
	TotalBytes        int64  `json:"totalBytes"`
	StartedAt         int64  `json:"startedAt"`
	CompletedAt       int64  `json:"completedAt,omitempty"`
	Error             string `json:"error,omitempty"`
}

type Verification struct {
	Detected   bool     `json:"detected"`
	Type       string   `json:"type,omitempty"`
	URL        string   `json:"url,omitempty"`
	Title      string   `json:"title,omitempty"`
	Message    string   `json:"message,omitempty"`
	Reasons    []string `json:"reasons,omitempty"`
	DetectedAt int64    `json:"detectedAt,omitempty"`
}

type SearchResult struct {
	Rank        int    `json:"rank"`
	Title       string `json:"title"`
	URL         string `json:"url"`
	DisplayURL  string `json:"displayUrl,omitempty"`
	Snippet     string `json:"snippet,omitempty"`
	Source      string `json:"source,omitempty"`
	PublishedAt string `json:"publishedAt,omitempty"`
}

type SearchState struct {
	Engine      string         `json:"engine"`
	Query       string         `json:"query"`
	URL         string         `json:"url"`
	Page        int            `json:"page"`
	Results     []SearchResult `json:"results"`
	HasNextPage bool           `json:"hasNextPage"`
	NextURL     string         `json:"nextPageUrl,omitempty"`
	PrevURL     string         `json:"prevPageUrl,omitempty"`
	UpdatedAt   int64          `json:"updatedAt"`
}

type tab struct {
	id         string
	sessionID  string
	createdAt  time.Time
	openerID   string
	windowID   int64
	mu         sync.Mutex
	url        string
	title      string
	closing    bool
	history    []HistoryEntry
	console    []ConsoleEntry
	errors     []PageError
	network    map[string]*NetworkRequest
	networkSeq []string
	dialog     *DialogInfo
	navSeq     int64
	loadAt     int64
	search     *SearchState
	lastActive time.Time
	lastNetAt  int64
	lastStatus int
	crashed    string
}

func (t *tab) setLocation(url, title string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if url != "" {
		t.url = url
	}
	if title != "" {
		t.title = title
	}
}

func (t *tab) snapshotLocation() (string, string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.url, t.title
}

func (t *tab) appendHistory(entry HistoryEntry) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.history = append(t.history, entry)
	if len(t.history) > 300 {
		t.history = t.history[len(t.history)-300:]
	}
}

func (t *tab) pendingDialog() *DialogInfo {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.dialog == nil {
		return nil
	}
	copied := *t.dialog
	return &copied
}

func (t *tab) clearDialog() {
	t.mu.Lock()
	t.dialog = nil
	t.mu.Unlock()
}

type Manager struct {
	cfg *config.Config

	opMu   sync.Mutex
	tabsMu sync.Mutex

	mu          sync.Mutex
	conn        *cdpClient
	proc        *exec.Cmd
	procDone    chan error
	procLog     *processLog
	pid         int
	executable  string
	profileDir  string
	startedAt   time.Time
	closed      bool
	lastActive  time.Time
	launching   bool
	idleStop    chan struct{}
	idleStopped chan struct{}

	tabs      []*tab
	tabsByID  map[string]*tab
	bySession map[string]*tab
	activeID  string

	viewport  Viewport
	userAgent string
	defaultUA string
	zoom      float64

	launchHeadless bool
	noSandbox      bool
	browserInfo    BrowserInfo

	downloads      map[string]*Download
	downloadOrder  []string
	lastDownloadID string

	verification    *Verification
	verificationTab string
	// verificationTabs tracks pending challenges per tab so a challenge on
	// one tab never overwrites (and unguards) a challenge on another.
	verificationTabs map[string]*Verification

	// lastProjectRoot remembers the most recent tool-call project root so
	// browser_restart can restore file:// tabs (which require a root).
	lastProjectRoot string
}

func New(cfg *config.Config) *Manager {
	if cfg == nil {
		cfg = &config.Config{}
	}
	headless := cfg.BrowserHeadless
	if cfg.BrowserProfileDir == "" && cfg.BrowserIdleTimeout == 0 && cfg.BrowserDownloadRoot == "" {
		// A zero-value config in tests should still behave like the default.
		headless = true
	}
	// The kill switch is env-authoritative at this layer: KS_BROWSER_ENABLED
	// (the only way config.FromEnv produces false) disables the browser,
	// while zero-value/hand-built configs default to enabled instead of
	// silently disabling every tool (bool zero value is false).
	switch strings.ToLower(strings.TrimSpace(os.Getenv("KS_BROWSER_ENABLED"))) {
	case "0", "false", "no", "off":
		cfg.BrowserEnabled = false
	default:
		cfg.BrowserEnabled = true
	}
	if headless {
		if env := strings.ToLower(strings.TrimSpace(os.Getenv("KS_BROWSER_HEADLESS"))); env == "0" || env == "false" || env == "off" {
			headless = false
		}
	}
	m := &Manager{
		cfg:            cfg,
		tabsByID:       map[string]*tab{},
		bySession:      map[string]*tab{},
		downloads:      map[string]*Download{},
		launchHeadless: headless,
		viewport:       Viewport{Width: 1440, Height: 900, DeviceScaleFactor: 1},
		zoom:           1.0,
	}
	return m
}

func (m *Manager) Close() {
	m.opMu.Lock()
	defer m.opMu.Unlock()
	m.closed = true
	m.closeLocked()
}

func (m *Manager) closeLocked() {
	m.mu.Lock()
	stop := m.idleStop
	m.idleStop = nil
	conn := m.conn
	proc := m.proc
	done := m.procDone
	m.conn = nil
	m.proc = nil
	m.procDone = nil
	m.pid = 0
	m.tabs = nil
	m.tabsByID = map[string]*tab{}
	m.bySession = map[string]*tab{}
	m.activeID = ""
	m.verification = nil
	m.verificationTab = ""
	m.downloads = map[string]*Download{}
	m.downloadOrder = nil
	m.lastDownloadID = ""
	m.mu.Unlock()
	if stop != nil {
		close(stop)
	}
	if conn != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		_ = conn.call(ctx, "Browser.close", "", nil, nil)
		cancel()
		conn.close()
	}
	if proc != nil {
		killProcessGroup(proc)
		if done != nil {
			select {
			case <-done:
			case <-time.After(5 * time.Second):
			}
		}
	}
}

func (m *Manager) running() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.conn != nil
}

func (m *Manager) ensureStarted(ctx context.Context) error {
	m.mu.Lock()
	if m.conn != nil {
		m.lastActive = time.Now()
		m.mu.Unlock()
		return nil
	}
	m.mu.Unlock()

	m.opMu.Lock()
	defer m.opMu.Unlock()

	m.mu.Lock()
	if m.conn != nil {
		m.lastActive = time.Now()
		m.mu.Unlock()
		return nil
	}
	m.launching = true
	m.closed = false
	m.mu.Unlock()
	defer func() {
		m.mu.Lock()
		m.launching = false
		m.mu.Unlock()
	}()

	if err := m.launchProcess(ctx); err != nil {
		return err
	}
	m.mu.Lock()
	m.startedAt = time.Now()
	m.lastActive = time.Now()
	m.verification = nil
	m.verificationTab = ""
	stop := make(chan struct{})
	m.idleStop = stop
	m.mu.Unlock()

	if err := m.refreshTabsLocked(ctx); err != nil {
		m.closeLocked()
		return err
	}
	if m.activeTabLocked() == nil {
		if _, err := m.createTabLocked(ctx, "about:blank", true, false); err != nil {
			m.closeLocked()
			return err
		}
	}
	go m.reaperLoop(stop)
	return nil
}

func (m *Manager) reaperLoop(stop <-chan struct{}) {
	timeout := m.cfg.BrowserIdleTimeout
	if timeout <= 0 {
		timeout = 1800
	}
	ticker := time.NewTicker(15 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-stop:
			return
		case <-ticker.C:
			m.mu.Lock()
			last := m.lastActive
			conn := m.conn
			m.mu.Unlock()
			if conn == nil || time.Since(last) < time.Duration(timeout)*time.Second {
				continue
			}
			if m.opMu.TryLock() {
				m.mu.Lock()
				stillIdle := m.conn != nil && time.Since(m.lastActive) >= time.Duration(timeout)*time.Second
				m.mu.Unlock()
				if stillIdle {
					m.closeLocked()
				}
				m.opMu.Unlock()
				return
			}
		}
	}
}

// ---------------------------------------------------------------------------
// CDP helpers
// ---------------------------------------------------------------------------

func (m *Manager) browserCall(ctx context.Context, method string, params any, out any) error {
	m.mu.Lock()
	conn := m.conn
	m.mu.Unlock()
	if conn == nil {
		return errors.New("browser is not running; call browser_launch first")
	}
	return conn.call(ctx, method, "", params, out)
}

func (m *Manager) tabCall(ctx context.Context, t *tab, method string, params any, out any) error {
	m.mu.Lock()
	conn := m.conn
	m.mu.Unlock()
	if conn == nil {
		return errors.New("browser is not running; call browser_launch first")
	}
	if t == nil || t.sessionID == "" {
		return errors.New("no active page")
	}
	return conn.call(ctx, method, t.sessionID, params, out)
}

func (m *Manager) activeTabLocked() *tab {
	if m.activeID != "" {
		if t := m.tabsByID[m.activeID]; t != nil && !t.closing {
			return t
		}
	}
	for i := len(m.tabs) - 1; i >= 0; i-- {
		if m.tabs[i] != nil && !m.tabs[i].closing {
			m.activeID = m.tabs[i].id
			return m.tabs[i]
		}
	}
	return nil
}

func (m *Manager) activeTab() *tab {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.activeTabLocked()
}

func (m *Manager) ensureTab(ctx context.Context) (*tab, error) {
	m.mu.Lock()
	t := m.activeTabLocked()
	m.mu.Unlock()
	if t != nil {
		return t, nil
	}
	return m.createTabLocked(ctx, "about:blank", true, false)
}

type targetInfo struct {
	TargetID         string `json:"targetId"`
	Type             string `json:"type"`
	Title            string `json:"title"`
	URL              string `json:"url"`
	Attached         bool   `json:"attached"`
	OpenerID         string `json:"openerId"`
	BrowserContextID string `json:"browserContextId"`
}

func (m *Manager) refreshTabsLocked(ctx context.Context) error {
	m.tabsMu.Lock()
	defer m.tabsMu.Unlock()
	var result struct {
		TargetInfos []targetInfo `json:"targetInfos"`
	}
	if err := m.browserCall(ctx, "Target.getTargets", nil, &result); err != nil {
		return err
	}
	m.mu.Lock()
	existing := map[string]bool{}
	for _, t := range m.tabs {
		existing[t.id] = true
	}
	known := map[string]bool{}
	var toAttach []targetInfo
	for _, info := range result.TargetInfos {
		if info.Type != "page" {
			continue
		}
		known[info.TargetID] = true
		if existing[info.TargetID] {
			if t := m.tabsByID[info.TargetID]; t != nil {
				if info.URL != "" && info.URL != "about:blank" {
					t.setLocation(info.URL, info.Title)
				}
			}
			continue
		}
		toAttach = append(toAttach, info)
	}
	var removed []*tab
	for _, t := range m.tabs {
		if !known[t.id] {
			removed = append(removed, t)
		}
	}
	for _, t := range removed {
		t.closing = true
		delete(m.tabsByID, t.id)
		if t.sessionID != "" {
			delete(m.bySession, t.sessionID)
		}
	}
	if len(removed) > 0 {
		kept := m.tabs[:0]
		for _, t := range m.tabs {
			if !t.closing {
				kept = append(kept, t)
			}
		}
		m.tabs = kept
	}
	m.mu.Unlock()

	for _, info := range toAttach {
		if _, err := m.attachTargetLocked(ctx, info); err != nil {
			continue
		}
	}
	m.mu.Lock()
	if m.activeTabLocked() == nil && len(m.tabs) > 0 {
		m.activeID = m.tabs[0].id
	}
	m.mu.Unlock()
	return nil
}

func (m *Manager) attachTargetLocked(ctx context.Context, info targetInfo) (*tab, error) {
	var attached struct {
		SessionID string `json:"sessionId"`
	}
	if err := m.browserCall(ctx, "Target.attachToTarget", map[string]any{
		"targetId": info.TargetID,
		"flatten":  true,
	}, &attached); err != nil {
		return nil, err
	}
	if attached.SessionID == "" {
		return nil, errors.New("target attach returned no session")
	}
	t := &tab{
		id:         info.TargetID,
		sessionID:  attached.SessionID,
		createdAt:  time.Now(),
		openerID:   info.OpenerID,
		url:        info.URL,
		title:      info.Title,
		network:    map[string]*NetworkRequest{},
		lastActive: time.Now(),
	}
	m.mu.Lock()
	m.tabs = append(m.tabs, t)
	m.tabsByID[t.id] = t
	m.bySession[t.sessionID] = t
	m.mu.Unlock()

	for _, method := range []string{"Page.enable", "Runtime.enable", "Network.enable", "DOM.enable", "Log.enable", "Accessibility.enable", "Page.setLifecycleEventsEnabled"} {
		params := any(nil)
		if method == "Page.setLifecycleEventsEnabled" {
			params = map[string]any{"enabled": true}
		}
		_ = m.tabCall(ctx, t, method, params, nil)
	}
	_ = m.applySettingsToTab(ctx, t)
	var win struct {
		WindowID int64 `json:"windowId"`
	}
	if err := m.browserCall(ctx, "Browser.getWindowForTarget", map[string]any{"targetId": t.id}, &win); err == nil {
		m.mu.Lock()
		t.windowID = win.WindowID
		m.mu.Unlock()
	}
	// Refresh the title/url once the page has had a moment to initialize.
	if info.URL == "" || info.URL == "about:blank" {
		title, url := m.quickTitleURL(ctx, t)
		if title != "" || url != "" {
			t.setLocation(url, title)
		}
	}
	return t, nil
}

func viewportParams(v Viewport) map[string]any {
	if v.Width <= 0 {
		v.Width = 1440
	}
	if v.Height <= 0 {
		v.Height = 900
	}
	if v.DeviceScaleFactor <= 0 {
		v.DeviceScaleFactor = 1
	}
	return map[string]any{
		"width":             v.Width,
		"height":            v.Height,
		"deviceScaleFactor": v.DeviceScaleFactor,
		"mobile":            v.Mobile,
		"screenWidth":       v.Width,
		"screenHeight":      v.Height,
	}
}

func (m *Manager) applySettingsToTab(ctx context.Context, t *tab) error {
	m.mu.Lock()
	viewport := m.viewport
	ua := m.userAgent
	zoom := m.zoom
	m.mu.Unlock()
	if err := m.tabCall(ctx, t, "Emulation.setDeviceMetricsOverride", viewportParams(viewport), nil); err != nil {
		return err
	}
	if ua != "" {
		_ = m.tabCall(ctx, t, "Network.setUserAgentOverride", map[string]any{
			"userAgent": ua, "acceptLanguage": "en-US,en;q=0.9", "platform": uaPlatform(),
		}, nil)
	}
	if zoom > 0 {
		_ = m.tabCall(ctx, t, "Emulation.setPageScaleFactor", map[string]any{"pageScaleFactor": zoom}, nil)
	}
	return nil
}

func (m *Manager) quickTitleURL(ctx context.Context, t *tab) (string, string) {
	var out struct {
		Result struct {
			Value string `json:"value"`
		} `json:"result"`
	}
	cctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	if err := m.tabCall(cctx, t, "Runtime.evaluate", map[string]any{
		"expression":    "JSON.stringify({title: document.title || '', url: location.href || ''})",
		"returnByValue": true,
	}, &out); err != nil {
		return "", ""
	}
	var parsed struct {
		Title string `json:"title"`
		URL   string `json:"url"`
	}
	if json.Unmarshal([]byte(out.Result.Value), &parsed) != nil {
		return "", ""
	}
	return parsed.Title, parsed.URL
}

func (m *Manager) createTabLocked(ctx context.Context, rawURL string, active bool, newWindow bool) (*tab, error) {
	if strings.TrimSpace(rawURL) == "" {
		rawURL = "about:blank"
	}
	params := map[string]any{"url": rawURL}
	if newWindow {
		params["newWindow"] = true
	}
	var result struct {
		TargetID string `json:"targetId"`
	}
	if err := m.browserCall(ctx, "Target.createTarget", params, &result); err != nil {
		return nil, err
	}
	if result.TargetID == "" {
		return nil, errors.New("createTarget returned no target id")
	}
	info := targetInfo{TargetID: result.TargetID, Type: "page", URL: rawURL}
	if newWindow {
		// Keep created windows grouped by querying the window id after attach.
	}
	t, err := m.attachTargetLocked(ctx, info)
	if err != nil {
		return nil, err
	}
	if active {
		m.mu.Lock()
		m.activeID = t.id
		m.mu.Unlock()
	}
	if rawURL != "" && rawURL != "about:blank" {
		_ = m.waitSettle(ctx, t, 15*time.Second, false)
		title, url := m.quickTitleURL(ctx, t)
		t.setLocation(url, title)
	}
	t.appendHistory(HistoryEntry{URL: rawURL, Title: t.title, Action: "new_tab", Timestamp: time.Now().UnixMilli()})
	return t, nil
}

func (m *Manager) closeTabLocked(ctx context.Context, t *tab) error {
	if t == nil {
		return errors.New("tab not found")
	}
	m.mu.Lock()
	t.closing = true
	delete(m.tabsByID, t.id)
	if t.sessionID != "" {
		delete(m.bySession, t.sessionID)
	}
	kept := m.tabs[:0]
	for _, item := range m.tabs {
		if item != t {
			kept = append(kept, item)
		}
	}
	m.tabs = kept
	if m.activeID == t.id {
		m.activeID = ""
		if len(m.tabs) > 0 {
			m.activeID = m.tabs[len(m.tabs)-1].id
		}
	}
	m.mu.Unlock()
	err := m.browserCall(ctx, "Target.closeTarget", map[string]any{"targetId": t.id}, nil)
	if err != nil {
		return err
	}
	_ = m.browserCall(ctx, "Target.detachFromTarget", map[string]any{"sessionId": t.sessionID}, nil)
	return nil
}

func (m *Manager) tabInfo(t *tab, index int) map[string]any {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.tabInfoLocked(t, index)
}

// tabInfoLocked builds a tab description; callers must hold m.mu.
func (m *Manager) tabInfoLocked(t *tab, index int) map[string]any {
	url, title := t.snapshotLocation()
	active := t.id == m.activeID
	windowID := t.windowID
	return map[string]any{
		"id":        t.id,
		"index":     index + 1,
		"active":    active,
		"url":       url,
		"title":     title,
		"windowId":  windowID,
		"openerId":  t.openerID,
		"createdAt": t.createdAt.UnixMilli(),
	}
}

func (m *Manager) allTabsLocked() []*tab {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]*tab, 0, len(m.tabs))
	for _, t := range m.tabs {
		if t != nil && !t.closing {
			out = append(out, t)
		}
	}
	return out
}

func (m *Manager) removeTabByID(id string) {
	if id == "" {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	t := m.tabsByID[id]
	if t == nil {
		return
	}
	t.closing = true
	delete(m.tabsByID, id)
	if t.sessionID != "" {
		delete(m.bySession, t.sessionID)
	}
	kept := m.tabs[:0]
	for _, item := range m.tabs {
		if item != t {
			kept = append(kept, item)
		}
	}
	m.tabs = kept
	if m.activeID == id {
		m.activeID = ""
		if len(m.tabs) > 0 {
			m.activeID = m.tabs[len(m.tabs)-1].id
		}
	}
	if m.verificationTab == id {
		m.verification = nil
		m.verificationTab = ""
	}
}

// ---------------------------------------------------------------------------
// Event handling
// ---------------------------------------------------------------------------

func (m *Manager) handleEvent(method, sessionID string, raw json.RawMessage) {
	switch method {
	case "Browser.downloadWillBegin", "Browser.downloadProgress":
		m.handleDownloadEvent(method, raw)
		return
	case "Target.targetDestroyed":
		var ev struct {
			TargetID string `json:"targetId"`
		}
		if json.Unmarshal(raw, &ev) == nil && ev.TargetID != "" {
			m.removeTabByID(ev.TargetID)
		}
		return
	case "Target.targetInfoChanged":
		var ev struct {
			TargetInfo targetInfo `json:"targetInfo"`
		}
		if json.Unmarshal(raw, &ev) == nil && ev.TargetInfo.TargetID != "" {
			m.mu.Lock()
			if t := m.tabsByID[ev.TargetInfo.TargetID]; t != nil {
				if ev.TargetInfo.URL != "" {
					t.setLocation(ev.TargetInfo.URL, ev.TargetInfo.Title)
				}
			}
			m.mu.Unlock()
		}
		return
	case "Target.targetCrashed":
		var ev struct {
			TargetID  string `json:"targetId"`
			Status    string `json:"status"`
			ErrorCode int    `json:"errorCode"`
		}
		if json.Unmarshal(raw, &ev) == nil {
			m.mu.Lock()
			if t := m.tabsByID[ev.TargetID]; t != nil {
				t.mu.Lock()
				t.crashed = ev.Status
				t.mu.Unlock()
			}
			m.mu.Unlock()
		}
		return
	}
	m.mu.Lock()
	t := m.bySession[sessionID]
	m.mu.Unlock()
	if t == nil {
		return
	}
	var params map[string]json.RawMessage
	if err := json.Unmarshal(raw, &params); err != nil {
		return
	}
	switch method {
	case "Runtime.consoleAPICalled":
		m.handleConsoleEvent(t, params)
	case "Runtime.exceptionThrown":
		m.handleExceptionEvent(t, params)
	case "Log.entryAdded":
		m.handleLogEntry(t, params)
	case "Network.requestWillBeSent":
		m.handleRequestEvent(t, params)
	case "Network.responseReceived":
		m.handleResponseEvent(t, params)
	case "Network.loadingFinished":
		m.handleLoadingFinished(t, params)
	case "Network.loadingFailed":
		m.handleLoadingFailed(t, params)
	case "Page.javascriptDialogOpening":
		var ev struct {
			URL           string `json:"url"`
			Message       string `json:"message"`
			Type          string `json:"type"`
			DefaultPrompt string `json:"defaultPrompt"`
		}
		if json.Unmarshal(raw, &ev) == nil {
			t.mu.Lock()
			t.dialog = &DialogInfo{
				Type: ev.Type, Message: ev.Message, DefaultPrompt: ev.DefaultPrompt,
				URL: ev.URL, OpenedAt: time.Now().UnixMilli(),
			}
			t.mu.Unlock()
		}
	case "Page.javascriptDialogClosed":
		t.clearDialog()
	case "Page.frameNavigated":
		var ev struct {
			Frame struct {
				ID       string `json:"id"`
				ParentID string `json:"parentId"`
				URL      string `json:"url"`
				URLFrag  string `json:"urlFragment"`
			} `json:"frame"`
		}
		if json.Unmarshal(raw, &ev) == nil && ev.Frame.ParentID == "" {
			t.mu.Lock()
			if ev.Frame.URL != "" {
				t.url = ev.Frame.URL
				// Record every top-level navigation (clicks, redirects,
				// back/forward) so browser_get_history is complete, not
				// just tool-driven navigations.
				t.history = append(t.history, HistoryEntry{URL: ev.Frame.URL, Action: "navigate", Timestamp: time.Now().UnixMilli()})
				if len(t.history) > 300 {
					t.history = t.history[len(t.history)-300:]
				}
			}
			t.navSeq++
			t.mu.Unlock()
		}
	case "Page.navigatedWithinDocument":
		var ev struct {
			URL string `json:"url"`
		}
		if json.Unmarshal(raw, &ev) == nil && ev.URL != "" {
			t.setLocation(ev.URL, "")
			t.mu.Lock()
			t.navSeq++
			t.mu.Unlock()
		}
	case "Page.loadEventFired":
		now := time.Now().UnixMilli()
		t.mu.Lock()
		t.loadAt = now
		t.lastNetAt = now
		t.mu.Unlock()
	case "Page.lifecycleEvent":
		var ev struct {
			Name string `json:"name"`
		}
		if json.Unmarshal(raw, &ev) == nil && ev.Name == "networkIdle" {
			// Tracked for wait helpers via lastLoadAt; nothing else needed.
		}
	}
}

func remoteObjectText(raw json.RawMessage) string {
	var obj struct {
		Type           string          `json:"type"`
		Subtype        string          `json:"subtype"`
		Value          json.RawMessage `json:"value"`
		Description    string          `json:"description"`
		Unserializable string          `json:"unserializableValue"`
		ClassName      string          `json:"className"`
	}
	if json.Unmarshal(raw, &obj) != nil {
		return ""
	}
	if len(obj.Value) > 0 && string(obj.Value) != "null" {
		if obj.Type == "string" {
			var s string
			if json.Unmarshal(obj.Value, &s) == nil {
				return s
			}
		}
		var s string
		if json.Unmarshal(obj.Value, &s) == nil {
			return s
		}
		return string(obj.Value)
	}
	if obj.Unserializable != "" {
		return obj.Unserializable
	}
	if obj.Description != "" {
		return obj.Description
	}
	if obj.Subtype != "" {
		return obj.Subtype
	}
	return obj.Type
}

func (m *Manager) handleConsoleEvent(t *tab, params map[string]json.RawMessage) {
	var ev struct {
		Type      string            `json:"type"`
		Args      []json.RawMessage `json:"args"`
		Timestamp float64           `json:"timestamp"`
		Stack     struct {
			CallFrames []struct {
				URL        string `json:"url"`
				LineNumber int    `json:"lineNumber"`
			} `json:"callFrames"`
		} `json:"stackTrace"`
	}
	if json.Unmarshal(mustJSON(params), &ev) != nil {
		return
	}
	parts := make([]string, 0, len(ev.Args))
	for _, arg := range ev.Args {
		parts = append(parts, remoteObjectText(arg))
	}
	entry := ConsoleEntry{Type: ev.Type, Text: strings.Join(parts, " "), Timestamp: time.Now().UnixMilli()}
	if len(ev.Stack.CallFrames) > 0 {
		entry.URL = ev.Stack.CallFrames[0].URL
		entry.Line = ev.Stack.CallFrames[0].LineNumber + 1
	}
	t.mu.Lock()
	t.console = append(t.console, entry)
	if len(t.console) > 500 {
		t.console = t.console[len(t.console)-500:]
	}
	t.mu.Unlock()
}

func (m *Manager) handleExceptionEvent(t *tab, params map[string]json.RawMessage) {
	var ev struct {
		ExceptionDetails struct {
			Text       string `json:"text"`
			URL        string `json:"url"`
			LineNumber int    `json:"lineNumber"`
			Column     int    `json:"columnNumber"`
			Exception  struct {
				Description string `json:"description"`
			} `json:"exception"`
			Stack struct {
				CallFrames []struct {
					FunctionName string `json:"functionName"`
					URL          string `json:"url"`
					LineNumber   int    `json:"lineNumber"`
					ColumnNumber int    `json:"columnNumber"`
				} `json:"callFrames"`
			} `json:"stackTrace"`
		} `json:"exceptionDetails"`
	}
	if json.Unmarshal(mustJSON(params), &ev) != nil {
		return
	}
	d := ev.ExceptionDetails
	msg := d.Exception.Description
	if msg == "" {
		msg = d.Text
	}
	if msg == "" {
		msg = "Uncaught exception"
	}
	var stackParts []string
	for _, frame := range d.Stack.CallFrames {
		if frame.URL != "" {
			stackParts = append(stackParts, fmt.Sprintf("at %s (%s:%d:%d)", frame.FunctionName, frame.URL, frame.LineNumber+1, frame.ColumnNumber+1))
		}
	}
	entry := PageError{Message: msg, URL: d.URL, Line: d.LineNumber + 1, Column: d.Column + 1, Stack: strings.Join(stackParts, "\n"), Timestamp: time.Now().UnixMilli()}
	t.mu.Lock()
	t.errors = append(t.errors, entry)
	if len(t.errors) > 300 {
		t.errors = t.errors[len(t.errors)-300:]
	}
	t.mu.Unlock()
}

func (m *Manager) handleLogEntry(t *tab, params map[string]json.RawMessage) {
	var ev struct {
		Entry struct {
			Source           string  `json:"source"`
			Level            string  `json:"level"`
			Text             string  `json:"text"`
			URL              string  `json:"url"`
			LineNumber       int     `json:"lineNumber"`
			Timestamp        float64 `json:"timestamp"`
			NetworkRequestID string  `json:"networkRequestId"`
		} `json:"entry"`
	}
	if json.Unmarshal(mustJSON(params), &ev) != nil {
		return
	}
	if ev.Entry.Level == "error" && ev.Entry.Source != "network" {
		entry := PageError{Message: ev.Entry.Text, URL: ev.Entry.URL, Line: ev.Entry.LineNumber, Timestamp: time.Now().UnixMilli()}
		t.mu.Lock()
		t.errors = append(t.errors, entry)
		if len(t.errors) > 300 {
			t.errors = t.errors[len(t.errors)-300:]
		}
		t.mu.Unlock()
	}
	if ev.Entry.Level == "error" || ev.Entry.Source == "console-api" {
		entry := ConsoleEntry{Type: ev.Entry.Level, Text: ev.Entry.Text, URL: ev.Entry.URL, Line: ev.Entry.LineNumber, Timestamp: time.Now().UnixMilli()}
		t.mu.Lock()
		t.console = append(t.console, entry)
		if len(t.console) > 500 {
			t.console = t.console[len(t.console)-500:]
		}
		t.mu.Unlock()
	}
}

func boolParam(params map[string]json.RawMessage, key string) bool {
	var value bool
	_ = json.Unmarshal(params[key], &value)
	return value
}

func (m *Manager) handleRequestEvent(t *tab, params map[string]json.RawMessage) {
	var ev struct {
		RequestID string `json:"requestId"`
		Type      string `json:"type"`
		Request   struct {
			URL    string `json:"url"`
			Method string `json:"method"`
		} `json:"request"`
		RedirectResponse *struct {
			Status int `json:"status"`
		} `json:"redirectResponse"`
	}
	if json.Unmarshal(mustJSON(params), &ev) != nil {
		return
	}
	now := time.Now().UnixMilli()
	t.mu.Lock()
	defer t.mu.Unlock()
	t.lastNetAt = now
	if existing := t.network[ev.RequestID]; existing != nil {
		existing.URL = ev.Request.URL
		existing.Method = ev.Request.Method
		existing.ResourceType = ev.Type
		if ev.RedirectResponse != nil {
			existing.Status = ev.RedirectResponse.Status
		}
		return
	}
	req := &NetworkRequest{
		ID: ev.RequestID, URL: ev.Request.URL, Method: ev.Request.Method,
		ResourceType: ev.Type, StartedAt: now,
	}
	t.network[ev.RequestID] = req
	t.networkSeq = append(t.networkSeq, ev.RequestID)
	if len(t.networkSeq) > 500 {
		oldID := t.networkSeq[0]
		t.networkSeq = t.networkSeq[1:]
		delete(t.network, oldID)
	}
}

func (m *Manager) handleResponseEvent(t *tab, params map[string]json.RawMessage) {
	var ev struct {
		RequestID string `json:"requestId"`
		Type      string `json:"type"`
		Response  struct {
			Status     int    `json:"status"`
			StatusText string `json:"statusText"`
			MimeType   string `json:"mimeType"`
		} `json:"response"`
	}
	if json.Unmarshal(mustJSON(params), &ev) != nil {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	t.lastNetAt = time.Now().UnixMilli()
	if req := t.network[ev.RequestID]; req != nil {
		req.Status = ev.Response.Status
		req.StatusText = ev.Response.StatusText
		req.MimeType = ev.Response.MimeType
		if ev.Type != "" {
			req.ResourceType = ev.Type
		}
		if req.ResourceType == "Document" && ev.Response.Status > 0 {
			t.lastStatus = ev.Response.Status
		}
	}
}

func (m *Manager) handleLoadingFinished(t *tab, params map[string]json.RawMessage) {
	var ev struct {
		RequestID         string  `json:"requestId"`
		Timestamp         float64 `json:"timestamp"`
		EncodedDataLength float64 `json:"encodedDataLength"`
	}
	if json.Unmarshal(mustJSON(params), &ev) != nil {
		return
	}
	now := time.Now().UnixMilli()
	t.mu.Lock()
	defer t.mu.Unlock()
	t.lastNetAt = now
	if req := t.network[ev.RequestID]; req != nil {
		req.FinishedAt = now
		req.EncodedDataLength = ev.EncodedDataLength
		if req.StartedAt > 0 {
			req.DurationMS = now - req.StartedAt
		}
	}
}

func (m *Manager) handleLoadingFailed(t *tab, params map[string]json.RawMessage) {
	var ev struct {
		RequestID string `json:"requestId"`
		ErrorText string `json:"errorText"`
		Canceled  bool   `json:"canceled"`
	}
	if json.Unmarshal(mustJSON(params), &ev) != nil {
		return
	}
	now := time.Now().UnixMilli()
	t.mu.Lock()
	defer t.mu.Unlock()
	t.lastNetAt = now
	if req := t.network[ev.RequestID]; req != nil {
		req.Failed = true
		req.ErrorText = ev.ErrorText
		req.FinishedAt = now
		if req.StartedAt > 0 {
			req.DurationMS = now - req.StartedAt
		}
	}
}

func (m *Manager) handleDownloadEvent(method string, raw json.RawMessage) {
	switch method {
	case "Browser.downloadWillBegin":
		var ev struct {
			GUID              string `json:"guid"`
			URL               string `json:"url"`
			SuggestedFilename string `json:"suggestedFilename"`
		}
		if json.Unmarshal(raw, &ev) != nil {
			return
		}
		item := &Download{
			ID: ev.GUID, URL: ev.URL, SuggestedFilename: ev.SuggestedFilename,
			State: "inProgress", StartedAt: time.Now().UnixMilli(),
		}
		m.mu.Lock()
		m.downloads[ev.GUID] = item
		m.downloadOrder = append(m.downloadOrder, ev.GUID)
		m.lastDownloadID = ev.GUID
		m.mu.Unlock()
	case "Browser.downloadProgress":
		var ev struct {
			GUID          string `json:"guid"`
			State         string `json:"state"`
			ReceivedBytes int64  `json:"receivedBytes"`
			TotalBytes    int64  `json:"totalBytes"`
			FilePath      string `json:"filePath"`
		}
		if json.Unmarshal(raw, &ev) != nil {
			return
		}
		m.mu.Lock()
		item := m.downloads[ev.GUID]
		if item != nil {
			item.State = ev.State
			item.ReceivedBytes = ev.ReceivedBytes
			item.TotalBytes = ev.TotalBytes
			if ev.FilePath != "" {
				item.Path = ev.FilePath
			}
			if ev.State == "completed" {
				item.CompletedAt = time.Now().UnixMilli()
			}
			if ev.State == "canceled" {
				item.Error = "download canceled"
			}
		}
		m.mu.Unlock()
	}
}

func mustJSON(params map[string]json.RawMessage) json.RawMessage {
	data, _ := json.Marshal(params)
	return data
}

func (m *Manager) touch() {
	m.mu.Lock()
	m.lastActive = time.Now()
	m.mu.Unlock()
}
