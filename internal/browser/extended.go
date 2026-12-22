package browser

// extended.go implements the extended browser_* tool surface: management,
// navigation, input, DOM reading, search aliases, forms, files/visual,
// tabs/windows, sessions/storage and waits/events. Every tool reuses the
// existing CDP helpers, confirmation flow, secret redaction and verification
// guards; nothing here mocks or shortcuts real browser behavior.

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"image"
	_ "image/jpeg"
	_ "image/png"
	"os"
	"path/filepath"
	"strings"
	"time"

	xdraw "golang.org/x/image/draw"

	"ks-agent/internal/fsx"
)

// copyArgs returns a shallow copy so wrappers can inject defaults without
// mutating the caller's map.
func copyArgs(args map[string]any) map[string]any {
	out := make(map[string]any, len(args)+2)
	for k, v := range args {
		out[k] = v
	}
	return out
}

// fieldSpec builds the locator subset accepted by the field tools.
func fieldSpec(args map[string]any) map[string]any {
	spec := map[string]any{}
	for _, key := range []string{"selector", "index", "role", "label", "placeholder", "name", "x", "y"} {
		if value, ok := args[key]; ok {
			spec[key] = value
		}
	}
	if role, ok := args["role"]; ok && role != "" {
		if roleName, ok := args["role_name"]; ok {
			spec["name"] = roleName
		}
	}
	return spec
}

// ---------------------------------------------------------------------------
// Management
// ---------------------------------------------------------------------------

func (m *Manager) toolRestart(ctx context.Context, args map[string]any) (any, error) {
	headless := argBool(args, "headless", false)
	if _, ok := args["headless"]; !ok {
		m.mu.Lock()
		headless = m.launchHeadless
		m.mu.Unlock()
	}
	m.opMu.Lock()
	wasRunning := m.conn != nil || m.proc != nil
	var err error
	if wasRunning {
		err = m.restartLaunched(ctx, headless)
	}
	m.opMu.Unlock()
	if err != nil {
		return nil, err
	}
	if !wasRunning {
		m.mu.Lock()
		m.launchHeadless = headless
		m.mu.Unlock()
		if err := m.ensureStarted(ctx); err != nil {
			return nil, err
		}
	}
	status := m.toolStatus(ctx)
	status["ok"] = true
	status["restarted"] = wasRunning
	if wasRunning {
		status["message"] = fmt.Sprintf("Browser restarted; %d tab(s) restored.", int(toFloat(status["tabCount"])))
	} else {
		status["message"] = "Browser started."
	}
	return status, nil
}

func (m *Manager) toolSetZoom(ctx context.Context, args map[string]any, _ ToolOptions) (any, error) {
	zoom := argFloat(args, "zoom", 0)
	if zoom == 0 {
		zoom = argFloat(args, "level", 0)
	}
	if zoom == 0 {
		zoom = argFloat(args, "factor", 0)
	}
	if zoom <= 0 {
		return nil, errors.New("zoom is required (0.25-5)")
	}
	if zoom < 0.25 || zoom > 5 {
		return nil, errors.New("zoom must be between 0.25 and 5")
	}
	m.mu.Lock()
	m.zoom = zoom
	m.mu.Unlock()
	applied := m.applyToAllTabs(ctx, func(t *tab) error {
		return m.tabCall(ctx, t, "Emulation.setPageScaleFactor", map[string]any{"pageScaleFactor": zoom}, nil)
	})
	return map[string]any{"zoom": zoom, "appliedTabs": applied}, nil
}

// ---------------------------------------------------------------------------
// Navigation
// ---------------------------------------------------------------------------

func (m *Manager) toolWaitForLoad(ctx context.Context, args map[string]any, opts ToolOptions) (any, error) {
	merged := copyArgs(args)
	if _, ok := merged["load_state"]; !ok {
		merged["load_state"] = "complete"
	}
	return m.toolWaitFor(ctx, merged, opts)
}

func (m *Manager) toolGetURL(ctx context.Context, args map[string]any, _ ToolOptions) (any, error) {
	t, err := m.tabForArgs(ctx, args)
	if err != nil {
		return nil, err
	}
	brief := m.safeBrief(ctx, t)
	return map[string]any{"url": redactSecrets(brief.URL), "title": redactSecrets(brief.Title), "tabId": t.id}, nil
}

func (m *Manager) toolGetTitle(ctx context.Context, args map[string]any, _ ToolOptions) (any, error) {
	t, err := m.tabForArgs(ctx, args)
	if err != nil {
		return nil, err
	}
	brief := m.safeBrief(ctx, t)
	return map[string]any{"title": redactSecrets(brief.Title), "url": redactSecrets(brief.URL), "tabId": t.id}, nil
}

func (m *Manager) toolGetHistory(ctx context.Context, args map[string]any, _ ToolOptions) (any, error) {
	t, err := m.tabForArgs(ctx, args)
	if err != nil {
		return nil, err
	}
	limit := argInt(args, "limit", 50, 1, 300)
	var hist struct {
		CurrentIndex int `json:"currentIndex"`
		Entries      []struct {
			ID         int    `json:"id"`
			URL        string `json:"url"`
			Title      string `json:"title"`
			Transition string `json:"transitionType"`
		} `json:"entries"`
	}
	historyErr := m.tabCall(ctx, t, "Page.getNavigationHistory", nil, &hist)
	t.mu.Lock()
	recorded := append([]HistoryEntry(nil), t.history...)
	t.mu.Unlock()
	entries := make([]map[string]any, 0, len(hist.Entries))
	for _, entry := range hist.Entries {
		entries = append(entries, map[string]any{
			"entryId": entry.ID,
			"url":     redactSecrets(entry.URL),
			"title":   redactSecrets(entry.Title),
			"action":  "navigate",
		})
	}
	if len(entries) > limit {
		entries = entries[len(entries)-limit:]
	}
	recordedOut := make([]map[string]any, 0, len(recorded))
	for _, entry := range recorded {
		recordedOut = append(recordedOut, map[string]any{
			"url":       redactSecrets(entry.URL),
			"title":     redactSecrets(entry.Title),
			"action":    entry.Action,
			"timestamp": entry.Timestamp,
		})
	}
	if len(recordedOut) > limit {
		recordedOut = recordedOut[len(recordedOut)-limit:]
	}
	brief := m.safeBrief(ctx, t)
	out := map[string]any{
		"url":           redactSecrets(brief.URL),
		"title":         redactSecrets(brief.Title),
		"tabId":         t.id,
		"currentIndex":  hist.CurrentIndex,
		"count":         len(entries),
		"entries":       entries,
		"recordedCount": len(recordedOut),
		"recorded":      recordedOut,
	}
	if historyErr != nil {
		out["historyError"] = redactSecrets(historyErr.Error())
	}
	return out, nil
}

// ---------------------------------------------------------------------------
// Input
// ---------------------------------------------------------------------------

func (m *Manager) toolScrollToElement(ctx context.Context, args map[string]any, _ ToolOptions) (any, error) {
	t, err := m.tabForArgs(ctx, args)
	if err != nil {
		return nil, err
	}
	if err := m.verificationGuard(t); err != nil {
		return nil, err
	}
	spec := targetSpec(args)
	if len(spec) == 0 {
		return nil, errors.New("provide selector, text, role/name, label, placeholder, name, or x/y coordinates")
	}
	align := firstNonEmpty(argString(args, "align"), "center")
	switch align {
	case "start", "center", "end", "nearest":
	default:
		return nil, fmt.Errorf("invalid align %q (use start, center, end or nearest)", align)
	}
	body := `
const el = __ks.resolve(args.target);
const before = el.getBoundingClientRect();
el.scrollIntoView({block: args.align, inline: 'center'});
const after = el.getBoundingClientRect();
const meta = __ks.meta(el);
const inView = after.top >= -1 && after.left >= -1 && after.bottom <= window.innerHeight + 8 && after.right <= window.innerWidth + 8;
return {
  element: meta,
  rect: {x: Math.round(after.x), y: Math.round(after.y), width: Math.round(after.width), height: Math.round(after.height)},
  inView,
  scrolled: Math.abs(before.top - after.top) > 1 || Math.abs(before.left - after.left) > 1,
  scrollX: Math.round(window.scrollX || 0),
  scrollY: Math.round(window.scrollY || 0)
};
`
	var out map[string]any
	if err := m.evalScript(ctx, t, map[string]any{"target": spec, "align": align}, body, &out); err != nil {
		return nil, err
	}
	sleepCtx(ctx, 120*time.Millisecond)
	for k, v := range m.scrollMetrics(ctx, t) {
		out[k] = v
	}
	if inView, _ := out["inView"].(bool); inView {
		out["scrolledTo"] = true
	} else {
		out["scrolledTo"] = false
		out["message"] = "element was scrolled toward view but is not fully inside the viewport (nested scroller or fixed positioning)"
	}
	return out, nil
}

func (m *Manager) toolKeyCombination(ctx context.Context, args map[string]any, opts ToolOptions) (any, error) {
	combo := firstNonEmpty(argString(args, "key"), argString(args, "combo"), argString(args, "combination"), argString(args, "keys"))
	if combo == "" {
		return nil, errors.New("key is required (for example Enter, Tab, Escape, ArrowDown, Control+A)")
	}
	merged := copyArgs(args)
	merged["key"] = combo
	delete(merged, "combo")
	delete(merged, "combination")
	delete(merged, "keys")
	return m.toolPressKey(ctx, merged, opts)
}

