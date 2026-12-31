package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const fakeOpenCodeScript = `#!/bin/sh
dir=$(cd "$(dirname "$0")" && pwd)
printf '%s\n' "$@" > "$dir/args.txt"
if [ "$1" = "models" ]; then
  cat "$dir/models.txt"
  exit 0
fi
cat > "$dir/prompt.txt"
printf 'HOME=%s\nXDG_CONFIG_HOME=%s\nXDG_DATA_HOME=%s\nOPENCODE_PASSWORD=%s\n' \
  "$HOME" "$XDG_CONFIG_HOME" "$XDG_DATA_HOME" "${OPENCODE_PASSWORD-<unset>}" > "$dir/env.txt"
if [ -f "$dir/stderr.txt" ]; then
  cat "$dir/stderr.txt" >&2
fi
if [ -f "$dir/run.jsonl" ]; then
  cat "$dir/run.jsonl"
fi
if [ -f "$dir/exit.txt" ]; then
  exit "$(cat "$dir/exit.txt")"
fi
exit 0
`

type fakeFixture struct {
	dir    string
	script string
	oc     *OpenCode
}

func newFakeOpenCode(t *testing.T) *fakeFixture {
	t.Helper()
	dir := t.TempDir()
	script := filepath.Join(dir, "opencode")
	if err := os.WriteFile(script, []byte(fakeOpenCodeScript), 0o755); err != nil {
		t.Fatal(err)
	}
	oc, err := NewOpenCode(script, 10*time.Second)
	if err != nil {
		t.Fatalf("NewOpenCode: %v", err)
	}
	t.Cleanup(func() { _ = oc.Close() })
	return &fakeFixture{dir: dir, script: script, oc: oc}
}

func (f *fakeFixture) write(t *testing.T, name, content string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(f.dir, name), []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
}

func (f *fakeFixture) read(t *testing.T, name string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(f.dir, name))
	if err != nil {
		t.Fatalf("read %s: %v", name, err)
	}
	return string(data)
}

func TestListModelsFiltersFreeOpenCodeModels(t *testing.T) {
	fixture := newFakeOpenCode(t)
	fixture.write(t, "models.txt", strings.Join([]string{
		"opencode/big-pickle",
		"opencode/deepseek-v4.1-flash-free",
		"anthropic/claude-sonnet",
		"opencode/paid-model",
		"opencode/deepseek-v4.1-flash-free",
		"",
	}, "\n"))

	models, err := fixture.oc.ListModels(context.Background())
	if err != nil {
		t.Fatalf("ListModels: %v", err)
	}
	if len(models) != 2 {
		t.Fatalf("got %d models: %+v", len(models), models)
	}
	if models[0].ID != "big-pickle" || models[1].ID != "deepseek-v4.1-flash-free" {
		t.Fatalf("unexpected models: %+v", models)
	}
	for _, model := range models {
		if model.Object != "model" || model.OwnedBy != "opencode" {
			t.Errorf("unexpected metadata: %+v", model)
		}
	}
	args := fixture.read(t, "args.txt")
	if !strings.Contains(args, "models\n") || !strings.Contains(args, "--standalone") {
		t.Errorf("unexpected models args: %q", args)
	}
}

func TestRunChatSuccessAndIsolation(t *testing.T) {
	fixture := newFakeOpenCode(t)
	t.Setenv("OPENCODE_PASSWORD", "super-secret-password")
	t.Setenv("OPENCODE_SESSION_ID", "should-not-leak")
	fixture.write(t, "run.jsonl", strings.Join([]string{
		`{"type":"step_start","sessionID":"ses_1"}`,
		`{"type":"reasoning","part":{"type":"reasoning","text":"thinking..."}}`,
		`{"type":"text","part":{"type":"text","text":"{\"content\":\"done\",\"reasoning\":\"need read\",\"tool_calls\":[{\"name\":\"read_file\",\"arguments\":{\"path\":\"README.md\"}}]}"}}`,
		`{"type":"step_finish","part":{"type":"step-finish","tokens":{"input":12,"output":4,"reasoning":2,"cache":{"read":0,"write":0}}}}`,
		"",
	}, "\n"))

	result, err := fixture.oc.RunChat(context.Background(), "opencode/deepseek-v4.1-flash-free", "hello prompt")
	if err != nil {
		t.Fatalf("RunChat: %v", err)
	}
	if result.Content != "done" {
		t.Errorf("content = %q", result.Content)
	}
	if result.Reasoning != "need read" {
		t.Errorf("reasoning = %q", result.Reasoning)
	}
	if len(result.ToolCalls) != 1 || result.ToolCalls[0].Function.Name != "read_file" || result.ToolCalls[0].Function.Arguments != `{"path":"README.md"}` {
		t.Errorf("tool calls = %+v", result.ToolCalls)
	}
	if result.Usage == nil || result.Usage.PromptTokens != 12 || result.Usage.CompletionTokens != 6 || result.Usage.TotalTokens != 18 {
		t.Errorf("usage = %+v", result.Usage)
	}

	if got := fixture.read(t, "prompt.txt"); got != "hello prompt" {
		t.Errorf("prompt via stdin = %q", got)
	}
	args := fixture.read(t, "args.txt")
	for _, want := range []string{"run", "--standalone", "--archived", "--agent", "openai-proxy", "--model", "opencode/deepseek-v4.1-flash-free", "--format", "json"} {
		if !strings.Contains(args, want+"\n") {
			t.Errorf("args missing %q: %q", want, args)
		}
	}
	env := fixture.read(t, "env.txt")
	if strings.Contains(env, "super-secret-password") || strings.Contains(env, "should-not-leak") {
		t.Fatalf("sensitive environment leaked: %s", env)
	}
	if strings.Contains(env, "HOME="+os.Getenv("HOME")) {
		t.Fatalf("HOME was not isolated: %s", env)
	}
}

