package httpapi

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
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

func TestProviderModelsEndpointOverride(t *testing.T) {
	var mu sync.Mutex
	var paths []string
	var auths []string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		paths = append(paths, r.URL.Path)
		auths = append(auths, r.Header.Get("Authorization"))
		mu.Unlock()
		switch r.URL.Path {
		case "/custom/models":
			_, _ = w.Write([]byte(`{"data":[{"id":"custom-one"}]}`))
		case "/alt/models":
			_, _ = w.Write([]byte(`{"data":[{"id":"alt-one"}]}`))
		case "/override/models":
			_, _ = w.Write([]byte(`{"data":[{"id":"override-one"}]}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer upstream.Close()

	h := testServer(t)
	rec := request(t, h, "POST", "/api/providers", map[string]any{
		"name":           "custom",
		"baseUrl":        upstream.URL + "/v1",
		"apiKey":         "saved-key",
		"modelsEndpoint": "/custom/models",
	})
	if rec.Code != 201 {
		t.Fatalf("create status = %d %s", rec.Code, rec.Body.String())
	}
	created := decode[map[string]any](t, rec)
	if created["modelsEndpoint"] != "/custom/models" {
		t.Fatalf("created = %#v", created)
	}
	if bytes.Contains(rec.Body.Bytes(), []byte("saved-key")) {
		t.Fatalf("create response leaked api key: %s", rec.Body.String())
	}
	providerID, _ := created["id"].(string)

	// Omitting modelsEndpoint uses the provider's saved override.
	rec = request(t, h, "POST", "/api/providers/discover", map[string]any{
		"providerId": providerID, "useStoredKey": true,
	})
	if rec.Code != 200 {
		t.Fatalf("discover status = %d %s", rec.Code, rec.Body.String())
	}
	result := decode[map[string]any](t, rec)
	models, _ := result["models"].([]any)
	if result["supported"] != true || len(models) != 1 {
		t.Fatalf("result = %#v", result)
	}

	// A provided override is used for that discovery request without saving.
	rec = request(t, h, "POST", "/api/providers/discover", map[string]any{
		"providerId": providerID, "useStoredKey": true, "modelsEndpoint": "/override/models",
	})
	if rec.Code != 200 {
		t.Fatalf("override discover status = %d %s", rec.Code, rec.Body.String())
	}
	result = decode[map[string]any](t, rec)
	models, _ = result["models"].([]any)
	if result["supported"] != true || len(models) != 1 || models[0].(map[string]any)["id"] != "override-one" {
		t.Fatalf("override discover result = %#v", result)
	}

	// An explicit empty override clears the saved endpoint for that request.
	rec = request(t, h, "POST", "/api/providers/discover", map[string]any{
		"providerId": providerID, "useStoredKey": true, "modelsEndpoint": "",
	})
	result = decode[map[string]any](t, rec)
	if result["supported"] != false || result["upstreamStatus"] != float64(404) {
		t.Fatalf("empty override result = %#v", result)
	}

	// Editing the provider updates the saved override.
	rec = request(t, h, "PATCH", "/api/providers/"+providerID, map[string]any{
		"modelsEndpoint": upstream.URL + "/alt/models",
	})
	if rec.Code != 200 {
		t.Fatalf("patch status = %d %s", rec.Code, rec.Body.String())
	}
	updated := decode[map[string]any](t, rec)
	if updated["modelsEndpoint"] != upstream.URL+"/alt/models" {
		t.Fatalf("updated = %#v", updated)
	}
	rec = request(t, h, "POST", "/api/providers/discover", map[string]any{
		"providerId": providerID, "useStoredKey": true,
	})
	result = decode[map[string]any](t, rec)
	models, _ = result["models"].([]any)
	if result["supported"] != true || len(models) != 1 || models[0].(map[string]any)["id"] != "alt-one" {
		t.Fatalf("updated discover result = %#v", result)
	}

	// Invalid endpoints are rejected consistently.
	if rec := request(t, h, "POST", "/api/providers", map[string]any{
		"name": "bad", "baseUrl": upstream.URL, "modelsEndpoint": "ftp://example.com/models",
	}); rec.Code != 400 {
		t.Fatalf("invalid create status = %d %s", rec.Code, rec.Body.String())
	}
	if rec := request(t, h, "PATCH", "/api/providers/"+providerID, map[string]any{
		"modelsEndpoint": "ftp://example.com/models",
	}); rec.Code != 400 {
		t.Fatalf("invalid patch status = %d %s", rec.Code, rec.Body.String())
	}
	if rec := request(t, h, "POST", "/api/providers/discover", map[string]any{
		"providerId": providerID, "useStoredKey": true, "modelsEndpoint": "ftp://example.com/models",
	}); rec.Code != 400 {
		t.Fatalf("invalid discover status = %d %s", rec.Code, rec.Body.String())
	}

	mu.Lock()
	defer mu.Unlock()
	wantPaths := []string{"/custom/models", "/override/models", "/v1/models", "/api/tags", "/alt/models"}
	if len(paths) != len(wantPaths) {
		t.Fatalf("paths = %#v, want %#v", paths, wantPaths)
	}
	for i := range wantPaths {
		if paths[i] != wantPaths[i] {
			t.Fatalf("paths = %#v, want %#v", paths, wantPaths)
		}
	}
	if len(auths) != len(paths) {
		t.Fatalf("auths = %#v", auths)
	}
	for i, auth := range auths {
		if auth != "Bearer saved-key" {
			t.Fatalf("request %d (%s) Authorization = %q", i, paths[i], auth)
		}
	}
}
