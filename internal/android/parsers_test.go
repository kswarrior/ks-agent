package android

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

func TestParseUIHierarchyAndSelectors(t *testing.T) {
	const xml = `<?xml version='1.0' encoding='UTF-8' standalone='yes' ?>
<hierarchy rotation="0">
  <node index="0" text="Sign in" resource-id="com.example.app:id/login_button" class="android.widget.Button" package="com.example.app" content-desc="Login" clickable="true" enabled="true" focusable="true" focused="false" scrollable="false" checkable="false" checked="false" selected="false" password="false" bounds="[100,200][300,260]" />
  <node index="1" text="Email" resource-id="com.example.app:id/email" class="android.widget.EditText" package="com.example.app" content-desc="Email address" clickable="true" enabled="true" focusable="true" focused="true" scrollable="false" bounds="[0,100][720,180]" />
  <node index="2" text="Hidden" resource-id="com.example.app:id/hidden" class="android.widget.TextView" package="com.example.app" clickable="false" enabled="false" bounds="[0,0][0,0]" />
  <node index="3" text="Camera" resource-id="com.example.app:id/check_camera" class="android.widget.CheckBox" package="com.example.app" clickable="true" enabled="true" checkable="true" checked="true" bounds="[10,300][50,340]" />
</hierarchy>`
	nodes, err := parseUIHierarchy(xml)
	if err != nil {
		t.Fatalf("parseUIHierarchy: %v", err)
	}
	if len(nodes) != 4 {
		t.Fatalf("nodes = %d, want 4", len(nodes))
	}
	first := nodes[0]
	if first.Text != "Sign in" || first.ResourceID != "com.example.app:id/login_button" ||
		first.ContentDesc != "Login" || first.ClassName != "android.widget.Button" ||
		first.Package != "com.example.app" || !first.Clickable || !first.Enabled || !first.Focusable || first.Focused {
		t.Fatalf("unexpected first node: %+v", first)
	}
	if first.Bounds != (UIBounds{Left: 100, Top: 200, Right: 300, Bottom: 260}) {
		t.Fatalf("bounds = %+v", first.Bounds)
	}
	if cx, cy := first.Bounds.center(); cx != 200 || cy != 230 {
		t.Fatalf("center = (%d,%d)", cx, cy)
	}
	if !nodes[2].Bounds.visible() {
		// expected invisible
	} else {
		t.Fatal("zero-sized bounds should not be visible")
	}
	if nodes[2].Enabled {
		t.Fatal("enabled=false should parse as false")
	}
	if !nodes[3].Checkable || !nodes[3].Checked {
		t.Fatalf("checkbox flags not parsed: %+v", nodes[3])
	}
	if nodes[1].Focused != true {
		t.Fatal("focused=true should parse as true")
	}

	if _, err := parseUIHierarchy(""); err == nil {
		t.Fatal("empty XML should fail")
	}
	if _, err := parseUIHierarchy("<hierarchy></hierarchy>"); err == nil {
		t.Fatal("XML without nodes should fail")
	}
	if _, err := parseUIHierarchy("<hierarchy><node"); err == nil {
		t.Fatal("malformed XML should fail")
	}
	if _, ok := parseUIBounds("bad"); ok {
		t.Fatal("invalid bounds accepted")
	}

	matching := func(args map[string]any, want int) []UINode {
		t.Helper()
		sel, err := parseUISelector(args)
		if err != nil {
			t.Fatalf("parseUISelector(%v): %v", args, err)
		}
		got := findUINodes(nodes, sel)
		if len(got) != want {
			t.Fatalf("selector %v matched %d nodes, want %d", args, len(got), want)
		}
		return got
	}

	matching(map[string]any{"text": "Sign in"}, 1)
	matching(map[string]any{"resource_id": "login_button"}, 1)
	matching(map[string]any{"resourceId": "com.example.app:id/email"}, 1)
	matching(map[string]any{"id": "check_camera"}, 1)
	matching(map[string]any{"class": "Button"}, 1)
	matching(map[string]any{"class_name": "android.widget.EditText"}, 1)
	matching(map[string]any{"text_contains": "email"}, 1)
	matching(map[string]any{"text_regex": "^Cam"}, 1)
	matching(map[string]any{"content_desc": "Email address"}, 1)
	matching(map[string]any{"content_desc_contains": "email addr"}, 1)
	matching(map[string]any{"package": "com.example.app"}, 3)
	matching(map[string]any{"clickable": true}, 3)
	matching(map[string]any{"checked": true}, 1)
	matching(map[string]any{"node_index": 1}, 1)
	matching(map[string]any{"text": "Hidden"}, 0)
	matching(map[string]any{"text": "Hidden", "include_invisible": true}, 1)
	matching(map[string]any{"enabled": false, "include_invisible": true}, 1)

	got := matching(map[string]any{"text_contains": "i"}, 2)
	if got[0].Text != "Sign in" || got[1].Text != "Email" {
		t.Fatalf("unexpected text_contains matches: %+v", got)
	}

	if _, err := parseUISelector(map[string]any{}); err == nil {
		t.Fatal("empty selector should fail")
	}
	if _, err := parseUISelector(map[string]any{"text_regex": "["}); err == nil {
		t.Fatal("invalid regex should fail")
	}
	if !hasSelectorArg(map[string]any{"resource_id": "x"}) {
		t.Fatal("hasSelectorArg missed resource_id")
	}
	if hasSelectorArg(map[string]any{"action": "dump"}) {
		t.Fatal("hasSelectorArg false positive")
	}
	if matchResourceID("com.example:id/button", "other:id/button") {
		t.Fatal("unexpected resource id match")
	}
	if !matchClassName("android.widget.Button", "Button") {
		t.Fatal("short class name should match")
	}
	if matchClassName("android.widget.Button", "EditText") {
		t.Fatal("wrong short class name matched")
	}
	if display := formatUINode(first); !strings.Contains(display, `text="Sign in"`) ||
		!strings.Contains(display, "center=(200,230)") || !strings.Contains(display, "clickable=true") {
		t.Fatalf("display = %q", display)
	}
	if list := formatUINodeList(nodes, 2); !strings.Contains(list, "more matches omitted") {
		t.Fatalf("formatUINodeList = %q", list)
	}
}

