package browser

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"
)

func sleepCtx(ctx context.Context, d time.Duration) bool {
	if d <= 0 {
		return true
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}

func argString(args map[string]any, key string) string {
	if args == nil {
		return ""
	}
	switch value := args[key].(type) {
	case string:
		return strings.TrimSpace(value)
	case json.Number:
		return value.String()
	case float64:
		if math.Trunc(value) == value {
			return strconv.FormatInt(int64(value), 10)
		}
		return strconv.FormatFloat(value, 'f', -1, 64)
	default:
		return ""
	}
}

func argRawString(args map[string]any, key string) string {
	if args == nil {
		return ""
	}
	if value, ok := args[key].(string); ok {
		return value
	}
	return argString(args, key)
}

func argBool(args map[string]any, key string, fallback bool) bool {
	if args == nil {
		return fallback
	}
	switch value := args[key].(type) {
	case bool:
		return value
	case string:
		switch strings.ToLower(strings.TrimSpace(value)) {
		case "1", "true", "yes", "on":
			return true
		case "0", "false", "no", "off":
			return false
		}
	case float64:
		return value != 0
	}
	return fallback
}

func argInt(args map[string]any, key string, fallback, minValue, maxValue int) int {
	if args == nil {
		return clampInt(fallback, minValue, maxValue)
	}
	value := fallback
	switch raw := args[key].(type) {
	case float64:
		value = int(raw)
	case int:
		value = raw
	case int64:
		value = int(raw)
	case json.Number:
		if parsed, err := raw.Int64(); err == nil {
			value = int(parsed)
		}
	case string:
		if parsed, err := strconv.Atoi(strings.TrimSpace(raw)); err == nil {
			value = parsed
		}
	}
	return clampInt(value, minValue, maxValue)
}

func clampInt(value, minValue, maxValue int) int {
	if minValue != 0 || maxValue != 0 {
		if value < minValue {
			value = minValue
		}
		if maxValue > 0 && value > maxValue {
			value = maxValue
		}
	}
	return value
}

func argFloat(args map[string]any, key string, fallback float64) float64 {
	if args == nil {
		return fallback
	}
	switch raw := args[key].(type) {
	case float64:
		return raw
	case int:
		return float64(raw)
	case json.Number:
		if parsed, err := raw.Float64(); err == nil {
			return parsed
		}
	case string:
		if parsed, err := strconv.ParseFloat(strings.TrimSpace(raw), 64); err == nil {
			return parsed
		}
	}
	return fallback
}

func argStringSlice(args map[string]any, key string) []string {
	if args == nil {
		return nil
	}
	switch raw := args[key].(type) {
	case []any:
		out := make([]string, 0, len(raw))
		for _, item := range raw {
			if text, ok := item.(string); ok {
				text = strings.TrimSpace(text)
				if text != "" {
					out = append(out, text)
				}
			}
		}
		return out
	case []string:
		return append([]string(nil), raw...)
	case string:
		text := strings.TrimSpace(raw)
		if text == "" {
			return nil
		}
		return []string{text}
	}
	return nil
}

func argMap(args map[string]any, key string) map[string]any {
	if args == nil {
		return nil
	}
	if value, ok := args[key].(map[string]any); ok {
		return value
	}
	return nil
}

func argSlice(args map[string]any, key string) []any {
	if args == nil {
		return nil
	}
	if value, ok := args[key].([]any); ok {
		return value
	}
	return nil
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return strings.TrimSpace(value)
		}
	}
	return ""
}

// ---------------------------------------------------------------------------
// Runtime.evaluate helpers
// ---------------------------------------------------------------------------

type evalRemoteObject struct {
	Type                string          `json:"type"`
	Subtype             string          `json:"subtype"`
	ClassName           string          `json:"className"`
	Value               json.RawMessage `json:"value"`
	UnserializableValue string          `json:"unserializableValue"`
	Description         string          `json:"description"`
	ObjectID            string          `json:"objectId"`
}

type evalException struct {
	Text       string `json:"text"`
	URL        string `json:"url"`
	LineNumber int    `json:"lineNumber"`
	Column     int    `json:"columnNumber"`
	Exception  *struct {
		Description string `json:"description"`
	} `json:"exception"`
}