func TestRunChatFallsBackToReasoningText(t *testing.T) {
	fixture := newFakeOpenCode(t)
	fixture.write(t, "run.jsonl", `{"type":"reasoning","part":{"type":"reasoning","text":"only thinking"}}`+"\n")
	result, err := fixture.oc.RunChat(context.Background(), "big-pickle", "prompt")
	if err != nil {
		t.Fatalf("RunChat: %v", err)
	}
	if result.Reasoning != "only thinking" {
		t.Fatalf("reasoning = %q", result.Reasoning)
	}
}

func TestRunChatFreeLimitError(t *testing.T) {
	fixture := newFakeOpenCode(t)
	fixture.write(t, "run.jsonl", `{"type":"error","error":{"type":"provider.free-limit","message":"Free usage limit reached","status":429,"retryAfterMs":4114000}}`+"\n")
	_, err := fixture.oc.RunChat(context.Background(), "deepseek-v4.1-flash-free", "prompt")
	var ocErr *OpenCodeError
	if !errors.As(err, &ocErr) {
		t.Fatalf("expected OpenCodeError, got %v", err)
	}
	if ocErr.Status != 429 || ocErr.Type != "provider.free-limit" || ocErr.RetryAfterMs != 4114000 {
		t.Fatalf("unexpected error: %+v", ocErr)
	}
}

func TestRunChatErrorEventRedactsSecrets(t *testing.T) {
	fixture := newFakeOpenCode(t)
	t.Setenv("OPENCODE_PASSWORD", "very-secret-value")
	fixture.write(t, "run.jsonl", `{"type":"error","error":{"type":"provider.error","message":"auth failed with very-secret-value"}}`+"\n")
	_, err := fixture.oc.RunChat(context.Background(), "big-pickle", "prompt")
	var ocErr *OpenCodeError
	if !errors.As(err, &ocErr) {
		t.Fatalf("expected OpenCodeError, got %v", err)
	}
	if strings.Contains(ocErr.Message, "very-secret-value") {
		t.Fatalf("message leaked secret: %q", ocErr.Message)
	}
	if ocErr.Status != 502 {
		t.Fatalf("status = %d, want 502", ocErr.Status)
	}
}

func TestRunChatNonZeroExitUsesStderr(t *testing.T) {
	fixture := newFakeOpenCode(t)
	fixture.write(t, "stderr.txt", "boom\n")
	fixture.write(t, "exit.txt", "1\n")
	_, err := fixture.oc.RunChat(context.Background(), "big-pickle", "prompt")
	var ocErr *OpenCodeError
	if !errors.As(err, &ocErr) {
		t.Fatalf("expected OpenCodeError, got %v", err)
	}
	if ocErr.Status != 502 || !strings.Contains(ocErr.Message, "boom") {
		t.Fatalf("unexpected error: %+v", ocErr)
	}
}

func TestRunChatRejectsUnknownProviderPath(t *testing.T) {
	fixture := newFakeOpenCode(t)
	_, err := fixture.oc.RunChat(context.Background(), "anthropic/claude", "prompt")
	var ocErr *OpenCodeError
	if !errors.As(err, &ocErr) || ocErr.Status != 400 {
		t.Fatalf("expected 400, got %v", err)
	}
}

func TestRunChatEmptyResponse(t *testing.T) {
	fixture := newFakeOpenCode(t)
	_, err := fixture.oc.RunChat(context.Background(), "big-pickle", "prompt")
	var ocErr *OpenCodeError
	if !errors.As(err, &ocErr) || ocErr.Status != 502 || ocErr.Type != "empty_response" {
		t.Fatalf("expected empty_response, got %v", err)
	}
}

func TestParseOpenCodeEventsHandlesPlainTextEvent(t *testing.T) {
	events, err := parseOpenCodeEvents([]byte("{\"type\":\"text\",\"text\":\"plain\"}\n{\"type\":\"text\",\"part\":{\"type\":\"text\",\"text\":\" more\"}}\n"))
	if err != nil {
		t.Fatalf("parseOpenCodeEvents: %v", err)
	}
	if events.text != "plain more" {
		t.Fatalf("text = %q", events.text)
	}
}
