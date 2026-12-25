package agentrunner

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"ks-agent/internal/browser"
	"ks-agent/internal/config"
	"ks-agent/internal/model"
	"ks-agent/internal/preview"
	"ks-agent/internal/store"
)

func TestPreviewCaptureTarget(t *testing.T) {
	proxy := "http://localhost:53421/"
	cases := []struct {
		name    string
		status  model.PreviewStatus
		raw     string
		want    string
		wantErr string
	}{
		{name: "proxy url wins", status: model.PreviewStatus{URL: &proxy, Port: 5173}, want: "http://localhost:53421/"},
		{name: "direct port fallback", status: model.PreviewStatus{Port: 5173}, want: "http://localhost:5173/"},
		{name: "absolute url override", status: model.PreviewStatus{URL: &proxy, Port: 5173}, raw: "https://example.com/x", want: "https://example.com/x"},
		{name: "absolute route", status: model.PreviewStatus{URL: &proxy, Port: 5173}, raw: "/login", want: "http://localhost:53421/login"},
		{name: "bare route", status: model.PreviewStatus{URL: &proxy, Port: 5173}, raw: "login", want: "http://localhost:53421/login"},
		{name: "no url at all", status: model.PreviewStatus{}, wantErr: "preview URL is unavailable"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := previewCaptureTarget(tc.status, tc.raw)
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("error = %v, want containing %q", err, tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if got != tc.want {
				t.Fatalf("target = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestPreviewScreenshotRequiresRunningPreview(t *testing.T) {
	root := t.TempDir()
	cfg := &config.Config{Root: root, ConfigDir: filepath.Join(root, ".ks-agent"), DBPath: filepath.Join(root, "storage", "ksagent.db")}
	if err := os.MkdirAll(cfg.ConfigDir, 0o755); err != nil {
		t.Fatal(err)
	}
	st, err := store.New(cfg)
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	project, err := st.CreateProject("demo", root)
	if err != nil {
		t.Fatalf("create project: %v", err)
	}
	m := &Manager{
		cfg:      cfg,
		store:    st,
		preview:  preview.New(cfg),
		browser:  browser.New(cfg),
		runs:     map[string]*Run{},
		chatRuns: map[string]string{},
	}
	p := toolParams{
		ProjectID:   project.ID,
		ProjectPath: root,
		Name:        "preview_app",
		Args:        map[string]any{"action": "screenshot", "device": "phone"},
	}
	result, err := m.previewScreenshotTool(context.Background(), project, p)
	if err != nil {
		t.Fatalf("previewScreenshotTool: %v", err)
	}
	toolResult, ok := result.(model.ToolResult)
	if !ok {
		t.Fatalf("result type = %T", result)
	}
	if toolResult.OK {
		t.Fatalf("expected failure when the preview is not running: %q", toolResult.Output)
	}
	if !strings.Contains(toolResult.Output, "not running") || !strings.Contains(toolResult.Output, "preview_app action=start") {
		t.Fatalf("unexpected error output: %q", toolResult.Output)
	}
}
