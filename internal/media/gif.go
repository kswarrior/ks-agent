package media

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/gif"
	"image/png"
	"os"
	"path/filepath"
	"strings"
)

const (
	maxGIFFrames      = 1500
	maxGIFTotalPixels = 96_000_000
	maxExtractFrames  = 24
)

type gifDetails struct {
	Path           string
	Width          int
	Height         int
	Frames         int
	DelayMS        []int
	Duration       float64
	LoopCount      int
	FileSize       int64
	Animated       bool
	GlobalColors   int
	MaxFrameColors int
	Transparency   bool
}

type gifScan struct {
	frames      int
	totalPixels int64
}

// scanGIFStructure validates block structure and bounds the amount of pixel
// memory a GIF may allocate before the standard library decodes every frame.
func scanGIFStructure(data []byte) (gifScan, error) {
	result := gifScan{}
	if len(data) < 13 {
		return result, errors.New("file is too small to be a GIF")
	}
	header := string(data[:6])
	if header != "GIF87a" && header != "GIF89a" {
		return result, errors.New("not a GIF file (missing GIF87a/GIF89a header)")
	}
	packed := data[10]
	pos := 13
	if packed&0x80 != 0 {
		pos += 3 * (1 << ((packed & 0x07) + 1))
	}
	if pos > len(data) {
		return result, errors.New("truncated GIF header")
	}
	for pos < len(data) {
		marker := data[pos]
		pos++
		switch marker {
		case 0x3B: // trailer
			return result, nil
		case 0x21: // extension
			if pos >= len(data) {
				return result, errors.New("truncated GIF extension")
			}
			pos++ // extension label
			next, err := skipGIFSubBlocks(data, pos)
			if err != nil {
				return result, err
			}
			pos = next
		case 0x2C: // image descriptor
			if pos+9 > len(data) {
				return result, errors.New("truncated GIF image descriptor")
			}
			width := int(binary.LittleEndian.Uint16(data[pos+4 : pos+6]))
			height := int(binary.LittleEndian.Uint16(data[pos+6 : pos+8]))
			framePacked := data[pos+8]
			pos += 9
			if framePacked&0x80 != 0 {
				pos += 3 * (1 << ((framePacked & 0x07) + 1))
			}
			if pos >= len(data) {
				return result, errors.New("truncated GIF image data")
			}
			pos++ // LZW minimum code size
			next, err := skipGIFSubBlocks(data, pos)
			if err != nil {
				return result, err
			}
			pos = next
			result.frames++
			result.totalPixels += int64(width) * int64(height)
			if result.frames > maxGIFFrames {
				return result, fmt.Errorf("GIF has too many frames (limit %d)", maxGIFFrames)
			}
			if result.totalPixels > maxGIFTotalPixels {
				return result, fmt.Errorf("GIF has too many total pixels across frames to decode safely (limit %d MP)", maxGIFTotalPixels/1_000_000)
			}
		default:
			// Some encoders leave padding bytes before the trailer. Stop scanning
			// and let image/gif decide whether the file is valid.
			return result, nil
		}
	}
	return result, nil
}

func skipGIFSubBlocks(data []byte, pos int) (int, error) {
	for {
		if pos >= len(data) {
			return 0, errors.New("truncated GIF data block")
		}
		size := int(data[pos])
		pos++
		if size == 0 {
			return pos, nil
		}
		if pos+size > len(data) {
			return 0, errors.New("truncated GIF data sub-block")
		}
		pos += size
	}
}

func decodeGIFBytes(data []byte) (*gif.GIF, error) {
	if len(data) > maxGIFFileBytes {
		return nil, fmt.Errorf("GIF is too large (%s; limit %s)", formatBytes(int64(len(data))), formatBytes(maxGIFFileBytes))
	}
	scan, err := scanGIFStructure(data)
	if err != nil {
		return nil, err
	}
	if scan.frames == 0 {
		return nil, errors.New("GIF contains no image frames")
	}
	if scan.frames > maxGIFFrames {
		return nil, fmt.Errorf("GIF has too many frames (%d; limit %d)", scan.frames, maxGIFFrames)
	}
	if scan.totalPixels > maxGIFTotalPixels {
		return nil, fmt.Errorf("GIF is too large to decode safely (%d MP total across frames; limit %d MP)", scan.totalPixels/1_000_000, maxGIFTotalPixels/1_000_000)
	}
	decoded, err := gif.DecodeAll(bytes.NewReader(data))
	if err != nil {
		return nil, fmt.Errorf("cannot decode GIF: %v", err)
	}
	if len(decoded.Image) == 0 {
		return nil, errors.New("GIF contains no image frames")
	}
	width, height := decoded.Config.Width, decoded.Config.Height
	if width <= 0 || height <= 0 {
		bounds := decoded.Image[0].Bounds()
		width, height = bounds.Max.X, bounds.Max.Y
	}
	if err := checkImageDimensions(width, height); err != nil {
		return nil, err
	}
	return decoded, nil
}

