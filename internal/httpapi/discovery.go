package httpapi

import (
	"net/http"
	"strings"
	"unicode/utf8"

	"ks-agent/internal/discovery"
	"ks-agent/internal/model"
)

// discoverProviderModels queries a provider's /models endpoint using the
// supplied credentials or a saved provider key. API keys are only accepted in
// the JSON request body (never the URL) and are never returned in responses.
func (s *Server) discoverProviderModels(w http.ResponseWriter, r *http.Request) {
	var body map[string]any
	if !decodeJSON(w, r, &body) {
		return
	}
	baseURL := strings.TrimSpace(strVal(body["baseUrl"]))
	apiKey := strings.TrimSpace(strVal(body["apiKey"]))
	adapter := strings.TrimSpace(strVal(body["adapter"]))
	providerID := strings.TrimSpace(strVal(body["providerId"]))
	useStoredKey := boolVal(body["useStoredKey"])
	modelsEndpoint := ""
	modelsEndpointProvided := false
	if raw, present := body["modelsEndpoint"]; present {
		parsed, err := discovery.NormalizeModelsEndpoint(strVal(raw))
		if err != nil {
			writeJSON(w, 400, map[string]string{"error": err.Error()})
			return
		}
		modelsEndpoint = parsed
		modelsEndpointProvided = true
	}

	if providerID != "" {
		provider, err := s.store.GetProvider(providerID)
		if err != nil {
			writeError(w, err)
			return
		}
		if baseURL == "" {
			baseURL = provider.BaseURL
		}
		if useStoredKey && apiKey == "" {
			apiKey = provider.APIKey
		}
		if !modelsEndpointProvided {
			modelsEndpoint = provider.ModelsEndpoint
		}
	}
	if !isHTTPURL(baseURL) {
		writeJSON(w, 400, map[string]string{"error": "baseUrl must start with http:// or https://"})
		return
	}
	if len(baseURL) > 500 || len(apiKey) > 10000 {
		writeJSON(w, 413, map[string]string{"error": "provider fields are too large"})
		return
	}
	if _, err := discovery.CanonicalAdapter(adapter); err != nil {
		writeJSON(w, 400, map[string]string{"error": err.Error()})
		return
	}
	result := discovery.Discover(r.Context(), discovery.Request{
		BaseURL:        strings.TrimRight(baseURL, "/"),
		APIKey:         apiKey,
		Adapter:        adapter,
		ModelsEndpoint: modelsEndpoint,
	})
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, 200, result)
}

type syncModelItem struct {
	ID      string `json:"id"`
	ModelID string `json:"modelId"`
	Name    string `json:"name"`
}

// syncProviderModels adds discovered models to a provider without changing
// existing model entries. It is idempotent for a given model id.
func (s *Server) syncProviderModels(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Models []syncModelItem `json:"models"`
	}
	if !decodeJSON(w, r, &body) {
		return
	}
	if len(body.Models) == 0 {
		writeJSON(w, 400, map[string]string{"error": "models is required"})
		return
	}
	if len(body.Models) > 5000 {
		writeJSON(w, 413, map[string]string{"error": "too many models"})
		return
	}
	seeds := make([]model.ModelSeed, 0, len(body.Models))
	seen := make(map[string]struct{}, len(body.Models))
	for _, entry := range body.Models {
		modelID := strings.TrimSpace(entry.ID)
		if modelID == "" {
			modelID = strings.TrimSpace(entry.ModelID)
		}
		if modelID == "" || len(modelID) > 500 || strings.ContainsRune(modelID, 0) {
			continue
		}
		if _, exists := seen[modelID]; exists {
			continue
		}
		seen[modelID] = struct{}{}
		name := trimToMaxBytes(entry.Name, 100)
		if name == "" {
			name = trimToMaxBytes(modelID, 100)
		}
		seeds = append(seeds, model.ModelSeed{ModelID: modelID, Name: name})
	}
	if len(seeds) == 0 {
		writeJSON(w, 400, map[string]string{"error": "models must include at least one valid model id"})
		return
	}
	added, err := s.store.AddProviderModels(r.PathValue("id"), seeds)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"ok": true, "added": added})
}

func trimToMaxBytes(value string, max int) string {
	value = strings.TrimSpace(value)
	if max <= 0 || value == "" {
		return ""
	}
	if len(value) <= max {
		return value
	}
	cut := max
	for cut > 0 && !utf8.RuneStart(value[cut]) {
		cut--
	}
	return strings.TrimSpace(value[:cut])
}