type evalResponse struct {
	Result           evalRemoteObject `json:"result"`
	ExceptionDetails *evalException   `json:"exceptionDetails"`
}

func (e *evalException) message() string {
	if e == nil {
		return ""
	}
	if e.Exception != nil && strings.TrimSpace(e.Exception.Description) != "" {
		desc := e.Exception.Description
		if idx := strings.IndexByte(desc, '\n'); idx >= 0 {
			desc = desc[:idx]
		}
		if desc != "" {
			return desc
		}
	}
	if strings.TrimSpace(e.Text) != "" {
		return e.Text
	}
	return "JavaScript evaluation failed"
}

func (m *Manager) evalRaw(ctx context.Context, t *tab, expression string, returnByValue bool) (*evalResponse, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	params := map[string]any{
		"expression":    expression,
		"awaitPromise":  true,
		"returnByValue": returnByValue,
		"userGesture":   true,
	}
	var out evalResponse
	if err := m.tabCall(ctx, t, "Runtime.evaluate", params, &out); err != nil {
		return nil, err
	}
	if out.ExceptionDetails != nil {
		return &out, errors.New(out.ExceptionDetails.message())
	}
	return &out, nil
}

func decodeRemoteValue(raw json.RawMessage) (any, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	var value any
	if err := json.Unmarshal(raw, &value); err != nil {
		return nil, err
	}
	return value, nil
}

func (m *Manager) evalJSON(ctx context.Context, t *tab, expression string) (any, error) {
	out, err := m.evalRaw(ctx, t, expression, true)
	if err != nil {
		return nil, err
	}
	return decodeRemoteValue(out.Result.Value)
}

func (m *Manager) evalInto(ctx context.Context, t *tab, expression string, out any) error {
	value, err := m.evalJSON(ctx, t, expression)
	if err != nil {
		return err
	}
	if value == nil {
		return nil
	}
	data, err := json.Marshal(value)
	if err != nil {
		return err
	}
	if err := json.Unmarshal(data, out); err != nil {
		return fmt.Errorf("decode page result: %w", err)
	}
	return nil
}

func (m *Manager) evalString(ctx context.Context, t *tab, expression string) (string, error) {
	value, err := m.evalJSON(ctx, t, expression)
	if err != nil {
		return "", err
	}
	switch typed := value.(type) {
	case nil:
		return "", nil
	case string:
		return typed, nil
	default:
		data, _ := json.Marshal(typed)
		return string(data), nil
	}
}

func jsArgs(args any) string {
	if args == nil {
		return "{}"
	}
	data, err := json.Marshal(args)
	if err != nil {
		return "{}"
	}
	// Prevent </script> style closers from terminating inline contexts (not
	// strictly needed for Runtime.evaluate, but harmless and keeps payloads safe).
	return strings.ReplaceAll(string(data), "</", "<\\/")
}

// jsScript wraps a body of JavaScript with shared DOM helpers and an `args`
// object. The body must end with a return expression.
func jsScript(args any, body string) string {
	return "(async () => {\n" + jsDOMHelpers + "\nconst args = " + jsArgs(args) + ";\n" + body + "\n})()"
}

func (m *Manager) evalScript(ctx context.Context, t *tab, args any, body string, out any) error {
	value, err := m.evalJSON(ctx, t, jsScript(args, body))
	if err != nil {
		return err
	}
	if out == nil {
		return nil
	}
	if value == nil {
		return nil
	}
	data, err := json.Marshal(value)
	if err != nil {
		return err
	}
	if err := json.Unmarshal(data, out); err != nil {
		return fmt.Errorf("decode page result: %w", err)
	}
	return nil
}

func (m *Manager) evalScriptValue(ctx context.Context, t *tab, args any, body string) (any, error) {
	return m.evalJSON(ctx, t, jsScript(args, body))
}

// ---------------------------------------------------------------------------
// Waiting and page state
// ---------------------------------------------------------------------------

