package httpapi

import (
	"bytes"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

func TestProjectMediaRoute(t *testing.T) {
	h := testServer(t)
	project := decode[map[string]any](t, request(t, h, "POST", "/api/projects", map[string]any{"name": "media-demo"}))
	projectID, _ := project["id"].(string)
	projectPath, _ := project["path"].(string)
	if projectID == "" || projectPath == "" {
		t.Fatalf("project create: %#v", project)
	}
	if err := os.MkdirAll(filepath.Join(projectPath, "assets"), 0o755); err != nil {
		t.Fatal(err)
	}
	pngData := []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n', 1, 2, 3}
	if err := os.WriteFile(filepath.Join(projectPath, "assets", "pic.png"), pngData, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(projectPath, "assets", "evil.svg"), []byte("<svg></svg>"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(projectPath, "assets", "page.html"), []byte("<script></script>"), 0o644); err != nil {
		t.Fatal(err)
	}

	rec := request(t, h, "GET", "/api/projects/"+projectID+"/media?path=assets/pic.png", nil)
	if rec.Code != 200 {
		t.Fatalf("media status = %d %s", rec.Code, rec.Body.String())
	}
	if got := rec.Header().Get("Content-Type"); got != "image/png" {
		t.Fatalf("content type = %q", got)
	}
	if got := rec.Header().Get("X-Content-Type-Options"); got != "nosniff" {
		t.Fatalf("nosniff header = %q", got)
	}
	if !bytes.Equal(rec.Body.Bytes(), pngData) {
		t.Fatalf("body mismatch: %v", rec.Body.Bytes())
	}

	for _, path := range []string{"assets/evil.svg", "assets/page.html"} {
		rec := request(t, h, "GET", "/api/projects/"+projectID+"/media?path="+path, nil)
		if rec.Code != 415 {
			t.Fatalf("%s status = %d %s", path, rec.Code, rec.Body.String())
		}
	}
	rec = request(t, h, "GET", "/api/projects/"+projectID+"/media?path=../escape.png", nil)
	if rec.Code != 400 {
		t.Fatalf("path escape status = %d %s", rec.Code, rec.Body.String())
	}
	rec = request(t, h, "GET", "/api/projects/"+projectID+"/media?path=missing.png", nil)
	if rec.Code != 404 {
		t.Fatalf("missing status = %d %s", rec.Code, rec.Body.String())
	}
	rec = request(t, h, "GET", "/api/projects/unknown/media?path=pic.png", nil)
	if rec.Code != 404 {
		t.Fatalf("unknown project status = %d %s", rec.Code, rec.Body.String())
	}

	// Range requests are supported for audio/video seeking.
	req := httptest.NewRequest("GET", "/api/projects/"+projectID+"/media?path=assets/pic.png", nil)
	req.Header.Set("Range", "bytes=0-3")
	rangeRec := httptest.NewRecorder()
	h.ServeHTTP(rangeRec, req)
	if rangeRec.Code != 206 || !bytes.Equal(rangeRec.Body.Bytes(), pngData[:4]) {
		t.Fatalf("range status = %d body=%v", rangeRec.Code, rangeRec.Body.Bytes())
	}
}
