package main

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
)

// proxyAgentSystemPrompt is written into the isolated OpenCode agent used for
// every request. The agent has no tools and acts only as a JSON-returning model
// backend so that KS Agent can keep executing its own tools.
const proxyAgentSystemPrompt = `You are a stateless language model backend behind an OpenAI-compatible API proxy.
You have no tools and must never try to call, execute, or simulate OpenCode tools yourself.

The user message contains an OpenAI Chat Completions request inside <openai_request> and </openai_request>.
Produce the next assistant message for that conversation.

Return exactly ONE JSON object and nothing else. Do not use markdown fences and do not add commentary outside the JSON.
Use this schema:
{
  "content": "assistant text visible to the user (empty string when only calling tools)",
  "reasoning": "brief internal reasoning, or empty string",
  "tool_calls": [
    {
      "name": "exact tool name from the provided tools list",
      "arguments": { }
    }
  ]
}

Rules:
- Use tool_calls only when a tool from the provided tools list should be called now.
- When no tool call is needed, return "tool_calls": [] and put the complete final answer in "content".
- Each tool call arguments value must be a JSON object matching that tool's parameters schema, not a JSON string.
- Never invent tool names. Only use names present in the provided tools list.
- If the conversation contains role "tool" messages, those are results of earlier tool calls; use them and continue the task.
- Follow the system and user instructions in the provided messages.
- Do not mention this JSON wrapper or the proxy in the assistant content.`

// buildProxyPrompt converts an OpenAI chat request into the isolated agent's
// single user prompt. The original messages and tools remain intact in JSON.
func buildProxyPrompt(req chatRequest) (string, error) {
	if len(req.Messages) == 0 {
		return "", fmt.Errorf("messages must not be empty")
	}

	payload := make(map[string]any, 3)
	messages := make([]any, 0, len(req.Messages))
	for i, raw := range req.Messages {
		message, err := normalizeMessage(raw)
		if err != nil {
			return "", fmt.Errorf("messages[%d]: %w", i, err)
		}
		messages = append(messages, message)
	}
	payload["messages"] = messages

	if len(req.Tools) > 0 {
		tools, err := normalizeToolDefs(req.Tools)
		if err != nil {
			return "", fmt.Errorf("tools: %w", err)
		}
		if len(tools) > 0 {
			payload["tools"] = tools
		}
	}
	if choice := bytes.TrimSpace(req.ToolChoice); len(choice) > 0 && !bytes.Equal(choice, []byte("null")) {
		var parsed any
		if err := json.Unmarshal(choice, &parsed); err != nil {
			return "", fmt.Errorf("tool_choice: %w", err)
		}
		payload["tool_choice"] = parsed
	}

	encoded, err := json.Marshal(payload)
	if err != nil {
		return "", err
	}
	var out strings.Builder
	out.WriteString("<openai_request>\n")
	out.Write(encoded)
	out.WriteString("\n</openai_request>\n\n")
	out.WriteString("Produce the next assistant message as the single JSON object described in your system instructions. Return only JSON.")
	return out.String(), nil
}

func normalizeMessage(raw json.RawMessage) (map[string]any, error) {
	var input map[string]any
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	if err := decoder.Decode(&input); err != nil {
		return nil, err
	}
	if input == nil {
		return nil, fmt.Errorf("message must be a JSON object")
	}
	role, _ := input["role"].(string)
	role = strings.TrimSpace(role)
	if role == "" {
		return nil, fmt.Errorf("role is required")
	}

	out := map[string]any{
		"role":    role,
		"content": normalizeContent(input["content"]),
	}
	if name, ok := input["name"].(string); ok && name != "" {
		out["name"] = name
	}
	if callID, ok := input["tool_call_id"].(string); ok && callID != "" {
		out["tool_call_id"] = callID
	}
	if calls, ok := input["tool_calls"]; ok && calls != nil {
		out["tool_calls"] = calls
	}
	return out, nil
}

