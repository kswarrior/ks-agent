package android

import (
	"context"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"time"
)

func (m *Manager) toolDevice(ctx context.Context, opts ToolOptions) ToolOutcome {
	action := strings.ToLower(strings.TrimSpace(toolStrAny(opts.Args, "action", "command")))
	if action == "" {
		action = "info"
	}
	switch action {
	case "info", "state", "device_info":
		return m.deviceInfo(ctx, opts)
	case "permissions", "permission_list":
		return m.devicePermissions(ctx, opts)
	case "grant", "revoke":
		return m.devicePermissionChange(ctx, opts, action)
	case "notifications", "notification_list":
		return m.deviceNotifications(ctx, opts)
	case "notification_shade", "shade", "status_bar", "statusbar":
		return m.deviceNotificationShade(ctx, opts)
	case "orientation", "rotation":
		return m.deviceOrientation(ctx, opts)
	case "dialogs", "dialog":
		return m.deviceDialogs(ctx, opts)
	case "lifecycle", "life_cycle":
		return m.deviceLifecycle(ctx, opts)
	default:
		return failOut("Unknown android_device action %q. Use info, permissions, grant, revoke, notifications, notification_shade, orientation, dialogs or lifecycle.", action)
	}
}

func parseBatteryInfo(out string) map[string]string {
	info := map[string]string{}
	for _, raw := range strings.Split(out, "\n") {
		line := strings.TrimSpace(raw)
		if line == "" || !strings.Contains(line, ":") {
			continue
		}
		key, value := line, ""
		if idx := strings.IndexByte(line, ':'); idx > 0 {
			key = strings.TrimSpace(line[:idx])
			value = strings.TrimSpace(line[idx+1:])
		}
		switch strings.ToLower(key) {
		case "level", "scale", "status", "health", "present", "ac powered", "usb powered", "wireless powered", "voltage", "temperature":
			info[strings.ToLower(key)] = value
		}
	}
	return info
}

func formatBatteryInfo(info map[string]string) string {
	if len(info) == 0 {
		return ""
	}
	parts := []string{}
	if level := info["level"]; level != "" {
		text := level + "%"
		if scale := info["scale"]; scale != "" && scale != "100" {
			text += " (scale " + scale + ")"
		}
		parts = append(parts, "level "+text)
	}
	if status := info["status"]; status != "" {
		text := status
		statusNames := map[string]string{
			"1": "unknown", "2": "charging", "3": "discharging", "4": "not charging", "5": "full",
		}
		if name, ok := statusNames[status]; ok {
			text += " (" + name + ")"
		}
		parts = append(parts, "status "+text)
	}
	if powered := info["ac powered"]; powered == "true" {
		parts = append(parts, "AC powered")
	}
	if powered := info["usb powered"]; powered == "true" {
		parts = append(parts, "USB powered")
	}
	if health := info["health"]; health != "" {
		parts = append(parts, "health "+health)
	}
	if value := info["temperature"]; value != "" {
		parts = append(parts, "temperature "+value)
	}
	if len(parts) == 0 {
		return ""
	}
	return strings.Join(parts, ", ")
}

