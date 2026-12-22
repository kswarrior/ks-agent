package browser

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"ks-agent/internal/fsx"
)

var dangerousClickRE = regexp.MustCompile(`(?i)\b(buy|buy now|purchase|checkout|check out|place order|complete order|pay|pay now|make payment|donate|transfer|send money|withdraw|delete|erase|destroy|deactivate|close account|reset account|revoke|confirm payment|subscribe now)\b`)

type targetInspection struct {
	Meta  map[string]any `json:"meta"`
	Point struct {
		X int `json:"x"`
		Y int `json:"y"`
	} `json:"point"`
	Rect      map[string]any `json:"rect"`
	CoveredBy map[string]any `json:"coveredBy"`
	Viewport  struct {
		Width  int `json:"width"`
		Height int `json:"height"`
	} `json:"viewport"`
}

func targetSpec(args map[string]any) map[string]any {
	out := map[string]any{}
	for _, key := range []string{"selector", "index", "text", "exact", "role", "name", "label", "placeholder", "x", "y", "include_hidden", "visible"} {
		if value, ok := args[key]; ok {
			out[key] = value
		}
	}
	return out
}

func locatorSpec(entry map[string]any) map[string]any {
	out := map[string]any{}
	for _, key := range []string{"selector", "index", "text", "exact", "role", "name", "label", "placeholder", "x", "y", "include_hidden", "visible"} {
		if value, ok := entry[key]; ok {
			out[key] = value
		}
	}
	return out
}

const jsResolveTarget = `
const el = __ks.resolve(args);
const meta = __ks.meta(el);
const r = el.getBoundingClientRect();
const vw = window.innerWidth || 0;
const vh = window.innerHeight || 0;
let cx = r.left + r.width / 2;
let cy = r.top + r.height / 2;
const left = Math.max(0, r.left);
const right = Math.min(vw, r.right);
const top = Math.max(0, r.top);
const bottom = Math.min(vh, r.bottom);
if (right > left && bottom > top) { cx = (left + right) / 2; cy = (top + bottom) / 2; }
const px = Math.round(cx);
const py = Math.round(cy);
let coveredBy = null;
if (px >= 0 && py >= 0 && px < vw && py < vh) {
  const hit = document.elementFromPoint(px, py);
  if (hit && hit !== el && !(el.contains && el.contains(hit)) && !(hit.contains && hit.contains(el))) {
    const style = getComputedStyle(hit);
    if (style.pointerEvents !== 'none') {
      coveredBy = {tag: hit.tagName.toLowerCase(), selector: __ks.selector(hit), text: __ks.clean(__ks.textOf(hit)).slice(0, 120)};
    }
  }
}
return {
  meta,
  point: {x: px, y: py},
  rect: {x: Math.round(r.x), y: Math.round(r.y), width: Math.round(r.width), height: Math.round(r.height)},
  coveredBy,
  viewport: {width: vw, height: vh}
};
`

func (m *Manager) resolveTarget(ctx context.Context, t *tab, spec map[string]any) (*targetInspection, error) {
	var info targetInspection
	if err := m.evalScript(ctx, t, spec, jsResolveTarget, &info); err != nil {
		return nil, err
	}
	return &info, nil
}

func (m *Manager) tabIDSet() map[string]bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make(map[string]bool, len(m.tabs))
	for _, t := range m.tabs {
		if t != nil {
			out[t.id] = true
		}
	}
	return out
}

func (m *Manager) findNewTab(before map[string]bool) *tab {
	m.mu.Lock()
	defer m.mu.Unlock()
	var found *tab
	for _, t := range m.tabs {
		if t != nil && !t.closing && !before[t.id] {
			found = t
		}
	}
	return found
}

func (m *Manager) safeBrief(ctx context.Context, t *tab) pageBrief {
	if t == nil {
		return pageBrief{}
	}
	if t.pendingDialog() != nil {
		url, title := t.snapshotLocation()
		t.mu.Lock()
		status := t.lastStatus
		t.mu.Unlock()
		return pageBrief{URL: url, Title: title, ReadyState: "dialog", StatusCode: status}
	}
	return m.pageBrief(ctx, t)
}

// interactionOutcome waits briefly for navigation/popups and reports the
// resulting page state, dialogs and verification challenges.
func (m *Manager) interactionOutcome(ctx context.Context, t *tab, beforeTabs map[string]bool, beforeURL string) map[string]any {
	_ = sleepCtx(ctx, 180*time.Millisecond)
	m.syncTabs(ctx)
	newTab := m.findNewTab(beforeTabs)
	if newTab != nil {
		m.mu.Lock()
		m.activeID = newTab.id
		m.mu.Unlock()
		m.touch()
	}
	current := t
	if newTab != nil {
		current = newTab
	}
	if current != nil && current.pendingDialog() == nil {
		_ = m.waitSettle(ctx, current, 8*time.Second, false)
	}
	if newTab != nil && t != nil && t.pendingDialog() == nil {
		_ = m.waitSettle(ctx, t, 4*time.Second, false)
	}
	m.syncTabs(ctx)
	// Re-find the new tab after sync in case attach order changed.
	if newTab != nil {
		m.mu.Lock()
		if fresh := m.tabsByID[newTab.id]; fresh != nil && !fresh.closing {
			newTab = fresh
			current = fresh
		}
		m.mu.Unlock()
	}
	brief := m.safeBrief(ctx, current)
	out := map[string]any{
		"url":        brief.URL,
		"title":      brief.Title,
		"readyState": brief.ReadyState,
		"statusCode": brief.StatusCode,
	}
	if t != nil && current != nil && current.id != t.id {
		out["previousTabId"] = t.id
		oldBrief := m.safeBrief(ctx, t)
		out["previousUrl"] = oldBrief.URL
		out["previousTitle"] = oldBrief.Title
	}
	if beforeURL != "" && brief.URL != "" && brief.URL != beforeURL {
		out["navigated"] = true
	}
	if newTab != nil {
		out["newTabOpened"] = true
		out["newTab"] = m.findTabInfo(newTab)
		out["activeTabId"] = newTab.id
	} else if current != nil {
		out["activeTabId"] = current.id
	}
	if current != nil {
		if dialog := current.pendingDialog(); dialog != nil {
			copied := *dialog
			copied.Message = redactSecrets(copied.Message)
			copied.DefaultPrompt = redactSecrets(copied.DefaultPrompt)
			out["dialog"] = copied
		}
	}
	var verification *Verification
	if current != nil && current.pendingDialog() == nil {
		verification = m.detectAndStoreVerification(ctx, current)
	}
	if newTab != nil && t != nil && t.pendingDialog() == nil {
		if v := m.detectAndStoreVerification(ctx, t); v != nil && verification == nil {
			verification = v
		}
	}
	if verification != nil {
		out["verificationRequired"] = true
		out["verification"] = verification
	}
	return out
}

func isSubmitControl(meta map[string]any) bool {
	tag := strings.ToLower(fmt.Sprint(meta["tag"]))
	typ := strings.ToLower(fmt.Sprint(meta["type"]))
	if tag == "button" && (typ == "submit" || typ == "") {
		return true
	}
	if tag == "input" && (typ == "submit" || typ == "image") {
		return true
	}
	return false
}

func formFromMeta(meta map[string]any) map[string]any {
	if meta == nil {
		return nil
	}
	form, _ := meta["form"].(map[string]any)
	return form
}

func formIsSearch(form map[string]any) bool {
	if form == nil {
		return false
	}
	value, _ := form["searchLike"].(bool)
	return value
}

func describeForm(form map[string]any) string {
	if form == nil {
		return "No form context."
	}
	action := fmt.Sprint(form["action"])
	if action == "" || action == "<nil>" {
		action = "(current page)"
	}
	method := strings.ToUpper(fmt.Sprint(form["method"]))
	if method == "" || method == "<NIL>" {
		method = "GET"
	}
	var labels []string
	if fields, ok := form["fields"].([]any); ok {
		for _, raw := range fields {
			item, _ := raw.(map[string]any)
			if item == nil {
				continue
			}
			label := firstNonEmpty(fmt.Sprint(item["label"]), fmt.Sprint(item["name"]), fmt.Sprint(item["id"]), fmt.Sprint(item["type"]))
			if label == "" || label == "<nil>" {
				continue
			}
			if sensitive, _ := item["sensitive"].(bool); sensitive {
				labels = append(labels, label+" (sensitive)")
			} else if has, _ := item["hasValue"].(bool); has {
				labels = append(labels, label+" (filled)")
			} else {
				labels = append(labels, label)
			}
		}
	}
	desc := fmt.Sprintf("Form: %s %s", method, action)
	if len(labels) > 0 {
		desc += "\nFields: " + strings.Join(labels, ", ")
	}
	if sensitive, _ := form["sensitive"].(bool); sensitive {
		desc += "\nThis form contains sensitive fields (password, payment, identity or login data)."
	}
	return desc
}

func describeTarget(meta map[string]any) string {
	text := firstNonEmpty(fmt.Sprint(meta["text"]), fmt.Sprint(meta["label"]), fmt.Sprint(meta["name"]), fmt.Sprint(meta["title"]))
	if text == "<nil>" {
		text = ""
	}
	tag := fmt.Sprint(meta["tag"])
	selector := fmt.Sprint(meta["selector"])
	href := fmt.Sprint(meta["href"])
	if href == "<nil>" {
		href = ""
	}
	desc := fmt.Sprintf("Element: <%s>", tag)
	if text != "" {
		desc += fmt.Sprintf(" %q", truncateText(text, 120))
	}
	if selector != "" && selector != "<nil>" {
		desc += " (" + selector + ")"
	}
	if href != "" {
		desc += " -> " + redactSecrets(href)
	}
	return desc
}

