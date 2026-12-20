package android

import (
	"archive/zip"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"ks-agent/internal/config"
)

const defaultCommandlineToolsURL = "https://dl.google.com/android/repository/commandlinetools-linux-11076708_latest.zip"

type sdkInfo struct {
	Root       string
	ADB        string
	Emulator   string
	SDKManager string
	AVDManager string
	Image      string
	ImageAPI   int
	ImageTag   string
	AVDHome    string
	AVDName    string
}

type tailBuffer struct {
	max int
	buf []byte
}

func (b *tailBuffer) Write(p []byte) (int, error) {
	if b.max <= 0 {
		b.max = 128 * 1024
	}
	b.buf = append(b.buf, p...)
	if len(b.buf) > b.max {
		b.buf = append([]byte(nil), b.buf[len(b.buf)-b.max:]...)
	}
	return len(p), nil
}

func (b *tailBuffer) String() string { return string(b.buf) }

func (b *tailBuffer) Tail(max int) string {
	text := strings.TrimSpace(b.String())
	if max > 0 && len(text) > max {
		text = text[len(text)-max:]
	}
	return text
}

func absPath(value string) string {
	value = strings.TrimSpace(value)
	if value == "" {
		return ""
	}
	if strings.HasPrefix(value, "~/") {
		if home, err := os.UserHomeDir(); err == nil {
			value = filepath.Join(home, value[2:])
		}
	}
	abs, err := filepath.Abs(value)
	if err != nil {
		return filepath.Clean(value)
	}
	return abs
}

func fileExecutable(path string) bool {
	st, err := os.Stat(path)
	return err == nil && !st.IsDir()
}

func discoverSDK(cfg *config.Config) sdkInfo {
	info := sdkInfo{AVDHome: absPath(cfg.AndroidAVDHome)}
	if info.AVDHome == "" && cfg.ConfigDir != "" {
		info.AVDHome = filepath.Join(absPath(cfg.ConfigDir), "android", "avd")
	}
	home, _ := os.UserHomeDir()
	managed := ""
	if cfg.ConfigDir != "" {
		managed = filepath.Join(absPath(cfg.ConfigDir), "android", "sdk")
	}
	candidates := []string{
		cfg.AndroidSDK,
		os.Getenv("ANDROID_HOME"),
		os.Getenv("ANDROID_SDK_ROOT"),
		"/usr/local/lib/android/sdk",
		"/opt/android-sdk",
		"/opt/android",
		"/usr/lib/android-sdk",
	}
	if home != "" {
		candidates = append(candidates, filepath.Join(home, "Android", "Sdk"), filepath.Join(home, "android-sdk"), filepath.Join(home, "Library", "Android", "sdk"))
	}
	if managed != "" {
		candidates = append(candidates, managed)
	}
	seen := map[string]bool{}
	var roots []string
	for _, candidate := range candidates {
		root := absPath(candidate)
		if root == "" || seen[root] {
			continue
		}
		seen[root] = true
		roots = append(roots, root)
	}
	// Prefer a root that already contains any Android SDK tooling.
	bestScore := -1
	for _, root := range roots {
		score := 0
		if fileExecutable(filepath.Join(root, "emulator", "emulator")) {
			score += 4
		}
		if fileExecutable(filepath.Join(root, "platform-tools", "adb")) {
			score += 2
		}
		if findInRoot(root, "cmdline-tools", "bin/sdkmanager") != "" {
			score += 3
		}
		if findInRoot(root, "platforms", "") != "" || dirExists(filepath.Join(root, "platforms")) {
			score++
		}
		if len(listSystemImages(root)) > 0 {
			score += 2
		}
		if score > 0 && (bestScore < 0 || score > bestScore) {
			bestScore = score
			info.Root = root
		}
	}
	// Fall back to tools on PATH before using a fresh managed SDK directory.
	if info.Root == "" {
		if path, err := exec.LookPath("sdkmanager"); err == nil {
			derived := deriveRootFromTool(path)
			if derived != "" && dirExists(filepath.Join(derived, "cmdline-tools")) {
				info.Root = derived
			}
		}
	}
	if info.Root == "" {
		path, _ := exec.LookPath("adb")
		if path != "" {
			derived := deriveRootFromTool(path)
			if derived != "" && dirExists(derived) {
				info.Root = derived
			}
		}
	}
	if info.Root == "" {
		root := absPath(cfg.AndroidSDK)
		if root == "" {
			root = managed
		}
		if root == "" {
			root = "/tmp/ks-agent-android-sdk"
		}
		info.Root = root
	}
	fillSDKPaths(&info)
	return info
}

