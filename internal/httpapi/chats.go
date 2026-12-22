package httpapi

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"ks-agent/internal/agentrunner"
	"ks-agent/internal/apperr"
	"ks-agent/internal/browser"
	"ks-agent/internal/model"
)

func (s *Server) listChats(w http.ResponseWriter, r *http.Request) {
	project, err := s.store.GetProject(r.PathValue("id"))
	if err != nil {
		writeError(w, err)
		return
	}
	chats, err := s.store.ListChats(project.ID)
	if err != nil {
		writeError(w, err)
		return
	}
	if len(chats) == 0 {
		chat, err := s.store.CreateChat(project.ID, "New chat", nil)
		if err != nil {
			writeError(w, err)
			return
		}
		chats = []model.Chat{*chat}
	}
	writeJSON(w, 200, chats)
}

func (s *Server) createChat(w http.ResponseWriter, r *http.Request) {
	project, err := s.store.GetProject(r.PathValue("id"))
	if err != nil {
		writeError(w, err)
		return
	}
	var body map[string]any
	_ = decodeBodyOptional(r, &body)
	title := strings.TrimSpace(strVal(body["title"]))
	if title == "" {
		title = "New chat"
	}
	if len(title) > 120 {
		title = title[:120]
	}
	clientModel, _ := body["clientModel"].(bool)
	var modelID *string
	if id := strings.TrimSpace(strVal(body["modelId"])); id != "" {
		if _, err := s.store.GetModel(id); err != nil && !clientModel {
			writeError(w, err)
			return
		}
		modelID = &id
	}
	chat, err := s.store.CreateChat(project.ID, title, modelID)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, 201, chat)
}

func (s *Server) getChat(w http.ResponseWriter, r *http.Request) {
	chat, err := s.store.GetChat(r.PathValue("id"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, 200, chat)
}

func (s *Server) updateChat(w http.ResponseWriter, r *http.Request) {
	chat, err := s.store.GetChat(r.PathValue("id"))
	if err != nil {
		writeError(w, err)
		return
	}
	var body map[string]any
	if !decodeJSON(w, r, &body) {
		return
	}
	title := chat.Title
	if _, present := body["title"]; present {
		title = safeName(body["title"])
		if title == "" {
			writeJSON(w, 400, map[string]string{"error": "title must be a non-empty string"})
			return
		}
	}
	clientModel, _ := body["clientModel"].(bool)
	modelID := chat.ModelID
	if raw, present := body["modelId"]; present {
		if raw == nil {
			modelID = nil
		} else if id, ok := raw.(string); ok && id != "" {
			if _, err := s.store.GetModel(id); err != nil && !clientModel {
				writeError(w, err)
				return
			}
			modelID = &id
		} else {
			writeJSON(w, 400, map[string]string{"error": "modelId must be a string or null"})
			return
		}
	}
	updated, err := s.store.UpdateChat(chat.ID, title, modelID)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, 200, updated)
}

func (s *Server) deleteChat(w http.ResponseWriter, r *http.Request) {
	chat, err := s.store.GetChat(r.PathValue("id"))
	if err != nil {
		writeError(w, err)
		return
	}
	s.runner.Cancel(chat.ID)
	if err := s.store.DeleteChat(chat.ID); err != nil {
		writeError(w, err)
		return
	}
	chats, _ := s.store.ListChats(chat.ProjectID)
	if len(chats) == 0 {
		_, _ = s.store.CreateChat(chat.ProjectID, "New chat", nil)
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}

func (s *Server) chatExtensions(w http.ResponseWriter, r *http.Request) {
	chat, err := s.store.GetChat(r.PathValue("id"))
	if err != nil {
		writeError(w, err)
		return
	}
	project, err := s.store.GetProject(chat.ProjectID)
	if err != nil {
		writeError(w, err)
		return
	}
	state, err := s.chatExtensionState(chat.ID, project.ID)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, 200, state)
}

