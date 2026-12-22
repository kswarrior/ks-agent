package browser

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"time"

	"ks-agent/internal/media"
)

// ToolOptions carries per-run context into browser tools.
type ToolOptions struct {
	// ProjectRoot is the active project directory. It is the only writable
	// project location for screenshots and downloads and the only file:// root.
	ProjectRoot string
	// Confirm asks the user to approve a consequential action. It returns
	// true only when the user explicitly confirmed.
	Confirm func(ctx context.Context, prompt UserPrompt) (bool, error)
	// Vision performs multimodal analysis through the current run model.
	Vision media.VisionModel
	// TextComplete performs a text-only completion through the current run model.
	TextComplete func(ctx context.Context, system, user string) (string, error)
}

// UserPrompt describes a confirmation card shown to the user.
type UserPrompt struct {
	Header            string
	Question          string
	Options           []string
	AllowCustom       bool
	CustomPlaceholder string
}

var toolNames = []string{
	"browser_launch",
	"browser_close",
	"browser_status",
	"browser_install",
	"browser_navigate",
	"browser_back",
	"browser_forward",
	"browser_reload",
	"browser_stop",
	"browser_scroll",
	"browser_wait",
	"browser_wait_for",
	"browser_search",
	"browser_search_google",
	"browser_search_bing",
	"browser_search_duckduckgo",
	"browser_search_next",
	"browser_search_prev",
	"browser_open_result",
	"browser_snapshot",
	"browser_click",
	"browser_double_click",
	"browser_right_click",
	"browser_hover",
	"browser_mouse_move",
	"browser_drag",
	"browser_type",
	"browser_press_key",
	"browser_select_option",
	"browser_fill_form",
	"browser_submit_form",
	"browser_upload_file",
	"browser_download",
	"browser_downloads",
	"browser_read_page",
	"browser_summarize_page",
	"browser_get_text",
	"browser_get_html",
	"browser_get_dom",
	"browser_query",
	"browser_get_attributes",
	"browser_get_page_info",
	"browser_find_text",
	"browser_evaluate",
	"browser_screenshot",
	"browser_screenshot_element",
	"browser_analyze_screenshot",
	"browser_tabs",
	"browser_tab_new",
	"browser_tab_switch",
	"browser_tab_close",
	"browser_window_new",
	"browser_window_resize",
	"browser_cookies_get",
	"browser_cookies_set",
	"browser_cookies_clear",
	"browser_storage_get",
	"browser_storage_set",
	"browser_session_save",
	"browser_session_restore",
	"browser_clear_data",
	"browser_console",
	"browser_errors",
	"browser_network",
	"browser_dialogs",
	"browser_handle_dialog",
	"browser_verification_status",
	"browser_verification_resume",
	"browser_set_viewport",
	"browser_set_user_agent",
	"browser_emulate_media",
	"browser_performance",
	// Extended surface (management, navigation, input, reading, search
	// aliases, forms, files/visual, tabs/windows, sessions, waits/events).
	"browser_restart",
	"browser_get_info",
	"browser_set_zoom",
	"browser_wait_for_load",
	"browser_open",
	"browser_go_to_url",
	"browser_get_url",
	"browser_get_title",
	"browser_get_history",
	"browser_move_mouse",
	"browser_drag_and_drop",
	"browser_scroll_to_element",
	"browser_key_combination",
	"browser_clear_input",
	"browser_focus",
	"browser_blur",
	"browser_get_page_text",
	"browser_get_page_html",
	"browser_get_accessibility_tree",
	"browser_find_element",
	"browser_get_element_info",
	"browser_get_element_attributes",
	"browser_get_links",
	"browser_get_images",
	"browser_get_tables",
	"browser_get_metadata",
	"browser_extract_data",
	"browser_extract_structured_data",
	"browser_get_search_results",
	"browser_extract_search_links",
	"browser_next_results_page",
	"browser_prev_results_page",
	"browser_open_search_result",
	"browser_check_checkbox",
	"browser_uncheck_checkbox",
	"browser_select_radio",
	"browser_download_file",
	"browser_get_downloads",
	"browser_wait_for_download",
	"browser_print_page",
	"browser_save_page",
	"browser_screenshot_full_page",
	"browser_get_visible_elements",
	"browser_inspect_visual_layout",
	"browser_compare_screenshots",
	"browser_new_tab",
	"browser_close_tab",
	"browser_switch_tab",
	"browser_list_tabs",
	"browser_duplicate_tab",
	"browser_new_window",
	"browser_close_window",
	"browser_get_active_tab",
	"browser_save_session",
	"browser_restore_session",
	"browser_clear_session",
	"browser_get_cookies",
	"browser_set_cookie",
	"browser_clear_cookies",
	"browser_get_local_storage",
	"browser_get_session_storage",
	"browser_wait_for_element",
	"browser_wait_for_text",
	"browser_wait_for_navigation",
	"browser_wait_for_popup",
	"browser_accept_dialog",
	"browser_dismiss_dialog",
	"browser_get_console_logs",
	"browser_get_page_errors",
	"browser_get_network_requests",
	"browser_get_page_performance",
	"browser_evaluate_readonly",
}

