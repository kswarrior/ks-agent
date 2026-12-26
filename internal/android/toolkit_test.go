package android

import (
	"context"
	"encoding/json"
	"errors"
	"image"
	"image/color"
	"image/jpeg"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"ks-agent/internal/config"
	"ks-agent/internal/media"
)

const (
	projectIDForTests = "proj-toolkit"
)

type fakeADB struct {
	mu      sync.Mutex
	calls   [][]string
	handler func(args []string) (string, error)
}

func (f *fakeADB) run(ctx context.Context, timeout time.Duration, info sdkInfo, args ...string) (string, error) {
	f.mu.Lock()
	f.calls = append(f.calls, append([]string(nil), args...))
	handler := f.handler
	f.mu.Unlock()
	if handler != nil {
		return handler(args)
	}
	return "", nil
}

func (f *fakeADB) reset() {
	f.mu.Lock()
	f.calls = nil
	f.mu.Unlock()
}

func (f *fakeADB) lines() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]string, 0, len(f.calls))
	for _, call := range f.calls {
		out = append(out, strings.Join(call, " "))
	}
	return out
}

func (f *fakeADB) saw(parts ...string) bool {
	line := strings.Join(parts, " ")
	for _, call := range f.lines() {
		if strings.Contains(call, line) {
			return true
		}
	}
	return false
}

func (f *fakeADB) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.calls)
}

type toolkitFixture struct {
	m   *Manager
	s   *session
	root string
	adb *fakeADB
	png []byte
}

func testPNG(t *testing.T) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 4, 3))
	img.Set(1, 1, color.RGBA{R: 200, G: 40, B: 20, A: 255})
	data, err := encodePNG(img)
	if err != nil {
		t.Fatalf("encodePNG: %v", err)
	}
	// encodePNG is in package source; keep the variable used in case of build
	// tags/refactors.
	return data
}

func readyTestEmulator() *emulator {
	return &emulator{
		serial:   "emulator-5554",
		ready:    true,
		info:     sdkInfo{ADB: "adb"},
		owned:    false,
		done:     make(chan struct{}),
		stopDone: make(chan struct{}),
	}
}

func newToolkitFixture(t *testing.T, handler func([]string) (string, error)) *toolkitFixture {
	t.Helper()
	root := t.TempDir()
	m := New(&config.Config{})
	t.Cleanup(m.Close)
	ctx, cancel := context.WithCancel(context.Background())
	s := &session{
		projectID:   projectIDForTests,
		projectPath: root,
		token:       "toolkit-token",
		status:      "running",
		stage:       "emulator ready",
		width:       720,
		height:      1280,
		lastActive:  time.Now(),
		ctx:         ctx,
		cancel:      cancel,
	}
	m.installEmu(readyTestEmulator())
	m.mu.Lock()
	m.sessions[s.projectID] = s
	m.mu.Unlock()
	// Launch()/Install() call ensureEmulatorReady directly rather than through
	// ensureToolEmulator; keep a ready fake emulator from attempting real SDK
	// discovery.
	m.ensureHook = func(context.Context, *session, func(string)) error { return nil }
	adb := &fakeADB{handler: handler}
	m.adbRun = adb.run
	png := testPNG(t)
	m.rawCapture = func(context.Context, sdkInfo, string) ([]byte, error) { return png, nil }
	return &toolkitFixture{m: m, s: s, root: root, adb: adb, png: png}
}

func (f *toolkitFixture) opts(args map[string]any) ToolOptions {
	return ToolOptions{ProjectID: f.s.projectID, ProjectPath: f.root, Args: args}
}

func (f *toolkitFixture) status() (string, string) {
	st := f.m.Status(f.s.projectID, f.root)
	return st.Status, st.Stage
}

func TestToolkitLazyEnsureAndSessionHealth(t *testing.T) {
	root := t.TempDir()
	m := New(&config.Config{})
	t.Cleanup(m.Close)
	ensureCalls := 0
	m.ensureHook = func(ctx context.Context, s *session, logf func(string)) error {
		ensureCalls++
		m.installEmu(readyTestEmulator())
		return nil
	}
	adb := &fakeADB{handler: func(args []string) (string, error) {
		line := strings.Join(args, " ")
		if strings.Contains(line, "pm list packages") {
			return "package:com.example.beta\npackage:com.example.alpha\n", nil
		}
		return "", nil
	}}
	m.adbRun = adb.run

	out := m.ExecuteTool(context.Background(), "android_apps", ToolOptions{
		ProjectID: projectIDForTests, ProjectPath: root, Args: map[string]any{"action": "list"},
	})
	if !out.OK {
		t.Fatalf("list failed: %+v", out)
	}
	if !strings.Contains(out.Output, "Installed packages (2)") ||
		!strings.Contains(out.Output, "com.example.alpha") || !strings.Contains(out.Output, "com.example.beta") {
		t.Fatalf("unexpected list output: %s", out.Output)
	}
	if ensureCalls != 1 {
		t.Fatalf("ensure calls = %d, want 1", ensureCalls)
	}
	if !adb.saw("-s", "emulator-5554", "shell", "pm", "list", "packages", "-3") {
		t.Fatalf("expected lazy-serial adb list call, got %v", adb.lines())
	}
	st := m.Status(projectIDForTests, root)
	if st.Status != "running" || st.Stage != "emulator ready" || st.Serial != "emulator-5554" {
		t.Fatalf("session after lazy ensure = %+v", st)
	}

	// A second tool call reuses the already-running emulator.
	out = m.ExecuteTool(context.Background(), "android_apps", ToolOptions{
		ProjectID: projectIDForTests, ProjectPath: root, Args: map[string]any{"action": "list"},
	})
	if !out.OK || ensureCalls != 1 {
		t.Fatalf("second call ok=%v ensure=%d out=%s", out.OK, ensureCalls, out.Output)
	}

	// Tool-level failures must not mark the preview session as crashed.
	adb.handler = func(args []string) (string, error) {
		return "", errors.New("pm failed")
	}
	out = m.ExecuteTool(context.Background(), "android_apps", ToolOptions{
		ProjectID: projectIDForTests, ProjectPath: root, Args: map[string]any{"action": "list"},
	})
	if out.OK || !strings.Contains(out.Output, "Cannot list Android packages") {
		t.Fatalf("expected tool-level failure, got %+v", out)
	}
	st = m.Status(projectIDForTests, root)
	if st.Status != "running" || st.Stage != "emulator ready" || st.Error != nil {
		t.Fatalf("pipeline failure marked session unhealthy: %+v", st)
	}
	if strings.Contains(strings.ToLower(st.Output), "error") {
		// Output may contain no error line; error text should remain empty.
	}
}

func TestToolkitEnsureFailureMarksSessionError(t *testing.T) {
	root := t.TempDir()
	m := New(&config.Config{})
	t.Cleanup(m.Close)
	m.ensureHook = func(ctx context.Context, s *session, logf func(string)) error {
		return errors.New("android sdk missing")
	}
	out := m.ExecuteTool(context.Background(), "android_apps", ToolOptions{
		ProjectID: projectIDForTests, ProjectPath: root, Args: map[string]any{"action": "list"},
	})
	if out.OK || !strings.Contains(out.Output, "android sdk missing") {
		t.Fatalf("unexpected ensure failure output: %+v", out)
	}
	st := m.Status(projectIDForTests, root)
	if st.Status != "error" || st.Stage != "error" || st.Error == nil || !strings.Contains(*st.Error, "android sdk missing") {
		t.Fatalf("ensure failure status = %+v", st)
	}
}

func TestToolkitSessionBecomesReadyWhenAttachingToReadyEmulator(t *testing.T) {
	root := t.TempDir()
	m := New(&config.Config{})
	t.Cleanup(m.Close)
	ctx, cancel := context.WithCancel(context.Background())
	s := &session{
		projectID: projectIDForTests, projectPath: root, token: "tok",
		status: "starting", stage: "preparing", width: 720, height: 1280,
		lastActive: time.Now(), ctx: ctx, cancel: cancel,
	}
	m.installEmu(readyTestEmulator())
	m.mu.Lock()
	m.sessions[s.projectID] = s
	m.mu.Unlock()
	m.ensureHook = func(context.Context, *session, func(string)) error {
		t.Fatal("ensureHook must not run when a ready emulator exists")
		return nil
	}
	m.adbRun = (&fakeADB{handler: func(args []string) (string, error) {
		return "package:com.example.app\n", nil
	}}).run
	out := m.ExecuteTool(context.Background(), "android_apps", ToolOptions{
		ProjectID: projectIDForTests, ProjectPath: root, Args: map[string]any{"action": "list"},
	})
	if !out.OK {
		t.Fatalf("list failed: %+v", out)
	}
	st := m.Status(projectIDForTests, root)
	if st.Status != "running" || st.Stage != "emulator ready" || st.Serial != "emulator-5554" || st.ReadyAt == nil {
		t.Fatalf("attached session = %+v", st)
	}
}