func normalizeContent(value any) any {
	switch content := value.(type) {
	case nil:
		return ""
	case string:
		return content
	case []any:
		parts := make([]any, 0, len(content))
		for _, rawPart := range content {
			part, ok := rawPart.(map[string]any)
			if !ok {
				parts = append(parts, map[string]any{"type": "text", "text": fmt.Sprint(rawPart)})
				continue
			}
			kind, _ := part["type"].(string)
			switch kind {
			case "text", "input_text":
				text, _ := part["text"].(string)
				parts = append(parts, map[string]any{"type": "text", "text": text})
			case "image_url":
				url := ""
				switch image := part["image_url"].(type) {
				case map[string]any:
					url, _ = image["url"].(string)
				case string:
					url = image
				}
				marker := "[image attachment omitted by proxy]"
				if strings.HasPrefix(url, "http://") || strings.HasPrefix(url, "https://") {
					marker = "[image attachment: " + url + "]"
				} else if strings.HasPrefix(url, "data:") {
					mime := strings.TrimPrefix(url, "data:")
					if index := strings.IndexByte(mime, ';'); index >= 0 {
						mime = mime[:index]
					}
					if comma := strings.IndexByte(mime, ','); comma >= 0 {
						mime = mime[:comma]
					}
					marker = "[image attachment omitted by proxy: " + mime + "]"
				}
				parts = append(parts, map[string]any{"type": "text", "text": marker})
			case "input_audio":
				parts = append(parts, map[string]any{"type": "text", "text": "[audio attachment omitted by proxy]"})
			default:
				if kind == "" {
					kind = "unknown"
				}
				parts = append(parts, map[string]any{"type": "text", "text": "[unsupported content part omitted by proxy: " + kind + "]"})
			}
		}
		return parts
	default:
		return fmt.Sprint(content)
	}
}

func normalizeToolDefs(rawTools []json.RawMessage) ([]any, error) {
	tools := make([]any, 0, len(rawTools))
	for i, raw := range rawTools {
		var tool map[string]any
		if err := json.Unmarshal(raw, &tool); err != nil {
			return nil, fmt.Errorf("tools[%d]: %w", i, err)
		}
		if tool == nil {
			continue
		}
		if fn, ok := tool["function"].(map[string]any); ok {
			simplified := map[string]any{}
			if name, ok := fn["name"]; ok {
				simplified["name"] = name
			}
			if description, ok := fn["description"]; ok && description != nil {
				simplified["description"] = description
			}
			if parameters, ok := fn["parameters"]; ok && parameters != nil {
				simplified["parameters"] = parameters
			}
			tools = append(tools, simplified)
			continue
		}
		tools = append(tools, tool)
	}
	return tools, nil
}

type parsedReply struct {
	Content   string
	Reasoning string
	ToolCalls []OpenAIToolCall
}

func (r parsedReply) finishReason() string {
	if len(r.ToolCalls) > 0 {
		return "tool_calls"
	}
	return "stop"
}

func parseModelReply(raw string) parsedReply {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return parsedReply{}
	}

	if fenced, ok := fencedJSON(trimmed); ok {
		if reply, ok := decodeReplyJSON(fenced); ok {
			return reply
		}
	}
	if reply, ok := decodeReplyJSON(trimmed); ok {
		return reply
	}
	if object, ok := extractReplyObject(trimmed); ok {
		if reply, ok := decodeReplyJSON(object); ok {
			return reply
		}
	}
	return parsedReply{Content: trimmed}
}

func decodeReplyJSON(value string) (parsedReply, bool) {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal([]byte(strings.TrimSpace(value)), &fields); err != nil || fields == nil {
		return parsedReply{}, false
	}
	if !hasReplyFields(fields) {
		return parsedReply{}, false
	}

	reply := parsedReply{}
	if rawContent, ok := fields["content"]; ok {
		reply.Content = decodeContentValue(rawContent)
	}
	for _, key := range []string{"reasoning", "reasoning_content", "thinking"} {
		if rawReasoning, ok := fields[key]; ok {
			if text := decodeOptionalString(rawReasoning); text != "" {
				reply.Reasoning = text
				break
			}
		}
	}

	rawCalls := fields["tool_calls"]
	if len(rawCalls) == 0 {
		rawCalls = fields["toolCalls"]
	}
	if len(bytes.TrimSpace(rawCalls)) > 0 && !bytes.Equal(bytes.TrimSpace(rawCalls), []byte("null")) {
		var calls []map[string]json.RawMessage
		if err := json.Unmarshal(rawCalls, &calls); err == nil {
			for _, call := range calls {
				parsed, ok := parseToolCall(call)
				if ok {
					reply.ToolCalls = append(reply.ToolCalls, parsed)
				}
			}
		}
	}
	return reply, true
}

