package httpapi

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestProviderModelDiscoveryAndSync(t *testing.T) {
	var upstreamAuth []string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/v1/models" {
			http.NotFound(w, r)
			return
		}
		auth := r.Header.Get("Authorization")
		upstreamAuth = append(upstreamAuth, auth)
		switch auth {
		case "Bearer saved-key", "Bearer ephemeral-secret":
			_, _ = w.Write([]byte(`{"data":[{"id":"model-one","name":"Model One"},{"id":"model-two"}]}`))
		default:
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"error":{"message":"Invalid API key " + strings.TrimPrefix(auth, "Bearer ")}}`))
		}
	}))
	defer upstream.Close()

	h := testServer(t)
	provider := decode[map[string]any](t, request(t, h, "POST", "/api/providers", map[string]any{
		"name": "mock", "baseUrl": upstream.URL + "/v1", "apiKey": "saved-key",
	}))
	providerID, _ := provider["id"].(string)

	// Stored-key discovery never returns or logs the saved key.
	rec := request(t, h, "POST", "/api/providers/discover", map[string]any{
		"providerId": providerID, "baseUrl": upstream.URL + "/v1", "useStoredKey": true,
	})
	if rec.Code != 200 {
		t.Fatalf("discover status = %d %s", rec.Code, rec.Body.String())
	}
	if bytes.Contains(rec.Body.Bytes(), []byte("saved-key")) {
		t.Fatalf("discover response leaked api key: %s", rec.Body.String())
	}
	result := decode[map[string]any](t, rec)
	if result["supported"] != true || result["adapter"] != "openai" {
		t.Fatalf("discover result = %#v", result)
	}
	models, _ := result["models"].([]any)
	if len(models) != 2 {
		t.Fatalf("discover models = %#v", models)
	}

	// Browser-storage style discovery sends transient credentials in the body.
	rec = request(t, h, "POST", "/api/providers/discover", map[string]any{
		"baseUrl": upstream.URL + "/v1", "apiKey": "ephemeral-secret",
	})
	if rec.Code != 200 || bytes.Contains(rec.Body.Bytes(), []byte("ephemeral-secret")) {
		t.Fatalf("ephemeral discover = %d %s", rec.Code, rec.Body.String())
	}
	result = decode[map[string]any](t, rec)
	if models, _ := result["models"].([]any); len(models) != 2 {
		t.Fatalf("ephemeral models = %#v", result)
	}
	if len(upstreamAuth) != 2 || upstreamAuth[0] != "Bearer saved-key" || upstreamAuth[1] != "Bearer ephemeral-secret" {
		t.Fatalf("upstream auth = %#v", upstreamAuth)
	}

	// Upstream errors must be sanitized before reaching the browser.
	rec = request(t, h, "POST", "/api/providers/discover", map[string]any{
		"baseUrl": upstream.URL + "/v1", "apiKey": "bad-secret",
	})
	if rec.Code != 200 {
		t.Fatalf("bad key discover status = %d %s", rec.Code, rec.Body.String())
	}
	if bytes.Contains(rec.Body.Bytes(), []byte("bad-secret")) {
		t.Fatalf("error leaked api key: %s", rec.Body.String())
	}
	result = decode[map[string]any](t, rec)
	if result["supported"] != true || !strings.Contains(strVal(result["error"]), "401") {
		t.Fatalf("bad key result = %#v", result)
	}

	// Validation errors.
	if rec := request(t, h, "POST", "/api/providers/discover", map[string]any{"baseUrl": "ftp://example.com"}); rec.Code != 400 {
		t.Fatalf("invalid url status = %d %s", rec.Code, rec.Body.String())
	}
	if rec := request(t, h, "POST", "/api/providers/discover", map[string]any{"baseUrl": upstream.URL + "/v1", "adapter": "nope"}); rec.Code != 400 {
		t.Fatalf("invalid adapter status = %d %s", rec.Code, rec.Body.String())
	}
	if rec := request(t, h, "POST", "/api/providers/discover", map[string]any{"providerId": "missing", "useStoredKey": true}); rec.Code != 404 {
		t.Fatalf("missing provider status = %d %s", rec.Code, rec.Body.String())
	}

	// Sync inserts discovered models once and keeps existing models untouched.
	rec = request(t, h, "POST", "/api/providers/"+providerID+"/models/sync", map[string]any{
		"models": []map[string]any{
			{"id": "model-one", "name": "Model One"},
			{"id": "model-two"},
			{"id": "model-one", "name": "Duplicate"},
		},
	})
	if rec.Code != 200 {
		t.Fatalf("sync status = %d %s", rec.Code, rec.Body.String())
	}
	syncResult := decode[map[string]any](t, rec)
	if syncResult["added"] != float64(2) {
		t.Fatalf("sync result = %#v", syncResult)
	}
	rec = request(t, h, "POST", "/api/providers/"+providerID+"/models/sync", map[string]any{
		"models": []map[string]any{{"id": "model-one"}},
	})
	syncResult = decode[map[string]any](t, rec)
	if rec.Code != 200 || syncResult["added"] != float64(0) {
		t.Fatalf("repeat sync = %d %s", rec.Code, rec.Body.String())
	}
	listed := decode[[]map[string]any](t, request(t, h, "GET", "/api/models", nil))
	if len(listed) != 2 {
		t.Fatalf("models = %#v", listed)
	}
	byModelID := map[string]map[string]any{}
	for _, entry := range listed {
		id, _ := entry["modelId"].(string)
		byModelID[id] = entry
	}
	if byModelID["model-one"]["name"] != "Model One" || byModelID["model-two"]["name"] != "model-two" {
		t.Fatalf("models = %#v", listed)
	}
	if byModelID["model-one"]["contextWindow"] != float64(128000) || byModelID["model-one"]["providerName"] != "mock" {
		t.Fatalf("model entry = %#v", byModelID["model-one"])
	}
	if rec := request(t, h, "POST", "/api/providers/"+providerID+"/models/sync", map[string]any{"models": []string{}}); rec.Code != 400 {
		t.Fatalf("empty sync status = %d %s", rec.Code, rec.Body.String())
	}
	if rec := request(t, h, "POST", "/api/providers/missing/models/sync", map[string]any{"models": []map[string]any{{"id": "x"}}}); rec.Code != 404 {
		t.Fatalf("missing sync status = %d %s", rec.Code, rec.Body.String())
	}

	raw, _ := json.Marshal(listed)
	if strings.Contains(string(raw), "saved-key") {
		t.Fatalf("models leaked api key: %s", raw)
	}
}
