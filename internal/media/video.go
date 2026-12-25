package media

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/png"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"ks-agent/internal/fsx"
)

const (
	maxVideoProbeBytes   = 8 << 30
	maxVideoFrames       = 24
	maxAudioAnalyzeSecs  = 120
	maxExtractAudioSecs  = 600
	defaultFrameTimeoutS = 45
)

type ffprobeStream struct {
	Index         int               `json:"index"`
	CodecType     string            `json:"codec_type"`
	CodecName     string            `json:"codec_name"`
	CodecLongName string            `json:"codec_long_name"`
	Width         int               `json:"width"`
	Height        int               `json:"height"`
	PixFmt        string            `json:"pix_fmt"`
	AvgFrameRate  string            `json:"avg_frame_rate"`
	RFrameRate    string            `json:"r_frame_rate"`
	Duration      string            `json:"duration"`
	NbFrames      string            `json:"nb_frames"`
	BitRate       string            `json:"bit_rate"`
	Channels      int               `json:"channels"`
	ChannelLayout string            `json:"channel_layout"`
	SampleRate    string            `json:"sample_rate"`
	Tags          map[string]string `json:"tags"`
	SideDataList  []struct {
		Rotation float64 `json:"rotation"`
	} `json:"side_data_list"`
	Disposition map[string]int `json:"disposition"`
}

type ffprobeResult struct {
	Streams []ffprobeStream `json:"streams"`
	Format  struct {
		FormatName string            `json:"format_name"`
		Duration   string            `json:"duration"`
		Size       string            `json:"size"`
		BitRate    string            `json:"bit_rate"`
		Tags       map[string]string `json:"tags"`
	} `json:"format"`
}

type videoProbe struct {
	Raw        ffprobeResult
	Video      *ffprobeStream
	Audio      *ffprobeStream
	Duration   float64
	Width      int
	Height     int
	Rotation   int
	FPS        float64
	FrameCount int64
	FileSize   int64
	BitRate    int64
	Path       string
}

type cappedBuffer struct {
	buf   bytes.Buffer
	limit int
}

func (c *cappedBuffer) Write(p []byte) (int, error) {
	if c.limit > 0 && c.buf.Len() < c.limit {
		remaining := c.limit - c.buf.Len()
		if len(p) > remaining {
			c.buf.Write(p[:remaining])
		} else {
			c.buf.Write(p)
		}
	}
	return len(p), nil
}

func (c *cappedBuffer) String() string { return c.buf.String() }

func requireExecutable(name string) error {
	if _, err := exec.LookPath(name); err != nil {
		if name == "ffmpeg" {
			return errors.New("ffmpeg is required for video tools but was not found on PATH. Install ffmpeg (it includes ffprobe) and retry.")
		}
		return fmt.Errorf("%s is required for video tools but was not found on PATH. Install ffmpeg (it includes ffprobe) and retry.", name)
	}
	return nil
}

func runExternal(ctx context.Context, name string, args []string, timeout time.Duration) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", errors.New("operation was cancelled")
	}
	runCtx := ctx
	var cancel context.CancelFunc
	if timeout > 0 {
		runCtx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}
	cmd := exec.CommandContext(runCtx, name, args...)
	cmd.WaitDelay = 2 * time.Second
	stdout := &cappedBuffer{limit: 2 << 20}
	stderr := &cappedBuffer{limit: 1 << 20}
	cmd.Stdout = stdout
	cmd.Stderr = stderr
	err := cmd.Run()
	if err == nil {
		return strings.TrimSpace(stdout.String()), nil
	}
	if runCtx.Err() == context.DeadlineExceeded {
		return "", fmt.Errorf("%s timed out after %s", name, timeout.Round(time.Second))
	}
	if ctx.Err() != nil {
		return "", errors.New("operation was cancelled")
	}
	detail := strings.TrimSpace(stderr.String())
	if detail == "" {
		detail = strings.TrimSpace(stdout.String())
	}
	if len(detail) > 800 {
		detail = detail[:800] + "…"
	}
	if detail != "" {
		return "", fmt.Errorf("%s failed: %v: %s", name, err, detail)
	}
	return "", fmt.Errorf("%s failed: %v", name, err)
}

func parseFloatText(value string) float64 {
	parsed, err := strconv.ParseFloat(strings.TrimSpace(value), 64)
	if err != nil {
		return 0
	}
	return parsed
}