func fillSDKPaths(info *sdkInfo) {
	root := info.Root
	if root == "" {
		return
	}
	if info.ADB == "" {
		p := filepath.Join(root, "platform-tools", "adb")
		if fileExecutable(p) {
			info.ADB = p
		}
	}
	if info.ADB == "" {
		if p, err := exec.LookPath("adb"); err == nil {
			info.ADB = p
		}
	}
	if info.Emulator == "" {
		p := filepath.Join(root, "emulator", "emulator")
		if fileExecutable(p) {
			info.Emulator = p
		}
	}
	if info.SDKManager == "" {
		info.SDKManager = findSDKManager(root)
	}
	if info.AVDManager == "" {
		info.AVDManager = findAVDManager(root, info.SDKManager)
	}
	if info.AVDName == "" {
		info.Image, info.ImageAPI, info.ImageTag = chooseSystemImage(root)
		info.AVDName = avdNameFor(info.ImageAPI, info.ImageTag)
	}
}

func deriveRootFromTool(path string) string {
	real, err := filepath.EvalSymlinks(path)
	if err == nil {
		path = real
	}
	dir := filepath.Dir(path)
	// .../platform-tools/adb -> SDK root
	if filepath.Base(dir) == "platform-tools" {
		return filepath.Dir(dir)
	}
	// .../emulator/emulator -> SDK root
	if filepath.Base(dir) == "emulator" {
		return filepath.Dir(dir)
	}
	// .../cmdline-tools/<version>/bin/sdkmanager -> SDK root
	for i := 0; i < 5; i++ {
		if filepath.Base(dir) == "cmdline-tools" || filepath.Base(dir) == "tools" {
			return filepath.Dir(dir)
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			break
		}
		dir = parent
	}
	return ""
}

func findInRoot(root, dirName, suffix string) string {
	base := filepath.Join(root, dirName)
	if suffix == "" {
		if dirExists(base) {
			return base
		}
		return ""
	}
	pattern := filepath.Join(base, "*", suffix)
	matches, _ := filepath.Glob(pattern)
	matches = append(matches, filepath.Join(base, suffix))
	valid := make([]string, 0, len(matches))
	for _, match := range matches {
		if fileExecutable(match) {
			valid = append(valid, match)
		}
	}
	if len(valid) == 0 {
		return ""
	}
	sort.Slice(valid, func(i, j int) bool {
		// Prefer the "latest" folder, otherwise newer version names.
		iLatest := strings.Contains(valid[i], string(filepath.Separator)+"latest"+string(filepath.Separator))
		jLatest := strings.Contains(valid[j], string(filepath.Separator)+"latest"+string(filepath.Separator))
		if iLatest != jLatest {
			return iLatest
		}
		return valid[i] > valid[j]
	})
	return valid[0]
}

func findSDKManager(root string) string {
	if p := findInRoot(root, "cmdline-tools", "bin/sdkmanager"); p != "" {
		return p
	}
	if p := filepath.Join(root, "tools", "bin", "sdkmanager"); fileExecutable(p) {
		return p
	}
	if p, err := exec.LookPath("sdkmanager"); err == nil {
		return p
	}
	return ""
}

