package android

import (
	"context"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

// LogEntry is one parsed logcat record.
type LogEntry struct {
	Raw       string
	Timestamp string
	PID       int
	TID       int
	Level     string
	Tag       string
	Message   string
	Parsed    bool
}

var (
	threadtimeLogRe = regexp.MustCompile(`^(?:\d{4}-)?(\d{2}-\d{2}\s+\d{2}:\d{2}:\d{2}\.\d+)\s+(\d+)\s+(\d+)\s+([VDIWEFAS])\s+(.*?)\s*:\s?(.*)$`)
	briefLogRe      = regexp.MustCompile(`^([VDIWEFAS])/([^(]+)\(\s*(\d+)\):\s?(.*)$`)
)

func parseLogcatLine(raw string) LogEntry {
	entry := LogEntry{Raw: raw}
	line := strings.TrimRight(raw, "\r")
	if match := threadtimeLogRe.FindStringSubmatch(line); match != nil {
		entry.Timestamp = match[1]
		entry.PID, _ = strconv.Atoi(match[2])
		entry.TID, _ = strconv.Atoi(match[3])
		entry.Level = match[4]
		entry.Tag = strings.TrimSpace(match[5])
		entry.Message = match[6]
		entry.Parsed = true
		return entry
	}
	if match := briefLogRe.FindStringSubmatch(line); match != nil {
		entry.Level = match[1]
		entry.Tag = strings.TrimSpace(match[2])
		entry.PID, _ = strconv.Atoi(match[3])
		entry.Message = match[4]
		entry.Parsed = true
		return entry
	}
	entry.Message = line
	return entry
}

// parseLogcat parses raw threadtime or brief logcat output.
func parseLogcat(raw string) []LogEntry {
	raw = strings.TrimRight(raw, "\r\n")
	if strings.TrimSpace(raw) == "" {
		return nil
	}
	lines := strings.Split(raw, "\n")
	entries := make([]LogEntry, 0, len(lines))
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "--------- beginning of") {
			continue
		}
		entries = append(entries, parseLogcatLine(line))
	}
	return entries
}

func normalizeLogLevel(raw string) (string, bool) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "":
		return "", true
	case "v", "verbose":
		return "V", true
	case "d", "debug":
		return "D", true
	case "i", "info":
		return "I", true
	case "w", "warn", "warning":
		return "W", true
	case "e", "error", "err":
		return "E", true
	case "f", "fatal", "crash":
		return "F", true
	case "a", "assert":
		return "A", true
	default:
		return "", false
	}
}

func logLevelRank(level string) int {
	switch strings.ToUpper(strings.TrimSpace(level)) {
	case "V":
		return 0
	case "D":
		return 1
	case "I":
		return 2
	case "W":
		return 3
	case "E":
		return 4
	case "F":
		return 5
	case "A":
		return 6
	default:
		return -1
	}
}

type logFilter struct {
	MinLevel string
	Tag      string
	Package  string
	PID      int
	Grep     string
	Regex    *regexp.Regexp
	Limit    int
	MaxLevel string
}

func filterLogEntries(entries []LogEntry, filter logFilter) []LogEntry {
	minRank := -1
	if filter.MinLevel != "" {
		minRank = logLevelRank(filter.MinLevel)
	}
	maxRank := 99
	if filter.MaxLevel != "" {
		maxRank = logLevelRank(filter.MaxLevel)
	}
	tagLower := strings.ToLower(strings.TrimSpace(filter.Tag))
	pkgLower := strings.ToLower(strings.TrimSpace(filter.Package))
	grepLower := strings.ToLower(strings.TrimSpace(filter.Grep))
	var out []LogEntry
	for _, entry := range entries {
		if entry.Parsed {
			rank := logLevelRank(entry.Level)
			if minRank >= 0 && rank < minRank {
				continue
			}
			if filter.MaxLevel != "" && rank > maxRank {
				continue
			}
		} else if filter.MinLevel != "" || filter.MaxLevel != "" {
			// Non-log lines (for example stack trace continuations) are kept
			// only when no level filter is active, unless they match a grep.
			if filter.Grep == "" && filter.Regex == nil {
				continue
			}
		}
		if tagLower != "" && !strings.Contains(strings.ToLower(entry.Tag), tagLower) {
			continue
		}
		if filter.PID > 0 {
			if entry.Parsed && entry.PID != filter.PID {
				continue
			}
		} else if pkgLower != "" {
			haystack := strings.ToLower(entry.Tag + " " + entry.Message)
			if !strings.Contains(haystack, pkgLower) {
				continue
			}
		}
		if filter.Regex != nil {
			if !filter.Regex.MatchString(entry.Message) && !filter.Regex.MatchString(entry.Raw) {
				continue
			}
		} else if grepLower != "" {
			if !strings.Contains(strings.ToLower(entry.Message), grepLower) && !strings.Contains(strings.ToLower(entry.Tag), grepLower) {
				continue
			}
		}
		out = append(out, entry)
	}
	if filter.Limit > 0 && len(out) > filter.Limit {
		out = out[len(out)-filter.Limit:]
	}
	return out
}

