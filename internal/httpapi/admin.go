package httpapi

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"ks-agent/internal/apperr"
	"ks-agent/internal/discovery"
	"ks-agent/internal/model"
	"ks-agent/internal/skills"
)

// Providers
func (s *Server) listProviders(w http.ResponseWriter, r *http.Request) {
	providers, err := s.store.ListProviders()
	if err != nil {
		writeError(w, err)
		return
	}
	out := []model.ProviderPublic{}
	for _, provider := range providers {
		out = append(out, provider.Public())
	}
	writeJSON(w, 200, out)
}

func (s *Server) createProvider(w http.ResponseWriter, r *http.Request) {
	var body map[string]any
	if !decodeJSON(w, r, &body) {
		return
	}
	name := safeName(body["name"])
	baseURL := strings.TrimSpace(strVal(body["baseUrl"]))
	apiKey := strings.TrimSpace(strVal(body["apiKey"]))
	if name == "" {
		writeJSON(w, 400, map[string]string{"error": "name is required"})
		return
	}
	if !isHTTPURL(baseURL) {
		writeJSON(w, 400, map[string]string{"error": "baseUrl must start with http:// or https://"})
		return
	}
	if len(baseURL) > 500 || len(apiKey) > 10000 {
		writeJSON(w, 413, map[string]string{"error": "provider fields are too large"})
		return
	}
	modelsEndpoint, err := discovery.NormalizeModelsEndpoint(strVal(body["modelsEndpoint"]))
	if err != nil {
		writeJSON(w, 400, map[string]string{"error": err.Error()})
		return
	}
	provider, err := s.store.CreateProvider(name, strings.TrimRight(baseURL, "/"), apiKey, modelsEndpoint)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, 201, provider.Public())
}

func (s *Server) updateProvider(w http.ResponseWriter, r *http.Request) {
	provider, err := s.store.GetProvider(r.PathValue("id"))
	if err != nil {
		writeError(w, err)
		return
	}
	var body map[string]any
	if !decodeJSON(w, r, &body) {
		return
	}
	name := provider.Name
	if _, present := body["name"]; present {
		name = safeName(body["name"])
		if name == "" {
			writeJSON(w, 400, map[string]string{"error": "name must be a non-empty string"})
			return
		}
	}
	baseURL := provider.BaseURL
	if _, present := body["baseUrl"]; present {
		baseURL = strings.TrimRight(strings.TrimSpace(strVal(body["baseUrl"])), "/")
		if !isHTTPURL(baseURL) {
			writeJSON(w, 400, map[string]string{"error": "baseUrl must start with http:// or https://"})
			return
		}
		if len(baseURL) > 500 {
			writeJSON(w, 413, map[string]string{"error": "provider fields are too large"})
			return
		}
	}
	modelsEndpoint := provider.ModelsEndpoint
	if raw, present := body["modelsEndpoint"]; present {
		value, err := discovery.NormalizeModelsEndpoint(strVal(raw))
		if err != nil {
			writeJSON(w, 400, map[string]string{"error": err.Error()})
			return
		}
		modelsEndpoint = value
	}
	var apiKey *string
	if raw, present := body["apiKey"]; present {
		value := strings.TrimSpace(strVal(raw))
		apiKey = &value
	}
	updated, err := s.store.UpdateProvider(provider.ID, name, baseURL, modelsEndpoint, apiKey)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, 200, updated.Public())
}

func (s *Server) deleteProvider(w http.ResponseWriter, r *http.Request) {
	if err := s.store.DeleteProvider(r.PathValue("id")); err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}

// Models
func (s *Server) listModels(w http.ResponseWriter, r *http.Request) {
	models, err := s.store.ListModels()
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, 200, models)
}

