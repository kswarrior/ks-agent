package browser

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
)

// ---------------------------------------------------------------------------
// Tabs and windows
// ---------------------------------------------------------------------------

func (m *Manager) toolTabs(ctx context.Context, _ map[string]any, _ ToolOptions) (any, error) {
	m.syncTabs(ctx)
	m.mu.Lock()
	tabs := make([]map[string]any, 0, len(m.tabs))
	for i, t := range m.tabs {
		if t != nil && !t.closing {
			tabs = append(tabs, m.tabInfoLocked(t, i))
		}
	}
	active := m.activeID
	m.mu.Unlock()
	out := map[string]any{
		"count":       len(tabs),
		"tabs":        tabs,
		"activeTabId": active,
		"activeIndex": 0,
	}
	for i, item := range tabs {
		if item["id"] == active {
			out["activeIndex"] = i + 1
		}
	}
	return out, nil
}

func (m *Manager) resolveTabSelector(ctx context.Context, args map[string]any) (*tab, error) {
	tabID := firstNonEmpty(argString(args, "tab_id"), argString(args, "tabId"))
	index := argInt(args, "index", 0, 0, 0)
	if tabID == "" && index > 0 {
		m.syncTabs(ctx)
		m.mu.Lock()
		defer m.mu.Unlock()
		if index <= len(m.tabs) {
			if t := m.tabs[index-1]; t != nil && !t.closing {
				return t, nil
			}
		}
		return nil, fmt.Errorf("tab index %d is out of range (1-%d)", index, len(m.tabs))
	}
	if tabID == "" {
		return m.ensureTab(ctx)
	}
	return m.tabForArgs(ctx, args)
}

func (m *Manager) toolTabNew(ctx context.Context, args map[string]any, opts ToolOptions) (any, error) {
	rawURL := firstNonEmpty(argString(args, "url"), "about:blank")
	normalized, err := m.normalizeURL(rawURL, opts.ProjectRoot)
	if err != nil {
		return nil, err
	}
	active := argBool(args, "active", true)
	t, err := m.createTabLocked(ctx, normalized, active, false)
	if err != nil {
		return nil, err
	}
	brief := m.pageBrief(ctx, t)
	out := map[string]any{
		"created": true,
		"tab":     m.findTabInfo(t),
		"url":     brief.URL,
		"title":   brief.Title,
	}
	if v := m.detectAndStoreVerification(ctx, t); v != nil {
		out["verificationRequired"] = true
		out["verification"] = v
	}
	return out, nil
}

func (m *Manager) toolWindowNew(ctx context.Context, args map[string]any, opts ToolOptions) (any, error) {
	rawURL := firstNonEmpty(argString(args, "url"), "about:blank")
	normalized, err := m.normalizeURL(rawURL, opts.ProjectRoot)
	if err != nil {
		return nil, err
	}
	m.syncTabs(ctx)
	t, err := m.createTabLocked(ctx, normalized, argBool(args, "active", true), true)
	if err != nil {
		return nil, err
	}
	brief := m.pageBrief(ctx, t)
	out := map[string]any{
		"created": true,
		"window":  true,
		"tab":     m.findTabInfo(t),
		"url":     brief.URL,
		"title":   brief.Title,
	}
	if v := m.detectAndStoreVerification(ctx, t); v != nil {
		out["verificationRequired"] = true
		out["verification"] = v
	}
	return out, nil
}

func (m *Manager) findTabInfo(target *tab) map[string]any {
	m.mu.Lock()
	defer m.mu.Unlock()
	for i, t := range m.tabs {
		if t == target {
			return m.tabInfoLocked(t, i)
		}
	}
	return map[string]any{"id": target.id}
}

func (m *Manager) toolTabSwitch(ctx context.Context, args map[string]any, _ ToolOptions) (any, error) {
	t, err := m.resolveTabSelector(ctx, args)
	if err != nil {
		return nil, err
	}
	m.mu.Lock()
	m.activeID = t.id
	m.mu.Unlock()
	_ = m.tabCall(ctx, t, "Page.bringToFront", nil, nil)
	brief := m.pageBrief(ctx, t)
	out := map[string]any{
		"switched": true,
		"tab":      m.findTabInfo(t),
		"url":      brief.URL,
		"title":    brief.Title,
	}
	return out, nil
}

func (m *Manager) toolTabClose(ctx context.Context, args map[string]any, _ ToolOptions) (any, error) {
	t, err := m.resolveTabSelector(ctx, args)
	if err != nil {
		return nil, err
	}
	closedID := t.id
	if err := m.closeTabLocked(ctx, t); err != nil {
		return nil, err
	}
	m.mu.Lock()
	active := m.activeID
	remaining := len(m.tabs)
	m.mu.Unlock()
	return map[string]any{
		"closed":      true,
		"tabId":       closedID,
		"remaining":   remaining,
		"activeTabId": active,
	}, nil
}