// ToolNames returns all browser tool names in definition order.
func ToolNames() []string {
	return append([]string(nil), toolNames...)
}

// IsTool reports whether name is handled by this package.
func IsTool(name string) bool {
	if !strings.HasPrefix(name, "browser_") {
		return false
	}
	for _, entry := range toolNames {
		if entry == name {
			return true
		}
	}
	return false
}

func requireConfirmation(ctx context.Context, opts ToolOptions, prompt UserPrompt) (bool, error) {
	if opts.Confirm == nil {
		return false, errors.New("this action requires explicit user confirmation, but interactive confirmation is unavailable in this context")
	}
	if len(prompt.Options) == 0 {
		prompt.Options = []string{"Confirm", "Cancel"}
	}
	if prompt.Header == "" {
		prompt.Header = "Confirm browser action"
	}
	return opts.Confirm(ctx, prompt)
}

// ExecuteTool dispatches one browser tool call and returns a structured result.
// Every result is passed through secret redaction before it leaves the package.
func (m *Manager) ExecuteTool(ctx context.Context, name string, args map[string]any, opts ToolOptions) (any, error) {
	result, err := m.executeTool(ctx, name, args, opts)
	if err != nil {
		// Errors can embed page-controlled text (JS exception messages,
		// URLs); redact with the same rules as successful results.
		return nil, errors.New(redactSecrets(err.Error()))
	}
	return sanitizeToolResult(result), nil
}

func sanitizeToolResult(value any) any {
	if value == nil {
		return nil
	}
	if text, ok := value.(string); ok {
		return redactSecrets(text)
	}
	data, err := json.Marshal(value)
	if err != nil {
		return value
	}
	var decoded any
	if err := json.Unmarshal(data, &decoded); err != nil {
		return value
	}
	return redactValue(decoded)
}

