package browser

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/jpeg"
	_ "image/png"
	"os"
	"path/filepath"
	"strings"
	"time"

	xdraw "golang.org/x/image/draw"

	"ks-agent/internal/fsx"
	"ks-agent/internal/media"
)

type screenshotClip struct {
	X      float64
	Y      float64
	Width  float64
	Height float64
	Scale  float64
}

type screenshotOutcome struct {
	Path         string
	AbsPath      string
	MarkerPath   string
	Inline       bool
	Format       string
	Width        int
	Height       int
	Bytes        int
	Truncated    bool
	FullPage     bool
	URL          string
	Title        string
	TabID        string
	CapturedAtMS int64
}

func normalizeImageFormat(raw string) (format, ext string, err error) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", "png":
		return "png", "png", nil
	case "jpg", "jpeg":
		return "jpeg", "jpg", nil
	default:
		return "", "", fmt.Errorf("unsupported screenshot format %q (use png or jpeg)", raw)
	}
}

func screenshotDefaultName(ext string) string {
	return fmt.Sprintf("browser-screenshot-%d.%s", time.Now().UnixNano(), ext)
}

func resolveScreenshotPath(ctx context.Context, rawPath string, format, ext string, opts ToolOptions, m *Manager) (absPath string, relPath string, inline bool, err error) {
	projectRoot := strings.TrimSpace(opts.ProjectRoot)
	configDir := filepath.Join(m.cfg.ConfigDir, "browser", "screenshots")
	rawPath = strings.TrimSpace(rawPath)
	if rawPath == "" {
		name := screenshotDefaultName(ext)
		if projectRoot != "" {
			rel := filepath.ToSlash(filepath.Join(".ks-agent", "media", name))
			abs := filepath.Join(projectRoot, filepath.FromSlash(rel))
			return abs, rel, true, nil
		}
		return filepath.Join(configDir, name), "", false, nil
	}
	// If the caller pointed at a directory (trailing slash or existing dir),
	// put the generated file inside it.
	dirHint := strings.HasSuffix(rawPath, "/") || strings.HasSuffix(rawPath, string(filepath.Separator))
	if !dirHint && filepath.IsAbs(rawPath) {
		if info, statErr := os.Stat(rawPath); statErr == nil && info.IsDir() {
			dirHint = true
		}
	}
	var candidate string
	if filepath.IsAbs(rawPath) {
		candidate = filepath.Clean(rawPath)
	} else if projectRoot != "" {
		clean, cerr := fsx.CleanRelative(rawPath)
		if cerr != nil || clean == "" || clean == "." {
			return "", "", false, errors.New("screenshot path must stay inside the project directory")
		}
		candidate = filepath.Join(projectRoot, filepath.FromSlash(clean))
	} else {
		clean := filepath.Clean(rawPath)
		if clean == ".." || strings.HasPrefix(clean, ".."+string(filepath.Separator)) || filepath.IsAbs(clean) {
			return "", "", false, errors.New("screenshot path must stay inside the project or screenshot directory")
		}
		candidate = filepath.Join(configDir, clean)
	}
	if dirHint {
		name := screenshotDefaultName(ext)
		candidate = filepath.Join(candidate, name)
	}
	currentExt := strings.ToLower(filepath.Ext(candidate))
	wantExt := "." + ext
	if currentExt == "" {
		candidate += wantExt
	} else if currentExt != ".png" && currentExt != ".jpg" && currentExt != ".jpeg" {
		return "", "", false, fmt.Errorf("screenshot path must end in .png, .jpg, or .jpeg (got %q)", currentExt)
	} else {
		// Align the extension with the selected format.
		if (format == "png" && currentExt != ".png") || (format == "jpeg" && currentExt != ".jpg" && currentExt != ".jpeg") {
			candidate = strings.TrimSuffix(candidate, currentExt) + wantExt
		}
	}
	candidate = filepath.Clean(candidate)
	allowed := false
	if projectRoot != "" {
		if ok, _ := pathWithinRoot(candidate, projectRoot); ok {
			allowed = true
		}
	}
	if cfgRoot, _ := os.UserConfigDir(); cfgRoot != "" {
		if ok, _ := pathWithinRoot(candidate, cfgRoot); ok {
			allowed = true
		}
	}
	if !allowed {
		if ok, _ := pathWithinRoot(candidate, m.cfg.ConfigDir); ok {
			allowed = true
		}
	}
	if !allowed {
		approved, err := requireConfirmation(ctx, opts, UserPrompt{
			Header:   "Confirm screenshot location",
			Question: fmt.Sprintf("The assistant wants to save a browser screenshot outside the project and app data directories:\n%s\n\nAllow writing this file?", candidate),
			Options:  []string{"Allow", "Cancel"},
		})
		if err != nil {
			return "", "", false, err
		}
		if !approved {
			return "", "", false, errors.New("screenshot cancelled: the user did not approve the file location")
		}
	}
	if projectRoot != "" {
		if ok, _ := pathWithinRoot(candidate, projectRoot); ok {
			if rel, rerr := filepath.Rel(projectRoot, candidate); rerr == nil {
				return candidate, filepath.ToSlash(rel), true, nil
			}
		}
	}
	return candidate, "", false, nil
}