func (m *Manager) toolWindowResize(ctx context.Context, args map[string]any, _ ToolOptions) (any, error) {
	t, err := m.resolveTabSelector(ctx, args)
	if err != nil {
		return nil, err
	}
	m.mu.Lock()
	windowID := t.windowID
	m.mu.Unlock()
	if windowID == 0 {
		var win struct {
			WindowID int64 `json:"windowId"`
		}
		if err := m.browserCall(ctx, "Browser.getWindowForTarget", map[string]any{"targetId": t.id}, &win); err != nil {
			return nil, err
		}
		windowID = win.WindowID
		m.mu.Lock()
		t.windowID = windowID
		m.mu.Unlock()
	}
	state := strings.ToLower(argString(args, "state"))
	width := argInt(args, "width", 0, 0, 7680)
	height := argInt(args, "height", 0, 0, 4320)
	if width == 0 && height == 0 && state == "" {
		return nil, errors.New("provide width, height, or state (normal, minimized, maximized, fullscreen)")
	}
	if (width > 0 && (width < 200 || width > 3840)) || (height > 0 && (height < 200 || height > 2160)) {
		return nil, errors.New("window width must be 200-3840 and height must be 200-2160")
	}
	var current struct {
		Bounds struct {
			Left        int    `json:"left"`
			Top         int    `json:"top"`
			Width       int    `json:"width"`
			Height      int    `json:"height"`
			WindowState string `json:"windowState"`
		} `json:"bounds"`
	}
	_ = m.browserCall(ctx, "Browser.getWindowBounds", map[string]any{"windowId": windowID}, &current)
	if state != "" {
		switch state {
		case "normal", "minimized", "maximized", "fullscreen":
		default:
			return nil, fmt.Errorf("unsupported window state %q", state)
		}
		if err := m.browserCall(ctx, "Browser.setWindowBounds", map[string]any{
			"windowId": windowID,
			"bounds":   map[string]any{"windowState": state},
		}, nil); err != nil {
			return nil, err
		}
		if state != "normal" {
			return map[string]any{"windowId": windowID, "state": state}, nil
		}
	}
	bounds := map[string]any{"windowState": "normal"}
	if width > 0 {
		bounds["width"] = width
	}
	if height > 0 {
		bounds["height"] = height
	}
	if current.Bounds.Width > 0 {
		bounds["left"] = current.Bounds.Left
		bounds["top"] = current.Bounds.Top
	}
	if err := m.browserCall(ctx, "Browser.setWindowBounds", map[string]any{
		"windowId": windowID,
		"bounds":   bounds,
	}, nil); err != nil {
		return nil, err
	}
	var after struct {
		Bounds struct {
			Left        int    `json:"left"`
			Top         int    `json:"top"`
			Width       int    `json:"width"`
			Height      int    `json:"height"`
			WindowState string `json:"windowState"`
		} `json:"bounds"`
	}
	_ = m.browserCall(ctx, "Browser.getWindowBounds", map[string]any{"windowId": windowID}, &after)
	return map[string]any{
		"windowId": windowID,
		"width":    after.Bounds.Width,
		"height":   after.Bounds.Height,
		"state":    after.Bounds.WindowState,
	}, nil
}

// ---------------------------------------------------------------------------
// Console, errors, network, dialogs, downloads
// ---------------------------------------------------------------------------

func (m *Manager) toolConsole(ctx context.Context, args map[string]any, _ ToolOptions) (any, error) {
	t, err := m.tabForArgs(ctx, args)
	if err != nil {
		return nil, err
	}
	typeFilter := strings.ToLower(argString(args, "type"))
	limit := argInt(args, "limit", 100, 1, 500)
	clear := argBool(args, "clear", false)
	t.mu.Lock()
	total := len(t.console)
	entries := append([]ConsoleEntry(nil), t.console...)
	if clear {
		t.console = nil
	}
	t.mu.Unlock()
	filtered := make([]ConsoleEntry, 0, len(entries))
	for _, entry := range entries {
		if typeFilter != "" && typeFilter != "all" && strings.ToLower(entry.Type) != typeFilter {
			if typeFilter == "error" && !strings.Contains(strings.ToLower(entry.Type), "error") {
				continue
			}
			if typeFilter != "error" {
				continue
			}
		}
		entry.Text = redactSecrets(entry.Text)
		entry.URL = redactSecrets(entry.URL)
		filtered = append(filtered, entry)
	}
	if len(filtered) > limit {
		filtered = filtered[len(filtered)-limit:]
	}
	return map[string]any{
		"url":      m.mustCurrentURL(ctx, t),
		"total":    total,
		"returned": len(filtered),
		"entries":  filtered,
		"cleared":  clear,
	}, nil
}

