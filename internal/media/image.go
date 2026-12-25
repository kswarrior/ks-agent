package media

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"math"
	"os"
	"sort"
	"strings"
)

// Register additional decoders supported by golang.org/x/image.
import (
	_ "golang.org/x/image/bmp"
	_ "golang.org/x/image/tiff"
	_ "golang.org/x/image/webp"
)

type colorShare struct {
	Hex     string
	Percent float64
}

type imageDetails struct {
	Path               string
	Format             string
	Width              int
	Height             int
	DisplayWidth       int
	DisplayHeight      int
	FileSize           int64
	Orientation        int
	ColorModel         string
	HasAlpha           bool
	TransparentPercent float64
	AvgLuminance       float64
	Dominant           []colorShare
	Animated           bool
	GIF                *gifDetails
}

func checkImageDimensions(width, height int) error {
	if width <= 0 || height <= 0 {
		return errors.New("image has invalid dimensions")
	}
	if width > maxDecodeDimension || height > maxDecodeDimension || int64(width)*int64(height) > maxDecodePixels {
		return fmt.Errorf("image is too large to process safely (%dx%d, limit %d MP and %d px per side)", width, height, maxDecodePixels/1_000_000, maxDecodeDimension)
	}
	return nil
}

func imageConfig(full string) (string, image.Config, error) {
	file, err := os.Open(full)
	if err != nil {
		return "", image.Config{}, err
	}
	defer file.Close()
	config, format, err := image.DecodeConfig(file)
	if err != nil {
		return "", image.Config{}, fmt.Errorf("unsupported or invalid image format: %v", err)
	}
	if err := checkImageDimensions(config.Width, config.Height); err != nil {
		return format, config, err
	}
	return format, config, nil
}

func decodeStaticImage(full string) (image.Image, string, int, error) {
	info, err := os.Stat(full)
	if err != nil {
		return nil, "", 0, err
	}
	if info.Size() > maxImageBytes {
		return nil, "", 0, fmt.Errorf("image is too large (%s; limit %s)", formatBytes(info.Size()), formatBytes(maxImageBytes))
	}
	format, _, err := imageConfig(full)
	if err != nil {
		return nil, "", 0, err
	}
	file, err := os.Open(full)
	if err != nil {
		return nil, "", 0, err
	}
	defer file.Close()
	img, decodedFormat, err := image.Decode(file)
	if err != nil {
		return nil, "", 0, fmt.Errorf("cannot decode image: %v", err)
	}
	if decodedFormat == "" {
		decodedFormat = format
	}
	orientation := 1
	if decodedFormat == "jpeg" || strings.EqualFold(decodedFormat, "jpg") {
		if data, readErr := os.ReadFile(full); readErr == nil {
			if parsed := parseJPEGOrientation(data); parsed >= 1 && parsed <= 8 {
				orientation = parsed
			}
		}
	}
	if orientation >= 2 && orientation <= 8 {
		img = applyOrientation(img, orientation)
	}
	return img, decodedFormat, orientation, nil
}

func inspectImage(root, rel string) (*imageDetails, error) {
	full, cleanRel, info, err := resolveProjectFile(root, rel)
	if err != nil {
		return nil, err
	}
	if info.Size() > maxImageBytes {
		return nil, fmt.Errorf("image is too large (%s; limit %s)", formatBytes(info.Size()), formatBytes(maxImageBytes))
	}
	format, config, err := imageConfig(full)
	if err != nil {
		return nil, err
	}
	details := &imageDetails{
		Path: cleanRel, Format: format, Width: config.Width, Height: config.Height,
		DisplayWidth: config.Width, DisplayHeight: config.Height,
		FileSize: info.Size(), Orientation: 1,
	}
	if format == "gif" {
		gifInfo, err := decodeGIFDetails(full)
		if err != nil {
			return nil, err
		}
		details.GIF = gifInfo
		details.Animated = gifInfo.Animated
	}
	var img image.Image
	if format == "gif" {
		if data, err := os.ReadFile(full); err == nil {
			if decoded, decodeErr := decodeGIFBytes(data); decodeErr == nil && len(decoded.Image) > 0 {
				img = decoded.Image[0]
			}
		}
	} else {
		decoded, decodedFormat, orientation, err := decodeStaticImage(full)
		if err != nil {
			return nil, err
		}
		img = decoded
		if decodedFormat != "" {
			details.Format = decodedFormat
		}
		details.Orientation = orientation
	}
	if details.Orientation >= 5 {
		details.DisplayWidth, details.DisplayHeight = details.Height, details.Width
	}
	if img != nil {
		applyImageStats(details, img)
	}
	return details, nil
}