func TestParseDumpsysPackage(t *testing.T) {
	dump := `Packages:
  Package [com.example.app] (abc123):
    userId=10123
    pkg=Package{def456 com.example.app}
    codePath=/data/app/~~abc==/com.example.app-xyz==/base.apk
    resourcePath=/data/app/~~abc==/com.example.app-xyz==/base.apk
    versionName=1.2.3
    versionCode=42 minSdk=23 targetSdk=33
    firstInstallTime=2025-01-02 03:04:05
    lastUpdateTime=2025-02-03 04:05:06
    dataDir=/data/user/0/com.example.app
    requested permissions:
      android.permission.INTERNET
      android.permission.CAMERA
      android.permission.RECORD_AUDIO
      com.example.app.permission.CUSTOM
    install permissions:
      android.permission.INTERNET: granted=true
      com.example.app.permission.CUSTOM: granted=true
    User 0: ceDataInode=1234 installed=true
      runtime permissions:
        android.permission.CAMERA: granted=true, flags=[ USER_SET ]
        android.permission.RECORD_AUDIO: granted=false, flags=[ USER_SET ]
`
	info := parseDumpsysPackage("com.example.app", dump)
	if info.Package != "com.example.app" || info.VersionName != "1.2.3" || info.VersionCode != "42" ||
		info.MinSDK != "23" || info.TargetSDK != "33" {
		t.Fatalf("unexpected package metadata: %+v", info)
	}
	if info.FirstInstall != "2025-01-02 03:04:05" || info.LastUpdate != "2025-02-03 04:05:06" {
		t.Fatalf("unexpected install times: %+v", info)
	}
	if info.CodePath != "/data/app/~~abc==/com.example.app-xyz==/base.apk" ||
		info.DataDir != "/data/user/0/com.example.app" {
		t.Fatalf("unexpected paths: %+v", info)
	}
	wantPerms := map[string]bool{
		"android.permission.INTERNET":       true,
		"android.permission.CAMERA":         true,
		"android.permission.RECORD_AUDIO":   false,
		"com.example.app.permission.CUSTOM": true,
	}
	for perm, want := range wantPerms {
		got, ok := info.Permissions[perm]
		if !ok || got != want {
			t.Fatalf("permission %s = %v (present %v), want %v", perm, got, ok, want)
		}
	}
	wantRequested := []string{
		"android.permission.CAMERA",
		"android.permission.INTERNET",
		"android.permission.RECORD_AUDIO",
		"com.example.app.permission.CUSTOM",
	}
	if strings.Join(info.RequestedPerms, ",") != strings.Join(wantRequested, ",") {
		t.Fatalf("requested perms = %v, want %v", info.RequestedPerms, wantRequested)
	}
	wantRuntime := []string{
		"android.permission.CAMERA",
		"android.permission.INTERNET",
		"com.example.app.permission.CUSTOM",
	}
	if strings.Join(info.RuntimePerms, ",") != strings.Join(wantRuntime, ",") {
		t.Fatalf("runtime perms = %v, want %v", info.RuntimePerms, wantRuntime)
	}
	formatted := formatPackageInfo(info)
	for _, want := range []string{
		"Version: 1.2.3 (code 42)",
		"Min SDK: 23",
		"Target SDK: 33",
		"Requested permissions:",
		"android.permission.RECORD_AUDIO=denied",
		"android.permission.CAMERA=granted",
	} {
		if !strings.Contains(formatted, want) {
			t.Fatalf("formatPackageInfo missing %q:\n%s", want, formatted)
		}
	}

	legacy := `Package [com.legacy.app] (1):
  versionName=0.9
  versionCode=9
  grantedPermissions:
    android.permission.INTERNET
    android.permission.ACCESS_FINE_LOCATION
  requested permissions:
    android.permission.INTERNET
    android.permission.ACCESS_FINE_LOCATION
    android.permission.VIBRATE
`
	legacyInfo := parseDumpsysPackage("com.legacy.app", legacy)
	if !legacyInfo.Permissions["android.permission.INTERNET"] || !legacyInfo.Permissions["android.permission.ACCESS_FINE_LOCATION"] {
		t.Fatalf("legacy grantedPermissions not parsed: %+v", legacyInfo)
	}
	if len(legacyInfo.RequestedPerms) != 3 {
		t.Fatalf("legacy requested perms = %v", legacyInfo.RequestedPerms)
	}
	if strings.Join(legacyInfo.RuntimePerms, ",") != "android.permission.ACCESS_FINE_LOCATION,android.permission.INTERNET" {
		t.Fatalf("legacy runtime perms = %v", legacyInfo.RuntimePerms)
	}
	if parsed := parseDumpsysPackage("com.empty", ""); parsed.Package != "com.empty" || len(parsed.Permissions) != 0 {
		t.Fatalf("empty dump parsed as %+v", parsed)
	}
}