func (m *Manager) waitSettle(ctx context.Context, t *tab, timeout time.Duration, waitNetworkIdle bool) error {
	if t == nil {
		return errors.New("no active page")
	}
	if timeout <= 0 {
		timeout = 30 * time.Second
	}
	deadline := time.Now().Add(timeout)
	lastReady := ""
	for {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		attemptCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
		ready, err := m.evalString(attemptCtx, t, "document.readyState")
		cancel()
		if err == nil {
			lastReady = strings.TrimSpace(ready)
			if lastReady == "complete" {
				if !waitNetworkIdle {
					return nil
				}
				t.mu.Lock()
				lastNet := t.lastNetAt
				t.mu.Unlock()
				if lastNet == 0 || time.Since(time.UnixMilli(lastNet)) >= 350*time.Millisecond {
					return nil
				}
			}
		}
		if time.Now().After(deadline) {
			if lastReady == "complete" || lastReady == "interactive" {
				return nil
			}
			return fmt.Errorf("timed out after %s waiting for page to settle (readyState=%q)", timeout, lastReady)
		}
		if !sleepCtx(ctx, 100*time.Millisecond) {
			return ctx.Err()
		}
	}
}

func (m *Manager) syncTabs(ctx context.Context) {
	_ = m.refreshTabsLocked(ctx)
}

type pageBrief struct {
	URL        string `json:"url"`
	Title      string `json:"title"`
	ReadyState string `json:"readyState,omitempty"`
	ScrollX    int    `json:"scrollX,omitempty"`
	ScrollY    int    `json:"scrollY,omitempty"`
	StatusCode int    `json:"statusCode,omitempty"`
}

func (m *Manager) pageBrief(ctx context.Context, t *tab) pageBrief {
	brief := pageBrief{}
	if t == nil {
		return brief
	}
	value, err := m.evalString(ctx, t, "JSON.stringify({url:location.href||'',title:document.title||'',readyState:document.readyState||'',scrollX:Math.round(window.scrollX||0),scrollY:Math.round(window.scrollY||0)})")
	if err == nil && value != "" {
		var parsed struct {
			URL        string  `json:"url"`
			Title      string  `json:"title"`
			ReadyState string  `json:"readyState"`
			ScrollX    float64 `json:"scrollX"`
			ScrollY    float64 `json:"scrollY"`
		}
		if json.Unmarshal([]byte(value), &parsed) == nil {
			brief.URL = parsed.URL
			brief.Title = parsed.Title
			brief.ReadyState = parsed.ReadyState
			brief.ScrollX = int(parsed.ScrollX)
			brief.ScrollY = int(parsed.ScrollY)
		}
	}
	if brief.URL == "" || brief.Title == "" {
		url, title := t.snapshotLocation()
		if brief.URL == "" {
			brief.URL = url
		}
		if brief.Title == "" {
			brief.Title = title
		}
	}
	if brief.URL != "" {
		if brief.URL != "about:blank" || brief.Title != "" {
			t.setLocation(brief.URL, brief.Title)
		}
	}
	t.mu.Lock()
	brief.StatusCode = t.lastStatus
	t.mu.Unlock()
	return brief
}

func normalizeTimeout(args map[string]any, key string, fallbackMS, maxMS int) time.Duration {
	ms := argInt(args, key, fallbackMS, 100, maxMS)
	return time.Duration(ms) * time.Millisecond
}

func (m *Manager) tabForArgs(ctx context.Context, args map[string]any) (*tab, error) {
	tabID := firstNonEmpty(argString(args, "tab_id"), argString(args, "tabId"))
	if tabID == "" {
		return m.ensureTab(ctx)
	}
	m.syncTabs(ctx)
	m.mu.Lock()
	defer m.mu.Unlock()
	if t, ok := m.tabsByID[tabID]; ok && !t.closing {
		return t, nil
	}
	if index, err := strconv.Atoi(tabID); err == nil {
		if index >= 1 && index <= len(m.tabs) {
			if t := m.tabs[index-1]; t != nil && !t.closing {
				return t, nil
			}
		}
	}
	return nil, fmt.Errorf("tab not found: %s", tabID)
}
