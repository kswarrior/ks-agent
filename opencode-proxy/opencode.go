package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

const (
	runtimeAgentName = "openai-proxy"
	defaultTimeout   = 10 * time.Minute
)

// OpenCode wraps the installed OpenCode CLI. Each request runs in an isolated
// temporary HOME and project directory so user sessions and configuration are
// never modified.
type OpenCode struct {
	bin        string
	timeout    time.Duration
	runtimeDir string
}

// OpenCodeError is a provider-style error returned by OpenCode. It is mapped to
// an OpenAI error response by the HTTP server.
type OpenCodeError struct {
	Status       int
	Type         string
	Message      string
	RetryAfterMs int64
}

func (e *OpenCodeError) Error() string {
	return e.Message
}

type Usage struct {
	PromptTokens     int `json:"prompt_tokens"`
	CompletionTokens int `json:"completion_tokens"`
	TotalTokens      int `json:"total_tokens"`
}

type ChatResult struct {
	Content   string
	Reasoning string
	ToolCalls []OpenAIToolCall
	Usage     *Usage
}

type ModelInfo struct {
	ID      string `json:"id"`
	Object  string `json:"object"`
	Created int64  `json:"created"`
	OwnedBy string `json:"owned_by"`
}

func NewOpenCode(bin string, timeout time.Duration) (*OpenCode, error) {
	bin = strings.TrimSpace(bin)
	if bin == "" {
		bin = "opencode"
	}
	path, err := exec.LookPath(bin)
	if err != nil {
		if strings.ContainsRune(bin, os.PathSeparator) {
			path = bin
		} else if home, homeErr := os.UserHomeDir(); homeErr == nil && bin == "opencode" {
			candidate := filepath.Join(home, ".opencode", "bin", "opencode")
			if stat, statErr := os.Stat(candidate); statErr == nil && !stat.IsDir() {
				path = candidate
				err = nil
			}
		}
		if err != nil {
			return nil, fmt.Errorf("OpenCode CLI %q not found in PATH (set OPENCODE_BIN to its path)", bin)
		}
	}
	info, err := os.Stat(path)
	if err != nil {
		return nil, fmt.Errorf("OpenCode CLI %q is not accessible: %w", bin, err)
	}
	if info.IsDir() {
		return nil, fmt.Errorf("OpenCode CLI %q is a directory", bin)
	}
	if timeout <= 0 {
		timeout = defaultTimeout
	}

	runtimeDir, err := os.MkdirTemp("", "opencode-proxy-runtime-*")
	if err != nil {
		return nil, fmt.Errorf("create runtime directory: %w", err)
	}
	agentsDir := filepath.Join(runtimeDir, ".opencode", "agents")
	if err := os.MkdirAll(agentsDir, 0o700); err != nil {
		os.RemoveAll(runtimeDir)
		return nil, fmt.Errorf("create agent directory: %w", err)
	}
	agentFile := "---\n" +
		"description: Stateless OpenAI-compatible backend managed by opencode-proxy\n" +
		"mode: primary\n" +
		"permissions:\n" +
		"  - action: \"*\"\n" +
		"    resource: \"*\"\n" +
		"    effect: deny\n" +
		"---\n" +
		proxyAgentSystemPrompt + "\n"
	if err := os.WriteFile(filepath.Join(agentsDir, runtimeAgentName+".md"), []byte(agentFile), 0o600); err != nil {
		os.RemoveAll(runtimeDir)
		return nil, fmt.Errorf("write agent profile: %w", err)
	}

	return &OpenCode{bin: path, timeout: timeout, runtimeDir: runtimeDir}, nil
}

func (o *OpenCode) Close() error {
	if o == nil || o.runtimeDir == "" {
		return nil
	}
	return os.RemoveAll(o.runtimeDir)
}

