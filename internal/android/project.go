package android

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"ks-agent/internal/apperr"
)

type LaunchOptions struct {
	Module   string `json:"module"`
	APK      string `json:"apk"`
	Package  string `json:"package"`
	Activity string `json:"activity"`
	Reuse    bool   `json:"reuse"`
}

type artifact struct {
	APKPath     string
	PackageName string
	Activity    string
	Module      string
	UpdatedAt   time.Time
}

type projectInfo struct {
	IsAndroid bool
	Root      string
	Module    string
	ModuleDir string
	Note      string
}

var excludedAndroidDirs = map[string]bool{
	".git": true, ".gradle": true, ".idea": true, "node_modules": true,
	"build": true, "dist": true, "target": true, "out": true, "vendor": true,
	".next": true, ".nuxt": true, ".venv": true, "venv": true,
}

func fileExists(path string) bool {
	st, err := os.Stat(path)
	return err == nil && !st.IsDir()
}

func absPathClean(value string) string {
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

func detectProject(projectPath string) projectInfo {
	root := absPathClean(projectPath)
	info := projectInfo{Root: root}
	if root == "" || !dirExists(root) {
		info.Note = "No Android Gradle project detected: project folder not found."
		return info
	}
	androidRoot := ""
	if looksLikeAndroidRoot(root) {
		androidRoot = root
	} else {
		androidRoot = findAndroidSubdir(root)
	}
	if androidRoot == "" {
		info.Note = "No Android Gradle project detected. Android Preview can still boot the emulator; add a Gradle Android project with an assembleDebug variant to launch an app."
		return info
	}
	module, moduleDir := detectModule(androidRoot)
	info.IsAndroid = true
	info.Root = androidRoot
	info.Module = module
	info.ModuleDir = moduleDir
	rel, err := filepath.Rel(root, androidRoot)
	display := "."
	if err == nil && rel != "." {
		display = filepath.ToSlash(rel)
	}
	if module != "" {
		info.Note = fmt.Sprintf("Detected Android Gradle project in %s (module :%s).", display, module)
	} else {
		info.Note = fmt.Sprintf("Detected Android Gradle project in %s.", display)
	}
	return info
}

func looksLikeAndroidRoot(dir string) bool {
	if !dirExists(dir) {
		return false
	}
	if fileExists(filepath.Join(dir, "settings.gradle")) || fileExists(filepath.Join(dir, "settings.gradle.kts")) {
		return true
	}
	buildFile := gradleBuildFile(dir)
	if buildFile == "" {
		return false
	}
	if fileExists(filepath.Join(dir, "gradlew")) {
		return true
	}
	if fileExists(filepath.Join(dir, "src", "main", "AndroidManifest.xml")) {
		return true
	}
	raw, err := os.ReadFile(buildFile)
	if err != nil {
		return false
	}
	text := strings.ToLower(string(raw))
	return strings.Contains(text, "com.android") || strings.Contains(text, "android.application") || strings.Contains(text, "applicationid") || strings.Contains(text, "android {") || strings.Contains(text, "android{")
}

func findAndroidSubdir(root string) string {
	rootDepth := strings.Count(filepath.Clean(root), string(filepath.Separator))
	var matches []string
	_ = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if !d.IsDir() {
			return nil
		}
		if path == root {
			return nil
		}
		rel, relErr := filepath.Rel(root, path)
		if relErr != nil {
			return filepath.SkipDir
		}
		depth := len(strings.Split(filepath.ToSlash(rel), "/"))
		if depth > 2 || excludedAndroidDirs[d.Name()] || strings.HasPrefix(d.Name(), ".") {
			return filepath.SkipDir
		}
		if looksLikeAndroidRoot(path) {
			matches = append(matches, path)
			return filepath.SkipDir
		}
		return nil
	})
	if len(matches) == 0 {
		return ""
	}
	sort.SliceStable(matches, func(i, j int) bool {
		ai := strings.EqualFold(filepath.Base(matches[i]), "android")
		aj := strings.EqualFold(filepath.Base(matches[j]), "android")
		if ai != aj {
			return ai
		}
		di := strings.Count(filepath.Clean(matches[i]), string(filepath.Separator)) - rootDepth
		dj := strings.Count(filepath.Clean(matches[j]), string(filepath.Separator)) - rootDepth
		if di != dj {
			return di < dj
		}
		return matches[i] < matches[j]
	})
	return matches[0]
}