func parseIntText(value string) int64 {
	parsed, err := strconv.ParseInt(strings.TrimSpace(value), 10, 64)
	if err != nil {
		return 0
	}
	return parsed
}

func parseRate(value string) float64 {
	value = strings.TrimSpace(value)
	if value == "" || value == "0/0" {
		return 0
	}
	if strings.Contains(value, "/") {
		parts := strings.SplitN(value, "/", 2)
		num := parseFloatText(parts[0])
		den := parseFloatText(parts[1])
		if den <= 0 {
			return 0
		}
		return num / den
	}
	return parseFloatText(value)
}

func probeVideo(ctx context.Context, root, rel string) (*videoProbe, string, error) {
	full, cleanRel, info, err := resolveProjectFile(root, rel)
	if err != nil {
		return nil, "", err
	}
	if info.Size() > maxVideoProbeBytes {
		return nil, "", fmt.Errorf("video is too large to process (%s; limit %s)", formatBytes(info.Size()), formatBytes(maxVideoProbeBytes))
	}
	if err := requireExecutable("ffprobe"); err != nil {
		return nil, "", err
	}
	output, err := runExternal(ctx, "ffprobe", []string{
		"-v", "error", "-print_format", "json", "-show_format", "-show_streams", full,
	}, 30*time.Second)
	if err != nil {
		return nil, "", fmt.Errorf("cannot read media metadata for %s: %w", cleanRel, err)
	}
	var raw ffprobeResult
	if err := json.Unmarshal([]byte(output), &raw); err != nil {
		return nil, "", fmt.Errorf("cannot parse ffprobe output for %s: %v", cleanRel, err)
	}
	probe := &videoProbe{Raw: raw, FileSize: info.Size(), Path: cleanRel}
	for index := range raw.Streams {
		stream := &raw.Streams[index]
		if stream.CodecType == "video" && probe.Video == nil {
			if stream.Disposition["attached_pic"] == 1 {
				continue
			}
			probe.Video = stream
		}
		if stream.CodecType == "audio" && probe.Audio == nil {
			probe.Audio = stream
		}
	}
	if probe.Video == nil {
		return nil, "", fmt.Errorf("%s contains no video stream", cleanRel)
	}
	probe.Width = probe.Video.Width
	probe.Height = probe.Video.Height
	if probe.Video.Tags != nil {
		if rotation := int(parseFloatText(probe.Video.Tags["rotate"])); rotation != 0 {
			probe.Rotation = rotation
		}
	}
	for _, side := range probe.Video.SideDataList {
		if side.Rotation != 0 {
			probe.Rotation = int(side.Rotation)
			break
		}
	}
	normalizedRotation := probe.Rotation % 360
	if normalizedRotation < 0 {
		normalizedRotation += 360
	}
	if normalizedRotation == 90 || normalizedRotation == 270 {
		probe.Width, probe.Height = probe.Height, probe.Width
	}
	probe.Duration = parseFloatText(raw.Format.Duration)
	if probe.Duration <= 0 {
		probe.Duration = parseFloatText(probe.Video.Duration)
	}
	probe.FPS = parseRate(probe.Video.AvgFrameRate)
	if probe.FPS <= 0 {
		probe.FPS = parseRate(probe.Video.RFrameRate)
	}
	probe.FrameCount = parseIntText(probe.Video.NbFrames)
	if probe.FrameCount <= 0 && probe.Duration > 0 && probe.FPS > 0 {
		probe.FrameCount = int64(probe.Duration*probe.FPS + 0.5)
	}
	probe.BitRate = parseIntText(raw.Format.BitRate)
	if probe.BitRate <= 0 {
		probe.BitRate = parseIntText(probe.Video.BitRate)
	}
	return probe, full, nil
}

func formatBitRate(bitsPerSecond int64) string {
	if bitsPerSecond <= 0 {
		return "unknown"
	}
	if bitsPerSecond >= 1_000_000 {
		return fmt.Sprintf("%.2f Mbps", float64(bitsPerSecond)/1_000_000)
	}
	return fmt.Sprintf("%.0f kbps", float64(bitsPerSecond)/1_000)
}

func formatTimestamp(seconds float64) string {
	if seconds < 0 {
		seconds = 0
	}
	minutes := int(seconds) / 60
	remaining := seconds - float64(minutes*60)
	return fmt.Sprintf("%02d:%06.3f", minutes, remaining)
}