func TestAndroidScreenScreenshotMediaAndVision(t *testing.T) {
	f := newToolkitFixture(t, nil)

	out := f.m.ExecuteTool(context.Background(), "android_screen", f.opts(map[string]any{
		"action":     "screenshot",
		"output_dir": "shots/custom",
	}))
	if !out.OK {
		t.Fatalf("screenshot failed: %+v", out)
	}
	if !strings.Contains(out.Output, "@@KS_MEDIA@@") || !strings.Contains(out.Output, "shots/custom/android-screen-") {
		t.Fatalf("screenshot output missing marker/path: %s", out.Output)
	}
	if !strings.Contains(out.Output, "(4x3,") {
		t.Fatalf("screenshot dimensions missing: %s", out.Output)
	}
	lines := strings.Split(out.Output, "\n")
	var relPath string
	for _, line := range lines {
		if strings.HasPrefix(line, media.MarkerPrefix) {
			var marker media.Marker
			if err := json.Unmarshal([]byte(strings.TrimPrefix(line, media.MarkerPrefix)), &marker); err != nil {
				t.Fatalf("marker JSON: %v", err)
			}
			relPath = marker.Path
			if marker.Type != "image" || marker.Title == "" {
				t.Fatalf("unexpected marker: %+v", marker)
			}
		}
	}
	if relPath == "" || !strings.HasPrefix(relPath, "shots/custom/") {
		t.Fatalf("marker path = %q", relPath)
	}
	data, err := os.ReadFile(filepath.Join(f.root, filepath.FromSlash(relPath)))
	if err != nil {
		t.Fatalf("saved screenshot read: %v", err)
	}
	img, err := jpeg.Decode(strings.NewReader(string(data)))
	if err != nil {
		t.Fatalf("saved screenshot is not JPEG: %v", err)
	}
	if img.Bounds().Dx() != 4 || img.Bounds().Dy() != 3 {
		t.Fatalf("saved dimensions = %v", img.Bounds())
	}

	// Default location.
	f.adb.reset()
	out = f.m.ExecuteTool(context.Background(), "android_screen", f.opts(map[string]any{"action": "capture"}))
	if !out.OK || !strings.Contains(out.Output, ".ks-agent/media/android/android-screen-") {
		t.Fatalf("default screenshot output = %+v", out)
	}

	// Path traversal must be refused.
	for _, dir := range []string{"../escape", "/tmp/absolute", ".ks-agent/../../escape"} {
		out = f.m.ExecuteTool(context.Background(), "android_screen", f.opts(map[string]any{
			"action": "screenshot", "output_dir": dir,
		}))
		if out.OK || !strings.Contains(out.Output, "Cannot save Android screenshot") {
			t.Fatalf("output_dir %q accepted: %+v", dir, out)
		}
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(f.root), "escape")); err == nil {
		t.Fatal("path traversal wrote outside the project")
	}

	// Vision gating fails fast and never boots the emulator when the model
	// cannot inspect images.
	lazyRoot := t.TempDir()
	lazy := New(&config.Config{})
	t.Cleanup(lazy.Close)
	ensureCalls := 0
	lazy.ensureHook = func(context.Context, *session, func(string)) error {
		ensureCalls++
		lazy.installEmu(readyTestEmulator())
		return nil
	}
	for _, vision := range []media.VisionModel{
		{Name: "text-model", Vision: false},
		{Name: "vision-model", Vision: true, Caller: nil},
	} {
		out = lazy.ExecuteTool(context.Background(), "android_screen", ToolOptions{
			ProjectID: projectIDForTests, ProjectPath: lazyRoot,
			Args: map[string]any{"action": "analyze"}, Vision: vision,
		})
		if out.OK {
			t.Fatalf("vision model %+v unexpectedly succeeded: %s", vision, out.Output)
		}
		if vision.Vision && !strings.Contains(out.Output, "no model connection") {
			t.Fatalf("missing caller error = %s", out.Output)
		}
		if !vision.Vision && !strings.Contains(out.Output, "does not have vision") {
			t.Fatalf("non-vision error = %s", out.Output)
		}
	}
	if ensureCalls != 0 {
		t.Fatalf("vision gating booted emulator %d times", ensureCalls)
	}

	// A vision-capable model receives the JPEG and its analysis is included.
	var seenPrompt string
	var seenImageURL string
	vision := media.VisionModel{
		Name: "vision-model", Vision: true,
		Caller: func(ctx context.Context, system string, content []map[string]any) (string, error) {
			if len(content) != 2 {
				t.Fatalf("content len = %d", len(content))
			}
			if text, _ := content[0]["text"].(string); text != "" {
				seenPrompt = text
			}
			if image, ok := content[1]["image_url"].(map[string]any); ok {
				seenImageURL, _ = image["url"].(string)
			}
			return "A login screen with an Email field and a Sign in button.", nil
		},
	}
	f.adb.reset()
	out = f.m.ExecuteTool(context.Background(), "android_screen", ToolOptions{
		ProjectID: f.s.projectID, ProjectPath: f.root,
		Args: map[string]any{"action": "screenshot", "analyze": true, "prompt": "What is shown?"},
		Vision: vision,
	})
	if !out.OK {
		t.Fatalf("analyzed screenshot failed: %+v", out)
	}
	if seenPrompt != "What is shown?" || !strings.HasPrefix(seenImageURL, "data:image/jpeg;base64,") {
		t.Fatalf("vision request prompt=%q imagePrefix=%q", seenPrompt, seenImageURL[:minInt(len(seenImageURL), 32)])
	}
	if !strings.Contains(out.Output, "Vision analysis:\nA login screen") || !strings.Contains(out.Output, "@@KS_MEDIA@@") {
		t.Fatalf("analysis output = %s", out.Output)
	}

	// Vision failures still return the saved screenshot marker.
	vision.Caller = func(ctx context.Context, system string, content []map[string]any) (string, error) {
		return "", errors.New("vision backend down")
	}
	out = f.m.ExecuteTool(context.Background(), "android_screen", ToolOptions{
		ProjectID: f.s.projectID, ProjectPath: f.root,
		Args: map[string]any{"action": "analyze"}, Vision: vision,
	})
	if out.OK || !strings.Contains(out.Output, "Vision analysis failed: vision backend down") ||
		!strings.Contains(out.Output, "@@KS_MEDIA@@") {
		t.Fatalf("vision failure output = %+v", out)
	}
}

func TestAndroidScreenStateAndRotate(t *testing.T) {
	f := newToolkitFixture(t, func(args []string) (string, error) {
		line := strings.Join(args, " ")
		switch {
		case strings.Contains(line, "wm size"):
			return "Physical size: 1080x1920\nOverride size: 720x1280\n", nil
		case strings.Contains(line, "wm density"):
			return "Physical density: 320\nOverride density: 420\n", nil
		case strings.Contains(line, "dumpsys window displays"):
			return "mCurrentRotation=ROTATION_90\n", nil
		case strings.Contains(line, "dumpsys activity activities"):
			return "  mResumedActivity: ActivityRecord{abc u0 com.example.app/.MainActivity t42}\n", nil
		case strings.Contains(line, "getprop ro.build.version.release"):
			return "14\n", nil
		case strings.Contains(line, "getprop ro.build.version.sdk"):
			return "34\n", nil
		case strings.Contains(line, "getprop ro.product.model"):
			return "Pixel 7\n", nil
		default:
			return "", nil
		}
	})
	out := f.m.ExecuteTool(context.Background(), "android_screen", f.opts(map[string]any{"action": "state"}))
	if !out.OK {
		t.Fatalf("screen state failed: %+v", out)
	}
	for _, want := range []string{
		"Emulator: emulator-5554 (AVD , 720x1280, rotation 1)",
		"Android: 14 (API 34)",
		"Device: Pixel 7",
		"Density: 420 dpi",
		"Foreground: com.example.app/.MainActivity (com.example.app)",
		"Session: running (emulator ready)",
	} {
		if !strings.Contains(out.Output, want) {
			t.Fatalf("screen state missing %q:\n%s", want, out.Output)
		}
	}

	f.adb.reset()
	out = f.m.ExecuteTool(context.Background(), "android_screen", f.opts(map[string]any{"action": "rotate", "rotation": 2}))
	if !out.OK || !strings.Contains(out.Output, "rotation 2 (1280x720)") {
		t.Fatalf("rotate output = %+v", out)
	}
	if !f.adb.saw("shell", "settings", "put", "system", "user_rotation 2") ||
		!f.adb.saw("wm user-rotation lock 2") {
		t.Fatalf("rotate command missing: %v", f.adb.lines())
	}
	st := f.m.Status(f.s.projectID, f.root)
	if st.Width != 1280 || st.Height != 720 || st.Rotation != 2 {
		t.Fatalf("session after rotate = %dx%d rotation %d", st.Width, st.Height, st.Rotation)
	}
	// Cycling from rotation 2 to 3 keeps landscape dimensions.
	out = f.m.ExecuteTool(context.Background(), "android_screen", f.opts(map[string]any{"action": "rotate"}))
	if !out.OK || !strings.Contains(out.Output, "rotation 3 (1280x720)") {
		t.Fatalf("rotate next output = %+v", out)
	}
	// Invalid rotation is rejected before adb.
	f.adb.reset()
	out = f.m.ExecuteTool(context.Background(), "android_screen", f.opts(map[string]any{"action": "rotate", "rotation": 9}))
	if out.OK || f.adb.count() != 0 {
		t.Fatalf("invalid rotation = %+v calls=%v", out, f.adb.lines())
	}
}