func (o *OpenCode) ListModels(ctx context.Context) ([]ModelInfo, error) {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()

	home, env, err := newIsolatedHome()
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(home)

	cmd := exec.CommandContext(ctx, o.bin, "models", "--standalone")
	cmd.Dir = o.runtimeDir
	cmd.Env = env
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return nil, &OpenCodeError{Status: 504, Type: "opencode_timeout", Message: "OpenCode timed out while listing models"}
		}
		detail := redactSecrets(strings.TrimSpace(stderr.String()))
		if detail == "" {
			detail = err.Error()
		}
		return nil, fmt.Errorf("OpenCode models failed: %s", truncate(detail, 800))
	}

	seen := map[string]bool{}
	models := []ModelInfo{}
	for _, line := range strings.Split(stdout.String(), "\n") {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, "opencode/") {
			continue
		}
		id := strings.TrimPrefix(line, "opencode/")
		if !isFreeModelID(id) || seen[id] {
			continue
		}
		seen[id] = true
		models = append(models, ModelInfo{ID: id, Object: "model", Created: 0, OwnedBy: "opencode"})
	}
	if len(models) == 0 {
		return nil, fmt.Errorf("OpenCode reported no free models")
	}
	return models, nil
}

// RunChat sends one OpenAI-style request through a tool-disabled OpenCode
// agent and translates its JSON reply back into a chat completion result.
func (o *OpenCode) RunChat(ctx context.Context, requestedModel string, prompt string) (ChatResult, error) {
	model := strings.TrimSpace(requestedModel)
	if model == "" {
		return ChatResult{}, &OpenCodeError{Status: 400, Type: "invalid_request_error", Message: "model is required"}
	}
	model = strings.TrimPrefix(model, "opencode/")
	if strings.Contains(model, "/") {
		return ChatResult{}, &OpenCodeError{Status: 400, Type: "invalid_request_error", Message: "only OpenCode free models are supported"}
	}

	ctx, cancel := context.WithTimeout(ctx, o.timeout)
	defer cancel()

	home, env, err := newIsolatedHome()
	if err != nil {
		return ChatResult{}, &OpenCodeError{Status: 500, Type: "proxy_error", Message: err.Error()}
	}
	defer os.RemoveAll(home)

	args := []string{
		"run",
		"--standalone",
		"--archived",
		"--agent", runtimeAgentName,
		"--model", "opencode/" + model,
		"--title", "opencode-proxy",
		"--thinking",
		"--format", "json",
	}
	cmd := exec.CommandContext(ctx, o.bin, args...)
	cmd.Dir = o.runtimeDir
	cmd.Env = env
	cmd.Stdin = strings.NewReader(prompt)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	runErr := cmd.Run()

	events, parseErr := parseOpenCodeEvents(stdout.Bytes())
	if events.err != nil {
		return ChatResult{}, events.err
	}
	if runErr != nil {
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return ChatResult{}, &OpenCodeError{
				Status:  504,
				Type:    "provider_timeout",
				Message: fmt.Sprintf("OpenCode did not finish within %s", o.timeout),
			}
		}
		if errors.Is(ctx.Err(), context.Canceled) {
			return ChatResult{}, &OpenCodeError{Status: 499, Type: "request_canceled", Message: "request canceled"}
		}
		detail := redactSecrets(strings.TrimSpace(stderr.String()))
		if detail == "" {
			detail = runErr.Error()
		}
		return ChatResult{}, &OpenCodeError{
			Status:  502,
			Type:    "opencode_error",
			Message: "OpenCode failed: " + truncate(detail, 1200),
		}
	}
	if parseErr != nil {
		return ChatResult{}, &OpenCodeError{Status: 502, Type: "opencode_error", Message: "could not parse OpenCode output: " + parseErr.Error()}
	}

	reply := parseModelReply(events.text)
	if reply.Content == "" && reply.Reasoning == "" && len(reply.ToolCalls) == 0 && events.reasoning != "" {
		reply.Reasoning = events.reasoning
	}
	if reply.Content == "" && reply.Reasoning == "" && len(reply.ToolCalls) == 0 {
		return ChatResult{}, &OpenCodeError{Status: 502, Type: "empty_response", Message: "OpenCode returned an empty assistant response"}
	}
	return ChatResult{
		Content:   reply.Content,
		Reasoning: chooseNonEmpty(reply.Reasoning, events.reasoning),
		ToolCalls: reply.ToolCalls,
		Usage:     events.usage,
	}, nil
}

