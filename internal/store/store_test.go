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
		Reasoning: "checking the readme",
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
	if messages[1].Reasoning != "checking the readme" {
		t.Fatalf("reasoning not persisted: %#v", messages[1])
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

func TestDeletePromptMessagesRemovesOnlyThatTurnAndSummary(t *testing.T) {
	st := testStore(t)
	project, err := st.CreateProject("demo", filepath.Join(st.cfg.Root, "demo"))
	if err != nil {
		t.Fatal(err)
	}
	chat, err := st.CreateChat(project.ID, "New chat", nil)
	if err != nil {
		t.Fatal(err)
	}
	firstUser, err := st.InsertMessage(model.Message{ChatID: chat.ID, Role: "user", Content: "first"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.InsertMessage(model.Message{ChatID: chat.ID, Role: "assistant", Content: "first reply"}); err != nil {
		t.Fatal(err)
	}
	if _, err := st.InsertMessage(model.Message{ChatID: chat.ID, Role: "tool", Content: "tool result", ToolCallID: strPtr("call_1")}); err != nil {
		t.Fatal(err)
	}
	secondUser, err := st.InsertMessage(model.Message{ChatID: chat.ID, Role: "user", Content: "second"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := st.InsertMessage(model.Message{ChatID: chat.ID, Role: "assistant", Content: "second reply"}); err != nil {
		t.Fatal(err)
	}
	if err := st.SaveChatSummary(model.ChatSummary{ChatID: chat.ID, Summary: "old handoff", CoveredMessageID: secondUser.ID}); err != nil {
		t.Fatal(err)
	}
	deleted, err := st.DeletePromptMessages(chat.ID, firstUser.ID)
	if err != nil {
		t.Fatal(err)
	}
	if deleted != 3 {
		t.Fatalf("deleted = %d, want 3", deleted)
	}
	messages, err := st.ListMessages(chat.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(messages) != 2 || messages[0].ID != secondUser.ID || messages[1].Content != "second reply" {
		t.Fatalf("remaining messages = %#v", messages)
	}
	summary, err := st.GetChatSummary(chat.ID)
	if err != nil {
		t.Fatal(err)
	}
	if summary != nil {
		t.Fatalf("expected summary to be cleared, got %#v", summary)
	}
	if _, err := st.DeletePromptMessages(chat.ID, firstUser.ID); err == nil {
		t.Fatal("expected deleting a missing prompt to fail")
	}
}

func TestSubagentRecordsPersistToolsAndFinalizeRunning(t *testing.T) {
	st := testStore(t)
	project, err := st.CreateProject("demo", filepath.Join(st.cfg.Root, "demo"))
	if err != nil {
		t.Fatal(err)
	}
	chat, err := st.CreateChat(project.ID, "New chat", nil)
	if err != nil {
		t.Fatal(err)
	}
	completed := model.SubagentRecord{
		ID:           "sub_done",
		ChatID:       chat.ID,
		RunID:        "run_1",
		ParentCallID: "call_done",
		Role:         "execute",
		Task:         "fix the bug",
		ModelID:      "model_1",
		Status:       "done",
		Summary:      "fixed",
		Steps:        2,
		MaxSteps:     5,
		DurationMS:   1200,
		Tools: []model.SubagentRecordTool{{
			ID:         "tool_1",
			Name:       "read_file",
			Arguments:  `{"path":"a.go"}`,
			Status:     "ok",
			Output:     "package main",
			DurationMS: 12,
		}},
		ContextTokens: 1000,
		ContextWindow: 200000,
		ContextSummary: &model.SubagentContextSummary{
			Summary: "handoff", CoveredMessages: 2, TotalMessages: 4, UpdatedAt: 99,
		},
	}
	if err := st.UpsertSubagentRecord(completed); err != nil {
		t.Fatalf("upsert completed: %v", err)
	}
	stopped := model.SubagentRecord{
		ID:           "sub_stopped",
		ChatID:       chat.ID,
		RunID:        "run_2",
		ParentCallID: "call_stopped",
		Role:         "explore",
		Task:         "search",
		Status:       "running",
		Tools: []model.SubagentRecordTool{{
			ID: "tool_2", Name: "grep", Arguments: `{"pattern":"x"}`, Status: "running",
		}},
		SummaryBusy: true,
	}
	if err := st.UpsertSubagentRecord(stopped); err != nil {
		t.Fatalf("upsert stopped: %v", err)
	}
	records, err := st.ListSubagentRecords(chat.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(records) != 2 {
		t.Fatalf("records = %d, want 2", len(records))
	}
	if records[0].ID != "sub_done" || len(records[0].Tools) != 1 || records[0].Tools[0].Output != "package main" {
		t.Fatalf("completed record not persisted: %#v", records[0])
	}
	if records[0].ContextSummary == nil || records[0].ContextSummary.Summary != "handoff" {
		t.Fatalf("context summary not persisted: %#v", records[0].ContextSummary)
	}
	if err := st.FailRunningSubagents(chat.ID, "run_2", "Cancelled"); err != nil {
		t.Fatal(err)
	}
	records, err = st.ListSubagentRecords(chat.ID)
	if err != nil {
		t.Fatal(err)
	}
	if records[0].Status != "done" || records[0].Summary != "fixed" {
		t.Fatalf("finished record was modified: %#v", records[0])
	}
	if records[1].Status != "error" || records[1].Summary != "Cancelled" {
		t.Fatalf("stopped record not finalized: %#v", records[1])
	}
	if records[1].Tools[0].Status != "error" || records[1].SummaryBusy {
		t.Fatalf("stopped tool not finalized: %#v", records[1])
	}
	if err := st.DeleteChat(chat.ID); err != nil {
		t.Fatal(err)
	}
	records, err = st.ListSubagentRecords(chat.ID)
	if err != nil {
		t.Fatal(err)
	}
	if len(records) != 0 {
		t.Fatalf("subagent records survived chat delete: %#v", records)
	}
}

func strPtr(value string) *string { return &value }

func TestProvidersModelsAndKnowledge(t *testing.T) {
	st := testStore(t)
	provider, err := st.CreateProvider("mock", "http://127.0.0.1:1/v1", "secret", "")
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