func (m *Manager) toolClearInput(ctx context.Context, args map[string]any, _ ToolOptions) (any, error) {
	t, err := m.tabForArgs(ctx, args)
	if err != nil {
		return nil, err
	}
	if err := m.verificationGuard(t); err != nil {
		return nil, err
	}
	spec := fieldSpec(args)
	info, err := m.inspectField(ctx, t, spec)
	if err != nil {
		if len(spec) == 0 {
			return nil, fmt.Errorf("no editable field is focused: %w", err)
		}
		return nil, err
	}
	body := `
const el = args.target && Object.keys(args.target).length ? __ks.resolve(args.target) : document.activeElement;
if (!el) throw new Error('No target field is available');
if (el.isContentEditable) {
  el.focus();
  el.textContent = '';
  el.dispatchEvent(new InputEvent('input', {bubbles:true, inputType:'deleteContentBackward', data:null}));
  el.dispatchEvent(new Event('change', {bubbles:true}));
} else {
  __ks.setNativeValue(el, '');
  el.focus();
}
const after = __ks.fieldInfo(el);
return {valueLength: after && after.hasValue ? String(el.value || (el.isContentEditable ? el.innerText : '')).length : 0, focused: document.activeElement === el, sensitive: !!(after && after.sensitive)};
`
	var out map[string]any
	if err := m.evalScript(ctx, t, map[string]any{"target": spec}, body, &out); err != nil {
		return nil, err
	}
	out["cleared"] = toFloat(out["valueLength"]) == 0
	out["field"] = redactFieldMeta(info.Meta)
	out["url"] = m.mustCurrentURL(ctx, t)
	if sensitive, _ := out["sensitive"].(bool); sensitive || fieldIsSensitive(info) {
		out["redacted"] = true
		delete(out, "valueLength")
	}
	return out, nil
}

func (m *Manager) toolFocus(ctx context.Context, args map[string]any, _ ToolOptions) (any, error) {
	t, err := m.tabForArgs(ctx, args)
	if err != nil {
		return nil, err
	}
	if err := m.verificationGuard(t); err != nil {
		return nil, err
	}
	spec := targetSpec(args)
	if len(spec) == 0 {
		return nil, errors.New("provide selector, text, role/name, label, placeholder, name, or x/y coordinates")
	}
	info, err := m.resolveTarget(ctx, t, spec)
	if err != nil {
		return nil, err
	}
	body := `
const el = __ks.resolve(args.target);
el.focus();
const active = document.activeElement;
return {focused: active === el, activeTag: active ? active.tagName.toLowerCase() : '', activeSelector: active ? __ks.selector(active) : ''};
`
	var out map[string]any
	if err := m.evalScript(ctx, t, map[string]any{"target": spec}, body, &out); err != nil {
		return nil, err
	}
	if focused, _ := out["focused"].(bool); !focused {
		return nil, errors.New("element did not receive focus (it may not be focusable)")
	}
	out["element"] = info.Meta
	out["url"] = m.mustCurrentURL(ctx, t)
	return out, nil
}

func (m *Manager) toolBlur(ctx context.Context, args map[string]any, _ ToolOptions) (any, error) {
	t, err := m.tabForArgs(ctx, args)
	if err != nil {
		return nil, err
	}
	if err := m.verificationGuard(t); err != nil {
		return nil, err
	}
	spec := targetSpec(args)
	if len(spec) == 0 {
		return nil, errors.New("provide selector, text, role/name, label, placeholder, name, or x/y coordinates")
	}
	info, err := m.resolveTarget(ctx, t, spec)
	if err != nil {
		return nil, err
	}
	body := `
const el = __ks.resolve(args.target);
el.blur();
const active = document.activeElement;
return {blurred: active !== el, activeTag: active ? active.tagName.toLowerCase() : '', activeSelector: active ? __ks.selector(active) : ''};
`
	var out map[string]any
	if err := m.evalScript(ctx, t, map[string]any{"target": spec}, body, &out); err != nil {
		return nil, err
	}
	if blurred, _ := out["blurred"].(bool); !blurred {
		return nil, errors.New("element still has focus after blur")
	}
	out["element"] = info.Meta
	out["url"] = m.mustCurrentURL(ctx, t)
	return out, nil
}

// ---------------------------------------------------------------------------
// Reading / DOM
// ---------------------------------------------------------------------------

type axValue struct {
	// CDP AXValue.value is `any`: numbers for spinbutton/slider/meter,
	// booleans for toggles. Typing it as string failed the whole decode
	// on any page containing such a node.
	Value any    `json:"value"`
	Type  string `json:"type"`
}

func axString(v axValue) string {
	switch typed := v.Value.(type) {
	case string:
		return typed
	case nil:
		return ""
	default:
		return fmt.Sprint(typed)
	}
}

type axNode struct {
	NodeID           string   `json:"nodeId"`
	ParentID         string   `json:"parentId"`
	BackendDOMNodeID int64    `json:"backendDOMNodeId"`
	Role             axValue  `json:"role"`
	Name             axValue  `json:"name"`
	Value            axValue  `json:"value"`
	Description      any      `json:"description"`
	Ignored          bool     `json:"ignored"`
	ChildIDs         []string `json:"childIds"`
}

func axText(value any) string {
	switch typed := value.(type) {
	case string:
		return typed
	case map[string]any:
		if s, ok := typed["value"].(string); ok {
			return s
		}
	}
	return ""
}

func (m *Manager) toolAccessibilityTree(ctx context.Context, args map[string]any, _ ToolOptions) (any, error) {
	t, err := m.tabForArgs(ctx, args)
	if err != nil {
		return nil, err
	}
	limit := argInt(args, "limit", 400, 1, 2000)
	includeIgnored := argBool(args, "include_ignored", false)
	var out struct {
		Nodes []axNode `json:"nodes"`
	}
	if err := m.tabCall(ctx, t, "Accessibility.getFullAXTree", map[string]any{}, &out); err != nil {
		return nil, err
	}
	sensitiveRoles := map[string]bool{"textbox": true, "combobox": true, "searchbox": true, "spinbutton": true, "password": true}
	nodes := make([]map[string]any, 0, len(out.Nodes))
	truncated := false
	for _, node := range out.Nodes {
		if node.Ignored && !includeIgnored {
			continue
		}
		role := axString(node.Role)
		entry := map[string]any{
			"nodeId":   node.NodeID,
			"parentId": node.ParentID,
			"role":     role,
			"name":     redactSecrets(axString(node.Name)),
			"ignored":  node.Ignored,
			"childIds": node.ChildIDs,
		}
		if desc := axText(node.Description); desc != "" {
			entry["description"] = redactSecrets(truncateText(desc, 300))
		}
		if valueText := axString(node.Value); valueText != "" {
			if sensitiveRoles[role] {
				entry["value"] = redactedMarker
				entry["valueRedacted"] = true
			} else {
				entry["value"] = redactSecrets(truncateText(valueText, 300))
			}
		}
		nodes = append(nodes, entry)
		if len(nodes) >= limit {
			truncated = true
			break
		}
	}
	brief := m.safeBrief(ctx, t)
	return map[string]any{
		"url":       redactSecrets(brief.URL),
		"title":     redactSecrets(brief.Title),
		"tabId":     t.id,
		"nodeCount": len(nodes),
		"truncated": truncated,
		"nodes":     nodes,
	}, nil
}

func (m *Manager) toolFindElement(ctx context.Context, args map[string]any, _ ToolOptions) (any, error) {
	t, err := m.tabForArgs(ctx, args)
	if err != nil {
		return nil, err
	}
	limit := argInt(args, "limit", 1, 1, 200)
	body := `
const limit = Number(args.limit) || 1;
let list = [];
if (args.selector) {
  list = Array.from(document.querySelectorAll(args.selector));
} else if (args.text) {
  const needle = __ks.clean(args.text).toLowerCase();
  const exact = args.exact !== false;
  const candidates = Array.from(document.querySelectorAll('a,button,[role],input,select,textarea,summary,h1,h2,h3,h4,h5,h6,li,p,td,th,span,div,label')).filter(__ks.visible);
  list = candidates.filter((el) => {
    const value = __ks.textOf(el).toLowerCase();
    return value && (exact ? value === needle : value.includes(needle));
  });
  if (list.length > limit) {
    const interactive = list.filter(__ks.isInteractive);
    if (interactive.length) list = interactive;
  }
} else if (args.role) {
  const role = String(args.role).toLowerCase();
  const needle = __ks.clean(args.name || '').toLowerCase();
  list = Array.from(document.querySelectorAll('a[href],button,input,select,textarea,h1,h2,h3,h4,h5,h6,img,nav,main,header,footer,form,table,ul,ol,li,[role],[tabindex]'))
    .filter(__ks.visible)
    .filter((item) => __ks.roleOf(item) === role);
  if (needle) list = list.filter((el) => __ks.clean(__ks.textOf(el) + ' ' + (el.getAttribute('aria-label') || '')).toLowerCase().includes(needle));
} else {
  throw new Error('Provide selector, text, or role (and optional name)');
}
const matches = list.slice(0, limit).map((el) => __ks.meta(el));
return {count: list.length, returned: matches.length, matches};
`
	var out map[string]any
	if err := m.evalScript(ctx, t, map[string]any{
		"selector": argString(args, "selector"),
		"text":     argString(args, "text"),
		"exact":    argBool(args, "exact", true),
		"role":     argString(args, "role"),
		"name":     argString(args, "name"),
		"limit":    limit,
	}, body, &out); err != nil {
		return nil, err
	}
	matches, _ := out["matches"].([]any)
	out["found"] = len(matches) > 0
	if len(matches) > 0 {
		out["element"] = matches[0]
	}
	out["url"] = m.mustCurrentURL(ctx, t)
	return out, nil
}