func findAVDManager(root, sdkManager string) string {
	if sdkManager != "" {
		candidate := filepath.Join(filepath.Dir(sdkManager), "avdmanager")
		if fileExecutable(candidate) {
			return candidate
		}
	}
	if p := findInRoot(root, "cmdline-tools", "bin/avdmanager"); p != "" {
		return p
	}
	if p := filepath.Join(root, "tools", "bin", "avdmanager"); fileExecutable(p) {
		return p
	}
	if p, err := exec.LookPath("avdmanager"); err == nil {
		return p
	}
	return ""
}

type systemImage struct {
	Package string
	API     int
	Tag     string
	ABI     string
	Path    string
}

var imageDirPattern = regexp.MustCompile(`^android-(\d+)$`)

func listSystemImages(root string) []systemImage {
	base := filepath.Join(root, "system-images")
	if !dirExists(base) {
		return nil
	}
	var out []systemImage
	apis, _ := os.ReadDir(base)
	for _, apiEntry := range apis {
		if !apiEntry.IsDir() {
			continue
		}
		match := imageDirPattern.FindStringSubmatch(apiEntry.Name())
		if match == nil {
			continue
		}
		api, _ := strconv.Atoi(match[1])
		tags, _ := os.ReadDir(filepath.Join(base, apiEntry.Name()))
		for _, tagEntry := range tags {
			if !tagEntry.IsDir() {
				continue
			}
			abis, _ := os.ReadDir(filepath.Join(base, apiEntry.Name(), tagEntry.Name()))
			for _, abiEntry := range abis {
				if !abiEntry.IsDir() {
					continue
				}
				if abiEntry.Name() != "x86_64" && abiEntry.Name() != "arm64-v8a" {
					continue
				}
				dir := filepath.Join(base, apiEntry.Name(), tagEntry.Name(), abiEntry.Name())
				if !fileExecutable(filepath.Join(dir, "system.img")) && !fileExecutable(filepath.Join(dir, "system.img.qcow2")) {
					// Some images ship sparse/system.img files differently; accept any non-empty directory with build.prop.
					if !fileExecutable(filepath.Join(dir, "build.prop")) {
						continue
					}
				}
				out = append(out, systemImage{
					Package: fmt.Sprintf("system-images;android-%d;%s;%s", api, tagEntry.Name(), abiEntry.Name()),
					API:     api,
					Tag:     tagEntry.Name(),
					ABI:     abiEntry.Name(),
					Path:    dir,
				})
			}
		}
	}
	return out
}

func chooseSystemImage(root string) (string, int, string) {
	envImage := strings.TrimSpace(os.Getenv("KS_ANDROID_IMAGE"))
	images := listSystemImages(root)
	if envImage != "" {
		if parsed, api, tag, ok := parseImagePackage(envImage); ok {
			for _, img := range images {
				if img.Package == parsed {
					return img.Package, img.API, img.Tag
				}
			}
			return parsed, api, tag
		}
	}
	if len(images) == 0 {
		return "system-images;android-35;default;x86_64", 35, "default"
	}
	sort.SliceStable(images, func(i, j int) bool {
		return imageScore(images[i]) > imageScore(images[j])
	})
	chosen := images[0]
	return chosen.Package, chosen.API, chosen.Tag
}

func imageScore(img systemImage) int {
	score := 0
	if img.ABI == "x86_64" {
		score += 100
	} else {
		score += 10
	}
	switch img.Tag {
	case "default":
		score += 40
	case "google_apis":
		score += 25
	default:
		score += 5
	}
	// Prefer a recent but small image; API 35 and 34 are the default download targets.
	switch {
	case img.API == 35:
		score += 20
	case img.API == 34:
		score += 18
	case img.API >= 30 && img.API <= 36:
		score += 10
	default:
		score += 2
	}
	return score
}

func parseImagePackage(pkg string) (string, int, string, bool) {
	parts := strings.Split(strings.TrimSpace(pkg), ";")
	if len(parts) != 4 || parts[0] != "system-images" {
		return "", 35, "default", false
	}
	match := imageDirPattern.FindStringSubmatch(parts[1])
	if match == nil {
		return "", 35, "default", false
	}
	api, err := strconv.Atoi(match[1])
	if err != nil || api <= 0 {
		return "", 35, "default", false
	}
	return strings.TrimSpace(pkg), api, parts[2], true
}

