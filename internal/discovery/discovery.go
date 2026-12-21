// Package discovery implements provider model discovery for OpenAI-compatible
// and other /models endpoint formats.
package discovery

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const (
	maxResponseBytes = 8 << 20
	requestTimeout   = 20 * time.Second
	userAgent        = "KS-Agent/0.3.0"
)

// Model is one model reported by a provider's discovery endpoint.
type Model struct {
	ID   string `json:"id"`
	Name string `json:"name,omitempty"`
}

// Request describes one discovery call. Adapter may be empty or "auto" to
// auto-detect the endpoint format.
type Request struct {
	BaseURL        string
	APIKey         string
	Adapter        string
	ModelsEndpoint string
}

// Result is the outcome of a discovery call. Supported is false when the
// endpoint does not look like a model discovery endpoint or its response
// format is not recognized. Error carries a sanitized user-facing message.
type Result struct {
	Supported      bool    `json:"supported"`
	Adapter        string  `json:"adapter,omitempty"`
	Models         []Model `json:"models"`
	Error          string  `json:"error,omitempty"`
	UpstreamStatus int     `json:"upstreamStatus,omitempty"`
}

// ErrUnsupportedFormat is returned by adapter parsers when the response body
// does not match the adapter's expected format.
var ErrUnsupportedFormat = errors.New("unrecognized models response format")

// Adapter describes one provider /models endpoint format. It is intentionally
// small so additional providers can be registered without changing the client.
type Adapter struct {
	ID       string
	Label    string
	Endpoint func(baseURL string) (string, error)
	Headers  func(apiKey string) http.Header
	Parse    func(body []byte) ([]Model, error)
}

var (
	openAI = Adapter{
		ID:       "openai",
		Label:    "OpenAI-compatible",
		Endpoint: func(baseURL string) (string, error) { return endpointURL(baseURL, "/models") },
		Headers:  bearerHeaders,
		Parse:    parseOpenAIResponse,
	}
	ollama = Adapter{
		ID:       "ollama",
		Label:    "Ollama",
		Endpoint: ollamaEndpointURL,
		Headers:  bearerHeaders,
		Parse:    parseOllamaResponse,
	}
	list = Adapter{
		ID:       "list",
		Label:    "Model list / array",
		Endpoint: func(baseURL string) (string, error) { return endpointURL(baseURL, "/models") },
		Headers:  bearerHeaders,
		Parse:    parseListResponse,
	}
)

var builtinAdapters = map[string]Adapter{
	openAI.ID: openAI,
	ollama.ID: ollama,
	list.ID:   list,
}

// AdapterInfo describes an adapter for client UIs.
type AdapterInfo struct {
	ID    string `json:"id"`
	Label string `json:"label"`
}

// Adapters returns the built-in provider adapters in display order.
func Adapters() []AdapterInfo {
	return []AdapterInfo{
		{ID: openAI.ID, Label: openAI.Label},
		{ID: ollama.ID, Label: ollama.Label},
		{ID: list.ID, Label: list.Label},
	}
}

// CanonicalAdapter normalizes an adapter id. Empty and "auto" are canonicalized
// to "" (auto-detect). Unknown adapter ids return an error.
func CanonicalAdapter(value string) (string, error) {
	id := strings.ToLower(strings.TrimSpace(value))
	if id == "" || id == "auto" {
		return "", nil
	}
	if _, ok := builtinAdapters[id]; !ok {
		return "", fmt.Errorf("unknown provider adapter: %s", value)
	}
	return id, nil
}

// AdapterLabel returns the human-readable adapter label.
func AdapterLabel(id string) string {
	if adapter, ok := builtinAdapters[id]; ok {
		return adapter.Label
	}
	return "Auto-detect"
}

var defaultClient = &http.Client{Timeout: requestTimeout}