func (m *Manager) toolErrors(ctx context.Context, args map[string]any, _ ToolOptions) (any, error) {
	t, err := m.tabForArgs(ctx, args)
	if err != nil {
		return nil, err
	}
	limit := argInt(args, "limit", 50, 1, 300)
	clear := argBool(args, "clear", false)
	t.mu.Lock()
	total := len(t.errors)
	items := append([]PageError(nil), t.errors...)
	if clear {
		t.errors = nil
	}
	pending := t.crashed
	t.mu.Unlock()
	for i := range items {
		items[i].Message = redactSecrets(items[i].Message)
		items[i].URL = redactSecrets(items[i].URL)
		items[i].Stack = redactSecrets(items[i].Stack)
	}
	if len(items) > limit {
		items = items[len(items)-limit:]
	}
	out := map[string]any{
		"url":      m.mustCurrentURL(ctx, t),
		"total":    total,
		"returned": len(items),
		"errors":   items,
		"cleared":  clear,
	}
	if pending != "" {
		out["crashed"] = pending
	}
	return out, nil
}

func (m *Manager) toolNetwork(ctx context.Context, args map[string]any, _ ToolOptions) (any, error) {
	t, err := m.tabForArgs(ctx, args)
	if err != nil {
		return nil, err
	}
	limit := argInt(args, "limit", 100, 1, 300)
	clear := argBool(args, "clear", false)
	urlContains := strings.ToLower(argString(args, "url_contains"))
	methodFilter := strings.ToUpper(argString(args, "method"))
	resourceFilter := strings.ToLower(argString(args, "resource_type"))
	statusMin := argInt(args, "status_min", 0, 0, 999)
	statusMax := argInt(args, "status_max", 0, 0, 999)
	failedOnly := argBool(args, "failed_only", false)

	t.mu.Lock()
	total := len(t.networkSeq)
	requests := make([]NetworkRequest, 0, len(t.networkSeq))
	for _, id := range t.networkSeq {
		if item := t.network[id]; item != nil {
			requests = append(requests, *item)
		}
	}
	if clear {
		t.network = map[string]*NetworkRequest{}
		t.networkSeq = nil
	}
	t.mu.Unlock()

	filtered := make([]NetworkRequest, 0, len(requests))
	for _, item := range requests {
		if urlContains != "" && !strings.Contains(strings.ToLower(item.URL), urlContains) {
			continue
		}
		if methodFilter != "" && strings.ToUpper(item.Method) != methodFilter {
			continue
		}
		if resourceFilter != "" && strings.ToLower(item.ResourceType) != resourceFilter {
			continue
		}
		if statusMin > 0 && item.Status < statusMin {
			continue
		}
		if statusMax > 0 && item.Status > statusMax {
			continue
		}
		if failedOnly && !item.Failed && item.Status < 400 {
			continue
		}
		item.URL = redactSecrets(item.URL)
		filtered = append(filtered, item)
	}
	if len(filtered) > limit {
		filtered = filtered[len(filtered)-limit:]
	}
	return map[string]any{
		"url":      m.mustCurrentURL(ctx, t),
		"total":    total,
		"returned": len(filtered),
		"requests": filtered,
		"cleared":  clear,
	}, nil
}

func (m *Manager) toolDialogs(ctx context.Context, args map[string]any, _ ToolOptions) (any, error) {
	t, err := m.tabForArgs(ctx, args)
	if err != nil {
		return nil, err
	}
	dialog := t.pendingDialog()
	out := map[string]any{
		"url":     m.mustCurrentURL(ctx, t),
		"pending": dialog != nil,
	}
	if dialog != nil {
		dialog.Message = redactSecrets(dialog.Message)
		dialog.DefaultPrompt = redactSecrets(dialog.DefaultPrompt)
		out["dialog"] = dialog
	} else {
		out["dialog"] = nil
	}
	return out, nil
}

