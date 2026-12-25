package browser

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"ks-agent/internal/media"
)

func TestResolvePreviewViewport(t *testing.T) {
	cases := []struct {
		name           string
		device         string
		width          int
		height         int
		scale          float64
		mobile         *bool
		wantName       string
		want           Viewport
		wantErr        string
	}{
		{name: "phone preset", device: "phone", wantName: "phone", want: Viewport{Width: 390, Height: 844, DeviceScaleFactor: 1, Mobile: true}},
		{name: "tablet preset", device: "tablet", wantName: "tablet", want: Viewport{Width: 768, Height: 1024, DeviceScaleFactor: 1, Mobile: true}},
		{name: "desktop preset", device: "desktop", wantName: "desktop", want: Viewport{Width: 1440, Height: 900, DeviceScaleFactor: 1}},
		{name: "empty defaults to desktop", wantName: "desktop", want: Viewport{Width: 1440, Height: 900, DeviceScaleFactor: 1}},
		{name: "mobile alias", device: "mobile", wantName: "phone", want: Viewport{Width: 390, Height: 844, DeviceScaleFactor: 1, Mobile: true}},
		{name: "ipad alias", device: "iPad", wantName: "tablet", want: Viewport{Width: 768, Height: 1024, DeviceScaleFactor: 1, Mobile: true}},
		{name: "empty with size is custom", width: 800, height: 600, wantName: "custom", want: Viewport{Width: 800, Height: 600, DeviceScaleFactor: 1}},
		{name: "custom preset", device: "custom", width: 1024, height: 768, wantName: "custom", want: Viewport{Width: 1024, Height: 768, DeviceScaleFactor: 1}},
		{name: "preset size override", device: "phone", width: 412, wantName: "phone", want: Viewport{Width: 412, Height: 844, DeviceScaleFactor: 1, Mobile: true}},
		{name: "scale override", device: "phone", scale: 2, wantName: "phone", want: Viewport{Width: 390, Height: 844, DeviceScaleFactor: 2, Mobile: true}},
		{name: "mobile override", device: "desktop", mobile: boolPtr(true), wantName: "desktop", want: Viewport{Width: 1440, Height: 900, DeviceScaleFactor: 1, Mobile: true}},
		{name: "custom missing height", device: "custom", width: 800, wantErr: "requires width and height"},
		{name: "unknown device", device: "watch", wantErr: "unknown device"},
		{name: "width too small", device: "custom", width: 100, height: 600, wantErr: "viewport width"},
		{name: "scale too large", device: "phone", scale: 5, wantErr: "device scale factor"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, name, err := resolvePreviewViewport(tc.device, tc.width, tc.height, tc.scale, tc.mobile)
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("error = %v, want containing %q", err, tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if name != tc.wantName {
				t.Fatalf("name = %q, want %q", name, tc.wantName)
			}
			if got != tc.want {
				t.Fatalf("viewport = %+v, want %+v", got, tc.want)
			}
		})
	}
}

func boolPtr(v bool) *bool { return &v }

func TestNormalizePreviewURL(t *testing.T) {
	if got, err := normalizePreviewURL("http://localhost:5173/"); err != nil || got != "http://localhost:5173/" {
		t.Fatalf("normalizePreviewURL = %q, %v", got, err)
	}
	for _, bad := range []string{"", "file:///tmp/x", "ftp://localhost/", "http://", "javascript:alert(1)"} {
		if _, err := normalizePreviewURL(bad); err == nil {
			t.Fatalf("normalizePreviewURL(%q) unexpectedly allowed", bad)
		}
	}
}