func decodeGIFDetails(full string) (*gifDetails, error) {
	info, err := os.Stat(full)
	if err != nil {
		return nil, err
	}
	if info.Size() > maxGIFFileBytes {
		return nil, fmt.Errorf("GIF is too large (%s; limit %s)", formatBytes(info.Size()), formatBytes(maxGIFFileBytes))
	}
	data, err := os.ReadFile(full)
	if err != nil {
		return nil, fmt.Errorf("cannot read GIF: %w", err)
	}
	decoded, err := decodeGIFBytes(data)
	if err != nil {
		return nil, err
	}
	width, height := decoded.Config.Width, decoded.Config.Height
	if width <= 0 || height <= 0 {
		bounds := decoded.Image[0].Bounds()
		width, height = bounds.Max.X, bounds.Max.Y
	}
	details := &gifDetails{
		Width:     width,
		Height:    height,
		Frames:    len(decoded.Image),
		LoopCount: decoded.LoopCount,
		FileSize:  info.Size(),
		Animated:  len(decoded.Image) > 1,
	}
	if palette, ok := decoded.Config.ColorModel.(color.Palette); ok {
		details.GlobalColors = len(palette)
	}
	for index, frame := range decoded.Image {
		delay := 0
		if index < len(decoded.Delay) {
			delay = decoded.Delay[index]
		}
		if delay < 0 {
			delay = 0
		}
		details.DelayMS = append(details.DelayMS, delay*10)
		if len(frame.Palette) > details.MaxFrameColors {
			details.MaxFrameColors = len(frame.Palette)
		}
		if !details.Transparency {
			for _, entry := range frame.Palette {
				_, _, _, alpha := entry.RGBA()
				if alpha < 0xffff {
					details.Transparency = true
					break
				}
			}
		}
	}
	totalMS := 0
	for _, delay := range details.DelayMS {
		totalMS += delay
	}
	details.Duration = float64(totalMS) / 1000.0
	return details, nil
}

func formatGIFDetails(details *gifDetails) string {
	lines := []string{
		fmt.Sprintf("Dimensions: %dx%d", details.Width, details.Height),
		fmt.Sprintf("Frames: %d (%s)", details.Frames, map[bool]string{true: "animated", false: "static"}[details.Animated]),
		fmt.Sprintf("Duration: %.2fs (sum of frame delays)", details.Duration),
	}
	if details.Duration > 0 {
		lines = append(lines, fmt.Sprintf("Average frame rate: %.1f fps", float64(details.Frames)/details.Duration))
	}
	minDelay, maxDelay, zeroDelays := 0, 0, 0
	for index, delay := range details.DelayMS {
		if index == 0 || delay < minDelay {
			minDelay = delay
		}
		if index == 0 || delay > maxDelay {
			maxDelay = delay
		}
		if delay == 0 {
			zeroDelays++
		}
	}
	if len(details.DelayMS) > 0 {
		lines = append(lines, fmt.Sprintf("Frame delays: min %d ms, max %d ms%s", minDelay, maxDelay, map[bool]string{true: fmt.Sprintf(" (%d zero-delay frames)", zeroDelays), false: ""}[zeroDelays > 0]))
	}
	loopText := "plays once"
	switch {
	case details.LoopCount == 0:
		loopText = "infinite"
	case details.LoopCount > 0:
		loopText = fmt.Sprintf("%d total plays", details.LoopCount+1)
	}
	lines = append(lines,
		"Loop: "+loopText,
		fmt.Sprintf("Colors: global palette %d, largest frame palette %d", details.GlobalColors, details.MaxFrameColors),
		"Transparency: "+map[bool]string{true: "present", false: "none"}[details.Transparency],
		"File size: "+formatBytes(details.FileSize),
	)
	return strings.Join(lines, "\n")
}

