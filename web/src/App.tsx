import { useCallback, useEffect, useRef, useState } from 'react'
import * as api from './api'
import * as providerStore from './providerStore'
import { AndroidPreviewWindow } from './components/AndroidPreviewWindow'
import { ChatView } from './components/ChatView'
import { ConfirmModal, Modal } from './components/Modal'
import { ExtensionsModal } from './components/ExtensionsModal'
import { PreviewWindow } from './components/PreviewWindow'
import { RightSidebar } from './components/RightSidebar'
import { SettingsModal } from './components/SettingsModal'
import { Sidebar } from './components/Sidebar'
import type {
  AgentEvent,
  AndroidStatus,
  Chat,
  ChatExtensionsState,
  ChatSummary,
  CreateProjectInput,
  DirectoryListing,
  ExtensionInfo,
  ExtensionKind,
  FailureInfo,
  LiveState,
  LiveSubagent,
  LspServerInfo,
  McpServerInfo,
  Message,
  ModelEntry,
  PreviewStatus,
  Project,
  ProjectCreateMode,
  ProviderPublic,
  Question,
  RetryStatus,
  RunModeOptions,
  RunStep,
  SkillInfo,
  SubagentRecord
} from './types'

function finishStep(step: RunStep, status: 'done' | 'error', now: number): RunStep {
  const toolStatus = status === 'done' ? 'ok' : 'error'
  return {
    ...step,
    status,
    durationMs: step.durationMs ?? Math.max(0, now - step.startedAt),
    tools: step.tools.map((tool) => (tool.status === 'running' ? { ...tool, status: toolStatus } : tool))
  }
}

function beginStep(steps: RunStep[], step: number): RunStep[] {
  if (steps.some((entry) => entry.step === step)) return steps
  const now = Date.now()
  return [
    ...steps.map((entry) => (entry.status === 'running' ? finishStep(entry, 'done', now) : entry)),
    { step, content: '', tools: [], status: 'running', startedAt: now }
  ]
}

function updateLastStep(steps: RunStep[], update: (step: RunStep) => RunStep): RunStep[] {
  if (steps.length === 0) return steps
  const next = steps.slice()
  next[next.length - 1] = update(next[next.length - 1])
  return next
}

function shouldOpenPreviewTool(name: string, argumentsText: string): boolean {
  if (name === 'open_preview') return true
  if (name !== 'preview_app') return false
  try {
    const parsed = JSON.parse(argumentsText || '{}') as { action?: unknown }
    const action = typeof parsed.action === 'string' ? parsed.action : 'start'
    return action !== 'status' && action !== 'stop'
  } catch {
    return true
  }
}

function shouldOpenAndroidTool(name: string, argumentsText: string): boolean {
  if (name !== 'android_preview') return false
  try {
    const parsed = JSON.parse(argumentsText || '{}') as { action?: unknown }
    const action = typeof parsed.action === 'string' ? parsed.action : 'auto'
    return action !== 'status' && action !== 'stop'
  } catch {
    return true
  }
}

function subagentRecordsById(records: SubagentRecord[]): Record<string, SubagentRecord> {
  const map: Record<string, SubagentRecord> = {}
  for (const record of records) {
    if (!record?.id) continue
    map[record.id] = {
      ...record,
      tools: Array.isArray(record.tools) ? record.tools : []
    }
  }
  return map
}

function readActiveSelection(value: unknown): { projectId?: string; chatId?: string } {
  if (!value || typeof value !== 'object') return {}
  const record = value as Record<string, unknown>
  return {
    projectId: typeof record.projectId === 'string' ? record.projectId : undefined,
    chatId: typeof record.chatId === 'string' ? record.chatId : undefined
  }
}

function LoginGate({ onSignedIn }: { onSignedIn: () => void }) {
  const [password, setPassword] = useState('')
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<string | null>(null)

  const submit = async () => {
    if (!password || busy) return
    setBusy(true)
    setError(null)
    try {
      await api.login(password)
      setPassword('')
      onSignedIn()
    } catch (caught) {
      setError(caught instanceof Error ? caught.message : String(caught))
    } finally {
      setBusy(false)
    }
  }

  return (
    <div className="app-shell" style={{ alignItems: 'center', justifyContent: 'center', display: 'flex', height: '100vh' }}>
      <form
        className="chat-extensions-inline"
        style={{ maxWidth: 380, width: '100%', display: 'flex', flexDirection: 'column', gap: 12 }}
        onSubmit={(event) => {
          event.preventDefault()
          void submit()
        }}
      >
        <strong>KS Agent sign-in</strong>
        <span className="muted small">Login is enabled on this server. Enter the configured password to continue.</span>
        <input
          type="password"
          value={password}
          autoFocus
          placeholder="Password"
          aria-label="Password"
          onChange={(event) => setPassword(event.target.value)}
          onKeyDown={(event) => {
            if (event.key === 'Enter') {
              event.preventDefault()
              void submit()
            }
          }}
        />
        {error && <div className="chat-extensions-error">{error}</div>}
        <button type="submit" disabled={busy || !password}>
          {busy ? 'Signing in…' : 'Sign in'}
        </button>
      </form>
    </div>
  )
}