func (m *Manager) executeTool(ctx context.Context, name string, args map[string]any, opts ToolOptions) (any, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	// Global kill switch (KS_BROWSER_ENABLED=false): status/info stay
	// available so the model can explain why the browser is unavailable;
	// every other tool fails closed instead of launching Chromium.
	if m.cfg != nil && !m.cfg.BrowserEnabled && name != "browser_status" && name != "browser_get_info" {
		return nil, errors.New("browser tools are disabled on this server (KS_BROWSER_ENABLED=false)")
	}
	if root := strings.TrimSpace(opts.ProjectRoot); root != "" {
		m.mu.Lock()
		m.lastProjectRoot = root
		m.mu.Unlock()
	}
	if args == nil {
		args = map[string]any{}
	}
	switch name {
	case "browser_status", "browser_get_info":
		return m.toolStatus(ctx), nil
	case "browser_close":
		return m.toolClose(ctx), nil
	case "browser_install":
		return m.toolInstall(ctx, opts)
	case "browser_launch":
		return m.toolLaunch(ctx, args, opts)
	case "browser_restart":
		return m.toolRestart(ctx, args)
	}
	if err := m.ensureStarted(ctx); err != nil {
		return nil, err
	}
	m.touch()
	switch name {
	case "browser_tabs":
		return m.toolTabs(ctx, args, opts)
	case "browser_tab_new":
		return m.toolTabNew(ctx, args, opts)
	case "browser_tab_switch":
		return m.toolTabSwitch(ctx, args, opts)
	case "browser_tab_close":
		return m.toolTabClose(ctx, args, opts)
	case "browser_window_new":
		return m.toolWindowNew(ctx, args, opts)
	case "browser_window_resize":
		return m.toolWindowResize(ctx, args, opts)
	case "browser_cookies_get":
		return m.toolCookiesGet(ctx, args, opts)
	case "browser_cookies_set":
		return m.toolCookiesSet(ctx, args, opts)
	case "browser_cookies_clear":
		return m.toolCookiesClear(ctx, args, opts)
	case "browser_storage_get":
		return m.toolStorageGet(ctx, args, opts)
	case "browser_storage_set":
		return m.toolStorageSet(ctx, args, opts)
	case "browser_session_save":
		return m.toolSessionSave(ctx, args, opts)
	case "browser_session_restore":
		return m.toolSessionRestore(ctx, args, opts)
	case "browser_clear_data":
		return m.toolClearData(ctx, args, opts)
	case "browser_console":
		return m.toolConsole(ctx, args, opts)
	case "browser_errors":
		return m.toolErrors(ctx, args, opts)
	case "browser_network":
		return m.toolNetwork(ctx, args, opts)
	case "browser_dialogs":
		return m.toolDialogs(ctx, args, opts)
	case "browser_handle_dialog":
		return m.toolHandleDialog(ctx, args, opts)
	case "browser_verification_status":
		return m.toolVerificationStatus(ctx, args, opts)
	case "browser_verification_resume":
		return m.toolVerificationResume(ctx, args, opts)
	case "browser_set_viewport":
		return m.toolSetViewport(ctx, args, opts)
	case "browser_set_user_agent":
		return m.toolSetUserAgent(ctx, args, opts)
	case "browser_emulate_media":
		return m.toolEmulateMedia(ctx, args, opts)
	case "browser_performance":
		return m.toolPerformance(ctx, args, opts)
	case "browser_screenshot":
		return m.toolScreenshot(ctx, args, opts)
	case "browser_screenshot_element":
		return m.toolScreenshotElement(ctx, args, opts)
	case "browser_analyze_screenshot":
		return m.toolAnalyzeScreenshot(ctx, args, opts)
	case "browser_search", "browser_search_google", "browser_search_bing", "browser_search_duckduckgo":
		return m.toolSearch(ctx, name, args, opts)
	case "browser_search_next":
		return m.toolSearchNext(ctx, args, opts)
	case "browser_search_prev":
		return m.toolSearchPrev(ctx, args, opts)
	case "browser_open_result":
		return m.toolOpenResult(ctx, args, opts)
	case "browser_download":
		return m.toolDownload(ctx, args, opts)
	case "browser_downloads":
		return m.toolDownloads(ctx, args, opts)
	case "browser_upload_file":
		return m.toolUploadFile(ctx, args, opts)
	case "browser_summarize_page":
		return m.toolSummarizePage(ctx, args, opts)
	case "browser_get_dom":
		return m.toolGetDOM(ctx, args, opts)
	case "browser_find_text":
		return m.toolFindText(ctx, args, opts)
	case "browser_select_option":
		return m.toolSelectOption(ctx, args, opts)
	case "browser_fill_form":
		return m.toolFillForm(ctx, args, opts)
	case "browser_submit_form":
		return m.toolSubmitForm(ctx, args, opts)
	case "browser_click", "browser_double_click", "browser_right_click":
		return m.toolClick(ctx, name, args, opts)
	case "browser_hover":
		return m.toolHover(ctx, args, opts)
	case "browser_mouse_move":
		return m.toolMouseMove(ctx, args, opts)
	case "browser_drag":
		return m.toolDrag(ctx, args, opts)
	case "browser_type":
		return m.toolType(ctx, args, opts)
	case "browser_press_key":
		return m.toolPressKey(ctx, args, opts)
	case "browser_navigate":
		return m.toolNavigate(ctx, args, opts)
	case "browser_back":
		return m.toolGoBack(ctx, args, opts)
	case "browser_forward":
		return m.toolGoForward(ctx, args, opts)
	case "browser_reload":
		return m.toolReload(ctx, args, opts)
	case "browser_stop":
		return m.toolStop(ctx, args, opts)
	case "browser_scroll":
		return m.toolScroll(ctx, args, opts)
	case "browser_wait":
		return m.toolWait(ctx, args, opts)
	case "browser_wait_for":
		return m.toolWaitFor(ctx, args, opts)
	case "browser_snapshot":
		return m.toolSnapshot(ctx, args, opts)
	case "browser_read_page":
		return m.toolReadPage(ctx, args, opts)
	case "browser_get_text":
		return m.toolGetText(ctx, args, opts)
	case "browser_get_html":
		return m.toolGetHTML(ctx, args, opts)
	case "browser_query":
		return m.toolQuery(ctx, args, opts)
	case "browser_get_attributes":
		return m.toolGetAttributes(ctx, args, opts)
	case "browser_get_page_info":
		return m.toolPageInfo(ctx, args, opts)
	case "browser_evaluate":
		return m.toolEvaluate(ctx, args, opts)
	// Extended surface.
	case "browser_set_zoom":
		return m.toolSetZoom(ctx, args, opts)
	case "browser_wait_for_load":
		return m.toolWaitForLoad(ctx, args, opts)
	case "browser_open", "browser_go_to_url":
		return m.toolNavigate(ctx, args, opts)
	case "browser_get_url":
		return m.toolGetURL(ctx, args, opts)
	case "browser_get_title":
		return m.toolGetTitle(ctx, args, opts)
	case "browser_get_history":
		return m.toolGetHistory(ctx, args, opts)
	case "browser_move_mouse":
		return m.toolMouseMove(ctx, args, opts)
	case "browser_drag_and_drop":
		return m.toolDrag(ctx, args, opts)
	case "browser_scroll_to_element":
		return m.toolScrollToElement(ctx, args, opts)
	case "browser_key_combination":
		return m.toolKeyCombination(ctx, args, opts)
	case "browser_clear_input":
		return m.toolClearInput(ctx, args, opts)
	case "browser_focus":
		return m.toolFocus(ctx, args, opts)
	case "browser_blur":
		return m.toolBlur(ctx, args, opts)
	case "browser_get_page_text":
		return m.toolGetText(ctx, args, opts)
	case "browser_get_page_html":
		return m.toolGetHTML(ctx, args, opts)
	case "browser_get_accessibility_tree":
		return m.toolAccessibilityTree(ctx, args, opts)
	case "browser_find_element":
		return m.toolFindElement(ctx, args, opts)
	case "browser_get_element_info":
		return m.toolGetElementInfo(ctx, args, opts)
	case "browser_get_element_attributes":
		return m.toolGetAttributes(ctx, args, opts)
	case "browser_get_links":
		return m.toolGetLinks(ctx, args, opts)
	case "browser_get_images":
		return m.toolGetImages(ctx, args, opts)
	case "browser_get_tables":
		return m.toolGetTables(ctx, args, opts)
	case "browser_get_metadata":
		return m.toolGetMetadata(ctx, args, opts)
	case "browser_extract_data":
		return m.toolExtractData(ctx, args, opts)
	case "browser_extract_structured_data":
		return m.toolExtractStructuredData(ctx, args, opts)
	case "browser_get_search_results":
		return m.toolGetSearchResults(ctx, args, opts)
	case "browser_extract_search_links":
		return m.toolExtractSearchLinks(ctx, args, opts)
	case "browser_next_results_page":
		return m.toolSearchNext(ctx, args, opts)
	case "browser_prev_results_page":
		return m.toolSearchPrev(ctx, args, opts)
	case "browser_open_search_result":
		return m.toolOpenResult(ctx, args, opts)
	case "browser_check_checkbox":
		return m.toolSetCheckbox(ctx, args, opts, true)
	case "browser_uncheck_checkbox":
		return m.toolSetCheckbox(ctx, args, opts, false)
	case "browser_select_radio":
		return m.toolSelectRadio(ctx, args, opts)
	case "browser_download_file":
		return m.toolDownload(ctx, args, opts)
	case "browser_get_downloads":
		return m.toolDownloads(ctx, args, opts)
	case "browser_wait_for_download":
		return m.toolWaitForDownload(ctx, args, opts)
	case "browser_print_page":
		return m.toolPrintPage(ctx, args, opts)
	case "browser_save_page":
		return m.toolSavePage(ctx, args, opts)
	case "browser_screenshot_full_page":
		fullArgs := copyArgs(args)
		fullArgs["full_page"] = true
		return m.toolScreenshot(ctx, fullArgs, opts)
	case "browser_get_visible_elements":
		return m.toolGetVisibleElements(ctx, args, opts)
	case "browser_inspect_visual_layout":
		return m.toolInspectVisualLayout(ctx, args, opts)
	case "browser_compare_screenshots":
		return m.toolCompareScreenshots(ctx, args, opts)
	case "browser_new_tab":
		return m.toolTabNew(ctx, args, opts)
	case "browser_close_tab":
		return m.toolTabClose(ctx, args, opts)
	case "browser_switch_tab":
		return m.toolTabSwitch(ctx, args, opts)
	case "browser_list_tabs":
		return m.toolTabs(ctx, args, opts)
	case "browser_duplicate_tab":
		return m.toolDuplicateTab(ctx, args, opts)
	case "browser_new_window":
		return m.toolWindowNew(ctx, args, opts)
	case "browser_close_window":
		return m.toolCloseWindow(ctx, args, opts)
	case "browser_get_active_tab":
		return m.toolGetActiveTab(ctx, args, opts)
	case "browser_save_session":
		return m.toolSessionSave(ctx, args, opts)
	case "browser_restore_session":
		return m.toolSessionRestore(ctx, args, opts)
	case "browser_clear_session":
		return m.toolClearSession(ctx, args, opts)
	case "browser_get_cookies":
		return m.toolCookiesGet(ctx, args, opts)
	case "browser_set_cookie":
		return m.toolCookiesSet(ctx, args, opts)
	case "browser_clear_cookies":
		return m.toolCookiesClear(ctx, args, opts)
	case "browser_get_local_storage":
		return m.toolGetLocalStorage(ctx, args, opts)
	case "browser_get_session_storage":
		return m.toolGetSessionStorage(ctx, args, opts)
	case "browser_wait_for_element":
		return m.toolWaitFor(ctx, args, opts)
	case "browser_wait_for_text":
		return m.toolWaitFor(ctx, args, opts)
	case "browser_wait_for_navigation":
		return m.toolWaitForNavigation(ctx, args, opts)
	case "browser_wait_for_popup":
		return m.toolWaitForPopup(ctx, args, opts)
	case "browser_accept_dialog":
		return m.toolAcceptDialog(ctx, args, opts)
	case "browser_dismiss_dialog":
		return m.toolDismissDialog(ctx, args, opts)
	case "browser_get_console_logs":
		return m.toolConsole(ctx, args, opts)
	case "browser_get_page_errors":
		return m.toolErrors(ctx, args, opts)
	case "browser_get_network_requests":
		return m.toolNetwork(ctx, args, opts)
	case "browser_get_page_performance":
		return m.toolPerformance(ctx, args, opts)
	case "browser_evaluate_readonly":
		return m.toolEvaluateReadonly(ctx, args, opts)
	default:
		return nil, fmt.Errorf("unknown browser tool: %s", name)
	}
}