func applyImageStats(details *imageDetails, img image.Image) {
	bounds := img.Bounds()
	width, height := bounds.Dx(), bounds.Dy()
	if width <= 0 || height <= 0 {
		return
	}
	details.ColorModel = fmt.Sprintf("%T", img.ColorModel())
	step := 1
	if width*height > 40_000 {
		step = int(math.Ceil(math.Sqrt(float64(width*height) / 40_000)))
	}
	if step < 1 {
		step = 1
	}
	type bucket struct {
		r, g, b, count int64
	}
	buckets := map[int]*bucket{}
	var total, transparent, opaque int64
	var luminance float64
	for y := 0; y < height; y += step {
		for x := 0; x < width; x += step {
			r, g, b, a := img.At(bounds.Min.X+x, bounds.Min.Y+y).RGBA()
			alpha := a >> 8
			total++
			if alpha < 255 {
				transparent++
				if alpha < 16 {
					continue
				}
			}
			opaque++
			r8, g8, b8 := int(r>>8), int(g>>8), int(b>>8)
			luminance += (0.2126*float64(r8) + 0.7152*float64(g8) + 0.0722*float64(b8)) / 255
			key := ((r8 >> 4) << 8) | ((g8 >> 4) << 4) | (b8 >> 4)
			entry := buckets[key]
			if entry == nil {
				entry = &bucket{}
				buckets[key] = entry
			}
			entry.r += int64(r8)
			entry.g += int64(g8)
			entry.b += int64(b8)
			entry.count++
		}
	}
	if total > 0 {
		details.TransparentPercent = float64(transparent) * 100 / float64(total)
		details.HasAlpha = transparent > 0
	}
	if opaque > 0 {
		details.AvgLuminance = luminance / float64(opaque) * 100
	}
	type ranked struct {
		r, g, b, count int64
	}
	list := make([]ranked, 0, len(buckets))
	for _, entry := range buckets {
		list = append(list, ranked{r: entry.r / entry.count, g: entry.g / entry.count, b: entry.b / entry.count, count: entry.count})
	}
	sort.Slice(list, func(i, j int) bool {
		if list[i].count == list[j].count {
			return list[i].r+list[i].g+list[i].b > list[j].r+list[j].g+list[j].b
		}
		return list[i].count > list[j].count
	})
	if len(list) > 5 {
		list = list[:5]
	}
	for _, entry := range list {
		details.Dominant = append(details.Dominant, colorShare{
			Hex:     fmt.Sprintf("#%02x%02x%02x", entry.r, entry.g, entry.b),
			Percent: float64(entry.count) * 100 / float64(opaque),
		})
	}
}

func formatImageDetails(details *imageDetails) string {
	lines := []string{
		"Image: " + details.Path,
		"Format: " + details.Format,
		fmt.Sprintf("Dimensions: %dx%d", details.Width, details.Height),
	}
	if details.DisplayWidth != details.Width || details.DisplayHeight != details.Height {
		lines = append(lines, fmt.Sprintf("Display dimensions (after EXIF orientation): %dx%d", details.DisplayWidth, details.DisplayHeight))
	}
	orientationText := "normal"
	switch details.Orientation {
	case 2:
		orientationText = "mirrored horizontally"
	case 3:
		orientationText = "rotated 180°"
	case 4:
		orientationText = "mirrored vertically"
	case 5:
		orientationText = "transposed"
	case 6:
		orientationText = "rotated 90° clockwise"
	case 7:
		orientationText = "transversed"
	case 8:
		orientationText = "rotated 90° counter-clockwise"
	}
	lines = append(lines,
		fmt.Sprintf("EXIF orientation: %d (%s)", details.Orientation, orientationText),
		"File size: "+formatBytes(details.FileSize),
	)
	if details.ColorModel != "" {
		lines = append(lines, "Color model: "+details.ColorModel)
	}
	if details.HasAlpha {
		lines = append(lines, fmt.Sprintf("Transparency: present (%.1f%% of sampled pixels fully transparent)", details.TransparentPercent))
	} else {
		lines = append(lines, "Transparency: none")
	}
	lines = append(lines, fmt.Sprintf("Average luminance: %.1f%%", details.AvgLuminance))
	if len(details.Dominant) > 0 {
		parts := make([]string, 0, len(details.Dominant))
		for _, share := range details.Dominant {
			parts = append(parts, fmt.Sprintf("%s (%.1f%%)", share.Hex, share.Percent))
		}
		lines = append(lines, "Dominant colors (sampled): "+strings.Join(parts, ", "))
	}
	if details.GIF != nil {
		lines = append(lines, "", formatGIFDetails(details.GIF))
	}
	return strings.Join(lines, "\n")
}

