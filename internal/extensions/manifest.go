package extensions

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"ks-agent/internal/model"
)

var (
	nameRE = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,40}$`)
	toolRE = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,63}$`)
)

// Permissions mirrors the opt-in flags an extension may declare in its
// manifest. They are reported for authoring/auditing; the host always scopes
// calls to the active project path.
type Permissions struct {
	Shell        bool `json:"shell"`
	Network      bool `json:"network"`
	ProjectWrite bool `json:"projectWrite"`
}

// Manifest is the normalized extension.json for one extension.
type Manifest struct {
	Name        string                `json:"name"`
	Version     string                `json:"version"`
	Description string                `json:"description"`
	Command     []string              `json:"command"`
	Tools       []model.ExtensionTool `json:"tools"`
	Hooks       []string              `json:"hooks"`
	TimeoutMS   int                   `json:"timeoutMs"`
	Permissions Permissions           `json:"permissions"`
}

func defaultParameters() map[string]any {
	return map[string]any{"type": "object", "properties": map[string]any{}}
}

func asString(value any, fallback string) string {
	if text, ok := value.(string); ok {
		return text
	}
	return fallback
}

func numericValue(value any) (float64, bool) {
	switch v := value.(type) {
	case float64:
		return v, true
	case float32:
		return float64(v), true
	case int:
		return float64(v), true
	case int64:
		return float64(v), true
	case json.Number:
		n, err := v.Float64()
		return n, err == nil
	case string:
		n, err := strconv.ParseFloat(strings.TrimSpace(v), 64)
		return n, err == nil
	case bool:
		if v {
			return 1, true
		}
		return 0, true
	default:
		return 0, false
	}
}

func normalizeManifest(raw any, dirName string) (*Manifest, error) {
	obj, ok := raw.(map[string]any)
	if !ok || obj == nil {
		return nil, fmt.Errorf("manifest must be a JSON object")
	}
	name := asString(obj["name"], dirName)
	if !nameRE.MatchString(name) {
		return nil, fmt.Errorf("invalid extension name: %s", name)
	}
	version := asString(obj["version"], "0.0.0")
	description := asString(obj["description"], "")

	var command []string
	switch c := obj["command"].(type) {
	case string:
		trimmed := strings.TrimSpace(c)
		if trimmed == "" {
			return nil, fmt.Errorf("manifest.command must be a string or string[]")
		}
		command = []string{trimmed}
	case []any:
		if len(c) == 0 {
			return nil, fmt.Errorf("manifest.command must be a string or string[]")
		}
		command = make([]string, 0, len(c))
		for _, part := range c {
			text, ok := part.(string)
			if !ok {
				return nil, fmt.Errorf("manifest.command must be a string or string[]")
			}
			command = append(command, text)
		}
	case []string:
		if len(c) == 0 {
			return nil, fmt.Errorf("manifest.command must be a string or string[]")
		}
		command = append([]string(nil), c...)
	default:
		return nil, fmt.Errorf("manifest.command must be a string or string[]")
	}

	tools := make([]model.ExtensionTool, 0)
	if items, ok := obj["tools"].([]any); ok {
		for _, item := range items {
			tool, ok := item.(map[string]any)
			if !ok || tool == nil {
				continue
			}
			toolName := asString(tool["name"], "")
			if !toolRE.MatchString(toolName) {
				continue
			}
			parameters := defaultParameters()
			if params, ok := tool["parameters"].(map[string]any); ok && params != nil {
				parameters = params
			}
			tools = append(tools, model.ExtensionTool{
				Name:        toolName,
				Description: asString(tool["description"], ""),
				Parameters:  parameters,
			})
		}
	}

	hooks := make([]string, 0)
	if items, ok := obj["hooks"].([]any); ok {
		for _, item := range items {
			if hook, ok := item.(string); ok {
				hooks = append(hooks, hook)
			}
		}
	}

	timeoutMS := 300_000
	if rawTimeout, present := obj["timeoutMs"]; present {
		if value, ok := numericValue(rawTimeout); ok && value != 0 {
			clamped := value
			if clamped < 1000 {
				clamped = 1000
			}
			if clamped > 3_600_000 {
				clamped = 3_600_000
			}
			timeoutMS = int(clamped)
		}
	}

	permissions := Permissions{}
	if perms, ok := obj["permissions"].(map[string]any); ok && perms != nil {
		permissions.Shell = perms["shell"] == true
		permissions.Network = perms["network"] == true
		permissions.ProjectWrite = perms["projectWrite"] == true
	}

	return &Manifest{
		Name:        name,
		Version:     version,
		Description: description,
		Command:     command,
		Tools:       tools,
		Hooks:       hooks,
		TimeoutMS:   timeoutMS,
		Permissions: permissions,
	}, nil
}

// extractText maps the flexible result shapes extensions may return to a
// single tool output string plus an error flag.
func extractText(result any) (string, bool) {
	switch value := result.(type) {
	case string:
		return value, false
	case map[string]any:
		if value == nil {
			return "", false
		}
		isError := value["isError"] == true || value["ok"] == false
		if parts, ok := value["content"].([]any); ok {
			texts := make([]string, 0, len(parts))
			for _, part := range parts {
				switch item := part.(type) {
				case string:
					if item != "" {
						texts = append(texts, item)
					}
				case map[string]any:
					if text, ok := item["text"].(string); ok && text != "" {
						texts = append(texts, text)
					}
				}
			}
			if len(texts) > 0 {
				return strings.Join(texts, "\n"), isError
			}
		}
		if content, ok := value["content"].(string); ok {
			return content, isError
		}
		if output, ok := value["output"].(string); ok {
			return output, isError
		}
		if errText, ok := value["error"].(string); ok {
			return errText, true
		}
		if data, err := json.MarshalIndent(value, "", "  "); err == nil {
			return string(data), isError
		}
		return fmt.Sprint(value), isError
	case nil:
		return "", false
	case bool:
		return strconv.FormatBool(value), false
	case json.Number:
		return value.String(), false
	case float64:
		return strconv.FormatFloat(value, 'f', -1, 64), false
	case int:
		return strconv.Itoa(value), false
	case int64:
		return strconv.FormatInt(value, 10), false
	case []any:
		if data, err := json.MarshalIndent(value, "", "  "); err == nil {
			return string(data), false
		}
		return fmt.Sprint(value), false
	default:
		if data, err := json.MarshalIndent(value, "", "  "); err == nil {
			return string(data), false
		}
		return fmt.Sprint(value), false
	}
}