func clickConfirmation(meta map[string]any) (bool, string) {
	if meta == nil {
		return false, ""
	}
	form := formFromMeta(meta)
	if form != nil && !formIsSearch(form) && isSubmitControl(meta) {
		return true, "This click submits a form that changes data or state."
	}
	text := strings.ToLower(strings.Join([]string{
		fmt.Sprint(meta["text"]), fmt.Sprint(meta["label"]), fmt.Sprint(meta["title"]),
		fmt.Sprint(meta["name"]), fmt.Sprint(meta["id"]), fmt.Sprint(meta["href"]),
	}, " "))
	if dangerousClickRE.MatchString(text) {
		return true, "This control appears to trigger a purchase, payment, deletion, or other consequential action."
	}
	return false, ""
}

func (m *Manager) performClick(ctx context.Context, t *tab, info *targetInspection, button string, clickCount int, force bool) (map[string]any, error) {
	if info == nil {
		return nil, errors.New("click target was not inspected")
	}
	if meta := info.Meta; meta != nil {
		if visible, ok := meta["visible"].(bool); ok && !visible && !force {
			return nil, errors.New("click target is not visible")
		}
		if disabled, _ := meta["disabled"].(bool); disabled {
			return nil, errors.New("click target is disabled")
		}
	}
	if info.CoveredBy != nil && !force {
		text := fmt.Sprint(info.CoveredBy["text"])
		selector := fmt.Sprint(info.CoveredBy["selector"])
		return nil, fmt.Errorf("click target is covered by another element (%s %q); dismiss the overlay or retry with force=true to use a DOM click", selector, truncateText(text, 80))
	}
	beforeTabs := m.tabIDSet()
	beforeBrief := m.safeBrief(ctx, t)
	if button == "" {
		button = "left"
	}
	if clickCount <= 0 {
		clickCount = 1
	}
	if force && info.CoveredBy != nil {
		selector := fmt.Sprint(info.Meta["selector"])
		body := `const el = document.querySelector(args.selector); if (!el) throw new Error('Element disappeared'); el.click(); return {clicked:true};`
		if err := m.evalScript(ctx, t, map[string]any{"selector": selector}, body, nil); err != nil {
			return nil, err
		}
	} else {
		buttons := 1
		if button == "right" {
			buttons = 2
		} else if button == "middle" {
			buttons = 4
		}
		point := map[string]any{"x": info.Point.X, "y": info.Point.Y}
		_ = m.tabCall(ctx, t, "Input.dispatchMouseEvent", map[string]any{
			"type": "mouseMoved", "x": info.Point.X, "y": info.Point.Y, "button": "none", "pointerType": "mouse",
		}, nil)
		for i := 0; i < clickCount; i++ {
			count := i + 1
			pressed := map[string]any{
				"type": "mousePressed", "x": point["x"], "y": point["y"],
				"button": button, "buttons": buttons, "clickCount": count, "pointerType": "mouse",
			}
			released := map[string]any{
				"type": "mouseReleased", "x": point["x"], "y": point["y"],
				"button": button, "buttons": 0, "clickCount": count, "pointerType": "mouse",
			}
			if err := m.tabCall(ctx, t, "Input.dispatchMouseEvent", pressed, nil); err != nil {
				return nil, err
			}
			if err := m.tabCall(ctx, t, "Input.dispatchMouseEvent", released, nil); err != nil {
				return nil, err
			}
		}
	}
	out := m.interactionOutcome(ctx, t, beforeTabs, beforeBrief.URL)
	out["clicked"] = true
	out["action"] = "click"
	out["button"] = button
	out["clickCount"] = clickCount
	out["element"] = info.Meta
	out["point"] = map[string]any{"x": info.Point.X, "y": info.Point.Y}
	if force && info.CoveredBy != nil {
		out["usedDomClick"] = true
	}
	return out, nil
}

func (m *Manager) toolClick(ctx context.Context, name string, args map[string]any, opts ToolOptions) (any, error) {
	t, err := m.tabForArgs(ctx, args)
	if err != nil {
		return nil, err
	}
	if err := m.verificationGuard(t); err != nil {
		return nil, err
	}
	spec := targetSpec(args)
	force := argBool(args, "force", false)
	if len(spec) == 0 {
		return nil, errors.New("provide selector, text, role/name, label, placeholder, name, or x/y coordinates")
	}
	info, err := m.resolveTarget(ctx, t, spec)
	if err != nil {
		return nil, err
	}
	button := "left"
	clickCount := 1
	switch name {
	case "browser_double_click":
		clickCount = 2
	case "browser_right_click":
		button = "right"
	}
	if need, reason := clickConfirmation(info.Meta); need {
		form := formFromMeta(info.Meta)
		question := reason + "\n\n" + describeTarget(info.Meta)
		if form != nil {
			question += "\n" + describeForm(form)
		}
		if info.Meta["sensitive"] == true {
			question += "\nThe target is a sensitive field or control."
		}
		question += "\n\nAllow this action?"
		approved, err := requireConfirmation(ctx, opts, UserPrompt{
			Header:   "Confirm browser action",
			Question: redactSecrets(question),
			Options:  []string{"Confirm", "Cancel"},
		})
		if err != nil {
			return nil, err
		}
		if !approved {
			return map[string]any{
				"clicked":   false,
				"cancelled": true,
				"message":   "User declined the browser action.",
				"element":   info.Meta,
			}, nil
		}
	}
	return m.performClick(ctx, t, info, button, clickCount, force)
}

func (m *Manager) toolHover(ctx context.Context, args map[string]any, _ ToolOptions) (any, error) {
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
	if err := m.tabCall(ctx, t, "Input.dispatchMouseEvent", map[string]any{
		"type": "mouseMoved", "x": info.Point.X, "y": info.Point.Y, "button": "none", "pointerType": "mouse",
	}, nil); err != nil {
		return nil, err
	}
	_ = sleepCtx(ctx, 150*time.Millisecond)
	brief := m.safeBrief(ctx, t)
	return map[string]any{
		"hovered": true,
		"element": info.Meta,
		"point":   map[string]any{"x": info.Point.X, "y": info.Point.Y},
		"url":     brief.URL,
		"title":   brief.Title,
	}, nil
}

func (m *Manager) toolMouseMove(ctx context.Context, args map[string]any, _ ToolOptions) (any, error) {
	t, err := m.tabForArgs(ctx, args)
	if err != nil {
		return nil, err
	}
	if err := m.verificationGuard(t); err != nil {
		return nil, err
	}
	if _, okX := args["x"]; !okX {
		return nil, errors.New("x is required")
	}
	if _, okY := args["y"]; !okY {
		return nil, errors.New("y is required")
	}
	x := argFloat(args, "x", 0)
	y := argFloat(args, "y", 0)
	if x < 0 || y < 0 || x > 10000 || y > 10000 {
		return nil, errors.New("x and y must be between 0 and 10000")
	}
	if err := m.tabCall(ctx, t, "Input.dispatchMouseEvent", map[string]any{
		"type": "mouseMoved", "x": x, "y": y, "button": "none", "pointerType": "mouse",
	}, nil); err != nil {
		return nil, err
	}
	return map[string]any{"moved": true, "x": x, "y": y}, nil
}

func (m *Manager) toolDrag(ctx context.Context, args map[string]any, opts ToolOptions) (any, error) {
	t, err := m.tabForArgs(ctx, args)
	if err != nil {
		return nil, err
	}
	if err := m.verificationGuard(t); err != nil {
		return nil, err
	}
	readPoint := func(prefix string) (*targetInspection, error) {
		if _, okX := args[prefix+"x"]; okX {
			if _, okY := args[prefix+"y"]; !okY {
				return nil, fmt.Errorf("%sy is required with %sx", prefix, prefix)
			}
			return &targetInspection{Point: struct {
				X int `json:"x"`
				Y int `json:"y"`
			}{X: argInt(args, prefix+"x", 0, 0, 10000), Y: argInt(args, prefix+"y", 0, 0, 10000)}, Meta: map[string]any{}}, nil
		}
		spec := map[string]any{}
		if value, ok := args[prefix+"selector"]; ok {
			spec["selector"] = value
		}
		if value, ok := args[prefix+"text"]; ok {
			spec["text"] = value
		}
		if value, ok := args[prefix+"role"]; ok {
			spec["role"] = value
			if name, ok := args[prefix+"name"]; ok {
				spec["name"] = name
			}
		}
		if len(spec) == 0 && prefix == "" {
			spec = targetSpec(args)
		}
		if len(spec) == 0 && prefix == "to_" {
			if value, ok := args["target_selector"]; ok {
				spec["selector"] = value
			}
		}
		if len(spec) == 0 {
			return nil, fmt.Errorf("provide %sselector, %stext, or %sx/%sy coordinates", prefix, prefix, prefix, prefix)
		}
		return m.resolveTarget(ctx, t, spec)
	}
	// Source defaults to "from_" prefix; also accept selector/text directly.
	src, err := readPoint("from_")
	if err != nil {
		// Fall back to unprefixed args for the source.
		spec := targetSpec(args)
		if len(spec) == 0 {
			return nil, err
		}
		src, err = m.resolveTarget(ctx, t, spec)
		if err != nil {
			return nil, err
		}
	}
	dst, err := readPoint("to_")
	if err != nil {
		return nil, err
	}
	if disabled, _ := src.Meta["disabled"].(bool); disabled {
		return nil, errors.New("drag source is disabled")
	}
	if dst.Meta != nil {
		if disabled, _ := dst.Meta["disabled"].(bool); disabled {
			return nil, errors.New("drag destination is disabled")
		}
	}
	// Dropping onto a consequential control (delete/submit/buy) is like
	// clicking it: require the same confirmation.
	if need, reason := clickConfirmation(dst.Meta); need {
		approved, err := requireConfirmation(ctx, opts, UserPrompt{
			Header:   "Confirm browser drag",
			Question: redactSecrets(reason + "\n\n" + describeTarget(dst.Meta) + "\n\nAllow this drag-and-drop?"),
			Options:  []string{"Confirm", "Cancel"},
		})
		if err != nil {
			return nil, err
		}
		if !approved {
			return map[string]any{"dragged": false, "cancelled": true, "message": "User declined the drag-and-drop."}, nil
		}
	}
	beforeTabs := m.tabIDSet()
	beforeBrief := m.safeBrief(ctx, t)
	if err := m.tabCall(ctx, t, "Input.dispatchMouseEvent", map[string]any{
		"type": "mouseMoved", "x": src.Point.X, "y": src.Point.Y, "button": "none", "pointerType": "mouse",
	}, nil); err != nil {
		return nil, fmt.Errorf("drag mouse move failed: %w", err)
	}
	if err := m.tabCall(ctx, t, "Input.dispatchMouseEvent", map[string]any{
		"type": "mousePressed", "x": src.Point.X, "y": src.Point.Y, "button": "left", "buttons": 1, "clickCount": 1, "pointerType": "mouse",
	}, nil); err != nil {
		return nil, fmt.Errorf("drag mouse press failed: %w", err)
	}
	steps := argInt(args, "steps", 12, 2, 60)
	for i := 1; i <= steps; i++ {
		ratio := float64(i) / float64(steps)
		x := float64(src.Point.X) + (float64(dst.Point.X)-float64(src.Point.X))*ratio
		y := float64(src.Point.Y) + (float64(dst.Point.Y)-float64(src.Point.Y))*ratio
		if err := m.tabCall(ctx, t, "Input.dispatchMouseEvent", map[string]any{
			"type": "mouseMoved", "x": x, "y": y, "button": "left", "buttons": 1, "pointerType": "mouse",
		}, nil); err != nil {
			return nil, fmt.Errorf("drag mouse move failed: %w", err)
		}
		_ = sleepCtx(ctx, 20*time.Millisecond)
	}
	if err := m.tabCall(ctx, t, "Input.dispatchMouseEvent", map[string]any{
		"type": "mouseReleased", "x": dst.Point.X, "y": dst.Point.Y, "button": "left", "buttons": 0, "clickCount": 1, "pointerType": "mouse",
	}, nil); err != nil {
		return nil, err
	}
	out := m.interactionOutcome(ctx, t, beforeTabs, beforeBrief.URL)
	out["dragged"] = true
	out["from"] = map[string]any{"x": src.Point.X, "y": src.Point.Y, "element": src.Meta}
	out["to"] = map[string]any{"x": dst.Point.X, "y": dst.Point.Y, "element": dst.Meta}
	return out, nil
}