func gradleBuildFile(dir string) string {
	for _, name := range []string{"build.gradle", "build.gradle.kts"} {
		path := filepath.Join(dir, name)
		if fileExists(path) {
			return path
		}
	}
	return ""
}

var gradleIncludeLineRE = regexp.MustCompile(`(?m)^\s*include\b[^\n]*`)
var quotedStringRE = regexp.MustCompile(`["']([^"']+)["']`)

func gradleIncludes(settingsPath string) []string {
	raw, err := os.ReadFile(settingsPath)
	if err != nil {
		return nil
	}
	text := string(raw)
	lines := gradleIncludeLineRE.FindAllString(text, -1)
	// Also handle multi-line include lists with a trailing comma.
	for _, line := range strings.Split(text, "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "include") && strings.HasSuffix(trimmed, ",") {
			lines = append(lines, line)
		}
	}
	seen := map[string]bool{}
	var mods []string
	for _, line := range lines {
		for _, match := range quotedStringRE.FindAllStringSubmatch(line, -1) {
			parsed, err := normalizeModule(match[1])
			if err != nil || parsed == "" || seen[parsed] {
				continue
			}
			seen[parsed] = true
			mods = append(mods, parsed)
		}
	}
	return mods
}

var modulePartRE = regexp.MustCompile(`^[A-Za-z0-9_.-]+$`)

func normalizeModule(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", nil
	}
	raw = strings.ReplaceAll(raw, "\\", "/")
	raw = strings.ReplaceAll(raw, "/", ":")
	raw = strings.TrimPrefix(raw, ":")
	if raw == "" {
		return "", fmt.Errorf("invalid Gradle module name")
	}
	parts := strings.Split(raw, ":")
	for _, part := range parts {
		if part == "" || part == "." || part == ".." || strings.Contains(part, "..") || !modulePartRE.MatchString(part) {
			return "", fmt.Errorf("invalid Gradle module name %q", raw)
		}
	}
	return strings.Join(parts, ":"), nil
}

func moduleDirectory(root, module string) string {
	if module == "" {
		return root
	}
	return filepath.Join(root, filepath.FromSlash(strings.ReplaceAll(module, ":", "/")))
}

func gradleModuleScore(dir string) int {
	buildFile := gradleBuildFile(dir)
	if dir == "" || buildFile == "" {
		return 0
	}
	raw, err := os.ReadFile(buildFile)
	if err != nil {
		return 0
	}
	score := 0
	inBlockComment := false
	for _, rawLine := range strings.Split(string(raw), "\n") {
		line := strings.TrimSpace(rawLine)
		if inBlockComment {
			if idx := strings.Index(line, "*/"); idx >= 0 {
				line = strings.TrimSpace(line[idx+2:])
				inBlockComment = false
			} else {
				continue
			}
		}
		if strings.HasPrefix(line, "/*") {
			if idx := strings.Index(line, "*/"); idx >= 0 {
				line = strings.TrimSpace(line[idx+2:])
			} else {
				inBlockComment = true
				continue
			}
		}
		if line == "" || strings.HasPrefix(line, "//") || strings.HasPrefix(line, "*") {
			continue
		}
		lower := strings.ToLower(line)
		if strings.Contains(lower, "applicationid") {
			score += 10
		}
		if strings.Contains(lower, "com.android.application") && !strings.Contains(lower, "apply false") {
			score += 10
		} else if strings.Contains(lower, "android.application") && !strings.Contains(lower, "apply false") {
			score += 8
		}
		if strings.Contains(lower, "namespace") {
			score += 2
		}
	}
	if fileExists(filepath.Join(dir, "src", "main", "AndroidManifest.xml")) {
		score += 2
	}
	return score
}

