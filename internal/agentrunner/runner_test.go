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
	if got := normalizeAgentMode("Delegator + Parallel"); got != "delegate-parallel" {
		t.Fatalf("normalizeAgentMode(Delegator + Parallel) = %q", got)
	}
	if got := normalizeAgentMode("parallel-delegator"); got != "delegate-parallel" {
		t.Fatalf("normalizeAgentMode(parallel-delegator) = %q", got)
	}
	if got := normalizeAgentMode("anything"); got != "single" {
		t.Fatalf("normalizeAgentMode fallback = %q", got)
	}
	modeCases := []struct {
		mode     string
		parallel bool
		delegate bool
		want     string
	}{
		{"single", false, false, "single"},
		{"multi", false, false, "multi"},
		{"single", true, false, "parallel"},
		{"multi", true, false, "parallel"},
		{"single", false, true, "delegate"},
		{"multi", false, true, "delegate"},
		{"single", true, true, "delegate-parallel"},
		{"multi", true, true, "delegate-parallel"},
		{"parallel", false, true, "delegate-parallel"},
		{"delegate", true, false, "delegate-parallel"},
		{"bogus", false, false, "single"},
	}
	for _, tc := range modeCases {
		if got := resolveAgentMode(tc.mode, tc.parallel, tc.delegate); got != tc.want {
			t.Errorf("resolveAgentMode(%q, %v, %v) = %q, want %q", tc.mode, tc.parallel, tc.delegate, got, tc.want)
		}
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
		"subagents together",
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

	combined := runModePrompt("delegate-parallel", "autofix", "autofix")
	for _, want := range []string{
		"Delegator + Parallel Subagents",
		"must NOT inspect files",
		"delegate_task",
		"ask_question",
		"SAME assistant response",
		"concurrently",
		"never ask two subagents to edit the same file",
		"cannot fix project work yourself",
		"Test & Fix subagent fixes failures itself",
		"Preview & Match subagent fixes mismatches itself",
	} {
		if !strings.Contains(combined, want) {
			t.Fatalf("combined prompt missing %q:\n%s", want, combined)
		}
	}
	if strings.Contains(combined, "You are the only agent") {
		t.Fatalf("combined prompt should not tell the main agent to do the work:\n%s", combined)
	}
}

func TestBasePromptForModeUsesDelegatorPrompt(t *testing.T) {
	for _, mode := range []string{"delegate", "delegate-parallel"} {
		prompt := basePromptForMode(mode)
		if prompt != delegatorPrompt {
			t.Fatalf("basePromptForMode(%q) did not return delegatorPrompt", mode)
		}
		for _, want := range []string{
			"must NOT inspect files",
			"only available tools are delegate_task",
			"Never output patches, code blocks",
		} {
			if !strings.Contains(prompt, want) {
				t.Fatalf("delegator base prompt missing %q:\n%s", want, prompt)
			}
		}
		if strings.Contains(prompt, "inspect the project (tree, find_files") {
			t.Fatalf("delegator base prompt still contains coding workflow:\n%s", prompt)
		}
	}
	for _, mode := range []string{"single", "multi", "parallel"} {
		if basePromptForMode(mode) != primaryPrompt {
			t.Fatalf("basePromptForMode(%q) should use primaryPrompt", mode)
		}
	}
}

func TestPromptsIncludeSelfCheckAndSerializedWriteGuidance(t *testing.T) {
	for _, want := range []string{
		"Before finishing, re-check the changed files against the original request",
		"keep the plan and key decisions current with update_plan",
	} {
		if !strings.Contains(primaryPrompt, want) {
			t.Fatalf("primary prompt missing self-check guidance %q", want)
		}
	}
	for _, mode := range []string{"parallel", "delegate-parallel"} {
		prompt := runModePrompt(mode, "autofix", "autofix")
		lowerPrompt := strings.ToLower(prompt)
		for _, want := range []string{
			"read-only explore",
			"write-capable subagents",
			"serialized",
			"context field",
		} {
			if !strings.Contains(lowerPrompt, want) {
				t.Fatalf("%s prompt missing serialized-write guidance %q:\n%s", mode, want, prompt)
			}
		}
	}
}

func TestNormalizeSubagentMaxParallel(t *testing.T) {
	cases := map[int]int{
		0:  5,
		-2: 5,
		1:  1,
		5:  5,
		12: 12,
	}
	for input, want := range cases {
		if got := normalizeSubagentMaxParallel(input); got != want {
			t.Errorf("normalizeSubagentMaxParallel(%d) = %d, want %d", input, got, want)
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