func (s *Server) createModel(w http.ResponseWriter, r *http.Request) {
	var body map[string]any
	if !decodeJSON(w, r, &body) {
		return
	}
	providerID := strings.TrimSpace(strVal(body["providerId"]))
	if providerID == "" {
		writeJSON(w, 400, map[string]string{"error": "valid providerId is required"})
		return
	}
	if _, err := s.store.GetProvider(providerID); err != nil {
		writeJSON(w, 400, map[string]string{"error": "valid providerId is required"})
		return
	}
	name := safeName(body["name"])
	modelID := strings.TrimSpace(strVal(body["modelId"]))
	if name == "" {
		writeJSON(w, 400, map[string]string{"error": "name is required"})
		return
	}
	if modelID == "" {
		writeJSON(w, 400, map[string]string{"error": "modelId is required"})
		return
	}
	window := parseContextWindow(body["contextWindow"], 128000)
	if window == 0 {
		writeJSON(w, 400, map[string]string{"error": "contextWindow must be an integer between 1000 and 10000000"})
		return
	}
	vision, audio := model.InferCapabilities(modelID)
	if raw, present := body["vision"]; present {
		value, ok := raw.(bool)
		if !ok {
			writeJSON(w, 400, map[string]string{"error": "vision must be a boolean"})
			return
		}
		vision = value
	}
	if raw, present := body["audio"]; present {
		value, ok := raw.(bool)
		if !ok {
			writeJSON(w, 400, map[string]string{"error": "audio must be a boolean"})
			return
		}
		audio = value
	}
	entry, err := s.store.CreateModelWithCapabilities(providerID, name, modelID, window, vision, audio)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, 201, entry)
}

func (s *Server) updateModel(w http.ResponseWriter, r *http.Request) {
	entry, err := s.store.GetModel(r.PathValue("id"))
	if err != nil {
		writeError(w, err)
		return
	}
	var body map[string]any
	if !decodeJSON(w, r, &body) {
		return
	}
	providerID := entry.ProviderID
	name := entry.Name
	modelID := entry.ModelID
	window := entry.ContextWindow
	vision := entry.Vision
	audio := entry.Audio
	changed := false
	if _, present := body["providerId"]; present {
		providerID = strings.TrimSpace(strVal(body["providerId"]))
		if providerID == "" {
			writeJSON(w, 400, map[string]string{"error": "valid providerId is required"})
			return
		}
		if _, err := s.store.GetProvider(providerID); err != nil {
			writeJSON(w, 400, map[string]string{"error": "valid providerId is required"})
			return
		}
		changed = true
	}
	if _, present := body["name"]; present {
		name = safeName(body["name"])
		if name == "" {
			writeJSON(w, 400, map[string]string{"error": "name is required"})
			return
		}
		changed = true
	}
	if _, present := body["modelId"]; present {
		modelID = strings.TrimSpace(strVal(body["modelId"]))
		if modelID == "" {
			writeJSON(w, 400, map[string]string{"error": "modelId is required"})
			return
		}
		changed = true
	}
	if _, present := body["contextWindow"]; present {
		window = parseContextWindow(body["contextWindow"], 0)
		if window == 0 {
			writeJSON(w, 400, map[string]string{"error": "contextWindow must be an integer between 1000 and 10000000"})
			return
		}
		changed = true
	}
	if raw, present := body["vision"]; present {
		value, ok := raw.(bool)
		if !ok {
			writeJSON(w, 400, map[string]string{"error": "vision must be a boolean"})
			return
		}
		vision = value
		changed = true
	}
	if raw, present := body["audio"]; present {
		value, ok := raw.(bool)
		if !ok {
			writeJSON(w, 400, map[string]string{"error": "audio must be a boolean"})
			return
		}
		audio = value
		changed = true
	}
	if !changed {
		writeJSON(w, 400, map[string]string{"error": "no model fields to update"})
		return
	}
	updated, err := s.store.UpdateModel(entry.ID, providerID, name, modelID, window, vision, audio)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, 200, updated)
}

func (s *Server) deleteModel(w http.ResponseWriter, r *http.Request) {
	if err := s.store.DeleteModel(r.PathValue("id")); err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}

func isHTTPURL(value string) bool {
	lower := strings.ToLower(value)
	return strings.HasPrefix(lower, "http://") || strings.HasPrefix(lower, "https://")
}

func parseContextWindow(v any, fallback int64) int64 {
	if v == nil {
		return fallback
	}
	var n float64
	switch value := v.(type) {
	case float64:
		n = value
	case int:
		n = float64(value)
	case int64:
		n = float64(value)
	default:
		return 0
	}
	if n < 1000 || n > 10000000 || n != float64(int64(n)) {
		return 0
	}
	return int64(n)
}

// Retry settings
func defaultRetry() model.RetrySettings {
	base := envInt("KS_PROVIDER_RETRY_DELAY_MS", 1000)
	return model.RetrySettings{
		Enabled: true, Unlimited: false, MaxRetries: envInt("KS_PROVIDER_RETRIES", 2),
		BaseDelayMS: base, MaxDelayMS: base * 10, Multiplier: 2, Jitter: true,
		RetryOnNetwork: true, RetryOnServerErrors: true,
		RetryOnStatusCodes: []int{408, 409, 425, 429}, HonorRetryAfter: true,
	}
}

