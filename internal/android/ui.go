package android

import (
	"context"
	"encoding/xml"
	"fmt"
	"io"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// UIBounds is the screen rectangle of a UI node.
type UIBounds struct {
	Left   int `json:"left"`
	Top    int `json:"top"`
	Right  int `json:"right"`
	Bottom int `json:"bottom"`
}

func (b UIBounds) width() int  { return b.Right - b.Left }
func (b UIBounds) height() int { return b.Bottom - b.Top }
func (b UIBounds) center() (int, int) {
	return (b.Left + b.Right) / 2, (b.Top + b.Bottom) / 2
}
func (b UIBounds) visible() bool {
	return b.Right > b.Left && b.Bottom > b.Top
}

// UINode is one parsed node from a uiautomator hierarchy dump.
type UINode struct {
	Index         int
	Text          string
	ResourceID    string
	ContentDesc   string
	ClassName     string
	Package       string
	Bounds        UIBounds
	Clickable     bool
	LongClickable bool
	Enabled       bool
	Focusable     bool
	Focused       bool
	Scrollable    bool
	Checkable     bool
	Checked       bool
	Selected      bool
	Password      bool
}

func (n UINode) display() string {
	parts := []string{}
	if n.Text != "" {
		parts = append(parts, fmt.Sprintf("text=%q", n.Text))
	}
	if n.ResourceID != "" {
		parts = append(parts, "id="+n.ResourceID)
	}
	if n.ContentDesc != "" {
		parts = append(parts, fmt.Sprintf("desc=%q", n.ContentDesc))
	}
	if n.ClassName != "" {
		parts = append(parts, "class="+n.ClassName)
	}
	if n.Package != "" {
		parts = append(parts, "pkg="+n.Package)
	}
	cx, cy := n.Bounds.center()
	parts = append(parts, fmt.Sprintf("bounds=[%d,%d][%d,%d]", n.Bounds.Left, n.Bounds.Top, n.Bounds.Right, n.Bounds.Bottom))
	parts = append(parts, fmt.Sprintf("center=(%d,%d)", cx, cy))
	if n.Clickable {
		parts = append(parts, "clickable=true")
	}
	if !n.Enabled {
		parts = append(parts, "enabled=false")
	}
	if n.Focusable {
		parts = append(parts, "focusable=true")
	}
	if n.Focused {
		parts = append(parts, "focused=true")
	}
	if n.Scrollable {
		parts = append(parts, "scrollable=true")
	}
	if n.Checkable {
		parts = append(parts, fmt.Sprintf("checkable=true checked=%t", n.Checked))
	}
	if n.Selected {
		parts = append(parts, "selected=true")
	}
	if n.Password {
		parts = append(parts, "password=true")
	}
	return strings.Join(parts, " ")
}

var uiBoundsPattern = regexp.MustCompile(`^\[(-?\d+),(-?\d+)\]\[(-?\d+),(-?\d+)\]$`)

func parseUIBounds(value string) (UIBounds, bool) {
	match := uiBoundsPattern.FindStringSubmatch(strings.TrimSpace(value))
	if match == nil {
		return UIBounds{}, false
	}
	nums := make([]int, 4)
	for i := 0; i < 4; i++ {
		n, err := strconv.Atoi(match[i+1])
		if err != nil {
			return UIBounds{}, false
		}
		nums[i] = n
	}
	return UIBounds{Left: nums[0], Top: nums[1], Right: nums[2], Bottom: nums[3]}, true
}

func uiBoolAttr(attrs map[string]string, key string) bool {
	return strings.EqualFold(strings.TrimSpace(attrs[key]), "true")
}

// parseUIHierarchy parses uiautomator dump XML into flat UI nodes.
func parseUIHierarchy(raw string) ([]UINode, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, fmt.Errorf("empty UI hierarchy XML")
	}
	decoder := xml.NewDecoder(strings.NewReader(raw))
	var nodes []UINode
	for {
		token, err := decoder.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("invalid UI hierarchy XML: %w", err)
		}
		start, ok := token.(xml.StartElement)
		if !ok || start.Name.Local != "node" {
			continue
		}
		attrs := make(map[string]string, len(start.Attr))
		for _, attr := range start.Attr {
			attrs[attr.Name.Local] = attr.Value
		}
		index, _ := strconv.Atoi(attrs["index"])
		bounds, _ := parseUIBounds(attrs["bounds"])
		nodes = append(nodes, UINode{
			Index:         index,
			Text:          attrs["text"],
			ResourceID:    attrs["resource-id"],
			ContentDesc:   attrs["content-desc"],
			ClassName:     attrs["class"],
			Package:       attrs["package"],
			Bounds:        bounds,
			Clickable:     uiBoolAttr(attrs, "clickable"),
			LongClickable: uiBoolAttr(attrs, "long-clickable"),
			Enabled:       attrs["enabled"] == "" || uiBoolAttr(attrs, "enabled"),
			Focusable:     uiBoolAttr(attrs, "focusable"),
			Focused:       uiBoolAttr(attrs, "focused"),
			Scrollable:    uiBoolAttr(attrs, "scrollable"),
			Checkable:     uiBoolAttr(attrs, "checkable"),
			Checked:       uiBoolAttr(attrs, "checked"),
			Selected:      uiBoolAttr(attrs, "selected"),
			Password:      uiBoolAttr(attrs, "password"),
		})
	}
	if len(nodes) == 0 {
		return nil, fmt.Errorf("UI hierarchy XML did not contain any nodes")
	}
	return nodes, nil
}

