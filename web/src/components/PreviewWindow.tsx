import { useCallback, useEffect, useRef, useState } from 'react'
import * as api from '../api'
import type { PreviewStatus, Project } from '../types'
import { SelectMenu, type SelectOption } from './SelectMenu'
import { TerminalOutput } from './TerminalOutput'

interface Geometry {
  x: number
  y: number
  width: number
  height: number
}

const STORAGE_KEY = 'preview.window'
const DEVICE_STORAGE_KEY = 'preview.device'
const MIN_WIDTH = 380
const MIN_HEIGHT = 320
const VIEWPORT_MARGIN = 8
const CUSTOM_SIZE_MIN = 240
const CUSTOM_SIZE_MAX = 4096

type DevicePreset = 'responsive' | 'desktop' | 'tablet' | 'phone' | 'custom'

const DEVICE_PRESETS: Record<Exclude<DevicePreset, 'responsive' | 'custom'>, { width: number; height: number }> = {
  desktop: { width: 1440, height: 900 },
  tablet: { width: 768, height: 1024 },
  phone: { width: 390, height: 844 }
}

const DEVICE_OPTIONS: SelectOption[] = [
  { value: 'responsive', label: 'Responsive' },
  { value: 'desktop', label: 'Desktop · 1440×900' },
  { value: 'tablet', label: 'Tablet · 768×1024' },
  { value: 'phone', label: 'Phone · 390×844' },
  { value: 'custom', label: 'Custom…' }
]

interface DeviceState {
  preset: DevicePreset
  customWidth: string
  customHeight: string
}

function defaultDevice(): DeviceState {
  return { preset: 'responsive', customWidth: '390', customHeight: '844' }
}

function parseDevice(value: unknown): DeviceState {
  if (!value || typeof value !== 'object') return defaultDevice()
  const parsed = value as Partial<DeviceState>
  const preset = DEVICE_OPTIONS.some((option) => option.value === parsed.preset)
    ? (parsed.preset as DevicePreset)
    : 'responsive'
  return {
    preset,
    customWidth: typeof parsed.customWidth === 'string' && parsed.customWidth.trim() ? parsed.customWidth : '390',
    customHeight:
      typeof parsed.customHeight === 'string' && parsed.customHeight.trim() ? parsed.customHeight : '844'
  }
}

function parseCustomSize(raw: string, fallback: number): number {
  const value = Number.parseInt(raw, 10)
  return clamp(Number.isFinite(value) ? value : fallback, CUSTOM_SIZE_MIN, CUSTOM_SIZE_MAX)
}

function clamp(value: number, min: number, max: number): number {
  return Math.min(max, Math.max(min, value))
}

function clampGeometry(geometry: Geometry): Geometry {
  const maxWidth = Math.max(MIN_WIDTH, window.innerWidth - VIEWPORT_MARGIN * 2)
  const maxHeight = Math.max(MIN_HEIGHT, window.innerHeight - VIEWPORT_MARGIN * 2)
  const width = clamp(geometry.width, MIN_WIDTH, maxWidth)
  const height = clamp(geometry.height, MIN_HEIGHT, maxHeight)
  return {
    width,
    height,
    x: clamp(geometry.x, VIEWPORT_MARGIN, Math.max(VIEWPORT_MARGIN, window.innerWidth - width - VIEWPORT_MARGIN)),
    y: clamp(geometry.y, VIEWPORT_MARGIN, Math.max(VIEWPORT_MARGIN, window.innerHeight - height - VIEWPORT_MARGIN))
  }
}

function defaultGeometry(): Geometry {
  const width = Math.min(980, Math.max(MIN_WIDTH, window.innerWidth - 48))
  const height = Math.min(680, Math.max(MIN_HEIGHT, window.innerHeight - 48))
  return clampGeometry({
    width,
    height,
    x: Math.round((window.innerWidth - width) / 2),
    y: Math.round((window.innerHeight - height) / 2)
  })
}

function parseGeometry(value: unknown): Geometry {
  if (!value || typeof value !== 'object') return defaultGeometry()
  const parsed = value as Partial<Geometry>
  if (
    typeof parsed.x !== 'number' ||
    typeof parsed.y !== 'number' ||
    typeof parsed.width !== 'number' ||
    typeof parsed.height !== 'number'
  ) {
    return defaultGeometry()
  }
  return clampGeometry(parsed as Geometry)
}