func (m *Manager) deviceInfo(ctx context.Context, opts ToolOptions) ToolOutcome {
	var lines []string
	err := m.withToolDevice(opts.ProjectID, opts.ProjectPath, opts.RunID, func(callCtx context.Context, s *session, info sdkInfo, serial string) error {
		props := map[string]string{}
		for _, prop := range []string{"ro.product.manufacturer", "ro.product.model", "ro.build.version.release", "ro.build.version.sdk", "ro.build.version.security_patch", "ro.build.fingerprint"} {
			props[prop] = m.runDeviceOptional(callCtx, info, serial, "shell", "getprop", prop)
		}
		batteryOut := m.runDeviceOptional(callCtx, info, serial, "shell", "dumpsys", "battery")
		wmSize := m.runDeviceOptional(callCtx, info, serial, "shell", "wm", "size")
		densityOut := m.runDeviceOptional(callCtx, info, serial, "shell", "wm", "density")
		sizeW, sizeH, hasSize := parseWMSize(wmSize)
		if hasSize {
			s.mu.Lock()
			s.width, s.height = sizeW, sizeH
			s.mu.Unlock()
		}
		s.mu.Lock()
		w, h := s.bounds()
		rotation := s.rotation
		avd := s.avd
		status, stage := s.status, s.stage
		s.mu.Unlock()
		lines = append(lines, fmt.Sprintf("Emulator: %s (AVD %s, status %s/%s)", serial, avd, status, stage))
		lines = append(lines, fmt.Sprintf("Display: %dx%d, rotation %d", w, h, rotation))
		if density, ok := parseWMDensity(densityOut); ok {
			lines = append(lines, fmt.Sprintf("Density: %d dpi", density))
		}
		if props["ro.product.model"] != "" || props["ro.product.manufacturer"] != "" {
			lines = append(lines, "Model: "+strings.TrimSpace(props["ro.product.manufacturer"]+" "+props["ro.product.model"]))
		}
		if props["ro.build.version.release"] != "" || props["ro.build.version.sdk"] != "" {
			lines = append(lines, fmt.Sprintf("Android: %s (API %s)", b2s(props["ro.build.version.release"]), b2s(props["ro.build.version.sdk"])))
		}
		if props["ro.build.version.security_patch"] != "" {
			lines = append(lines, "Security patch: "+props["ro.build.version.security_patch"])
		}
		if props["ro.build.fingerprint"] != "" {
			lines = append(lines, "Fingerprint: "+props["ro.build.fingerprint"])
		}
		if battery := formatBatteryInfo(parseBatteryInfo(batteryOut)); battery != "" {
			lines = append(lines, "Battery: "+battery)
		}
		return nil
	})
	if err != nil {
		return failOut("Cannot read Android device info: %v", err)
	}
	return okOut(strings.Join(lines, "\n"))
}

func formatPermissionList(pkg string, info packageInfo) string {
	lines := []string{"Permissions for " + pkg}
	if len(info.Permissions) == 0 {
		lines = append(lines, "Runtime/install permissions: none reported")
	} else {
		lines = append(lines, "Runtime/install permissions:")
		keys := make([]string, 0, len(info.Permissions))
		for perm := range info.Permissions {
			keys = append(keys, perm)
		}
		sort.Strings(keys)
		for _, perm := range keys {
			state := "denied"
			if info.Permissions[perm] {
				state = "granted"
			}
			lines = append(lines, "  "+perm+": "+state)
		}
	}
	if len(info.RequestedPerms) > 0 {
		lines = append(lines, "Requested permissions:")
		for _, perm := range info.RequestedPerms {
			lines = append(lines, "  "+perm)
		}
	}
	return strings.Join(lines, "\n")
}

func (m *Manager) devicePermissions(ctx context.Context, opts ToolOptions) ToolOutcome {
	pkg, err := validatePackageArg(toolStr(opts.Args, "package"))
	if err != nil {
		return failOut("%v", err)
	}
	var dump string
	err = m.withToolDevice(opts.ProjectID, opts.ProjectPath, opts.RunID, func(callCtx context.Context, s *session, info sdkInfo, serial string) error {
		var runErr error
		dump, runErr = m.runDeviceADB(callCtx, 30*time.Second, info, serial, "shell", "dumpsys", "package", pkg)
		return runErr
	})
	if err != nil {
		return failOut("Cannot read permissions for %s: %v", pkg, err)
	}
	return okOut(formatPermissionList(pkg, parseDumpsysPackage(pkg, dump)))
}

var androidPermissionRe = regexp.MustCompile(`^[A-Za-z0-9_]+(\.[A-Za-z0-9_]+)+$`)

func (m *Manager) devicePermissionChange(ctx context.Context, opts ToolOptions, action string) ToolOutcome {
	pkg, err := validatePackageArg(toolStr(opts.Args, "package"))
	if err != nil {
		return failOut("%v", err)
	}
	perm := toolStrAny(opts.Args, "permission", "name")
	if !androidPermissionRe.MatchString(perm) {
		return failOut("permission is required and must be a valid Android permission name such as android.permission.CAMERA")
	}
	if action == "revoke" {
		ok, err := toolConfirm(ctx, opts, "Confirm Android permission revoke", fmt.Sprintf("Revoke %s from %s on the emulator?", perm, pkg))
		if err != nil {
			return failOut("Permission revoke cancelled: %v", err)
		}
		if !ok {
			return failOut("Permission revoke cancelled.")
		}
	}
	var out string
	err = m.withToolDevice(opts.ProjectID, opts.ProjectPath, opts.RunID, func(callCtx context.Context, s *session, info sdkInfo, serial string) error {
		var runErr error
		out, runErr = m.runDeviceADB(callCtx, 30*time.Second, info, serial, "shell", "pm", action, pkg, perm)
		return runErr
	})
	if err != nil {
		return failOut("Cannot %s %s for %s: %v%s", action, perm, pkg, err, formatTail(out, 400))
	}
	lower := strings.ToLower(out)
	if strings.Contains(lower, "error") || strings.Contains(lower, "exception") || strings.Contains(lower, "not a changeable permission") {
		return failOut("Cannot %s %s for %s: %s", action, perm, pkg, strings.TrimSpace(out))
	}
	return okOut(fmt.Sprintf("Permission %s for %s: %s", action, pkg, strings.TrimSpace(perm)) + emptySuffix(out))
}

