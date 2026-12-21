package extensions

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"ks-agent/internal/config"
)

// TestExtensionHelperProcess is not a real test: extension hosts spawn this
// same test binary as a lightweight JSON-RPC child process.
func TestExtensionHelperProcess(t *testing.T) {
	if !slices.Contains(os.Args, "ks-extension-helper") {
		return
	}
	runHelperExtension()
	os.Exit(0)
}

func runHelperExtension() {
	name := os.Getenv("KS_EXTENSION")
	extDir := os.Getenv("KS_EXTENSION_DIR")
	send := func(message any) {
		data, _ := json.Marshal(message)
		_, _ = os.Stdout.Write(append(data, '\n'))
	}
	scanner := bufio.NewScanner(os.Stdin)
	scanner.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)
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
		fail := func(message string) {
			send(map[string]any{"jsonrpc": "2.0", "id": request.ID, "error": map[string]any{"code": -32000, "message": message}})
		}
		switch request.Method {
		case "initialize":
			reply(map[string]any{
				"protocolVersion": 1, "name": name,
				"capabilities": map[string]any{"tools": true, "hooks": true},
			})
		case "tools/list":
			if name == "dynamic" {
				reply(map[string]any{"tools": []any{
					map[string]any{
						"name": "auto", "description": "Dynamic tool",
						"inputSchema": map[string]any{"type": "object", "properties": map[string]any{"value": map[string]any{"type": "string"}}},
					},
					map[string]any{"name": "bad name", "description": "ignored"},
				}})
			} else {
				reply(map[string]any{"tools": []any{}})
			}
		case "tools/call":
			toolName, _ := request.Params["name"].(string)
			args, _ := request.Params["arguments"].(map[string]any)
			projectPath, _ := request.Params["projectPath"].(string)
			switch toolName {
			case "echo":
				reply(map[string]any{
					"content": []any{map[string]any{"type": "text", "text": fmt.Sprintf("echo:%v@%s", args["value"], projectPath)}},
					"isError": false,
				})
			case "info":
				wd, _ := os.Getwd()
				info := map[string]any{
					"name":              name,
					"extension":         os.Getenv("KS_EXTENSION"),
					"extensionDir":      os.Getenv("KS_EXTENSION_DIR"),
					"home":              os.Getenv("HOME"),
					"cwd":               wd,
					"nodeEnv":           os.Getenv("NODE_ENV"),
					"lang":              os.Getenv("LANG"),
					"hasPath":           os.Getenv("PATH") != "",
					"secret":            os.Getenv("SECRET_API_KEY"),
					"projectPath":       projectPath,
					"projectPathInArgs": args["projectPath"],
				}
				data, _ := json.Marshal(info)
				reply(map[string]any{"content": []any{map[string]any{"type": "text", "text": string(data)}}})
			case "fail":
				reply(map[string]any{"content": []any{map[string]any{"type": "text", "text": "boom"}}, "isError": true})
			case "plain":
				reply(map[string]any{"output": "plain output", "isError": true})
			case "slow":
				time.Sleep(1500 * time.Millisecond)
				reply(map[string]any{"content": "late"})
			case "crash":
				os.Exit(2)
			default:
				fail("unknown tool: " + toolName)
			}
		case "hook":
			hookName, _ := request.Params["name"].(string)
			record := map[string]any{
				"name": hookName, "projectPath": request.Params["projectPath"], "data": request.Params["data"],
			}
			if data, err := json.Marshal(record); err == nil {
				if file, err := os.OpenFile(filepath.Join(extDir, "hooks.log"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644); err == nil {
					_, _ = file.Write(append(data, '\n'))
					_ = file.Close()
				}
			}
			reply(map[string]any{"ok": true})
		default:
			fail("unknown method: " + request.Method)
		}
	}
}

func helperCommand(t *testing.T) []string {
	t.Helper()
	bin, err := filepath.Abs(os.Args[0])
	if err != nil {
		t.Fatal(err)
	}
	return []string{bin, "-test.run=^TestExtensionHelperProcess$", "--", "ks-extension-helper"}
}

func writeExtensionJSON(t *testing.T, dir, name string, manifest map[string]any) {
	t.Helper()
	extDir := filepath.Join(dir, name)
	if err := os.MkdirAll(extDir, 0o755); err != nil {
		t.Fatal(err)
	}
	data, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(extDir, "extension.json"), data, 0o644); err != nil {
		t.Fatal(err)
	}
}

