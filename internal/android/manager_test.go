package android

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"ks-agent/internal/config"
)

func TestDetectProjectAndroidRoot(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "settings.gradle.kts"), []byte(`include(":app")`), 0o644); err != nil {
		t.Fatal(err)
	}
	appDir := filepath.Join(root, "app")
	if err := os.MkdirAll(appDir, 0o755); err != nil {
		t.Fatal(err)
	}
	build := `plugins { id("com.android.application") }
android {
    defaultConfig {
        applicationId = "com.example.demo"
    }
}
`
	if err := os.WriteFile(filepath.Join(appDir, "build.gradle.kts"), []byte(build), 0o644); err != nil {
		t.Fatal(err)
	}
	info := detectProject(root)
	if !info.IsAndroid {
		t.Fatalf("expected Android project, got %+v", info)
	}
	if info.Module != "app" {
		t.Fatalf("module = %q, want app", info.Module)
	}
	if info.ModuleDir != appDir {
		t.Fatalf("module dir = %q, want %q", info.ModuleDir, appDir)
	}
}

func TestDetectProjectAndroidSubdir(t *testing.T) {
	root := t.TempDir()
	androidDir := filepath.Join(root, "android")
	appDir := filepath.Join(androidDir, "app")
	if err := os.MkdirAll(appDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(androidDir, "settings.gradle"), []byte("include ':app'\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(appDir, "build.gradle"), []byte("apply plugin: 'com.android.application'\nandroid { }\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	info := detectProject(root)
	if !info.IsAndroid {
		t.Fatalf("expected Android project in subdir, got %+v", info)
	}
	if info.Root != androidDir {
		t.Fatalf("root = %q, want %q", info.Root, androidDir)
	}
	if info.Module != "app" {
		t.Fatalf("module = %q, want app", info.Module)
	}
}

func TestDetectProjectPlainFolder(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "package.json"), []byte("{}"), 0o644); err != nil {
		t.Fatal(err)
	}
	info := detectProject(root)
	if info.IsAndroid {
		t.Fatalf("expected non-Android project, got %+v", info)
	}
	if info.Note == "" {
		t.Fatal("expected a note for non-Android projects")
	}
}

func TestGradlePackageInfo(t *testing.T) {
	moduleDir := t.TempDir()
	build := `android {
    namespace = "com.example.app"
    defaultConfig {
        applicationId "com.example.app"
    }
}
`
	if err := os.WriteFile(filepath.Join(moduleDir, "build.gradle"), []byte(build), 0o644); err != nil {
		t.Fatal(err)
	}
	pkg, namespace := gradlePackageInfo(moduleDir)
	if pkg != "com.example.app" {
		t.Fatalf("package = %q", pkg)
	}
	if namespace != "com.example.app" {
		t.Fatalf("namespace = %q", namespace)
	}
}

func TestFindLauncherActivity(t *testing.T) {
	manifest := `<?xml version="1.0"?>
<manifest package="com.example.app">
  <application>
    <activity android:name=".OtherActivity" />
    <activity android:name=".MainActivity">
      <intent-filter>
        <action android:name="android.intent.action.MAIN" />
        <category android:name="android.intent.category.LAUNCHER" />
      </intent-filter>
    </activity>
  </application>
</manifest>`
	if got := findLauncherActivity(manifest); got != ".MainActivity" {
		t.Fatalf("launcher activity = %q", got)
	}
}

func TestComponentFor(t *testing.T) {
	cases := map[string]string{
		"":              "com.example.app",
		".Main":         "com.example.app/.Main",
		".MainActivity": "com.example.app/.MainActivity",
		"MainActivity":  "com.example.app/com.example.app.MainActivity",
		"com.example.app/com.example.app.MainActivity": "com.example.app/com.example.app.MainActivity",
	}
	for activity, want := range cases {
		if got := componentFor("com.example.app", activity); got != want {
			t.Fatalf("componentFor(%q) = %q, want %q", activity, got, want)
		}
	}
}

func TestNormalizeModule(t *testing.T) {
	if got, err := normalizeModule("app"); err != nil || got != "app" {
		t.Fatalf("normalizeModule(app) = %q, %v", got, err)
	}
	if got, err := normalizeModule(":feature:app"); err != nil || got != "feature:app" {
		t.Fatalf("normalizeModule(:feature:app) = %q, %v", got, err)
	}
	if got, err := normalizeModule("feature/app"); err != nil || got != "feature:app" {
		t.Fatalf("normalizeModule(feature/app) = %q, %v", got, err)
	}
	for _, bad := range []string{"..", "app;rm", "a b", ": :"} {
		if _, err := normalizeModule(bad); err == nil {
			t.Fatalf("normalizeModule(%q) expected error", bad)
		}
	}
	if got, err := normalizeModule(""); err != nil || got != "" {
		t.Fatalf("normalizeModule(empty) = %q, %v", got, err)
	}
}

