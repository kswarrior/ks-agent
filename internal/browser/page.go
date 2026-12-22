package browser

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"path/filepath"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"
)

func (m *Manager) normalizeURL(raw, projectRoot string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", errors.New("url is required")
	}
	if raw == "about:blank" {
		return raw, nil
	}
	lower := strings.ToLower(raw)
	if strings.HasPrefix(lower, "about:") {
		return "", fmt.Errorf("unsupported about: URL %q (only about:blank is allowed)", raw)
	}
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Scheme == "" {
		if strings.ContainsAny(raw, " \t\r\n") {
			return "", fmt.Errorf("invalid URL %q: include a scheme such as https://", raw)
		}
		parsed, err = url.Parse("https://" + raw)
		if err != nil {
			return "", fmt.Errorf("invalid URL %q: %v", raw, err)
		}
	}
	scheme := strings.ToLower(parsed.Scheme)
	switch scheme {
	case "http", "https":
		if strings.TrimSpace(parsed.Host) == "" {
			return "", fmt.Errorf("invalid URL %q: missing host", raw)
		}
		return parsed.String(), nil
	case "file":
		path, err := fileURLPath(parsed)
		if err != nil {
			return "", err
		}
		if strings.TrimSpace(projectRoot) == "" {
			return "", errors.New("file:// URLs are only allowed inside an approved project directory")
		}
		root, err := filepath.Abs(projectRoot)
		if err != nil {
			return "", err
		}
		allowed, err := pathWithinRoot(path, root)
		if err != nil || !allowed {
			return "", errors.New("file:// URLs are only allowed inside the current project directory")
		}
		return parsed.String(), nil
	case "javascript", "chrome", "chrome-extension", "devtools", "edge", "view-source", "chrome-untrusted", "blob":
		return "", fmt.Errorf("scheme %q is not allowed for navigation", scheme)
	case "data":
		if strings.HasPrefix(lower, "data:text/html") || strings.HasPrefix(lower, "data:text/plain") {
			return raw, nil
		}
		return "", errors.New("only data:text/html and data:text/plain URLs are allowed")
	default:
		return "", fmt.Errorf("unsupported URL scheme %q (use http, https, about:blank, or file:// inside the project)", scheme)
	}
}

func fileURLPath(parsed *url.URL) (string, error) {
	if parsed.Host != "" && parsed.Host != "localhost" {
		return "", errors.New("remote file:// hosts are not allowed")
	}
	path, err := url.PathUnescape(parsed.Path)
	if err != nil {
		return "", err
	}
	if path == "" {
		return "", errors.New("file:// URL is missing a path")
	}
	abs, err := filepath.Abs(filepath.FromSlash(path))
	if err != nil {
		return "", err
	}
	if resolved, err := filepath.EvalSymlinks(abs); err == nil {
		abs = resolved
	}
	return abs, nil
}

func pathWithinRoot(path, root string) (bool, error) {
	if root == "" {
		return false, nil
	}
	rootAbs, err := filepath.Abs(root)
	if err != nil {
		return false, err
	}
	// Resolve symlinks on the deepest existing ancestor so a not-yet-created
	// file under a symlinked directory inside the root cannot escape it.
	resolveExisting := func(p string) string {
		if resolved, err := filepath.EvalSymlinks(p); err == nil {
			return resolved
		}
		suffix := []string{}
		dir := p
		for {
			parent := filepath.Dir(dir)
			if parent == dir {
				return p
			}
			suffix = append([]string{filepath.Base(dir)}, suffix...)
			if resolved, err := filepath.EvalSymlinks(parent); err == nil {
				return filepath.Join(append([]string{resolved}, suffix...)...)
			}
			dir = parent
		}
	}
	rootAbs = resolveExisting(rootAbs)
	pathAbs, err := filepath.Abs(path)
	if err != nil {
		return false, err
	}
	pathAbs = resolveExisting(pathAbs)
	rel, err := filepath.Rel(rootAbs, pathAbs)
	if err != nil {
		return false, nil
	}
	if rel == "." {
		return true, nil
	}
	if rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return false, nil
	}
	return true, nil
}

func (m *Manager) navigateTo(ctx context.Context, t *tab, targetURL, waitUntil string, timeout time.Duration) (map[string]any, error) {
	if t == nil {
		return nil, errors.New("no active page")
	}
	waitUntil = strings.ToLower(strings.TrimSpace(waitUntil))
	if waitUntil == "" {
		waitUntil = "load"
	}
	var result struct {
		FrameID   string `json:"frameId"`
		LoaderID  string `json:"loaderId"`
		ErrorText string `json:"errorText"`
	}
	t.mu.Lock()
	t.search = nil
	t.lastNetAt = 0
	t.lastStatus = 0
	t.mu.Unlock()
	if err := m.tabCall(ctx, t, "Page.navigate", map[string]any{"url": targetURL}, &result); err != nil {
		return nil, err
	}
	if strings.TrimSpace(result.ErrorText) != "" {
		return nil, fmt.Errorf("navigation failed: %s", result.ErrorText)
	}
	if waitUntil == "commit" {
		sleepCtx(ctx, 150*time.Millisecond)
	} else {
		if err := m.waitSettle(ctx, t, timeout, waitUntil == "networkidle"); err != nil {
			// Keep going when the document is at least interactive; otherwise surface the error.
			if !strings.Contains(err.Error(), "timed out") {
				return nil, err
			}
		}
	}
	m.syncTabs(ctx)
	brief := m.pageBrief(ctx, t)
	// History recording happens in the Page.frameNavigated handler so
	// click/redirect/back navigations are captured too (no duplicates).
	verification := m.detectAndStoreVerification(ctx, t)
	out := map[string]any{
		"url":        brief.URL,
		"title":      brief.Title,
		"readyState": brief.ReadyState,
		"statusCode": brief.StatusCode,
		"waitedFor":  waitUntil,
	}
	if verification != nil {
		out["verificationRequired"] = true
		out["verification"] = verification
		out["message"] = verification.Message
	}
	return out, nil
}

func (m *Manager) toolNavigate(ctx context.Context, args map[string]any, opts ToolOptions) (any, error) {
	t, err := m.tabForArgs(ctx, args)
	if err != nil {
		return nil, err
	}
	target := firstNonEmpty(argString(args, "url"), argString(args, "href"))
	if target == "" {
		return nil, errors.New("url is required")
	}
	normalized, err := m.normalizeURL(target, opts.ProjectRoot)
	if err != nil {
		return nil, err
	}
	timeout := normalizeTimeout(args, "timeout_ms", 30000, 180000)
	waitUntil := firstNonEmpty(argString(args, "wait_until"), argString(args, "waitUntil"), "load")
	return m.navigateTo(ctx, t, normalized, waitUntil, timeout)
}