func detectModule(root string) (string, string) {
	var includes []string
	for _, name := range []string{"settings.gradle", "settings.gradle.kts"} {
		includes = append(includes, gradleIncludes(filepath.Join(root, name))...)
	}
	bestModule := ""
	bestScore := gradleModuleScore(root)
	bestDir := root
	if bestScore == 0 {
		bestModule = ""
		bestDir = ""
	}
	// Prefer explicitly included application modules over the root project on ties.
	resolve := []string{}
	for _, rel := range includes {
		resolve = append(resolve, rel)
	}
	for _, rel := range resolve {
		dir := moduleDirectory(root, rel)
		if !dirExists(dir) {
			continue
		}
		score := gradleModuleScore(dir)
		if score > 0 {
			score++
		}
		if score > bestScore || (score == bestScore && score > 0 && rel != "") {
			bestScore = score
			bestModule = rel
			bestDir = dir
		}
	}
	if bestScore > 0 {
		return bestModule, bestDir
	}
	// Fall back to conventional Android module names when plugin detection is ambiguous.
	for _, rel := range includes {
		dir := moduleDirectory(root, rel)
		if !dirExists(dir) {
			continue
		}
		base := strings.ToLower(filepath.Base(dir))
		if base == "app" || base == "androidapp" || base == "application" {
			return rel, dir
		}
	}
	for _, rel := range includes {
		dir := moduleDirectory(root, rel)
		if gradleBuildFile(dir) != "" {
			return rel, dir
		}
	}
	if gradleBuildFile(root) != "" || fileExists(filepath.Join(root, "src", "main", "AndroidManifest.xml")) {
		return "", root
	}
	return "", root
}

var (
	packageNameRE     = regexp.MustCompile(`^[A-Za-z][A-Za-z0-9_]*(\.[A-Za-z][A-Za-z0-9_]*)+$`)
	activityNameRE    = regexp.MustCompile(`^[A-Za-z0-9_.$]+$`)
	applicationIDRE   = regexp.MustCompile(`(?m)\bapplicationId\s*(?:=\s*)?["']([^"']+)["']`)
	namespaceGradleRE = regexp.MustCompile(`(?m)\bnamespace\s*(?:=\s*)?["']([^"']+)["']`)
	manifestPkgRE     = regexp.MustCompile(`\bpackage\s*=\s*["']([^"']+)["']`)
	manifestActRE     = regexp.MustCompile(`(?s)<activity[ \t\r\n/][^>]*?android:name\s*=\s*["']([^"']+)["'][^>]*>(.*?)</activity>`)
	manifestAliasRE   = regexp.MustCompile(`(?s)<activity-alias\b[^>]*android:name\s*=\s*["']([^"']+)["'][^>]*>(.*?)</activity-alias>`)
	selfClosingTagRE  = regexp.MustCompile(`(?s)<(activity|activity-alias)\b([^>]*?)/>`)
	badgingPkgRE      = regexp.MustCompile(`package:\s+name='([^']+)'`)
	badgingActRE      = regexp.MustCompile(`launchable-activity:\s+name='([^']+)'`)
)

func validPackageName(value string) bool {
	return packageNameRE.MatchString(strings.TrimSpace(value))
}

func normalizeActivityName(value string) (string, bool) {
	value = strings.TrimSpace(value)
	if value == "" {
		return "", true
	}
	if strings.Contains(value, "/") {
		parts := strings.SplitN(value, "/", 2)
		if !validPackageName(parts[0]) {
			return "", false
		}
		act := strings.TrimSpace(parts[1])
		if act == "" {
			return "", false
		}
		if strings.HasPrefix(act, ".") {
			if !activityNameRE.MatchString(act[1:]) {
				return "", false
			}
		} else if !activityNameRE.MatchString(act) {
			return "", false
		}
		return parts[0] + "/" + act, true
	}
	if !activityNameRE.MatchString(value) {
		return "", false
	}
	return value, true
}

func componentFor(pkg, activity string) string {
	pkg = strings.TrimSpace(pkg)
	activity = strings.TrimSpace(activity)
	if pkg == "" {
		return activity
	}
	if strings.Contains(activity, "/") {
		return activity
	}
	if activity == "" {
		return pkg
	}
	if strings.HasPrefix(activity, ".") {
		return pkg + "/" + activity
	}
	if strings.HasPrefix(activity, pkg+".") {
		return pkg + "/" + activity
	}
	if strings.Contains(activity, ".") {
		return pkg + "/" + activity
	}
	return pkg + "/" + pkg + "." + activity
}

func gradlePackageInfo(moduleDir string) (pkg, namespace string) {
	buildFile := gradleBuildFile(moduleDir)
	if buildFile == "" {
		return "", ""
	}
	raw, err := os.ReadFile(buildFile)
	if err != nil {
		return "", ""
	}
	text := string(raw)
	if m := applicationIDRE.FindStringSubmatch(text); m != nil && validPackageName(m[1]) {
		pkg = strings.TrimSpace(m[1])
	}
	if m := namespaceGradleRE.FindStringSubmatch(text); m != nil && validPackageName(m[1]) {
		namespace = strings.TrimSpace(m[1])
	}
	return pkg, namespace
}