func (m *Manager) toolStatus(ctx context.Context) map[string]any {
	m.mu.Lock()
	running := m.conn != nil
	pid := m.pid
	executable := m.executable
	profileDir := m.profileDir
	headless := m.launchHeadless
	info := m.browserInfo
	startedAt := m.startedAt
	viewport := m.viewport
	userAgent := m.userAgent
	zoom := m.zoom
	launching := m.launching
	tabs := make([]map[string]any, 0, len(m.tabs))
	for i, t := range m.tabs {
		if t != nil && !t.closing {
			tabs = append(tabs, m.tabInfoLocked(t, i))
		}
	}
	activeID := m.activeID
	verification := m.verification
	downloadRoot := m.cfg.BrowserDownloadRoot
	uploadDirs := append([]string(nil), m.cfg.BrowserUploadDirs...)
	idleTimeout := m.cfg.BrowserIdleTimeout
	m.mu.Unlock()

	out := map[string]any{
		"enabled":           m.cfg == nil || m.cfg.BrowserEnabled,
		"running":           running,
		"launching":         launching,
		"pid":               pid,
		"executable":        executable,
		"profileDir":        profileDir,
		"headless":          headless,
		"browser":           info,
		"viewport":          viewport,
		"userAgent":         userAgent,
		"zoom":              zoom,
		"tabCount":          len(tabs),
		"tabs":              tabs,
		"activeTabId":       activeID,
		"downloadRoot":      downloadRoot,
		"uploadDirs":        uploadDirs,
		"idleTimeoutSec":    idleTimeout,
		"persistentProfile": profileDir != "",
	}
	if !startedAt.IsZero() {
		out["startedAt"] = startedAt.UnixMilli()
	}
	if verification != nil && verification.Detected {
		out["verification"] = verification
	}
	if !running {
		if path, err := findChromium(m.cfg.BrowserBin); err == nil {
			out["availableExecutable"] = path
		} else {
			out["availableExecutable"] = ""
			out["installHint"] = "No Chromium/Chrome executable found. Call browser_install or set KS_BROWSER_BIN."
		}
	}
	_ = ctx
	return out
}