func browserImageContentType(format string) (string, bool) {
	switch strings.ToLower(format) {
	case "png":
		return "image/png", true
	case "jpeg", "jpg":
		return "image/jpeg", true
	case "gif":
		return "image/gif", true
	case "webp":
		return "image/webp", true
	case "bmp":
		return "image/bmp", true
	default:
		return "", false
	}
}

func openImageTool(root string, args map[string]any) (string, error) {
	rel := stringArg(args, "path")
	display, err := boolArg(args, "display", true)
	if err != nil {
		return "", err
	}
	details, err := inspectImage(root, rel)
	if err != nil {
		return "", err
	}
	text := formatImageDetails(details)
	if !display {
		return text, nil
	}
	contentType, ok := browserImageContentType(details.Format)
	servedType, servedOK := ContentTypeForPath(details.Path)
	if !ok || !servedOK || servedType != contentType {
		return text + "\n\nInline display skipped: this image format cannot be displayed inline in a browser. Use preview_image to convert it to PNG/JPEG for display or analyze_image to inspect it with a vision model.", nil
	}
	markerType := "image"
	if details.Format == "gif" && details.Animated {
		markerType = "gif"
	}
	marker := Marker{
		Type:    markerType,
		Path:    details.Path,
		Alt:     filepathBase(details.Path),
		Caption: fmt.Sprintf("%dx%d · %s", details.DisplayWidth, details.DisplayHeight, details.Format),
	}
	return WithMarkers(text, marker), nil
}

func displayImageTool(root string, args map[string]any) (string, error) {
	full, cleanRel, _, err := resolveProjectFile(root, stringArg(args, "path"))
	if err != nil {
		return "", err
	}
	format, config, err := imageConfig(full)
	if err != nil {
		return "", err
	}
	switch format {
	case "png", "jpeg", "gif", "webp", "bmp":
	default:
		return "", fmt.Errorf("format %q cannot be displayed inline in a browser; convert it with preview_image first", format)
	}
	markerType := "image"
	if format == "gif" {
		markerType = "gif"
	}
	marker := Marker{
		Type:    markerType,
		Path:    cleanRel,
		Title:   stringArg(args, "title"),
		Alt:     stringArg(args, "alt"),
		Caption: stringArg(args, "caption"),
	}
	if marker.Alt == "" {
		marker.Alt = filepathBase(cleanRel)
	}
	return WithMarkers(fmt.Sprintf("Displayed %s in chat (%dx%d, %s).", cleanRel, config.Width, config.Height, format), marker), nil
}

// encodePreviewImage scales img to fit maxW x maxH and encodes it as a
// browser-displayable image. Images with transparency become PNG; everything
// else becomes JPEG. It returns the file extension, the encoded bytes and the
// scaled dimensions.
func encodePreviewImage(img image.Image, maxW, maxH, quality int) (string, []byte, int, int, error) {
	scaled := scaleToBounds(img, maxW, maxH)
	width, height := scaled.Bounds().Dx(), scaled.Bounds().Dy()
	var ext string
	var encoded bytes.Buffer
	if imageHasAlpha(scaled) {
		ext = "png"
		if err := png.Encode(&encoded, scaled); err != nil {
			return "", nil, 0, 0, fmt.Errorf("cannot encode preview: %w", err)
		}
	} else {
		ext = "jpg"
		if err := jpeg.Encode(&encoded, scaled, &jpeg.Options{Quality: quality}); err != nil {
			return "", nil, 0, 0, fmt.Errorf("cannot encode preview: %w", err)
		}
	}
	return ext, encoded.Bytes(), width, height, nil
}

// saveEncodedPreview writes an encoded preview under the project media folder
// and returns its project-relative path.
func saveEncodedPreview(root, cleanRel, ext string, data []byte) (string, error) {
	outFull, outRel, err := saveMediaFile(root, "preview", ext, cleanRel)
	if err != nil {
		return "", err
	}
	if err := os.WriteFile(outFull, data, 0o644); err != nil {
		return "", fmt.Errorf("cannot write preview: %w", err)
	}
	return outRel, nil
}