func formatProbeSummary(probe *videoProbe) string {
	lines := []string{
		"Media: " + probe.Path,
		"Container: " + defaultString(probe.Raw.Format.FormatName, "unknown"),
		fmt.Sprintf("Duration: %s", formatDurationSeconds(probe.Duration)),
		fmt.Sprintf("Display dimensions: %dx%d", probe.Width, probe.Height),
	}
	if probe.Rotation != 0 {
		lines = append(lines, fmt.Sprintf("Rotation metadata: %d°", probe.Rotation))
	}
	video := probe.Video
	videoBits := []string{defaultString(video.CodecName, "unknown codec")}
	if video.PixFmt != "" {
		videoBits = append(videoBits, video.PixFmt)
	}
	if probe.FPS > 0 {
		videoBits = append(videoBits, fmt.Sprintf("%.2f fps", probe.FPS))
	}
	if video.BitRate != "" && parseIntText(video.BitRate) > 0 {
		videoBits = append(videoBits, formatBitRate(parseIntText(video.BitRate)))
	}
	lines = append(lines, "Video stream: "+strings.Join(videoBits, " · "))
	if probe.FrameCount > 0 {
		lines = append(lines, fmt.Sprintf("Frame count: %d", probe.FrameCount))
	}
	if probe.Audio != nil {
		audio := probe.Audio
		audioBits := []string{defaultString(audio.CodecName, "unknown codec")}
		if audio.ChannelLayout != "" {
			audioBits = append(audioBits, audio.ChannelLayout)
		} else if audio.Channels > 0 {
			audioBits = append(audioBits, fmt.Sprintf("%d channels", audio.Channels))
		}
		if audio.SampleRate != "" {
			audioBits = append(audioBits, audio.SampleRate+" Hz")
		}
		if audio.BitRate != "" && parseIntText(audio.BitRate) > 0 {
			audioBits = append(audioBits, formatBitRate(parseIntText(audio.BitRate)))
		}
		lines = append(lines, "Audio stream: "+strings.Join(audioBits, " · "))
	} else {
		lines = append(lines, "Audio stream: none")
	}
	lines = append(lines,
		"File size: "+formatBytes(probe.FileSize),
		"Overall bit rate: "+formatBitRate(probe.BitRate),
	)
	return strings.Join(lines, "\n")
}

func defaultString(value, fallback string) string {
	if strings.TrimSpace(value) == "" {
		return fallback
	}
	return value
}

func videoInfoTool(ctx context.Context, root string, args map[string]any) (string, error) {
	display, err := boolArg(args, "display", true)
	if err != nil {
		return "", err
	}
	probe, _, err := probeVideo(ctx, root, stringArg(args, "path"))
	if err != nil {
		return "", err
	}
	text := formatProbeSummary(probe)
	if display {
		if contentType, ok := ContentTypeForPath(probe.Path); ok && strings.HasPrefix(contentType, "video/") {
			marker := Marker{
				Type:    "video",
				Path:    probe.Path,
				Alt:     filepathBase(probe.Path),
				Caption: fmt.Sprintf("%s · %dx%d · %s", formatDurationSeconds(probe.Duration), probe.Width, probe.Height, defaultString(probe.Video.CodecName, "video")),
			}
			return WithMarkers(text, marker), nil
		}
		text += "\n\nInline display skipped: this container extension is not served inline. Use display_video with .mp4, .m4v, .webm, .mov or .ogv, or call video_preview for a frame contact sheet."
	}
	return text, nil
}