export default function App() {
  const [authRequired, setAuthRequired] = useState(false)
  const [authChecked, setAuthChecked] = useState(false)
  const [projects, setProjects] = useState<Project[]>([])
  const [activeProjectId, setActiveProjectId] = useState<string | null>(null)
  const [chats, setChats] = useState<Chat[]>([])
  const [activeChatId, setActiveChatId] = useState<string | null>(null)
  const [messages, setMessages] = useState<Message[]>([])
  const [providers, setProviders] = useState<ProviderPublic[]>([])
  const [models, setModels] = useState<ModelEntry[]>([])
  const [extensions, setExtensions] = useState<ExtensionInfo[]>([])
  const [skills, setSkills] = useState<SkillInfo[]>([])
  const [mcpServers, setMcpServers] = useState<McpServerInfo[]>([])
  const [lspServers, setLspServers] = useState<LspServerInfo[]>([])
  const [chatExtensions, setChatExtensions] = useState<ChatExtensionsState | null>(null)
  const [chatSummary, setChatSummary] = useState<ChatSummary | null>(null)
  const [summaryBusy, setSummaryBusy] = useState(false)
  const [summaryRequestBusy, setSummaryRequestBusy] = useState(false)
  const [summaryError, setSummaryError] = useState<string | null>(null)
  const [modelId, setModelId] = useState('')
  const [browserProviderStorage, setBrowserProviderStorage] = useState(providerStore.isBrowserProviderStorage)
  const [live, setLive] = useState<LiveState | null>(null)
  const [subagentRecords, setSubagentRecords] = useState<Record<string, SubagentRecord>>({})
  const [steps, setSteps] = useState<RunStep[]>([])
  const [questions, setQuestions] = useState<Question[]>([])
  const [streaming, setStreaming] = useState(false)
  const [error, setError] = useState<string | null>(null)
  const [failure, setFailure] = useState<FailureInfo | null>(null)
  const [retryStatus, setRetryStatus] = useState<RetryStatus | null>(null)
  const [bootError, setBootError] = useState<string | null>(null)
  const [projectsLoading, setProjectsLoading] = useState(true)
  const [chatsLoading, setChatsLoading] = useState(false)
  const [messagesLoading, setMessagesLoading] = useState(false)
  const [sidebarOpen, setSidebarOpen] = useState(false)
  const [rightSidebarOpen, setRightSidebarOpen] = useState(false)
  const [previewOpen, setPreviewOpen] = useState(false)
  const [previewAutoStart, setPreviewAutoStart] = useState(false)
  const [previewFocusSeq, setPreviewFocusSeq] = useState(0)
  const [previewStatus, setPreviewStatus] = useState<PreviewStatus | null>(null)
  const [previewToolError, setPreviewToolError] = useState(false)
  const [androidOpen, setAndroidOpen] = useState(false)
  const [androidFocusSeq, setAndroidFocusSeq] = useState(0)
  const [androidStatus, setAndroidStatus] = useState<AndroidStatus | null>(null)
  const [androidToolError, setAndroidToolError] = useState(false)
  const [largeScreen, setLargeScreen] = useState(() => window.innerWidth > 860)
  useEffect(() => {
    const onResize = () => setLargeScreen(window.innerWidth > 860)
    window.addEventListener('resize', onResize)
    return () => window.removeEventListener('resize', onResize)
  }, [])

  useEffect(() => {
    let cancelled = false
    void api
      .getAuthStatus()
      .then((status) => {
        if (cancelled) return
        setAuthRequired(status.enabled && !status.authenticated)
        setAuthChecked(true)
      })
      .catch(() => {
        // Auth check unavailable: assume no login (fail open like the API,
        // which only enforces login when a password is configured).
        if (!cancelled) setAuthChecked(true)
      })
    return () => {
      cancelled = true
    }
  }, [])
  const [showCreate, setShowCreate] = useState(false)
  const [showSettings, setShowSettings] = useState(false)
  const [showExtensions, setShowExtensions] = useState(false)
  const [editChatTarget, setEditChatTarget] = useState<Chat | null>(null)
  const [deleteChatTarget, setDeleteChatTarget] = useState<Chat | null>(null)
  const [deleteProjectTarget, setDeleteProjectTarget] = useState<Project | null>(null)
  const [deleteSummaryTarget, setDeleteSummaryTarget] = useState(false)

  const activeChatIdRef = useRef<string | null>(null)
  const runModeRef = useRef<RunModeOptions | null>(null)
  const chatExtensionsSeq = useRef(0)
  const rememberRunMode = useCallback((mode: RunModeOptions) => {
    runModeRef.current = mode
  }, [])
  const subscriptionRef = useRef<{ chatId: string; controller: AbortController; cancelled: boolean } | null>(null)
  const savedSelectionRef = useRef<{ projectId?: string; chatId?: string } | null>(null)
  const uiReadyRef = useRef(false)

  useEffect(() => {
    activeChatIdRef.current = activeChatId
  }, [activeChatId])

  useEffect(() => {
    setPreviewOpen(false)
    setPreviewAutoStart(false)
    setPreviewToolError(false)
    setAndroidOpen(false)
    setAndroidToolError(false)
  }, [activeProjectId])

  useEffect(() => {
    if (!activeProjectId) {
      setPreviewStatus(null)
      setAndroidStatus(null)
      return
    }
    let cancelled = false
    const tick = async () => {
      try {
        const status = await api.getProjectPreview(activeProjectId)
        if (cancelled) return
        setPreviewStatus(status)
        if (status.status === 'running' || status.status === 'starting') setPreviewToolError(false)
      } catch {
        // keep the last known state while the server is unavailable
      }
    }
    const tickAndroid = async () => {
      try {
        const status = await api.getProjectAndroid(activeProjectId)
        if (cancelled) return
        setAndroidStatus(status)
        if (status.status === 'running' || (status.status !== 'stopped' && status.status !== 'error')) {
          setAndroidToolError(false)
        }
      } catch {
        // keep the last known state while the server is unavailable
      }
    }
    void tick()
    void tickAndroid()
    const timer = window.setInterval(tick, 2000)
    const androidTimer = window.setInterval(tickAndroid, 2000)
    return () => {
      cancelled = true
      window.clearInterval(timer)
      window.clearInterval(androidTimer)
    }
  }, [activeProjectId])

  const refreshProviders = useCallback(async () => setProviders(await providerStore.listProviders()), [])
  const refreshModels = useCallback(async () => setModels(await providerStore.listModels()), [])
  const refreshExtensions = useCallback(async () => setExtensions(await api.listExtensions()), [])
  const refreshSkills = useCallback(async () => setSkills(await api.listSkills()), [])
  const refreshMcp = useCallback(async () => setMcpServers(await api.listMcpServers()), [])
  const refreshLsp = useCallback(async () => setLspServers(await api.listLspServers()), [])
  const refreshProjectChats = useCallback(async (projectId: string) => {
    try {
      setChats(await api.listChats(projectId))
    } catch (caught) {
      setError(caught instanceof Error ? caught.message : String(caught))
    }
  }, [])
  const refreshChatExtensions = useCallback(async (chatId: string) => {
    const seq = ++chatExtensionsSeq.current
    const state = await api.listChatExtensions(chatId)
    if (seq === chatExtensionsSeq.current && activeChatIdRef.current === chatId) {
      setChatExtensions(state)
    }
  }, [])

  const handleEvent = useCallback((event: AgentEvent) => {
    const openPreview = () => {
      setPreviewAutoStart(false)
      setPreviewOpen(true)
      setPreviewFocusSeq((seq) => seq + 1)
    }
    const openAndroid = () => {
      setAndroidOpen(true)
      setAndroidFocusSeq((seq) => seq + 1)
    }
    const updateSubagent = (
      current: LiveState | null,
      id: string,
      update: (subagent: LiveSubagent) => LiveSubagent
    ): LiveState => {
      const base: LiveState =
        current ?? { content: '', reasoning: '', thinking: false, tools: [], step: 0, subagents: [] }
      return {
        ...base,
        subagents: (base.subagents ?? []).map((subagent) =>
          subagent.id === id ? update(subagent) : subagent
        )
      }
    }
    const settleRunningSubagents = (summary: string) => {
      setSubagentRecords((current) => {
        let changed = false
        const next: Record<string, SubagentRecord> = {}
        for (const [id, record] of Object.entries(current)) {
          if (record.status !== 'running') {
            next[id] = record
            continue
          }
          changed = true
          next[id] = {
            ...record,
            status: 'error',
            summary: record.summary.trim() ? record.summary : summary,
            summaryBusy: false,
            tools: record.tools.map((tool) =>
              tool.status === 'running' ? { ...tool, status: 'error' as const } : tool
            )
          }
        }
        return changed ? next : current
      })
      setLive((current) =>
        current
          ? {
              ...current,
              subagents: (current.subagents ?? []).map((subagent) =>
                subagent.status !== 'running'
                  ? subagent
                  : {
                      ...subagent,
                      status: 'error',
                      summary: subagent.summary.trim() ? subagent.summary : summary,
                      summaryBusy: false,
                      tools: subagent.tools.map((tool) =>
                        tool.status === 'running' ? { ...tool, status: 'error' as const } : tool
                      )
                    }
              )
            }
          : current
      )
    }

    if (event.type === 'subagent_start') {
      setLive((current) => {
        const base: LiveState =
          current ?? { content: '', reasoning: '', thinking: false, tools: [], step: 0, subagents: [] }
        const next: LiveSubagent = {
          id: event.id,
          role: event.role,
          task: event.task,
          modelId: event.modelId,
          status: 'running',
          content: '',
          summary: '',
          tools: [],
          step: 0,
          maxSteps: 0
        }
        return {
          ...base,
          subagents: [...(base.subagents ?? []).filter((subagent) => subagent.id !== event.id), next]
        }
      })
      setSubagentRecords((current) => ({
        ...current,
        [event.id]: {
          id: event.id,
          parentCallId: event.parentCallId ?? '',
          role: event.role,
          task: event.task,
          modelId: event.modelId,
          status: 'running',
          content: '',
          summary: '',
          steps: 0,
          maxSteps: 0,
          tools: []
        }
      }))
    } else if (event.type === 'subagent_step') {
      setLive((current) =>
        updateSubagent(current, event.id, (subagent) => ({
          ...subagent,
          content: '',
          step: event.step,
          maxSteps: event.maxSteps
        }))
      )
      setSubagentRecords((current) => {
        const record = current[event.id]
        if (!record) return current
        return {
          ...current,
          [event.id]: { ...record, steps: event.step, maxSteps: event.maxSteps, content: '' }
        }
      })
    } else if (event.type === 'subagent_token') {
      setLive((current) =>
        updateSubagent(current, event.id, (subagent) => ({
          ...subagent,
          content: subagent.content + event.text
        }))
      )
      setSubagentRecords((current) => {
        const record = current[event.id]
        if (!record) return current
        return { ...current, [event.id]: { ...record, content: record.content + event.text } }
      })
    } else if (event.type === 'subagent_tool_start') {
      if (shouldOpenPreviewTool(event.call.name, event.call.arguments)) openPreview()
      if (shouldOpenAndroidTool(event.call.name, event.call.arguments)) openAndroid()
      setLive((current) =>
        updateSubagent(current, event.id, (subagent) => {
          if (subagent.tools.some((tool) => tool.id === event.call.id)) return subagent
          return {
            ...subagent,
            tools: [
              ...subagent.tools,
              {
                id: event.call.id,
                name: event.call.name,
                arguments: event.call.arguments,
                status: 'running'
              }
            ]
          }
        })
      )
      setSubagentRecords((current) => {
        const record = current[event.id]
        if (!record || record.tools.some((tool) => tool.id === event.call.id)) return current
        return {
          ...current,
          [event.id]: {
            ...record,
            tools: [
              ...record.tools,
              {
                id: event.call.id,
                name: event.call.name,
                arguments: event.call.arguments,
                status: 'running' as const
              }
            ]
          }
        }
      })
    } else if (event.type === 'subagent_tool_end') {
      if (event.call.name === 'open_preview' || event.call.name === 'preview_app') {
        setPreviewToolError(!event.result.ok)
        if (event.result.ok && shouldOpenPreviewTool(event.call.name, event.call.arguments)) {
          openPreview()
        }
      }
      if (event.call.name === 'android_preview') {
        setAndroidToolError(!event.result.ok)
        if (event.result.ok && shouldOpenAndroidTool(event.call.name, event.call.arguments)) {
          openAndroid()
        }
      }
      setLive((current) =>
        updateSubagent(current, event.id, (subagent) => ({
          ...subagent,
          tools: subagent.tools.map((tool) =>
            tool.id === event.call.id
              ? {
                  ...tool,
                  status: event.result.ok ? 'ok' : 'error',
                  output: event.result.output,
                  durationMs: event.durationMs
                }
              : tool
          )
        }))
      )
      setSubagentRecords((current) => {
        const record = current[event.id]
        if (!record) return current
        return {
          ...current,
          [event.id]: {
            ...record,
            tools: record.tools.map((tool) =>
              tool.id === event.call.id
                ? {
                    ...tool,
                    status: event.result.ok ? ('ok' as const) : ('error' as const),
                    output: event.result.output,
                    durationMs: event.durationMs
                  }
                : tool
            )
          }
        }
      })
    } else if (event.type === 'subagent_context') {
      setLive((current) =>
        current
          ? updateSubagent(current, event.id, (subagent) => ({
              ...subagent,
              contextTokens: event.contextTokens,
              contextWindow: event.contextWindow
            }))
          : current
      )
      setSubagentRecords((current) => {
        const record = current[event.id]
        if (!record) return current
        return {
          ...current,
          [event.id]: {
            ...record,
            contextTokens: event.contextTokens,
            contextWindow: event.contextWindow
          }
        }
      })
    } else if (event.type === 'subagent_summary_start') {
      setLive((current) =>
        current
          ? updateSubagent(current, event.id, (subagent) => ({
              ...subagent,
              summaryBusy: true,
              summaryError: null,
              contextTokens: event.estimatedTokens,
              contextWindow: event.contextWindow
            }))
          : current
      )
      setSubagentRecords((current) => {
        const record = current[event.id]
        if (!record) return current
        return {
          ...current,
          [event.id]: {
            ...record,
            summaryBusy: true,
            summaryError: null,
            contextTokens: event.estimatedTokens,
            contextWindow: event.contextWindow
          }
        }
      })
    } else if (event.type === 'subagent_summary') {
      setLive((current) =>
        current
          ? updateSubagent(current, event.id, (subagent) => ({
              ...subagent,
              summaryBusy: false,
              summaryError: null,
              contextSummary: event.summary
            }))
          : current
      )
      setSubagentRecords((current) => {
        const record = current[event.id]
        if (!record) return current
        return {
          ...current,
          [event.id]: {
            ...record,
            summaryBusy: false,
            summaryError: null,
            contextSummary: event.summary
          }
        }
      })
    } else if (event.type === 'subagent_summary_error') {
      setLive((current) =>
        current
          ? updateSubagent(current, event.id, (subagent) => ({
              ...subagent,
              summaryBusy: false,
              summaryError: event.message
            }))
          : current
      )
      setSubagentRecords((current) => {
        const record = current[event.id]
        if (!record) return current
        return {
          ...current,
          [event.id]: { ...record, summaryBusy: false, summaryError: event.message }
        }
      })
    } else if (event.type === 'subagent_done') {
      setLive((current) =>
        updateSubagent(current, event.id, (subagent) => ({
          ...subagent,
          status: event.ok ? 'done' : 'error',
          summary: event.summary,
          step: event.steps,
          summaryBusy: false,
          tools: subagent.tools.map((tool) =>
            tool.status === 'running'
              ? { ...tool, status: event.ok ? 'ok' : 'error' }
              : tool
          )
        }))
      )
      setSubagentRecords((current) => {
        const record = current[event.id]
        if (!record) return current
        return {
          ...current,
          [event.id]: {
            ...record,
            status: event.ok ? 'done' : 'error',
            summary: event.summary,
            steps: event.steps,
            durationMs: event.durationMs,
            summaryBusy: false,
            tools: record.tools.map((tool) =>
              tool.status === 'running'
                ? { ...tool, status: event.ok ? ('ok' as const) : ('error' as const) }
                : tool
            )
          }
        }
      })
    } else if (event.type === 'assistant_start') {
      setLive((current) =>
        current
          ? { ...current, content: '', reasoning: '', thinking: false, tools: [], step: event.step }
          : { content: '', reasoning: '', thinking: false, tools: [], step: event.step }
      )
      setSteps((current) => beginStep(current, event.step))
    } else if (event.type === 'step') {
      setLive((current) =>
        current
          ? { ...current, step: event.step }
          : { content: '', reasoning: '', thinking: false, tools: [], step: event.step }
      )
      setSteps((current) => beginStep(current, event.step))
    } else if (event.type === 'retry') {
      setFailure(null)
      setError(null)
      setRetryStatus({
        attempt: event.attempt,
        maxAttempts: event.maxAttempts,
        delayMs: event.delayMs,
        nextAt: event.nextAt,
        unlimited: event.unlimited,
        message: event.message,
        status: event.status,
        code: event.code,
        title: event.title,
        details: event.details,
        retryAfterMs: event.retryAfterMs,
        attempts: event.attempts,
        retryable: event.retryable
      })
    } else if (event.type === 'summary_start') {
      setSummaryBusy(true)
      setSummaryError(null)
    } else if (event.type === 'summary') {
      setSummaryBusy(false)
      setSummaryError(null)
      setChatSummary(event.summary)
    } else if (event.type === 'summary_error') {
      setSummaryBusy(false)
      setSummaryError(event.message)
    } else if (event.type === 'question') {
      setQuestions((current) => {
        const idx = current.findIndex((q) => q.id === event.question.id)
        if (idx >= 0) {
          const next = current.slice()
          next[idx] = event.question
          return next
        }
        return [...current, event.question]
      })
    } else if (event.type === 'token') {
      setRetryStatus(null)
      setLive((current) =>
        current
          ? { ...current, content: current.content + event.text, thinking: false }
          : { content: event.text, reasoning: '', thinking: false, tools: [], step: 0 }
      )
      setSteps((current) =>
        updateLastStep(current, (step) => ({ ...step, content: step.content + event.text }))
      )
    } else if (event.type === 'reasoning') {
      setRetryStatus(null)
      setLive((current) =>
        current
          ? { ...current, reasoning: current.reasoning + event.text, thinking: true }
          : { content: '', reasoning: event.text, thinking: true, tools: [], step: 0 }
      )
    } else if (event.type === 'tool_start') {
      setRetryStatus(null)
      setLive((current) => (current ? { ...current, thinking: false } : current))
      if (shouldOpenPreviewTool(event.call.name, event.call.arguments)) openPreview()
      if (shouldOpenAndroidTool(event.call.name, event.call.arguments)) openAndroid()
      if (
        event.call.name !== 'update_plan' &&
        event.call.name !== 'set_task_report' &&
        event.call.name !== 'ask_question'
      ) {
        setLive((current) => {
          const tool = {
            id: event.call.id,
            name: event.call.name,
            arguments: event.call.arguments,
            status: 'running' as const
          }
          return current
            ? { ...current, thinking: false, tools: [...current.tools, tool] }
            : { content: '', reasoning: '', thinking: false, tools: [tool], step: 0 }
        })
        setSteps((current) =>
          updateLastStep(current, (step) => ({
            ...step,
            tools: [
              ...step.tools,
              {
                id: event.call.id,
                name: event.call.name,
                arguments: event.call.arguments,
                status: 'running'
              }
            ]
          }))
        )
      }
    } else if (event.type === 'tool_end') {
      if (
        event.call.name !== 'update_plan' &&
        event.call.name !== 'set_task_report' &&
        event.call.name !== 'ask_question'
      ) {
        setLive((current) =>
          current
            ? {
                ...current,
                tools: current.tools.map((tool) =>
                  tool.id === event.call.id
                    ? {
                        ...tool,
                        status: event.result.ok ? 'ok' : 'error',
                        output: event.result.output,
                        durationMs: event.durationMs
                      }
                    : tool
                )
              }
            : current
        )
        setSteps((current) =>
          updateLastStep(current, (step) => ({
            ...step,
            tools: step.tools.map((tool) =>
              tool.id === event.call.id
                ? {
                    ...tool,
                    status: event.result.ok ? 'ok' : 'error',
                    durationMs: event.durationMs
                  }
                : tool
            )
          }))
        )
      }

      if (event.call.name === 'open_preview' || event.call.name === 'preview_app') {
        setPreviewToolError(!event.result.ok)
        if (event.result.ok && shouldOpenPreviewTool(event.call.name, event.call.arguments)) {
          openPreview()
        }
      }

      if (event.call.name === 'android_preview') {
        setAndroidToolError(!event.result.ok)
        if (event.result.ok && shouldOpenAndroidTool(event.call.name, event.call.arguments)) {
          openAndroid()
        }
      }

      const chatId = activeChatIdRef.current
      if (chatId) {
        void api
          .listMessages(chatId)
          .then((list) => {
            if (activeChatIdRef.current !== chatId) return
            setMessages(list)
            setLive((current) =>
              current
                ? { ...current, content: '', reasoning: '', thinking: false, tools: [] }
                : current
            )
          })
          .catch(() => {
            // live tool cards remain visible until the next refresh
          })
      }
    } else if (event.type === 'error') {
      setRetryStatus(null)
      setSummaryBusy(false)
      setError(event.error)
      setLive((current) => (current ? { ...current, thinking: false } : current))
      setFailure({
        message: event.message || event.error,
        status: event.status,
        code: event.code,
        title: event.title,
        details: event.details,
        retryAfterMs: event.retryAfterMs,
        attempts: event.attempts,
        retryable: event.retryable
      })
      setSteps((current) => {
        const now = Date.now()
        return current.map((step) => (step.status === 'running' ? finishStep(step, 'error', now) : step))
      })
      settleRunningSubagents('Subagent failed')
    } else if (event.type === 'done') {
      setRetryStatus(null)
      setSummaryBusy(false)
      setFailure(null)
      setLive((current) => (current ? { ...current, thinking: false } : current))
      setSteps((current) => {
        const now = Date.now()
        return current.map((step) => (step.status === 'running' ? finishStep(step, 'done', now) : step))
      })
      settleRunningSubagents(event.aborted ? 'Cancelled' : 'Subagent did not finish')
      if (event.aborted) setError('Stopped by user.')
    }
  }, [])

  const detachRun = useCallback(() => {
    const current = subscriptionRef.current
    if (!current) return
    current.cancelled = true
    current.controller.abort()
    subscriptionRef.current = null
  }, [])

  const attachRun = useCallback(
    async (chatId: string, preserveLive = false) => {
      detachRun()
      const controller = new AbortController()
      const subscription = { chatId, controller, cancelled: false }
      subscriptionRef.current = subscription
      if (!preserveLive) {
        setLive(null)
        setSubagentRecords({})
        setSteps([])
        setStreaming(false)
        setChatSummary(null)
        setSummaryBusy(false)
        setSummaryRequestBusy(false)
        setSummaryError(null)
      }
      setError(null)
      setFailure(null)
      setRetryStatus(null)

      try {
        const [list, savedSummary, savedQuestions, savedSubagents] = await Promise.all([
          api.listMessages(chatId),
          api.getChatSummary(chatId).catch(() => null),
          api.listQuestions(chatId).catch(() => []),
          api.listSubagentRecords(chatId).catch(() => [])
        ])
        if (subscription.cancelled) return
        setMessages(list)
        setChatSummary(savedSummary)
        setQuestions(savedQuestions)
        const persistedSubagents = subagentRecordsById(savedSubagents)
        if (preserveLive) {
          setSubagentRecords((current) => ({ ...persistedSubagents, ...current }))
        } else {
          setSubagentRecords(persistedSubagents)
        }
        setMessagesLoading(false)
        let active = true
        try {
          active = (await api.getChatRun(chatId)).active
        } catch {
          active = true
        }
        if (subscription.cancelled) return
        if (!active && !preserveLive) return
        setStreaming(true)
        if (!preserveLive)
          setLive({ content: '', reasoning: '', thinking: false, tools: [], step: 0, subagents: [] })
        else
          setLive(
            (current) =>
              current ?? { content: '', reasoning: '', thinking: false, tools: [], step: 0, subagents: [] }
          )
        const onEvent = (event: AgentEvent) => {
          if (!subscription.cancelled) handleEvent(event)
        }
        let finished = false
        for (let attempt = 0; attempt < 8 && !finished; attempt++) {
          if (subscription.cancelled || controller.signal.aborted) return
          const status = await api.pollChatEvents(chatId, onEvent, controller.signal)
          if (status === 'active') finished = true
          else await new Promise((resolve) => setTimeout(resolve, 250))
        }
      } catch (caught) {
        if (!subscription.cancelled && !controller.signal.aborted) {
          setError(caught instanceof Error ? caught.message : String(caught))
        }
      } finally {
        if (!subscription.cancelled && subscriptionRef.current === subscription) {
          setStreaming(false)
          setLive(null)
          setSummaryBusy(false)
          setMessagesLoading(false)
          try {
            const [list, savedSummary, savedSubagents] = await Promise.all([
              api.listMessages(chatId),
              api.getChatSummary(chatId).catch(() => null),
              api.listSubagentRecords(chatId).catch(() => [])
            ])
            if (!subscription.cancelled && activeChatIdRef.current === chatId) {
              setMessages(list)
              setChatSummary(savedSummary)
              setSubagentRecords((current) => ({
                ...current,
                ...subagentRecordsById(savedSubagents)
              }))
            }
          } catch {
            // the final state can be reloaded manually
          }
        }
        if (subscriptionRef.current === subscription) subscriptionRef.current = null
      }
    },
    [detachRun, handleEvent]
  )

  useEffect(() => {
    let cancelled = false
    void (async () => {
      try {
        const [projectList, providerList, modelList, extensionList, skillList, mcpList, lspList, uiValues] =
          await Promise.all([
            api.listProjects(),
            providerStore.listProviders(),
            providerStore.listModels(),
            api.listExtensions(),
            api.listSkills(),
            api.listMcpServers(),
            api.listLspServers(),
            api.getUiState().catch(() => ({} as Record<string, unknown>))
          ])
        if (cancelled) return
        setProjects(projectList)
        setProviders(providerList)
        setModels(modelList)
        setExtensions(extensionList)
        setSkills(skillList)
        setMcpServers(mcpList)
        setLspServers(lspList)
        savedSelectionRef.current = readActiveSelection(uiValues['active'])
        setActiveProjectId((current) => {
          if (current) return current
          const savedProject = savedSelectionRef.current?.projectId
          if (savedProject && projectList.some((project) => project.id === savedProject)) return savedProject
          return projectList[0]?.id ?? null
        })
        uiReadyRef.current = true
      } catch (caught) {
        if (!cancelled) setBootError(caught instanceof Error ? caught.message : String(caught))
      } finally {
        if (!cancelled) setProjectsLoading(false)
      }
    })()
    return () => {
      cancelled = true
    }
  }, [])

  useEffect(() => {
    if (!activeProjectId) {
      setChats([])
      setActiveChatId(null)
      setChatsLoading(false)
      return
    }
    let cancelled = false
    setChatsLoading(true)
    void api
      .listChats(activeProjectId)
      .then((list) => {
        if (cancelled) return
        setChats(list)
        const saved = savedSelectionRef.current
        savedSelectionRef.current = null
        setActiveChatId((current) => {
          if (current && list.some((chat) => chat.id === current)) return current
          if (saved?.projectId === activeProjectId && saved.chatId && list.some((chat) => chat.id === saved.chatId)) {
            return saved.chatId
          }
          return list[0]?.id ?? null
        })
      })
      .catch((caught) => {
        if (!cancelled) setError(caught instanceof Error ? caught.message : String(caught))
      })
      .finally(() => {
        if (!cancelled) setChatsLoading(false)
      })
    return () => {
      cancelled = true
    }
  }, [activeProjectId])

  useEffect(() => {
    if (!uiReadyRef.current || !activeProjectId) return
    const timer = window.setTimeout(() => {
      void api
        .putUiState('active', { projectId: activeProjectId, chatId: activeChatId })
        .catch(() => {
          // ignore host persistence failures
        })
    }, 400)
    return () => window.clearTimeout(timer)
  }, [activeProjectId, activeChatId])

  useEffect(() => {
    if (!activeChatId) {
      detachRun()
      setMessages([])
      setLive(null)
      setSubagentRecords({})
      setSteps([])
      setQuestions([])
      setStreaming(false)
      setMessagesLoading(false)
      setError(null)
      setFailure(null)
      setRetryStatus(null)
      setChatSummary(null)
      setSummaryBusy(false)
      setSummaryRequestBusy(false)
      setSummaryError(null)
      return
    }
    setMessagesLoading(true)
    void attachRun(activeChatId)
    return () => {
      detachRun()
    }
  }, [activeChatId, attachRun, detachRun])

  useEffect(() => {
    if (!activeChatId) {
      chatExtensionsSeq.current++
      setChatExtensions(null)
      return
    }
    setChatExtensions(null)
    void refreshChatExtensions(activeChatId).catch(() => {
      if (activeChatIdRef.current === activeChatId) setChatExtensions(null)
    })
    return () => {
      chatExtensionsSeq.current++
    }
  }, [activeChatId, refreshChatExtensions])

  useEffect(() => {
    const chat = chats.find((entry) => entry.id === activeChatId)
    const preferred =
      chat?.modelId && models.some((model) => model.id === chat.modelId) ? chat.modelId : models[0]?.id ?? ''
    setModelId(preferred)
  }, [activeChatId, chats, models])

  const activeProject = projects.find((project) => project.id === activeProjectId) ?? null
  const activeChat = chats.find((chat) => chat.id === activeChatId) ?? null
  const previewTone =
    previewStatus?.status === 'running'
      ? 'ok'
      : previewStatus?.status === 'starting'
        ? 'starting'
        : previewStatus?.status === 'error' || previewToolError
          ? 'error'
          : 'idle'
  const androidTone =
    androidStatus?.status === 'running'
      ? 'ok'
      : androidStatus?.status === 'stopped'
        ? 'idle'
        : androidStatus?.status === 'error' || androidToolError
          ? 'error'
          : 'starting'

  const selectProject = (project: Project) => {
    setActiveProjectId(project.id)
    setSidebarOpen(false)
  }

  const selectChat = (chat: Chat) => {
    setActiveChatId(chat.id)
    setSidebarOpen(false)
  }

  const createProject = async (input: CreateProjectInput) => {
    const project = await api.createProject({
      ...input,
      path: input.path?.trim() || undefined,
      sourcePath: input.sourcePath?.trim() || undefined
    })
    setProjects((current) => [...current, project])
    setActiveProjectId(project.id)
    setShowCreate(false)
  }

  const createChat = async () => {
    if (!activeProjectId) return
    try {
      const chat = await api.createChat(activeProjectId, {
        modelId: modelId || null,
        clientModel: browserProviderStorage
      })
      setChats((current) => [chat, ...current])
      setActiveChatId(chat.id)
      setMessages([])
      setSidebarOpen(false)
    } catch (caught) {
      setError(caught instanceof Error ? caught.message : String(caught))
    }
  }

  const saveChatDetails = async (chat: Chat, fields: { title: string; modelId: string | null }) => {
    const updated = await api.updateChat(chat.id, { ...fields, clientModel: browserProviderStorage })
    setChats((current) => current.map((entry) => (entry.id === updated.id ? updated : entry)))
    if (activeChatIdRef.current === updated.id) {
      setModelId(updated.modelId ?? '')
    }
  }

  const removeChat = async (chat: Chat) => {
    try {
      await api.deleteChat(chat.id)
      const remaining = await api.listChats(chat.projectId)
      setChats(remaining)
      if (activeChatId === chat.id) setActiveChatId(remaining[0]?.id ?? null)
    } catch (caught) {
      setError(caught instanceof Error ? caught.message : String(caught))
    }
  }

  const removeProject = async (project: Project) => {
    try {
      await api.deleteProject(project.id)
      const remaining = projects.filter((entry) => entry.id !== project.id)
      setProjects(remaining)
      if (activeProjectId === project.id) setActiveProjectId(remaining[0]?.id ?? null)
    } catch (caught) {
      setError(caught instanceof Error ? caught.message : String(caught))
    }
  }

  const send = async (content: string, requestedRunMode?: RunModeOptions) => {
    if (!activeChat || !modelId || streaming) return
    const runMode = requestedRunMode ?? runModeRef.current ?? undefined
    let overrides: api.BrowserRunOverrides | null = null
    let subagentModels: Record<string, api.SubagentModelPayload> | null = null
    let runModelId = modelId
    try {
      const effectiveSingle = runMode?.mode === 'single'
      if (effectiveSingle && runMode) {
        const single = runMode.singleAgentModelId?.trim()
        if (single && models.some((model) => model.id === single)) runModelId = single
      }
      overrides = providerStore.browserRunConfig(runModelId)
      const usesSubagents = runMode?.mode === 'multi'
      if (usesSubagents && runMode.subagentModels) {
        const payload: Record<string, api.SubagentModelPayload> = {}
        const known = new Set(models.map((model) => model.id))
        for (const role of ['explore', 'execute', 'debug', 'test', 'preview'] as const) {
          const assigned = runMode.subagentModels[role]?.trim()
          if (!assigned || !known.has(assigned)) continue
          const config =
            assigned === modelId ? overrides : providerStore.browserRunConfig(assigned)
          payload[role] = config
            ? { modelId: assigned, provider: config.provider, model: config.model }
            : { modelId: assigned }
        }
        if (Object.keys(payload).length > 0) subagentModels = payload
      }
    } catch (caught) {
      setError(caught instanceof Error ? caught.message : String(caught))
      return
    }
    const chatId = activeChat.id
    const projectId = activeChat.projectId
    detachRun()
    setError(null)
    setFailure(null)
    setRetryStatus(null)
    setSummaryBusy(false)
    setSummaryError(null)
    setLive({ content: '', reasoning: '', thinking: false, tools: [], step: 0, subagents: [] })
    setSteps([])
    setStreaming(true)

    const optimistic: Message = {
      id: `local-${Date.now()}`,
      chatId,
      role: 'user',
      content,
      reasoning: '',
      toolCalls: null,
      toolCallId: null,
      modelId: null,
      durationMs: null,
      completionTokens: null,
      generationMs: null,
      createdAt: Date.now()
    }
    setMessages((current) => [...current, optimistic])

    try {
      const started = await api.startChatRun(
        chatId,
        content,
        runModelId,
        overrides,
        runMode,
        subagentModels
      )
      const title = started.title
      if (title) {
        setChats((current) => current.map((entry) => (entry.id === chatId ? { ...entry, title } : entry)))
      }
    } catch (caught) {
      if (activeChatIdRef.current === chatId) {
        setError(caught instanceof Error ? caught.message : String(caught))
        setStreaming(false)
        setLive(null)
        try {
          setMessages(await api.listMessages(chatId))
        } catch {
          // the final state can be reloaded manually
        }
      }
      return
    }

    if (activeChatIdRef.current !== chatId) return
    await attachRun(chatId, true)

    if (activeChatIdRef.current === chatId) {
      try {
        setChats(await api.listChats(projectId))
      } catch {
        // the chat list can be reloaded manually
      }
    }
  }

  const stop = async () => {
    if (!activeChatId) return
    try {
      await api.stopChat(activeChatId)
    } catch (caught) {
      setError(caught instanceof Error ? caught.message : String(caught))
    }
  }

  const answerQuestion = async (questionId: string, answer: string) => {
    if (!activeChatId) return
    const updated = await api.answerQuestion(activeChatId, questionId, answer)
    setQuestions((current) => current.map((q) => (q.id === updated.id ? updated : q)))
  }

  const toggleChatExtension = async (kind: ExtensionKind, name: string, enabled: boolean) => {
    const chatId = activeChatId
    if (!chatId) return
    try {
      await api.setChatExtension(chatId, { kind, name, enabled })
      if (activeChatIdRef.current !== chatId) return
      await refreshChatExtensions(chatId)
    } catch (caught) {
      if (activeChatIdRef.current === chatId) {
        setError(caught instanceof Error ? caught.message : String(caught))
      }
      throw caught
    }
  }

  const saveSummary = async (text: string) => {
    const chatId = activeChatId
    if (!chatId) throw new Error('Select a chat first')
    const saved = await api.saveChatSummary(chatId, text)
    if (activeChatIdRef.current === chatId) {
      setChatSummary(saved)
      setSummaryError(null)
    }
  }

  const generateSummary = async (options?: { stopRun?: boolean }) => {
    const chatId = activeChatId
    if (!chatId) {
      const message = 'Select a chat first'
      setSummaryError(message)
      throw new Error(message)
    }
    if (!modelId) {
      const message = 'Select a model before generating a summary'
      setSummaryError(message)
      throw new Error(message)
    }
    let overrides: api.BrowserRunOverrides | null = null
    try {
      overrides = providerStore.browserRunConfig(modelId)
    } catch (caught) {
      const message = caught instanceof Error ? caught.message : String(caught)
      setSummaryError(message)
      throw new Error(message)
    }
    if (activeChatIdRef.current !== chatId) return
    setSummaryRequestBusy(true)
    setSummaryError(null)
    try {
      if (options?.stopRun) {
        const status = await api.getChatRun(chatId).catch(() => ({ active: false }))
        if (status.active) {
          await api.stopChat(chatId).catch(() => undefined)
          const deadline = Date.now() + 15000
          while (Date.now() < deadline) {
            const run = await api.getChatRun(chatId).catch(() => ({ active: false }))
            if (!run.active) break
            await new Promise((resolve) => setTimeout(resolve, 150))
          }
        }
      }
      const saved = await api.generateChatSummary(chatId, modelId, overrides)
      if (activeChatIdRef.current === chatId) {
        setChatSummary(saved)
        setSummaryError(null)
      }
    } catch (caught) {
      const message = caught instanceof Error ? caught.message : String(caught)
      if (activeChatIdRef.current === chatId) setSummaryError(message)
      throw caught instanceof Error ? caught : new Error(message)
    } finally {
      if (activeChatIdRef.current === chatId) setSummaryRequestBusy(false)
    }
  }

  const deletePrompt = async (messageId: string) => {
    const chatId = activeChatId
    if (!chatId) throw new Error('Select a chat first')
    await api.deletePrompt(chatId, messageId)
    if (activeChatIdRef.current !== chatId) return
    setMessages(await api.listMessages(chatId))
    setChatSummary(null)
    setSummaryBusy(false)
    setSummaryRequestBusy(false)
    setSummaryError(null)
  }

  const removeSummary = async () => {
    const chatId = activeChatId
    if (!chatId) return
    try {
      await api.deleteChatSummary(chatId)
      if (activeChatIdRef.current === chatId) {
        setChatSummary(null)
        setSummaryBusy(false)
        setSummaryRequestBusy(false)
        setSummaryError(null)
      }
    } catch (caught) {
      setError(caught instanceof Error ? caught.message : String(caught))
    }
  }

  const refreshSettings = async () => {
    await Promise.all([refreshProviders(), refreshModels()])
  }

  const changeBrowserProviderStorage = async (enabled: boolean) => {
    await providerStore.setBrowserProviderStorage(enabled, { providers, models })
    setBrowserProviderStorage(enabled)
    await refreshSettings()
  }

  if (!authChecked) {
    return <div className="app-shell" style={{ alignItems: 'center', justifyContent: 'center', display: 'flex', height: '100vh' }} />
  }
  if (authRequired) {
    return <LoginGate onSignedIn={() => setAuthRequired(false)} />
  }

  return (
    <div className="app-shell">
      <Sidebar
        projects={projects}
        activeProjectId={activeProjectId}
        chats={chats}
        activeChatId={activeChatId}
        projectsLoading={projectsLoading}
        chatsLoading={chatsLoading}
        open={sidebarOpen}
        onClose={() => setSidebarOpen(false)}
        onSelectProject={selectProject}
        onCreateProject={() => setShowCreate(true)}
        onDeleteProject={setDeleteProjectTarget}
        onSelectChat={selectChat}
        onCreateChat={createChat}
        onEditChat={setEditChatTarget}
        onDeleteChat={setDeleteChatTarget}
        onOpenSettings={() => setShowSettings(true)}
        onOpenExtensions={() => setShowExtensions(true)}
      />

      <ChatView
        project={activeProject}
        chat={activeChat}
        messages={messages}
        models={models}
        modelId={modelId}
        chatExtensions={chatExtensions}
        summary={chatSummary}
        summaryBusy={summaryBusy || summaryRequestBusy}
        summaryError={summaryError}
        live={live}
        subagentRecords={subagentRecords}
        streaming={streaming}
        steps={steps}
        questions={questions}
        onAnswerQuestion={answerQuestion}
        loading={projectsLoading || chatsLoading || messagesLoading}
        error={error}
        failure={failure}
        retryStatus={retryStatus}
        onModelChange={setModelId}
        onRunModeChange={rememberRunMode}
        onToggleChatExtension={toggleChatExtension}
        onSaveSummary={saveSummary}
        onGenerateSummary={generateSummary}
        onDeleteSummary={() => setDeleteSummaryTarget(true)}
        onDismissSummaryError={() => setSummaryError(null)}
        onSend={send}
        onStop={stop}
        onDeletePrompt={deletePrompt}
        onOpenSidebar={() => setSidebarOpen(true)}
        onEditChat={setEditChatTarget}
        rightSidebarOpen={rightSidebarOpen}
        onToggleRightSidebar={() => setRightSidebarOpen((open) => !open)}
        previewOpen={previewOpen}
        previewTone={previewTone}
        onOpenPreview={() => {
          setPreviewAutoStart(true)
          setPreviewOpen(true)
          setPreviewFocusSeq((seq) => seq + 1)
        }}
        androidOpen={androidOpen}
        androidTone={androidTone}
        onOpenAndroid={() => {
          setAndroidOpen(true)
          setAndroidFocusSeq((seq) => seq + 1)
        }}
      />

      {(rightSidebarOpen || largeScreen) && activeProject && (
        <RightSidebar
          project={activeProject}
          onClose={() => setRightSidebarOpen(false)}
          onRestored={() => void refreshProjectChats(activeProject.id)}
        />
      )}

      {previewOpen && activeProject && (
        <PreviewWindow
          key={activeProject.id}
          project={activeProject}
          chatId={activeChatId}
          modelId={modelId}
          streaming={streaming}
          autoStart={previewAutoStart}
          focusSeq={previewFocusSeq}
          onClose={() => {
            setPreviewOpen(false)
            setPreviewAutoStart(false)
          }}
          onSend={(content) => void send(content)}
        />
      )}

      {androidOpen && activeProject && (
        <AndroidPreviewWindow
          key={`android-${activeProject.id}`}
          project={activeProject}
          chatId={activeChatId}
          modelId={modelId}
          streaming={streaming}
          focusSeq={androidFocusSeq}
          onClose={() => setAndroidOpen(false)}
          onSend={(content) => void send(content)}
        />
      )}

      {bootError && <div className="boot-error">{bootError}</div>}

      {showCreate && <CreateProjectModal onClose={() => setShowCreate(false)} onCreate={createProject} />}

      {showSettings && (
        <SettingsModal
          providers={providers}
          models={models}
          browserProviderStorage={browserProviderStorage}
          onBrowserProviderStorageChange={changeBrowserProviderStorage}
          onClose={() => setShowSettings(false)}
          onRefresh={refreshSettings}
        />
      )}

      {showExtensions && (
        <ExtensionsModal
          extensions={extensions}
          skills={skills}
          mcpServers={mcpServers}
          lspServers={lspServers}
          projects={projects}
          models={models}
          activeProjectId={activeProjectId}
          onClose={() => {
            setShowExtensions(false)
            if (activeChatId) void refreshChatExtensions(activeChatId)
          }}
          onRefreshExtensions={refreshExtensions}
          onRefreshSkills={refreshSkills}
          onRefreshMcp={refreshMcp}
          onRefreshLsp={refreshLsp}
        />
      )}

      {editChatTarget && (
        <EditChatModal
          chat={editChatTarget}
          models={models}
          onClose={() => setEditChatTarget(null)}
          onSave={(fields) => saveChatDetails(editChatTarget, fields)}
        />
      )}

      {deleteChatTarget && (
        <ConfirmModal
          title="Delete chat"
          message={`Delete "${deleteChatTarget.title || 'New chat'}" and all its messages? This cannot be undone.`}
          onClose={() => setDeleteChatTarget(null)}
          onConfirm={() => void removeChat(deleteChatTarget)}
        />
      )}

      {deleteProjectTarget && (
        <ConfirmModal
          title="Remove project"
          message={`Remove "${deleteProjectTarget.name}" from KS Agent? Files on disk are kept.`}
          confirmLabel="Remove"
          onClose={() => setDeleteProjectTarget(null)}
          onConfirm={() => void removeProject(deleteProjectTarget)}
        />
      )}

      {deleteSummaryTarget && (
        <ConfirmModal
          title="Remove conversation summary"
          message="Older messages will be sent to the model again. The full transcript is still kept in this chat."
          confirmLabel="Remove summary"
          onClose={() => setDeleteSummaryTarget(false)}
          onConfirm={() => void removeSummary()}
        />
      )}
    </div>
  )
}

