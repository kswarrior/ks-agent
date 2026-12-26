package android

import (
	"context"
	"fmt"
	"regexp"
	"sort"
	"strings"
	"time"

	"ks-agent/internal/model"
)

func (m *Manager) runDeviceADB(ctx context.Context, timeout time.Duration, info sdkInfo, serial string, args ...string) (string, error) {
	full := append([]string{"-s", serial}, args...)
	return m.runADB(ctx, timeout, info, full...)
}

func parsePackageList(out string) []string {
	seen := map[string]bool{}
	var packages []string
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		line = strings.TrimPrefix(line, "package:")
		line = strings.TrimSpace(line)
		if line == "" || strings.ContainsAny(line, " \t") {
			continue
		}
		if !validPackageName(line) {
			continue
		}
		if !seen[line] {
			seen[line] = true
			packages = append(packages, line)
		}
	}
	sort.Strings(packages)
	return packages
}

type packageInfo struct {
	Package        string
	VersionName    string
	VersionCode    string
	MinSDK         string
	TargetSDK      string
	FirstInstall   string
	LastUpdate     string
	CodePath       string
	DataDir        string
	Permissions    map[string]bool
	RuntimePerms   []string
	RequestedPerms []string
}

var permissionNamePattern = regexp.MustCompile(`^[A-Za-z0-9_]+(\.[A-Za-z0-9_]+)+$`)

func parseDumpsysPackage(pkg, out string) packageInfo {
	info := packageInfo{Package: pkg, Permissions: map[string]bool{}}
	section := ""
	for _, raw := range strings.Split(out, "\n") {
		line := strings.TrimSpace(raw)
		if line == "" {
			continue
		}
		switch {
		case strings.HasSuffix(strings.ToLower(line), "permissions:"):
			section = strings.ToLower(line)
			continue
		case strings.HasSuffix(line, ":") && !strings.Contains(line, "="):
			if section != "" {
				section = ""
			}
		}
		if strings.HasPrefix(section, "runtime permissions") || strings.HasPrefix(section, "install permissions") {
			if idx := strings.Index(line, ":"); idx > 0 {
				perm := strings.TrimSpace(line[:idx])
				rest := line[idx+1:]
				if permissionNamePattern.MatchString(perm) {
					granted := strings.Contains(strings.ToLower(rest), "granted=true")
					if prev, exists := info.Permissions[perm]; !exists || granted || !prev {
						info.Permissions[perm] = granted
					}
				}
			}
			continue
		}
		if strings.HasPrefix(section, "grantedpermissions:") || strings.HasPrefix(section, "granted permissions") {
			// Legacy dumpsys format lists fully granted permissions one per line.
			perm := strings.TrimSpace(strings.Split(line, ":")[0])
			if permissionNamePattern.MatchString(perm) {
				info.Permissions[perm] = true
			}
			continue
		}
		if strings.HasPrefix(section, "requested permissions") {
			perm := strings.TrimSpace(strings.Split(line, ":")[0])
			if permissionNamePattern.MatchString(perm) {
				seen := false
				for _, existing := range info.RequestedPerms {
					if existing == perm {
						seen = true
						break
					}
				}
				if !seen {
					info.RequestedPerms = append(info.RequestedPerms, perm)
				}
			}
			continue
		}
		key := line
		value := ""
		if idx := strings.IndexByte(line, '='); idx > 0 {
			key = strings.TrimSpace(line[:idx])
			value = strings.TrimSpace(line[idx+1:])
		}
		switch key {
		case "versionName":
			if info.VersionName == "" {
				fields := strings.Fields(value)
				if len(fields) > 0 {
					info.VersionName = fields[0]
				}
			}
		case "versionCode":
			fields := strings.Fields(value)
			if len(fields) > 0 && info.VersionCode == "" {
				info.VersionCode = fields[0]
			}
			for _, field := range fields {
				if strings.HasPrefix(field, "minSdk=") && info.MinSDK == "" {
					info.MinSDK = strings.TrimPrefix(field, "minSdk=")
				}
				if strings.HasPrefix(field, "targetSdk=") && info.TargetSDK == "" {
					info.TargetSDK = strings.TrimPrefix(field, "targetSdk=")
				}
			}
		case "minSdk":
			if info.MinSDK == "" {
				info.MinSDK = value
			}
		case "targetSdk":
			if info.TargetSDK == "" {
				info.TargetSDK = value
			}
		case "firstInstallTime":
			info.FirstInstall = value
		case "lastUpdateTime":
			info.LastUpdate = value
		case "codePath":
			info.CodePath = value
		case "dataDir":
			info.DataDir = value
		}
	}
	for perm, granted := range info.Permissions {
		if granted {
			info.RuntimePerms = append(info.RuntimePerms, perm)
		}
	}
	sort.Strings(info.RuntimePerms)
	sort.Strings(info.RequestedPerms)
	return info
}