func chooseVideoTimestamps(probe *videoProbe, args map[string]any, defaultCount int, allowTimestamps bool) ([]float64, error) {
	if allowTimestamps {
		timestamps, err := floatSliceArg(args, "timestamps", maxVideoFrames)
		if err != nil {
			return nil, err
		}
		if len(timestamps) > 0 {
			for index, ts := range timestamps {
				if probe.Duration > 0 && ts >= probe.Duration {
					return nil, fmt.Errorf("timestamps[%d] (%s) must be less than the video duration (%s)", index, formatDurationSeconds(ts), formatDurationSeconds(probe.Duration))
				}
			}
			return timestamps, nil
		}
	}
	count, err := intArg(args, "count", defaultCount, 1, maxVideoFrames)
	if err != nil {
		return nil, err
	}
	if probe.Duration <= 0 {
		return nil, errors.New("video duration is unknown; provide explicit timestamps or repair the file metadata")
	}
	start := 0.0
	end := probe.Duration
	if value, present, err := floatArg(args, "start", 0); err != nil {
		return nil, err
	} else if present {
		if value < 0 {
			return nil, errors.New("start must be a non-negative number of seconds")
		}
		start = value
	}
	if value, present, err := floatArg(args, "end", 0); err != nil {
		return nil, err
	} else if present {
		if value <= 0 {
			return nil, errors.New("end must be a positive number of seconds")
		}
		end = value
	}
	if start >= probe.Duration {
		return nil, fmt.Errorf("start (%s) must be less than the video duration (%s)", formatDurationSeconds(start), formatDurationSeconds(probe.Duration))
	}
	if end > probe.Duration {
		end = probe.Duration
	}
	if end <= start {
		return nil, errors.New("end must be greater than start")
	}
	span := end - start
	if count == 1 {
		return []float64{start + span/2}, nil
	}
	out := make([]float64, 0, count)
	for i := 0; i < count; i++ {
		out = append(out, start+span*(float64(i)+0.5)/float64(count))
	}
	return out, nil
}

func extractVideoFrame(ctx context.Context, probe *videoProbe, fullPath, outPath string, timestamp float64, maxWidth int) error {
	if err := requireExecutable("ffmpeg"); err != nil {
		return err
	}
	args := []string{
		"-hide_banner", "-loglevel", "error", "-nostdin",
		"-ss", strconv.FormatFloat(timestamp, 'f', 3, 64),
		"-i", fullPath,
		"-map", "0:v:0", "-an", "-frames:v", "1",
	}
	if maxWidth > 0 && probe.Width > maxWidth {
		args = append(args, "-vf", fmt.Sprintf("scale=w=%d:h=-2:flags=lanczos", maxWidth))
	}
	args = append(args, "-y", outPath)
	if _, err := runExternal(ctx, "ffmpeg", args, defaultFrameTimeoutS*time.Second); err != nil {
		return fmt.Errorf("cannot extract frame at %s: %w", formatDurationSeconds(timestamp), err)
	}
	info, err := os.Stat(outPath)
	if err != nil || info.Size() == 0 {
		return fmt.Errorf("ffmpeg produced no frame at %s", formatDurationSeconds(timestamp))
	}
	return nil
}

func loadPNG(path string) (image.Image, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	img, err := png.Decode(file)
	if err != nil {
		return nil, fmt.Errorf("cannot decode extracted frame: %w", err)
	}
	return img, nil
}

func videoExtractFramesTool(ctx context.Context, root string, args map[string]any) (string, error) {
	maxWidth, err := intArg(args, "max_width", 1024, 64, 4096)
	if err != nil {
		return "", err
	}
	outputDir := stringArg(args, "output_dir")
	probe, full, err := probeVideo(ctx, root, stringArg(args, "path"))
	if err != nil {
		return "", err
	}
	timestamps, err := chooseVideoTimestamps(probe, args, 6, true)
	if err != nil {
		return "", err
	}
	outFull, outRel, err := resolveOutputDir(root, outputDir, "video-frames")
	if err != nil {
		return "", err
	}
	lines := []string{
		fmt.Sprintf("Extracted %d frame(s) from %s.", len(timestamps), probe.Path),
	}
	for index, ts := range timestamps {
		name := fmt.Sprintf("frame-%04d.png", index+1)
		target := filepath.Join(outFull, name)
		if err := extractVideoFrame(ctx, probe, full, target, ts, maxWidth); err != nil {
			return "", err
		}
		info, _ := os.Stat(target)
		size := int64(0)
		if info != nil {
			size = info.Size()
		}
		relOut := filepath.ToSlash(filepath.Join(outRel, name))
		lines = append(lines, fmt.Sprintf("- frame %d at %s -> %s (%s)", index+1, formatTimestamp(ts), relOut, formatBytes(size)))
	}
	return strings.Join(lines, "\n"), nil
}

