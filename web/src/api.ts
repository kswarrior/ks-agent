import type {
  AgentEvent,
  AndroidInputPayload,
  AndroidStatus,
  Backup,
  BackupRestoreResult,
  Chat,
  ChatExtensionsState,
  ChatSummary,
  CreateProjectInput,
  DatabaseSettings,
  DirectoryListing,
  DiscoveredModel,
  ExtensionInfo,
  ExtensionKind,
  FileContent,
  FileListing,
  GitBranch,
  GitCommit,
  GitDiff,
  GitStatus,
  KnowledgeEntry,
  KnowledgeJob,
  LspServerDetail,
  LspServerInfo,
  McpServerDetail,
  McpServerInfo,
  Message,
  ModelEntry,
  PreviewStatus,
  Project,
  ProviderDiscoveryRequest,
  ProviderDiscoveryResult,
  ProviderPublic,
  Question,
  RetrySettings,
  RunModeOptions,
  SkillDetail,
  SkillInfo,
  SubagentRecord,
  ToolSettings
} from './types'

export class LoginRequiredError extends Error {
  constructor() {
    super('login required')
    this.name = 'LoginRequiredError'
  }
}

async function req<T>(url: string, options?: RequestInit): Promise<T> {
  const res = await fetch(url, {
    headers: { 'content-type': 'application/json' },
    ...options
  })
  let data: unknown = null
  try {
    data = await res.json()
  } catch {
    // empty body
  }
  if (res.status === 401 && data && typeof data === 'object' && (data as { error?: unknown }).error === 'login required') {
    throw new LoginRequiredError()
  }
  if (!res.ok) {
    const message =
      data && typeof data === 'object' && 'error' in data
        ? String((data as { error: unknown }).error)
        : `Request failed (${res.status})`
    throw new Error(message)
  }
  return data as T
}

const json = (method: string, body: unknown): RequestInit => ({ method, body: JSON.stringify(body) })

export const listProjects = () => req<Project[]>('/api/projects')
export const createProject = (body: CreateProjectInput) =>
  req<Project>('/api/projects', json('POST', body))
export const listDirectories = (path?: string) =>
  req<DirectoryListing>(
    `/api/fs/directories${path && path.trim() ? `?path=${encodeURIComponent(path.trim())}` : ''}`
  )
export const deleteProject = (id: string, deleteFolder = false) =>
  req<{ ok: true }>(`/api/projects/${id}${deleteFolder ? '?deleteFolder=true' : ''}`, { method: 'DELETE' })

export const killProjectTerminal = (projectId: string, terminalId: string) =>
  req<{ ok: true }>(`/api/projects/${projectId}/terminal/${encodeURIComponent(terminalId)}`, {
    method: 'DELETE'
  })

export const getProjectPreview = (projectId: string) =>
  req<PreviewStatus>(`/api/projects/${projectId}/preview`)

export const startProjectPreview = (
  projectId: string,
  body: { command?: string; port?: number; cwd?: string }
) => req<PreviewStatus>(`/api/projects/${projectId}/preview/start`, json('POST', body))

export const stopProjectPreview = (projectId: string) =>
  req<PreviewStatus>(`/api/projects/${projectId}/preview/stop`, { method: 'POST' })

export const getProjectAndroid = (projectId: string) =>
  req<AndroidStatus>(`/api/projects/${projectId}/android`)

export const startProjectAndroid = (projectId: string) =>
  req<AndroidStatus>(`/api/projects/${projectId}/android/start`, { method: 'POST' })

export interface AndroidLaunchBody {
  module?: string
  apk?: string
  package?: string
  activity?: string
  reuse?: boolean
}

export const launchProjectAndroid = (projectId: string, body: AndroidLaunchBody = {}) =>
  req<AndroidStatus>(`/api/projects/${projectId}/android/launch`, json('POST', body))

export const buildProjectAndroid = (projectId: string, body: AndroidLaunchBody = {}) =>
  req<AndroidStatus>(`/api/projects/${projectId}/android/build`, json('POST', body))

export const installProjectAndroid = (projectId: string, body: AndroidLaunchBody = {}) =>
  req<AndroidStatus>(`/api/projects/${projectId}/android/install`, json('POST', body))

export const restartProjectAndroid = (projectId: string, body: AndroidLaunchBody = {}) =>
  req<AndroidStatus>(`/api/projects/${projectId}/android/restart`, json('POST', body))