func previewImageTool(root string, args map[string]any) (string, error) {
	full, cleanRel, _, err := resolveProjectFile(root, stringArg(args, "path"))
	if err != nil {
		return "", err
	}
	maxWidth, err := intArg(args, "max_width", 1024, 64, 4096)
	if err != nil {
		return "", err
	}
	maxHeight, err := intArg(args, "max_height", 1024, 64, 4096)
	if err != nil {
		return "", err
	}
	quality, err := intArg(args, "quality", 85, 40, 95)
	if err != nil {
		return "", err
	}
	img, format, _, err := decodeStaticImage(full)
	if err != nil {
		return "", err
	}
	note := ""
	if format == "gif" {
		if details, err := decodeGIFDetails(full); err == nil && details.Animated {
			note = " (first frame of animated GIF; use gif_preview for a contact sheet or gif_extract_frames for frames)"
		}
	}
	ext, encoded, width, height, err := encodePreviewImage(img, maxWidth, maxHeight, quality)
	if err != nil {
		return "", err
	}
	outRel, err := saveEncodedPreview(root, cleanRel, ext, encoded)
	if err != nil {
		return "", err
	}
	marker := Marker{
		Type:    "image",
		Path:    outRel,
		Alt:     "Preview of " + filepathBase(cleanRel),
		Caption: fmt.Sprintf("Preview of %s (%dx%d)", cleanRel, width, height),
	}
	text := fmt.Sprintf(
		"Created image preview %s from %s.\nDimensions: %dx%d (source %dx%d)\nFile size: %s%s",
		outRel, cleanRel, width, height, img.Bounds().Dx(), img.Bounds().Dy(), formatBytes(int64(len(encoded))), note,
	)
	return WithMarkers(text, marker), nil
}

// analysisImageMarker returns the inline chat marker for a successfully
// analyzed image. Browser-displayable sources are referenced directly; other
// formats (for example TIFF) get a generated PNG/JPEG preview under
// .ks-agent/media so the analyzed image still renders inline in chat.
func analysisImageMarker(root, cleanRel, format string, img image.Image, width, height int) (Marker, error) {
	markerType := "image"
	if format == "gif" {
		markerType = "gif"
	}
	if contentType, ok := browserImageContentType(format); ok {
		if servedType, servedOK := ContentTypeForPath(cleanRel); servedOK && servedType == contentType {
			return Marker{
				Type:    markerType,
				Path:    cleanRel,
				Alt:     filepathBase(cleanRel),
				Caption: fmt.Sprintf("%dx%d · %s", width, height, format),
			}, nil
		}
	}
	ext, encoded, previewWidth, previewHeight, err := encodePreviewImage(img, 1600, 1600, 85)
	if err != nil {
		return Marker{}, err
	}
	outRel, err := saveEncodedPreview(root, cleanRel, ext, encoded)
	if err != nil {
		return Marker{}, err
	}
	return Marker{
		Type:    "image",
		Path:    outRel,
		Alt:     "Preview of " + filepathBase(cleanRel),
		Caption: fmt.Sprintf("Preview of %s (%dx%d · %s)", cleanRel, previewWidth, previewHeight, format),
	}, nil
}

func imageHasAlpha(img image.Image) bool {
	bounds := img.Bounds()
	step := 1
	if bounds.Dx()*bounds.Dy() > 40_000 {
		step = int(math.Ceil(math.Sqrt(float64(bounds.Dx()*bounds.Dy()) / 40_000)))
	}
	for y := bounds.Min.Y; y < bounds.Max.Y; y += step {
		for x := bounds.Min.X; x < bounds.Max.X; x += step {
			_, _, _, a := img.At(x, y).RGBA()
			if a < 0xffff {
				return true
			}
		}
	}
	return false
}