function folderBaseName(value: string): string {
  return value.replace(/[\\/]+$/, '').split(/[\\/]/).pop() ?? ''
}

function FolderPickerModal({
  initialPath,
  onSelect,
  onClose
}: {
  initialPath: string
  onSelect: (path: string) => void
  onClose: () => void
}) {
  const [listing, setListing] = useState<DirectoryListing | null>(null)
  const [pathInput, setPathInput] = useState(initialPath)
  const [loading, setLoading] = useState(true)
  const [error, setError] = useState<string | null>(null)

  const load = async (target?: string) => {
    setLoading(true)
    setError(null)
    try {
      const data = await api.listDirectories(target)
      setListing(data)
      setPathInput(data.path)
    } catch (caught) {
      setError(caught instanceof Error ? caught.message : String(caught))
    } finally {
      setLoading(false)
    }
  }

  useEffect(() => {
    void load(initialPath)
  }, [initialPath])

  return (
    <Modal title="Select project folder" onClose={onClose}>
      {error && <div className="error-banner">{error}</div>}
      <form
        className="folder-picker-path"
        onSubmit={(event) => {
          event.preventDefault()
          if (pathInput.trim()) void load(pathInput.trim())
        }}
      >
        <input
          value={pathInput}
          onChange={(event) => setPathInput(event.target.value)}
          placeholder="/path/to/project"
          aria-label="Folder path"
          autoFocus
        />
        <button className="btn ghost" type="submit" disabled={loading}>
          Go
        </button>
      </form>

      {listing && (
        <>
          <div className="folder-picker-shortcuts">
            <button type="button" className="btn ghost small" onClick={() => void load(listing.home)}>
              Home
            </button>
            <button type="button" className="btn ghost small" onClick={() => void load(listing.projectsDir)}>
              KS projects
            </button>
            <button type="button" className="btn ghost small" onClick={() => void load(listing.root)}>
              App folder
            </button>
          </div>
          <div className="folder-picker-list">
            {listing.parent && (
              <button type="button" className="folder-picker-item parent" onClick={() => void load(listing.parent ?? undefined)}>
                <span aria-hidden="true">..</span>
                <span className="muted small">Parent folder</span>
              </button>
            )}
            {listing.directories.map((directory) => (
              <button
                type="button"
                className="folder-picker-item"
                key={directory.path}
                onClick={() => void load(directory.path)}
              >
                <span>{directory.name}</span>
              </button>
            ))}
            {listing.directories.length === 0 && <p className="empty-hint">No folders here.</p>}
          </div>
          {listing.truncated && <p className="muted small">Showing the first 500 folders.</p>}
        </>
      )}

      <div className="modal-actions">
        <button type="button" className="btn ghost" onClick={onClose}>
          Cancel
        </button>
        <button
          type="button"
          className="btn primary"
          disabled={!listing || loading}
          onClick={() => {
            if (listing) onSelect(listing.path)
          }}
        >
          {loading ? 'Loading…' : 'Select this folder'}
        </button>
      </div>
    </Modal>
  )
}