func (m *Manager) toolHandleDialog(ctx context.Context, args map[string]any, opts ToolOptions) (any, error) {
	t, err := m.tabForArgs(ctx, args)
	if err != nil {
		return nil, err
	}
	if err := m.verificationGuard(t); err != nil {
		return nil, err
	}
	pending := t.pendingDialog()
	if pending == nil {
		return map[string]any{"handled": false, "message": "No JavaScript dialog is open on this tab."}, nil
	}
	accept := argBool(args, "accept", true)
	// Accepting a page confirm()/prompt() can trigger consequential page
	// actions (including deletions) the user never saw; confirm first.
	// Plain alerts carry no decision, so they need no card.
	if accept && (pending.Type == "confirm" || pending.Type == "prompt") {
		approved, err := requireConfirmation(ctx, opts, UserPrompt{
			Header:   "Confirm page dialog",
			Question: fmt.Sprintf("The page is showing a %s dialog:\n%s\n\nAccepting it can trigger actions on the page (such as deletions or submissions). Allow accepting this dialog?", pending.Type, redactSecrets(pending.Message)),
			Options:  []string{"Accept dialog", "Cancel"},
		})
		if err != nil {
			return nil, err
		}
		if !approved {
			return map[string]any{"handled": false, "cancelled": true, "message": "User declined accepting the page dialog; it remains open."}, nil
		}
	}
	promptText := argRawString(args, "prompt_text")
	if promptText == "" {
		promptText = argRawString(args, "text")
	}
	params := map[string]any{"accept": accept}
	if promptText != "" {
		params["promptText"] = promptText
	}
	if err := m.tabCall(ctx, t, "Page.handleJavaScriptDialog", params, nil); err != nil {
		return nil, err
	}
	t.clearDialog()
	_ = m.waitSettle(ctx, t, 5*time.Second, false)
	brief := m.pageBrief(ctx, t)
	return map[string]any{
		"handled": true,
		"accept":  accept,
		"type":    pending.Type,
		"message": redactSecrets(pending.Message),
		"url":     brief.URL,
		"title":   brief.Title,
	}, nil
}

func (m *Manager) toolDownloads(ctx context.Context, args map[string]any, _ ToolOptions) (any, error) {
	limit := argInt(args, "limit", 50, 1, 200)
	m.mu.Lock()
	items := make([]Download, 0, len(m.downloadOrder))
	for _, id := range m.downloadOrder {
		if item := m.downloads[id]; item != nil {
			copied := *item
			copied.URL = redactSecrets(copied.URL)
			items = append(items, copied)
		}
	}
	root := m.cfg.BrowserDownloadRoot
	m.mu.Unlock()
	if len(items) > limit {
		items = items[len(items)-limit:]
	}
	_ = ctx
	return map[string]any{
		"downloadRoot": root,
		"total":        len(items),
		"downloads":    items,
	}, nil
}

// ---------------------------------------------------------------------------
// Viewport, user agent, media emulation, performance
// ---------------------------------------------------------------------------

func (m *Manager) applyToAllTabs(ctx context.Context, fn func(t *tab) error) int {
	tabs := m.allTabsLocked()
	applied := 0
	for _, t := range tabs {
		if err := fn(t); err == nil {
			applied++
		}
	}
	return applied
}

func (m *Manager) toolSetViewport(ctx context.Context, args map[string]any, _ ToolOptions) (any, error) {
	m.mu.Lock()
	current := m.viewport
	m.mu.Unlock()
	width := argInt(args, "width", current.Width, 200, 3840)
	height := argInt(args, "height", current.Height, 200, 2160)
	scale := argFloat(args, "device_scale_factor", current.DeviceScaleFactor)
	if scale <= 0 {
		scale = 1
	}
	if scale < 0.25 || scale > 4 {
		return nil, errors.New("device_scale_factor must be between 0.25 and 4")
	}
	mobile := argBool(args, "mobile", current.Mobile)
	viewport := Viewport{Width: width, Height: height, DeviceScaleFactor: scale, Mobile: mobile}
	m.mu.Lock()
	m.viewport = viewport
	m.mu.Unlock()
	applied := m.applyToAllTabs(ctx, func(t *tab) error {
		if err := m.tabCall(ctx, t, "Emulation.setDeviceMetricsOverride", viewportParams(viewport), nil); err != nil {
			return err
		}
		_ = m.tabCall(ctx, t, "Emulation.setTouchEmulationEnabled", map[string]any{"enabled": mobile, "maxTouchPoints": 5}, nil)
		return nil
	})
	return map[string]any{
		"viewport":    viewport,
		"appliedTabs": applied,
	}, nil
}