func (s *Server) chatExtensionState(chatID, projectID string) (model.ChatExtensionsState, error) {
	disabled, err := s.store.ListChatDisabled(chatID)
	if err != nil {
		return model.ChatExtensionsState{}, err
	}
	disabledSet := func(kind string) map[string]bool {
		out := map[string]bool{}
		for _, name := range disabled[kind] {
			out[name] = true
		}
		return out
	}
	state := model.ChatExtensionsState{Skills: []model.ChatSkill{}, Knowledge: []model.ChatKnowledge{}, McpServers: []model.ChatMcpServer{}, LspServers: []model.ChatLspServer{}, BrowserEnabled: true}
	if s.cfg != nil && !s.cfg.BrowserEnabled {
		state.BrowserEnabled = false
	}
	if disabledSet("browser")["browser"] || disabledSet("browser")["*"] {
		state.BrowserEnabled = false
	}
	for _, item := range s.skills.ListForProject(projectID) {
		if item.Projects == nil {
			item.Projects = []string{}
		}
		state.Skills = append(state.Skills, model.ChatSkill{SkillInfo: item, Enabled: !disabledSet("skill")[item.Name]})
	}
	entries := []model.KnowledgeEntry{}
	if items, err := s.store.ListKnowledge(model.KnowledgeProject, projectID); err == nil {
		entries = append(entries, items...)
	}
	if items, err := s.store.ListKnowledge(model.KnowledgeGlobal, ""); err == nil {
		entries = append(entries, items...)
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].Title < entries[j].Title })
	for _, entry := range entries {
		if !entry.Enabled {
			continue
		}
		state.Knowledge = append(state.Knowledge, model.ChatKnowledge{
			ChatKnowledgeInfo: model.ChatKnowledgeInfo{
				ID: entry.ID, Scope: entry.Scope, ProjectID: entry.ProjectID,
				Title: entry.Title, Source: entry.Source, Enabled: true,
				CreatedAt: entry.CreatedAt, UpdatedAt: entry.UpdatedAt,
			},
			Enabled: !disabledSet("knowledge")[entry.ID],
		})
	}
	for _, item := range s.mcp.ListForProject(projectID) {
		if item.Projects == nil {
			item.Projects = []string{}
		}
		if item.Tools == nil {
			item.Tools = []model.McpToolInfo{}
		}
		state.McpServers = append(state.McpServers, model.ChatMcpServer{McpServerInfo: item, Enabled: !disabledSet("mcp")[item.Name]})
	}
	for _, item := range s.lsp.ListForProject(projectID) {
		if item.Projects == nil {
			item.Projects = []string{}
		}
		if item.Extensions == nil {
			item.Extensions = []string{}
		}
		state.LspServers = append(state.LspServers, model.ChatLspServer{LspServerInfo: item, Enabled: !disabledSet("lsp")[item.Name]})
	}
	return state, nil
}

func (s *Server) patchChatExtensions(w http.ResponseWriter, r *http.Request) {
	chat, err := s.store.GetChat(r.PathValue("id"))
	if err != nil {
		writeError(w, err)
		return
	}
	project, err := s.store.GetProject(chat.ProjectID)
	if err != nil {
		writeError(w, err)
		return
	}
	var body map[string]any
	if !decodeJSON(w, r, &body) {
		return
	}
	kind := strVal(body["kind"])
	if kind != "skill" && kind != "knowledge" && kind != "mcp" && kind != "lsp" && kind != "browser" {
		writeJSON(w, 400, map[string]string{"error": "kind must be skill, knowledge, mcp, lsp or browser"})
		return
	}
	rawName := strings.TrimSpace(strVal(body["name"]))
	name := rawName
	if kind != "knowledge" {
		name = strings.ToLower(name)
	}
	if name == "" {
		writeJSON(w, 400, map[string]string{"error": "name is required"})
		return
	}
	enabled, ok := body["enabled"].(bool)
	if !ok {
		writeJSON(w, 400, map[string]string{"error": "enabled must be a boolean"})
		return
	}
	resolved := name
	available := false
	switch kind {
	case "skill":
		for _, item := range s.skills.ListForProject(project.ID) {
			if item.Name == name {
				available = true
				break
			}
		}
	case "knowledge":
		entries := []model.KnowledgeEntry{}
		if items, err := s.store.ListKnowledge(model.KnowledgeProject, project.ID); err == nil {
			entries = append(entries, items...)
		}
		if items, err := s.store.ListKnowledge(model.KnowledgeGlobal, ""); err == nil {
			entries = append(entries, items...)
		}
		for _, entry := range entries {
			if !entry.Enabled {
				continue
			}
			if entry.ID == name || entry.Title == name {
				available = true
				resolved = entry.ID
				break
			}
		}
	case "mcp":
		for _, item := range s.mcp.ListForProject(project.ID) {
			if item.Name == name {
				available = true
				break
			}
		}
	case "lsp":
		for _, item := range s.lsp.ListForProject(project.ID) {
			if item.Name == name {
				available = true
				break
			}
		}
	case "browser":
		// The browser is a single per-chat toggle ("browser") or an
		// individual browser_* tool name.
		if name == "browser" || name == "*" || browser.IsTool(name) {
			available = true
		}
	}
	if !available {
		writeJSON(w, 404, map[string]string{"error": fmt.Sprintf("%s %q is not enabled for this project", kind, name)})
		return
	}
	disabled, _ := s.store.ListChatDisabled(chat.ID)
	names := []string{}
	for _, item := range disabled[kind] {
		if item != resolved {
			names = append(names, item)
		}
	}
	if !enabled {
		names = append(names, resolved)
	}
	if err := s.store.SetChatDisabled(chat.ID, kind, names); err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true, "kind": kind, "name": resolved, "enabled": enabled})
}