// ---------------------------------------------------------------------------
// Typing, keyboard and select
// ---------------------------------------------------------------------------

type fieldInspection struct {
	Meta        map[string]any `json:"meta"`
	Editable    bool           `json:"editable"`
	HasLocator  bool           `json:"hasLocator"`
	ValueLength int            `json:"valueLength"`
	Field       map[string]any `json:"field"`
}

const jsInspectField = `
let el;
if (args.target && Object.keys(args.target).length) {
  el = __ks.resolve(args.target);
} else {
  el = document.activeElement;
}
if (!el) throw new Error('No element is focused and no target was provided');
const meta = __ks.meta(el);
const field = __ks.fieldInfo(el);
const tag = el.tagName.toLowerCase();
const editable = (tag === 'input' && !['checkbox','radio','file','submit','button','reset','image','range','color','hidden'].includes((el.getAttribute('type') || 'text').toLowerCase())) || tag === 'textarea' || !!el.isContentEditable;
let valueLength = 0;
if (editable) {
  if (el.isContentEditable) valueLength = __ks.clean(el.innerText).length;
  else valueLength = String(el.value || '').length;
}
return {meta, editable, hasLocator: !!(args.target && Object.keys(args.target).length), valueLength, field};
`

const jsPrepareField = `
const el = args.target && Object.keys(args.target).length ? __ks.resolve(args.target) : document.activeElement;
if (!el) throw new Error('No target field is available');
const tag = el.tagName.toLowerCase();
const editable = (tag === 'input' && !['checkbox','radio','file','submit','button','reset','image','range','color','hidden'].includes((el.getAttribute('type') || 'text').toLowerCase())) || tag === 'textarea' || !!el.isContentEditable;
if (!editable) throw new Error('Target is not a text input, textarea, or editable element');
if (el.disabled) throw new Error('Field is disabled');
if (el.readOnly && !el.isContentEditable) throw new Error('Field is read-only');
if (args.clear) {
  if (el.isContentEditable) {
    el.focus();
    el.textContent = '';
    el.dispatchEvent(new InputEvent('input', {bubbles:true, inputType:'deleteContentBackward', data:null}));
    el.dispatchEvent(new Event('change', {bubbles:true}));
  } else {
    __ks.setNativeValue(el, '');
  }
}
el.focus();
if (args.select_all) {
  if (typeof el.select === 'function') el.select();
  else if (el.isContentEditable) { const range = document.createRange(); range.selectNodeContents(el); const sel = window.getSelection(); sel.removeAllRanges(); sel.addRange(range); }
} else if (!el.isContentEditable && typeof el.setSelectionRange === 'function') {
  try { const len = String(el.value || '').length; el.setSelectionRange(len, len); } catch (e) {}
} else if (el.isContentEditable) {
  const range = document.createRange();
  range.selectNodeContents(el);
  range.collapse(false);
  const sel = window.getSelection();
  sel.removeAllRanges();
  sel.addRange(range);
}
const meta = __ks.meta(el);
return {selector: meta.selector, focused: document.activeElement === el, sensitive: !!meta.sensitive, label: meta.label || '', name: meta.name || '', tag: meta.tag, type: meta.type || ''};
`

const jsVerifyField = `
const el = args.target && Object.keys(args.target).length ? __ks.resolve(args.target) : document.activeElement;
if (!el) throw new Error('No target field is available');
let actual = '';
if (el.isContentEditable) actual = __ks.clean(el.innerText);
else actual = String(el.value || '');
const meta = __ks.meta(el);
return {valueLength: actual.length, matches: actual === String(args.expected), sensitive: !!meta.sensitive, selector: meta.selector, focused: document.activeElement === el};
`

func (m *Manager) inspectField(ctx context.Context, t *tab, spec map[string]any) (*fieldInspection, error) {
	var info fieldInspection
	if err := m.evalScript(ctx, t, map[string]any{"target": spec}, jsInspectField, &info); err != nil {
		return nil, err
	}
	if !info.Editable {
		return nil, errors.New("target element is not a text input, textarea, or contenteditable field")
	}
	if info.Meta != nil {
		if disabled, _ := info.Meta["disabled"].(bool); disabled {
			return nil, errors.New("field is disabled")
		}
	}
	if field := info.Field; field != nil {
		if readOnly, _ := field["readOnly"].(bool); readOnly {
			return nil, errors.New("field is read-only")
		}
		if tag, _ := field["tag"].(string); tag == "input" {
			if typ, _ := field["type"].(string); typ == "file" {
				return nil, errors.New("use browser_upload_file for file inputs")
			}
		}
	}
	return &info, nil
}

// inspectFormField inspects a field for browser_fill_form, allowing
// checkboxes, radios and <select> elements in addition to text fields.
func (m *Manager) inspectFormField(ctx context.Context, t *tab, spec map[string]any) (*fieldInspection, error) {
	var info fieldInspection
	if err := m.evalScript(ctx, t, map[string]any{"target": spec}, jsInspectField, &info); err != nil {
		return nil, err
	}
	supported := info.Editable
	if !supported && info.Field != nil {
		tag, _ := info.Field["tag"].(string)
		typ, _ := info.Field["type"].(string)
		if tag == "select" || (tag == "input" && (typ == "checkbox" || typ == "radio")) {
			supported = true
		}
	}
	if !supported {
		return nil, errors.New("target element is not a fillable form field (text input, textarea, contenteditable, select, checkbox, or radio)")
	}
	if info.Meta != nil {
		if disabled, _ := info.Meta["disabled"].(bool); disabled {
			return nil, errors.New("field is disabled")
		}
	}
	if field := info.Field; field != nil {
		if readOnly, _ := field["readOnly"].(bool); readOnly {
			return nil, errors.New("field is read-only")
		}
		if tag, _ := field["tag"].(string); tag == "input" {
			if typ, _ := field["type"].(string); typ == "file" {
				return nil, errors.New("use browser_upload_file for file inputs")
			}
		}
	}
	return &info, nil
}

func fieldIsSensitive(info *fieldInspection) bool {
	if info == nil {
		return false
	}
	if sensitive, _ := info.Meta["sensitive"].(bool); sensitive {
		return true
	}
	if info.Field != nil {
		if sensitive, _ := info.Field["sensitive"].(bool); sensitive {
			return true
		}
	}
	return false
}