export const stopProjectAndroid = (projectId: string, token?: string) =>
  req<AndroidStatus>(
    `/api/projects/${projectId}/android/stop${token ? `?token=${encodeURIComponent(token)}` : ''}`,
    { method: 'POST' }
  )

export const sendAndroidInput = async (
  projectId: string,
  token: string,
  input: AndroidInputPayload
): Promise<void> => {
  const res = await fetch(`/api/projects/${projectId}/android/input`, {
    method: 'POST',
    headers: { 'content-type': 'application/json', 'x-ks-android-token': token },
    body: JSON.stringify(input)
  })
  const data = (await res.json().catch(() => null)) as { error?: string } | null
  if (!res.ok) throw new Error(data?.error ?? `Request failed (${res.status})`)
}

export const androidFrameUrl = (projectId: string, token: string) =>
  `/api/projects/${projectId}/android/frame?token=${encodeURIComponent(token)}`

export const listProjectFiles = (projectId: string, path = '') =>
  req<FileListing>(`/api/projects/${projectId}/files?path=${encodeURIComponent(path)}`)

export const readProjectFile = (projectId: string, path: string) =>
  req<FileContent>(`/api/projects/${projectId}/files/content?path=${encodeURIComponent(path)}`)

export const writeProjectFile = (projectId: string, path: string, content: string) =>
  req<{ ok: true }>(`/api/projects/${projectId}/files/content`, json('PUT', { path, content }))

export const createFileEntry = (projectId: string, kind: 'file' | 'folder', path: string) =>
  req<{ ok: true; path: string }>(`/api/projects/${projectId}/files`, json('POST', { kind, path }))

export const renameFileEntry = (projectId: string, from: string, to: string) =>
  req<{ ok: true; path: string }>(`/api/projects/${projectId}/files`, json('PATCH', { from, to }))

export const copyFileEntry = (projectId: string, from: string, to: string) =>
  req<{ ok: true; path: string }>(`/api/projects/${projectId}/files/copy`, json('POST', { from, to }))

export const deleteFileEntry = (projectId: string, path: string) =>
  req<{ ok: true }>(`/api/projects/${projectId}/files?path=${encodeURIComponent(path)}`, {
    method: 'DELETE'
  })

export const uploadProjectFiles = async (projectId: string, path: string, files: File[]) => {
  const form = new FormData()
  form.append('path', path)
  for (const file of files) form.append('file', file)
  const res = await fetch(`/api/projects/${projectId}/files/upload`, { method: 'POST', body: form })
  const data = (await res.json().catch(() => null)) as { error?: string } | null
  if (!res.ok) throw new Error(data?.error ?? `Request failed (${res.status})`)
  return data as { ok: true; saved: string[] }
}

export const projectFileDownloadUrl = (projectId: string, path: string) =>
  `/api/projects/${projectId}/files/download?path=${encodeURIComponent(path)}`

export const projectMediaUrl = (projectId: string, path: string) =>
  `/api/projects/${encodeURIComponent(projectId)}/media?path=${encodeURIComponent(path)}`

export const listProjectBackups = (projectId: string) =>
  req<Backup[]>(`/api/projects/${projectId}/backups`)
export const createProjectBackup = (
  projectId: string,
  body: { location?: string; name?: string; includeChats?: boolean }
) => req<Backup>(`/api/projects/${projectId}/backups`, json('POST', body))
export const uploadProjectBackup = async (
  projectId: string,
  file: File,
  location?: string
): Promise<Backup> => {
  const form = new FormData()
  if (location) form.append('location', location)
  form.append('file', file)
  const res = await fetch(`/api/projects/${projectId}/backups/upload`, { method: 'POST', body: form })
  const data = (await res.json().catch(() => null)) as Backup | { error?: string } | null
  if (!res.ok) throw new Error((data as { error?: string } | null)?.error ?? `Request failed (${res.status})`)
  return data as Backup
}
export const addProjectBackupFromUrl = (
  projectId: string,
  body: { url: string; location?: string; name?: string }
) => req<Backup>(`/api/projects/${projectId}/backups/url`, json('POST', body))
export const restoreProjectBackup = (projectId: string, backupId: string) =>
  req<BackupRestoreResult>(`/api/projects/${projectId}/backups/${backupId}/restore`, {
    method: 'POST'
  })