func (m *Manager) toolGetElementInfo(ctx context.Context, args map[string]any, _ ToolOptions) (any, error) {
	t, err := m.tabForArgs(ctx, args)
	if err != nil {
		return nil, err
	}
	body := `
const el = __ks.resolve(args);
const meta = __ks.meta(el);
const field = __ks.fieldInfo(el);
const style = getComputedStyle(el);
const r = el.getBoundingClientRect();
const attrs = {};
for (const attr of Array.from(el.attributes || [])) {
  let value = attr.value;
  const lower = attr.name.toLowerCase();
  if (lower === 'value' || /token|secret|password|auth|key/i.test(attr.value)) {
    attrs[attr.name] = '[REDACTED]';
    continue;
  }
  if (lower === 'style') value = value.slice(0, 400);
  attrs[attr.name] = String(value).slice(0, 500);
}
return {
  url: location.href || '',
  title: document.title || '',
  meta,
  field,
  attributes: attrs,
  rect: {x: Math.round(r.x), y: Math.round(r.y), width: Math.round(r.width), height: Math.round(r.height)},
  visible: meta.visible,
  inViewport: meta.inViewport,
  disabled: meta.disabled,
  checked: meta.checked,
  sensitive: meta.sensitive,
  styles: {
    display: style.display, visibility: style.visibility, position: style.position,
    overflow: style.overflow, zIndex: style.zIndex, pointerEvents: style.pointerEvents,
    fontSize: style.fontSize, color: style.color, backgroundColor: style.backgroundColor
  }
};
`
	var out map[string]any
	if err := m.evalScript(ctx, t, args, body, &out); err != nil {
		return nil, err
	}
	return out, nil
}

const jsGetLinks = `
const limit = Number(args.limit) || 100;
const visibleOnly = args.visible_only !== false;
let anchors = Array.from(document.querySelectorAll('a[href], area[href]'));
if (visibleOnly) anchors = anchors.filter(__ks.visible);
const links = anchors.slice(0, limit).map((el, index) => {
  const meta = __ks.meta(el);
  return {
    index,
    text: (meta.text || '').slice(0, 200),
    href: meta.href,
    target: meta.target,
    rel: el.getAttribute('rel') || '',
    download: meta.download,
    visible: meta.visible,
    inViewport: meta.inViewport,
    rect: meta.rect,
    selector: meta.selector
  };
});
return {url: location.href || '', title: document.title || '', total: anchors.length, returned: links.length, truncated: anchors.length > links.length, links};
`

func (m *Manager) toolGetLinks(ctx context.Context, args map[string]any, _ ToolOptions) (any, error) {
	t, err := m.tabForArgs(ctx, args)
	if err != nil {
		return nil, err
	}
	limit := argInt(args, "limit", 100, 1, 500)
	visibleOnly := argBool(args, "visible_only", true)
	var out map[string]any
	if err := m.evalScript(ctx, t, map[string]any{"limit": limit, "visible_only": visibleOnly}, jsGetLinks, &out); err != nil {
		return nil, err
	}
	return out, nil
}

const jsGetImages = `
const limit = Number(args.limit) || 100;
const visibleOnly = args.visible_only !== false;
let imgs = Array.from(document.querySelectorAll('img'));
if (visibleOnly) imgs = imgs.filter(__ks.visible);
const images = imgs.slice(0, limit).map((el, index) => {
  const r = el.getBoundingClientRect();
  return {
    index,
    src: (el.currentSrc || el.src || '').slice(0, 500),
    alt: (el.getAttribute('alt') || '').slice(0, 200),
    title: (el.getAttribute('title') || '').slice(0, 200),
    width: el.naturalWidth || Math.round(r.width),
    height: el.naturalHeight || Math.round(r.height),
    complete: !!el.complete,
    loading: el.getAttribute('loading') || '',
    visible: __ks.visible(el),
    rect: {x: Math.round(r.x), y: Math.round(r.y), width: Math.round(r.width), height: Math.round(r.height)},
    selector: __ks.selector(el)
  };
});
return {url: location.href || '', title: document.title || '', total: imgs.length, returned: images.length, truncated: imgs.length > images.length, images};
`

func (m *Manager) toolGetImages(ctx context.Context, args map[string]any, _ ToolOptions) (any, error) {
	t, err := m.tabForArgs(ctx, args)
	if err != nil {
		return nil, err
	}
	limit := argInt(args, "limit", 100, 1, 500)
	visibleOnly := argBool(args, "visible_only", true)
	var out map[string]any
	if err := m.evalScript(ctx, t, map[string]any{"limit": limit, "visible_only": visibleOnly}, jsGetImages, &out); err != nil {
		return nil, err
	}
	return out, nil
}

const jsGetTables = `
const limit = Number(args.limit) || 20;
const tables = Array.from(document.querySelectorAll('table')).filter(__ks.visible).slice(0, limit).map((el, index) => {
  const headers = Array.from(el.querySelectorAll('thead th, thead td')).map((th) => __ks.clean(th.innerText)).slice(0, 30);
  const rows = Array.from(el.querySelectorAll('tbody tr')).slice(0, 8).map((tr) => Array.from(tr.querySelectorAll('td,th')).map((cell) => __ks.clean(cell.innerText).slice(0, 120)));
  const r = el.getBoundingClientRect();
  return {
    index,
    caption: __ks.clean((el.querySelector('caption') || {}).innerText || '').slice(0, 200),
    headers,
    rowCount: el.querySelectorAll('tbody tr').length,
    colCount: headers.length || (el.querySelector('tbody tr') ? el.querySelector('tbody tr').children.length : 0),
    sampleRows: rows,
    visible: __ks.visible(el),
    rect: {x: Math.round(r.x), y: Math.round(r.y), width: Math.round(r.width), height: Math.round(r.height)},
    selector: __ks.selector(el)
  };
});
return {url: location.href || '', title: document.title || '', count: tables.length, tables};
`

func (m *Manager) toolGetTables(ctx context.Context, args map[string]any, _ ToolOptions) (any, error) {
	t, err := m.tabForArgs(ctx, args)
	if err != nil {
		return nil, err
	}
	limit := argInt(args, "limit", 20, 1, 100)
	var out map[string]any
	if err := m.evalScript(ctx, t, map[string]any{"limit": limit}, jsGetTables, &out); err != nil {
		return nil, err
	}
	return out, nil
}

const jsGetMetadata = `
const metas = {};
document.querySelectorAll('meta[name],meta[property],meta[http-equiv]').forEach((el) => {
  const key = el.getAttribute('name') || el.getAttribute('property') || el.getAttribute('http-equiv');
  if (key) metas[key] = (el.getAttribute('content') || '').slice(0, 500);
});
let canonical = '';
const canon = document.querySelector('link[rel="canonical"]');
if (canon) canonical = canon.href || '';
const icons = Array.from(document.querySelectorAll('link[rel*="icon"]')).map((el) => el.href || '').slice(0, 10);
const jsonLd = [];
for (const script of Array.from(document.querySelectorAll('script[type="application/ld+json"]')).slice(0, 10)) {
  const text = (script.textContent || '').trim();
  if (!text) continue;
  try { jsonLd.push(JSON.parse(text)); } catch (e) { jsonLd.push({parseError: true, raw: text.slice(0, 500), error: String(e && e.message || e)}); }
}
return {
  url: location.href || '',
  title: document.title || '',
  lang: document.documentElement.lang || '',
  charset: document.characterSet || '',
  description: metas['description'] || '',
  canonical,
  robots: metas['robots'] || '',
  viewport: metas['viewport'] || '',
  generator: metas['generator'] || '',
  author: metas['author'] || '',
  themeColor: metas['theme-color'] || '',
  metas,
  icons,
  jsonLd
};
`

func (m *Manager) toolGetMetadata(ctx context.Context, args map[string]any, _ ToolOptions) (any, error) {
	t, err := m.tabForArgs(ctx, args)
	if err != nil {
		return nil, err
	}
	var out map[string]any
	if err := m.evalScript(ctx, t, nil, jsGetMetadata, &out); err != nil {
		return nil, err
	}
	out["tabId"] = t.id
	return out, nil
}

const jsExtractData = `
const clean = __ks.clean;
let root = document.body;
if (args.selector) {
  root = document.querySelector(args.selector);
  if (!root) throw new Error('No element matches selector "' + args.selector + '"');
}
const headings = Array.from(root.querySelectorAll('h1,h2,h3,h4,h5,h6')).filter(__ks.visible).slice(0, 50).map((el) => ({level: Number(el.tagName.slice(1)), text: clean(el.innerText).slice(0, 300), selector: __ks.selector(el)}));
const paragraphs = Array.from(root.querySelectorAll('p')).filter(__ks.visible).slice(0, 100).map((el) => clean(el.innerText).slice(0, 600)).filter(Boolean);
const lists = Array.from(root.querySelectorAll('ul,ol')).filter(__ks.visible).slice(0, 30).map((el) => ({
  type: el.tagName.toLowerCase(),
  items: Array.from(el.querySelectorAll('li')).slice(0, 40).map((li) => clean(li.innerText).slice(0, 300))
}));
const tables = Array.from(root.querySelectorAll('table')).filter(__ks.visible).slice(0, 10).map((el) => ({
  headers: Array.from(el.querySelectorAll('thead th, thead td')).map((th) => clean(th.innerText)).slice(0, 20),
  rows: Array.from(el.querySelectorAll('tbody tr')).slice(0, 10).map((tr) => Array.from(tr.querySelectorAll('td,th')).map((cell) => clean(cell.innerText).slice(0, 120)))
}));
const links = Array.from(root.querySelectorAll('a[href]')).filter(__ks.visible).slice(0, 100).map((el) => ({text: clean(el.innerText).slice(0, 200), url: el.href}));
const images = Array.from(root.querySelectorAll('img')).filter(__ks.visible).slice(0, 60).map((el) => ({src: (el.currentSrc || el.src || '').slice(0, 300), alt: (el.getAttribute('alt') || '').slice(0, 200)}));
const metas = {};
document.querySelectorAll('meta[name],meta[property]').forEach((el) => {
  const key = el.getAttribute('name') || el.getAttribute('property');
  if (key && /^(description|og:title|og:description|og:site_name|author|article:published_time|keywords)$/i.test(key)) metas[key] = (el.getAttribute('content') || '').slice(0, 500);
});
const jsonLd = [];
for (const script of Array.from(document.querySelectorAll('script[type="application/ld+json"]')).slice(0, 10)) {
  const text = (script.textContent || '').trim();
  if (!text) continue;
  try { jsonLd.push(JSON.parse(text)); } catch (e) { jsonLd.push({parseError: true, raw: text.slice(0, 500), error: String(e && e.message || e)}); }
}
return {
  url: location.href || '',
  title: document.title || '',
  description: (document.querySelector('meta[name="description"]') || {}).content || '',
  headings, paragraphs, lists, tables, links, images, metas, jsonLd
};
`

