package httpapi

import (
	"strings"
	"testing"
)

func TestGitRoutes(t *testing.T) {
	t.Setenv("GIT_AUTHOR_NAME", "Test User")
	t.Setenv("GIT_AUTHOR_EMAIL", "test@example.com")
	t.Setenv("GIT_COMMITTER_NAME", "Test User")
	t.Setenv("GIT_COMMITTER_EMAIL", "test@example.com")

	h := testServer(t)
	project := decode[map[string]any](t, request(t, h, "POST", "/api/projects", map[string]any{"name": "git-demo"}))
	projectID, _ := project["id"].(string)
	base := "/api/projects/" + projectID

	status := decode[map[string]any](t, request(t, h, "GET", base+"/git/status", nil))
	if status["available"] != true {
		t.Fatalf("expected git available: %v", status)
	}
	if status["isRepo"] != false {
		t.Fatalf("expected non-repo status: %v", status)
	}

	if rec := request(t, h, "POST", base+"/git/init", nil); rec.Code != 200 {
		t.Fatalf("git init status = %d %s", rec.Code, rec.Body.String())
	}
	if rec := request(t, h, "POST", base+"/files", map[string]any{"kind": "file", "path": "README.md"}); rec.Code != 201 {
		t.Fatalf("create file status = %d %s", rec.Code, rec.Body.String())
	}
	if rec := request(t, h, "PUT", base+"/files/content", map[string]any{"path": "README.md", "content": "hello\n"}); rec.Code != 200 {
		t.Fatalf("write file status = %d %s", rec.Code, rec.Body.String())
	}

	status = decode[map[string]any](t, request(t, h, "GET", base+"/git/status", nil))
	files, _ := status["files"].([]any)
	if len(files) != 1 {
		t.Fatalf("expected one changed file: %v", status)
	}

	if rec := request(t, h, "POST", base+"/git/stage", map[string]any{"paths": []string{"README.md"}}); rec.Code != 200 {
		t.Fatalf("stage status = %d %s", rec.Code, rec.Body.String())
	}
	diff := decode[map[string]any](t, request(t, h, "GET", base+"/git/diff?path=README.md&staged=1", nil))
	if text, _ := diff["text"].(string); !strings.Contains(text, "+hello") {
		t.Fatalf("unexpected staged diff: %v", diff)
	}
	if rec := request(t, h, "POST", base+"/git/unstage", map[string]any{"paths": []string{"README.md"}}); rec.Code != 200 {
		t.Fatalf("unstage status = %d %s", rec.Code, rec.Body.String())
	}
	if rec := request(t, h, "POST", base+"/git/commit", map[string]any{"message": "Nothing staged"}); rec.Code != 400 {
		t.Fatalf("commit without staged changes status = %d %s", rec.Code, rec.Body.String())
	}
	if rec := request(t, h, "POST", base+"/git/stage", map[string]any{"paths": []string{"README.md"}}); rec.Code != 200 {
		t.Fatalf("stage status = %d %s", rec.Code, rec.Body.String())
	}
	commit := decode[map[string]any](t, request(t, h, "POST", base+"/git/commit", map[string]any{"message": "Initial commit"}))
	if commit["ok"] != true || commit["hash"] == "" {
		t.Fatalf("unexpected commit response: %v", commit)
	}

	logs := decode[[]map[string]any](t, request(t, h, "GET", base+"/git/log?limit=5", nil))
	if len(logs) != 1 || logs[0]["subject"] != "Initial commit" {
		t.Fatalf("unexpected log: %v", logs)
	}
	branches := decode[[]map[string]any](t, request(t, h, "GET", base+"/git/branches", nil))
	if len(branches) != 1 {
		t.Fatalf("unexpected branches: %v", branches)
	}
	if rec := request(t, h, "POST", base+"/git/checkout", map[string]any{"branch": "feature/demo", "create": true}); rec.Code != 200 {
		t.Fatalf("checkout status = %d %s", rec.Code, rec.Body.String())
	}
	status = decode[map[string]any](t, request(t, h, "GET", base+"/git/status", nil))
	if status["branch"] != "feature/demo" {
		t.Fatalf("expected feature/demo branch: %v", status)
	}
	if rec := request(t, h, "POST", base+"/git/push", nil); rec.Code != 400 {
		t.Fatalf("push without remote status = %d %s", rec.Code, rec.Body.String())
	}
}