func (s *Server) getRetry(w http.ResponseWriter, r *http.Request) {
	settings := defaultRetry()
	if raw, ok, _ := s.store.GetSetting("retrySettings"); ok {
		_ = json.Unmarshal([]byte(raw), &settings)
	}
	settings = normalizeRetry(settings, defaultRetry())
	writeJSON(w, 200, settings)
}

func (s *Server) putRetry(w http.ResponseWriter, r *http.Request) {
	var body map[string]any
	if !decodeJSON(w, r, &body) {
		return
	}
	current := defaultRetry()
	if raw, ok, _ := s.store.GetSetting("retrySettings"); ok {
		_ = json.Unmarshal([]byte(raw), &current)
	}
	merged := normalizeRetryMap(body, current)
	data, _ := json.Marshal(merged)
	if err := s.store.SetSetting("retrySettings", string(data)); err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, 200, merged)
}

func (s *Server) resetRetry(w http.ResponseWriter, r *http.Request) {
	settings := defaultRetry()
	data, _ := json.Marshal(settings)
	_ = s.store.SetSetting("retrySettings", string(data))
	writeJSON(w, 200, settings)
}

func normalizeRetry(settings, base model.RetrySettings) model.RetrySettings {
	data, _ := json.Marshal(settings)
	var m map[string]any
	_ = json.Unmarshal(data, &m)
	return normalizeRetryMap(m, base)
}

func normalizeRetryMap(input map[string]any, base model.RetrySettings) model.RetrySettings {
	readBool := func(key string, fallback bool) bool {
		if v, ok := input[key].(bool); ok {
			return v
		}
		return fallback
	}
	readInt := func(key string, fallback, min, max int) int {
		v, ok := input[key].(float64)
		if !ok || v < float64(min) || v > float64(max) {
			return fallback
		}
		return int(v)
	}
	baseDelay := readInt("baseDelayMs", base.BaseDelayMS, 100, 120000)
	maxDelay := readInt("maxDelayMs", base.MaxDelayMS, 100, 600000)
	if maxDelay < baseDelay {
		maxDelay = baseDelay
	}
	multiplier := base.Multiplier
	if v, ok := input["multiplier"].(float64); ok && v >= 1 && v <= 10 {
		multiplier = v
	}
	codes := base.RetryOnStatusCodes
	if list, ok := input["retryOnStatusCodes"].([]any); ok {
		codes = []int{}
		for _, item := range list {
			if n, ok := item.(float64); ok && n >= 100 && n <= 599 {
				codes = append(codes, int(n))
			}
		}
	}
	return model.RetrySettings{
		Enabled: readBool("enabled", base.Enabled), Unlimited: readBool("unlimited", base.Unlimited),
		MaxRetries:  readInt("maxRetries", base.MaxRetries, 0, 100),
		BaseDelayMS: baseDelay, MaxDelayMS: maxDelay, Multiplier: multiplier,
		Jitter: readBool("jitter", base.Jitter), RetryOnNetwork: readBool("retryOnNetwork", base.RetryOnNetwork),
		RetryOnServerErrors: readBool("retryOnServerErrors", base.RetryOnServerErrors),
		RetryOnStatusCodes:  codes, HonorRetryAfter: readBool("honorRetryAfter", base.HonorRetryAfter),
	}
}

// Database
func (s *Server) getDatabase(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, 200, s.store.Settings())
}

func (s *Server) putDatabase(w http.ResponseWriter, r *http.Request) {
	var body map[string]any
	if !decodeJSON(w, r, &body) {
		return
	}
	settings, err := s.store.Relocate(strVal(body["directory"]))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, 200, settings)
}

// Knowledge
func knowledgeFields(body map[string]any) (title, content string, enabled *bool, err error) {
	if raw, present := body["title"]; present {
		text := strings.TrimSpace(strVal(raw))
		if text == "" || len(text) > 120 {
			return "", "", nil, apperr.BadRequest("title must be a non-empty string of 120 characters or fewer")
		}
		title = text
	}
	if raw, present := body["content"]; present {
		text := strings.TrimSpace(strVal(raw))
		if text == "" {
			return "", "", nil, apperr.BadRequest("content must be a non-empty string")
		}
		if len(text) > 50000 {
			return "", "", nil, apperr.BadRequest("content must be 50000 characters or fewer")
		}
		content = text
	}
	if raw, present := body["enabled"]; present {
		value, ok := raw.(bool)
		if !ok {
			return "", "", nil, apperr.BadRequest("enabled must be a boolean")
		}
		enabled = &value
	}
	return
}