func formatPackageInfo(info packageInfo) string {
	lines := []string{"Package: " + info.Package}
	add := func(label, value string) {
		if strings.TrimSpace(value) != "" {
			lines = append(lines, label+": "+value)
		}
	}
	switch {
	case info.VersionName != "" && info.VersionCode != "":
		lines = append(lines, fmt.Sprintf("Version: %s (code %s)", info.VersionName, info.VersionCode))
	case info.VersionName != "":
		lines = append(lines, "Version: "+info.VersionName)
	case info.VersionCode != "":
		lines = append(lines, "Version code: "+info.VersionCode)
	}
	add("Min SDK", info.MinSDK)
	add("Target SDK", info.TargetSDK)
	add("First install", info.FirstInstall)
	add("Last update", info.LastUpdate)
	add("Code path", info.CodePath)
	add("Data dir", info.DataDir)
	if len(info.RequestedPerms) > 0 {
		lines = append(lines, "Requested permissions: "+strings.Join(info.RequestedPerms, ", "))
	}
	if len(info.Permissions) > 0 {
		keys := make([]string, 0, len(info.Permissions))
		for perm := range info.Permissions {
			keys = append(keys, perm)
		}
		sort.Strings(keys)
		parts := make([]string, 0, len(keys))
		for _, perm := range keys {
			state := "denied"
			if info.Permissions[perm] {
				state = "granted"
			}
			parts = append(parts, perm+"="+state)
		}
		lines = append(lines, "Runtime permissions: "+strings.Join(parts, ", "))
	}
	return strings.Join(lines, "\n")
}

func (m *Manager) sessionPackage(s *session) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return strings.TrimSpace(s.packageName)
}