func manifestPackageInfo(moduleDir string) (pkg, activity string) {
	path := filepath.Join(moduleDir, "src", "main", "AndroidManifest.xml")
	raw, err := os.ReadFile(path)
	if err != nil {
		return "", ""
	}
	text := string(raw)
	if m := manifestPkgRE.FindStringSubmatch(text); m != nil && validPackageName(m[1]) {
		pkg = strings.TrimSpace(m[1])
	}
	activity = findLauncherActivity(text)
	return pkg, activity
}

func findLauncherActivity(manifest string) string {
	// Normalize self-closing activity tags so the block regexes below see an
	// explicit empty body instead of swallowing the following element.
	manifest = selfClosingTagRE.ReplaceAllString(manifest, "<$1$2></$1>")
	check := func(re *regexp.Regexp) string {
		for _, match := range re.FindAllStringSubmatch(manifest, -1) {
			body := match[2]
			if strings.Contains(body, "android.intent.action.MAIN") && strings.Contains(body, "android.intent.category.LAUNCHER") {
				name := strings.TrimSpace(match[1])
				if _, ok := normalizeActivityName(name); ok && name != "" {
					return name
				}
			}
		}
		return ""
	}
	if act := check(manifestActRE); act != "" {
		return act
	}
	return check(manifestAliasRE)
}

func findToolVersioned(root, toolDir, toolName string) string {
	base := filepath.Join(root, toolDir)
	matches, _ := filepath.Glob(filepath.Join(base, "*", toolName))
	valid := make([]string, 0, len(matches))
	for _, match := range matches {
		if fileExecutable(match) {
			valid = append(valid, match)
		}
	}
	if len(valid) == 0 {
		return ""
	}
	sort.Slice(valid, func(i, j int) bool { return versionCompare(valid[i], valid[j]) > 0 })
	return valid[0]
}

func versionCompare(a, b string) int {
	av := strings.Split(filepath.Base(filepath.Dir(a)), ".")
	bv := strings.Split(filepath.Base(filepath.Dir(b)), ".")
	max := len(av)
	if len(bv) > max {
		max = len(bv)
	}
	for i := 0; i < max; i++ {
		var ai, bi int
		if i < len(av) {
			ai, _ = strconv.Atoi(av[i])
		}
		if i < len(bv) {
			bi, _ = strconv.Atoi(bv[i])
		}
		if ai != bi {
			if ai > bi {
				return 1
			}
			return -1
		}
	}
	if a < b {
		return -1
	}
	if a > b {
		return 1
	}
	return 0
}

