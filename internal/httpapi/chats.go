package httpapi

import (
	"encoding/json"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"time"

	"ks-agent/internal/agentrunner"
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
	state := model.ChatExtensionsState{Skills: []model.ChatSkill{}, Knowledge: []model.ChatKnowledge{}, McpServers: []model.ChatMcpServer{}, LspServers: []model.ChatLspServer{}}
	for _, item := range s.skills.ListForProject(projectID) {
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
		state.McpServers = append(state.McpServers, model.ChatMcpServer{McpServerInfo: item, Enabled: !disabledSet("mcp")[item.Name]})
	}
	for _, item := range s.lsp.ListForProject(projectID) {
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
	if kind != "skill" && kind != "knowledge" && kind != "mcp" && kind != "lsp" {
		writeJSON(w, 400, map[string]string{"error": "kind must be skill, knowledge, mcp or lsp"})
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
	var body struct {
		Content  string `json:"content"`
		ModelID  string `json:"modelId"`
		Provider *struct {
			BaseURL string `json:"baseUrl"`
			APIKey  string `json:"apiKey"`
		} `json:"provider"`
		Model *struct {
			ID            string `json:"id"`
			Name          string `json:"name"`
			ModelID       string `json:"modelId"`
			ContextWindow int64  `json:"contextWindow"`
		} `json:"model"`
	}
	if !decodeJSON(w, r, &body) {
		return
	}
	if (body.Provider == nil) != (body.Model == nil) {
		writeJSON(w, 400, map[string]string{"error": "provider and model overrides must be sent together"})
		return
	}
	modelID := strings.TrimSpace(body.ModelID)
	var modelOverride *model.ModelEntry
	var providerOverride *model.Provider
	if body.Model != nil {
		baseURL := strings.TrimRight(strings.TrimSpace(body.Provider.BaseURL), "/")
		if !isHTTPURL(baseURL) {
			writeJSON(w, 400, map[string]string{"error": "provider baseUrl must start with http:// or https://"})
			return
		}
		if len(baseURL) > 500 || len(body.Provider.APIKey) > 10000 {
			writeJSON(w, 413, map[string]string{"error": "provider fields are too large"})
			return
		}
		modelName := strings.TrimSpace(body.Model.ModelID)
		if modelName == "" {
			writeJSON(w, 400, map[string]string{"error": "model modelId is required"})
			return
		}
		if body.Model.ContextWindow < 1_000 || body.Model.ContextWindow > 10_000_000 {
			writeJSON(w, 400, map[string]string{"error": "contextWindow must be between 1000 and 10000000"})
			return
		}
		id := strings.TrimSpace(body.Model.ID)
		if id == "" {
			id = modelID
		}
		if modelID == "" {
			modelID = id
		}
		name := safeName(body.Model.Name)
		if name == "" {
			name = modelName
		}
		modelOverride = &model.ModelEntry{ID: id, Name: name, ModelID: modelName, ContextWindow: body.Model.ContextWindow}
		providerOverride = &model.Provider{BaseURL: baseURL, APIKey: body.Provider.APIKey}
	}
	updated, err := s.runner.Start(agentrunner.StartOptions{
		Chat: *chat, Project: *project, Content: body.Content, ModelID: modelID,
		ModelOverride: modelOverride, ProviderOverride: providerOverride,
	})
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, 202, map[string]any{"ok": true, "chatId": chat.ID, "title": updated.Title})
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