func TestCapturePreviewDeviceViewports(t *testing.T) {
	requireChromium(t)
	m, _, project, _ := newTestBrowser(t)
	server := fixtureServer()
	defer server.Close()
	opts := ToolOptions{ProjectRoot: project}
	ctx := context.Background()

	// Keep a user tab around to prove captures do not disturb it.
	callTool(t, m, opts, "browser_navigate", map[string]any{"url": server.URL + "/index.html"})
	before := callTool(t, m, opts, "browser_tabs", nil)

	// Phone preset capture renders inline and uses the 390x844 viewport.
	result, err := m.CapturePreview(ctx, PreviewCaptureOptions{
		URL:    server.URL + "/index.html",
		Device: "phone",
	}, opts)
	if err != nil {
		t.Fatalf("phone capture: %v", err)
	}
	shotText, ok := result.(string)
	if !ok || !strings.Contains(shotText, media.MarkerPrefix) {
		t.Fatalf("phone capture output missing marker: %T %v", result, result)
	}
	payload := parseShotPayload(t, shotText)
	if int(toFloat(payload["width"])) != 390 || int(toFloat(payload["height"])) != 844 {
		t.Fatalf("phone capture dimensions = %v x %v", payload["width"], payload["height"])
	}
	viewport, _ := payload["viewport"].(map[string]any)
	if int(toFloat(viewport["width"])) != 390 || viewport["mobile"] != true {
		t.Fatalf("phone viewport payload = %#v", payload["viewport"])
	}
	shotPath, _ := payload["path"].(string)
	if !strings.HasPrefix(shotPath, ".ks-agent/media/preview-screenshot-") {
		t.Fatalf("unexpected default shot path: %q", shotPath)
	}

	// Custom dimensions capture.
	result, err = m.CapturePreview(ctx, PreviewCaptureOptions{
		URL:    server.URL + "/index.html",
		Device: "custom",
		Width:  800,
		Height: 600,
	}, opts)
	if err != nil {
		t.Fatalf("custom capture: %v", err)
	}
	payload = parseShotPayload(t, result.(string))
	if int(toFloat(payload["width"])) != 800 || int(toFloat(payload["height"])) != 600 {
		t.Fatalf("custom capture dimensions = %v x %v", payload["width"], payload["height"])
	}

	// Vision analysis returns the description plus the inline marker.
	visionCalls := 0
	analyzeOpts := ToolOptions{
		ProjectRoot: project,
		Vision: media.VisionModel{
			Name: "Vision Test", ModelID: "vision-1", Vision: true,
			Caller: func(_ context.Context, system string, content []map[string]any) (string, error) {
				visionCalls++
				if !strings.Contains(system, "vision analyst") {
					t.Errorf("analysis system prompt = %q", system)
				}
				hasImage := false
				for _, part := range content {
					if part["type"] == "image_url" {
						hasImage = true
					}
				}
				if !hasImage {
					t.Errorf("analysis content missing image: %#v", content)
				}
				return "The preview shows the fixture landing page.", nil
			},
		},
	}
	result, err = m.CapturePreview(ctx, PreviewCaptureOptions{
		URL:     server.URL + "/index.html",
		Device:  "tablet",
		Analyze: true,
		Prompt:  "What page is shown?",
	}, analyzeOpts)
	if err != nil {
		t.Fatalf("analyze capture: %v", err)
	}
	analyzed, ok := result.(string)
	if !ok || visionCalls != 1 ||
		!strings.Contains(analyzed, "The preview shows the fixture landing page.") ||
		!strings.Contains(analyzed, media.MarkerPrefix) {
		t.Fatalf("unexpected analyze result: %v", result)
	}

	// Analysis without a vision model fails before capturing.
	if _, err := m.CapturePreview(ctx, PreviewCaptureOptions{
		URL:     server.URL + "/index.html",
		Analyze: true,
	}, ToolOptions{ProjectRoot: project}); err == nil || !strings.Contains(err.Error(), "vision") {
		t.Fatalf("expected vision capability error, got %v", err)
	}

	// Invalid devices fail fast.
	if _, err := m.CapturePreview(ctx, PreviewCaptureOptions{URL: server.URL + "/", Device: "watch"}, opts); err == nil || !strings.Contains(err.Error(), "unknown device") {
		t.Fatalf("expected unknown device error, got %v", err)
	}
	if _, err := m.CapturePreview(ctx, PreviewCaptureOptions{URL: "file:///etc/passwd"}, opts); err == nil {
		t.Fatal("expected file:// preview URL rejection")
	}

	// The temporary tabs are closed and the user's tab state is untouched.
	after := callTool(t, m, opts, "browser_tabs", nil)
	if int(toFloat(after["count"])) != int(toFloat(before["count"])) {
		t.Fatalf("tab count changed: before=%v after=%v", before["count"], after["count"])
	}
}

func parseShotPayload(t *testing.T, output string) map[string]any {
	t.Helper()
	firstLine := strings.Split(output, "\n")[0]
	var payload map[string]any
	if err := json.Unmarshal([]byte(firstLine), &payload); err != nil {
		t.Fatalf("screenshot json invalid: %v (%s)", err, firstLine)
	}
	return payload
}