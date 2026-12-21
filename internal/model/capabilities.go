package model

import "strings"

// InferCapabilities returns conservative capability defaults for well-known
// model families. It is only a UI/API convenience: users can override either
// flag per model, and providers remain the source of truth when a request is
// actually sent.
func InferCapabilities(modelID string) (vision bool, audio bool) {
	id := strings.ToLower(strings.TrimSpace(modelID))
	if id == "" {
		return false, false
	}
	vision = matchesAny(id,
		"gpt-4o", "chatgpt-4o", "gpt-4.1", "gpt-4.5", "gpt-4-turbo", "gpt-4-vision",
		"o1", "o3", "o4-mini",
		"claude-3", "claude-4", "claude-sonnet-4", "claude-opus-4", "claude-haiku-4",
		"gemini-1.5", "gemini-2", "gemini-3", "gemini-vision", "gemini-pro-vision", "gemini-flash", "gemini-exp",
		"qwen-vl", "qwen2-vl", "qwen2.5-vl", "qwen3-vl", "qvq",
		"pixtral", "mistral-small-3.1", "mistral-small-3.2", "mistral-medium-3",
		"llava", "bakllava", "moondream", "minicpm-v", "internvl", "cogvlm",
		"glm-4v", "glm-4.1v", "glm-4.5v", "kimi-vl", "step-1v", "step-1o", "yi-vl",
		"internlm-xcomposer", "deepseek-vl", "janus", "idefics", "smolvlm", "molmo",
		"paligemma", "fuyu", "kosmos", "granite-vision", "llama-3.2-vision", "llama-4", "llama4",
		"phi-3.5-vision", "phi-4-multimodal", "phi-4-reasoning-vision",
		"gemma-3", "gemma3",
		"multimodal", "omni",
	)
	if !vision && hasVisionToken(id) {
		vision = true
	}
	audio = matchesAny(id,
		"audio", "realtime", "omni",
		"gpt-4o-audio", "gpt-4o-mini-audio", "gpt-realtime",
		"gemini-2", "gemini-3", "gemma-3n",
		"qwen2-audio", "qwen2.5-omni", "qwen3-omni",
		"phi-4-multimodal",
	)
	return vision, audio
}

func matchesAny(id string, patterns ...string) bool {
	for _, pattern := range patterns {
		if strings.Contains(id, pattern) {
			return true
		}
	}
	return false
}

// hasVisionToken detects generic vision markers such as "-vision" or "-vl"
// without matching unrelated words like "supervision".
func hasVisionToken(id string) bool {
	for _, token := range []string{"vision", "visual", "vl", "vlm"} {
		for _, sep := range []string{"-", "_", "/", ":", ".", " "} {
			if strings.Contains(id, sep+token) || strings.Contains(id, token+sep) {
				return true
			}
		}
	}
	return strings.HasPrefix(id, "vision") || strings.HasPrefix(id, "vl-")
}