// Discover queries a provider's model endpoint. Invalid configuration or
// upstream failures are reported in Result.Error with a sanitized message.
func Discover(ctx context.Context, req Request) Result {
	adapterID, err := CanonicalAdapter(req.Adapter)
	if err != nil {
		return Result{Models: []Model{}, Error: err.Error()}
	}
	if strings.TrimSpace(req.BaseURL) == "" {
		return Result{Models: []Model{}, Error: "Base URL is required"}
	}
	if _, err := validateBaseURL(req.BaseURL); err != nil {
		return Result{Models: []Model{}, Error: err.Error()}
	}
	if ctx == nil {
		ctx = context.Background()
	}
	ctx, cancel := context.WithTimeout(ctx, requestTimeout)
	defer cancel()

	if adapterID == "" {
		return discoverAuto(ctx, defaultClient, req)
	}
	adapter := builtinAdapters[adapterID]
	result, _ := queryAdapter(ctx, defaultClient, adapter, req)
	return result
}

func discoverAuto(ctx context.Context, client *http.Client, req Request) Result {
	endpoint, err := resolveEndpoint(openAI, req)
	if err != nil {
		return Result{Models: []Model{}, Error: err.Error()}
	}
	fetched := fetch(ctx, client, endpoint, openAI.Headers(req.APIKey))
	if fetched.networkErr != nil {
		return Result{
			Supported: true,
			Adapter:   openAI.ID,
			Models:    []Model{},
			Error:     scrubSecret(fetched.networkErr.Error(), req.APIKey),
		}
	}

	if fetched.status >= 200 && fetched.status < 300 {
		// Prefer the OpenAI-compatible data[].id shape. Other adapters still get
		// a chance to parse the same response body before reporting an error.
		if models, parseErr := openAI.Parse(fetched.body); parseErr == nil {
			return Result{Supported: true, Adapter: openAI.ID, Models: normalizeModels(models), UpstreamStatus: fetched.status}
		}
		for _, fallback := range []Adapter{ollama, list} {
			if models, parseErr := fallback.Parse(fetched.body); parseErr == nil {
				return Result{Supported: true, Adapter: fallback.ID, Models: normalizeModels(models), UpstreamStatus: fetched.status}
			}
		}
		message := "Provider returned an unrecognized models response."
		if detail := extractErrorDetail(fetched.body, req.APIKey); detail != "" {
			message += ": " + detail
		}
		return Result{
			Supported:      false,
			Adapter:        openAI.ID,
			Models:         []Model{},
			Error:          scrubSecret(message, req.APIKey),
			UpstreamStatus: fetched.status,
		}
	}

	if isUnsupportedStatus(fetched.status) {
		// Some providers expose a non-OpenAI /models endpoint format (for
		// example Ollama's /api/tags). Try the native adapter when its endpoint
		// differs from the one already attempted. A custom ModelsEndpoint override
		// is authoritative and is not replaced by a fallback.
		if strings.TrimSpace(req.ModelsEndpoint) == "" {
			altEndpoint, altErr := ollama.Endpoint(req.BaseURL)
			if altErr == nil && altEndpoint != endpoint {
				alt := fetch(ctx, client, altEndpoint, ollama.Headers(req.APIKey))
				if alt.networkErr == nil && alt.status >= 200 && alt.status < 300 {
					if models, parseErr := ollama.Parse(alt.body); parseErr == nil {
						return Result{Supported: true, Adapter: ollama.ID, Models: normalizeModels(models), UpstreamStatus: alt.status}
					}
					if detail := extractErrorDetail(alt.body, req.APIKey); detail != "" {
						message := "Model discovery failed (" + statusLabel(alt.status) + "): " + detail
						return Result{Supported: false, Models: []Model{}, Error: scrubSecret(message, req.APIKey), UpstreamStatus: alt.status}
					}
				}
			}
		}
		return Result{
			Supported:      false,
			Adapter:        openAI.ID,
			Models:         []Model{},
			Error:          scrubSecret(formatHTTPError(fetched.status, fetched.body, req.APIKey), req.APIKey),
			UpstreamStatus: fetched.status,
		}
	}

	return Result{
		Supported:      true,
		Adapter:        openAI.ID,
		Models:         []Model{},
		Error:          scrubSecret(formatHTTPError(fetched.status, fetched.body, req.APIKey), req.APIKey),
		UpstreamStatus: fetched.status,
	}
}