func apkBadging(info sdkInfo, apkPath string) (pkg, activity string) {
	root := info.Root
	if root == "" {
		root = "/"
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	for _, tool := range []string{findToolVersioned(root, "build-tools", "aapt2"), findToolVersioned(root, "build-tools", "aapt")} {
		if tool == "" {
			continue
		}
		cmd := exec.CommandContext(ctx, tool, "dump", "badging", apkPath)
		cmd.Env = toolEnv(info)
		out, err := cmd.Output()
		if err != nil {
			continue
		}
		text := string(out)
		if m := badgingPkgRE.FindStringSubmatch(text); m != nil && validPackageName(m[1]) {
			pkg = strings.TrimSpace(m[1])
		}
		if m := badgingActRE.FindStringSubmatch(text); m != nil {
			if act, ok := normalizeActivityName(m[1]); ok {
				activity = act
			}
		}
		if pkg != "" {
			return pkg, activity
		}
	}
	return "", ""
}

func resolveArtifactMetadata(info sdkInfo, apkPath, moduleDir string, opts LaunchOptions) (string, string, error) {
	pkg := strings.TrimSpace(opts.Package)
	activity := strings.TrimSpace(opts.Activity)
	if pkg != "" && !validPackageName(pkg) {
		return "", "", apperr.BadRequest("invalid Android package name %q", pkg)
	}
	if activity != "" {
		normalized, ok := normalizeActivityName(activity)
		if !ok {
			return "", "", apperr.BadRequest("invalid Android activity name %q", activity)
		}
		activity = normalized
	}
	badgePkg, badgeAct := apkBadging(info, apkPath)
	if pkg == "" {
		pkg = badgePkg
	}
	if activity == "" {
		activity = badgeAct
	}
	gPkg, gNamespace := gradlePackageInfo(moduleDir)
	mPkg, mAct := manifestPackageInfo(moduleDir)
	if pkg == "" {
		if gPkg != "" {
			pkg = gPkg
		} else if mPkg != "" {
			pkg = mPkg
		} else {
			pkg = gNamespace
		}
	}
	if activity == "" {
		activity = mAct
	}
	if pkg == "" {
		return "", "", apperr.BadRequest("could not determine the application package name from the APK or Gradle config; pass \"package\" explicitly")
	}
	if err := validateLaunchMetadata(pkg, activity); err != nil {
		return "", "", err
	}
	return pkg, activity, nil
}

func validateLaunchMetadata(pkg, activity string) error {
	if !validPackageName(pkg) {
		return apperr.BadRequest("invalid Android package name %q", pkg)
	}
	if activity != "" {
		if _, ok := normalizeActivityName(activity); !ok {
			return apperr.BadRequest("invalid Android activity name %q", activity)
		}
	}
	return nil
}

func (m *Manager) resolveAPKPath(projectPath string, pi projectInfo, requested string) (string, error) {
	requested = strings.TrimSpace(requested)
	if requested == "" {
		return "", nil
	}
	if strings.ContainsRune(requested, 0) {
		return "", apperr.BadRequest("invalid APK path")
	}
	var candidates []string
	if filepath.IsAbs(requested) {
		candidates = []string{filepath.Clean(requested)}
	} else {
		candidates = []string{
			filepath.Join(projectPath, filepath.FromSlash(requested)),
			filepath.Join(pi.Root, filepath.FromSlash(requested)),
		}
	}
	projectAbs := absPathClean(projectPath)
	for _, candidate := range candidates {
		abs := absPathClean(candidate)
		if abs == "" || !isPathInside(projectAbs, abs) {
			continue
		}
		st, err := os.Stat(abs)
		if err != nil || st.IsDir() {
			continue
		}
		if !strings.HasSuffix(strings.ToLower(abs), ".apk") {
			return "", apperr.BadRequest("APK file must have the .apk extension")
		}
		return abs, nil
	}
	return "", apperr.BadRequest("APK not found inside the project: %s", requested)
}

func isPathInside(root, child string) bool {
	root = filepath.Clean(root)
	child = filepath.Clean(child)
	rel, err := filepath.Rel(root, child)
	if err != nil {
		return false
	}
	return rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)))
}

func gradleInvocation(root string) (string, []string, error) {
	wrapper := filepath.Join(root, "gradlew")
	if st, err := os.Stat(wrapper); err == nil && !st.IsDir() {
		if st.Mode()&0o111 != 0 {
			return wrapper, nil, nil
		}
		return "sh", []string{wrapper}, nil
	}
	if path, err := exec.LookPath("gradle"); err == nil {
		return path, nil, nil
	}
	return "", nil, errors.New("Gradle wrapper (gradlew) was not found and Gradle is not installed on PATH")
}

func javaHomeForBuild() string {
	if home := strings.TrimSpace(os.Getenv("JAVA_HOME")); home != "" {
		if fileExecutable(filepath.Join(home, "bin", "java")) {
			return home
		}
	}
	if path, err := exec.LookPath("java"); err == nil {
		real := path
		if resolved, err := filepath.EvalSymlinks(path); err == nil {
			real = resolved
		}
		// .../bin/java -> JAVA_HOME
		binDir := filepath.Dir(real)
		if filepath.Base(binDir) == "bin" {
			return filepath.Dir(binDir)
		}
	}
	jvmDir := "/usr/lib/jvm"
	entries, err := os.ReadDir(jvmDir)
	if err == nil {
		type jdk struct {
			path  string
			score int
		}
		var jdks []jdk
		for _, entry := range entries {
			if !entry.IsDir() {
				continue
			}
			home := filepath.Join(jvmDir, entry.Name())
			if !fileExecutable(filepath.Join(home, "bin", "java")) {
				continue
			}
			score := 0
			name := strings.ToLower(entry.Name())
			for _, pref := range []string{"java-21", "java-17", "java-11", "jdk-21", "jdk-17", "jdk-11", "temurin-21", "temurin-17"} {
				if strings.Contains(name, pref) {
					score += 10
				}
			}
			if strings.Contains(name, "jre") {
				score -= 5
			}
			jdks = append(jdks, jdk{home, score})
		}
		if len(jdks) > 0 {
			sort.SliceStable(jdks, func(i, j int) bool { return jdks[i].score > jdks[j].score })
			return jdks[0].path
		}
	}
	return ""
}