function CreateProjectModal({
  onClose,
  onCreate
}: {
  onClose: () => void
  onCreate: (input: CreateProjectInput) => Promise<void>
}) {
  const [mode, setMode] = useState<ProjectCreateMode>('new')
  const [name, setName] = useState('')
  const [path, setPath] = useState('')
  const [sourcePath, setSourcePath] = useState('')
  const [pickerOpen, setPickerOpen] = useState(false)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<string | null>(null)

  const needsSource = mode !== 'new'
  const usesDestination = mode !== 'link'
  const canSubmit = Boolean(name.trim()) && (!needsSource || Boolean(sourcePath.trim()))

  const chooseSource = (value: string) => {
    setSourcePath(value)
    setError(null)
    if (!name.trim()) setName(folderBaseName(value))
  }

  const hint =
    mode === 'new'
      ? 'The folder is created under the projects directory. The agent can only read and write inside it.'
      : mode === 'link'
        ? 'The project stays in its current location and the agent works directly in that folder.'
        : mode === 'copy'
          ? 'A full copy is placed under the projects directory. The original folder is left untouched.'
          : 'The folder is moved under the projects directory. The original location is removed after the move succeeds.'

  return (
    <>
      <Modal title="New project" onClose={onClose}>
        {error && <div className="error-banner">{error}</div>}
        <form
          onSubmit={(event) => {
            event.preventDefault()
            if (!canSubmit) return
            setBusy(true)
            setError(null)
            void onCreate({
              name: name.trim(),
              mode,
              path: path.trim() || undefined,
              sourcePath: needsSource ? sourcePath.trim() : undefined
            })
              .catch((caught) => setError(caught instanceof Error ? caught.message : String(caught)))
              .finally(() => setBusy(false))
          }}
        >
          <label className="field">
            <span>Start from</span>
            <select
              value={mode}
              onChange={(event) => {
                setMode(event.target.value as ProjectCreateMode)
                setError(null)
              }}
            >
              <option value="new">Create a new folder</option>
              <option value="link">Use an existing folder in place</option>
              <option value="copy">Copy an existing folder into projects</option>
              <option value="move">Move an existing folder into projects</option>
            </select>
          </label>
          {needsSource && (
            <div className="field">
              <span>Existing project folder</span>
              <div className="path-input-row">
                <input
                  value={sourcePath}
                  onChange={(event) => chooseSource(event.target.value)}
                  placeholder="/home/you/code/project"
                  autoFocus
                />
                <button type="button" className="btn ghost" onClick={() => setPickerOpen(true)}>
                  Browse…
                </button>
              </div>
            </div>
          )}
          <label className="field">
            <span>Name</span>
            <input
              value={name}
              onChange={(event) => setName(event.target.value)}
              placeholder="my-project"
              autoFocus={!needsSource}
            />
          </label>
          {usesDestination && (
            <label className="field">
              <span>{mode === 'new' ? 'Folder (optional)' : 'Destination folder (optional)'}</span>
              <input
                value={path}
                onChange={(event) => setPath(event.target.value)}
                placeholder={
                  mode === 'new' ? 'defaults to the project name' : 'defaults to the source folder name'
                }
              />
            </label>
          )}
          <p className="muted small">
            {hint}
            {usesDestination && ' The destination is relative to the projects directory.'}
          </p>
          <div className="modal-actions">
            <button type="button" className="btn ghost" onClick={onClose}>
              Cancel
            </button>
            <button type="submit" className="btn primary" disabled={busy || !canSubmit}>
              {busy
                ? 'Working…'
                : mode === 'new'
                  ? 'Create project'
                  : mode === 'link'
                    ? 'Add project'
                    : mode === 'copy'
                      ? 'Copy project'
                      : 'Move project'}
            </button>
          </div>
        </form>
      </Modal>
      {pickerOpen && (
        <FolderPickerModal
          initialPath={sourcePath}
          onSelect={(selected) => {
            chooseSource(selected)
            setPickerOpen(false)
          }}
          onClose={() => setPickerOpen(false)}
        />
      )}
    </>
  )
}

