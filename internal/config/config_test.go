package config

import (
	"os"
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

func TestExtensionsDirDefaultAndOverride(t *testing.T) {
	root := t.TempDir()
	t.Setenv("KS_ROOT_DIR", root)
	t.Setenv("KS_DATA_DIR", filepath.Join(root, "data"))
	t.Setenv("KS_PROJECTS_DIR", filepath.Join(root, "projects"))
	t.Setenv("KS_EXTENSIONS_DIR", "")

	cfg := FromEnv()
	if want := filepath.Join(root, "extensions"); cfg.ExtensionsDir != want {
		t.Fatalf("default extensions dir = %q, want %q", cfg.ExtensionsDir, want)
	}
	if err := cfg.EnsureDirs(); err != nil {
		t.Fatalf("EnsureDirs: %v", err)
	}
	if st, err := os.Stat(cfg.ExtensionsDir); err != nil || !st.IsDir() {
		t.Fatalf("extensions dir not created: %v", err)
	}

	custom := filepath.Join(root, "custom", "extensions")
	t.Setenv("KS_EXTENSIONS_DIR", custom)
	cfg = FromEnv()
	if cfg.ExtensionsDir != custom {
		t.Fatalf("override extensions dir = %q, want %q", cfg.ExtensionsDir, custom)
	}
	if err := cfg.EnsureDirs(); err != nil {
		t.Fatalf("EnsureDirs override: %v", err)
	}
	if st, err := os.Stat(custom); err != nil || !st.IsDir() {
		t.Fatalf("override extensions dir not created: %v", err)
	}
}