type uiSelector struct {
	text             string
	textContains     string
	textRegex        *regexp.Regexp
	resourceID       string
	contentDesc      string
	contentDescPart  string
	className        string
	packageName      string
	clickable        *bool
	enabled          *bool
	focusable        *bool
	focused          *bool
	scrollable       *bool
	checkable        *bool
	checked          *bool
	index            *int
	includeInvisible bool
}

func hasSelectorArg(args map[string]any) bool {
	for _, key := range []string{
		"text", "text_contains", "text_regex", "resource_id", "resourceId", "id",
		"content_desc", "contentDesc", "content_desc_contains", "class", "class_name", "className",
		"package", "clickable", "enabled", "focusable", "focused", "scrollable", "checkable", "checked", "node_index",
	} {
		if _, ok := args[key]; ok {
			return true
		}
	}
	return false
}

func parseUISelector(args map[string]any) (uiSelector, error) {
	sel := uiSelector{
		text:             toolStr(args, "text"),
		textContains:     toolStr(args, "text_contains"),
		resourceID:       toolStrAny(args, "resource_id", "resourceId", "id"),
		contentDesc:      toolStrAny(args, "content_desc", "contentDesc"),
		contentDescPart:  toolStr(args, "content_desc_contains"),
		className:        toolStrAny(args, "class", "class_name", "className"),
		packageName:      toolStr(args, "package"),
		includeInvisible: toolBool(args, "include_invisible", false),
	}
	if pattern := toolStr(args, "text_regex"); pattern != "" {
		re, err := regexp.Compile(pattern)
		if err != nil {
			return sel, fmt.Errorf("invalid text_regex: %w", err)
		}
		sel.textRegex = re
	}
	boolFilter := func(keys []string, dest **bool) {
		for _, key := range keys {
			if _, ok := args[key]; ok {
				v := toolBool(args, key, false)
				*dest = &v
				return
			}
		}
	}
	boolFilter([]string{"clickable"}, &sel.clickable)
	boolFilter([]string{"enabled"}, &sel.enabled)
	boolFilter([]string{"focusable"}, &sel.focusable)
	boolFilter([]string{"focused"}, &sel.focused)
	boolFilter([]string{"scrollable"}, &sel.scrollable)
	boolFilter([]string{"checkable"}, &sel.checkable)
	boolFilter([]string{"checked"}, &sel.checked)
	if _, ok := args["node_index"]; ok {
		idx := toolInt(args, "node_index", 0)
		sel.index = &idx
	}
	if sel.text == "" && sel.textContains == "" && sel.textRegex == nil && sel.resourceID == "" &&
		sel.contentDesc == "" && sel.contentDescPart == "" && sel.className == "" && sel.packageName == "" &&
		sel.clickable == nil && sel.enabled == nil && sel.focusable == nil && sel.focused == nil &&
		sel.scrollable == nil && sel.checkable == nil && sel.checked == nil && sel.index == nil {
		return sel, fmt.Errorf("a UI selector is required (text, text_contains, text_regex, resource_id, content_desc, class or package)")
	}
	return sel, nil
}