func formatLogEntry(entry LogEntry) string {
	if !entry.Parsed {
		return entry.Raw
	}
	ts := entry.Timestamp
	if ts == "" {
		ts = "-"
	}
	return fmt.Sprintf("%s %d %d %s %s: %s", ts, entry.PID, entry.TID, entry.Level, entry.Tag, entry.Message)
}

func formatLogEntries(entries []LogEntry, max int) string {
	if max <= 0 || max > len(entries) {
		max = len(entries)
	}
	lines := make([]string, 0, max)
	for _, entry := range entries[:max] {
		lines = append(lines, formatLogEntry(entry))
	}
	return strings.Join(lines, "\n")
}

// CrashRecord is a crash, native crash or ANR extracted from logcat.
type CrashRecord struct {
	Kind    string   `json:"kind"`
	Process string   `json:"process,omitempty"`
	Package string   `json:"package,omitempty"`
	Message string   `json:"message"`
	Lines   []string `json:"lines,omitempty"`
}

var (
	processFieldRe = regexp.MustCompile(`Process:\s*([A-Za-z0-9_.:]+)`)
	anrInRe        = regexp.MustCompile(`ANR in\s+([A-Za-z0-9_.:]+)`)
	amCrashRe      = regexp.MustCompile(`am_crash:\s*\[[^,]*,\s*\d+,\s*([A-Za-z0-9_.]+)`)
	amAnrRe        = regexp.MustCompile(`am_anr:\s*\[[^,]*,\s*\d+,\s*([A-Za-z0-9_.]+)`)
	crashNativePkg = regexp.MustCompile(`>>>\s*([A-Za-z0-9_.]+)\s*<<<`)
	pidNameRe      = regexp.MustCompile(`pid:\s*\d+,\s*tid:\s*\d+.*?name:\s*([^\s]+)`)
)

func packageFromProcess(process string) string {
	process = strings.TrimSpace(process)
	if process == "" {
		return ""
	}
	if idx := strings.IndexByte(process, ':'); idx > 0 {
		process = process[:idx]
	}
	if validPackageName(process) {
		return process
	}
	return ""
}

// parseCrashes extracts fatal exceptions, native crashes and ANR blocks from
// logcat text. It is intentionally tolerant of both threadtime and raw output.
// looksLikeExceptionMessage reports whether a log line carries a Java/Kotlin
// exception summary rather than a thread name or stack frame.
func looksLikeExceptionMessage(msg string) bool {
	msg = strings.TrimSpace(msg)
	if msg == "" || strings.HasPrefix(msg, "Process:") || strings.HasPrefix(msg, "at ") || strings.HasPrefix(msg, "Caused by:") {
		return false
	}
	return strings.Contains(msg, "Exception") || strings.Contains(msg, "Error") || strings.Contains(msg, "Throwable")
}