type openCodeEvents struct {
	text      string
	reasoning string
	usage     *Usage
	err       *OpenCodeError
}

type ocEvent struct {
	Type string  `json:"type"`
	Text string  `json:"text"`
	Part *ocPart `json:"part"`
	Err  *ocErr  `json:"error"`
}

type ocPart struct {
	Type    string    `json:"type"`
	Text    string    `json:"text"`
	Tokens  *ocTokens `json:"tokens"`
	Content string    `json:"content"`
}

type ocTokens struct {
	Input     int `json:"input"`
	Output    int `json:"output"`
	Reasoning int `json:"reasoning"`
	Cache     struct {
		Read  int `json:"read"`
		Write int `json:"write"`
	} `json:"cache"`
}

type ocErr struct {
	Type         string `json:"type"`
	Message      string `json:"message"`
	Status       int    `json:"status"`
	RetryAfterMs int64  `json:"retryAfterMs"`
	Response     *struct {
		Body string `json:"body"`
	} `json:"response"`
}

func parseOpenCodeEvents(output []byte) (openCodeEvents, error) {
	var events openCodeEvents
	var text strings.Builder
	var reasoning strings.Builder
	var parseErrors int

	scanner := bufio.NewScanner(bytes.NewReader(output))
	scanner.Buffer(make([]byte, 64*1024), 16*1024*1024)
	for scanner.Scan() {
		line := bytes.TrimSpace(scanner.Bytes())
		if len(line) == 0 {
			continue
		}
		var event ocEvent
		if err := json.Unmarshal(line, &event); err != nil {
			if bytes.HasPrefix(line, []byte("{")) {
				parseErrors++
			}
			continue
		}
		switch event.Type {
		case "error":
			if event.Err != nil {
				events.err = openCodeErrorFromEvent(event.Err)
				return events, nil
			}
		case "text":
			if event.Part != nil {
				text.WriteString(event.Part.Text)
			} else {
				text.WriteString(event.Text)
			}
		case "reasoning":
			if event.Part != nil {
				if event.Part.Text != "" {
					reasoning.WriteString(event.Part.Text)
				} else {
					reasoning.WriteString(event.Part.Content)
				}
			} else {
				reasoning.WriteString(event.Text)
			}
		case "step_finish":
			if event.Part != nil && event.Part.Tokens != nil {
				tokens := event.Part.Tokens
				completion := tokens.Output
				if tokens.Reasoning > 0 {
					completion += tokens.Reasoning
				}
				events.usage = &Usage{
					PromptTokens:     tokens.Input,
					CompletionTokens: completion,
					TotalTokens:      tokens.Input + completion,
				}
			}
		default:
			if event.Part != nil {
				if event.Part.Type == "text" && event.Part.Text != "" {
					text.WriteString(event.Part.Text)
				} else if event.Part.Type == "reasoning" && event.Part.Text != "" {
					reasoning.WriteString(event.Part.Text)
				}
			}
		}
	}
	if err := scanner.Err(); err != nil && !errors.Is(err, io.EOF) {
		return events, err
	}
	if parseErrors > 0 && text.Len() == 0 && reasoning.Len() == 0 {
		return events, fmt.Errorf("OpenCode emitted %d unreadable JSON events", parseErrors)
	}
	events.text = text.String()
	events.reasoning = reasoning.String()
	return events, nil
}

func openCodeErrorFromEvent(event *ocErr) *OpenCodeError {
	typeName := strings.TrimSpace(event.Type)
	if typeName == "" {
		typeName = "opencode_error"
	}
	message := strings.TrimSpace(event.Message)
	if event.Response != nil && strings.TrimSpace(event.Response.Body) != "" {
		var body struct {
			Error struct {
				Message string `json:"message"`
				Type    string `json:"type"`
			} `json:"error"`
		}
		if json.Unmarshal([]byte(event.Response.Body), &body) == nil {
			if message == "" && body.Error.Message != "" {
				message = body.Error.Message
			}
			if typeName == "opencode_error" && body.Error.Type != "" {
				typeName = body.Error.Type
			}
		}
	}
	if message == "" {
		message = "OpenCode returned an error"
	}
	status := event.Status
	if status <= 0 {
		status = statusForOpenCodeType(typeName)
	}
	return &OpenCodeError{
		Status:       status,
		Type:         typeName,
		Message:      redactSecrets(message),
		RetryAfterMs: event.RetryAfterMs,
	}
}

