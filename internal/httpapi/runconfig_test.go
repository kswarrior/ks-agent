package httpapi

import "testing"

func TestParseSubagentModels(t *testing.T) {
	parsed, err := parseSubagentModels(nil)
	if err != nil || parsed != nil {
		t.Fatalf("parseSubagentModels(nil) = %v, %v", parsed, err)
	}
	if _, err := parseSubagentModels("invalid"); err == nil {
		t.Fatal("expected non-object subagentModels to fail")
	}

	raw := map[string]any{
		"explore": map[string]any{
			"modelId": "model-explore",
		},
		"execute": map[string]any{
			"modelId": "model-execute",
			"provider": map[string]any{
				"baseUrl": "https://example.test/v1",
				"apiKey":  "secret",
			},
			"model": map[string]any{
				"id":            "model-execute",
				"name":          "Execute Model",
				"modelId":       "remote-execute",
				"contextWindow": 64000,
			},
		},
		"debug":   map[string]any{"modelId": "model-debug"},
		"test":    map[string]any{"modelId": ""},
		"preview": nil,
		"general": map[string]any{"modelId": "ignored"},
	}
	parsed, err = parseSubagentModels(raw)
	if err != nil {
		t.Fatalf("parseSubagentModels returned error: %v", err)
	}
	if len(parsed) != 3 {
		t.Fatalf("expected 3 roles, got %d: %#v", len(parsed), parsed)
	}
	if parsed["debug"].ModelID != "model-debug" {
		t.Fatalf("unexpected debug selection: %#v", parsed["debug"])
	}
	explore := parsed["explore"]
	if explore.ModelID != "model-explore" || explore.ModelOverride != nil || explore.ProviderOverride != nil {
		t.Fatalf("unexpected explore selection: %#v", explore)
	}
	execute := parsed["execute"]
	if execute.ModelID != "model-execute" || execute.ModelOverride == nil || execute.ProviderOverride == nil {
		t.Fatalf("unexpected execute selection: %#v", execute)
	}
	if execute.ModelOverride.ModelID != "remote-execute" || execute.ProviderOverride.BaseURL != "https://example.test/v1" {
		t.Fatalf("execute override not parsed: %#v %#v", execute.ModelOverride, execute.ProviderOverride)
	}

	bad := map[string]any{
		"explore": map[string]any{
			"modelId":  "model-explore",
			"provider": map[string]any{"baseUrl": "ftp://example.test"},
			"model":    map[string]any{"modelId": "remote"},
		},
	}
	if _, err := parseSubagentModels(bad); err == nil {
		t.Fatal("expected invalid provider override to fail")
	}
}
