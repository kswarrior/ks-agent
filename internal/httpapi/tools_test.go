package httpapi

import (
	"slices"
	"testing"
)

func TestToolSettingsRoutes(t *testing.T) {
	h := testServer(t)

	initial := decode[map[string]any](t, request(t, h, "GET", "/api/settings/tools", nil))
	tools, ok := initial["tools"].([]any)
	if !ok || len(tools) < 197 {
		t.Fatalf("tools = %#v", initial["tools"])
	}
	if disabled, ok := initial["disabled"].([]any); !ok || len(disabled) != 0 {
		t.Fatalf("disabled = %#v", initial["disabled"])
	}

	categories := map[string]string{}
	for _, raw := range tools {
		tool, _ := raw.(map[string]any)
		name, _ := tool["name"].(string)
		category, _ := tool["category"].(string)
		categories[name] = category
	}
	for name, want := range map[string]string{
		"read_file":            "Files",
		"run_shell":            "Shell",
		"git_status":           "Git",
		"webfetch":             "Web & Research",
		"list_chat_extensions": "Agent & Planning",
		"delegate_task":        "Agent & Planning",
		"preview_app":          "Preview & Android",
		"open_image":           "Media",
		"browser_launch":       "Browser",
	} {
		if categories[name] != want {
			t.Fatalf("tool %q category = %q, want %q", name, categories[name], want)
		}
	}

	rec := request(t, h, "PUT", "/api/settings/tools", map[string]any{"name": "run_shell", "enabled": false})
	if rec.Code != 200 {
		t.Fatalf("disable tool: %d %s", rec.Code, rec.Body.String())
	}
	updated := decode[map[string]any](t, request(t, h, "GET", "/api/settings/tools", nil))
	disabled, _ := updated["disabled"].([]any)
	if !slices.Contains(disabled, any("run_shell")) {
		t.Fatalf("disabled = %#v", updated["disabled"])
	}

	rec = request(t, h, "PUT", "/api/settings/tools", map[string]any{"name": "run_shell", "enabled": true})
	if rec.Code != 200 {
		t.Fatalf("enable tool: %d %s", rec.Code, rec.Body.String())
	}
	updated = decode[map[string]any](t, request(t, h, "GET", "/api/settings/tools", nil))
	disabled, _ = updated["disabled"].([]any)
	if slices.Contains(disabled, any("run_shell")) {
		t.Fatalf("disabled after enable = %#v", updated["disabled"])
	}

	if rec := request(t, h, "PUT", "/api/settings/tools", map[string]any{"name": "missing_tool", "enabled": false}); rec.Code != 404 {
		t.Fatalf("unknown tool status = %d %s", rec.Code, rec.Body.String())
	}
	if rec := request(t, h, "PUT", "/api/settings/tools", map[string]any{"name": "run_shell"}); rec.Code != 400 {
		t.Fatalf("missing enabled status = %d %s", rec.Code, rec.Body.String())
	}
}