func emptySuffix(out string) string {
	out = strings.TrimSpace(out)
	if out == "" {
		return ""
	}
	return " (" + out + ")"
}

// UINotification is one notification parsed from dumpsys notification.
type UINotification struct {
	Package string `json:"package"`
	ID      string `json:"id,omitempty"`
	Tag     string `json:"tag,omitempty"`
	Channel string `json:"channel,omitempty"`
	Title   string `json:"title,omitempty"`
	Text    string `json:"text,omitempty"`
}

var (
	notifRecordRe  = regexp.MustCompile(`NotificationRecord\(`)
	notifPkgRe     = regexp.MustCompile(`(?:^|\s)pkg=([A-Za-z0-9_.]+)`)
	notifIDRe      = regexp.MustCompile(`(?:^|\s)id=(-?\d+)`)
	notifTagRe     = regexp.MustCompile(`(?:^|\s)tag=(\S+)`)
	androidTitleRe = regexp.MustCompile(`android\.title=(.*)$`)
	androidTextRe  = regexp.MustCompile(`(?:android\.text|android\.bigText)=(.*)$`)
	androidSubText = regexp.MustCompile(`android\.subText=(.*)$`)
	channelKeyRe   = regexp.MustCompile(`channel=([^\s]+)`)
)

func cleanNotificationValue(value string) string {
	value = strings.TrimSpace(value)
	if value == "" || strings.EqualFold(value, "null") {
		return ""
	}
	if idx := strings.Index(value, "String ("); idx >= 0 {
		value = value[idx+len("String ("):]
		if strings.HasSuffix(value, ")") {
			value = strings.TrimSuffix(value, ")")
		}
	}
	if len(value) >= 2 && value[0] == '"' && value[len(value)-1] == '"' {
		value = value[1 : len(value)-1]
	}
	return strings.TrimSpace(value)
}

func parseNotifications(out string) []UINotification {
	lines := strings.Split(out, "\n")
	var records []UINotification
	for i := 0; i < len(lines); i++ {
		if !notifRecordRe.MatchString(lines[i]) {
			continue
		}
		header := lines[i]
		record := UINotification{}
		if m := notifPkgRe.FindStringSubmatch(header); m != nil {
			record.Package = m[1]
		}
		if record.Package == "" {
			// Some builds put package= on the header or opPkg= on following lines.
			for j := i; j < len(lines) && j < i+12; j++ {
				if m := regexp.MustCompile(`(?:pkg|opPkg)=([A-Za-z0-9_.]+)`).FindStringSubmatch(lines[j]); m != nil {
					record.Package = m[1]
					break
				}
			}
		}
		if m := notifIDRe.FindStringSubmatch(header); m != nil {
			record.ID = m[1]
		}
		if m := notifTagRe.FindStringSubmatch(header); m != nil {
			record.Tag = strings.Trim(m[1], "{}[],()")
			if strings.EqualFold(record.Tag, "null") {
				record.Tag = ""
			}
		}
		if m := channelKeyRe.FindStringSubmatch(header); m != nil {
			record.Channel = strings.Trim(m[1], "{}[],()")
		}
		for j := i + 1; j < len(lines) && j < i+220; j++ {
			line := lines[j]
			if notifRecordRe.MatchString(line) && j > i {
				break
			}
			trimmed := strings.TrimSpace(line)
			if strings.HasPrefix(trimmed, "NotificationRecord(") {
				break
			}
			if m := androidTitleRe.FindStringSubmatch(trimmed); m != nil && record.Title == "" {
				record.Title = cleanNotificationValue(m[1])
			}
			if m := androidTextRe.FindStringSubmatch(trimmed); m != nil && record.Text == "" {
				record.Text = cleanNotificationValue(m[1])
			}
			if m := androidSubText.FindStringSubmatch(trimmed); m != nil && record.Text == "" {
				record.Text = cleanNotificationValue(m[1])
			}
			if record.Package == "" && strings.Contains(trimmed, "opPkg=") {
				if idx := strings.Index(trimmed, "opPkg="); idx >= 0 {
					rest := trimmed[idx+len("opPkg="):]
					if sp := strings.IndexAny(rest, " \t,"); sp > 0 {
						rest = rest[:sp]
					}
					if validPackageName(rest) {
						record.Package = rest
					}
				}
			}
		}
		if record.Package != "" || record.Title != "" || record.Text != "" {
			records = append(records, record)
		}
	}
	return records
}