func parseCrashes(raw string) []CrashRecord {
	lines := strings.Split(strings.ReplaceAll(raw, "\r\n", "\n"), "\n")
	entries := make([]LogEntry, len(lines))
	for i, line := range lines {
		entries[i] = parseLogcatLine(line)
	}
	var crashes []CrashRecord
	seen := map[string]bool{}
	add := func(record CrashRecord) {
		if record.Package == "" && record.Process != "" {
			record.Package = packageFromProcess(record.Process)
		}
		if record.Message == "" && len(record.Lines) == 0 {
			return
		}
		key := record.Kind + "|" + record.Package + "|" + record.Process + "|" + record.Message
		if seen[key] {
			return
		}
		seen[key] = true
		crashes = append(crashes, record)
	}
	for i := 0; i < len(entries); i++ {
		entry := entries[i]
		msg := entry.Message
		lowerMsg := strings.ToLower(msg)

		if strings.Contains(msg, "FATAL EXCEPTION") || strings.Contains(msg, "am_crash:") {
			record := CrashRecord{Kind: "crash", Lines: []string{}}
			if m := processFieldRe.FindStringSubmatch(msg); m != nil {
				record.Process = m[1]
			}
			if strings.Contains(msg, "FATAL EXCEPTION") {
				rest := msg[strings.Index(msg, "FATAL EXCEPTION"):]
				rest = strings.TrimSpace(strings.TrimPrefix(rest, "FATAL EXCEPTION"))
				rest = strings.TrimPrefix(rest, ":")
				record.Message = strings.TrimSpace(rest)
				if record.Message == "" {
					record.Message = "FATAL EXCEPTION"
				}
			}
			if m := amCrashRe.FindStringSubmatch(msg); m != nil {
				record.Package = packageFromProcess(m[1])
				record.Process = m[1]
				if record.Message == "" {
					record.Message = strings.TrimSpace(msg)
				}
			}
			// Collect stack trace / Process line following the fatal header.
			for j := i; j < len(entries) && j < i+45; j++ {
				cur := entries[j]
				rawLine := strings.TrimSpace(cur.Raw)
				if rawLine == "" {
					continue
				}
				if j > i && cur.Parsed && cur.Tag != "" && cur.Tag != entry.Tag && !strings.Contains(cur.Tag, "AndroidRuntime") {
					break
				}
				record.Lines = append(record.Lines, rawLine)
				if record.Process == "" {
					if m := processFieldRe.FindStringSubmatch(cur.Message); m != nil {
						record.Process = m[1]
					}
				}
				// Prefer the exception summary line over the thread name from a
				// "FATAL EXCEPTION: main" header when the stack trace follows.
				if j > i && cur.Message != "" && looksLikeExceptionMessage(cur.Message) && !looksLikeExceptionMessage(record.Message) {
					record.Message = strings.TrimSpace(cur.Message)
				}
			}
			if record.Process != "" {
				if record.Message == "" || strings.HasPrefix(record.Message, "FATAL EXCEPTION") {
					record.Message = "FATAL EXCEPTION in " + record.Process + ": " + record.Message
					record.Message = strings.TrimSpace(strings.ReplaceAll(record.Message, "FATAL EXCEPTION in "+record.Process+": FATAL EXCEPTION", "FATAL EXCEPTION in "+record.Process+":"))
				}
			}
			add(record)
			continue
		}

		if strings.Contains(msg, "ANR in ") || strings.Contains(msg, "am_anr:") {
			record := CrashRecord{Kind: "anr", Lines: []string{}}
			if m := anrInRe.FindStringSubmatch(msg); m != nil {
				record.Process = m[1]
				record.Message = "ANR in " + m[1]
			}
			if m := amAnrRe.FindStringSubmatch(msg); m != nil {
				record.Package = packageFromProcess(m[1])
				record.Process = m[1]
				record.Message = "ANR: " + strings.TrimSpace(msg)
			}
			if record.Message == "" {
				record.Message = strings.TrimSpace(msg)
			}
			for j := i; j < len(entries) && j < i+12; j++ {
				rawLine := strings.TrimSpace(entries[j].Raw)
				if j > i && entries[j].Parsed && entries[j].Tag != "" && entries[j].Tag != entry.Tag && !strings.Contains(strings.ToLower(entries[j].Message), "anr") {
					break
				}
				if rawLine != "" {
					record.Lines = append(record.Lines, rawLine)
				}
				if j > i {
					low := strings.ToLower(entries[j].Message)
					if strings.Contains(low, "reason:") || strings.Contains(low, "load:") {
						record.Message += " — " + strings.TrimSpace(entries[j].Message)
						break
					}
				}
			}
			add(record)
			continue
		}

		if strings.Contains(msg, "Fatal signal ") || strings.Contains(lowerMsg, "fatal signal") {
			record := CrashRecord{Kind: "native_crash", Lines: []string{strings.TrimSpace(entry.Raw)}, Message: strings.TrimSpace(msg)}
			if m := crashNativePkg.FindStringSubmatch(msg); m != nil {
				record.Package = packageFromProcess(m[1])
				record.Process = m[1]
			}
			for j := i + 1; j < len(entries) && j < i+18; j++ {
				rawLine := strings.TrimSpace(entries[j].Raw)
				if rawLine == "" {
					break
				}
				record.Lines = append(record.Lines, rawLine)
				curMsg := entries[j].Message
				if record.Package == "" {
					if m := crashNativePkg.FindStringSubmatch(curMsg); m != nil {
						record.Package = packageFromProcess(m[1])
						record.Process = m[1]
					}
				}
				if record.Package == "" {
					if m := pidNameRe.FindStringSubmatch(curMsg); m != nil {
						record.Process = m[1]
						record.Package = packageFromProcess(m[1])
					}
				}
				if strings.Contains(curMsg, "Abort message") || strings.Contains(curMsg, "signal ") || strings.Contains(curMsg, "backtrace") {
					continue
				}
			}
			add(record)
		}
	}
	return crashes
}