func videoPreviewTool(ctx context.Context, root string, args map[string]any) (string, error) {
	columns, err := intArg(args, "columns", 0, 0, 12)
	if err != nil {
		return "", err
	}
	cellWidth, err := intArg(args, "cell_width", 256, 64, 640)
	if err != nil {
		return "", err
	}
	maxWidth, err := intArg(args, "max_width", 1024, 64, 4096)
	if err != nil {
		return "", err
	}
	display, err := boolArg(args, "display", true)
	if err != nil {
		return "", err
	}
	probe, full, err := probeVideo(ctx, root, stringArg(args, "path"))
	if err != nil {
		return "", err
	}
	timestamps, err := chooseVideoTimestamps(probe, args, 8, false)
	if err != nil {
		return "", err
	}
	tempDir, err := os.MkdirTemp("", "ks-video-preview-*")
	if err != nil {
		return "", fmt.Errorf("cannot create temporary directory: %w", err)
	}
	defer os.RemoveAll(tempDir)
	cells := make([]contactFrame, 0, len(timestamps))
	for index, ts := range timestamps {
		framePath := filepath.Join(tempDir, fmt.Sprintf("frame-%04d.png", index+1))
		if err := extractVideoFrame(ctx, probe, full, framePath, ts, maxWidth); err != nil {
			return "", err
		}
		frame, err := loadPNG(framePath)
		if err != nil {
			return "", err
		}
		cells = append(cells, contactFrame{Image: frame, Label: formatTimestamp(ts)})
	}
	if len(cells) == 0 {
		return "", errors.New("no video frames could be extracted")
	}
	sheet := buildContactSheet(cells, columns, cellWidth)
	var encoded bytes.Buffer
	if err := png.Encode(&encoded, sheet); err != nil {
		return "", fmt.Errorf("cannot encode video preview: %w", err)
	}
	outFull, outRel, err := saveMediaFile(root, "preview", "png", probe.Path)
	if err != nil {
		return "", err
	}
	if err := os.WriteFile(outFull, encoded.Bytes(), 0o644); err != nil {
		return "", fmt.Errorf("cannot write video preview: %w", err)
	}
	times := make([]string, 0, len(timestamps))
	for _, ts := range timestamps {
		times = append(times, formatTimestamp(ts))
	}
	text := fmt.Sprintf(
		"Created video preview contact sheet %s from %s.\nDuration: %s · display dimensions: %dx%d · frames sampled: %d\nSample times: %s\nSheet dimensions: %dx%d · file size: %s",
		outRel, probe.Path, formatDurationSeconds(probe.Duration), probe.Width, probe.Height, len(timestamps),
		strings.Join(times, ", "), sheet.Bounds().Dx(), sheet.Bounds().Dy(), formatBytes(int64(encoded.Len())),
	)
	marker := Marker{
		Type:    "image",
		Path:    outRel,
		Alt:     "Video preview of " + filepathBase(probe.Path),
		Caption: fmt.Sprintf("Video preview · %d sampled frames · %s", len(timestamps), formatDurationSeconds(probe.Duration)),
	}
	if display {
		return WithMarkers(text, marker), nil
	}
	return text, nil
}

func displayVideoTool(root string, args map[string]any) (string, error) {
	_, cleanRel, info, err := resolveProjectFile(root, stringArg(args, "path"))
	if err != nil {
		return "", err
	}
	contentType, ok := ContentTypeForPath(cleanRel)
	if !ok || !strings.HasPrefix(contentType, "video/") {
		return "", fmt.Errorf("%s cannot be displayed inline: supported browser video extensions are .mp4, .m4v, .webm, .mov and .ogv. Convert it with ffmpeg first or use video_preview to show frames.", cleanRel)
	}
	if info.Size() > maxDisplayVidBytes {
		return "", fmt.Errorf("video is too large to display inline (%s; limit %s)", formatBytes(info.Size()), formatBytes(maxDisplayVidBytes))
	}
	if info.Size() == 0 {
		return "", fmt.Errorf("video file %s is empty", cleanRel)
	}
	marker := Marker{
		Type:    "video",
		Path:    cleanRel,
		Title:   stringArg(args, "title"),
		Alt:     stringArg(args, "alt"),
		Caption: stringArg(args, "caption"),
	}
	if marker.Alt == "" {
		marker.Alt = filepathBase(cleanRel)
	}
	text := fmt.Sprintf("Displayed video %s in chat (%s, %s). Inline playback depends on the browser supporting the container and codecs; use video_preview or video_extract_frames if playback is not available.", cleanRel, formatBytes(info.Size()), contentType)
	return WithMarkers(text, marker), nil
}