func (m *Manager) toolApps(ctx context.Context, opts ToolOptions) ToolOutcome {
	action := strings.ToLower(strings.TrimSpace(toolStrAny(opts.Args, "action", "command")))
	if action == "" {
		action = "list"
	}
	switch action {
	case "launch", "install":
		optsLaunch := LaunchOptions{
			Module:   toolStr(opts.Args, "module"),
			APK:      toolStr(opts.Args, "apk"),
			Package:  toolStr(opts.Args, "package"),
			Activity: toolStr(opts.Args, "activity"),
		}
		if reuse, ok := opts.Args["reuse"].(bool); ok {
			optsLaunch.Reuse = reuse
		}
		if action == "install" || optsLaunch.APK != "" || optsLaunch.Module != "" || (optsLaunch.Package != "" && toolBool(opts.Args, "project", false)) {
			var st = model.AndroidStatus{ProjectID: opts.ProjectID}
			var err error
			if action == "install" {
				st, err = m.Install(opts.ProjectID, opts.ProjectPath, opts.RunID, optsLaunch)
			} else {
				st, err = m.Launch(opts.ProjectID, opts.ProjectPath, opts.RunID, optsLaunch)
			}
			if err != nil {
				return failOut("Android app %s failed: %v", action, err)
			}
			return okOut(fmt.Sprintf("Status: %s (%s)\nPackage: %s\nActivity: %s\nEmulator: %s (%dx%d)", st.Status, st.Stage, st.PackageName, st.Activity, st.Serial, st.Width, st.Height))
		}
		pkg := toolStr(opts.Args, "package")
		if pkg == "" {
			// No package target: build/install/launch the project app.
			st, err := m.Launch(opts.ProjectID, opts.ProjectPath, opts.RunID, optsLaunch)
			if err != nil {
				return failOut("Android app launch failed: %v", err)
			}
			return okOut(fmt.Sprintf("Status: %s (%s)\nPackage: %s\nActivity: %s\nEmulator: %s (%dx%d)", st.Status, st.Stage, st.PackageName, st.Activity, st.Serial, st.Width, st.Height))
		}
		return m.launchInstalledApp(ctx, opts, action, pkg, toolStr(opts.Args, "activity"))
	case "list":
		includeSystem := toolBool(opts.Args, "include_system", false) || toolBool(opts.Args, "all", false)
		filter := strings.ToLower(toolStrAny(opts.Args, "filter", "query"))
		var packages []string
		err := m.withToolDevice(opts.ProjectID, opts.ProjectPath, opts.RunID, func(ctx context.Context, s *session, info sdkInfo, serial string) error {
			args := []string{"shell", "pm", "list", "packages"}
			if !includeSystem {
				args = append(args, "-3")
			}
			out, err := m.runDeviceADB(ctx, 30*time.Second, info, serial, args...)
			if err != nil {
				return err
			}
			packages = parsePackageList(out)
			return nil
		})
		if err != nil {
			return failOut("Cannot list Android packages: %v", err)
		}
		if filter != "" {
			filtered := packages[:0]
			for _, pkg := range packages {
				if strings.Contains(strings.ToLower(pkg), filter) {
					filtered = append(filtered, pkg)
				}
			}
			packages = filtered
		}
		limit := toolInt(opts.Args, "limit", 200)
		if limit <= 0 {
			limit = 200
		}
		if limit > 1000 {
			limit = 1000
		}
		shown := packages
		truncated := false
		if len(shown) > limit {
			shown = shown[:limit]
			truncated = true
		}
		lines := []string{fmt.Sprintf("Installed packages (%d):", len(packages))}
		for _, pkg := range shown {
			lines = append(lines, pkg)
		}
		if truncated {
			lines = append(lines, fmt.Sprintf("... %d more packages omitted", len(packages)-len(shown)))
		}
		return okOut(strings.Join(lines, "\n"))
	case "info":
		pkg, err := validatePackageArg(toolStr(opts.Args, "package"))
		if err != nil {
			return failOut("%v", err)
		}
		var out string
		err = m.withToolDevice(opts.ProjectID, opts.ProjectPath, opts.RunID, func(ctx context.Context, s *session, info sdkInfo, serial string) error {
			dump, err := m.runDeviceADB(ctx, 30*time.Second, info, serial, "shell", "dumpsys", "package", pkg)
			if err != nil {
				return fmt.Errorf("%v%s", err, formatTail(dump, 600))
			}
			out = dump
			return nil
		})
		if err != nil {
			return failOut("Cannot read Android package info: %v", err)
		}
		info := parseDumpsysPackage(pkg, out)
		text := formatPackageInfo(info)
		if getPid, err := m.packagePid(ctx, opts, pkg); err == nil {
			if getPid > 0 {
				text += fmt.Sprintf("\nRunning PID: %d", getPid)
			} else {
				text += "\nRunning PID: not running"
			}
		}
		return okOut(text)
	case "close", "stop":
		pkg := toolStr(opts.Args, "package")
		if pkg == "" {
			pkg = m.currentPackage(opts.ProjectID, opts.ProjectPath)
		}
		if pkg == "" {
			return failOut("package is required (or launch an app first)")
		}
		pkg, err := validatePackageArg(pkg)
		if err != nil {
			return failOut("%v", err)
		}
		err = m.withToolDevice(opts.ProjectID, opts.ProjectPath, opts.RunID, func(ctx context.Context, s *session, info sdkInfo, serial string) error {
			_, err := m.runDeviceADB(ctx, 20*time.Second, info, serial, "shell", "am", "force-stop", pkg)
			return err
		})
		if err != nil {
			return failOut("Cannot close Android app %s: %v", pkg, err)
		}
		return okOut("Android app closed: " + pkg)
	case "restart":
		pkg := toolStr(opts.Args, "package")
		if pkg == "" {
			pkg = m.currentPackage(opts.ProjectID, opts.ProjectPath)
		}
		if pkg == "" {
			return failOut("package is required (or launch an app first)")
		}
		pkg, err := validatePackageArg(pkg)
		if err != nil {
			return failOut("%v", err)
		}
		activity := toolStr(opts.Args, "activity")
		err = m.withToolDevice(opts.ProjectID, opts.ProjectPath, opts.RunID, func(ctx context.Context, s *session, info sdkInfo, serial string) error {
			logf := func(line string) { m.sessionLog(s, line) }
			return m.adbLaunch(ctx, s, info, serial, pkg, activity, true, logf)
		})
		if err != nil {
			return failOut("Cannot restart Android app %s: %v", pkg, err)
		}
		return okOut("Android app restarted: " + pkg)
	case "uninstall":
		pkg, err := validatePackageArg(toolStr(opts.Args, "package"))
		if err != nil {
			return failOut("%v", err)
		}
		ok, err := toolConfirm(ctx, opts, "Confirm Android uninstall", fmt.Sprintf("Uninstall Android app %s from the emulator?", pkg))
		if err != nil {
			return failOut("Uninstall cancelled: %v", err)
		}
		if !ok {
			return failOut("Uninstall cancelled.")
		}
		var out string
		err = m.withToolDevice(opts.ProjectID, opts.ProjectPath, opts.RunID, func(ctx context.Context, s *session, info sdkInfo, serial string) error {
			var runErr error
			out, runErr = m.runDeviceADB(ctx, 60*time.Second, info, serial, "uninstall", pkg)
			return runErr
		})
		if err != nil {
			return failOut("Uninstall failed for %s: %v", pkg, err)
		}
		if strings.Contains(strings.ToLower(out), "failure") {
			return failOut("Uninstall failed for %s: %s", pkg, strings.TrimSpace(out))
		}
		return okOut("Android app uninstalled: " + pkg)
	case "clear", "clear_data":
		pkg, err := validatePackageArg(toolStr(opts.Args, "package"))
		if err != nil {
			return failOut("%v", err)
		}
		ok, err := toolConfirm(ctx, opts, "Confirm Android data clear", fmt.Sprintf("Clear all app data for %s on the emulator? This removes its local files, databases and preferences.", pkg))
		if err != nil {
			return failOut("Clear data cancelled: %v", err)
		}
		if !ok {
			return failOut("Clear data cancelled.")
		}
		var out string
		err = m.withToolDevice(opts.ProjectID, opts.ProjectPath, opts.RunID, func(ctx context.Context, s *session, info sdkInfo, serial string) error {
			var runErr error
			out, runErr = m.runDeviceADB(ctx, 30*time.Second, info, serial, "shell", "pm", "clear", pkg)
			return runErr
		})
		if err != nil {
			return failOut("Clear data failed for %s: %v", pkg, err)
		}
		if strings.Contains(strings.ToLower(out), "failed") || strings.Contains(strings.ToLower(out), "error") {
			return failOut("Clear data failed for %s: %s", pkg, strings.TrimSpace(out))
		}
		return okOut("Cleared app data for " + pkg + ": " + strings.TrimSpace(out))
	case "deep_link", "deeplink", "open_uri", "open":
		return m.deepLinkTool(ctx, opts)
	default:
		return failOut("Unknown android_apps action %q. Use list, info, install, uninstall, launch, close, restart, clear or deep_link.", action)
	}
}

