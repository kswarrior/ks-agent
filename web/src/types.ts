export interface Project {
  id: string
  name: string
  path: string
  createdAt: number
}

export type BackupSource = 'created' | 'uploaded' | 'url'

export interface Backup {
  id: string
  projectId: string
  name: string
  path: string
  size: number
  includesChats: boolean
  source: BackupSource
  createdAt: number
  exists: boolean
}

export interface BackupRestoreResult {
  ok: true
  files: number
  chats: number
  messages: number
}

export type ProjectCreateMode = 'new' | 'link' | 'copy' | 'move'

export interface CreateProjectInput {
  name: string
  path?: string
  sourcePath?: string
  mode?: ProjectCreateMode
}

export interface DirectoryListing {
  path: string
  parent: string | null
  directories: Array<{ name: string; path: string }>
  truncated: boolean
  home: string
  projectsDir: string
  root: string
}

export interface FileEntry {
  name: string
  type: 'dir' | 'file'
  size?: number
}

export interface FileListing {
  path: string
  entries: FileEntry[]
}

export interface FileContent {
  path: string
  size: number
  binary: boolean
  content: string
}

export interface Chat {
  id: string
  projectId: string
  title: string
  modelId: string | null
  createdAt: number
  updatedAt: number
}

export interface ToolCall {
  id: string
  type: 'function'
  function: { name: string; arguments: string }
}

export interface Message {
  id: string
  chatId: string
  role: 'system' | 'user' | 'assistant' | 'tool'
  content: string
  reasoning: string
  toolCalls: ToolCall[] | null
  toolCallId: string | null
  modelId: string | null
  durationMs: number | null
  completionTokens: number | null
  generationMs: number | null
  createdAt: number
}

export interface ChatSummary {
  chatId: string
  summary: string
  coveredMessageId: string
  updatedAt: number
}

export interface ProviderPublic {
  id: string
  name: string
  baseUrl: string
  modelsEndpoint: string
  hasKey: boolean
  createdAt: number
}

export interface ModelEntry {
  id: string
  providerId: string
  name: string
  modelId: string
  contextWindow: number
  vision: boolean
  audio: boolean
  createdAt: number
  providerName?: string
}

export interface DiscoveredModel {
  id: string
  name?: string
}

export interface ProviderDiscoveryRequest {
  providerId?: string
  baseUrl?: string
  apiKey?: string
  useStoredKey?: boolean
  adapter?: string
  modelsEndpoint?: string
}

export interface ProviderDiscoveryResult {
  supported: boolean
  adapter?: string
  models: DiscoveredModel[]
  error?: string
  upstreamStatus?: number
}

export interface ExtensionTool {
  name: string
  description: string
  parameters: Record<string, unknown>
}

export interface ExtensionInfo {
  name: string
  version: string
  description: string
  tools: ExtensionTool[]
  hooks: string[]
  status: 'stopped' | 'starting' | 'ready' | 'error'
  error?: string
}

export type KnowledgeScope = 'global' | 'project'
export type KnowledgeSource = 'manual' | 'generated'

export interface KnowledgeEntry {
  id: string
  scope: KnowledgeScope
  projectId: string | null
  title: string
  content: string
  enabled: boolean
  source: KnowledgeSource
  createdAt: number
  updatedAt: number
}

export interface ChatKnowledgeInfo {
  id: string
  scope: KnowledgeScope
  projectId: string | null
  title: string
  source: KnowledgeSource
  enabled: boolean
  createdAt: number
  updatedAt: number
}

export type KnowledgeJobStatus = 'running' | 'completed' | 'error'

export interface KnowledgeJob {
  id: string
  projectId: string
  modelId?: string
  status: KnowledgeJobStatus
  startedAt: number
  finishedAt?: number
  entryId?: string
  error?: string
}

export type ExtensionKind = 'skill' | 'mcp' | 'lsp' | 'knowledge' | 'browser'

export interface SkillInfo {
  name: string
  description: string
  path: string
  source: string
  writable: boolean
  projects: string[]
}

export interface SkillDetail extends SkillInfo {
  content: string
}

export interface McpToolInfo {
  name: string
  description: string
  inputSchema: Record<string, unknown>
}

export interface McpServerInfo {
  name: string
  transport: 'stdio' | 'http' | 'sse'
  tools: McpToolInfo[]
  status: 'stopped' | 'starting' | 'ready' | 'error'
  error?: string
  installCommand?: string
  projects: string[]
}