func (m *Manager) toolGoBack(ctx context.Context, args map[string]any, _ ToolOptions) (any, error) {
	t, err := m.tabForArgs(ctx, args)
	if err != nil {
		return nil, err
	}
	timeout := normalizeTimeout(args, "timeout_ms", 30000, 180000)
	// Fetch history entries to find the previous entry id reliably.
	var history struct {
		CurrentIndex int `json:"currentIndex"`
		Entries      []struct {
			ID    int    `json:"id"`
			URL   string `json:"url"`
			Title string `json:"title"`
		} `json:"entries"`
	}
	if err := m.tabCall(ctx, t, "Page.getNavigationHistory", nil, &history); err != nil {
		return nil, err
	}
	if history.CurrentIndex <= 0 || history.CurrentIndex >= len(history.Entries) {
		return nil, errors.New("no previous page in this tab's history")
	}
	entry := history.Entries[history.CurrentIndex-1]
	if err := m.tabCall(ctx, t, "Page.navigateToHistoryEntry", map[string]any{"entryId": entry.ID}, nil); err != nil {
		return nil, err
	}
	_ = m.waitSettle(ctx, t, timeout, false)
	m.syncTabs(ctx)
	brief := m.pageBrief(ctx, t)
	out := map[string]any{"action": "back", "url": brief.URL, "title": brief.Title, "readyState": brief.ReadyState}
	if v := m.detectAndStoreVerification(ctx, t); v != nil {
		out["verificationRequired"] = true
		out["verification"] = v
	}
	return out, nil
}

func (m *Manager) toolGoForward(ctx context.Context, args map[string]any, _ ToolOptions) (any, error) {
	t, err := m.tabForArgs(ctx, args)
	if err != nil {
		return nil, err
	}
	timeout := normalizeTimeout(args, "timeout_ms", 30000, 180000)
	var history struct {
		CurrentIndex int `json:"currentIndex"`
		Entries      []struct {
			ID    int    `json:"id"`
			URL   string `json:"url"`
			Title string `json:"title"`
		} `json:"entries"`
	}
	if err := m.tabCall(ctx, t, "Page.getNavigationHistory", nil, &history); err != nil {
		return nil, err
	}
	if history.CurrentIndex+1 >= len(history.Entries) {
		return nil, errors.New("no next page in this tab's history")
	}
	entry := history.Entries[history.CurrentIndex+1]
	if err := m.tabCall(ctx, t, "Page.navigateToHistoryEntry", map[string]any{"entryId": entry.ID}, nil); err != nil {
		return nil, err
	}
	_ = m.waitSettle(ctx, t, timeout, false)
	m.syncTabs(ctx)
	brief := m.pageBrief(ctx, t)
	out := map[string]any{"action": "forward", "url": brief.URL, "title": brief.Title, "readyState": brief.ReadyState}
	if v := m.detectAndStoreVerification(ctx, t); v != nil {
		out["verificationRequired"] = true
		out["verification"] = v
	}
	return out, nil
}

func (m *Manager) toolReload(ctx context.Context, args map[string]any, _ ToolOptions) (any, error) {
	t, err := m.tabForArgs(ctx, args)
	if err != nil {
		return nil, err
	}
	timeout := normalizeTimeout(args, "timeout_ms", 30000, 180000)
	ignoreCache := argBool(args, "ignore_cache", false)
	if err := m.tabCall(ctx, t, "Page.reload", map[string]any{"ignoreCache": ignoreCache}, nil); err != nil {
		return nil, err
	}
	_ = m.waitSettle(ctx, t, timeout, false)
	m.syncTabs(ctx)
	brief := m.pageBrief(ctx, t)
	out := map[string]any{"action": "reload", "url": brief.URL, "title": brief.Title, "readyState": brief.ReadyState}
	if v := m.detectAndStoreVerification(ctx, t); v != nil {
		out["verificationRequired"] = true
		out["verification"] = v
	}
	return out, nil
}

func (m *Manager) toolStop(ctx context.Context, args map[string]any, _ ToolOptions) (any, error) {
	t, err := m.tabForArgs(ctx, args)
	if err != nil {
		return nil, err
	}
	if err := m.tabCall(ctx, t, "Page.stopLoading", nil, nil); err != nil {
		return nil, err
	}
	brief := m.pageBrief(ctx, t)
	return map[string]any{"action": "stop", "url": brief.URL, "title": brief.Title, "readyState": brief.ReadyState}, nil
}

func (m *Manager) toolScroll(ctx context.Context, args map[string]any, _ ToolOptions) (any, error) {
	t, err := m.tabForArgs(ctx, args)
	if err != nil {
		return nil, err
	}
	direction := strings.ToLower(firstNonEmpty(argString(args, "direction"), "down"))
	amount := argInt(args, "amount", 0, 0, 100000)
	selector := argString(args, "selector")
	if selector != "" || argString(args, "text") != "" {
		var meta map[string]any
		body := `
const el = __ks.resolve(args);
const r = el.getBoundingClientRect();
const after = el.getBoundingClientRect();
return {scrollIntoView:true, selector: __ks.selector(el), rect:{x:Math.round(after.x),y:Math.round(after.y),width:Math.round(after.width),height:Math.round(after.height)}, scrollX:Math.round(window.scrollX||0), scrollY:Math.round(window.scrollY||0)};
`
		if err := m.evalScript(ctx, t, map[string]any{"selector": selector, "text": firstNonEmpty(argString(args, "text"), ""), "align": argString(args, "align")}, body, &meta); err != nil {
			return nil, err
		}
		sleepCtx(ctx, 120*time.Millisecond)
		metrics := m.scrollMetrics(ctx, t)
		metrics["scrolledTo"] = meta
		return metrics, nil
	}
	// Get viewport size and current metrics.
	viewport := m.scrollMetrics(ctx, t)
	innerHeight := int(toFloat(viewport["innerHeight"]))
	innerWidth := int(toFloat(viewport["innerWidth"]))
	if amount <= 0 {
		if direction == "left" || direction == "right" {
			amount = maxInt(300, innerWidth*3/4)
		} else {
			amount = maxInt(300, innerHeight*3/4)
		}
	}
	switch direction {
	case "top", "bottom":
		expr := "window.scrollTo(0, 0)"
		if direction == "bottom" {
			expr = "window.scrollTo(0, Math.max(document.documentElement.scrollHeight, document.body ? document.body.scrollHeight : 0))"
		}
		_, _ = m.evalJSON(ctx, t, expr+"; true")
	case "left", "right":
		deltaX := amount
		if direction == "left" {
			deltaX = -amount
		}
		_ = m.tabCall(ctx, t, "Input.dispatchMouseEvent", map[string]any{
			"type": "mouseWheel", "x": innerWidth / 2, "y": innerHeight / 2, "deltaX": deltaX, "deltaY": 0,
		}, nil)
	case "down", "up", "page_down", "page_up":
		deltaY := amount
		if strings.Contains(direction, "up") {
			deltaY = -amount
		}
		_ = m.tabCall(ctx, t, "Input.dispatchMouseEvent", map[string]any{
			"type": "mouseWheel", "x": innerWidth / 2, "y": innerHeight / 2, "deltaX": 0, "deltaY": deltaY,
		}, nil)
	default:
		return nil, fmt.Errorf("unsupported direction %q (use down, up, top, bottom, left, right)", direction)
	}
	sleepCtx(ctx, 180*time.Millisecond)
	metrics := m.scrollMetrics(ctx, t)
	metrics["direction"] = direction
	return metrics, nil
}

