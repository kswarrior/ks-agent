package lsp

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"ks-agent/internal/config"
)

func testManager(t *testing.T, content string) (*Manager, string) {
	t.Helper()
	dir := t.TempDir()
	file := filepath.Join(dir, "lsp.json")
	if content != "" {
		if err := os.WriteFile(file, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	m := New(&config.Config{LSPFile: file})
	return m, file
}

func TestLanguageServersConfigAndCombinedCommand(t *testing.T) {
	m, _ := testManager(t, `{
		"languageServers": {
			"ts": {
				"command": " npx ",
				"args": ["typescript-language-server", "--stdio"],
				"fileExtensions": ["TS", ".tsx"],
				"install": "npm install -g typescript-language-server"
			}
		}
	}`)
	list := m.List()
	if len(list) != 1 {
		t.Fatalf("expected one server, got %#v", list)
	}
	if list[0].Command != "npx typescript-language-server --stdio" {
		t.Fatalf("unexpected command %q", list[0].Command)
	}
	if len(list[0].Extensions) != 2 || list[0].Extensions[0] != ".ts" || list[0].Extensions[1] != ".tsx" {
		t.Fatalf("unexpected extensions %#v", list[0].Extensions)
	}
	detail, err := m.Get("TS")
	if err != nil {
		t.Fatal(err)
	}
	if detail.LanguageID != "ts" {
		t.Fatalf("unexpected language id %q", detail.LanguageID)
	}
	if detail.InstallCommand != "npm install -g typescript-language-server" {
		t.Fatalf("unexpected install command %q", detail.InstallCommand)
	}
}

func TestAddUpdateValidationAndConfigShape(t *testing.T) {
	m, file := testManager(t, "")
	if _, err := m.Add(map[string]any{
		"name": "bad", "command": "x", "extensions": []any{".go"}, "args": []any{"ok", 1},
	}); err == nil {
		t.Fatal("expected invalid args error")
	}
	detail, err := m.Add(map[string]any{
		"name": "go", "command": "gopls", "extensions": []any{".go"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if detail.Command != "gopls" || detail.LanguageID != "go" {
		t.Fatalf("unexpected detail %#v", detail)
	}
	if _, err := m.Update("go", map[string]any{"extensions": []any{}}); err == nil {
		t.Fatal("expected empty extensions error")
	}
	if _, err := m.Update("go", map[string]any{"args": []any{"-remote=auto"}}); err != nil {
		t.Fatal(err)
	}
	detail, err = m.Get("go")
	if err != nil {
		t.Fatal(err)
	}
	if detail.Command != "gopls -remote=auto" {
		t.Fatalf("unexpected updated command %q", detail.Command)
	}
	raw, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	var root map[string]any
	if err := json.Unmarshal(raw, &root); err != nil {
		t.Fatal(err)
	}
	if _, ok := root["languageServers"]; !ok {
		t.Fatalf("expected languageServers key, got %s", raw)
	}
}

func TestDiagnosticsRuntime(t *testing.T) {
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("python3 not available")
	}
	m, _ := testManager(t, "")
	projectDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(projectDir, "a.go"), []byte("package a\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	script := filepath.Join(t.TempDir(), "fake_lsp.py")
	content := `import sys, json

def read_message():
    headers = {}
    while True:
        line = sys.stdin.buffer.readline()
        if not line:
            return None
        if line in (b"\r\n", b"\n"):
            break
        key, value = line.decode().split(":", 1)
        headers[key.lower()] = value.strip()
    return json.loads(sys.stdin.buffer.read(int(headers["content-length"])))

def send(message):
    body = json.dumps(message).encode()
    sys.stdout.buffer.write(b"Content-Length: " + str(len(body)).encode() + b"\r\n\r\n" + body)
    sys.stdout.buffer.flush()

while True:
    message = read_message()
    if message is None:
        break
    method = message.get("method")
    if method == "initialize" and "id" in message:
        send({"jsonrpc": "2.0", "id": message["id"], "result": {"capabilities": {}}})
    elif method == "shutdown" and "id" in message:
        send({"jsonrpc": "2.0", "id": message["id"], "result": None})
    elif method == "exit":
        break
    elif method in ("textDocument/didOpen", "textDocument/didChange"):
        uri = message["params"]["textDocument"]["uri"]
        send({"jsonrpc": "2.0", "method": "textDocument/publishDiagnostics", "params": {
            "uri": uri,
            "diagnostics": [{"range": {"start": {"line": 0, "character": 2}}, "severity": 1, "message": "boom", "source": "fake", "code": 7}]
        }})
`
	if err := os.WriteFile(script, []byte(content), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Add(map[string]any{
		"name": "fake", "command": "python3", "args": []any{script}, "extensions": []any{".go"}, "languageId": "go",
	}); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(m.StopAll)
	result := m.CallTool("lsp_diagnostics", map[string]any{"path": "a.go"}, projectDir, "", nil)
	if result.OK || !strings.Contains(result.Output, "a.go:1:3 error: boom (7) [fake]") {
		t.Fatalf("unexpected diagnostics result %#v", result)
	}
	result = m.CallTool("lsp_diagnostics", map[string]any{"path": "a.go"}, projectDir, "", nil)
	if result.OK || !strings.Contains(result.Output, "a.go:1:3 error: boom") {
		t.Fatalf("unexpected second diagnostics result %#v", result)
	}
	info := m.List()
	if len(info) != 1 || info[0].Status != "ready" {
		t.Fatalf("expected ready server, got %#v", info)
	}
	result = m.CallTool("lsp_diagnostics", map[string]any{"path": "a.go"}, projectDir, "", []string{"fake"})
	if result.OK || !strings.Contains(result.Output, "disabled") {
		t.Fatalf("expected disabled message, got %#v", result)
	}
	if err := os.WriteFile(filepath.Join(projectDir, "a.txt"), []byte("hello\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	result = m.CallTool("lsp_diagnostics", map[string]any{"path": "a.txt"}, projectDir, "", nil)
	if result.OK || !strings.Contains(result.Output, "No language server is enabled") {
		t.Fatalf("expected no server message, got %#v", result)
	}
}
