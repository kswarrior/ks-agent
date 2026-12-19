package backup

import (
	"archive/zip"
	"bytes"
	"os"
	"path/filepath"
	"testing"

	"ks-agent/internal/config"
	"ks-agent/internal/model"
	"ks-agent/internal/store"
)

func testService(t *testing.T) (*Service, *store.Store, model.Project) {
	t.Helper()
	root := t.TempDir()
	cfg := &config.Config{Root: root, ConfigDir: filepath.Join(root, ".ks-agent"), DBPath: filepath.Join(root, "storage", "ksagent.db")}
	if err := os.MkdirAll(cfg.ConfigDir, 0o755); err != nil {
		t.Fatal(err)
	}
	st, err := store.New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	projectPath := filepath.Join(root, "project")
	if err := os.MkdirAll(projectPath, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(projectPath, "app.txt"), []byte("hello"), 0o644); err != nil {
		t.Fatal(err)
	}
	project, err := st.CreateProject("demo", projectPath)
	if err != nil {
		t.Fatal(err)
	}
	return &Service{Store: st}, st, *project
}

func TestCreateRestoreAndUpload(t *testing.T) {
	svc, st, project := testService(t)
	chat, err := st.CreateChat(project.ID, "History", nil)
	if err != nil {
		t.Fatal(err)
	}
	user, err := st.InsertMessage(model.Message{ChatID: chat.ID, Role: "user", Content: "hello"})
	if err != nil {
		t.Fatal(err)
	}
	assistant, err := st.InsertMessage(model.Message{ChatID: chat.ID, Role: "assistant", Content: "world", Reasoning: "considering the reply"})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.SaveChatSummary(model.ChatSummary{ChatID: chat.ID, Summary: "earlier context", CoveredMessageID: user.ID}); err != nil {
		t.Fatal(err)
	}

	first, err := svc.Create(project, map[string]any{"name": "first.zip", "includeChats": true})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(first.Path); err != nil {
		t.Fatal(err)
	}
	second, err := svc.Create(project, map[string]any{"name": "second.zip", "includeChats": true})
	if err != nil {
		t.Fatal(err)
	}
	zr, err := zip.OpenReader(second.Path)
	if err != nil {
		t.Fatal(err)
	}
	names := map[string]bool{}
	for _, entry := range zr.File {
		names[entry.Name] = true
	}
	zr.Close()
	if names["first.zip"] {
		t.Fatal("second backup should exclude the first backup file")
	}
	if !names["app.txt"] || !names[manifestName] {
		t.Fatalf("second backup entries = %#v", names)
	}

	chatsBefore, _ := st.ListChats(project.ID)
	result, err := svc.Restore(project, second.ID)
	if err != nil {
		t.Fatal(err)
	}
	if result.Files != 1 || result.Chats != 1 || result.Messages != 2 {
		t.Fatalf("restore result = %#v", result)
	}
	chats, _ := st.ListChats(project.ID)
	if len(chats) != len(chatsBefore)+1 {
		t.Fatalf("chats after restore = %d, want %d", len(chats), len(chatsBefore)+1)
	}
	var imported *model.Chat
	for i := range chats {
		if chats[i].ID != chat.ID {
			imported = &chats[i]
		}
	}
	if imported == nil {
		t.Fatal("imported chat not found")
	}
	messages, _ := st.ListMessages(imported.ID)
	if len(messages) != 2 {
		t.Fatalf("imported messages = %#v", messages)
	}
	if messages[1].Reasoning != "considering the reply" {
		t.Fatalf("reasoning not restored: %#v", messages[1])
	}
	summary, err := st.GetChatSummary(imported.ID)
	if err != nil || summary == nil {
		t.Fatalf("summary = %#v, err = %v", summary, err)
	}
	if summary.Summary != "earlier context" {
		t.Fatalf("summary text = %q", summary.Summary)
	}
	if summary.CoveredMessageID != messages[0].ID {
		t.Fatalf("covered message = %q, want restored user message %q", summary.CoveredMessageID, messages[0].ID)
	}
	if summary.CoveredMessageID == user.ID || summary.CoveredMessageID == assistant.ID {
		t.Fatal("covered message should map to a new restored message id")
	}

	raw, err := os.ReadFile(second.Path)
	if err != nil {
		t.Fatal(err)
	}
	uploaded, err := svc.Upload(project, "copy.zip", "nested/backups", bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join(project.Path, "nested", "backups", "copy.zip"); uploaded.Path != want {
		t.Fatalf("uploaded path = %q, want %q", uploaded.Path, want)
	}
	if !uploaded.IncludesChats || uploaded.Source != model.BackupUploaded {
		t.Fatalf("uploaded backup = %#v", uploaded)
	}
	again, err := svc.Upload(project, "copy.zip", "nested/backups", bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	if again.Name != "copy (2).zip" {
		t.Fatalf("second upload name = %q", again.Name)
	}
	if _, err := svc.Upload(project, "bad.zip", "", bytes.NewReader([]byte("not a zip"))); err == nil {
		t.Fatal("expected invalid zip upload to fail")
	}
}