func resolveAudioOutput(args map[string]any) (string, string, error) {
	format := strings.ToLower(stringArg(args, "format"))
	outputPath := stringArg(args, "output_path")
	if outputPath != "" {
		ext := strings.ToLower(filepath.Ext(outputPath))
		if ext != ".mp3" && ext != ".wav" {
			return "", "", errors.New("output_path must end in .mp3 or .wav")
		}
		if format == "" {
			format = strings.TrimPrefix(ext, ".")
		}
	}
	if format == "" {
		format = "mp3"
	}
	if format != "mp3" && format != "wav" {
		return "", "", errors.New("format must be one of: mp3, wav")
	}
	if outputPath != "" && strings.ToLower(filepath.Ext(outputPath)) != "."+format {
		return "", "", fmt.Errorf("output_path extension must match format %q (.%s)", format, format)
	}
	return format, outputPath, nil
}

func videoExtractAudioTool(ctx context.Context, root string, args map[string]any) (string, error) {
	format, outputPath, err := resolveAudioOutput(args)
	if err != nil {
		return "", err
	}
	probe, full, err := probeVideo(ctx, root, stringArg(args, "path"))
	if err != nil {
		return "", err
	}
	if probe.Audio == nil {
		return "", fmt.Errorf("%s has no audio stream to extract", probe.Path)
	}
	start := 0.0
	if value, present, err := floatArg(args, "start", 0); err != nil {
		return "", err
	} else if present {
		if value < 0 {
			return "", errors.New("start must be a non-negative number of seconds")
		}
		start = value
	}
	end := 0.0
	if value, present, err := floatArg(args, "end", 0); err != nil {
		return "", err
	} else if present {
		if value <= 0 {
			return "", errors.New("end must be a positive number of seconds")
		}
		end = value
	}
	if probe.Duration > 0 {
		if start >= probe.Duration {
			return "", fmt.Errorf("start (%s) must be less than the media duration (%s)", formatDurationSeconds(start), formatDurationSeconds(probe.Duration))
		}
		if end == 0 || end > probe.Duration {
			end = probe.Duration
		}
		if end <= start {
			return "", errors.New("end must be greater than start")
		}
	} else if end > 0 && end <= start {
		return "", errors.New("end must be greater than start")
	}
	span := end - start
	if span > maxExtractAudioSecs {
		return "", fmt.Errorf("audio extraction range is too long (%s; limit %ds); narrow it with start/end", formatDurationSeconds(span), maxExtractAudioSecs)
	}
	if end == 0 && probe.Duration > 0 {
		end = probe.Duration
	}
	if err := requireExecutable("ffmpeg"); err != nil {
		return "", err
	}
	var targetFull, targetRel string
	if outputPath != "" {
		clean, err := fsx.CleanRelative(outputPath)
		if err != nil || clean == "" || clean == "." {
			return "", errors.New("output_path must stay inside the project")
		}
		targetFull, err = fsx.Resolve(root, clean)
		if err != nil {
			return "", errors.New("output_path must stay inside the project")
		}
		if err := os.MkdirAll(filepath.Dir(targetFull), 0o755); err != nil {
			return "", fmt.Errorf("cannot create output directory: %w", err)
		}
		targetRel = clean
	} else {
		targetFull, targetRel, err = saveMediaFile(root, "audio", format, probe.Path)
		if err != nil {
			return "", err
		}
	}
	ffArgs := []string{"-hide_banner", "-loglevel", "error", "-nostdin"}
	if start > 0 {
		ffArgs = append(ffArgs, "-ss", strconv.FormatFloat(start, 'f', 3, 64))
	}
	ffArgs = append(ffArgs, "-i", full, "-vn", "-map", "0:a:0")
	if end > start {
		ffArgs = append(ffArgs, "-t", strconv.FormatFloat(end-start, 'f', 3, 64))
	}
	if format == "wav" {
		ffArgs = append(ffArgs, "-c:a", "pcm_s16le")
	} else {
		ffArgs = append(ffArgs, "-c:a", "libmp3lame", "-q:a", "4")
	}
	ffArgs = append(ffArgs, "-y", targetFull)
	timeout := time.Duration(60+int(span)/4) * time.Second
	if span <= 0 {
		timeout = 180 * time.Second
	}
	if timeout > 200*time.Second {
		timeout = 200 * time.Second
	}
	if _, err := runExternal(ctx, "ffmpeg", ffArgs, timeout); err != nil {
		if format == "mp3" {
			return "", fmt.Errorf("%w (if the MP3 encoder is unavailable in this ffmpeg build, retry with format: wav)", err)
		}
		return "", err
	}
	info, err := os.Stat(targetFull)
	if err != nil || info.Size() == 0 {
		return "", errors.New("ffmpeg produced no audio output")
	}
	text := fmt.Sprintf(
		"Extracted audio from %s to %s.\nFormat: %s\nRange: %s to %s\nFile size: %s",
		probe.Path, targetRel, format, formatTimestamp(start), formatTimestamp(end), formatBytes(info.Size()),
	)
	marker := Marker{
		Type:    "audio",
		Path:    targetRel,
		Caption: fmt.Sprintf("Audio from %s (%s)", filepathBase(probe.Path), format),
	}
	return WithMarkers(text, marker), nil
}