var avdNameSanitizer = regexp.MustCompile(`[^a-zA-Z0-9_]+`)

func avdNameFor(api int, tag string) string {
	if api <= 0 {
		api = 35
	}
	cleanTag := avdNameSanitizer.ReplaceAllString(tag, "_")
	return fmt.Sprintf("ks_preview_api%d_%s", api, strings.Trim(cleanTag, "_"))
}

func dirExists(path string) bool {
	st, err := os.Stat(path)
	return err == nil && st.IsDir()
}

func detectKVM() (bool, string) {
	file, err := os.OpenFile("/dev/kvm", os.O_RDWR, 0)
	if err == nil {
		_ = file.Close()
		return true, "KVM hardware acceleration"
	}
	if _, statErr := os.Stat("/dev/kvm"); statErr != nil {
		return false, "Software emulation (TCG) — /dev/kvm is not available"
	}
	return false, "Software emulation (TCG) — /dev/kvm is not accessible to this user"
}

func softAccelerationNote() string {
	return "KVM acceleration is unavailable, so the Android emulator uses slow software emulation (TCG). Boot can take several minutes and frames may update slowly. Add your user to the kvm group (or grant /dev/kvm access) for fast hardware-accelerated preview."
}

func envWithSDK(info sdkInfo, extra ...string) []string {
	overrides := map[string]bool{
		"ANDROID_HOME":              true,
		"ANDROID_SDK_ROOT":          true,
		"ANDROID_AVD_HOME":          true,
		"ANDROID_I_WANT_MY_TCG":     true,
		"ANDROID_EMULATOR_USE_SYSTEM_LIBS": false,
	}
	var out []string
	for _, item := range os.Environ() {
		key := item
		if idx := strings.IndexByte(item, '='); idx >= 0 {
			key = item[:idx]
		}
		if overrides[key] {
			continue
		}
		if strings.HasPrefix(key, "ANDROID_") && (key == "ANDROID_AVD_HOME" || key == "ANDROID_SDK_ROOT" || key == "ANDROID_HOME" || key == "ANDROID_I_WANT_MY_TCG") {
			continue
		}
		out = append(out, item)
	}
	if info.Root != "" {
		out = append(out, "ANDROID_HOME="+info.Root, "ANDROID_SDK_ROOT="+info.Root)
	}
	if info.AVDHome != "" {
		out = append(out, "ANDROID_AVD_HOME="+info.AVDHome)
	}
	out = append(out, extra...)
	return out
}

func toolEnv(info sdkInfo) []string {
	env := envWithSDK(info)
	pathParts := []string{}
	if info.Root != "" {
		pathParts = append(pathParts,
			filepath.Join(info.Root, "platform-tools"),
			filepath.Join(info.Root, "emulator"),
			filepath.Join(info.Root, "cmdline-tools", "latest", "bin"),
		)
	}
	if current := os.Getenv("PATH"); current != "" {
		pathParts = append(pathParts, current)
	}
	return append(env, "PATH="+strings.Join(pathParts, string(os.PathListSeparator)))
}

func ensureAndroidHome() error {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return nil
	}
	dir := filepath.Join(home, ".android")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("cannot create %s: %w", dir, err)
	}
	return nil
}