func filterCrashes(crashes []CrashRecord, packageName string) []CrashRecord {
	packageName = strings.TrimSpace(packageName)
	if packageName == "" {
		return crashes
	}
	var out []CrashRecord
	for _, c := range crashes {
		if c.Package == packageName || strings.EqualFold(c.Process, packageName) || strings.HasPrefix(c.Process, packageName+":") {
			out = append(out, c)
		}
	}
	return out
}

func formatCrashes(crashes []CrashRecord, max int) string {
	if max <= 0 || max > len(crashes) {
		max = len(crashes)
	}
	var lines []string
	for i, c := range crashes {
		if i >= max {
			lines = append(lines, fmt.Sprintf("... %d more crash/ANR records omitted", len(crashes)-i))
			break
		}
		label := strings.ToUpper(c.Kind)
		if c.Process != "" {
			label += " " + c.Process
		}
		if c.Package != "" && c.Package != c.Process {
			label += " (" + c.Package + ")"
		}
		lines = append(lines, fmt.Sprintf("%d. %s: %s", i+1, label, c.Message))
		for _, traceLine := range c.Lines {
			if len(traceLine) > 500 {
				traceLine = traceLine[:500] + "..."
			}
			lines = append(lines, "   "+traceLine)
		}
	}
	return strings.Join(lines, "\n")
}

func (m *Manager) packagePIDDevice(ctx context.Context, info sdkInfo, serial, pkg string) int {
	if pkg == "" {
		return 0
	}
	out, err := m.runDeviceADB(ctx, 10*time.Second, info, serial, "shell", "pidof", pkg)
	if err != nil {
		return 0
	}
	fields := strings.Fields(out)
	if len(fields) == 0 {
		return 0
	}
	pid, err := strconv.Atoi(fields[0])
	if err != nil {
		return 0
	}
	return pid
}

func (m *Manager) fetchLogcat(ctx context.Context, info sdkInfo, serial string, tail int, extraBuffers bool) (string, error) {
	if tail <= 0 {
		tail = 3000
	}
	if tail > 12000 {
		tail = 12000
	}
	args := []string{"logcat", "-d", "-v", "threadtime", "-t", strconv.Itoa(tail)}
	if extraBuffers {
		args = []string{"logcat", "-d", "-v", "threadtime", "-b", "crash", "-b", "main", "-b", "system", "-t", strconv.Itoa(tail)}
	}
	return m.runDeviceADB(ctx, 30*time.Second, info, serial, args...)
}

func (m *Manager) fetchLogcatWithPackage(ctx context.Context, info sdkInfo, serial, pkg string, tail int, extraBuffers bool) ([]LogEntry, int, error) {
	pid := m.packagePIDDevice(ctx, info, serial, pkg)
	raw, err := m.fetchLogcat(ctx, info, serial, tail, extraBuffers)
	if err != nil {
		return nil, pid, err
	}
	entries := parseLogcat(raw)
	return entries, pid, nil
}

