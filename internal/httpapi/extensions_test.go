package httpapi

import (
	"bufio"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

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

// TestHTTPExtensionHelperProcess is not a real test: the server spawns this
// test binary as a minimal JSON-RPC extension child process.
func TestHTTPExtensionHelperProcess(t *testing.T) {
	if !slices.Contains(os.Args, "ks-http-extension-helper") {
		return
	}
	scanner := bufio.NewScanner(os.Stdin)
	scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	send := func(message any) {
		data, _ := json.Marshal(message)
		_, _ = os.Stdout.Write(append(data, '\n'))
	}
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var request struct {
			ID     any            `json:"id"`
			Method string         `json:"method"`
			Params map[string]any `json:"params"`
		}
		if err := json.Unmarshal([]byte(line), &request); err != nil {
			continue
		}
		reply := func(result any) {
			send(map[string]any{"jsonrpc": "2.0", "id": request.ID, "result": result})
		}
		switch request.Method {
		case "initialize":
			reply(map[string]any{
				"protocolVersion": 1, "name": "http-test",
				"capabilities": map[string]any{"tools": true, "hooks": true},
			})
		case "tools/list":
			reply(map[string]any{"tools": []any{}})
		case "hook":
			record, _ := json.Marshal(map[string]any{
				"name": request.Params["name"], "projectPath": request.Params["projectPath"],
				"data": request.Params["data"],
			})
			dir := os.Getenv("KS_EXTENSION_DIR")
			if file, err := os.OpenFile(filepath.Join(dir, "hooks.log"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644); err == nil {
				_, _ = file.Write(append(record, '\n'))
				_ = file.Close()
			}
			reply(map[string]any{"ok": true})
		default:
			reply(map[string]any{"ok": true})
		}
	}
	os.Exit(0)
}

type extensionTestServer struct {
	handler http.Handler
	cfg     *config.Config
	ext     *extensions.Host
}

func newExtensionTestServer(t *testing.T, setup func(extDir string)) extensionTestServer {
	t.Helper()
	root := t.TempDir()
	cfg := &config.Config{
		Root:            root,
		ConfigDir:       filepath.Join(root, ".ks-agent"),
		Workspace:       filepath.Join(root, "projects"),
		ExtensionsDir:   filepath.Join(root, "extensions"),
		DBPath:          filepath.Join(root, "storage", "ksagent.db"),
		DBManagedByEnv:  true,
		SkillsDirs:      []string{filepath.Join(root, ".ks-agent", "skills")},
		MCPFile:         filepath.Join(root, ".ks-agent", "mcp.json"),
		LSPFile:         filepath.Join(root, ".ks-agent", "lsp.json"),
		DistDir:         filepath.Join(root, "dist"),
		PreviewBind:     "127.0.0.1",
		ToolOutputLimit: 30000,
	}
	for _, dir := range []string{cfg.ConfigDir, cfg.Workspace, cfg.ExtensionsDir, cfg.SkillsDirs[0], cfg.DistDir} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if setup != nil {
		setup(cfg.ExtensionsDir)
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
	handler := New(cfg, st, sk, mc, ls, pv, and, &backup.Service{Store: st}, kn, run, terminal.New(), ext).Handler()
	return extensionTestServer{handler: handler, cfg: cfg, ext: ext}
}

func writeHTTPTestExtension(t *testing.T, extDir, dirName string, manifest any) {
	t.Helper()
	dir := filepath.Join(extDir, dirName)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	var data []byte
	var err error
	if raw, ok := manifest.(string); ok {
		data = []byte(raw)
	} else {
		data, err = json.MarshalIndent(manifest, "", "  ")
		if err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(dir, "extension.json"), data, 0o644); err != nil {
		t.Fatal(err)
	}
}

func httpExtensionManifest(t *testing.T, name string, tools, hooks []any) map[string]any {
	t.Helper()
	return map[string]any{
		"name":        name,
		"version":     "2.0.0",
		"description": "HTTP test extension " + name,
		"command":     []string{"true"},
		"tools":       tools,
		"hooks":       hooks,
	}
}

func TestExtensionsRoutesHealthConfigAndReload(t *testing.T) {
	srv := newExtensionTestServer(t, func(extDir string) {
		writeHTTPTestExtension(t, extDir, "alpha", httpExtensionManifest(t, "alpha", []any{
			map[string]any{"name": "echo", "description": "Echo"},
		}, []any{"project.open"}))
		writeHTTPTestExtension(t, extDir, "broken", "{not json")
	})

	rec := request(t, srv.handler, "GET", "/api/extensions", nil)
	if rec.Code != 200 {
		t.Fatalf("list extensions: %d %s", rec.Code, rec.Body.String())
	}
	list := decode[[]map[string]any](t, rec)
	if len(list) != 2 || list[0]["name"] != "alpha" || list[1]["name"] != "broken" {
		t.Fatalf("extensions = %#v", list)
	}
	if list[0]["status"] != "stopped" || list[0]["version"] != "2.0.0" || list[0]["description"] != "HTTP test extension alpha" {
		t.Fatalf("alpha = %#v", list[0])
	}
	tools, _ := list[0]["tools"].([]any)
	if len(tools) != 1 || tools[0].(map[string]any)["name"] != "echo" {
		t.Fatalf("alpha tools = %#v", list[0]["tools"])
	}
	if hooks, _ := list[0]["hooks"].([]any); len(hooks) != 1 || hooks[0] != "project.open" {
		t.Fatalf("alpha hooks = %#v", list[0]["hooks"])
	}
	if list[1]["status"] != "error" || list[1]["error"] == "" {
		t.Fatalf("broken = %#v", list[1])
	}

	rec = request(t, srv.handler, "GET", "/api/extensions/alpha", nil)
	if rec.Code != 200 {
		t.Fatalf("get alpha: %d %s", rec.Code, rec.Body.String())
	}
	alpha := decode[map[string]any](t, rec)
	if alpha["name"] != "alpha" || alpha["status"] != "stopped" {
		t.Fatalf("get alpha body = %#v", alpha)
	}
	rec = request(t, srv.handler, "GET", "/api/extensions/missing", nil)
	if rec.Code != 404 || !strings.Contains(rec.Body.String(), "extension not found") {
		t.Fatalf("missing extension = %d %s", rec.Code, rec.Body.String())
	}

	health := decode[map[string]any](t, request(t, srv.handler, "GET", "/api/health", nil))
	if health["extensions"] != float64(2) || health["ok"] != true {
		t.Fatalf("health = %#v", health)
	}
	publicCfg := decode[map[string]any](t, request(t, srv.handler, "GET", "/api/config", nil))
	configExtensions, _ := publicCfg["extensions"].([]any)
	if len(configExtensions) != 2 {
		t.Fatalf("config extensions = %#v", publicCfg["extensions"])
	}

	writeHTTPTestExtension(t, srv.cfg.ExtensionsDir, "beta", httpExtensionManifest(t, "beta", nil, nil))
	reloaded := decode[[]map[string]any](t, request(t, srv.handler, "POST", "/api/extensions/reload", nil))
	names := make([]string, len(reloaded))
	for i, item := range reloaded {
		names[i], _ = item["name"].(string)
	}
	if !slices.Equal(names, []string{"alpha", "beta", "broken"}) {
		t.Fatalf("reloaded names = %v", names)
	}
	health = decode[map[string]any](t, request(t, srv.handler, "GET", "/api/health", nil))
	if health["extensions"] != float64(3) {
		t.Fatalf("health after reload = %#v", health)
	}
}

func TestCreateProjectRunsProjectOpenHook(t *testing.T) {
	helperBin, err := filepath.Abs(os.Args[0])
	if err != nil {
		t.Fatal(err)
	}
	srv := newExtensionTestServer(t, func(extDir string) {
		writeHTTPTestExtension(t, extDir, "hooks", map[string]any{
			"name":        "hooks",
			"version":     "1.0.0",
			"description": "Hook test extension",
			"command":     []string{helperBin, "-test.run=^TestHTTPExtensionHelperProcess$", "--", "ks-http-extension-helper"},
			"tools":       []any{},
			"hooks":       []any{"project.open"},
			"timeoutMs":   5000,
		})
	})

	rec := request(t, srv.handler, "POST", "/api/projects", map[string]any{"name": "hook-demo"})
	if rec.Code != 201 {
		t.Fatalf("create project: %d %s", rec.Code, rec.Body.String())
	}
	project := decode[map[string]any](t, rec)
	projectID, _ := project["id"].(string)
	projectPath, _ := project["path"].(string)
	if projectID == "" || projectPath == "" {
		t.Fatalf("project = %#v", project)
	}

	logPath := filepath.Join(srv.cfg.ExtensionsDir, "hooks", "hooks.log")
	var data []byte
	deadline := time.Now().Add(5 * time.Second)
	for {
		if raw, err := os.ReadFile(logPath); err == nil && len(strings.TrimSpace(string(raw))) > 0 {
			data = raw
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("project.open hook was not called; extensions=%#v", srv.ext.List())
		}
		time.Sleep(20 * time.Millisecond)
	}
	var record map[string]any
	if err := json.Unmarshal([]byte(strings.TrimSpace(string(data))), &record); err != nil {
		t.Fatalf("hook record %q: %v", data, err)
	}
	if record["name"] != "project.open" || record["projectPath"] != projectPath {
		t.Fatalf("hook record = %#v", record)
	}
	hookData, _ := record["data"].(map[string]any)
	if hookData["projectId"] != projectID || hookData["name"] != "hook-demo" {
		t.Fatalf("hook data = %#v", hookData)
	}

	// Sanity check that the running extension reports ready through the API.
	list := decode[[]map[string]any](t, request(t, srv.handler, "GET", "/api/extensions", nil))
	if len(list) != 1 || list[0]["name"] != "hooks" || list[0]["status"] != "ready" {
		t.Fatalf("extensions after hook = %#v", list)
	}
}
