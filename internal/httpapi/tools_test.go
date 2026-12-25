package httpapi

import (
	"slices"
	"testing"
)

func TestToolSettingsRoutes(t *testing.T) {
	h := testServer(t)

	initial := decode[map[string]any](t, request(t, h, "GET", "/api/settings/tools", nil))
	tools, ok := initial["tools"].([]any)
	if !ok || len(tools) < 196 {
		t.Fatalf("tools = %#v", initial["tools"])
	}
	if disabled, ok := initial["disabled"].([]any); !ok || len(disabled) != 0 {
		t.Fatalf("disabled = %#v", initial["disabled"])
	}

	var sawShell bool
	for _, raw := range tools {
		tool, _ := raw.(map[string]any)
		if tool["name"] == "run_shell" {
			sawShell = tool["category"] == "Shell"
			break
		}
	}
	if !sawShell {
		t.Fatalf("expected run_shell in Shell category: %#v", tools)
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