func sampleFrameIndices(total, count int) []int {
	if total <= 0 {
		return nil
	}
	if count < 1 {
		count = 1
	}
	if count >= total {
		out := make([]int, total)
		for i := range out {
			out[i] = i
		}
		return out
	}
	if count == 1 {
		return []int{0}
	}
	seen := map[int]bool{}
	out := make([]int, 0, count)
	for i := 0; i < count; i++ {
		index := int(float64(i)*float64(total-1)/float64(count-1) + 0.5)
		if index < 0 {
			index = 0
		}
		if index >= total {
			index = total - 1
		}
		if !seen[index] {
			seen[index] = true
			out = append(out, index)
		}
	}
	return out
}

func gifTimestampMS(details *gifDetails, index int) int {
	if details == nil || index <= 0 {
		return 0
	}
	total := 0
	for i := 0; i < index && i < len(details.DelayMS); i++ {
		total += details.DelayMS[i]
	}
	return total
}

func cloneNRGBA(src *image.NRGBA) *image.NRGBA {
	bounds := src.Bounds()
	dst := image.NewNRGBA(image.Rect(0, 0, bounds.Dx(), bounds.Dy()))
	copy(dst.Pix, src.Pix)
	return dst
}

func clearRect(dst *image.NRGBA, rect image.Rectangle) {
	rect = rect.Intersect(dst.Bounds())
	if rect.Empty() {
		return
	}
	for y := rect.Min.Y; y < rect.Max.Y; y++ {
		offset := dst.PixOffset(rect.Min.X, y)
		line := dst.Pix[offset : offset+(rect.Max.X-rect.Min.X)*4]
		for i := range line {
			line[i] = 0
		}
	}
}

func drawGIFFrame(canvas *image.NRGBA, frame *image.Paletted) {
	bounds := frame.Bounds().Intersect(canvas.Bounds())
	for y := bounds.Min.Y; y < bounds.Max.Y; y++ {
		for x := bounds.Min.X; x < bounds.Max.X; x++ {
			r, g, b, a := frame.At(x, y).RGBA()
			if a == 0 {
				continue
			}
			canvas.SetNRGBA(x, y, color.NRGBA{
				R: uint8(r >> 8), G: uint8(g >> 8), B: uint8(b >> 8), A: uint8(a >> 8),
			})
		}
	}
}

// compositeGIFFrames renders the requested frame indices while honoring GIF
// disposal methods so frames look like they do in a browser.
func compositeGIFFrames(decoded *gif.GIF, wanted []int) map[int]*image.NRGBA {
	width, height := decoded.Config.Width, decoded.Config.Height
	if width <= 0 || height <= 0 {
		bounds := decoded.Image[0].Bounds()
		width, height = bounds.Max.X, bounds.Max.Y
	}
	wantSet := map[int]bool{}
	maxWanted := -1
	for _, index := range wanted {
		if index >= 0 && index < len(decoded.Image) && !wantSet[index] {
			wantSet[index] = true
			if index > maxWanted {
				maxWanted = index
			}
		}
	}
	results := map[int]*image.NRGBA{}
	if maxWanted < 0 {
		return results
	}
	canvas := image.NewNRGBA(image.Rect(0, 0, width, height))
	var previousSnapshot *image.NRGBA
	var previousRect image.Rectangle
	var previousDisposal byte
	for index := 0; index <= maxWanted; index++ {
		if previousDisposal == gif.DisposalBackground {
			clearRect(canvas, previousRect)
		} else if previousDisposal == gif.DisposalPrevious && previousSnapshot != nil {
			copy(canvas.Pix, previousSnapshot.Pix)
		}
		disposal := byte(gif.DisposalNone)
		if index < len(decoded.Disposal) {
			disposal = decoded.Disposal[index]
		}
		frame := decoded.Image[index]
		if disposal == gif.DisposalPrevious {
			previousSnapshot = cloneNRGBA(canvas)
		} else {
			previousSnapshot = nil
		}
		drawGIFFrame(canvas, frame)
		previousRect = frame.Bounds()
		previousDisposal = disposal
		if wantSet[index] {
			results[index] = cloneNRGBA(canvas)
		}
	}
	return results
}