function EditChatModal({
  chat,
  models,
  onClose,
  onSave
}: {
  chat: Chat
  models: ModelEntry[]
  onClose: () => void
  onSave: (fields: { title: string; modelId: string | null }) => Promise<void>
}) {
  const [title, setTitle] = useState(chat.title)
  const [modelId, setModelId] = useState(chat.modelId ?? '')
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<string | null>(null)

  return (
    <Modal title="Edit chat" onClose={onClose}>
      {error && <div className="error-banner">{error}</div>}
      <form
        onSubmit={(event) => {
          event.preventDefault()
          if (!title.trim()) return
          setBusy(true)
          setError(null)
          void onSave({ title: title.trim(), modelId: modelId || null })
            .then(onClose)
            .catch((caught) => setError(caught instanceof Error ? caught.message : String(caught)))
            .finally(() => setBusy(false))
        }}
      >
        <label className="field">
          <span>Title</span>
          <input value={title} onChange={(event) => setTitle(event.target.value)} autoFocus />
        </label>
        <label className="field">
          <span>Model</span>
          <select value={modelId} onChange={(event) => setModelId(event.target.value)}>
            <option value="">Use the first available model</option>
            {models.map((model) => (
              <option value={model.id} key={model.id}>
                {model.name || model.modelId}
                {model.providerName ? ` · ${model.providerName}` : ''}
              </option>
            ))}
          </select>
        </label>
        <p className="muted small">
          The model is used for new messages in this chat. Existing messages keep their original model.
        </p>
        <div className="modal-actions">
          <button type="button" className="btn ghost" onClick={onClose}>
            Cancel
          </button>
          <button type="submit" className="btn primary" disabled={busy || !title.trim()}>
            {busy ? 'Saving…' : 'Save chat'}
          </button>
        </div>
      </form>
    </Modal>
  )
}