func (m *Manager) toolExtractData(ctx context.Context, args map[string]any, _ ToolOptions) (any, error) {
	t, err := m.tabForArgs(ctx, args)
	if err != nil {
		return nil, err
	}
	var out map[string]any
	if err := m.evalScript(ctx, t, map[string]any{"selector": argString(args, "selector")}, jsExtractData, &out); err != nil {
		return nil, err
	}
	out["tabId"] = t.id
	return out, nil
}

const jsExtractStructuredData = `
const jsonLd = [];
for (const script of Array.from(document.querySelectorAll('script[type="application/ld+json"]')).slice(0, 20)) {
  const text = (script.textContent || '').trim();
  if (!text) continue;
  try { jsonLd.push(JSON.parse(text)); } catch (e) { jsonLd.push({parseError: true, raw: text.slice(0, 300), error: String(e && e.message || e)}); }
}
const microdata = Array.from(document.querySelectorAll('[itemscope]')).slice(0, 40).map((el) => {
  const props = {};
  for (const item of Array.from(el.querySelectorAll('[itemprop]'))) {
    const key = item.getAttribute('itemprop');
    let value = item.getAttribute('content') || item.getAttribute('href') || item.getAttribute('src') || (item.innerText || '').trim();
    props[key] = String(value).slice(0, 300);
  }
  return {itemType: el.getAttribute('itemtype') || '', id: el.id || '', props};
});
const openGraph = {};
const twitter = {};
document.querySelectorAll('meta[property],meta[name]').forEach((el) => {
  const key = el.getAttribute('property') || el.getAttribute('name') || '';
  const value = (el.getAttribute('content') || '').slice(0, 500);
  if (/^og:/i.test(key)) openGraph[key] = value;
  if (/^twitter:/i.test(key)) twitter[key] = value;
});
return {url: location.href || '', title: document.title || '', jsonLd, microdata, openGraph, twitter};
`

func (m *Manager) toolExtractStructuredData(ctx context.Context, args map[string]any, _ ToolOptions) (any, error) {
	t, err := m.tabForArgs(ctx, args)
	if err != nil {
		return nil, err
	}
	var out map[string]any
	if err := m.evalScript(ctx, t, nil, jsExtractStructuredData, &out); err != nil {
		return nil, err
	}
	out["tabId"] = t.id
	return out, nil
}

// ---------------------------------------------------------------------------
// Search aliases
// ---------------------------------------------------------------------------

func (m *Manager) toolGetSearchResults(ctx context.Context, args map[string]any, opts ToolOptions) (any, error) {
	return m.toolSearch(ctx, "browser_search", args, opts)
}

func (m *Manager) toolExtractSearchLinks(ctx context.Context, args map[string]any, opts ToolOptions) (any, error) {
	query := firstNonEmpty(argString(args, "query"), argString(args, "q"))
	limit := argInt(args, "limit", 20, 1, 100)
	if query != "" {
		out, err := m.toolSearch(ctx, "browser_search", args, opts)
		if err != nil {
			return nil, err
		}
		if parsed, ok := out.(map[string]any); ok {
			return map[string]any{
				"engine":      parsed["engine"],
				"query":       parsed["query"],
				"page":        parsed["page"],
				"url":         parsed["url"],
				"resultCount": parsed["resultCount"],
				"links":       parsed["results"],
				"hasNextPage": parsed["hasNextPage"],
			}, nil
		}
		return out, nil
	}
	t, err := m.tabForArgs(ctx, args)
	if err != nil {
		return nil, err
	}
	state, err := m.reconstructSearchState(ctx, t, limit)
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"engine":      state.Engine,
		"query":       state.Query,
		"page":        state.Page,
		"url":         redactSecrets(state.URL),
		"resultCount": len(state.Results),
		"links":       publicSearchResults(state.Results),
		"hasNextPage": state.HasNextPage,
	}, nil
}

// ---------------------------------------------------------------------------
// Forms: checkbox / radio
// ---------------------------------------------------------------------------

func (m *Manager) toolSetCheckbox(ctx context.Context, args map[string]any, opts ToolOptions, desired bool) (any, error) {
	t, err := m.tabForArgs(ctx, args)
	if err != nil {
		return nil, err
	}
	if err := m.verificationGuard(t); err != nil {
		return nil, err
	}
	spec := targetSpec(args)
	if len(spec) == 0 {
		return nil, errors.New("provide selector, text, role/name, label, placeholder, name, or x/y coordinates for the checkbox")
	}
	info, err := m.resolveTarget(ctx, t, spec)
	if err != nil {
		return nil, err
	}
	meta := info.Meta
	tag := strings.ToLower(fmt.Sprint(meta["tag"]))
	typ := strings.ToLower(fmt.Sprint(meta["type"]))
	role := strings.ToLower(fmt.Sprint(meta["role"]))
	isCheckbox := (tag == "input" && typ == "checkbox") || role == "checkbox" || role == "switch"
	if !isCheckbox {
		return nil, fmt.Errorf("target is not a checkbox (got <%s> type=%q role=%q)", tag, typ, role)
	}
	if meta["disabled"] == true {
		return nil, errors.New("checkbox is disabled")
	}
	if need, reason := clickConfirmation(meta); need {
		question := reason + "\n\n" + describeTarget(meta) + "\n\nAllow this change?"
		approved, err := requireConfirmation(ctx, opts, UserPrompt{
			Header:   "Confirm browser action",
			Question: redactSecrets(question),
			Options:  []string{"Confirm", "Cancel"},
		})
		if err != nil {
			return nil, err
		}
		if !approved {
			return map[string]any{"checked": false, "cancelled": true, "message": "User declined the checkbox change.", "element": meta}, nil
		}
	}
	beforeTabs := m.tabIDSet()
	beforeBrief := m.safeBrief(ctx, t)
	body := `
const el = __ks.resolve(args.target);
if (el.disabled) throw new Error('Checkbox is disabled');
const before = !!el.checked;
__ks.setChecked(el, args.desired);
return {checked: !!el.checked, before};
`
	var out map[string]any
	if err := m.evalScript(ctx, t, map[string]any{"target": spec, "desired": desired}, body, &out); err != nil {
		return nil, err
	}
	out["action"] = "check"
	if !desired {
		out["action"] = "uncheck"
	}
	out["element"] = meta
	for k, v := range m.interactionOutcome(ctx, t, beforeTabs, beforeBrief.URL) {
		out[k] = v
	}
	return out, nil
}

func (m *Manager) toolSelectRadio(ctx context.Context, args map[string]any, _ ToolOptions) (any, error) {
	t, err := m.tabForArgs(ctx, args)
	if err != nil {
		return nil, err
	}
	if err := m.verificationGuard(t); err != nil {
		return nil, err
	}
	// Only element locators belong in the resolve target; name/value/label
	// drive the radio-group lookup below and must not be treated as a locator
	// (otherwise __ks.resolve would match the first radio of the group).
	elemSpec := map[string]any{}
	for _, key := range []string{"selector", "index", "text", "exact", "role", "placeholder", "x", "y"} {
		if v, ok := args[key]; ok {
			elemSpec[key] = v
		}
	}
	name := argString(args, "name")
	value := argString(args, "value")
	label := argString(args, "label")
	if len(elemSpec) == 0 && name == "" {
		return nil, errors.New("provide a radio target (selector/text/role) or a radio group name")
	}
	body := `
let el = null;
if (args.target && Object.keys(args.target).length) {
  el = __ks.resolve(args.target);
} else if (args.name) {
  const radios = Array.from(document.querySelectorAll('input[type="radio"]')).filter((r) => (r.getAttribute('name') || r.name || '') === args.name);
  if (args.value) {
    el = radios.find((r) => r.value === args.value || __ks.clean(r.value).toLowerCase() === String(args.value).toLowerCase()) || null;
  }
  if (!el && args.label) {
    el = radios.find((r) => __ks.clean(__ks.fieldLabel(r)).toLowerCase().includes(String(args.label).toLowerCase())) || null;
  }
  if (!el && !args.value && !args.label) el = radios[0] || null;
  if (!el && (args.value || args.label)) throw new Error('No radio in group "' + args.name + '" matched the requested value/label');
  if (!el) throw new Error('Radio group "' + args.name + '" has no available radio button');
}
if (!el) throw new Error('No radio button found');
if (el.tagName !== 'INPUT' || (el.getAttribute('type') || '').toLowerCase() !== 'radio') throw new Error('Target is not a radio button');
if (el.disabled) throw new Error('Radio button is disabled');
const before = !!el.checked;
__ks.setChecked(el, true);
return {
  checked: !!el.checked,
  before,
  name: el.getAttribute('name') || el.name || '',
  value: el.value || '',
  label: __ks.fieldLabel(el).slice(0, 200),
  selector: __ks.selector(el)
};
`
	var out map[string]any
	if err := m.evalScript(ctx, t, map[string]any{"target": elemSpec, "name": name, "value": value, "label": label}, body, &out); err != nil {
		return nil, err
	}
	out["selected"] = out["checked"] == true
	out["url"] = m.mustCurrentURL(ctx, t)
	return out, nil
}