func TestValidateLaunchOptions(t *testing.T) {
	opts := LaunchOptions{Module: "app", Package: "com.example.app", Activity: ".MainActivity"}
	if err := validateLaunchOptions(&opts); err != nil {
		t.Fatalf("valid options rejected: %v", err)
	}
	if opts.Module != "app" {
		t.Fatalf("module = %q", opts.Module)
	}
	bad := LaunchOptions{Module: "a..b"}
	if err := validateLaunchOptions(&bad); err == nil {
		t.Fatal("expected module error")
	}
	bad = LaunchOptions{Package: "not a package"}
	if err := validateLaunchOptions(&bad); err == nil {
		t.Fatal("expected package error")
	}
	bad = LaunchOptions{Activity: "bad name; rm -rf /"}
	if err := validateLaunchOptions(&bad); err == nil {
		t.Fatal("expected activity error")
	}
}

func TestValidateLaunchMetadata(t *testing.T) {
	if err := validateLaunchMetadata("", ""); err == nil {
		t.Fatal("expected missing package error")
	}
	if err := validateLaunchMetadata("com.example.app", ""); err != nil {
		t.Fatalf("package without activity should be valid: %v", err)
	}
	if err := validateLaunchMetadata("com.example.app", ".MainActivity"); err != nil {
		t.Fatalf("valid metadata rejected: %v", err)
	}
	if err := validateLaunchMetadata("com.example.app", "Main;shutdown"); err == nil {
		t.Fatal("expected invalid activity error")
	}
}

func TestKeyCodeFor(t *testing.T) {
	if code, ok := keyCodeFor("Back"); !ok || code != "KEYCODE_BACK" {
		t.Fatalf("keyCodeFor(Back) = %q, %v", code, ok)
	}
	if code, ok := keyCodeFor("home"); !ok || code != "KEYCODE_HOME" {
		t.Fatalf("keyCodeFor(home) = %q, %v", code, ok)
	}
	if _, ok := keyCodeFor("shutdown -h now"); ok {
		t.Fatal("unexpected key accepted")
	}
	if _, ok := keyCodeFor(""); ok {
		t.Fatal("empty key accepted")
	}
}

func TestValidateTextInput(t *testing.T) {
	if err := validateTextInput("hello world"); err != nil {
		t.Fatalf("valid text rejected: %v", err)
	}
	if err := validateTextInput(""); err == nil {
		t.Fatal("empty text accepted")
	}
	if err := validateTextInput(strings.Repeat("a", 2001)); err == nil {
		t.Fatal("overlong text accepted")
	}
	if err := validateTextInput("line\nbreak"); err == nil {
		t.Fatal("control character accepted")
	}
}

func TestEscapeAndroidInputText(t *testing.T) {
	if got := escapeAndroidInputText("hello world"); got != "hello%sworld" {
		t.Fatalf("escape = %q", got)
	}
	if got := escapeAndroidInputText("it's"); got != `it'\''s` {
		t.Fatalf("escape quote = %q", got)
	}
}

func TestValidatePoint(t *testing.T) {
	if err := validatePoint(0, 0, 720, 1280); err != nil {
		t.Fatalf("origin rejected: %v", err)
	}
	if err := validatePoint(720, 0, 720, 1280); err == nil {
		t.Fatal("out-of-bounds x accepted")
	}
	if err := validatePoint(0, 1280, 720, 1280); err == nil {
		t.Fatal("out-of-bounds y accepted")
	}
	if err := validatePoint(-1, 5, 720, 1280); err == nil {
		t.Fatal("negative coordinate accepted")
	}
}