func queryAdapter(ctx context.Context, client *http.Client, adapter Adapter, req Request) (Result, bool) {
	endpoint, err := resolveEndpoint(adapter, req)
	if err != nil {
		return Result{Models: []Model{}, Error: err.Error()}, false
	}
	fetched := fetch(ctx, client, endpoint, adapter.Headers(req.APIKey))
	if fetched.networkErr != nil {
		return Result{
			Supported: true,
			Adapter:   adapter.ID,
			Models:    []Model{},
			Error:     scrubSecret(fetched.networkErr.Error(), req.APIKey),
		}, false
	}
	if fetched.status < 200 || fetched.status >= 300 {
		unsupported := isUnsupportedStatus(fetched.status)
		return Result{
			Supported:      !unsupported,
			Adapter:        adapter.ID,
			Models:         []Model{},
			Error:          scrubSecret(formatHTTPError(fetched.status, fetched.body, req.APIKey), req.APIKey),
			UpstreamStatus: fetched.status,
		}, unsupported
	}
	models, parseErr := adapter.Parse(fetched.body)
	if parseErr != nil {
		message := "Provider returned an unrecognized models response."
		if detail := extractErrorDetail(fetched.body, req.APIKey); detail != "" {
			message += ": " + detail
		}
		return Result{
			Supported:      false,
			Adapter:        adapter.ID,
			Models:         []Model{},
			Error:          scrubSecret(message, req.APIKey),
			UpstreamStatus: fetched.status,
		}, true
	}
	return Result{
		Supported:      true,
		Adapter:        adapter.ID,
		Models:         normalizeModels(models),
		UpstreamStatus: fetched.status,
	}, false
}

type fetchResult struct {
	status     int
	body       []byte
	networkErr error
}

func fetch(ctx context.Context, client *http.Client, endpoint string, headers http.Header) fetchResult {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return fetchResult{networkErr: fmt.Errorf("invalid request URL: %w", err)}
	}
	for key, values := range headers {
		for _, value := range values {
			request.Header.Add(key, value)
		}
	}
	response, err := client.Do(request)
	if err != nil {
		if response != nil && response.Body != nil {
			response.Body.Close()
		}
		if errors.Is(err, context.DeadlineExceeded) {
			return fetchResult{networkErr: errors.New("Model discovery timed out. Check the Base URL and network connection.")}
		}
		if errors.Is(err, context.Canceled) {
			return fetchResult{networkErr: errors.New("Model discovery was canceled.")}
		}
		return fetchResult{networkErr: fmt.Errorf("Could not reach provider: %w", err)}
	}
	defer response.Body.Close()
	body, err := io.ReadAll(io.LimitReader(response.Body, maxResponseBytes+1))
	if err != nil {
		return fetchResult{networkErr: fmt.Errorf("Could not read provider response: %w", err)}
	}
	if len(body) > maxResponseBytes {
		return fetchResult{networkErr: errors.New("Provider models response is too large.")}
	}
	return fetchResult{status: response.StatusCode, body: body}
}

func bearerHeaders(apiKey string) http.Header {
	headers := make(http.Header)
	headers.Set("Accept", "application/json")
	headers.Set("User-Agent", userAgent)
	if key := strings.TrimSpace(apiKey); key != "" {
		headers.Set("Authorization", "Bearer "+key)
	}
	return headers
}

func validateBaseURL(baseURL string) (*url.URL, error) {
	parsed, err := url.Parse(strings.TrimSpace(baseURL))
	if err != nil || parsed.Host == "" {
		return nil, errors.New("Base URL must start with http:// or https://")
	}
	scheme := strings.ToLower(parsed.Scheme)
	if scheme != "http" && scheme != "https" {
		return nil, errors.New("Base URL must start with http:// or https://")
	}
	return parsed, nil
}

