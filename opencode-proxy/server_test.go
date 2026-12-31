package main

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func newTestServer(t *testing.T) (*httptest.Server, *fakeFixture) {
	t.Helper()
	fixture := newFakeOpenCode(t)
	handler := NewServer(fixture.oc).Handler()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)
	return server, fixture
}

func TestHealthAndModelsEndpoints(t *testing.T) {
	server, fixture := newTestServer(t)
	fixture.write(t, "models.txt", "opencode/big-pickle\nopencode/deepseek-v4.1-flash-free\n")

	response, err := http.Get(server.URL + "/health")
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		t.Fatalf("health status = %d", response.StatusCode)
	}

	response, err = http.Get(server.URL + "/v1/models")
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		t.Fatalf("models status = %d", response.StatusCode)
	}
	var list struct {
		Object string      `json:"object"`
		Data   []ModelInfo `json:"data"`
	}
	if err := json.NewDecoder(response.Body).Decode(&list); err != nil {
		t.Fatal(err)
	}
	if list.Object != "list" || len(list.Data) != 2 || list.Data[0].ID != "big-pickle" {
		t.Fatalf("unexpected models response: %+v", list)
	}
}

func TestChatCompletionNonStreaming(t *testing.T) {
	server, fixture := newTestServer(t)
	fixture.write(t, "run.jsonl", `{"type":"text","part":{"type":"text","text":"{\"content\":\"hello\",\"reasoning\":\"\",\"tool_calls\":[]}"}}`+"\n")

	body := `{"model":"deepseek-v4.1-flash-free","messages":[{"role":"user","content":"hi"}]}`
	response, err := http.Post(server.URL+"/v1/chat/completions", "application/json", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		data, _ := io.ReadAll(response.Body)
		t.Fatalf("status = %d body=%s", response.StatusCode, data)
	}
	var completion struct {
		Object  string `json:"object"`
		Model   string `json:"model"`
		Choices []struct {
			Message struct {
				Role    string `json:"role"`
				Content string `json:"content"`
			} `json:"message"`
			FinishReason string `json:"finish_reason"`
		} `json:"choices"`
	}
	if err := json.NewDecoder(response.Body).Decode(&completion); err != nil {
		t.Fatal(err)
	}
	if completion.Object != "chat.completion" || completion.Model != "deepseek-v4.1-flash-free" {
		t.Fatalf("unexpected completion: %+v", completion)
	}
	if len(completion.Choices) != 1 || completion.Choices[0].Message.Content != "hello" || completion.Choices[0].FinishReason != "stop" {
		t.Fatalf("unexpected choices: %+v", completion.Choices)
	}
}