func TestAndroidInputTools(t *testing.T) {
	f := newToolkitFixture(t, func(args []string) (string, error) {
		line := strings.Join(args, " ")
		if strings.Contains(line, "shell getevent -pl") {
			return `add device 1: /dev/input/event2
  name:     "virtio_input_multi_touch_1"
  events:
    ABS_MT_POSITION_X     : value 0, min 0, max 4095, fuzz 0, flat 0, resolution 0
    ABS_MT_POSITION_Y     : value 0, min 10, max 2000, fuzz 0, flat 0, resolution 0
`, nil
		}
		return "", nil
	})

	cases := []struct {
		args map[string]any
		want string
	}{
		{map[string]any{"action": "tap", "x": 100, "y": 200}, "shell input tap 100 200"},
		{map[string]any{"action": "long_press", "x": 50, "y": 60}, "shell input swipe 50 60 50 60 700"},
		{map[string]any{"action": "swipe", "x": 10, "y": 20, "x2": 300, "y2": 400, "duration_ms": 250}, "shell input swipe 10 20 300 400 250"},
		{map[string]any{"action": "scroll", "direction": "down"}, "shell input swipe 360 1024 360 256 300"},
		{map[string]any{"action": "drag", "x": 10, "y": 20, "x2": 30, "y2": 40}, "shell input swipe 10 20 30 40 800"},
		{map[string]any{"action": "text", "text": "hello world"}, "shell input text 'hello%sworld'"},
		{map[string]any{"action": "key", "key": "enter"}, "shell input keyevent KEYCODE_ENTER"},
		{map[string]any{"action": "back"}, "shell input keyevent KEYCODE_BACK"},
		{map[string]any{"action": "home"}, "shell input keyevent KEYCODE_HOME"},
		{map[string]any{"action": "recents"}, "shell input keyevent KEYCODE_APP_SWITCH"},
	}
	for _, tc := range cases {
		f.adb.reset()
		out := f.m.ExecuteTool(context.Background(), "android_input", f.opts(tc.args))
		if !out.OK {
			t.Fatalf("input %v failed: %+v", tc.args, out)
		}
		if !f.adb.saw(tc.want) {
			t.Fatalf("input %v calls = %v, want %q", tc.args, f.adb.lines(), tc.want)
		}
	}

	// Text submit presses Enter after typing.
	f.adb.reset()
	out := f.m.ExecuteTool(context.Background(), "android_input", f.opts(map[string]any{
		"action": "text", "text": "query", "submit": true,
	}))
	if !out.OK || !f.adb.saw("shell input text 'query'") || !f.adb.saw("shell input keyevent KEYCODE_ENTER") {
		t.Fatalf("text submit output=%+v calls=%v", out, f.adb.lines())
	}

	// clear_text uses the delete-key shell helper.
	f.adb.reset()
	out = f.m.ExecuteTool(context.Background(), "android_input", f.opts(map[string]any{"action": "clear_text"}))
	if !out.OK || !f.adb.saw("KEYCODE_DEL") {
		t.Fatalf("clear_text output=%+v calls=%v", out, f.adb.lines())
	}

	// Rotate updates the session orientation and dimensions.
	f.adb.reset()
	out = f.m.ExecuteTool(context.Background(), "android_input", f.opts(map[string]any{"action": "rotate", "rotation": 1}))
	if !out.OK || !strings.Contains(out.Output, "rotation 1 (1280x720)") {
		t.Fatalf("input rotate = %+v", out)
	}
	st := f.m.Status(f.s.projectID, f.root)
	if st.Rotation != 1 || st.Width != 1280 || st.Height != 720 {
		t.Fatalf("session after input rotate = %+v", st)
	}

	// Invalid input fails without invoking adb.
	f.adb.reset()
	out = f.m.ExecuteTool(context.Background(), "android_input", f.opts(map[string]any{"action": "tap", "x": 5000, "y": 1}))
	if out.OK || f.adb.count() != 0 {
		t.Fatalf("out-of-bounds tap = %+v calls=%v", out, f.adb.lines())
	}

	// Pinch constructs a multi-touch sendevent script, with su fallback.
	f.adb.reset()
	adbHandler := func(args []string) (string, error) {
		line := strings.Join(args, " ")
		if strings.Contains(line, "shell getevent -pl") {
			return `add device 1: /dev/input/event2
  name:     "virtio_input_multi_touch_1"
  events:
    ABS_MT_POSITION_X     : value 0, min 0, max 4095
    ABS_MT_POSITION_Y     : value 0, min 10, max 2000
`, nil
		}
		if strings.Contains(line, "sendevent /dev/input/event2") {
			return "", errors.New("permission denied")
		}
		return "", nil
	}
	f.adb.handler = adbHandler
	out = f.m.ExecuteTool(context.Background(), "android_input", f.opts(map[string]any{
		"action": "pinch", "direction": "out", "steps": 2, "radius": 100,
	}))
	if !out.OK {
		t.Fatalf("pinch fallback failed: %+v", out)
	}
	if !f.adb.saw("shell getevent -pl") || !f.adb.saw("sendevent /dev/input/event2") || !f.adb.saw("shell su 0 sh -c") {
		t.Fatalf("pinch calls = %v", f.adb.lines())
	}
}

const toolkitUIXML = `<?xml version='1.0' encoding='UTF-8' standalone='yes' ?>
<hierarchy rotation="0">
  <node index="0" text="Email" resource-id="com.example.app:id/email" class="android.widget.EditText" package="com.example.app" content-desc="Email address" clickable="true" enabled="true" focusable="true" focused="true" scrollable="false" bounds="[100,100][620,180]" />
  <node index="1" text="Sign in" resource-id="com.example.app:id/sign_in" class="android.widget.Button" package="com.example.app" content-desc="Sign in" clickable="true" enabled="true" focusable="true" focused="false" scrollable="false" bounds="[100,200][620,260]" />
</hierarchy>`

func uiXMLHandler(xml string, handler func(string) (string, error)) func([]string) (string, error) {
	return func(args []string) (string, error) {
		line := strings.Join(args, " ")
		switch {
		case strings.Contains(line, "uiautomator dump"):
			return "UI hierchary dumped to: /data/local/tmp/ks_agent_ui.xml\n", nil
		case strings.Contains(line, "shell cat /data/local/tmp/ks_agent_ui.xml"):
			return xml, nil
		case handler != nil:
			return handler(line)
		default:
			return "", nil
		}
	}
}

func TestAndroidUIActionsAndFillSelectorValue(t *testing.T) {
	f := newToolkitFixture(t, uiXMLHandler(toolkitUIXML, nil))

	out := f.m.ExecuteTool(context.Background(), "android_ui", f.opts(map[string]any{"action": "dump"}))
	if !out.OK || !strings.Contains(out.Output, "UI hierarchy: 2 nodes") ||
		!strings.Contains(out.Output, `text="Email"`) || !strings.Contains(out.Output, `text="Sign in"`) {
		t.Fatalf("ui dump = %+v", out)
	}

	out = f.m.ExecuteTool(context.Background(), "android_ui", f.opts(map[string]any{
		"action": "find", "resource_id": "sign_in",
	}))
	if !out.OK || !strings.Contains(out.Output, "Matched 1 UI node(s)") || !strings.Contains(out.Output, `text="Sign in"`) {
		t.Fatalf("ui find = %+v", out)
	}

	out = f.m.ExecuteTool(context.Background(), "android_ui", f.opts(map[string]any{
		"action": "assert", "text": "Sign in", "timeout_ms": 0,
	}))
	if !out.OK || !strings.Contains(out.Output, "Assertion passed") {
		t.Fatalf("ui assert pass = %+v", out)
	}
	out = f.m.ExecuteTool(context.Background(), "android_ui", f.opts(map[string]any{
		"action": "assert", "text": "Missing", "timeout_ms": 0,
	}))
	if out.OK || !strings.Contains(out.Output, "Assertion failed") {
		t.Fatalf("ui assert fail = %+v", out)
	}

	// Selector text="Email" with value="typed text" must tap the Email field
	// and type the value, not the selector text.
	f.adb.reset()
	out = f.m.ExecuteTool(context.Background(), "android_ui", f.opts(map[string]any{
		"action": "fill", "text": "Email", "value": "typed text",
	}))
	if !out.OK {
		t.Fatalf("ui fill failed: %+v", out)
	}
	if !strings.Contains(out.Output, `with "typed text"`) || !strings.Contains(out.Output, `text="Email"`) {
		t.Fatalf("ui fill output = %s", out.Output)
	}
	if !f.adb.saw("shell input tap 360 140") ||
		!f.adb.saw("shell input text 'typed%stext'") ||
		!f.adb.saw("KEYCODE_DEL") {
		t.Fatalf("ui fill calls = %v", f.adb.lines())
	}
	if f.adb.saw("shell input text 'Email'") {
		t.Fatalf("ui fill typed selector text: %v", f.adb.lines())
	}

	// Tap reports ambiguity when require_unique is set.
	out = f.m.ExecuteTool(context.Background(), "android_ui", f.opts(map[string]any{
		"action": "tap", "package": "com.example.app", "require_unique": true,
	}))
	if out.OK || !strings.Contains(out.Output, "ambiguous") {
		t.Fatalf("ambiguous tap = %+v", out)
	}
	// Tool failures leave the preview session healthy.
	if status, stage := f.status(); status != "running" || stage != "emulator ready" {
		t.Fatalf("session after UI failure = %s/%s", status, stage)
	}

	out = f.m.ExecuteTool(context.Background(), "android_ui", f.opts(map[string]any{
		"action": "clear", "resource_id": "email",
	}))
	if !out.OK || !strings.Contains(out.Output, "Cleared text") {
		t.Fatalf("ui clear = %+v", out)
	}
}

