package httpapi

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"ks-agent/internal/agentrunner"
	"ks-agent/internal/android"
	"ks-agent/internal/backup"
	"ks-agent/internal/config"
	"ks-agent/internal/extensions"
	"ks-agent/internal/knowledge"
	"ks-agent/internal/lsp"
	"ks-agent/internal/mcp"
	"ks-agent/internal/preview"
	"ks-agent/internal/skills"
	"ks-agent/internal/store"
	"ks-agent/internal/terminal"
)

func testServer(t *testing.T) http.Handler {
	t.Helper()
	return newTestServerWithConfig(t, &config.Config{})
}

func newTestServerWithConfig(t *testing.T, override *config.Config) http.Handler {
	t.Helper()
	root := t.TempDir()
	cfg := &config.Config{
		Root:            root,
		ConfigDir:       filepath.Join(root, ".ks-agent"),
		Workspace:       filepath.Join(root, "projects"),
		DBPath:          filepath.Join(root, "storage", "ksagent.db"),
		DBManagedByEnv:  true,
		SkillsDirs:      []string{filepath.Join(root, ".ks-agent", "skills")},
		MCPFile:         filepath.Join(root, ".ks-agent", "mcp.json"),
		LSPFile:         filepath.Join(root, ".ks-agent", "lsp.json"),
		DistDir:         filepath.Join(root, "dist"),
		PreviewBind:     "127.0.0.1",
		ToolOutputLimit: 30000,
	}
	if override != nil {
		cfg.LoginPassword = override.LoginPassword
	}
	for _, dir := range []string{cfg.ConfigDir, cfg.Workspace, cfg.SkillsDirs[0], cfg.DistDir} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(cfg.DistDir, "index.html"), []byte("<!doctype html><title>KS</title>"), 0o644); err != nil {
		t.Fatal(err)
	}
	st, err := store.New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	sk := skills.New(cfg)
	mc := mcp.New(cfg)
	ls := lsp.New(cfg)
	pv := preview.New(cfg)
	and := android.New(cfg)
	kn := knowledge.New(st)
	ext := extensions.New(cfg)
	run := agentrunner.New(cfg, st, sk, mc, ls, pv, and, kn, ext)
	t.Cleanup(run.Close)
	return New(cfg, st, sk, mc, ls, pv, and, &backup.Service{Store: st}, kn, run, terminal.New(), ext).Handler()
}

func request(t *testing.T, h http.Handler, method, path string, body any) *httptest.ResponseRecorder {
	t.Helper()
	var reader *bytes.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		reader = bytes.NewReader(raw)
	} else {
		reader = bytes.NewReader(nil)
	}
	req := httptest.NewRequest(method, path, reader)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	return rec
}

func TestGenerateChatSummaryValidation(t *testing.T) {
	h := testServer(t)
	project := decode[map[string]any](t, request(t, h, "POST", "/api/projects", map[string]any{"name": "summary-demo"}))
	projectID, _ := project["id"].(string)
	chats := decode[[]map[string]any](t, request(t, h, "GET", "/api/projects/"+projectID+"/chats", nil))
	chatID, _ := chats[0]["id"].(string)

	if rec := request(t, h, "POST", "/api/chats/"+chatID+"/summary/generate", map[string]any{}); rec.Code != 400 {
		t.Fatalf("missing model status = %d %s", rec.Code, rec.Body.String())
	}
	if rec := request(t, h, "POST", "/api/chats/"+chatID+"/summary/generate", map[string]any{"modelId": "unknown-model"}); rec.Code != 404 {
		t.Fatalf("unknown host model status = %d %s", rec.Code, rec.Body.String())
	}
	rec := request(t, h, "POST", "/api/chats/"+chatID+"/summary/generate", map[string]any{
		"modelId":  "browser-model",
		"provider": map[string]any{"baseUrl": "http://127.0.0.1:1/v1", "apiKey": "secret"},
		"model":    map[string]any{"id": "browser-model", "name": "Browser", "modelId": "remote-model", "contextWindow": 128000},
	})
	if rec.Code != 400 || !bytes.Contains(rec.Body.Bytes(), []byte("no messages")) {
		t.Fatalf("empty chat summary status = %d %s", rec.Code, rec.Body.String())
	}
}