func ensureSDKAndAVD(ctx context.Context, cfg *config.Config, logf func(string)) (sdkInfo, error) {
	info := discoverSDK(cfg)
	if logf == nil {
		logf = func(string) {}
	}
	if info.Root == "" {
		return info, errors.New("cannot determine Android SDK directory")
	}
	targetImage := strings.TrimSpace(os.Getenv("KS_ANDROID_IMAGE"))
	if targetImage == "" {
		targetImage, _, _, _ = chooseSystemImage(info.Root)
		if targetImage == "" {
			targetImage = "system-images;android-35;default;x86_64"
		}
	}

	if info.SDKManager == "" {
		logf("Android SDK command-line tools not found; downloading them on demand")
		if err := downloadCommandlineTools(ctx, info.Root, logf); err != nil {
			return info, fmt.Errorf("cannot install Android SDK command-line tools: %w", err)
		}
		fillSDKPaths(&info)
		if info.SDKManager == "" {
			return info, errors.New("Android SDK command-line tools were downloaded but sdkmanager was not found")
		}
	}
	if info.ADB == "" || info.Emulator == "" || len(listSystemImages(info.Root)) == 0 {
		if _, err := exec.LookPath("java"); err != nil {
			if javaHome := os.Getenv("JAVA_HOME"); javaHome == "" || !fileExecutable(filepath.Join(javaHome, "bin", "java")) {
				return info, errors.New("Java (JDK 17+) is required to install Android SDK components; install a JDK or set JAVA_HOME")
			}
		}
		logf("Accepting Android SDK licenses")
		_, _ = runManagedCommand(ctx, info, info.SDKManager, []string{"--sdk_root=" + info.Root, "--licenses"}, strings.Repeat("y\n", 80), logf)
		var missing []string
		if info.Emulator == "" {
			missing = append(missing, "emulator")
		}
		if info.ADB == "" {
			missing = append(missing, "platform-tools")
		}
		needImage := len(listSystemImages(info.Root)) == 0
		if needImage {
			missing = append(missing, targetImage)
		}
		if len(missing) > 0 {
			logf("Installing Android SDK components: " + strings.Join(missing, ", "))
			output, err := runManagedCommand(ctx, info, info.SDKManager, append([]string{"--sdk_root=" + info.Root}, missing...), strings.Repeat("y\n", 40), logf)
			if err != nil && ctx.Err() == nil {
				logf("sdkmanager failed: " + tailText(output, 1500))
				if needImage {
					fallbacks := []string{
						"system-images;android-35;default;x86_64",
						"system-images;android-34;default;x86_64",
						"system-images;android-35;google_apis;x86_64",
						"system-images;34;default;x86_64",
					}
					for _, fallback := range fallbacks {
						if fallback == targetImage {
							continue
						}
						logf("Retrying with fallback Android system image: " + fallback)
						out2, err2 := runManagedCommand(ctx, info, info.SDKManager, []string{"--sdk_root=" + info.Root, fallback}, strings.Repeat("y\n", 40), logf)
						if err2 == nil {
							err = nil
							output = out2
							break
						}
						logf("Fallback image failed: " + tailText(out2, 800))
					}
				}
				if err != nil {
					return info, fmt.Errorf("cannot install Android SDK components: %w: %s", err, tailText(output, 1200))
				}
			}
			fillSDKPaths(&info)
		}
	}
	if ctx.Err() != nil {
		return info, ctx.Err()
	}
	if info.Emulator == "" {
		return info, errors.New("Android emulator binary is missing after SDK setup")
	}
	if info.ADB == "" {
		return info, errors.New("adb is missing after Android SDK setup")
	}
	if info.Image == "" || len(listSystemImages(info.Root)) == 0 {
		return info, errors.New("no Android system image is installed")
	}
	if err := ensureAVD(ctx, cfg, &info, logf); err != nil {
		return info, err
	}
	if err := ensureAndroidHome(); err != nil {
		logf(err.Error())
	}
	fillSDKPaths(&info)
	return info, nil
}

func runManagedCommand(ctx context.Context, info sdkInfo, name string, args []string, stdin string, logf func(string)) (string, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Env = toolEnv(info)
	if stdin != "" {
		cmd.Stdin = strings.NewReader(stdin)
	}
	var out tailBuffer
	out.max = 256 * 1024
	cmd.Stdout = &out
	cmd.Stderr = &out
	err := cmd.Run()
	if ctx.Err() != nil {
		return out.String(), ctx.Err()
	}
	return out.String(), err
}

