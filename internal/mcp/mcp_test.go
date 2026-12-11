package mcp

import (
	"os"
	"path/filepath"
	"testing"

	"ks-agent/internal/config"
)

func testManager(t *testing.T, content string) (*Manager, string) {
	t.Helper()
	dir := t.TempDir()
	file := filepath.Join(dir, "mcp.json")
	if content != "" {
		if err := os.WriteFile(file, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return New(&config.Config{MCPFile: file}), file
}

func TestConfigArrayAliasesAndClamping(t *testing.T) {
	m, _ := testManager(t, `{
		"mcpServers": [
			{"name": "FS", "command": " npx ", "args": ["-y", "server-fs"], "install": "npm i", "timeoutMs": 10}
		]
	}`)
	list := m.List()
	if len(list) != 1 || list[0].Name != "fs" {
		t.Fatalf("unexpected list %#v", list)
	}
	detail, err := m.Get("fs")
	if err != nil {
		t.Fatal(err)
	}
	if detail.Command != "npx" {
		t.Fatalf("unexpected command %q", detail.Command)
	}
	if detail.InstallCommand != "npm i" {
		t.Fatalf("unexpected install command %q", detail.InstallCommand)
	}
	if detail.TimeoutMS != 1000 {
		t.Fatalf("unexpected timeout %d", detail.TimeoutMS)
	}
}

func TestAddUpdateValidation(t *testing.T) {
	m, _ := testManager(t, "")
	if _, err := m.Add(map[string]any{
		"name": "bad", "command": "x", "args": []any{"ok", 2},
	}); err == nil {
		t.Fatal("expected invalid args error")
	}
	if _, err := m.Add(map[string]any{
		"name": "bad", "command": "x", "env": map[string]any{"KEY": 2},
	}); err == nil {
		t.Fatal("expected invalid env error")
	}
	if _, err := m.Add(map[string]any{
		"name": "remote", "url": "ftp://example.com",
	}); err == nil {
		t.Fatal("expected invalid url error")
	}
	detail, err := m.Add(map[string]any{
		"name": "Remote", "url": "https://example.com/mcp",
	})
	if err != nil {
		t.Fatal(err)
	}
	if detail.Transport != "http" || detail.Name != "remote" {
		t.Fatalf("unexpected detail %#v", detail)
	}
	if _, err := m.Update("remote", map[string]any{"args": []any{"too", 1}}); err == nil {
		t.Fatal("expected invalid update args error")
	}
	if _, err := m.Update("remote", map[string]any{"timeoutMs": float64(900001)}); err != nil {
		t.Fatal(err)
	}
	detail, err = m.Get("remote")
	if err != nil {
		t.Fatal(err)
	}
	if detail.TimeoutMS != 900000 {
		t.Fatalf("unexpected timeout %d", detail.TimeoutMS)
	}
}