func (m *Manager) scrollMetrics(ctx context.Context, t *tab) map[string]any {
	body := `
const doc = document.documentElement;
const body = document.body || doc;
return {
  scrollX: Math.round(window.scrollX || 0),
  scrollY: Math.round(window.scrollY || 0),
  innerWidth: window.innerWidth || 0,
  innerHeight: window.innerHeight || 0,
  scrollWidth: Math.max(doc.scrollWidth || 0, body.scrollWidth || 0),
  scrollHeight: Math.max(doc.scrollHeight || 0, body.scrollHeight || 0),
  atTop: (window.scrollY || 0) <= 1,
  atBottom: (window.scrollY || 0) + (window.innerHeight || 0) >= Math.max(doc.scrollHeight || 0, body.scrollHeight || 0) - 2,
  atLeft: (window.scrollX || 0) <= 1,
  atRight: (window.scrollX || 0) + (window.innerWidth || 0) >= Math.max(doc.scrollWidth || 0, body.scrollWidth || 0) - 2
};
`
	var out map[string]any
	if err := m.evalScript(ctx, t, nil, body, &out); err != nil {
		return map[string]any{"error": err.Error()}
	}
	return out
}

func toFloat(value any) float64 {
	switch typed := value.(type) {
	case float64:
		return typed
	case int:
		return float64(typed)
	case int64:
		return float64(typed)
	case json.Number:
		f, _ := typed.Float64()
		return f
	}
	return 0
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}

func (m *Manager) toolWait(ctx context.Context, args map[string]any, _ ToolOptions) (any, error) {
	// Validate an explicit tab_id if the caller supplied one (the wait
	// itself does not need the tab, but a typo'd id should error loudly).
	if argString(args, "tab_id") != "" {
		if _, err := m.tabForArgs(ctx, args); err != nil {
			return nil, err
		}
	}
	ms := argInt(args, "ms", argInt(args, "milliseconds", 500, 0, 60000), 0, 60000)
	if !sleepCtx(ctx, time.Duration(ms)*time.Millisecond) {
		return nil, ctx.Err()
	}
	return map[string]any{"waitedMs": ms}, nil
}