func (m *Manager) deviceNotifications(ctx context.Context, opts ToolOptions) ToolOutcome {
	pkg := toolStr(opts.Args, "package")
	if pkg != "" {
		if _, err := validatePackageArg(pkg); err != nil {
			return failOut("%v", err)
		}
	}
	limit := toolInt(opts.Args, "limit", 20)
	if limit <= 0 {
		limit = 20
	}
	if limit > 100 {
		limit = 100
	}
	var raw string
	err := m.withToolDevice(opts.ProjectID, opts.ProjectPath, opts.RunID, func(callCtx context.Context, s *session, info sdkInfo, serial string) error {
		out, err := m.runDeviceADB(callCtx, 35*time.Second, info, serial, "shell", "dumpsys", "notification", "--noredact")
		if err != nil {
			out, err = m.runDeviceADB(callCtx, 35*time.Second, info, serial, "shell", "dumpsys", "notification")
			if err != nil {
				return err
			}
		}
		raw = out
		return nil
	})
	if err != nil {
		return failOut("Cannot read Android notifications: %v", err)
	}
	all := parseNotifications(raw)
	var filtered []UINotification
	for _, n := range all {
		if pkg == "" || n.Package == pkg {
			filtered = append(filtered, n)
		}
	}
	if len(filtered) == 0 {
		msg := "No active notifications found."
		if pkg != "" {
			msg = "No active notifications found for " + pkg + "."
		}
		return okOut(msg)
	}
	var lines []string
	lines = append(lines, fmt.Sprintf("Active notifications (%d):", len(filtered)))
	for i, n := range filtered {
		if i >= limit {
			lines = append(lines, fmt.Sprintf("... %d more notifications omitted", len(filtered)-i))
			break
		}
		var parts []string
		parts = append(parts, "["+n.Package+"]")
		if n.ID != "" {
			parts = append(parts, "id="+n.ID)
		}
		if n.Tag != "" {
			parts = append(parts, "tag="+n.Tag)
		}
		if n.Channel != "" {
			parts = append(parts, "channel="+n.Channel)
		}
		if n.Title != "" {
			parts = append(parts, fmt.Sprintf("title=%q", n.Title))
		}
		if n.Text != "" {
			parts = append(parts, fmt.Sprintf("text=%q", n.Text))
		}
		lines = append(lines, fmt.Sprintf("%d. %s", i+1, strings.Join(parts, " ")))
	}
	return okOut(strings.Join(lines, "\n"))
}

func (m *Manager) deviceNotificationShade(ctx context.Context, opts ToolOptions) ToolOutcome {
	state := strings.ToLower(toolStrAny(opts.Args, "state", "mode", "shade"))
	if state == "" {
		if open, present := opts.Args["open"]; present {
			isOpen := toolBool(map[string]any{"open": open}, "open", true)
			if isOpen {
				state = "open"
			} else {
				state = "close"
			}
		} else {
			state = "open"
		}
	}
	state = strings.TrimSpace(state)
	if state == "shown" || state == "expand" {
		state = "open"
	}
	if state == "hidden" || state == "collapse" || state == "closed" || state == "dismiss" {
		state = "close"
	}
	panel := strings.ToLower(toolStrAny(opts.Args, "panel", "shade_type"))
	cmd := "cmd statusbar expand-notifications"
	label := "opened"
	if state == "close" {
		cmd = "cmd statusbar collapse"
		label = "closed"
	} else if state != "open" {
		return failOut("notification_shade state must be open or close")
	} else if panel == "settings" || panel == "quick_settings" || panel == "quick-settings" || panel == "quicksettings" {
		cmd = "cmd statusbar expand-settings"
		label = "opened quick settings"
	}
	var out string
	err := m.withToolDevice(opts.ProjectID, opts.ProjectPath, opts.RunID, func(callCtx context.Context, s *session, info sdkInfo, serial string) error {
		var runErr error
		out, runErr = m.runDeviceADB(callCtx, 20*time.Second, info, serial, "shell", cmd)
		return runErr
	})
	if err != nil {
		return failOut("Cannot %s Android notification shade: %v%s", state, err, formatTail(out, 300))
	}
	return okOut("Android notification shade " + label + ".")
}