func TestDecodeRawScreenshot(t *testing.T) {
	w, h := 4, 3
	var data bytes.Buffer
	_ = binary.Write(&data, binary.LittleEndian, uint32(w))
	_ = binary.Write(&data, binary.LittleEndian, uint32(h))
	_ = binary.Write(&data, binary.LittleEndian, uint32(1))
	_ = binary.Write(&data, binary.LittleEndian, uint32(1))
	for i := 0; i < w*h; i++ {
		data.Write([]byte{byte(i), byte(i + 1), byte(i + 2), 255})
	}
	img, err := decodeRawScreenshot(data.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	if img.Bounds().Dx() != w || img.Bounds().Dy() != h {
		t.Fatalf("bounds = %v", img.Bounds())
	}
	if img.RGBAAt(1, 0) != (color.RGBA{1, 2, 3, 255}) {
		t.Fatalf("pixel = %v", img.RGBAAt(1, 0))
	}
	if _, err := decodeRawScreenshot([]byte{1, 2, 3}); err == nil {
		t.Fatal("short data accepted")
	}
}

func TestDecodeScreenshotPNG(t *testing.T) {
	src := image.NewRGBA(image.Rect(0, 0, 5, 2))
	src.Set(0, 0, color.RGBA{10, 20, 30, 255})
	var buf bytes.Buffer
	if err := png.Encode(&buf, src); err != nil {
		t.Fatal(err)
	}
	img, err := decodeScreenshot(buf.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	if img.Bounds().Dx() != 5 || img.Bounds().Dy() != 2 {
		t.Fatalf("bounds = %v", img.Bounds())
	}
	if img.RGBAAt(0, 0) != (color.RGBA{10, 20, 30, 255}) {
		t.Fatalf("pixel = %v", img.RGBAAt(0, 0))
	}
}

func TestEncodeJPEGRoundTrip(t *testing.T) {
	src := image.NewRGBA(image.Rect(0, 0, 8, 8))
	src.Set(2, 2, color.RGBA{200, 100, 50, 255})
	data, err := encodeJPEG(src, 82)
	if err != nil {
		t.Fatal(err)
	}
	if len(data) < 4 || data[0] != 0xff || data[1] != 0xd8 {
		t.Fatalf("not a JPEG: % x", data[:4])
	}
}

func TestManagerStatusWithoutSession(t *testing.T) {
	cfg := &config.Config{}
	m := New(cfg)
	t.Cleanup(m.Close)
	st := m.Status("proj-1", t.TempDir())
	if st.Status != "stopped" {
		t.Fatalf("status = %q", st.Status)
	}
	if st.Token != "" {
		t.Fatal("token must be empty without a session")
	}
	if st.StreamPath != "" {
		t.Fatalf("stream path = %q", st.StreamPath)
	}
	if m.Token("proj-1") != "" {
		t.Fatal("token must be empty without a session")
	}
	if m.ValidateToken("proj-1", "anything") {
		t.Fatal("token validation must fail without a session")
	}
}

func TestManagerStopWithoutSession(t *testing.T) {
	m := New(&config.Config{})
	t.Cleanup(m.Close)
	st := m.Stop("missing")
	if st.Status != "stopped" {
		t.Fatalf("status = %q", st.Status)
	}
}

func TestManagerReleaseForRunNoSession(t *testing.T) {
	m := New(&config.Config{})
	t.Cleanup(m.Close)
	m.ReleaseForRun("missing", "run-1")
}

func TestManagerReleaseForRunKeepsSessionForPreviewUI(t *testing.T) {
	m := New(&config.Config{})
	t.Cleanup(m.Close)
	ctx, cancel := context.WithCancel(context.Background())
	projectPath := t.TempDir()
	s := &session{
		projectID:   "proj-1",
		projectPath: projectPath,
		token:       "preview-token",
		status:      "running",
		stage:       "emulator ready",
		width:       720,
		height:      1280,
		lastActive:  time.Now(),
		runID:       "run-1",
		ctx:         ctx,
		cancel:      cancel,
	}
	m.mu.Lock()
	m.sessions[s.projectID] = s
	m.mu.Unlock()

	m.ReleaseForRun("proj-1", "run-1")

	st := m.Status("proj-1", projectPath)
	if st.Status != "running" {
		t.Fatalf("status after run release = %q, want running", st.Status)
	}
	if m.Token("proj-1") != "preview-token" {
		t.Fatal("preview token must remain available for the UI after a run finishes")
	}
}

func TestSanitizeFilePart(t *testing.T) {
	if got := sanitizeFilePart("../evil name!"); got != "evilname" {
		t.Fatalf("sanitize = %q", got)
	}
	if got := sanitizeFilePart("///"); got != "project" {
		t.Fatalf("sanitize = %q", got)
	}
}

func TestHasExplicitLaunchTarget(t *testing.T) {
	if hasExplicitLaunchTarget(LaunchOptions{}) {
		t.Fatal("empty launch options should not be explicit")
	}
	if hasExplicitLaunchTarget(LaunchOptions{Reuse: true}) {
		t.Fatal("reuse alone should not be explicit")
	}
	for _, opts := range []LaunchOptions{
		{APK: "app.apk"},
		{Module: "app"},
		{Package: "com.example.app"},
		{Activity: ".MainActivity"},
	} {
		if !hasExplicitLaunchTarget(opts) {
			t.Fatalf("options %+v should be explicit", opts)
		}
	}
}

func TestLaunchSessionNonAndroidStartsEmulatorHome(t *testing.T) {
	m := New(&config.Config{})
	t.Cleanup(m.Close)
	projectDir := t.TempDir()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	s := &session{
		projectID:      "proj",
		projectPath:    projectDir,
		status:         "stopped",
		stage:          "idle",
		androidProject: true,
		ctx:            ctx,
		cancel:         cancel,
	}
	err := m.launchSession(s, context.Background(), projectDir, LaunchOptions{})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("expected canceled emulator start, got %v", err)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.stage != "starting emulator" {
		t.Fatalf("stage = %q, want starting emulator", s.stage)
	}
	if s.androidProject {
		t.Fatal("androidProject should be false for a plain folder")
	}
	if strings.Contains(s.output.String(), "building APK") {
		t.Fatalf("unexpected build attempt: %s", s.output.String())
	}
}

func TestTailBuffer(t *testing.T) {
	var buf tailBuffer
	buf.max = 8
	buf.Write([]byte("abcdef"))
	buf.Write([]byte("ghijklmn"))
	if got := buf.String(); got != "ghijklmn" {
		t.Fatalf("tail = %q", got)
	}
}
