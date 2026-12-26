package android

import (
	"testing"
)

func TestDebugLogs(t *testing.T) {
	f := newToolkitFixture(t, func(args []string)(string,error){ return logsHandler(joinArgs(args)), nil })
	out := f.m.ExecuteTool(t.Context(), "android_logs", f.opts(map[string]any{"action":"logcat","package":"com.example.app","grep":"timeout"}))
	t.Logf("out=%+v", out)
	entries := parseLogcat(toolkitNormalLog)
	t.Logf("entries=%+v", entries)
	pid, err := strconv.Atoi("4321")
	t.Logf("pid=%d %v", pid, err)
	filtered := filterLogEntries(entries, logFilter{Package:"com.example.app", PID:4321, Grep:"timeout", Limit:200})
	t.Logf("filtered=%+v", filtered)
}