const toolkitNormalLog = `12-26 09:00:00.000  4321  4321 I MyApp   : Started https://example.com/home
12-26 09:00:01.000  4321  4321 E MyApp   : IOException: request timed out
12-26 09:00:02.000  9999  9999 W Other   : noise from another process
`

const toolkitCrashLog = `12-26 09:10:00.000  4321  4321 E AndroidRuntime: FATAL EXCEPTION: main
12-26 09:10:00.001  4321  4321 E AndroidRuntime: Process: com.example.app, PID: 4321
12-26 09:10:00.002  4321  4321 E AndroidRuntime: java.lang.IllegalStateException: boom
`

func logsHandler(line string) (string, error) {
	switch {
	case strings.Contains(line, "pidof com.example.app"):
		return "4321\n", nil
	case strings.Contains(line, "dumpsys package com.example.app"):
		return `Packages:
  Package [com.example.app] (abc):
    versionName=1.0
    versionCode=1
    requested permissions:
      android.permission.INTERNET
    install permissions:
      android.permission.INTERNET: granted=true
`, nil
	case strings.Contains(line, "dumpsys connectivity"):
		return `Active default network: 100
NetworkAgentInfo{network{100}  transports: WIFI}
  validated=true
`, nil
	case strings.Contains(line, "logcat") && strings.Contains(line, "-c"):
		return "", nil
	case strings.Contains(line, "logcat") && strings.Contains(line, " -b "):
		return toolkitCrashLog, nil
	case strings.Contains(line, "logcat"):
		return toolkitNormalLog, nil
	default:
		return "", nil
	}
}

func TestAndroidLogsTools(t *testing.T) {
	f := newToolkitFixture(t, func(args []string) (string, error) {
		return logsHandler(strings.Join(args, " "))
	})

	out := f.m.ExecuteTool(context.Background(), "android_logs", f.opts(map[string]any{
		"action": "logcat", "level": "error",
	}))
	if !out.OK || !strings.Contains(out.Output, "Android logcat (1 matching / 3 fetched lines)") ||
		!strings.Contains(out.Output, "IOException: request timed out") ||
		strings.Contains(out.Output, "noise from another process") {
		t.Fatalf("filtered logcat = %+v", out)
	}

	f.adb.reset()
	out = f.m.ExecuteTool(context.Background(), "android_logs", f.opts(map[string]any{
		"action": "logcat", "package": "com.example.app", "grep": "timeout",
	}))
	if !out.OK || !strings.Contains(out.Output, "1 matching") || !f.adb.saw("shell pidof com.example.app") {
		t.Fatalf("package logcat = %+v calls=%v", out, f.adb.lines())
	}

	out = f.m.ExecuteTool(context.Background(), "android_logs", f.opts(map[string]any{"action": "crashes"}))
	if !out.OK || !strings.Contains(out.Output, "Android crashes/ANRs (1 found)") ||
		!strings.Contains(out.Output, "IllegalStateException: boom") {
		t.Fatalf("crashes = %+v", out)
	}
	out = f.m.ExecuteTool(context.Background(), "android_logs", f.opts(map[string]any{
		"action": "crashes", "package": "com.other.app",
	}))
	if !out.OK || !strings.Contains(out.Output, "Android crashes/ANRs (0 found) in com.other.app") ||
		!strings.Contains(out.Output, "No crashes or ANRs found") {
		t.Fatalf("filtered crashes = %+v", out)
	}

	out = f.m.ExecuteTool(context.Background(), "android_logs", f.opts(map[string]any{"action": "errors"}))
	if !out.OK || !strings.Contains(out.Output, "Android error logs (1 matching / 3 fetched lines)") ||
		!strings.Contains(out.Output, "IOException") {
		t.Fatalf("errors = %+v", out)
	}

	out = f.m.ExecuteTool(context.Background(), "android_logs", f.opts(map[string]any{
		"action": "network", "package": "com.example.app",
	}))
	if !out.OK || !strings.Contains(out.Output, "Android network diagnostics") ||
		!strings.Contains(out.Output, "INTERNET permission: granted") ||
		!strings.Contains(out.Output, "validated=true") ||
		!strings.Contains(out.Output, "IOException: request timed out") ||
		!strings.Contains(out.Output, "https://example.com/home") {
		t.Fatalf("network = %+v", out)
	}

	for _, args := range []map[string]any{
		{"action": "logcat", "level": "verbose"},
		{"action": "logcat", "regex": "["},
		{"action": "logcat", "package": "not a package"},
		{"action": "logcat", "bogus": true},
	} {
		if args["action"] == "logcat" && args["bogus"] == true {
			// unknown keys are ignored; not a failure case
			continue
		}
		out = f.m.ExecuteTool(context.Background(), "android_logs", f.opts(args))
		if out.OK {
			t.Fatalf("invalid logs args %v accepted: %+v", args, out)
		}
	}

	// Log clearing requires explicit confirmation.
	f.adb.reset()
	out = f.m.ExecuteTool(context.Background(), "android_logs", f.opts(map[string]any{"action": "clear"}))
	if out.OK || !strings.Contains(out.Output, "confirmation is unavailable") || f.adb.count() != 0 {
		t.Fatalf("unconfirmed clear = %+v calls=%v", out, f.adb.lines())
	}
	out = f.m.ExecuteTool(context.Background(), "android_logs", ToolOptions{
		ProjectID: f.s.projectID, ProjectPath: f.root, Args: map[string]any{"action": "clear"},
		Confirm: func(ctx context.Context, prompt ConfirmPrompt) (bool, error) { return false, nil },
	})
	if out.OK || !strings.Contains(out.Output, "declined") || f.adb.count() != 0 {
		t.Fatalf("declined clear = %+v calls=%v", out, f.adb.lines())
	}
	confirmed := false
	out = f.m.ExecuteTool(context.Background(), "android_logs", ToolOptions{
		ProjectID: f.s.projectID, ProjectPath: f.root, Args: map[string]any{"action": "clear"},
		Confirm: func(ctx context.Context, prompt ConfirmPrompt) (bool, error) {
			confirmed = strings.Contains(prompt.Question, "log buffers")
			return true, nil
		},
	})
	if !out.OK || !confirmed || !strings.Contains(out.Output, "Android logs cleared (all)") ||
		!f.adb.saw("logcat -b all -c") {
		t.Fatalf("confirmed clear = %+v calls=%v", out, f.adb.lines())
	}

	// Fallback clears individual buffers when `-b all` is unsupported.
	f.adb.reset()
	f.adb.handler = func(args []string) (string, error) {
		line := strings.Join(args, " ")
		if strings.Contains(line, "logcat -b all -c") {
			return "", errors.New("unknown buffer all")
		}
		if strings.Contains(line, "logcat -b") && strings.Contains(line, "-c") {
			return "", nil
		}
		return logsHandler(line)
	}
	out = f.m.ExecuteTool(context.Background(), "android_logs", ToolOptions{
		ProjectID: f.s.projectID, ProjectPath: f.root, Args: map[string]any{"action": "clear"},
		Confirm: func(ctx context.Context, prompt ConfirmPrompt) (bool, error) { return true, nil },
	})
	if !out.OK || !strings.Contains(out.Output, "Android logs cleared (main, system, crash, events)") {
		t.Fatalf("clear fallback = %+v calls=%v", out, f.adb.lines())
	}
}

