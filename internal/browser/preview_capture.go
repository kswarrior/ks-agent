package browser

import (
	"context"
	"errors"
	"fmt"
	"net/url"
	"path/filepath"
	"strings"
	"time"

	"ks-agent/internal/media"
)

// PreviewCaptureOptions describes a preview screenshot capture request.
type PreviewCaptureOptions struct {
	// URL is the http(s) preview page to capture.
	URL string
	// Device selects a viewport preset: phone, tablet, desktop or custom.
	Device string
	// Width/Height override the preset dimensions (custom requires both).
	Width  int
	Height int
	// Scale is the device scale factor (0.25-4). Default 1.
	Scale float64
	// Mobile enables touch/mobile emulation. Defaults to true for the phone
	// and tablet presets, false otherwise.
	Mobile *bool
	// FullPage captures the full scrollable page.
	FullPage bool
	// Format is "png" (default) or "jpeg".
	Format string
	// Quality is the JPEG quality (1-100). Default 85.
	Quality int
	// Path is an optional project-relative output path (.png/.jpg).
	Path string
	// TimeoutMS bounds the page load wait. Default 60000.
	TimeoutMS int
	// Analyze sends the capture to the vision model.
	Analyze bool
	// Prompt is the analysis instruction used when Analyze is true.
	Prompt string
	// Detail is the vision detail level (low/high/auto).
	Detail string
	// MaxDim is the maximum dimension sent to the model. Default 1600.
	MaxDim int
}

// previewDevicePresets mirrors the device presets of the web preview window.
var previewDevicePresets = map[string]Viewport{
	"phone":   {Width: 390, Height: 844, DeviceScaleFactor: 1},
	"tablet":  {Width: 768, Height: 1024, DeviceScaleFactor: 1},
	"desktop": {Width: 1440, Height: 900, DeviceScaleFactor: 1},
}

// resolvePreviewViewport maps capture options to a concrete viewport. It
// accepts the phone/tablet/desktop/custom presets (plus common aliases), lets
// explicit width/height override the preset dimensions and validates the
// resulting values.
func resolvePreviewViewport(device string, width, height int, scale float64, mobile *bool) (Viewport, string, error) {
	name := strings.ToLower(strings.TrimSpace(device))
	switch name {
	case "mobile":
		name = "phone"
	case "ipad":
		name = "tablet"
	case "laptop":
		name = "desktop"
	case "":
		if width > 0 || height > 0 {
			name = "custom"
		} else {
			name = "desktop"
		}
	}
	var viewport Viewport
	switch name {
	case "phone", "tablet", "desktop":
		viewport = previewDevicePresets[name]
	case "custom":
		// Dimensions come from width/height below.
	default:
		return Viewport{}, "", fmt.Errorf("unknown device %q (use phone, tablet, desktop or custom)", device)
	}
	if width > 0 {
		viewport.Width = width
	}
	if height > 0 {
		viewport.Height = height
	}
	if viewport.Width <= 0 || viewport.Height <= 0 {
		return Viewport{}, "", errors.New("custom device requires width and height")
	}
	if viewport.Width < 200 || viewport.Width > 3840 || viewport.Height < 200 || viewport.Height > 2160 {
		return Viewport{}, "", errors.New("viewport width must be 200-3840 and height must be 200-2160")
	}
	if scale <= 0 {
		scale = viewport.DeviceScaleFactor
	}
	if scale <= 0 {
		scale = 1
	}
	if scale < 0.25 || scale > 4 {
		return Viewport{}, "", errors.New("device scale factor must be between 0.25 and 4")
	}
	viewport.DeviceScaleFactor = scale
	useMobile := name == "phone" || name == "tablet"
	if mobile != nil {
		useMobile = *mobile
	}
	viewport.Mobile = useMobile
	return viewport, name, nil
}

// normalizePreviewURL validates a preview capture target: only absolute
// http(s) URLs with a host are allowed.
func normalizePreviewURL(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", errors.New("preview URL is required")
	}
	parsed, err := url.Parse(raw)
	if err != nil {
		return "", fmt.Errorf("invalid preview URL %q: %v", raw, err)
	}
	if parsed.Scheme != "http" && parsed.Scheme != "https" {
		return "", fmt.Errorf("unsupported preview URL %q (only http and https preview URLs are allowed)", raw)
	}
	if strings.TrimSpace(parsed.Host) == "" {
		return "", fmt.Errorf("invalid preview URL %q: missing host", raw)
	}
	return parsed.String(), nil
}

