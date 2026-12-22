package browser

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// extendedToolNames lists every tool added by the extended browser surface.
var extendedToolNames = []string{
	"browser_restart", "browser_get_info", "browser_set_zoom",
	"browser_wait_for_load", "browser_open", "browser_go_to_url",
	"browser_get_url", "browser_get_title", "browser_get_history",
	"browser_move_mouse", "browser_drag_and_drop", "browser_scroll_to_element",
	"browser_key_combination", "browser_clear_input", "browser_focus", "browser_blur",
	"browser_get_page_text", "browser_get_page_html", "browser_get_accessibility_tree",
	"browser_find_element", "browser_get_element_info", "browser_get_element_attributes",
	"browser_get_links", "browser_get_images", "browser_get_tables",
	"browser_get_metadata", "browser_extract_data", "browser_extract_structured_data",
	"browser_get_search_results", "browser_extract_search_links",
	"browser_next_results_page", "browser_prev_results_page", "browser_open_search_result",
	"browser_check_checkbox", "browser_uncheck_checkbox", "browser_select_radio",
	"browser_download_file", "browser_get_downloads", "browser_wait_for_download",
	"browser_print_page", "browser_save_page", "browser_screenshot_full_page",
	"browser_get_visible_elements", "browser_inspect_visual_layout", "browser_compare_screenshots",
	"browser_new_tab", "browser_close_tab", "browser_switch_tab", "browser_list_tabs",
	"browser_duplicate_tab", "browser_new_window", "browser_close_window", "browser_get_active_tab",
	"browser_save_session", "browser_restore_session", "browser_clear_session",
	"browser_get_cookies", "browser_set_cookie", "browser_clear_cookies",
	"browser_get_local_storage", "browser_get_session_storage",
	"browser_wait_for_element", "browser_wait_for_text", "browser_wait_for_navigation",
	"browser_wait_for_popup", "browser_accept_dialog", "browser_dismiss_dialog",
	"browser_get_console_logs", "browser_get_page_errors", "browser_get_network_requests",
	"browser_get_page_performance", "browser_evaluate_readonly",
}

func TestExtendedToolRegistration(t *testing.T) {
	names := ToolNames()
	seen := map[string]bool{}
	for _, name := range names {
		if seen[name] {
			t.Fatalf("duplicate tool name registered: %s", name)
		}
		seen[name] = true
	}
	if len(names) != 144 {
		t.Fatalf("expected 144 browser tools, got %d", len(names))
	}
	for _, name := range extendedToolNames {
		if !seen[name] {
			t.Errorf("extended tool %s is not registered", name)
		}
		if !IsTool(name) {
			t.Errorf("IsTool(%s) = false", name)
		}
	}
	if len(extendedToolNames) != 72 {
		t.Fatalf("expected 72 extended names in test list, got %d", len(extendedToolNames))
	}
}

func TestExtendedUnknownToolRejected(t *testing.T) {
	m, _, _, _ := newTestBrowser(t)
	if err := callToolErr(t, m, ToolOptions{}, "browser_definitely_not_a_tool", nil); err == nil {
		t.Fatalf("expected unknown tool error")
	}
}

