package discovery

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

func TestDiscoverOpenAIFormat(t *testing.T) {
	var gotPath, gotAuth, gotAccept, gotMethod, gotUserAgent string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.RawQuery != "" || r.URL.Path != "/v1/models" {
			t.Errorf("unexpected request URL: %s", r.URL.String())
		}
		gotPath = r.URL.Path
		gotAuth = r.Header.Get("Authorization")
		gotAccept = r.Header.Get("Accept")
		gotMethod = r.Method
		gotUserAgent = r.Header.Get("User-Agent")
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"object":"list",
			"data":[
				{"id":"gpt-4o","object":"model"},
				{"id":"gpt-4o-mini","name":"GPT-4o mini"},
				{"id":"gpt-4o","object":"model"}
			]
		}`))
	}))
	defer upstream.Close()

	result := Discover(context.Background(), Request{
		BaseURL: upstream.URL + "/v1/",
		APIKey:  "sk-test-key",
	})
	if result.Error != "" || !result.Supported || result.Adapter != "openai" {
		t.Fatalf("result = %#v", result)
	}
	if gotMethod != http.MethodGet || gotPath != "/v1/models" {
		t.Fatalf("request = %s %s", gotMethod, gotPath)
	}
	if gotAuth != "Bearer sk-test-key" {
		t.Fatalf("authorization = %q", gotAuth)
	}
	if gotAccept != "application/json" || gotUserAgent == "" {
		t.Fatalf("headers accept=%q ua=%q", gotAccept, gotUserAgent)
	}
	if len(result.Models) != 2 {
		t.Fatalf("models = %#v", result.Models)
	}
	if result.Models[0].ID != "gpt-4o" || result.Models[0].Name != "" {
		t.Fatalf("first model = %#v", result.Models[0])
	}
	if result.Models[1].ID != "gpt-4o-mini" || result.Models[1].Name != "GPT-4o mini" {
		t.Fatalf("second model = %#v", result.Models[1])
	}
	if result.UpstreamStatus != 200 {
		t.Fatalf("upstream status = %d", result.UpstreamStatus)
	}
	raw, _ := json.Marshal(result)
	if strings.Contains(string(raw), "sk-test-key") {
		t.Fatalf("result leaked api key: %s", raw)
	}
}

func TestDiscoverBaseURLEndpointNormalization(t *testing.T) {
	cases := []struct {
		baseURL string
		path    string
	}{
		{"/v1", "/v1/models"},
		{"/v1/", "/v1/models"},
		{"/v1/models", "/v1/models"},
		{"/v1/chat/completions", "/v1/models"},
		{"", "/models"},
	}
	for _, tc := range cases {
		t.Run(tc.baseURL, func(t *testing.T) {
			var gotPath string
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				gotPath = r.URL.Path
				_, _ = w.Write([]byte(`{"data":[{"id":"demo"}]}`))
			}))
			defer upstream.Close()
			result := Discover(context.Background(), Request{BaseURL: upstream.URL + tc.baseURL})
			if result.Error != "" || len(result.Models) != 1 {
				t.Fatalf("result = %#v", result)
			}
			if gotPath != tc.path {
				t.Fatalf("path = %q, want %q", gotPath, tc.path)
			}
		})
	}
}

func TestDiscoverOllamaFallbackFromV1BaseURL(t *testing.T) {
	var mu sync.Mutex
	var paths []string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		paths = append(paths, r.URL.Path)
		mu.Unlock()
		if r.URL.Path == "/api/tags" {
			_, _ = w.Write([]byte(`{"models":[{"name":"llama3:latest"}]}`))
			return
		}
		http.NotFound(w, r)
	}))
	defer upstream.Close()

	result := Discover(context.Background(), Request{BaseURL: upstream.URL + "/v1"})
	if result.Error != "" || !result.Supported || result.Adapter != "ollama" {
		t.Fatalf("result = %#v", result)
	}
	if len(result.Models) != 1 || result.Models[0].ID != "llama3:latest" {
		t.Fatalf("models = %#v", result.Models)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(paths) != 2 || paths[0] != "/v1/models" || paths[1] != "/api/tags" {
		t.Fatalf("paths = %#v", paths)
	}
}

func TestDiscoverOllamaNativeFallback(t *testing.T) {
	var mu sync.Mutex
	var paths []string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		paths = append(paths, r.URL.Path)
		mu.Unlock()
		if r.URL.Path == "/api/tags" {
			_, _ = w.Write([]byte(`{"models":[{"name":"llama3:latest","model":"llama3:latest"},{"name":"qwen2.5-coder:7b","model":"qwen2.5-coder:7b"}]}`))
			return
		}
		http.NotFound(w, r)
	}))
	defer upstream.Close()

	result := Discover(context.Background(), Request{BaseURL: upstream.URL})
	if result.Error != "" || !result.Supported || result.Adapter != "ollama" {
		t.Fatalf("result = %#v", result)
	}
	if len(result.Models) != 2 || result.Models[0].ID != "llama3:latest" || result.Models[1].ID != "qwen2.5-coder:7b" {
		t.Fatalf("models = %#v", result.Models)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(paths) != 2 || paths[0] != "/models" || paths[1] != "/api/tags" {
		t.Fatalf("paths = %#v", paths)
	}
}

func TestDiscoverOllamaNativeExplicitBaseURL(t *testing.T) {
	cases := []struct {
		baseURL string
		path    string
	}{
		{"", "/api/tags"},
		{"/v1", "/api/tags"},
		{"/v1/models", "/api/tags"},
		{"/api/tags", "/api/tags"},
	}
	for _, tc := range cases {
		t.Run(tc.baseURL, func(t *testing.T) {
			var gotPath string
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				gotPath = r.URL.Path
				_, _ = w.Write([]byte(`{"models":["llama3","mistral"]}`))
			}))
			defer upstream.Close()

			result := Discover(context.Background(), Request{BaseURL: upstream.URL + tc.baseURL, Adapter: "ollama"})
			if result.Error != "" || !result.Supported || result.Adapter != "ollama" {
				t.Fatalf("result = %#v", result)
			}
			if gotPath != tc.path {
				t.Fatalf("path = %q, want %q", gotPath, tc.path)
			}
			if len(result.Models) != 2 || result.Models[0].ID != "llama3" || result.Models[1].ID != "mistral" {
				t.Fatalf("models = %#v", result.Models)
			}
		})
	}
}

func TestDiscoverPlainListFormats(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`["alpha","beta",{"id":"gamma","name":"Gamma"}]`))
	}))
	defer upstream.Close()

	auto := Discover(context.Background(), Request{BaseURL: upstream.URL + "/v1"})
	if auto.Error != "" || !auto.Supported || auto.Adapter != "list" {
		t.Fatalf("auto result = %#v", auto)
	}
	if len(auto.Models) != 3 || auto.Models[0].ID != "alpha" || auto.Models[2].ID != "gamma" || auto.Models[2].Name != "Gamma" {
		t.Fatalf("auto models = %#v", auto.Models)
	}

	explicit := Discover(context.Background(), Request{BaseURL: upstream.URL + "/v1", Adapter: "list"})
	if explicit.Error != "" || explicit.Adapter != "list" || len(explicit.Models) != 3 {
		t.Fatalf("explicit result = %#v", explicit)
	}
}

func TestDiscoverEmptyUnsupportedAndRedaction(t *testing.T) {
	t.Run("empty", func(t *testing.T) {
		upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte(`{"data":[]}`))
		}))
		defer upstream.Close()
		result := Discover(context.Background(), Request{BaseURL: upstream.URL + "/v1"})
		if result.Error != "" || !result.Supported || result.Models == nil || len(result.Models) != 0 {
			t.Fatalf("result = %#v", result)
		}
	})

	t.Run("unrecognized body", func(t *testing.T) {
		upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte(`{"unexpected":true}`))
		}))
		defer upstream.Close()
		result := Discover(context.Background(), Request{BaseURL: upstream.URL + "/v1"})
		if result.Supported || result.Error == "" || result.Models == nil {
			t.Fatalf("result = %#v", result)
		}
	})

	t.Run("not found", func(t *testing.T) {
		upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.NotFound(w, r)
		}))
		defer upstream.Close()
		result := Discover(context.Background(), Request{BaseURL: upstream.URL + "/v1"})
		if result.Supported || result.Error == "" || result.UpstreamStatus != 404 {
			t.Fatalf("result = %#v", result)
		}
	})

	t.Run("error redacts api key", func(t *testing.T) {
		const secret = "sk-super-secret-value"
		upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"error":{"message":"Invalid API key sk-super-secret-value"}}`))
		}))
		defer upstream.Close()
		result := Discover(context.Background(), Request{BaseURL: upstream.URL + "/v1", APIKey: secret})
		if result.Supported != true || result.Error == "" || result.UpstreamStatus != 401 {
			t.Fatalf("result = %#v", result)
		}
		if strings.Contains(result.Error, secret) || !strings.Contains(result.Error, "401") {
			t.Fatalf("error = %q", result.Error)
		}
	})
}