func decode[T any](t *testing.T, rec *httptest.ResponseRecorder) T {
	t.Helper()
	var out T
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode %s: %v", rec.Body.String(), err)
	}
	return out
}

func TestProjectChatFileAndSettingsRoutes(t *testing.T) {
	h := testServer(t)

	project := decode[map[string]any](t, request(t, h, "POST", "/api/projects", map[string]any{"name": "demo"}))
	projectID, _ := project["id"].(string)
	if projectID == "" {
		t.Fatalf("project create: %s", project)
	}
	chats := decode[[]map[string]any](t, request(t, h, "GET", "/api/projects/"+projectID+"/chats", nil))
	if len(chats) != 1 || chats[0]["title"] != "New chat" {
		t.Fatalf("chats = %#v", chats)
	}
	chatID, _ := chats[0]["id"].(string)

	if rec := request(t, h, "POST", "/api/projects/"+projectID+"/files", map[string]any{"kind": "file", "path": "notes/a.txt"}); rec.Code != 201 {
		t.Fatalf("create file: %d %s", rec.Code, rec.Body.String())
	}
	if rec := request(t, h, "PUT", "/api/projects/"+projectID+"/files/content", map[string]any{"path": "notes/a.txt", "content": "hello"}); rec.Code != 200 {
		t.Fatalf("write file: %d %s", rec.Code, rec.Body.String())
	}
	file := decode[map[string]any](t, request(t, h, "GET", "/api/projects/"+projectID+"/files/content?path=notes/a.txt", nil))
	if file["content"] != "hello" {
		t.Fatalf("file = %#v", file)
	}
	if rec := request(t, h, "GET", "/api/projects/"+projectID+"/files/content?path=../escape", nil); rec.Code != 400 {
		t.Fatalf("path escape status = %d", rec.Code)
	}

	if rec := request(t, h, "PUT", "/api/chats/"+chatID+"/summary", map[string]any{"summary": "handoff"}); rec.Code != 200 {
		t.Fatalf("put summary: %d %s", rec.Code, rec.Body.String())
	}
	summary := decode[map[string]any](t, request(t, h, "GET", "/api/chats/"+chatID+"/summary", nil))
	if summary["summary"] != "handoff" {
		t.Fatalf("summary = %#v", summary)
	}

	if rec := request(t, h, "PUT", "/api/settings/retry", map[string]any{"enabled": true, "unlimited": false, "maxRetries": 5, "baseDelayMs": 10, "maxDelayMs": 20, "multiplier": 2.0, "jitter": false, "retryOnNetwork": true, "retryOnServerErrors": true, "retryOnStatusCodes": []int{429}, "honorRetryAfter": true}); rec.Code != 200 {
		t.Fatalf("put retry: %d %s", rec.Code, rec.Body.String())
	}
	retry := decode[map[string]any](t, request(t, h, "GET", "/api/settings/retry", nil))
	if retry["maxRetries"] != float64(5) {
		t.Fatalf("retry = %#v", retry)
	}

	rec := request(t, h, "GET", "/", nil)
	if rec.Code != 200 || !bytes.Contains(rec.Body.Bytes(), []byte("<!doctype html>")) {
		t.Fatalf("static index: %d %s", rec.Code, rec.Body.String())
	}
}

func TestUiStateAndBrowserModelReferences(t *testing.T) {
	h := testServer(t)
	project := decode[map[string]any](t, request(t, h, "POST", "/api/projects", map[string]any{"name": "ui-demo"}))
	projectID, _ := project["id"].(string)
	chats := decode[[]map[string]any](t, request(t, h, "GET", "/api/projects/"+projectID+"/chats", nil))
	chatID, _ := chats[0]["id"].(string)

	if rec := request(t, h, "PUT", "/api/ui-state", map[string]any{"key": "preview.window", "value": map[string]any{"x": 12, "y": 34, "width": 800, "height": 600}}); rec.Code != 200 {
		t.Fatalf("put ui state: %d %s", rec.Code, rec.Body.String())
	}
	values := decode[map[string]any](t, request(t, h, "GET", "/api/ui-state", nil))
	window, _ := values["preview.window"].(map[string]any)
	if window["width"] != float64(800) {
		t.Fatalf("ui state = %#v", values)
	}

	if rec := request(t, h, "PATCH", "/api/chats/"+chatID, map[string]any{"modelId": "browser-model", "clientModel": true}); rec.Code != 200 {
		t.Fatalf("client model update: %d %s", rec.Code, rec.Body.String())
	}
	updated := decode[map[string]any](t, request(t, h, "GET", "/api/chats/"+chatID, nil))
	if updated["modelId"] != "browser-model" {
		t.Fatalf("chat = %#v", updated)
	}
	if rec := request(t, h, "PATCH", "/api/chats/"+chatID, map[string]any{"modelId": "unknown-model"}); rec.Code != 404 {
		t.Fatalf("unknown host model status = %d", rec.Code)
	}
}