func TestDeviceInfoPermissionsNotificationsLifecycleAndDialogs(t *testing.T) {
	dialogXML := `<?xml version='1.0' encoding='UTF-8' standalone='yes' ?>
<hierarchy rotation="0">
  <node index="0" text="Allow access?" resource-id="com.android.permissioncontroller:id/permission_message" class="android.widget.TextView" package="com.android.permissioncontroller" enabled="true" bounds="[100,300][620,380]" />
  <node index="1" text="Allow" resource-id="com.android.permissioncontroller:id/permission_allow_button" class="android.widget.Button" package="com.android.permissioncontroller" clickable="true" enabled="true" bounds="[100,400][620,460]" />
</hierarchy>`
	baseHandler := func(line string) (string, error) {
		switch {
		case strings.Contains(line, "getprop ro.product.manufacturer"):
			return "Google\n", nil
		case strings.Contains(line, "getprop ro.product.model"):
			return "Pixel 7\n", nil
		case strings.Contains(line, "getprop ro.build.version.release"):
			return "14\n", nil
		case strings.Contains(line, "getprop ro.build.version.sdk"):
			return "34\n", nil
		case strings.Contains(line, "getprop ro.build.version.security_patch"):
			return "2026-01-01\n", nil
		case strings.Contains(line, "getprop ro.build.fingerprint"):
			return "google/panther/panther:14/AP2A/1:user/release-keys\n", nil
		case strings.Contains(line, "dumpsys battery"):
			return `Current Battery Service state:
  AC powered: false
  USB powered: true
  status: 2
  health: 2
  present: true
  level: 85
  scale: 100
  voltage: 4200
  temperature: 290
`, nil
		case strings.Contains(line, "wm size"):
			return "Physical size: 720x1280\n", nil
		case strings.Contains(line, "wm density"):
			return "Physical density: 420\n", nil
		case strings.Contains(line, "dumpsys package com.example.app"):
			return `Packages:
  Package [com.example.app] (abc):
    versionName=1.2.3
    versionCode=42
    requested permissions:
      android.permission.INTERNET
      android.permission.CAMERA
      android.permission.RECORD_AUDIO
    install permissions:
      android.permission.INTERNET: granted=true
    User 0:
      runtime permissions:
        android.permission.CAMERA: granted=true
        android.permission.RECORD_AUDIO: granted=false
`, nil
		case strings.Contains(line, "dumpsys notification"):
			return `Notification List:
    NotificationRecord(0x1: pkg=com.example.app user=UserHandle{0} id=7 tag=chat channelId=default channel=default)
      extras={
        android.title=String (New message)
        android.text=String (Hello from Alice)
      }
`, nil
		case strings.Contains(line, "dumpsys activity activities"):
			return "  mResumedActivity: ActivityRecord{abc u0 com.example.app/.MainActivity t42}\n", nil
		case strings.Contains(line, "dumpsys power"):
			return "  mWakefulness=Awake\n", nil
		case strings.Contains(line, "dumpsys window policy"):
			return "  keyguardShowing=false\n", nil
		case strings.Contains(line, "pidof com.example.app"):
			return "4321\n", nil
		case strings.Contains(line, "logcat"):
			return "", nil
		default:
			return "", nil
		}
	}
	f := newToolkitFixture(t, uiXMLHandler(dialogXML, baseHandler))

	out := f.m.ExecuteTool(context.Background(), "android_device", f.opts(map[string]any{"action": "info"}))
	if !out.OK {
		t.Fatalf("device info failed: %+v", out)
	}
	for _, want := range []string{
		"Emulator: emulator-5554", "Display: 720x1280, rotation 0", "Density: 420 dpi",
		"Model: Google Pixel 7", "Android: 14 (API 34)", "Security patch: 2026-01-01",
		"Battery: level 85%, status 2 (charging), USB powered, temperature 290",
	} {
		if !strings.Contains(out.Output, want) {
			t.Fatalf("device info missing %q:\n%s", want, out.Output)
		}
	}

	out = f.m.ExecuteTool(context.Background(), "android_device", f.opts(map[string]any{
		"action": "permissions", "package": "com.example.app",
	}))
	if !out.OK || !strings.Contains(out.Output, "android.permission.CAMERA: granted") ||
		!strings.Contains(out.Output, "android.permission.RECORD_AUDIO: denied") ||
		!strings.Contains(out.Output, "android.permission.INTERNET") {
		t.Fatalf("device permissions = %+v", out)
	}

	f.adb.reset()
	out = f.m.ExecuteTool(context.Background(), "android_device", f.opts(map[string]any{
		"action": "grant", "package": "com.example.app", "permission": "android.permission.CAMERA",
	}))
	if !out.OK || !f.adb.saw("shell pm grant com.example.app android.permission.CAMERA") {
		t.Fatalf("grant = %+v calls=%v", out, f.adb.lines())
	}
	f.adb.reset()
	out = f.m.ExecuteTool(context.Background(), "android_device", f.opts(map[string]any{
		"action": "revoke", "package": "com.example.app", "permission": "android.permission.CAMERA",
	}))
	if out.OK || !strings.Contains(out.Output, "confirmation is unavailable") || f.adb.count() != 0 {
		t.Fatalf("unconfirmed revoke = %+v calls=%v", out, f.adb.lines())
	}
	out = f.m.ExecuteTool(context.Background(), "android_device", ToolOptions{
		ProjectID: f.s.projectID, ProjectPath: f.root,
		Args: map[string]any{"action": "revoke", "package": "com.example.app", "permission": "android.permission.CAMERA"},
		Confirm: func(ctx context.Context, prompt ConfirmPrompt) (bool, error) {
			return false, nil
		},
	})
	if out.OK || !strings.Contains(out.Output, "cancelled") || f.adb.count() != 0 {
		t.Fatalf("declined revoke = %+v calls=%v", out, f.adb.lines())
	}
	out = f.m.ExecuteTool(context.Background(), "android_device", ToolOptions{
		ProjectID: f.s.projectID, ProjectPath: f.root,
		Args: map[string]any{"action": "revoke", "package": "com.example.app", "permission": "android.permission.CAMERA"},
		Confirm: func(ctx context.Context, prompt ConfirmPrompt) (bool, error) {
			return strings.Contains(prompt.Question, "Revoke android.permission.CAMERA"), nil
		},
	})
	if !out.OK || !f.adb.saw("shell pm revoke com.example.app android.permission.CAMERA") {
		t.Fatalf("approved revoke = %+v calls=%v", out, f.adb.lines())
	}
	out = f.m.ExecuteTool(context.Background(), "android_device", f.opts(map[string]any{
		"action": "grant", "package": "com.example.app", "permission": "bad permission",
	}))
	if out.OK {
		t.Fatalf("invalid permission accepted: %+v", out)
	}

	out = f.m.ExecuteTool(context.Background(), "android_device", f.opts(map[string]any{"action": "notifications"}))
	if !out.OK || !strings.Contains(out.Output, "Active notifications (1)") ||
		!strings.Contains(out.Output, "[com.example.app]") || !strings.Contains(out.Output, `title="New message"`) ||
		!strings.Contains(out.Output, `text="Hello from Alice"`) {
		t.Fatalf("notifications = %+v", out)
	}
	out = f.m.ExecuteTool(context.Background(), "android_device", f.opts(map[string]any{
		"action": "notifications", "package": "com.other.app",
	}))
	if !out.OK || !strings.Contains(out.Output, "No active notifications found for com.other.app") {
		t.Fatalf("filtered notifications = %+v", out)
	}

	for _, tc := range []struct {
		args map[string]any
		want string
	}{
		{map[string]any{"action": "notification_shade", "state": "open"}, "shell cmd statusbar expand-notifications"},
		{map[string]any{"action": "notification_shade", "state": "open", "panel": "settings"}, "shell cmd statusbar expand-settings"},
		{map[string]any{"action": "notification_shade", "state": "close"}, "shell cmd statusbar collapse"},
	} {
		f.adb.reset()
		out = f.m.ExecuteTool(context.Background(), "android_device", f.opts(tc.args))
		if !out.OK || !f.adb.saw(tc.want) {
			t.Fatalf("notification shade %v output=%+v calls=%v", tc.args, out, f.adb.lines())
		}
	}

	out = f.m.ExecuteTool(context.Background(), "android_device", f.opts(map[string]any{"action": "dialogs"}))
	if !out.OK || !strings.Contains(out.Output, "Message: Allow access?") ||
		!strings.Contains(out.Output, "Allow (com.android.permissioncontroller:id/permission_allow_button)") {
		t.Fatalf("dialogs = %+v", out)
	}
	f.adb.reset()
	out = f.m.ExecuteTool(context.Background(), "android_device", f.opts(map[string]any{
		"action": "dialogs", "button": "Allow",
	}))
	if !out.OK || !strings.Contains(out.Output, `Pressed dialog button "Allow"`) ||
		!f.adb.saw("shell input tap 360 430") {
		t.Fatalf("press dialog = %+v calls=%v", out, f.adb.lines())
	}

	f.adb.reset()
	out = f.m.ExecuteTool(context.Background(), "android_device", f.opts(map[string]any{
		"action": "lifecycle", "step": "wake",
	}))
	if !out.OK || !strings.Contains(out.Output, "Lifecycle step performed: wake") ||
		!strings.Contains(out.Output, "Foreground: com.example.app/.MainActivity") ||
		!strings.Contains(out.Output, "App process: com.example.app (PID 4321)") ||
		!strings.Contains(out.Output, "Wakefulness: Awake") ||
		!strings.Contains(out.Output, "Keyguard locked: false") ||
		!f.adb.saw("shell input keyevent KEYCODE_WAKEUP") {
		t.Fatalf("lifecycle wake = %+v calls=%v", out, f.adb.lines())
	}
	out = f.m.ExecuteTool(context.Background(), "android_device", f.opts(map[string]any{
		"action": "lifecycle", "step": "foreground",
	}))
	if out.OK || !strings.Contains(out.Output, "package is required") {
		t.Fatalf("foreground without package = %+v", out)
	}
}