func downloadCommandlineTools(ctx context.Context, root string, logf func(string)) error {
	url := strings.TrimSpace(os.Getenv("KS_ANDROID_CMDLINE_TOOLS_URL"))
	if url == "" {
		url = defaultCommandlineToolsURL
	}
	if err := os.MkdirAll(root, 0o755); err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	client := &http.Client{Timeout: 20 * time.Minute}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("download returned HTTP %d", resp.StatusCode)
	}
	tmp, err := os.CreateTemp("", "ks-cmdline-tools-*.zip")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer os.Remove(tmpName)
	written, err := io.Copy(tmp, io.LimitReader(resp.Body, 512*1024*1024))
	if closeErr := tmp.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	if written < 1024*1024 {
		return fmt.Errorf("downloaded command-line tools archive is too small (%d bytes)", written)
	}
	logf(fmt.Sprintf("Extracting Android command-line tools (%d MB)", written/(1024*1024)))
	archive, err := zip.OpenReader(tmpName)
	if err != nil {
		return err
	}
	defer archive.Close()
	target := filepath.Join(root, "cmdline-tools", "latest")
	_ = os.RemoveAll(target)
	if err := os.MkdirAll(target, 0o755); err != nil {
		return err
	}
	prefix := "cmdline-tools/"
	for _, file := range archive.File {
		name := strings.TrimPrefix(file.Name, "./")
		if !strings.HasPrefix(name, prefix) && name != "cmdline-tools" {
			continue
		}
		rel := strings.TrimPrefix(name, prefix)
		rel = filepath.Clean(filepath.FromSlash(rel))
		if rel == "." || rel == "" {
			continue
		}
		dest := filepath.Join(target, rel)
		if !strings.HasPrefix(dest, target+string(filepath.Separator)) {
			continue
		}
		if file.FileInfo().IsDir() {
			if err := os.MkdirAll(dest, 0o755); err != nil {
				return err
			}
			continue
		}
		if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
			return err
		}
		src, err := file.Open()
		if err != nil {
			return err
		}
		mode := file.Mode()
		if mode&0o111 == 0 && strings.Contains(filepath.ToSlash(rel), "/bin/") {
			mode |= 0o755
		}
		if mode == 0 {
			mode = 0o644
		}
		dst, err := os.OpenFile(dest, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, mode)
		if err != nil {
			src.Close()
			return err
		}
		_, copyErr := io.Copy(dst, src)
		closeErr := dst.Close()
		src.Close()
		if copyErr != nil {
			return copyErr
		}
		if closeErr != nil {
			return closeErr
		}
	}
	// The archive root is named cmdline-tools/; its contents must live in latest/.
	script := filepath.Join(target, "bin", "sdkmanager")
	if !fileExecutable(script) {
		return errors.New("downloaded archive did not contain cmdline-tools/bin/sdkmanager")
	}
	return nil
}