// endpointURL appends suffix to a base URL path, tolerating trailing slashes,
// already-suffixed endpoints, and base URLs that point at /chat/completions.
func endpointURL(baseURL, suffix string) (string, error) {
	parsed, err := validateBaseURL(baseURL)
	if err != nil {
		return "", err
	}
	path := strings.TrimRight(parsed.Path, "/")
	lowerPath := strings.ToLower(path)
	if strings.HasSuffix(lowerPath, "/chat/completions") {
		path = path[:len(path)-len("/chat/completions")]
		lowerPath = strings.ToLower(path)
	}
	if !strings.HasSuffix(lowerPath, strings.ToLower(suffix)) {
		path += suffix
	}
	parsed.Path = path
	parsed.RawPath = ""
	return parsed.String(), nil
}

// NormalizeModelsEndpoint validates an optional provider-specific models
// endpoint override. It may be a full http(s) URL or a path relative to the
// provider Base URL.
func NormalizeModelsEndpoint(value string) (string, error) {
	value = strings.TrimSpace(value)
	if value == "" {
		return "", nil
	}
	if len(value) > 500 {
		return "", errors.New("modelsEndpoint must be 500 characters or fewer")
	}
	for _, r := range value {
		if r < 0x20 || r == 0x7f {
			return "", errors.New("modelsEndpoint must not contain control characters")
		}
	}
	if strings.ContainsRune(value, '#') {
		return "", errors.New("modelsEndpoint must not contain fragments")
	}
	lower := strings.ToLower(value)
	if strings.HasPrefix(lower, "http://") || strings.HasPrefix(lower, "https://") {
		if _, err := validateBaseURL(value); err != nil {
			return "", errors.New("modelsEndpoint must be a valid http(s) URL or path")
		}
		return value, nil
	}
	if strings.Contains(value, "://") || strings.HasPrefix(value, "//") {
		return "", errors.New("modelsEndpoint must use http:// or https:// or be a path")
	}
	if strings.ContainsAny(value, " \t\r\n") {
		return "", errors.New("modelsEndpoint must not contain whitespace")
	}
	return value, nil
}

func resolveEndpoint(adapter Adapter, req Request) (string, error) {
	override := strings.TrimSpace(req.ModelsEndpoint)
	if override == "" {
		return adapter.Endpoint(req.BaseURL)
	}
	return resolveCustomEndpoint(req.BaseURL, override)
}

func resolveCustomEndpoint(baseURL, override string) (string, error) {
	normalized, err := NormalizeModelsEndpoint(override)
	if err != nil {
		return "", err
	}
	if normalized == "" {
		return "", errors.New("modelsEndpoint must not be empty")
	}
	lower := strings.ToLower(normalized)
	if strings.HasPrefix(lower, "http://") || strings.HasPrefix(lower, "https://") {
		return normalized, nil
	}
	base, err := validateBaseURL(baseURL)
	if err != nil {
		return "", err
	}
	rel, err := url.Parse(normalized)
	if err != nil || rel.Path == "" {
		return "", errors.New("modelsEndpoint must be a valid http(s) URL or path")
	}
	if strings.HasPrefix(normalized, "/") {
		base.Path = rel.Path
	} else {
		base.Path = strings.TrimRight(base.Path, "/") + "/" + strings.TrimLeft(rel.Path, "/")
	}
	base.RawPath = ""
	base.RawQuery = rel.RawQuery
	base.Fragment = ""
	return base.String(), nil
}

func ollamaEndpointURL(baseURL string) (string, error) {
	parsed, err := validateBaseURL(baseURL)
	if err != nil {
		return "", err
	}
	path := strings.TrimRight(parsed.Path, "/")
	lowerPath := strings.ToLower(path)
	if strings.HasSuffix(lowerPath, "/api/tags") {
		return parsed.String(), nil
	}
	for _, suffix := range []string{"/chat/completions", "/models"} {
		if strings.HasSuffix(lowerPath, suffix) {
			path = path[:len(path)-len(suffix)]
			lowerPath = strings.ToLower(path)
		}
	}
	if strings.HasSuffix(lowerPath, "/v1") {
		path = path[:len(path)-len("/v1")]
	}
	parsed.Path = strings.TrimRight(path, "/") + "/api/tags"
	parsed.RawPath = ""
	return parsed.String(), nil
}