func (m *Manager) launchInstalledApp(ctx context.Context, opts ToolOptions, action, pkg, activity string) ToolOutcome {
	pkg, err := validatePackageArg(pkg)
	if err != nil {
		return failOut("%v", err)
	}
	var resolved string
	err = m.withToolDevice(opts.ProjectID, opts.ProjectPath, opts.RunID, func(ctx context.Context, s *session, info sdkInfo, serial string) error {
		logf := func(line string) { m.sessionLog(s, line) }
		if err := m.adbLaunch(ctx, s, info, serial, pkg, activity, true, logf); err != nil {
			return err
		}
		s.mu.Lock()
		s.packageName = pkg
		if activity != "" {
			s.activity = activity
		}
		s.status = "running"
		s.stage = "app launched"
		s.errText = ""
		s.lastActive = time.Now()
		resolved = s.activity
		s.mu.Unlock()
		return nil
	})
	if err != nil {
		return failOut("Android app %s failed for %s: %v", action, pkg, err)
	}
	msg := "Android app launched: " + pkg
	if resolved != "" {
		msg += " (" + resolved + ")"
	}
	return okOut(msg)
}

func (m *Manager) packagePid(ctx context.Context, opts ToolOptions, pkg string) (int, error) {
	var pid int
	err := m.withToolDevice(opts.ProjectID, opts.ProjectPath, opts.RunID, func(ctx context.Context, s *session, info sdkInfo, serial string) error {
		out, err := m.runDeviceADB(ctx, 10*time.Second, info, serial, "shell", "pidof", pkg)
		if err != nil {
			return err
		}
		var id int
		if _, scanErr := fmt.Sscanf(strings.TrimSpace(out), "%d", &id); scanErr == nil {
			pid = id
		}
		return nil
	})
	return pid, err
}

