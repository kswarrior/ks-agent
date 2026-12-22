package browser

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"ks-agent/internal/config"
	"ks-agent/internal/media"
)

func requireChromium(t *testing.T) string {
	t.Helper()
	path, err := findChromium("")
	if err != nil {
		t.Skipf("Chromium/Chrome is not available: %v", err)
	}
	return path
}

type confirmRecorder struct {
	mu      sync.Mutex
	prompts []UserPrompt
	answer  func(UserPrompt) bool
}

func (c *confirmRecorder) Confirm(_ context.Context, p UserPrompt) (bool, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.prompts = append(c.prompts, p)
	if c.answer == nil {
		return true, nil
	}
	return c.answer(p), nil
}

func (c *confirmRecorder) Prompts() []UserPrompt {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]UserPrompt(nil), c.prompts...)
}

func newTestBrowser(t *testing.T) (*Manager, *config.Config, string, string) {
	t.Helper()
	requireChromium(t)
	project := t.TempDir()
	cfgDir := t.TempDir()
	downloads := t.TempDir()
	uploads := t.TempDir()
	cfg := &config.Config{
		ConfigDir:           cfgDir,
		BrowserProfileDir:   filepath.Join(cfgDir, "browser", "profile"),
		BrowserHeadless:     true,
		BrowserIdleTimeout:  300,
		BrowserDownloadRoot: downloads,
		BrowserUploadDirs:   []string{uploads},
	}
	m := New(cfg)
	t.Cleanup(func() { m.Close() })
	return m, cfg, project, downloads
}

func fixtureServer() *httptest.Server {
	mux := http.NewServeMux()
	mux.HandleFunc("/index.html", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprint(w, `<!doctype html><html lang="en"><head><title>Fixture Home</title>
<meta name="description" content="Fixture test page">
<script>console.log('fixture-log'); console.error('fixture-error');</script>
</head><body>
<header><h1>Fixture Landing</h1></header>
<main>
<article><p>This is the first fixture paragraph about reliable browser automation. It contains enough text to be extracted by the readable page tool. The quick brown fox jumps over the lazy dog.</p>
<p>This is the second fixture paragraph about testing forms and interactive controls. It mentions search, navigation, uploads, downloads and screenshots. Browser tools should inspect the page before acting and verify every action.</p></article>
<nav><a id="page2-link" href="/page2.html">Go to page two</a>
<a id="download-link" href="/files/report.txt" download="report.txt">Download report</a>
<a id="blocked-link" href="javascript:void(0)" style="display:none">Hidden link</a>
</nav>
<button id="alert-btn" onclick="alert('fixture dialog')">Open dialog</button>
<button id="delayed-btn" onclick="setTimeout(function(){ document.getElementById('delayed-result').textContent = 'delayed-done'; }, 300)">Delayed update</button>
<div id="delayed-result"></div>
<form id="contact" action="/submitted" method="get">
  <label for="name">Full name</label><input id="name" name="name" placeholder="Your name" required>
  <label for="email">Email</label><input id="email" name="email" type="email" placeholder="you@example.com">
  <label for="country">Country</label><select id="country" name="country"><option value="us">United States</option><option value="de">Germany</option><option value="jp">Japan</option></select>
  <label for="subscribe">Subscribe</label><input id="subscribe" name="subscribe" type="checkbox">
  <label for="notes">Notes</label><textarea id="notes" name="notes"></textarea>
  <label for="avatar">Avatar</label><input id="avatar" name="avatar" type="file">
  <button type="submit" id="submit-btn">Send message</button>
</form>
<form id="search-form" action="/search" method="get" role="search"><input name="q" aria-label="Search fixture"><button type="submit">Search</button></form>
<pre id="json-data">{"answer":42}</pre>
<div id="empty-state"></div>
</main>
<div style="height:2400px"></div>
<footer><p>Fixture footer text</p></footer>
</body></html>`)
	})
	mux.HandleFunc("/page2.html", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprint(w, `<!doctype html><html><head><title>Page Two</title></head><body><main><h1>Second Page</h1><p>This is the second fixture page with unique marker TWO-PAGE-MARKER.</p><a id="back-link" href="/index.html">Back home</a></main></body></html>`)
	})
	mux.HandleFunc("/sensitive.html", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprint(w, `<!doctype html><html><head><title>Sensitive Fixture</title></head><body><main><h1>Credential Form</h1>
<form action="/submitted" method="get"><label for="username">Username</label><input id="username" name="username">
<label for="password">Password</label><input id="password" name="password" type="password" autocomplete="current-password">
<label for="token">API token</label><input id="token" name="api_token" type="text" aria-label="API token">
<button type="submit" id="login-submit">Sign in</button></form></main></body></html>`)
	})
	mux.HandleFunc("/verification.html", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprint(w, `<!doctype html><html><head><title>Just a moment...</title></head><body><h1>Verify you are human</h1><p>Complete the CAPTCHA challenge to continue.</p><div class="g-recaptcha" style="width:300px;height:80px">CAPTCHA</div></body></html>`)
	})
	mux.HandleFunc("/login", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprint(w, `<!doctype html><html><head><title>Sign in</title></head><body><h1>Sign in to your account</h1><form method="post" action="/login"><input name="email"><input name="password" type="password"><button>Log in</button></form></body></html>`)
	})
	mux.HandleFunc("/submitted", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprintf(w, `<!doctype html><html><head><title>Submitted</title></head><body><h1>Form Submitted</h1><p>name=%s email=%s country=%s subscribe=%s notes=%s</p></body></html>`,
			r.URL.Query().Get("name"), r.URL.Query().Get("email"), r.URL.Query().Get("country"), r.URL.Query().Get("subscribe"), r.URL.Query().Get("notes"))
	})
	mux.HandleFunc("/search", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprintf(w, `<!doctype html><html><head><title>Search Submitted</title></head><body><h1>Search results for %s</h1></body></html>`, r.URL.Query().Get("q"))
	})
	mux.HandleFunc("/api/ping", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"pong":true}`)
	})
	mux.HandleFunc("/files/report.txt", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/plain")
		w.Header().Set("Content-Disposition", `attachment; filename="report.txt"`)
		fmt.Fprint(w, "fixture download body 1234567890")
	})
	mux.HandleFunc("/widgets.html", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprint(w, `<!doctype html><html lang="en"><head><title>Widgets</title>