func (m *Manager) toolSetUserAgent(ctx context.Context, args map[string]any, _ ToolOptions) (any, error) {
	raw := firstNonEmpty(argString(args, "user_agent"), argString(args, "userAgent"), argString(args, "ua"))
	if _, provided := args["reset"]; provided && argBool(args, "reset", false) {
		raw = ""
	}
	m.mu.Lock()
	defaultUA := m.defaultUA
	ua := strings.TrimSpace(raw)
	if ua == "" {
		ua = defaultUA
	}
	m.userAgent = ua
	m.mu.Unlock()
	if ua == "" {
		return nil, errors.New("user agent is not available yet; start the browser and retry")
	}
	applied := m.applyToAllTabs(ctx, func(t *tab) error {
		return m.tabCall(ctx, t, "Network.setUserAgentOverride", map[string]any{
			"userAgent":      ua,
			"acceptLanguage": "en-US,en;q=0.9",
			"platform":       uaPlatform(),
		}, nil)
	})
	return map[string]any{
		"userAgent":        ua,
		"defaultUserAgent": defaultUA,
		"appliedTabs":      applied,
	}, nil
}

func (m *Manager) toolEmulateMedia(ctx context.Context, args map[string]any, _ ToolOptions) (any, error) {
	media := strings.ToLower(argString(args, "media"))
	if media == "" {
		media = "screen"
	}
	if media != "screen" && media != "print" {
		return nil, errors.New("media must be screen or print")
	}
	var features []map[string]any
	addFeature := func(name, value string) error {
		if value == "" {
			return nil
		}
		allowed := map[string][]string{
			"prefers-color-scheme":   {"light", "dark"},
			"prefers-reduced-motion": {"reduce", "no-preference"},
			"forced-colors":          {"active", "none"},
			"prefers-contrast":       {"more", "less", "no-preference", "custom"},
			"color-gamut":            {"srgb", "p3", "rec2020"},
		}
		values, ok := allowed[name]
		if !ok {
			return fmt.Errorf("unsupported media feature %s", name)
		}
		valid := false
		for _, item := range values {
			if value == item {
				valid = true
				break
			}
		}
		if !valid {
			return fmt.Errorf("invalid value %q for %s (allowed: %s)", value, name, strings.Join(values, ", "))
		}
		features = append(features, map[string]any{"name": name, "value": value})
		return nil
	}
	if err := addFeature("prefers-color-scheme", strings.ToLower(argString(args, "color_scheme"))); err != nil {
		return nil, err
	}
	if err := addFeature("prefers-reduced-motion", strings.ToLower(argString(args, "reduced_motion"))); err != nil {
		return nil, err
	}
	if err := addFeature("forced-colors", strings.ToLower(argString(args, "forced_colors"))); err != nil {
		return nil, err
	}
	if err := addFeature("prefers-contrast", strings.ToLower(argString(args, "contrast"))); err != nil {
		return nil, err
	}
	if err := addFeature("color-gamut", strings.ToLower(argString(args, "color_gamut"))); err != nil {
		return nil, err
	}
	params := map[string]any{"media": media}
	if len(features) > 0 {
		params["features"] = features
	}
	applied := m.applyToAllTabs(ctx, func(t *tab) error {
		return m.tabCall(ctx, t, "Emulation.setEmulatedMedia", params, nil)
	})
	return map[string]any{
		"media":       media,
		"features":    features,
		"appliedTabs": applied,
	}, nil
}

func (m *Manager) toolPerformance(ctx context.Context, args map[string]any, _ ToolOptions) (any, error) {
	t, err := m.tabForArgs(ctx, args)
	if err != nil {
		return nil, err
	}
	_ = m.tabCall(ctx, t, "Performance.enable", nil, nil)
	var metricsOut struct {
		Metrics []struct {
			Name  string  `json:"name"`
			Value float64 `json:"value"`
		} `json:"metrics"`
	}
	if err := m.tabCall(ctx, t, "Performance.getMetrics", nil, &metricsOut); err != nil {
		return nil, err
	}
	metrics := map[string]float64{}
	for _, item := range metricsOut.Metrics {
		metrics[item.Name] = item.Value
	}
	navBody := `
const nav = performance.getEntriesByType('navigation')[0];
const paint = performance.getEntriesByType('paint');
const result = {};
if (nav) {
  result.domContentLoadedMs = Math.round(nav.domContentLoadedEventEnd || 0);
  result.loadMs = Math.round(nav.loadEventEnd || 0);
  result.responseMs = Math.round(nav.responseEnd || 0);
  result.transferSize = nav.transferSize || 0;
  result.type = nav.type || '';
}
const paints = {};
for (const item of paint) paints[item.name] = Math.round(item.startTime || 0);
result.paints = paints;
const mem = performance.memory;
if (mem) result.usedJSHeapSize = mem.usedJSHeapSize || 0, result.totalJSHeapSize = mem.totalJSHeapSize || 0;
return result;
`
	var nav map[string]any
	navErr := m.evalScript(ctx, t, nil, navBody, &nav)
	brief := m.pageBrief(ctx, t)
	out := map[string]any{
		"url":        brief.URL,
		"title":      brief.Title,
		"metrics":    metrics,
		"navigation": nav,
	}
	if navErr != nil {
		out["navigationError"] = redactSecrets(navErr.Error())
	}
	return out, nil
}