func videoAnalyzeTool(ctx context.Context, root string, args map[string]any, vision VisionModel) (string, error) {
	if err := vision.requireVision(); err != nil {
		return "", err
	}
	rel := stringArg(args, "path")
	if stringArg(args, "path") == "" {
		return "", errors.New("path is required")
	}
	prompt := stringArg(args, "prompt")
	if prompt == "" {
		prompt = "Describe this video in detail: what happens over time, subjects, actions, setting, visible text, camera movement and any notable changes between frames. Only state what is visible."
	}
	detail := strings.ToLower(stringArg(args, "detail"))
	if detail != "" && detail != "low" && detail != "high" && detail != "auto" {
		return "", errors.New("detail must be one of: low, high, auto")
	}
	maxDim, err := intArg(args, "max_dim", 768, 256, 2048)
	if err != nil {
		return "", err
	}
	wantAudio, err := boolArg(args, "audio", false)
	if err != nil {
		return "", err
	}
	if wantAudio {
		if err := vision.requireAudio(); err != nil {
			return "", err
		}
	}
	probe, full, err := probeVideo(ctx, root, rel)
	if err != nil {
		return "", err
	}
	if wantAudio && probe.Audio == nil {
		return "", fmt.Errorf("%s has no audio stream to analyze", probe.Path)
	}
	timestamps, err := chooseVideoTimestamps(probe, args, 6, true)
	if err != nil {
		return "", err
	}
	if err := requireExecutable("ffmpeg"); err != nil {
		return "", err
	}
	tempDir, err := os.MkdirTemp("", "ks-video-analyze-*")
	if err != nil {
		return "", fmt.Errorf("cannot create temporary directory: %w", err)
	}
	defer os.RemoveAll(tempDir)
	frames := make([]image.Image, 0, len(timestamps))
	frameLines := make([]string, 0, len(timestamps))
	for index, ts := range timestamps {
		framePath := filepath.Join(tempDir, fmt.Sprintf("frame-%04d.png", index+1))
		if err := extractVideoFrame(ctx, probe, full, framePath, ts, maxDim); err != nil {
			return "", err
		}
		frame, err := loadPNG(framePath)
		if err != nil {
			return "", err
		}
		frames = append(frames, frame)
		frameLines = append(frameLines, fmt.Sprintf("Image %d: %s", index+1, formatTimestamp(ts)))
	}
	parts, err := encodeFramesForModel(frames, maxDim, detail)
	if err != nil {
		return "", err
	}
	header := fmt.Sprintf(
		"Video file: %s\nDuration: %s\nDisplay dimensions: %dx%d\nContainer: %s\nFrames supplied in chronological order:\n%s",
		probe.Path, formatDurationSeconds(probe.Duration), probe.Width, probe.Height,
		defaultString(probe.Raw.Format.FormatName, "unknown"), strings.Join(frameLines, "\n"),
	)
	audioNote := ""
	var audioPart map[string]any
	if wantAudio {
		audioMax := probe.Duration
		if audioMax <= 0 || audioMax > maxAudioAnalyzeSecs {
			audioMax = maxAudioAnalyzeSecs
		}
		wavPath := filepath.Join(tempDir, "audio.wav")
		ffArgs := []string{
			"-hide_banner", "-loglevel", "error", "-nostdin",
			"-i", full, "-vn", "-map", "0:a:0",
			"-c:a", "pcm_s16le", "-ac", "1", "-ar", "16000",
			"-t", strconv.FormatFloat(audioMax, 'f', 3, 64),
			"-y", wavPath,
		}
		if _, err := runExternal(ctx, "ffmpeg", ffArgs, 180*time.Second); err != nil {
			return "", fmt.Errorf("cannot extract audio for analysis: %w", err)
		}
		wavData, err := os.ReadFile(wavPath)
		if err != nil {
			return "", fmt.Errorf("cannot read extracted audio: %w", err)
		}
		if len(wavData) == 0 {
			return "", errors.New("ffmpeg produced no audio data")
		}
		if len(wavData) > 24<<20 {
			return "", fmt.Errorf("extracted audio is too large to send to the model (%s; limit %s)", formatBytes(int64(len(wavData))), formatBytes(24<<20))
		}
		audioNote = fmt.Sprintf("Audio: attached as WAV (mono, 16 kHz, first %s)", formatDurationSeconds(audioMax))
		if probe.Duration > audioMax {
			audioNote += fmt.Sprintf(" of %s", formatDurationSeconds(probe.Duration))
		}
		audioPart = map[string]any{
			"type": "input_audio",
			"input_audio": map[string]any{
				"data":   base64.StdEncoding.EncodeToString(wavData),
				"format": "wav",
			},
		}
	} else if probe.Audio != nil {
		audioNote = "Audio: not requested (call again with audio=true when the model supports audio input)"
	} else {
		audioNote = "Audio: none in source"
	}
	requestText := header + "\n" + audioNote + "\n\nTask: " + prompt + "\n\nOnly answer from the supplied frames and audio. If something cannot be determined, say so instead of guessing."
	content := make([]map[string]any, 0, len(parts)+2)
	content = append(content, map[string]any{"type": "text", "text": requestText})
	content = append(content, parts...)
	if audioPart != nil {
		content = append(content, audioPart)
	}
	system := "You are a precise multimodal analyst inspecting sampled video frames and optional audio. Describe only what is actually visible or audible. Do not invent actions, speech, text, objects or sounds that are not present in the supplied media."
	result, err := vision.Caller(ctx, system, content)
	if err != nil {
		return "", fmt.Errorf("Video analysis failed with %s: %w", vision.label(), err)
	}
	text := fmt.Sprintf(
		"Video analysis\nFile: %s\nFrames analyzed: %d\nModel: %s\n%s\n\n%s",
		probe.Path, len(frames), vision.label(), audioNote, strings.TrimSpace(result),
	)
	// The analyzed video also renders inline in chat: browser-served containers
	// are referenced directly; other containers get a contact sheet built from
	// the frames already sampled for the analysis.
	marker, markerErr := videoAnalysisMarker(root, probe, frames, timestamps)
	if markerErr != nil {
		return text + "\n\nInline display unavailable: " + markerErr.Error(), nil
	}
	return WithMarkers(text, marker), nil
}