func (m *Manager) toolLaunch(ctx context.Context, args map[string]any, _ ToolOptions) (any, error) {
	if raw, ok := args["headless"]; ok {
		requested := argBool(map[string]any{"v": raw}, "v", m.launchHeadless)
		m.opMu.Lock()
		m.mu.Lock()
		running := m.conn != nil
		current := m.launchHeadless
		m.mu.Unlock()
		if running && requested != current {
			err := m.restartLaunched(ctx, requested)
			m.opMu.Unlock()
			if err != nil {
				return nil, err
			}
		} else {
			m.opMu.Unlock()
		}
	}
	if err := m.ensureStarted(ctx); err != nil {
		return nil, err
	}
	status := m.toolStatus(ctx)
	status["ok"] = true
	return status, nil
}

func (m *Manager) toolClose(ctx context.Context) map[string]any {
	m.opMu.Lock()
	pid := m.pid
	wasRunning := m.conn != nil || m.proc != nil
	m.closeLocked()
	m.opMu.Unlock()
	_ = ctx
	return map[string]any{
		"closed":     true,
		"wasRunning": wasRunning,
		"pid":        pid,
		"message":    "Browser stopped. The persistent profile kept cookies and site storage for the next launch.",
	}
}

func (m *Manager) toolInstall(ctx context.Context, opts ToolOptions) (any, error) {
	if path, err := findChromium(m.cfg.BrowserBin); err == nil {
		return map[string]any{
			"installed":  true,
			"executable": path,
			"message":    "A compatible Chromium-based browser is already available.",
		}, nil
	}
	installCmd, label, ok := chromiumInstallCommand()
	if !ok {
		return nil, errors.New("no Chromium/Chrome executable found and no supported package manager was detected. Install Chromium or Google Chrome manually, or set KS_BROWSER_BIN to the browser executable path")
	}
	approved, err := requireConfirmation(ctx, opts, UserPrompt{
		Header:   "Install Chromium",
		Question: fmt.Sprintf("No Chromium/Chrome executable was found. Install it now using %s? This downloads packages from the system package manager and may require administrator privileges.", label),
		Options:  []string{"Install", "Cancel"},
	})
	if err != nil {
		return nil, err
	}
	if !approved {
		return map[string]any{"installed": false, "cancelled": true, "message": "User declined browser installation."}, nil
	}
	installCtx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(installCtx, installCmd[0], installCmd[1:]...)
	output, runErr := cmd.CombinedOutput()
	trimmed := strings.TrimSpace(string(output))
	if len(trimmed) > 4000 {
		trimmed = trimmed[len(trimmed)-4000:]
	}
	if runErr != nil {
		return nil, fmt.Errorf("browser installation failed (%s): %v\n%s", label, runErr, trimmed)
	}
	path, err := findChromium(m.cfg.BrowserBin)
	if err != nil {
		return nil, fmt.Errorf("browser installation command completed but no executable was found: %w\n%s", err, trimmed)
	}
	return map[string]any{
		"installed":  true,
		"executable": path,
		"message":    "Chromium was installed successfully.",
	}, nil
}

