package android

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"ks-agent/internal/fsx"
	"ks-agent/internal/media"
)

// FlowStepResult records the outcome of one automated Android test step.
type FlowStepResult struct {
	Index       int      `json:"index"`
	Name        string   `json:"name,omitempty"`
	Action      string   `json:"action"`
	OK          bool     `json:"ok"`
	Assertion   bool     `json:"assertion,omitempty"`
	Error       string   `json:"error,omitempty"`
	Output      string   `json:"output,omitempty"`
	DurationMS  int64    `json:"durationMs"`
	Screenshots []string `json:"screenshots,omitempty"`
	Analysis    string   `json:"analysis,omitempty"`
}

// FlowReport is the reproducible artifact written by android_test run.
type FlowReport struct {
	Title            string           `json:"title"`
	ProjectID        string           `json:"projectId,omitempty"`
	RunID            string           `json:"runId,omitempty"`
	GeneratedAt      string           `json:"generatedAt"`
	Passed           bool             `json:"passed"`
	Package          string           `json:"package,omitempty"`
	DurationMS       int64            `json:"durationMs"`
	ReportDir        string           `json:"reportDir"`
	ReportJSON       string           `json:"reportJson"`
	ReportMarkdown   string           `json:"reportMarkdown"`
	Steps            []FlowStepResult `json:"steps"`
	Screenshots      []string         `json:"screenshots,omitempty"`
	Crashes          []CrashRecord    `json:"crashes,omitempty"`
	ErrorLogCount    int              `json:"errorLogCount"`
	ErrorLogSamples  []string         `json:"errorLogSamples,omitempty"`
	Bugs             []string         `json:"bugs,omitempty"`
	LogCollectionErr string           `json:"logCollectionError,omitempty"`
}