func (m *Manager) toolLogs(ctx context.Context, opts ToolOptions) ToolOutcome {
	action := strings.ToLower(strings.TrimSpace(toolStrAny(opts.Args, "action", "command")))
	if action == "" {
		action = "logcat"
	}
	switch action {
	case "logcat", "logs":
		return m.logsLogcat(ctx, opts)
	case "crashes", "crash", "anr":
		return m.logsCrashes(ctx, opts)
	case "errors", "error":
		return m.logsErrors(ctx, opts)
	case "network", "net":
		return m.logsNetwork(ctx, opts)
	case "clear":
		return m.logsClear(ctx, opts)
	default:
		return failOut("Unknown android_logs action %q. Use logcat, crashes, errors, network or clear.", action)
	}
}

func (m *Manager) logsLogcat(ctx context.Context, opts ToolOptions) ToolOutcome {
	minLevelRaw := toolStrAny(opts.Args, "level", "min_level")
	minLevel, ok := normalizeLogLevel(minLevelRaw)
	if !ok {
		return failOut("invalid log level %q (use V, D, I, W, E, F or A)", minLevelRaw)
	}
	grep := toolStr(opts.Args, "grep")
	var regex *regexp.Regexp
	if pattern := toolStr(opts.Args, "regex"); pattern != "" {
		re, err := regexp.Compile(pattern)
		if err != nil {
			return failOut("invalid regex: %v", err)
		}
		regex = re
	} else if toolBool(opts.Args, "grep_regex", false) && grep != "" {
		re, err := regexp.Compile(grep)
		if err != nil {
			return failOut("invalid grep regex: %v", err)
		}
		regex = re
	}
	tag := toolStr(opts.Args, "tag")
	pkg := toolStr(opts.Args, "package")
	if pkg != "" {
		if _, err := validatePackageArg(pkg); err != nil {
			return failOut("%v", err)
		}
	}
	limit := toolInt(opts.Args, "lines", toolInt(opts.Args, "limit", 200))
	if limit <= 0 {
		limit = 200
	}
	if limit > 2000 {
		limit = 2000
	}
	tailLines := toolInt(opts.Args, "tail", 3000)
	var entries []LogEntry
	var pid int
	err := m.withToolDevice(opts.ProjectID, opts.ProjectPath, opts.RunID, func(callCtx context.Context, s *session, info sdkInfo, serial string) error {
		var fetchErr error
		entries, pid, fetchErr = m.fetchLogcatWithPackage(callCtx, info, serial, pkg, tailLines, false)
		return fetchErr
	})
	if err != nil {
		return failOut("Cannot read Android logs: %v", err)
	}
	filter := logFilter{MinLevel: minLevel, Tag: tag, Package: pkg, PID: pid, Grep: grep, Regex: regex, Limit: limit}
	filtered := filterLogEntries(entries, filter)
	header := fmt.Sprintf("Android logcat (%d matching / %d fetched lines)", len(filtered), len(entries))
	if len(filtered) == 0 {
		return okOut(header + "\nNo matching log entries.")
	}
	return okOut(header + "\n" + formatLogEntries(filtered, limit))
}

func (m *Manager) logsCrashes(ctx context.Context, opts ToolOptions) ToolOutcome {
	pkg := toolStr(opts.Args, "package")
	if pkg != "" {
		if _, err := validatePackageArg(pkg); err != nil {
			return failOut("%v", err)
		}
	}
	limit := toolInt(opts.Args, "limit", 10)
	if limit <= 0 {
		limit = 10
	}
	if limit > 50 {
		limit = 50
	}
	var raw string
	err := m.withToolDevice(opts.ProjectID, opts.ProjectPath, opts.RunID, func(callCtx context.Context, s *session, info sdkInfo, serial string) error {
		var fetchErr error
		raw, fetchErr = m.fetchLogcat(callCtx, info, serial, toolInt(opts.Args, "tail", 6000), true)
		return fetchErr
	})
	if err != nil {
		return failOut("Cannot read Android crash logs: %v", err)
	}
	crashes := filterCrashes(parseCrashes(raw), pkg)
	header := fmt.Sprintf("Android crashes/ANRs (%d found)", len(crashes))
	if pkg != "" {
		header += " in " + pkg
	}
	if len(crashes) == 0 {
		return okOut(header + "\nNo crashes or ANRs found in the current log buffers.")
	}
	return okOut(header + "\n" + formatCrashes(crashes, limit))
}