func (m *Manager) captureScreenshot(ctx context.Context, t *tab, format string, quality int, clip *screenshotClip, fullPage bool) ([]byte, int, int, bool, error) {
	params := map[string]any{
		"format":                format,
		"fromSurface":           true,
		"captureBeyondViewport": fullPage,
	}
	if format == "jpeg" {
		if quality <= 0 {
			quality = 85
		}
		if quality > 100 {
			quality = 100
		}
		params["quality"] = quality
	}
	truncated := false
	if fullPage {
		var metrics struct {
			CSSContentSize struct {
				Width  float64 `json:"width"`
				Height float64 `json:"height"`
			} `json:"cssContentSize"`
			ContentSize struct {
				Width  float64 `json:"width"`
				Height float64 `json:"height"`
			} `json:"contentSize"`
		}
		if err := m.tabCall(ctx, t, "Page.getLayoutMetrics", nil, &metrics); err != nil {
			return nil, 0, 0, false, err
		}
		width := metrics.CSSContentSize.Width
		height := metrics.CSSContentSize.Height
		if width <= 0 || height <= 0 {
			width = metrics.ContentSize.Width
			height = metrics.ContentSize.Height
		}
		if width < 1 {
			width = 1
		}
		if height < 1 {
			height = 1
		}
		const maxDimension = 12000.0
		const maxPixels = 48_000_000.0
		if width > maxDimension {
			width = maxDimension
			truncated = true
		}
		if height > maxDimension {
			height = maxDimension
			truncated = true
		}
		if width*height > maxPixels {
			scale := maxPixels / (width * height)
			width = float64(int(width * scale))
			height = float64(int(height * scale))
			if width < 1 {
				width = 1
			}
			if height < 1 {
				height = 1
			}
			truncated = true
		}
		clip = &screenshotClip{X: 0, Y: 0, Width: width, Height: height, Scale: 1}
	}
	if clip != nil {
		scale := clip.Scale
		if scale <= 0 {
			scale = 1
		}
		params["clip"] = map[string]any{
			"x": clip.X, "y": clip.Y, "width": maxFloat(clip.Width, 1), "height": maxFloat(clip.Height, 1), "scale": scale,
		}
	}
	captureCtx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	var result struct {
		Data string `json:"data"`
	}
	if err := m.tabCall(captureCtx, t, "Page.captureScreenshot", params, &result); err != nil {
		return nil, 0, 0, false, err
	}
	if strings.TrimSpace(result.Data) == "" {
		return nil, 0, 0, false, errors.New("browser returned an empty screenshot")
	}
	data, err := base64.StdEncoding.DecodeString(result.Data)
	if err != nil {
		return nil, 0, 0, false, fmt.Errorf("decode screenshot: %w", err)
	}
	if len(data) > 64<<20 {
		return nil, 0, 0, false, errors.New("screenshot is too large (limit 64 MB)")
	}
	width, height := 0, 0
	if cfg, _, derr := image.DecodeConfig(bytes.NewReader(data)); derr == nil {
		width, height = cfg.Width, cfg.Height
	}
	return data, width, height, truncated, nil
}

func maxFloat(value, minimum float64) float64 {
	if value < minimum {
		return minimum
	}
	return value
}

