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
	"ks-agent/internal/model"
)

// TestExtensionHelperProcess is not a real test: hosts spawn this same test
// binary as a lightweight JSON-RPC child process.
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
						"name": "auto", "description": "Dynamic auto",
						"inputSchema": map[string]any{
							"type":       "object",
							"properties": map[string]any{"value": map[string]any{"type": "string"}},
						},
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
					"name":         name,
					"extension":    os.Getenv("KS_EXTENSION"),
					"extensionDir": os.Getenv("KS_EXTENSION_DIR"),
					"home":         os.Getenv("HOME"),
					"cwd":          wd,
					"nodeEnv":      os.Getenv("NODE_ENV"),
					"lang":         os.Getenv("LANG"),
					"hasPath":      os.Getenv("PATH") != "",
					"secret":       os.Getenv("SECRET_API_KEY"),
					"providerKey":  os.Getenv("OPENAI_API_KEY"),
					"projectPath":  projectPath,
					"args":         args,
				}
				data, _ := json.Marshal(info)
				reply(map[string]any{"content": []any{map[string]any{"type": "text", "text": string(data)}}})
			case "fail":
				reply(map[string]any{"content": []any{map[string]any{"type": "text", "text": "boom"}}, "isError": true})
			case "plain":
				reply(map[string]any{"output": "plain output", "isError": true})
			case "rpc_error":
				fail("rpc says no")
			case "slow":
				if extDir != "" {
					_ = os.WriteFile(filepath.Join(extDir, "slow.started"), []byte(name), 0o644)
				}
				time.Sleep(1500 * time.Millisecond)
				reply(map[string]any{"content": "late"})
			case "crash":
				os.Exit(2)
			case "big":
				reply(map[string]any{"content": strings.Repeat("x", 120_000)})
			case "auto":
				reply(map[string]any{"content": fmt.Sprintf("auto:%v@%s", args["value"], projectPath)})
			case "fresh":
				reply(map[string]any{"content": "fresh-result"})
			default:
				fail("unknown tool: " + toolName)
			}
		case "hook":
			hookName, _ := request.Params["name"].(string)
			record := map[string]any{
				"name": hookName, "projectPath": request.Params["projectPath"],
				"data": request.Params["data"], "extension": name,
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

func writeExtensionJSON(t *testing.T, extRoot, dirName string, manifest map[string]any) {
	t.Helper()
	extDir := filepath.Join(extRoot, dirName)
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
		ToolOutputLimit: 50_000,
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
		"hooks":       []any{"agent.start", 42, "agent.finish"},
		"timeoutMs":   50,
		"permissions": map[string]any{"shell": true, "network": "yes", "projectWrite": true},
		"version":     "2.0.0",
		"description": "desc",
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
	zero, err := normalizeManifest(map[string]any{"name": "zero", "command": "x", "timeoutMs": float64(0)}, "zero")
	if err != nil || zero.TimeoutMS != 300000 {
		t.Fatalf("zero timeout = %#v, %v", zero, err)
	}
	high, err := normalizeManifest(map[string]any{"name": "high", "command": "x", "timeoutMs": float64(9_000_000)}, "high")
	if err != nil || high.TimeoutMS != 3_600_000 {
		t.Fatalf("high timeout = %#v, %v", high, err)
	}
	boolTimeout, err := normalizeManifest(map[string]any{"name": "bool", "command": "x", "timeoutMs": true}, "bool")
	if err != nil || boolTimeout.TimeoutMS != 1000 {
		t.Fatalf("bool timeout = %#v, %v", boolTimeout, err)
	}
	for _, bad := range []any{
		map[string]any{"name": "Bad", "command": "x"},
		map[string]any{"name": "ok"},
		map[string]any{"name": "ok", "command": []any{}},
		map[string]any{"name": "ok", "command": []any{1}},
		[]any{},
		nil,
	} {
		if _, err := normalizeManifest(bad, "dir"); err == nil {
			t.Fatalf("expected manifest error for %#v", bad)
		}
	}
}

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
	output, isError = extractText([]any{"a", "b"})
	if output != "[\n  \"a\",\n  \"b\"\n]" || isError {
		t.Fatalf("array fallback = %q %v", output, isError)
	}
	output, isError = extractText(nil)
	if output != "" || isError {
		t.Fatalf("nil = %q %v", output, isError)
	}
	output, isError = extractText(json.Number("42"))
	if output != "42" || isError {
		t.Fatalf("number = %q %v", output, isError)
	}
	output, isError = extractText(false)
	if output != "false" || isError {
		t.Fatalf("bool = %q %v", output, isError)
	}
}