func TestDeviceOrientationSelfContainedAndAuto(t *testing.T) {
	f := newToolkitFixture(t, func(args []string) (string, error) {
		line := strings.Join(args, " ")
		switch {
		case strings.Contains(line, "settings get system user_rotation"):
			return "2\n", nil
		case strings.Contains(line, "settings get system accelerometer_rotation"):
			return "0\n", nil
		case strings.Contains(line, "dumpsys window displays"):
			return "mCurrentRotation=ROTATION_180\n", nil
		default:
			return "", nil
		}
	})

	// Regression: auto:false without rotation must only set
	// accelerometer_rotation=0 and must not issue a rotation lock.
	out := f.m.ExecuteTool(context.Background(), "android_device", f.opts(map[string]any{
		"action": "orientation", "auto": false,
	}))
	if !out.OK || !strings.Contains(out.Output, "auto-rotate off") {
		t.Fatalf("auto false = %+v", out)
	}
	if !f.adb.saw("shell settings put system accelerometer_rotation 0") {
		t.Fatalf("auto false calls = %v", f.adb.lines())
	}
	if f.adb.saw("user_rotation") || f.adb.saw("wm user-rotation lock") {
		t.Fatalf("auto false unexpectedly locked rotation: %v", f.adb.lines())
	}
	if st := f.m.Status(f.s.projectID, f.root); st.Width != 720 || st.Height != 1280 || st.Rotation != 0 {
		t.Fatalf("auto false changed bounds: %+v", st)
	}

	// Rotation lock swaps display dimensions for a 90-degree difference.
	f.adb.reset()
	out = f.m.ExecuteTool(context.Background(), "android_device", f.opts(map[string]any{
		"action": "orientation", "rotation": 2,
	}))
	if !out.OK || !strings.Contains(out.Output, "locked to rotation 2 (1280x720)") {
		t.Fatalf("rotation lock = %+v", out)
	}
	if !f.adb.saw("settings put system accelerometer_rotation 0; settings put system user_rotation 2; wm user-rotation lock 2") {
		t.Fatalf("rotation lock calls = %v", f.adb.lines())
	}
	st := f.m.Status(f.s.projectID, f.root)
	if st.Width != 1280 || st.Height != 720 || st.Rotation != 2 {
		t.Fatalf("rotation lock bounds = %+v", st)
	}

	// No-arg query is read-only.
	f.adb.reset()
	out = f.m.ExecuteTool(context.Background(), "android_device", f.opts(map[string]any{"action": "orientation"}))
	if !out.OK || !strings.Contains(out.Output, "Current rotation: 2") ||
		!strings.Contains(out.Output, "User rotation setting: 2") ||
		!strings.Contains(out.Output, "Auto-rotate: off") {
		t.Fatalf("orientation query = %+v", out)
	}
	for _, line := range f.adb.lines() {
		if strings.Contains(line, " put ") || strings.Contains(line, "user-rotation lock") {
			t.Fatalf("orientation query mutated settings: %v", f.adb.lines())
		}
	}

	f.adb.reset()
	out = f.m.ExecuteTool(context.Background(), "android_device", f.opts(map[string]any{
		"action": "orientation", "auto": true,
	}))
	if !out.OK || !strings.Contains(out.Output, "automatic rotation") ||
		!f.adb.saw("shell settings put system accelerometer_rotation 1") {
		t.Fatalf("auto true = %+v calls=%v", out, f.adb.lines())
	}

	f.adb.reset()
	out = f.m.ExecuteTool(context.Background(), "android_device", f.opts(map[string]any{
		"action": "orientation", "rotation": 5,
	}))
	if out.OK || f.adb.count() != 0 {
		t.Fatalf("invalid orientation = %+v calls=%v", out, f.adb.lines())
	}
}

func appsHandler(line string) (string, error) {
	switch {
	case strings.Contains(line, "pm list packages"):
		if strings.Contains(line, " -3 ") {
			return "package:com.example.app\npackage:com.example.beta\n", nil
		}
		return "package:com.example.app\npackage:com.android.systemui\npackage:com.example.beta\npackage:com.example.app\n", nil
	case strings.Contains(line, "dumpsys package com.example.app"):
		return `Packages:
  Package [com.example.app] (abc):
    versionName=2.0.0
    versionCode=200
    firstInstallTime=2025-01-01 00:00:00
    lastUpdateTime=2025-02-01 00:00:00
    requested permissions:
      android.permission.INTERNET
`, nil
	case strings.Contains(line, "pidof com.example.app"):
		return "555\n", nil
	case strings.Contains(line, "uninstall com.example.app"):
		return "Success\n", nil
	case strings.Contains(line, "pm clear com.example.app"):
		return "Success\n", nil
	case strings.Contains(line, "am force-stop com.example.app"):
		return "", nil
	case strings.Contains(line, "am start"):
		return "Starting: Intent { }\nStatus: ok\n", nil
	case strings.Contains(line, "monkey"):
		return "Events injected: 1\n", nil
	default:
		return "", nil
	}
}