func (m *Manager) saveScreenshot(ctx context.Context, t *tab, args map[string]any, opts ToolOptions, clip *screenshotClip, fullPage bool) (*screenshotOutcome, error) {
	rawFormat := argString(args, "format")
	rawPath := firstNonEmpty(argString(args, "path"), argString(args, "filename"))
	if rawFormat == "" && rawPath != "" {
		ext := strings.ToLower(strings.TrimPrefix(filepath.Ext(rawPath), "."))
		if ext == "jpg" || ext == "jpeg" {
			rawFormat = "jpeg"
		} else if ext == "png" {
			rawFormat = "png"
		}
	}
	format, ext, err := normalizeImageFormat(rawFormat)
	if err != nil {
		return nil, err
	}
	quality := argInt(args, "quality", 85, 1, 100)
	absPath, relPath, inline, err := resolveScreenshotPath(ctx, rawPath, format, ext, opts, m)
	if err != nil {
		return nil, err
	}
	data, width, height, truncated, err := m.captureScreenshot(ctx, t, format, quality, clip, fullPage)
	if err != nil {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Dir(absPath), 0o755); err != nil {
		return nil, fmt.Errorf("create screenshot directory: %w", err)
	}
	if err := os.WriteFile(absPath, data, 0o644); err != nil {
		return nil, fmt.Errorf("write screenshot: %w", err)
	}
	brief := m.safeBrief(ctx, t)
	out := &screenshotOutcome{
		Path:         absPath,
		AbsPath:      absPath,
		MarkerPath:   relPath,
		Inline:       inline && relPath != "",
		Format:       format,
		Width:        width,
		Height:       height,
		Bytes:        len(data),
		Truncated:    truncated,
		FullPage:     fullPage,
		URL:          redactSecrets(brief.URL),
		Title:        redactSecrets(brief.Title),
		TabID:        t.id,
		CapturedAtMS: time.Now().UnixMilli(),
	}
	if inline && relPath != "" {
		out.Path = relPath
	}
	return out, nil
}

func screenshotOutput(m *Manager, outcome *screenshotOutcome, extra map[string]any) string {
	payload := map[string]any{
		"saved":      true,
		"path":       outcome.Path,
		"format":     outcome.Format,
		"width":      outcome.Width,
		"height":     outcome.Height,
		"bytes":      outcome.Bytes,
		"fullPage":   outcome.FullPage,
		"url":        outcome.URL,
		"title":      outcome.Title,
		"tabId":      outcome.TabID,
		"capturedAt": outcome.CapturedAtMS,
		"inline":     outcome.Inline,
	}
	if !outcome.Inline {
		payload["absolutePath"] = outcome.AbsPath
		payload["note"] = "Screenshot saved outside the project, so it cannot be rendered inline in chat."
	}
	if outcome.Truncated {
		payload["truncated"] = true
		payload["note"] = "The full page was very large; capture dimensions were reduced."
	}
	for key, value := range extra {
		if value != nil {
			payload[key] = value
		}
	}
	data, _ := json.Marshal(payload)
	text := string(data)
	if outcome.Inline && outcome.MarkerPath != "" {
		marker := media.Marker{
			Type:    "image",
			Path:    outcome.MarkerPath,
			Title:   outcome.Title,
			Alt:     "Screenshot of " + firstNonEmpty(outcome.Title, outcome.URL, "page"),
			Caption: fmt.Sprintf("%dx%d · %s", outcome.Width, outcome.Height, outcome.Format),
		}
		return media.WithMarkers(text, marker)
	}
	return text
}

func (m *Manager) toolScreenshot(ctx context.Context, args map[string]any, opts ToolOptions) (any, error) {
	t, err := m.tabForArgs(ctx, args)
	if err != nil {
		return nil, err
	}
	fullPage := argBool(args, "full_page", false)
	if argBool(args, "fullpage", false) {
		fullPage = true
	}
	outcome, err := m.saveScreenshot(ctx, t, args, opts, nil, fullPage)
	if err != nil {
		return nil, err
	}
	return screenshotOutput(m, outcome, nil), nil
}

func (m *Manager) toolScreenshotElement(ctx context.Context, args map[string]any, opts ToolOptions) (any, error) {
	t, err := m.tabForArgs(ctx, args)
	if err != nil {
		return nil, err
	}
	spec := targetSpec(args)
	if len(spec) == 0 {
		return nil, errors.New("provide selector, text, role/name, or x/y coordinates for the element screenshot")
	}
	info, err := m.resolveTarget(ctx, t, spec)
	if err != nil {
		return nil, err
	}
	if meta := info.Meta; meta != nil {
		if visible, ok := meta["visible"].(bool); ok && !visible {
			return nil, errors.New("element is not visible")
		}
	}
	rect := info.Rect
	rx := toFloat(rect["x"])
	ry := toFloat(rect["y"])
	rw := toFloat(rect["width"])
	rh := toFloat(rect["height"])
	if rw < 1 || rh < 1 {
		return nil, errors.New("element has no visible area to capture")
	}
	vw := float64(info.Viewport.Width)
	vh := float64(info.Viewport.Height)
	clipped := false
	if rx < 0 {
		rw += rx
		rx = 0
		clipped = true
	}
	if ry < 0 {
		rh += ry
		ry = 0
		clipped = true
	}
	if vw > 0 && rx+rw > vw {
		rw = vw - rx
		clipped = true
	}
	if vh > 0 && ry+rh > vh {
		rh = vh - ry
		clipped = true
	}
	if rw < 1 || rh < 1 {
		return nil, errors.New("element is outside the visible viewport")
	}
	clip := &screenshotClip{X: rx, Y: ry, Width: rw, Height: rh, Scale: 1}
	outcome, err := m.saveScreenshot(ctx, t, args, opts, clip, false)
	if err != nil {
		return nil, err
	}
	extra := map[string]any{
		"element": info.Meta,
		"clip": map[string]any{
			"x": rx, "y": ry, "width": rw, "height": rh,
		},
	}
	if clipped {
		extra["clippedToViewport"] = true
	}
	return screenshotOutput(m, outcome, extra), nil
}