func parseOpenAIResponse(body []byte) ([]Model, error) {
	root, ok := decodeJSONMap(body)
	if !ok {
		return nil, ErrUnsupportedFormat
	}
	raw, exists := root["data"]
	if !exists {
		return nil, ErrUnsupportedFormat
	}
	items, ok := raw.([]any)
	if !ok {
		return nil, ErrUnsupportedFormat
	}
	models := make([]Model, 0, len(items))
	for _, item := range items {
		object, ok := item.(map[string]any)
		if !ok {
			if id, ok := item.(string); ok {
				if model, ok := modelFromParts(id, "", ""); ok {
					models = append(models, model)
				}
			}
			continue
		}
		id := stringField(object, "id")
		name := stringField(object, "name")
		if model, ok := modelFromParts(id, name, ""); ok {
			models = append(models, model)
		}
	}
	return models, nil
}

func parseOllamaResponse(body []byte) ([]Model, error) {
	root, ok := decodeJSONMap(body)
	if !ok {
		return nil, ErrUnsupportedFormat
	}
	if raw, exists := root["models"]; exists {
		items, ok := raw.([]any)
		if !ok {
			return nil, ErrUnsupportedFormat
		}
		models := make([]Model, 0, len(items))
		for _, item := range items {
			switch value := item.(type) {
			case string:
				if model, ok := modelFromParts(value, "", ""); ok {
					models = append(models, model)
				}
			case map[string]any:
				name := stringField(value, "name")
				modelName := stringField(value, "model")
				id := stringField(value, "id")
				candidate := name
				if candidate == "" {
					candidate = modelName
				}
				if candidate == "" {
					candidate = id
				}
				if model, ok := modelFromParts(candidate, name, modelName); ok {
					models = append(models, model)
				}
			}
		}
		return models, nil
	}
	if _, exists := root["data"]; exists {
		return parseOpenAIResponse(body)
	}
	return nil, ErrUnsupportedFormat
}

func parseListResponse(body []byte) ([]Model, error) {
	var root any
	if err := json.Unmarshal(body, &root); err != nil {
		return nil, ErrUnsupportedFormat
	}
	var items []any
	switch value := root.(type) {
	case []any:
		items = value
	case map[string]any:
		if raw, ok := value["models"]; ok {
			listItems, ok := raw.([]any)
			if !ok {
				return nil, ErrUnsupportedFormat
			}
			items = listItems
		} else if _, ok := value["data"]; ok {
			return parseOpenAIResponse(body)
		} else {
			return nil, ErrUnsupportedFormat
		}
	default:
		return nil, ErrUnsupportedFormat
	}
	models := make([]Model, 0, len(items))
	for _, item := range items {
		switch value := item.(type) {
		case string:
			if model, ok := modelFromParts(value, "", ""); ok {
				models = append(models, model)
			}
		case map[string]any:
			id := stringField(value, "id")
			name := stringField(value, "name")
			modelName := stringField(value, "model")
			candidate := id
			if candidate == "" {
				candidate = name
			}
			if candidate == "" {
				candidate = modelName
			}
			if model, ok := modelFromParts(candidate, name, modelName); ok {
				models = append(models, model)
			}
		}
	}
	return models, nil
}

func modelFromParts(id, name, modelName string) (Model, bool) {
	id = strings.TrimSpace(id)
	if id == "" {
		id = strings.TrimSpace(name)
	}
	if id == "" {
		id = strings.TrimSpace(modelName)
	}
	if id == "" {
		return Model{}, false
	}
	display := strings.TrimSpace(name)
	if display == "" || display == id {
		display = strings.TrimSpace(modelName)
	}
	if display == id {
		display = ""
	}
	return Model{ID: id, Name: display}, true
}