func (m *Manager) toolType(ctx context.Context, args map[string]any, opts ToolOptions) (any, error) {
	t, err := m.tabForArgs(ctx, args)
	if err != nil {
		return nil, err
	}
	if err := m.verificationGuard(t); err != nil {
		return nil, err
	}
	text := argRawString(args, "text")
	if text == "" {
		text = argRawString(args, "value")
	}
	if text == "" && !argBool(args, "allow_empty", false) {
		return nil, errors.New("text is required")
	}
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
	info, err := m.inspectField(ctx, t, spec)
	if err != nil {
		// Without an explicit target, fall back to the focused field with a clearer error.
		if len(spec) == 0 {
			return nil, fmt.Errorf("no editable field is focused: %w", err)
		}
		return nil, err
	}
	if fieldIsSensitive(info) && text != "" {
		label := firstNonEmpty(fmt.Sprint(info.Meta["label"]), fmt.Sprint(info.Meta["name"]), fmt.Sprint(info.Meta["selector"]))
		approved, err := requireConfirmation(ctx, opts, UserPrompt{
			Header:   "Confirm sensitive input",
			Question: fmt.Sprintf("The assistant wants to type a secret value into a sensitive field (%s). The value is not shown or logged. Allow this input?", truncateText(label, 140)),
			Options:  []string{"Confirm", "Cancel"},
		})
		if err != nil {
			return nil, err
		}
		if !approved {
			return map[string]any{
				"typed":     false,
				"cancelled": true,
				"message":   "User declined typing into the sensitive field.",
				"field":     redactFieldMeta(info.Meta),
			}, nil
		}
	}
	clear := argBool(args, "clear", false)
	selectAll := argBool(args, "select_all", false)
	var prepared map[string]any
	if err := m.evalScript(ctx, t, map[string]any{"target": spec, "clear": clear, "select_all": selectAll}, jsPrepareField, &prepared); err != nil {
		return nil, err
	}
	delayMS := argInt(args, "delay_ms", 0, 0, 1000)
	if delayMS > 0 {
		for _, r := range text {
			if err := m.dispatchTextChar(ctx, t, string(r)); err != nil {
				return nil, err
			}
			if !sleepCtx(ctx, time.Duration(delayMS)*time.Millisecond) {
				return nil, ctx.Err()
			}
		}
	} else if err := m.tabCall(ctx, t, "Input.insertText", map[string]any{"text": text}, nil); err != nil {
		return nil, err
	}
	if argBool(args, "press_enter", false) {
		if err := m.pressKeyCombo(ctx, t, "Enter"); err != nil {
			return nil, err
		}
	}
	var verify struct {
		ValueLength int    `json:"valueLength"`
		Matches     bool   `json:"matches"`
		Sensitive   bool   `json:"sensitive"`
		Selector    string `json:"selector"`
		Focused     bool   `json:"focused"`
	}
	_ = m.evalScript(ctx, t, map[string]any{"target": spec, "expected": text}, jsVerifyField, &verify)
	brief := m.safeBrief(ctx, t)
	out := map[string]any{
		"typed":       true,
		"textLength":  utf8.RuneCountInString(text),
		"cleared":     clear,
		"field":       prepared,
		"matches":     verify.Matches,
		"valueLength": verify.ValueLength,
		"focused":     verify.Focused,
		"url":         brief.URL,
		"title":       brief.Title,
		"readyState":  brief.ReadyState,
	}
	if verify.Sensitive || prepared["sensitive"] == true {
		out["redacted"] = true
		delete(out, "textLength")
		delete(out, "valueLength")
		delete(out, "matches")
		out["valueSet"] = verify.ValueLength > 0
	}
	if dialog := t.pendingDialog(); dialog != nil {
		copied := *dialog
		copied.Message = redactSecrets(copied.Message)
		out["dialog"] = copied
	}
	if v := m.detectAndStoreVerification(ctx, t); v != nil {
		out["verificationRequired"] = true
		out["verification"] = v
	}
	return out, nil
}

func redactFieldMeta(meta map[string]any) map[string]any {
	if meta == nil {
		return nil
	}
	out := map[string]any{}
	for _, key := range []string{"tag", "type", "id", "name", "role", "selector", "label", "placeholder", "sensitive", "visible", "disabled", "checked", "text"} {
		if value, ok := meta[key]; ok {
			out[key] = value
		}
	}
	if field, ok := meta["field"].(map[string]any); ok {
		safe := map[string]any{}
		for _, key := range []string{"tag", "type", "name", "id", "label", "placeholder", "required", "disabled", "readOnly", "checked", "hasValue", "sensitive", "contentEditable", "selector"} {
			if value, ok := field[key]; ok {
				safe[key] = value
			}
		}
		out["field"] = safe
	}
	return out
}

func (m *Manager) dispatchTextChar(ctx context.Context, t *tab, char string) error {
	if char == "\n" {
		return m.pressKeyCombo(ctx, t, "Enter")
	}
	code, vk := keyCodeForChar(char)
	modifiers := 0
	key := char
	if len(char) == 1 && char[0] >= 'A' && char[0] <= 'Z' {
		modifiers = 8
	}
	if err := m.tabCall(ctx, t, "Input.dispatchKeyEvent", map[string]any{
		"type": "keyDown", "key": key, "code": code, "text": char,
		"unmodifiedText": char, "windowsVirtualKeyCode": vk, "nativeVirtualKeyCode": vk,
		"modifiers": modifiers,
	}, nil); err != nil {
		return err
	}
	return m.tabCall(ctx, t, "Input.dispatchKeyEvent", map[string]any{
		"type": "keyUp", "key": key, "code": code,
		"windowsVirtualKeyCode": vk, "nativeVirtualKeyCode": vk, "modifiers": modifiers,
	}, nil)
}

func keyCodeForChar(char string) (string, int) {
	if char == " " {
		return "Space", 32
	}
	if len(char) == 1 {
		ch := char[0]
		if ch >= 'a' && ch <= 'z' {
			return "Key" + strings.ToUpper(char), int(ch - 'a' + 'a' - 32)
		}
		if ch >= 'A' && ch <= 'Z' {
			return "Key" + char, int(ch)
		}
		if ch >= '0' && ch <= '9' {
			return "Digit" + char, int(ch)
		}
	}
	table := map[string]struct {
		code string
		vk   int
	}{
		"-": {"Minus", 189}, "=": {"Equal", 187}, "[": {"BracketLeft", 219}, "]": {"BracketRight", 221},
		"\\": {"Backslash", 220}, ";": {"Semicolon", 186}, "'": {"Quote", 222}, ",": {"Comma", 188},
		".": {"Period", 190}, "/": {"Slash", 191}, "`": {"Backquote", 192},
	}
	if item, ok := table[char]; ok {
		return item.code, item.vk
	}
	return "", 0
}

type parsedKey struct {
	Key       string
	Code      string
	VK        int
	Text      string
	Modifiers int
}

func parseKeyCombo(input string) (parsedKey, error) {
	input = strings.TrimSpace(input)
	if input == "" {
		return parsedKey{}, errors.New("key is required")
	}
	parts := strings.Split(input, "+")
	if strings.HasSuffix(input, "++") {
		parts = append(strings.Split(strings.TrimSuffix(input, "++"), "+"), "+")
	}
	name := strings.TrimSpace(parts[len(parts)-1])
	mods := 0
	for _, raw := range parts[:len(parts)-1] {
		switch strings.ToLower(strings.TrimSpace(raw)) {
		case "alt", "option":
			mods |= 1
		case "control", "ctrl":
			mods |= 2
		case "meta", "cmd", "command", "super", "win":
			mods |= 4
		case "shift":
			mods |= 8
		default:
			return parsedKey{}, fmt.Errorf("unknown modifier %q in %q", raw, input)
		}
	}
	lower := strings.ToLower(name)
	named := map[string]parsedKey{
		"enter":      {Key: "Enter", Code: "Enter", VK: 13, Text: "\r"},
		"return":     {Key: "Enter", Code: "Enter", VK: 13, Text: "\r"},
		"tab":        {Key: "Tab", Code: "Tab", VK: 9, Text: ""},
		"escape":     {Key: "Escape", Code: "Escape", VK: 27},
		"esc":        {Key: "Escape", Code: "Escape", VK: 27},
		"backspace":  {Key: "Backspace", Code: "Backspace", VK: 8},
		"delete":     {Key: "Delete", Code: "Delete", VK: 46},
		"del":        {Key: "Delete", Code: "Delete", VK: 46},
		"insert":     {Key: "Insert", Code: "Insert", VK: 45},
		"home":       {Key: "Home", Code: "Home", VK: 36},
		"end":        {Key: "End", Code: "End", VK: 35},
		"pageup":     {Key: "PageUp", Code: "PageUp", VK: 33},
		"page_up":    {Key: "PageUp", Code: "PageUp", VK: 33},
		"pagedown":   {Key: "PageDown", Code: "PageDown", VK: 34},
		"page_down":  {Key: "PageDown", Code: "PageDown", VK: 34},
		"arrowup":    {Key: "ArrowUp", Code: "ArrowUp", VK: 38},
		"up":         {Key: "ArrowUp", Code: "ArrowUp", VK: 38},
		"arrowdown":  {Key: "ArrowDown", Code: "ArrowDown", VK: 40},
		"down":       {Key: "ArrowDown", Code: "ArrowDown", VK: 40},
		"arrowleft":  {Key: "ArrowLeft", Code: "ArrowLeft", VK: 37},
		"left":       {Key: "ArrowLeft", Code: "ArrowLeft", VK: 37},
		"arrowright": {Key: "ArrowRight", Code: "ArrowRight", VK: 39},
		"right":      {Key: "ArrowRight", Code: "ArrowRight", VK: 39},
		"space":      {Key: " ", Code: "Space", VK: 32, Text: " "},
		"spacebar":   {Key: " ", Code: "Space", VK: 32, Text: " "},
	}
	for i := 1; i <= 12; i++ {
		named[fmt.Sprintf("f%d", i)] = parsedKey{Key: fmt.Sprintf("F%d", i), Code: fmt.Sprintf("F%d", i), VK: 111 + i}
	}
	if item, ok := named[lower]; ok {
		item.Modifiers = mods
		modsNoText := mods&(1|2|4) != 0
		if item.Text != "" && (modsNoText || (mods&8 != 0 && item.Key != " ")) {
			item.Text = ""
		}
		return item, nil
	}
	if utf8.RuneCountInString(name) == 1 {
		r, _ := utf8.DecodeRuneInString(name)
		code, vk := keyCodeForChar(name)
		if r >= 'a' && r <= 'z' && mods&8 != 0 {
			name = strings.ToUpper(name)
			r, _ = utf8.DecodeRuneInString(name)
		}
		if r >= 'A' && r <= 'Z' {
			if code == "" || vk == 0 {
				code, vk = keyCodeForChar(name)
			}
			if vk == 0 {
				vk = int(r - 'A' + 65)
			}
		}
		if r >= '0' && r <= '9' {
			if vk == 0 {
				vk = int(r)
			}
		}
		item := parsedKey{Key: name, Code: code, VK: vk, Modifiers: mods}
		if mods&(1|2|4) == 0 {
			item.Text = name
		}
		return item, nil
	}
	return parsedKey{}, fmt.Errorf("unknown key %q", name)
}