func TestDiscoveryListAndToolDefs(t *testing.T) {
	cfg := testConfig(t)
	extDir := cfg.ExtensionsDir
	for _, name := range []string{".hidden", "sdk", "empty"} {
		if err := os.MkdirAll(filepath.Join(extDir, name), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(extDir, "not-a-dir"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	writeExtensionJSON(t, extDir, ".hidden", map[string]any{"name": "hidden", "command": "x"})
	writeExtensionJSON(t, extDir, "sdk", map[string]any{"name": "sdk", "command": "x"})
	brokenDir := filepath.Join(extDir, "broken")
	if err := os.MkdirAll(brokenDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(brokenDir, "extension.json"), []byte("{not json"), 0o644); err != nil {
		t.Fatal(err)
	}
	writeExtensionJSON(t, extDir, "invalid", map[string]any{"name": "Bad Name", "command": "x"})
	writeExtensionJSON(t, extDir, "badhook", map[string]any{"name": "badhook", "command": []any{}, "hooks": []any{"badhook.only"}})
	if err := os.MkdirAll(filepath.Join(extDir, "dir-manifest", "extension.json"), 0o755); err != nil {
		t.Fatal(err)
	}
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
		if err := json.Unmarshal(data, &m); err != nil {
			t.Fatal(err)
		}
		byName[item.Name] = m
	}
	wantNames := []string{"badhook", "broken", "dir-manifest", "invalid", "mock"}
	if !slices.Equal(names, wantNames) {
		t.Fatalf("extension names = %v, want %v", names, wantNames)
	}
	for _, bad := range []string{"badhook", "broken", "dir-manifest", "invalid"} {
		if byName[bad]["status"] != "error" || byName[bad]["error"] == "" {
			t.Fatalf("%s entry = %#v", bad, byName[bad])
		}
		if byName[bad]["tools"] == nil || len(byName[bad]["tools"].([]any)) != 0 {
			t.Fatalf("%s tools should be an empty array: %#v", bad, byName[bad])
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
	if defs[0].Function.Name != "ext_mock_echo" || defs[0].Function.Description != "[extension:mock] Echo" {
		t.Fatalf("first def = %#v", defs[0])
	}
	if defs[1].Function.Name != "ext_mock_do_thing" || defs[1].Function.Description != "[extension:mock] Dotted" {
		t.Fatalf("second def = %#v", defs[1])
	}
	if defs[1].Function.Parameters["type"] != "object" || defs[1].Function.Parameters["properties"] == nil {
		t.Fatalf("default parameters = %#v", defs[1].Function.Parameters)
	}
	ext, tool, ok := h.FindTool("ext_mock_do_thing")
	if !ok || ext != "mock" || tool != "do.thing" {
		t.Fatalf("FindTool = %q %q %v", ext, tool, ok)
	}
	if _, _, ok := h.FindTool("ext_mock_missing"); ok {
		t.Fatal("unexpected missing tool match")
	}
	if _, _, ok := h.FindTool("ext_broken_echo"); ok {
		t.Fatal("invalid extension should not expose tools")
	}
	h.RunHook(context.Background(), "badhook.only", cfg.Workspace, nil)
	for _, item := range h.List() {
		if item.Name == "badhook" && item.Status != "error" {
			t.Fatalf("invalid extension hook should be skipped: %#v", item)
		}
	}

	// When ExtensionsDir is empty (hand-built configs), fall back to
	// <root>/extensions.
	fallbackRoot := t.TempDir()
	fallbackDir := filepath.Join(fallbackRoot, "extensions")
	if err := os.MkdirAll(fallbackDir, 0o755); err != nil {
		t.Fatal(err)
	}
	writeExtensionJSON(t, fallbackDir, "fallback", map[string]any{
		"name": "fallback", "command": "x",
		"tools": []any{map[string]any{"name": "ping", "description": "Ping"}},
	})
	fallback := New(&config.Config{Root: fallbackRoot})
	fallbackList := fallback.List()
	if len(fallbackList) != 1 || fallbackList[0].Name != "fallback" || fallbackList[0].Status != "stopped" {
		t.Fatalf("fallback list = %#v", fallbackList)
	}
	if _, _, ok := fallback.FindTool("ext_fallback_ping"); !ok {
		t.Fatal("fallback extension tool not found")
	}
}

func TestCallToolIsolationLifecycleAndHooks(t *testing.T) {
	cfg := testConfig(t)
	extDir := cfg.ExtensionsDir
	t.Setenv("SECRET_API_KEY", "top-secret-provider-key")
	t.Setenv("OPENAI_API_KEY", "another-secret")
	writeExtensionJSON(t, extDir, "mock", mockManifest(t, "mock", []any{
		map[string]any{"name": "echo", "description": "Echo"},
		map[string]any{"name": "info", "description": "Info"},
		map[string]any{"name": "fail", "description": "Fail"},
		map[string]any{"name": "plain", "description": "Plain"},
		map[string]any{"name": "rpc_error", "description": "RPC error"},
		map[string]any{"name": "slow", "description": "Slow"},
		map[string]any{"name": "crash", "description": "Crash"},
		map[string]any{"name": "big", "description": "Big"},
	}, []any{"agent.start", "agent.finish", "project.open"}, 1000))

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

	info := h.CallTool(context.Background(), "ext_mock_info", map[string]any{
		"projectPath": "/ignored/arg",
		"extra":       "kept",
	}, projectDir)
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
	if env["secret"] != "" || env["providerKey"] != "" {
		t.Fatalf("provider secret leaked to extension: %#v", env)
	}
	extDirFull := filepath.Join(extDir, "mock")
	if env["extensionDir"] != extDirFull || env["home"] != extDirFull || env["cwd"] != extDirFull {
		t.Fatalf("extension paths = %#v", env)
	}
	if env["nodeEnv"] != "production" || env["hasPath"] != true || env["lang"] == "" {
		t.Fatalf("extension process env = %#v", env)
	}
	if env["projectPath"] != projectDir {
		t.Fatalf("project path = %#v", env["projectPath"])
	}
	args, _ := env["args"].(map[string]any)
	if args["projectPath"] != "/ignored/arg" || args["extra"] != "kept" || len(args) != 2 {
		t.Fatalf("tool args = %#v", env["args"])
	}

	for _, item := range h.List() {
		if item.Name == "mock" && item.Status != "ready" {
			t.Fatalf("mock status = %q %#v", item.Status, item)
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
	if rpcErr := h.CallTool(context.Background(), "ext_mock_rpc_error", nil, projectDir); rpcErr.OK || rpcErr.Output != "Extension mock failed: rpc says no" {
		t.Fatalf("rpc error result = %#v", rpcErr)
	}
	if big := h.CallTool(context.Background(), "ext_mock_big", nil, projectDir); !big.OK || len(big.Output) != cfg.ToolOutputLimit {
		t.Fatalf("big result ok=%v length=%d", big.OK, len(big.Output))
	}

	// Hooks receive the project path and data; undeclared hooks and paths
	// outside the projects directory are skipped.
	h.RunHook(context.Background(), "agent.start", projectDir, map[string]any{"chatId": "chat_1"})
	h.RunHook(context.Background(), "project.open", projectDir, map[string]any{"projectId": "proj_1"})
	h.RunHook(context.Background(), "unknown.hook", projectDir, map[string]any{"ignored": true})
	h.RunHook(context.Background(), "agent.start", outsideDir, map[string]any{"chatId": "outside"})
	hookData, err := os.ReadFile(filepath.Join(extDirFull, "hooks.log"))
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
	if hooks[0]["projectPath"] != projectDir || hooks[0]["extension"] != "mock" {
		t.Fatalf("hook project path = %#v", hooks[0])
	}
	if data, _ := hooks[0]["data"].(map[string]any); data["chatId"] != "chat_1" {
		t.Fatalf("hook data = %#v", hooks[0]["data"])
	}

	// If the process crashes, pending calls fail and the entry returns to
	// stopped so the next call can respawn it.
	crashed := h.CallTool(context.Background(), "ext_mock_crash", nil, projectDir)
	if crashed.OK || !strings.HasPrefix(crashed.Output, "Extension mock failed:") {
		t.Fatalf("crash result = %#v", crashed)
	}
	deadline := time.Now().Add(2 * time.Second)
	for {
		status := ""
		for _, item := range h.List() {
			if item.Name == "mock" {
				status = item.Status
			}
		}
		if status == "stopped" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("mock status after crash = %q, want stopped", status)
		}
		time.Sleep(10 * time.Millisecond)
	}

	// Reload discovers new extensions and stops running processes.
	writeExtensionJSON(t, extDir, "later", mockManifest(t, "later", []any{
		map[string]any{"name": "echo", "description": "Echo"},
	}, nil, 5000))
	list := h.Reload()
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
	if res := h.CallTool(context.Background(), "ext_later_echo", map[string]any{"value": "after"}, projectDir); !res.OK || res.Output != fmt.Sprintf("echo:after@%s", projectDir) {
		t.Fatalf("later call = %#v", res)
	}

	// Tool timeouts are enforced per manifest. Keep this last because the
	// helper handles requests sequentially and sleeps past the timeout.
	started := time.Now()
	timeout := h.CallTool(context.Background(), "ext_mock_slow", nil, projectDir)
	if timeout.OK || timeout.Output != "Extension mock failed: Extension request timed out after 1s (tools/call)" {
		t.Fatalf("timeout result = %#v", timeout)
	}
	if elapsed := time.Since(started); elapsed < 900*time.Millisecond || elapsed > 4*time.Second {
		t.Fatalf("timeout elapsed = %v", elapsed)
	}
}

func TestDynamicToolsAndReload(t *testing.T) {
	cfg := testConfig(t)
	extDir := cfg.ExtensionsDir
	writeExtensionJSON(t, extDir, "dynamic", mockManifest(t, "dynamic", []any{
		map[string]any{"name": "manifest_tool", "description": "Old"},
	}, []any{"agent.start"}, 5000))

	h := New(cfg)
	t.Cleanup(h.StopAll)
	projectDir := filepath.Join(cfg.Workspace, "demo")
	if err := os.MkdirAll(projectDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if ext, tool, ok := h.FindTool("ext_dynamic_manifest_tool"); !ok || ext != "dynamic" || tool != "manifest_tool" {
		t.Fatalf("initial FindTool = %q %q %v", ext, tool, ok)
	}
	if _, _, ok := h.FindTool("ext_dynamic_auto"); ok {
		t.Fatal("dynamic tool should not exist before initialization")
	}

	// The first hook starts the process; tools/list then replaces the
	// manifest tools.
	h.RunHook(context.Background(), "agent.start", projectDir, map[string]any{})
	if _, _, ok := h.FindTool("ext_dynamic_manifest_tool"); ok {
		t.Fatal("old manifest tool should be removed after tools/list")
	}
	if _, _, ok := h.FindTool("ext_dynamic_auto"); !ok {
		t.Fatal("dynamic tools/list tool was not registered")
	}
	defs := h.ToolDefs()
	if len(defs) != 1 || defs[0].Function.Name != "ext_dynamic_auto" || defs[0].Function.Description != "[extension:dynamic] Dynamic auto" {
		t.Fatalf("dynamic defs = %#v", defs)
	}
	if defs[0].Function.Parameters["type"] != "object" || defs[0].Function.Parameters["properties"] == nil {
		t.Fatalf("dynamic parameters = %#v", defs[0].Function.Parameters)
	}
	if res := h.CallTool(context.Background(), "ext_dynamic_auto", map[string]any{"value": "v"}, projectDir); !res.OK || res.Output != "auto:v@"+projectDir {
		t.Fatalf("dynamic call = %#v", res)
	}
	if old := h.CallTool(context.Background(), "ext_dynamic_manifest_tool", nil, projectDir); old.OK || old.Output != "Unknown extension tool: ext_dynamic_manifest_tool" {
		t.Fatalf("old tool result = %#v", old)
	}

	// Reload stops the running process and re-discovers manifest tools.
	writeExtensionJSON(t, extDir, "dynamic", mockManifest(t, "dynamic", []any{
		map[string]any{"name": "fresh", "description": "Fresh"},
	}, nil, 5000))
	writeExtensionJSON(t, extDir, "later", mockManifest(t, "later", []any{
		map[string]any{"name": "echo", "description": "Echo"},
	}, nil, 5000))
	list := h.Reload()
	for _, item := range list {
		if item.Name == "dynamic" && item.Status != "stopped" {
			t.Fatalf("dynamic should be stopped after reload: %#v", item)
		}
	}
	if _, _, ok := h.FindTool("ext_dynamic_fresh"); !ok {
		t.Fatal("fresh manifest tool not discovered after reload")
	}
	if _, _, ok := h.FindTool("ext_dynamic_auto"); ok {
		t.Fatal("stale dynamic tool survived reload")
	}
	if res := h.CallTool(context.Background(), "ext_later_echo", map[string]any{"value": "ok"}, projectDir); !res.OK || res.Output != "echo:ok@"+projectDir {
		t.Fatalf("later call after reload = %#v", res)
	}

	// StopAll clears running processes and marks ready entries stopped.
	h.StopAll()
	for _, item := range h.List() {
		if item.Name == "later" && item.Status != "stopped" {
			t.Fatalf("later should be stopped: %#v", item)
		}
	}
	if res := h.CallTool(context.Background(), "ext_later_echo", map[string]any{"value": "again"}, projectDir); !res.OK || res.Output != "echo:again@"+projectDir {
		t.Fatalf("respawn after StopAll = %#v", res)
	}
}

func TestProjectPathGuardRunsBeforeSpawn(t *testing.T) {
	cfg := testConfig(t)
	extDir := cfg.ExtensionsDir
	writeExtensionJSON(t, extDir, "guard", map[string]any{
		"name":      "guard",
		"command":   filepath.Join(cfg.Root, "missing-extension-binary"),
		"timeoutMs": 1000,
		"tools":     []any{map[string]any{"name": "ping", "description": "Ping"}},
		"hooks":     []any{"project.open"},
	})

	h := New(cfg)
	t.Cleanup(h.StopAll)
	inside := filepath.Join(cfg.Workspace, "inside")
	outside := filepath.Join(cfg.Root, "outside")
	for _, dir := range []string{inside, outside} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if res := h.CallTool(context.Background(), "ext_guard_ping", nil, outside); res.OK || res.Output != "Project path is outside the KS Agent projects directory" {
		t.Fatalf("outside call = %#v", res)
	}
	for _, item := range h.List() {
		if item.Name == "guard" && item.Status != "stopped" {
			t.Fatalf("guard should not spawn for outside path: %#v", item)
		}
	}
	h.RunHook(context.Background(), "project.open", outside, nil)
	for _, item := range h.List() {
		if item.Name == "guard" && item.Status != "stopped" {
			t.Fatalf("guard should not spawn for outside hook: %#v", item)
		}
	}
	if res := h.CallTool(context.Background(), "ext_guard_ping", nil, inside); res.OK || !strings.HasPrefix(res.Output, "Extension guard failed:") {
		t.Fatalf("missing binary result = %#v", res)
	}
}

func TestCallToolContextCancellation(t *testing.T) {
	cfg := testConfig(t)
	writeExtensionJSON(t, cfg.ExtensionsDir, "mock", mockManifest(t, "mock", []any{
		map[string]any{"name": "slow", "description": "Slow"},
	}, nil, 5000))
	h := New(cfg)
	t.Cleanup(h.StopAll)
	projectDir := filepath.Join(cfg.Workspace, "demo")
	if err := os.MkdirAll(projectDir, 0o755); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	cancelled := h.CallTool(ctx, "ext_mock_slow", nil, projectDir)
	if cancelled.OK || !strings.Contains(cancelled.Output, "context deadline exceeded") {
		t.Fatalf("cancelled result = %#v", cancelled)
	}
}

func TestWriteTimeoutForUnresponsiveExtension(t *testing.T) {
	cfg := testConfig(t)
	writeExtensionJSON(t, cfg.ExtensionsDir, "mock", mockManifest(t, "mock", []any{
		map[string]any{"name": "slow", "description": "Slow"},
		map[string]any{"name": "echo", "description": "Echo"},
	}, nil, 1000))
	h := New(cfg)
	t.Cleanup(h.StopAll)
	projectDir := filepath.Join(cfg.Workspace, "demo")
	if err := os.MkdirAll(projectDir, 0o755); err != nil {
		t.Fatal(err)
	}
	slowResult := make(chan model.ToolResult, 1)
	go func() {
		slowResult <- h.CallTool(context.Background(), "ext_mock_slow", nil, projectDir)
	}()
	marker := filepath.Join(cfg.ExtensionsDir, "mock", "slow.started")
	deadline := time.Now().Add(3 * time.Second)
	for {
		if _, err := os.Stat(marker); err == nil {
			break
		}
		if time.Now().After(deadline) {
			h.StopAll()
			t.Fatal("slow tool did not start")
		}
		time.Sleep(10 * time.Millisecond)
	}
	// The child is sleeping inside tools/call and no longer reads stdin. A
	// large follow-up call must time out instead of blocking on the pipe.
	started := time.Now()
	res := h.CallTool(context.Background(), "ext_mock_echo", map[string]any{"value": strings.Repeat("z", 1<<20)}, projectDir)
	if res.OK || res.Output != "Extension mock failed: Extension request timed out after 1s (tools/call)" {
		t.Fatalf("blocked write result = %#v", res)
	}
	if elapsed := time.Since(started); elapsed < 700*time.Millisecond || elapsed > 4*time.Second {
		t.Fatalf("blocked write elapsed = %v", elapsed)
	}
	h.StopAll()
	select {
	case <-slowResult:
	case <-time.After(2 * time.Second):
		t.Fatal("slow call was not released by StopAll")
	}
}

func TestStopAllRejectsPendingCall(t *testing.T) {
	cfg := testConfig(t)
	writeExtensionJSON(t, cfg.ExtensionsDir, "mock", mockManifest(t, "mock", []any{
		map[string]any{"name": "slow", "description": "Slow"},
	}, nil, 5000))

	h := New(cfg)
	projectDir := filepath.Join(cfg.Workspace, "demo")
	if err := os.MkdirAll(projectDir, 0o755); err != nil {
		t.Fatal(err)
	}
	results := make(chan model.ToolResult, 1)
	go func() {
		results <- h.CallTool(context.Background(), "ext_mock_slow", nil, projectDir)
	}()
	marker := filepath.Join(cfg.ExtensionsDir, "mock", "slow.started")
	deadline := time.Now().Add(3 * time.Second)
	for {
		if _, err := os.Stat(marker); err == nil {
			break
		}
		if time.Now().After(deadline) {
			h.StopAll()
			t.Fatal("slow tool did not start")
		}
		time.Sleep(10 * time.Millisecond)
	}
	h.StopAll()
	select {
	case res := <-results:
		if res.OK || res.Output != "Extension mock failed: Extension stopped" {
			t.Fatalf("pending call result = %#v", res)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("pending call was not rejected by StopAll")
	}
	for _, item := range h.List() {
		if item.Name == "mock" && item.Status != "stopped" {
			t.Fatalf("mock should be stopped after StopAll: %#v", item)
		}
	}
}