func (m *Manager) logsErrors(ctx context.Context, opts ToolOptions) ToolOutcome {
	pkg := toolStr(opts.Args, "package")
	if pkg != "" {
		if _, err := validatePackageArg(pkg); err != nil {
			return failOut("%v", err)
		}
	}
	limit := toolInt(opts.Args, "lines", toolInt(opts.Args, "limit", 100))
	if limit <= 0 {
		limit = 100
	}
	if limit > 1000 {
		limit = 1000
	}
	grep := toolStr(opts.Args, "grep")
	var regex *regexp.Regexp
	if pattern := toolStr(opts.Args, "regex"); pattern != "" {
		re, err := regexp.Compile(pattern)
		if err != nil {
			return failOut("invalid regex: %v", err)
		}
		regex = re
	}
	var entries []LogEntry
	var pid int
	err := m.withToolDevice(opts.ProjectID, opts.ProjectPath, opts.RunID, func(callCtx context.Context, s *session, info sdkInfo, serial string) error {
		var fetchErr error
		entries, pid, fetchErr = m.fetchLogcatWithPackage(callCtx, info, serial, pkg, toolInt(opts.Args, "tail", 5000), false)
		return fetchErr
	})
	if err != nil {
		return failOut("Cannot read Android error logs: %v", err)
	}
	filter := logFilter{MinLevel: "E", Tag: toolStr(opts.Args, "tag"), Package: pkg, PID: pid, Grep: grep, Regex: regex, Limit: limit}
	filtered := filterLogEntries(entries, filter)
	header := fmt.Sprintf("Android error logs (%d matching / %d fetched lines)", len(filtered), len(entries))
	if len(filtered) == 0 {
		return okOut(header + "\nNo error or fatal log entries found.")
	}
	return okOut(header + "\n" + formatLogEntries(filtered, limit))
}

var networkLogRe = regexp.MustCompile(`(?i)(https?://|\b(?:dns|socket|ssl|tls|http|https|okhttp|retrofit|volley|connectivity|network|wifi|cellular|url|uri)\b|IOException|UnknownHostException|ConnectException|SocketTimeoutException|cleartext|NetworkSecurityConfig|SSLHandshakeException)`)

func networkLogEntries(entries []LogEntry, filter logFilter) []LogEntry {
	var matched []LogEntry
	for _, entry := range filterLogEntries(entries, filter) {
		if networkLogRe.MatchString(entry.Raw) || networkLogRe.MatchString(entry.Message) || networkLogRe.MatchString(entry.Tag) {
			matched = append(matched, entry)
		}
	}
	return matched
}

func parseConnectivitySummary(out string) []string {
	var lines []string
	interesting := regexp.MustCompile(`(?i)(active default network|networkagentinfo\{|validated|internet|not connected|no active|default network|transports:|link addresses|dns addresses)`)
	for _, raw := range strings.Split(out, "\n") {
		line := strings.TrimSpace(raw)
		if line == "" || !interesting.MatchString(line) {
			continue
		}
		if len(line) > 240 {
			line = line[:240] + "..."
		}
		lines = append(lines, line)
		if len(lines) >= 10 {
			break
		}
	}
	return lines
}