// ---------------------------------------------------------------------------
// Human verification detection and resume
// ---------------------------------------------------------------------------

type pageVerification struct {
	Detected bool     `json:"detected"`
	Type     string   `json:"type"`
	URL      string   `json:"url"`
	Title    string   `json:"title"`
	Reasons  []string `json:"reasons"`
}

func (m *Manager) detectVerification(ctx context.Context, t *tab) (pageVerification, error) {
	body := `
const clean = (v) => String(v || '').replace(/\s+/g, ' ').trim();
const title = document.title || '';
const url = location.href || '';
const lowTitle = title.toLowerCase();
const lowURL = url.toLowerCase();
const reasons = [];
let type = '';
const textNodes = [];
const collectText = () => {
  const root = document.body;
  if (!root) return '';
  const raw = (root.innerText || root.textContent || '').slice(0, 30000);
  return clean(raw).toLowerCase();
};
const bodyText = collectText();
const visible = (el) => {
  if (!el) return false;
  const style = getComputedStyle(el);
  if (style.display === 'none' || style.visibility === 'hidden') return false;
  const rect = el.getBoundingClientRect();
  return rect.width >= 1 && rect.height >= 1;
};
const has = (selector) => {
  try { return Array.from(document.querySelectorAll(selector)).some(visible); } catch (e) { return false; }
};
const iframeCaptcha = Array.from(document.querySelectorAll('iframe')).some((frame) => {
  const src = ((frame.getAttribute('src') || '') + ' ' + (frame.getAttribute('title') || '')).toLowerCase();
  return /recaptcha|hcaptcha|turnstile|challenges\.cloudflare\.com|captcha|challenge/.test(src) && visible(frame);
});
const cloudflare = /just a moment|attention required|access denied|error 1020/.test(lowTitle)
  || lowURL.includes('/cdn-cgi/challenge-platform')
  || lowURL.includes('challenges.cloudflare.com')
  || has('#challenge-form, #cf-challenge-running, .cf-turnstile, #cf-wrapper')
  || /checking your browser|enable javascript and cookies to continue|verify you are human|cloudflare/.test(bodyText) && /just a moment|checking|verify/.test(lowTitle + ' ' + bodyText.slice(0, 500));
if (cloudflare) {
  type = 'cloudflare';
  reasons.push('Cloudflare or browser security challenge page');
}
const captchaWidget = iframeCaptcha
  || has('.g-recaptcha, .h-captcha, .cf-turnstile, #px-captcha, #captcha-form, form[action*="sorry"], img[src*="captcha" i]');
const googleSorry = lowURL.includes('google.com/sorry') || /our systems have detected unusual traffic|unusual traffic from your computer network/.test(bodyText);
const captchaText = /i'm not a robot|i am not a robot|verify you are human|verify that you are human|complete the captcha|solve the captcha|complete the security check|human verification|are you a robot|confirm you're human|confirm you are human|press and hold/.test(bodyText);
if (!type && (captchaWidget || googleSorry || captchaText)) {
  type = 'captcha';
  reasons.push(googleSorry ? 'Search engine blocked the request with an unusual-traffic challenge' : 'CAPTCHA or human-verification widget detected');
}
const otpInputs = Array.from(document.querySelectorAll('input')).filter((input) => {
  if (!visible(input)) return false;
  const hay = ((input.getAttribute('autocomplete') || '') + ' ' + (input.getAttribute('name') || '') + ' ' + (input.id || '') + ' ' + (input.getAttribute('aria-label') || '') + ' ' + (input.getAttribute('placeholder') || '')).toLowerCase();
  if (hay.includes('one-time-code') || /(^|[^a-z])(otp|totp|2fa|mfa|authcode|auth_code|verification[_-]?code|verificationcode|two[_-]?factor|one[_-]?time)/.test(hay)) return true;
  const max = Number(input.getAttribute('maxlength') || input.maxLength || 0);
  const mode = (input.getAttribute('inputmode') || '').toLowerCase();
  if (max >= 4 && max <= 8 && (mode === 'numeric' || /code|pin|digit/.test(hay)) && /verification|verify|security code|we sent|enter the code|one-time|two-step|2-step/.test(bodyText)) return true;
  return false;
});
const otpText = /enter the verification code|enter verification code|verification code|two-step verification|two-factor authentication|2-step verification|verify your identity|we sent a code|we've sent a code|security code|enter the code we sent|authenticator code/.test(bodyText);
if (!type && (otpInputs.length > 0 || otpText && /verify|verification|security|code|two-step|2-step|two-factor/.test(lowTitle + ' ' + lowURL))) {
  type = 'otp';
  reasons.push(otpInputs.length > 0 ? 'One-time code input detected' : 'Verification-code challenge text detected');
}
const password = Array.from(document.querySelectorAll('input[type="password"]')).some(visible);
const loginish = /(^|[\/.-])(login|signin|sign-in|sign_in|auth|authorize|account|accounts|checkpoint|sso|oauth|session)([\/.-]|$)/.test(lowURL)
  || /sign in|log in|login|verify your identity|two-step|2-step|two-factor|authentication|account recovery|security check/.test(lowTitle);
if (!type && password && loginish) {
  type = 'login';
  reasons.push('Sign-in page requiring interactive authentication');
}
const ddgAnomaly = lowURL.includes('duckduckgo.com')
  && (/bots use duckduckgo|unfortunately|anomaly/i.test(bodyText.slice(0, 3000)) && has('.anomaly-modal__mask, .anomaly-modal__box, form[action*="anomaly"]'));
if (!type && ddgAnomaly) {
  type = 'blocked';
  reasons.push('DuckDuckGo presented a bot/anomaly challenge page');
}
const blockedish = /access denied|request blocked|forbidden|too many requests|rate limit|bot detected|automated queries|unusual traffic/.test(lowTitle + ' ' + bodyText.slice(0, 2000));
if (!type && blockedish) {
  type = 'blocked';
  reasons.push('Access or bot challenge page detected');
}
return {
  detected: type !== '',
  type,
  url,
  title,
  reasons,
  textExcerpt: bodyText.slice(0, 300)
};
`
	var result pageVerification
	if err := m.evalScript(ctx, t, nil, body, &result); err != nil {
		return pageVerification{}, err
	}
	return result, nil
}