export const deleteProjectBackup = (projectId: string, backupId: string) =>
  req<{ ok: true }>(`/api/projects/${projectId}/backups/${backupId}`, { method: 'DELETE' })
export const projectBackupDownloadUrl = (projectId: string, backupId: string) =>
  `/api/projects/${projectId}/backups/${backupId}/download`

export const listChats = (projectId: string) => req<Chat[]>(`/api/projects/${projectId}/chats`)
export const createChat = (
  projectId: string,
  body: { title?: string; modelId?: string | null; clientModel?: boolean } = {}
) => req<Chat>(`/api/projects/${projectId}/chats`, json('POST', body))
export const updateChat = (id: string, body: { title?: string; modelId?: string | null; clientModel?: boolean }) =>
  req<Chat>(`/api/chats/${id}`, json('PATCH', body))
export const deleteChat = (id: string) => req<{ ok: true }>(`/api/chats/${id}`, { method: 'DELETE' })

export const listChatExtensions = (chatId: string) =>
  req<ChatExtensionsState>(`/api/chats/${chatId}/extensions`)
export const setChatExtension = (
  chatId: string,
  body: { kind: ExtensionKind; name: string; enabled: boolean }
) => req<{ ok: true }>(`/api/chats/${chatId}/extensions`, json('PATCH', body))

export const listMessages = (chatId: string) => req<Message[]>(`/api/chats/${chatId}/messages`)
export const deletePrompt = (chatId: string, messageId: string) =>
  req<{ ok: true; deleted: number }>(
    `/api/chats/${chatId}/messages/${encodeURIComponent(messageId)}`,
    { method: 'DELETE' }
  )
export const getChatSummary = (chatId: string) => req<ChatSummary | null>(`/api/chats/${chatId}/summary`)
export const saveChatSummary = (chatId: string, summary: string) =>
  req<ChatSummary>(`/api/chats/${chatId}/summary`, json('PUT', { summary }))
export const generateChatSummary = (
  chatId: string,
  modelId: string,
  overrides?: BrowserRunOverrides | null
) =>
  req<ChatSummary>(
    `/api/chats/${chatId}/summary/generate`,
    json('POST', { ...(modelId ? { modelId } : {}), ...(overrides ?? {}) })
  )
export const deleteChatSummary = (chatId: string) =>
  req<{ ok: true }>(`/api/chats/${chatId}/summary`, { method: 'DELETE' })
export const stopChat = (chatId: string) => req<{ ok: true }>(`/api/chats/${chatId}/stop`, { method: 'POST' })

export const listSubagentRecords = (chatId: string) =>
  req<SubagentRecord[]>(`/api/chats/${chatId}/subagents`)

export const listQuestions = (chatId: string) => req<Question[]>(`/api/chats/${chatId}/questions`)
export const answerQuestion = (chatId: string, questionId: string, answer: string) =>
  req<Question>(`/api/chats/${chatId}/questions/${questionId}/answer`, json('POST', { answer }))

export const listGlobalKnowledge = () => req<KnowledgeEntry[]>('/api/knowledge?scope=global')
export const listProjectKnowledge = (projectId: string) =>
  req<KnowledgeEntry[]>(`/api/projects/${projectId}/knowledge`)
export const createGlobalKnowledge = (body: {
  title: string
  content: string
  enabled?: boolean
}) => req<KnowledgeEntry>('/api/knowledge', json('POST', { ...body, scope: 'global' }))
export const createProjectKnowledge = (
  projectId: string,
  body: { title: string; content: string; enabled?: boolean }
) => req<KnowledgeEntry>(`/api/projects/${projectId}/knowledge`, json('POST', body))
export const updateKnowledge = (
  id: string,
  body: { title?: string; content?: string; enabled?: boolean }
) => req<KnowledgeEntry>(`/api/knowledge/${encodeURIComponent(id)}`, json('PATCH', body))
export const deleteKnowledge = (id: string) =>
  req<{ ok: true }>(`/api/knowledge/${encodeURIComponent(id)}`, { method: 'DELETE' })
export const generateProjectKnowledge = (projectId: string, modelId?: string, overrides?: BrowserRunOverrides | null) =>
  req<KnowledgeEntry>(
    `/api/projects/${projectId}/knowledge/summary`,
    json('POST', { ...(modelId ? { modelId } : {}), ...(overrides ?? {}) })
  )