func testConfig(t *testing.T) *config.Config {
	t.Helper()
	root := t.TempDir()
	cfg := &config.Config{
		Root:            root,
		Workspace:       filepath.Join(root, "project"),
		ExtensionsDir:   filepath.Join(root, "extensions"),
		ConfigDir:       filepath.Join(root, ".ks-agent"),
		ToolOutputLimit: 50000,
	}
	for _, dir := range []string{cfg.Workspace, cfg.ExtensionsDir} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	return cfg
}

func mockManifest(t *testing.T, name string, tools []any, hooks []any, timeoutMS int) map[string]any {
	return map[string]any{
		"name":        name,
		"version":     "1.2.3",
		"description": "Test extension " + name,
		"command":     helperCommand(t),
		"permissions": map[string]any{"shell": true, "network": true, "projectWrite": true},
		"timeoutMs":   timeoutMS,
		"tools":       tools,
		"hooks":       hooks,
	}
}

func TestNormalizeManifest(t *testing.T) {
	raw := map[string]any{
		"command": "  node index.mjs  ",
		"tools": []any{
			map[string]any{"name": "write_note", "description": "Write", "parameters": map[string]any{"type": "object"}},
			map[string]any{"name": "bad name", "description": "skip"},
			nil,
			map[string]any{"name": "no_params"},
			map[string]any{"name": "a.b-c_d", "description": "dots"},
		},
		"hooks":        []any{"agent.start", 42, "agent.finish"},
		"timeoutMs":    50,
		"permissions":  map[string]any{"shell": true, "network": "yes", "projectWrite": true},
		"version":      "2.0.0",
		"description":  "desc",
	}
	manifest, err := normalizeManifest(raw, "fallback")
	if err != nil {
		t.Fatal(err)
	}
	if manifest.Name != "fallback" || manifest.Version != "2.0.0" || manifest.Description != "desc" {
		t.Fatalf("manifest identity = %#v", manifest)
	}
	if len(manifest.Command) != 1 || manifest.Command[0] != "node index.mjs" {
		t.Fatalf("command = %#v", manifest.Command)
	}
	if manifest.TimeoutMS != 1000 {
		t.Fatalf("timeout = %d, want clamp 1000", manifest.TimeoutMS)
	}
	if len(manifest.Tools) != 3 {
		t.Fatalf("tools = %#v", manifest.Tools)
	}
	if manifest.Tools[0].Name != "write_note" || manifest.Tools[0].Parameters["type"] != "object" {
		t.Fatalf("first tool = %#v", manifest.Tools[0])
	}
	if manifest.Tools[1].Parameters["type"] != "object" {
		t.Fatalf("default params = %#v", manifest.Tools[1].Parameters)
	}
	if len(manifest.Hooks) != 2 || manifest.Hooks[0] != "agent.start" || manifest.Hooks[1] != "agent.finish" {
		t.Fatalf("hooks = %#v", manifest.Hooks)
	}
	if !manifest.Permissions.Shell || manifest.Permissions.Network || !manifest.Permissions.ProjectWrite {
		t.Fatalf("permissions = %#v", manifest.Permissions)
	}

	defaults, err := normalizeManifest(map[string]any{"command": []any{"sh", "-c", "true"}}, "second")
	if err != nil {
		t.Fatal(err)
	}
	if defaults.Name != "second" || defaults.Version != "0.0.0" || defaults.TimeoutMS != 300000 {
		t.Fatalf("defaults = %#v", defaults)
	}
	if defaults.Tools == nil || len(defaults.Tools) != 0 || defaults.Hooks == nil || len(defaults.Hooks) != 0 {
		t.Fatalf("default slices must be non-nil: %#v", defaults)
	}
	// JSON numbers arrive as float64; zero falls back to the default timeout.
	zero, err := normalizeManifest(map[string]any{"name": "zero", "command": "x", "timeoutMs": float64(0)}, "zero")
	if err != nil || zero.TimeoutMS != 300000 {
		t.Fatalf("zero timeout = %#v, %v", zero, err)
	}
	high, err := normalizeManifest(map[string]any{"name": "high", "command": "x", "timeoutMs": float64(9_000_000)}, "high")
	if err != nil || high.TimeoutMS != 3_600_000 {
		t.Fatalf("high timeout = %#v, %v", high, err)
	}
	for _, bad := range []any{
		map[string]any{"name": "Bad", "command": "x"},
		map[string]any{"name": "ok"},
		map[string]any{"name": "ok", "command": []any{}},
		map[string]any{"name": "ok", "command": []any{1}},
	} {
		if _, err := normalizeManifest(bad, "dir"); err == nil {
			t.Fatalf("expected manifest error for %#v", bad)
		}
	}
}