func (s *Server) listKnowledge(w http.ResponseWriter, r *http.Request) {
	if projectID := r.URL.Query().Get("projectId"); projectID != "" {
		if _, err := s.store.GetProject(projectID); err != nil {
			writeError(w, err)
			return
		}
		entries, _ := s.store.ListKnowledge(model.KnowledgeProject, projectID)
		writeJSON(w, 200, entries)
		return
	}
	if r.URL.Query().Get("scope") == "global" {
		entries, _ := s.store.ListKnowledge(model.KnowledgeGlobal, "")
		writeJSON(w, 200, entries)
		return
	}
	entries, err := s.store.ListKnowledge("", "")
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, 200, entries)
}

func (s *Server) listAllKnowledge(w http.ResponseWriter, r *http.Request) {
	entries, err := s.store.ListKnowledge("", "")
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, 200, entries)
}

func (s *Server) createKnowledge(w http.ResponseWriter, r *http.Request) {
	var body map[string]any
	if !decodeJSON(w, r, &body) {
		return
	}
	title, content, enabled, err := knowledgeFields(body)
	if err != nil {
		writeError(w, err)
		return
	}
	if title == "" || content == "" {
		writeJSON(w, 400, map[string]string{"error": "title and content are required"})
		return
	}
	scope := model.KnowledgeGlobal
	rawScope := strVal(body["scope"])
	if rawScope == "global" || rawScope == "user" {
		scope = model.KnowledgeGlobal
	} else if rawScope == "project" || body["projectId"] != nil {
		scope = model.KnowledgeProject
	} else if rawScope != "" {
		writeJSON(w, 400, map[string]string{"error": "scope must be global, user or project"})
		return
	}
	var projectID *string
	if scope == model.KnowledgeProject {
		id := strings.TrimSpace(strVal(body["projectId"]))
		if id == "" {
			writeJSON(w, 400, map[string]string{"error": "projectId is required for project knowledge"})
			return
		}
		if _, err := s.store.GetProject(id); err != nil {
			writeError(w, err)
			return
		}
		projectID = &id
	} else if body["projectId"] != nil {
		writeJSON(w, 400, map[string]string{"error": "global knowledge cannot have a projectId"})
		return
	}
	value := true
	if enabled != nil {
		value = *enabled
	}
	entry, err := s.store.CreateKnowledge(model.KnowledgeEntry{
		Scope: scope, ProjectID: projectID, Title: title, Content: content,
		Enabled: value, Source: model.KnowledgeManual,
	})
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, 201, entry)
}

func (s *Server) listProjectKnowledge(w http.ResponseWriter, r *http.Request) {
	project, err := s.store.GetProject(r.PathValue("id"))
	if err != nil {
		writeError(w, err)
		return
	}
	entries, err := s.store.ListKnowledge(model.KnowledgeProject, project.ID)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, 200, entries)
}

func (s *Server) createProjectKnowledge(w http.ResponseWriter, r *http.Request) {
	project, err := s.store.GetProject(r.PathValue("id"))
	if err != nil {
		writeError(w, err)
		return
	}
	var body map[string]any
	if !decodeJSON(w, r, &body) {
		return
	}
	title, content, enabled, err := knowledgeFields(body)
	if err != nil {
		writeError(w, err)
		return
	}
	if title == "" || content == "" {
		writeJSON(w, 400, map[string]string{"error": "title and content are required"})
		return
	}
	value := true
	if enabled != nil {
		value = *enabled
	}
	entry, err := s.store.CreateKnowledge(model.KnowledgeEntry{
		Scope: model.KnowledgeProject, ProjectID: &project.ID, Title: title,
		Content: content, Enabled: value, Source: model.KnowledgeManual,
	})
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, 201, entry)
}