func (m *Manager) toolTest(ctx context.Context, opts ToolOptions) ToolOutcome {
	action := strings.ToLower(strings.TrimSpace(toolStrAny(opts.Args, "action", "command")))
	if action == "" {
		action = "run"
	}
	if action != "run" && action != "flow" {
		return failOut("Unknown android_test action %q. Use run with a steps array.", action)
	}
	rawSteps, ok := opts.Args["steps"]
	if !ok || rawSteps == nil {
		return failOut("android_test run requires a steps array")
	}
	stepsAny, ok := rawSteps.([]any)
	if !ok {
		if typed, typedOK := rawSteps.([]map[string]any); typedOK {
			stepsAny = make([]any, len(typed))
			for i := range typed {
				stepsAny[i] = typed[i]
			}
		} else if typed, typedOK := rawSteps.([]interface{}); typedOK {
			stepsAny = typed
		} else {
			return failOut("android_test steps must be an array of step objects")
		}
	}
	if len(stepsAny) == 0 {
		return failOut("android_test steps array is empty")
	}
	if len(stepsAny) > 200 {
		return failOut("android_test steps array is too long (max 200)")
	}
	steps := make([]map[string]any, 0, len(stepsAny))
	for i, raw := range stepsAny {
		stepMap, ok := raw.(map[string]any)
		if !ok || len(stepMap) == 0 {
			return failOut("android_test step %d must be an object with an action", i+1)
		}
		steps = append(steps, stepMap)
	}

	title := toolStrAny(opts.Args, "title", "name", "flow_name")
	if title == "" {
		title = "Android test flow"
	}
	slug := sanitizeSlug(title)
	if slug == "" {
		slug = "android-flow"
	}
	reportBase := toolStr(opts.Args, "report_dir")
	if reportBase == "" {
		reportBase = ".ks-agent/reports/android"
	}
	reportBase, err := cleanProjectDir(reportBase)
	if err != nil {
		return failOut("Invalid report_dir: %v", err)
	}
	runDir := filepath.ToSlash(filepath.Join(reportBase, fmt.Sprintf("%s-%d", slug, time.Now().UnixNano())))
	if _, err := cleanProjectDir(runDir); err != nil {
		return failOut("Invalid report directory: %v", err)
	}

	flowPkg := toolStrAny(opts.Args, "package", "app_package")
	if flowPkg != "" {
		if validated, err := validatePackageArg(flowPkg); err != nil {
			return failOut("%v", err)
		} else {
			flowPkg = validated
		}
	}
	continueOnFailure := toolBool(opts.Args, "continue_on_failure", false)
	detectBugs := toolBool(opts.Args, "detect_bugs", true)
	failOnErrors := toolBool(opts.Args, "fail_on_errors", false)

	started := time.Now()
	report := FlowReport{
		Title:       title,
		ProjectID:   opts.ProjectID,
		RunID:       opts.RunID,
		GeneratedAt: started.UTC().Format(time.RFC3339),
		ReportDir:   runDir,
		Package:     flowPkg,
	}

	var allScreenshots []string
	for i, step := range steps {
		action := strings.ToLower(strings.TrimSpace(toolStrAny(step, "action", "command")))
		stepName := toolStrAny(step, "name", "title")
		if action == "" {
			report.Steps = append(report.Steps, FlowStepResult{
				Index: i + 1, Name: stepName, Action: "(missing)", OK: false,
				Error: "step requires an action", DurationMS: 0,
			})
			if !continueOnFailure {
				break
			}
			continue
		}
		stepStart := time.Now()
		result, outcome, screenshots, analysis, packageName := m.runFlowStep(ctx, opts, runDir, i+1, action, step, flowPkg)
		result.Index = i + 1
		result.Name = stepName
		result.Action = action
		result.OK = outcome.OK
		result.Output = truncateOutput(outcome.Output, 4000)
		if !outcome.OK {
			result.Error = outcome.Output
		}
		result.DurationMS = time.Since(stepStart).Milliseconds()
		result.Screenshots = screenshots
		result.Analysis = analysis
		if len(screenshots) > 0 {
			allScreenshots = append(allScreenshots, screenshots...)
		}
		if packageName != "" {
			flowPkg = packageName
			report.Package = packageName
		}
		report.Steps = append(report.Steps, result)
		if !outcome.OK && !continueOnFailure {
			break
		}
	}

	if detectBugs {
		crashes, errorCount, errorSamples, collectErr := m.collectFlowBugs(ctx, opts, flowPkg)
		if collectErr != nil {
			report.LogCollectionErr = collectErr.Error()
		} else {
			report.Crashes = crashes
			report.ErrorLogCount = errorCount
			report.ErrorLogSamples = errorSamples
		}
	}

	report.DurationMS = time.Since(started).Milliseconds()
	report.Screenshots = allScreenshots
	report.Passed = true
	for _, step := range report.Steps {
		if !step.OK {
			report.Passed = false
			kind := "step"
			if step.Assertion {
				kind = "failed assertion"
			}
			report.Bugs = append(report.Bugs, fmt.Sprintf("%s %d (%s): %s", kind, step.Index, step.Action, firstNonEmptyTool(step.Error, "failed")))
		}
	}
	for _, crash := range report.Crashes {
		report.Passed = false
		label := crash.Kind
		if crash.Process != "" {
			label += " in " + crash.Process
		}
		report.Bugs = append(report.Bugs, "detected "+label+": "+crash.Message)
	}
	if report.ErrorLogCount > 0 {
		report.Bugs = append(report.Bugs, fmt.Sprintf("detected %d error-level log entries%s", report.ErrorLogCount, packageSuffix(flowPkg)))
		if failOnErrors {
			report.Passed = false
		}
	}
	if report.LogCollectionErr != "" {
		report.Bugs = append(report.Bugs, "bug detection log collection failed: "+report.LogCollectionErr)
	}
	if len(report.Bugs) > 100 {
		report.Bugs = report.Bugs[:100]
	}

	jsonRel := filepath.ToSlash(filepath.Join(runDir, "report.json"))
	mdRel := filepath.ToSlash(filepath.Join(runDir, "report.md"))
	report.ReportJSON = jsonRel
	report.ReportMarkdown = mdRel
	if err := m.writeFlowReport(opts.ProjectPath, report, jsonRel, mdRel); err != nil {
		return failOut("Cannot write Android test report: %v", err)
	}

	lines := []string{
		"Android test flow: " + report.Title,
		fmt.Sprintf("Result: %s (%d/%d steps passed, %dms)", passLabel(report.Passed), countPassed(report.Steps), len(report.Steps), report.DurationMS),
	}
	if report.Package != "" {
		lines = append(lines, "Package: "+report.Package)
	}
	lines = append(lines, fmt.Sprintf("Screenshots: %d", len(report.Screenshots)))
	lines = append(lines, fmt.Sprintf("Crashes/ANRs detected: %d", len(report.Crashes)))
	lines = append(lines, fmt.Sprintf("Error-level log entries detected: %d", report.ErrorLogCount))
	if report.LogCollectionErr != "" {
		lines = append(lines, "Bug detection log collection error: "+report.LogCollectionErr)
	}
	lines = append(lines, "Report JSON: "+jsonRel, "Report Markdown: "+mdRel)
	for _, step := range report.Steps {
		state := "PASS"
		if !step.OK {
			state = "FAIL"
		}
		detail := step.Name
		if detail == "" {
			detail = step.Action
		}
		line := fmt.Sprintf("[%s] step %d %s (%s, %dms)", state, step.Index, detail, step.Action, step.DurationMS)
		if !step.OK && step.Error != "" {
			line += ": " + truncateOutput(step.Error, 300)
		}
		lines = append(lines, line)
	}
	if len(report.Bugs) > 0 {
		lines = append(lines, "Bugs detected:")
		for _, bug := range report.Bugs {
			lines = append(lines, "  - "+truncateOutput(bug, 300))
		}
	}
	markers := make([]media.Marker, 0, len(allScreenshots))
	for _, shot := range allScreenshots {
		markers = append(markers, screenshotMarker(shot, "Android test screenshot", filepath.Base(shot)))
	}
	output := media.WithMarkers(strings.Join(lines, "\n"), markers...)
	if !report.Passed {
		return ToolOutcome{OK: false, Output: output}
	}
	return ToolOutcome{OK: true, Output: output}
}