func TestExtendedManagementAndNavigation(t *testing.T) {
	m, _, project, _ := newTestBrowser(t)
	server := fixtureServer()
	defer server.Close()
	confirm := &confirmRecorder{}
	opts := ToolOptions{ProjectRoot: project, Confirm: confirm.Confirm}

	// browser_get_info works before launch (like browser_status) and must not
	// auto-start the browser.
	info := callTool(t, m, opts, "browser_get_info", nil)
	if _, ok := info["running"]; !ok {
		t.Fatalf("browser_get_info missing running: %#v", info)
	}
	if _, ok := info["zoom"]; !ok {
		t.Fatalf("browser_get_info missing zoom: %#v", info)
	}

	zoom := callTool(t, m, opts, "browser_set_zoom", map[string]any{"zoom": 1.5})
	if toFloat(zoom["zoom"]) != 1.5 {
		t.Fatalf("set_zoom failed: %#v", zoom)
	}
	info2 := callTool(t, m, opts, "browser_get_info", nil)
	if info2["running"] != true {
		t.Fatalf("browser should be running after set_zoom: %#v", info2)
	}
	if toFloat(info2["zoom"]) != 1.5 {
		t.Fatalf("zoom not persisted in status: %#v", info2)
	}
	if err := callToolErr(t, m, opts, "browser_set_zoom", map[string]any{"zoom": 99}); err == nil {
		t.Fatalf("expected zoom range error")
	}

	opened := callTool(t, m, opts, "browser_open", map[string]any{"url": server.URL + "/index.html"})
	if !strings.Contains(strings.TrimSpace(opened["url"].(string)), "/index.html") {
		t.Fatalf("browser_open did not navigate: %#v", opened)
	}
	gotURL := callTool(t, m, opts, "browser_get_url", nil)
	if !strings.Contains(gotURL["url"].(string), "/index.html") {
		t.Fatalf("get_url wrong: %#v", gotURL)
	}
	gotTitle := callTool(t, m, opts, "browser_get_title", nil)
	if gotTitle["title"] != "Fixture Home" {
		t.Fatalf("get_title wrong: %#v", gotTitle)
	}
	history := callTool(t, m, opts, "browser_get_history", nil)
	if int(toFloat(history["count"])) < 1 {
		t.Fatalf("get_history empty: %#v", history)
	}
	loaded := callTool(t, m, opts, "browser_wait_for_load", map[string]any{"timeout_ms": 10000})
	if loaded["matched"] != true {
		t.Fatalf("wait_for_load failed: %#v", loaded)
	}

	restarted := callTool(t, m, opts, "browser_restart", nil)
	if restarted["restarted"] != true || restarted["running"] != true {
		t.Fatalf("restart failed: %#v", restarted)
	}
	afterRestart := callTool(t, m, opts, "browser_get_url", nil)
	if afterRestart["url"] == "" {
		t.Fatalf("no active tab after restart: %#v", afterRestart)
	}
}