func gifInfoTool(root string, args map[string]any) (string, error) {
	rel := stringArg(args, "path")
	display, err := boolArg(args, "display", true)
	if err != nil {
		return "", err
	}
	full, cleanRel, _, err := resolveProjectFile(root, rel)
	if err != nil {
		return "", err
	}
	format, _, err := imageConfig(full)
	if err != nil {
		return "", err
	}
	if format != "gif" {
		return "", fmt.Errorf("%s is a %s image, not a GIF; use open_image instead", cleanRel, format)
	}
	details, err := decodeGIFDetails(full)
	if err != nil {
		return "", err
	}
	details.Path = cleanRel
	text := "GIF: " + cleanRel + "\n" + formatGIFDetails(details)
	if !display {
		return text, nil
	}
	marker := Marker{
		Type:    "gif",
		Path:    cleanRel,
		Alt:     filepathBase(cleanRel),
		Caption: fmt.Sprintf("%d frames · %.2fs · %dx%d", details.Frames, details.Duration, details.Width, details.Height),
	}
	return WithMarkers(text, marker), nil
}

func gifExtractFramesTool(root string, args map[string]any) (string, error) {
	full, cleanRel, _, err := resolveProjectFile(root, stringArg(args, "path"))
	if err != nil {
		return "", err
	}
	format, _, err := imageConfig(full)
	if err != nil {
		return "", err
	}
	if format != "gif" {
		return "", fmt.Errorf("%s is a %s image, not a GIF", cleanRel, format)
	}
	count, err := intArg(args, "count", 6, 1, maxExtractFrames)
	if err != nil {
		return "", err
	}
	maxWidth, err := intArg(args, "max_width", 1024, 64, 4096)
	if err != nil {
		return "", err
	}
	requested, err := intSliceArg(args, "frames", maxExtractFrames)
	if err != nil {
		return "", err
	}
	data, err := os.ReadFile(full)
	if err != nil {
		return "", fmt.Errorf("cannot read GIF: %w", err)
	}
	decoded, err := decodeGIFBytes(data)
	if err != nil {
		return "", err
	}
	details, err := decodeGIFDetails(full)
	if err != nil {
		return "", err
	}
	details.Path = cleanRel
	var indices []int
	if len(requested) > 0 {
		seen := map[int]bool{}
		for _, index := range requested {
			if index >= len(decoded.Image) {
				return "", fmt.Errorf("frame index %d is out of range (GIF has %d frames, 0-%d)", index, len(decoded.Image), len(decoded.Image)-1)
			}
			if !seen[index] {
				seen[index] = true
				indices = append(indices, index)
			}
		}
	} else {
		indices = sampleFrameIndices(len(decoded.Image), count)
	}
	composited := compositeGIFFrames(decoded, indices)
	outFull, outRel, err := resolveOutputDir(root, stringArg(args, "output_dir"), "gif-frames")
	if err != nil {
		return "", err
	}
	lines := []string{
		fmt.Sprintf("Extracted %d frame(s) from %s (%d frames total, %dx%d, %.2fs).", len(indices), cleanRel, details.Frames, details.Width, details.Height, details.Duration),
	}
	for _, index := range indices {
		frame, ok := composited[index]
		if !ok {
			continue
		}
		scaled := frame
		if frame.Bounds().Dx() > maxWidth {
			scaled = scaleToBounds(frame, maxWidth, maxDecodeDimension)
		}
		name := fmt.Sprintf("frame-%04d.png", index)
		target := filepath.Join(outFull, name)
		file, err := os.Create(target)
		if err != nil {
			return "", fmt.Errorf("cannot create frame file: %w", err)
		}
		encodeErr := png.Encode(file, scaled)
		closeErr := file.Close()
		if encodeErr != nil {
			return "", fmt.Errorf("cannot encode frame %d: %w", index, encodeErr)
		}
		if closeErr != nil {
			return "", fmt.Errorf("cannot write frame %d: %w", index, closeErr)
		}
		relOut := filepath.ToSlash(filepath.Join(outRel, name))
		lines = append(lines, fmt.Sprintf(
			"- frame %d (%s) -> %s (%dx%d)",
			index, formatDurationSeconds(float64(gifTimestampMS(details, index))/1000.0), relOut,
			scaled.Bounds().Dx(), scaled.Bounds().Dy(),
		))
	}
	return strings.Join(lines, "\n"), nil
}

