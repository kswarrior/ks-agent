package agentrunner

import (
	"encoding/json"
	"log"
	"strings"

	"ks-agent/internal/model"
	"ks-agent/internal/store"
)

func eventString(value any) string {
	if text, ok := value.(string); ok {
		return text
	}
	return ""
}

func eventInt64(value any) int64 {
	switch number := value.(type) {
	case float64:
		return int64(number)
	case float32:
		return int64(number)
	case int:
		return int64(number)
	case int64:
		return number
	case json.Number:
		if parsed, err := number.Int64(); err == nil {
			return parsed
		}
	}
	return 0
}

func eventBool(value any) bool {
	result, _ := value.(bool)
	return result
}

func eventObject(value any) map[string]any {
	object, _ := value.(map[string]any)
	return object
}

func (m *Manager) subagentChatID(runID string) string {
	m.mu.Lock()
	defer m.mu.Unlock()
	if run := m.runs[runID]; run != nil {
		return run.ChatID
	}
	return ""
}

func (m *Manager) handleSubagentEvent(runID string, event model.AgentEvent) {
	id := eventString(event["id"])
	typ := eventString(event["type"])
	if id == "" || typ == "" {
		return
	}
	chatID := m.subagentChatID(runID)
	if chatID == "" {
		return
	}
	now := store.Now()
	m.subagentMu.Lock()
	defer m.subagentMu.Unlock()
	if m.subagents == nil {
		m.subagents = map[string]*model.SubagentRecord{}
	}
	record := m.subagents[id]
	if typ == "subagent_start" || record == nil {
		record = &model.SubagentRecord{
			ID:           id,
			ChatID:       chatID,
			RunID:        runID,
			ParentCallID: eventString(event["parentCallId"]),
			Role:         eventString(event["role"]),
			Task:         eventString(event["task"]),
			ModelID:      eventString(event["modelId"]),
			Status:       "running",
			Tools:        []model.SubagentRecordTool{},
			CreatedAt:    now,
		}
		m.subagents[id] = record
	}
	if record.Role == "" {
		record.Role = eventString(event["role"])
	}
	if record.ChatID == "" {
		record.ChatID = chatID
	}
	if record.RunID == "" {
		record.RunID = runID
	}

	writeDB := true
	switch typ {
	case "subagent_start":
		// The record was initialized above.
	case "subagent_step":
		record.Status = "running"
		record.Content = ""
		record.Steps = eventInt64(event["step"])
		record.MaxSteps = eventInt64(event["maxSteps"])
	case "subagent_token":
		record.Content += eventString(event["text"])
		writeDB = false
	case "subagent_tool_start":
		call := eventObject(event["call"])
		toolID := eventString(call["id"])
		if toolID != "" {
			found := false
			for i := range record.Tools {
				if record.Tools[i].ID == toolID {
					record.Tools[i].Name = eventString(call["name"])
					record.Tools[i].Arguments = eventString(call["arguments"])
					record.Tools[i].Status = "running"
					found = true
					break
				}
			}
			if !found {
				record.Tools = append(record.Tools, model.SubagentRecordTool{
					ID:        toolID,
					Name:      eventString(call["name"]),
					Arguments: eventString(call["arguments"]),
					Status:    "running",
				})
			}
		}
	case "subagent_tool_end":
		call := eventObject(event["call"])
		result := eventObject(event["result"])
		toolID := eventString(call["id"])
		status := "error"
		if eventBool(result["ok"]) {
			status = "ok"
		}
		if toolID != "" {
			found := false
			for i := range record.Tools {
				if record.Tools[i].ID == toolID {
					record.Tools[i].Name = eventString(call["name"])
					record.Tools[i].Arguments = eventString(call["arguments"])
					record.Tools[i].Status = status
					record.Tools[i].Output = eventString(result["output"])
					record.Tools[i].DurationMS = eventInt64(event["durationMs"])
					found = true
					break
				}
			}
			if !found {
				record.Tools = append(record.Tools, model.SubagentRecordTool{
					ID:         toolID,
					Name:       eventString(call["name"]),
					Arguments:  eventString(call["arguments"]),
					Status:     status,
					Output:     eventString(result["output"]),
					DurationMS: eventInt64(event["durationMs"]),
				})
			}
		}
	case "subagent_context":
		record.ContextTokens = eventInt64(event["contextTokens"])
		record.ContextWindow = eventInt64(event["contextWindow"])
	case "subagent_summary_start":
		record.SummaryBusy = true
		record.SummaryError = ""
		record.ContextTokens = eventInt64(event["estimatedTokens"])
		record.ContextWindow = eventInt64(event["contextWindow"])
	case "subagent_summary":
		summary := eventObject(event["summary"])
		parsed := &model.SubagentContextSummary{
			Summary:         eventString(summary["summary"]),
			CoveredMessages: int(eventInt64(summary["coveredMessages"])),
			TotalMessages:   int(eventInt64(summary["totalMessages"])),
			UpdatedAt:       eventInt64(summary["updatedAt"]),
		}
		if parsed.UpdatedAt == 0 {
			parsed.UpdatedAt = now
		}
		record.ContextSummary = parsed
		record.SummaryBusy = false
		record.SummaryError = ""
	case "subagent_summary_error":
		record.SummaryBusy = false
		record.SummaryError = eventString(event["message"])
	case "subagent_done":
		ok := eventBool(event["ok"])
		if ok {
			record.Status = "done"
		} else {
			record.Status = "error"
		}
		record.Summary = eventString(event["summary"])
		record.Steps = eventInt64(event["steps"])
		record.DurationMS = eventInt64(event["durationMs"])
		record.SummaryBusy = false
		toolStatus := "error"
		if ok {
			toolStatus = "ok"
		}
		for i := range record.Tools {
			if record.Tools[i].Status == "running" {
				record.Tools[i].Status = toolStatus
			}
		}
	default:
		writeDB = false
	}
	if !writeDB {
		return
	}
	record.UpdatedAt = now
	if err := m.store.UpsertSubagentRecord(cloneSubagentRecord(record)); err != nil {
		log.Printf("save subagent record %s: %v", record.ID, err)
	}
}