func (s *Server) listMessages(w http.ResponseWriter, r *http.Request) {
	chat, err := s.store.GetChat(r.PathValue("id"))
	if err != nil {
		writeError(w, err)
		return
	}
	messages, err := s.store.ListMessages(chat.ID)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, 200, messages)
}

func (s *Server) listSubagents(w http.ResponseWriter, r *http.Request) {
	chat, err := s.store.GetChat(r.PathValue("id"))
	if err != nil {
		writeError(w, err)
		return
	}
	if !s.runner.Active(chat.ID) {
		_ = s.store.FailRunningSubagents(chat.ID, "", "Stopped")
	}
	records, err := s.store.ListSubagentRecords(chat.ID)
	if err != nil {
		writeError(w, err)
		return
	}
	if records == nil {
		records = []model.SubagentRecord{}
	}
	writeJSON(w, 200, records)
}

func (s *Server) postMessage(w http.ResponseWriter, r *http.Request) {
	chat, err := s.store.GetChat(r.PathValue("id"))
	if err != nil {
		writeError(w, err)
		return
	}
	project, err := s.store.GetProject(chat.ProjectID)
	if err != nil {
		writeError(w, err)
		return
	}
	var body map[string]any
	if !decodeJSON(w, r, &body) {
		return
	}
	modelID, modelOverride, providerOverride, err := parseRunOverrides(body, strVal(body["modelId"]))
	if err != nil {
		writeError(w, err)
		return
	}
	subagentModels, err := parseSubagentModels(body["subagentModels"])
	if err != nil {
		writeError(w, err)
		return
	}
	updated, err := s.runner.Start(agentrunner.StartOptions{
		Chat: *chat, Project: *project, Content: strVal(body["content"]), ModelID: modelID,
		ModelOverride: modelOverride, ProviderOverride: providerOverride,
		AgentMode:             strVal(body["mode"]),
		ParallelSubagents:     boolVal(body["parallelSubagents"]),
		Delegator:             boolVal(body["delegator"]),
		TestFailurePolicy:     strVal(body["testFailurePolicy"]),
		PreviewMismatchPolicy: strVal(body["previewMismatchPolicy"]),
		MainMaxSteps:          parseMainMaxSteps(body),
		SubagentModels:        subagentModels,
		SubagentMaxSteps:      nonNegativeIntVal(body["subagentMaxSteps"]),
		SubagentMaxParallel:   nonNegativeIntVal(body["subagentMaxParallel"]),
	})
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, 202, map[string]any{"ok": true, "chatId": chat.ID, "title": updated.Title})
}

func (s *Server) deletePrompt(w http.ResponseWriter, r *http.Request) {
	chat, err := s.store.GetChat(r.PathValue("id"))
	if err != nil {
		writeError(w, err)
		return
	}
	if s.runner.Active(chat.ID) {
		writeError(w, apperr.Conflict("cannot delete prompts while a run is active"))
		return
	}
	deleted, err := s.store.DeletePromptMessages(chat.ID, r.PathValue("messageId"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true, "deleted": deleted})
}