func TestExtendedInputAndReading(t *testing.T) {
	m, _, project, _ := newTestBrowser(t)
	server := fixtureServer()
	defer server.Close()
	confirm := &confirmRecorder{}
	opts := ToolOptions{ProjectRoot: project, Confirm: confirm.Confirm}
	callTool(t, m, opts, "browser_navigate", map[string]any{"url": server.URL + "/index.html"})

	text := callTool(t, m, opts, "browser_get_page_text", map[string]any{"selector": "main"})
	if !strings.Contains(text["text"].(string), "fixture paragraph") {
		t.Fatalf("get_page_text wrong: %#v", text)
	}
	html := callTool(t, m, opts, "browser_get_page_html", nil)
	if !strings.Contains(html["html"].(string), "<html") {
		t.Fatalf("get_page_html wrong: %#v", html)
	}
	ax := callTool(t, m, opts, "browser_get_accessibility_tree", nil)
	nodes, _ := ax["nodes"].([]any)
	if len(nodes) == 0 {
		t.Fatalf("accessibility tree empty: %#v", ax)
	}
	found := false
	for _, raw := range nodes {
		node, _ := raw.(map[string]any)
		if node == nil {
			continue
		}
		if strings.Contains(strings.ToLower(node["role"].(string)), "heading") || strings.Contains(strings.ToLower(node["name"].(string)), "fixture") {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("accessibility tree missing expected node: %#v", ax)
	}
	findEl := callTool(t, m, opts, "browser_find_element", map[string]any{"selector": "#alert-btn"})
	if findEl["found"] != true {
		t.Fatalf("find_element failed: %#v", findEl)
	}
	elemInfo := callTool(t, m, opts, "browser_get_element_info", map[string]any{"selector": "#alert-btn"})
	if elemInfo["meta"] == nil {
		t.Fatalf("get_element_info missing meta: %#v", elemInfo)
	}
	attrs := callTool(t, m, opts, "browser_get_element_attributes", map[string]any{"selector": "#alert-btn"})
	if attrs["tag"] != "button" {
		t.Fatalf("get_element_attributes wrong: %#v", attrs)
	}
	links := callTool(t, m, opts, "browser_get_links", nil)
	linkList, _ := links["links"].([]any)
	if len(linkList) == 0 {
		t.Fatalf("get_links empty: %#v", links)
	}
	visible := callTool(t, m, opts, "browser_get_visible_elements", nil)
	if int(toFloat(visible["returned"])) == 0 {
		t.Fatalf("get_visible_elements empty: %#v", visible)
	}
	layout := callTool(t, m, opts, "browser_inspect_visual_layout", nil)
	if layout["viewport"] == nil || layout["layout"] == nil {
		t.Fatalf("inspect_visual_layout incomplete: %#v", layout)
	}

	scrolled := callTool(t, m, opts, "browser_scroll_to_element", map[string]any{"selector": "#submit-btn"})
	if scrolled["scrolledTo"] != true {
		t.Fatalf("scroll_to_element failed: %#v", scrolled)
	}
	focused := callTool(t, m, opts, "browser_focus", map[string]any{"selector": "#name"})
	if focused["focused"] != true {
		t.Fatalf("focus failed: %#v", focused)
	}
	blurred := callTool(t, m, opts, "browser_blur", map[string]any{"selector": "#name"})
	if blurred["blurred"] != true {
		t.Fatalf("blur failed: %#v", blurred)
	}
	typed := callTool(t, m, opts, "browser_type", map[string]any{"selector": "#name", "text": "Ada Lovelace"})
	if typed["typed"] != true {
		t.Fatalf("type failed: %#v", typed)
	}
	cleared := callTool(t, m, opts, "browser_clear_input", map[string]any{"selector": "#name"})
	if cleared["cleared"] != true {
		t.Fatalf("clear_input failed: %#v", cleared)
	}
	verify := callTool(t, m, opts, "browser_evaluate_readonly", map[string]any{"expression": "document.querySelector('#name').value"})
	if verify["readonly"] != true || verify["result"] != "" {
		t.Fatalf("clear_input did not empty field: %#v", verify)
	}
	combo := callTool(t, m, opts, "browser_key_combination", map[string]any{"key": "Tab"})
	if combo["pressed"] != true {
		t.Fatalf("key_combination failed: %#v", combo)
	}
	moved := callTool(t, m, opts, "browser_move_mouse", map[string]any{"x": 10, "y": 10})
	if moved["moved"] != true {
		t.Fatalf("move_mouse failed: %#v", moved)
	}
	dragged := callTool(t, m, opts, "browser_drag_and_drop", map[string]any{"from_selector": "#alert-btn", "to_selector": "#delayed-btn", "steps": 4})
	if dragged["dragged"] != true {
		t.Fatalf("drag_and_drop failed: %#v", dragged)
	}
}

func TestExtendedReadOnlyEvaluateRejectsMutations(t *testing.T) {
	m, _, project, _ := newTestBrowser(t)
	server := fixtureServer()
	defer server.Close()
	opts := ToolOptions{ProjectRoot: project}
	callTool(t, m, opts, "browser_navigate", map[string]any{"url": server.URL + "/index.html"})

	ok := callTool(t, m, opts, "browser_evaluate_readonly", map[string]any{"expression": "document.title"})
	if ok["result"] != "Fixture Home" {
		t.Fatalf("readonly evaluate wrong: %#v", ok)
	}
	for _, expr := range []string{
		"document.title = 'x'",
		"document.body.click()",
		"localStorage.setItem('a','b')",
		"fetch('/api/ping')",
		"location.href = '/page2.html'",
		"window.open('/page2.html')",
		"document.cookie",
	} {
		if err := callToolErr(t, m, opts, "browser_evaluate_readonly", map[string]any{"expression": expr}); err == nil {
			t.Errorf("expected mutation rejection for %q", expr)
		}
	}
}

func TestExtendedWidgetsReading(t *testing.T) {
	m, _, project, _ := newTestBrowser(t)
	server := fixtureServer()
	defer server.Close()
	confirm := &confirmRecorder{}
	opts := ToolOptions{ProjectRoot: project, Confirm: confirm.Confirm}
	callTool(t, m, opts, "browser_navigate", map[string]any{"url": server.URL + "/widgets.html"})

	images := callTool(t, m, opts, "browser_get_images", nil)
	imgList, _ := images["images"].([]any)
	if len(imgList) == 0 {
		t.Fatalf("get_images empty: %#v", images)
	}
	tables := callTool(t, m, opts, "browser_get_tables", nil)
	tableList, _ := tables["tables"].([]any)
	if len(tableList) == 0 {
		t.Fatalf("get_tables empty: %#v", tables)
	}
	data := callTool(t, m, opts, "browser_extract_data", nil)
	if data["title"] != "Widgets" {
		t.Fatalf("extract_data title wrong: %#v", data)
	}
	structured := callTool(t, m, opts, "browser_extract_structured_data", nil)
	jsonLd, _ := structured["jsonLd"].([]any)
	if len(jsonLd) == 0 {
		t.Fatalf("extract_structured_data missing jsonLd: %#v", structured)
	}
	metadata := callTool(t, m, opts, "browser_get_metadata", nil)
	if metadata["title"] != "Widgets" {
		t.Fatalf("get_metadata wrong: %#v", metadata)
	}
	radio := callTool(t, m, opts, "browser_select_radio", map[string]any{"name": "size", "value": "m"})
	if radio["checked"] != true || radio["value"] != "m" {
		t.Fatalf("select_radio failed: %#v", radio)
	}
	radioTarget := callTool(t, m, opts, "browser_select_radio", map[string]any{"selector": "input[value='l']"})
	if radioTarget["checked"] != true {
		t.Fatalf("select_radio by target failed: %#v", radioTarget)
	}
}

func TestExtendedCheckbox(t *testing.T) {
	m, _, project, _ := newTestBrowser(t)
	server := fixtureServer()
	defer server.Close()
	confirm := &confirmRecorder{}
	opts := ToolOptions{ProjectRoot: project, Confirm: confirm.Confirm}
	callTool(t, m, opts, "browser_navigate", map[string]any{"url": server.URL + "/index.html"})

	checked := callTool(t, m, opts, "browser_check_checkbox", map[string]any{"selector": "#subscribe"})
	if checked["checked"] != true || checked["action"] != "check" {
		t.Fatalf("check_checkbox failed: %#v", checked)
	}
	state := callTool(t, m, opts, "browser_evaluate_readonly", map[string]any{"expression": "document.querySelector('#subscribe').checked"})
	if state["result"] != true {
		t.Fatalf("checkbox not checked: %#v", state)
	}
	unchecked := callTool(t, m, opts, "browser_uncheck_checkbox", map[string]any{"selector": "#subscribe"})
	if unchecked["checked"] != false || unchecked["action"] != "uncheck" {
		t.Fatalf("uncheck_checkbox failed: %#v", unchecked)
	}
	if err := callToolErr(t, m, opts, "browser_check_checkbox", map[string]any{"selector": "#name"}); err == nil {
		t.Fatalf("expected error checking a non-checkbox")
	}
}

func TestExtendedSearchAliasErrorPaths(t *testing.T) {
	m, _, project, _ := newTestBrowser(t)
	server := fixtureServer()
	defer server.Close()
	confirm := &confirmRecorder{}
	opts := ToolOptions{ProjectRoot: project, Confirm: confirm.Confirm}
	callTool(t, m, opts, "browser_navigate", map[string]any{"url": server.URL + "/index.html"})

	// Explicit URL open works without a prior search.
	opened := callTool(t, m, opts, "browser_open_search_result", map[string]any{"url": server.URL + "/page2.html"})
	if opened["opened"] != true {
		t.Fatalf("open_search_result failed: %#v", opened)
	}
	// Pagination without an active search must error cleanly.
	if err := callToolErr(t, m, opts, "browser_next_results_page", nil); err == nil {
		t.Fatalf("expected next_results_page error without a search")
	}
	if err := callToolErr(t, m, opts, "browser_prev_results_page", nil); err == nil {
		t.Fatalf("expected prev_results_page error without a search")
	}
	// Extract links without a query on a non-search page must error.
	if err := callToolErr(t, m, opts, "browser_extract_search_links", nil); err == nil {
		t.Fatalf("expected extract_search_links error without a search")
	}
}

func TestExtendedFilesVisual(t *testing.T) {
	m, _, project, downloads := newTestBrowser(t)
	server := fixtureServer()
	defer server.Close()
	confirm := &confirmRecorder{}
	opts := ToolOptions{ProjectRoot: project, Confirm: confirm.Confirm}
	callTool(t, m, opts, "browser_navigate", map[string]any{"url": server.URL + "/index.html"})

	dl := callTool(t, m, opts, "browser_download_file", map[string]any{"url": server.URL + "/files/report.txt", "path": downloads, "filename": "ext-report.txt"})
	if dl["downloaded"] != true {
		t.Fatalf("download_file failed: %#v", dl)
	}
	if _, err := os.Stat(filepath.Join(downloads, "ext-report.txt")); err != nil {
		t.Fatalf("downloaded file missing: %v", err)
	}
	list := callTool(t, m, opts, "browser_get_downloads", nil)
	if int(toFloat(list["total"])) < 1 {
		t.Fatalf("get_downloads empty: %#v", list)
	}
	waited := callTool(t, m, opts, "browser_wait_for_download", map[string]any{"url_contains": "report.txt", "timeout_ms": 5000})
	if waited["matched"] != true {
		t.Fatalf("wait_for_download failed: %#v", waited)
	}

	printed := callTool(t, m, opts, "browser_print_page", map[string]any{"path": "prints/page.pdf"})
	if printed["saved"] != true {
		t.Fatalf("print_page failed: %#v", printed)
	}
	pdfData, err := os.ReadFile(filepath.Join(project, "prints", "page.pdf"))
	if err != nil || !strings.HasPrefix(string(pdfData), "%PDF") {
		t.Fatalf("printed PDF invalid (%v): %q", err, firstN(pdfData, 8))
	}

	saved := callTool(t, m, opts, "browser_save_page", map[string]any{"path": "saves/page.html"})
	if saved["saved"] != true {
		t.Fatalf("save_page failed: %#v", saved)
	}
	htmlData, err := os.ReadFile(filepath.Join(project, "saves", "page.html"))
	if err != nil || !strings.Contains(string(htmlData), "Fixture Landing") {
		t.Fatalf("saved HTML invalid (%v)", err)
	}

	shot1, err := m.ExecuteTool(context.Background(), "browser_screenshot_full_page", map[string]any{"path": "shots/full1.png"}, opts)
	if err != nil || !strings.Contains(shot1.(string), "@@KS_MEDIA@@") {
		t.Fatalf("screenshot_full_page failed: %v %v", err, shot1)
	}
	callTool(t, m, opts, "browser_navigate", map[string]any{"url": server.URL + "/page2.html"})
	shot2, err := m.ExecuteTool(context.Background(), "browser_screenshot", map[string]any{"path": "shots/page2.png"}, opts)
	if err != nil {
		t.Fatalf("second screenshot failed: %v", err)
	}
	_ = shot2
	same := callTool(t, m, opts, "browser_compare_screenshots", map[string]any{"path_a": "shots/full1.png", "path_b": "shots/full1.png"})
	if same["identical"] != true {
		t.Fatalf("compare identical failed: %#v", same)
	}
	diff := callTool(t, m, opts, "browser_compare_screenshots", map[string]any{"before": "shots/full1.png", "after": "shots/page2.png"})
	if diff["identical"] == true {
		t.Fatalf("compare different pages reported identical: %#v", diff)
	}
	if toFloat(diff["percentChanged"]) <= 0 {
		t.Fatalf("compare reported no changed pixels: %#v", diff)
	}
}

func firstN(data []byte, n int) string {
	if len(data) > n {
		return string(data[:n])
	}
	return string(data)
}

func TestExtendedTabsWindows(t *testing.T) {
	m, _, project, _ := newTestBrowser(t)
	server := fixtureServer()
	defer server.Close()
	confirm := &confirmRecorder{}
	opts := ToolOptions{ProjectRoot: project, Confirm: confirm.Confirm}
	callTool(t, m, opts, "browser_navigate", map[string]any{"url": server.URL + "/index.html"})

	newTab := callTool(t, m, opts, "browser_new_tab", map[string]any{"url": server.URL + "/page2.html"})
	newTabID := fmt.Sprint(newTab["tab"].(map[string]any)["id"])
	list := callTool(t, m, opts, "browser_list_tabs", nil)
	if int(toFloat(list["count"])) != 2 {
		t.Fatalf("list_tabs expected 2: %#v", list)
	}
	switched := callTool(t, m, opts, "browser_switch_tab", map[string]any{"index": 1})
	if switched["switched"] != true {
		t.Fatalf("switch_tab failed: %#v", switched)
	}
	active := callTool(t, m, opts, "browser_get_active_tab", nil)
	if active["activeTabId"] == "" {
		t.Fatalf("get_active_tab empty: %#v", active)
	}
	dup := callTool(t, m, opts, "browser_duplicate_tab", nil)
	if dup["duplicated"] != true {
		t.Fatalf("duplicate_tab failed: %#v", dup)
	}
	win := callTool(t, m, opts, "browser_new_window", map[string]any{"url": server.URL + "/index.html"})
	if win["window"] != true {
		t.Fatalf("new_window failed: %#v", win)
	}
	closedWindow := callTool(t, m, opts, "browser_close_window", map[string]any{"tab_id": fmt.Sprint(win["tab"].(map[string]any)["id"])})
	if closedWindow["closed"] != true {
		t.Fatalf("close_window failed: %#v", closedWindow)
	}
	closed := callTool(t, m, opts, "browser_close_tab", map[string]any{"tab_id": newTabID})
	if closed["closed"] != true {
		t.Fatalf("close_tab failed: %#v", closed)
	}
}

func TestExtendedSessionsStorage(t *testing.T) {
	m, _, project, _ := newTestBrowser(t)
	server := fixtureServer()
	defer server.Close()
	confirm := &confirmRecorder{}
	opts := ToolOptions{ProjectRoot: project, Confirm: confirm.Confirm}
	callTool(t, m, opts, "browser_navigate", map[string]any{"url": server.URL + "/index.html"})

	set := callTool(t, m, opts, "browser_set_cookie", map[string]any{"name": "ext_cookie", "value": "super-secret-value", "url": server.URL, "days": 1})
	if int(toFloat(set["setCount"])) != 1 {
		t.Fatalf("set_cookie failed: %#v", set)
	}
	if strings.Contains(fmt.Sprint(set), "super-secret-value") {
		t.Fatalf("set_cookie leaked value: %#v", set)
	}
	got := callTool(t, m, opts, "browser_get_cookies", map[string]any{"url": server.URL})
	if int(toFloat(got["returned"])) < 1 || strings.Contains(fmt.Sprint(got), "super-secret-value") {
		t.Fatalf("get_cookies masking failed: %#v", got)
	}
	callTool(t, m, opts, "browser_storage_set", map[string]any{"type": "local", "items": map[string]any{"ext_pref": "blue"}})
	local := callTool(t, m, opts, "browser_get_local_storage", nil)
	if !strings.Contains(fmt.Sprint(local), "blue") {
		t.Fatalf("get_local_storage failed: %#v", local)
	}
	session := callTool(t, m, opts, "browser_get_session_storage", nil)
	if _, ok := session["sessionCount"]; !ok {
		t.Fatalf("get_session_storage failed: %#v", session)
	}

	saved := callTool(t, m, opts, "browser_save_session", map[string]any{"name": "ext-session"})
	if saved["saved"] != true {
		t.Fatalf("save_session failed: %#v", saved)
	}
	sessionPath := fmt.Sprint(saved["path"])
	restored := callTool(t, m, opts, "browser_restore_session", map[string]any{"name": "ext-session"})
	if restored["restored"] != true {
		t.Fatalf("restore_session failed: %#v", restored)
	}
	confirm.mu.Lock()
	var sawDelete bool
	confirm.answer = func(p UserPrompt) bool {
		if p.Header == "Confirm deleting saved session" {
			sawDelete = true
		}
		return true
	}
	confirm.mu.Unlock()
	cleared := callTool(t, m, opts, "browser_clear_session", map[string]any{"name": "ext-session"})
	if cleared["cleared"] != true || !sawDelete {
		t.Fatalf("clear_session failed: %#v", cleared)
	}
	if _, err := os.Stat(sessionPath); !os.IsNotExist(err) {
		t.Fatalf("session file still exists after clear: %v", err)
	}
}

func TestExtendedWaitsEvents(t *testing.T) {
	m, _, project, _ := newTestBrowser(t)
	server := fixtureServer()
	defer server.Close()
	confirm := &confirmRecorder{}
	opts := ToolOptions{ProjectRoot: project, Confirm: confirm.Confirm}
	callTool(t, m, opts, "browser_navigate", map[string]any{"url": server.URL + "/index.html"})

	elem := callTool(t, m, opts, "browser_wait_for_element", map[string]any{"selector": "#alert-btn", "timeout_ms": 5000})
	if elem["matched"] != true {
		t.Fatalf("wait_for_element failed: %#v", elem)
	}
	text := callTool(t, m, opts, "browser_wait_for_text", map[string]any{"text": "Fixture Landing", "timeout_ms": 5000})
	if text["matched"] != true {
		t.Fatalf("wait_for_text failed: %#v", text)
	}
	nav := callTool(t, m, opts, "browser_wait_for_navigation", map[string]any{"url_contains": "index.html", "timeout_ms": 5000})
	if nav["matched"] != true {
		t.Fatalf("wait_for_navigation failed: %#v", nav)
	}

	console := callTool(t, m, opts, "browser_get_console_logs", nil)
	entries, _ := console["entries"].([]any)
	if len(entries) == 0 {
		t.Fatalf("get_console_logs empty: %#v", console)
	}
	errs := callTool(t, m, opts, "browser_get_page_errors", nil)
	if _, ok := errs["total"]; !ok {
		t.Fatalf("get_page_errors failed: %#v", errs)
	}
	net := callTool(t, m, opts, "browser_get_network_requests", nil)
	if _, ok := net["total"]; !ok {
		t.Fatalf("get_network_requests failed: %#v", net)
	}
	perf := callTool(t, m, opts, "browser_get_page_performance", nil)
	if perf["metrics"] == nil {
		t.Fatalf("get_page_performance failed: %#v", perf)
	}

	// Dialog accept/dismiss via an asynchronously triggered alert. The alert
	// blocks the renderer main thread, so we must not evaluate page JS (or read
	// page state) while it is open; instead we retry the handle tool, which is
	// a cheap no-op until the dialog actually appears.
	triggerDialog := func() {
		go func() {
			time.Sleep(150 * time.Millisecond)
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			_, _ = m.ExecuteTool(ctx, "browser_evaluate", map[string]any{"expression": "setTimeout(() => document.getElementById('alert-btn').click(), 0)"}, opts)
		}()
	}
	waitForHandled := func(name string) map[string]any {
		deadline := time.Now().Add(20 * time.Second)
		for time.Now().Before(deadline) {
			res := callTool(t, m, opts, name, nil)
			if res["handled"] == true {
				return res
			}
			time.Sleep(100 * time.Millisecond)
		}
		t.Fatalf("%s never handled a dialog", name)
		return nil
	}
	triggerDialog()
	accepted := waitForHandled("browser_accept_dialog")
	if accepted["accept"] != true {
		t.Fatalf("accept_dialog failed: %#v", accepted)
	}
	triggerDialog()
	dismissed := waitForHandled("browser_dismiss_dialog")
	if dismissed["accept"] != false {
		t.Fatalf("dismiss_dialog failed: %#v", dismissed)
	}

	// Popup wait last: it opens and activates a new tab.
	go func() {
		time.Sleep(200 * time.Millisecond)
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_, _ = m.ExecuteTool(ctx, "browser_tab_new", map[string]any{"url": "about:blank"}, opts)
	}()
	popup := callTool(t, m, opts, "browser_wait_for_popup", map[string]any{"timeout_ms": 8000})
	if popup["popup"] != true {
		t.Fatalf("wait_for_popup failed: %#v", popup)
	}
}