export const startProjectKnowledge = (projectId: string, modelId?: string, overrides?: BrowserRunOverrides | null) =>
  req<KnowledgeJob>(
    `/api/projects/${projectId}/knowledge/summary`,
    json('POST', { background: true, ...(modelId ? { modelId } : {}), ...(overrides ?? {}) })
  )
export const getProjectKnowledgeJob = (projectId: string) =>
  req<{ job: KnowledgeJob | null }>(`/api/projects/${projectId}/knowledge/summary/status`)

export interface BrowserRunOverrides {
  provider: { baseUrl: string; apiKey: string }
  model: { id: string; name: string; modelId: string; contextWindow: number }
}

export interface SubagentModelPayload extends Partial<BrowserRunOverrides> {
  modelId: string
}

export const startChatRun = (
  chatId: string,
  content: string,
  modelId: string,
  overrides?: BrowserRunOverrides | null,
  runMode?: RunModeOptions | null,
  subagentModels?: Record<string, SubagentModelPayload> | null
) => {
  const modeFields = runMode
    ? {
        mode: runMode.mode,
        parallelSubagents: runMode.parallelSubagents,
        delegator: runMode.delegator,
        testFailurePolicy: runMode.testFailurePolicy,
        previewMismatchPolicy: runMode.previewMismatchPolicy,
        mainMaxSteps: runMode.mainMaxSteps,
        subagentMaxSteps: runMode.subagentMaxSteps,
        subagentMaxParallel: runMode.subagentMaxParallel
      }
    : {}
  const subagentFields =
    subagentModels && Object.keys(subagentModels).length > 0 ? { subagentModels } : {}
  return req<{ ok: true; chatId: string; title?: string }>(
    `/api/chats/${chatId}/messages`,
    json('POST', { content, modelId, ...(overrides ?? {}), ...modeFields, ...subagentFields })
  )
}

export const getChatRun = (chatId: string) =>
  req<{ active: boolean }>(`/api/chats/${chatId}/run`)

export type ChatEventsPollStatus = 'active' | 'gone'

/**
 * Subscribes to live run events via JSON long polling. Each request blocks on
 * the server until new events arrive (or the run finishes) and then completes
 * as a short response, so proxies that buffer streaming bodies (e.g. the
 * Cloudflare quick tunnel this app may be served behind) still deliver events
 * in real time. Returns 'gone' when no run exists for the chat, 'active' once
 * the run finished and all events were delivered.
 */
export async function pollChatEvents(
  chatId: string,
  onEvent: (event: AgentEvent) => void,
  signal: AbortSignal
): Promise<ChatEventsPollStatus> {
  let index = 0
  for (;;) {
    const res = await fetch(`/api/chats/${chatId}/events-poll?index=${index}`, {
      signal,
      cache: 'no-store',
      headers: { accept: 'application/json' }
    })
    if (res.status === 404) return 'gone'
    if (!res.ok) {
      let message = `Request failed (${res.status})`
      try {
        const data = (await res.json()) as { error?: string }
        if (data.error) message = data.error
      } catch {
        // ignore
      }
      throw new Error(message)
    }
    const data = (await res.json()) as {
      events?: AgentEvent[]
      index?: number
      done?: boolean
    }
    for (const event of data.events ?? []) onEvent(event)
    if (typeof data.index === 'number' && data.index >= index) index = data.index
    if (data.done) return 'active'
  }
}

export const listProviders = () => req<ProviderPublic[]>('/api/providers')
export const createProvider = (body: {
  name: string
  baseUrl: string
  apiKey: string
  modelsEndpoint?: string
}) => req<ProviderPublic>('/api/providers', json('POST', body))
export const updateProvider = (
  id: string,
  body: { name?: string; baseUrl?: string; apiKey?: string; modelsEndpoint?: string }
) => req<ProviderPublic>(`/api/providers/${encodeURIComponent(id)}`, json('PATCH', body))
export const deleteProvider = (id: string) => req<{ ok: true }>(`/api/providers/${id}`, { method: 'DELETE' })
export const discoverProviderModels = (body: ProviderDiscoveryRequest, signal?: AbortSignal) =>
  req<ProviderDiscoveryResult>('/api/providers/discover', {
    ...json('POST', body),
    ...(signal ? { signal } : {})
  })