func statusForOpenCodeType(typeName string) int {
	lower := strings.ToLower(typeName)
	switch {
	case strings.Contains(lower, "free-limit"), strings.Contains(lower, "free_limit"), strings.Contains(lower, "rate"), strings.Contains(lower, "quota"), strings.Contains(lower, "usage-limit"):
		return 429
	case strings.Contains(lower, "auth"), strings.Contains(lower, "credential"), strings.Contains(lower, "unauthorized"):
		return 401
	case strings.Contains(lower, "not-found"), strings.Contains(lower, "notfound"):
		return 404
	case strings.Contains(lower, "invalid"), strings.Contains(lower, "bad-request"):
		return 400
	default:
		return 502
	}
}

func isFreeModelID(id string) bool {
	return id == "big-pickle" || strings.HasSuffix(id, "-free")
}

func chooseNonEmpty(primary, fallback string) string {
	if strings.TrimSpace(primary) != "" {
		return primary
	}
	return fallback
}

var blockedEnvKeys = map[string]bool{
	"HOME":                     true,
	"XDG_CONFIG_HOME":          true,
	"XDG_DATA_HOME":            true,
	"XDG_STATE_HOME":           true,
	"XDG_CACHE_HOME":           true,
	"OPENCODE":                 true,
	"OPENCODE_SESSION_ID":      true,
	"OPENCODE_PASSWORD":        true,
	"OPENCODE_SERVER":          true,
	"OPENCODE_SERVER_PASSWORD": true,
	"OPENCODE_TERMINAL":        true,
	"OPENCODE_CONFIG":          true,
	"OPENCODE_CONFIG_DIR":      true,
	"OPENCODE_CONFIG_CONTENT":  true,
	"AI_AGENT":                 true,
}

func newIsolatedHome() (string, []string, error) {
	home, err := os.MkdirTemp("", "opencode-proxy-home-*")
	if err != nil {
		return "", nil, err
	}
	for _, sub := range []string{"config", "data", "state", "cache"} {
		if err := os.MkdirAll(filepath.Join(home, sub), 0o700); err != nil {
			os.RemoveAll(home)
			return "", nil, err
		}
	}
	env := make([]string, 0, len(os.Environ())+5)
	for _, entry := range os.Environ() {
		key := entry
		if index := strings.IndexByte(entry, '='); index >= 0 {
			key = entry[:index]
		}
		if blockedEnvKeys[key] {
			continue
		}
		env = append(env, entry)
	}
	env = append(env,
		"HOME="+home,
		"XDG_CONFIG_HOME="+filepath.Join(home, "config"),
		"XDG_DATA_HOME="+filepath.Join(home, "data"),
		"XDG_STATE_HOME="+filepath.Join(home, "state"),
		"XDG_CACHE_HOME="+filepath.Join(home, "cache"),
	)
	return home, env, nil
}

func redactSecrets(value string) string {
	if value == "" {
		return value
	}
	for _, entry := range os.Environ() {
		key, secret, ok := strings.Cut(entry, "=")
		if !ok || len(secret) < 4 {
			continue
		}
		upper := strings.ToUpper(key)
		if !strings.Contains(upper, "PASSWORD") && !strings.Contains(upper, "SECRET") && !strings.Contains(upper, "TOKEN") && !strings.Contains(upper, "API_KEY") {
			continue
		}
		value = strings.ReplaceAll(value, secret, "<redacted>")
	}
	return value
}

func truncate(value string, limit int) string {
	if limit <= 0 || len(value) <= limit {
		return value
	}
	if limit < 2 {
		return value[:limit]
	}
	return value[:limit-1] + "…"
}