func (m *Manager) toolWaitFor(ctx context.Context, args map[string]any, _ ToolOptions) (any, error) {
	t, err := m.tabForArgs(ctx, args)
	if err != nil {
		return nil, err
	}
	timeout := normalizeTimeout(args, "timeout_ms", 15000, 180000)
	selector := argString(args, "selector")
	state := strings.ToLower(firstNonEmpty(argString(args, "state"), "visible"))
	text := argString(args, "text")
	textGone := argString(args, "text_gone")
	urlContains := argString(args, "url_contains")
	fn := argString(args, "function")
	loadState := strings.ToLower(argString(args, "load_state"))
	networkIdle := argBool(args, "network_idle", false)
	if selector == "" && text == "" && textGone == "" && urlContains == "" && fn == "" && loadState == "" && !networkIdle {
		return nil, errors.New("provide at least one wait condition: selector, text, text_gone, url_contains, function, load_state, or network_idle")
	}
	started := time.Now()
	deadline := started.Add(timeout)
	var lastState string
	for {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		ok := true
		detail := map[string]any{}
		if selector != "" {
			body := `
let list = [];
try { list = Array.from(document.querySelectorAll(args.selector)); } catch (e) { return {ok:false, error:'Invalid selector'}; }
const state = args.state;
let matched = false;
if (state === 'attached') matched = list.length > 0;
else if (state === 'detached') matched = list.length === 0;
else if (state === 'hidden') matched = list.length === 0 || !list.some(__ks.visible);
else matched = list.some(__ks.visible);
return {ok: matched, count: list.length, visible: list.filter(__ks.visible).length};
`
			var res struct {
				OK      bool   `json:"ok"`
				Count   int    `json:"count"`
				Visible int    `json:"visible"`
				Error   string `json:"error"`
			}
			if err := m.evalScript(ctx, t, map[string]any{"selector": selector, "state": state}, body, &res); err == nil {
				detail["selector"] = res
				if !res.OK {
					ok = false
					lastState = fmt.Sprintf("selector %s: count=%d visible=%d", selector, res.Count, res.Visible)
				}
			} else {
				ok = false
				lastState = err.Error()
			}
		}
		if text != "" {
			body := `const body = document.body ? (document.body.innerText || '') : ''; return {found: body.toLowerCase().includes(String(args.text).toLowerCase())};`
			var res struct {
				Found bool `json:"found"`
			}
			if err := m.evalScript(ctx, t, map[string]any{"text": text}, body, &res); err == nil {
				detail["text"] = res.Found
				if !res.Found {
					ok = false
					lastState = "text not found: " + text
				}
			} else {
				ok = false
				lastState = err.Error()
			}
		}
		if textGone != "" {
			body := `const body = document.body ? (document.body.innerText || '') : ''; return {gone: !body.toLowerCase().includes(String(args.text).toLowerCase())};`
			var res struct {
				Gone bool `json:"gone"`
			}
			if err := m.evalScript(ctx, t, map[string]any{"text": textGone}, body, &res); err == nil {
				detail["textGone"] = res.Gone
				if !res.Gone {
					ok = false
					lastState = "text still present: " + textGone
				}
			} else {
				ok = false
				lastState = err.Error()
			}
		}
		if urlContains != "" {
			brief := m.pageBrief(ctx, t)
			matched := strings.Contains(brief.URL, urlContains)
			detail["url"] = brief.URL
			if !matched {
				ok = false
				lastState = "url does not contain " + urlContains + " (" + brief.URL + ")"
			}
		}
		if fn != "" {
			var res struct {
				Truthy bool   `json:"truthy"`
				Value  string `json:"value"`
				Error  string `json:"error"`
			}
			expr := jsScript(map[string]any{"function": fn}, `
let value;
try {
  value = await (eval('(async () => (' + args.function + '))()'));
  let printable = value;
  if (typeof value === 'object' && value !== null) { try { printable = JSON.stringify(value); } catch (e) { printable = String(value); } }
  return {truthy: !!value, value: printable == null ? '' : String(printable).slice(0, 500)};
} catch (e) { return {truthy:false, error:String(e && e.message || e)}; }
`)
			if err2 := m.evalJSONInto(ctx, t, expr, &res); err2 == nil {
				detail["function"] = res
				if !res.Truthy {
					ok = false
					lastState = "function returned falsy" + firstNonEmpty(res.Error, "")
				}
			} else {
				ok = false
				lastState = err2.Error()
			}
		}
		if loadState != "" {
			brief := m.pageBrief(ctx, t)
			switch loadState {
			case "domcontentloaded", "interactive":
				if !(brief.ReadyState == "interactive" || brief.ReadyState == "complete") {
					ok = false
				}
			case "load", "complete":
				if brief.ReadyState != "complete" {
					ok = false
				}
			case "networkidle":
				t.mu.Lock()
				lastNet := t.lastNetAt
				t.mu.Unlock()
				if brief.ReadyState != "complete" || (lastNet > 0 && time.Since(time.UnixMilli(lastNet)) < 350*time.Millisecond) {
					ok = false
				}
			default:
				ok = false
			}
			detail["readyState"] = brief.ReadyState
			if !ok {
				lastState = "load state " + loadState + " not reached (readyState=" + brief.ReadyState + ")"
			}
		}
		if networkIdle && ok {
			t.mu.Lock()
			lastNet := t.lastNetAt
			t.mu.Unlock()
			if lastNet > 0 && time.Since(time.UnixMilli(lastNet)) < 350*time.Millisecond {
				ok = false
				lastState = "network is still active"
			}
		}
		if ok {
			brief := m.pageBrief(ctx, t)
			return map[string]any{
				"matched":  true,
				"waitedMs": time.Since(started).Milliseconds(),
				"detail":   detail,
				"url":      brief.URL,
				"title":    brief.Title,
			}, nil
		}
		if time.Now().After(deadline) {
			brief := m.pageBrief(ctx, t)
			return map[string]any{
				"matched":  false,
				"timeout":  true,
				"waitedMs": time.Since(started).Milliseconds(),
				"message": "timed out waiting for condition" + func() string {
					if lastState != "" {
						return ": " + lastState
					}
					return ""
				}(),
				"detail": detail,
				"url":    brief.URL,
				"title":  brief.Title,
			}, nil
		}
		if !sleepCtx(ctx, 150*time.Millisecond) {
			return nil, ctx.Err()
		}
	}
}

func (m *Manager) evalJSONInto(ctx context.Context, t *tab, expression string, out any) error {
	value, err := m.evalJSON(ctx, t, expression)
	if err != nil {
		return err
	}
	if out == nil || value == nil {
		return nil
	}
	data, err := json.Marshal(value)
	if err != nil {
		return err
	}
	return json.Unmarshal(data, out)
}

// ---------------------------------------------------------------------------
// Page understanding / reading
// ---------------------------------------------------------------------------

func (m *Manager) toolPageInfo(ctx context.Context, args map[string]any, _ ToolOptions) (any, error) {
	t, err := m.tabForArgs(ctx, args)
	if err != nil {
		return nil, err
	}
	body := `
const doc = document.documentElement;
const body = document.body || doc;
const metas = {};
document.querySelectorAll('meta').forEach((meta) => {
  const key = meta.getAttribute('name') || meta.getAttribute('property') || meta.getAttribute('http-equiv');
  if (key) metas[key] = (meta.getAttribute('content') || '').slice(0, 500);
});
let canonical = '';
const canon = document.querySelector('link[rel="canonical"]');
if (canon) canonical = canon.href || '';
let description = '';
const desc = document.querySelector('meta[name="description"]');
if (desc) description = desc.getAttribute('content') || '';
return {
  url: location.href || '',
  title: document.title || '',
  readyState: document.readyState || '',
  lang: document.documentElement.lang || '',
  charset: document.characterSet || '',
  referrer: document.referrer || '',
  canonical,
  description,
  meta: metas,
  viewport: {width: window.innerWidth || 0, height: window.innerHeight || 0, devicePixelRatio: window.devicePixelRatio || 1},
  scroll: {x: Math.round(window.scrollX || 0), y: Math.round(window.scrollY || 0), width: Math.max(doc.scrollWidth || 0, body.scrollWidth || 0), height: Math.max(doc.scrollHeight || 0, body.scrollHeight || 0)},
  historyLength: history.length || 0,
  contentType: document.contentType || ''
};
`
	var out map[string]any
	if err := m.evalScript(ctx, t, nil, body, &out); err != nil {
		return nil, err
	}
	brief := m.pageBrief(ctx, t)
	out["statusCode"] = brief.StatusCode
	out["tabId"] = t.id
	if v := m.detectAndStoreVerification(ctx, t); v != nil {
		out["verificationRequired"] = true
		out["verification"] = v
	}
	return out, nil
}