func TestChatCompletionToolCalls(t *testing.T) {
	server, fixture := newTestServer(t)
	fixture.write(t, "run.jsonl", `{"type":"text","part":{"type":"text","text":"{\"content\":\"\",\"reasoning\":\"\",\"tool_calls\":[{\"name\":\"read_file\",\"arguments\":{\"path\":\"a.go\"}}]}"}}`+"\n")

	body := `{"model":"big-pickle","messages":[{"role":"user","content":"read"}],"tools":[{"type":"function","function":{"name":"read_file","parameters":{"type":"object"}}}]}`
	response, err := http.Post(server.URL+"/v1/chat/completions", "application/json", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	var completion struct {
		Choices []struct {
			Message struct {
				ToolCalls []OpenAIToolCall `json:"tool_calls"`
			} `json:"message"`
			FinishReason string `json:"finish_reason"`
		} `json:"choices"`
	}
	if err := json.NewDecoder(response.Body).Decode(&completion); err != nil {
		t.Fatal(err)
	}
	if len(completion.Choices) != 1 || completion.Choices[0].FinishReason != "tool_calls" {
		t.Fatalf("unexpected completion: %+v", completion)
	}
	calls := completion.Choices[0].Message.ToolCalls
	if len(calls) != 1 || calls[0].Function.Name != "read_file" || calls[0].Function.Arguments != `{"path":"a.go"}` || calls[0].ID == "" {
		t.Fatalf("unexpected tool calls: %+v", calls)
	}
	prompt := fixture.read(t, "prompt.txt")
	if !strings.Contains(prompt, `"name":"read_file"`) {
		t.Fatalf("prompt did not include tool definition: %s", prompt)
	}
}

func TestChatCompletionStreaming(t *testing.T) {
	server, fixture := newTestServer(t)
	fixture.write(t, "run.jsonl", strings.Join([]string{
		`{"type":"text","part":{"type":"text","text":"{\"content\":\"streamed answer\",\"reasoning\":\"brief\",\"tool_calls\":[]}"}}`,
		`{"type":"step_finish","part":{"tokens":{"input":3,"output":2,"reasoning":0}}}`,
	}, "\n")+"\n")

	body := `{"model":"big-pickle","messages":[{"role":"user","content":"hi"}],"stream":true,"stream_options":{"include_usage":true}}`
	response, err := http.Post(server.URL+"/v1/chat/completions", "application/json", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		t.Fatalf("status = %d", response.StatusCode)
	}
	if contentType := response.Header.Get("Content-Type"); !strings.HasPrefix(contentType, "text/event-stream") {
		t.Fatalf("content type = %q", contentType)
	}
	data, err := io.ReadAll(response.Body)
	if err != nil {
		t.Fatal(err)
	}
	output := string(data)
	for _, want := range []string{
		`"object":"chat.completion.chunk"`,
		`"role":"assistant"`,
		`"reasoning_content":"brief"`,
		`"content":"streamed answer"`,
		`"finish_reason":"stop"`,
		`"usage":{"prompt_tokens":3,"completion_tokens":2,"total_tokens":5}`,
		"data: [DONE]",
	} {
		if !strings.Contains(output, want) {
			t.Errorf("stream missing %q:\n%s", want, output)
		}
	}
}

func TestChatCompletionErrorMapping(t *testing.T) {
	server, fixture := newTestServer(t)
	fixture.write(t, "run.jsonl", `{"type":"error","error":{"type":"provider.free-limit","message":"limit hit","status":429,"retryAfterMs":2500}}`+"\n")

	body := `{"model":"big-pickle","messages":[{"role":"user","content":"hi"}]}`
	response, err := http.Post(server.URL+"/v1/chat/completions", "application/json", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusTooManyRequests {
		t.Fatalf("status = %d", response.StatusCode)
	}
	if retry := response.Header.Get("Retry-After"); retry != "3" {
		t.Errorf("Retry-After = %q, want 3", retry)
	}
	var payload struct {
		Error struct {
			Message string `json:"message"`
			Type    string `json:"type"`
			Code    string `json:"code"`
		} `json:"error"`
	}
	if err := json.NewDecoder(response.Body).Decode(&payload); err != nil {
		t.Fatal(err)
	}
	if payload.Error.Message != "limit hit" || payload.Error.Type != "provider.free-limit" || payload.Error.Code != "free-limit" {
		t.Fatalf("unexpected error payload: %+v", payload)
	}
}

func TestChatCompletionBadRequests(t *testing.T) {
	server, _ := newTestServer(t)
	for name, body := range map[string]string{
		"invalid json":  `{`,
		"missing model": `{"messages":[{"role":"user","content":"hi"}]}`,
		"no messages":   `{"model":"big-pickle","messages":[]}`,
		"empty message": `{"model":"big-pickle","messages":[{"role":"","content":"hi"}]}`,
	} {
		t.Run(name, func(t *testing.T) {
			response, err := http.Post(server.URL+"/v1/chat/completions", "application/json", strings.NewReader(body))
			if err != nil {
				t.Fatal(err)
			}
			defer response.Body.Close()
			if response.StatusCode != http.StatusBadRequest {
				data, _ := io.ReadAll(response.Body)
				t.Fatalf("status = %d body=%s", response.StatusCode, data)
			}
		})
	}
}

func TestMethodNotAllowedAndNotFound(t *testing.T) {
	server, _ := newTestServer(t)
	response, err := http.Get(server.URL + "/v1/chat/completions")
	if err != nil {
		t.Fatal(err)
	}
	response.Body.Close()
	if response.StatusCode != http.StatusMethodNotAllowed {
		t.Fatalf("GET chat status = %d", response.StatusCode)
	}

	response, err = http.Get(server.URL + "/missing")
	if err != nil {
		t.Fatal(err)
	}
	response.Body.Close()
	if response.StatusCode != http.StatusNotFound {
		t.Fatalf("missing status = %d", response.StatusCode)
	}
}

func TestOptionsCORS(t *testing.T) {
	server, _ := newTestServer(t)
	request, err := http.NewRequest(http.MethodOptions, server.URL+"/v1/models", nil)
	if err != nil {
		t.Fatal(err)
	}
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	response.Body.Close()
	if response.StatusCode != http.StatusNoContent {
		t.Fatalf("status = %d", response.StatusCode)
	}
	if response.Header.Get("Access-Control-Allow-Origin") != "*" {
		t.Fatalf("missing CORS header")
	}
}