func TestParseNotifications(t *testing.T) {
	out := `Notification Manager (dumpsys notification --noredact) :
  Notification List:
    NotificationRecord(0x1234: pkg=com.example.app user=UserHandle{0} id=7 tag=chat channelId=default channel=default)
      uid=10123 userId=0
      extras={
        android.title=String (New message)
        android.text=String (Hello from Alice)
      }
    NotificationRecord(0x5678: pkg=com.other.app id=-1 tag=null channel=updates)
      extras={
        android.title=String ("System update")
        android.bigText=String (Tap to install)
      }
    NotificationRecord(0x9999: id=3)
      opPkg=com.fallback.app
      extras={
        android.subText=String (Sub text)
      }
`
	records := parseNotifications(out)
	if len(records) != 3 {
		t.Fatalf("records = %d, want 3: %+v", len(records), records)
	}
	first := records[0]
	if first.Package != "com.example.app" || first.ID != "7" || first.Tag != "chat" ||
		first.Channel != "default" || first.Title != "New message" || first.Text != "Hello from Alice" {
		t.Fatalf("first notification = %+v", first)
	}
	second := records[1]
	if second.Package != "com.other.app" || second.ID != "-1" || second.Tag != "" ||
		second.Channel != "updates" || second.Title != "System update" || second.Text != "Tap to install" {
		t.Fatalf("second notification = %+v", second)
	}
	third := records[2]
	if third.Package != "com.fallback.app" || third.ID != "3" || third.Text != "Sub text" {
		t.Fatalf("third notification = %+v", third)
	}
	if got := parseNotifications("no notifications here"); len(got) != 0 {
		t.Fatalf("unexpected notifications: %+v", got)
	}
	if got := cleanNotificationValue(`String ("quoted")`); got != "quoted" {
		t.Fatalf("cleanNotificationValue = %q", got)
	}
	if got := cleanNotificationValue("null"); got != "" {
		t.Fatalf("cleanNotificationValue(null) = %q", got)
	}
}

func TestExtractDialogs(t *testing.T) {
	if !isSystemDialogPackage("android") ||
		!isSystemDialogPackage("com.android.permissioncontroller") ||
		!isSystemDialogPackage("com.google.android.packageinstaller") {
		t.Fatal("expected system dialog package")
	}
	if isSystemDialogPackage("com.android.systemui") || isSystemDialogPackage("com.android.settings") || isSystemDialogPackage("") {
		t.Fatal("unexpected system dialog package")
	}

	permissionNodes := []UINode{
		{
			Text: "Allow access?", ResourceID: "com.android.permissioncontroller:id/permission_message",
			ClassName: "android.widget.TextView", Package: "com.android.permissioncontroller",
			Bounds: UIBounds{Left: 100, Top: 300, Right: 620, Bottom: 380},
		},
		{
			Text: "While using the app", ResourceID: "com.android.permissioncontroller:id/permission_allow_foreground_only_button",
			ClassName: "android.widget.Button", Package: "com.android.permissioncontroller", Clickable: true,
			Bounds: UIBounds{Left: 100, Top: 400, Right: 620, Bottom: 460},
		},
		{
			Text: "Don't allow", ResourceID: "com.android.permissioncontroller:id/permission_deny_button",
			ClassName: "android.widget.Button", Package: "com.android.permissioncontroller", Clickable: true,
			Bounds: UIBounds{Left: 100, Top: 470, Right: 620, Bottom: 530},
		},
		{
			Text: "Hidden dialog text", ResourceID: "com.android.permissioncontroller:id/permission_message",
			ClassName: "android.widget.TextView", Package: "com.android.permissioncontroller",
			Bounds: UIBounds{Left: 0, Top: 0, Right: 0, Bottom: 0},
		},
	}
	dialogs := extractDialogs(permissionNodes)
	if len(dialogs) != 1 {
		t.Fatalf("dialogs = %+v", dialogs)
	}
	d := dialogs[0]
	if d.Package != "com.android.permissioncontroller" || d.Message != "Allow access?" || d.Title != "" {
		t.Fatalf("dialog = %+v", d)
	}
	if len(d.Buttons) != 2 {
		t.Fatalf("buttons = %+v", d.Buttons)
	}
	if d.Buttons[0].Text != "While using the app" || d.Buttons[0].CenterX != 360 || d.Buttons[0].CenterY != 430 {
		t.Fatalf("button[0] = %+v", d.Buttons[0])
	}
	if d.Buttons[1].Text != "Don't allow" || d.Buttons[1].CenterY != 500 {
		t.Fatalf("button[1] = %+v", d.Buttons[1])
	}
	if strings.Contains(formatDialogs(dialogs), "Hidden dialog text") {
		t.Fatal("invisible node leaked into dialog output")
	}

	alert := extractDialogs([]UINode{
		{
			Text: "Delete item?", ResourceID: "com.example:id/alertTitle", ClassName: "android.widget.TextView",
			Package: "com.example", Bounds: UIBounds{Left: 50, Top: 300, Right: 670, Bottom: 360},
		},
		{
			Text: "This cannot be undone.", ResourceID: "com.example:id/message", ClassName: "android.widget.TextView",
			Package: "com.example", Bounds: UIBounds{Left: 50, Top: 370, Right: 670, Bottom: 420},
		},
		{
			Text: "Cancel", ResourceID: "com.example:id/button2", ClassName: "android.widget.Button",
			Package: "com.example", Clickable: true, Bounds: UIBounds{Left: 100, Top: 440, Right: 300, Bottom: 500},
		},
		{
			Text: "Delete", ResourceID: "com.example:id/button1", ClassName: "android.widget.Button",
			Package: "com.example", Clickable: true, Bounds: UIBounds{Left: 420, Top: 440, Right: 620, Bottom: 500},
		},
	})
	if len(alert) != 1 || alert[0].Title != "Delete item?" || alert[0].Message != "This cannot be undone." ||
		alert[0].Package != "com.example" || len(alert[0].Buttons) != 2 {
		t.Fatalf("alert dialog = %+v", alert)
	}

	// Invisible dialog nodes must not trigger detection.
	if got := extractDialogs([]UINode{{
		Text: "Ghost", ResourceID: "com.example:id/alertTitle", ClassName: "android.widget.TextView",
		Package: "com.example", Bounds: UIBounds{Left: 0, Top: 0, Right: 0, Bottom: 0},
	}}); len(got) != 0 {
		t.Fatalf("invisible dialog detected: %+v", got)
	}
	// Plain app screens are not dialogs.
	if got := extractDialogs([]UINode{{
		Text: "Sign in", ResourceID: "com.example:id/login_button", ClassName: "android.widget.Button",
		Package: "com.example", Clickable: true, Bounds: UIBounds{Left: 100, Top: 200, Right: 500, Bottom: 260},
	}}); len(got) != 0 {
		t.Fatalf("non-dialog screen detected as dialog: %+v", got)
	}
	if got := extractDialogs(nil); len(got) != 0 {
		t.Fatalf("nil nodes returned dialog: %+v", got)
	}
	if got := formatDialogs(nil); got != "No dialog detected." {
		t.Fatalf("formatDialogs(nil) = %q", got)
	}
}