func (m *Manager) toolSnapshot(ctx context.Context, args map[string]any, _ ToolOptions) (any, error) {
	t, err := m.tabForArgs(ctx, args)
	if err != nil {
		return nil, err
	}
	limit := argInt(args, "limit", 120, 1, 400)
	includeText := argBool(args, "include_text", true)
	params := map[string]any{"limit": limit, "include_text": includeText}
	body := `
const limit = Number(args.limit) || 120;
const clean = __ks.clean;
const headings = Array.from(document.querySelectorAll('h1,h2,h3,h4,h5,h6')).filter(__ks.visible).slice(0, 30).map((el) => ({
  level: Number(el.tagName.slice(1)),
  text: clean(el.innerText).slice(0, 200),
  selector: __ks.selector(el)
}));
const formsOut = [];
for (const form of Array.from(document.querySelectorAll('form')).filter(__ks.visible).slice(0, 20)) {
  const fm = __ks.formMeta(form);
  if (fm) formsOut.push(fm);
}
const selectorList = 'a,button,input,select,textarea,summary,[role="button"],[role="link"],[role="checkbox"],[role="radio"],[role="tab"],[role="menuitem"],[role="switch"],[role="searchbox"],[role="combobox"],[contenteditable="true"],[onclick]';
const all = Array.from(document.querySelectorAll(selectorList));
const seen = new Set();
const elements = [];
for (const el of all) {
  if (elements.length >= limit) break;
  if (seen.has(el)) continue;
  if (!__ks.visible(el)) continue;
  const tag = el.tagName.toLowerCase();
  if (!['a','button','input','select','textarea','summary'].includes(tag) && el.getAttribute('role') === '' && !el.isContentEditable && el.querySelector && el.querySelector('a,button,input,select,textarea')) continue;
  seen.add(el);
  const info = __ks.fieldInfo(el);
  const meta = __ks.meta(el);
  const item = {
    index: elements.length,
    tag: meta.tag,
    type: meta.type || undefined,
    role: meta.role || undefined,
    text: meta.text || undefined,
    label: meta.label || undefined,
    name: meta.name || undefined,
    id: meta.id || undefined,
    placeholder: meta.placeholder || undefined,
    href: meta.href || undefined,
    selector: meta.selector,
    rect: meta.rect,
    visible: meta.visible,
    inViewport: meta.inViewport,
    disabled: meta.disabled || undefined,
    checked: meta.checked,
    required: info ? info.required || undefined : undefined,
    readOnly: info ? info.readOnly || undefined : undefined,
    sensitive: meta.sensitive || undefined,
    hasValue: info ? info.hasValue : undefined,
    options: info && info.options ? info.options.slice(0, 12) : undefined
  };
  elements.push(item);
}
let textExcerpt = '';
if (args.include_text) {
  textExcerpt = clean(document.body ? document.body.innerText : '').slice(0, 3000);
}
const alerts = Array.from(document.querySelectorAll('[role="alert"], [aria-live="assertive"], [aria-live="polite"]')).filter(__ks.visible).slice(0, 10).map((el) => clean(el.innerText).slice(0, 300)).filter(Boolean);
return {
  url: location.href || '',
  title: document.title || '',
  readyState: document.readyState || '',
  description: (document.querySelector('meta[name="description"]') || {}).content || '',
  headings,
  elements,
  forms: formsOut,
  elementCount: all.length,
  truncated: all.length > elements.length || elements.length >= limit,
  textExcerpt,
  alerts
};
`
	var out map[string]any
	if err := m.evalScript(ctx, t, params, body, &out); err != nil {
		return nil, err
	}
	out["tabId"] = t.id
	if v := m.detectAndStoreVerification(ctx, t); v != nil {
		out["verificationRequired"] = true
		out["verification"] = v
	}
	return out, nil
}

func (m *Manager) extractReadablePage(ctx context.Context, t *tab, args map[string]any) (map[string]any, error) {
	selector := argString(args, "selector")
	includeLinks := argBool(args, "include_links", true)
	maxLinks := argInt(args, "max_links", 80, 0, 300)
	params := map[string]any{"selector": selector, "include_links": includeLinks, "max_links": maxLinks}
	body := `
const clean = __ks.clean;
let root = document.body;
let rootSelector = 'body';
if (args.selector) {
  root = document.querySelector(args.selector);
  if (!root) throw new Error('No element matches selector "' + args.selector + '"');
  rootSelector = args.selector;
} else {
  const candidates = Array.from(document.querySelectorAll('main, article, [role="main"], #content, .content, .post, .article')).filter(__ks.visible);
  let best = null;
  for (const c of candidates) {
    const len = clean(c.innerText).length;
    if (len > 400 && (!best || len > clean(best.innerText).length)) best = c;
  }
  if (best) { root = best; rootSelector = __ks.selector(best); }
}
const clone = root.cloneNode(true);
clone.querySelectorAll('script,style,noscript,template,svg,canvas,iframe,object,embed,header,footer,nav,aside,[aria-hidden="true"],[role="navigation"],[role="banner"],[role="contentinfo"]').forEach((el) => el.remove());
const blocks = new Set(['P','DIV','SECTION','ARTICLE','MAIN','LI','UL','OL','TR','TABLE','BLOCKQUOTE','PRE','H1','H2','H3','H4','H5','H6','DT','DD','FIGCAPTION','ADDRESS']);
const parts = [];
const walkText = (node) => {
  if (node.nodeType === 3) { parts.push(node.nodeValue || ''); return; }
  if (node.nodeType !== 1) return;
  const tag = node.tagName.toUpperCase();
  if (tag === 'BR') { parts.push('\n'); return; }
  const isBlock = blocks.has(tag);
  if (isBlock) parts.push('\n');
  if (tag === 'LI') parts.push('- ');
  for (const child of Array.from(node.childNodes)) walkText(child);
  if (isBlock) parts.push('\n');
};
walkText(clone);
let text = parts.join('').replace(/\r/g, '').replace(/[ \t]+\n/g, '\n').replace(/[ \t]{2,}/g, ' ').replace(/\n{3,}/g, '\n\n').trim();
const headings = Array.from(root.querySelectorAll('h1,h2,h3,h4,h5,h6')).filter(__ks.visible).slice(0, 30).map((el) => ({ level: Number(el.tagName.slice(1)), text: clean(el.innerText).slice(0, 200) }));
const links = [];
if (args.include_links) {
  const seen = new Set();
  for (const a of Array.from(root.querySelectorAll('a[href]'))) {
    if (links.length >= (Number(args.max_links) || 80)) break;
    const href = a.href || '';
    if (!href || href.startsWith('javascript:')) continue;
    const key = href + '|' + clean(a.innerText).slice(0, 80);
    if (seen.has(key)) continue;
    seen.add(key);
    links.push({ text: clean(a.innerText || a.getAttribute('aria-label') || '').slice(0, 160), url: href });
  }
}
const meta = {};
document.querySelectorAll('meta[name],meta[property]').forEach((el) => {
  const key = el.getAttribute('name') || el.getAttribute('property');
  if (key && /^(description|og:title|og:description|og:site_name|author|article:published_time|keywords)$/i.test(key)) {
    meta[key] = (el.getAttribute('content') || '').slice(0, 500);
  }
});
let canonical = '';
const canon = document.querySelector('link[rel="canonical"]');
if (canon) canonical = canon.href || '';
return {
  url: location.href || '',
  title: document.title || '',
  lang: document.documentElement.lang || '',
  description: (document.querySelector('meta[name="description"]') || {}).content || '',
  canonical,
  meta,
  rootSelector,
  headings,
  links,
  text
};
`
	var out map[string]any
	if err := m.evalScript(ctx, t, params, body, &out); err != nil {
		return nil, err
	}
	text, _ := out["text"].(string)
	totalRunes := utf8.RuneCountInString(text)
	offset := argInt(args, "offset", 0, 0, 1<<30)
	maxChars := argInt(args, "max_chars", 12000, 200, 200000)
	runes := []rune(text)
	if offset > totalRunes {
		offset = totalRunes
	}
	end := offset + maxChars
	if end > totalRunes {
		end = totalRunes
	}
	sliced := string(runes[offset:end])
	out["text"] = redactSecrets(sliced)
	out["totalChars"] = totalRunes
	out["offset"] = offset
	out["returnedChars"] = end - offset
	out["truncated"] = end < totalRunes
	out["wordCount"] = len(strings.Fields(text))
	if !includeLinks {
		delete(out, "links")
	}
	return out, nil
}

