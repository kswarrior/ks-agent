package httpapi

import (
	"net/http"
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

type androidTestServer struct {
	handler http.Handler
	cfg     *config.Config
	store   *store.Store
	android *android.Manager
}

func newAndroidTestServer(t *testing.T) androidTestServer {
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
	for _, dir := range []string{cfg.ConfigDir, cfg.Workspace, cfg.SkillsDirs[0], cfg.DistDir} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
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
	t.Cleanup(and.Close)
	kn := knowledge.New(st)
	ext := extensions.New(cfg)
	run := agentrunner.New(cfg, st, sk, mc, ls, pv, and, kn, ext)
	t.Cleanup(run.Close)
	handler := New(cfg, st, sk, mc, ls, pv, and, &backup.Service{Store: st}, kn, run, terminal.New(), ext).Handler()
	return androidTestServer{handler: handler, cfg: cfg, store: st, android: and}
}

func TestAndroidStatusStoppedWithoutSession(t *testing.T) {
	srv := newAndroidTestServer(t)
	project := decode[map[string]any](t, request(t, srv.handler, "POST", "/api/projects", map[string]any{"name": "android-demo"}))
	projectID, _ := project["id"].(string)

	rec := request(t, srv.handler, "GET", "/api/projects/"+projectID+"/android", nil)
	if rec.Code != 200 {
		t.Fatalf("status = %d %s", rec.Code, rec.Body.String())
	}
	status := decode[map[string]any](t, rec)
	if status["status"] != "stopped" {
		t.Fatalf("status = %v", status["status"])
	}
	if _, ok := status["token"]; ok {
		t.Fatal("token must not be present without a session")
	}
}

func TestAndroidStopWithoutSession(t *testing.T) {
	srv := newAndroidTestServer(t)
	project := decode[map[string]any](t, request(t, srv.handler, "POST", "/api/projects", map[string]any{"name": "android-demo"}))
	projectID, _ := project["id"].(string)

	rec := request(t, srv.handler, "POST", "/api/projects/"+projectID+"/android/stop", nil)
	if rec.Code != 200 {
		t.Fatalf("stop = %d %s", rec.Code, rec.Body.String())
	}
	status := decode[map[string]any](t, rec)
	if status["status"] != "stopped" {
		t.Fatalf("status = %v", status["status"])
	}
}

func TestAndroidControlRoutesRequireSession(t *testing.T) {
	srv := newAndroidTestServer(t)
	project := decode[map[string]any](t, request(t, srv.handler, "POST", "/api/projects", map[string]any{"name": "android-demo"}))
	projectID, _ := project["id"].(string)

	if rec := request(t, srv.handler, "POST", "/api/projects/"+projectID+"/android/input", map[string]any{"type": "tap", "x": 1, "y": 1}); rec.Code != 404 {
		t.Fatalf("input = %d %s", rec.Code, rec.Body.String())
	}
	if rec := request(t, srv.handler, "GET", "/api/projects/"+projectID+"/android/frame", nil); rec.Code != 404 {
		t.Fatalf("frame = %d %s", rec.Code, rec.Body.String())
	}
	if rec := request(t, srv.handler, "GET", "/api/projects/"+projectID+"/android/stream", nil); rec.Code != 404 {
		t.Fatalf("stream = %d %s", rec.Code, rec.Body.String())
	}
}

func TestAndroidUnknownProject(t *testing.T) {
	srv := newAndroidTestServer(t)
	if rec := request(t, srv.handler, "GET", "/api/projects/does-not-exist/android", nil); rec.Code != 404 {
		t.Fatalf("status = %d %s", rec.Code, rec.Body.String())
	}
	if rec := request(t, srv.handler, "POST", "/api/projects/does-not-exist/android/stop", nil); rec.Code != 404 {
		t.Fatalf("stop = %d %s", rec.Code, rec.Body.String())
	}
}

func TestAndroidDeleteProjectStopsManagerSession(t *testing.T) {
	srv := newAndroidTestServer(t)
	project := decode[map[string]any](t, request(t, srv.handler, "POST", "/api/projects", map[string]any{"name": "android-demo"}))
	projectID, _ := project["id"].(string)
	if srv.android.Token(projectID) != "" {
		t.Fatal("unexpected session before delete")
	}
	rec := request(t, srv.handler, "DELETE", "/api/projects/"+projectID, nil)
	if rec.Code != 200 {
		t.Fatalf("delete = %d %s", rec.Code, rec.Body.String())
	}
	if rec := request(t, srv.handler, "GET", "/api/projects/"+projectID+"/android", nil); rec.Code != 404 {
		t.Fatalf("status after delete = %d %s", rec.Code, rec.Body.String())
	}
}