func TestParseCrashes(t *testing.T) {
	raw := `12-26 09:00:00.000  1234  1234 E AndroidRuntime: FATAL EXCEPTION: main
12-26 09:00:00.001  1234  1234 E AndroidRuntime: Process: com.example.app, PID: 1234
12-26 09:00:00.002  1234  1234 E AndroidRuntime: java.lang.RuntimeException: boom
12-26 09:00:00.003  1234  1234 E AndroidRuntime: 	at com.example.app.MainActivity.onCreate(MainActivity.java:10)
12-26 09:00:01.000  1000  1000 I ActivityManager: am_crash: [1234,0,com.example.app,123456,java.lang.IllegalStateException,Bad state,MainActivity.java,10]
12-26 09:00:02.000  1000  1000 E ActivityManager: ANR in com.example.slow
12-26 09:00:02.100  1000  1000 E ActivityManager: Reason: Input dispatching timed out
12-26 09:00:03.000  1000  1000 I ActivityManager: am_anr: [4321,0,com.example.anrapp,123,Input dispatching timed out]
12-26 09:00:04.000  2000  2000 F libc    : Fatal signal 11 (SIGSEGV), code 1 (SEGV_MAPERR), fault addr 0x0 in tid 2001 (RenderThread), pid 2000 (com.example.native)
12-26 09:00:04.010  2000  2000 F DEBUG   : pid: 2000, tid: 2001, name: com.example.native  >>> com.example.native <<<
12-26 09:00:04.020  2000  2000 F DEBUG   :     #00 pc 0000000000012345  /apex/com.android.runtime/lib64/bionic/libc.so (abort+123)
`
	crashes := parseCrashes(raw)
	if len(crashes) < 4 {
		t.Fatalf("crashes = %d, want at least 4: %+v", len(crashes), crashes)
	}
	var fatal, amCrash, anr, native *CrashRecord
	for i := range crashes {
		c := &crashes[i]
		switch {
		case c.Kind == "crash" && strings.Contains(c.Message, "RuntimeException"):
			fatal = c
		case c.Kind == "crash" && strings.Contains(c.Message, "am_crash"):
			amCrash = c
		case c.Kind == "anr" && strings.Contains(c.Message, "ANR in com.example.slow"):
			anr = c
		case c.Kind == "native_crash":
			native = c
		}
	}
	if fatal == nil {
		t.Fatalf("fatal exception crash not parsed: %+v", crashes)
	}
	if fatal.Process != "com.example.app" || fatal.Package != "com.example.app" {
		t.Fatalf("fatal process = %+v", fatal)
	}
	if len(fatal.Lines) < 3 {
		t.Fatalf("fatal lines = %v", fatal.Lines)
	}
	if amCrash == nil || amCrash.Package != "com.example.app" {
		t.Fatalf("am_crash not parsed: %+v", crashes)
	}
	if anr == nil || anr.Package != "com.example.slow" || !strings.Contains(anr.Message, "Input dispatching timed out") {
		t.Fatalf("ANR not parsed: %+v", crashes)
	}
	if native == nil || native.Package != "com.example.native" {
		t.Fatalf("native crash not parsed: %+v", crashes)
	}
	foundAmAnr := false
	for _, c := range crashes {
		if c.Kind == "anr" && c.Package == "com.example.anrapp" && strings.Contains(c.Message, "ANR:") {
			foundAmAnr = true
		}
	}
	if !foundAmAnr {
		t.Fatalf("am_anr not parsed: %+v", crashes)
	}

	filtered := filterCrashes(crashes, "com.example.app")
	if len(filtered) == 0 {
		t.Fatal("package filter returned no crashes")
	}
	for _, c := range filtered {
		if c.Package != "com.example.app" && !strings.HasPrefix(c.Process, "com.example.app") {
			t.Fatalf("unexpected crash for filter: %+v", c)
		}
	}
	if len(filterCrashes(crashes, "com.other")) != 0 {
		t.Fatal("filter matched unrelated package")
	}
	if len(filterCrashes(crashes, "")) != len(crashes) {
		t.Fatal("empty filter should return all crashes")
	}
	formatted := formatCrashes(filtered, 1)
	if !strings.Contains(formatted, "CRASH") || !strings.Contains(formatted, "omitted") {
		t.Fatalf("formatCrashes = %q", formatted)
	}
	if len(parseCrashes("12-26 09:00:00.000  1  1 I Tag: all good here")) != 0 {
		t.Fatal("plain logs produced crashes")
	}
	if len(parseCrashes("")) != 0 {
		t.Fatal("empty logcat produced crashes")
	}
	if got := packageFromProcess("com.example.app:remote"); got != "com.example.app" {
		t.Fatalf("packageFromProcess = %q", got)
	}
	if got := packageFromProcess("not a package"); got != "" {
		t.Fatalf("packageFromProcess invalid = %q", got)
	}
}