func (m *Manager) currentPackage(projectID, projectPath string) string {
	m.mu.Lock()
	s := m.sessions[projectID]
	m.mu.Unlock()
	if s != nil {
		if pkg := m.sessionPackage(s); pkg != "" {
			return pkg
		}
	}
	status := m.Status(projectID, projectPath)
	return strings.TrimSpace(status.PackageName)
}

func (m *Manager) deepLinkTool(ctx context.Context, opts ToolOptions) ToolOutcome {
	uri := toolStrAny(opts.Args, "uri", "url", "link")
	if uri == "" {
		return failOut("uri is required for deep_link")
	}
	quoted, err := shellQuoteSimple(uri)
	if err != nil {
		return failOut("invalid deep link URI: %v", err)
	}
	pkg := toolStr(opts.Args, "package")
	if pkg != "" {
		if _, err := validatePackageArg(pkg); err != nil {
			return failOut("%v", err)
		}
	}
	intentAction := toolStrAny(opts.Args, "intent_action", "intentAction")
	if intentAction == "" {
		intentAction = "android.intent.action.VIEW"
	}
	if !permissionNamePattern.MatchString(intentAction) {
		return failOut("invalid intent_action %q", intentAction)
	}
	component := toolStrAny(opts.Args, "component", "activity")
	shellCmd := "am start -W -f 0x10000000 -a " + intentAction + " -d " + quoted
	if pkg != "" {
		shellCmd += " -p " + pkg
	}
	if component != "" {
		if !validPackageName(pkg) {
			return failOut("package is required when component/activity is provided")
		}
		normalized, ok := normalizeActivityName(component)
		if !ok {
			return failOut("invalid activity name %q", component)
		}
		shellCmd = "am start -W -f 0x10000000 -n " + componentFor(pkg, normalized) + " -a " + intentAction + " -d " + quoted
	}
	var out string
	err = m.withToolDevice(opts.ProjectID, opts.ProjectPath, opts.RunID, func(ctx context.Context, s *session, info sdkInfo, serial string) error {
		var runErr error
		out, runErr = m.runDeviceADB(ctx, 40*time.Second, info, serial, "shell", shellCmd)
		if runErr != nil {
			return runErr
		}
		if pkg != "" {
			s.mu.Lock()
			s.packageName = pkg
			s.status = "running"
			s.stage = "deep link opened"
			s.lastActive = time.Now()
			s.mu.Unlock()
		}
		return nil
	})
	if err != nil {
		return failOut("Deep link failed: %v%s", err, formatTail(out, 400))
	}
	lower := strings.ToLower(out)
	if strings.Contains(lower, "error:") || strings.Contains(lower, "exception") {
		return failOut("Deep link failed: %s", strings.TrimSpace(out))
	}
	summary := "Opened deep link: " + uri
	if strings.TrimSpace(out) != "" {
		summary += "\n" + strings.TrimSpace(out)
	}
	return okOut(summary)
}