func (m *Manager) toolReadPage(ctx context.Context, args map[string]any, opts ToolOptions) (any, error) {
	t, err := m.tabForArgs(ctx, args)
	if err != nil {
		return nil, err
	}
	includeLinks := argBool(args, "include_links", true)
	out, err := m.extractReadablePage(ctx, t, args)
	if err != nil {
		return nil, err
	}
	// extractReadablePage currently keeps links in the map.
	if !includeLinks {
		delete(out, "links")
	}
	out["tabId"] = t.id
	if v := m.detectAndStoreVerification(ctx, t); v != nil {
		out["verificationRequired"] = true
		out["verification"] = v
	}
	return out, nil
}

func (m *Manager) toolGetText(ctx context.Context, args map[string]any, _ ToolOptions) (any, error) {
	t, err := m.tabForArgs(ctx, args)
	if err != nil {
		return nil, err
	}
	selector := argString(args, "selector")
	maxChars := argInt(args, "max_chars", 10000, 100, 200000)
	body := `
const el = args.selector ? __ks.resolve({selector: args.selector, include_hidden: args.include_hidden}) : (document.body || document.documentElement);
if (!el) throw new Error('Element not found');
const text = (el.innerText || el.textContent || '').replace(/\r/g, '').trim();
return {url: location.href || '', title: document.title || '', selector: args.selector || 'body', text: text.slice(0, Number(args.max_chars) || 10000), totalChars: text.length};
`
	var out map[string]any
	if err := m.evalScript(ctx, t, map[string]any{"selector": selector, "max_chars": maxChars, "include_hidden": argBool(args, "include_hidden", false)}, body, &out); err != nil {
		return nil, err
	}
	if text, ok := out["text"].(string); ok {
		out["text"] = redactSecrets(text)
	}
	out["truncated"] = int(toFloat(out["totalChars"])) > maxChars
	return out, nil
}

func (m *Manager) toolGetHTML(ctx context.Context, args map[string]any, _ ToolOptions) (any, error) {
	t, err := m.tabForArgs(ctx, args)
	if err != nil {
		return nil, err
	}
	selector := argString(args, "selector")
	outer := argBool(args, "outer", true)
	maxChars := argInt(args, "max_chars", 20000, 200, 300000)
	body := `
const el = args.selector ? __ks.resolve({selector: args.selector, include_hidden: true}) : (document.documentElement);
if (!el) throw new Error('Element not found');
const html = args.outer ? el.outerHTML : el.innerHTML;
return {url: location.href || '', title: document.title || '', selector: args.selector || 'html', html: String(html || '').slice(0, Number(args.max_chars) || 20000), totalChars: String(html || '').length};
`
	var out map[string]any
	if err := m.evalScript(ctx, t, map[string]any{"selector": selector, "outer": outer, "max_chars": maxChars}, body, &out); err != nil {
		return nil, err
	}
	if html, ok := out["html"].(string); ok {
		out["html"] = redactSecrets(html)
	}
	out["truncated"] = int(toFloat(out["totalChars"])) > maxChars
	return out, nil
}

func (m *Manager) toolGetDOM(ctx context.Context, args map[string]any, _ ToolOptions) (any, error) {
	t, err := m.tabForArgs(ctx, args)
	if err != nil {
		return nil, err
	}
	selector := argString(args, "selector")
	depth := argInt(args, "depth", 5, 1, 12)
	maxNodes := argInt(args, "max_nodes", 300, 10, 2000)
	includeText := argBool(args, "include_text", true)
	body := `
const maxDepth = Number(args.depth) || 5;
const maxNodes = Number(args.max_nodes) || 300;
const skip = new Set(['SCRIPT','STYLE','NOSCRIPT','TEMPLATE','SVG','CANVAS','IFRAME','OBJECT','EMBED','HEAD']);
let count = 0;
let truncated = false;
const root = args.selector ? document.querySelector(args.selector) : document.body;
if (!root) throw new Error('Element not found');
const walk = (el, level) => {
  if (!el || el.nodeType !== 1 || skip.has(el.tagName)) return null;
  if (count >= maxNodes) { truncated = true; return null; }
  count++;
  const node = { tag: el.tagName.toLowerCase(), selector: __ks.selector(el) };
  if (el.id) node.id = el.id;
  const cls = typeof el.className === 'string' ? el.className.split(/\s+/).filter(Boolean).slice(0, 4).join(' ') : '';
  if (cls) node.class = cls;
  const role = el.getAttribute('role'); if (role) node.role = role;
  if (el.getAttribute('aria-label')) node.ariaLabel = el.getAttribute('aria-label');
  if (args.include_text && ['A','BUTTON','H1','H2','H3','H4','H5','H6','LABEL','SUMMARY','OPTION','INPUT','TEXTAREA','SELECT','P','LI','TD','TH','SPAN'].includes(el.tagName)) {
    let ownText = '';
    if (el.tagName === 'INPUT' || el.tagName === 'TEXTAREA') {
      // Never expose current form values (they may contain passwords, card
      // numbers or tokens); show only descriptive attributes.
      ownText = el.getAttribute('aria-label') || el.getAttribute('placeholder') || el.getAttribute('title') || '';
      if (!ownText && el.labels && el.labels.length) ownText = Array.from(el.labels).map((label) => label.innerText || '').join(' ');
    } else {
      ownText = el.innerText;
    }
    const text = __ks.clean(ownText).slice(0, 140);
    if (text) node.text = text;
  }
  if (level < maxDepth && el.children && el.children.length) {
    const children = [];
    for (const child of Array.from(el.children)) {
      const item = walk(child, level + 1);
      if (item) children.push(item);
      if (count >= maxNodes) { truncated = true; break; }
    }
    if (children.length) node.children = children;
  }
  return node;
};
const tree = walk(root, 0);
return {url: location.href || '', title: document.title || '', nodeCount: count, truncated, tree};
`
	var out map[string]any
	if err := m.evalScript(ctx, t, map[string]any{"selector": selector, "depth": depth, "max_nodes": maxNodes, "include_text": includeText}, body, &out); err != nil {
		return nil, err
	}
	return out, nil
}