func (m *Manager) pressKeyCombo(ctx context.Context, t *tab, combo string) error {
	parsed, err := parseKeyCombo(combo)
	if err != nil {
		return err
	}
	vk := parsed.VK
	if vk == 0 {
		vk = 0
	}
	// Ensure uppercase letters have virtual key codes.
	if vk == 0 && len(parsed.Key) == 1 && parsed.Key[0] >= 'A' && parsed.Key[0] <= 'Z' {
		vk = int(parsed.Key[0])
	}
	downType := "rawKeyDown"
	if parsed.Text != "" {
		downType = "keyDown"
	}
	down := map[string]any{
		"type": downType, "key": parsed.Key, "code": parsed.Code,
		"windowsVirtualKeyCode": vk, "nativeVirtualKeyCode": vk, "modifiers": parsed.Modifiers,
	}
	if parsed.Text != "" {
		down["text"] = parsed.Text
		down["unmodifiedText"] = parsed.Text
	}
	if err := m.tabCall(ctx, t, "Input.dispatchKeyEvent", down, nil); err != nil {
		return err
	}
	up := map[string]any{
		"type": "keyUp", "key": parsed.Key, "code": parsed.Code,
		"windowsVirtualKeyCode": vk, "nativeVirtualKeyCode": vk, "modifiers": parsed.Modifiers,
	}
	return m.tabCall(ctx, t, "Input.dispatchKeyEvent", up, nil)
}

func (m *Manager) toolPressKey(ctx context.Context, args map[string]any, opts ToolOptions) (any, error) {
	t, err := m.tabForArgs(ctx, args)
	if err != nil {
		return nil, err
	}
	if err := m.verificationGuard(t); err != nil {
		return nil, err
	}
	combo := firstNonEmpty(argString(args, "key"), argString(args, "combo"))
	if combo == "" {
		return nil, errors.New("key is required (for example Enter, Tab, Escape, ArrowDown, Control+A)")
	}
	parsed, err := parseKeyCombo(combo)
	if err != nil {
		return nil, err
	}
	// Any Enter (including Control/Meta+Enter, a common submit shortcut)
	// inside a non-search form needs confirmation.
	if strings.EqualFold(parsed.Key, "Enter") {
		var formInfo struct {
			InForm     bool           `json:"inForm"`
			SearchLike bool           `json:"searchLike"`
			Action     string         `json:"action"`
			Sensitive  bool           `json:"sensitive"`
			Field      map[string]any `json:"field"`
			Form       map[string]any `json:"form"`
		}
		body := `
const el = document.activeElement;
if (!el) return {inForm: false};
const form = el.form || (el.closest ? el.closest('form') : null);
if (!form) return {inForm: false};
const fm = __ks.formMeta(form);
const field = __ks.fieldInfo(el);
return {inForm: true, searchLike: !!(fm && fm.searchLike), action: fm ? fm.action : '', sensitive: !!(fm && fm.sensitive), field, form: fm};
`
		if err := m.evalScript(ctx, t, nil, body, &formInfo); err == nil && formInfo.InForm && !formInfo.SearchLike {
			question := "Pressing Enter will submit the form on this page.\n\n" + describeForm(formInfo.Form)
			if formInfo.Field != nil {
				label := firstNonEmpty(fmt.Sprint(formInfo.Field["label"]), fmt.Sprint(formInfo.Field["name"]), fmt.Sprint(formInfo.Field["type"]))
				question += "\nFocused field: " + label
			}
			question += "\n\nAllow the form submission?"
			approved, err := requireConfirmation(ctx, opts, UserPrompt{
				Header:   "Confirm form submission",
				Question: redactSecrets(question),
				Options:  []string{"Confirm", "Cancel"},
			})
			if err != nil {
				return nil, err
			}
			if !approved {
				return map[string]any{"pressed": false, "cancelled": true, "message": "User declined the form submission triggered by Enter."}, nil
			}
		}
	}
	beforeTabs := m.tabIDSet()
	beforeBrief := m.safeBrief(ctx, t)
	if err := m.pressKeyCombo(ctx, t, combo); err != nil {
		return nil, err
	}
	_ = sleepCtx(ctx, 120*time.Millisecond)
	out := m.interactionOutcome(ctx, t, beforeTabs, beforeBrief.URL)
	out["pressed"] = true
	out["key"] = combo
	return out, nil
}

func (m *Manager) toolSelectOption(ctx context.Context, args map[string]any, _ ToolOptions) (any, error) {
	t, err := m.tabForArgs(ctx, args)
	if err != nil {
		return nil, err
	}
	if err := m.verificationGuard(t); err != nil {
		return nil, err
	}
	spec := targetSpec(args)
	if len(spec) == 0 {
		return nil, errors.New("provide a selector, label, name, or other locator for the <select> element")
	}
	optionSpec := map[string]any{}
	for _, key := range []string{"value", "option_label", "value_label", "option_index", "values", "option_value"} {
		if value, ok := args[key]; ok {
			optionSpec[key] = value
		}
	}
	if len(optionSpec) == 0 {
		return nil, errors.New("provide value, option_label, option_index, or values")
	}
	body := `
const el = __ks.resolve(args.target);
const meta = __ks.meta(el);
if (meta.tag !== 'select') throw new Error('Target is not a <select> element (got <' + meta.tag + '>)');
if (el.disabled) throw new Error('Select is disabled');
const selected = __ks.setSelect(el, {
  value: args.option.value !== undefined ? args.option.value : args.option.option_value,
  label: args.option.option_label !== undefined ? args.option.option_label : args.option.value_label,
  index: args.option.option_index,
  values: args.option.values
});
const after = __ks.fieldInfo(el);
return {selector: meta.selector, label: meta.label || '', name: meta.name || '', multiple: !!el.multiple, selected, hasValue: after ? !!after.hasValue : true};
`
	var out map[string]any
	if err := m.evalScript(ctx, t, map[string]any{"target": spec, "option": optionSpec}, body, &out); err != nil {
		return nil, err
	}
	out["selected"] = true
	out["url"] = m.mustCurrentURL(ctx, t)
	return out, nil
}

// ---------------------------------------------------------------------------
// Forms
// ---------------------------------------------------------------------------

func (m *Manager) toolFillForm(ctx context.Context, args map[string]any, opts ToolOptions) (any, error) {
	t, err := m.tabForArgs(ctx, args)
	if err != nil {
		return nil, err
	}
	if err := m.verificationGuard(t); err != nil {
		return nil, err
	}
	fieldsRaw := argSlice(args, "fields")
	if len(fieldsRaw) == 0 {
		// Single-field shorthand.
		if _, hasSelector := args["selector"]; hasSelector || argString(args, "label") != "" || argString(args, "placeholder") != "" || argString(args, "name") != "" {
			entry := map[string]any{}
			for key, value := range args {
				entry[key] = value
			}
			fieldsRaw = []any{entry}
		}
	}
	if len(fieldsRaw) == 0 {
		return nil, errors.New("fields is required (array of {selector|label|placeholder|name, value|checked|option_label|...})")
	}
	if len(fieldsRaw) > 100 {
		return nil, errors.New("too many fields (limit 100)")
	}
	entries := make([]map[string]any, 0, len(fieldsRaw))
	for i, raw := range fieldsRaw {
		entry, ok := raw.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("fields[%d] must be an object", i)
		}
		if len(locatorSpec(entry)) == 0 {
			return nil, fmt.Errorf("fields[%d] needs a locator (selector, label, placeholder, name, role, text, or x/y)", i)
		}
		entries = append(entries, entry)
	}
	// Pass 1: inspect every field before modifying the page.
	type inspected struct {
		entry      map[string]any
		locator    map[string]any
		info       *fieldInspection
		sensitive  bool
		hasPayload bool
	}
	inspections := make([]inspected, 0, len(entries))
	var sensitiveFields []string
	for i, entry := range entries {
		locator := locatorSpec(entry)
		info, err := m.inspectFormField(ctx, t, locator)
		if err != nil {
			return nil, fmt.Errorf("fields[%d]: %w", i, err)
		}
		sensitive := fieldIsSensitive(info)
		hasPayload := false
		if value, ok := entry["value"]; ok && value != nil {
			hasPayload = fmt.Sprint(value) != ""
		}
		if checked, ok := entry["checked"].(bool); ok && checked {
			hasPayload = true
		}
		if values, ok := entry["values"].([]any); ok && len(values) > 0 {
			hasPayload = true
		}
		if label, ok := entry["option_label"].(string); ok && label != "" {
			hasPayload = true
		}
		_, hasIdx := entry["option_index"]
		if hasIdx {
			hasPayload = true
		}
		// A checkbox/radio with no value defaults to checked=true.
		if info.Field != nil {
			tag, _ := info.Field["tag"].(string)
			typ, _ := info.Field["type"].(string)
			if tag == "input" && (typ == "checkbox" || typ == "radio") {
				if _, ok := entry["value"]; !ok {
					if _, ok := entry["checked"]; !ok {
						hasPayload = true
					}
				}
			}
		}
		if sensitive && hasPayload {
			label := firstNonEmpty(fmt.Sprint(info.Meta["label"]), fmt.Sprint(info.Meta["name"]), fmt.Sprint(info.Meta["selector"]))
			sensitiveFields = append(sensitiveFields, truncateText(label, 100))
		}
		inspections = append(inspections, inspected{entry: entry, locator: locator, info: info, sensitive: sensitive, hasPayload: hasPayload})
	}
	if len(sensitiveFields) > 0 {
		approved, err := requireConfirmation(ctx, opts, UserPrompt{
			Header:   "Confirm sensitive form input",
			Question: fmt.Sprintf("The assistant wants to fill sensitive form fields: %s.\nValues are not shown or logged. Allow filling these fields?", strings.Join(sensitiveFields, ", ")),
			Options:  []string{"Confirm", "Cancel"},
		})
		if err != nil {
			return nil, err
		}
		if !approved {
			return map[string]any{"filled": false, "cancelled": true, "message": "User declined filling sensitive fields."}, nil
		}
	}
	fillBody := `
const el = __ks.resolve(args.locator);
const before = __ks.fieldInfo(el);
if (el.disabled) throw new Error('Field is disabled');
if (el.readOnly && !el.isContentEditable) throw new Error('Field is read-only');
const result = __ks.fillField(el, args.values);
const after = __ks.fieldInfo(el);
const meta = __ks.meta(el);
return {
  selector: meta.selector, tag: meta.tag, type: meta.type,
  label: meta.label || (before ? before.label : '') || '',
  name: meta.name || (before ? before.name : '') || '',
  id: meta.id || (before ? before.id : '') || '',
  sensitive: !!meta.sensitive || !!(before && before.sensitive),
  result,
  hasValue: after ? !!after.hasValue : undefined,
  checked: after ? after.checked : undefined,
  contentEditable: after ? !!after.contentEditable : false
};
`
	results := make([]map[string]any, 0, len(inspections))
	for i, item := range inspections {
		values := map[string]any{}
		for _, key := range []string{"value", "checked", "option_label", "value_label", "option_index", "values", "option_value", "clear", "select_all"} {
			if value, ok := item.entry[key]; ok {
				values[key] = value
			}
		}
		var res map[string]any
		if err := m.evalScript(ctx, t, map[string]any{"locator": item.locator, "values": values}, fillBody, &res); err != nil {
			if i == 0 {
				return nil, fmt.Errorf("fields[%d]: %w", i, err)
			}
			return nil, fmt.Errorf("fields[%d]: %w (previous %d field(s) were filled)", i, err, i)
		}
		entryOut := map[string]any{
			"index":    i,
			"selector": res["selector"],
			"tag":      res["tag"],
			"type":     res["type"],
			"label":    res["label"],
			"name":     res["name"],
			"hasValue": res["hasValue"],
			"filled":   true,
		}
		if sensitive, _ := res["sensitive"].(bool); sensitive {
			entryOut["sensitive"] = true
			entryOut["redacted"] = true
			entryOut["valueSet"] = res["hasValue"]
			if checked, ok := res["checked"]; ok {
				entryOut["checked"] = checked
			}
		} else if result, ok := res["result"].(map[string]any); ok {
			for _, key := range []string{"action", "length", "checked", "selected"} {
				if value, exists := result[key]; exists {
					entryOut[key] = value
				}
			}
		}
		results = append(results, entryOut)
	}
	brief := m.safeBrief(ctx, t)
	out := map[string]any{
		"filled":     true,
		"count":      len(results),
		"fields":     results,
		"url":        brief.URL,
		"title":      brief.Title,
		"readyState": brief.ReadyState,
	}
	if v := m.detectAndStoreVerification(ctx, t); v != nil {
		out["verificationRequired"] = true
		out["verification"] = v
	}
	return out, nil
}