func TestAndroidAppsToolsAndConfirmations(t *testing.T) {
	f := newToolkitFixture(t, func(args []string) (string, error) {
		return appsHandler(strings.Join(args, " "))
	})

	out := f.m.ExecuteTool(context.Background(), "android_apps", f.opts(map[string]any{"action": "list"}))
	if !out.OK || !strings.Contains(out.Output, "Installed packages (2)") ||
		strings.Contains(out.Output, "systemui") ||
		!f.adb.saw("pm list packages -3") {
		t.Fatalf("default app list = %+v calls=%v", out, f.adb.lines())
	}
	out = f.m.ExecuteTool(context.Background(), "android_apps", f.opts(map[string]any{
		"action": "list", "include_system": true, "filter": "example", "limit": 1,
	}))
	if !out.OK || !strings.Contains(out.Output, "Installed packages (2)") ||
		!strings.Contains(out.Output, "1 more packages omitted") {
		t.Fatalf("filtered app list = %+v", out)
	}
	out = f.m.ExecuteTool(context.Background(), "android_apps", f.opts(map[string]any{
		"action": "list", "all": true, "filter": "system",
	}))
	if !out.OK || !strings.Contains(out.Output, "com.android.systemui") ||
		!f.adb.saw("shell pm list packages ") {
		t.Fatalf("system app list = %+v calls=%v", out, f.adb.lines())
	}

	out = f.m.ExecuteTool(context.Background(), "android_apps", f.opts(map[string]any{
		"action": "info", "package": "com.example.app",
	}))
	if !out.OK || !strings.Contains(out.Output, "Version: 2.0.0 (code 200)") ||
		!strings.Contains(out.Output, "Running PID: 555") {
		t.Fatalf("app info = %+v", out)
	}
	out = f.m.ExecuteTool(context.Background(), "android_apps", f.opts(map[string]any{
		"action": "info", "package": "bad package",
	}))
	if out.OK {
		t.Fatalf("invalid package info accepted: %+v", out)
	}

	f.adb.reset()
	out = f.m.ExecuteTool(context.Background(), "android_apps", f.opts(map[string]any{
		"action": "launch", "package": "com.example.app", "activity": ".MainActivity",
	}))
	if !out.OK || !strings.Contains(out.Output, "Android app launched: com.example.app (.MainActivity)") ||
		!f.adb.saw("shell am start -W -n com.example.app/.MainActivity") {
		t.Fatalf("launch installed = %+v calls=%v", out, f.adb.lines())
	}
	if st := f.m.Status(f.s.projectID, f.root); st.PackageName != "com.example.app" || st.Activity != ".MainActivity" || st.Stage != "app launched" {
		t.Fatalf("session after launch = %+v", st)
	}

	f.adb.reset()
	out = f.m.ExecuteTool(context.Background(), "android_apps", f.opts(map[string]any{
		"action": "close",
	}))
	if !out.OK || !strings.Contains(out.Output, "Android app closed: com.example.app") ||
		!f.adb.saw("shell am force-stop com.example.app") {
		t.Fatalf("close app = %+v calls=%v", out, f.adb.lines())
	}
	f.adb.reset()
	out = f.m.ExecuteTool(context.Background(), "android_apps", f.opts(map[string]any{
		"action": "restart", "package": "com.example.app", "activity": ".MainActivity",
	}))
	if !out.OK || !strings.Contains(out.Output, "Android app restarted: com.example.app") ||
		!f.adb.saw("shell am force-stop com.example.app") ||
		!f.adb.saw("shell am start -W -n com.example.app/.MainActivity") {
		t.Fatalf("restart app = %+v calls=%v", out, f.adb.lines())
	}

	f.adb.reset()
	out = f.m.ExecuteTool(context.Background(), "android_apps", f.opts(map[string]any{
		"action": "deep_link", "uri": "myapp://open?x=1", "package": "com.example.app", "component": ".MainActivity",
	}))
	if !out.OK || !strings.Contains(out.Output, "Opened deep link: myapp://open?x=1") {
		t.Fatalf("deep link = %+v", out)
	}
	if !f.adb.saw("shell am start -W -f 0x10000000 -n com.example.app/.MainActivity -a android.intent.action.VIEW -d 'myapp://open?x=1'") {
		t.Fatalf("deep link calls = %v", f.adb.lines())
	}
	f.adb.reset()
	out = f.m.ExecuteTool(context.Background(), "android_apps", f.opts(map[string]any{
		"action": "deep_link", "uri": "myapp://open", "component": ".MainActivity",
	}))
	if out.OK || !strings.Contains(out.Output, "package is required") {
		t.Fatalf("deep link without package = %+v", out)
	}

	// Uninstall requires confirmation.
	f.adb.reset()
	out = f.m.ExecuteTool(context.Background(), "android_apps", f.opts(map[string]any{
		"action": "uninstall", "package": "com.example.app",
	}))
	if out.OK || !strings.Contains(out.Output, "confirmation is unavailable") || f.adb.count() != 0 {
		t.Fatalf("unconfirmed uninstall = %+v calls=%v", out, f.adb.lines())
	}
	out = f.m.ExecuteTool(context.Background(), "android_apps", ToolOptions{
		ProjectID: f.s.projectID, ProjectPath: f.root,
		Args: map[string]any{"action": "uninstall", "package": "com.example.app"},
		Confirm: func(ctx context.Context, prompt ConfirmPrompt) (bool, error) {
			return false, nil
		},
	})
	if out.OK || !strings.Contains(out.Output, "declined") || f.adb.count() != 0 {
		t.Fatalf("declined uninstall = %+v calls=%v", out, f.adb.lines())
	}
	out = f.m.ExecuteTool(context.Background(), "android_apps", ToolOptions{
		ProjectID: f.s.projectID, ProjectPath: f.root,
		Args: map[string]any{"action": "uninstall", "package": "com.example.app"},
		Confirm: func(ctx context.Context, prompt ConfirmPrompt) (bool, error) {
			return strings.Contains(prompt.Question, "Uninstall Android app com.example.app"), nil
		},
	})
	if !out.OK || !strings.Contains(out.Output, "Android app uninstalled: com.example.app") ||
		!f.adb.saw("uninstall com.example.app") {
		t.Fatalf("approved uninstall = %+v calls=%v", out, f.adb.lines())
	}

	// Clear data requires confirmation.
	f.adb.reset()
	out = f.m.ExecuteTool(context.Background(), "android_apps", f.opts(map[string]any{
		"action": "clear_data", "package": "com.example.app",
	}))
	if out.OK || !strings.Contains(out.Output, "confirmation is unavailable") || f.adb.count() != 0 {
		t.Fatalf("unconfirmed clear_data = %+v calls=%v", out, f.adb.lines())
	}
	out = f.m.ExecuteTool(context.Background(), "android_apps", ToolOptions{
		ProjectID: f.s.projectID, ProjectPath: f.root,
		Args: map[string]any{"action": "clear_data", "package": "com.example.app"},
		Confirm: func(ctx context.Context, prompt ConfirmPrompt) (bool, error) {
			return true, nil
		},
	})
	if !out.OK || !strings.Contains(out.Output, "Cleared app data for com.example.app: Success") ||
		!f.adb.saw("shell pm clear com.example.app") {
		t.Fatalf("approved clear_data = %+v calls=%v", out, f.adb.lines())
	}
}

func TestAndroidTestFlowSuccessReport(t *testing.T) {
	f := newToolkitFixture(t, uiXMLHandler(toolkitUIXML, func(line string) (string, error) {
		switch {
		case strings.Contains(line, "logcat"):
			return "12-26 09:00:00.000  4321  4321 I MyApp: started\n", nil
		case strings.Contains(line, "pidof com.example.app"):
			return "4321\n", nil
		default:
			return "", nil
		}
	}))
	out := f.m.ExecuteTool(context.Background(), "android_test", f.opts(map[string]any{
		"title":   "Login Flow",
		"package": "com.example.app",
		"steps": []any{
			map[string]any{"action": "assert_ui", "text": "Sign in"},
			map[string]any{"action": "screenshot", "name": "sign-in"},
			map[string]any{"action": "assert_no_crashes"},
			map[string]any{"action": "wait", "ms": 1},
		},
	}))
	if !out.OK {
		t.Fatalf("successful flow failed: %+v", out)
	}
	for _, want := range []string{
		"Android test flow: Login Flow",
		"Result: PASSED (4/4 steps passed",
		"Report JSON: .ks-agent/reports/android/Login-Flow-",
		"Report Markdown: .ks-agent/reports/android/Login-Flow-",
		"Screenshots: 1",
		"Crashes/ANRs detected: 0",
		"Error-level log entries detected: 0",
		"@@KS_MEDIA@@",
	} {
		if !strings.Contains(out.Output, want) {
			t.Fatalf("flow output missing %q:\n%s", want, out.Output)
		}
	}
	matches, err := filepath.Glob(filepath.Join(f.root, ".ks-agent", "reports", "android", "Login-Flow-*"))
	if err != nil || len(matches) != 1 {
		t.Fatalf("report dirs = %v, err=%v", matches, err)
	}
	reportDir := matches[0]
	jsonPath := filepath.Join(reportDir, "report.json")
	mdPath := filepath.Join(reportDir, "report.md")
	jsonData, err := os.ReadFile(jsonPath)
	if err != nil {
		t.Fatalf("report.json read: %v", err)
	}
	var report FlowReport
	if err := json.Unmarshal(jsonData, &report); err != nil {
		t.Fatalf("report.json decode: %v", err)
	}
	if !report.Passed || report.Title != "Login Flow" || report.Package != "com.example.app" ||
		len(report.Steps) != 4 || len(report.Screenshots) != 1 || len(report.Bugs) != 0 || len(report.Crashes) != 0 {
		t.Fatalf("unexpected report: %+v", report)
	}
	if !report.Steps[0].OK || report.Steps[0].Action != "assert_ui" ||
		!report.Steps[1].OK || len(report.Steps[1].Screenshots) != 1 ||
		!report.Steps[2].OK || !report.Steps[2].Assertion || !report.Steps[3].OK {
		t.Fatalf("unexpected step results: %+v", report.Steps)
	}
	shot := report.Screenshots[0]
	if !strings.HasPrefix(shot, report.ReportDir+"/") || !strings.HasSuffix(shot, ".jpg") {
		t.Fatalf("screenshot path = %q (reportDir %q)", shot, report.ReportDir)
	}
	if _, err := os.Stat(filepath.Join(f.root, filepath.FromSlash(shot))); err != nil {
		t.Fatalf("screenshot file missing: %v", err)
	}
	mdData, err := os.ReadFile(mdPath)
	if err != nil {
		t.Fatalf("report.md read: %v", err)
	}
	md := string(mdData)
	for _, want := range []string{
		"# Login Flow", "**PASSED**", "### 1. [PASS] assert_ui (assert_ui)",
		"![Android screenshot](step-02-sign-in-", "No bugs detected",
	} {
		if !strings.Contains(md, want) {
			t.Fatalf("report.md missing %q:\n%s", want, md)
		}
	}
	if status, stage := f.status(); status != "running" || stage != "emulator ready" {
		t.Fatalf("session after successful flow = %s/%s", status, stage)
	}
}