func chromiumInstallCommand() ([]string, string, bool) {
	if runtime.GOOS == "darwin" {
		if brew, err := exec.LookPath("brew"); err == nil {
			return []string{brew, "install", "--cask", "chromium"}, "Homebrew", true
		}
		return nil, "", false
	}
	if runtime.GOOS == "windows" {
		if winget, err := exec.LookPath("winget"); err == nil {
			return []string{winget, "install", "--id", "Chromium.Chromium", "--silent", "--accept-package-agreements", "--accept-source-agreements"}, "winget", true
		}
		return nil, "", false
	}
	sudo := []string{}
	if cmd := commandExists("sudo"); cmd != "" && !isRoot() {
		sudo = []string{cmd, "-n"}
	}
	if apt, err := exec.LookPath("apt-get"); err == nil {
		args := append([]string{}, sudo...)
		args = append(args, apt, "install", "-y", "chromium")
		return args, "apt-get", true
	}
	if dnf, err := exec.LookPath("dnf"); err == nil {
		args := append([]string{}, sudo...)
		args = append(args, dnf, "install", "-y", "chromium")
		return args, "dnf", true
	}
	if pacman, err := exec.LookPath("pacman"); err == nil {
		args := append([]string{}, sudo...)
		args = append(args, pacman, "-Sy", "--noconfirm", "chromium")
		return args, "pacman", true
	}
	if apk, err := exec.LookPath("apk"); err == nil {
		if isRoot() {
			return []string{apk, "add", "chromium"}, "apk", true
		}
		if cmd := commandExists("sudo"); cmd != "" {
			return []string{cmd, "-n", apk, "add", "chromium"}, "apk", true
		}
	}
	return nil, "", false
}

