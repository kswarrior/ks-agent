package main

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestBuildProxyPromptPreservesMessagesAndTools(t *testing.T) {
	req := chatRequest{
		Model: "deepseek-v4.1-flash-free",
		Messages: []json.RawMessage{
			json.RawMessage(`{"role":"system","content":"You are KS Agent."}`),
			json.RawMessage(`{"role":"user","content":[{"type":"text","text":"inspect this"},{"type":"image_url","image_url":{"url":"data:image/png;base64,SUPERSECRETDATA"}}]}`),
			json.RawMessage(`{"role":"assistant","content":"","tool_calls":[{"id":"call_1","type":"function","function":{"name":"read_file","arguments":"{\"path\":\"README.md\"}"}}]}`),
			json.RawMessage(`{"role":"tool","tool_call_id":"call_1","content":"file body"}`),
		},
		Tools: []json.RawMessage{
			json.RawMessage(`{"type":"function","function":{"name":"read_file","description":"Read a file","parameters":{"type":"object","properties":{"path":{"type":"string"}}}}}`),
		},
		ToolChoice: json.RawMessage(`"auto"`),
	}

	prompt, err := buildProxyPrompt(req)
	if err != nil {
		t.Fatalf("buildProxyPrompt: %v", err)
	}
	for _, want := range []string{
		"<openai_request>",
		"</openai_request>",
		"You are KS Agent.",
		"inspect this",
		"image attachment omitted by proxy: image/png",
		"file body",
		"read_file",
		"Read a file",
		`"tool_choice":"auto"`,
	} {
		if !strings.Contains(prompt, want) {
			t.Errorf("prompt missing %q:\n%s", want, prompt)
		}
	}
	if strings.Contains(prompt, "SUPERSECRETDATA") {
		t.Fatal("data URL image payload should not be embedded in prompt")
	}
	if strings.Contains(prompt, `"type":"function","function"`) {
		t.Fatal("tool definitions should be simplified in prompt")
	}
}

func TestParseModelReplyVariants(t *testing.T) {
	tests := []struct {
		name       string
		raw        string
		content    string
		reasoning  string
		toolNames  []string
		toolArgs   []string
		noToolCall bool
	}{
		{
			name:      "plain json",
			raw:       `{"content":"Hello","reasoning":"because","tool_calls":[]}`,
			content:   "Hello",
			reasoning: "because",
		},
		{
			name:      "fenced json",
			raw:       "```json\n{\"content\":\"Fenced\",\"reasoning\":\"\",\"tool_calls\":[]}\n```",
			content:   "Fenced",
			reasoning: "",
		},
		{
			name:      "tool call object arguments",
			raw:       `{"content":"","reasoning":"need file","tool_calls":[{"name":"read_file","arguments":{"path":"a.go"}}]}`,
			content:   "",
			reasoning: "need file",
			toolNames: []string{"read_file"},
			toolArgs:  []string{`{"path":"a.go"}`},
		},
		{
			name:      "openai shaped tool call",
			raw:       `{"content":"Checking.","reasoning":"","tool_calls":[{"id":"call_abc","type":"function","function":{"name":"grep","arguments":"{\"pattern\":\"x\"}"}}]}`,
			content:   "Checking.",
			reasoning: "",
			toolNames: []string{"grep"},
			toolArgs:  []string{`{"pattern":"x"}`},
		},
		{
			name:      "prose around json",
			raw:       `Here is the reply: {"content":"Embedded","tool_calls":[]} thanks`,
			content:   "Embedded",
			reasoning: "",
		},
		{
			name:       "ordinary text fallback",
			raw:        `Just a normal answer, not JSON.`,
			content:    `Just a normal answer, not JSON.`,
			noToolCall: true,
		},
		{
			name:       "unrelated json fallback",
			raw:        `{"answer":42}`,
			content:    `{"answer":42}`,
			noToolCall: true,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			reply := parseModelReply(test.raw)
			if reply.Content != test.content {
				t.Fatalf("content = %q, want %q", reply.Content, test.content)
			}
			if reply.Reasoning != test.reasoning {
				t.Fatalf("reasoning = %q, want %q", reply.Reasoning, test.reasoning)
			}
			if len(reply.ToolCalls) != len(test.toolNames) {
				t.Fatalf("tool calls = %d, want %d", len(reply.ToolCalls), len(test.toolNames))
			}
			for i, call := range reply.ToolCalls {
				if call.Function.Name != test.toolNames[i] {
					t.Errorf("tool[%d].name = %q, want %q", i, call.Function.Name, test.toolNames[i])
				}
				if call.Function.Arguments != test.toolArgs[i] {
					t.Errorf("tool[%d].arguments = %q, want %q", i, call.Function.Arguments, test.toolArgs[i])
				}
				if call.ID == "" || call.Type != "function" {
					t.Errorf("tool[%d] missing id/type: %+v", i, call)
				}
			}
			if test.noToolCall && len(reply.ToolCalls) != 0 {
				t.Fatalf("expected no tool calls")
			}
		})
	}
}

func TestNormalizeArguments(t *testing.T) {
	tests := map[string]string{
		``:                "{}",
		`null`:            "{}",
		`""`:              "{}",
		`"{"`:             `{`,
		`"{\"x\": 1}"`:    `{"x":1}`,
		`{ "x": [1, 2] }`: `{"x":[1,2]}`,
	}
	for input, want := range tests {
		if got := normalizeArguments(json.RawMessage(input)); got != want {
			t.Errorf("normalizeArguments(%s) = %q, want %q", input, got, want)
		}
	}
}