func (m *Manager) toolQuery(ctx context.Context, args map[string]any, _ ToolOptions) (any, error) {
	t, err := m.tabForArgs(ctx, args)
	if err != nil {
		return nil, err
	}
	selector := argString(args, "selector")
	text := argString(args, "text")
	role := argString(args, "role")
	limit := argInt(args, "limit", 20, 1, 200)
	body := `
const limit = Number(args.limit) || 20;
let list = [];
if (args.selector) {
  list = Array.from(document.querySelectorAll(args.selector));
} else if (args.text) {
  const needle = __ks.clean(args.text).toLowerCase();
  const candidates = Array.from(document.querySelectorAll('a,button,[role],input,select,textarea,summary,h1,h2,h3,h4,h5,h6,li,p,td,th,span,div,label'));
  list = candidates.filter((el) => __ks.visible(el) && __ks.textOf(el).toLowerCase().includes(needle));
  if (list.length > limit) {
    const interactive = list.filter(__ks.isInteractive);
    if (interactive.length) list = interactive;
  }
} else if (args.role) {
  const role = String(args.role).toLowerCase();
  const needle = __ks.clean(args.name || '').toLowerCase();
  list = Array.from(document.querySelectorAll('[role="' + role + '"],' + role)).filter(__ks.visible);
  if (needle) list = list.filter((el) => __ks.clean(__ks.textOf(el) + ' ' + (el.getAttribute('aria-label') || '')).toLowerCase().includes(needle));
} else {
  throw new Error('Provide selector, text, or role (and optional name)');
}
const matches = list.map((el) => {
  const meta = __ks.meta(el);
  return {
    index: 0,
    tag: meta.tag,
    type: meta.type || undefined,
    role: meta.role || undefined,
    text: (meta.text || '').slice(0, 200) || undefined,
    label: meta.label || undefined,
    href: meta.href || undefined,
    selector: meta.selector,
    visible: meta.visible,
    inViewport: meta.inViewport,
    disabled: meta.disabled,
    rect: meta.rect,
    sensitive: meta.sensitive || undefined
  };
});
const limited = matches.slice(0, limit).map((item, index) => ({ ...item, index }));
return {url: location.href || '', title: document.title || '', total: list.length, returned: limited.length, matches: limited};
`
	var out map[string]any
	if err := m.evalScript(ctx, t, map[string]any{"selector": selector, "text": text, "role": role, "name": argString(args, "name"), "limit": limit}, body, &out); err != nil {
		return nil, err
	}
	return out, nil
}

func (m *Manager) toolGetAttributes(ctx context.Context, args map[string]any, _ ToolOptions) (any, error) {
	t, err := m.tabForArgs(ctx, args)
	if err != nil {
		return nil, err
	}
	body := `
const el = __ks.resolve(args);
const attrs = {};
const secretAttr = /^(value|data-.*(token|secret|password|key)|aria-valuetext)$/i;
const type = (el.getAttribute('type') || '').toLowerCase();
for (const attr of Array.from(el.attributes || [])) {
  let value = attr.value;
  if (attr.name.toLowerCase() === 'value' || attr.name.toLowerCase() === 'style' && value.length > 600) {
    if (type === 'password' || /token|secret|password|key/i.test(attr.value)) {
      attrs[attr.name] = '[REDACTED]';
      continue;
    }
    if (attr.name.toLowerCase() === 'style') value = value.slice(0, 600);
  }
  if (/token|secret|password|auth|key/i.test(attr.value) && attr.name.toLowerCase() !== 'type') {
    attrs[attr.name] = '[REDACTED]';
    continue;
  }
  attrs[attr.name] = value.slice(0, 1000);
}
const meta = __ks.meta(el);
const style = getComputedStyle(el);
const r = el.getBoundingClientRect();
return {
  url: location.href || '',
  tag: meta.tag,
  selector: meta.selector,
  attributes: attrs,
  text: meta.text,
  label: meta.label,
  value: type === 'password' || meta.sensitive ? '[REDACTED]' : (el.isContentEditable ? __ks.clean(el.innerText).slice(0, 300) : (el.value !== undefined ? String(el.value).slice(0, 300) : undefined)),
  checked: meta.checked,
  disabled: meta.disabled,
  rect: meta.rect,
  visible: meta.visible,
  styles: {
    display: style.display, visibility: style.visibility, position: style.position,
    overflow: style.overflow, zIndex: style.zIndex, pointerEvents: style.pointerEvents,
    fontSize: style.fontSize, color: style.color, backgroundColor: style.backgroundColor
  },
  form: meta.form
};
`
	var out map[string]any
	if err := m.evalScript(ctx, t, args, body, &out); err != nil {
		return nil, err
	}
	return out, nil
}

