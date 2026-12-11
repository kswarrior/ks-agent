package skills

import (
	"os"
	"path/filepath"
	"testing"

	"ks-agent/internal/config"
)

func testRegistry(t *testing.T) *Registry {
	t.Helper()
	root := t.TempDir()
	cfg := &config.Config{Root: root, ConfigDir: filepath.Join(root, ".ks-agent"), SkillsDirs: []string{filepath.Join(root, ".ks-agent", "skills")}}
	if err := os.MkdirAll(cfg.SkillsDirs[0], 0o755); err != nil {
		t.Fatal(err)
	}
	return New(cfg)
}

func TestCreateUpdateScopingAndOverwrite(t *testing.T) {
	r := testRegistry(t)
	created, err := r.Create(Input{Name: "review", Description: "Review code", Content: "Step 1", Projects: []string{"p1"}}, false)
	if err != nil {
		t.Fatalf("create: %v", err)
	}
	if len(created.Projects) != 1 || created.Projects[0] != "p1" {
		t.Fatalf("projects = %#v", created.Projects)
	}
	if _, err := r.Create(Input{Name: "review", Description: "Again", Content: "Step 2"}, false); err == nil {
		t.Fatal("expected duplicate create to fail")
	}
	overwritten, err := r.Create(Input{Name: "review", Description: "Again", Content: "Step 2"}, true)
	if err != nil {
		t.Fatalf("overwrite: %v", err)
	}
	if overwritten.Content != "Step 2" {
		t.Fatalf("content = %q", overwritten.Content)
	}
	updated, err := r.Update("review", Input{Description: "Review code", Content: "Step 3"})
	if err != nil {
		t.Fatalf("update: %v", err)
	}
	if len(updated.Projects) != 1 || updated.Projects[0] != "p1" {
		t.Fatalf("update should preserve projects: %#v", updated.Projects)
	}
	updated, err = r.Update("review", Input{Projects: []string{}})
	if err != nil {
		t.Fatalf("clear projects: %v", err)
	}
	if len(updated.Projects) != 0 {
		t.Fatalf("expected global scope, got %#v", updated.Projects)
	}
}