func TestParseLogcatAndFilters(t *testing.T) {
	raw := `--------- beginning of main
12-26 09:00:00.000  1234  1234 D MyTag   : debug message
12-26 09:00:01.000  1234  1235 I MyTag   : info message
12-26 09:00:02.000  1234  1236 W MyTag   : warn message
12-26 09:00:03.000  1234  1237 E MyTag   : error message
12-26 09:00:04.000  1234  1238 F MyTag   : fatal message
E/OtherTag(  2222): brief error
	at com.example.Stack.trace(File.java:1)
`
	entries := parseLogcat(raw)
	if len(entries) != 7 {
		t.Fatalf("entries = %d, want 7: %+v", len(entries), entries)
	}
	if entries[0].Timestamp != "12-26 09:00:00.000" || entries[0].PID != 1234 || entries[0].TID != 1234 ||
		entries[0].Level != "D" || entries[0].Tag != "MyTag" || entries[0].Message != "debug message" || !entries[0].Parsed {
		t.Fatalf("entry[0] = %+v", entries[0])
	}
	if entries[5].Level != "E" || entries[5].Tag != "OtherTag" || entries[5].PID != 2222 || entries[5].Message != "brief error" {
		t.Fatalf("brief entry = %+v", entries[5])
	}
	if entries[6].Parsed || entries[6].Message != "\tat com.example.Stack.trace(File.java:1)" {
		t.Fatalf("continuation entry = %+v", entries[6])
	}
	if got, ok := normalizeLogLevel("warn"); !ok || got != "W" {
		t.Fatalf("normalizeLogLevel = %q, %v", got, ok)
	}
	if got, ok := normalizeLogLevel("error"); !ok || got != "E" {
		t.Fatalf("normalizeLogLevel = %q, %v", got, ok)
	}
	if _, ok := normalizeLogLevel("bogus"); ok {
		t.Fatal("invalid level accepted")
	}
	if logLevelRank("I") != 2 || logLevelRank("Z") != -1 {
		t.Fatal("unexpected log level ranks")
	}

	if got := filterLogEntries(entries, logFilter{MinLevel: "E"}); len(got) != 3 {
		t.Fatalf("min-level filter = %d entries: %+v", len(got), got)
	}
	if got := filterLogEntries(entries, logFilter{MaxLevel: "W"}); len(got) != 3 {
		t.Fatalf("max-level filter = %d entries: %+v", len(got), got)
	}
	if got := filterLogEntries(entries, logFilter{Tag: "mytag"}); len(got) != 5 {
		t.Fatalf("tag filter = %d entries", len(got))
	}
	if got := filterLogEntries(entries, logFilter{Grep: "error"}); len(got) != 2 {
		t.Fatalf("grep filter = %d entries: %+v", len(got), got)
	}
	if got := filterLogEntries(entries, logFilter{Package: "com.example"}); len(got) != 1 {
		t.Fatalf("package text filter = %d entries: %+v", len(got), got)
	}
	if got := filterLogEntries(entries, logFilter{PID: 1234}); len(got) != 6 {
		t.Fatalf("pid filter = %d entries: %+v", len(got), got)
	}
	if got := filterLogEntries(entries, logFilter{Limit: 2}); len(got) != 2 || got[0].Level != "E" || got[1].Parsed {
		t.Fatalf("limit filter = %+v", got)
	}
	if got := formatLogEntries(entries[:2], 10); !strings.Contains(got, "MyTag: debug message") || !strings.Contains(got, "1235 I MyTag: info message") {
		t.Fatalf("formatLogEntries = %q", got)
	}
	if got := formatLogEntries(nil, 10); got != "" {
		t.Fatalf("formatLogEntries(nil) = %q", got)
	}

	conn := `Active default network: 100
NetworkAgentInfo{network{100}  transports: CELLULAR}
  validated=true
  LinkAddresses: [ 10.0.0.2/24 ]
  DnsAddresses: [ 8.8.8.8 ]
random line that should not match
Another NetworkAgentInfo{network{101} WIFI}`
	summary := parseConnectivitySummary(conn)
	if len(summary) < 3 {
		t.Fatalf("connectivity summary = %v", summary)
	}
	for _, line := range summary {
		if strings.Contains(line, "random line") {
			t.Fatalf("unexpected line in summary: %v", summary)
		}
	}
	if got := parseConnectivitySummary("nothing useful"); len(got) != 0 {
		t.Fatalf("unexpected summary: %v", got)
	}
}