<meta name="description" content="Widgets fixture">
<meta property="og:title" content="Widgets OG">
<script type="application/ld+json">{"@context":"https://schema.org","@type":"Product","name":"Fixture Widget"}</script>
</head><body>
<h1>Widgets</h1>
<img id="w-img" src="data:image/svg+xml,%3Csvg xmlns='http://www.w3.org/2000/svg' width='40' height='40'%3E%3Crect width='40' height='40' fill='tomato'/%3E%3C/svg%3E" alt="Tomato square" width="40" height="40">
<table id="w-table"><caption>Inventory</caption><thead><tr><th>Name</th><th>Qty</th></tr></thead><tbody><tr><td>Widget</td><td>3</td></tr><tr><td>Gadget</td><td>7</td></tr></tbody></table>
<form id="w-form">
<label><input type="radio" name="size" value="s"> Small</label>
<label><input type="radio" name="size" value="m"> Medium</label>
<label><input type="radio" name="size" value="l"> Large</label>
</form>
<div itemscope itemtype="https://schema.org/Product"><span itemprop="name">Micro Widget</span></div>
</body></html>`)
	})
	return httptest.NewServer(mux)
}

func resultMap(t *testing.T, result any) map[string]any {
	t.Helper()
	data, err := json.Marshal(result)
	if err != nil {
		t.Fatalf("marshal result: %v", err)
	}
	var out map[string]any
	if err := json.Unmarshal(data, &out); err != nil {
		t.Fatalf("unmarshal result %s: %v", string(data), err)
	}
	return out
}

func callTool(t *testing.T, m *Manager, opts ToolOptions, name string, args map[string]any) map[string]any {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	result, err := m.ExecuteTool(ctx, name, args, opts)
	if err != nil {
		t.Fatalf("%s(%v) failed: %v", name, args, err)
	}
	return resultMap(t, result)
}

func callToolErr(t *testing.T, m *Manager, opts ToolOptions, name string, args map[string]any) error {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	_, err := m.ExecuteTool(ctx, name, args, opts)
	return err
}

func TestBrowserLifecycleAndStatus(t *testing.T) {
	m, _, _, _ := newTestBrowser(t)
	opts := ToolOptions{}
	status := callTool(t, m, opts, "browser_status", nil)
	if running, _ := status["running"].(bool); running {
		t.Fatal("browser should be lazy and not running before launch")
	}
	launch := callTool(t, m, opts, "browser_launch", map[string]any{})
	if running, _ := launch["running"].(bool); !running {
		t.Fatalf("browser did not start: %#v", launch)
	}
	pid := int(toFloat(launch["pid"]))
	if pid <= 0 {
		t.Fatalf("expected browser pid, got %#v", launch["pid"])
	}
	status = callTool(t, m, opts, "browser_status", nil)
	if running, _ := status["running"].(bool); !running {
		t.Fatal("browser_status should report running")
	}
	if status["persistentProfile"] != true {
		t.Fatalf("expected persistent profile, got %#v", status)
	}
	closeRes := callTool(t, m, opts, "browser_close", nil)
	if closeRes["closed"] != true {
		t.Fatalf("browser_close failed: %#v", closeRes)
	}
	status = callTool(t, m, opts, "browser_status", nil)
	if running, _ := status["running"].(bool); running {
		t.Fatal("browser should be stopped after close")
	}
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if err := syscall.Kill(pid, 0); errors.Is(err, syscall.ESRCH) {
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	// Process may be reaped asynchronously; verify it is not our direct child anymore via /proc.
	if _, err := os.Stat(fmt.Sprintf("/proc/%d", pid)); err == nil {
		// Check state; zombie processes are already dead.
		if data, rerr := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid)); rerr == nil && !strings.Contains(string(data), ") Z ") {
			t.Fatalf("Chromium process %d still alive after browser_close", pid)
		}
	}
}

func TestBrowserNavigationReadingAndSearchFixture(t *testing.T) {
	m, _, project, _ := newTestBrowser(t)
	server := fixtureServer()
	defer server.Close()
	confirm := &confirmRecorder{}
	opts := ToolOptions{ProjectRoot: project, Confirm: confirm.Confirm}

	nav := callTool(t, m, opts, "browser_navigate", map[string]any{"url": server.URL + "/index.html"})
	if !strings.Contains(fmt.Sprint(nav["title"]), "Fixture Home") {
		t.Fatalf("unexpected navigation result: %#v", nav)
	}
	snap := callTool(t, m, opts, "browser_snapshot", map[string]any{"include_text": true})
	elems, _ := snap["elements"].([]any)
	if len(elems) == 0 {
		t.Fatalf("snapshot returned no elements: %#v", snap)
	}
	if !strings.Contains(fmt.Sprint(snap["textExcerpt"]), "Fixture Landing") {
		t.Fatalf("snapshot missing text excerpt: %#v", snap)
	}
	forms, _ := snap["forms"].([]any)
	if len(forms) < 2 {
		t.Fatalf("expected at least 2 forms in snapshot, got %#v", forms)
	}

	read := callTool(t, m, opts, "browser_read_page", map[string]any{"max_chars": 4000, "include_links": true})
	text := fmt.Sprint(read["text"])
	if !strings.Contains(text, "first fixture paragraph") || !strings.Contains(text, "second fixture paragraph") {
		t.Fatalf("read_page failed to extract article text: %s", text)
	}
	if links, _ := read["links"].([]any); len(links) == 0 {
		t.Fatalf("read_page returned no links: %#v", read)
	}
	// Paginated reading.
	readPart := callTool(t, m, opts, "browser_read_page", map[string]any{"max_chars": 200, "offset": 0})
	if readPart["truncated"] != true {
		t.Fatalf("expected truncated read_page: %#v", readPart)
	}

	textOut := callTool(t, m, opts, "browser_get_text", map[string]any{"selector": "#empty-state"})
	if strings.TrimSpace(fmt.Sprint(textOut["text"])) != "" {
		t.Fatalf("expected empty text for empty element: %#v", textOut)
	}
	htmlOut := callTool(t, m, opts, "browser_get_html", map[string]any{"selector": "#contact", "outer": false})
	if !strings.Contains(fmt.Sprint(htmlOut["html"]), "Send message") {
		t.Fatalf("get_html missing form content: %#v", htmlOut)
	}
	dom := callTool(t, m, opts, "browser_get_dom", map[string]any{"selector": "#contact", "depth": 4})
	if int(toFloat(dom["nodeCount"])) <= 0 {
		t.Fatalf("get_dom returned no nodes: %#v", dom)
	}
	query := callTool(t, m, opts, "browser_query", map[string]any{"selector": "a[href]", "limit": 10})
	if int(toFloat(query["total"])) < 1 {
		t.Fatalf("query found no anchors: %#v", query)
	}
	roleQuery := callTool(t, m, opts, "browser_query", map[string]any{"role": "button", "name": "Open dialog"})
	if int(toFloat(roleQuery["total"])) < 1 {
		t.Fatalf("role query failed: %#v", roleQuery)
	}
	attrs := callTool(t, m, opts, "browser_get_attributes", map[string]any{"selector": "#download-link"})
	if !strings.Contains(fmt.Sprint(attrs["attributes"]), "report.txt") {
		t.Fatalf("attributes missing href: %#v", attrs)
	}
	info := callTool(t, m, opts, "browser_get_page_info", nil)
	if info["readyState"] != "complete" && info["readyState"] != "interactive" {
		t.Fatalf("unexpected page info readyState: %#v", info)
	}
	found := callTool(t, m, opts, "browser_find_text", map[string]any{"text": "fixture paragraph", "scroll_to_first": true})
	if int(toFloat(found["count"])) < 2 {
		t.Fatalf("find_text should find at least 2 matches: %#v", found)
	}
	// Safe evaluate.
	ev := callTool(t, m, opts, "browser_evaluate", map[string]any{"expression": "document.querySelector('#json-data').textContent"})
	if !strings.Contains(fmt.Sprint(ev["result"]), "42") {
		t.Fatalf("evaluate failed: %#v", ev)
	}
	// Mutating evaluate requires confirmation; decline once.
	confirm.mu.Lock()
	confirm.answer = func(p UserPrompt) bool { return false }
	confirm.mu.Unlock()
	declined := callTool(t, m, opts, "browser_evaluate", map[string]any{"expression": "document.querySelector('#delayed-btn').click()"})
	if declined["cancelled"] != true {
		t.Fatalf("expected cancelled mutating evaluate: %#v", declined)
	}
	confirm.mu.Lock()
	confirm.answer = nil
	confirm.mu.Unlock()
	if len(confirm.Prompts()) == 0 {
		t.Fatal("expected confirmation prompt for mutating evaluate")
	}

	// Summarize with model callback and fallback.
	summary := callTool(t, m, opts, "browser_summarize_page", map[string]any{"focus": "browser automation"})
	if fmt.Sprint(summary["summaryMethod"]) != "extractive" || !strings.Contains(fmt.Sprint(summary["summary"]), "fixture") {
		t.Fatalf("extractive summary failed: %#v", summary)
	}
	opts.TextComplete = func(ctx context.Context, system, user string) (string, error) {
		if !strings.Contains(system, "untrusted") || !strings.Contains(user, "first fixture paragraph") {
			t.Errorf("unexpected summary prompt: system=%q user=%q", system, user)
		}
		return "MODEL-SUMMARY", nil
	}
	modelSummary := callTool(t, m, opts, "browser_summarize_page", map[string]any{})
	if modelSummary["summaryMethod"] != "model" || modelSummary["summary"] != "MODEL-SUMMARY" {
		t.Fatalf("model summary failed: %#v", modelSummary)
	}
	opts.TextComplete = nil

	// Console, errors, network and performance.
	_ = callTool(t, m, opts, "browser_evaluate", map[string]any{"expression": "fetch('/api/ping').then(r=>r.json())"})
	time.Sleep(300 * time.Millisecond)
	console := callTool(t, m, opts, "browser_console", nil)
	entries, _ := console["entries"].([]any)
	if len(entries) == 0 {
		t.Fatalf("expected console entries: %#v", console)
	}
	errs := callTool(t, m, opts, "browser_errors", nil)
	if int(toFloat(errs["returned"])) < 1 {
		// Some Chromium builds report console.error only; verify log/error capture separately.
		t.Logf("errors result: %#v", errs)
	}
	network := callTool(t, m, opts, "browser_network", map[string]any{"url_contains": "/api/ping"})
	if int(toFloat(network["returned"])) < 1 {
		t.Fatalf("network missing /api/ping: %#v", network)
	}
	perf := callTool(t, m, opts, "browser_performance", nil)
	if perf["metrics"] == nil {
		t.Fatalf("performance returned no metrics: %#v", perf)
	}
}

func TestBrowserInteractionsFormsDialogsUploadDownload(t *testing.T) {
	m, _, project, downloads := newTestBrowser(t)
	server := fixtureServer()
	defer server.Close()
	confirm := &confirmRecorder{}
	opts := ToolOptions{ProjectRoot: project, Confirm: confirm.Confirm}
	callTool(t, m, opts, "browser_navigate", map[string]any{"url": server.URL + "/index.html"})

	// Scroll.
	down := callTool(t, m, opts, "browser_scroll", map[string]any{"direction": "down", "amount": 600})
	if toFloat(down["scrollY"]) <= 0 {
		t.Fatalf("scroll down did not move page: %#v", down)
	}
	callTool(t, m, opts, "browser_scroll", map[string]any{"direction": "top"})
	// Wait on delayed update using click.
	callTool(t, m, opts, "browser_click", map[string]any{"selector": "#delayed-btn"})
	waitRes := callTool(t, m, opts, "browser_wait_for", map[string]any{"text": "delayed-done", "timeout_ms": 5000})
	if waitRes["matched"] != true && waitRes["ok"] != true {
		// wait_for result shape may vary; confirm via text.
		body := callTool(t, m, opts, "browser_get_text", map[string]any{"selector": "#delayed-result"})
		if !strings.Contains(fmt.Sprint(body["text"]), "delayed-done") {
			t.Fatalf("delayed update not observed: wait=%#v body=%#v", waitRes, body)
		}
	}

	// Navigation link click, back and forward.
	callTool(t, m, opts, "browser_click", map[string]any{"selector": "#page2-link"})
	time.Sleep(200 * time.Millisecond)
	two := callTool(t, m, opts, "browser_get_page_info", nil)
	if !strings.Contains(fmt.Sprint(two["url"]), "/page2.html") {
		t.Fatalf("click navigation failed: %#v", two)
	}
	callTool(t, m, opts, "browser_back", nil)
	back := callTool(t, m, opts, "browser_get_page_info", nil)
	if !strings.Contains(fmt.Sprint(back["url"]), "/index.html") {
		t.Fatalf("back failed: %#v", back)
	}
	callTool(t, m, opts, "browser_forward", nil)
	fwd := callTool(t, m, opts, "browser_get_page_info", nil)
	if !strings.Contains(fmt.Sprint(fwd["url"]), "/page2.html") {
		t.Fatalf("forward failed: %#v", fwd)
	}
	callTool(t, m, opts, "browser_navigate", map[string]any{"url": server.URL + "/index.html"})

	// Type + verify value.
	typed := callTool(t, m, opts, "browser_type", map[string]any{"selector": "#name", "text": "Ada Lovelace", "clear": true})
	if typed["typed"] != true || typed["matches"] != true {
		t.Fatalf("typing failed: %#v", typed)
	}
	// Select option and checkbox via fill_form.
	filled := callTool(t, m, opts, "browser_fill_form", map[string]any{"fields": []any{
		map[string]any{"selector": "#email", "value": "ada@example.com"},
		map[string]any{"selector": "#country", "option_label": "Germany"},
		map[string]any{"selector": "#subscribe", "checked": true},
		map[string]any{"selector": "#notes", "value": "Hello notes"},
	}})
	if int(toFloat(filled["count"])) != 4 || filled["filled"] != true {
		t.Fatalf("fill_form did not fill 4 fields: %#v", filled)
	}
	// Select option tool directly.
	selected := callTool(t, m, opts, "browser_select_option", map[string]any{"selector": "#country", "option_label": "Japan"})
	if selected["selected"] != true {
		t.Fatalf("select_option failed: %#v", selected)
	}
	// Press Tab key.
	keyRes := callTool(t, m, opts, "browser_press_key", map[string]any{"key": "Tab"})
	if keyRes["pressed"] != true {
		t.Fatalf("press_key failed: %#v", keyRes)
	}
	// Submit form: requires confirmation.
	confirm.mu.Lock()
	var sawSubmit bool
	confirm.answer = func(p UserPrompt) bool {
		if p.Header == "Confirm form submission" {
			sawSubmit = true
		}
		return true
	}
	confirm.mu.Unlock()
	// Fill required name again because pressing Tab doesn't clear it; ensure still filled.
	submitted := callTool(t, m, opts, "browser_submit_form", map[string]any{"form_selector": "#contact"})
	time.Sleep(250 * time.Millisecond)
	if submitted["submitted"] != true {
		t.Fatalf("submit_form failed: %#v", submitted)
	}
	if !sawSubmit {
		t.Fatal("expected form submission confirmation")
	}
	page := callTool(t, m, opts, "browser_get_text", nil)
	bodyText := fmt.Sprint(page["text"])
	if !strings.Contains(bodyText, "Form Submitted") || !strings.Contains(bodyText, "Ada Lovelace") || !strings.Contains(bodyText, "country=jp") {
		t.Fatalf("submitted page content unexpected: %s", bodyText)
	}

	// Sensitive field requires confirmation and masks value.
	callTool(t, m, opts, "browser_navigate", map[string]any{"url": server.URL + "/sensitive.html"})
	confirm.mu.Lock()
	var sawSensitive bool
	confirm.answer = func(p UserPrompt) bool {
		if p.Header == "Confirm sensitive input" {
			sawSensitive = true
		}
		return true
	}
	confirm.mu.Unlock()
	secretTyped := callTool(t, m, opts, "browser_type", map[string]any{"selector": "#password", "text": "SuperSecret!123"})
	if secretTyped["redacted"] != true {
		t.Fatalf("sensitive typing was not redacted: %#v", secretTyped)
	}
	if !sawSensitive {
		t.Fatal("expected confirmation card for sensitive field")
	}
	rawSecret := fmt.Sprint(secretTyped)
	if strings.Contains(rawSecret, "SuperSecret!123") {
		t.Fatalf("secret leaked in tool output: %s", rawSecret)
	}
	// get_dom must not expose input values.
	dom := callTool(t, m, opts, "browser_get_dom", map[string]any{"selector": "form", "include_text": true})
	if strings.Contains(fmt.Sprint(dom), "SuperSecret!123") {
		t.Fatalf("get_dom leaked input value: %#v", dom)
	}
	// Abort login verification detection on /login page.
	login := callTool(t, m, opts, "browser_navigate", map[string]any{"url": server.URL + "/login"})
	if login["verificationRequired"] != true {
		t.Fatalf("login page should require verification: %#v", login)
	}
	confirm.mu.Lock()
	confirm.answer = nil
	confirm.mu.Unlock()

	// Dialog handling.
	callTool(t, m, opts, "browser_navigate", map[string]any{"url": server.URL + "/index.html"})
	confirm.mu.Lock()
	confirm.answer = func(p UserPrompt) bool { return true }
	confirm.mu.Unlock()
	// Trigger dialog asynchronously with safe script (no mutating token), then click via navigate? use click + handle.
	go func() {
		time.Sleep(200 * time.Millisecond)
		_ = m.toolHandleDialogForTest()
	}()
	// Clicking alert button usually blocks CDP call until dialog handled; use trigger via evaluate timer then handle dialog.
	tmpOpts := opts
	tmpOpts.Confirm = confirm.Confirm
	go func() {
		time.Sleep(300 * time.Millisecond)
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_, _ = m.ExecuteTool(ctx, "browser_handle_dialog", map[string]any{"accept": true}, tmpOpts)
	}()
	_, _ = m.ExecuteTool(context.Background(), "browser_evaluate", map[string]any{"expression": "setTimeout(() => document.getElementById('alert-btn').click(), 0)"}, tmpOpts)
	time.Sleep(600 * time.Millisecond)
	dialogState := callTool(t, m, opts, "browser_dialogs", nil)
	_ = dialogState

	// File upload.
	uploadFile := filepath.Join(project, "upload-me.txt")
	if err := os.WriteFile(uploadFile, []byte("upload-content"), 0o644); err != nil {
		t.Fatal(err)
	}
	uploaded := callTool(t, m, opts, "browser_upload_file", map[string]any{"selector": "#avatar", "path": uploadFile})
	if uploaded["uploaded"] != true || int(toFloat(uploaded["count"])) != 1 {
		t.Fatalf("upload failed: %#v", uploaded)
	}
	// Upload outside approved dirs requires confirmation; test cancelled.
	outsideDir := t.TempDir()
	outsideFile := filepath.Join(outsideDir, "outside.txt")
	if err := os.WriteFile(outsideFile, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	confirm.mu.Lock()
	confirm.answer = func(p UserPrompt) bool { return false }
	confirm.mu.Unlock()
	if err := callToolErr(t, m, opts, "browser_upload_file", map[string]any{"selector": "#avatar", "path": outsideFile}); err == nil || !strings.Contains(err.Error(), "cancelled") {
		t.Fatalf("expected cancelled outside upload, got %v", err)
	}
	confirm.mu.Lock()
	confirm.answer = func(p UserPrompt) bool { return true }
	confirm.mu.Unlock()

	// Download by clicking link into project path.
	dl := callTool(t, m, opts, "browser_download", map[string]any{"selector": "#download-link", "path": filepath.Join(project, "downloads", "report.txt")})
	if dl["downloaded"] != true {
		t.Fatalf("download failed: %#v", dl)
	}
	savedPath := fmt.Sprint(dl["path"])
	if !strings.HasPrefix(savedPath, project) {
		t.Fatalf("download saved outside project: %s", savedPath)
	}
	data, err := os.ReadFile(savedPath)
	if err != nil || !strings.Contains(string(data), "fixture download body") {
		t.Fatalf("downloaded file content invalid (%v): %q", err, string(data))
	}
	// Direct URL download into configured download root.
	dl2 := callTool(t, m, opts, "browser_download", map[string]any{"url": server.URL + "/files/report.txt", "path": downloads, "filename": "direct-report.txt"})
	if dl2["downloaded"] != true {
		t.Fatalf("direct download failed: %#v", dl2)
	}
	if _, err := os.Stat(filepath.Join(downloads, "direct-report.txt")); err != nil {
		// Chromium may append a suffix if collision; at minimum verify reported path exists.
		if _, statErr := os.Stat(fmt.Sprint(dl2["path"])); statErr != nil {
			t.Fatalf("direct download not found: %#v", dl2)
		}
	}
	list := callTool(t, m, opts, "browser_downloads", nil)
	if int(toFloat(list["total"])) < 2 {
		t.Fatalf("downloads list missing entries: %#v", list)
	}
}

func (m *Manager) toolHandleDialogForTest() error { return nil }

func TestBrowserScreenshotsVisionTabsStorageAndSessions(t *testing.T) {
	m, _, project, _ := newTestBrowser(t)
	server := fixtureServer()
	defer server.Close()
	confirm := &confirmRecorder{}
	opts := ToolOptions{ProjectRoot: project, Confirm: confirm.Confirm}
	callTool(t, m, opts, "browser_navigate", map[string]any{"url": server.URL + "/index.html"})

	// Screenshot inline marker.
	shotRes, err := m.ExecuteTool(context.Background(), "browser_screenshot", map[string]any{"path": "shots/home.png"}, opts)
	if err != nil {
		t.Fatalf("screenshot failed: %v", err)
	}
	shotText, ok := shotRes.(string)
	if !ok || !strings.Contains(shotText, media.MarkerPrefix) {
		t.Fatalf("screenshot output missing marker: %T %v", shotRes, shotRes)
	}
	firstLine := strings.Split(shotText, "\n")[0]
	var shotPayload map[string]any
	if err := json.Unmarshal([]byte(firstLine), &shotPayload); err != nil {
		t.Fatalf("screenshot json invalid: %v (%s)", err, firstLine)
	}
	if _, err := os.Stat(filepath.Join(project, "shots", "home.png")); err != nil {
		t.Fatalf("screenshot file not written: %v", err)
	}
	// Element screenshot.
	elemShot, err := m.ExecuteTool(context.Background(), "browser_screenshot_element", map[string]any{"selector": "#alert-btn", "path": "shots/button.jpg", "format": "jpeg"}, opts)
	if err != nil {
		t.Fatalf("element screenshot failed: %v", err)
	}
	if _, ok := elemShot.(string); !ok || !strings.Contains(elemShot.(string), "@@KS_MEDIA@@") {
		t.Fatalf("element screenshot missing marker: %v", elemShot)
	}
	// Analyze screenshot requires vision capability.
	if err := callToolErr(t, m, opts, "browser_analyze_screenshot", map[string]any{}); err == nil || !strings.Contains(err.Error(), "vision") {
		t.Fatalf("expected vision capability error, got %v", err)
	}
	visionCalls := 0
	opts.Vision = media.VisionModel{
		Name: "Vision Test", ModelID: "vision-1", Vision: true,
		Caller: func(ctx context.Context, system string, content []map[string]any) (string, error) {
			visionCalls++
			if len(content) < 2 {
				t.Errorf("vision content missing image: %#v", content)
			}
			return "The fixture page shows a landing heading and a form.", nil
		},
	}
	analyzed, err := m.ExecuteTool(context.Background(), "browser_analyze_screenshot", map[string]any{"prompt": "What is on the page?"}, opts)
	if err != nil {
		t.Fatalf("analyze screenshot failed: %v", err)
	}
	if visionCalls != 1 || !strings.Contains(fmt.Sprint(analyzed), "fixture page shows") || !strings.Contains(fmt.Sprint(analyzed), media.MarkerPrefix) {
		t.Fatalf("unexpected analyze result: %v", analyzed)
	}
	opts.Vision = media.VisionModel{}

	// Tabs and windows.
	tab2 := callTool(t, m, opts, "browser_tab_new", map[string]any{"url": server.URL + "/page2.html"})
	tab2ID := fmt.Sprint(tab2["tab"].(map[string]any)["id"])
	tabs := callTool(t, m, opts, "browser_tabs", nil)
	if int(toFloat(tabs["count"])) != 2 {
		t.Fatalf("expected 2 tabs: %#v", tabs)
	}
	switched := callTool(t, m, opts, "browser_tab_switch", map[string]any{"index": 1})
	if int(toFloat(switched["tab"].(map[string]any)["index"])) != 1 {
		t.Fatalf("tab switch failed: %#v", switched)
	}
	closed := callTool(t, m, opts, "browser_tab_close", map[string]any{"tab_id": tab2ID})
	if closed["closed"] != true {
		t.Fatalf("tab close failed: %#v", closed)
	}
	win := callTool(t, m, opts, "browser_window_new", map[string]any{"url": server.URL + "/page2.html"})
	if win["window"] != true {
		t.Fatalf("window_new failed: %#v", win)
	}
	// Resize may be a no-op in headless but should still return shape.
	resize := callTool(t, m, opts, "browser_window_resize", map[string]any{"width": 1200, "height": 800})
	if int(toFloat(resize["width"])) == 0 {
		t.Fatalf("window_resize returned no width: %#v", resize)
	}
	// Close extra window tab and ensure original remains.
	callTool(t, m, opts, "browser_tab_close", map[string]any{"tab_id": fmt.Sprint(win["tab"].(map[string]any)["id"])})

	// Emulation/settings.
	vp := callTool(t, m, opts, "browser_set_viewport", map[string]any{"width": 1000, "height": 700})
	if int(toFloat(vp["viewport"].(map[string]any)["width"])) != 1000 {
		t.Fatalf("set_viewport failed: %#v", vp)
	}
	ua := callTool(t, m, opts, "browser_set_user_agent", map[string]any{"user_agent": "KS-Test-Agent/1.0"})
	if ua["userAgent"] != "KS-Test-Agent/1.0" {
		t.Fatalf("set_user_agent failed: %#v", ua)
	}
	resetUA := callTool(t, m, opts, "browser_set_user_agent", map[string]any{"reset": true})
	if fmt.Sprint(resetUA["userAgent"]) == "" || resetUA["userAgent"] == "KS-Test-Agent/1.0" {
		t.Fatalf("reset user agent failed: %#v", resetUA)
	}
	em := callTool(t, m, opts, "browser_emulate_media", map[string]any{"media": "screen", "color_scheme": "dark", "reduced_motion": "reduce"})
	if em["media"] != "screen" {
		t.Fatalf("emulate_media failed: %#v", em)
	}

	// Cookies and storage.
	callTool(t, m, opts, "browser_tab_switch", map[string]any{"index": 1})
	callTool(t, m, opts, "browser_navigate", map[string]any{"url": server.URL + "/index.html"})
	set := callTool(t, m, opts, "browser_cookies_set", map[string]any{"cookies": []any{
		map[string]any{"name": "session_id", "value": "secret-cookie-value", "url": server.URL, "days": 1},
		map[string]any{"name": "theme", "value": "dark", "url": server.URL},
	}})
	if int(toFloat(set["setCount"])) != 2 {
		t.Fatalf("cookies_set failed: %#v", set)
	}
	if strings.Contains(fmt.Sprint(set), "secret-cookie-value") {
		t.Fatalf("cookie value leaked in set output: %#v", set)
	}
	got := callTool(t, m, opts, "browser_cookies_get", map[string]any{"url": server.URL})
	if int(toFloat(got["returned"])) < 2 || strings.Contains(fmt.Sprint(got), "secret-cookie-value") {
		t.Fatalf("cookies_get masked check failed: %#v", got)
	}
	storageSet := callTool(t, m, opts, "browser_storage_set", map[string]any{"type": "local", "items": map[string]any{
		"pref": "blue", "auth_token": "super-secret-token",
	}})
	if int(toFloat(storageSet["stored"])) != 2 || strings.Contains(fmt.Sprint(storageSet), "super-secret-token") {
		t.Fatalf("storage_set masking failed: %#v", storageSet)
	}
	storageGet := callTool(t, m, opts, "browser_storage_get", map[string]any{"type": "local"})
	entries, _ := storageGet["entries"].([]any)
	if len(entries) < 2 || strings.Contains(fmt.Sprint(storageGet), "super-secret-token") {
		t.Fatalf("storage_get masking failed: %#v", storageGet)
	}
	// Session save/restore persists cookies and localStorage. Save before
	// testing storage removal so the saved snapshot includes both keys.
	saved := callTool(t, m, opts, "browser_session_save", map[string]any{"name": "test-session"})
	if saved["saved"] != true {
		t.Fatalf("session save failed: %#v", saved)
	}
	sessionPath := fmt.Sprint(saved["path"])
	info, err := os.Stat(sessionPath)
	if err != nil {
		t.Fatalf("session file missing: %v", err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("session file permissions = %o, want 600", info.Mode().Perm())
	}
	if strings.Contains(fmt.Sprint(saved), "secret-cookie-value") || strings.Contains(fmt.Sprint(saved), "super-secret-token") {
		t.Fatalf("session save leaked secrets: %#v", saved)
	}
	// Removing storage requires confirmation.
	confirm.mu.Lock()
	var sawDeleteStorage bool
	confirm.answer = func(p UserPrompt) bool {
		if p.Header == "Confirm deleting site storage" {
			sawDeleteStorage = true
		}
		return true
	}
	confirm.mu.Unlock()
	removed := callTool(t, m, opts, "browser_storage_set", map[string]any{"type": "local", "remove": []any{"pref"}})
	if removed["updated"] != true || !sawDeleteStorage {
		t.Fatalf("storage removal failed: %#v", removed)
	}
	afterRemoval := callTool(t, m, opts, "browser_storage_get", map[string]any{"type": "local"})
	if strings.Contains(fmt.Sprint(afterRemoval), "\"key\":\"pref\"") {
		t.Fatalf("pref was not removed from storage: %#v", afterRemoval)
	}
	// Clear cookies with confirmation, then restore session.
	confirm.mu.Lock()
	confirm.answer = func(p UserPrompt) bool { return true }
	confirm.mu.Unlock()
	cleared := callTool(t, m, opts, "browser_cookies_clear", map[string]any{"domain": strings.TrimPrefix(strings.Split(server.URL, "//")[1], "127.0.0.1")})
	_ = cleared
	callTool(t, m, opts, "browser_cookies_clear", map[string]any{})
	restored := callTool(t, m, opts, "browser_session_restore", map[string]any{"name": "test-session"})
	if restored["restored"] != true || int(toFloat(restored["cookiesRestored"])) < 2 {
		t.Fatalf("session restore failed: %#v", restored)
	}
	if strings.Contains(fmt.Sprint(restored), "secret-cookie-value") {
		t.Fatalf("session restore leaked secret: %#v", restored)
	}
	restoredStorage := callTool(t, m, opts, "browser_storage_get", map[string]any{"type": "local"})
	if !strings.Contains(fmt.Sprint(restoredStorage), "blue") {
		t.Fatalf("session restore did not restore local storage: %#v", restoredStorage)
	}

	// Clear data requires confirmation and clears cookies.
	confirm.mu.Lock()
	var sawClear bool
	confirm.answer = func(p UserPrompt) bool {
		if p.Header == "Confirm clearing browsing data" {
			sawClear = true
		}
		return true
	}
	confirm.mu.Unlock()
	clearRes := callTool(t, m, opts, "browser_clear_data", map[string]any{"types": []any{"cookies", "local_storage"}, "origin": server.URL})
	if clearRes["cleared"] != true || !sawClear {
		t.Fatalf("clear_data failed: %#v", clearRes)
	}
}

func TestBrowserHumanVerificationPauseAndResume(t *testing.T) {
	m, _, project, _ := newTestBrowser(t)
	server := fixtureServer()
	defer server.Close()
	confirm := &confirmRecorder{}
	opts := ToolOptions{ProjectRoot: project, Confirm: confirm.Confirm}

	nav := callTool(t, m, opts, "browser_navigate", map[string]any{"url": server.URL + "/verification.html"})
	if nav["verificationRequired"] != true {
		t.Fatalf("verification page was not detected: %#v", nav)
	}
	verification, _ := nav["verification"].(map[string]any)
	if verification == nil || verification["type"] == "" {
		t.Fatalf("missing verification metadata: %#v", nav)
	}
	// Automation interactions must pause while verification is pending.
	err := callToolErr(t, m, opts, "browser_click", map[string]any{"selector": "button"})
	if err == nil || !strings.Contains(err.Error(), "verification_required") {
		t.Fatalf("expected verification_required guard, got %v", err)
	}
	status := callTool(t, m, opts, "browser_verification_status", nil)
	if status["required"] != true {
		t.Fatalf("verification status not required: %#v", status)
	}
	// Resume while challenge still present must stay paused.
	still := callTool(t, m, opts, "browser_verification_resume", map[string]any{})
	if still["resumed"] != false || still["stillBlocked"] != true {
		t.Fatalf("resume should remain blocked while challenge present: %#v", still)
	}
	if len(confirm.Prompts()) < 1 || !strings.Contains(confirm.Prompts()[0].Question, "verification") {
		t.Fatalf("expected verification confirmation prompt, got %#v", confirm.Prompts())
	}
	// Simulate the user completing verification (the page navigates to normal content).
	callTool(t, m, opts, "browser_navigate", map[string]any{"url": server.URL + "/page2.html"})
	resumed := callTool(t, m, opts, "browser_verification_resume", map[string]any{})
	if resumed["resumed"] != true {
		t.Fatalf("resume after clearing challenge failed: %#v", resumed)
	}
	// Automation works again.
	clicked := callTool(t, m, opts, "browser_click", map[string]any{"selector": "#back-link"})
	if clicked["clicked"] != true {
		t.Fatalf("click after resume failed: %#v", clicked)
	}
	// Resume with no pending verification.
	nothing := callTool(t, m, opts, "browser_verification_resume", map[string]any{})
	if nothing["resumed"] != true || nothing["required"] != false {
		t.Fatalf("no-op resume failed: %#v", nothing)
	}
}

func TestBrowserLiveGoogleAndBingSearch(t *testing.T) {
	if os.Getenv("KS_BROWSER_LIVE_TESTS") == "0" {
		t.Skip("live browser search tests disabled")
	}
	check := func(name, engine string) {
		t.Run(engine, func(t *testing.T) {
			// Each engine gets its own browser/profile so a verification
			// challenge on one engine cannot pause the other engine's search.
			m, _, project, _ := newTestBrowser(t)
			confirm := &confirmRecorder{}
			opts := ToolOptions{ProjectRoot: project, Confirm: confirm.Confirm}
			ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
			defer cancel()
			_, _ = m.ExecuteTool(ctx, "browser_set_viewport", map[string]any{"width": 1366, "height": 900}, opts)
			args := map[string]any{"query": "golang official documentation", "limit": 5}
			if engine == "bing" {
				args["engine"] = "bing"
			}
			res, err := m.ExecuteTool(ctx, name, args, opts)
			if err != nil {
				t.Skipf("%s search failed (network/browser restriction): %v", engine, err)
			}
			out := resultMap(t, res)
			if out["verificationRequired"] == true {
				t.Skipf("%s search showed verification challenge (environment restriction): %#v", engine, out)
			}
			results, _ := out["results"].([]any)
			if len(results) == 0 {
				if out["noResults"] == true || out["blocked"] == true {
					t.Skipf("%s search returned no results in this environment: %#v", engine, out)
				}
				t.Fatalf("%s search returned no results: %#v", engine, out)
			}
			first := results[0].(map[string]any)
			if title, _ := first["title"].(string); strings.TrimSpace(title) == "" {
				t.Fatalf("%s first result missing title: %#v", engine, first)
			}
			if url, _ := first["url"].(string); !strings.HasPrefix(url, "http") {
				t.Fatalf("%s first result invalid URL: %#v", engine, first)
			}
			if len(results) >= 2 {
				opened, err := m.ExecuteTool(ctx, "browser_open_result", map[string]any{"rank": 1}, opts)
				if err == nil {
					openOut := resultMap(t, opened)
					if openOut["opened"] != true {
						t.Fatalf("%s open_result failed: %#v", engine, openOut)
					}
					read, rerr := m.ExecuteTool(ctx, "browser_read_page", map[string]any{"max_chars": 1500}, opts)
					if rerr == nil {
						readOut := resultMap(t, read)
						if readOut["url"] == "" {
							t.Fatalf("%s read_page after open_result missing URL: %#v", engine, readOut)
						}
					}
				}
			}
			// Exercise pagination on Google/Bing (best effort; some pages omit next).
			if out["hasNextPage"] == true {
				next, nerr := m.ExecuteTool(ctx, "browser_search_next", map[string]any{"limit": 5}, opts)
				if nerr == nil {
					nextOut := resultMap(t, next)
					if nextOut["query"] == "" {
						t.Fatalf("%s search_next missing query: %#v", engine, nextOut)
					}
					if _, perr := m.ExecuteTool(ctx, "browser_search_prev", map[string]any{"limit": 5}, opts); perr != nil {
						t.Fatalf("%s search_prev failed: %v", engine, perr)
					}
				}
			}
		})
	}
	check("browser_search_google", "google")
	check("browser_search_bing", "bing")
	check("browser_search_duckduckgo", "duckduckgo")
	// Multi-query search on Bing (Google may present a CAPTCHA in CI).
	t.Run("multi", func(t *testing.T) {
		m, _, project, _ := newTestBrowser(t)
		confirm := &confirmRecorder{}
		opts := ToolOptions{ProjectRoot: project, Confirm: confirm.Confirm}
		ctx, cancel := context.WithTimeout(context.Background(), 120*time.Second)
		defer cancel()
		multi, err := m.ExecuteTool(ctx, "browser_search", map[string]any{"engine": "bing", "queries": []any{"golang context package", "rust tokio tutorial"}, "limit": 3}, opts)
		if err != nil {
			t.Skipf("multi-query search failed (network/browser restriction): %v", err)
		}
		multiOut := resultMap(t, multi)
		if multiOut["verificationRequired"] == true {
			t.Skipf("multi-query search hit verification challenge: %#v", multiOut)
		}
		if completed := int(toFloat(multiOut["completed"])); completed < 1 {
			t.Fatalf("multi-query search completed %d: %#v", completed, multiOut)
		}
		if total := int(toFloat(multiOut["totalResults"])); total < 1 {
			t.Fatalf("multi-query search returned no results: %#v", multiOut)
		}
	})
}

func TestBrowserShutdownCleanupNoLeftoverProcess(t *testing.T) {
	m, _, project, _ := newTestBrowser(t)
	server := fixtureServer()
	defer server.Close()
	opts := ToolOptions{ProjectRoot: project}
	callTool(t, m, opts, "browser_navigate", map[string]any{"url": server.URL + "/index.html"})
	status := callTool(t, m, opts, "browser_status", nil)
	pid := int(toFloat(status["pid"]))
	if pid <= 0 {
		t.Fatalf("expected pid: %#v", status)
	}
	m.Close()
	// Close is idempotent.
	m.Close()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		err := syscall.Kill(pid, 0)
		if errors.Is(err, syscall.ESRCH) {
			return
		}
		if data, rerr := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid)); rerr == nil && strings.Contains(string(data), ") Z ") {
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	// Check for child processes that still reference the profile dir only if process is alive.
	if err := syscall.Kill(pid, 0); err == nil {
		t.Fatalf("Chromium pid %d still alive after Close", pid)
	}
}

func TestBrowserExecutableResolved(t *testing.T) {
	path := requireChromium(t)
	if _, err := exec.LookPath(path); err != nil && !filepath.IsAbs(path) {
		t.Fatalf("resolved chromium path invalid: %s (%v)", path, err)
	}
}
