package knowledge

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"ks-agent/internal/config"
	"ks-agent/internal/model"
	"ks-agent/internal/store"
)

func testService(t *testing.T) (*Service, *store.Store, model.Project) {
	t.Helper()
	root := t.TempDir()
	cfg := &config.Config{Root: root, ConfigDir: filepath.Join(root, ".ks-agent"), DBPath: filepath.Join(root, "storage", "ksagent.db")}
	st, err := store.New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	projectDir := filepath.Join(root, "demo")
	if err := os.MkdirAll(projectDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(projectDir, "package.json"), []byte(`{"scripts":{"build":"vite build"},"dependencies":{"react":"^18"}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(projectDir, "README.md"), []byte("# Demo\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	project, err := st.CreateProject("Demo", projectDir)
	if err != nil {
		t.Fatal(err)
	}
	return New(st), st, *project
}

func TestGenerateDeterministicUpsert(t *testing.T) {
	svc, st, project := testService(t)
	entry, err := svc.Generate(context.Background(), project, "")
	if err != nil {
		t.Fatal(err)
	}
	if entry.Title != "Project summary" || !strings.Contains(entry.Content, "package.json") || !strings.Contains(entry.Content, "vite build") {
		t.Fatalf("unexpected entry %#v", entry)
	}
	second, err := svc.Generate(context.Background(), project, "")
	if err != nil {
		t.Fatal(err)
	}
	if second.ID != entry.ID {
		t.Fatalf("expected upsert, got %s and %s", entry.ID, second.ID)
	}
	entries, err := st.ListKnowledge(model.KnowledgeProject, project.ID)
	if err != nil || len(entries) != 1 {
		t.Fatalf("unexpected entries %#v err=%v", entries, err)
	}
}

func TestGenerateModelFallback(t *testing.T) {
	svc, _, project := testService(t)
	used := false
	svc.SetCompleter(func(ctx context.Context, _ model.Project, modelID, system, user string) (string, error) {
		used = true
		if !strings.Contains(user, "Files scanned:") || !strings.Contains(user, "vite build") {
			t.Fatalf("unexpected prompt %s", user)
		}
		return "# Model summary", nil
	})
	entry, err := svc.Generate(context.Background(), project, "model-1")
	if err != nil {
		t.Fatal(err)
	}
	if !used || entry.Content != "# Model summary" {
		t.Fatalf("unexpected entry %#v", entry)
	}
	svc.SetCompleter(func(context.Context, model.Project, string, string, string) (string, error) {
		return "", context.DeadlineExceeded
	})
	entry, err = svc.Generate(context.Background(), project, "model-1")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(entry.Content, "npm run build") {
		t.Fatalf("expected deterministic fallback, got %q", entry.Content)
	}
}

func TestBackgroundStartWithoutModel(t *testing.T) {
	svc, _, project := testService(t)
	job, err := svc.Start(project, "")
	if err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		current := svc.Status(project.ID)
		if current != nil && current.Status != model.KnowledgeJobRunning {
			if current.Status != model.KnowledgeJobCompleted || current.EntryID == "" {
				t.Fatalf("unexpected job %#v", current)
			}
			if job.ID == "" {
				t.Fatal("expected job id")
			}
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("knowledge job did not finish")
}