func TestDiscoverValidation(t *testing.T) {
	if result := Discover(context.Background(), Request{BaseURL: "ftp://example.com"}); result.Error == "" || result.Models == nil {
		t.Fatalf("ftp result = %#v", result)
	}
	if result := Discover(context.Background(), Request{BaseURL: "http://example.com", Adapter: "unknown"}); !strings.Contains(result.Error, "unknown provider adapter") {
		t.Fatalf("adapter result = %#v", result)
	}
	if result := Discover(context.Background(), Request{}); result.Error != "Base URL is required" {
		t.Fatalf("missing base url result = %#v", result)
	}
	if _, err := CanonicalAdapter("AUTO"); err != nil {
		t.Fatalf("canonical auto: %v", err)
	}
	if adapters := Adapters(); len(adapters) < 3 {
		t.Fatalf("adapters = %#v", adapters)
	}
}

func TestDiscoverNetworkErrorDoesNotLeakKey(t *testing.T) {
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	url := upstream.URL
	upstream.Close()
	const secret = "sk-network-secret"
	result := Discover(context.Background(), Request{BaseURL: url + "/v1", APIKey: secret})
	if result.Error == "" || strings.Contains(result.Error, secret) {
		t.Fatalf("result = %#v", result)
	}
}

func TestDiscoverCustomModelsEndpoint(t *testing.T) {
	var mu sync.Mutex
	var requests []string
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		requests = append(requests, r.URL.RequestURI())
		mu.Unlock()
		if r.URL.Path == "/missing" {
			http.NotFound(w, r)
			return
		}
		if r.URL.Path == "/api/tags" {
			_, _ = w.Write([]byte(`{"models":["fallback-should-not-run"]}`))
			return
		}
		_, _ = w.Write([]byte(`{"data":[{"id":"custom-model"}]}`))
	}))
	defer upstream.Close()

	cases := []struct {
		name     string
		baseURL  string
		override string
		path     string
		query    string
	}{
		{"absolute path override", "/v1", "/custom/models", "/custom/models", ""},
		{"relative path override", "/v1", "custom/list", "/v1/custom/list", ""},
		{"full URL override", "/v1", upstream.URL + "/abs/models?version=2", "/abs/models", "version=2"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			mu.Lock()
			requests = nil
			mu.Unlock()
			result := Discover(context.Background(), Request{
				BaseURL:        upstream.URL + tc.baseURL,
				ModelsEndpoint: tc.override,
			})
			if result.Error != "" || !result.Supported || result.Adapter != "openai" {
				t.Fatalf("result = %#v", result)
			}
			if len(result.Models) != 1 || result.Models[0].ID != "custom-model" {
				t.Fatalf("models = %#v", result.Models)
			}
			mu.Lock()
			defer mu.Unlock()
			want := tc.path
			if tc.query != "" {
				want += "?" + tc.query
			}
			if len(requests) != 1 || requests[0] != want {
				t.Fatalf("requests = %#v, want %q", requests, want)
			}
		})
	}

	t.Run("override is not replaced by ollama fallback", func(t *testing.T) {
		mu.Lock()
		requests = nil
		mu.Unlock()
		result := Discover(context.Background(), Request{
			BaseURL:        upstream.URL,
			ModelsEndpoint: "/missing",
		})
		if result.Supported || result.UpstreamStatus != 404 {
			t.Fatalf("result = %#v", result)
		}
		mu.Lock()
		defer mu.Unlock()
		if len(requests) != 1 || requests[0] != "/missing" {
			t.Fatalf("requests = %#v", requests)
		}
	})

	t.Run("invalid override", func(t *testing.T) {
		result := Discover(context.Background(), Request{
			BaseURL:        upstream.URL + "/v1",
			ModelsEndpoint: "ftp://example.com/models",
		})
		if result.Error == "" || result.Models == nil {
			t.Fatalf("result = %#v", result)
		}
	})
}

func TestNormalizeModelsEndpoint(t *testing.T) {
	valid := []string{"", "/models", "/custom/models?version=2", "custom/list", "https://example.com/v1/models"}
	for _, value := range valid {
		got, err := NormalizeModelsEndpoint(value)
		if err != nil {
			t.Fatalf("NormalizeModelsEndpoint(%q) error: %v", value, err)
		}
		if got != strings.TrimSpace(value) {
			t.Fatalf("NormalizeModelsEndpoint(%q) = %q", value, got)
		}
	}
	invalid := []string{
		"ftp://example.com/models",
		"//example.com/models",
		"/models#fragment",
		"https://example.com/models#fragment",
		"/models with space",
		"/models\nheader",
		"/models\x00",
		"/models\x7f",
		strings.Repeat("a", 501),
	}
	for _, value := range invalid {
		if got, err := NormalizeModelsEndpoint(value); err == nil {
			t.Fatalf("NormalizeModelsEndpoint(%q) = %q, want error", value, got)
		}
	}
}