func (s *Server) events(w http.ResponseWriter, r *http.Request) {
	chat, err := s.store.GetChat(r.PathValue("id"))
	if err != nil {
		writeError(w, err)
		return
	}
	if s.runner.Get(chat.ID) == nil {
		writeJSON(w, 404, map[string]string{"error": "no active run"})
		return
	}
	flusher, ok := w.(http.Flusher)
	if !ok {
		writeJSON(w, 500, map[string]string{"error": "streaming is not supported"})
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.WriteHeader(200)
	flusher.Flush()
	index := 0
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()
	for {
		events, done, exists := s.runner.Events(chat.ID, index)
		if !exists {
			return
		}
		for _, event := range events {
			data, _ := json.Marshal(event)
			_, _ = fmt.Fprintf(w, "data: %s\n\n", data)
			index++
		}
		if len(events) > 0 {
			flusher.Flush()
		}
		if done {
			return
		}
		select {
		case <-r.Context().Done():
			return
		case <-ticker.C:
		}
	}
}

// pollEvents delivers run events as a plain JSON response using long polling.
// Unlike SSE, the response completes as soon as events are available, so
// reverse proxies and tunnels (e.g. Cloudflare) forward it immediately
// instead of buffering the whole stream until the run finishes.
func (s *Server) pollEvents(w http.ResponseWriter, r *http.Request) {
	chat, err := s.store.GetChat(r.PathValue("id"))
	if err != nil {
		writeError(w, err)
		return
	}
	if s.runner.Get(chat.ID) == nil {
		writeJSON(w, 404, map[string]string{"error": "no active run"})
		return
	}
	index := 0
	if raw := r.URL.Query().Get("index"); raw != "" {
		if parsed, convErr := strconv.Atoi(raw); convErr == nil && parsed > 0 {
			index = parsed
		}
	}
	deadline := time.Now().Add(25 * time.Second)
	for {
		events, done, exists := s.runner.Events(chat.ID, index)
		if !exists {
			writeJSON(w, 404, map[string]string{"error": "no active run"})
			return
		}
		if len(events) > 0 || done || !time.Now().Before(deadline) {
			if events == nil {
				events = []model.AgentEvent{}
			}
			writeJSON(w, 200, map[string]any{"events": events, "index": index + len(events), "done": done})
			return
		}
		select {
		case <-r.Context().Done():
			return
		case <-time.After(100 * time.Millisecond):
		}
	}
}

func (s *Server) runStatus(w http.ResponseWriter, r *http.Request) {
	chat, err := s.store.GetChat(r.PathValue("id"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, 200, map[string]bool{"active": s.runner.Active(chat.ID)})
}

func (s *Server) stopRun(w http.ResponseWriter, r *http.Request) {
	chat, err := s.store.GetChat(r.PathValue("id"))
	if err != nil {
		writeError(w, err)
		return
	}
	if s.runner.Get(chat.ID) == nil {
		writeJSON(w, 404, map[string]string{"error": "no active run"})
		return
	}
	s.runner.Cancel(chat.ID)
	writeJSON(w, 200, map[string]bool{"ok": true})
}

func (s *Server) getSummary(w http.ResponseWriter, r *http.Request) {
	chat, err := s.store.GetChat(r.PathValue("id"))
	if err != nil {
		writeError(w, err)
		return
	}
	summary, err := s.store.GetChatSummary(chat.ID)
	if err != nil {
		writeError(w, err)
		return
	}
	if summary == nil {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(200)
		_, _ = w.Write([]byte("null\n"))
		return
	}
	writeJSON(w, 200, summary)
}

func (s *Server) putSummary(w http.ResponseWriter, r *http.Request) {
	chat, err := s.store.GetChat(r.PathValue("id"))
	if err != nil {
		writeError(w, err)
		return
	}
	var body map[string]any
	if !decodeJSON(w, r, &body) {
		return
	}
	summary := strings.TrimSpace(strVal(body["summary"]))
	if summary == "" {
		writeJSON(w, 400, map[string]string{"error": "summary must be a non-empty string"})
		return
	}
	if len(summary) > 50000 {
		writeJSON(w, 400, map[string]string{"error": "summary must be 50000 characters or fewer"})
		return
	}
	current, _ := s.store.GetChatSummary(chat.ID)
	messages, _ := s.store.ListMessages(chat.ID)
	requested := strVal(body["coveredMessageId"])
	covered := ""
	for _, message := range messages {
		if message.ID == requested {
			covered = requested
			break
		}
	}
	if covered == "" && current != nil {
		covered = current.CoveredMessageID
	}
	if covered == "" && len(messages) > 0 {
		covered = messages[len(messages)-1].ID
	}
	saved := model.ChatSummary{ChatID: chat.ID, Summary: summary, CoveredMessageID: covered}
	if err := s.store.SaveChatSummary(saved); err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, 200, saved)
}

func (s *Server) deleteSummary(w http.ResponseWriter, r *http.Request) {
	chat, err := s.store.GetChat(r.PathValue("id"))
	if err != nil {
		writeError(w, err)
		return
	}
	if err := s.store.DeleteChatSummary(chat.ID); err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}

func (s *Server) generateSummary(w http.ResponseWriter, r *http.Request) {
	chat, err := s.store.GetChat(r.PathValue("id"))
	if err != nil {
		writeError(w, err)
		return
	}
	project, err := s.store.GetProject(chat.ProjectID)
	if err != nil {
		writeError(w, err)
		return
	}
	if s.runner.Active(chat.ID) {
		writeError(w, apperr.Conflict("AI is running on this chat. Stop it before generating a summary."))
		return
	}
	var body map[string]any
	if err := decodeBodyOptional(r, &body); err != nil {
		writeJSON(w, 400, map[string]string{"error": "JSON body required"})
		return
	}
	modelID, modelOverride, providerOverride, err := parseRunOverrides(body, strVal(body["modelId"]))
	if err != nil {
		writeError(w, err)
		return
	}
	if modelID == "" && chat.ModelID != nil {
		modelID = *chat.ModelID
	}
	if modelID == "" {
		writeError(w, apperr.BadRequest("modelId is required (add a provider and model first)"))
		return
	}
	if modelOverride == nil {
		if _, err := s.store.GetModel(modelID); err != nil {
			writeError(w, err)
			return
		}
	}
	ctx, cancel := context.WithTimeout(r.Context(), 120*time.Second)
	defer cancel()
	summary, err := s.runner.SummarizeChat(ctx, *chat, *project, modelID, providerOverride, modelOverride)
	if err != nil {
		if ctx.Err() != nil {
			writeJSON(w, 504, map[string]string{"error": "summary generation timed out"})
			return
		}
		writeError(w, err)
		return
	}
	writeJSON(w, 200, summary)
}

func (s *Server) listQuestions(w http.ResponseWriter, r *http.Request) {
	chat, err := s.store.GetChat(r.PathValue("id"))
	if err != nil {
		writeError(w, err)
		return
	}
	questions, err := s.store.ListQuestions(chat.ID)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, 200, questions)
}

