// Package media implements deterministic image, GIF and video tools plus
// vision/audio analysis through the current model connection.
package media

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/color"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"ks-agent/internal/fsx"
)

const (
	// MarkerPrefix prefixes one-line JSON records embedded in tool output. The
	// web UI parses these records and renders project media inline; the engine
	// strips them before sending history back to the model.
	MarkerPrefix = "@@KS_MEDIA@@"

	mediaDirName       = ".ks-agent/media"
	maxImageBytes      = 64 << 20
	maxGIFFileBytes    = 64 << 20
	maxDisplayVidBytes = 4 << 30
	maxDecodePixels    = 48_000_000
	maxDecodeDimension = 16_384
)

var toolNames = []string{
	"open_image",
	"preview_image",
	"display_image",
	"analyze_image",
	"describe_image",
	"gif_info",
	"gif_extract_frames",
	"gif_preview",
	"display_gif",
	"analyze_gif",
	"video_info",
	"video_extract_frames",
	"video_extract_audio",
	"video_preview",
	"display_video",
	"video_analyze",
}

// ToolNames returns the delegated media tool names in definition order.
func ToolNames() []string {
	return append([]string(nil), toolNames...)
}

// IsTool reports whether name is handled by this package.
func IsTool(name string) bool {
	for _, entry := range toolNames {
		if entry == name {
			return true
		}
	}
	return false
}

// Marker describes an inline media item rendered by the chat UI. Path is
// always project-relative and served by the authenticated project media route.
type Marker struct {
	Type    string `json:"type"`
	Path    string `json:"path"`
	Title   string `json:"title,omitempty"`
	Alt     string `json:"alt,omitempty"`
	Caption string `json:"caption,omitempty"`
}

// FormatMarker renders one marker line.
func FormatMarker(marker Marker) string {
	data, err := json.Marshal(marker)
	if err != nil {
		return ""
	}
	return MarkerPrefix + string(data) + "\n"
}

// WithMarkers appends markers after the text output.
func WithMarkers(text string, markers ...Marker) string {
	text = strings.TrimRight(text, "\n")
	var builder strings.Builder
	if text != "" {
		builder.WriteString(text)
		builder.WriteByte('\n')
	}
	for _, marker := range markers {
		if marker.Path == "" {
			continue
		}
		builder.WriteString(FormatMarker(marker))
	}
	return strings.TrimRight(builder.String(), "\n")
}

// VisionModel describes the current run model and the callback used to send a
// multimodal completion through the engine.
type VisionModel struct {
	Name    string
	ModelID string
	Vision  bool
	Audio   bool
	Caller  func(ctx context.Context, system string, content []map[string]any) (string, error)
}

func (v VisionModel) label() string {
	name := strings.TrimSpace(v.Name)
	modelID := strings.TrimSpace(v.ModelID)
	switch {
	case name != "" && modelID != "" && name != modelID:
		return fmt.Sprintf("%s (%s)", name, modelID)
	case name != "":
		return name
	case modelID != "":
		return modelID
	default:
		return "current model"
	}
}

// RequireVision reports whether the current model can analyze images and has
// a multimodal caller available. Callers must return this error instead of
// guessing image content when the model lacks vision capability.
func (v VisionModel) RequireVision() error {
	return v.requireVision()
}

func (v VisionModel) requireVision() error {
	if !v.Vision {
		return fmt.Errorf(
			"the current model %s does not have vision (image input) enabled. Switch to a vision-capable model, or edit the model in Settings → Providers and enable Vision, then retry. No visual details were guessed.",
			v.label(),
		)
	}
	if v.Caller == nil {
		return errors.New("vision analysis is unavailable because this run has no model connection")
	}
	return nil
}

func (v VisionModel) requireAudio() error {
	if !v.Audio {
		return fmt.Errorf(
			"the current model %s does not have audio input enabled. Switch to an audio-capable model, or edit the model in Settings → Providers and enable Audio, or call video_analyze with audio=false. No audio content was guessed.",
			v.label(),
		)
	}
	if v.Caller == nil {
		return errors.New("audio analysis is unavailable because this run has no model connection")
	}
	return nil
}

// StripMarkers removes @@KS_MEDIA@@ marker lines from tool output before the
// text is sent back to a model as conversation context or a summary.
func StripMarkers(text string) string {
	if !strings.Contains(text, MarkerPrefix) {
		return text
	}
	lines := strings.Split(text, "\n")
	kept := make([]string, 0, len(lines))
	stripped := false
	for _, line := range lines {
		if strings.HasPrefix(strings.TrimSpace(line), MarkerPrefix) {
			stripped = true
			continue
		}
		kept = append(kept, line)
	}
	if !stripped {
		return text
	}
	return strings.TrimRight(strings.Join(kept, "\n"), "\r\n")
}