type formLocateResult struct {
	Form         map[string]any `json:"form"`
	Button       map[string]any `json:"button"`
	Required     []string       `json:"requiredMissing"`
	FormSelector string         `json:"formSelector"`
}

func (m *Manager) toolSubmitForm(ctx context.Context, args map[string]any, opts ToolOptions) (any, error) {
	t, err := m.tabForArgs(ctx, args)
	if err != nil {
		return nil, err
	}
	if err := m.verificationGuard(t); err != nil {
		return nil, err
	}
	body := `
let form = null;
if (args.form_selector) {
  let node;
  try { node = document.querySelector(args.form_selector); } catch (e) { throw new Error('Invalid form selector'); }
  if (!node) throw new Error('No element matched form selector "' + args.form_selector + '"');
  form = node.tagName === 'FORM' ? node : (node.closest ? node.closest('form') : null);
}
if (!form && args.selector) {
  let node;
  try { node = document.querySelector(args.selector); } catch (e) { throw new Error('Invalid selector'); }
  if (!node) throw new Error('No element matched selector "' + args.selector + '"');
  form = node.tagName === 'FORM' ? node : (node.closest ? node.closest('form') : null);
  if (!form && node.querySelector) form = node.querySelector('form');
}
if (!form && args.button) {
  const needle = __ks.clean(args.button).toLowerCase();
  const candidates = Array.from(document.querySelectorAll('button, input[type="submit"], input[type="button"], input[type="image"], a, [role="button"]')).filter(__ks.visible);
  const button = candidates.find((el) => {
    const value = __ks.clean(__ks.textOf(el) || el.value || '').toLowerCase();
    return value === needle || value.includes(needle);
  });
  if (button) form = button.form || (button.closest ? button.closest('form') : null);
  if (!form) throw new Error('No form found for button "' + args.button + '"');
}
if (!form) {
  const forms = Array.from(document.querySelectorAll('form')).filter(__ks.visible);
  form = forms.find((f) => (f.getAttribute('role') || '').toLowerCase() === 'search' || /search/i.test(f.getAttribute('action') || '') || /search/i.test(f.id || '')) || forms[0];
}
if (!form) throw new Error('No form found on the page');
const fm = __ks.formMeta(form);
let button = null;
if (args.button) {
  const needle = __ks.clean(args.button).toLowerCase();
  const btns = Array.from(form.querySelectorAll('button, input[type="submit"], input[type="button"], input[type="image"], a, [role="button"]')).filter(__ks.visible);
  button = btns.find((el) => {
    const value = __ks.clean(__ks.textOf(el) || el.value || '').toLowerCase();
    return value === needle || value.includes(needle);
  }) || null;
}
if (!button) {
  button = Array.from(form.querySelectorAll('button[type="submit"], button:not([type]), button[type=""], input[type="submit"], input[type="image"], button')).filter(__ks.visible)[0] || null;
}
const requiredMissing = (fm.fields || []).filter((field) => field.required && !field.hasValue).map((field) => field.label || field.name || field.id || field.type);
return {form: fm, button: button ? __ks.meta(button) : null, requiredMissing, formSelector: __ks.selector(form)};
`
	var located formLocateResult
	if err := m.evalScript(ctx, t, map[string]any{
		"form_selector": argString(args, "form_selector"),
		"selector":      argString(args, "selector"),
		"button":        firstNonEmpty(argRawString(args, "button"), argString(args, "button_text")),
	}, body, &located); err != nil {
		return nil, err
	}
	if located.Form == nil {
		return nil, errors.New("no form found on the page")
	}
	if len(located.Required) > 0 {
		return nil, fmt.Errorf("form has unfilled required fields: %s", strings.Join(located.Required, ", "))
	}
	searchLike := formIsSearch(located.Form)
	if !searchLike {
		question := "The assistant wants to submit this form.\n\n" + describeForm(located.Form)
		if located.Button != nil {
			question += "\nButton: " + describeTarget(located.Button)
		}
		question += "\n\nAllow submitting this form?"
		approved, err := requireConfirmation(ctx, opts, UserPrompt{
			Header:   "Confirm form submission",
			Question: redactSecrets(question),
			Options:  []string{"Submit", "Cancel"},
		})
		if err != nil {
			return nil, err
		}
		if !approved {
			return map[string]any{
				"submitted": false,
				"cancelled": true,
				"message":   "User declined form submission.",
				"form":      formSummary(located.Form),
			}, nil
		}
	}
	beforeTabs := m.tabIDSet()
	beforeBrief := m.safeBrief(ctx, t)
	var out map[string]any
	if located.Button != nil {
		selector := fmt.Sprint(located.Button["selector"])
		info, err := m.resolveTarget(ctx, t, map[string]any{"selector": selector})
		if err != nil {
			// Button may have moved; fall back to DOM submit.
			info = nil
			_ = err
		}
		if info != nil && info.Meta != nil {
			if disabled, _ := info.Meta["disabled"].(bool); disabled {
				return nil, errors.New("the form submit button is disabled")
			}
			out, err = m.performClick(ctx, t, info, "left", 1, false)
			if err != nil {
				return nil, err
			}
		}
	}
	if out == nil {
		submitted := false
		submitBody := `
const form = args.selector ? document.querySelector(args.selector) : Array.from(document.querySelectorAll('form')).filter(__ks.visible)[0];
if (!form) throw new Error('Form is no longer available');
if (typeof form.requestSubmit === 'function') { form.requestSubmit(); submitted = true; }
else if (typeof form.submit === 'function') { form.submit(); submitted = true; }
return {submitted};
`
		// Go does not allow JS globals leaked by assignment without declaration; use a clean return.
		submitBody = `
const form = args.selector ? document.querySelector(args.selector) : Array.from(document.querySelectorAll('form')).filter(__ks.visible)[0];
if (!form) throw new Error('Form is no longer available');
if (typeof form.requestSubmit === 'function') { form.requestSubmit(); return {submitted:true}; }
if (typeof form.submit === 'function') { form.submit(); return {submitted:true}; }
return {submitted:false};
`
		var submitRes map[string]any
		if err := m.evalScript(ctx, t, map[string]any{"selector": located.FormSelector}, submitBody, &submitRes); err != nil {
			return nil, err
		}
		submitted, _ = submitRes["submitted"].(bool)
		if !submitted {
			return nil, errors.New("unable to submit the form")
		}
		out = m.interactionOutcome(ctx, t, beforeTabs, beforeBrief.URL)
	}
	out["submitted"] = true
	out["action"] = "submit_form"
	out["form"] = formSummary(located.Form)
	out["searchForm"] = searchLike
	if located.Button != nil {
		out["button"] = located.Button
	}
	return out, nil
}

func formSummary(form map[string]any) map[string]any {
	if form == nil {
		return nil
	}
	out := map[string]any{
		"action":     form["action"],
		"method":     form["method"],
		"id":         form["id"],
		"name":       form["name"],
		"searchLike": form["searchLike"],
		"sensitive":  form["sensitive"],
		"selector":   form["selector"],
	}
	if fields, ok := form["fields"].([]any); ok {
		summary := make([]map[string]any, 0, len(fields))
		for _, raw := range fields {
			item, _ := raw.(map[string]any)
			if item == nil {
				continue
			}
			entry := map[string]any{
				"tag":       item["tag"],
				"type":      item["type"],
				"name":      item["name"],
				"label":     item["label"],
				"required":  item["required"],
				"sensitive": item["sensitive"],
				"hasValue":  item["hasValue"],
				"checked":   item["checked"],
				"selector":  item["selector"],
			}
			summary = append(summary, entry)
		}
		out["fields"] = summary
	}
	return out
}

// ---------------------------------------------------------------------------
// Upload and download
// ---------------------------------------------------------------------------