type streamLogWriter struct {
	mu   sync.Mutex
	logf func(string)
	buf  []byte
	tail *tailBuffer
}

func (w *streamLogWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	n := len(p)
	w.buf = append(w.buf, p...)
	for {
		idx := strings.IndexByte(string(w.buf), '\n')
		if idx < 0 {
			break
		}
		line := strings.TrimRight(string(w.buf[:idx]), "\r")
		w.buf = w.buf[idx+1:]
		if w.tail != nil {
			_, _ = w.tail.Write([]byte(line + "\n"))
		}
		if w.logf != nil && strings.TrimSpace(line) != "" {
			w.logf(line)
		}
	}
	if len(w.buf) > 64*1024 {
		w.buf = w.buf[len(w.buf)-64*1024:]
	}
	return n, nil
}

func (w *streamLogWriter) Flush() {
	w.mu.Lock()
	defer w.mu.Unlock()
	line := strings.TrimRight(string(w.buf), "\r\n")
	w.buf = nil
	if strings.TrimSpace(line) == "" {
		return
	}
	if w.tail != nil {
		_, _ = w.tail.Write([]byte(line + "\n"))
	}
	if w.logf != nil {
		w.logf(line)
	}
}

func (m *Manager) ensureBuildSDK(ctx context.Context, logf func(string)) (sdkInfo, error) {
	logf("Checking Android SDK and Gradle toolchain")
	info, err := ensureSDKAndAVD(ctx, m.cfg, logf)
	if err != nil {
		return info, err
	}
	return info, nil
}

