package agentrunner

import (
	"context"
	"encoding/json"
	"sort"
	"strings"
	"time"

	"ks-agent/internal/mcp"
	"ks-agent/internal/model"
)

const disabledToolsSetting = "disabledTools"

// fallbackBuiltinToolNames mirrors the tool definitions compiled into the Rust
// engine. It is used when the engine binary cannot be queried (for example in
// unit tests or before the engine has been built) so the Settings list stays
// complete and toggles can still be saved.
var fallbackBuiltinToolNames = []string{
	"read_file",
	"read_multiple_files",
	"write_file",
	"edit_file",
	"apply_patch",
	"list_dir",
	"glob",
	"find_files",
	"tree",
	"grep",
	"get_file_info",
	"delete_file",
	"move_file",
	"create_dir",
	"copy_file",
	"append_file",
	"run_shell",
	"preview_app",
	"open_preview",
	"android_preview",
	"android_apps",
	"android_screen",
	"android_input",
	"android_ui",
	"android_logs",
	"android_device",
	"android_test",
	"update_plan",
	"set_task_report",
	"git_init",
	"git_status",
	"git_diff",
	"git_log",
	"git_branch",
	"git_commit",
	"git_push",
	"git_pull",
	"webfetch",
	"websearch",
	"use_skill",
	"lsp_diagnostics",
	"open_image",
	"preview_image",
	"display_image",
	"analyze_image",
	"describe_image",
	"gif_info",
	"gif_extract_frames",
	"gif_preview",
	"display_gif",
	"analyze_gif",
	"video_info",
	"video_extract_frames",
	"video_extract_audio",
	"video_preview",
	"display_video",
	"video_analyze",
	"ask_question",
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
	"list_chat_extensions",
	"delegate_task",
}

var mediaToolNames = map[string]bool{
	"open_image": true, "preview_image": true, "display_image": true, "analyze_image": true,
	"describe_image": true, "gif_info": true, "gif_extract_frames": true, "gif_preview": true,
	"display_gif": true, "analyze_gif": true, "video_info": true, "video_extract_frames": true,
	"video_extract_audio": true, "video_preview": true, "display_video": true, "video_analyze": true,
}

var fileToolNames = map[string]bool{
	"read_file": true, "read_multiple_files": true, "write_file": true, "edit_file": true,
	"apply_patch": true, "list_dir": true, "glob": true, "find_files": true, "tree": true,
	"grep": true, "get_file_info": true, "delete_file": true, "move_file": true,
	"create_dir": true, "copy_file": true, "append_file": true,
}

var agentToolNames = map[string]bool{
	"update_plan": true, "set_task_report": true, "ask_question": true, "delegate_task": true,
	"list_chat_extensions": true, "use_skill": true, "lsp_diagnostics": true,
}

var previewToolNames = map[string]bool{
	"preview_app": true, "open_preview": true, "android_preview": true,
	"android_apps": true, "android_screen": true, "android_input": true,
	"android_ui": true, "android_logs": true, "android_device": true,
	"android_test": true,
}

var webToolNames = map[string]bool{
	"webfetch": true, "websearch": true,
}

var toolCategoryOrder = []string{
	"Files", "Shell", "Git", "Web & Research", "Agent & Planning", "Preview & Android",
	"Media", "Browser", "MCP", "Extensions", "Other",
}

func toolCategory(name string) string {
	switch {
	case strings.HasPrefix(name, "ext_"):
		return "Extensions"
	case strings.HasPrefix(name, "mcp_"):
		return "MCP"
	case strings.HasPrefix(name, "browser_"):
		return "Browser"
	case mediaToolNames[name]:
		return "Media"
	case strings.HasPrefix(name, "git_"):
		return "Git"
	case fileToolNames[name]:
		return "Files"
	case name == "run_shell":
		return "Shell"
	case webToolNames[name]:
		return "Web & Research"
	case previewToolNames[name]:
		return "Preview & Android"
	case agentToolNames[name]:
		return "Agent & Planning"
	default:
		return "Other"
	}
}

func toolCategoryRank(category string) int {
	for index, item := range toolCategoryOrder {
		if item == category {
			return index
		}
	}
	return len(toolCategoryOrder)
}