func matchResourceID(nodeID, selector string) bool {
	if nodeID == "" || selector == "" {
		return false
	}
	if nodeID == selector {
		return true
	}
	if strings.Contains(selector, ":id/") {
		return strings.HasSuffix(nodeID, selector) || strings.HasSuffix(nodeID, ":"+selector)
	}
	if strings.HasSuffix(nodeID, ":id/"+selector) || strings.HasSuffix(nodeID, "/"+selector) {
		return true
	}
	return false
}

func matchClassName(nodeClass, selector string) bool {
	if nodeClass == "" || selector == "" {
		return false
	}
	if nodeClass == selector {
		return true
	}
	// Allow short class names such as Button or EditText.
	return !strings.Contains(selector, ".") && strings.HasSuffix(nodeClass, "."+selector)
}

func (sel uiSelector) matches(node UINode) bool {
	if !sel.includeInvisible && !node.Bounds.visible() {
		return false
	}
	if sel.text != "" && node.Text != sel.text {
		return false
	}
	if sel.textContains != "" && !strings.Contains(strings.ToLower(node.Text), strings.ToLower(sel.textContains)) {
		return false
	}
	if sel.textRegex != nil && !sel.textRegex.MatchString(node.Text) {
		return false
	}
	if sel.resourceID != "" && !matchResourceID(node.ResourceID, sel.resourceID) {
		return false
	}
	if sel.contentDesc != "" && node.ContentDesc != sel.contentDesc {
		return false
	}
	if sel.contentDescPart != "" && !strings.Contains(strings.ToLower(node.ContentDesc), strings.ToLower(sel.contentDescPart)) {
		return false
	}
	if sel.className != "" && !matchClassName(node.ClassName, sel.className) {
		return false
	}
	if sel.packageName != "" && node.Package != sel.packageName {
		return false
	}
	if sel.clickable != nil && node.Clickable != *sel.clickable {
		return false
	}
	if sel.enabled != nil && node.Enabled != *sel.enabled {
		return false
	}
	if sel.focusable != nil && node.Focusable != *sel.focusable {
		return false
	}
	if sel.focused != nil && node.Focused != *sel.focused {
		return false
	}
	if sel.scrollable != nil && node.Scrollable != *sel.scrollable {
		return false
	}
	if sel.checkable != nil && node.Checkable != *sel.checkable {
		return false
	}
	if sel.checked != nil && node.Checked != *sel.checked {
		return false
	}
	if sel.index != nil && node.Index != *sel.index {
		return false
	}
	return true
}

func findUINodes(nodes []UINode, sel uiSelector) []UINode {
	matched := make([]UINode, 0, 4)
	for _, node := range nodes {
		if sel.matches(node) {
			matched = append(matched, node)
		}
	}
	return matched
}

func formatUINode(node UINode) string {
	return node.display()
}

func formatUINodeList(nodes []UINode, max int) string {
	if max <= 0 {
		max = 20
	}
	var lines []string
	for i, node := range nodes {
		if i >= max {
			lines = append(lines, fmt.Sprintf("... %d more matches omitted", len(nodes)-i))
			break
		}
		lines = append(lines, fmt.Sprintf("%d. %s", i+1, formatUINode(node)))
	}
	return strings.Join(lines, "\n")
}