func normalizeModels(models []Model) []Model {
	out := make([]Model, 0, len(models))
	seen := make(map[string]struct{}, len(models))
	for _, entry := range models {
		id := strings.TrimSpace(entry.ID)
		if id == "" || len(id) > 500 || strings.ContainsRune(id, 0) {
			continue
		}
		if _, exists := seen[id]; exists {
			continue
		}
		seen[id] = struct{}{}
		name := clipBytes(strings.ReplaceAll(entry.Name, "\x00", ""), 100)
		if name == id {
			name = ""
		}
		out = append(out, Model{ID: id, Name: name})
	}
	return out
}

func clipBytes(value string, max int) string {
	value = strings.TrimSpace(value)
	if max <= 0 || value == "" || len(value) <= max {
		return value
	}
	cut := max
	for cut > 0 && value[cut]&0xc0 == 0x80 {
		cut--
	}
	return strings.TrimSpace(value[:cut])
}

func decodeJSONMap(body []byte) (map[string]any, bool) {
	var root any
	if err := json.Unmarshal(body, &root); err != nil {
		return nil, false
	}
	object, ok := root.(map[string]any)
	return object, ok
}

func stringField(object map[string]any, key string) string {
	if value, ok := object[key].(string); ok {
		return strings.TrimSpace(value)
	}
	return ""
}

func isUnsupportedStatus(status int) bool {
	switch status {
	case http.StatusNotFound, http.StatusMethodNotAllowed, http.StatusNotImplemented:
		return true
	default:
		return false
	}
}

func statusLabel(status int) string {
	text := http.StatusText(status)
	if text == "" {
		return fmt.Sprintf("HTTP %d", status)
	}
	return fmt.Sprintf("%d %s", status, text)
}

func formatHTTPError(status int, body []byte, secret string) string {
	message := "Model discovery failed (" + statusLabel(status) + ")"
	if detail := extractErrorDetail(body, secret); detail != "" {
		message += ": " + detail
	}
	return message
}

func extractErrorDetail(body []byte, secret string) string {
	detail := func(value string) string {
		// Scrub before truncating so a cut-off secret cannot leak a prefix.
		return truncate(scrubSecret(cleanText(value), secret), 300)
	}
	var root any
	if json.Unmarshal(body, &root) == nil {
		switch object := root.(type) {
		case map[string]any:
			if raw, exists := object["error"]; exists {
				switch value := raw.(type) {
				case string:
					if text := detail(value); text != "" {
						return text
					}
				case map[string]any:
					for _, key := range []string{"message", "detail", "description", "title", "code"} {
						if text := detail(stringField(value, key)); text != "" {
							return text
						}
					}
				}
			}
			for _, key := range []string{"message", "detail", "msg", "error_description"} {
				if text := detail(stringField(object, key)); text != "" {
					return text
				}
			}
		case string:
			if text := detail(object); text != "" {
				return text
			}
		}
	}
	text := detail(string(body))
	if text == "" || strings.HasPrefix(text, "<") {
		return ""
	}
	return text
}

func cleanText(value string) string {
	value = strings.TrimSpace(value)
	if value == "" {
		return ""
	}
	fields := strings.Fields(value)
	return strings.Join(fields, " ")
}

func truncate(value string, max int) string {
	if len(value) <= max {
		return value
	}
	if max <= 0 {
		return ""
	}
	cut := max
	for cut > 0 && value[cut]&0xc0 == 0x80 {
		cut--
	}
	return strings.TrimSpace(value[:cut]) + "…"
}

func scrubSecret(text, secret string) string {
	secret = strings.TrimSpace(secret)
	if secret == "" {
		return text
	}
	text = strings.ReplaceAll(text, secret, "[redacted]")
	if encoded := url.QueryEscape(secret); encoded != secret {
		text = strings.ReplaceAll(text, encoded, "[redacted]")
	}
	return text
}
