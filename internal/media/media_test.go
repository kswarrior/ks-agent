package media

import (
	"context"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestStripMarkers(t *testing.T) {
	raw := "Displayed image\n@@KS_MEDIA@@{\"type\":\"image\",\"path\":\"a.png\"}\n"
	if got := StripMarkers(raw); got != "Displayed image" {
		t.Fatalf("StripMarkers = %q", got)
	}
	plain := "just text\nsecond line"
	if got := StripMarkers(plain); got != plain {
		t.Fatalf("StripMarkers changed plain text: %q", got)
	}
	crlf := "GIF info\r\n  @@KS_MEDIA@@{\"type\":\"gif\",\"path\":\"a.gif\"}\r\n"
	if got := StripMarkers(crlf); got != "GIF info" {
		t.Fatalf("StripMarkers CRLF = %q", got)
	}
}

func TestContentTypeForPathExcludesActiveContent(t *testing.T) {
	for path, want := range map[string]string{
		"a.png":  "image/png",
		"a.gif":  "image/gif",
		"a.mp4":  "video/mp4",
		"a.webm": "video/webm",
		"a.mp3":  "audio/mpeg",
		"a.wav":  "audio/wav",
	} {
		got, ok := ContentTypeForPath(path)
		if !ok || got != want {
			t.Fatalf("ContentTypeForPath(%q) = %q, %v", path, got, ok)
		}
	}
	for _, path := range []string{"a.svg", "a.html", "a.js", "a.txt", ""} {
		if got, ok := ContentTypeForPath(path); ok {
			t.Fatalf("ContentTypeForPath(%q) unexpectedly allowed: %q", path, got)
		}
	}
}

func writeTestPNG(t *testing.T, root, name string) {
	t.Helper()
	dir := filepath.Dir(filepath.Join(root, name))
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	img := image.NewNRGBA(image.Rect(0, 0, 8, 6))
	for y := 0; y < 6; y++ {
		for x := 0; x < 8; x++ {
			img.SetNRGBA(x, y, color.NRGBA{R: uint8(x * 20), G: uint8(y * 30), B: 100, A: 255})
		}
	}
	file, err := os.Create(filepath.Join(root, name))
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	if err := png.Encode(file, img); err != nil {
		t.Fatal(err)
	}
}

func TestHandleOpenImageEmitsMarkerAndAnalyzeHonorsVisionCapability(t *testing.T) {
	root := t.TempDir()
	writeTestPNG(t, root, "images/demo.png")

	out, err := Handle(context.Background(), root, "open_image", map[string]any{"path": "images/demo.png"}, VisionModel{})
	if err != nil {
		t.Fatalf("open_image: %v", err)
	}
	var marker Marker
	found := false
	for _, line := range strings.Split(out, "\n") {
		if strings.HasPrefix(line, MarkerPrefix) {
			found = true
			if err := json.Unmarshal([]byte(strings.TrimPrefix(line, MarkerPrefix)), &marker); err != nil {
				t.Fatalf("marker JSON: %v (%q)", err, line)
			}
		}
	}
	if !found || marker.Type != "image" || marker.Path != "images/demo.png" {
		t.Fatalf("open_image marker = %#v output=%q", marker, out)
	}
	if strings.Contains(StripMarkers(out), MarkerPrefix) {
		t.Fatalf("StripMarkers left marker in %q", StripMarkers(out))
	}

	_, err = Handle(context.Background(), root, "analyze_image", map[string]any{
		"path": "images/demo.png", "prompt": "What color is it?",
	}, VisionModel{Name: "TextOnly", ModelID: "text-model"})
	if err == nil || !strings.Contains(err.Error(), "does not have vision") {
		t.Fatalf("text-only analyze_image error = %v", err)
	}

	called := false
	vision := VisionModel{
		Name: "VisionModel", ModelID: "vision-model", Vision: true,
		Caller: func(_ context.Context, system string, content []map[string]any) (string, error) {
			called = true
			if !strings.Contains(system, "vision analyst") {
				t.Errorf("system prompt = %q", system)
			}
			hasImage := false
			for _, part := range content {
				if part["type"] == "image_url" {
					hasImage = true
					imageURL, _ := part["image_url"].(map[string]any)
					url, _ := imageURL["url"].(string)
					if !strings.HasPrefix(url, "data:image/") {
						t.Errorf("image url = %q", url)
					}
				}
			}
			if !hasImage {
				t.Errorf("content has no image_url part: %#v", content)
			}
			return "A small blue gradient.", nil
		},
	}
	analysis, err := Handle(context.Background(), root, "analyze_image", map[string]any{
		"path": "images/demo.png", "prompt": "What color is it?",
	}, vision)
	if err != nil {
		t.Fatalf("vision analyze_image: %v", err)
	}
	if !called || !strings.Contains(analysis, "A small blue gradient.") {
		t.Fatalf("vision analyze_image = %q called=%v", analysis, called)
	}
	if strings.Contains(analysis, MarkerPrefix) {
		t.Fatalf("analysis output should not include display markers: %q", analysis)
	}
}

func TestVisionModelRequiresAudioForAudioAnalysis(t *testing.T) {
	noop := func(context.Context, string, []map[string]any) (string, error) { return "ok", nil }
	visionOnly := VisionModel{Name: "VisionOnly", ModelID: "v", Vision: true, Audio: false, Caller: noop}
	if err := visionOnly.requireVision(); err != nil {
		t.Fatalf("requireVision: %v", err)
	}
	if err := visionOnly.requireAudio(); err == nil || !strings.Contains(err.Error(), "does not have audio input") {
		t.Fatalf("requireAudio error = %v", err)
	}
	full := VisionModel{Name: "Omni", ModelID: "omni", Vision: true, Audio: true, Caller: noop}
	if err := full.requireVision(); err != nil {
		t.Fatalf("full requireVision: %v", err)
	}
	if err := full.requireAudio(); err != nil {
		t.Fatalf("full requireAudio: %v", err)
	}
}