// CapturePreview opens the preview URL in a dedicated tab at the requested
// device viewport, captures it and saves it under the project media folder.
// With Analyze the capture is additionally described by the vision model. The
// temporary tab is always closed afterwards and the user's own tabs and the
// global browser viewport are not modified.
func (m *Manager) CapturePreview(ctx context.Context, opts PreviewCaptureOptions, toolOpts ToolOptions) (any, error) {
	if m.cfg != nil && !m.cfg.BrowserEnabled {
		return nil, errors.New("browser tools are disabled on this server (KS_BROWSER_ENABLED=false); preview screenshots need the bundled Chromium")
	}
	target, err := normalizePreviewURL(opts.URL)
	if err != nil {
		return nil, err
	}
	viewport, device, err := resolvePreviewViewport(opts.Device, opts.Width, opts.Height, opts.Scale, opts.Mobile)
	if err != nil {
		return nil, err
	}
	format, ext, err := normalizeImageFormat(opts.Format)
	if err != nil {
		return nil, err
	}
	detail := strings.ToLower(strings.TrimSpace(opts.Detail))
	if detail != "" && detail != "low" && detail != "high" && detail != "auto" {
		return nil, errors.New("detail must be one of: low, high, auto")
	}
	prompt := strings.TrimSpace(opts.Prompt)
	if prompt == "" {
		prompt = "Describe this project preview screenshot in detail: the page layout, key content, visible text, controls and anything that matters for understanding or operating the page. Only state what is visibly present."
	}
	maxDim := opts.MaxDim
	if maxDim <= 0 {
		maxDim = 1600
	}
	if opts.Analyze {
		// Fail before launching the browser when the model cannot analyze.
		if err := requireVisionModel(toolOpts.Vision); err != nil {
			return nil, err
		}
	}
	if err := m.ensureStarted(ctx); err != nil {
		return nil, err
	}
	m.touch()
	t, err := m.createTabLocked(ctx, "about:blank", false, false)
	if err != nil {
		return nil, err
	}
	defer func() { _ = m.closeTabLocked(ctx, t) }()
	if err := m.tabCall(ctx, t, "Emulation.setDeviceMetricsOverride", viewportParams(viewport), nil); err != nil {
		return nil, fmt.Errorf("apply preview viewport: %w", err)
	}
	if viewport.Mobile {
		_ = m.tabCall(ctx, t, "Emulation.setTouchEmulationEnabled", map[string]any{"enabled": true, "maxTouchPoints": 5}, nil)
	}
	timeoutArgs := map[string]any{}
	if opts.TimeoutMS > 0 {
		timeoutArgs["timeout_ms"] = opts.TimeoutMS
	}
	timeout := normalizeTimeout(timeoutArgs, "timeout_ms", 60000, 180000)
	if _, err := m.navigateTo(ctx, t, target, "load", timeout); err != nil {
		return nil, fmt.Errorf("cannot open the preview at %s: %w", target, err)
	}
	// Give dev-server rendering (fonts, hydration, images) a brief moment.
	_ = sleepCtx(ctx, 350*time.Millisecond)
	shotPath := strings.TrimSpace(opts.Path)
	if shotPath == "" {
		shotPath = filepath.ToSlash(filepath.Join(".ks-agent", "media", fmt.Sprintf("preview-screenshot-%d.%s", time.Now().UnixNano(), ext)))
	}
	shotArgs := map[string]any{"path": shotPath, "format": format}
	if opts.Quality > 0 {
		shotArgs["quality"] = opts.Quality
	}
	outcome, err := m.saveScreenshot(ctx, t, shotArgs, toolOpts, nil, opts.FullPage)
	if err != nil {
		return nil, err
	}
	deviceLabel := fmt.Sprintf("%s %dx%d", device, viewport.Width, viewport.Height)
	if opts.Analyze {
		text, err := screenshotVisionAnalysis(ctx, outcome, "preview capture ("+deviceLabel+")", prompt, detail, maxDim, toolOpts.Vision)
		if err != nil {
			return nil, err
		}
		marker := media.Marker{
			Type:    "image",
			Path:    outcome.MarkerPath,
			Title:   firstNonEmpty(outcome.Title, "Preview capture"),
			Alt:     "Preview screenshot of " + firstNonEmpty(outcome.Title, outcome.URL, "preview"),
			Caption: fmt.Sprintf("%dx%d · %s · %s", outcome.Width, outcome.Height, deviceLabel, outcome.Format),
		}
		if outcome.Inline && outcome.MarkerPath != "" {
			return media.WithMarkers(text, marker), nil
		}
		return text + "\n\nNote: the screenshot was saved outside the project, so it is not rendered inline.", nil
	}
	extra := map[string]any{
		"device": device,
		"viewport": map[string]any{
			"width":             viewport.Width,
			"height":            viewport.Height,
			"deviceScaleFactor": viewport.DeviceScaleFactor,
			"mobile":            viewport.Mobile,
		},
	}
	return screenshotOutput(m, outcome, extra), nil
}