func (m *Manager) deviceOrientation(ctx context.Context, opts ToolOptions) ToolOutcome {
	_, hasRotation := opts.Args["rotation"]
	_, hasAuto := opts.Args["auto"]
	if hasRotation {
		next := toolInt(opts.Args, "rotation", 0)
		if next < 0 || next > 3 {
			return failOut("rotation must be between 0 and 3")
		}
		var lines string
		err := m.withToolDevice(opts.ProjectID, opts.ProjectPath, opts.RunID, func(callCtx context.Context, s *session, info sdkInfo, serial string) error {
			cmd := fmt.Sprintf("settings put system accelerometer_rotation 0; settings put system user_rotation %d; wm user-rotation lock %d >/dev/null 2>&1 || true", next, next)
			out, err := m.runDeviceADB(callCtx, 20*time.Second, info, serial, "shell", cmd)
			if err != nil {
				return fmt.Errorf("%v%s", err, formatTail(out, 300))
			}
			s.mu.Lock()
			if (s.rotation % 2) != (next % 2) {
				s.width, s.height = s.height, s.width
			}
			s.rotation = next
			s.lastActive = time.Now()
			w, h := s.bounds()
			s.mu.Unlock()
			lines = fmt.Sprintf("Android orientation locked to rotation %d (%dx%d).", next, w, h)
			return nil
		})
		if err != nil {
			return failOut("Cannot set Android orientation: %v", err)
		}
		return okOut(lines)
	}
	if hasAuto {
		auto := toolBool(opts.Args, "auto", false)
		value := "0"
		message := "Android orientation set to manual rotation (auto-rotate off)."
		if auto {
			value = "1"
			message = "Android orientation set to automatic rotation."
		}
		var out string
		err := m.withToolDevice(opts.ProjectID, opts.ProjectPath, opts.RunID, func(callCtx context.Context, s *session, info sdkInfo, serial string) error {
			var runErr error
			out, runErr = m.runDeviceADB(callCtx, 20*time.Second, info, serial, "shell", "settings", "put", "system", "accelerometer_rotation", value)
			return runErr
		})
		if err != nil {
			return failOut("Cannot set Android orientation: %v%s", err, formatTail(out, 300))
		}
		return okOut(message)
	}
	var lines []string
	err := m.withToolDevice(opts.ProjectID, opts.ProjectPath, opts.RunID, func(callCtx context.Context, s *session, info sdkInfo, serial string) error {
		userRot := m.runDeviceOptional(callCtx, info, serial, "shell", "settings", "get", "system", "user_rotation")
		autoRot := m.runDeviceOptional(callCtx, info, serial, "shell", "settings", "get", "system", "accelerometer_rotation")
		windows := m.runDeviceOptional(callCtx, info, serial, "shell", "dumpsys", "window", "displays")
		s.mu.Lock()
		current := s.rotation
		s.mu.Unlock()
		if parsed, ok := parseRotation(windows); ok {
			current = parsed
		}
		autoLabel := "off"
		if strings.TrimSpace(autoRot) == "1" {
			autoLabel = "on"
		}
		lines = append(lines, fmt.Sprintf("Current rotation: %d", current))
		lines = append(lines, "User rotation setting: "+b2s(userRot))
		lines = append(lines, "Auto-rotate: "+autoLabel)
		return nil
	})
	if err != nil {
		return failOut("Cannot read Android orientation: %v", err)
	}
	return okOut(strings.Join(lines, "\n"))
}

// UIDialogButton is a tappable button inside a detected dialog.
type UIDialogButton struct {
	Text       string `json:"text"`
	ResourceID string `json:"resourceId,omitempty"`
	CenterX    int    `json:"x"`
	CenterY    int    `json:"y"`
}

// UIDialog is a system or app dialog detected from the UI hierarchy.
type UIDialog struct {
	Title   string           `json:"title,omitempty"`
	Message string           `json:"message,omitempty"`
	Package string           `json:"package,omitempty"`
	Buttons []UIDialogButton `json:"buttons,omitempty"`
}