export interface McpServerDetail extends McpServerInfo {
  command?: string
  args: string[]
  env: Record<string, string>
  cwd?: string
  url?: string
  headers: Record<string, string>
  timeoutMs: number
}

export interface LspServerInfo {
  name: string
  command: string
  extensions: string[]
  languageId: string
  installCommand?: string
  status: 'stopped' | 'starting' | 'ready' | 'error'
  error?: string
  projects: string[]
}

export interface LspServerDetail extends LspServerInfo {
  args: string[]
  env: Record<string, string>
  initializationOptions?: Record<string, unknown>
}

export interface ChatExtensionsState {
  skills: Array<SkillInfo & { enabled: boolean }>
  knowledge: ChatKnowledgeInfo[]
  mcpServers: Array<McpServerInfo & { enabled: boolean }>
  lspServers: Array<LspServerInfo & { enabled: boolean }>
  browserEnabled: boolean
}

export interface RetrySettings {
  enabled: boolean
  unlimited: boolean
  maxRetries: number
  baseDelayMs: number
  maxDelayMs: number
  multiplier: number
  jitter: boolean
  retryOnNetwork: boolean
  retryOnServerErrors: boolean
  retryOnStatusCodes: number[]
  honorRetryAfter: boolean
}

export interface DatabaseSettings {
  path: string
  directory: string
  defaultPath: string
  defaultDirectory: string
  sizeBytes: number
  managedByEnv: boolean
}

export interface ToolInfo {
  name: string
  description: string
  category: string
}

export interface ToolSettings {
  tools: ToolInfo[]
  disabled: string[]
}

export interface FailureInfo {
  message: string
  status?: number
  code?: string
  title?: string
  details?: string
  retryAfterMs?: number
  attempts?: number
  retryable?: boolean
}

export interface RetryStatus extends FailureInfo {
  attempt: number
  maxAttempts: number | null
  delayMs: number
  nextAt: number
  unlimited: boolean
}

export type AgentMode = 'single' | 'multi'
export type FailurePolicy = 'autofix' | 'report'
export type SubagentRole = 'explore' | 'execute' | 'debug' | 'test' | 'preview'
export type SubagentModelAssignments = Record<SubagentRole, string>

export interface RunModeOptions {
  mode: AgentMode
  parallelSubagents: boolean
  delegator: boolean
  testFailurePolicy: FailurePolicy
  previewMismatchPolicy: FailurePolicy
  singleAgentModelId: string
  subagentModels: SubagentModelAssignments
  mainMaxSteps: number
  subagentMaxSteps: number
  subagentMaxParallel: number
}

export type PreviewState = 'stopped' | 'starting' | 'running' | 'error'

export interface PreviewDetection {
  command: string
  port: number
  framework: string
  cwd: string
  script: string | null
  packageManager: string | null
  note: string
}

export interface PreviewStatus {
  projectId: string
  status: PreviewState
  command: string
  port: number
  cwd: string
  framework: string
  proxyPort: number | null
  proxyPath: string | null
  url: string | null
  output: string
  error: string | null
  owned: boolean
  detected: PreviewDetection
  startedAt: number | null
  readyAt: number | null
}

export type AndroidState =
  | 'stopped'
  | 'starting'
  | 'building'
  | 'installing'
  | 'launching'
  | 'running'
  | 'error'

export interface AndroidStatus {
  projectId: string
  status: AndroidState
  stage: string
  token?: string
  serial?: string
  avd?: string
  packageName?: string
  activity?: string
  apkPath?: string
  module?: string
  sdkRoot?: string
  androidProject: boolean
  width?: number
  height?: number
  rotation: number
  kvm: boolean
  acceleration: string
  ramMb: number
  pid?: number
  startedAt: number | null
  readyAt: number | null
  output: string
  error: string | null
  streamPath?: string
  uiAttached: boolean
  note?: string
}

export interface AndroidInputPayload {
  type: 'tap' | 'swipe' | 'text' | 'key' | 'back' | 'home' | 'recents' | 'rotate'
  x?: number
  y?: number
  x2?: number
  y2?: number
  durationMs?: number
  text?: string
  key?: string
  rotation?: number
}