func normalizeToolNames(names []string) []string {
	seen := map[string]bool{}
	out := make([]string, 0, len(names))
	for _, raw := range names {
		name := strings.TrimSpace(raw)
		if name == "" || seen[name] {
			continue
		}
		seen[name] = true
		out = append(out, name)
	}
	sort.Strings(out)
	return out
}

// DisabledToolNames returns the globally disabled tool names saved in settings.
func (m *Manager) DisabledToolNames() []string {
	raw, ok, _ := m.store.GetSetting(disabledToolsSetting)
	if !ok || strings.TrimSpace(raw) == "" {
		return []string{}
	}
	var names []string
	if err := json.Unmarshal([]byte(raw), &names); err != nil {
		return []string{}
	}
	return normalizeToolNames(names)
}

// SetDisabledToolNames stores the globally disabled tool names.
func (m *Manager) SetDisabledToolNames(names []string) ([]string, error) {
	m.toolSettingsMu.Lock()
	defer m.toolSettingsMu.Unlock()
	return m.setDisabledToolNamesLocked(names)
}

func (m *Manager) setDisabledToolNamesLocked(names []string) ([]string, error) {
	normalized := normalizeToolNames(names)
	data, err := json.Marshal(normalized)
	if err != nil {
		return nil, err
	}
	if err := m.store.SetSetting(disabledToolsSetting, string(data)); err != nil {
		return nil, err
	}
	return normalized, nil
}

// SetDisabledToolEnabled toggles one tool in the global disabled list.
func (m *Manager) SetDisabledToolEnabled(name string, enabled bool) ([]string, error) {
	m.toolSettingsMu.Lock()
	defer m.toolSettingsMu.Unlock()
	current := m.DisabledToolNames()
	if enabled {
		filtered := make([]string, 0, len(current))
		for _, entry := range current {
			if entry != name {
				filtered = append(filtered, entry)
			}
		}
		return m.setDisabledToolNamesLocked(filtered)
	}
	return m.setDisabledToolNamesLocked(append(current, name))
}

type engineToolCatalog struct {
	Tools []struct {
		Name        string `json:"name"`
		Description string `json:"description"`
	} `json:"tools"`
}

// ListTools returns every tool available to the agent: built-in engine tools,
// configured MCP tools and extension tools, each marked with its category.
func (m *Manager) ListTools(ctx context.Context) []model.ToolInfo {
	items := map[string]model.ToolInfo{}
	add := func(name, description string) {
		name = strings.TrimSpace(name)
		if name == "" {
			return
		}
		if existing, ok := items[name]; ok {
			if existing.Description == "" && description != "" {
				existing.Description = description
				items[name] = existing
			}
			return
		}
		items[name] = model.ToolInfo{
			Name:        name,
			Description: strings.TrimSpace(description),
			Category:    toolCategory(name),
		}
	}

	var catalog engineToolCatalog
	callCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	err := m.client.Call(callCtx, "tools.list", map[string]any{}, &catalog)
	cancel()
	if err == nil && len(catalog.Tools) > 0 {
		for _, item := range catalog.Tools {
			add(item.Name, item.Description)
		}
	} else {
		for _, name := range fallbackBuiltinToolNames {
			add(name, "")
		}
	}

	if m.mcp != nil {
		for _, server := range m.mcp.List() {
			for _, tool := range server.Tools {
				name := mcp.ToolName(server.Name, tool.Name)
				description := strings.TrimSpace(tool.Description)
				if description != "" {
					description = "[mcp:" + server.Name + "] " + description
				} else {
					description = "[mcp:" + server.Name + "]"
				}
				add(name, description)
			}
		}
	}
	if m.ext != nil {
		for _, def := range m.ext.ToolDefs() {
			add(def.Function.Name, def.Function.Description)
		}
	}

	out := make([]model.ToolInfo, 0, len(items))
	for _, item := range items {
		out = append(out, item)
	}
	sort.Slice(out, func(i, j int) bool {
		left := toolCategoryRank(out[i].Category)
		right := toolCategoryRank(out[j].Category)
		if left != right {
			return left < right
		}
		return out[i].Name < out[j].Name
	})
	return out
}

// ToolSettings returns the full tool catalog together with globally disabled names.
func (m *Manager) ToolSettings(ctx context.Context) model.ToolSettings {
	return model.ToolSettings{
		Tools:    m.ListTools(ctx),
		Disabled: m.DisabledToolNames(),
	}
}
