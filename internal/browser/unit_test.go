package browser

import (
	"context"
	"path/filepath"
	"strings"
	"testing"

	"ks-agent/internal/config"
)

func TestBrowserDisabledKillSwitch(t *testing.T) {
	t.Setenv("KS_BROWSER_ENABLED", "false")
	m := New(&config.Config{BrowserProfileDir: t.TempDir(), BrowserDownloadRoot: t.TempDir(), BrowserIdleTimeout: 60})
	if _, err := m.ExecuteTool(context.Background(), "browser_launch", nil, ToolOptions{}); err == nil {
		t.Fatal("expected launch to fail when browser is disabled")
	}
	if _, err := m.ExecuteTool(context.Background(), "browser_navigate", map[string]any{"url": "https://example.com"}, ToolOptions{}); err == nil {
		t.Fatal("expected navigate to fail when browser is disabled")
	}
	// Status/info remain available so callers can explain the state.
	res, err := m.ExecuteTool(context.Background(), "browser_status", nil, ToolOptions{})
	if err != nil {
		t.Fatalf("status should work when disabled: %v", err)
	}
	out, _ := sanitizeToolResult(res).(map[string]any)
	if out["enabled"] != false {
		t.Fatalf("expected enabled=false in status: %#v", out)
	}
}

func TestBrowserEnabledByDefaultForZeroConfig(t *testing.T) {
	t.Setenv("KS_BROWSER_ENABLED", "true")
	m := New(nil)
	if m.cfg == nil || !m.cfg.BrowserEnabled {
		t.Fatal("zero-value config should default to browser enabled")
	}
}

func TestRedactSecretsAndStructuredValues(t *testing.T) {
	raw := "Authorization: Bearer abcdefghijklmnopqrstuvwxyz012345 token=supersecret123 password=hunter2"
	redacted := redactSecrets(raw)
	for _, forbidden := range []string{"abcdefghijklmnopqrstuvwxyz012345", "supersecret123", "hunter2"} {
		if strings.Contains(redacted, forbidden) {
			t.Fatalf("redaction leaked %q in %q", forbidden, redacted)
		}
	}
	if !strings.Contains(redacted, "[REDACTED]") {
		t.Fatalf("expected redaction marker, got %q", redacted)
	}
	value := redactValue(map[string]any{
		"password": "p@ss",
		"nested":   map[string]any{"apiToken": "tok-123456789", "safe": "visible"},
		"cookies":  []any{map[string]any{"name": "sid", "value": "cookie-secret"}},
	})
	encoded := value.(map[string]any)
	if encoded["password"] != redactedMarker {
		t.Fatalf("password not masked: %#v", encoded)
	}
	nested := encoded["nested"].(map[string]any)
	if nested["apiToken"] != redactedMarker || nested["safe"] != "visible" {
		t.Fatalf("nested redaction wrong: %#v", nested)
	}
	cookies := encoded["cookies"].([]any)
	first := cookies[0].(map[string]any)
	if first["name"] != "sid" || first["value"] == "cookie-secret" {
		t.Fatalf("cookie value not masked: %#v", first)
	}
}

func TestSensitiveKeyDetection(t *testing.T) {
	for _, key := range []string{"password", "api_token", "authToken", "session_id", "secret_key", "csrf", "cookie_header"} {
		if !sensitiveKey(key) {
			t.Errorf("expected %q to be sensitive", key)
		}
	}
	for _, key := range []string{"cookies", "tokenCount", "username", "pref"} {
		if sensitiveKey(key) {
			t.Errorf("did not expect %q to be sensitive", key)
		}
	}
}

func TestNormalizeURLSafety(t *testing.T) {
	root := t.TempDir()
	inside := filepath.Join(root, "page.html")
	if err := writeFileForTest(inside, "<h1>ok</h1>"); err != nil {
		t.Fatal(err)
	}
	m := New(nil)
	allowed, err := m.normalizeURL("file://"+inside, root)
	if err != nil || !strings.HasPrefix(allowed, "file://") {
		t.Fatalf("expected allowed file URL, got %q err=%v", allowed, err)
	}
	outside := filepath.Join(t.TempDir(), "secret.txt")
	_ = writeFileForTest(outside, "secret")
	if _, err := m.normalizeURL("file://"+outside, root); err == nil {
		t.Fatal("expected file URL outside project to be rejected")
	}
	if _, err := m.normalizeURL("javascript:alert(1)", root); err == nil {
		t.Fatal("expected javascript URL to be rejected")
	}
	if got, err := m.normalizeURL("example.com", root); err != nil || got != "https://example.com" {
		t.Fatalf("normalize bare host: got %q err=%v", got, err)
	}
}