func analyzeImageTool(ctx context.Context, root string, args map[string]any, vision VisionModel, describe bool) (string, error) {
	if err := vision.requireVision(); err != nil {
		return "", err
	}
	rel := stringArg(args, "path")
	prompt := stringArg(args, "prompt")
	if describe && prompt == "" {
		prompt = "Describe this image in detail. Cover the main subject, setting, composition, colors, visible text, objects, people and any notable details. Only state what is visibly present."
	}
	if !describe && prompt == "" {
		return "", errors.New("prompt is required for analyze_image")
	}
	detail := strings.ToLower(stringArg(args, "detail"))
	if detail != "" && detail != "low" && detail != "high" && detail != "auto" {
		return "", errors.New("detail must be one of: low, high, auto")
	}
	full, cleanRel, info, err := resolveProjectFile(root, rel)
	if err != nil {
		return "", err
	}
	if info.Size() > maxImageBytes {
		return "", fmt.Errorf("image is too large (%s; limit %s)", formatBytes(info.Size()), formatBytes(maxImageBytes))
	}
	format, config, err := imageConfig(full)
	if err != nil {
		return "", err
	}
	maxDim, err := intArg(args, "max_dim", 1600, 256, 4096)
	if err != nil {
		return "", err
	}
	if format == "gif" {
		details, err := decodeGIFDetails(full)
		if err == nil && details.Animated {
			return analyzeGIFWithVision(ctx, cleanRel, full, details, prompt, detail, vision, 8, maxDim)
		}
	}
	img, format, _, err := decodeStaticImage(full)
	if err != nil {
		return "", err
	}
	dataURL, _, _, err := imageToDataURL(img, maxDim)
	if err != nil {
		return "", err
	}
	system := "You are a precise multimodal vision analyst. Inspect the supplied image carefully and answer only from what is actually visible. If something is unclear or unreadable, say so instead of guessing. Do not invent objects, text, people or details."
	content := []map[string]any{
		{"type": "text", "text": fmt.Sprintf("Image file: %s (%dx%d, %s)\n\n%s", cleanRel, config.Width, config.Height, format, prompt)},
		imageURLPart(dataURL, detail),
	}
	result, err := vision.Caller(ctx, system, content)
	if err != nil {
		return "", fmt.Errorf("%s failed with %s: %w", map[bool]string{true: "Image description", false: "Image analysis"}[describe], vision.label(), err)
	}
	result = strings.TrimSpace(result)
	title := "Image analysis"
	if describe {
		title = "Image description"
	}
	text := fmt.Sprintf("%s\nFile: %s\nModel: %s\n\n%s", title, cleanRel, vision.label(), result)
	// The analyzed image also renders inline in chat. Formats browsers cannot
	// display (for example TIFF) get a generated preview instead.
	marker, markerErr := analysisImageMarker(root, cleanRel, format, img, config.Width, config.Height)
	if markerErr != nil {
		return text + "\n\nInline display unavailable: " + markerErr.Error(), nil
	}
	return WithMarkers(text, marker), nil
}

func imageURLPart(dataURL, detail string) map[string]any {
	imageURL := map[string]any{"url": dataURL}
	if detail != "" {
		imageURL["detail"] = detail
	}
	return map[string]any{"type": "image_url", "image_url": imageURL}
}

func imageToDataURL(img image.Image, maxDim int) (string, int, int, error) {
	return encodeImageForModel(img, maxDim, 6<<20)
}

func encodeImageForModel(img image.Image, maxDim int, maxPayload int) (string, int, int, error) {
	if maxPayload < 128<<10 {
		maxPayload = 128 << 10
	}
	currentDim := maxDim
	for attempt := 0; attempt < 6; attempt++ {
		scaled := scaleToBounds(img, currentDim, currentDim)
		width, height := scaled.Bounds().Dx(), scaled.Bounds().Dy()
		hasAlpha := imageHasAlpha(scaled)
		var buffer bytes.Buffer
		mime := "image/jpeg"
		if hasAlpha {
			mime = "image/png"
			if err := png.Encode(&buffer, scaled); err != nil {
				return "", 0, 0, fmt.Errorf("cannot encode image for model input: %w", err)
			}
		} else {
			if err := jpeg.Encode(&buffer, scaled, &jpeg.Options{Quality: 85}); err != nil {
				return "", 0, 0, fmt.Errorf("cannot encode image for model input: %w", err)
			}
		}
		if buffer.Len() <= maxPayload {
			return "data:" + mime + ";base64," + base64.StdEncoding.EncodeToString(buffer.Bytes()), width, height, nil
		}
		nextDim := currentDim * 3 / 4
		if nextDim >= currentDim {
			nextDim = currentDim - 64
		}
		if nextDim < 256 {
			return "", 0, 0, errors.New("image is too large to send to the model even after resizing")
		}
		currentDim = nextDim
	}
	return "", 0, 0, errors.New("image is too large to send to the model")
}