func ensureAVD(ctx context.Context, cfg *config.Config, info *sdkInfo, logf func(string)) error {
	if info.AVDHome == "" {
		info.AVDHome = filepath.Join(absPath(cfg.ConfigDir), "android", "avd")
	}
	if info.AVDName == "" {
		info.AVDName = avdNameFor(info.ImageAPI, info.ImageTag)
	}
	if err := os.MkdirAll(info.AVDHome, 0o755); err != nil {
		return fmt.Errorf("cannot create AVD directory: %w", err)
	}
	avdDir := filepath.Join(info.AVDHome, info.AVDName+".avd")
	configPath := filepath.Join(avdDir, "config.ini")
	iniPath := filepath.Join(info.AVDHome, info.AVDName+".ini")
	imageDir := ""
	if img, _, _, _ := parseImagePackage(info.Image); img != "" {
		parts := strings.Split(img, ";")
		if len(parts) == 4 {
			imageDir = filepath.Join(info.Root, "system-images", parts[1], parts[2], parts[3])
		}
	}
	needCreate := !fileExecutable(configPath) || !fileExecutable(iniPath)
	if !needCreate {
		raw, _ := os.ReadFile(configPath)
		text := string(raw)
		if imageDir != "" && !strings.Contains(text, "image.sysdir.1=") {
			needCreate = true
		}
		// Recreate when the configured image no longer exists.
		if imageDir != "" && !dirExists(imageDir) {
			needCreate = true
		}
	}
	if needCreate {
		if info.AVDManager == "" {
			return errors.New("avdmanager is not available in the Android SDK")
		}
		logf("Creating Android Virtual Device " + info.AVDName)
		_ = os.RemoveAll(avdDir)
		_ = os.Remove(iniPath)
		args := []string{"create", "avd", "-n", info.AVDName, "-k", info.Image, "-d", "pixel_5", "--force", "--path", avdDir}
		cmd := exec.CommandContext(ctx, info.AVDManager, args...)
		cmd.Env = toolEnv(*info)
		cmd.Stdin = strings.NewReader("no\n")
		var out tailBuffer
		cmd.Stdout = &out
		cmd.Stderr = &out
		err := cmd.Run()
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err != nil {
			return fmt.Errorf("cannot create AVD: %w: %s", err, tailText(out.String(), 1200))
		}
	}
	if !fileExecutable(configPath) {
		return errors.New("AVD config.ini was not created")
	}
	ramMB := cfg.AndroidRAMMB
	if ramMB <= 0 {
		ramMB = 2048
	}
	cores := cfg.AndroidCores
	if cores <= 0 {
		cores = 2
	}
	updates := map[string]string{
		"hw.lcd.width":                   "720",
		"hw.lcd.height":                  "1280",
		"hw.lcd.density":                 "320",
		"hw.ramSize":                     strconv.Itoa(ramMB),
		"hw.cpu.ncore":                   strconv.Itoa(cores),
		"hw.gpu.enabled":                 "yes",
		"hw.gpu.mode":                    "swiftshader_indirect",
		"hw.keyboard":                    "yes",
		"hw.camera.back":                 "none",
		"hw.camera.front":                "none",
		"showDeviceFrame":                "no",
		"disk.dataPartition.size":        "4G",
		"fastboot.forceColdBoot":         "yes",
		"fastboot.forceFastBoot":         "no",
		"playstore.enabled":              "no",
	}
	if imageDir != "" {
		rel, err := filepath.Rel(info.Root, imageDir)
		if err == nil && !strings.HasPrefix(rel, "..") {
			updates["image.sysdir.1"] = filepath.ToSlash(rel) + "/"
		}
	}
	if err := updateINI(configPath, updates); err != nil {
		return fmt.Errorf("cannot update AVD config: %w", err)
	}
	return nil
}

func updateINI(path string, updates map[string]string) error {
	raw, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	lines := strings.Split(string(raw), "\n")
	seen := map[string]bool{}
	var out []string
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") || strings.HasPrefix(trimmed, ";") {
			out = append(out, line)
			continue
		}
		idx := strings.IndexByte(trimmed, '=')
		if idx <= 0 {
			out = append(out, line)
			continue
		}
		key := strings.TrimSpace(trimmed[:idx])
		if value, ok := updates[key]; ok {
			out = append(out, key+"="+value)
			seen[key] = true
		} else {
			out = append(out, line)
		}
	}
	keys := make([]string, 0, len(updates))
	for key := range updates {
		if !seen[key] {
			keys = append(keys, key)
		}
	}
	sort.Strings(keys)
	for _, key := range keys {
		out = append(out, key+"="+updates[key])
	}
	text := strings.Join(out, "\n")
	if !strings.HasSuffix(text, "\n") {
		text += "\n"
	}
	return os.WriteFile(path, []byte(text), 0o644)
}

func tailText(text string, max int) string {
	text = strings.TrimSpace(text)
	if max > 0 && len(text) > max {
		text = text[len(text)-max:]
	}
	return text
}