func TestAndroidTestFlowFailureContinueAndBugDetection(t *testing.T) {
	f := newToolkitFixture(t, uiXMLHandler(toolkitUIXML, func(line string) (string, error) {
		switch {
		case strings.Contains(line, "pidof com.example.app"):
			return "4321\n", nil
		case strings.Contains(line, "logcat") && strings.Contains(line, " -b "):
			return toolkitCrashLog, nil
		case strings.Contains(line, "logcat"):
			return toolkitNormalLog, nil
		default:
			return "", nil
		}
	}))
	out := f.m.ExecuteTool(context.Background(), "android_test", f.opts(map[string]any{
		"title":               "Failing Flow",
		"package":             "com.example.app",
		"continue_on_failure": true,
		"steps": []any{
			map[string]any{"action": "assert_ui", "text": "Missing", "timeout_ms": 0},
			map[string]any{"action": "screenshot", "name": "after-failure"},
		},
	}))
	if out.OK {
		t.Fatalf("failing flow returned OK: %s", out.Output)
	}
	for _, want := range []string{
		"Result: FAILED (1/2 steps passed",
		"[FAIL] step 1",
		"[PASS] step 2",
		"Bugs detected:",
		"failed assertion 1",
		"detected crash in com.example.app",
		"detected 1 error-level log entries for com.example.app",
		"@@KS_MEDIA@@",
	} {
		if !strings.Contains(out.Output, want) {
			t.Fatalf("failure output missing %q:\n%s", want, out.Output)
		}
	}
	matches, _ := filepath.Glob(filepath.Join(f.root, ".ks-agent", "reports", "android", "Failing-Flow-*"))
	if len(matches) != 1 {
		t.Fatalf("report dirs = %v", matches)
	}
	data, err := os.ReadFile(filepath.Join(matches[0], "report.json"))
	if err != nil {
		t.Fatalf("report.json: %v", err)
	}
	var report FlowReport
	if err := json.Unmarshal(data, &report); err != nil {
		t.Fatalf("decode report: %v", err)
	}
	if report.Passed || len(report.Steps) != 2 || report.Steps[0].OK || !report.Steps[0].Assertion ||
		report.Steps[1].OK || len(report.Crashes) != 1 || report.ErrorLogCount != 1 {
		t.Fatalf("unexpected failure report: %+v", report)
	}
	if report.Crashes[0].Package != "com.example.app" || !strings.Contains(report.Crashes[0].Message, "IllegalStateException") {
		t.Fatalf("crash record = %+v", report.Crashes[0])
	}
	if len(report.Bugs) < 3 {
		t.Fatalf("bugs = %+v", report.Bugs)
	}
	if status, stage := f.status(); status != "running" || stage != "emulator ready" {
		t.Fatalf("failed flow marked session unhealthy: %s/%s", status, stage)
	}
}

func TestAndroidTestFlowErrorLogsFailOnErrors(t *testing.T) {
	f := newToolkitFixture(t, uiXMLHandler(toolkitUIXML, func(line string) (string, error) {
		switch {
		case strings.Contains(line, "pidof com.example.app"):
			return "4321\n", nil
		case strings.Contains(line, "logcat") && strings.Contains(line, " -b "):
			return "12-26 09:00:00.000  4321  4321 I MyApp: clean crash buffer\n", nil
		case strings.Contains(line, "logcat"):
			return toolkitNormalLog, nil
		default:
			return "", nil
		}
	}))

	// Error logs are reported in Bugs but do not fail the flow by default.
	out := f.m.ExecuteTool(context.Background(), "android_test", f.opts(map[string]any{
		"title":   "Error Logs",
		"package": "com.example.app",
		"steps": []any{
			map[string]any{"action": "screenshot", "name": "ok"},
		},
	}))
	if !out.OK || !strings.Contains(out.Output, "Result: PASSED") ||
		!strings.Contains(out.Output, "Error-level log entries detected: 1") ||
		!strings.Contains(out.Output, "detected 1 error-level log entries") {
		t.Fatalf("default fail_on_errors = %+v", out)
	}
	// The same error logs fail the flow when fail_on_errors=true.
	out = f.m.ExecuteTool(context.Background(), "android_test", f.opts(map[string]any{
		"title":          "Strict Error Logs",
		"package":        "com.example.app",
		"fail_on_errors": true,
		"steps": []any{
			map[string]any{"action": "screenshot", "name": "ok"},
		},
	}))
	if out.OK || !strings.Contains(out.Output, "Result: FAILED") ||
		!strings.Contains(out.Output, "Error-level log entries detected: 1") {
		t.Fatalf("strict fail_on_errors = %+v", out)
	}

	// detect_bugs=false skips log collection entirely.
	f.adb.reset()
	out = f.m.ExecuteTool(context.Background(), "android_test", f.opts(map[string]any{
		"title":       "No Bug Detection",
		"package":     "com.example.app",
		"detect_bugs": false,
		"steps": []any{
			map[string]any{"action": "screenshot"},
		},
	}))
	if !out.OK || !strings.Contains(out.Output, "Error-level log entries detected: 0") ||
		!strings.Contains(out.Output, "Crashes/ANRs detected: 0") {
		t.Fatalf("detect_bugs false = %+v", out)
	}
	if f.adb.saw("logcat") {
		t.Fatalf("detect_bugs=false still fetched logs: %v", f.adb.lines())
	}
}

func TestAndroidTestFlowValidationVisionAndReportDir(t *testing.T) {
	f := newToolkitFixture(t, uiXMLHandler(toolkitUIXML, func(line string) (string, error) {
		if strings.Contains(line, "logcat") {
			return "", nil
		}
		return "", nil
	}))
	f.m.ensureHook = func(context.Context, *session, func(string)) error {
		t.Fatal("validation failures should not start the emulator")
		return nil
	}

	for _, args := range []map[string]any{
		{},
		{"steps": []any{}},
		{"steps": "nope"},
		{"steps": []any{map[string]any{"action": "analyze"}}},
		{"steps": []any{map[string]any{"action": "no_such_action"}}},
		{"steps": []any{map[string]any{"action": "screenshot"}}, "report_dir": "../escape"},
		{"steps": []any{map[string]any{"action": "screenshot"}}, "report_dir": "/tmp/escape"},
	} {
		out := f.m.ExecuteTool(context.Background(), "android_test", f.opts(args))
		if out.OK {
			t.Fatalf("invalid flow %v unexpectedly passed: %+v", args, out)
		}
	}
	// Analyze without a vision-capable model fails clearly but still writes the
	// reproducible failure report.
	out := f.m.ExecuteTool(context.Background(), "android_test", ToolOptions{
		ProjectID: f.s.projectID, ProjectPath: f.root,
		Args: map[string]any{
			"title":   "Vision Needed",
			"package": "com.example.app",
			"steps": []any{
				map[string]any{"action": "analyze", "prompt": "What is on screen?"},
			},
		},
		Vision: media.VisionModel{Name: "text-only", Vision: false},
	})
	if out.OK || !strings.Contains(out.Output, "does not have vision") ||
		!strings.Contains(out.Output, "Report JSON:") {
		t.Fatalf("flow analyze without vision = %+v", out)
	}
	// Unsupported action writes a report for the failed step.
	out = f.m.ExecuteTool(context.Background(), "android_test", f.opts(map[string]any{
		"title":   "Bad Step",
		"package": "com.example.app",
		"steps": []any{
			map[string]any{"action": "no_such_action"},
		},
	}))
	if out.OK || !strings.Contains(out.Output, "Unsupported android_test step action") ||
		!strings.Contains(out.Output, "Report JSON: .ks-agent/reports/android/Bad-Step-") {
		t.Fatalf("unsupported step = %+v", out)
	}
}

func TestAndroidTestFlowInstallReachesAppsInstall(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "app.apk"), []byte("fake apk"), 0o644); err != nil {
		t.Fatal(err)
	}
	m := New(&config.Config{})
	t.Cleanup(m.Close)
	ctx, cancel := context.WithCancel(context.Background())
	s := &session{
		projectID: projectIDForTests, projectPath: root, token: "tok",
		status: "running", stage: "emulator ready", width: 720, height: 1280,
		lastActive: time.Now(), ctx: ctx, cancel: cancel,
	}
	m.installEmu(readyTestEmulator())
	m.mu.Lock()
	m.sessions[s.projectID] = s
	m.mu.Unlock()
	m.ensureHook = func(context.Context, *session, func(string)) error { return nil }
	adb := &fakeADB{handler: func(args []string) (string, error) {
		line := strings.Join(args, " ")
		switch {
		case strings.Contains(line, "install -r -t"):
			return "Success\n", nil
		case strings.Contains(line, "am start"):
			return "Starting: Intent { }\nStatus: ok\n", nil
		case strings.Contains(line, "pidof com.example.app"):
			return "777\n", nil
		case strings.Contains(line, "logcat"):
			return "12-26 09:00:00.000  777  777 I MyApp: started\n", nil
		default:
			return "", nil
		}
	}}
	m.adbRun = adb.run
	png := testPNG(t)
	m.rawCapture = func(context.Context, sdkInfo, string) ([]byte, error) { return png, nil }

	out := m.ExecuteTool(context.Background(), "android_test", ToolOptions{
		ProjectID: projectIDForTests, ProjectPath: root,
		Args: map[string]any{
			"title":   "Install Flow",
			"package": "com.example.app",
			"steps": []any{
				map[string]any{
					"action": "install_app", "apk": "app.apk",
					"package": "com.example.app", "activity": ".MainActivity",
				},
				map[string]any{"action": "screenshot", "name": "launched"},
			},
		},
	})
	if !out.OK {
		t.Fatalf("install flow failed: %+v", out)
	}
	if !adb.saw("-s", "emulator-5554", "install", "-r", "-t", filepath.Join(root, "app.apk")) ||
		!adb.saw("shell am start -W -n com.example.app/.MainActivity") {
		t.Fatalf("install flow calls = %v", adb.lines())
	}
	if !strings.Contains(out.Output, "Result: PASSED (2/2 steps passed") ||
		!strings.Contains(out.Output, "Package: com.example.app") {
		t.Fatalf("install flow output = %s", out.Output)
	}
}