// Handle dispatches one media tool call. root is the project root.
func Handle(ctx context.Context, root, name string, args map[string]any, vision VisionModel) (string, error) {
	switch name {
	case "open_image":
		return openImageTool(root, args)
	case "preview_image":
		return previewImageTool(root, args)
	case "display_image":
		return displayImageTool(root, args)
	case "analyze_image":
		return analyzeImageTool(ctx, root, args, vision, false)
	case "describe_image":
		return analyzeImageTool(ctx, root, args, vision, true)
	case "gif_info":
		return gifInfoTool(root, args)
	case "gif_extract_frames":
		return gifExtractFramesTool(root, args)
	case "gif_preview":
		return gifPreviewTool(root, args)
	case "display_gif":
		return displayGifTool(root, args)
	case "analyze_gif":
		return analyzeGifTool(ctx, root, args, vision)
	case "video_info":
		return videoInfoTool(ctx, root, args)
	case "video_extract_frames":
		return videoExtractFramesTool(ctx, root, args)
	case "video_extract_audio":
		return videoExtractAudioTool(ctx, root, args)
	case "video_preview":
		return videoPreviewTool(ctx, root, args)
	case "display_video":
		return displayVideoTool(root, args)
	case "video_analyze":
		return videoAnalyzeTool(ctx, root, args, vision)
	default:
		return "", fmt.Errorf("unknown media tool: %s", name)
	}
}

// ContentTypeForPath returns the safe inline MIME type for supported media
// extensions. SVG and HTML are intentionally excluded.
func ContentTypeForPath(name string) (string, bool) {
	switch strings.ToLower(filepath.Ext(name)) {
	case ".png":
		return "image/png", true
	case ".jpg", ".jpeg":
		return "image/jpeg", true
	case ".gif":
		return "image/gif", true
	case ".webp":
		return "image/webp", true
	case ".bmp":
		return "image/bmp", true
	case ".mp4", ".m4v":
		return "video/mp4", true
	case ".webm":
		return "video/webm", true
	case ".mov":
		return "video/quicktime", true
	case ".ogv":
		return "video/ogg", true
	case ".mp3":
		return "audio/mpeg", true
	case ".wav":
		return "audio/wav", true
	case ".ogg":
		return "audio/ogg", true
	case ".m4a":
		return "audio/mp4", true
	case ".aac":
		return "audio/aac", true
	case ".flac":
		return "audio/flac", true
	default:
		return "", false
	}
}

func resolveProjectFile(root, rel string) (string, string, os.FileInfo, error) {
	rel = strings.TrimSpace(rel)
	if rel == "" {
		return "", "", nil, errors.New("path is required")
	}
	clean, err := fsx.CleanRelative(rel)
	if err != nil || clean == "" || clean == "." {
		return "", "", nil, errors.New("path must stay inside the project")
	}
	full, err := fsx.Resolve(root, clean)
	if err != nil {
		return "", "", nil, errors.New("path must stay inside the project")
	}
	info, err := os.Stat(full)
	if err != nil {
		return "", "", nil, fmt.Errorf("file not found: %s", clean)
	}
	if !info.Mode().IsRegular() {
		return "", "", nil, fmt.Errorf("%s is not a regular file", clean)
	}
	return full, filepath.ToSlash(clean), info, nil
}

func resolveOutputDir(root, outputDir, fallbackPrefix string) (string, string, error) {
	if strings.TrimSpace(outputDir) != "" {
		clean, err := fsx.CleanRelative(outputDir)
		if err != nil || clean == "" || clean == "." {
			return "", "", errors.New("output directory must stay inside the project")
		}
		full, err := fsx.Resolve(root, clean)
		if err != nil {
			return "", "", errors.New("output directory must stay inside the project")
		}
		if err := os.MkdirAll(full, 0o755); err != nil {
			return "", "", fmt.Errorf("cannot create output directory: %w", err)
		}
		return full, filepath.ToSlash(clean), nil
	}
	base := fmt.Sprintf("%s-%d-%s", fallbackPrefix, time.Now().UnixNano(), randomSuffix())
	rel := filepath.ToSlash(filepath.Join(mediaDirName, base))
	full, err := fsx.Resolve(root, rel)
	if err != nil {
		return "", "", errors.New("output directory must stay inside the project")
	}
	if err := os.MkdirAll(full, 0o755); err != nil {
		return "", "", fmt.Errorf("cannot create output directory: %w", err)
	}
	return full, rel, nil
}