func (m *Manager) runFlowStep(ctx context.Context, opts ToolOptions, reportDir string, index int, action string, step map[string]any, flowPkg string) (FlowStepResult, ToolOutcome, []string, string, string) {
	var result FlowStepResult
	stepArgs := copyToolArgs(step)
	pkg := toolStr(step, "package")
	if pkg != "" {
		if validated, err := validatePackageArg(pkg); err != nil {
			return result, failOut("%v", err), nil, "", ""
		} else {
			pkg = validated
		}
	}
	stepOpts := ToolOptions{
		ProjectID: opts.ProjectID, ProjectPath: opts.ProjectPath, RunID: opts.RunID,
		Args: stepArgs, Confirm: opts.Confirm, Vision: opts.Vision,
	}
	effectivePkg := flowPkg
	if pkg != "" {
		effectivePkg = pkg
	}

	switch action {
	case "assert_ui", "assert", "assert_exists", "ui_assert", "assert_ui_exists":
		result.Assertion = true
		stepArgs["action"] = "assert"
		if action == "assert_ui" && toolBool(step, "absent", false) {
			stepArgs["absent"] = true
		}
		return result, m.toolUI(ctx, stepOpts), nil, "", pkg
	case "assert_ui_absent", "assert_absent", "ui_assert_absent":
		result.Assertion = true
		stepArgs["action"] = "assert"
		stepArgs["absent"] = true
		return result, m.toolUI(ctx, stepOpts), nil, "", pkg
	case "wait_ui", "wait_for_ui", "ui_wait", "wait_for":
		stepArgs["action"] = "wait"
		return result, m.toolUI(ctx, stepOpts), nil, "", pkg
	case "tap_ui", "ui_tap", "tap_node":
		stepArgs["action"] = "tap"
		return result, m.toolUI(ctx, stepOpts), nil, "", pkg
	case "fill_ui", "ui_fill":
		stepArgs["action"] = "fill"
		return result, m.toolUI(ctx, stepOpts), nil, "", pkg
	case "clear_ui", "ui_clear":
		stepArgs["action"] = "clear"
		return result, m.toolUI(ctx, stepOpts), nil, "", pkg
	case "find_ui", "ui_find", "query_ui":
		stepArgs["action"] = "find"
		return result, m.toolUI(ctx, stepOpts), nil, "", pkg
	case "dump_ui", "ui_dump":
		stepArgs["action"] = "dump"
		return result, m.toolUI(ctx, stepOpts), nil, "", pkg

	case "screenshot", "capture", "analyze", "screenshot_analyze":
		analyze := action == "analyze" || action == "screenshot_analyze" || toolBool(step, "analyze", false)
		prompt := toolStrAny(step, "prompt", "question")
		if analyze {
			if err := opts.Vision.RequireVision(); err != nil {
				return result, failOut("%v", err), nil, "", pkg
			}
		}
		prefix := fmt.Sprintf("step-%02d", index)
		if name := toolStrAny(step, "name", "title", "label"); name != "" {
			prefix += "-" + sanitizeSlug(name)
		}
		data, rel, err := m.flowScreenshot(ctx, opts, reportDir, prefix)
		if err != nil {
			return result, failOut("Android screenshot failed: %v", err), nil, "", pkg
		}
		shots := []string{rel}
		message := "Android screenshot saved: " + rel
		analysis := ""
		if analyze {
			text, err := analyzeScreenshot(ctx, opts.Vision, data, prompt)
			if err != nil {
				return result, failOut("Vision analysis failed: %v", err), shots, "", pkg
			}
			analysis = text
			message += "\nVision analysis:\n" + text
		}
		return result, okOut(message), shots, analysis, pkg

	case "wait", "sleep", "wait_ms":
		if hasSelectorArg(step) {
			stepArgs["action"] = "wait"
			return result, m.toolUI(ctx, stepOpts), nil, "", pkg
		}
		ms := toolInt(step, "ms", toolInt(step, "duration_ms", toolInt(step, "durationMs", toolInt(step, "wait_ms", 0))))
		if ms < 0 {
			return result, failOut("wait duration cannot be negative"), nil, "", pkg
		}
		if ms > 120000 {
			return result, failOut("wait duration cannot exceed 120000 ms"), nil, "", pkg
		}
		if err := sleepContext(ctx, time.Duration(ms)*time.Millisecond); err != nil {
			return result, failOut("wait interrupted: %v", err), nil, "", pkg
		}
		return result, okOut(fmt.Sprintf("Waited %d ms", ms)), nil, "", pkg

	case "assert_no_crashes", "check_crashes":
		result.Assertion = true
		logsArgs := map[string]any{"action": "crashes"}
		if effectivePkg != "" {
			logsArgs["package"] = effectivePkg
		}
		logsOpts := stepOpts
		logsOpts.Args = logsArgs
		out := m.toolLogs(ctx, logsOpts)
		if !out.OK {
			return result, out, nil, "", pkg
		}
		lower := strings.ToLower(out.Output)
		if strings.Contains(lower, "(0 found)") || strings.Contains(lower, "no crashes or anrs found") {
			return result, okOut(out.Output), nil, "", pkg
		}
		return result, failOut("Crashes or ANRs detected:\n%s", out.Output), nil, "", pkg

	case "assert_no_errors", "check_errors":
		result.Assertion = true
		logsArgs := map[string]any{"action": "errors", "limit": toolInt(step, "lines", 20)}
		if effectivePkg != "" {
			logsArgs["package"] = effectivePkg
		}
		if grep := toolStr(step, "grep"); grep != "" {
			logsArgs["grep"] = grep
		}
		logsOpts := stepOpts
		logsOpts.Args = logsArgs
		out := m.toolLogs(ctx, logsOpts)
		if !out.OK {
			return result, out, nil, "", pkg
		}
		lower := strings.ToLower(out.Output)
		if strings.Contains(lower, "(0 matching") || strings.Contains(lower, "no error or fatal log entries found") {
			return result, okOut(out.Output), nil, "", pkg
		}
		return result, failOut("Error logs detected:\n%s", out.Output), nil, "", pkg

	case "logs", "logcat", "errors", "crashes", "network_logs", "clear_logs":
		logAction := action
		switch action {
		case "logs", "logcat":
			logAction = "logcat"
		case "network_logs":
			logAction = "network"
		case "clear_logs":
			logAction = "clear"
		}
		stepArgs["action"] = logAction
		return result, m.toolLogs(ctx, stepOpts), nil, "", pkg

	case "screen_state", "state", "screen":
		stepArgs["action"] = "state"
		return result, m.toolScreen(ctx, stepOpts), nil, "", pkg

	case "device", "device_info", "device_state", "lifecycle", "notifications", "dialogs", "permissions", "orientation", "notification_shade":
		deviceAction := action
		switch action {
		case "device", "device_info", "device_state":
			deviceAction = toolStrAny(step, "device_action", "query")
			if deviceAction == "" {
				deviceAction = "info"
			}
		case "notification_shade":
			deviceAction = "notification_shade"
		}
		stepArgs["action"] = deviceAction
		return result, m.toolDevice(ctx, stepOpts), nil, "", pkg

	case "apps_list", "list_apps":
		stepArgs["action"] = "list"
		return result, m.toolApps(ctx, stepOpts), nil, "", pkg
	case "app_info":
		stepArgs["action"] = "info"
		return result, m.toolApps(ctx, stepOpts), nil, "", pkg
	case "close_app", "close":
		stepArgs["action"] = "close"
		return result, m.toolApps(ctx, stepOpts), nil, "", pkg
	case "restart_app":
		stepArgs["action"] = "restart"
		out := m.toolApps(ctx, stepOpts)
		return result, out, nil, "", firstNonEmptyTool(pkg, m.currentPackageAfter(opts))
	case "clear_data", "clear_app_data":
		result.Assertion = false
		stepArgs["action"] = "clear"
		return result, m.toolApps(ctx, stepOpts), nil, "", pkg
	case "uninstall":
		stepArgs["action"] = "uninstall"
		return result, m.toolApps(ctx, stepOpts), nil, "", pkg
	case "deep_link", "open_url":
		stepArgs["action"] = "deep_link"
		return result, m.toolApps(ctx, stepOpts), nil, "", pkg
	case "install", "install_app":
		if toolStr(step, "action") == "install" {
			stepArgs["action"] = "install"
		}
		out := m.toolApps(ctx, stepOpts)
		return result, out, nil, "", firstNonEmptyTool(pkg, m.currentPackageAfter(opts))
	case "launch", "launch_app", "launch_project":
		stepArgs["action"] = "launch"
		out := m.toolApps(ctx, stepOpts)
		return result, out, nil, "", firstNonEmptyTool(pkg, m.currentPackageAfter(opts))

	case "input":
		actionType := toolStrAny(step, "type", "input_type", "kind")
		inputArgs := copyToolArgs(step)
		if nested, ok := step["input"].(map[string]any); ok {
			for k, v := range nested {
				inputArgs[k] = v
			}
			if actionType == "" {
				actionType = toolStrAny(nested, "type", "action", "kind")
			}
		} else if s, ok := step["input"].(string); ok && toolStrAny(step, "type", "input_type", "kind") == "" {
			actionType = s
		}
		if actionType == "" {
			return result, failOut("input step requires a type (tap, swipe, text, key, back, home, recents, rotate, ...)"), nil, "", pkg
		}
		inputArgs["action"] = actionType
		inputOpts := stepOpts
		inputOpts.Args = inputArgs
		return result, m.toolInput(ctx, inputOpts), nil, "", pkg

	case "press", "press_key":
		key := strings.ToLower(strings.TrimSpace(toolStrAny(step, "key", "button", "value")))
		if key == "" {
			return result, failOut("press step requires a key/button"), nil, "", pkg
		}
		inputArgs := copyToolArgs(step)
		switch key {
		case "back", "home", "recents", "recent":
			inputArgs["action"] = key
		default:
			inputArgs["action"] = "key"
			inputArgs["key"] = key
		}
		inputOpts := stepOpts
		inputOpts.Args = inputArgs
		return result, m.toolInput(ctx, inputOpts), nil, "", pkg

	case "tap", "long_press", "longpress", "swipe", "scroll", "drag", "drag_and_drop", "pinch", "text", "type_text", "clear_text", "key", "keyevent", "back", "home", "recents", "recent", "rotate":
		inputAction := action
		if inputAction == "type_text" {
			inputAction = "text"
		}
		if inputAction == "keyevent" {
			inputAction = "key"
		}
		if inputAction == "recent" {
			inputAction = "recents"
		}
		stepArgs["action"] = inputAction
		return result, m.toolInput(ctx, stepOpts), nil, "", pkg

	case "selectors", "ui_selector":
		// Not a runnable step; guide the caller toward assert_ui/find_ui.
		return result, failOut("use assert_ui, wait_ui, tap_ui, fill_ui or find_ui with selector fields instead of action %q", action), nil, "", pkg
	default:
		return result, failOut("Unsupported android_test step action %q", action), nil, "", pkg
	}
}