export const syncProviderModels = (providerId: string, models: DiscoveredModel[]) =>
  req<{ ok: true; added: number }>(
    `/api/providers/${encodeURIComponent(providerId)}/models/sync`,
    json('POST', { models })
  )

export const listModels = () => req<ModelEntry[]>('/api/models')
export const createModel = (body: {
  providerId: string
  name: string
  modelId: string
  contextWindow?: number
  vision?: boolean
  audio?: boolean
}) => req<ModelEntry>('/api/models', json('POST', body))
export const updateModel = (
  id: string,
  body: {
    providerId?: string
    name?: string
    modelId?: string
    contextWindow?: number
    vision?: boolean
    audio?: boolean
  }
) => req<ModelEntry>(`/api/models/${encodeURIComponent(id)}`, json('PATCH', body))
export const updateModelContext = (id: string, contextWindow: number) =>
  updateModel(id, { contextWindow })
export const deleteModel = (id: string) => req<{ ok: true }>(`/api/models/${id}`, { method: 'DELETE' })

export const getUiState = () => req<Record<string, unknown>>('/api/ui-state')
export const putUiState = (key: string, value: unknown) =>
  req<{ ok: true }>('/api/ui-state', json('PUT', { key, value }))

export interface AuthStatus {
  enabled: boolean
  passwordSet: boolean
  authenticated: boolean
}

export interface LoginSettings {
  enabled: boolean
  effectiveEnabled: boolean
  passwordSet: boolean
}

export const getAuthStatus = () => req<AuthStatus>('/api/auth/status')
export const login = (password: string) => req<{ ok: true }>('/api/auth/login', json('POST', { password }))
export const logout = () => req<{ ok: true }>('/api/auth/logout', { method: 'POST' })
export const getLoginSettings = () => req<LoginSettings>('/api/settings/login')
export const setLoginEnabled = (enabled: boolean) => req<LoginSettings>('/api/settings/login', json('PUT', { enabled }))

export const getRetrySettings = () => req<RetrySettings>('/api/settings/retry')
export const updateRetrySettings = (body: RetrySettings) =>
  req<RetrySettings>('/api/settings/retry', json('PUT', body))
export const resetRetrySettings = () =>
  req<RetrySettings>('/api/settings/retry/reset', { method: 'POST' })

export const getDatabaseSettings = () => req<DatabaseSettings>('/api/settings/database')
export const moveDatabase = (directory: string) =>
  req<DatabaseSettings>('/api/settings/database', json('PUT', { directory }))

export const getToolSettings = () => req<ToolSettings>('/api/settings/tools')
export const setToolEnabled = (name: string, enabled: boolean) =>
  req<ToolSettings>('/api/settings/tools', json('PUT', { name, enabled }))

export const listExtensions = () => req<ExtensionInfo[]>('/api/extensions')
export const reloadExtensions = () => req<ExtensionInfo[]>('/api/extensions/reload', { method: 'POST' })

export const listSkills = () => req<SkillInfo[]>('/api/skills')
export const reloadSkills = () => req<SkillInfo[]>('/api/skills/reload', { method: 'POST' })
export const getSkill = (name: string) =>
  req<SkillDetail>(`/api/skills/${encodeURIComponent(name)}`)
export const createSkill = (body: {
  name: string
  description: string
  content: string
  projects?: string[]
  overwrite?: boolean
}) => req<SkillInfo>('/api/skills', json('POST', body))
export const updateSkill = (
  name: string,
  body: { name?: string; description?: string; content?: string; projects?: string[] }
) => req<SkillInfo>(`/api/skills/${encodeURIComponent(name)}`, json('PATCH', body))
export const deleteSkill = (name: string) =>
  req<{ ok: true }>(`/api/skills/${encodeURIComponent(name)}`, { method: 'DELETE' })

export const listMcpServers = () => req<McpServerInfo[]>('/api/mcp')
export const reloadMcpServers = () => req<McpServerInfo[]>('/api/mcp/reload', { method: 'POST' })
export const getMcpServer = (name: string) =>
  req<McpServerDetail>(`/api/mcp/${encodeURIComponent(name)}`)