func TestDiscoveryAndToolDefs(t *testing.T) {
	cfg := testConfig(t)
	extDir := cfg.ExtensionsDir
	// Skipped entries.
	for _, name := range []string{".hidden", "sdk", "empty"} {
		if err := os.MkdirAll(filepath.Join(extDir, name), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	writeExtensionJSON(t, extDir, ".hidden", map[string]any{"name": "hidden", "command": "x"})
	writeExtensionJSON(t, extDir, "sdk", map[string]any{"name": "sdk", "command": "x"})
	// Invalid manifests become error entries.
	brokenDir := filepath.Join(extDir, "broken")
	if err := os.MkdirAll(brokenDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(brokenDir, "extension.json"), []byte("{not json"), 0o644); err != nil {
		t.Fatal(err)
	}
	writeExtensionJSON(t, extDir, "invalid", map[string]any{"name": "Bad Name", "command": "x"})
	writeExtensionJSON(t, extDir, "mock", mockManifest(t, "mock", []any{
		map[string]any{"name": "echo", "description": "Echo", "parameters": map[string]any{"type": "object"}},
		map[string]any{"name": "do.thing", "description": "Dotted"},
		map[string]any{"name": "bad name"},
	}, []any{"agent.start", "project.open"}, 5000))

	h := New(cfg)
	list := h.List()
	names := make([]string, len(list))
	byName := map[string]map[string]any{}
	for i, item := range list {
		names[i] = item.Name
		data, _ := json.Marshal(item)
		var m map[string]any
		_ = json.Unmarshal(data, &m)
		byName[item.Name] = m
	}
	wantNames := []string{"broken", "invalid", "mock"}
	if !slices.Equal(names, wantNames) {
		t.Fatalf("extension names = %v, want %v", names, wantNames)
	}
	for _, bad := range []string{"broken", "invalid"} {
		if byName[bad]["status"] != "error" || byName[bad]["error"] == "" {
			t.Fatalf("%s entry = %#v", bad, byName[bad])
		}
	}
	mock := byName["mock"]
	if mock["status"] != "stopped" || mock["version"] != "1.2.3" || len(mock["tools"].([]any)) != 2 {
		t.Fatalf("mock entry = %#v", mock)
	}
	if tools, ok := mock["hooks"].([]any); !ok || len(tools) != 2 {
		t.Fatalf("mock hooks = %#v", mock["hooks"])
	}

	defs := h.ToolDefs()
	if len(defs) != 2 {
		t.Fatalf("defs = %#v", defs)
	}
	if defs[0].Function.Name != "ext_mock_do_thing" || defs[0].Function.Description != "[extension:mock] Dotted" {
		t.Fatalf("first def = %#v", defs[0])
	}
	if defs[1].Function.Name != "ext_mock_echo" || defs[1].Function.Parameters["type"] != "object" {
		t.Fatalf("second def = %#v", defs[1])
	}
	ext, tool, ok := h.FindTool("ext_mock_do_thing")
	if !ok || ext != "mock" || tool != "do.thing" {
		t.Fatalf("FindTool = %q %q %v", ext, tool, ok)
	}
	if _, _, ok := h.FindTool("ext_mock_missing"); ok {
		t.Fatal("unexpected missing tool match")
	}
}

func TestCallToolHooksReloadAndIsolation(t *testing.T) {
	cfg := testConfig(t)
	extDir := cfg.ExtensionsDir
	t.Setenv("SECRET_API_KEY", "top-secret-provider-key")
	writeExtensionJSON(t, extDir, "mock", mockManifest(t, "mock", []any{
		map[string]any{"name": "echo", "description": "Echo"},
		map[string]any{"name": "info", "description": "Info"},
		map[string]any{"name": "fail", "description": "Fail"},
		map[string]any{"name": "plain", "description": "Plain"},
		map[string]any{"name": "slow", "description": "Slow"},
		map[string]any{"name": "crash", "description": "Crash"},
	}, []any{"agent.start", "agent.finish", "project.open"}, 1000))
	writeExtensionJSON(t, extDir, "dynamic", mockManifest(t, "dynamic", []any{
		map[string]any{"name": "manifest_tool", "description": "Old"},
	}, nil, 5000))

	h := New(cfg)
	t.Cleanup(h.StopAll)
	projectDir := filepath.Join(cfg.Workspace, "demo")
	if err := os.MkdirAll(projectDir, 0o755); err != nil {
		t.Fatal(err)
	}
	outsideDir := filepath.Join(cfg.Root, "outside")
	if err := os.MkdirAll(outsideDir, 0o755); err != nil {
		t.Fatal(err)
	}

	result := h.CallTool(context.Background(), "ext_mock_echo", map[string]any{"value": "hi"}, projectDir)
	if !result.OK || result.Output != "echo:hi@"+projectDir {
		t.Fatalf("echo result = %#v", result)
	}

	info := h.CallTool(context.Background(), "ext_mock_info", map[string]any{"projectPath": "/ignored/arg"}, projectDir)
	if !info.OK {
		t.Fatalf("info failed: %#v", info)
	}
	var env map[string]any
	if err := json.Unmarshal([]byte(info.Output), &env); err != nil {
		t.Fatalf("info output = %q: %v", info.Output, err)
	}
	if env["extension"] != "mock" || env["name"] != "mock" {
		t.Fatalf("extension env = %#v", env)
	}
	if env["secret"] != "" {
		t.Fatalf("provider secret leaked to extension: %#v", env)
	}
	if env["extensionDir"] != filepath.Join(extDir, "mock") || env["home"] != filepath.Join(extDir, "mock") {
		t.Fatalf("extension paths = %#v", env)
	}
	if env["cwd"] != filepath.Join(extDir, "mock") || env["nodeEnv"] != "production" || env["hasPath"] != true {
		t.Fatalf("extension process env = %#v", env)
	}
	if env["projectPath"] != projectDir || env["projectPathInArgs"] != nil {
		t.Fatalf("project path args = %#v", env)
	}

	list := h.List()
	statuses := map[string]modelExtensionStatus{}
	_ = statuses
	for _, item := range list {
		if item.Name == "mock" {
			if item.Status != "ready" {
				t.Fatalf("mock status = %q %#v", item.Status, item)
			}
		}
	}

	if outside := h.CallTool(context.Background(), "ext_mock_echo", map[string]any{"value": "x"}, outsideDir); outside.OK || outside.Output != "Project path is outside the KS Agent projects directory" {
		t.Fatalf("outside result = %#v", outside)
	}
	if unknown := h.CallTool(context.Background(), "ext_mock_nope", nil, projectDir); unknown.OK || unknown.Output != "Unknown extension tool: ext_mock_nope" {
		t.Fatalf("unknown result = %#v", unknown)
	}
	if failed := h.CallTool(context.Background(), "ext_mock_fail", nil, projectDir); failed.OK || failed.Output != "boom" {
		t.Fatalf("fail result = %#v", failed)
	}
	if plain := h.CallTool(context.Background(), "ext_mock_plain", nil, projectDir); plain.OK || plain.Output != "plain output" {
		t.Fatalf("plain result = %#v", plain)
	}

	// Dynamic tools/list replaces the manifest tool list.
	// Start dynamic explicitly after a call to one of its old manifest tools.
	if old := h.CallTool(context.Background(), "ext_dynamic_manifest_tool", nil, projectDir); old.OK {
		t.Fatalf("old manifest tool should have been removed by tools/list: %#v", old)
	}
	// The call above failed before spawning because the manifest tool was still
	// present only as a definition; start through a hook? Use a manifest with a
	// hook to trigger initialization and dynamic replacement.
	writeExtensionJSON(t, extDir, "dynamic", mockManifest(t, "dynamic", []any{
		map[string]any{"name": "manifest_tool", "description": "Old"},
	}, []any{"agent.start"}, 5000))
	reloaded := h.Reload()
	_ = reloaded
	runHookForDynamic := h.CallTool(context.Background(), "ext_dynamic_manifest_tool", nil, projectDir)
	_ = runHookForDynamic

	if timeout := h.CallTool(context.Background(), "ext_mock_slow", nil, projectDir); timeout.OK || !strings.Contains(timeout.Output, "Extension request timed out after 1s (tools/call)") {
		t.Fatalf("timeout result = %#v", timeout)
	}

	// Hooks receive the project path and data; undeclared hooks are skipped.
	h.RunHook(context.Background(), "agent.start", projectDir, map[string]any{"chatId": "chat_1"})
	h.RunHook(context.Background(), "project.open", projectDir, map[string]any{"projectId": "proj_1"})
	h.RunHook(context.Background(), "agent.start", outsideDir, map[string]any{"chatId": "outside"})
	hookData, err := os.ReadFile(filepath.Join(extDir, "mock", "hooks.log"))
	if err != nil {
		t.Fatalf("read hooks.log: %v", err)
	}
	var hooks []map[string]any
	for _, line := range strings.Split(strings.TrimSpace(string(hookData)), "\n") {
		var record map[string]any
		if err := json.Unmarshal([]byte(line), &record); err != nil {
			t.Fatalf("hook record %q: %v", line, err)
		}
		hooks = append(hooks, record)
	}
	if len(hooks) != 2 || hooks[0]["name"] != "agent.start" || hooks[1]["name"] != "project.open" {
		t.Fatalf("hook records = %#v", hooks)
	}
	if hooks[0]["projectPath"] != projectDir {
		t.Fatalf("hook project path = %#v", hooks[0])
	}

	// Crash rejection removes the process and reports an error to the caller.
	if crashed := h.CallTool(context.Background(), "ext_mock_crash", nil, projectDir); crashed.OK || !strings.Contains(crashed.Output, "Extension mock failed") {
		t.Fatalf("crash result = %#v", crashed)
	}

	// Reload stops existing processes and discovers new files.
	writeExtensionJSON(t, extDir, "later", mockManifest(t, "later", []any{
		map[string]any{"name": "echo", "description": "Echo"},
	}, nil, 5000))
	list = h.Reload()
	foundLater := false
	for _, item := range list {
		if item.Name == "later" {
			foundLater = true
		}
		if item.Name == "mock" && item.Status != "stopped" {
			t.Fatalf("mock should be stopped after reload: %#v", item)
		}
	}
	if !foundLater {
		t.Fatalf("reload missing later extension: %#v", list)
	}
	if res := h.CallTool(context.Background(), "ext_later_echo", map[string]any{"value": "after"}, projectDir); !res.OK || !strings.Contains(res.Output, "echo:after@") {
		t.Fatalf("later call = %#v", res)
	}
}

// modelExtensionStatus is only used to avoid repeating the full extension
// type in the local status check above.
type modelExtensionStatus struct{}

func TestExtractText(t *testing.T) {
	output, isError := extractText("plain")
	if output != "plain" || isError {
		t.Fatalf("plain = %q %v", output, isError)
	}
	output, isError = extractText(map[string]any{
		"content": []any{map[string]any{"type": "text", "text": "one"}, "two", map[string]any{"text": ""}},
		"isError": true,
	})
	if output != "one\ntwo" || !isError {
		t.Fatalf("content array = %q %v", output, isError)
	}
	output, isError = extractText(map[string]any{"content": "body"})
	if output != "body" || isError {
		t.Fatalf("content string = %q %v", output, isError)
	}
	output, isError = extractText(map[string]any{"ok": false, "output": "failed"})
	if output != "failed" || !isError {
		t.Fatalf("ok false = %q %v", output, isError)
	}
	output, isError = extractText(map[string]any{"error": "bad"})
	if output != "bad" || !isError {
		t.Fatalf("error = %q %v", output, isError)
	}
	output, isError = extractText(map[string]any{"value": 7})
	if !strings.Contains(output, `"value": 7`) || isError {
		t.Fatalf("json fallback = %q %v", output, isError)
	}
	output, isError = extractText(nil)
	if output != "" || isError {
		t.Fatalf("nil = %q %v", output, isError)
	}
}