func TestParseScreenAndDeviceHelpers(t *testing.T) {
	if w, h, ok := parseWMSize("Physical size: 1080x1920\nOverride size: 720x1280\n"); !ok || w != 720 || h != 1280 {
		t.Fatalf("parseWMSize override = %d x %d, %v", w, h, ok)
	}
	if w, h, ok := parseWMSize("Physical size: 1080x1920"); !ok || w != 1080 || h != 1920 {
		t.Fatalf("parseWMSize physical = %d x %d, %v", w, h, ok)
	}
	if w, h, ok := parseWMSize("Physical size: 1080x1920\nOverride size: 0x0"); !ok || w != 1080 || h != 1920 {
		t.Fatalf("parseWMSize invalid override = %d x %d, %v", w, h, ok)
	}
	if _, _, ok := parseWMSize("no size here"); ok {
		t.Fatal("parseWMSize false positive")
	}
	if d, ok := parseWMDensity("Physical density: 420\nOverride density: 480"); !ok || d != 480 {
		t.Fatalf("parseWMDensity override = %d, %v", d, ok)
	}
	if d, ok := parseWMDensity("Physical density: 420"); !ok || d != 420 {
		t.Fatalf("parseWMDensity = %d, %v", d, ok)
	}
	if _, ok := parseWMDensity("garbage"); ok {
		t.Fatal("parseWMDensity false positive")
	}

	pkg, activity, component, ok := parseForegroundActivity(`  mResumedActivity: ActivityRecord{abc u0 com.example.app/.MainActivity t123}`)
	if !ok || pkg != "com.example.app" || activity != ".MainActivity" || component != "com.example.app/.MainActivity" {
		t.Fatalf("parseForegroundActivity = %q %q %q %v", pkg, activity, component, ok)
	}
	pkg, activity, component, ok = parseForegroundActivity(`  mCurrentFocus=Window{abc u0 com.other/com.other.ui.HomeActivity}`)
	if !ok || pkg != "com.other" || activity != "com.other.ui.HomeActivity" || component != "com.other/com.other.ui.HomeActivity" {
		t.Fatalf("parseForegroundActivity full activity = %q %q %q %v", pkg, activity, component, ok)
	}
	if _, _, _, ok := parseForegroundActivity("nothing resumed"); ok {
		t.Fatal("parseForegroundActivity false positive")
	}

	if rot, ok := parseRotation("mCurrentRotation=ROTATION_90"); !ok || rot != 1 {
		t.Fatalf("parseRotation ROTATION_90 = %d, %v", rot, ok)
	}
	if rot, ok := parseRotation("mRotation=2"); !ok || rot != 2 {
		t.Fatalf("parseRotation 2 = %d, %v", rot, ok)
	}
	if rot, ok := parseRotation("rotation=ROTATION_270"); !ok || rot != 3 {
		t.Fatalf("parseRotation 270 = %d, %v", rot, ok)
	}
	if rot, ok := parseRotation("ROTATION_180"); !ok || rot != 2 {
		t.Fatalf("parseRotation fallback = %d, %v", rot, ok)
	}
	if _, ok := parseRotation("rotation=9"); ok {
		t.Fatal("invalid rotation accepted")
	}
	if _, ok := parseRotation(""); ok {
		t.Fatal("empty rotation accepted")
	}

	batteryOut := `Current Battery Service state:
  AC powered: false
  USB powered: true
  Wireless powered: false
  status: 2
  health: 2
  present: true
  level: 85
  scale: 100
  voltage: 4200
  temperature: 290
`
	battery := parseBatteryInfo(batteryOut)
	if battery["level"] != "85" || battery["usb powered"] != "true" || battery["temperature"] != "290" {
		t.Fatalf("parseBatteryInfo = %+v", battery)
	}
	formattedBattery := formatBatteryInfo(battery)
	if !strings.Contains(formattedBattery, "level 85%") || !strings.Contains(formattedBattery, "status 2 (charging)") ||
		!strings.Contains(formattedBattery, "USB powered") || !strings.Contains(formattedBattery, "temperature 290") {
		t.Fatalf("formatBatteryInfo = %q", formattedBattery)
	}
	if got := formatBatteryInfo(parseBatteryInfo("nothing")); got != "" {
		t.Fatalf("empty battery = %q", got)
	}
	scaled := formatBatteryInfo(map[string]string{"level": "50", "scale": "200"})
	if !strings.Contains(scaled, "scale 200") {
		t.Fatalf("scaled battery = %q", scaled)
	}

	if v, ok := parseWakefulness("  mWakefulness=Awake\n"); !ok || v != "Awake" {
		t.Fatalf("parseWakefulness = %q, %v", v, ok)
	}
	if v, ok := parseWakefulness(`Wakefulness="Asleep"`); !ok || v != "Asleep" {
		t.Fatalf("parseWakefulness quoted = %q, %v", v, ok)
	}
	if _, ok := parseWakefulness("nothing"); ok {
		t.Fatal("parseWakefulness false positive")
	}
	if locked, ok := parseKeyguardLocked("  keyguardShowing=true"); !ok || !locked {
		t.Fatalf("parseKeyguardLocked = %v, %v", locked, ok)
	}
	if locked, ok := parseKeyguardLocked("  mShowingLockscreen=false"); !ok || locked {
		t.Fatalf("parseKeyguardLocked false = %v, %v", locked, ok)
	}
	if _, ok := parseKeyguardLocked("nothing"); ok {
		t.Fatal("parseKeyguardLocked false positive")
	}
}

