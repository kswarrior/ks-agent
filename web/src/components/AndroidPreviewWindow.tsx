import { useCallback, useEffect, useRef, useState } from 'react'
import * as api from '../api'
import type { AndroidInputPayload, AndroidStatus, Project } from '../types'
import { TerminalOutput } from './TerminalOutput'

interface Geometry {
  x: number
  y: number
  width: number
  height: number
}

const STORAGE_KEY = 'android.window'
const MIN_WIDTH = 360
const MIN_HEIGHT = 420
const VIEWPORT_MARGIN = 8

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
  const width = Math.min(460, Math.max(MIN_WIDTH, window.innerWidth - 48))
  const height = Math.min(860, Math.max(MIN_HEIGHT, window.innerHeight - 48))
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

function errorMessage(error: unknown): string {
  return error instanceof Error ? error.message : String(error)
}

const KEY_MAP: Record<string, string> = {
  ArrowUp: 'up',
  ArrowDown: 'down',
  ArrowLeft: 'left',
  ArrowRight: 'right',
  Enter: 'enter',
  Backspace: 'del',
  Escape: 'escape',
  Tab: 'tab',
  ' ': 'space'
}

export function AndroidPreviewWindow({
  project,
  chatId,
  modelId,
  streaming,
  focusSeq,
  onClose,
  onSend
}: {
  project: Project
  chatId: string | null
  modelId: string
  streaming: boolean
  focusSeq: number
  onClose: () => void
  onSend: (content: string) => void
}) {
  const [status, setStatus] = useState<AndroidStatus | null>(null)
  const [requestError, setRequestError] = useState<string | null>(null)
  const [pollError, setPollError] = useState<string | null>(null)
  const [busy, setBusy] = useState(false)
  const [geometry, setGeometry] = useState<Geometry>(defaultGeometry)
  const [minimized, setMinimized] = useState(false)
  const [maximized, setMaximized] = useState(false)
  const [fullscreen, setFullscreen] = useState(false)
  const [showLogs, setShowLogs] = useState(false)
  const [screenUrl, setScreenUrl] = useState<string | null>(null)
  const [screenSize, setScreenSize] = useState<{ width: number; height: number } | null>(null)
  const [textDraft, setTextDraft] = useState('')
  const [draft, setDraft] = useState('')
  const layoutLoaded = useRef(false)
  const dragState = useRef<{ pointerId: number; startX: number; startY: number; x: number; y: number } | null>(null)
  const resizeState = useRef<{ pointerId: number; startX: number; startY: number; width: number; height: number } | null>(
    null
  )
  const touchState = useRef<{ pointerId: number; x: number; y: number; at: number } | null>(null)
  const screenUrlRef = useRef<string | null>(null)
  const frameSeq = useRef(0)
  const viewRef = useRef<HTMLDivElement | null>(null)
  const [viewSize, setViewSize] = useState<{ width: number; height: number } | null>(null)

  const loadStatus = useCallback(async () => {
    try {
      const next = await api.getProjectAndroid(project.id)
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
    const timer = window.setInterval(tick, 2000)
    return () => {
      cancelled = true
      window.clearInterval(timer)
    }
  }, [loadStatus])

  useEffect(() => {
    let cancelled = false
    void api
      .getUiState()
      .then((values) => {
        if (cancelled) return
        if (values[STORAGE_KEY] !== undefined) setGeometry(parseGeometry(values[STORAGE_KEY]))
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
    const onResize = () => setGeometry((current) => clampGeometry(current))
    window.addEventListener('resize', onResize)
    return () => window.removeEventListener('resize', onResize)
  }, [])

  useEffect(() => {
    if (focusSeq > 0) setMinimized(false)
  }, [focusSeq])

  // Poll the live device screen while the emulator is running.
  useEffect(() => {
    const token = status?.token
    if (!token || status?.status !== 'running') {
      frameSeq.current += 1
      if (screenUrlRef.current) {
        URL.revokeObjectURL(screenUrlRef.current)
        screenUrlRef.current = null
      }
      setScreenUrl(null)
      setScreenSize(null)
      return
    }
    const seq = ++frameSeq.current
    let cancelled = false
    const controller = new AbortController()
    const tick = async () => {
      try {
        const res = await fetch(api.androidFrameUrl(project.id, token), { signal: controller.signal })
        if (!res.ok) return
        const blob = await res.blob()
        if (cancelled || seq !== frameSeq.current) return
        const url = URL.createObjectURL(blob)
        const previous = screenUrlRef.current
        screenUrlRef.current = url
        setScreenUrl(url)
        if (previous) URL.revokeObjectURL(previous)
        const img = new Image()
        img.onload = () => {
          if (cancelled || seq !== frameSeq.current) return
          setScreenSize({ width: img.naturalWidth, height: img.naturalHeight })
        }
        img.src = url
      } catch {
        // transient frame errors are retried on the next tick
      }
    }
    void tick()
    const timer = window.setInterval(() => void tick(), 500)
    return () => {
      cancelled = true
      controller.abort()
      window.clearInterval(timer)
    }
  }, [project.id, status?.status, status?.token])

  useEffect(
    () => () => {
      if (screenUrlRef.current) URL.revokeObjectURL(screenUrlRef.current)
    },
    []
  )

  const runAction = useCallback(
    async (action: () => Promise<AndroidStatus>) => {
      if (busy) return
      setBusy(true)
      setRequestError(null)
      try {
        setStatus(await action())
      } catch (error) {
        setRequestError(errorMessage(error))
        void loadStatus()
      } finally {
        setBusy(false)
      }
    },
    [busy, loadStatus]
  )

  const sendInput = useCallback(
    async (input: AndroidInputPayload) => {
      const token = status?.token
      if (!token) return
      setRequestError(null)
      try {
        await api.sendAndroidInput(project.id, token, input)
        if (input.type === 'rotate') void loadStatus()
      } catch (error) {
        setRequestError(errorMessage(error))
      }
    },
    [loadStatus, project.id, status?.token]
  )

  const launch = () => void runAction(() => api.launchProjectAndroid(project.id, { reuse: true }))
  const startEmulator = () => void runAction(() => api.startProjectAndroid(project.id))
  const restart = () => void runAction(() => api.restartProjectAndroid(project.id, {}))
  const build = () => void runAction(() => api.buildProjectAndroid(project.id, {}))
  const stop = () => void runAction(() => api.stopProjectAndroid(project.id, status?.token))

  const startDrag = (event: React.PointerEvent<HTMLDivElement>) => {
    if (maximized || fullscreen) return
    if ((event.target as HTMLElement).closest('button, input, form')) return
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
    if (maximized || fullscreen) return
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

  const onScreenPointerDown = (event: React.PointerEvent<HTMLDivElement>) => {
    if (!screenInteractive) return
    event.preventDefault()
    touchState.current = { pointerId: event.pointerId, x: event.clientX, y: event.clientY, at: Date.now() }
    event.currentTarget.setPointerCapture(event.pointerId)
  }

  const onScreenPointerUp = (event: React.PointerEvent<HTMLDivElement>) => {
    const touch = touchState.current
    if (!touch || touch.pointerId !== event.pointerId || !screenInteractive) return
    touchState.current = null
    try {
      event.currentTarget.releasePointerCapture(event.pointerId)
    } catch {
      // capture was already released
    }
    const rect = event.currentTarget.getBoundingClientRect()
    const width = screenSize?.width || status?.width || 720
    const height = screenSize?.height || status?.height || 1280
    const toDevice = (clientX: number, clientY: number) => ({
      x: clamp(Math.round(((clientX - rect.left) / rect.width) * width), 0, width - 1),
      y: clamp(Math.round(((clientY - rect.top) / rect.height) * height), 0, height - 1)
    })
    const start = toDevice(touch.x, touch.y)
    const end = toDevice(event.clientX, event.clientY)
    const distance = Math.hypot(end.x - start.x, end.y - start.y)
    if (distance < 10) {
      void sendInput({ type: 'tap', x: end.x, y: end.y })
    } else {
      void sendInput({ type: 'swipe', x: start.x, y: start.y, x2: end.x, y2: end.y, durationMs: 250 })
    }
  }

  const onScreenKeyDown = (event: React.KeyboardEvent<HTMLDivElement>) => {
    if (!screenInteractive) return
    const key = KEY_MAP[event.key]
    if (!key) return
    event.preventDefault()
    void sendInput({ type: 'key', key })
  }

  const submitText = (event: React.FormEvent<HTMLFormElement>) => {
    event.preventDefault()
    const text = textDraft.trim()
    if (!text || !screenInteractive) return
    setTextDraft('')
    void sendInput({ type: 'text', text })
  }

  const submitPrompt = (event: React.FormEvent<HTMLFormElement>) => {
    event.preventDefault()
    const content = draft.trim()
    if (!content || !chatId || !modelId || streaming) return
    setDraft('')
    onSend(content)
  }

  const screenInteractive = status?.status === 'running' && !!status.token && !!screenUrl
  const deviceWidth = screenSize?.width || status?.width || 720
  const deviceHeight = screenSize?.height || status?.height || 1280

  useEffect(() => {
    if (!screenInteractive) return
    const element = viewRef.current
    if (!element) return
    const observer = new ResizeObserver((entries) => {
      const rect = entries[0]?.contentRect
      if (rect) setViewSize({ width: rect.width, height: rect.height })
    })
    observer.observe(element)
    return () => observer.disconnect()
  }, [screenInteractive])

  const fitSize = (() => {
    if (!viewSize || viewSize.width < 8 || viewSize.height < 8) return null
    const scale = Math.min(viewSize.width / deviceWidth, viewSize.height / deviceHeight)
    return {
      width: Math.max(1, Math.floor(deviceWidth * scale)),
      height: Math.max(1, Math.floor(deviceHeight * scale))
    }
  })()

  const tone =
    status?.status === 'running'
      ? 'ok'
      : status?.status === 'error'
        ? 'error'
        : status?.status === 'stopped'
          ? 'idle'
          : 'starting'
  const statusLabel =
    status?.status === 'running'
      ? status.packageName
        ? `Running · ${status.packageName}`
        : 'Emulator running'
      : status?.status === 'stopped'
        ? 'Stopped'
        : status?.stage || 'Working…'
  const visibleError = requestError || pollError || status?.error || null

  const windowClass = `preview-window android-window${maximized ? ' maximized' : ''}${fullscreen ? ' fullscreen' : ''}`
  const windowStyle =
    maximized || fullscreen
      ? undefined
      : { left: geometry.x, top: geometry.y, width: geometry.width, height: geometry.height }

  if (minimized) {
    return (
      <div className="preview-mini" role="dialog" aria-label="Minimized Android Preview">
        <span className={`preview-dot ${tone}`} aria-hidden="true" />
        <button className="preview-mini-label" onClick={() => setMinimized(false)} title="Restore Android preview">
          <strong>Android Preview</strong>
          <span>{statusLabel}</span>
        </button>
        <button
          className="preview-mini-btn"
          onClick={() => setMinimized(false)}
          title="Restore"
          aria-label="Restore Android preview"
        >
          □
        </button>
        <button
          className="preview-mini-btn close"
          onClick={onClose}
          title="Close"
          aria-label="Close Android preview"
        >
          ×
        </button>
      </div>
    )
  }

  return (
    <section className={windowClass} style={windowStyle} role="dialog" aria-label={`Android Preview: ${project.name}`}>
      <div
        className="preview-titlebar"
        onPointerDown={startDrag}
        onPointerMove={moveDrag}
        onPointerUp={endDrag}
        onPointerCancel={endDrag}
        onDoubleClick={(event) => {
          if ((event.target as HTMLElement).closest('button, input, form')) return
          setMaximized((value) => !value)
        }}
      >
        <div className="preview-title">
          <span className={`preview-dot ${tone}`} aria-hidden="true" />
          <span className="preview-title-name">Android Preview</span>
        </div>
        <div className="preview-window-actions">
          <button
            className="preview-window-btn"
            onClick={() => setFullscreen((value) => !value)}
            title={fullscreen ? 'Exit fullscreen' : 'Fullscreen'}
            aria-label={fullscreen ? 'Exit fullscreen' : 'Fullscreen'}
          >
            {fullscreen ? '🗗' : '⛶'}
          </button>
          <button
            className="preview-window-btn"
            onClick={() => {
              setMinimized(true)
              setFullscreen(false)
            }}
            title="Minimize"
            aria-label="Minimize Android preview"
          >
            –
          </button>
          <button
            className="preview-window-btn"
            onClick={() => setMaximized((value) => !value)}
            title={maximized ? 'Restore window' : 'Maximize'}
            aria-label={maximized ? 'Restore window' : 'Maximize Android preview'}
          >
            {maximized ? '❐' : '□'}
          </button>
          <button className="preview-window-btn close" onClick={onClose} title="Close" aria-label="Close Android preview">
            ×
          </button>
        </div>
      </div>

      <div className="preview-statusbar">
        <span className={`preview-dot ${tone}`} aria-hidden="true" />
        <span className="preview-status-label">{statusLabel}</span>
        {status?.packageName && <span className="preview-badge">{status.packageName}</span>}
        {status?.status === 'running' && (
          <span className="preview-badge" title={status.acceleration}>
            {status.kvm ? 'KVM' : 'TCG'}
          </span>
        )}
        <span className="preview-status-spacer" />
        <button className="preview-link-btn" onClick={() => setShowLogs((value) => !value)}>
          {showLogs ? 'Hide logs' : 'Logs'}
        </button>
        {status?.status === 'running' ||
        status?.status === 'starting' ||
        status?.status === 'building' ||
        status?.status === 'installing' ||
        status?.status === 'launching' ? (
          <button className="preview-link-btn danger" onClick={stop} disabled={busy}>
            Stop
          </button>
        ) : (
          <button
            className="preview-link-btn"
            onClick={status?.androidProject ? launch : startEmulator}
            disabled={busy}
          >
            {busy ? 'Working…' : status?.androidProject ? 'Relaunch' : 'Start emulator'}
          </button>
        )}
      </div>

      {visibleError && <div className="preview-error">{visibleError}</div>}

      <div className="android-view" ref={viewRef}>
        {screenInteractive ? (
          <div
            className="android-screen"
            style={fitSize ? { width: fitSize.width, height: fitSize.height } : undefined}
            onPointerDown={onScreenPointerDown}
            onPointerUp={onScreenPointerUp}
            onPointerCancel={() => {
              touchState.current = null
            }}
            onKeyDown={onScreenKeyDown}
            tabIndex={0}
            role="application"
            aria-label="Android device screen — click or tap to interact, swipe to scroll"
          >
            <img className="android-screen-img" src={screenUrl ?? undefined} alt="Android emulator screen" draggable={false} />
          </div>
        ) : (
          <div className="preview-setup android-setup">
            {status && status.status !== 'stopped' && status.status !== 'error' ? (
              <div className="preview-starting">
                <span className="preview-spinner" aria-hidden="true" />
                <strong>{status.stage || 'Starting Android emulator…'}</strong>
                <p>
                  {status.status === 'building'
                    ? 'Building the debug APK with Gradle. This can take a few minutes on the first run.'
                    : status.kvm
                      ? 'Booting the Android emulator with KVM acceleration.'
                      : 'Booting the Android emulator with software emulation. This can take several minutes.'}
                </p>
                {status.note && <span>{status.note}</span>}
              </div>
            ) : (
              <>
                <div className="preview-setup-title">
                  <strong>Android emulator preview</strong>
                  <span>
                    {status?.androidProject
                      ? `Android Gradle project${status.module ? ` · module ${status.module}` : ''}`
                      : 'No Android Gradle project detected — the emulator home screen will be used.'}
                  </span>
                </div>
                {status?.note && <p className="preview-note">{status.note}</p>}
                <div className="preview-setup-actions">
                  <button
                    className="btn primary"
                    onClick={status?.androidProject ? launch : startEmulator}
                    disabled={busy}
                  >
                    {busy ? 'Working…' : status?.androidProject ? 'Build & launch app' : 'Start emulator'}
                  </button>
                  {status?.androidProject && (
                    <button className="btn ghost" onClick={startEmulator} disabled={busy}>
                      Emulator only
                    </button>
                  )}
                  <button
                    className="btn ghost"
                    onClick={() => {
                      if (!chatId || !modelId || streaming) return
                      onSend(
                        status?.androidProject
                          ? 'Build and launch the Android app for this project in the Android Preview window using the android_preview tool, then verify it on the live emulator screen.'
                          : 'Start the Android emulator for this project in the Android Preview window using the android_preview tool with action "start", then verify the live emulator home screen.'
                      )
                    }}
                    disabled={!chatId || !modelId || streaming}
                  >
                    Ask AI to launch
                  </button>
                </div>
              </>
            )}
          </div>
        )}
      </div>

      {screenInteractive && (
        <div className="android-controls" aria-label="Android navigation controls">
          <button className="preview-link-btn" onClick={() => void sendInput({ type: 'back' })} title="Back">
            ◁ Back
          </button>
          <button className="preview-link-btn" onClick={() => void sendInput({ type: 'home' })} title="Home">
            ○ Home
          </button>
          <button className="preview-link-btn" onClick={() => void sendInput({ type: 'recents' })} title="Recent apps">
            □ Recents
          </button>
          <span className="preview-status-spacer" />
          <button
            className="preview-link-btn"
            onClick={() => void sendInput({ type: 'rotate' })}
            title={`Rotate display (currently ${status?.rotation ?? 0})`}
          >
            ⟳ Rotate
          </button>
          <button className="preview-link-btn" onClick={restart} disabled={busy} title="Restart the app">
            ↺ Restart
          </button>
          {status?.androidProject && (
            <button className="preview-link-btn" onClick={build} disabled={busy} title="Rebuild the debug APK">
              ⚒ Build
            </button>
          )}
        </div>
      )}

      {screenInteractive && (
        <form className="android-textrow" onSubmit={submitText}>
          <input
            value={textDraft}
            onChange={(event) => setTextDraft(event.target.value)}
            placeholder="Type text and press Enter to send it to the device…"
            aria-label="Text to type on the Android device"
            maxLength={2000}
          />
          <button className="btn primary small" type="submit" disabled={!textDraft.trim()}>
            Type
          </button>
        </form>
      )}

      {showLogs && (
        <TerminalOutput
          className="preview-logs"
          text={status?.output.trim() || 'No output yet.'}
          ariaLabel="Android preview logs"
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
            <span className="preview-prompt-hint">Ask for changes, then relaunch the app</span>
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
                  : 'Describe a change to the Android app…'
            }
            disabled={!chatId || !modelId || streaming}
            aria-label="Prompt the AI about this Android preview"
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

      {!maximized && !fullscreen && (
        <div
          className="preview-resize"
          onPointerDown={startResize}
          onPointerMove={moveResize}
          onPointerUp={endResize}
          onPointerCancel={endResize}
          role="presentation"
          title="Resize Android preview"
        />
      )}
    </section>
  )
}