func verificationMessage(v *Verification) string {
	if v == nil {
		return "No verification is pending."
	}
	kind := strings.ToLower(v.Type)
	label := "human verification"
	switch kind {
	case "captcha":
		label = "CAPTCHA / human verification"
	case "cloudflare":
		label = "Cloudflare / browser security verification"
	case "otp":
		label = "one-time code / two-factor verification"
	case "login":
		label = "sign-in authentication"
	case "blocked":
		label = "access challenge"
	}
	return fmt.Sprintf("Automation is paused because the page requires %s (%s). Complete it manually in the real browser window, then call browser_verification_resume to continue. Do not attempt to solve, bypass or automate CAPTCHAs or impersonate a human.", label, v.URL)
}

func (m *Manager) detectAndStoreVerification(ctx context.Context, t *tab) *Verification {
	if t == nil {
		return nil
	}
	result, err := m.detectVerification(ctx, t)
	if err != nil || !result.Detected {
		if err == nil {
			m.mu.Lock()
			if m.verificationTabs != nil {
				delete(m.verificationTabs, t.id)
			}
			if m.verificationTab == t.id {
				m.verification = nil
				m.verificationTab = ""
				// Surface any other tab's pending challenge as primary.
				for id, other := range m.verificationTabs {
					m.verification = other
					m.verificationTab = id
					break
				}
			}
			m.mu.Unlock()
		}
		return nil
	}
	v := &Verification{
		Detected:   true,
		Type:       result.Type,
		URL:        redactSecrets(result.URL),
		Title:      redactSecrets(result.Title),
		Reasons:    result.Reasons,
		DetectedAt: time.Now().UnixMilli(),
	}
	v.Message = verificationMessage(v)
	m.mu.Lock()
	if m.verificationTabs == nil {
		m.verificationTabs = map[string]*Verification{}
	}
	m.verificationTabs[t.id] = v
	m.verification = v
	m.verificationTab = t.id
	m.mu.Unlock()
	return v
}