// ---------------------------------------------------------------------------
// Files / visual
// ---------------------------------------------------------------------------

func (m *Manager) toolWaitForDownload(ctx context.Context, args map[string]any, _ ToolOptions) (any, error) {
	m.mu.Lock()
	// Only downloads already terminal at wait start are excluded from the
	// loop scan. A download that began (e.g. from the previous click call)
	// but is still in progress must be waited on, not skipped forever.
	beforeTerminal := map[string]bool{}
	for id, d := range m.downloads {
		if d != nil && (d.State == "completed" || d.State == "canceled" || d.Error != "") {
			beforeTerminal[id] = true
		}
	}
	m.mu.Unlock()
	downloadID := argString(args, "download_id")
	urlContains := strings.ToLower(argString(args, "url_contains"))
	filename := argString(args, "filename")
	hasFilter := downloadID != "" || urlContains != "" || filename != ""
	scan := func(skipBefore bool) *Download {
		m.mu.Lock()
		defer m.mu.Unlock()
		var item *Download
		// Newest first: with a filter, the most recent matching download
		// is the one the wait is about, not the oldest ever recorded.
		for idx := len(m.downloadOrder) - 1; idx >= 0; idx-- {
			id := m.downloadOrder[idx]
			d := m.downloads[id]
			if d == nil {
				continue
			}
			if skipBefore && beforeTerminal[id] {
				continue
			}
			if downloadID != "" && d.ID != downloadID {
				continue
			}
			if urlContains != "" && !strings.Contains(strings.ToLower(d.URL), urlContains) {
				continue
			}
			if filename != "" && !strings.EqualFold(filepath.Base(d.SuggestedFilename), filename) && !strings.EqualFold(d.SuggestedFilename, filename) {
				continue
			}
			if d.State == "completed" || d.State == "canceled" || d.Error != "" {
				copied := *d
				item = &copied
				break
			}
		}
		return item
	}
	report := func(item *Download, started time.Time) map[string]any {
		return map[string]any{
			"matched":    item.State == "completed",
			"downloaded": item.State == "completed",
			"id":         item.ID,
			"url":        redactSecrets(item.URL),
			"filename":   item.SuggestedFilename,
			"path":       item.Path,
			"state":      item.State,
			"size":       item.ReceivedBytes,
			"waitedMs":   time.Since(started).Milliseconds(),
			"error":      item.Error,
		}
	}
	timeout := normalizeTimeout(args, "timeout_ms", 45000, 300000)
	started := time.Now()
	// When a specific filter is given, an already-completed matching download
	// satisfies the wait immediately.
	if hasFilter {
		if item := scan(false); item != nil {
			return report(item, started), nil
		}
	}
	deadline := started.Add(timeout)
	for {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if item := scan(true); item != nil {
			return report(item, started), nil
		}
		if time.Now().After(deadline) {
			return map[string]any{
				"matched":  false,
				"timeout":  true,
				"waitedMs": time.Since(started).Milliseconds(),
				"message":  "no matching download completed within the timeout",
			}, nil
		}
		if !sleepCtx(ctx, 200*time.Millisecond) {
			return nil, ctx.Err()
		}
	}
}

// resolveOutputPath resolves a save destination for generated files (PDF,
// HTML). It mirrors the screenshot path rules: project root and app data
// directories are allowed, anything else requires explicit confirmation.
func resolveOutputPath(ctx context.Context, rawPath, defaultBase, ext string, opts ToolOptions, m *Manager) (absPath string, relPath string, inline bool, err error) {
	projectRoot := strings.TrimSpace(opts.ProjectRoot)
	configDir := filepath.Join(m.cfg.ConfigDir, "browser", "media")
	rawPath = strings.TrimSpace(rawPath)
	if rawPath == "" {
		name := fmt.Sprintf("%s-%d.%s", defaultBase, time.Now().UnixNano(), ext)
		if projectRoot != "" {
			rel := filepath.ToSlash(filepath.Join(".ks-agent", "media", name))
			abs := filepath.Join(projectRoot, filepath.FromSlash(rel))
			return abs, rel, true, nil
		}
		return filepath.Join(configDir, name), "", false, nil
	}
	var candidate string
	if filepath.IsAbs(rawPath) {
		candidate = filepath.Clean(rawPath)
	} else if projectRoot != "" {
		clean, cerr := fsx.CleanRelative(rawPath)
		if cerr != nil || clean == "" || clean == "." {
			return "", "", false, errors.New("path must stay inside the project directory")
		}
		candidate = filepath.Join(projectRoot, filepath.FromSlash(clean))
	} else {
		clean := filepath.Clean(rawPath)
		if clean == ".." || strings.HasPrefix(clean, ".."+string(filepath.Separator)) || filepath.IsAbs(clean) {
			return "", "", false, errors.New("path must stay inside the project or app data directory")
		}
		candidate = filepath.Join(configDir, clean)
	}
	currentExt := strings.ToLower(filepath.Ext(candidate))
	if currentExt == "" {
		candidate += "." + ext
	} else if currentExt != "."+ext {
		candidate = strings.TrimSuffix(candidate, currentExt) + "." + ext
	}
	candidate = filepath.Clean(candidate)
	allowed := false
	if projectRoot != "" {
		if ok, _ := pathWithinRoot(candidate, projectRoot); ok {
			allowed = true
		}
	}
	if !allowed {
		if ok, _ := pathWithinRoot(candidate, m.cfg.ConfigDir); ok {
			allowed = true
		}
	}
	if !allowed {
		approved, cerr := requireConfirmation(ctx, opts, UserPrompt{
			Header:   "Confirm file location",
			Question: fmt.Sprintf("The assistant wants to save a browser file outside the project and app data directories:\n%s\n\nAllow writing this file?", candidate),
			Options:  []string{"Allow", "Cancel"},
		})
		if cerr != nil {
			return "", "", false, cerr
		}
		if !approved {
			return "", "", false, errors.New("save cancelled: the user did not approve the file location")
		}
	}
	if projectRoot != "" {
		if ok, _ := pathWithinRoot(candidate, projectRoot); ok {
			if rel, rerr := filepath.Rel(projectRoot, candidate); rerr == nil {
				return candidate, filepath.ToSlash(rel), true, nil
			}
		}
	}
	return candidate, "", false, nil
}

func (m *Manager) toolPrintPage(ctx context.Context, args map[string]any, opts ToolOptions) (any, error) {
	t, err := m.tabForArgs(ctx, args)
	if err != nil {
		return nil, err
	}
	rawPath := firstNonEmpty(argString(args, "path"), argString(args, "filename"))
	absPath, relPath, inline, err := resolveOutputPath(ctx, rawPath, "browser-print", "pdf", opts, m)
	if err != nil {
		return nil, err
	}
	params := map[string]any{
		"transferMode":      "ReturnAsBase64",
		"landscape":         argBool(args, "landscape", false),
		"printBackground":   argBool(args, "print_background", true),
		"preferCSSPageSize": argBool(args, "prefer_css_page_size", false),
	}
	if scale := argFloat(args, "scale", 0); scale > 0 {
		if scale < 0.1 || scale > 2 {
			return nil, errors.New("scale must be between 0.1 and 2")
		}
		params["scale"] = scale
	}
	if width := argFloat(args, "paper_width", 0); width > 0 {
		params["paperWidth"] = width
	}
	if height := argFloat(args, "paper_height", 0); height > 0 {
		params["paperHeight"] = height
	}
	var result struct {
		Data string `json:"data"`
	}
	if err := m.tabCall(ctx, t, "Page.printToPDF", params, &result); err != nil {
		return nil, err
	}
	if strings.TrimSpace(result.Data) == "" {
		return nil, errors.New("browser returned an empty PDF")
	}
	data, err := base64.StdEncoding.DecodeString(result.Data)
	if err != nil {
		return nil, fmt.Errorf("decode PDF: %w", err)
	}
	if len(data) > 64<<20 {
		return nil, errors.New("PDF is too large (limit 64 MB)")
	}
	if err := os.MkdirAll(filepath.Dir(absPath), 0o755); err != nil {
		return nil, fmt.Errorf("create output directory: %w", err)
	}
	if info, statErr := os.Stat(absPath); statErr == nil && info.Mode().IsRegular() && !argBool(args, "overwrite", false) {
		approved, cerr := requireConfirmation(ctx, opts, UserPrompt{
			Header:   "Confirm overwriting file",
			Question: fmt.Sprintf("The assistant wants to overwrite the existing file:\n%s\n\nAllow replacing it with the printed PDF?", absPath),
			Options:  []string{"Overwrite", "Cancel"},
		})
		if cerr != nil {
			return nil, cerr
		}
		if !approved {
			return map[string]any{"saved": false, "cancelled": true, "message": "User declined overwriting the existing file."}, nil
		}
	}
	if err := os.WriteFile(absPath, data, 0o644); err != nil {
		return nil, fmt.Errorf("write PDF: %w", err)
	}
	brief := m.safeBrief(ctx, t)
	out := map[string]any{
		"saved":   true,
		"format":  "pdf",
		"path":    absPath,
		"bytes":   len(data),
		"url":     redactSecrets(brief.URL),
		"title":   redactSecrets(brief.Title),
		"tabId":   t.id,
		"savedAt": time.Now().UnixMilli(),
		"inline":  inline && relPath != "",
	}
	if inline && relPath != "" {
		out["path"] = relPath
		out["projectPath"] = relPath
	} else {
		out["absolutePath"] = absPath
	}
	return out, nil
}

