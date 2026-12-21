// Conservative capability inference mirroring the Go backend defaults. These
// values are only starting points; users can override Vision/Audio per model
// in Settings → Providers.
const VISION_PATTERNS = [
  'gpt-4o', 'chatgpt-4o', 'gpt-4.1', 'gpt-4.5', 'gpt-4-turbo', 'gpt-4-vision',
  'o1', 'o3', 'o4-mini',
  'claude-3', 'claude-4', 'claude-sonnet-4', 'claude-opus-4', 'claude-haiku-4',
  'gemini-1.5', 'gemini-2', 'gemini-3', 'gemini-vision', 'gemini-pro-vision', 'gemini-flash', 'gemini-exp',
  'qwen-vl', 'qwen2-vl', 'qwen2.5-vl', 'qwen3-vl', 'qvq',
  'pixtral', 'mistral-small-3.1', 'mistral-small-3.2', 'mistral-medium-3',
  'llava', 'bakllava', 'moondream', 'minicpm-v', 'internvl', 'cogvlm',
  'glm-4v', 'glm-4.1v', 'glm-4.5v', 'kimi-vl', 'step-1v', 'step-1o', 'yi-vl',
  'internlm-xcomposer', 'deepseek-vl', 'janus', 'idefics', 'smolvlm', 'molmo',
  'paligemma', 'fuyu', 'kosmos', 'granite-vision', 'llama-3.2-vision', 'llama-4', 'llama4',
  'phi-3.5-vision', 'phi-4-multimodal', 'phi-4-reasoning-vision',
  'gemma-3', 'gemma3',
  'multimodal', 'omni'
]

const AUDIO_PATTERNS = [
  'audio', 'realtime', 'omni',
  'gpt-4o-audio', 'gpt-4o-mini-audio', 'gpt-realtime',
  'gemini-2', 'gemini-3', 'gemma-3n',
  'qwen2-audio', 'qwen2.5-omni', 'qwen3-omni',
  'phi-4-multimodal'
]

function hasVisionToken(id: string): boolean {
  for (const token of ['vision', 'visual', 'vl', 'vlm']) {
    for (const sep of ['-', '_', '/', ':', '.', ' ']) {
      if (id.includes(sep + token) || id.includes(token + sep)) return true
    }
  }
  return id.startsWith('vision') || id.startsWith('vl-')
}

export function inferModelCapabilities(modelId: string): { vision: boolean; audio: boolean } {
  const id = modelId.trim().toLowerCase()
  if (!id) return { vision: false, audio: false }
  const vision = VISION_PATTERNS.some((pattern) => id.includes(pattern)) || hasVisionToken(id)
  const audio = AUDIO_PATTERNS.some((pattern) => id.includes(pattern))
  return { vision, audio }
}
