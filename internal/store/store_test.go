package store

import (
	"os"
	"path/filepath"
	"testing"

	"ks-agent/internal/config"
	"ks-agent/internal/model"
)

func testStore(t *testing.T) *Store {
	t.Helper()
	root := t.TempDir()
	cfg := &config.Config{Root: root, ConfigDir: filepath.Join(root, ".ks-agent"), DBPath: filepath.Join(root, "storage", "ksagent.db")}
	if err := os.MkdirAll(cfg.ConfigDir, 0o755); err != nil {
		t.Fatal(err)
	}
	st, err := New(cfg)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st
}

func TestProjectChatMessageFlow(t *testing.T) {
	st := testStore(t)
	project, err := st.CreateProject("demo", filepath.Join(st.cfg.Root, "demo"))
	if err != nil {
		t.Fatalf("create project: %v", err)
	}
	chat, err := st.CreateChat(project.ID, "New chat", nil)
	if err != nil {
		t.Fatalf("create chat: %v", err)
	}
	user, err := st.InsertMessage(model.Message{ChatID: chat.ID, Role: "user", Content: "hello"})
	if err != nil {
		t.Fatalf("insert user: %v", err)
	}
	assistant, err := st.InsertMessage(model.Message{ChatID: chat.ID, Role: "assistant",
		ToolCalls: []model.ToolCall{{ID: "call_1", Type: "function", Function: model.ToolCallFunction{Name: "read_file", Arguments: `{"path":"README.md"}`}}}})
	if err != nil {
		t.Fatalf("insert assistant: %v", err)
	}
	if user.ID == "" || assistant.ID == "" {
		t.Fatal("expected generated message ids")
	}
	messages, err := st.ListMessages(chat.ID)
	if err != nil || len(messages) != 2 {
		t.Fatalf("messages = %#v, err = %v", messages, err)
	}
	if len(messages[1].ToolCalls) != 1 || messages[1].ToolCalls[0].Function.Name != "read_file" {
		t.Fatalf("tool calls not persisted: %#v", messages[1].ToolCalls)
	}
	if messages[0].CreatedAt > messages[1].CreatedAt {
		t.Fatal("messages are not ordered oldest first")
	}
	if err := st.DeleteProject(project.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := st.GetChat(chat.ID); err == nil {
		t.Fatal("expected chat to be deleted with project")
	}
}

func TestProvidersModelsAndKnowledge(t *testing.T) {
	st := testStore(t)
	provider, err := st.CreateProvider("mock", "http://127.0.0.1:1/v1", "secret")
	if err != nil {
		t.Fatal(err)
	}
	if !provider.Public().HasKey {
		t.Fatal("public provider should report a key")
	}
	mdl, err := st.CreateModel(provider.ID, "mock", "mock-model", 128000)
	if err != nil {
		t.Fatal(err)
	}
	models, err := st.ListModels()
	if err != nil || len(models) != 1 || models[0].ProviderName != "mock" || models[0].ID != mdl.ID {
		t.Fatalf("models = %#v, err = %v", models, err)
	}
	entry, err := st.CreateKnowledge(model.KnowledgeEntry{Scope: model.KnowledgeGlobal, Title: "Facts", Content: "use tabs", Enabled: true, Source: model.KnowledgeManual})
	if err != nil {
		t.Fatal(err)
	}
	list, err := st.ListKnowledge(model.KnowledgeGlobal, "")
	if err != nil || len(list) != 1 || list[0].ID != entry.ID || !list[0].Enabled {
		t.Fatalf("knowledge = %#v, err = %v", list, err)
	}
	disabled := false
	if _, err := st.UpdateKnowledge(entry.ID, "", "", &disabled); err != nil {
		t.Fatalf("disable knowledge: %v", err)
	}
	list, _ = st.ListKnowledge(model.KnowledgeGlobal, "")
	if len(list) != 1 || list[0].Enabled {
		t.Fatalf("knowledge was not disabled: %#v", list)
	}
}