func (s *Server) updateKnowledge(w http.ResponseWriter, r *http.Request) {
	entry, err := s.store.GetKnowledge(r.PathValue("id"))
	if err != nil {
		writeError(w, err)
		return
	}
	var body map[string]any
	if !decodeJSON(w, r, &body) {
		return
	}
	title, content, enabled, err := knowledgeFields(body)
	if err != nil {
		writeError(w, err)
		return
	}
	if title == "" && content == "" && enabled == nil {
		writeJSON(w, 400, map[string]string{"error": "title, content or enabled is required"})
		return
	}
	if title == "" {
		title = entry.Title
	}
	if content == "" {
		content = entry.Content
	}
	updated, err := s.store.UpdateKnowledge(entry.ID, title, content, enabled)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, 200, updated)
}

func (s *Server) deleteKnowledge(w http.ResponseWriter, r *http.Request) {
	if _, err := s.store.GetKnowledge(r.PathValue("id")); err != nil {
		writeError(w, err)
		return
	}
	if err := s.store.DeleteKnowledge(r.PathValue("id")); err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}

func (s *Server) knowledgeStatus(w http.ResponseWriter, r *http.Request) {
	project, err := s.store.GetProject(r.PathValue("id"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"job": s.knowledge.Status(project.ID)})
}

func (s *Server) generateKnowledge(w http.ResponseWriter, r *http.Request) {
	project, err := s.store.GetProject(r.PathValue("id"))
	if err != nil {
		writeError(w, err)
		return
	}
	var body map[string]any
	_ = decodeBodyOptional(r, &body)
	modelID, modelOverride, providerOverride, err := parseRunOverrides(body, strVal(body["modelId"]))
	if err != nil {
		writeError(w, err)
		return
	}
	if modelID != "" && modelOverride == nil {
		if _, err := s.store.GetModel(modelID); err != nil {
			writeJSON(w, 404, map[string]string{"error": "model not found"})
			return
		}
	}
	if body["background"] == true || r.URL.Query().Get("background") == "true" {
		job, err := s.knowledge.StartWithOverride(*project, modelID, providerOverride, modelOverride)
		if err != nil {
			writeError(w, err)
			return
		}
		writeJSON(w, 202, job)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 120*time.Second)
	defer cancel()
	entry, err := s.knowledge.GenerateWithOverride(ctx, *project, modelID, providerOverride, modelOverride)
	if err != nil {
		if ctx.Err() != nil {
			writeJSON(w, 504, map[string]string{"error": "project summary generation timed out"})
			return
		}
		writeError(w, err)
		return
	}
	writeJSON(w, 200, entry)
}

// Skills
func (s *Server) listSkills(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, 200, s.skills.List())
}

func (s *Server) createSkill(w http.ResponseWriter, r *http.Request) {
	var body map[string]any
	if !decodeJSON(w, r, &body) {
		return
	}
	overwrite, _ := body["overwrite"].(bool)
	detail, err := s.skills.Create(skills.Input{Name: strVal(body["name"]), Description: strVal(body["description"]), Content: strVal(body["content"]), Projects: projectList(body["projects"])}, overwrite)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, 201, detail)
}

func (s *Server) getSkill(w http.ResponseWriter, r *http.Request) {
	detail, err := s.skills.Get(r.PathValue("name"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, 200, detail)
}

func (s *Server) updateSkill(w http.ResponseWriter, r *http.Request) {
	var body map[string]any
	if !decodeJSON(w, r, &body) {
		return
	}
	in := skills.Input{Name: strVal(body["name"]), Description: strVal(body["description"]), Content: strVal(body["content"])}
	if raw, present := body["projects"]; present {
		in.Projects = projectList(raw)
	}
	detail, err := s.skills.Update(r.PathValue("name"), in)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, 200, detail)
}

func (s *Server) deleteSkill(w http.ResponseWriter, r *http.Request) {
	if err := s.skills.Delete(r.PathValue("name")); err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}

func projectList(v any) []string {
	return skills.NormalizeProjects(v)
}

// MCP
func (s *Server) listMCP(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, 200, s.mcp.List())
}

func (s *Server) createMCP(w http.ResponseWriter, r *http.Request) {
	var body map[string]any
	if !decodeJSON(w, r, &body) {
		return
	}
	if _, present := body["projects"]; present {
		ids, ok := s.validProjects(body["projects"])
		if !ok {
			writeJSON(w, 400, map[string]string{"error": "projects must be a list of existing project ids"})
			return
		}
		body["projects"] = ids
	}
	if _, err := s.mcp.Add(body); err != nil {
		writeError(w, err)
		return
	}
	go s.mcp.Ready("")
	writeJSON(w, 201, s.mcp.List())
}