func (m *Manager) currentPackageAfter(opts ToolOptions) string {
	if strings.TrimSpace(opts.ProjectPath) == "" && strings.TrimSpace(opts.ProjectID) == "" {
		return ""
	}
	return m.currentPackage(opts.ProjectID, opts.ProjectPath)
}

func (m *Manager) flowScreenshot(ctx context.Context, opts ToolOptions, reportDir, prefix string) ([]byte, string, error) {
	var data []byte
	err := m.withToolDevice(opts.ProjectID, opts.ProjectPath, opts.RunID, func(callCtx context.Context, s *session, info sdkInfo, serial string) error {
		var capErr error
		data, _, _, capErr = m.captureToolFrame(callCtx, s, info, serial)
		return capErr
	})
	if err != nil {
		return nil, "", err
	}
	if strings.TrimSpace(opts.ProjectPath) == "" {
		return nil, "", fmt.Errorf("project path is unavailable")
	}
	rel, err := m.saveProjectMedia(opts.ProjectPath, reportDir, prefix, ".jpg", data)
	if err != nil {
		return nil, "", err
	}
	return data, rel, nil
}

func (m *Manager) collectFlowBugs(ctx context.Context, opts ToolOptions, pkg string) ([]CrashRecord, int, []string, error) {
	if opts.Confirm == nil {
		// No confirmation needed: logcat reads are non-destructive.
		_ = opts
	}
	var crashes []CrashRecord
	var errorCount int
	var errorSamples []string
	err := m.withToolDevice(opts.ProjectID, opts.ProjectPath, opts.RunID, func(callCtx context.Context, s *session, info sdkInfo, serial string) error {
		crashRaw, err := m.fetchLogcat(callCtx, info, serial, 6000, true)
		if err != nil {
			return fmt.Errorf("cannot collect crash logs: %w", err)
		}
		crashes = filterCrashes(parseCrashes(crashRaw), pkg)
		entries, pid, err := m.fetchLogcatWithPackage(callCtx, info, serial, pkg, 4000, false)
		if err != nil {
			return fmt.Errorf("cannot collect error logs: %w", err)
		}
		errEntries := filterLogEntries(entries, logFilter{MinLevel: "E", Package: pkg, PID: pid, Limit: 500})
		// F returned by Android's log level ranks above E; include fatal lines too.
		fatalEntries := filterLogEntries(entries, logFilter{MinLevel: "F", Package: pkg, PID: pid, Limit: 500})
		seen := map[string]bool{}
		var combined []LogEntry
		for _, entry := range append(errEntries, fatalEntries...) {
			if !seen[entry.Raw] {
				seen[entry.Raw] = true
				combined = append(combined, entry)
			}
		}
		errorCount = len(combined)
		for i, entry := range combined {
			if i >= 5 {
				break
			}
			errorSamples = append(errorSamples, truncateOutput(formatLogEntry(entry), 400))
		}
		return nil
	})
	if err != nil {
		return nil, 0, nil, err
	}
	return crashes, errorCount, errorSamples, nil
}