func saveMediaFile(root, prefix, ext, fallbackName string) (string, string, error) {
	base := fmt.Sprintf("%s-%d-%s.%s", sanitizeFilePart(fallbackName), time.Now().UnixNano(), randomSuffix(), ext)
	rel := filepath.ToSlash(filepath.Join(mediaDirName, prefix+"-"+base))
	full, err := fsx.Resolve(root, rel)
	if err != nil {
		return "", "", errors.New("output path must stay inside the project")
	}
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		return "", "", fmt.Errorf("cannot create media directory: %w", err)
	}
	return full, rel, nil
}

func randomSuffix() string {
	return strconv.FormatInt(time.Now().UnixNano()%1_000_000, 36)
}

func sanitizeFilePart(name string) string {
	base := strings.TrimSuffix(filepath.Base(name), filepath.Ext(name))
	var builder strings.Builder
	for _, r := range base {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-', r == '_':
			builder.WriteRune(r)
		default:
			builder.WriteByte('-')
		}
	}
	out := strings.Trim(builder.String(), "-")
	if out == "" {
		return "media"
	}
	if len(out) > 48 {
		out = out[:48]
	}
	return out
}

func stringArg(args map[string]any, key string) string {
	if value, ok := args[key].(string); ok {
		return strings.TrimSpace(value)
	}
	return ""
}

func boolArg(args map[string]any, key string, fallback bool) (bool, error) {
	raw, ok := args[key]
	if !ok || raw == nil {
		return fallback, nil
	}
	value, ok := raw.(bool)
	if !ok {
		return fallback, fmt.Errorf("%s must be a boolean", key)
	}
	return value, nil
}

func floatArg(args map[string]any, key string, fallback float64) (float64, bool, error) {
	raw, ok := args[key]
	if !ok || raw == nil {
		return fallback, false, nil
	}
	var value float64
	switch typed := raw.(type) {
	case float64:
		value = typed
	case float32:
		value = float64(typed)
	case int:
		value = float64(typed)
	case int64:
		value = float64(typed)
	case json.Number:
		parsed, err := typed.Float64()
		if err != nil {
			return fallback, false, fmt.Errorf("%s must be a number", key)
		}
		value = parsed
	default:
		return fallback, false, fmt.Errorf("%s must be a number", key)
	}
	if math.IsNaN(value) || math.IsInf(value, 0) {
		return fallback, false, fmt.Errorf("%s must be a finite number", key)
	}
	return value, true, nil
}

func intArg(args map[string]any, key string, fallback, min, max int) (int, error) {
	value, present, err := floatArg(args, key, float64(fallback))
	if err != nil {
		return fallback, err
	}
	if !present {
		return fallback, nil
	}
	if value != math.Trunc(value) {
		return fallback, fmt.Errorf("%s must be an integer", key)
	}
	if value < float64(min) || value > float64(max) {
		return fallback, fmt.Errorf("%s must be between %d and %d", key, min, max)
	}
	return int(value), nil
}

func intSliceArg(args map[string]any, key string, maxCount int) ([]int, error) {
	raw, ok := args[key]
	if !ok || raw == nil {
		return nil, nil
	}
	items, ok := raw.([]any)
	if !ok {
		return nil, fmt.Errorf("%s must be an array of integers", key)
	}
	if len(items) > maxCount {
		return nil, fmt.Errorf("%s accepts at most %d entries", key, maxCount)
	}
	out := make([]int, 0, len(items))
	for _, item := range items {
		var number float64
		switch typed := item.(type) {
		case float64:
			number = typed
		case int:
			number = float64(typed)
		case json.Number:
			parsed, err := typed.Float64()
			if err != nil {
				return nil, fmt.Errorf("%s must contain integers", key)
			}
			number = parsed
		default:
			return nil, fmt.Errorf("%s must contain integers", key)
		}
		if number != math.Trunc(number) || number < 0 || number > 1_000_000 {
			return nil, fmt.Errorf("%s must contain non-negative integers", key)
		}
		out = append(out, int(number))
	}
	return out, nil
}

func floatSliceArg(args map[string]any, key string, maxCount int) ([]float64, error) {
	raw, ok := args[key]
	if !ok || raw == nil {
		return nil, nil
	}
	items, ok := raw.([]any)
	if !ok {
		return nil, fmt.Errorf("%s must be an array of numbers", key)
	}
	if len(items) > maxCount {
		return nil, fmt.Errorf("%s accepts at most %d entries", key, maxCount)
	}
	out := make([]float64, 0, len(items))
	for _, item := range items {
		var number float64
		switch typed := item.(type) {
		case float64:
			number = typed
		case int:
			number = float64(typed)
		case json.Number:
			parsed, err := typed.Float64()
			if err != nil {
				return nil, fmt.Errorf("%s must contain numbers", key)
			}
			number = parsed
		default:
			return nil, fmt.Errorf("%s must contain numbers", key)
		}
		if math.IsNaN(number) || math.IsInf(number, 0) || number < 0 {
			return nil, fmt.Errorf("%s must contain non-negative finite numbers", key)
		}
		out = append(out, number)
	}
	return out, nil
}

