package agentrunner

import (
	"strings"
	"testing"

	"ks-agent/internal/model"
)

func TestBuildSummaryTranscriptIncludesToolCallsAndPrefersRecentMessages(t *testing.T) {
	callID := "call_1"
	messages := []model.Message{
		{ID: "m1", Role: "user", Content: "old request"},
		{ID: "m2", Role: "assistant", Content: "old reply"},
		{ID: "m3", Role: "user", Content: "new request"},
		{
			ID:   "m4",
			Role: "assistant",
			ToolCalls: []model.ToolCall{{
				ID:       callID,
				Type:     "function",
				Function: model.ToolCallFunction{Name: "read_file", Arguments: `{"path":"a.txt"}`},
			}},
		},
		{ID: "m5", Role: "tool", Content: "file body", ToolCallID: &callID},
	}
	full := buildSummaryTranscript(messages, 10000)
	for _, want := range []string{
		"USER: old request",
		"ASSISTANT: old reply",
		"USER: new request",
		"tool call read_file",
		`{"path":"a.txt"}`,
		"tool result (call_1): file body",
	} {
		if !strings.Contains(full, want) {
			t.Fatalf("transcript missing %q:\n%s", want, full)
		}
	}
	trimmed := buildSummaryTranscript(messages, 120)
	if !strings.Contains(trimmed, "earlier transcript truncated") {
		t.Fatalf("expected truncated marker, got:\n%s", trimmed)
	}
	if strings.Contains(trimmed, "old request") {
		t.Fatalf("expected oldest message to be dropped, got:\n%s", trimmed)
	}
	if !strings.Contains(trimmed, "new request") {
		t.Fatalf("expected recent message to remain, got:\n%s", trimmed)
	}
}

func TestRunModePromptAndPolicyNormalization(t *testing.T) {
	if got := normalizeAgentMode(" MULTI "); got != "multi" {
		t.Fatalf("normalizeAgentMode(MULTI) = %q", got)
	}
	if got := normalizeAgentMode(" Delegator "); got != "delegate" {
		t.Fatalf("normalizeAgentMode(Delegator) = %q", got)
	}
	if got := normalizeAgentMode("relay"); got != "delegate" {
		t.Fatalf("normalizeAgentMode(relay) = %q", got)
	}
	if got := normalizeAgentMode(" Parallel Subagents "); got != "parallel" {
		t.Fatalf("normalizeAgentMode(Parallel Subagents) = %q", got)
	}
	if got := normalizeAgentMode("parallel-subagent"); got != "parallel" {
		t.Fatalf("normalizeAgentMode(parallel-subagent) = %q", got)
	}
	if got := normalizeAgentMode("anything"); got != "single" {
		t.Fatalf("normalizeAgentMode fallback = %q", got)
	}
	if got := normalizeFailurePolicy("auto-fix"); got != "autofix" {
		t.Fatalf("normalizeFailurePolicy(auto-fix) = %q", got)
	}
	if got := normalizeFailurePolicy(""); got != "report" {
		t.Fatalf("normalizeFailurePolicy empty = %q", got)
	}

	single := runModePrompt("single", "autofix", "autofix")
	if !strings.Contains(single, "Single Agent") {
		t.Fatalf("single prompt missing mode: %s", single)
	}
	if strings.Contains(single, "delegate_task") {
		t.Fatalf("single prompt should not mention delegate_task: %s", single)
	}

	multiAuto := runModePrompt("multi", "autofix", "autofix")
	for _, want := range []string{
		"Multi-Agent",
		"delegate_task",
		`role "explore"`,
		`role "execute"`,
		`role "debug"`,
		`role "test"`,
		`role "preview"`,
		"Test & Fix subagent fixes failures itself",
		"Preview & Match subagent fixes mismatches itself",
	} {
		if !strings.Contains(multiAuto, want) {
			t.Fatalf("multi autofix prompt missing %q:\n%s", want, multiAuto)
		}
	}

	multiReport := runModePrompt("multi", "report", "fix")
	if !strings.Contains(multiReport, "Test & Fix subagent does not modify code") {
		t.Fatalf("multi report prompt missing test report policy:\n%s", multiReport)
	}
	if !strings.Contains(multiReport, "Preview & Match subagent fixes mismatches itself") {
		t.Fatalf("multi report prompt missing preview autofix policy:\n%s", multiReport)
	}

	delegate := runModePrompt("delegate", "autofix", "autofix")
	for _, want := range []string{
		"Delegator",
		"must NOT inspect files",
		"delegate_task",
		"ask_question",
		"forward the user's prompt",
		"debug for reproducing and fixing bugs",
		"Test & Fix subagent fixes failures itself",
		"Preview & Match subagent fixes mismatches itself",
	} {
		if !strings.Contains(delegate, want) {
			t.Fatalf("delegate prompt missing %q:\n%s", want, delegate)
		}
	}
	if strings.Contains(delegate, "You are the only agent") {
		t.Fatalf("delegate prompt should not tell the main agent to do the work:\n%s", delegate)
	}

	parallel := runModePrompt("parallel", "report", "autofix")
	for _, want := range []string{
		"Parallel Subagents",
		"delegate_task",
		"SAME assistant response",
		"concurrently",
		"many subagents together",
		"never ask two subagents to edit the same file",
		"Test & Fix subagent does not modify code",
		"Preview & Match subagent fixes mismatches itself",
	} {
		if !strings.Contains(parallel, want) {
			t.Fatalf("parallel prompt missing %q:\n%s", want, parallel)
		}
	}
	if strings.Contains(parallel, "must NOT inspect files") {
		t.Fatalf("parallel prompt should allow the main agent to integrate work:\n%s", parallel)
	}

	parallelAuto := runModePrompt("parallel", "autofix", "report")
	for _, want := range []string{
		"Test & Fix subagent fixes failures itself",
		"Preview & Match subagent does not modify code",
	} {
		if !strings.Contains(parallelAuto, want) {
			t.Fatalf("parallel autofix prompt missing %q:\n%s", want, parallelAuto)
		}
	}
}

func TestTitleFromPromptMatchesNode(t *testing.T) {
	cases := map[string]string{
		"Please fix the login bug.":                                                                             "Fix the login bug",
		"```js\nconsole.log(1)\n```\nAdd a README":                                                              "Add a README",
		"Can you help me write a function that parses JSON files quickly and safely?":                           "Write a function that parses JSON files quickly",
		"Implement a comprehensive authentication system with session management and role based access control": "Implement a comprehensive authentication system with",
		"# Heading\n\n[link text](https://example.com) and `code`":                                              "Heading link text and code",
		"   ":                              "New chat",
		"Hi! how are you? second sentence": "Hi",
		"I need you to review this PR, then ship it. Thanks!":                              "Review this PR, then ship it",
		"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa": "Aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa",
		"Check https://example.com/foo_bar?x=1#frag now":                                   "Check https://example.com/foo bar?x=1 frag now",
	}
	for input, want := range cases {
		if got := titleFromPrompt(input); got != want {
			t.Errorf("titleFromPrompt(%q) = %q, want %q", input, got, want)
		}
	}
}