func cloneSubagentRecord(record *model.SubagentRecord) model.SubagentRecord {
	copied := *record
	copied.Tools = append([]model.SubagentRecordTool(nil), record.Tools...)
	if record.ContextSummary != nil {
		summary := *record.ContextSummary
		copied.ContextSummary = &summary
	}
	return copied
}

func (m *Manager) finalizeSubagentsForRun(runID, eventType string, event model.AgentEvent) {
	chatID := m.subagentChatID(runID)
	if chatID == "" {
		return
	}
	message := "Subagent did not finish"
	if eventBool(event["aborted"]) {
		message = "Cancelled"
	}
	if eventType == "error" {
		detail := eventString(event["message"])
		if detail == "" {
			detail = eventString(event["error"])
		}
		if strings.TrimSpace(detail) != "" {
			message = "Subagent failed: " + detail
		} else {
			message = "Subagent failed"
		}
	}
	now := store.Now()
	m.subagentMu.Lock()
	toSave := []model.SubagentRecord{}
	for id, record := range m.subagents {
		if record.RunID != runID {
			continue
		}
		if record.Status == "running" {
			record.Status = "error"
			if strings.TrimSpace(record.Summary) == "" {
				record.Summary = message
			}
			record.SummaryBusy = false
			for i := range record.Tools {
				if record.Tools[i].Status == "running" {
					record.Tools[i].Status = "error"
				}
			}
			record.UpdatedAt = now
			toSave = append(toSave, cloneSubagentRecord(record))
		}
		delete(m.subagents, id)
	}
	for _, record := range toSave {
		if err := m.store.UpsertSubagentRecord(record); err != nil {
			log.Printf("finalize subagent record %s: %v", record.ID, err)
		}
	}
	m.subagentMu.Unlock()
	if err := m.store.FailRunningSubagents(chatID, runID, message); err != nil {
		log.Printf("fail running subagents for chat %s: %v", chatID, err)
	}
}