func TestInputHelpers(t *testing.T) {
	events := `add device 1: /dev/input/event2
  name:     "virtio_input_multi_touch_1"
  events:
    ABS_MT_POSITION_X     : value 0, min 0, max 4095, fuzz 0, flat 0, resolution 0
    ABS_MT_POSITION_Y     : value 0, min 10, max 2000, fuzz 0, flat 0, resolution 0
add device 2: /dev/input/event1
  name:     "goldfish-events-keyboard"
`
	devices := parseTouchDevices(events)
	if len(devices) != 2 {
		t.Fatalf("devices = %+v", devices)
	}
	dev := devices[0]
	if dev.Path != "/dev/input/event2" || dev.Name != "virtio_input_multi_touch_1" ||
		dev.MinX != 0 || dev.MaxX != 4095 || dev.MinY != 10 || dev.MaxY != 2000 {
		t.Fatalf("touch device = %+v", dev)
	}
	if chosen, ok := chooseTouchDevice(devices); !ok || chosen.Path != "/dev/input/event2" {
		t.Fatalf("chooseTouchDevice = %+v, %v", chosen, ok)
	}
	if chosen, ok := chooseTouchDevice([]touchDevice{{Path: "/dev/input/event9", Name: "keyboard"}}); !ok || chosen.Path != "/dev/input/event9" {
		t.Fatalf("fallback chooseTouchDevice = %+v, %v", chosen, ok)
	}
	if _, ok := chooseTouchDevice(nil); ok {
		t.Fatal("chooseTouchDevice(nil) should fail")
	}

	if got := mapRaw(0, 1080, 0, 1079); got != 0 {
		t.Fatalf("mapRaw(0) = %d", got)
	}
	if got := mapRaw(1079, 1080, 0, 1079); got != 1079 {
		t.Fatalf("mapRaw(max) = %d", got)
	}
	if got := mapRaw(540, 1081, 0, 1080); got != 540 {
		t.Fatalf("mapRaw(mid) = %d", got)
	}
	if got := mapRaw(-10, 100, 5, 105); got != 5 {
		t.Fatalf("mapRaw(clamp low) = %d", got)
	}
	if got := mapRaw(200, 100, 5, 105); got != 105 {
		t.Fatalf("mapRaw(clamp high) = %d", got)
	}

	s := &session{width: 720, height: 1280}
	m := New(nil)
	t.Cleanup(m.Close)
	ctx := context.Background()
	if _, err := m.buildInput(ctx, s, sdkInfo{}, "serial", "tap", map[string]any{}); err == nil {
		t.Fatal("tap without coordinates accepted")
	}
	tap, err := m.buildInput(ctx, s, sdkInfo{}, "serial", "tap", map[string]any{"x": 100, "y": 200})
	if err != nil || tap.Type != "tap" || tap.X != 100 || tap.Y != 200 {
		t.Fatalf("tap input = %+v, %v", tap, err)
	}
	longPress, err := m.buildInput(ctx, s, sdkInfo{}, "serial", "long_press", map[string]any{"x": 10, "y": 20, "duration_ms": 500})
	if err != nil || longPress.Type != "swipe" || longPress.X != 10 || longPress.Y != 20 ||
		longPress.X2 != 10 || longPress.Y2 != 20 || longPress.DurationMS != 500 {
		t.Fatalf("long_press input = %+v, %v", longPress, err)
	}
	scroll, err := m.buildInput(ctx, s, sdkInfo{}, "serial", "scroll", map[string]any{"direction": "down"})
	if err != nil || scroll.Type != "swipe" || scroll.X != 360 || scroll.Y != 1024 || scroll.X2 != 360 || scroll.Y2 != 256 || scroll.DurationMS != 300 {
		t.Fatalf("scroll down input = %+v, %v", scroll, err)
	}
	scrollRight, err := m.buildInput(ctx, s, sdkInfo{}, "serial", "scroll", map[string]any{"direction": "right"})
	if err != nil || scrollRight.X != 576 || scrollRight.Y != 640 || scrollRight.Y2 != 640 || scrollRight.X2 != 144 {
		t.Fatalf("scroll right input = %+v, %v", scrollRight, err)
	}
	if _, err := m.buildInput(ctx, s, sdkInfo{}, "serial", "scroll", map[string]any{"direction": "sideways"}); err == nil {
		t.Fatal("invalid scroll direction accepted")
	}
	text, err := m.buildInput(ctx, s, sdkInfo{}, "serial", "text", map[string]any{"text": "hello"})
	if err != nil || text.Type != "text" || text.Text != "hello" {
		t.Fatalf("text input = %+v, %v", text, err)
	}
	if _, err := m.buildInput(ctx, s, sdkInfo{}, "serial", "text", map[string]any{"text": "line\nbreak"}); err == nil {
		t.Fatal("control character text accepted")
	}
	key, err := m.buildInput(ctx, s, sdkInfo{}, "serial", "key", map[string]any{"key": "enter"})
	if err != nil || key.Key != "enter" {
		t.Fatalf("key input = %+v, %v", key, err)
	}
	rotate, err := m.buildInput(ctx, s, sdkInfo{}, "serial", "rotate", map[string]any{"rotation": 2})
	if err != nil || rotate.Rotation == nil || *rotate.Rotation != 2 {
		t.Fatalf("rotate input = %+v, %v", rotate, err)
	}
	rotateNext, err := m.buildInput(ctx, s, sdkInfo{}, "serial", "rotate", map[string]any{})
	if err != nil || rotateNext.Rotation != nil {
		t.Fatalf("rotate next input = %+v, %v", rotateNext, err)
	}
	if _, err := m.buildInput(ctx, s, sdkInfo{}, "serial", "explode", map[string]any{}); err == nil {
		t.Fatal("unknown input action accepted")
	}
}