func cleanProjectDir(rel string) (string, error) {
	cleaned, err := fsx.CleanRelative(rel)
	if err != nil {
		return "", err
	}
	if cleaned == "" || cleaned == "." {
		return "", fmt.Errorf("directory must be inside the project")
	}
	return cleaned, nil
}

func (m *Manager) writeFlowReport(root string, report FlowReport, jsonRel, mdRel string) error {
	root = strings.TrimSpace(root)
	if root == "" {
		return fmt.Errorf("project path is unavailable")
	}
	dirRel, err := cleanProjectDir(report.ReportDir)
	if err != nil {
		return err
	}
	dirFull, err := fsx.Resolve(root, dirRel)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(dirFull, 0o755); err != nil {
		return err
	}
	jsonData, err := json.MarshalIndent(report, "", "  ")
	if err != nil {
		return err
	}
	jsonFull, err := fsx.Resolve(root, jsonRel)
	if err != nil {
		return err
	}
	if err := os.WriteFile(jsonFull, append(jsonData, '\n'), 0o644); err != nil {
		return err
	}
	mdFull, err := fsx.Resolve(root, mdRel)
	if err != nil {
		return err
	}
	if err := os.WriteFile(mdFull, []byte(renderFlowMarkdown(report)), 0o644); err != nil {
		return err
	}
	return nil
}