// isSystemDialogPackage reports whether a package hosts Android system dialog
// activities. SystemUI and Settings are intentionally excluded because they
// render lots of non-dialog UI; their dialogs are detected by ids/classes and
// package-specific markers below.
func isSystemDialogPackage(pkg string) bool {
	pkg = strings.ToLower(strings.TrimSpace(pkg))
	if pkg == "" {
		return false
	}
	if pkg == "android" {
		return true
	}
	return strings.Contains(pkg, "permissioncontroller") || strings.Contains(pkg, "packageinstaller")
}

func isDialogButton(node UINode) bool {
	if !node.Clickable || strings.TrimSpace(node.Text) == "" {
		return false
	}
	lowerClass := strings.ToLower(node.ClassName)
	if strings.Contains(lowerClass, "button") {
		return true
	}
	lowerID := strings.ToLower(node.ResourceID)
	for _, marker := range []string{"button", "permission_allow", "permission_deny", "allow_button", "deny_button", "confirm", "cancel"} {
		if strings.Contains(lowerID, marker) {
			return true
		}
	}
	return false
}

// extractDialogs identifies the active dialog from visible UI hierarchy nodes.
func extractDialogs(nodes []UINode) []UIDialog {
	if len(nodes) == 0 {
		return nil
	}
	visible := make([]UINode, 0, len(nodes))
	for _, node := range nodes {
		if node.Bounds.visible() {
			visible = append(visible, node)
		}
	}
	if len(visible) == 0 {
		return nil
	}
	hasMarker := false
	title, message, dialogPkg := "", "", ""
	var buttons []UIDialogButton
	for _, node := range visible {
		lowerID := strings.ToLower(node.ResourceID)
		lowerClass := strings.ToLower(node.ClassName)
		if strings.HasSuffix(lowerID, ":id/alerttitle") || strings.HasSuffix(lowerID, ":id/message") ||
			strings.Contains(lowerID, "permission_message") || strings.Contains(lowerClass, "alertdialog") ||
			isSystemDialogPackage(node.Package) {
			hasMarker = true
		}
		if node.Package != "" && dialogPkg == "" && (strings.HasSuffix(lowerID, ":id/alerttitle") || strings.HasSuffix(lowerID, ":id/message") || isSystemDialogPackage(node.Package)) {
			dialogPkg = node.Package
		}
		text := strings.TrimSpace(node.Text)
		if strings.HasSuffix(lowerID, ":id/alerttitle") && title == "" {
			title = text
			hasMarker = true
		}
		if (strings.HasSuffix(lowerID, ":id/message") || strings.Contains(lowerID, "permission_message")) && message == "" && text != "" {
			message = text
			hasMarker = true
		}
		if isDialogButton(node) {
			cx, cy := node.Bounds.center()
			buttons = append(buttons, UIDialogButton{Text: text, ResourceID: node.ResourceID, CenterX: cx, CenterY: cy})
			if strings.HasSuffix(lowerID, ":id/button") || strings.Contains(lowerID, "permission_allow") || strings.Contains(lowerID, "permission_deny") {
				hasMarker = true
			}
		}
	}
	if !hasMarker {
		return nil
	}
	// If no explicit title/message IDs were present (for example a custom
	// AlertDialog layout), fall back to text nodes in the dialog window.
	if title == "" || message == "" {
		for _, node := range visible {
			text := strings.TrimSpace(node.Text)
			if text == "" || isDialogButton(node) {
				continue
			}
			lowerID := strings.ToLower(node.ResourceID)
			isMessageNode := strings.HasSuffix(lowerID, ":id/message") || strings.Contains(lowerID, "permission_message")
			isTitleNode := strings.HasSuffix(lowerID, ":id/alerttitle")
			lowerClass := strings.ToLower(node.ClassName)
			if strings.Contains(lowerClass, "textview") || strings.HasSuffix(lowerClass, ".textview") {
				if title == "" && !isMessageNode {
					title = text
				} else if message == "" && text != title && !isTitleNode {
					message = text
				}
			}
		}
	}
	if dialogPkg == "" {
		for _, node := range visible {
			if node.Package != "" {
				dialogPkg = node.Package
				break
			}
		}
	}
	return []UIDialog{{Title: title, Message: message, Package: dialogPkg, Buttons: buttons}}
}