func (m *Manager) dumpHierarchy(ctx context.Context, info sdkInfo, serial string) ([]UINode, string, error) {
	const remotePath = "/data/local/tmp/ks_agent_ui.xml"
	dumpOut, err := m.runDeviceADB(ctx, 25*time.Second, info, serial, "shell", "uiautomator", "dump", remotePath)
	if err != nil {
		return nil, dumpOut, fmt.Errorf("uiautomator dump failed: %w%s", err, formatTail(dumpOut, 400))
	}
	lower := strings.ToLower(dumpOut)
	if strings.Contains(lower, "error") || strings.Contains(lower, "could not") || strings.Contains(lower, "null root") {
		return nil, dumpOut, fmt.Errorf("uiautomator dump failed: %s", strings.TrimSpace(dumpOut))
	}
	raw, err := m.runDeviceADB(ctx, 20*time.Second, info, serial, "shell", "cat", remotePath)
	if err != nil {
		return nil, dumpOut, fmt.Errorf("cannot read UI hierarchy dump: %w%s", err, formatTail(raw, 300))
	}
	nodes, err := parseUIHierarchy(raw)
	if err != nil {
		return nil, raw, err
	}
	return nodes, dumpOut, nil
}

func (m *Manager) toolUI(ctx context.Context, opts ToolOptions) ToolOutcome {
	action := strings.ToLower(strings.TrimSpace(toolStrAny(opts.Args, "action", "command")))
	if action == "" {
		action = "dump"
	}
	switch action {
	case "dump", "tree", "inspect":
		return m.uiDump(ctx, opts)
	case "find", "find_node", "query":
		return m.uiFind(ctx, opts)
	case "tap", "tap_node":
		return m.uiTap(ctx, opts)
	case "fill", "set_text", "type":
		return m.uiFill(ctx, opts)
	case "clear", "clear_text":
		return m.uiClear(ctx, opts)
	case "wait", "wait_for":
		return m.uiWait(ctx, opts)
	case "assert", "assert_exists":
		return m.uiAssert(ctx, opts)
	default:
		return failOut("Unknown android_ui action %q. Use dump, find, tap, fill, clear, wait or assert.", action)
	}
}

func (m *Manager) uiDump(ctx context.Context, opts ToolOptions) ToolOutcome {
	var nodes []UINode
	err := m.withToolDevice(opts.ProjectID, opts.ProjectPath, opts.RunID, func(callCtx context.Context, s *session, info sdkInfo, serial string) error {
		var dumpErr error
		nodes, _, dumpErr = m.dumpHierarchy(callCtx, info, serial)
		return dumpErr
	})
	if err != nil {
		return failOut("Cannot dump Android UI hierarchy: %v", err)
	}
	limit := toolInt(opts.Args, "limit", 120)
	if limit <= 0 {
		limit = 120
	}
	if limit > 500 {
		limit = 500
	}
	lines := []string{fmt.Sprintf("UI hierarchy: %d nodes", len(nodes))}
	for i, node := range nodes {
		if i >= limit {
			lines = append(lines, fmt.Sprintf("... %d more nodes omitted", len(nodes)-i))
			break
		}
		lines = append(lines, fmt.Sprintf("%d. %s", i+1, formatUINode(node)))
	}
	return okOut(strings.Join(lines, "\n"))
}

func (m *Manager) uiFind(ctx context.Context, opts ToolOptions) ToolOutcome {
	sel, err := parseUISelector(opts.Args)
	if err != nil {
		return failOut("%v", err)
	}
	var matched []UINode
	var total int
	err = m.withToolDevice(opts.ProjectID, opts.ProjectPath, opts.RunID, func(callCtx context.Context, s *session, info sdkInfo, serial string) error {
		nodes, _, dumpErr := m.dumpHierarchy(callCtx, info, serial)
		if dumpErr != nil {
			return dumpErr
		}
		total = len(nodes)
		matched = findUINodes(nodes, sel)
		return nil
	})
	if err != nil {
		return failOut("Cannot search Android UI: %v", err)
	}
	if len(matched) == 0 {
		return okOut(fmt.Sprintf("No matching UI nodes found (%d nodes inspected).", total))
	}
	limit := toolInt(opts.Args, "max_results", 20)
	if limit <= 0 {
		limit = 20
	}
	if limit > 100 {
		limit = 100
	}
	return okOut(fmt.Sprintf("Matched %d UI node(s):\n%s", len(matched), formatUINodeList(matched, limit)))
}