func gifPreviewTool(root string, args map[string]any) (string, error) {
	full, cleanRel, _, err := resolveProjectFile(root, stringArg(args, "path"))
	if err != nil {
		return "", err
	}
	format, _, err := imageConfig(full)
	if err != nil {
		return "", err
	}
	if format != "gif" {
		return "", fmt.Errorf("%s is a %s image, not a GIF", cleanRel, format)
	}
	count, err := intArg(args, "count", 8, 1, maxExtractFrames)
	if err != nil {
		return "", err
	}
	columns, err := intArg(args, "columns", 0, 0, 12)
	if err != nil {
		return "", err
	}
	cellWidth, err := intArg(args, "cell_width", 256, 64, 640)
	if err != nil {
		return "", err
	}
	display, err := boolArg(args, "display", true)
	if err != nil {
		return "", err
	}
	data, err := os.ReadFile(full)
	if err != nil {
		return "", fmt.Errorf("cannot read GIF: %w", err)
	}
	decoded, err := decodeGIFBytes(data)
	if err != nil {
		return "", err
	}
	details, err := decodeGIFDetails(full)
	if err != nil {
		return "", err
	}
	indices := sampleFrameIndices(len(decoded.Image), count)
	composited := compositeGIFFrames(decoded, indices)
	cells := make([]contactFrame, 0, len(indices))
	for _, index := range indices {
		frame, ok := composited[index]
		if !ok {
			continue
		}
		cells = append(cells, contactFrame{
			Image: frame,
			Label: fmt.Sprintf("#%d %.2fs", index, float64(gifTimestampMS(details, index))/1000.0),
		})
	}
	if len(cells) == 0 {
		return "", errors.New("no GIF frames could be rendered")
	}
	sheet := buildContactSheet(cells, columns, cellWidth)
	var encoded bytes.Buffer
	if err := png.Encode(&encoded, sheet); err != nil {
		return "", fmt.Errorf("cannot encode GIF preview: %w", err)
	}
	outFull, outRel, err := saveMediaFile(root, "preview", "png", cleanRel)
	if err != nil {
		return "", err
	}
	if err := os.WriteFile(outFull, encoded.Bytes(), 0o644); err != nil {
		return "", fmt.Errorf("cannot write GIF preview: %w", err)
	}
	text := fmt.Sprintf(
		"Created GIF preview contact sheet %s from %s.\nFrames sampled: %d of %d (%.2fs total, %dx%d)\nSheet dimensions: %dx%d · file size: %s",
		outRel, cleanRel, len(cells), details.Frames, details.Duration, details.Width, details.Height,
		sheet.Bounds().Dx(), sheet.Bounds().Dy(), formatBytes(int64(encoded.Len())),
	)
	marker := Marker{
		Type:    "image",
		Path:    outRel,
		Alt:     "GIF preview of " + filepathBase(cleanRel),
		Caption: fmt.Sprintf("GIF preview · %d sampled frames", len(cells)),
	}
	if display {
		return WithMarkers(text, marker), nil
	}
	return text, nil
}

func displayGifTool(root string, args map[string]any) (string, error) {
	full, cleanRel, info, err := resolveProjectFile(root, stringArg(args, "path"))
	if err != nil {
		return "", err
	}
	if info.Size() > maxGIFFileBytes {
		return "", fmt.Errorf("GIF is too large to display (%s; limit %s)", formatBytes(info.Size()), formatBytes(maxGIFFileBytes))
	}
	format, config, err := imageConfig(full)
	if err != nil {
		return "", err
	}
	if format != "gif" {
		return "", fmt.Errorf("%s is a %s image, not a GIF; use display_image instead", cleanRel, format)
	}
	marker := Marker{
		Type:    "gif",
		Path:    cleanRel,
		Title:   stringArg(args, "title"),
		Alt:     stringArg(args, "alt"),
		Caption: stringArg(args, "caption"),
	}
	if marker.Alt == "" {
		marker.Alt = filepathBase(cleanRel)
	}
	return WithMarkers(fmt.Sprintf("Displayed GIF %s in chat (%dx%d).", cleanRel, config.Width, config.Height), marker), nil
}