func TestSearchURLBuildersAndPagination(t *testing.T) {
	google := buildSearchURL("google", "golang browser", 10)
	if !strings.HasPrefix(google, "https://www.google.com/search?") || !strings.Contains(google, "q=golang+browser") {
		t.Fatalf("unexpected google URL: %s", google)
	}
	bing := buildSearchURL("bing", "golang browser", 10)
	if !strings.HasPrefix(bing, "https://www.bing.com/search?") || !strings.Contains(bing, "q=golang+browser") {
		t.Fatalf("unexpected bing URL: %s", bing)
	}
	duck := buildSearchURL("duckduckgo", "golang browser", 10)
	if !strings.HasPrefix(duck, "https://html.duckduckgo.com/html/?") || !strings.Contains(duck, "q=golang+browser") {
		t.Fatalf("unexpected duckduckgo URL: %s", duck)
	}
	if !looksLikeSearchURL("duckduckgo", "https://html.duckduckgo.com/html/?q=test&s=20") {
		t.Fatal("duckduckgo search URL not recognized")
	}
	if got := searchPageNumber("duckduckgo", "https://html.duckduckgo.com/html/?q=test&s=20", 1); got != 3 {
		t.Fatalf("duckduckgo page number = %d, want 3", got)
	}
	if got := validPaginationURL("duckduckgo", "https://html.duckduckgo.com/html/?q=test&s=10"); got == "" {
		t.Fatal("duckduckgo pagination URL rejected")
	}
	if eng, err := searchEngineForTool("browser_search_duckduckgo", nil); err != nil || eng != "duckduckgo" {
		t.Fatalf("duckduckgo tool engine = %q err=%v", eng, err)
	}
	if eng, err := searchEngineForTool("browser_search", map[string]any{"engine": "ddg"}); err != nil || eng != "duckduckgo" {
		t.Fatalf("ddg alias engine = %q err=%v", eng, err)
	}
	// Bing is the default engine (Google often CAPTCHA-blocks server IPs).
	if eng, err := searchEngineForTool("browser_search", nil); err != nil || eng != "bing" {
		t.Fatalf("default engine = %q err=%v, want bing", eng, err)
	}
	if !looksLikeSearchURL("google", "https://www.google.com/search?q=test&start=10") {
		t.Fatal("google search URL not recognized")
	}
	if looksLikeSearchURL("google", "https://www.google.com/url?q=https://example.com") {
		t.Fatal("google result redirect should not be treated as search page")
	}
	if got := searchPageNumber("google", "https://www.google.com/search?q=test&start=20", 1); got != 3 {
		t.Fatalf("google page number = %d, want 3", got)
	}
	if got := searchPageNumber("bing", "https://www.bing.com/search?q=test&first=11", 1); got != 2 {
		t.Fatalf("bing page number = %d, want 2", got)
	}
	if got := validPaginationURL("google", "https://www.google.com/search?q=test&start=10#frag"); got != "https://www.google.com/search?q=test&start=10" {
		t.Fatalf("google pagination normalization = %q", got)
	}
	if got := validPaginationURL("bing", "https://www.bing.com/search?q=test&first=11"); got == "" {
		t.Fatal("bing pagination URL rejected")
	}
	if got := validPaginationURL("bing", "javascript:alert(1)"); got != "" {
		t.Fatalf("unsafe pagination URL accepted: %q", got)
	}
	results := cleanSearchResults([]rawSearchResult{
		{Title: " First ", URL: "https://example.com/a", Snippet: " hello  world "},
		{Title: "Duplicate", URL: "https://example.com/a#frag", Snippet: "dup"},
		{Title: "", URL: "https://example.com/empty"},
		{Title: "Bad", URL: "javascript:alert(1)"},
		{Title: "Second", URL: "https://example.org/b", DisplayURL: "example.org/b"},
	}, 10)
	if len(results) != 3 {
		t.Fatalf("cleanSearchResults returned %d: %#v", len(results), results)
	}
	if results[0].Rank != 1 || results[0].Title != "First" || !strings.Contains(results[0].Snippet, "hello") {
		t.Fatalf("first result not normalized: %#v", results[0])
	}
	if results[1].Rank != 2 || results[1].URL != "https://example.com/empty" || results[1].Title != "example.com" {
		t.Fatalf("fallback title result wrong: %#v", results[1])
	}
	if results[2].Rank != 3 || results[2].DisplayURL != "example.org/b" {
		t.Fatalf("third result wrong: %#v", results[2])
	}
}

func TestExtractiveSummaryAndPrompt(t *testing.T) {
	text := "The first sentence explains browser automation. The second sentence describes forms and uploads. A third unrelated sentence is here. A fourth sentence mentions browser safety and verification."
	summary := extractiveSummary(text, "browser safety", 200, false)
	if summary == "" || !strings.Contains(summary, "safety") {
		t.Fatalf("focus summary should include focus-relevant sentence: %q", summary)
	}
	long := strings.Repeat("word ", 100)
	truncated := truncateAtWord(long, 30)
	if len([]rune(truncated)) > 31 || !strings.HasSuffix(truncated, "…") {
		t.Fatalf("truncateAtWord result invalid: %q", truncated)
	}
	prompt := buildSummaryPrompt("Title", "https://example.com", "Desc", []string{"Heading"}, "pricing", false, true, 1000, 5000, "Some page content")
	for _, want := range []string{"Title", "https://example.com", "Heading", "pricing", "first 1000 of 5000", "Some page content"} {
		if !strings.Contains(prompt, want) {
			t.Fatalf("summary prompt missing %q:\n%s", want, prompt)
		}
	}
}

func TestMutationDetection(t *testing.T) {
	for _, expression := range []string{"document.querySelector('button').click()", "window.fetch('/api')", "localStorage.setItem('a','b')", "document.body.submit()"} {
		if !looksMutatingExpression(expression) {
			t.Errorf("expected mutating: %s", expression)
		}
	}
	for _, expression := range []string{"document.title", "1 + 1", "document.querySelectorAll('a').length"} {
		if looksMutatingExpression(expression) {
			t.Errorf("did not expect mutating: %s", expression)
		}
	}
}

func TestSanitizeToolResultRedactsReports(t *testing.T) {
	in := map[string]any{
		"url":    "https://example.com/?token=abcdef1234567890",
		"secret": "top-secret-value",
		"text":   "normal text",
	}
	out := sanitizeToolResult(in).(map[string]any)
	if strings.Contains(out["url"].(string), "abcdef1234567890") {
		t.Fatalf("URL secret leaked: %#v", out)
	}
	if out["secret"] != redactedMarker {
		t.Fatalf("secret field not masked: %#v", out)
	}
	if out["text"] != "normal text" {
		t.Fatalf("normal text changed: %#v", out)
	}
}