export const createMcpServer = (body: {
  name: string
  transport: 'stdio' | 'http' | 'sse'
  command?: string
  args?: string[]
  env?: Record<string, string>
  cwd?: string
  url?: string
  headers?: Record<string, string>
  installCommand?: string
  projects?: string[]
}) => req<McpServerInfo[]>('/api/mcp', json('POST', body))
export const updateMcpServer = (
  name: string,
  body: {
    transport?: 'stdio' | 'http' | 'sse'
    command?: string
    args?: string[]
    env?: Record<string, string>
    cwd?: string
    url?: string
    headers?: Record<string, string>
    installCommand?: string
    projects?: string[]
  }
) => req<McpServerInfo[]>(`/api/mcp/${encodeURIComponent(name)}`, json('PATCH', body))
export const installMcpServer = (name: string, background = false) =>
  req<McpServerInfo[]>(`/api/mcp/${encodeURIComponent(name)}/install`, json('POST', { background }))
export const deleteMcpServer = (name: string) =>
  req<McpServerInfo[]>(`/api/mcp/${encodeURIComponent(name)}`, { method: 'DELETE' })

export const listLspServers = () => req<LspServerInfo[]>('/api/lsp')
export const reloadLspServers = () => req<LspServerInfo[]>('/api/lsp/reload', { method: 'POST' })
export const getLspServer = (name: string) =>
  req<LspServerDetail>(`/api/lsp/${encodeURIComponent(name)}`)
export const createLspServer = (body: {
  name: string
  command: string
  args?: string[]
  extensions: string[]
  languageId?: string
  installCommand?: string
  env?: Record<string, string>
  projects?: string[]
}) => req<LspServerInfo[]>('/api/lsp', json('POST', body))
export const updateLspServer = (
  name: string,
  body: {
    command?: string
    args?: string[]
    extensions?: string[]
    languageId?: string
    installCommand?: string
    env?: Record<string, string>
    projects?: string[]
  }
) => req<LspServerInfo[]>(`/api/lsp/${encodeURIComponent(name)}`, json('PATCH', body))
export const deleteLspServer = (name: string) =>
  req<LspServerInfo[]>(`/api/lsp/${encodeURIComponent(name)}`, { method: 'DELETE' })
export const installLspServer = (name: string) =>
  req<LspServerInfo[]>(`/api/lsp/${encodeURIComponent(name)}/install`, { method: 'POST' })

export const getProjectGitStatus = (projectId: string) =>
  req<GitStatus>(`/api/projects/${projectId}/git/status`)
export const initProjectGit = (projectId: string) =>
  req<{ ok: true }>(`/api/projects/${projectId}/git/init`, { method: 'POST' })
export const getProjectGitDiff = (projectId: string, path: string, staged: boolean) =>
  req<GitDiff>(
    `/api/projects/${projectId}/git/diff?path=${encodeURIComponent(path)}${staged ? '&staged=1' : ''}`
  )
export const stageProjectGitPaths = (projectId: string, paths: string[]) =>
  req<{ ok: true }>(`/api/projects/${projectId}/git/stage`, json('POST', { paths }))
export const unstageProjectGitPaths = (projectId: string, paths: string[]) =>
  req<{ ok: true }>(`/api/projects/${projectId}/git/unstage`, json('POST', { paths }))
export const discardProjectGitPaths = (projectId: string, paths: string[]) =>
  req<{ ok: true }>(`/api/projects/${projectId}/git/discard`, json('POST', { paths }))
export const commitProjectGit = (projectId: string, message: string) =>
  req<{ ok: true; hash: string }>(`/api/projects/${projectId}/git/commit`, json('POST', { message }))
export const getProjectGitLog = (projectId: string, limit = 20) =>
  req<GitCommit[]>(`/api/projects/${projectId}/git/log?limit=${limit}`)
export const getProjectGitBranches = (projectId: string) =>
  req<GitBranch[]>(`/api/projects/${projectId}/git/branches`)
export const checkoutProjectGitBranch = (projectId: string, branch: string, create = false) =>
  req<{ ok: true }>(`/api/projects/${projectId}/git/checkout`, json('POST', { branch, create }))
export const pushProjectGit = (projectId: string) =>
  req<{ ok: true; output: string }>(`/api/projects/${projectId}/git/push`, { method: 'POST' })
export const pullProjectGit = (projectId: string) =>
  req<{ ok: true; output: string }>(`/api/projects/${projectId}/git/pull`, { method: 'POST' })
