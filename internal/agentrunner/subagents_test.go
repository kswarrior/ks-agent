package agentrunner

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"ks-agent/internal/config"
	"ks-agent/internal/model"
	"ks-agent/internal/store"
)

func testSubagentStore(t *testing.T) *store.Store {
	t.Helper()
	root := t.TempDir()
	cfg := &config.Config{Root: root, ConfigDir: filepath.Join(root, ".ks-agent"), DBPath: filepath.Join(root, "storage", "ksagent.db")}
	if err := os.MkdirAll(cfg.ConfigDir, 0o755); err != nil {
		t.Fatal(err)
	}
	st, err := store.New(cfg)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st
}

func dispatchTestEvent(t *testing.T, m *Manager, runID string, event map[string]any) {
	t.Helper()
	raw, err := json.Marshal(map[string]any{"runId": runID, "event": event})
	if err != nil {
		t.Fatal(err)
	}
	m.handleEvent(raw)
}

func TestSubagentEventsPersistToolsAndFinalizeOnStop(t *testing.T) {
	st := testSubagentStore(t)
	m := &Manager{
		store:     st,
		runs:      map[string]*Run{},
		chatRuns:  map[string]string{},
		subagents: map[string]*model.SubagentRecord{},
	}
	m.runs["run_1"] = &Run{ID: "run_1", ChatID: "chat_1"}

	dispatchTestEvent(t, m, "run_1", map[string]any{
		"type": "subagent_start", "id": "sub_1", "role": "execute", "task": "fix it",
		"parentCallId": "call_1", "modelId": "model_1",
	})
	dispatchTestEvent(t, m, "run_1", map[string]any{
		"type": "subagent_step", "id": "sub_1", "role": "execute", "step": 1, "maxSteps": 4,
	})
	dispatchTestEvent(t, m, "run_1", map[string]any{
		"type": "subagent_tool_start", "id": "sub_1", "role": "execute",
		"call": map[string]any{"id": "tool_1", "name": "read_file", "arguments": `{"path":"a.go"}`},
	})
	records, err := st.ListSubagentRecords("chat_1")
	if err != nil {
		t.Fatal(err)
	}
	if len(records) != 1 || len(records[0].Tools) != 1 || records[0].Tools[0].Status != "running" {
		t.Fatalf("tool_start not persisted: %#v", records)
	}
	dispatchTestEvent(t, m, "run_1", map[string]any{
		"type": "subagent_tool_end", "id": "sub_1", "role": "execute",
		"call":       map[string]any{"id": "tool_1", "name": "read_file", "arguments": `{"path":"a.go"}`},
		"result":     map[string]any{"ok": true, "output": "package main"},
		"durationMs": 25,
	})
	dispatchTestEvent(t, m, "run_1", map[string]any{
		"type": "subagent_done", "id": "sub_1", "role": "execute", "ok": true,
		"summary": "fixed", "steps": 2, "durationMs": 500,
	})
	records, err = st.ListSubagentRecords("chat_1")
	if err != nil {
		t.Fatal(err)
	}
	if len(records) != 1 {
		t.Fatalf("records = %d, want 1", len(records))
	}
	rec := records[0]
	if rec.Status != "done" || rec.ParentCallID != "call_1" || rec.Summary != "fixed" {
		t.Fatalf("unexpected record: %#v", rec)
	}
	if len(rec.Tools) != 1 || rec.Tools[0].Status != "ok" || rec.Tools[0].Output != "package main" || rec.Tools[0].DurationMS != 25 {
		t.Fatalf("tool_end not persisted: %#v", rec.Tools)
	}

	m.runs["run_2"] = &Run{ID: "run_2", ChatID: "chat_2"}
	dispatchTestEvent(t, m, "run_2", map[string]any{
		"type": "subagent_start", "id": "sub_2", "role": "debug", "task": "inspect",
		"parentCallId": "call_2",
	})
	dispatchTestEvent(t, m, "run_2", map[string]any{
		"type": "subagent_tool_start", "id": "sub_2", "role": "debug",
		"call": map[string]any{"id": "tool_2", "name": "grep", "arguments": `{"pattern":"x"}`},
	})
	dispatchTestEvent(t, m, "run_2", map[string]any{
		"type": "done", "aborted": true,
	})
	records, err = st.ListSubagentRecords("chat_2")
	if err != nil {
		t.Fatal(err)
	}
	if len(records) != 1 {
		t.Fatalf("chat_2 records = %#v", records)
	}
	rec = records[0]
	if rec.Status != "error" || rec.Summary != "Cancelled" {
		t.Fatalf("stopped record not finalized: %#v", rec)
	}
	if len(rec.Tools) != 1 || rec.Tools[0].Status != "error" {
		t.Fatalf("stopped tool not retained: %#v", rec.Tools)
	}
}