// videoAnalysisMarker returns the inline chat marker for an analyzed video.
// Browser-served containers point at the source file; other containers get a
// contact sheet generated from the sampled analysis frames so the video still
// has a visual in chat.
func videoAnalysisMarker(root string, probe *videoProbe, frames []image.Image, timestamps []float64) (Marker, error) {
	if contentType, ok := ContentTypeForPath(probe.Path); ok && strings.HasPrefix(contentType, "video/") {
		codec := "video"
		if probe.Video != nil {
			codec = defaultString(probe.Video.CodecName, codec)
		}
		return Marker{
			Type:    "video",
			Path:    probe.Path,
			Alt:     filepathBase(probe.Path),
			Caption: fmt.Sprintf("%s · %dx%d · %s", formatDurationSeconds(probe.Duration), probe.Width, probe.Height, codec),
		}, nil
	}
	if len(frames) == 0 {
		return Marker{}, errors.New("no frames available for a video preview")
	}
	cells := make([]contactFrame, 0, len(frames))
	for index, frame := range frames {
		label := ""
		if index < len(timestamps) {
			label = formatTimestamp(timestamps[index])
		}
		cells = append(cells, contactFrame{Image: frame, Label: label})
	}
	sheet := buildContactSheet(cells, 0, 256)
	var encoded bytes.Buffer
	if err := png.Encode(&encoded, sheet); err != nil {
		return Marker{}, fmt.Errorf("cannot encode video preview: %w", err)
	}
	outRel, err := saveEncodedPreview(root, probe.Path, "png", encoded.Bytes())
	if err != nil {
		return Marker{}, err
	}
	return Marker{
		Type:    "image",
		Path:    outRel,
		Alt:     "Video preview of " + filepathBase(probe.Path),
		Caption: fmt.Sprintf("Video preview · %d sampled frames · %s", len(cells), formatDurationSeconds(probe.Duration)),
	}, nil
}