func analyzeGifTool(ctx context.Context, root string, args map[string]any, vision VisionModel) (string, error) {
	if err := vision.requireVision(); err != nil {
		return "", err
	}
	rel := stringArg(args, "path")
	full, cleanRel, _, err := resolveProjectFile(root, rel)
	if err != nil {
		return "", err
	}
	format, _, err := imageConfig(full)
	if err != nil {
		return "", err
	}
	if format != "gif" {
		return "", fmt.Errorf("%s is a %s image, not a GIF; use analyze_image instead", cleanRel, format)
	}
	prompt := stringArg(args, "prompt")
	if prompt == "" {
		prompt = "Describe this animated GIF in detail: what happens over time, the subjects, motion, setting, visible text and any changes between frames. Only state what is visible."
	}
	detail := strings.ToLower(stringArg(args, "detail"))
	if detail != "" && detail != "low" && detail != "high" && detail != "auto" {
		return "", errors.New("detail must be one of: low, high, auto")
	}
	count, err := intArg(args, "count", 8, 1, 12)
	if err != nil {
		return "", err
	}
	maxDim, err := intArg(args, "max_dim", 768, 256, 2048)
	if err != nil {
		return "", err
	}
	details, err := decodeGIFDetails(full)
	if err != nil {
		return "", err
	}
	return analyzeGIFWithVision(ctx, cleanRel, full, details, prompt, detail, vision, count, maxDim)
}

func analyzeGIFWithVision(ctx context.Context, cleanRel, full string, details *gifDetails, prompt, detail string, vision VisionModel, count, maxDim int) (string, error) {
	data, err := os.ReadFile(full)
	if err != nil {
		return "", fmt.Errorf("cannot read GIF: %w", err)
	}
	decoded, err := decodeGIFBytes(data)
	if err != nil {
		return "", err
	}
	indices := sampleFrameIndices(len(decoded.Image), count)
	if len(indices) == 0 {
		return "", errors.New("GIF has no frames to analyze")
	}
	composited := compositeGIFFrames(decoded, indices)
	frames := make([]image.Image, 0, len(indices))
	frameLines := make([]string, 0, len(indices))
	for order, index := range indices {
		frame, ok := composited[index]
		if !ok {
			continue
		}
		frames = append(frames, frame)
		frameLines = append(frameLines, fmt.Sprintf(
			"Image %d: frame index %d at %.2fs",
			order+1, index, float64(gifTimestampMS(details, index))/1000.0,
		))
	}
	if len(frames) == 0 {
		return "", errors.New("GIF has no frames to analyze")
	}
	parts, err := encodeFramesForModel(frames, maxDim, detail)
	if err != nil {
		return "", err
	}
	header := fmt.Sprintf(
		"Animated GIF file: %s\nDimensions: %dx%d\nTotal frames: %d\nTotal duration: %.2fs\nSampled frames supplied in chronological order:\n%s",
		cleanRel, details.Width, details.Height, details.Frames, details.Duration, strings.Join(frameLines, "\n"),
	)
	requestText := header + "\n\nTask: " + prompt + "\n\nOnly answer from the supplied frames. If motion or detail cannot be determined from the sampled frames, say so instead of guessing."
	content := make([]map[string]any, 0, len(parts)+1)
	content = append(content, map[string]any{"type": "text", "text": requestText})
	content = append(content, parts...)
	system := "You are a precise multimodal analyst inspecting frames sampled from a GIF. Describe only what is actually visible. Do not invent subjects, text, people or motion beyond the supplied frames."
	result, err := vision.Caller(ctx, system, content)
	if err != nil {
		return "", fmt.Errorf("GIF analysis failed with %s: %w", vision.label(), err)
	}
	text := fmt.Sprintf(
		"GIF analysis\nFile: %s\nFrames analyzed: %d of %d\nModel: %s\n\n%s",
		cleanRel, len(frames), details.Frames, vision.label(), strings.TrimSpace(result),
	)
	// The analyzed GIF also renders inline in chat.
	marker := Marker{
		Type:    "gif",
		Path:    cleanRel,
		Alt:     filepathBase(cleanRel),
		Caption: fmt.Sprintf("%d frames · %.2fs · %dx%d", details.Frames, details.Duration, details.Width, details.Height),
	}
	return WithMarkers(text, marker), nil
}
