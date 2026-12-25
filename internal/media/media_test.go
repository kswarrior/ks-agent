package media

import (
	"context"
	"encoding/json"
	"image"
	"image/color"
	"image/gif"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"golang.org/x/image/tiff"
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
	// The analyzed image must also render inline in chat.
	markers := testMarkers(t, analysis)
	if len(markers) != 1 || markers[0].Type != "image" || markers[0].Path != "images/demo.png" {
		t.Fatalf("analyze_image markers = %#v output=%q", markers, analysis)
	}
	if strings.Contains(StripMarkers(analysis), MarkerPrefix) {
		t.Fatalf("StripMarkers left a marker in %q", StripMarkers(analysis))
	}
}

func TestAnalyzeImageTiffCreatesInlinePreview(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "images")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	img := image.NewNRGBA(image.Rect(0, 0, 12, 8))
	for y := 0; y < 8; y++ {
		for x := 0; x < 12; x++ {
			img.SetNRGBA(x, y, color.NRGBA{R: uint8(x * 10), G: 40, B: uint8(y * 20), A: 255})
		}
	}
	file, err := os.Create(filepath.Join(dir, "scan.tiff"))
	if err != nil {
		t.Fatal(err)
	}
	if err := tiff.Encode(file, img, nil); err != nil {
		file.Close()
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
	vision := VisionModel{
		Name: "VisionModel", ModelID: "vision-model", Vision: true,
		Caller: func(_ context.Context, _ string, _ []map[string]any) (string, error) {
			return "A scanned gradient.", nil
		},
	}
	analysis, err := Handle(context.Background(), root, "analyze_image", map[string]any{
		"path": "images/scan.tiff", "prompt": "What is this?",
	}, vision)
	if err != nil {
		t.Fatalf("vision analyze_image tiff: %v", err)
	}
	if !strings.Contains(analysis, "A scanned gradient.") {
		t.Fatalf("analysis = %q", analysis)
	}
	markers := testMarkers(t, analysis)
	if len(markers) != 1 || markers[0].Type != "image" || !strings.HasPrefix(markers[0].Path, ".ks-agent/media/preview-") {
		t.Fatalf("tiff analyze_image markers = %#v output=%q", markers, analysis)
	}
	if info, err := os.Stat(filepath.Join(root, filepath.FromSlash(markers[0].Path))); err != nil || info.Size() == 0 {
		t.Fatalf("tiff preview file missing: %v", err)
	}
	// The preview must be a browser-displayable image type.
	if contentType, ok := ContentTypeForPath(markers[0].Path); !ok || !strings.HasPrefix(contentType, "image/") {
		t.Fatalf("preview path not inline-displayable: %q (%v)", markers[0].Path, contentType)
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

func writeTestGIF(t *testing.T, root, name string) {
	t.Helper()
	dir := filepath.Dir(filepath.Join(root, name))
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	palette := color.Palette{
		color.NRGBA{R: 20, G: 40, B: 220, A: 255},
		color.NRGBA{R: 220, G: 60, B: 35, A: 255},
		color.NRGBA{R: 30, G: 190, B: 80, A: 255},
	}
	frames := make([]*image.Paletted, 3)
	for index := range frames {
		frame := image.NewPaletted(image.Rect(0, 0, 6, 4), palette)
		for y := 0; y < 4; y++ {
			for x := 0; x < 6; x++ {
				frame.SetColorIndex(x, y, uint8((x+index)%len(palette)))
			}
		}
		frames[index] = frame
	}
	file, err := os.Create(filepath.Join(root, name))
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	if err := gif.EncodeAll(file, &gif.GIF{Image: frames, Delay: []int{10, 10, 10}, LoopCount: 0}); err != nil {
		t.Fatal(err)
	}
}

func testMarkers(t *testing.T, output string) []Marker {
	t.Helper()
	var markers []Marker
	for _, line := range strings.Split(output, "\n") {
		if !strings.HasPrefix(line, MarkerPrefix) {
			continue
		}
		var marker Marker
		if err := json.Unmarshal([]byte(strings.TrimPrefix(line, MarkerPrefix)), &marker); err != nil {
			t.Fatalf("marker JSON: %v (%q)", err, line)
		}
		markers = append(markers, marker)
	}
	return markers
}

func TestGIFToolsPreviewExtractAndAnalyze(t *testing.T) {
	root := t.TempDir()
	writeTestGIF(t, root, "anim/demo.gif")

	out, err := Handle(context.Background(), root, "gif_info", map[string]any{"path": "anim/demo.gif"}, VisionModel{})
	if err != nil {
		t.Fatalf("gif_info: %v", err)
	}
	markers := testMarkers(t, out)
	if len(markers) != 1 || markers[0].Type != "gif" || markers[0].Path != "anim/demo.gif" {
		t.Fatalf("gif_info markers = %#v output=%q", markers, out)
	}
	if !strings.Contains(out, "Frames: 3") {
		t.Fatalf("gif_info output missing frame count: %q", out)
	}

	noDisplay, err := Handle(context.Background(), root, "gif_info", map[string]any{"path": "anim/demo.gif", "display": false}, VisionModel{})
	if err != nil {
		t.Fatalf("gif_info display=false: %v", err)
	}
	if strings.Contains(noDisplay, MarkerPrefix) {
		t.Fatalf("gif_info display=false emitted marker: %q", noDisplay)
	}

	preview, err := Handle(context.Background(), root, "gif_preview", map[string]any{
		"path": "anim/demo.gif", "count": float64(3), "columns": float64(2), "cell_width": float64(64),
	}, VisionModel{})
	if err != nil {
		t.Fatalf("gif_preview: %v", err)
	}
	markers = testMarkers(t, preview)
	if len(markers) != 1 || markers[0].Type != "image" || !strings.HasPrefix(markers[0].Path, ".ks-agent/media/preview-") {
		t.Fatalf("gif_preview markers = %#v output=%q", markers, preview)
	}
	if info, err := os.Stat(filepath.Join(root, filepath.FromSlash(markers[0].Path))); err != nil || info.Size() == 0 {
		t.Fatalf("gif preview file missing: %v", err)
	}

	extracted, err := Handle(context.Background(), root, "gif_extract_frames", map[string]any{
		"path": "anim/demo.gif", "frames": []any{float64(0), float64(2)}, "output_dir": "frames",
	}, VisionModel{})
	if err != nil {
		t.Fatalf("gif_extract_frames: %v", err)
	}
	for _, name := range []string{"frame-0000.png", "frame-0002.png"} {
		if !strings.Contains(extracted, "frames/"+name) {
			t.Fatalf("gif_extract_frames output missing %s: %q", name, extracted)
		}
		if info, err := os.Stat(filepath.Join(root, "frames", name)); err != nil || info.Size() == 0 {
			t.Fatalf("extracted frame %s missing: %v", name, err)
		}
	}

	_, err = Handle(context.Background(), root, "analyze_gif", map[string]any{
		"path": "anim/demo.gif", "prompt": "What moves?",
	}, VisionModel{Name: "TextOnly", ModelID: "text-model"})
	if err == nil || !strings.Contains(err.Error(), "does not have vision") {
		t.Fatalf("text-only analyze_gif error = %v", err)
	}

	frameParts := 0
	vision := VisionModel{
		Name: "VisionModel", ModelID: "vision-model", Vision: true,
		Caller: func(_ context.Context, system string, content []map[string]any) (string, error) {
			if !strings.Contains(system, "GIF") {
				t.Errorf("analyze_gif system prompt = %q", system)
			}
			for _, part := range content {
				switch part["type"] {
				case "image_url":
					frameParts++
				case "text":
					text, _ := part["text"].(string)
					if !strings.Contains(text, "This is frame") && !strings.Contains(text, "Animated GIF file") {
						t.Errorf("unexpected text part: %q", text)
					}
				}
			}
			return "Frames show a moving pattern.", nil
		},
	}
	analysis, err := Handle(context.Background(), root, "analyze_gif", map[string]any{
		"path": "anim/demo.gif", "prompt": "What moves?", "count": float64(2),
	}, vision)
	if err != nil {
		t.Fatalf("analyze_gif: %v", err)
	}
	if frameParts != 2 || !strings.Contains(analysis, "Frames analyzed: 2 of 3") || !strings.Contains(analysis, "moving pattern") {
		t.Fatalf("analyze_gif parts=%d analysis=%q", frameParts, analysis)
	}
	// The analyzed GIF must also render inline in chat.
	markers = testMarkers(t, analysis)
	if len(markers) != 1 || markers[0].Type != "gif" || markers[0].Path != "anim/demo.gif" {
		t.Fatalf("analyze_gif markers = %#v output=%q", markers, analysis)
	}
}

func TestVideoAnalysisMarker(t *testing.T) {
	root := t.TempDir()
	frames := []image.Image{}
	for index := 0; index < 3; index++ {
		frame := image.NewNRGBA(image.Rect(0, 0, 16, 12))
		for y := 0; y < 12; y++ {
			for x := 0; x < 16; x++ {
				frame.SetNRGBA(x, y, color.NRGBA{R: uint8(index * 80), G: uint8(x * 8), B: uint8(y * 8), A: 255})
			}
		}
		frames = append(frames, frame)
	}
	timestamps := []float64{0, 0.5, 1}

	// Browser-served containers point at the source video itself.
	probe := &videoProbe{
		Path: "videos/clip.mp4", Width: 16, Height: 12, Duration: 1.5,
		Video: &ffprobeStream{CodecName: "h264"},
	}
	marker, err := videoAnalysisMarker(root, probe, frames, timestamps)
	if err != nil {
		t.Fatalf("videoAnalysisMarker mp4: %v", err)
	}
	if marker.Type != "video" || marker.Path != "videos/clip.mp4" || !strings.Contains(marker.Caption, "h264") {
		t.Fatalf("mp4 marker = %#v", marker)
	}
	if _, err := os.Stat(filepath.Join(root, "videos", "clip.mp4")); !os.IsNotExist(err) {
		t.Fatal("video marker must not write any files")
	}

	// Containers browsers cannot play get a generated contact sheet instead.
	probe.Path = "videos/clip.avi"
	marker, err = videoAnalysisMarker(root, probe, frames, timestamps)
	if err != nil {
		t.Fatalf("videoAnalysisMarker avi: %v", err)
	}
	if marker.Type != "image" || !strings.HasPrefix(marker.Path, ".ks-agent/media/preview-") {
		t.Fatalf("avi marker = %#v", marker)
	}
	info, err := os.Stat(filepath.Join(root, filepath.FromSlash(marker.Path)))
	if err != nil || info.Size() == 0 {
		t.Fatalf("contact sheet missing: %v", err)
	}
	if contentType, ok := ContentTypeForPath(marker.Path); !ok || contentType != "image/png" {
		t.Fatalf("contact sheet not inline-displayable: %q (%v)", marker.Path, contentType)
	}
}

func TestOpenImageSkipsUnsupportedInlineFormat(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "images")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	img := image.NewNRGBA(image.Rect(0, 0, 4, 4))
	for y := 0; y < 4; y++ {
		for x := 0; x < 4; x++ {
			img.SetNRGBA(x, y, color.NRGBA{R: 80, G: 120, B: 200, A: 255})
		}
	}
	file, err := os.Create(filepath.Join(dir, "scan.tiff"))
	if err != nil {
		t.Fatal(err)
	}
	if err := tiff.Encode(file, img, nil); err != nil {
		file.Close()
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}

	out, err := Handle(context.Background(), root, "open_image", map[string]any{"path": "images/scan.tiff"}, VisionModel{})
	if err != nil {
		t.Fatalf("open_image tiff: %v", err)
	}
	if strings.Contains(out, MarkerPrefix) || !strings.Contains(out, "Inline display skipped") || !strings.Contains(out, "preview_image") {
		t.Fatalf("open_image tiff output = %q", out)
	}
	preview, err := Handle(context.Background(), root, "preview_image", map[string]any{"path": "images/scan.tiff", "max_width": float64(64), "max_height": float64(64)}, VisionModel{})
	if err != nil {
		t.Fatalf("preview_image tiff: %v", err)
	}
	markers := testMarkers(t, preview)
	if len(markers) != 1 || markers[0].Type != "image" {
		t.Fatalf("preview_image tiff markers = %#v output=%q", markers, preview)
	}
}

func TestResolveAudioOutput(t *testing.T) {
	cases := []struct {
		name       string
		args       map[string]any
		wantFormat string
		wantPath   string
		wantErr    string
	}{
		{name: "defaults", args: map[string]any{}, wantFormat: "mp3"},
		{name: "infer wav from output path", args: map[string]any{"output_path": "clips/out.wav"}, wantFormat: "wav", wantPath: "clips/out.wav"},
		{name: "explicit matching", args: map[string]any{"format": "wav", "output_path": "clips/out.WAV"}, wantFormat: "wav", wantPath: "clips/out.WAV"},
		{name: "explicit format only", args: map[string]any{"format": "wav"}, wantFormat: "wav"},
		{name: "mismatch", args: map[string]any{"format": "mp3", "output_path": "clips/out.wav"}, wantErr: "must match format"},
		{name: "bad extension", args: map[string]any{"output_path": "clips/out.ogg"}, wantErr: "must end in .mp3 or .wav"},
		{name: "bad format", args: map[string]any{"format": "flac"}, wantErr: "must be one of: mp3, wav"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			format, outputPath, err := resolveAudioOutput(tc.args)
			if tc.wantErr != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
					t.Fatalf("error = %v, want containing %q", err, tc.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if format != tc.wantFormat || outputPath != tc.wantPath {
				t.Fatalf("got (%q, %q), want (%q, %q)", format, outputPath, tc.wantFormat, tc.wantPath)
			}
		})
	}
}
