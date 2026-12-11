package config

import (
	"path/filepath"
	"testing"
)

func TestFromEnvDefaultsAndOverrides(t *testing.T) {
	root := t.TempDir()
	t.Setenv("KS_ROOT_DIR", root)
	t.Setenv("KS_DATA_DIR", filepath.Join(root, "data"))
	t.Setenv("KS_PROJECTS_DIR", filepath.Join(root, "projects"))
	t.Setenv("PORT", "9090")

	cfg := FromEnv()
	if cfg.Port != "9090" || cfg.Workspace != filepath.Join(root, "projects") {
		t.Fatalf("port/workspace = %q/%q", cfg.Port, cfg.Workspace)
	}
	if cfg.DBPath != filepath.Join(root, "data", "ksagent.db") {
		t.Fatalf("db path = %q", cfg.DBPath)
	}
	if cfg.DBManagedByEnv {
		t.Fatal("database path should not be managed when KS_DB_PATH is unset")
	}
	if cfg.EngineBin == "" || len(cfg.SkillsDirs) == 0 {
		t.Fatal("engine binary and skills dirs should have defaults")
	}
}

func TestExplicitDatabasePathIsManaged(t *testing.T) {
	root := t.TempDir()
	t.Setenv("KS_ROOT_DIR", root)
	t.Setenv("KS_DB_PATH", filepath.Join(root, "custom.db"))
	if !FromEnv().DBManagedByEnv {
		t.Fatal("explicit database path should be marked managed")
	}
}
