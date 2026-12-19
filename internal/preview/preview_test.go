package preview

import (
	"net/http/httptest"
	"strings"
	"testing"

	"ks-agent/internal/config"
)

func TestRewriteHTMLInjectsPickerScript(t *testing.T) {
	input := `<!doctype html><html><head><base href="/"><link rel="stylesheet" href="/app.css"></head><body><script src="/app.js"></script></body></html>`
	out := rewriteHTML(input, "/preview/p1")

	for _, want := range []string{
		`<base href="/preview/p1/">`,
		`<script src="/preview/p1/__ks-preview-picker.js" data-ks-prefix="/preview/p1" defer></script>`,
		`href="/preview/p1/app.css"`,
		`src="/preview/p1/app.js"`,
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("rewritten HTML missing %q:\n%s", want, out)
		}
	}
	if strings.Count(strings.ToLower(out), "<head") != 1 {
		t.Fatalf("expected injection into existing head:\n%s", out)
	}
	if strings.Contains(out, `<base href="/">`) {
		t.Fatalf("existing base tag was not removed:\n%s", out)
	}
}

func TestRewriteHTMLHeadWithAttributes(t *testing.T) {
	input := `<!doctype html><HTML><HEAD lang="en"><TITLE>App</TITLE></HEAD><BODY></BODY></HTML>`
	out := rewriteHTML(input, "/preview/p2")
	headEnd := strings.Index(strings.ToLower(out), "</head>")
	scriptAt := strings.Index(out, `/preview/p2/__ks-preview-picker.js`)
	if scriptAt < 0 || headEnd < 0 || scriptAt > headEnd {
		t.Fatalf("picker script was not injected into head:\n%s", out)
	}
}

func TestProxyServesPickerScript(t *testing.T) {
	h := &proxyHandler{manager: New(&config.Config{}), defaultID: "p1"}
	for _, path := range []string{"/preview/p1/__ks-preview-picker.js", "/__ks-preview-picker.js"} {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest("GET", path, nil)
		h.ServeHTTP(rec, req)
		if rec.Code != 200 {
			t.Fatalf("%s status = %d", path, rec.Code)
		}
		if ct := rec.Header().Get("Content-Type"); !strings.Contains(ct, "javascript") {
			t.Fatalf("%s content-type = %q", path, ct)
		}
		if body := rec.Body.String(); !strings.Contains(body, "ks-preview-pick-submit") {
			t.Fatalf("%s did not serve the picker script", path)
		}
	}
}
