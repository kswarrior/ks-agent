package lsp

import (
	"encoding/json"
	"os"
	"path/filepath"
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