func (m *Manager) toolSavePage(ctx context.Context, args map[string]any, opts ToolOptions) (any, error) {
	t, err := m.tabForArgs(ctx, args)
	if err != nil {
		return nil, err
	}
	rawPath := firstNonEmpty(argString(args, "path"), argString(args, "filename"))
	absPath, relPath, inline, err := resolveOutputPath(ctx, rawPath, "browser-page", "html", opts, m)
	if err != nil {
		return nil, err
	}
	body := `
const el = args.selector ? document.querySelector(args.selector) : document.documentElement;
if (!el) throw new Error('Element not found');
return args.outer === false ? el.innerHTML : el.outerHTML;
`
	html, err := m.evalString(ctx, t, jsScript(map[string]any{"selector": argString(args, "selector"), "outer": argBool(args, "outer", true)}, body))
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Dir(absPath), 0o755); err != nil {
		return nil, fmt.Errorf("create output directory: %w", err)
	}
	if info, statErr := os.Stat(absPath); statErr == nil && info.Mode().IsRegular() && !argBool(args, "overwrite", false) {
		approved, cerr := requireConfirmation(ctx, opts, UserPrompt{
			Header:   "Confirm overwriting file",
			Question: fmt.Sprintf("The assistant wants to overwrite the existing file:\n%s\n\nAllow replacing it with the saved page HTML?", absPath),
			Options:  []string{"Overwrite", "Cancel"},
		})
		if cerr != nil {
			return nil, cerr
		}
		if !approved {
			return map[string]any{"saved": false, "cancelled": true, "message": "User declined overwriting the existing file."}, nil
		}
	}
	if err := os.WriteFile(absPath, []byte(html), 0o644); err != nil {
		return nil, fmt.Errorf("write page: %w", err)
	}
	brief := m.safeBrief(ctx, t)
	out := map[string]any{
		"saved":   true,
		"format":  "html",
		"path":    absPath,
		"bytes":   len(html),
		"url":     redactSecrets(brief.URL),
		"title":   redactSecrets(brief.Title),
		"tabId":   t.id,
		"savedAt": time.Now().UnixMilli(),
		"inline":  false,
	}
	if inline && relPath != "" {
		out["path"] = relPath
		out["projectPath"] = relPath
		out["inline"] = true
	} else {
		out["absolutePath"] = absPath
	}
	return out, nil
}

const jsGetVisibleElements = `
const limit = Number(args.limit) || 120;
const selectorList = 'a,button,input,select,textarea,summary,[role="button"],[role="link"],[role="checkbox"],[role="radio"],[role="tab"],[role="menuitem"],[role="switch"],[role="searchbox"],[role="combobox"],[contenteditable="true"],[onclick]';
const all = Array.from(document.querySelectorAll(selectorList)).filter(__ks.visible);
const elements = all.slice(0, limit).map((el, index) => {
  const meta = __ks.meta(el);
  return {
    index,
    tag: meta.tag,
    type: meta.type || undefined,
    role: meta.role || undefined,
    text: (meta.text || '').slice(0, 200) || undefined,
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
    sensitive: meta.sensitive || undefined
  };
});
return {url: location.href || '', title: document.title || '', total: all.length, returned: elements.length, truncated: all.length > elements.length, elements};
`

func (m *Manager) toolGetVisibleElements(ctx context.Context, args map[string]any, _ ToolOptions) (any, error) {
	t, err := m.tabForArgs(ctx, args)
	if err != nil {
		return nil, err
	}
	limit := argInt(args, "limit", 120, 1, 400)
	var out map[string]any
	if err := m.evalScript(ctx, t, map[string]any{"limit": limit}, jsGetVisibleElements, &out); err != nil {
		return nil, err
	}
	out["tabId"] = t.id
	return out, nil
}

func (m *Manager) toolInspectVisualLayout(ctx context.Context, args map[string]any, _ ToolOptions) (any, error) {
	t, err := m.tabForArgs(ctx, args)
	if err != nil {
		return nil, err
	}
	var metrics struct {
		LayoutViewport struct {
			PageX        float64 `json:"pageX"`
			PageY        float64 `json:"pageY"`
			ClientWidth  int     `json:"clientWidth"`
			ClientHeight int     `json:"clientHeight"`
		} `json:"layoutViewport"`
		ContentSize struct {
			Width  float64 `json:"width"`
			Height float64 `json:"height"`
		} `json:"contentSize"`
		CSSContentSize struct {
			Width  float64 `json:"width"`
			Height float64 `json:"height"`
		} `json:"cssContentSize"`
	}
	metricsErr := m.tabCall(ctx, t, "Page.getLayoutMetrics", nil, &metrics)
	body := `
const doc = document.documentElement;
const body = document.body || doc;
const landmarkSelectors = ['header','nav','main','aside','footer','section','article','form','table'];
const landmarks = [];
for (const sel of landmarkSelectors) {
  for (const el of Array.from(document.querySelectorAll(sel)).filter(__ks.visible).slice(0, 12)) {
    const r = el.getBoundingClientRect();
    landmarks.push({
      tag: sel,
      selector: __ks.selector(el),
      text: __ks.clean(el.innerText).slice(0, 120),
      rect: {x: Math.round(r.x), y: Math.round(r.y), width: Math.round(r.width), height: Math.round(r.height)}
    });
  }
}
const headings = Array.from(document.querySelectorAll('h1,h2,h3,h4,h5,h6')).filter(__ks.visible).slice(0, 30).map((el) => {
  const r = el.getBoundingClientRect();
  return {level: Number(el.tagName.slice(1)), text: __ks.clean(el.innerText).slice(0, 200), rect: {x: Math.round(r.x), y: Math.round(r.y), width: Math.round(r.width), height: Math.round(r.height)}};
});
return {
  viewport: {width: window.innerWidth || 0, height: window.innerHeight || 0, devicePixelRatio: window.devicePixelRatio || 1},
  scroll: {x: Math.round(window.scrollX || 0), y: Math.round(window.scrollY || 0), width: Math.max(doc.scrollWidth || 0, body.scrollWidth || 0), height: Math.max(doc.scrollHeight || 0, body.scrollHeight || 0)},
  landmarks,
  headings
};
`
	var out map[string]any
	if err := m.evalScript(ctx, t, nil, body, &out); err != nil {
		return nil, err
	}
	out["layout"] = map[string]any{
		"layoutViewport": metrics.LayoutViewport,
		"contentSize":    metrics.ContentSize,
		"cssContentSize": metrics.CSSContentSize,
	}
	if metricsErr != nil {
		out["layoutError"] = redactSecrets(metricsErr.Error())
	}
	out["url"] = m.mustCurrentURL(ctx, t)
	out["tabId"] = t.id
	return out, nil
}

// resolveReadPath restricts image reads for comparison to the project, app
// data and user config directories; anything else requires confirmation.
func resolveReadPath(rawPath string, opts ToolOptions, m *Manager, ctx context.Context) (string, error) {
	rawPath = strings.TrimSpace(rawPath)
	if rawPath == "" {
		return "", errors.New("path is required")
	}
	var candidate string
	if filepath.IsAbs(rawPath) {
		candidate = filepath.Clean(rawPath)
	} else if projectRoot := strings.TrimSpace(opts.ProjectRoot); projectRoot != "" {
		clean, err := fsx.CleanRelative(rawPath)
		if err != nil {
			return "", fmt.Errorf("invalid path %q: %w", rawPath, err)
		}
		candidate = filepath.Join(projectRoot, filepath.FromSlash(clean))
	} else {
		return "", fmt.Errorf("relative path %q requires a project root", rawPath)
	}
	if info, err := os.Stat(candidate); err != nil || !info.Mode().IsRegular() {
		return "", fmt.Errorf("file not found: %s", rawPath)
	}
	allowed := false
	if root := strings.TrimSpace(opts.ProjectRoot); root != "" {
		if ok, _ := pathWithinRoot(candidate, root); ok {
			allowed = true
		}
	}
	if !allowed {
		if ok, _ := pathWithinRoot(candidate, m.cfg.ConfigDir); ok {
			allowed = true
		}
	}
	if !allowed {
		approved, err := requireConfirmation(ctx, opts, UserPrompt{
			Header:   "Confirm image location",
			Question: fmt.Sprintf("The assistant wants to read an image file outside the project and app data directories:\n%s\n\nAllow reading this file?", candidate),
			Options:  []string{"Allow", "Cancel"},
		})
		if err != nil {
			return "", err
		}
		if !approved {
			return "", errors.New("read cancelled: the user did not approve the image location")
		}
	}
	return candidate, nil
}

func resizeImage(src image.Image, srcBounds image.Rectangle, w, h int) image.Image {
	if srcBounds.Dx() == w && srcBounds.Dy() == h {
		return src
	}
	dst := image.NewRGBA(image.Rect(0, 0, w, h))
	xdraw.ApproxBiLinear.Scale(dst, dst.Bounds(), src, srcBounds, xdraw.Over, nil)
	return dst
}