func visionModelLabel(v media.VisionModel) string {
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

func requireVisionModel(v media.VisionModel) error {
	if !v.Vision {
		return fmt.Errorf(
			"the current model %s does not have vision (image input) enabled. Switch to a vision-capable model, or edit the model in Settings → Providers and enable Vision, then retry. No visual details were guessed.",
			visionModelLabel(v),
		)
	}
	if v.Caller == nil {
		return errors.New("vision analysis is unavailable because this run has no model connection")
	}
	return nil
}

func screenshotDataURL(data []byte, format string, maxDim int) (string, int, int, error) {
	if maxDim <= 0 {
		maxDim = 1600
	}
	if maxDim < 256 {
		maxDim = 256
	}
	if maxDim > 4096 {
		maxDim = 4096
	}
	cfg, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return "", 0, 0, fmt.Errorf("decode screenshot image: %w", err)
	}
	const payloadLimit = 5 << 20
	if cfg.Width <= maxDim && cfg.Height <= maxDim && len(data) <= payloadLimit {
		mime := "image/png"
		if format == "jpeg" {
			mime = "image/jpeg"
		}
		return "data:" + mime + ";base64," + base64.StdEncoding.EncodeToString(data), cfg.Width, cfg.Height, nil
	}
	img, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return "", 0, 0, fmt.Errorf("decode screenshot image: %w", err)
	}
	bounds := img.Bounds()
	width, height := bounds.Dx(), bounds.Dy()
	if width <= 0 || height <= 0 {
		return "", 0, 0, errors.New("screenshot has invalid dimensions")
	}
	scale := 1.0
	if width > maxDim {
		scale = float64(maxDim) / float64(width)
	}
	if height > maxDim && float64(height)*scale > float64(maxDim) {
		scale = float64(maxDim) / float64(height)
	}
	outWidth := int(float64(width) * scale)
	outHeight := int(float64(height) * scale)
	if outWidth < 1 {
		outWidth = 1
	}
	if outHeight < 1 {
		outHeight = 1
	}
	dst := image.NewRGBA(image.Rect(0, 0, outWidth, outHeight))
	xdraw.ApproxBiLinear.Scale(dst, dst.Bounds(), img, bounds, xdraw.Over, nil)
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, dst, &jpeg.Options{Quality: 88}); err != nil {
		return "", 0, 0, err
	}
	return "data:image/jpeg;base64," + base64.StdEncoding.EncodeToString(buf.Bytes()), outWidth, outHeight, nil
}