function previewHostUrl(proxyPort: number): string {
  const hostname = window.location.hostname || 'localhost'
  const host = hostname.includes(':') && !hostname.startsWith('[') ? `[${hostname}]` : hostname
  const protocol = window.location.protocol === 'https:' ? 'http:' : window.location.protocol
  return `${protocol}//${host}:${proxyPort}/`
}

function previewUrl(status: PreviewStatus): string | null {
  if (status.proxyPath) return new URL(status.proxyPath, window.location.origin).toString()
  if (status.proxyPort) return previewHostUrl(status.proxyPort)
  return null
}

const DEFAULT_PREVIEW_URL = 'http://localhost:5173/'

function errorMessage(error: unknown): string {
  return error instanceof Error ? error.message : String(error)
}

function buildElementPrompt(prompt: string, element: unknown): string {
  let serialized = '{}'
  try {
    serialized = JSON.stringify(element ?? {}, null, 2) || '{}'
  } catch {
    serialized = '{}'
  }
  if (serialized.length > 16000) serialized = `${serialized.slice(0, 15990)}\n… (truncated)`
  serialized = serialized.replace(/<\/selected_preview_element/gi, '<\\/selected_preview_element')
  return [
    'The user selected an element in the live preview and asked for a change. Use the exact element and location below to find and update the relevant source code.',
    '',
    '<selected_preview_element>',
    serialized,
    '</selected_preview_element>',
    '',
    'User request:',
    prompt
  ].join('\n')
}