func (m *Manager) toolCompareScreenshots(ctx context.Context, args map[string]any, opts ToolOptions) (any, error) {
	pathA := firstNonEmpty(argString(args, "path_a"), argString(args, "before"), argString(args, "left"), argString(args, "first"), argString(args, "a"))
	pathB := firstNonEmpty(argString(args, "path_b"), argString(args, "after"), argString(args, "right"), argString(args, "second"), argString(args, "b"))
	if pathA == "" || pathB == "" {
		return nil, errors.New("provide two image paths (path_a/path_b, before/after, left/right, or first/second)")
	}
	absA, err := resolveReadPath(pathA, opts, m, ctx)
	if err != nil {
		return nil, err
	}
	absB, err := resolveReadPath(pathB, opts, m, ctx)
	if err != nil {
		return nil, err
	}
	dataA, err := os.ReadFile(absA)
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", pathA, err)
	}
	dataB, err := os.ReadFile(absB)
	if err != nil {
		return nil, fmt.Errorf("read %s: %w", pathB, err)
	}
	imgA, formatA, err := image.Decode(bytes.NewReader(dataA))
	if err != nil {
		return nil, fmt.Errorf("decode %s: %w", pathA, err)
	}
	imgB, formatB, err := image.Decode(bytes.NewReader(dataB))
	if err != nil {
		return nil, fmt.Errorf("decode %s: %w", pathB, err)
	}
	boundsA := imgA.Bounds()
	boundsB := imgB.Bounds()
	if boundsA.Dx() < 1 || boundsA.Dy() < 1 || boundsB.Dx() < 1 || boundsB.Dy() < 1 {
		return nil, errors.New("image has invalid dimensions")
	}
	maxDim := argInt(args, "max_dim", 1600, 256, 4096)
	// Scale each image independently (aspect preserved), then compare the
	// shared top-left crop. Resizing B to A's aspect would distort it and
	// can manufacture false "identical" results.
	fit := func(b image.Rectangle) (int, int) {
		w, h := b.Dx(), b.Dy()
		if w > maxDim || h > maxDim {
			s := float64(maxDim) / float64(maxInt(w, h))
			w, h = int(float64(w)*s), int(float64(h)*s)
		}
		if w < 1 {
			w = 1
		}
		if h < 1 {
			h = 1
		}
		return w, h
	}
	wa, ha := fit(boundsA)
	wb, hb := fit(boundsB)
	imgA2 := resizeImage(imgA, boundsA, wa, ha)
	imgB2 := resizeImage(imgB, boundsB, wb, hb)
	targetW := wa
	if wb < targetW {
		targetW = wb
	}
	targetH := ha
	if hb < targetH {
		targetH = hb
	}
	resized := boundsA.Dx() != boundsB.Dx() || boundsA.Dy() != boundsB.Dy() || wa != boundsA.Dx() || wb != boundsB.Dx()
	threshold := argInt(args, "threshold", 8, 0, 255)
	total := targetW * targetH
	changed := 0
	maxDiff := 0
	var sumDiff int64
	for y := 0; y < targetH; y++ {
		for x := 0; x < targetW; x++ {
			ra, ga, ba, _ := imgA2.At(x, y).RGBA()
			rb, gb, bb, _ := imgB2.At(x, y).RGBA()
			dr := int(ra>>8) - int(rb>>8)
			dg := int(ga>>8) - int(gb>>8)
			db := int(ba>>8) - int(bb>>8)
			if dr < 0 {
				dr = -dr
			}
			if dg < 0 {
				dg = -dg
			}
			if db < 0 {
				db = -db
			}
			sumDiff += int64(dr) + int64(dg) + int64(db)
			diff := dr
			if dg > diff {
				diff = dg
			}
			if db > diff {
				diff = db
			}
			if diff > maxDiff {
				maxDiff = diff
			}
			if diff > threshold {
				changed++
			}
		}
	}
	percentChanged := 0.0
	if total > 0 {
		percentChanged = float64(changed) / float64(total) * 100
	}
	avgChannelDiff := 0.0
	if total > 0 {
		avgChannelDiff = float64(sumDiff) / float64(total*3)
	}
	infoA, _ := os.Stat(absA)
	infoB, _ := os.Stat(absB)
	sizeA, sizeB := int64(0), int64(0)
	if infoA != nil {
		sizeA = infoA.Size()
	}
	if infoB != nil {
		sizeB = infoB.Size()
	}
	return map[string]any{
		"compared":       true,
		"identical":      boundsA.Dx() == boundsB.Dx() && boundsA.Dy() == boundsB.Dy() && changed == 0 && maxDiff == 0,
		"sameDimensions": boundsA.Dx() == boundsB.Dx() && boundsA.Dy() == boundsB.Dy(),
		"resized":        resized,
		"width":          targetW,
		"height":         targetH,
		"totalPixels":    total,
		"changedPixels":  changed,
		"percentChanged": percentChanged,
		"maxChannelDiff": maxDiff,
		"avgChannelDiff": avgChannelDiff,
		"threshold":      threshold,
		"a":              map[string]any{"path": absA, "format": formatA, "width": boundsA.Dx(), "height": boundsA.Dy(), "bytes": sizeA},
		"b":              map[string]any{"path": absB, "format": formatB, "width": boundsB.Dx(), "height": boundsB.Dy(), "bytes": sizeB},
	}, nil
}

// ---------------------------------------------------------------------------
// Tabs / windows
// ---------------------------------------------------------------------------

func (m *Manager) toolDuplicateTab(ctx context.Context, args map[string]any, _ ToolOptions) (any, error) {
	t, err := m.tabForArgs(ctx, args)
	if err != nil {
		return nil, err
	}
	if err := m.verificationGuard(t); err != nil {
		return nil, err
	}
	brief := m.safeBrief(ctx, t)
	target := brief.URL
	if target == "" {
		target = "about:blank"
	}
	created, err := m.createTabLocked(ctx, target, true, false)
	if err != nil {
		return nil, err
	}
	newBrief := m.safeBrief(ctx, created)
	return map[string]any{
		"duplicated":  true,
		"sourceTabId": t.id,
		"tab":         m.findTabInfo(created),
		"url":         redactSecrets(newBrief.URL),
		"title":       redactSecrets(newBrief.Title),
		"activeTabId": created.id,
	}, nil
}

func (m *Manager) toolCloseWindow(ctx context.Context, args map[string]any, _ ToolOptions) (any, error) {
	t, err := m.resolveTabSelector(ctx, args)
	if err != nil {
		return nil, err
	}
	m.syncTabs(ctx)
	m.mu.Lock()
	windowID := t.windowID
	m.mu.Unlock()
	if windowID == 0 {
		var win struct {
			WindowID int64 `json:"windowId"`
		}
		if err := m.browserCall(ctx, "Browser.getWindowForTarget", map[string]any{"targetId": t.id}, &win); err == nil && win.WindowID != 0 {
			windowID = win.WindowID
			m.mu.Lock()
			t.windowID = windowID
			m.mu.Unlock()
		}
	}
	// Resolve any sibling tabs whose windowId was never recorded so the
	// whole window (not just tabs that recorded theirs) is closed.
	if windowID != 0 {
		m.mu.Lock()
		candidates := append([]*tab(nil), m.tabs...)
		m.mu.Unlock()
		for _, item := range candidates {
			if item == nil || item.closing || item.windowID != 0 {
				continue
			}
			var win struct {
				WindowID int64 `json:"windowId"`
			}
			if err := m.browserCall(ctx, "Browser.getWindowForTarget", map[string]any{"targetId": item.id}, &win); err == nil && win.WindowID != 0 {
				m.mu.Lock()
				item.windowID = win.WindowID
				m.mu.Unlock()
			}
		}
	}
	m.mu.Lock()
	var victims []*tab
	total := 0
	for _, item := range m.tabs {
		if item == nil || item.closing {
			continue
		}
		total++
		if windowID != 0 && item.windowID == windowID {
			victims = append(victims, item)
		}
	}
	m.mu.Unlock()
	if len(victims) == 0 {
		victims = []*tab{t}
	}
	// Avoid closing the last remaining tab: open a blank tab first.
	if len(victims) >= total {
		if _, err := m.createTabLocked(ctx, "about:blank", true, false); err != nil {
			return nil, err
		}
	}
	closed := 0
	for _, victim := range victims {
		if err := m.closeTabLocked(ctx, victim); err == nil {
			closed++
		}
	}
	m.syncTabs(ctx)
	m.mu.Lock()
	remaining := 0
	for _, item := range m.tabs {
		if item != nil && !item.closing {
			remaining++
		}
	}
	activeID := m.activeID
	m.mu.Unlock()
	return map[string]any{
		"closed":      closed > 0,
		"closedTabs":  closed,
		"windowId":    windowID,
		"activeTabId": activeID,
		"remaining":   remaining,
	}, nil
}

func (m *Manager) toolGetActiveTab(ctx context.Context, args map[string]any, _ ToolOptions) (any, error) {
	t, err := m.tabForArgs(ctx, args)
	if err != nil {
		return nil, err
	}
	info := m.findTabInfo(t)
	brief := m.safeBrief(ctx, t)
	return map[string]any{
		"tab":         info,
		"url":         redactSecrets(brief.URL),
		"title":       redactSecrets(brief.Title),
		"activeTabId": t.id,
		"active":      true,
	}, nil
}

// ---------------------------------------------------------------------------
// Sessions / storage
// ---------------------------------------------------------------------------

func (m *Manager) toolClearSession(ctx context.Context, args map[string]any, opts ToolOptions) (any, error) {
	path, err := m.sessionLoadPath(args, opts)
	if err != nil {
		return nil, err
	}
	approved, err := requireConfirmation(ctx, opts, UserPrompt{
		Header:   "Confirm deleting saved session",
		Question: fmt.Sprintf("The assistant wants to permanently delete the saved browser session file:\n%s\n\nThis removes the stored cookies and site storage for that session. Allow this deletion?", path),
		Options:  []string{"Delete session", "Cancel"},
	})
	if err != nil {
		return nil, err
	}
	if !approved {
		return map[string]any{"cleared": false, "cancelled": true, "message": "User declined deleting the session."}, nil
	}
	if err := os.Remove(path); err != nil {
		return nil, fmt.Errorf("delete session file: %w", err)
	}
	name := strings.TrimSuffix(filepath.Base(path), ".json")
	return map[string]any{"cleared": true, "name": name, "path": path, "message": "Saved session deleted."}, nil
}

func (m *Manager) toolGetLocalStorage(ctx context.Context, args map[string]any, _ ToolOptions) (any, error) {
	merged := copyArgs(args)
	merged["type"] = "local"
	merged["session"] = false
	merged["local"] = true
	return m.toolStorageGet(ctx, merged, ToolOptions{})
}

func (m *Manager) toolGetSessionStorage(ctx context.Context, args map[string]any, _ ToolOptions) (any, error) {
	merged := copyArgs(args)
	merged["type"] = "session"
	merged["session"] = true
	merged["local"] = false
	return m.toolStorageGet(ctx, merged, ToolOptions{})
}