func (m *Manager) uiTap(ctx context.Context, opts ToolOptions) ToolOutcome {
	sel, err := parseUISelector(opts.Args)
	if err != nil {
		return failOut("%v", err)
	}
	var target UINode
	var targetFound bool
	var matchCount int
	err = m.withToolDevice(opts.ProjectID, opts.ProjectPath, opts.RunID, func(callCtx context.Context, s *session, info sdkInfo, serial string) error {
		nodes, _, dumpErr := m.dumpHierarchy(callCtx, info, serial)
		if dumpErr != nil {
			return dumpErr
		}
		matched := findUINodes(nodes, sel)
		matchCount = len(matched)
		if len(matched) == 0 {
			return fmt.Errorf("no UI node matched the selector")
		}
		index := toolInt(opts.Args, "match_index", 0)
		if index < 0 || index >= len(matched) {
			return fmt.Errorf("match_index %d is out of range (%d matches)", index, len(matched))
		}
		if toolBool(opts.Args, "require_unique", false) && len(matched) > 1 {
			return fmt.Errorf("selector is ambiguous: %d UI nodes matched; narrow the selector or set match_index", len(matched))
		}
		target = matched[index]
		targetFound = true
		cx, cy := target.Bounds.center()
		return m.Input(opts.ProjectID, s.token, Input{Type: "tap", X: cx, Y: cy})
	})
	if err != nil {
		return failOut("UI tap failed: %v", err)
	}
	if !targetFound {
		return failOut("UI tap failed: no target")
	}
	cx, cy := target.Bounds.center()
	return okOut(fmt.Sprintf("Tapped UI node at (%d,%d) among %d match(es): %s", cx, cy, matchCount, formatUINode(target)))
}

func (m *Manager) uiFill(ctx context.Context, opts ToolOptions) ToolOutcome {
	fillText := toolStrAny(opts.Args, "value", "input_text", "text_to_fill")
	if fillText == "" {
		if raw, ok := opts.Args["text"].(string); ok {
			fillText = raw
		}
	}
	selectorArgs := opts.Args
	if _, hasValue := opts.Args["value"]; !hasValue {
		if _, hasInput := opts.Args["input_text"]; !hasInput {
			if _, hasToFill := opts.Args["text_to_fill"]; !hasToFill {
				// Treat `text` as the value to type unless a dedicated value
				// field was supplied; other selector fields identify the node.
				selectorArgs = copyToolArgs(opts.Args)
				delete(selectorArgs, "text")
			}
		}
	}
	sel, err := parseUISelector(selectorArgs)
	if err != nil {
		return failOut("%v", err)
	}
	text := fillText
	if err := validateTextInput(text); err != nil {
		return failOut("%v", err)
	}
	clearFirst := toolBool(opts.Args, "clear", true)
	submit := toolBool(opts.Args, "submit", false)
	var target UINode
	var matchCount int
	err = m.withToolDevice(opts.ProjectID, opts.ProjectPath, opts.RunID, func(callCtx context.Context, s *session, info sdkInfo, serial string) error {
		nodes, _, dumpErr := m.dumpHierarchy(callCtx, info, serial)
		if dumpErr != nil {
			return dumpErr
		}
		matched := findUINodes(nodes, sel)
		matchCount = len(matched)
		if len(matched) == 0 {
			return fmt.Errorf("no UI node matched the selector")
		}
		index := toolInt(opts.Args, "match_index", 0)
		if index < 0 || index >= len(matched) {
			return fmt.Errorf("match_index %d is out of range (%d matches)", index, len(matched))
		}
		if toolBool(opts.Args, "require_unique", false) && len(matched) > 1 {
			return fmt.Errorf("selector is ambiguous: %d UI nodes matched; narrow the selector or set match_index", len(matched))
		}
		target = matched[index]
		cx, cy := target.Bounds.center()
		if err := m.Input(opts.ProjectID, s.token, Input{Type: "tap", X: cx, Y: cy}); err != nil {
			return err
		}
		if err := sleepContext(callCtx, 150*time.Millisecond); err != nil {
			return err
		}
		if clearFirst && target.Text != "" {
			if err := m.clearTextDevice(callCtx, s, info, serial); err != nil {
				return fmt.Errorf("cannot clear existing field text: %w", err)
			}
		}
		if err := m.Input(opts.ProjectID, s.token, Input{Type: "text", Text: text}); err != nil {
			return err
		}
		if submit {
			if err := m.Input(opts.ProjectID, s.token, Input{Type: "key", Key: "enter"}); err != nil {
				return fmt.Errorf("text filled, but pressing enter failed: %w", err)
			}
		}
		return nil
	})
	if err != nil {
		return failOut("UI fill failed: %v", err)
	}
	cx, cy := target.Bounds.center()
	suffix := ""
	if submit {
		suffix = " and submitted"
	}
	return okOut(fmt.Sprintf("Filled UI node at (%d,%d) (among %d match(es)) with %q%s: %s", cx, cy, matchCount, text, suffix, formatUINode(target)))
}