func (m *Manager) toolEvaluate(ctx context.Context, args map[string]any, opts ToolOptions) (any, error) {
	t, err := m.tabForArgs(ctx, args)
	if err != nil {
		return nil, err
	}
	if err := m.verificationGuard(t); err != nil {
		return nil, err
	}
	expression := argRawString(args, "expression")
	if strings.TrimSpace(expression) == "" {
		expression = argRawString(args, "script")
	}
	if strings.TrimSpace(expression) == "" {
		return nil, errors.New("expression is required")
	}
	if looksMutatingExpression(expression) {
		approved, err := requireConfirmation(ctx, opts, UserPrompt{
			Header:   "Confirm browser script",
			Question: fmt.Sprintf("The assistant wants to run a page script that may modify data or trigger an action on the current page.\n\nScript preview:\n%s\n\nAllow this script to run?", redactSecrets(truncateText(expression, 500))),
			Options:  []string{"Confirm", "Cancel"},
		})
		if err != nil {
			return nil, err
		}
		if !approved {
			return map[string]any{"executed": false, "cancelled": true, "message": "User declined the script execution."}, nil
		}
	}
	out, err := m.evalRaw(ctx, t, expression, true)
	if err != nil {
		return nil, fmt.Errorf("JavaScript error: %w", err)
	}
	var result any
	if len(out.Result.Value) > 0 {
		result = redactValue(mustDecodeJSON(out.Result.Value))
	} else {
		result = redactValue(firstNonEmpty(out.Result.Description, out.Result.Type, "undefined"))
	}
	// Release remote object if returned by value wasn't possible.
	if out.Result.ObjectID != "" {
		_ = m.tabCall(ctx, t, "Runtime.releaseObject", map[string]any{"objectId": out.Result.ObjectID}, nil)
	}
	return map[string]any{
		"executed": true,
		"type":     out.Result.Type,
		"result":   result,
		"url":      m.mustCurrentURL(ctx, t),
	}, nil
}

func mustDecodeJSON(raw json.RawMessage) any {
	var value any
	if err := json.Unmarshal(raw, &value); err != nil {
		return string(raw)
	}
	return value
}

func looksMutatingExpression(expression string) bool {
	lower := strings.ToLower(expression)
	mutating := []string{
		".click(", ".submit(", "requestsubmit(", "dispatchevent(", "fetch(", "xmlhttprequest",
		"navigator.sendbeacon", "location.assign", "location.replace", "window.open(",
		"document.cookie=", "setitem(", "removeitem(", "localstorage.clear", "sessionstorage.clear",
		"delete ", "postmessage(", "createelement('form')", `createelement("form")`,
		".innerhtml =", ".innerhtml=", ".outerhtml =", ".outerhtml=",
		".removechild(", ".replacewith(", ".insertadjacent", "execcommand(",
		"object.assign(", "object.defineproperty(", ".appendchild(", ".insertbefore(",
		".setattribute(", ".removeattribute(",
	}
	// Computed property access (window['fet'+'ch'](...)) hides mutating
	// calls from the substring scan; treat bracket-string access as
	// potentially mutating so browser_evaluate asks first.
	if strings.Contains(expression, "['") || strings.Contains(expression, `["`) {
		return true
	}
	for _, token := range mutating {
		if strings.Contains(lower, token) {
			return true
		}
	}
	// Assigning to location (location.href = ..., location = ...) navigates, but
	// merely reading location.href/location.pathname is safe and shouldn't ask.
	if regexp.MustCompile(`\blocation(?:\s*\.\s*(?:href|pathname|search|hash))?\s*=[^=]`).MatchString(lower) {
		return true
	}
	return false
}

func truncateText(text string, maxChars int) string {
	if maxChars <= 0 {
		return text
	}
	runes := []rune(text)
	if len(runes) <= maxChars {
		return text
	}
	return string(runes[:maxChars]) + "…"
}

func (m *Manager) mustCurrentURL(ctx context.Context, t *tab) string {
	brief := m.pageBrief(ctx, t)
	return brief.URL
}

func (m *Manager) toolFindText(ctx context.Context, args map[string]any, _ ToolOptions) (any, error) {
	t, err := m.tabForArgs(ctx, args)
	if err != nil {
		return nil, err
	}
	needle := argString(args, "text")
	if needle == "" {
		needle = argString(args, "query")
	}
	if needle == "" {
		return nil, errors.New("text is required")
	}
	caseSensitive := argBool(args, "case_sensitive", false)
	maxMatches := argInt(args, "max_matches", 20, 1, 200)
	scrollFirst := argBool(args, "scroll_to_first", false)
	body := `
const needle = String(args.text || '');
const haystackNode = document.body || document.documentElement;
const walker = document.createTreeWalker(haystackNode, NodeFilter.SHOW_TEXT, {
  acceptNode: (node) => {
    const parent = node.parentElement;
    if (!parent) return NodeFilter.FILTER_REJECT;
    const tag = parent.tagName;
    if (['SCRIPT','STYLE','NOSCRIPT','TEXTAREA'].includes(tag)) return NodeFilter.FILTER_REJECT;
    if (!__ks.visible(parent)) return NodeFilter.FILTER_REJECT;
    return NodeFilter.FILTER_ACCEPT;
  }
});
const source = args.case_sensitive ? needle : needle.toLowerCase();
const matches = [];
let node;
let scanned = 0;
while ((node = walker.nextNode()) && matches.length < (Number(args.max_matches) || 20) && scanned < 50000) {
  scanned++;
  const raw = node.nodeValue || '';
  const hay = args.case_sensitive ? raw : raw.toLowerCase();
  let from = 0;
  while (matches.length < (Number(args.max_matches) || 20)) {
    const idx = hay.indexOf(source, from);
    if (idx < 0) break;
    const start = Math.max(0, idx - 80);
    const end = Math.min(raw.length, idx + needle.length + 80);
    matches.push({
      context: raw.slice(start, end).replace(/\s+/g, ' ').trim(),
      offset: idx,
      selector: __ks.selector(node.parentElement),
      tag: node.parentElement.tagName.toLowerCase()
    });
    from = idx + Math.max(1, needle.length);
  }
}
let scrolled = false;
if (args.scroll_to_first && matches.length) {
  const el = document.querySelector(matches[0].selector);
  if (el) { el.scrollIntoView({block:'center'}); scrolled = true; }
}
return {text: needle, count: matches.length, scannedNodes: scanned, matches, scrolled};
`
	var out map[string]any
	if err := m.evalScript(ctx, t, map[string]any{"text": needle, "case_sensitive": caseSensitive, "max_matches": maxMatches, "scroll_to_first": scrollFirst}, body, &out); err != nil {
		return nil, err
	}
	out["url"] = m.mustCurrentURL(ctx, t)
	return out, nil
}