// ---------------------------------------------------------------------------
// Waits / events
// ---------------------------------------------------------------------------

func (m *Manager) toolWaitForNavigation(ctx context.Context, args map[string]any, _ ToolOptions) (any, error) {
	t, err := m.tabForArgs(ctx, args)
	if err != nil {
		return nil, err
	}
	before := m.safeBrief(ctx, t).URL
	t.mu.Lock()
	beforeSeq := t.navSeq
	t.mu.Unlock()
	urlContains := argString(args, "url_contains")
	timeout := normalizeTimeout(args, "timeout_ms", 15000, 180000)
	started := time.Now()
	deadline := started.Add(timeout)
	for {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		brief := m.safeBrief(ctx, t)
		t.mu.Lock()
		seq := t.navSeq
		t.mu.Unlock()
		// Require an actual navigation event after this call started:
		// a url_contains already present in the current URL, or a reload
		// to the same URL, must not be decided by string polling alone.
		navigated := seq != beforeSeq || (brief.URL != "" && brief.URL != "about:blank" && brief.URL != before)
		matched := false
		if urlContains != "" {
			// Playwright-style: a URL that already matches counts
			// immediately; otherwise require a real navigation to it.
			alreadyMatched := strings.Contains(before, urlContains)
			matched = strings.Contains(brief.URL, urlContains) && (alreadyMatched || navigated)
		} else {
			matched = navigated && brief.URL != "" && brief.URL != "about:blank"
		}
		if matched {
			return map[string]any{
				"navigated": true,
				"matched":   true,
				"url":       redactSecrets(brief.URL),
				"title":     redactSecrets(brief.Title),
				"waitedMs":  time.Since(started).Milliseconds(),
			}, nil
		}
		if time.Now().After(deadline) {
			return map[string]any{
				"navigated": false,
				"matched":   false,
				"timeout":   true,
				"url":       redactSecrets(brief.URL),
				"waitedMs":  time.Since(started).Milliseconds(),
				"message":   "timed out waiting for navigation",
			}, nil
		}
		if !sleepCtx(ctx, 150*time.Millisecond) {
			return nil, ctx.Err()
		}
	}
}

func (m *Manager) toolWaitForPopup(ctx context.Context, args map[string]any, _ ToolOptions) (any, error) {
	before := m.tabIDSet()
	timeout := normalizeTimeout(args, "timeout_ms", 15000, 180000)
	started := time.Now()
	deadline := started.Add(timeout)
	for {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		// Poll CDP targets: page-opened popups are not registered in
		// m.tabs until a sync discovers them.
		m.syncTabs(ctx)
		if nt := m.findNewTab(before); nt != nil {
			brief := m.safeBrief(ctx, nt)
			m.mu.Lock()
			m.activeID = nt.id
			m.mu.Unlock()
			return map[string]any{
				"popup":       true,
				"matched":     true,
				"tab":         m.findTabInfo(nt),
				"url":         redactSecrets(brief.URL),
				"title":       redactSecrets(brief.Title),
				"activeTabId": nt.id,
				"waitedMs":    time.Since(started).Milliseconds(),
			}, nil
		}
		if time.Now().After(deadline) {
			return map[string]any{
				"popup":    false,
				"matched":  false,
				"timeout":  true,
				"waitedMs": time.Since(started).Milliseconds(),
				"message":  "no new tab or popup appeared",
			}, nil
		}
		if !sleepCtx(ctx, 150*time.Millisecond) {
			return nil, ctx.Err()
		}
	}
}

func (m *Manager) toolAcceptDialog(ctx context.Context, args map[string]any, opts ToolOptions) (any, error) {
	merged := copyArgs(args)
	merged["accept"] = true
	return m.toolHandleDialog(ctx, merged, opts)
}

func (m *Manager) toolDismissDialog(ctx context.Context, args map[string]any, opts ToolOptions) (any, error) {
	merged := copyArgs(args)
	merged["accept"] = false
	return m.toolHandleDialog(ctx, merged, opts)
}

// ---------------------------------------------------------------------------
// Read-only evaluation
// ---------------------------------------------------------------------------

func isAlnumASCII(c byte) bool {
	return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9')
}

// stripJSLiterals removes string literals and comments so assignment
// detection does not produce false positives from selector strings or text.
func stripJSLiterals(expr string) string {
	var b strings.Builder
	runes := []rune(expr)
	for i := 0; i < len(runes); i++ {
		c := runes[i]
		switch c {
		case '\'', '"', '`':
			quote := c
			i++
			for i < len(runes) {
				if runes[i] == '\\' {
					i += 2
					continue
				}
				if runes[i] == quote {
					break
				}
				i++
			}
			b.WriteString(" ")
		case '/':
			if i+1 < len(runes) && runes[i+1] == '/' {
				for i < len(runes) && runes[i] != '\n' {
					i++
				}
				b.WriteString(" ")
			} else if i+1 < len(runes) && runes[i+1] == '*' {
				i += 2
				for i+1 < len(runes) && !(runes[i] == '*' && runes[i+1] == '/') {
					i++
				}
				i++
				b.WriteString(" ")
			} else {
				b.WriteRune(c)
			}
		default:
			b.WriteRune(c)
		}
	}
	return b.String()
}

// hasAssignment reports whether the expression contains an assignment or
// increment/decrement operator (excluding comparisons and arrow functions).
func hasAssignment(expression string) bool {
	cleaned := stripJSLiterals(expression)
	for i := 0; i < len(cleaned); i++ {
		if cleaned[i] != '=' {
			continue
		}
		if i+1 < len(cleaned) && cleaned[i+1] == '=' {
			i++
			continue
		}
		if i+1 < len(cleaned) && cleaned[i+1] == '>' {
			continue
		}
		if i > 0 {
			switch cleaned[i-1] {
			case '!', '<', '>', '=':
				continue
			}
		}
		j := i - 1
		for j >= 0 && (cleaned[j] == ' ' || cleaned[j] == '\t' || cleaned[j] == '\n' || cleaned[j] == '\r') {
			j--
		}
		k := j
		for k >= 0 && (cleaned[k] == '_' || cleaned[k] == '$' || isAlnumASCII(cleaned[k])) {
			k--
		}
		word := cleaned[k+1 : j+1]
		if word == "const" || word == "let" || word == "var" {
			continue
		}
		return true
	}
	if strings.Contains(cleaned, "++") || strings.Contains(cleaned, "--") {
		return true
	}
	return false
}

// readOnlyExpressionOK conservatively rejects anything that could mutate the
// page, navigate, touch storage/cookies, or perform network/side-effect work.
func readOnlyExpressionOK(expression string) bool {
	if looksMutatingExpression(expression) {
		return false
	}
	if hasAssignment(expression) {
		return false
	}
	lower := strings.ToLower(expression)
	blocked := []string{
		"document.write", "document.cookie", "document.domain",
		".submit(", "requestsubmit", ".click(", ".focus(", ".blur(",
		".scroll(", ".scrollto(", ".scrollintoview(",
		"window.open", "history.", "localstorage", "sessionstorage",
		"indexeddb", "caches.", "cookiestore", "fetch(", "xmlhttprequest",
		"sendbeacon", "websocket", "postmessage", "settimeout(", "setinterval(",
		"debugger", ".setattribute(", ".removeattribute(", ".appendchild(",
		".insertbefore(", ".replacechild(", ".remove(", ".append(", ".prepend(",
		".removechild(", ".replacewith(", ".insertadjacenthtml(", ".inseradjacenttext(",
		".insertadjacentelement(", "execcommand(", "object.assign(", "object.defineproperty(",
		"object.defineproperties(", ".dispatchEvent(", "addeventlistener(",
		".style.", "location.assign(", "location.replace(", "location.reload(",
		"import(", "require(", "eval(", "function(", "new worker",
		"navigator.credentials", "paymentrequest", "rtcpeerconnection",
		"getusermedia", "displaymedia", "serviceworker", "broadcastchannel",
		"messagechannel", "eventsource", "showopenfilepicker", "showsavefilepicker",
		"showdirectorypicker", "requestfilesystem", "webkitrequestfilesystem",
	}
	// Dynamic property access (window['fet'+'ch'](...), obj["cl"+"ick"]())
	// defeats substring checks entirely (literals are stripped before the
	// assignment scan, but method calls on computed names still mutate).
	// Reject bracket-string access in read-only expressions outright.
	if strings.Contains(expression, "['") || strings.Contains(expression, `["`) || strings.Contains(expression, "[`") {
		return false
	}
	for _, token := range blocked {
		if strings.Contains(lower, token) {
			return false
		}
	}
	return true
}

func (m *Manager) toolEvaluateReadonly(ctx context.Context, args map[string]any, _ ToolOptions) (any, error) {
	t, err := m.tabForArgs(ctx, args)
	if err != nil {
		return nil, err
	}
	expression := argRawString(args, "expression")
	if strings.TrimSpace(expression) == "" {
		expression = argRawString(args, "script")
	}
	if strings.TrimSpace(expression) == "" {
		return nil, errors.New("expression is required")
	}
	if !readOnlyExpressionOK(expression) {
		return nil, errors.New("browser_evaluate_readonly only allows read-only expressions; this expression may modify the page, navigate, access storage/cookies, or perform network/side-effect operations. Use browser_evaluate with confirmation instead.")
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
	if out.Result.ObjectID != "" {
		_ = m.tabCall(ctx, t, "Runtime.releaseObject", map[string]any{"objectId": out.Result.ObjectID}, nil)
	}
	return map[string]any{
		"executed": true,
		"readonly": true,
		"type":     out.Result.Type,
		"result":   result,
		"url":      m.mustCurrentURL(ctx, t),
	}, nil
}