func (m *Manager) buildAPK(ctx context.Context, projectPath string, opts LaunchOptions, logf func(string)) (artifact, error) {
	if logf == nil {
		logf = func(string) {}
	}
	if ctx.Err() != nil {
		return artifact{}, ctx.Err()
	}
	pi := detectProject(projectPath)
	module, err := normalizeModule(opts.Module)
	if err != nil {
		return artifact{}, apperr.BadRequest("%s", err.Error())
	}
	if module == "" && strings.TrimSpace(opts.Module) == "" {
		module = pi.Module
	}
	if strings.TrimSpace(opts.APK) != "" {
		apkPath, err := m.resolveAPKPath(projectPath, pi, opts.APK)
		if err != nil {
			return artifact{}, err
		}
		info := discoverSDK(m.cfg)
		moduleDir := pi.ModuleDir
		if moduleDir == "" {
			moduleDir = pi.Root
		}
		pkg, activity, err := resolveArtifactMetadata(info, apkPath, moduleDir, opts)
		if err != nil {
			return artifact{}, err
		}
		logf("Using prebuilt APK: " + apkPath)
		return artifact{APKPath: apkPath, PackageName: pkg, Activity: activity, Module: module, UpdatedAt: time.Now()}, nil
	}
	if !pi.IsAndroid {
		return artifact{}, apperr.BadRequest("No Android Gradle project detected in this project. Add a Gradle Android project or pass an explicit \"apk\" path.")
	}
	if module != "" {
		if !dirExists(moduleDirectory(pi.Root, module)) {
			return artifact{}, apperr.BadRequest("Gradle module :%s was not found under %s", module, pi.Root)
		}
	}
	info, err := m.ensureBuildSDK(ctx, logf)
	if err != nil {
		return artifact{}, err
	}
	gradleCmd, baseArgs, err := gradleInvocation(pi.Root)
	if err != nil {
		return artifact{}, apperr.BadRequest("%s", err.Error())
	}
	javaHome := javaHomeForBuild()
	if javaHome == "" {
		return artifact{}, apperr.BadRequest("Java (JDK 17+) is required to build Android apps; install a JDK or set JAVA_HOME")
	}
	task := "assembleDebug"
	if module != "" {
		task = ":" + module + ":assembleDebug"
	}
	args := append(append([]string{}, baseArgs...), task, "--console=plain", "--no-daemon")
	timeoutSec := m.cfg.AndroidBuildTimeoutSec
	if timeoutSec <= 0 {
		timeoutSec = 600
	}
	buildCtx, cancel := context.WithTimeout(ctx, time.Duration(timeoutSec)*time.Second)
	defer cancel()
	cmd := exec.CommandContext(buildCtx, gradleCmd, args...)
	cmd.Dir = pi.Root
	env := toolEnv(info)
	env = append(env, "JAVA_HOME="+javaHome, "GRADLE_OPTS=-Dorg.gradle.daemon=false")
	cmd.Env = env
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		if cmd.Process == nil {
			return nil
		}
		return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	}
	cmd.WaitDelay = 5 * time.Second
	var tail tailBuffer
	tail.max = 64 * 1024
	writer := &streamLogWriter{logf: logf, tail: &tail}
	cmd.Stdout = writer
	cmd.Stderr = writer
	displayTask := "./gradlew"
	if gradleCmd != "sh" && filepath.Base(gradleCmd) == "gradlew" {
		displayTask = "./gradlew"
	} else if gradleCmd == "sh" {
		displayTask = "./gradlew"
	} else {
		displayTask = "gradle"
	}
	logf(fmt.Sprintf("Building Android app: %s %s", displayTask, strings.Join(args, " ")))
	err = cmd.Run()
	writer.Flush()
	if err != nil {
		if ctx.Err() != nil {
			return artifact{}, ctx.Err()
		}
		if errors.Is(buildCtx.Err(), context.DeadlineExceeded) {
			return artifact{}, apperr.BadRequest("Gradle build timed out after %ds", timeoutSec)
		}
		return artifact{}, apperr.BadRequest("Gradle build failed: %v\n%s", err, tailText(tail.String(), 2500))
	}
	moduleDir := pi.ModuleDir
	if module != "" {
		moduleDir = moduleDirectory(pi.Root, module)
	}
	if moduleDir == "" {
		moduleDir = pi.Root
	}
	apkPath, err := findBuiltAPK(moduleDir)
	if err != nil {
		return artifact{}, err
	}
	pkg, activity, err := resolveArtifactMetadata(info, apkPath, moduleDir, opts)
	if err != nil {
		return artifact{}, err
	}
	logf("Built APK: " + apkPath)
	return artifact{APKPath: apkPath, PackageName: pkg, Activity: activity, Module: module, UpdatedAt: time.Now()}, nil
}

func findBuiltAPK(moduleDir string) (string, error) {
	base := filepath.Join(moduleDir, "build", "outputs", "apk")
	var apks []string
	_ = filepath.WalkDir(base, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		name := d.Name()
		lower := strings.ToLower(name)
		if !strings.HasSuffix(lower, ".apk") {
			return nil
		}
		if strings.Contains(lower, "androidtest") || strings.Contains(strings.ToLower(filepath.ToSlash(path)), "/androidtest/") {
			return nil
		}
		apks = append(apks, path)
		return nil
	})
	if len(apks) == 0 {
		return "", apperr.BadRequest("Gradle build succeeded but no debug APK was found under %s", base)
	}
	type candidate struct {
		path string
		mod  time.Time
		rank int
	}
	var cands []candidate
	for _, apk := range apks {
		st, err := os.Stat(apk)
		if err != nil {
			continue
		}
		lower := strings.ToLower(filepath.ToSlash(apk))
		rank := 0
		if strings.Contains(lower, "/debug/") || strings.Contains(strings.ToLower(filepath.Base(apk)), "debug") {
			rank += 10
		}
		if strings.HasSuffix(strings.ToLower(filepath.Base(apk)), "-debug.apk") || strings.ToLower(filepath.Base(apk)) == "app-debug.apk" {
			rank += 5
		}
		cands = append(cands, candidate{apk, st.ModTime(), rank})
	}
	if len(cands) == 0 {
		return "", apperr.BadRequest("Gradle build succeeded but the debug APK could not be read")
	}
	sort.SliceStable(cands, func(i, j int) bool {
		if cands[i].rank != cands[j].rank {
			return cands[i].rank > cands[j].rank
		}
		if !cands[i].mod.Equal(cands[j].mod) {
			return cands[i].mod.After(cands[j].mod)
		}
		return cands[i].path < cands[j].path
	})
	return cands[0].path, nil
}