// encodeFramesForModel encodes several frames with a shared payload budget and
// returns image_url content parts in order.
func encodeFramesForModel(frames []image.Image, maxDim int, detail string) ([]map[string]any, error) {
	if len(frames) == 0 {
		return nil, errors.New("no frames to analyze")
	}
	const totalRawBudget = 12 << 20
	perFrameBudget := totalRawBudget / len(frames)
	if perFrameBudget > 4<<20 {
		perFrameBudget = 4 << 20
	}
	if perFrameBudget < 256<<10 {
		perFrameBudget = 256 << 10
	}
	parts := make([]map[string]any, 0, len(frames))
	for _, frame := range frames {
		dataURL, _, _, err := encodeImageForModel(frame, maxDim, perFrameBudget)
		if err != nil {
			return nil, err
		}
		parts = append(parts, imageURLPart(dataURL, detail))
	}
	return parts, nil
}

func imageBytesToDataURL(data []byte, mime string) string {
	return "data:" + mime + ";base64," + base64.StdEncoding.EncodeToString(data)
}

func parseJPEGOrientation(data []byte) int {
	if len(data) < 4 || data[0] != 0xFF || data[1] != 0xD8 {
		return 1
	}
	index := 2
	for index+4 <= len(data) {
		if data[index] != 0xFF {
			break
		}
		for index < len(data) && data[index] == 0xFF {
			index++
		}
		if index >= len(data) {
			break
		}
		marker := data[index]
		index++
		if marker == 0xD9 || marker == 0xDA {
			break
		}
		if marker == 0x01 || (marker >= 0xD0 && marker <= 0xD7) {
			continue
		}
		if index+2 > len(data) {
			break
		}
		length := int(binary.BigEndian.Uint16(data[index : index+2]))
		if length < 2 || index+length > len(data) {
			break
		}
		segment := data[index+2 : index+length]
		index += length
		if marker == 0xE1 && len(segment) > 6 && string(segment[:6]) == "Exif\x00\x00" {
			if orientation := parseTIFFOrientation(segment[6:]); orientation >= 1 && orientation <= 8 {
				return orientation
			}
		}
	}
	return 1
}

func parseTIFFOrientation(tiff []byte) int {
	if len(tiff) < 8 {
		return 1
	}
	var order binary.ByteOrder
	switch string(tiff[:2]) {
	case "II":
		order = binary.LittleEndian
	case "MM":
		order = binary.BigEndian
	default:
		return 1
	}
	if order.Uint16(tiff[2:4]) != 42 {
		return 1
	}
	offset := int(order.Uint32(tiff[4:8]))
	if offset < 0 || offset+2 > len(tiff) {
		return 1
	}
	entries := int(order.Uint16(tiff[offset : offset+2]))
	offset += 2
	for i := 0; i < entries; i++ {
		entry := offset + i*12
		if entry+12 > len(tiff) {
			break
		}
		tag := order.Uint16(tiff[entry : entry+2])
		if tag == 0x0112 {
			typ := order.Uint16(tiff[entry+2 : entry+4])
			count := order.Uint32(tiff[entry+4 : entry+8])
			if typ == 3 && count >= 1 {
				orientation := int(order.Uint16(tiff[entry+8 : entry+10]))
				if orientation >= 1 && orientation <= 8 {
					return orientation
				}
			}
		}
	}
	return 1
}

func applyOrientation(img image.Image, orientation int) image.Image {
	if orientation < 2 || orientation > 8 {
		return img
	}
	src := toNRGBA(img)
	bounds := src.Bounds()
	width, height := bounds.Dx(), bounds.Dy()
	outWidth, outHeight := width, height
	if orientation >= 5 {
		outWidth, outHeight = height, width
	}
	dst := image.NewNRGBA(image.Rect(0, 0, outWidth, outHeight))
	for y := 0; y < height; y++ {
		for x := 0; x < width; x++ {
			var dx, dy int
			switch orientation {
			case 2:
				dx, dy = width-1-x, y
			case 3:
				dx, dy = width-1-x, height-1-y
			case 4:
				dx, dy = x, height-1-y
			case 5:
				dx, dy = y, x
			case 6:
				dx, dy = height-1-y, x
			case 7:
				dx, dy = height-1-y, width-1-x
			case 8:
				dx, dy = y, width-1-x
			}
			c := color.NRGBAModel.Convert(src.At(bounds.Min.X+x, bounds.Min.Y+y)).(color.NRGBA)
			dst.SetNRGBA(dx, dy, c)
		}
	}
	return dst
}

func filepathBase(path string) string {
	path = strings.ReplaceAll(path, "\\", "/")
	parts := strings.Split(path, "/")
	if len(parts) == 0 {
		return path
	}
	return parts[len(parts)-1]
}