func (s *Server) answerQuestion(w http.ResponseWriter, r *http.Request) {
	chat, err := s.store.GetChat(r.PathValue("id"))
	if err != nil {
		writeError(w, err)
		return
	}
	question, err := s.store.GetQuestion(r.PathValue("qid"))
	if err != nil || question.ChatID != chat.ID {
		writeJSON(w, 404, map[string]string{"error": "question not found"})
		return
	}
	var body map[string]any
	if !decodeJSON(w, r, &body) {
		return
	}
	answer := strings.TrimSpace(strVal(body["answer"]))
	if answer == "" {
		writeJSON(w, 400, map[string]string{"error": "answer is required"})
		return
	}
	if len(answer) > 2000 {
		writeJSON(w, 400, map[string]string{"error": "answer too long"})
		return
	}
	if !question.AllowCustom {
		found := false
		for _, option := range question.Options {
			if option == answer {
				found = true
				break
			}
		}
		if !found {
			writeJSON(w, 400, map[string]string{"error": "custom answer not allowed for this question"})
			return
		}
	}
	wasPending := question.Status == "pending"
	selected := (*string)(nil)
	for _, option := range question.Options {
		if option == answer {
			value := answer
			selected = &value
			break
		}
	}
	updated, err := s.store.AnswerQuestion(question.ID, answer, selected)
	if err != nil {
		writeError(w, err)
		return
	}
	if wasPending {
		s.runner.ResolveQuestion(question.ID, answer)
		run := s.runner.Get(chat.ID)
		if run != nil && !run.Done {
			s.runner.AppendQuestionEvent(run.ID, updated)
		}
	}
	writeJSON(w, 200, updated)
}