func (m *Manager) uiClear(ctx context.Context, opts ToolOptions) ToolOutcome {
	sel, err := parseUISelector(opts.Args)
	if err != nil {
		return failOut("%v", err)
	}
	var target UINode
	err = m.withToolDevice(opts.ProjectID, opts.ProjectPath, opts.RunID, func(callCtx context.Context, s *session, info sdkInfo, serial string) error {
		nodes, _, dumpErr := m.dumpHierarchy(callCtx, info, serial)
		if dumpErr != nil {
			return dumpErr
		}
		matched := findUINodes(nodes, sel)
		if len(matched) == 0 {
			return fmt.Errorf("no UI node matched the selector")
		}
		index := toolInt(opts.Args, "match_index", 0)
		if index < 0 || index >= len(matched) {
			return fmt.Errorf("match_index %d is out of range (%d matches)", index, len(matched))
		}
		target = matched[index]
		cx, cy := target.Bounds.center()
		if err := m.Input(opts.ProjectID, s.token, Input{Type: "tap", X: cx, Y: cy}); err != nil {
			return err
		}
		if err := sleepContext(callCtx, 120*time.Millisecond); err != nil {
			return err
		}
		return m.clearTextDevice(callCtx, s, info, serial)
	})
	if err != nil {
		return failOut("UI clear failed: %v", err)
	}
	cx, cy := target.Bounds.center()
	return okOut(fmt.Sprintf("Cleared text in UI node at (%d,%d): %s", cx, cy, formatUINode(target)))
}