func (m *Manager) toolAnalyzeScreenshot(ctx context.Context, args map[string]any, opts ToolOptions) (any, error) {
	if err := requireVisionModel(opts.Vision); err != nil {
		return nil, err
	}
	t, err := m.tabForArgs(ctx, args)
	if err != nil {
		return nil, err
	}
	detail := strings.ToLower(strings.TrimSpace(argString(args, "detail")))
	if detail != "" && detail != "low" && detail != "high" && detail != "auto" {
		return nil, errors.New("detail must be one of: low, high, auto")
	}
	maxDim := argInt(args, "max_dim", 1600, 256, 4096)
	prompt := firstNonEmpty(argRawString(args, "prompt"), argRawString(args, "question"), argRawString(args, "focus"))
	if strings.TrimSpace(prompt) == "" {
		prompt = "Describe this browser screenshot in detail: the page layout, key content, visible text, controls, alerts, and anything that matters for understanding or operating the page. Only state what is visibly present."
	}

	var clip *screenshotClip
	fullPage := argBool(args, "full_page", false)
	targetLabel := "viewport"
	elementMeta := map[string]any(nil)
	if spec := targetSpec(args); len(spec) > 0 && (spec["selector"] != nil || spec["text"] != nil || spec["role"] != nil || spec["label"] != nil || spec["x"] != nil) {
		info, rerr := m.resolveTarget(ctx, t, spec)
		if rerr != nil {
			return nil, rerr
		}
		elementMeta = info.Meta
		clip = &screenshotClip{
			X:      toFloat(info.Rect["x"]),
			Y:      toFloat(info.Rect["y"]),
			Width:  toFloat(info.Rect["width"]),
			Height: toFloat(info.Rect["height"]),
			Scale:  1,
		}
		if clip.X < 0 {
			clip.Width += clip.X
			clip.X = 0
		}
		if clip.Y < 0 {
			clip.Height += clip.Y
			clip.Y = 0
		}
		if clip.Width < 1 || clip.Height < 1 {
			return nil, errors.New("element has no visible area to capture")
		}
		fullPage = false
		targetLabel = "element"
	}
	if targetLabel == "viewport" && fullPage {
		targetLabel = "full page"
	}
	// Analyze accepts a path argument as the output destination only; when the
	// caller supplies an existing project image they can use analyze_image.
	storedArgs := map[string]any{}
	for _, key := range []string{"path", "filename", "format", "quality"} {
		if value, ok := args[key]; ok {
			storedArgs[key] = value
		}
	}
	outcome, err := m.saveScreenshot(ctx, t, storedArgs, opts, clip, fullPage)
	if err != nil {
		return nil, err
	}
	text, err := screenshotVisionAnalysis(ctx, outcome, targetLabel, prompt, detail, maxDim, opts.Vision)
	if err != nil {
		return nil, err
	}
	if elementMeta != nil {
		text = fmt.Sprintf("%s\nElement: %s", text, describeTarget(elementMeta))
	}
	marker := media.Marker{
		Type:    "image",
		Path:    outcome.MarkerPath,
		Title:   outcome.Title,
		Alt:     "Screenshot of " + firstNonEmpty(outcome.Title, outcome.URL, "page"),
		Caption: fmt.Sprintf("%dx%d · %s", outcome.Width, outcome.Height, outcome.Format),
	}
	if outcome.Inline && outcome.MarkerPath != "" {
		return media.WithMarkers(text, marker), nil
	}
	return text + "\n\nNote: the screenshot was saved outside the project, so it is not rendered inline.", nil
}

// screenshotVisionAnalysis sends a saved screenshot to the vision model and
// returns the formatted analysis text (without the inline media marker).
func screenshotVisionAnalysis(ctx context.Context, outcome *screenshotOutcome, targetLabel, prompt, detail string, maxDim int, vision media.VisionModel) (string, error) {
	if err := requireVisionModel(vision); err != nil {
		return "", err
	}
	data, err := os.ReadFile(outcome.AbsPath)
	if err != nil {
		return "", fmt.Errorf("read saved screenshot: %w", err)
	}
	dataURL, sentWidth, sentHeight, err := screenshotDataURL(data, outcome.Format, maxDim)
	if err != nil {
		return "", err
	}
	imageURL := map[string]any{"url": dataURL}
	if detail != "" {
		imageURL["detail"] = detail
	}
	system := "You are a precise multimodal vision analyst. Inspect the supplied browser screenshot carefully and answer only from what is actually visible. If something is unclear or unreadable, say so instead of guessing. Do not invent objects, text, people or details."
	header := fmt.Sprintf("Browser screenshot (%s) of %q at %s\nSaved file: %s (%dx%d)\n\n%s", targetLabel, firstNonEmpty(outcome.Title, "untitled page"), outcome.URL, outcome.Path, sentWidth, sentHeight, prompt)
	content := []map[string]any{
		{"type": "text", "text": header},
		{"type": "image_url", "image_url": imageURL},
	}
	analysisCtx, cancel := context.WithTimeout(ctx, 120*time.Second)
	defer cancel()
	analysis, err := vision.Caller(analysisCtx, system, content)
	if err != nil {
		return "", fmt.Errorf("screenshot analysis failed with %s: %w", visionModelLabel(vision), err)
	}
	analysis = strings.TrimSpace(analysis)
	if analysis == "" {
		return "", errors.New("vision model returned an empty analysis")
	}
	return fmt.Sprintf("Screenshot analysis\nFile: %s\nPage: %s\nURL: %s\nModel: %s\n\n%s",
		outcome.Path, firstNonEmpty(outcome.Title, "untitled page"), outcome.URL, visionModelLabel(vision), analysis), nil
}