export function PreviewWindow({
  project,
  chatId,
  modelId,
  streaming,
  autoStart,
  focusSeq,
  onClose,
  onSend
}: {
  project: Project
  chatId: string | null
  modelId: string
  streaming: boolean
  autoStart: boolean
  focusSeq: number
  onClose: () => void
  onSend: (content: string) => void
}) {
  const [status, setStatus] = useState<PreviewStatus | null>(null)
  const [requestError, setRequestError] = useState<string | null>(null)
  const [pollError, setPollError] = useState<string | null>(null)
  const [busy, setBusy] = useState(false)
  const [draft, setDraft] = useState('')
  const [command, setCommand] = useState('')
  const [port, setPort] = useState('')
  const [geometry, setGeometry] = useState<Geometry>(defaultGeometry)
  const [minimized, setMinimized] = useState(false)
  const [maximized, setMaximized] = useState(false)
  const [iframeKey, setIframeKey] = useState(0)
  const [showLogs, setShowLogs] = useState(false)
  const [address, setAddress] = useState('localhost:5173')
  const [customUrl, setCustomUrl] = useState<string | null>(null)
  const [addressError, setAddressError] = useState<string | null>(null)
  const [device, setDevice] = useState<DeviceState>(defaultDevice)
  const [pickMode, setPickMode] = useState(false)
  const layoutLoaded = useRef(false)
  const addressTouched = useRef(false)
  const commandTouched = useRef(false)
  const portTouched = useRef(false)
  const autoStarted = useRef(false)
  const dragState = useRef<{ pointerId: number; startX: number; startY: number; x: number; y: number } | null>(null)
  const resizeState = useRef<{ pointerId: number; startX: number; startY: number; width: number; height: number } | null>(
    null
  )
  const wasStreaming = useRef(streaming)
  const frameRef = useRef<HTMLIFrameElement | null>(null)

  const loadStatus = useCallback(async () => {
    try {
      const next = await api.getProjectPreview(project.id)
      setStatus(next)
      setPollError(null)
    } catch (error) {
      setPollError(errorMessage(error))
    }
  }, [project.id])

  useEffect(() => {
    let cancelled = false
    const tick = () => {
      if (!cancelled) void loadStatus()
    }
    tick()
    const timer = window.setInterval(tick, 1500)
    return () => {
      cancelled = true
      window.clearInterval(timer)
    }
  }, [loadStatus])

  useEffect(() => {
    if (!status) return
    if (!commandTouched.current) setCommand(status.detected.command)
    if (!portTouched.current) setPort(String(status.detected.port))
    if (
      !addressTouched.current &&
      status.port &&
      (status.status === 'running' || status.status === 'starting')
    ) {
      if (status.status === 'running' && status.proxyPath) {
        setAddress(new URL(status.proxyPath, window.location.origin).toString())
      } else {
        setAddress(`localhost:${status.port}`)
      }
    }
  }, [status])

  useEffect(() => {
    let cancelled = false
    layoutLoaded.current = false
    void api
      .getUiState()
      .then((values) => {
        if (cancelled) return
        if (values[STORAGE_KEY] !== undefined) setGeometry(parseGeometry(values[STORAGE_KEY]))
        if (values[DEVICE_STORAGE_KEY] !== undefined) setDevice(parseDevice(values[DEVICE_STORAGE_KEY]))
      })
      .catch(() => {
        // keep the default layout when the host is unavailable
      })
      .finally(() => {
        if (!cancelled) layoutLoaded.current = true
      })
    return () => {
      cancelled = true
    }
  }, [])

  useEffect(() => {
    if (!layoutLoaded.current) return
    void api.putUiState(STORAGE_KEY, geometry).catch(() => {
      // ignore host persistence failures
    })
  }, [geometry])

  useEffect(() => {
    if (!layoutLoaded.current) return
    void api.putUiState(DEVICE_STORAGE_KEY, device).catch(() => {
      // ignore host persistence failures
    })
  }, [device])

  useEffect(() => {
    const onResize = () => setGeometry((current) => clampGeometry(current))
    window.addEventListener('resize', onResize)
    return () => window.removeEventListener('resize', onResize)
  }, [])

  useEffect(() => {
    if (wasStreaming.current && !streaming && status?.status === 'running') {
      setIframeKey((key) => key + 1)
    }
    wasStreaming.current = streaming
  }, [streaming, status?.status])

  useEffect(() => {
    if (focusSeq > 0) {
      setMinimized(false)
      autoStarted.current = false
    }
  }, [focusSeq])

  const start = useCallback(
    async (override?: { command?: string; port?: number }) => {
      if (busy) return
      setBusy(true)
      setRequestError(null)
      setAddressError(null)
      try {
        const next = await api.startProjectPreview(project.id, {
          command: override?.command ?? (command.trim() || undefined),
          port: override?.port ?? (port.trim() ? Number(port) : undefined),
          cwd: status?.detected.cwd || undefined
        })
        setStatus(next)
        setCustomUrl(null)
        setIframeKey((key) => key + 1)
      } catch (error) {
        setRequestError(errorMessage(error))
      } finally {
        setBusy(false)
      }
    },
    [busy, command, port, project.id, status?.detected.cwd]
  )

  useEffect(() => {
    if (!autoStart || autoStarted.current || !status) return
    autoStarted.current = true
    if (status.status !== 'stopped' || !status.detected.command) return
    void start({ command: status.detected.command, port: status.detected.port })
  }, [autoStart, start, status])

  const stop = async () => {
    if (busy) return
    setBusy(true)
    setRequestError(null)
    setAddressError(null)
    try {
      setStatus(await api.stopProjectPreview(project.id))
      setCustomUrl(null)
    } catch (error) {
      setRequestError(errorMessage(error))
    } finally {
      setBusy(false)
    }
  }

  const navigate = (event?: React.FormEvent<HTMLFormElement>) => {
    event?.preventDefault()
    const raw = address.trim()
    if (!raw) {
      setAddressError('Enter a URL to open')
      return
    }
    let url: URL
    try {
      url = new URL(/^[a-z][a-z0-9+.-]*:\/\//i.test(raw) ? raw : `http://${raw}`)
    } catch {
      setAddressError('Enter a valid URL, for example localhost:5173')
      return
    }
    if (url.protocol !== 'http:' && url.protocol !== 'https:') {
      setAddressError('Only http and https URLs are supported')
      return
    }
    setAddressError(null)
    const localHost = url.hostname === 'localhost' || url.hostname === '127.0.0.1'
    const appPort = status?.port ?? null
    if (localHost && appPort && Number(url.port) === appPort && status?.status === 'running') {
      setCustomUrl(null)
    } else {
      setCustomUrl(url.toString())
    }
    setPickMode(false)
    setIframeKey((key) => key + 1)
  }

  const startDrag = (event: React.PointerEvent<HTMLDivElement>) => {
    if (maximized) return
    if ((event.target as HTMLElement).closest('button, input, form, .preview-address')) return
    event.preventDefault()
    dragState.current = {
      pointerId: event.pointerId,
      startX: event.clientX,
      startY: event.clientY,
      x: geometry.x,
      y: geometry.y
    }
    event.currentTarget.setPointerCapture(event.pointerId)
  }

  const moveDrag = (event: React.PointerEvent<HTMLDivElement>) => {
    const drag = dragState.current
    if (!drag || drag.pointerId !== event.pointerId) return
    const dx = event.clientX - drag.startX
    const dy = event.clientY - drag.startY
    setGeometry((current) => clampGeometry({ ...current, x: drag.x + dx, y: drag.y + dy }))
  }

  const endDrag = (event: React.PointerEvent<HTMLDivElement>) => {
    if (dragState.current?.pointerId !== event.pointerId) return
    dragState.current = null
    try {
      event.currentTarget.releasePointerCapture(event.pointerId)
    } catch {
      // capture was already released
    }
  }

  const startResize = (event: React.PointerEvent<HTMLDivElement>) => {
    if (maximized) return
    event.preventDefault()
    resizeState.current = {
      pointerId: event.pointerId,
      startX: event.clientX,
      startY: event.clientY,
      width: geometry.width,
      height: geometry.height
    }
    event.currentTarget.setPointerCapture(event.pointerId)
  }

  const moveResize = (event: React.PointerEvent<HTMLDivElement>) => {
    const resize = resizeState.current
    if (!resize || resize.pointerId !== event.pointerId) return
    const dx = event.clientX - resize.startX
    const dy = event.clientY - resize.startY
    setGeometry((current) =>
      clampGeometry({ ...current, width: resize.width + dx, height: resize.height + dy })
    )
  }

  const endResize = (event: React.PointerEvent<HTMLDivElement>) => {
    if (resizeState.current?.pointerId !== event.pointerId) return
    resizeState.current = null
    try {
      event.currentTarget.releasePointerCapture(event.pointerId)
    } catch {
      // capture was already released
    }
  }

  const liveUrl = status ? previewUrl(status) : null
  const externalUrl = liveUrl || status?.url || null
  const frameUrl = customUrl ?? (status?.status === 'running' ? liveUrl : DEFAULT_PREVIEW_URL)
  const activeSize =
    device.preset === 'responsive'
      ? null
      : device.preset === 'custom'
        ? {
            width: parseCustomSize(device.customWidth, 390),
            height: parseCustomSize(device.customHeight, 844)
          }
        : DEVICE_PRESETS[device.preset]
  const openExternal = () => {
    const target = customUrl ?? externalUrl
    if (target) window.open(target, '_blank', 'noopener,noreferrer')
  }
  const tone =
    status?.status === 'running'
      ? 'ok'
      : status?.status === 'starting'
        ? 'starting'
        : status?.status === 'error'
          ? 'error'
          : 'idle'
  const statusLabel =
    status?.status === 'running'
      ? `localhost:${status.port}`
      : status?.status === 'starting'
        ? 'Starting…'
        : status?.status === 'error'
          ? 'Needs attention'
          : 'Stopped'
  const visibleError = addressError || requestError || pollError || status?.error || null
  const canPickElement =
    status?.status === 'running' && !!status.proxyPath && !customUrl
  const canSendPrompt = !!chatId && !!modelId && !streaming
  const pickDisabled = !canPickElement || !canSendPrompt
  const pickDisabledReason = !canPickElement
    ? 'Start the preview to pick elements'
    : !chatId
      ? 'Select a chat first'
      : !modelId
        ? 'Add a model in Settings first'
        : streaming
          ? 'Wait for the current response to finish'
          : ''

  const postPickState = useCallback((active: boolean) => {
    const target = frameRef.current?.contentWindow
    if (!target) return
    try {
      target.postMessage({ type: 'ks-preview-pick', active }, '*')
    } catch {
      // the frame is not ready yet
    }
  }, [])

  useEffect(() => {
    postPickState(pickMode)
  }, [pickMode, postPickState, iframeKey, frameUrl])

  useEffect(() => {
    if (pickMode && pickDisabled) setPickMode(false)
  }, [pickMode, pickDisabled])

  useEffect(() => {
    if (!pickMode) return
    const onKeyDown = (event: KeyboardEvent) => {
      if (event.key !== 'Escape') return
      event.preventDefault()
      setPickMode(false)
    }
    window.addEventListener('keydown', onKeyDown)
    return () => window.removeEventListener('keydown', onKeyDown)
  }, [pickMode])

  useEffect(() => {
    const onMessage = (event: MessageEvent) => {
      if (!frameRef.current || event.source !== frameRef.current.contentWindow) return
      const data = event.data as { type?: unknown; prompt?: unknown; element?: unknown } | null
      if (!data || typeof data !== 'object') return
      if (data.type === 'ks-preview-pick-ready') {
        if (pickMode) postPickState(true)
        return
      }
      if (data.type === 'ks-preview-pick-cancelled') {
        setPickMode(false)
        return
      }
      if (data.type !== 'ks-preview-pick-submit') return
      const prompt = typeof data.prompt === 'string' ? data.prompt.trim().slice(0, 2000) : ''
      if (!prompt) return
      setPickMode(false)
      if (!canSendPrompt) return
      onSend(buildElementPrompt(prompt, data.element))
    }
    window.addEventListener('message', onMessage)
    return () => window.removeEventListener('message', onMessage)
  }, [canSendPrompt, onSend, pickMode, postPickState])

  const askAiToStart = () => {
    if (!chatId || !modelId || streaming) return
    onSend(
      'Start the web app for a live preview and show it in the preview window. Detect the dev command, folder and port first if needed. In Delegator mode, delegate this to a preview subagent.'
    )
  }

  const submitPrompt = (event: React.FormEvent<HTMLFormElement>) => {
    event.preventDefault()
    const content = draft.trim()
    if (!content || !chatId || !modelId || streaming) return
    setDraft('')
    onSend(content)
  }

  if (minimized) {
    return (
      <div className="preview-mini" role="dialog" aria-label="Minimized My Agent Preview">
        <span className={`preview-dot ${tone}`} aria-hidden="true" />
        <button className="preview-mini-label" onClick={() => setMinimized(false)} title="Restore preview">
          <strong>My Agent Preview</strong>
          <span>{statusLabel}</span>
        </button>
        <button
          className="preview-mini-btn"
          onClick={() => setMinimized(false)}
          title="Restore"
          aria-label="Restore preview"
        >
          □
        </button>
        <button className="preview-mini-btn close" onClick={onClose} title="Close" aria-label="Close preview">
          ×
        </button>
      </div>
    )
  }

  return (
    <section
      className={`preview-window${maximized ? ' maximized' : ''}`}
      style={
        maximized
          ? undefined
          : { left: geometry.x, top: geometry.y, width: geometry.width, height: geometry.height }
      }
      role="dialog"
      aria-label={`My Agent Preview: ${project.name}`}
    >
      <div
        className="preview-titlebar"
        onPointerDown={startDrag}
        onPointerMove={moveDrag}
        onPointerUp={endDrag}
        onPointerCancel={endDrag}
        onDoubleClick={(event) => {
          if ((event.target as HTMLElement).closest('button, input, form, .preview-address')) return
          setMaximized((value) => !value)
        }}
      >
        <div className="preview-title">
          <span className={`preview-dot ${tone}`} aria-hidden="true" />
          <span className="preview-title-name">My Agent Preview</span>
        </div>
        <form className="preview-address" onSubmit={navigate}>
          <input
            value={address}
            onChange={(event) => {
              addressTouched.current = true
              setAddress(event.target.value)
              setAddressError(null)
            }}
            placeholder="localhost:5173"
            spellCheck={false}
            aria-label="Preview address"
            title="Type a URL and press Go"
          />
          <button type="submit" className="preview-address-go" title="Open this address">
            Go
          </button>
        </form>
        <div className="preview-window-actions">
          <button
            className="preview-window-btn"
            onClick={openExternal}
            disabled={!customUrl && !externalUrl}
            title="Open in a new tab"
            aria-label="Open preview in a new tab"
          >
            ↗
          </button>
          <button
            className="preview-window-btn"
            onClick={() => {
              setPickMode(false)
              setIframeKey((key) => key + 1)
            }}
            disabled={!frameUrl}
            title="Reload preview"
            aria-label="Reload preview"
          >
            ⟳
          </button>
          <button
            className="preview-window-btn"
            onClick={() => {
              setPickMode(false)
              setMinimized(true)
            }}
            title="Minimize"
            aria-label="Minimize preview"
          >
            –
          </button>
          <button
            className="preview-window-btn"
            onClick={() => setMaximized((value) => !value)}
            title={maximized ? 'Restore window' : 'Maximize'}
            aria-label={maximized ? 'Restore window' : 'Maximize preview'}
          >
            {maximized ? '❐' : '□'}
          </button>
          <button
            className="preview-window-btn close"
            onClick={onClose}
            title="Close"
            aria-label="Close preview"
          >
            ×
          </button>
        </div>
      </div>

      <>
          <div className="preview-statusbar">
            <span className={`preview-dot ${tone}`} aria-hidden="true" />
            <span className="preview-status-label">{statusLabel}</span>
            {status?.framework && <span className="preview-badge">{status.framework}</span>}
            {status?.status === 'running' && !status.owned && <span className="preview-badge">external</span>}
            <span className="preview-status-spacer" />
            <SelectMenu
              className="preview-device-select"
              value={device.preset}
              options={DEVICE_OPTIONS}
              onChange={(value) => setDevice((current) => ({ ...current, preset: value as DevicePreset }))}
              ariaLabel="Preview screen size"
              placeholder="Screen size"
            />
            {device.preset === 'custom' && (
              <span className="preview-custom-size">
                <input
                  value={device.customWidth}
                  onChange={(event) =>
                    setDevice((current) => ({ ...current, customWidth: event.target.value }))
                  }
                  inputMode="numeric"
                  aria-label="Custom width"
                  title="Custom width in pixels"
                />
                <span aria-hidden="true">×</span>
                <input
                  value={device.customHeight}
                  onChange={(event) =>
                    setDevice((current) => ({ ...current, customHeight: event.target.value }))
                  }
                  inputMode="numeric"
                  aria-label="Custom height"
                  title="Custom height in pixels"
                />
              </span>
            )}
            <button
              type="button"
              className={`preview-link-btn preview-pick-btn${pickMode ? ' active' : ''}`}
              onClick={() => setPickMode((value) => !value)}
              disabled={pickDisabled && !pickMode}
              aria-pressed={pickMode}
              title={
                pickDisabled && !pickMode
                  ? pickDisabledReason
                  : pickMode
                    ? 'Cancel element selection'
                    : 'Pick an element in the preview to tell AI what to change'
              }
            >
              <svg className="preview-pick-icon" viewBox="0 0 16 16" width="12" height="12" aria-hidden="true">
                <circle cx="8" cy="8" r="3.25" fill="none" stroke="currentColor" strokeWidth="1.3" />
                <path
                  d="M8 1v2.6M8 12.4V15M1 8h2.6M12.4 8H15"
                  fill="none"
                  stroke="currentColor"
                  strokeWidth="1.3"
                  strokeLinecap="round"
                />
              </svg>
              {pickMode ? 'Picking…' : 'Pick element'}
            </button>
            <button className="preview-link-btn" onClick={() => setShowLogs((value) => !value)}>
              {showLogs ? 'Hide logs' : 'Logs'}
            </button>
            {status?.status === 'running' || status?.status === 'starting' ? (
              <button className="preview-link-btn danger" onClick={() => void stop()} disabled={busy}>
                {status.owned ? 'Stop' : 'Detach'}
              </button>
            ) : (
              <button
                className="preview-link-btn"
                onClick={() => void start()}
                disabled={busy || !command.trim()}
              >
                {busy ? 'Starting…' : 'Start'}
              </button>
            )}
          </div>

          {pickMode && (
            <div className="preview-pick-bar" role="status">
              <span className="preview-pick-pulse" aria-hidden="true" />
              <span className="preview-pick-text">
                Click any element in the preview, then describe what AI should change.
              </span>
              <button type="button" className="preview-pick-cancel" onClick={() => setPickMode(false)}>
                Cancel
              </button>
            </div>
          )}

          {visibleError && <div className="preview-error">{visibleError}</div>}

          <div className={`preview-view${activeSize ? ' device' : ''}`}>
            {frameUrl ? (
              activeSize ? (
                <div className="preview-device" style={{ width: activeSize.width, height: activeSize.height }}>
                  <iframe
                    key={`${frameUrl}:${iframeKey}`}
                    ref={frameRef}
                    className="preview-frame"
                    src={frameUrl}
                    title={`${project.name} app preview`}
                    allow="clipboard-read; clipboard-write; fullscreen"
                    onLoad={() => postPickState(pickMode)}
                  />
                </div>
              ) : (
                <iframe
                  key={`${frameUrl}:${iframeKey}`}
                  ref={frameRef}
                  className="preview-frame"
                  src={frameUrl}
                  title={`${project.name} app preview`}
                  allow="clipboard-read; clipboard-write; fullscreen"
                  onLoad={() => postPickState(pickMode)}
                />
              )
            ) : (
              <div className="preview-setup">
                {status?.status === 'starting' ? (
                  <div className="preview-starting">
                    <span className="preview-spinner" aria-hidden="true" />
                    <strong>Starting {status.framework || 'app'}…</strong>
                    <p>{status.command}</p>
                    <span>
                      Waiting for port {status.port}. The preview appears automatically when the server is ready.
                    </span>
                  </div>
                ) : (
                  <>
                    <div className="preview-setup-title">
                      <strong>{status?.detected.framework || 'Web app'} preview</strong>
                      <span>Folder: {status?.detected.cwd || '.'}</span>
                    </div>
                    <div className="preview-fields">
                      <label className="preview-field">
                        <span>Command</span>
                        <input
                          value={command}
                          onChange={(event) => {
                            commandTouched.current = true
                            setCommand(event.target.value)
                          }}
                          placeholder="npm run dev"
                          spellCheck={false}
                        />
                      </label>
                      <label className="preview-field preview-field-port">
                        <span>Port</span>
                        <input
                          value={port}
                          onChange={(event) => {
                            portTouched.current = true
                            setPort(event.target.value)
                          }}
                          inputMode="numeric"
                          aria-label="Preview port"
                        />
                      </label>
                    </div>
                    <div className="preview-setup-actions">
                      <button
                        className="btn primary"
                        onClick={() => void start()}
                        disabled={busy || !command.trim()}
                      >
                        {busy ? 'Starting…' : 'Start preview'}
                      </button>
                      <button
                        className="btn ghost"
                        onClick={askAiToStart}
                        disabled={!chatId || !modelId || streaming}
                        title={
                          !chatId
                            ? 'Select a chat first'
                            : !modelId
                              ? 'Add a model in Settings first'
                              : 'Send a prompt asking the AI to start the app'
                        }
                      >
                        Ask AI to start
                      </button>
                    </div>
                    {status?.detected.note && <p className="preview-note">{status.detected.note}</p>}
                  </>
                )}
              </div>
            )}
          </div>

          {showLogs && (
            <TerminalOutput
              className="preview-logs"
              text={status?.output.trim() || 'No output yet.'}
              ariaLabel="Preview logs"
            />
          )}

          <form className="preview-prompt" onSubmit={submitPrompt}>
            <div className="preview-prompt-head">
              <span>Ask AI</span>
              {streaming ? (
                <span className="preview-prompt-live">
                  <span className="preview-dot starting" aria-hidden="true" />
                  Working…
                </span>
              ) : (
                <span className="preview-prompt-hint">Changes update the preview live</span>
              )}
            </div>
            <div className="preview-prompt-row">
              <input
                value={draft}
                onChange={(event) => setDraft(event.target.value)}
                placeholder={
                  !chatId
                    ? 'Select a chat to send prompts'
                    : !modelId
                      ? 'Add a model in Settings first'
                      : 'Describe a change and watch the preview update…'
                }
                disabled={!chatId || !modelId || streaming}
                aria-label="Prompt the AI about this preview"
              />
              <button
                className="btn primary small"
                type="submit"
                disabled={!draft.trim() || !chatId || !modelId || streaming}
              >
                Send
              </button>
            </div>
          </form>
      </>

      {!maximized && (
        <div
          className="preview-resize"
          onPointerDown={startResize}
          onPointerMove={moveResize}
          onPointerUp={endResize}
          onPointerCancel={endResize}
          role="presentation"
          title="Resize preview"
        />
      )}
    </section>
  )
}