func TestToolArgHelpersAndConfirmations(t *testing.T) {
	args := map[string]any{
		"str":    " value ",
		"num":    json.Number("12"),
		"float":  3.5,
		"whole":  4.0,
		"int":    7,
		"int64":  int64(9),
		"bool":   "yes",
		"boolNo": "off",
		"list":   []any{"a", " ", "b"},
		"list2":  []string{"c"},
		"nested": map[string]any{"x": 1},
		"badInt": "abc",
	}
	if got := toolStr(args, "str"); got != "value" {
		t.Fatalf("toolStr = %q", got)
	}
	if got := toolStr(args, "num"); got != "12" {
		t.Fatalf("toolStr num = %q", got)
	}
	if got := toolStr(args, "whole"); got != "4" {
		t.Fatalf("toolStr whole = %q", got)
	}
	if got := toolStr(args, "int64"); got != "9" {
		t.Fatalf("toolStr int64 = %q", got)
	}
	if got := toolStr(args, "float"); got != "3.5" {
		t.Fatalf("toolStr float = %q", got)
	}
	if got := toolStrAny(args, "missing", "str"); got != "value" {
		t.Fatalf("toolStrAny = %q", got)
	}
	if !toolBool(args, "bool", false) || toolBool(args, "boolNo", true) {
		t.Fatal("toolBool parsing failed")
	}
	if toolBool(args, "missing", true) != true {
		t.Fatal("toolBool fallback failed")
	}
	if toolInt(args, "num", 0) != 12 || toolInt(args, "int", 0) != 7 || toolInt(args, "int64", 0) != 9 {
		t.Fatal("toolInt parsing failed")
	}
	if toolInt(args, "badInt", 5) != 5 || toolInt(nil, "x", 6) != 6 {
		t.Fatal("toolInt fallback failed")
	}
	if toolFloat(map[string]any{"x": "2.5"}, "x", 0) != 2.5 {
		t.Fatal("toolFloat string parsing failed")
	}
	if got := toolStringList(args, "list"); len(got) != 2 || got[0] != "a" || got[1] != "b" {
		t.Fatalf("toolStringList []any = %v", got)
	}
	if got := toolStringList(args, "list2"); len(got) != 1 || got[0] != "c" {
		t.Fatalf("toolStringList []string = %v", got)
	}
	if got := toolStringList(map[string]any{"x": "one"}, "x"); len(got) != 1 || got[0] != "one" {
		t.Fatalf("toolStringList string = %v", got)
	}
	if got := toolMap(args, "nested"); got["x"] != 1 {
		t.Fatalf("toolMap = %v", got)
	}
	if toolMap(args, "missing") != nil {
		t.Fatal("toolMap missing should be nil")
	}
	if got := truncateOutput("abcdef", 3); got != "abc\n[... output truncated]" {
		t.Fatalf("truncateOutput = %q", got)
	}

	if _, err := toolConfirm(context.Background(), ToolOptions{}, "Header", "Question?"); err == nil ||
		!strings.Contains(err.Error(), "confirmation is unavailable") {
		t.Fatalf("nil confirm error = %v", err)
	}
	var captured ConfirmPrompt
	ok, err := toolConfirm(context.Background(), ToolOptions{
		Confirm: func(ctx context.Context, prompt ConfirmPrompt) (bool, error) {
			captured = prompt
			return true, nil
		},
	}, "", "Do the thing?")
	if err != nil || !ok {
		t.Fatalf("confirm approved = %v, %v", ok, err)
	}
	if captured.Header != "Confirm Android action" || captured.Question != "Do the thing?" ||
		len(captured.Options) != 2 || captured.Options[0] != "Confirm" || captured.Options[1] != "Cancel" {
		t.Fatalf("captured prompt = %+v", captured)
	}
	ok, err = toolConfirm(context.Background(), ToolOptions{
		Confirm: func(ctx context.Context, prompt ConfirmPrompt) (bool, error) {
			return false, nil
		},
	}, "Header", "Question?")
	if err == nil || ok || !strings.Contains(err.Error(), "declined") {
		t.Fatalf("declined confirm = %v, %v", ok, err)
	}
	confirmErr := errors.New("dialog failed")
	if _, err := toolConfirm(context.Background(), ToolOptions{
		Confirm: func(ctx context.Context, prompt ConfirmPrompt) (bool, error) {
			return false, confirmErr
		},
	}, "Header", "Question?"); !errors.Is(err, confirmErr) {
		t.Fatalf("confirm error = %v", err)
	}
	if _, err := toolConfirm(context.Background(), ToolOptions{
		Confirm: func(ctx context.Context, prompt ConfirmPrompt) (bool, error) {
			if len(prompt.Options) != 2 || prompt.Options[0] != "Yes" || prompt.Options[1] != "No" {
				t.Fatalf("custom options = %v", prompt.Options)
			}
			return true, nil
		},
	}, "Header", "Question?", "Yes", "No"); err != nil {
		t.Fatalf("custom options confirm error = %v", err)
	}

	if _, err := validatePackageArg("com.example.app"); err != nil {
		t.Fatalf("valid package rejected: %v", err)
	}
	if _, err := validatePackageArg("bad package"); err == nil {
		t.Fatal("invalid package accepted")
	}
	quoted, err := shellQuoteSimple("it's ok")
	if err != nil || quoted != `'it'\''s ok'` {
		t.Fatalf("shellQuoteSimple = %q, %v", quoted, err)
	}
	if _, err := shellQuoteSimple("bad\nvalue"); err == nil {
		t.Fatal("control characters accepted")
	}
	if got := sanitizeSlug(" Hello, World! / test "); got != "Hello-World-test" {
		t.Fatalf("sanitizeSlug = %q", got)
	}
	if got := sanitizeSlug(strings.Repeat("x", 100)); len(got) != 48 {
		t.Fatalf("sanitizeSlug length = %d", len(got))
	}
	if got := adbResultSummary("ok output", nil); got != "ok output" {
		t.Fatalf("adbResultSummary = %q", got)
	}
	if got := adbResultSummary("tail", errors.New("boom")); !strings.Contains(got, "boom") || !strings.Contains(got, "tail") {
		t.Fatalf("adbResultSummary error = %q", got)
	}

	if !IsToolkitTool("android_ui") || !IsToolkitTool("android_test") || IsToolkitTool("android_preview") || IsToolkitTool("other") {
		t.Fatal("IsToolkitTool classification failed")
	}
	names := ToolkitToolNames()
	if len(names) != 8 || names[0] != "android_preview" || names[7] != "android_test" {
		t.Fatalf("ToolkitToolNames = %v", names)
	}
}

func TestParseWMDensityPrefersOverride(t *testing.T) {
	// Guard against regression where the physical density was returned even
	// when an override density was present (Android applies the override).
	d, ok := parseWMDensity("Physical density: 420\nOverride density: 480")
	if !ok || d != 480 {
		t.Fatalf("density = %d, %v", d, ok)
	}
}