func formatBytes(size int64) string {
	const unit = 1024
	if size < unit {
		return fmt.Sprintf("%d B", size)
	}
	div, exp := int64(unit), 0
	for n := size / unit; n >= unit; n /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %ciB", float64(size)/float64(div), "KMGTPE"[exp])
}

func formatDurationSeconds(seconds float64) string {
	if seconds < 60 {
		return fmt.Sprintf("%.2fs", seconds)
	}
	minutes := int(seconds) / 60
	rem := seconds - float64(minutes*60)
	return fmt.Sprintf("%dm %05.2fs", minutes, rem)
}

// contactFrame is one cell of a generated contact sheet.
type contactFrame struct {
	Image image.Image
	Label string
}

// buildContactSheet arranges images in a grid with dark padding and labels.
func buildContactSheet(frames []contactFrame, columns, cellWidth int) *image.NRGBA {
	if len(frames) == 0 {
		return image.NewNRGBA(image.Rect(0, 0, 1, 1))
	}
	if columns < 1 {
		columns = int(math.Ceil(math.Sqrt(float64(len(frames)))))
	}
	if columns > len(frames) {
		columns = len(frames)
	}
	if cellWidth < 32 {
		cellWidth = 32
	}
	cellHeight := cellWidth
	for _, frame := range frames {
		bounds := frame.Image.Bounds()
		w, h := bounds.Dx(), bounds.Dy()
		if w > 0 && h > 0 {
			height := int(math.Round(float64(cellWidth) * float64(h) / float64(w)))
			if height > cellHeight {
				cellHeight = height
			}
		}
	}
	const gap = 8
	const labelHeight = 18
	totalWidth := columns*cellWidth + (columns+1)*gap
	rows := (len(frames) + columns - 1) / columns
	totalHeight := rows*(cellHeight+labelHeight) + (rows+1)*gap
	sheet := image.NewNRGBA(image.Rect(0, 0, totalWidth, totalHeight))
	fillRect(sheet, sheet.Bounds(), color.NRGBA{R: 17, G: 17, B: 20, A: 255})
	for index, frame := range frames {
		col := index % columns
		row := index / columns
		x := gap + col*(cellWidth+gap)
		y := gap + row*(cellHeight+labelHeight+gap)
		scaled := scaleToBounds(frame.Image, cellWidth, cellHeight)
		offsetX := x + (cellWidth-scaled.Bounds().Dx())/2
		offsetY := y + (cellHeight-scaled.Bounds().Dy())/2
		drawOver(sheet, offsetX, offsetY, scaled)
		if frame.Label != "" {
			drawLabel(sheet, x, y+cellHeight+14, frame.Label)
		}
	}
	return sheet
}

func fillRect(dst *image.NRGBA, rect image.Rectangle, c color.NRGBA) {
	rect = rect.Intersect(dst.Bounds())
	for y := rect.Min.Y; y < rect.Max.Y; y++ {
		for x := rect.Min.X; x < rect.Max.X; x++ {
			dst.SetNRGBA(x, y, c)
		}
	}
}

// scaleToBounds scales img to fit within maxW x maxH while preserving aspect
// ratio and never upscaling beyond the requested bounds.
func scaleToBounds(img image.Image, maxW, maxH int) *image.NRGBA {
	bounds := img.Bounds()
	width, height := bounds.Dx(), bounds.Dy()
	if width <= 0 || height <= 0 {
		return image.NewNRGBA(image.Rect(0, 0, 1, 1))
	}
	if maxW < 1 {
		maxW = 1
	}
	if maxH < 1 {
		maxH = 1
	}
	scale := math.Min(float64(maxW)/float64(width), float64(maxH)/float64(height))
	if scale > 1 {
		scale = 1
	}
	targetW := int(math.Round(float64(width) * scale))
	targetH := int(math.Round(float64(height) * scale))
	if targetW < 1 {
		targetW = 1
	}
	if targetH < 1 {
		targetH = 1
	}
	if targetW == width && targetH == height {
		return toNRGBA(img)
	}
	dst := image.NewNRGBA(image.Rect(0, 0, targetW, targetH))
	drawScaled(dst, img)
	return dst
}