func (m *Manager) uiWait(ctx context.Context, opts ToolOptions) ToolOutcome {
	sel, err := parseUISelector(opts.Args)
	if err != nil {
		return failOut("%v", err)
	}
	absent := toolBool(opts.Args, "absent", false)
	timeoutMS := toolInt(opts.Args, "timeout_ms", toolInt(opts.Args, "timeoutMs", 5000))
	if timeoutMS < 0 {
		timeoutMS = 0
	}
	if timeoutMS > 120000 {
		timeoutMS = 120000
	}
	intervalMS := toolInt(opts.Args, "interval_ms", 500)
	if intervalMS < 50 {
		intervalMS = 50
	}
	if intervalMS > 10000 {
		intervalMS = 10000
	}
	deadline := time.Now().Add(time.Duration(timeoutMS) * time.Millisecond)
	var lastCount int
	var lastNodes []UINode
	var lastErr error
	for {
		var nodes []UINode
		err := m.withToolDevice(opts.ProjectID, opts.ProjectPath, opts.RunID, func(callCtx context.Context, s *session, info sdkInfo, serial string) error {
			var dumpErr error
			nodes, _, dumpErr = m.dumpHierarchy(callCtx, info, serial)
			return dumpErr
		})
		if err == nil {
			matched := findUINodes(nodes, sel)
			lastCount = len(matched)
			lastNodes = matched
			lastErr = nil
			conditionMet := lastCount > 0
			if absent {
				conditionMet = lastCount == 0
			}
			if conditionMet {
				if absent {
					return okOut(fmt.Sprintf("UI condition met: no matching UI node present (checked %d nodes).", len(nodes)))
				}
				return okOut(fmt.Sprintf("UI condition met: %d matching UI node(s) found:\n%s", len(lastNodes), formatUINodeList(lastNodes, toolInt(opts.Args, "max_results", 10))))
			}
		} else {
			lastErr = err
		}
		if !time.Now().Before(deadline) {
			break
		}
		wait := time.Duration(intervalMS) * time.Millisecond
		if remaining := time.Until(deadline); remaining < wait {
			wait = remaining
		}
		if err := sleepContext(ctx, wait); err != nil {
			return failOut("UI wait interrupted: %v", err)
		}
	}
	condition := "UI node present"
	if absent {
		condition = "UI node absent"
	}
	if lastErr != nil {
		return failOut("UI wait timed out after %dms (%s): %v", timeoutMS, condition, lastErr)
	}
	if absent {
		return failOut("UI wait timed out after %dms: %d node(s) still matched the selector", timeoutMS, lastCount)
	}
	return failOut("UI wait timed out after %dms: no UI node matched the selector", timeoutMS)
}

func (m *Manager) uiAssert(ctx context.Context, opts ToolOptions) ToolOutcome {
	sel, err := parseUISelector(opts.Args)
	if err != nil {
		return failOut("%v", err)
	}
	exist := toolBool(opts.Args, "exists", !toolBool(opts.Args, "absent", false))
	timeoutMS := toolInt(opts.Args, "timeout_ms", toolInt(opts.Args, "timeoutMs", 2000))
	if timeoutMS < 0 {
		timeoutMS = 0
	}
	if timeoutMS > 60000 {
		timeoutMS = 60000
	}
	deadline := time.Now().Add(time.Duration(timeoutMS) * time.Millisecond)
	var lastMatched []UINode
	var lastErr error
	var inspected int
	for {
		err := m.withToolDevice(opts.ProjectID, opts.ProjectPath, opts.RunID, func(callCtx context.Context, s *session, info sdkInfo, serial string) error {
			nodes, _, dumpErr := m.dumpHierarchy(callCtx, info, serial)
			if dumpErr != nil {
				return dumpErr
			}
			inspected = len(nodes)
			lastMatched = findUINodes(nodes, sel)
			return nil
		})
		if err == nil {
			lastErr = nil
			passed := len(lastMatched) > 0
			if !exist {
				passed = len(lastMatched) == 0
			}
			if passed {
				if exist {
					return okOut(fmt.Sprintf("Assertion passed: UI node present (%d match(es)):\n%s", len(lastMatched), formatUINodeList(lastMatched, toolInt(opts.Args, "max_results", 5))))
				}
				return okOut(fmt.Sprintf("Assertion passed: UI node absent (checked %d nodes).", inspected))
			}
		} else {
			lastErr = err
		}
		if !time.Now().Before(deadline) {
			break
		}
		wait := 400 * time.Millisecond
		if remaining := time.Until(deadline); remaining < wait {
			wait = remaining
		}
		if err := sleepContext(ctx, wait); err != nil {
			return failOut("UI assertion interrupted: %v", err)
		}
	}
	if lastErr != nil {
		return failOut("Assertion failed: cannot inspect UI hierarchy: %v", lastErr)
	}
	if exist {
		return failOut("Assertion failed: expected a matching UI node within %dms, but none was found (%d nodes inspected).", timeoutMS, inspected)
	}
	return failOut("Assertion failed: expected no matching UI node, but found %d match(es):\n%s", len(lastMatched), formatUINodeList(lastMatched, 5))
}

func sleepContext(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return ctx.Err()
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}