func (m *Manager) verificationForTab(t *tab) *Verification {
	if t == nil {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.verificationTabs != nil {
		if v := m.verificationTabs[t.id]; v != nil && v.Detected {
			return v
		}
	}
	if m.verification != nil && m.verification.Detected && m.verificationTab == t.id {
		return m.verification
	}
	return nil
}

func (m *Manager) verificationGuard(t *tab) error {
	if v := m.verificationForTab(t); v != nil {
		return fmt.Errorf("verification_required: %s", v.Message)
	}
	if t != nil {
		return nil
	}
	// No tab context: fall back to any pending challenge (fail closed).
	m.mu.Lock()
	v := m.verification
	m.mu.Unlock()
	if v != nil && v.Detected {
		return fmt.Errorf("verification_required: %s", v.Message)
	}
	return nil
}

func (m *Manager) toolVerificationStatus(ctx context.Context, args map[string]any, _ ToolOptions) (any, error) {
	t, err := m.tabForArgs(ctx, args)
	if err != nil {
		return nil, err
	}
	m.mu.Lock()
	v := m.verification
	tabID := m.verificationTab
	headless := m.launchHeadless
	m.mu.Unlock()
	if v == nil {
		// Re-check in case the challenge was removed manually.
		v = m.detectAndStoreVerification(ctx, t)
	}
	out := map[string]any{
		"required":  v != nil,
		"headless":  headless,
		"tabId":     t.id,
		"pendingOn": tabID,
	}
	if v != nil {
		out["verification"] = v
		out["instructions"] = v.Message
		if headless {
			out["headedHint"] = "The browser is running headless. To let the user complete verification in a visible window, call browser_verification_resume with headed=true on a machine with a display (or restart with browser_launch headless=false)."
		}
	}
	return out, nil
}

func (m *Manager) toolVerificationResume(ctx context.Context, args map[string]any, opts ToolOptions) (any, error) {
	m.mu.Lock()
	pending := m.verification
	tabID := m.verificationTab
	headless := m.launchHeadless
	m.mu.Unlock()
	// An explicit tab_id overrides the stored verification tab.
	if explicit := argString(args, "tab_id"); explicit != "" {
		tabID = explicit
	}
	if pending == nil || !pending.Detected {
		// Stored state can be stale (e.g. after a restart); re-check the
		// live page before declaring automation unpaused.
		checkTab := m.activeTab()
		if tabID != "" {
			m.mu.Lock()
			if found := m.tabsByID[tabID]; found != nil && !found.closing {
				checkTab = found
			}
			m.mu.Unlock()
		}
		if checkTab != nil {
			if v := m.detectAndStoreVerification(ctx, checkTab); v != nil {
				return map[string]any{
					"resumed":      false,
					"required":     true,
					"verification": v,
					"message":      "A verification challenge is present on the page. Ask the user to complete it in the browser window, then call browser_verification_resume again.",
				}, nil
			}
		}
		return map[string]any{"resumed": true, "required": false, "message": "No verification was pending."}, nil
	}
	wantHeaded := argBool(args, "headed", false)
	if wantHeaded && headless {
		if err := m.restartLaunched(ctx, false); err != nil {
			return nil, fmt.Errorf("could not restart the browser in headed mode: %w", err)
		}
		// Re-detect on the active tab: the restored page is likely still the challenge.
		t := m.activeTab()
		if t != nil {
			m.detectAndStoreVerification(ctx, t)
		}
		m.mu.Lock()
		still := m.verification
		m.mu.Unlock()
		out := map[string]any{
			"resumed":        false,
			"actionRequired": true,
			"headed":         true,
			"message":        "The browser was restarted in a visible window. Ask the user to complete the verification there, then call browser_verification_resume again (without headed=true).",
		}
		if still != nil {
			out["verification"] = still
		}
		return out, nil
	}
	approved, err := requireConfirmation(ctx, opts, UserPrompt{
		Header:   "Human verification required",
		Question: pending.Message + "\n\nComplete the verification in the browser window. Press Completed only after the challenge is gone.",
		Options:  []string{"Completed", "Cancel"},
	})
	if err != nil {
		return nil, err
	}
	if !approved {
		return map[string]any{
			"resumed":   false,
			"required":  true,
			"cancelled": true,
			"message":   "Verification was not completed; automation remains paused.",
		}, nil
	}
	t := m.activeTab()
	if tabID != "" {
		m.mu.Lock()
		if found := m.tabsByID[tabID]; found != nil && !found.closing {
			t = found
		}
		m.mu.Unlock()
	}
	if t == nil {
		return nil, errors.New("the tab with pending verification is no longer open")
	}
	m.syncTabs(ctx)
	if v := m.detectAndStoreVerification(ctx, t); v != nil {
		return map[string]any{
			"resumed":      false,
			"required":     true,
			"stillBlocked": true,
			"verification": v,
			"message":      "The verification challenge is still present. Ask the user to finish it in the browser window and call browser_verification_resume again.",
		}, nil
	}
	m.mu.Lock()
	if m.verificationTab == t.id {
		m.verification = nil
		m.verificationTab = ""
	}
	m.mu.Unlock()
	brief := m.pageBrief(ctx, t)
	return map[string]any{
		"resumed":  true,
		"required": false,
		"tabId":    t.id,
		"url":      brief.URL,
		"title":    brief.Title,
		"message":  "Verification cleared. Automation can continue.",
	}, nil
}