func TestKnowledgeSummaryAcceptsBrowserOverrides(t *testing.T) {
	h := testServer(t)
	project := decode[map[string]any](t, request(t, h, "POST", "/api/projects", map[string]any{"name": "knowledge-demo"}))
	projectID, _ := project["id"].(string)

	if rec := request(t, h, "POST", "/api/projects/"+projectID+"/knowledge/summary", map[string]any{"modelId": "unknown-model"}); rec.Code != 404 {
		t.Fatalf("unknown host model status = %d", rec.Code)
	}
	if rec := request(t, h, "POST", "/api/projects/"+projectID+"/knowledge/summary", map[string]any{
		"modelId":  "browser-model",
		"provider": map[string]any{"baseUrl": "http://127.0.0.1:1/v1", "apiKey": "secret"},
		"model":    map[string]any{"id": "browser-model", "name": "Browser", "modelId": "remote-model", "contextWindow": 128000},
	}); rec.Code != 200 {
		t.Fatalf("knowledge summary with overrides: %d %s", rec.Code, rec.Body.String())
	}
	entries := decode[[]map[string]any](t, request(t, h, "GET", "/api/projects/"+projectID+"/knowledge", nil))
	if len(entries) != 1 || entries[0]["source"] != "generated" {
		t.Fatalf("knowledge entries = %#v", entries)
	}
	providers := decode[[]map[string]any](t, request(t, h, "GET", "/api/providers", nil))
	models := decode[[]map[string]any](t, request(t, h, "GET", "/api/models", nil))
	if len(providers) != 0 || len(models) != 0 {
		t.Fatalf("host providers/models changed: %#v %#v", providers, models)
	}
}

func TestProviderKeyRedactionAndMCPLSPResponses(t *testing.T) {
	h := testServer(t)
	provider := decode[map[string]any](t, request(t, h, "POST", "/api/providers", map[string]any{"name": "mock", "baseUrl": "http://localhost:1/v1", "apiKey": "secret"}))
	if _, leaked := provider["apiKey"]; leaked || provider["hasKey"] != true {
		t.Fatalf("provider = %#v", provider)
	}

	rec := request(t, h, "POST", "/api/mcp", map[string]any{"name": "demo", "transport": "stdio", "command": "cat", "args": []string{}})
	if rec.Code != 201 {
		t.Fatalf("mcp create: %d %s", rec.Code, rec.Body.String())
	}
	servers := decode[[]map[string]any](t, rec)
	if len(servers) != 1 || servers[0]["name"] != "demo" || servers[0]["status"] == "" {
		t.Fatalf("mcp response = %#v", servers)
	}
	if rec := request(t, h, "POST", "/api/mcp", map[string]any{"name": "bad", "transport": "stdio"}); rec.Code != 400 {
		t.Fatalf("invalid mcp status = %d", rec.Code)
	}
	if rec := request(t, h, "DELETE", "/api/mcp/demo", nil); rec.Code != 200 {
		t.Fatalf("mcp delete: %d %s", rec.Code, rec.Body.String())
	}

	rec = request(t, h, "POST", "/api/lsp", map[string]any{"name": "missing", "command": "definitely-not-a-real-binary", "extensions": []string{"go"}})
	if rec.Code != 201 {
		t.Fatalf("lsp create: %d %s", rec.Code, rec.Body.String())
	}
	lspServers := decode[[]map[string]any](t, rec)
	if len(lspServers) != 1 || lspServers[0]["status"] != "error" {
		t.Fatalf("lsp response = %#v", lspServers)
	}
}