func commandExists(name string) string {
	path, err := exec.LookPath(name)
	if err != nil {
		return ""
	}
	return path
}

func isRoot() bool {
	return os.Geteuid() == 0
}

// restartLaunched restarts Chromium with a different headless mode while
// restoring the current tab URLs.
func (m *Manager) restartLaunched(ctx context.Context, headless bool) error {
	var urls []string
	activeIndex := 0
	m.mu.Lock()
	for _, t := range m.tabs {
		if t == nil || t.closing {
			continue
		}
		u, _ := t.snapshotLocation()
		if u == "" {
			u = "about:blank"
		}
		if t.id == m.activeID {
			activeIndex = len(urls)
		}
		urls = append(urls, u)
	}
	m.launchHeadless = headless
	m.mu.Unlock()
	m.closeLocked()
	if err := m.launchProcess(ctx); err != nil {
		return err
	}
	m.mu.Lock()
	m.startedAt = time.Now()
	m.lastActive = time.Now()
	m.verification = nil
	m.verificationTab = ""
	m.verificationTabs = map[string]*Verification{}
	stop := make(chan struct{})
	m.idleStop = stop
	m.mu.Unlock()
	if err := m.refreshTabsLocked(ctx); err != nil {
		m.closeLocked()
		return err
	}
	if len(urls) > 0 {
		// Remove startup blank tab if present and restore URLs in new tabs.
		m.mu.Lock()
		existing := append([]*tab(nil), m.tabs...)
		m.mu.Unlock()
		m.mu.Lock()
		projectRoot := m.lastProjectRoot
		m.mu.Unlock()
		created := make([]*tab, 0, len(urls))
		for i, u := range urls {
			if _, err := m.normalizeURL(u, projectRoot); err != nil && u != "about:blank" {
				continue
			}
			t, err := m.createTabLocked(ctx, u, i == activeIndex, false)
			if err != nil {
				continue
			}
			created = append(created, t)
		}
		// A restart must not silently drop a human-verification pause:
		// re-detect on every restored tab.
		for _, t := range created {
			_ = m.detectAndStoreVerification(ctx, t)
		}
		if len(created) > 0 {
			m.mu.Lock()
			m.activeID = created[0].id
			if activeIndex >= 0 && activeIndex < len(created) {
				m.activeID = created[activeIndex].id
			}
			m.mu.Unlock()
			for _, old := range existing {
				if old != nil && !old.closing {
					_ = m.closeTabLocked(ctx, old)
				}
			}
		}
	}
	go m.reaperLoop(stop)
	return nil
}
