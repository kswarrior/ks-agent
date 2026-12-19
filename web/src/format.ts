export function formatDuration(ms: number): string {
  if (!Number.isFinite(ms) || ms < 0) return ''
  if (ms < 1000) return '<1s'
  const seconds = ms / 1000
  if (seconds < 10) return `${seconds.toFixed(1)}s`
  if (seconds < 60) return `${Math.round(seconds)}s`
  const minutes = Math.floor(seconds / 60)
  const rest = Math.round(seconds % 60)
  return rest ? `${minutes}m ${rest}s` : `${minutes}m`
}

export function tokenSpeed(
  tokens: number | null | undefined,
  durationMs: number | null | undefined
): number | null {
  if (typeof tokens !== 'number' || typeof durationMs !== 'number') return null
  if (!Number.isFinite(tokens) || !Number.isFinite(durationMs) || tokens <= 0 || durationMs <= 0) {
    return null
  }
  const speed = tokens / (durationMs / 1000)
  return Number.isFinite(speed) && speed > 0 ? speed : null
}

export function formatTokenSpeedValue(speed: number): string {
  const rounded = speed < 100 ? speed.toFixed(1) : String(Math.round(speed))
  return `${rounded} tok/s`
}

export function formatTokenSpeed(
  tokens: number | null | undefined,
  durationMs: number | null | undefined
): string {
  const speed = tokenSpeed(tokens, durationMs)
  return speed === null ? '' : formatTokenSpeedValue(speed)
}