func hasReplyFields(fields map[string]json.RawMessage) bool {
	for _, key := range []string{"content", "reasoning", "reasoning_content", "thinking", "tool_calls", "toolCalls"} {
		if _, ok := fields[key]; ok {
			return true
		}
	}
	return false
}

func decodeContentValue(raw json.RawMessage) string {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return ""
	}
	var text string
	if err := json.Unmarshal(trimmed, &text); err == nil {
		return text
	}
	var parts []map[string]any
	if err := json.Unmarshal(trimmed, &parts); err == nil {
		var builder strings.Builder
		for _, part := range parts {
			if value, ok := part["text"].(string); ok {
				builder.WriteString(value)
			}
		}
		if builder.Len() > 0 {
			return builder.String()
		}
	}
	return string(trimmed)
}

func decodeOptionalString(raw json.RawMessage) string {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return ""
	}
	var text string
	if err := json.Unmarshal(trimmed, &text); err == nil {
		return text
	}
	return ""
}

func parseToolCall(call map[string]json.RawMessage) (OpenAIToolCall, bool) {
	name := decodeOptionalString(call["name"])
	arguments := call["arguments"]
	if nested, ok := call["function"]; ok {
		var function map[string]json.RawMessage
		if err := json.Unmarshal(nested, &function); err == nil {
			if name == "" {
				name = decodeOptionalString(function["name"])
			}
			if len(arguments) == 0 {
				arguments = function["arguments"]
			}
		}
	}
	name = strings.TrimSpace(name)
	if name == "" {
		return OpenAIToolCall{}, false
	}
	id := strings.TrimSpace(decodeOptionalString(call["id"]))
	if id == "" {
		id = newID("call_")
	}
	return OpenAIToolCall{
		ID:   id,
		Type: "function",
		Function: ToolCallFunction{
			Name:      name,
			Arguments: normalizeArguments(arguments),
		},
	}, true
}

func normalizeArguments(raw json.RawMessage) string {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return "{}"
	}
	var asString string
	if err := json.Unmarshal(trimmed, &asString); err == nil {
		asString = strings.TrimSpace(asString)
		if asString == "" {
			return "{}"
		}
		var compact bytes.Buffer
		if err := json.Compact(&compact, []byte(asString)); err == nil {
			return compact.String()
		}
		return asString
	}
	var compact bytes.Buffer
	if err := json.Compact(&compact, trimmed); err == nil {
		return compact.String()
	}
	return string(trimmed)
}

func fencedJSON(value string) (string, bool) {
	const fence = "```"
	start := strings.Index(value, fence)
	if start < 0 {
		return "", false
	}
	rest := value[start+len(fence):]
	if newline := strings.IndexByte(rest, '\n'); newline >= 0 {
		first := strings.TrimSpace(rest[:newline])
		if first == "" || isFenceLanguage(first) {
			rest = rest[newline+1:]
		}
	}
	end := strings.Index(rest, fence)
	if end < 0 {
		return strings.TrimSpace(rest), true
	}
	return strings.TrimSpace(rest[:end]), true
}

func isFenceLanguage(first string) bool {
	if strings.ContainsAny(first, "{}[]\"") {
		return false
	}
	for _, r := range first {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '_' || r == '-' || r == '+') {
			return false
		}
	}
	return true
}

func extractReplyObject(value string) (string, bool) {
	for index := 0; index < len(value); index++ {
		if value[index] != '{' {
			continue
		}
		decoder := json.NewDecoder(strings.NewReader(value[index:]))
		var fields map[string]json.RawMessage
		if err := decoder.Decode(&fields); err != nil || fields == nil || !hasReplyFields(fields) {
			continue
		}
		end := index + int(decoder.InputOffset())
		if end > len(value) {
			end = len(value)
		}
		return value[index:end], true
	}
	return "", false
}

func newID(prefix string) string {
	var buffer [12]byte
	if _, err := rand.Read(buffer[:]); err != nil {
		return prefix + fmt.Sprintf("%d", len(prefix))
	}
	return prefix + hex.EncodeToString(buffer[:])
}