func formatDialogs(dialogs []UIDialog) string {
	if len(dialogs) == 0 {
		return "No dialog detected."
	}
	var lines []string
	for i, dialog := range dialogs {
		lines = append(lines, fmt.Sprintf("Dialog %d:", i+1))
		if dialog.Package != "" {
			lines = append(lines, "  Package: "+dialog.Package)
		}
		if dialog.Title != "" {
			lines = append(lines, "  Title: "+dialog.Title)
		}
		if dialog.Message != "" {
			lines = append(lines, "  Message: "+dialog.Message)
		}
		if len(dialog.Buttons) == 0 {
			lines = append(lines, "  Buttons: none detected")
		} else {
			lines = append(lines, "  Buttons:")
			for _, button := range dialog.Buttons {
				label := button.Text
				if button.ResourceID != "" {
					label += " (" + button.ResourceID + ")"
				}
				lines = append(lines, fmt.Sprintf("    - %s at (%d,%d)", label, button.CenterX, button.CenterY))
			}
		}
	}
	return strings.Join(lines, "\n")
}

func (m *Manager) deviceDialogs(ctx context.Context, opts ToolOptions) ToolOutcome {
	button := strings.TrimSpace(toolStr(opts.Args, "button"))
	buttonID := strings.TrimSpace(toolStr(opts.Args, "button_id"))
	var dialogs []UIDialog
	var tapped *UIDialogButton
	err := m.withToolDevice(opts.ProjectID, opts.ProjectPath, opts.RunID, func(callCtx context.Context, s *session, info sdkInfo, serial string) error {
		nodes, _, dumpErr := m.dumpHierarchy(callCtx, info, serial)
		if dumpErr != nil {
			return dumpErr
		}
		dialogs = extractDialogs(nodes)
		if button == "" && buttonID == "" {
			return nil
		}
		if len(dialogs) == 0 {
			return fmt.Errorf("no dialog detected to press %q", firstNonEmptyTool(button, buttonID))
		}
		for _, dialog := range dialogs {
			for _, candidate := range dialog.Buttons {
				if (buttonID != "" && (strings.EqualFold(candidate.ResourceID, buttonID) || strings.HasSuffix(strings.ToLower(candidate.ResourceID), ":"+strings.ToLower(buttonID)))) ||
					(buttonID == "" && strings.EqualFold(strings.TrimSpace(candidate.Text), button)) {
					c := candidate
					tapped = &c
					break
				}
			}
			if tapped != nil {
				break
			}
		}
		if tapped == nil {
			return fmt.Errorf("dialog button %q was not found", firstNonEmptyTool(button, buttonID))
		}
		if err := m.Input(opts.ProjectID, s.token, Input{Type: "tap", X: tapped.CenterX, Y: tapped.CenterY}); err != nil {
			return err
		}
		return nil
	})
	if err != nil {
		return failOut("Dialog inspection failed: %v", err)
	}
	output := formatDialogs(dialogs)
	if tapped != nil {
		output = fmt.Sprintf("Pressed dialog button %q at (%d,%d).\n%s", tapped.Text, tapped.CenterX, tapped.CenterY, output)
	}
	return okOut(output)
}

func firstNonEmptyTool(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return strings.TrimSpace(value)
		}
	}
	return ""
}

func parseWakefulness(out string) (string, bool) {
	for _, raw := range strings.Split(out, "\n") {
		line := strings.TrimSpace(raw)
		for _, prefix := range []string{"mWakefulness=", "Wakefulness="} {
			if strings.HasPrefix(line, prefix) {
				value := strings.TrimSpace(strings.TrimPrefix(line, prefix))
				value = strings.Trim(value, `",`)
				return value, true
			}
		}
	}
	return "", false
}

func parseKeyguardLocked(out string) (bool, bool) {
	patterns := []*regexp.Regexp{
		regexp.MustCompile(`(?i)keyguardShowing=(true|false)`),
		regexp.MustCompile(`(?i)mShowingLockscreen=(true|false)`),
		regexp.MustCompile(`(?i)showing=(true|false)`),
	}
	for _, raw := range strings.Split(out, "\n") {
		line := strings.TrimSpace(raw)
		for _, re := range patterns {
			if m := re.FindStringSubmatch(line); m != nil {
				return strings.EqualFold(m[1], "true"), true
			}
		}
	}
	return false, false
}