func renderFlowMarkdown(report FlowReport) string {
	var lines []string
	lines = append(lines, "# "+report.Title)
	lines = append(lines, "")
	lines = append(lines, fmt.Sprintf("- Result: **%s**", passLabel(report.Passed)))
	lines = append(lines, "- Generated: "+report.GeneratedAt)
	if report.Package != "" {
		lines = append(lines, "- Package: `"+report.Package+"`")
	}
	lines = append(lines, fmt.Sprintf("- Duration: %d ms", report.DurationMS))
	lines = append(lines, fmt.Sprintf("- Steps: %d/%d passed", countPassed(report.Steps), len(report.Steps)))
	lines = append(lines, "")
	lines = append(lines, "## Steps")
	lines = append(lines, "")
	for _, step := range report.Steps {
		state := "PASS"
		if !step.OK {
			state = "FAIL"
		}
		label := step.Name
		if label == "" {
			label = step.Action
		}
		lines = append(lines, fmt.Sprintf("### %d. [%s] %s (%s)", step.Index, state, label, step.Action))
		lines = append(lines, "")
		lines = append(lines, fmt.Sprintf("- Duration: %d ms", step.DurationMS))
		if step.Assertion {
			lines = append(lines, "- Assertion: yes")
		}
		if !step.OK && step.Error != "" {
			lines = append(lines, "- Error: "+escapeMarkdownInline(truncateOutput(step.Error, 1000)))
		}
		if step.Output != "" {
			lines = append(lines, "", "```text")
			lines = append(lines, truncateOutput(step.Output, 1200))
			lines = append(lines, "```")
		}
		for _, shot := range step.Screenshots {
			rel := shot
			if strings.HasPrefix(shot, report.ReportDir+"/") {
				rel = strings.TrimPrefix(shot, report.ReportDir+"/")
			}
			lines = append(lines, "", "![Android screenshot]("+rel+")")
		}
		if step.Analysis != "" {
			lines = append(lines, "", "Vision analysis:", "", step.Analysis)
		}
		lines = append(lines, "")
	}
	lines = append(lines, "## Detected bugs")
	lines = append(lines, "")
	if len(report.Bugs) == 0 {
		lines = append(lines, "No bugs detected (no failed assertions, crashes, ANRs or error logs).")
	} else {
		for _, bug := range report.Bugs {
			lines = append(lines, "- "+escapeMarkdownInline(bug))
		}
	}
	if len(report.Crashes) > 0 {
		lines = append(lines, "", "### Crash/ANR details", "")
		for _, crash := range report.Crashes {
			lines = append(lines, fmt.Sprintf("- %s %s: %s", crash.Kind, firstNonEmptyTool(crash.Process, crash.Package, "unknown process"), crash.Message))
		}
	}
	if len(report.ErrorLogSamples) > 0 {
		lines = append(lines, "", "### Error log samples", "", "```text")
		for _, sample := range report.ErrorLogSamples {
			lines = append(lines, sample)
		}
		lines = append(lines, "```")
	}
	if report.LogCollectionErr != "" {
		lines = append(lines, "", "Log collection error: "+report.LogCollectionErr)
	}
	lines = append(lines, "")
	return strings.Join(lines, "\n")
}

func escapeMarkdownInline(value string) string {
	value = strings.ReplaceAll(value, "\r\n", " ")
	value = strings.ReplaceAll(value, "\n", " ")
	return value
}

func passLabel(passed bool) string {
	if passed {
		return "PASSED"
	}
	return "FAILED"
}

func countPassed(steps []FlowStepResult) int {
	n := 0
	for _, step := range steps {
		if step.OK {
			n++
		}
	}
	return n
}

func packageSuffix(pkg string) string {
	if strings.TrimSpace(pkg) == "" {
		return ""
	}
	return " for " + pkg
}

func copyToolArgs(src map[string]any) map[string]any {
	dst := make(map[string]any, len(src)+1)
	for k, v := range src {
		dst[k] = v
	}
	return dst
}