func (m *Manager) resolveUploadPaths(paths []string, opts ToolOptions, ctx context.Context) ([]string, error) {
	if len(paths) == 0 {
		return nil, errors.New("file path is required")
	}
	if len(paths) > 20 {
		return nil, errors.New("too many files (limit 20)")
	}
	var absPaths []string
	var outside []string
	for _, raw := range paths {
		raw = strings.TrimSpace(raw)
		if raw == "" {
			return nil, errors.New("file path cannot be empty")
		}
		var candidate string
		if filepath.IsAbs(raw) {
			candidate = filepath.Clean(raw)
		} else if strings.TrimSpace(opts.ProjectRoot) != "" {
			clean, err := fsx.CleanRelative(raw)
			if err != nil {
				return nil, fmt.Errorf("invalid file path %q: %w", raw, err)
			}
			candidate = filepath.Join(opts.ProjectRoot, filepath.FromSlash(clean))
		} else {
			return nil, fmt.Errorf("relative upload path %q requires a project root", raw)
		}
		abs, err := filepath.Abs(candidate)
		if err != nil {
			return nil, err
		}
		if resolved, err := filepath.EvalSymlinks(abs); err == nil {
			abs = resolved
		}
		info, err := os.Stat(abs)
		if err != nil {
			return nil, fmt.Errorf("file not found: %s", raw)
		}
		if !info.Mode().IsRegular() {
			return nil, fmt.Errorf("%s is not a regular file", raw)
		}
		allowed := false
		if root := strings.TrimSpace(opts.ProjectRoot); root != "" {
			if ok, _ := pathWithinRoot(abs, root); ok {
				allowed = true
			}
		}
		for _, dir := range m.approvedUploadDirs() {
			if ok, _ := pathWithinRoot(abs, dir); ok {
				allowed = true
				break
			}
		}
		if !allowed {
			outside = append(outside, abs)
		}
		absPaths = append(absPaths, abs)
	}
	if len(outside) > 0 {
		approved, err := requireConfirmation(ctx, opts, UserPrompt{
			Header:   "Confirm file upload",
			Question: fmt.Sprintf("The assistant wants to upload file(s) outside the project and approved upload directories:\n%s\n\nAllow uploading these files?", strings.Join(outside, "\n")),
			Options:  []string{"Allow upload", "Cancel"},
		})
		if err != nil {
			return nil, err
		}
		if !approved {
			return nil, errors.New("upload cancelled: the user did not approve uploading files outside the project")
		}
	}
	return absPaths, nil
}

func (m *Manager) approvedUploadDirs() []string {
	dirs := make([]string, 0, len(m.cfg.BrowserUploadDirs)+1)
	for _, dir := range m.cfg.BrowserUploadDirs {
		if strings.TrimSpace(dir) != "" {
			dirs = append(dirs, dir)
		}
	}
	if root := strings.TrimSpace(m.cfg.BrowserDownloadRoot); root != "" {
		dirs = append(dirs, root)
	}
	return dirs
}

func (m *Manager) toolUploadFile(ctx context.Context, args map[string]any, opts ToolOptions) (any, error) {
	t, err := m.tabForArgs(ctx, args)
	if err != nil {
		return nil, err
	}
	if err := m.verificationGuard(t); err != nil {
		return nil, err
	}
	rawPaths := argStringSlice(args, "paths")
	if len(rawPaths) == 0 {
		rawPaths = argStringSlice(args, "files")
	}
	if len(rawPaths) == 0 {
		if path := firstNonEmpty(argString(args, "path"), argString(args, "file")); path != "" {
			rawPaths = []string{path}
		}
	}
	if len(rawPaths) == 0 {
		return nil, errors.New("path or paths is required")
	}
	absPaths, err := m.resolveUploadPaths(rawPaths, opts, ctx)
	if err != nil {
		return nil, err
	}
	locator := map[string]any{
		"selector": argString(args, "selector"),
		"label":    argString(args, "label"),
		"name":     argString(args, "name"),
		"text":     argString(args, "text"),
	}
	findExpr := jsScript(map[string]any{"locator": locator}, `
const inputs = Array.from(document.querySelectorAll('input[type="file"]'));
let el = null;
const spec = args.locator || {};
if (spec.selector) {
  let node;
  try { node = document.querySelector(spec.selector); } catch (e) { throw new Error('Invalid selector: ' + spec.selector); }
  if (node) {
    if (node.matches && node.matches('input[type="file"]')) el = node;
    else if (node.querySelector) el = node.querySelector('input[type="file"]');
  }
}
if (!el && spec.label) {
  const needle = __ks.clean(spec.label).toLowerCase();
  el = inputs.find((input) => {
    const labels = input.labels ? Array.from(input.labels).map((item) => __ks.clean(item.innerText)).join(' ') : '';
    return labels.toLowerCase().includes(needle) || __ks.clean(input.getAttribute('aria-label') || '').toLowerCase().includes(needle);
  }) || null;
}
if (!el && spec.name) {
  const needle = spec.name.toLowerCase();
  el = inputs.find((input) => (input.getAttribute('name') || input.id || '').toLowerCase().includes(needle)) || null;
}
if (!el && spec.text) {
  const needle = __ks.clean(spec.text).toLowerCase();
  el = inputs.find((input) => {
    const label = __ks.fieldLabel(input).toLowerCase();
    const parent = input.closest ? input.closest('label,button,[role="button"],div') : null;
    return label.includes(needle) || (parent && __ks.clean(parent.innerText).toLowerCase().includes(needle));
  }) || null;
}
const locatorGiven = !!(spec.selector || spec.label || spec.name || spec.text);
if (!el && locatorGiven) throw new Error('No file input matched the provided locator; refusing to upload to an unrelated input');
if (!el) el = inputs.find((input) => !input.disabled) || inputs[0] || null;
if (!el) throw new Error('No file input found on the page');
return el;
`)
	out, err := m.evalRaw(ctx, t, findExpr, false)
	if err != nil {
		return nil, err
	}
	objectID := out.Result.ObjectID
	if objectID == "" {
		return nil, errors.New("could not resolve the file input element")
	}
	defer func() {
		_ = m.tabCall(ctx, t, "Runtime.releaseObject", map[string]any{"objectId": objectID}, nil)
	}()
	var described struct {
		Node struct {
			NodeName      string `json:"nodeName"`
			BackendNodeID int64  `json:"backendNodeId"`
		} `json:"node"`
	}
	if err := m.tabCall(ctx, t, "DOM.describeNode", map[string]any{"objectId": objectID}, &described); err != nil {
		return nil, err
	}
	if described.Node.BackendNodeID == 0 {
		return nil, errors.New("file input has no DOM node id")
	}
	if err := m.tabCall(ctx, t, "DOM.setFileInputFiles", map[string]any{
		"files":         absPaths,
		"backendNodeId": described.Node.BackendNodeID,
	}, nil); err != nil {
		return nil, err
	}
	type uploadVerify struct {
		Count    int      `json:"count"`
		Names    []string `json:"names"`
		Multiple bool     `json:"multiple"`
		Accept   string   `json:"accept"`
		Disabled bool     `json:"disabled"`
	}
	callParams := map[string]any{
		"objectId": objectID,
		"functionDeclaration": `function() { return {
			count: this.files ? this.files.length : 0,
			names: this.files ? Array.from(this.files).map((file) => file.name) : [],
			multiple: !!this.multiple,
			accept: this.accept || '',
			disabled: !!this.disabled
		}; }`,
		"returnByValue": true,
	}
	var callOut struct {
		Result struct {
			Value uploadVerify `json:"value"`
		} `json:"result"`
		ExceptionDetails *evalException `json:"exceptionDetails"`
	}
	if err := m.tabCall(ctx, t, "Runtime.callFunctionOn", callParams, &callOut); err != nil {
		return nil, err
	}
	if callOut.ExceptionDetails != nil {
		return nil, errors.New(callOut.ExceptionDetails.message())
	}
	verify := callOut.Result.Value
	names := make([]string, 0, len(absPaths))
	for _, path := range absPaths {
		names = append(names, filepath.Base(path))
	}
	brief := m.safeBrief(ctx, t)
	partial := verify.Count != len(absPaths)
	return map[string]any{
		"uploaded":      verify.Count > 0 && !partial,
		"partial":       partial,
		"count":         verify.Count,
		"expectedCount": len(absPaths),
		"files":         names,
		"inputMultiple": verify.Multiple,
		"accept":        verify.Accept,
		"url":           brief.URL,
		"title":         brief.Title,
	}, nil
}

// ---------------------------------------------------------------------------
// Downloads
// ---------------------------------------------------------------------------

func sanitizeFilename(name string) string {
	name = strings.TrimSpace(name)
	name = filepath.Base(name)
	name = strings.ReplaceAll(name, "\\", "_")
	name = strings.ReplaceAll(name, "/", "_")
	name = strings.ReplaceAll(name, "\x00", "")
	if name == "." || name == ".." || name == "" {
		name = "download"
	}
	return name
}