func (m *Manager) logsNetwork(ctx context.Context, opts ToolOptions) ToolOutcome {
	pkg := toolStr(opts.Args, "package")
	if pkg != "" {
		if _, err := validatePackageArg(pkg); err != nil {
			return failOut("%v", err)
		}
	}
	limit := toolInt(opts.Args, "lines", toolInt(opts.Args, "limit", 80))
	if limit <= 0 {
		limit = 80
	}
	if limit > 500 {
		limit = 500
	}
	var entries []LogEntry
	var pid int
	var pkgDump string
	var connectivity string
	err := m.withToolDevice(opts.ProjectID, opts.ProjectPath, opts.RunID, func(callCtx context.Context, s *session, info sdkInfo, serial string) error {
		var fetchErr error
		entries, pid, fetchErr = m.fetchLogcatWithPackage(callCtx, info, serial, pkg, toolInt(opts.Args, "tail", 5000), false)
		if fetchErr != nil {
			return fetchErr
		}
		if pkg != "" {
			pkgDump = m.runDeviceOptional(callCtx, info, serial, "shell", "dumpsys", "package", pkg)
		}
		connectivity = m.runDeviceOptional(callCtx, info, serial, "shell", "dumpsys", "connectivity")
		return nil
	})
	if err != nil {
		return failOut("Cannot inspect Android network logs: %v", err)
	}
	var lines []string
	lines = append(lines, "Android network diagnostics")
	if pkg != "" {
		info := parseDumpsysPackage(pkg, pkgDump)
		internetState := "not declared"
		if granted, ok := info.Permissions["android.permission.INTERNET"]; ok {
			if granted {
				internetState = "granted"
			} else {
				internetState = "declared but not granted"
			}
		} else {
			for _, perm := range info.RequestedPerms {
				if perm == "android.permission.INTERNET" {
					internetState = "requested"
					break
				}
			}
		}
		lines = append(lines, "Package: "+pkg, "INTERNET permission: "+internetState)
		if pid > 0 {
			lines = append(lines, fmt.Sprintf("Running PID: %d", pid))
		}
	}
	if summary := parseConnectivitySummary(connectivity); len(summary) > 0 {
		lines = append(lines, "Connectivity summary:")
		lines = append(lines, summary...)
	}
	filter := logFilter{Package: pkg, PID: pid}
	networkEntries := networkLogEntries(entries, filter)
	if len(networkEntries) > limit {
		networkEntries = networkEntries[len(networkEntries)-limit:]
	}
	lines = append(lines, fmt.Sprintf("Network-related log entries (%d):", len(networkEntries)))
	if len(networkEntries) == 0 {
		lines = append(lines, "No network-related log entries found.")
	} else {
		lines = append(lines, formatLogEntries(networkEntries, limit))
	}
	return okOut(strings.Join(lines, "\n"))
}

func (m *Manager) logsClear(ctx context.Context, opts ToolOptions) ToolOutcome {
	ok, err := toolConfirm(ctx, opts, "Confirm Android log clear", "Clear all Android emulator log buffers (logcat, crash, events and system)?")
	if err != nil {
		return failOut("Log clear cancelled: %v", err)
	}
	if !ok {
		return failOut("Log clear cancelled.")
	}
	var cleared []string
	err = m.withToolDevice(opts.ProjectID, opts.ProjectPath, opts.RunID, func(callCtx context.Context, s *session, info sdkInfo, serial string) error {
		if out, err := m.runDeviceADB(callCtx, 20*time.Second, info, serial, "logcat", "-b", "all", "-c"); err != nil {
			// Older devices may not understand -b all; clear the common
			// buffers individually as a fallback.
			var errs []string
			for _, buffer := range []string{"main", "system", "crash", "events"} {
				if _, e := m.runDeviceADB(callCtx, 20*time.Second, info, serial, "logcat", "-b", buffer, "-c"); e != nil {
					errs = append(errs, buffer+": "+e.Error())
				} else {
					cleared = append(cleared, buffer)
				}
			}
			if len(errs) > 0 && len(cleared) == 0 {
				return fmt.Errorf("%v%s; fallback failed: %s", err, formatTail(out, 300), strings.Join(errs, "; "))
			}
			return nil
		} else {
			cleared = append(cleared, "all")
		}
		return nil
	})
	if err != nil {
		return failOut("Cannot clear Android logs: %v", err)
	}
	return okOut("Android logs cleared (" + strings.Join(cleared, ", ") + ").")
}

// sortedLogLevels is used for deterministic help/validation output.
func sortedLogLevels() []string {
	levels := []string{"V", "D", "I", "W", "E", "F", "A"}
	sort.Strings(levels)
	return levels
}