func (m *Manager) deviceLifecycle(ctx context.Context, opts ToolOptions) ToolOutcome {
	step := strings.ToLower(strings.TrimSpace(toolStrAny(opts.Args, "step", "event")))
	pkg := toolStr(opts.Args, "package")
	if pkg != "" {
		if _, err := validatePackageArg(pkg); err != nil {
			return failOut("%v", err)
		}
	}
	if step == "" {
		step = "state"
	}
	var lines []string
	err := m.withToolDevice(opts.ProjectID, opts.ProjectPath, opts.RunID, func(callCtx context.Context, s *session, info sdkInfo, serial string) error {
		stepLabel := ""
		switch step {
		case "state", "inspect":
		case "wake", "wakeup":
			if out, err := m.runDeviceADB(callCtx, 20*time.Second, info, serial, "shell", "input", "keyevent", "KEYCODE_WAKEUP"); err != nil {
				return fmt.Errorf("wake failed: %v%s", err, formatTail(out, 300))
			}
			stepLabel = "wake"
		case "sleep", "screen_off":
			if out, err := m.runDeviceADB(callCtx, 20*time.Second, info, serial, "shell", "input", "keyevent", "KEYCODE_SLEEP"); err != nil {
				return fmt.Errorf("sleep failed: %v%s", err, formatTail(out, 300))
			}
			stepLabel = "sleep"
		case "unlock", "dismiss_keyguard", "dismiss":
			if out, err := m.runDeviceADB(callCtx, 20*time.Second, info, serial, "shell", "wm", "dismiss-keyguard"); err != nil {
				return fmt.Errorf("unlock failed: %v%s", err, formatTail(out, 300))
			}
			stepLabel = "unlock"
		case "home", "background":
			if out, err := m.runDeviceADB(callCtx, 20*time.Second, info, serial, "shell", "input", "keyevent", "KEYCODE_HOME"); err != nil {
				return fmt.Errorf("home/background failed: %v%s", err, formatTail(out, 300))
			}
			stepLabel = "home/background"
		case "foreground", "launch", "restart":
			if pkg == "" {
				return fmt.Errorf("package is required for lifecycle step %s", step)
			}
			if step == "restart" {
				if _, err := m.runDeviceADB(callCtx, 20*time.Second, info, serial, "shell", "am", "force-stop", pkg); err != nil {
					return fmt.Errorf("restart force-stop failed: %v", err)
				}
			}
			logf := func(line string) { m.sessionLog(s, line) }
			if err := m.adbLaunch(callCtx, s, info, serial, pkg, toolStr(opts.Args, "activity"), true, logf); err != nil {
				return fmt.Errorf("%s failed: %v", step, err)
			}
			s.mu.Lock()
			s.packageName = pkg
			s.status = "running"
			s.stage = "app foreground"
			s.lastActive = time.Now()
			s.mu.Unlock()
			stepLabel = step
		default:
			return fmt.Errorf("unsupported lifecycle step %q (use wake, sleep, unlock, home/background, foreground, launch or restart)", step)
		}
		s.mu.Lock()
		s.lastActive = time.Now()
		s.mu.Unlock()
		activityOut := m.runDeviceOptional(callCtx, info, serial, "shell", "dumpsys", "activity", "activities")
		powerOut := m.runDeviceOptional(callCtx, info, serial, "shell", "dumpsys", "power")
		policyOut := m.runDeviceOptional(callCtx, info, serial, "shell", "dumpsys", "window", "policy")
		fgPkg, fgActivity, fgComponent, hasFg := parseForegroundActivity(activityOut)
		targetPkg := pkg
		if targetPkg == "" {
			targetPkg = fgPkg
		}
		pid := m.packagePIDDevice(callCtx, info, serial, targetPkg)
		wakefulness, _ := parseWakefulness(powerOut)
		locked, hasLocked := parseKeyguardLocked(policyOut)
		if stepLabel != "" {
			lines = append(lines, "Lifecycle step performed: "+stepLabel)
		}
		lines = append(lines, "Lifecycle state:")
		if hasFg {
			lines = append(lines, "  Foreground: "+fgComponent)
			if fgActivity != "" {
				lines = append(lines, "  Foreground activity: "+fgActivity)
			}
		} else {
			lines = append(lines, "  Foreground: unknown")
		}
		if targetPkg != "" {
			if pid > 0 {
				lines = append(lines, fmt.Sprintf("  App process: %s (PID %d)", targetPkg, pid))
			} else {
				lines = append(lines, "  App process: "+targetPkg+" (not running)")
			}
		}
		if wakefulness != "" {
			lines = append(lines, "  Wakefulness: "+wakefulness)
		}
		if hasLocked {
			lines = append(lines, fmt.Sprintf("  Keyguard locked: %t", locked))
		}
		return nil
	})
	if err != nil {
		return failOut("Android lifecycle action failed: %v", err)
	}
	return okOut(strings.Join(lines, "\n"))
}