export type AgentEvent =
  | { type: 'step'; step: number; maxSteps: number }
  | { type: 'assistant_start'; step: number }
  | { type: 'token'; text: string }
  | { type: 'reasoning'; text: string }
  | { type: 'tool_start'; call: { id: string; name: string; arguments: string } }
  | {
      type: 'tool_end'
      call: { id: string; name: string; arguments: string }
      result: { ok: boolean; output: string }
      durationMs: number
    }
  | ({ type: 'retry' } & RetryStatus)
  | { type: 'summary_start'; estimatedTokens: number; contextWindow: number }
  | { type: 'summary'; summary: ChatSummary }
  | { type: 'summary_error'; message: string }
  | { type: 'question'; question: Question }
  | {
      type: 'subagent_start'
      id: string
      role: string
      task: string
      parentCallId?: string
      modelId?: string
    }
  | { type: 'subagent_step'; id: string; role: string; step: number; maxSteps: number }
  | { type: 'subagent_token'; id: string; role: string; text: string }
  | {
      type: 'subagent_tool_start'
      id: string
      role: string
      call: { id: string; name: string; arguments: string }
    }
  | {
      type: 'subagent_tool_end'
      id: string
      role: string
      call: { id: string; name: string; arguments: string }
      result: { ok: boolean; output: string }
      durationMs: number
    }
  | {
      type: 'subagent_context'
      id: string
      role: string
      contextTokens: number
      contextWindow: number
    }
  | {
      type: 'subagent_summary_start'
      id: string
      role: string
      estimatedTokens: number
      contextWindow: number
    }
  | {
      type: 'subagent_summary'
      id: string
      role: string
      summary: SubagentContextSummary
    }
  | { type: 'subagent_summary_error'; id: string; role: string; message: string }
  | {
      type: 'subagent_done'
      id: string
      role: string
      ok: boolean
      summary: string
      steps: number
      durationMs?: number
    }
  | { type: 'done'; message?: Message; aborted?: boolean; maxStepsReached?: boolean }
  | ({ type: 'error'; error: string } & FailureInfo)

export type QuestionStatus = 'pending' | 'answered'

export interface Question {
  id: string
  chatId: string
  header: string
  question: string
  options: string[]
  allowCustom: boolean
  customPlaceholder?: string
  status: QuestionStatus
  answer: string | null
  selectedOption: string | null
  toolCallId: string | null
  createdAt: number
  answeredAt: number | null
}

export interface LiveTool {
  id: string
  name: string
  arguments: string
  status: 'running' | 'ok' | 'error'
  output?: string
  durationMs?: number
}

export interface SubagentContextSummary {
  summary: string
  coveredMessages: number
  totalMessages: number
  updatedAt: number
}

export interface LiveSubagent {
  id: string
  role: string
  task: string
  modelId?: string
  status: 'running' | 'done' | 'error'
  content: string
  summary: string
  tools: LiveTool[]
  step: number
  maxSteps: number
  contextTokens?: number
  contextWindow?: number
  contextSummary?: SubagentContextSummary | null
  summaryBusy?: boolean
  summaryError?: string | null
}

export interface SubagentRecordTool {
  id: string
  name: string
  arguments: string
  status: 'running' | 'ok' | 'error'
  output?: string
  durationMs?: number
}

export interface SubagentRecord {
  id: string
  parentCallId: string
  role: string
  task: string
  modelId?: string
  status: 'running' | 'done' | 'error'
  content: string
  summary: string
  steps: number
  maxSteps: number
  durationMs?: number
  tools: SubagentRecordTool[]
  contextTokens?: number
  contextWindow?: number
  contextSummary?: SubagentContextSummary | null
  summaryBusy?: boolean
  summaryError?: string | null
}

export interface LiveState {
  content: string
  reasoning: string
  thinking: boolean
  tools: LiveTool[]
  step: number
  subagents?: LiveSubagent[]
}

export interface RunStepTool {
  id: string
  name: string
  arguments?: string
  status: 'running' | 'ok' | 'error'
  durationMs?: number
}

export interface RunStep {
  step: number
  content: string
  tools: RunStepTool[]
  status: 'running' | 'done' | 'error'
  startedAt: number
  durationMs?: number
}

export interface GitFileStatus {
  path: string
  oldPath?: string
  index: string
  worktree: string
  staged: boolean
  untracked: boolean
  conflict: boolean
}

export interface GitStatus {
  available: boolean
  isRepo: boolean
  branch: string
  detached: boolean
  upstream?: string
  ahead: number
  behind: number
  hasCommits: boolean
  remote?: string
  files: GitFileStatus[]
}

export interface GitDiff {
  path: string
  staged: boolean
  untracked: boolean
  text: string
  truncated: boolean
}

export interface GitCommit {
  hash: string
  shortHash: string
  subject: string
  author: string
  date: string
  refs: string
}

export interface GitBranch {
  name: string
  current: boolean
}