func (s *Server) getMCP(w http.ResponseWriter, r *http.Request) {
	detail, err := s.mcp.Get(r.PathValue("name"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, 200, detail)
}

func (s *Server) updateMCP(w http.ResponseWriter, r *http.Request) {
	var body map[string]any
	if !decodeJSON(w, r, &body) {
		return
	}
	if raw, present := body["projects"]; present {
		ids, ok := s.validProjects(raw)
		if !ok {
			writeJSON(w, 400, map[string]string{"error": "projects must be a list of existing project ids"})
			return
		}
		body["projects"] = ids
	}
	if _, err := s.mcp.Update(r.PathValue("name"), body); err != nil {
		writeError(w, err)
		return
	}
	go s.mcp.Ready("")
	writeJSON(w, 200, s.mcp.List())
}

func (s *Server) deleteMCP(w http.ResponseWriter, r *http.Request) {
	if err := s.mcp.Delete(r.PathValue("name")); err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, 200, s.mcp.List())
}

func (s *Server) installMCP(w http.ResponseWriter, r *http.Request) {
	background := r.URL.Query().Get("background") == "true"
	if strings.Contains(r.Header.Get("Content-Type"), "application/json") {
		var body map[string]any
		if decodeJSON(w, r, &body) {
			if value, ok := body["background"].(bool); ok {
				background = value
			}
		}
	}
	out, err := s.mcp.Install(r.PathValue("name"), background)
	if err != nil {
		writeError(w, err)
		return
	}
	if ok, _ := out["ok"].(bool); !ok {
		writeJSON(w, 500, map[string]any{"error": "install failed for " + r.PathValue("name"), "output": out["output"]})
		return
	}
	go s.mcp.Ready("")
	writeJSON(w, 200, s.mcp.List())
}

func (s *Server) reloadMCP(w http.ResponseWriter, r *http.Request) {
	out := s.mcp.Reload()
	go s.mcp.Ready("")
	writeJSON(w, 200, out)
}

// LSP
func (s *Server) listLSP(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, 200, s.lsp.List())
}

func (s *Server) createLSP(w http.ResponseWriter, r *http.Request) {
	var body map[string]any
	if !decodeJSON(w, r, &body) {
		return
	}
	if raw, present := body["projects"]; present {
		ids, ok := s.validProjects(raw)
		if !ok {
			writeJSON(w, 400, map[string]string{"error": "projects must be a list of existing project ids"})
			return
		}
		body["projects"] = ids
	}
	if _, err := s.lsp.Add(body); err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, 201, s.lsp.List())
}

func (s *Server) getLSP(w http.ResponseWriter, r *http.Request) {
	detail, err := s.lsp.Get(r.PathValue("name"))
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, 200, detail)
}

func (s *Server) updateLSP(w http.ResponseWriter, r *http.Request) {
	var body map[string]any
	if !decodeJSON(w, r, &body) {
		return
	}
	if raw, present := body["projects"]; present {
		ids, ok := s.validProjects(raw)
		if !ok {
			writeJSON(w, 400, map[string]string{"error": "projects must be a list of existing project ids"})
			return
		}
		body["projects"] = ids
	}
	if _, err := s.lsp.Update(r.PathValue("name"), body); err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, 200, s.lsp.List())
}

func (s *Server) deleteLSP(w http.ResponseWriter, r *http.Request) {
	if err := s.lsp.Delete(r.PathValue("name")); err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, 200, s.lsp.List())
}

func (s *Server) installLSP(w http.ResponseWriter, r *http.Request) {
	out, err := s.lsp.Install(r.PathValue("name"))
	if err != nil {
		writeError(w, err)
		return
	}
	if ok, _ := out["ok"].(bool); !ok {
		writeJSON(w, 500, map[string]any{"error": "install failed for " + r.PathValue("name"), "output": out["output"]})
		return
	}
	writeJSON(w, 200, s.lsp.List())
}

func (s *Server) reloadLSP(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, 200, s.lsp.Reload())
}

func (s *Server) validProjects(raw any) ([]string, bool) {
	ids := skills.NormalizeProjects(raw)
	for _, id := range ids {
		if _, err := s.store.GetProject(id); err != nil {
			return nil, false
		}
	}
	return ids, true
}

var _ = fmt.Sprintf