func (m *Manager) resolveDownloadDest(ctx context.Context, args map[string]any, opts ToolOptions, urlPath string) (dir string, finalPath string, err error) {
	rawPath := strings.TrimSpace(argString(args, "path"))
	rawFilename := ""
	if argString(args, "filename") != "" {
		rawFilename = sanitizeFilename(argString(args, "filename"))
	}
	root := strings.TrimSpace(opts.ProjectRoot)
	approved := []string{}
	if root != "" {
		approved = append(approved, root)
	}
	if strings.TrimSpace(m.cfg.BrowserDownloadRoot) != "" {
		approved = append(approved, m.cfg.BrowserDownloadRoot)
	}
	approved = append(approved, m.approvedUploadDirs()...)
	if rawPath != "" {
		var candidate string
		if filepath.IsAbs(rawPath) {
			candidate = filepath.Clean(rawPath)
		} else {
			if root == "" {
				return "", "", errors.New("relative download paths require a project root")
			}
			clean, err := fsx.CleanRelative(rawPath)
			if err != nil {
				return "", "", fmt.Errorf("invalid download path %q: %w", rawPath, err)
			}
			candidate = filepath.Join(root, filepath.FromSlash(clean))
		}
		allowed := false
		for _, base := range approved {
			if ok, _ := pathWithinRoot(candidate, base); ok {
				allowed = true
				break
			}
		}
		if !allowed {
			parent := filepath.Dir(candidate)
			for _, base := range approved {
				if ok, _ := pathWithinRoot(parent, base); ok {
					allowed = true
					break
				}
			}
		}
		if !allowed {
			confirmed, err := requireConfirmation(ctx, opts, UserPrompt{
				Header:   "Confirm download location",
				Question: fmt.Sprintf("The assistant wants to save a download outside the project and approved download directories:\n%s\n\nAllow writing this file?", candidate),
				Options:  []string{"Allow download", "Cancel"},
			})
			if err != nil {
				return "", "", err
			}
			if !confirmed {
				return "", "", errors.New("download cancelled: the user did not approve the download location")
			}
		}
		if info, statErr := os.Stat(candidate); statErr == nil && info.IsDir() {
			dir = candidate
		} else if strings.HasSuffix(rawPath, "/") || strings.HasSuffix(rawPath, string(filepath.Separator)) {
			dir = candidate
		} else {
			dir = filepath.Dir(candidate)
			finalPath = candidate
		}
	} else {
		if strings.TrimSpace(m.cfg.BrowserDownloadRoot) != "" {
			dir = m.cfg.BrowserDownloadRoot
		} else if root != "" {
			dir = filepath.Join(root, ".ks-agent", "downloads")
		} else {
			return "", "", errors.New("no download directory is configured")
		}
	}
	if dir == "" {
		dir = filepath.Dir(finalPath)
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", "", fmt.Errorf("create download directory: %w", err)
	}
	if finalPath != "" && rawFilename != "" {
		finalPath = filepath.Join(filepath.Dir(finalPath), rawFilename)
	}
	return dir, finalPath, nil
}

func (m *Manager) toolDownload(ctx context.Context, args map[string]any, opts ToolOptions) (any, error) {
	t, err := m.tabForArgs(ctx, args)
	if err != nil {
		return nil, err
	}
	if err := m.verificationGuard(t); err != nil {
		return nil, err
	}
	targetURL := firstNonEmpty(argString(args, "url"), argString(args, "href"))
	selector := targetSpec(args)
	if targetURL == "" && len(selector) == 0 {
		return nil, errors.New("provide url or a selector/text to click for the download")
	}
	normalizedURL := ""
	if targetURL != "" {
		normalizedURL, err = m.normalizeURL(targetURL, opts.ProjectRoot)
		if err != nil {
			return nil, err
		}
	}
	dir, finalPath, err := m.resolveDownloadDest(ctx, args, opts, normalizedURL)
	if err != nil {
		return nil, err
	}
	m.mu.Lock()
	beforeIDs := map[string]bool{}
	for id := range m.downloads {
		beforeIDs[id] = true
	}
	m.mu.Unlock()
	_ = m.browserCall(ctx, "Browser.setDownloadBehavior", map[string]any{
		"behavior":      "allow",
		"downloadPath":  dir,
		"eventsEnabled": true,
	}, nil)
	defer func() {
		restore := strings.TrimSpace(m.cfg.BrowserDownloadRoot)
		if restore == "" {
			return
		}
		_ = os.MkdirAll(restore, 0o700)
		_ = m.browserCall(context.Background(), "Browser.setDownloadBehavior", map[string]any{
			"behavior":      "allow",
			"downloadPath":  restore,
			"eventsEnabled": true,
		}, nil)
	}()

	var tempTab *tab
	beforeTabs := m.tabIDSet()
	if normalizedURL != "" {
		var result struct {
			TargetID string `json:"targetId"`
		}
		if err := m.browserCall(ctx, "Target.createTarget", map[string]any{"url": "about:blank"}, &result); err != nil {
			return nil, err
		}
		if result.TargetID == "" {
			return nil, errors.New("could not open a tab for the download")
		}
		info := targetInfo{TargetID: result.TargetID, Type: "page", URL: "about:blank"}
		attached, err := m.attachTargetLocked(ctx, info)
		if err != nil {
			return nil, err
		}
		tempTab = attached
		m.mu.Lock()
		m.activeID = attached.id
		m.mu.Unlock()
		if _, err := m.navigateTo(ctx, attached, normalizedURL, "commit", 15*time.Second); err != nil {
			// Navigation may fail because the response is a download; that is expected.
			_ = err
		}
	} else {
		info, err := m.resolveTarget(ctx, t, selector)
		if err != nil {
			return nil, err
		}
		if need, reason := clickConfirmation(info.Meta); need {
			approved, err := requireConfirmation(ctx, opts, UserPrompt{
				Header:   "Confirm download action",
				Question: redactSecrets(reason + "\n\n" + describeTarget(info.Meta) + "\n\nAllow this download?"),
				Options:  []string{"Confirm", "Cancel"},
			})
			if err != nil {
				return nil, err
			}
			if !approved {
				return map[string]any{"downloaded": false, "cancelled": true, "message": "User declined the download action."}, nil
			}
		}
		if info.CoveredBy != nil {
			return nil, errors.New("download link is covered by another element; dismiss the overlay before downloading")
		}
		if err := m.tabCall(ctx, t, "Input.dispatchMouseEvent", map[string]any{"type": "mouseMoved", "x": info.Point.X, "y": info.Point.Y, "button": "none", "pointerType": "mouse"}, nil); err != nil {
			return nil, err
		}
		if err := m.tabCall(ctx, t, "Input.dispatchMouseEvent", map[string]any{"type": "mousePressed", "x": info.Point.X, "y": info.Point.Y, "button": "left", "buttons": 1, "clickCount": 1, "pointerType": "mouse"}, nil); err != nil {
			return nil, err
		}
		if err := m.tabCall(ctx, t, "Input.dispatchMouseEvent", map[string]any{"type": "mouseReleased", "x": info.Point.X, "y": info.Point.Y, "button": "left", "buttons": 0, "clickCount": 1, "pointerType": "mouse"}, nil); err != nil {
			return nil, err
		}
	}
	_ = beforeTabs
	timeout := normalizeTimeout(args, "timeout_ms", 45000, 180000)
	deadline := time.Now().Add(timeout)
	var item *Download
	for time.Now().Before(deadline) {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		m.mu.Lock()
		for id, entry := range m.downloads {
			if beforeIDs[id] {
				continue
			}
			if entry.State == "completed" {
				copied := *entry
				item = &copied
				break
			}
			if entry.State == "canceled" || entry.Error != "" {
				copied := *entry
				item = &copied
				break
			}
		}
		m.mu.Unlock()
		if item != nil {
			break
		}
		_ = sleepCtx(ctx, 150*time.Millisecond)
	}
	if tempTab != nil {
		_ = m.closeTabLocked(ctx, tempTab)
	}
	if item == nil {
		return nil, fmt.Errorf("download did not start or complete within %s", timeout)
	}
	if item.State == "canceled" || item.Error != "" {
		return nil, fmt.Errorf("download failed: %s", firstNonEmpty(item.Error, item.State))
	}
	downloadedPath := item.Path
	if downloadedPath == "" {
		// Fall back to the most likely path in the download directory.
		downloadedPath = filepath.Join(dir, sanitizeFilename(item.SuggestedFilename))
	}
	if _, err := os.Stat(downloadedPath); err != nil {
		// Look for the newest file in the directory as a fallback.
		if entries, readErr := os.ReadDir(dir); readErr == nil {
			var newest string
			var newestTime time.Time
			for _, entry := range entries {
				if entry.IsDir() || strings.HasSuffix(entry.Name(), ".crdownload") || strings.HasSuffix(entry.Name(), ".tmp") {
					continue
				}
				info, statErr := entry.Info()
				if statErr == nil && (newest == "" || info.ModTime().After(newestTime)) {
					newest = filepath.Join(dir, entry.Name())
					newestTime = info.ModTime()
				}
			}
			if newest != "" {
				downloadedPath = newest
			}
		}
	}
	if finalPath == "" {
		finalName := sanitizeFilename(argString(args, "filename"))
		if raw := argString(args, "filename"); raw != "" {
			finalPath = filepath.Join(filepath.Dir(downloadedPath), finalName)
		}
	}
	if finalPath != "" && filepath.Clean(finalPath) != filepath.Clean(downloadedPath) {
		if _, err := os.Stat(finalPath); err == nil {
			return map[string]any{
				"downloaded": true,
				"state":      item.State,
				"path":       downloadedPath,
				"renamed":    false,
				"message":    "Destination already exists; download was kept at its generated path.",
			}, nil
		}
		if err := os.MkdirAll(filepath.Dir(finalPath), 0o700); err != nil {
			return nil, err
		}
		if err := os.Rename(downloadedPath, finalPath); err != nil {
			// Fall back to copy if rename crosses filesystems.
			if copyErr := copyFileSimple(downloadedPath, finalPath); copyErr == nil {
				_ = os.Remove(downloadedPath)
			} else {
				return nil, fmt.Errorf("move download to %s: %w", finalPath, err)
			}
		}
		downloadedPath = finalPath
	}
	info, statErr := os.Stat(downloadedPath)
	size := int64(0)
	if statErr == nil {
		size = info.Size()
	}
	out := map[string]any{
		"downloaded":        true,
		"id":                item.ID,
		"url":               redactSecrets(item.URL),
		"suggestedFilename": item.SuggestedFilename,
		"path":              downloadedPath,
		"filename":          filepath.Base(downloadedPath),
		"size":              size,
		"state":             item.State,
	}
	if root := strings.TrimSpace(opts.ProjectRoot); root != "" {
		if ok, _ := pathWithinRoot(downloadedPath, root); ok {
			if rel, err := filepath.Rel(root, downloadedPath); err == nil {
				out["projectPath"] = filepath.ToSlash(rel)
			}
		}
	}
	return out, nil
}

func copyFileSimple(src, dst string) error {
	data, err := os.ReadFile(src)
	if err != nil {
		return err
	}
	return os.WriteFile(dst, data, 0o600)
}
