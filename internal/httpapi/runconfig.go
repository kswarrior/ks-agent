package httpapi

import (
	"strings"

	"ks-agent/internal/agentrunner"
	"ks-agent/internal/apperr"
	"ks-agent/internal/model"
)

// parseMainMaxSteps reads the main agent step limit for a run. Both the
// explicit field and the engine's maxSteps name are accepted. A value of 0
// (also the default) means unlimited.
func parseMainMaxSteps(body map[string]any) int {
	for _, key := range []string{"mainMaxSteps", "maxSteps"} {
		if raw, ok := body[key]; ok && raw != nil {
			return nonNegativeIntVal(raw)
		}
	}
	return envInt("KS_MAX_STEPS", 0)
}

// parseRunOverrides reads provider/model overrides sent by a browser that keeps
// its provider settings in localStorage instead of the host database.
func parseRunOverrides(body map[string]any, modelID string) (string, *model.ModelEntry, *model.Provider, error) {
	modelID = strings.TrimSpace(modelID)
	providerRaw, hasProvider := body["provider"].(map[string]any)
	modelRaw, hasModel := body["model"].(map[string]any)
	if hasProvider != hasModel {
		return modelID, nil, nil, apperr.BadRequest("provider and model overrides must be sent together")
	}
	if !hasModel {
		return modelID, nil, nil, nil
	}
	baseURL := strings.TrimRight(strings.TrimSpace(strVal(providerRaw["baseUrl"])), "/")
	if !isHTTPURL(baseURL) {
		return modelID, nil, nil, apperr.BadRequest("provider baseUrl must start with http:// or https://")
	}
	apiKey := strVal(providerRaw["apiKey"])
	if len(baseURL) > 500 || len(apiKey) > 10000 {
		return modelID, nil, nil, apperr.New(413, "provider fields are too large")
	}
	remoteModelID := strings.TrimSpace(strVal(modelRaw["modelId"]))
	if remoteModelID == "" {
		return modelID, nil, nil, apperr.BadRequest("model modelId is required")
	}
	if window := parseContextWindow(modelRaw["contextWindow"], 0); window == 0 {
		return modelID, nil, nil, apperr.BadRequest("contextWindow must be between 1000 and 10000000")
	}
	id := strings.TrimSpace(strVal(modelRaw["id"]))
	if id == "" {
		id = modelID
	}
	if id == "" {
		return modelID, nil, nil, apperr.BadRequest("model id is required")
	}
	name := safeName(modelRaw["name"])
	if name == "" {
		name = remoteModelID
	}
	vision, audio := model.InferCapabilities(remoteModelID)
	if raw, present := modelRaw["vision"]; present {
		value, ok := raw.(bool)
		if !ok {
			return modelID, nil, nil, apperr.BadRequest("model vision must be a boolean")
		}
		vision = value
	}
	if raw, present := modelRaw["audio"]; present {
		value, ok := raw.(bool)
		if !ok {
			return modelID, nil, nil, apperr.BadRequest("model audio must be a boolean")
		}
		audio = value
	}
	modelOverride := &model.ModelEntry{
		ID:            id,
		Name:          name,
		ModelID:       remoteModelID,
		ContextWindow: parseContextWindow(modelRaw["contextWindow"], 128_000),
		Vision:        vision,
		Audio:         audio,
	}
	providerOverride := &model.Provider{BaseURL: baseURL, APIKey: apiKey}
	if modelID == "" {
		modelID = id
	}
	return modelID, modelOverride, providerOverride, nil
}

func parseSubagentModels(raw any) (map[string]agentrunner.SubagentModelSelection, error) {
	if raw == nil {
		return nil, nil
	}
	entries, ok := raw.(map[string]any)
	if !ok {
		return nil, apperr.BadRequest("subagentModels must be an object")
	}
	out := map[string]agentrunner.SubagentModelSelection{}
	for _, role := range []string{"explore", "execute", "debug", "test", "preview"} {
		value, exists := entries[role]
		if !exists || value == nil {
			continue
		}
		entry, ok := value.(map[string]any)
		if !ok {
			return nil, apperr.BadRequest("subagentModels.%s must be an object", role)
		}
		parsedID, modelOverride, providerOverride, err := parseRunOverrides(entry, strVal(entry["modelId"]))
		if err != nil {
			return nil, err
		}
		if strings.TrimSpace(parsedID) == "" {
			continue
		}
		out[role] = agentrunner.SubagentModelSelection{
			ModelID:          parsedID,
			ModelOverride:    modelOverride,
			ProviderOverride: providerOverride,
		}
	}
	return out, nil
}
