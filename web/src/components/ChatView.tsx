import { useEffect, useMemo, useRef, useState, type MouseEvent as ReactMouseEvent } from 'react'
import * as api from '../api'
import { copyText } from '../clipboard'
import type {
  Chat,
  ChatExtensionsState,
  ChatSummary,
  ExtensionKind,
  FailureInfo,
  LiveState,
  Message,
  ModelEntry,
  Project,
  Question,
  RetryStatus,
  AgentMode,
  RunModeOptions,
  RunStep,
  SubagentContextSummary,
  SubagentRecord,
  SubagentRole
} from '../types'
import {
  absolutePath,
  argsString,
  describeTool,
  parseMediaMarkers,
  parseToolArgs,
  shortenPath,
  toolLabel
} from '../toolDisplay'
import { formatDuration } from '../format'
import { AgentModeMenu, AgentModeSubpage } from './AgentModeMenu'
import { Markdown } from './Markdown'
import { MediaGallery } from './MediaMarkers'
import { MessageFooter } from './MessageFooter'
import { QuestionList } from './QuestionCard'
import { StepMenu } from './StepMenu'
import { TerminalOutput } from './TerminalOutput'
import { buildRunReports, type RunReportEntry } from './RunReport'

const DEFAULT_CONTEXT_WINDOW = 128_000
const CONTEXT_WARNING_RATIO = 0.6
const CONTEXT_DANGER_RATIO = 0.85
const MESSAGE_OVERHEAD_CHARS = 16
const CONTINUE_PROMPT =
  'Continue the previous task from where you left off. Do not repeat work that is already complete; finish the remaining steps and verify the result.'

const SUBAGENT_ROLES: SubagentRole[] = ['explore', 'execute', 'debug', 'test', 'preview']
const DEFAULT_SUBAGENT_MODELS = { explore: '', execute: '', debug: '', test: '', preview: '' }

const DEFAULT_RUN_MODE: RunModeOptions = {
  mode: 'single',
  parallelSubagents: false,
  delegator: false,
  testFailurePolicy: 'autofix',
  previewMismatchPolicy: 'autofix',
  singleAgentModelId: '',
  subagentModels: { ...DEFAULT_SUBAGENT_MODELS },
  mainMaxSteps: 0,
  subagentMaxSteps: 0,
  subagentMaxParallel: 5
}

function loadRunModeOptions(): RunModeOptions {
  try {
    const storedMode = window.localStorage.getItem('ks.agentMode')
    const storedParallel = window.localStorage.getItem('ks.parallelSubagents')
    const storedDelegator = window.localStorage.getItem('ks.delegator')
    const testPolicy = window.localStorage.getItem('ks.testFailurePolicy')
    const previewPolicy = window.localStorage.getItem('ks.previewMismatchPolicy')
    const parsedMainMaxSteps = Number.parseInt(
      window.localStorage.getItem('ks.mainMaxSteps') ?? '',
      10
    )
    const parsedSubagentMaxSteps = Number.parseInt(
      window.localStorage.getItem('ks.subagentMaxSteps') ?? '',
      10
    )
    const parsedSubagentMaxParallel = Number.parseInt(
      window.localStorage.getItem('ks.subagentMaxParallel') ?? '',
      10
    )
    const subagentModels = { ...DEFAULT_SUBAGENT_MODELS }
    for (const role of SUBAGENT_ROLES) {
      subagentModels[role] = window.localStorage.getItem(`ks.subagentModel.${role}`) ?? ''
    }
    let mode: AgentMode = storedMode === 'multi' ? 'multi' : 'single'
    let parallelSubagents = storedParallel === 'true'
    let delegator = storedDelegator === 'true'
    // Migrate mode values saved before Parallel Subagents and Delegator became toggles.
    if (storedMode === 'parallel') {
      mode = 'multi'
      parallelSubagents = true
    } else if (storedMode === 'delegate') {
      mode = 'multi'
      delegator = true
    }
    // Parallel Subagents and Delegator are Multi-Agent options only.
    if (parallelSubagents || delegator) mode = 'multi'
    return {
      mode,
      parallelSubagents,
      delegator,
      testFailurePolicy: testPolicy === 'report' ? 'report' : 'autofix',
      previewMismatchPolicy: previewPolicy === 'report' ? 'report' : 'autofix',
      singleAgentModelId: window.localStorage.getItem('ks.singleAgentModel') ?? '',
      subagentModels,
      mainMaxSteps:
        Number.isFinite(parsedMainMaxSteps) && parsedMainMaxSteps > 0 ? parsedMainMaxSteps : 0,
      subagentMaxSteps:
        Number.isFinite(parsedSubagentMaxSteps) && parsedSubagentMaxSteps > 0
          ? parsedSubagentMaxSteps
          : 0,
      subagentMaxParallel:
        Number.isFinite(parsedSubagentMaxParallel) && parsedSubagentMaxParallel > 0
          ? parsedSubagentMaxParallel
          : 5
    }
  } catch {
    return { ...DEFAULT_RUN_MODE, subagentModels: { ...DEFAULT_SUBAGENT_MODELS } }
  }
}

function normalizeRunModeOptions(runMode: RunModeOptions, models: ModelEntry[]): RunModeOptions {
  const subagentModels = { ...DEFAULT_SUBAGENT_MODELS, ...runMode.subagentModels }
  let singleAgentModelId = runMode.singleAgentModelId ?? ''
  if (models.length > 0) {
    const known = new Set(models.map((model) => model.id))
    for (const role of SUBAGENT_ROLES) {
      if (subagentModels[role] && !known.has(subagentModels[role])) {
        subagentModels[role] = ''
      }
    }
    if (singleAgentModelId && !known.has(singleAgentModelId)) {
      singleAgentModelId = ''
    }
  }
  const multi = runMode.mode === 'multi'
  const mainMaxSteps =
    Number.isFinite(runMode.mainMaxSteps) && runMode.mainMaxSteps > 0
      ? Math.floor(runMode.mainMaxSteps)
      : 0
  const subagentMaxSteps =
    Number.isFinite(runMode.subagentMaxSteps) && runMode.subagentMaxSteps > 0
      ? Math.floor(runMode.subagentMaxSteps)
      : 0
  const subagentMaxParallel =
    Number.isFinite(runMode.subagentMaxParallel) && runMode.subagentMaxParallel > 0
      ? Math.floor(runMode.subagentMaxParallel)
      : 5
  return {
    ...runMode,
    parallelSubagents: multi ? runMode.parallelSubagents : false,
    delegator: multi ? runMode.delegator : false,
    singleAgentModelId,
    subagentModels,
    mainMaxSteps,
    subagentMaxSteps,
    subagentMaxParallel
  }
}

function subagentRoleLabel(role: string): string {
  switch (role) {
    case 'explore':
      return 'Explore'
    case 'execute':
      return 'Execute'
    case 'debug':
      return 'Debug & Fix'
    case 'test':
      return 'Test & Fix'
    case 'preview':
      return 'Preview & Match'
    default:
      return role || 'worker'
  }
}

function delegateOutputStatus(output?: string): 'done' | 'error' {
  if (!output) return 'error'
  return /^\[[^\]\n]+ subagent result\]/.test(output.trimStart()) ? 'done' : 'error'
}

function delegateReportText(output?: string): string {
  if (!output) return ''
  const trimmed = output.trim()
  const match = /^\[[^\]\n]+ subagent result\]\n?/.exec(trimmed)
  return (match ? trimmed.slice(match[0].length) : trimmed).trim()
}

function delegateStatus(
  record: SubagentRecord | undefined,
  output: string | undefined,
  running: boolean
): 'running' | 'done' | 'error' {
  if (record && record.status !== 'running') return record.status
  if (output !== undefined) return delegateOutputStatus(output)
  if (running || record?.status === 'running') return 'running'
  return 'error'
}

function recheckPrompt(task: string, delegator = false): string {
  if (delegator) {
    return `Recheck this completed task: ${task}\n\nDelegate this verification to the appropriate specialist subagent(s). Have them inspect the current project, run the relevant typecheck/build/tests, verify the feature or app still works, and fix any issues found. Then report what was checked and the result. Do not redo work that is already complete.`
  }
  return `Recheck this completed task: ${task}\n\nInspect the current project, run the relevant typecheck/build/tests, and verify the feature or app still works. Fix any issues you find, then report what you checked and the result. Do not redo work that is already complete.`
}

function previewPrompt(task: string, delegator = false): string {
  if (delegator) {
    return `Open the live preview for the web app from this task: ${task}\n\nDelegate this preview task to a preview subagent. It should use preview_app or open_preview with the port the app runs on, start the dev server first if needed, and make sure the preview window is open. If this task was not a web app, report that instead of starting a server.`
  }
  return `Open the live preview for the web app from this task: ${task}\n\nUse the preview_app or open_preview tool with the port the app runs on. If the dev server is not running, start it first, then make sure the preview window is open. If this task was not a web app, say so instead of starting a server.`
}

type PromptTabStatus = 'complete' | 'stopped' | 'running'

interface PromptTab {
  id: string
  index: number
  title: string
  rawPrompt: string
  summary: string
  status: PromptTabStatus
  kind: 'task' | 'chat'
  steps: number
  tools: number
  files: number
  durationMs: number
  contextTokens: number
  changes: Array<{ action: string; path: string }>
  searchText: string
}

function plainPromptText(value: string): string {
  return value
    .replace(/```[\s\S]*?```/g, ' [code] ')
    .replace(/!\[[^\]]*\]\([^)]*\)/g, '')
    .replace(/\[([^\]]+)\]\([^)]*\)/g, '$1')
    .replace(/[#>*_`~]/g, '')
    .replace(/\s+/g, ' ')
    .trim()
}

function clipPromptText(value: string, max: number): string {
  if (value.length <= max) return value
  const cut = value.slice(0, max)
  const at = cut.lastIndexOf(' ')
  return `${cut.slice(0, at > max * 0.6 ? at : max).trimEnd()}…`
}

function promptTabStatusLabel(status: PromptTabStatus, kind: 'task' | 'chat'): string {
  if (status === 'running') return 'Running'
  if (status === 'stopped') return 'Stopped'
  return kind === 'chat' ? 'Chat' : 'Complete'
}

function formatTokens(value: number): string {
  if (value >= 1_000_000) return `${(value / 1_000_000).toFixed(value % 1_000_000 === 0 ? 0 : 1)}M`
  if (value >= 1_000) return `${(value / 1_000).toFixed(value >= 100_000 ? 0 : 1)}k`
  return String(value)
}

function formatTabContextTokens(value: number): string {
  if (value <= 0) return '0k'
  if (value >= 1_000_000) return `${(value / 1_000_000).toFixed(1).replace(/\.0$/, '')}M`
  const k = value / 1000
  if (k >= 100) return `${Math.round(k)}k`
  return `${k.toFixed(1).replace(/\.0$/, '')}k`
}

function estimatePromptTurnTokens(
  user: Message,
  groupMessages: Message[],
  live: LiveState | null
): number {
  let chars = user.content.length + MESSAGE_OVERHEAD_CHARS
  for (const message of groupMessages) {
    chars += message.content.length + MESSAGE_OVERHEAD_CHARS
    if (message.toolCalls) chars += JSON.stringify(message.toolCalls).length
  }
  if (live) {
    chars += live.content.length
    for (const tool of live.tools) {
      chars += tool.arguments.length + (tool.output?.length ?? 0)
    }
  }
  return Math.ceil(chars / 4)
}

function estimateSubagentContextTokens(record: SubagentRecord | undefined, task: string): number {
  if (!record) return Math.ceil((task.length + MESSAGE_OVERHEAD_CHARS) / 4)
  let chars = record.task.length + record.content.length + MESSAGE_OVERHEAD_CHARS
  if (record.contextSummary?.summary) {
    chars = record.contextSummary.summary.length + record.content.length + MESSAGE_OVERHEAD_CHARS
  } else {
    for (const tool of record.tools) {
      chars += tool.arguments.length + (tool.output?.length ?? 0) + MESSAGE_OVERHEAD_CHARS
    }
  }
  return Math.ceil(chars / 4)
}

function estimateContextTokens(
  messages: Message[],
  live: LiveState | null,
  summary: ChatSummary | null
): number {
  let chars = 0
  let visible = messages
  if (summary) {
    const cutoff = summary.coveredMessageId
      ? messages.findIndex((message) => message.id === summary.coveredMessageId)
      : -1
    if (!summary.coveredMessageId || cutoff >= 0) {
      if (cutoff >= 0) visible = messages.slice(cutoff + 1)
      chars += summary.summary.length + MESSAGE_OVERHEAD_CHARS
    }
  }
  for (const message of visible) {
    chars += message.content.length + MESSAGE_OVERHEAD_CHARS
    if (message.toolCalls) chars += JSON.stringify(message.toolCalls).length
  }
  if (live) {
    chars += live.content.length
    for (const tool of live.tools) {
      chars += tool.arguments.length + (tool.output?.length ?? 0)
    }
  }
  return Math.ceil(chars / 4)
}

const SPECIAL_ARG_KEYS = new Set([
  // Sensitive browser arguments are never rendered verbatim: typed text may
  // be a password, cookie/storage values are secrets, and evaluate scripts
  // can embed credentials. describeTool shows only redacted previews.
  'text',
  'value',
  'expression',
  'script',
  'cookies',
  'items',
  'fields',
  'values',
  'option_value',
  'prompt_text',
  'path',
  'paths',
  'query',
  'pattern',
  'match',
  'type',
  'old_string',
  'new_string',
  'patch',
  'content',
  'command',
  'from',
  'to',
  'message',
  'remote',
  'branch',
  'action',
  'staged',
  'ref',
  'file',
  'stat_only'
])

function splitLines(text: string): string[] {
  return text.replace(/\r\n/g, '\n').split('\n')
}

function DiffLines({
  lines,
  kind,
  startLine = 1
}: {
  lines: string[]
  kind: 'add' | 'del'
  startLine?: number
}) {
  return (
    <>
      {lines.map((line, index) => (
        <div className={`diff-line ${kind}`} key={`${kind}-${index}`}>
          <span className="diff-num">{startLine + index}</span>
          <span className="diff-sign">{kind === 'add' ? '+' : '-'}</span>
          <span className="diff-text">{line || ' '}</span>
        </div>
      ))}
    </>
  )
}

function changedLine(output?: string): number {
  const match = /\bline (\d+)\b/i.exec(output ?? '')
  return match ? Number(match[1]) : 1
}

function formatArgValue(value: unknown): string {
  if (typeof value === 'string') return value
  if (value === null || value === undefined) return ''
  if (typeof value === 'object') return JSON.stringify(value, null, 2)
  return String(value)
}

function parseSkillOutput(output?: string): { name: string; description: string; body: string } | null {
  const text = output?.trim()
  if (!text || !text.startsWith('<skill')) return null
  const openEnd = text.indexOf('>')
  if (openEnd === -1) return null
  const openTag = text.slice(0, openEnd + 1)
  const closeStart = text.lastIndexOf('</skill>')
  const body = text.slice(openEnd + 1, closeStart > openEnd ? closeStart : text.length).trim()
  const attr = (key: string): string => {
    const match = new RegExp(`${key}="([^"]*)"`, 'i').exec(openTag)
    return match ? match[1] : ''
  }
  return { name: attr('name'), description: attr('description'), body }
}

function ToolCard({
  name,
  args,
  output,
  thought,
  ok,
  durationMs,
  running,
  rootPath = '',
  projectId
}: {
  name: string
  args: string
  output?: string
  thought?: string
  ok?: boolean
  durationMs?: number
  running?: boolean
  rootPath?: string
  projectId?: string
}) {
  const parsedArgs = parseToolArgs(args)
  const skillName = name === 'use_skill' ? argsString(parsedArgs, 'name') : ''
  const label = skillName ? `Skill ${skillName}` : toolLabel(name, running)
  const { primary, detail } = describeTool(name, parsedArgs, rootPath || undefined)
  const rawPath = argsString(parsedArgs, 'path')
  const rawFrom = argsString(parsedArgs, 'from')
  const rawTo = argsString(parsedArgs, 'to')
  const fullPath = rawPath ? (rootPath ? absolutePath(rootPath, rawPath) : detail) : ''
  const fullFrom = rawFrom ? absolutePath(rootPath, rawFrom) : ''
  const fullTo = rawTo ? absolutePath(rootPath, rawTo) : ''
  const location =
    fullPath ||
    (rootPath &&
    ['grep', 'glob', 'find_files', 'tree', 'list_dir', 'run_shell', 'git_status', 'git_diff', 'git_log'].includes(name)
      ? rootPath
      : '')
  const oldString = typeof parsedArgs.old_string === 'string' ? parsedArgs.old_string : ''
  const newString = typeof parsedArgs.new_string === 'string' ? parsedArgs.new_string : ''
  const content = typeof parsedArgs.content === 'string' ? parsedArgs.content : ''
  const command = argsString(parsedArgs, 'command')
  const pattern = argsString(parsedArgs, 'pattern')
  const query = argsString(parsedArgs, 'query')
  const extraArgs = Object.entries(parsedArgs).filter(([key]) => !SPECIAL_ARG_KEYS.has(key))
  const isMetadataResult = [
    'edit_file',
    'write_file',
    'apply_patch',
    'append_file',
    'create_dir',
    'copy_file',
    'delete_file',
    'move_file'
  ].includes(name)
  const skillOutput = name === 'use_skill' ? parseSkillOutput(output) : null
  const parsedMediaOutput = parseMediaMarkers(output)
  const mediaMarkers = parsedMediaOutput.markers
  const displayOutput = mediaMarkers.length > 0 ? parsedMediaOutput.text : output
  const suppressEmptyOutput = mediaMarkers.length > 0 && !displayOutput
  const editStartLine = changedLine(output)
  const addedLines = content ? splitLines(content).length : 0
  const [outputView, setOutputView] = useState<'terminal' | 'markdown'>('terminal')
  const [mediaCollapsed, setMediaCollapsed] = useState(false)
  const mediaOpen = mediaMarkers.length > 0 ? !mediaCollapsed : undefined

  return (
    <details
      className={`tool-card ${running ? 'running' : ok === false ? 'failed' : 'done'}`}
      open={mediaOpen}
      onToggle={(event) => {
        if (mediaMarkers.length === 0) return
        setMediaCollapsed(!event.currentTarget.open)
      }}
    >
      <summary>
        <span className={`tool-status${running ? ' is-running' : ''}`}>{label}</span>
        {(primary || detail) && (
          <span className="tool-target" title={[primary, detail].filter(Boolean).join(' ')}>
            {primary && <span className="tool-target-name">{primary}</span>}
            {detail && <span className="tool-target-path">{shortenPath(detail)}</span>}
          </span>
        )}
        {typeof durationMs === 'number' && <span className="tool-time">{durationMs} ms</span>}
      </summary>
      <div className="tool-body">
        {thought?.trim() && (
          <div className="tool-thought">
            <div className="tool-label">Thought at this step</div>
            <pre className="thinking-context">{thought.trim()}</pre>
          </div>
        )}

        {location && (
          <div className="tool-file-path" title={location}>
            {location}
          </div>
        )}

        {name === 'edit_file' && (oldString || newString) && (
          <div className="tool-diff" role="group" aria-label="File changes">
            {oldString && (
              <DiffLines lines={splitLines(oldString)} kind="del" startLine={editStartLine} />
            )}
            {newString && (
              <DiffLines lines={splitLines(newString)} kind="add" startLine={editStartLine} />
            )}
          </div>
        )}

        {name === 'write_file' && content && (
          <>
            <div className="tool-label">
              new content · {addedLines} {addedLines === 1 ? 'line' : 'lines'}
            </div>
            <div className="tool-diff" role="group" aria-label="New file content">
              <DiffLines lines={splitLines(content)} kind="add" />
            </div>
          </>
        )}

        {name === 'delete_file' && fullPath && (
          <div className="tool-diff" role="group" aria-label="Deleted file">
            <div className="diff-line del">
              <span className="diff-sign">-</span>
              <span className="diff-text">{fullPath}</span>
            </div>
          </div>
        )}

        {name === 'move_file' && (fullFrom || fullTo) && (
          <div className="tool-diff" role="group" aria-label="Moved file">
            {fullFrom && (
              <div className="diff-line del">
                <span className="diff-sign">-</span>
                <span className="diff-text">{fullFrom}</span>
              </div>
            )}
            {fullTo && (
              <div className="diff-line add">
                <span className="diff-sign">+</span>
                <span className="diff-text">{fullTo}</span>
              </div>
            )}
          </div>
        )}

        {name === 'run_shell' && command && (
          <div className="tool-command">
            <span className="tool-command-prompt">$</span>
            <code>{command}</code>
          </div>
        )}

        {(name === 'grep' || name === 'glob' || name === 'find_files') && (pattern || query) && (
          <div className="tool-arg-row">
            <span className="tool-arg-key">{name === 'find_files' ? 'query' : 'pattern'}</span>
            <code className="tool-inline-code">{name === 'find_files' ? query : pattern}</code>
          </div>
        )}

        {extraArgs.length > 0 && (
          <div className="tool-args">
            {extraArgs.map(([key, value]) => (
              <div className="tool-arg-row" key={key}>
                <span className="tool-arg-key">{key}</span>
                <span className="tool-arg-value">{formatArgValue(value)}</span>
              </div>
            ))}
          </div>
        )}

        {mediaMarkers.length > 0 && <MediaGallery markers={mediaMarkers} projectId={projectId} />}

        {output !== undefined &&
          !suppressEmptyOutput &&
          (skillOutput ? (
            <>
              <div className="tool-label">skill instructions</div>
              {skillOutput.description && (
                <p className="tool-skill-description">{skillOutput.description}</p>
              )}
              <div className="tool-markdown">
                <Markdown text={skillOutput.body || '(empty)'} />
              </div>
            </>
          ) : isMetadataResult ? (
            <div className={`tool-note ${ok === false ? 'error' : 'ok'}`}>{displayOutput || '(empty)'}</div>
          ) : (
            <>
              <div className="tool-output-head">
                <span className="tool-label">output</span>
                <span className="tool-view-toggle" role="group" aria-label="Output view">
                  <button
                    type="button"
                    className={outputView === 'terminal' ? 'active' : ''}
                    onClick={() => setOutputView('terminal')}
                    title="Terminal view with ANSI colours"
                  >
                    Terminal
                  </button>
                  <button
                    type="button"
                    className={outputView === 'markdown' ? 'active' : ''}
                    onClick={() => setOutputView('markdown')}
                    title="Markdown view"
                  >
                    Markdown
                  </button>
                </span>
              </div>
              {outputView === 'markdown' ? (
                <div className="tool-markdown">
                  <Markdown text={displayOutput || '(empty)'} />
                </div>
              ) : (
                <TerminalOutput
                  text={displayOutput || '(empty)'}
                  className="tool-output"
                  error={ok === false}
                />
              )}
            </>
          ))}
      </div>
    </details>
  )
}

function DelegateCard({
  args,
  output,
  running,
  record,
  modelLabel,
  onOpen
}: {
  args: string
  output?: string
  running?: boolean
  record?: SubagentRecord
  modelLabel?: string
  onOpen: () => void
}) {
  const parsedArgs = parseToolArgs(args)
  const role = record?.role || argsString(parsedArgs, 'role') || 'general'
  const task = record?.task || argsString(parsedArgs, 'task')
  const status = delegateStatus(record, output, Boolean(running))
  const statusLabel =
    status === 'running'
      ? record && record.steps > 0
        ? record.maxSteps > 0
          ? `step ${record.steps}/${record.maxSteps}`
          : `step ${record.steps}`
        : 'working'
      : ''
  const durationLabel = record?.durationMs ? formatDuration(record.durationMs) : ''
  const stepsLabel =
    record && record.steps > 0 ? `${record.steps} ${record.steps === 1 ? 'step' : 'steps'}` : ''
  const metaItems = [
    modelLabel ? { key: 'model', label: modelLabel, title: modelLabel } : null,
    durationLabel ? { key: 'duration', label: durationLabel, title: 'Time taken' } : null,
    stepsLabel ? { key: 'steps', label: stepsLabel, title: 'Steps' } : null
  ].filter((item): item is { key: string; label: string; title: string } => item !== null)
  return (
    <div
      className={`subagent-card ${status} delegate-card`}
      role="button"
      tabIndex={0}
      onClick={onOpen}
      onKeyDown={(event) => {
        if (event.key === 'Enter' || event.key === ' ') {
          event.preventDefault()
          onOpen()
        }
      }}
      title="Open subagent details"
    >
      <div className="subagent-head">
        <span className={`subagent-role ${role}`}>{subagentRoleLabel(role)}</span>
        {status === 'running' && (
          <span className="subagent-status">{statusLabel}</span>
        )}
      </div>
      <div className="subagent-task" title={task}>
        {task}
      </div>
      {metaItems.length > 0 && (
        <div className="subagent-meta">
          {metaItems.map((item) => (
            <span className="subagent-meta-item" key={item.key} title={item.title}>
              {item.label}
            </span>
          ))}
        </div>
      )}
      {status === 'running' && record?.content.trim() && (
        <div className="subagent-body">
          <Markdown text={record.content} />
        </div>
      )}
    </div>
  )
}

function SubagentCopyIcon() {
  return (
    <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.9" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
      <rect x="9" y="9" width="11" height="11" rx="2" />
      <path d="M5 15H4a1 1 0 0 1-1-1V4a1 1 0 0 1 1-1h10a1 1 0 0 1 1 1v1" />
    </svg>
  )
}

function SubagentCheckIcon() {
  return (
    <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2.2" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
      <path d="m5 12 4 4L19 6" />
    </svg>
  )
}

function SubagentCopyButton({ text, label }: { text: string; label: string }) {
  const [copied, setCopied] = useState(false)
  const timer = useRef<number | null>(null)
  useEffect(() => {
    return () => {
      if (timer.current !== null) window.clearTimeout(timer.current)
    }
  }, [])
  const copy = async () => {
    if (!text) return
    try {
      await copyText(text)
      setCopied(true)
      if (timer.current !== null) window.clearTimeout(timer.current)
      timer.current = window.setTimeout(() => setCopied(false), 1600)
    } catch {
      setCopied(false)
    }
  }
  return (
    <button
      type="button"
      className={`subagent-section-copy ${copied ? 'copied' : ''}`}
      onClick={() => void copy()}
      disabled={!text}
      aria-label={copied ? 'Copied to clipboard' : label}
      title={copied ? 'Copied' : label}
    >
      {copied ? <SubagentCheckIcon /> : <SubagentCopyIcon />}
      <span>{copied ? 'Copied' : 'Copy'}</span>
    </button>
  )
}

function SubagentSummaryPage({
  role,
  status,
  statusLabel,
  contextTokens,
  contextWindow,
  contextPercent,
  summary,
  summaryBusy,
  summaryError,
  onBack
}: {
  role: string
  status: 'running' | 'done' | 'error'
  statusLabel: string
  contextTokens: number
  contextWindow: number
  contextPercent: number
  summary: SubagentContextSummary | null
  summaryBusy: boolean
  summaryError: string | null
  onBack: () => void
}) {
  return (
    <section
      className="prompt-page subagent-page summary-page subagent-summary-page"
      aria-label="Subagent context summary"
    >
      <div className="prompt-page-inner summary-page-inner">
        <div className="prompt-page-head">
          <button
            type="button"
            className="prompt-page-back"
            onClick={onBack}
            aria-label="Back to subagent"
            title="Back to subagent"
          >
            <ArrowLeftIcon />
          </button>
          <div className="prompt-page-heading">
            <h2>
              <span className={`subagent-role ${role}`}>{subagentRoleLabel(role)}</span>
              <span>Context summary</span>
            </h2>
            <p>
              {formatTokens(contextTokens)} / {formatTokens(contextWindow)} tokens · {contextPercent}%
              of context window
            </p>
          </div>
          <span className={`subagent-page-status ${status}`}>{statusLabel}</span>
        </div>

        {summaryError && (
          <div className="error-banner summary-page-error" role="alert">
            <span>Summary failed: {summaryError}</span>
          </div>
        )}

        {summaryBusy && (
          <div className="summary-page-working" role="status" aria-live="polite">
            <span className="summary-page-spinner" aria-hidden="true" />
            <div>
              <strong>Summarizing subagent context…</strong>
              <span>AI is creating a handoff summary so this subagent can continue in a fresh context window.</span>
            </div>
          </div>
        )}

        {summary ? (
          <div className={`summary-page-card${summaryBusy ? ' is-busy' : ''}`}>
            <div className="summary-page-meta">
              <span className="chat-summary-badge">Summary</span>
              <span>AI generated</span>
              <span className="summary-page-meta-right">Updated {summaryTime(summary.updatedAt)}</span>
            </div>
            <div className="summary-page-coverage">
              {summary.coveredMessages > 0
                ? `Covers ${summary.coveredMessages} of ${summary.totalMessages} ${
                    summary.totalMessages === 1 ? 'message' : 'messages'
                  }`
                : `Covers earlier messages · ${summary.totalMessages} total`}
              {' · '}
              {formatTokens(contextTokens)} / {formatTokens(contextWindow)} context
            </div>
            <div className="summary-page-text">
              <Markdown text={summary.summary} />
            </div>
          </div>
        ) : !summaryBusy ? (
          <div className="summary-page-empty">
            <SummaryIcon />
            <strong>No summary created yet</strong>
            <p>
              When this subagent&apos;s context window gets full, AI automatically creates a handoff
              summary here and continues from it.
            </p>
          </div>
        ) : null}
      </div>
    </section>
  )
}

function SubagentPage({
  args,
  output,
  record,
  models,
  rootPath,
  projectId,
  streaming,
  defaultContextWindow,
  summaryOpen,
  onOpenSummary,
  onBackSummary,
  onBack
}: {
  args: string
  output?: string
  record?: SubagentRecord
  models: ModelEntry[]
  rootPath: string
  projectId?: string
  streaming: boolean
  defaultContextWindow: number
  summaryOpen: boolean
  onOpenSummary: () => void
  onBackSummary: () => void
  onBack: () => void
}) {
  const parsedArgs = parseToolArgs(args)
  const role = record?.role || argsString(parsedArgs, 'role') || 'general'
  const task = record?.task || argsString(parsedArgs, 'task')
  const modelId = record?.modelId ?? ''
  const modelLabel = modelId ? models.find((model) => model.id === modelId)?.name : undefined
  const status = delegateStatus(record, output, streaming)
  const statusLabel = status === 'running' ? 'Running' : status === 'done' ? 'Complete' : 'Failed'
  const report = record?.summary.trim() || delegateReportText(output)
  const tools = record?.tools ?? []
  const steps = record?.steps ?? 0
  const modelContextWindow = modelId
    ? models.find((model) => model.id === modelId)?.contextWindow
    : undefined
  const contextWindow =
    record?.contextWindow && record.contextWindow > 0
      ? record.contextWindow
      : modelContextWindow && modelContextWindow > 0
        ? modelContextWindow
        : defaultContextWindow > 0
          ? defaultContextWindow
          : DEFAULT_CONTEXT_WINDOW
  const contextTokens =
    typeof record?.contextTokens === 'number' && record.contextTokens > 0
      ? record.contextTokens
      : estimateSubagentContextTokens(record, task)
  const contextRatio = contextWindow > 0 ? contextTokens / contextWindow : 0
  const contextPercent = Math.max(0, Math.round(contextRatio * 100))
  const contextLevel =
    contextRatio >= CONTEXT_DANGER_RATIO ? 'red' : contextRatio >= CONTEXT_WARNING_RATIO ? 'yellow' : 'green'
  const summaryBusy = Boolean(record?.summaryBusy)
  const contextSummary = record?.contextSummary ?? null

  if (summaryOpen) {
    return (
      <SubagentSummaryPage
        role={role}
        status={status}
        statusLabel={statusLabel}
        contextTokens={contextTokens}
        contextWindow={contextWindow}
        contextPercent={contextPercent}
        summary={contextSummary}
        summaryBusy={summaryBusy}
        summaryError={record?.summaryError ?? null}
        onBack={onBackSummary}
      />
    )
  }

  return (
    <section className="prompt-page subagent-page" aria-label="Subagent details">
      <div className="prompt-page-inner">
        <div className="prompt-page-head">
          <button
            type="button"
            className="prompt-page-back"
            onClick={onBack}
            aria-label="Back to chat"
            title="Back to chat"
          >
            <ArrowLeftIcon />
          </button>
          <div className="prompt-page-heading">
            <h2>
              <span className={`subagent-role ${role}`}>{subagentRoleLabel(role)}</span>
              <span className="subagent-page-title">{clipPromptText(task || 'Subagent task', 80)}</span>
            </h2>
            <p>
              {statusLabel}
              {steps > 0 && ` · ${steps} ${steps === 1 ? 'step' : 'steps'}`}
              {tools.length > 0 && ` · ${tools.length} ${tools.length === 1 ? 'tool' : 'tools'}`}
              {record?.durationMs ? ` · ${formatDuration(record.durationMs)}` : ''}
              {modelLabel ? ` · ${modelLabel}` : ''}
            </p>
          </div>
          <div className="subagent-page-head-actions">
            <button
              type="button"
              className={`context-meter ${contextLevel}${summaryBusy ? ' summarizing' : ''}`}
              onClick={onOpenSummary}
              title={`Estimated context usage: ${contextTokens.toLocaleString()} of ${contextWindow.toLocaleString()} tokens (${contextPercent}%)${
                contextSummary ? '. Older messages are represented by the subagent summary.' : ''
              } Click to view the subagent context summary.`}
              aria-label={`Subagent context usage ${contextPercent}%. Open context summary`}
              aria-expanded={summaryOpen}
              aria-busy={summaryBusy}
            >
              <span className="context-meter-value">
                {formatTokens(contextTokens)} / {formatTokens(contextWindow)}
              </span>
              <span className="context-meter-percent">{contextPercent}%</span>
            </button>
            <span className={`subagent-page-status ${status}`}>{statusLabel}</span>
          </div>
        </div>

        <div className="subagent-page-section">
          <div className="tool-output-head">
            <div className="tool-label">task</div>
            <SubagentCopyButton text={task} label="Copy task" />
          </div>
          <pre className="subagent-page-task">{task || '(empty)'}</pre>
        </div>

        {tools.length > 0 && (
          <div className="subagent-page-section">
            <div className="tool-label">
              subagent tools · {tools.length}
            </div>
            <div className="subagent-page-tools">
              {tools.map((tool) => (
                <ToolCard
                  key={tool.id}
                  name={tool.name}
                  args={tool.arguments}
                  output={tool.output}
                  ok={tool.status === 'running' ? undefined : tool.status === 'ok'}
                  durationMs={tool.durationMs}
                  running={tool.status === 'running'}
                  rootPath={rootPath}
                  projectId={projectId}
                />
              ))}
            </div>
          </div>
        )}

        <div className="subagent-page-section">
          <div className="tool-output-head">
            <div className="tool-label">final report</div>
            <SubagentCopyButton text={report} label="Copy final report" />
          </div>
          {report ? (
            <div className="tool-markdown subagent-page-report">
              <Markdown text={report} />
            </div>
          ) : status === 'running' ? (
            <p className="muted">The subagent is still working…</p>
          ) : (
            <p className="muted">(no report)</p>
          )}
        </div>
      </div>
    </section>
  )
}

function MenuIcon() {
  return (
    <svg
      className="menu-icon"
      viewBox="0 0 24 24"
      fill="none"
      stroke="currentColor"
      strokeWidth="2"
      strokeLinecap="round"
      aria-hidden="true"
    >
      <path d="M3 6h18" />
      <path d="M3 12h13" />
      <path d="M3 18h8" />
    </svg>
  )
}

function FilesIcon() {
  return (
    <svg
      className="menu-icon"
      viewBox="0 0 24 24"
      fill="none"
      stroke="currentColor"
      strokeWidth="2"
      strokeLinecap="round"
      strokeLinejoin="round"
      aria-hidden="true"
    >
      <path d="M3 7a2 2 0 0 1 2-2h4l2 2h8a2 2 0 0 1 2 2v8a2 2 0 0 1-2 2H5a2 2 0 0 1-2-2Z" />
    </svg>
  )
}

function PreviewIcon() {
  return (
    <svg
      className="preview-icon"
      viewBox="0 0 24 24"
      fill="none"
      stroke="currentColor"
      strokeWidth="1.8"
      strokeLinecap="round"
      strokeLinejoin="round"
      aria-hidden="true"
    >
      <rect x="2.5" y="4" width="19" height="14" rx="2" />
      <path d="M2.5 8h19" />
      <path d="M8 21h8" />
      <path d="M12 18v3" />
      <circle cx="5.5" cy="6" r="0.6" fill="currentColor" />
      <circle cx="7.5" cy="6" r="0.6" fill="currentColor" />
    </svg>
  )
}

function AndroidIcon() {
  return (
    <svg
      className="preview-icon"
      viewBox="0 0 24 24"
      fill="none"
      stroke="currentColor"
      strokeWidth="1.8"
      strokeLinecap="round"
      strokeLinejoin="round"
      aria-hidden="true"
    >
      <rect x="7" y="2.5" width="10" height="19" rx="2" />
      <path d="M10.5 5h3" />
      <circle cx="12" cy="18.6" r="0.7" fill="currentColor" />
    </svg>
  )
}

function ChevronLeftIcon() {
  return (
    <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2.2" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
      <path d="m15 18-6-6 6-6" />
    </svg>
  )
}

function ChevronRightIcon() {
  return (
    <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2.2" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
      <path d="m9 18 6-6-6-6" />
    </svg>
  )
}

function ArrowLeftIcon() {
  return (
    <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
      <path d="M19 12H5" />
      <path d="m12 19-7-7 7-7" />
    </svg>
  )
}

function SearchIcon() {
  return (
    <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
      <circle cx="11" cy="11" r="7" />
      <path d="m20 20-4-4" />
    </svg>
  )
}

function AllPromptsIcon() {
  return (
    <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
      <rect x="3" y="4" width="18" height="5" rx="1.5" />
      <rect x="3" y="12" width="18" height="5" rx="1.5" />
      <path d="M7 19h10" />
    </svg>
  )
}

function MoreDotsIcon() {
  return (
    <svg viewBox="0 0 24 24" fill="currentColor" aria-hidden="true">
      <circle cx="5" cy="12" r="1.8" />
      <circle cx="12" cy="12" r="1.8" />
      <circle cx="19" cy="12" r="1.8" />
    </svg>
  )
}

function TrashIcon() {
  return (
    <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
      <path d="M3 6h18" />
      <path d="M8 6V4a1 1 0 0 1 1-1h6a1 1 0 0 1 1 1v2" />
      <path d="M19 6l-1 14a1 1 0 0 1-1 1H7a1 1 0 0 1-1-1L5 6" />
      <path d="M10 11v5" />
      <path d="M14 11v5" />
    </svg>
  )
}

function WarningIcon() {
  return (
    <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
      <path d="M10.3 3.6 1.9 18a2 2 0 0 0 1.7 3h16.8a2 2 0 0 0 1.7-3L13.7 3.6a2 2 0 0 0-3.4 0Z" />
      <path d="M12 9v4" />
      <path d="M12 17h.01" />
    </svg>
  )
}

function SummaryIcon() {
  return (
    <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.8" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
      <path d="M5 4.5h14A1.5 1.5 0 0 1 20.5 6v12a1.5 1.5 0 0 1-1.5 1.5H5A1.5 1.5 0 0 1 3.5 18V6A1.5 1.5 0 0 1 5 4.5Z" />
      <path d="M7 9h10" />
      <path d="M7 12.5h10" />
      <path d="M7 16h6" />
    </svg>
  )
}

function ThoughtBlock({ reasoning, thinking }: { reasoning: string; thinking: boolean }) {
  return (
    <details className={`tool-card thought-card ${thinking ? 'running' : 'done'}`}>
      <summary title={thinking ? 'AI is thinking' : 'Show AI thought for this step'}>
        <span className={`tool-status${thinking ? ' is-running' : ''}`}>
          {thinking ? 'Thinking' : 'Thought'}
        </span>
        {thinking && (
          <span className="thinking-dots" aria-hidden="true">
            <span>.</span>
            <span>.</span>
            <span>.</span>
          </span>
        )}
        <svg
          className="tool-chevron"
          viewBox="0 0 24 24"
          fill="none"
          stroke="currentColor"
          strokeWidth="2"
          strokeLinecap="round"
          strokeLinejoin="round"
          aria-hidden="true"
        >
          <path d="m6 9 6 6 6-6" />
        </svg>
      </summary>
      <div className="tool-body thought-body">
        <pre className="thinking-context">{reasoning.trim()}</pre>
      </div>
    </details>
  )
}

function failureBadge(failure: FailureInfo): string {
  if (failure.status) return `HTTP ${failure.status}`
  if (failure.code) return failure.code
  return 'ERROR'
}

function waitLabel(ms: number): string {
  if (ms <= 100) return 'now'
  return `${(ms / 1000).toFixed(ms < 10_000 ? 1 : 0)}s`
}

function FailureCard({ failure, onContinue }: { failure: FailureInfo; onContinue?: () => void }) {
  const attempts = failure.attempts ?? 0
  return (
    <div className="agent-failure" role="alert">
      <div className="agent-failure-head">
        <span className="agent-failure-code">{failureBadge(failure)}</span>
        <strong>{failure.title || 'Request failed'}</strong>
        {attempts > 1 && (
          <span className="agent-failure-attempts">
            {attempts} attempts
          </span>
        )}
      </div>
      <p className="agent-failure-message">{failure.message}</p>
      {failure.code && failure.status ? (
        <p className="agent-failure-meta">
          Provider code: <code>{failure.code}</code>
        </p>
      ) : null}
      {failure.retryAfterMs ? (
        <p className="agent-failure-meta">The provider asked to wait {waitLabel(failure.retryAfterMs)}.</p>
      ) : null}
      {failure.details && (
        <details className="agent-failure-details">
          <summary>Response details</summary>
          <pre>{failure.details}</pre>
        </details>
      )}
      {onContinue && (
        <div className="agent-failure-actions">
          <button type="button" className="btn ghost small" onClick={onContinue}>
            Continue
          </button>
        </div>
      )}
    </div>
  )
}

function RetryCard({ retry, now }: { retry: RetryStatus; now: number }) {
  const remaining = Math.max(0, retry.nextAt - now)
  const attemptLabel =
    retry.maxAttempts === null
      ? `retry ${retry.attempt}, unlimited`
      : `retry ${retry.attempt} of ${retry.maxAttempts}`
  return (
    <div className="agent-retry" role="status" aria-live="polite">
      <div className="agent-retry-head">
        <span className="agent-retry-badge">{retry.status ? `HTTP ${retry.status}` : 'RETRY'}</span>
        <strong>
          {remaining > 100 ? `Retrying in ${waitLabel(remaining)}` : 'Retrying now'} · {attemptLabel}
        </strong>
      </div>
      <p className="agent-retry-message">
        {retry.title ? `${retry.title}: ` : ''}
        {retry.message}
      </p>
    </div>
  )
}

function summaryTime(value: number): string {
  return new Date(value).toLocaleString(undefined, {
    month: 'short',
    day: 'numeric',
    hour: '2-digit',
    minute: '2-digit'
  })
}

function SummarySubpage({
  summary,
  summaryBusy,
  summaryError,
  contextTokens,
  contextWindow,
  contextPercent,
  coveredCount,
  messageCount,
  modelReady,
  stopConfirm,
  onBack,
  onRequestGenerate,
  onConfirmStopGenerate,
  onCancelStop,
  onDismissError,
  onSaveSummary,
  onDeleteSummary
}: {
  summary: ChatSummary | null
  summaryBusy: boolean
  summaryError: string | null
  contextTokens: number
  contextWindow: number
  contextPercent: number
  coveredCount: number
  messageCount: number
  modelReady: boolean
  stopConfirm: boolean
  onBack: () => void
  onRequestGenerate: () => void
  onConfirmStopGenerate: () => void
  onCancelStop: () => void
  onDismissError: () => void
  onSaveSummary: (text: string) => Promise<void>
  onDeleteSummary: () => void
}) {
  const [editing, setEditing] = useState(false)
  const [draft, setDraft] = useState(summary?.summary ?? '')
  const [saving, setSaving] = useState(false)
  const [editError, setEditError] = useState<string | null>(null)

  useEffect(() => {
    if (!editing) setDraft(summary?.summary ?? '')
  }, [summary?.summary, editing])

  useEffect(() => {
    if (!summaryBusy || !editing) return
    setDraft(summary?.summary ?? '')
    setEditError(null)
    setEditing(false)
  }, [summaryBusy, editing, summary?.summary])

  useEffect(() => {
    setEditing(false)
    setEditError(null)
  }, [summary?.chatId])

  const save = () => {
    const text = draft.trim()
    if (!text) {
      setEditError('Summary cannot be empty.')
      return
    }
    setSaving(true)
    setEditError(null)
    void onSaveSummary(text)
      .then(() => setEditing(false))
      .catch((caught) => setEditError(caught instanceof Error ? caught.message : String(caught)))
      .finally(() => setSaving(false))
  }

  const generateDisabled = summaryBusy || !modelReady || messageCount === 0
  const generateTitle = !modelReady
    ? 'Select a model before generating a summary'
    : messageCount === 0
      ? 'Send a prompt before generating a summary'
      : summary
        ? 'Regenerate the conversation summary from the chat history'
        : 'Generate a handoff summary from the chat history'

  return (
    <section className="prompt-page summary-page" aria-label="Conversation summary">
      <div className="prompt-page-inner summary-page-inner">
        <div className="prompt-page-head">
          <button
            type="button"
            className="prompt-page-back"
            onClick={onBack}
            aria-label="Back to chat"
            title="Back to chat"
          >
            <ArrowLeftIcon />
          </button>
          <div className="prompt-page-heading">
            <h2>Context summary</h2>
            <p>
              {formatTokens(contextTokens)} / {formatTokens(contextWindow)} tokens · {contextPercent}%
              of context window
            </p>
          </div>
          <button
            type="button"
            className={`btn small summary-page-generate${summary ? '' : ' primary'}`}
            onClick={onRequestGenerate}
            disabled={generateDisabled}
            title={generateTitle}
          >
            {summaryBusy ? 'Summarizing…' : summary ? 'Regenerate' : 'Generate summary'}
          </button>
        </div>

        {summaryError && (
          <div className="error-banner with-action summary-page-error" role="alert">
            <span>Summary failed: {summaryError}</span>
            <button type="button" className="btn ghost small" onClick={onDismissError}>
              Dismiss
            </button>
          </div>
        )}

        {stopConfirm && (
          <div className="prompt-delete-warning summary-stop-confirm" role="alertdialog" aria-label="Stop AI and generate summary">
            <WarningIcon />
            <div>
              <strong>AI is running on this chat</strong>
              <p>
                Stop the current run and start generating a summary? The run will be cancelled before
                the summary is created.
              </p>
              <div className="summary-stop-actions">
                <button type="button" className="btn ghost small" onClick={onCancelStop}>
                  Cancel
                </button>
                <button type="button" className="btn primary small" onClick={onConfirmStopGenerate}>
                  Stop AI &amp; generate summary
                </button>
              </div>
            </div>
          </div>
        )}

        {summaryBusy && (
          <div className="summary-page-working" role="status" aria-live="polite">
            <span className="summary-page-spinner" aria-hidden="true" />
            <div>
              <strong>Summarizing chat…</strong>
              <span>AI is creating a handoff summary for the context window.</span>
            </div>
          </div>
        )}

        {summary ? (
          <div className={`summary-page-card${summaryBusy ? ' is-busy' : ''}`}>
            <div className="summary-page-meta">
              <span className="chat-summary-badge">Summary</span>
              <span>AI generated</span>
              <span className="summary-page-meta-right">Updated {summaryTime(summary.updatedAt)}</span>
            </div>
            <div className="summary-page-coverage">
              {coveredCount > 0
                ? `Covers ${coveredCount} of ${messageCount} ${messageCount === 1 ? 'message' : 'messages'}`
                : `Covers earlier messages · ${messageCount} total`}
              {' · '}
              {formatTokens(contextTokens)} / {formatTokens(contextWindow)} context
            </div>
            {editError && <div className="error-banner small">{editError}</div>}
            {editing ? (
              <>
                <textarea
                  className="chat-summary-editor summary-page-editor"
                  value={draft}
                  onChange={(event) => setDraft(event.target.value)}
                  rows={16}
                  spellCheck={false}
                  aria-label="Conversation summary"
                />
                <div className="summary-page-actions">
                  <button
                    type="button"
                    className="btn ghost small"
                    onClick={() => {
                      setDraft(summary.summary)
                      setEditError(null)
                      setEditing(false)
                    }}
                    disabled={saving}
                  >
                    Cancel
                  </button>
                  <button
                    type="button"
                    className="btn primary small"
                    onClick={save}
                    disabled={saving || !draft.trim()}
                  >
                    {saving ? 'Saving…' : 'Save summary'}
                  </button>
                </div>
              </>
            ) : (
              <>
                <div className="summary-page-text">
                  <Markdown text={summary.summary} />
                </div>
                <div className="summary-page-actions">
                  <button
                    type="button"
                    className="btn ghost small"
                    onClick={() => setEditing(true)}
                    disabled={summaryBusy}
                  >
                    Edit
                  </button>
                  <button
                    type="button"
                    className="btn danger small"
                    onClick={onDeleteSummary}
                    disabled={summaryBusy}
                  >
                    Remove
                  </button>
                </div>
              </>
            )}
          </div>
        ) : !summaryBusy ? (
          <div className="summary-page-empty">
            <SummaryIcon />
            <strong>No summary created yet</strong>
            <p>
              When the context window gets full, AI automatically creates a handoff summary here.
              You can also generate one now from the button in the top right.
            </p>
          </div>
        ) : null}
      </div>
    </section>
  )
}

function MessageSkeleton() {
  return (
    <div className="skeleton-stack" role="status" aria-label="Loading messages" aria-busy="true">
      <div className="skeleton skeleton-message" style={{ width: '62%', marginLeft: 'auto' }} />
      <div className="skeleton skeleton-line" style={{ width: '84%' }} />
      <div className="skeleton skeleton-line" style={{ width: '70%' }} />
      <div className="skeleton skeleton-line" style={{ width: '48%' }} />
      <div className="skeleton skeleton-message" style={{ width: '76%' }} />
    </div>
  )
}

export function ChatView({
  project,
  chat,
  messages,
  models,
  modelId,
  chatExtensions,
  summary,
  summaryBusy,
  summaryError,
  live,
  subagentRecords,
  streaming,
  steps,
  questions,
  onAnswerQuestion,
  loading,
  error,
  failure,
  retryStatus,
  onModelChange,
  onRunModeChange,
  onToggleChatExtension,
  onSaveSummary,
  onGenerateSummary,
  onDeleteSummary,
  onDismissSummaryError,
  onSend,
  onStop,
  onDeletePrompt,
  onOpenSidebar,
  onEditChat,
  rightSidebarOpen,
  onToggleRightSidebar,
  previewOpen,
  previewTone,
  onOpenPreview,
  androidOpen,
  androidTone,
  onOpenAndroid
}: {
  project: Project | null
  chat: Chat | null
  messages: Message[]
  models: ModelEntry[]
  modelId: string
  chatExtensions: ChatExtensionsState | null
  summary: ChatSummary | null
  summaryBusy: boolean
  summaryError: string | null
  live: LiveState | null
  subagentRecords: Record<string, SubagentRecord>
  streaming: boolean
  steps: RunStep[]
  questions: Question[]
  onAnswerQuestion: (questionId: string, answer: string) => Promise<void>
  loading: boolean
  error: string | null
  failure: FailureInfo | null
  retryStatus: RetryStatus | null
  onModelChange: (id: string) => void
  onRunModeChange: (mode: RunModeOptions) => void
  onToggleChatExtension: (kind: ExtensionKind, name: string, enabled: boolean) => Promise<void>
  onSaveSummary: (text: string) => Promise<void>
  onGenerateSummary: (options?: { stopRun?: boolean }) => Promise<void>
  onDeleteSummary: () => void
  onDismissSummaryError: () => void
  onSend: (content: string, options?: RunModeOptions) => void
  onStop: () => void
  onDeletePrompt: (messageId: string) => Promise<void>
  onOpenSidebar: () => void
  onEditChat: (chat: Chat) => void
  rightSidebarOpen: boolean
  onToggleRightSidebar: () => void
  previewOpen: boolean
  previewTone: 'idle' | 'ok' | 'starting' | 'error'
  onOpenPreview: () => void
  androidOpen: boolean
  androidTone: 'idle' | 'ok' | 'starting' | 'error'
  onOpenAndroid: () => void
}) {
  const [draft, setDraft] = useState('')
  const [runMode, setRunMode] = useState<RunModeOptions>(loadRunModeOptions)
  const [planText, setPlanText] = useState('')
  const [now, setNow] = useState(Date.now())
  const [activePromptId, setActivePromptId] = useState<string | null>(null)
  const [promptPageOpen, setPromptPageOpen] = useState(false)
  const [promptQuery, setPromptQuery] = useState('')
  const [promptScrollTick, setPromptScrollTick] = useState(0)
  const [pageDirection, setPageDirection] = useState<'next' | 'prev'>('next')
  const [tabMenu, setTabMenu] = useState<{
    id: string
    left: number
    top: number
  } | null>(null)
  const [deleteTarget, setDeleteTarget] = useState<PromptTab | null>(null)
  const [deleteOrigin, setDeleteOrigin] = useState<'chat' | 'prompt-page'>('chat')
  const [deletingPrompt, setDeletingPrompt] = useState(false)
  const [deleteError, setDeleteError] = useState<string | null>(null)
  const [summaryPageOpen, setSummaryPageOpen] = useState(false)
  const [summaryStopConfirm, setSummaryStopConfirm] = useState(false)
  const [agentModePageOpen, setAgentModePageOpen] = useState(false)
  const [subagentPageCallId, setSubagentPageCallId] = useState<string | null>(null)
  const [subagentSummaryOpen, setSubagentSummaryOpen] = useState(false)
  const bottomRef = useRef<HTMLDivElement | null>(null)
  const messagesRef = useRef<HTMLDivElement | null>(null)
  const stickToBottomRef = useRef(true)
  const composerRef = useRef<HTMLTextAreaElement | null>(null)
  const promptTabsRef = useRef<HTMLDivElement | null>(null)
  const promptTabRefs = useRef<Record<string, HTMLButtonElement | null>>({})
  const pendingPromptScrollRef = useRef<string | null>(null)
  const lastLatestPromptRef = useRef<string | null>(null)
  const rootPath = project?.path ?? ''

  useEffect(() => {
    if (!retryStatus) return
    setNow(Date.now())
    const timer = setInterval(() => setNow(Date.now()), 200)
    return () => clearInterval(timer)
  }, [retryStatus])

  useEffect(() => {
    setDraft('')
    setActivePromptId(null)
    setPromptPageOpen(false)
    setPromptQuery('')
    setTabMenu(null)
    setDeleteTarget(null)
    setDeleteError(null)
    setDeletingPrompt(false)
    setSummaryPageOpen(false)
    setSummaryStopConfirm(false)
    setAgentModePageOpen(false)
    setSubagentPageCallId(null)
    setSubagentSummaryOpen(false)
    pendingPromptScrollRef.current = null
    lastLatestPromptRef.current = null
  }, [chat?.id])

  useEffect(() => {
    const projectId = project?.id
    if (!projectId) {
      setPlanText('')
      return
    }
    let cancelled = false
    void api
      .readProjectFile(projectId, 'plan.md')
      .then((file) => {
        if (!cancelled) setPlanText(file.binary ? '' : file.content)
      })
      .catch(() => {
        if (!cancelled) setPlanText('')
      })
    return () => {
      cancelled = true
    }
  }, [project?.id, messages])

  useEffect(() => {
    const composer = composerRef.current
    if (!composer) return
    composer.style.height = 'auto'
    composer.style.height = `${Math.min(composer.scrollHeight, 220)}px`
  }, [draft])

  useEffect(() => {
    stickToBottomRef.current = true
  }, [chat?.id])

  useEffect(() => {
    if (!streaming || !stickToBottomRef.current) return
    bottomRef.current?.scrollIntoView({ behavior: 'smooth', block: 'end' })
  }, [messages, live?.content, live?.tools.length, streaming])

  const handleMessagesScroll = () => {
    const container = messagesRef.current
    if (!container) return
    const distance = container.scrollHeight - container.scrollTop - container.clientHeight
    stickToBottomRef.current = distance <= 96
  }

  const toolResults = useMemo(() => {
    const map = new Map<string, Message>()
    for (const message of messages) {
      if (message.role === 'tool' && message.toolCallId) map.set(message.toolCallId, message)
    }
    return map
  }, [messages])

  const hiddenToolCallIds = useMemo(() => {
    const ids = new Set<string>()
    for (const message of messages) {
      if (message.role !== 'assistant' || !message.toolCalls) continue
      for (const call of message.toolCalls) {
        if (
          call.function.name === 'update_plan' ||
          call.function.name === 'set_task_report' ||
          call.function.name === 'ask_question'
        ) {
          ids.add(call.id)
        }
      }
    }
    return ids
  }, [messages])

  const runReports = useMemo(
    () => buildRunReports({ messages, steps, streaming, loading, halted: Boolean(error), rootPath }),
    [messages, steps, streaming, loading, error, rootPath]
  )

  const messageGroups = useMemo(() => {
    const leading: Message[] = []
    const groups: Array<{ user: Message; messages: Message[]; report: RunReportEntry | null }> = []
    let current: (typeof groups)[number] | null = null
    for (const message of messages) {
      if (message.role === 'user') {
        current = { user: message, messages: [], report: null }
        groups.push(current)
      } else if (current) {
        current.messages.push(message)
      } else {
        leading.push(message)
      }
    }
    const reportsByUser = new Map(runReports.map((entry) => [entry.userMessageId, entry]))
    for (const group of groups) group.report = reportsByUser.get(group.user.id) ?? null
    return { leading, groups }
  }, [messages, runReports])

  const promptTabs = useMemo<PromptTab[]>(() => {
    const total = messageGroups.groups.length
    return messageGroups.groups.map((group, index) => {
      const report = group.report?.report ?? null
      const isLatest = index === total - 1
      const status: PromptTabStatus =
        isLatest && streaming ? 'running' : report?.status === 'stopped' ? 'stopped' : 'complete'
      const rawPrompt = plainPromptText(group.user.content)
      const fallbackTitle = report?.task ? plainPromptText(report.task) : ''
      const title = clipPromptText(rawPrompt || fallbackTitle || 'Untitled prompt', 96)
      let summary = report?.summary?.trim() ?? ''
      if (!summary) {
        for (let messageIndex = group.messages.length - 1; messageIndex >= 0; messageIndex -= 1) {
          const message = group.messages[messageIndex]
          if (message.role === 'assistant' && message.content.trim()) {
            summary = clipPromptText(plainPromptText(message.content), 220)
            break
          }
        }
      }
      if (!summary && status === 'running') summary = 'Working on this prompt…'
      const kind = report?.kind ?? 'task'
      const changes = (report?.changes ?? []).map((change) => ({
        action: change.action,
        path: change.path
      }))
      const searchText = [
        rawPrompt,
        title,
        summary,
        promptTabStatusLabel(status, kind),
        ...changes.map((change) => `${change.action} ${change.path}`)
      ]
        .join(' ')
        .toLowerCase()
      return {
        id: group.user.id,
        index: index + 1,
        title,
        rawPrompt: clipPromptText(rawPrompt, 240),
        summary,
        status,
        kind,
        steps: report?.steps ?? 0,
        tools: report?.tools ?? 0,
        files: report?.files ?? 0,
        durationMs: report?.durationMs ?? 0,
        contextTokens: estimatePromptTurnTokens(group.user, group.messages, isLatest ? live : null),
        changes,
        searchText
      }
    })
  }, [messageGroups, streaming, live])

  const latestPromptId = promptTabs.length > 0 ? promptTabs[promptTabs.length - 1].id : null

  useEffect(() => {
    const previous = lastLatestPromptRef.current
    lastLatestPromptRef.current = latestPromptId
    if (!latestPromptId) {
      setActivePromptId(null)
      return
    }
    setActivePromptId((current) => (!current || current === previous ? latestPromptId : current))
  }, [latestPromptId])

  useEffect(() => {
    if (promptPageOpen || !pendingPromptScrollRef.current) return
    pendingPromptScrollRef.current = null
    let second = 0
    const first = window.requestAnimationFrame(() => {
      second = window.requestAnimationFrame(() => {
        if (messagesRef.current) messagesRef.current.scrollTop = 0
      })
    })
    return () => {
      window.cancelAnimationFrame(first)
      window.cancelAnimationFrame(second)
    }
  }, [promptPageOpen, promptScrollTick])

  useEffect(() => {
    if (!activePromptId) return
    const container = promptTabsRef.current
    const tab = promptTabRefs.current[activePromptId]
    if (!container || !tab) return
    const containerRect = container.getBoundingClientRect()
    const tabRect = tab.getBoundingClientRect()
    if (tabRect.left < containerRect.left + 4 || tabRect.right > containerRect.right - 4) {
      tab.scrollIntoView({ behavior: 'smooth', inline: 'center', block: 'nearest' })
    }
  }, [activePromptId, promptTabs.length])

  useEffect(() => {
    if (tabMenu) {
      const closeMenu = (event: PointerEvent) => {
        const target = event.target as Element | null
        if (!target?.closest('[data-prompt-tab-menu-root]')) setTabMenu(null)
      }
      const closeOnScroll = () => setTabMenu(null)
      window.addEventListener('pointerdown', closeMenu)
      window.addEventListener('resize', closeOnScroll)
      window.addEventListener('scroll', closeOnScroll, true)
      return () => {
        window.removeEventListener('pointerdown', closeMenu)
        window.removeEventListener('resize', closeOnScroll)
        window.removeEventListener('scroll', closeOnScroll, true)
      }
    }
  }, [tabMenu])

  useEffect(() => {
    if (
      !promptPageOpen &&
      !deleteTarget &&
      !tabMenu &&
      !summaryPageOpen &&
      !summaryStopConfirm &&
      !agentModePageOpen &&
      !subagentPageCallId &&
      !subagentSummaryOpen
    )
      return
    const onKeyDown = (event: KeyboardEvent) => {
      if (event.key !== 'Escape') return
      if (tabMenu) {
        setTabMenu(null)
        return
      }
      if (deleteTarget) {
        setDeleteTarget(null)
        setDeleteError(null)
        setPromptPageOpen(deleteOrigin === 'prompt-page')
        return
      }
      if (summaryStopConfirm) {
        setSummaryStopConfirm(false)
        return
      }
      if (summaryPageOpen) {
        setSummaryPageOpen(false)
        return
      }
      if (agentModePageOpen) {
        setAgentModePageOpen(false)
        return
      }
      if (subagentPageCallId) {
        if (subagentSummaryOpen) {
          setSubagentSummaryOpen(false)
          return
        }
        setSubagentPageCallId(null)
        return
      }
      setPromptPageOpen(false)
    }
    window.addEventListener('keydown', onKeyDown)
    return () => window.removeEventListener('keydown', onKeyDown)
  }, [
    promptPageOpen,
    deleteTarget,
    deleteOrigin,
    tabMenu,
    summaryPageOpen,
    summaryStopConfirm,
    agentModePageOpen,
    subagentPageCallId,
    subagentSummaryOpen
  ])

  const persistedToolCallIds = useMemo(() => {
    const ids = new Set<string>()
    for (const message of messages) {
      if (message.role !== 'assistant' || !message.toolCalls) continue
      for (const call of message.toolCalls) ids.add(call.id)
    }
    return ids
  }, [messages])

  const recordsByParentCallId = useMemo(() => {
    const map = new Map<string, SubagentRecord>()
    for (const record of Object.values(subagentRecords)) {
      if (record.parentCallId) map.set(record.parentCallId, record)
    }
    return map
  }, [subagentRecords])

  const subagentPageData = useMemo(() => {
    if (!subagentPageCallId) return null
    for (const message of messages) {
      if (message.role !== 'assistant' || !message.toolCalls) continue
      const call = message.toolCalls.find((entry) => entry.id === subagentPageCallId)
      if (!call) continue
      return {
        args: call.function.arguments,
        output: toolResults.get(call.id)?.content,
        record: recordsByParentCallId.get(call.id)
      }
    }
    const liveTool = (live?.tools ?? []).find((tool) => tool.id === subagentPageCallId)
    if (!liveTool) return null
    return {
      args: liveTool.arguments,
      output: liveTool.output,
      record: recordsByParentCallId.get(liveTool.id)
    }
  }, [subagentPageCallId, messages, toolResults, recordsByParentCallId, live])

  const effectiveRunMode = useMemo(
    () => normalizeRunModeOptions(runMode, models),
    [runMode, models]
  )

  useEffect(() => {
    onRunModeChange(effectiveRunMode)
  }, [effectiveRunMode, onRunModeChange])

  const contextWindow = models.find((model) => model.id === modelId)?.contextWindow ?? DEFAULT_CONTEXT_WINDOW
  const contextTokens = useMemo(
    () => estimateContextTokens(messages, live, summary),
    [messages, live, summary]
  )
  const contextRatio = contextWindow > 0 ? contextTokens / contextWindow : 0
  const contextPercent = Math.max(0, Math.round(contextRatio * 100))
  const contextLevel =
    contextRatio >= CONTEXT_DANGER_RATIO ? 'red' : contextRatio >= CONTEXT_WARNING_RATIO ? 'yellow' : 'green'

  const visibleTools = (tools: LiveState['tools']) =>
    tools.filter(
      (tool) =>
        tool.name !== 'update_plan' &&
        tool.name !== 'set_task_report' &&
        tool.name !== 'ask_question' &&
        !persistedToolCallIds.has(tool.id)
    )

  const foundActiveIndex = promptTabs.findIndex((tab) => tab.id === activePromptId)
  const activePromptIndex = foundActiveIndex >= 0 ? foundActiveIndex : promptTabs.length - 1
  const activePrompt = activePromptIndex >= 0 ? promptTabs[activePromptIndex] : null
  const activeGroup = activePromptIndex >= 0 ? messageGroups.groups[activePromptIndex] : null
  const activeReportEntry = activeGroup?.report ?? null
  const activeReport = activeReportEntry?.report ?? null
  const isLatestActive = activePromptIndex >= 0 && activePromptIndex === messageGroups.groups.length - 1
  const canCompose = promptTabs.length === 0 || isLatestActive
  const filteredPromptTabs = useMemo(() => {
    const query = promptQuery.trim().toLowerCase()
    if (!query) return promptTabs
    return promptTabs.filter((tab) => tab.searchText.includes(query))
  }, [promptTabs, promptQuery])
  const tabMenuItem = tabMenu ? promptTabs.find((tab) => tab.id === tabMenu.id) ?? null : null
  const coveredCount = summary?.coveredMessageId
    ? messages.findIndex((message) => message.id === summary.coveredMessageId) + 1
    : 0

  const deleteBlocked = streaming || loading || summaryBusy

  const openSubagentPage = (callId: string) => {
    setSubagentPageCallId(callId)
    setSubagentSummaryOpen(false)
  }

  const closeSubagentPage = () => {
    setSubagentPageCallId(null)
    setSubagentSummaryOpen(false)
  }

  const selectPrompt = (id: string) => {
    const targetIndex = promptTabs.findIndex((tab) => tab.id === id)
    if (targetIndex >= 0 && activePromptIndex >= 0) {
      setPageDirection(targetIndex < activePromptIndex ? 'prev' : 'next')
    }
    stickToBottomRef.current = id === latestPromptId
    setTabMenu(null)
    setDeleteTarget(null)
    setDeleteError(null)
    setSummaryPageOpen(false)
    setSummaryStopConfirm(false)
    setAgentModePageOpen(false)
    setSubagentSummaryOpen(false)
    setPromptPageOpen(false)
    setActivePromptId(id)
    pendingPromptScrollRef.current = id
    setPromptScrollTick((tick) => tick + 1)
  }

  const toggleSummaryPage = () => {
    setTabMenu(null)
    setDeleteTarget(null)
    setDeleteError(null)
    setPromptPageOpen(false)
    setSummaryStopConfirm(false)
    setAgentModePageOpen(false)
    setSubagentSummaryOpen(false)
    setSummaryPageOpen((open) => !open)
  }

  const toggleAgentModePage = () => {
    setTabMenu(null)
    setDeleteTarget(null)
    setDeleteError(null)
    setPromptPageOpen(false)
    setSummaryPageOpen(false)
    setSummaryStopConfirm(false)
    setSubagentSummaryOpen(false)
    setAgentModePageOpen((open) => !open)
  }

  const runGenerateSummary = async (stopRun: boolean) => {
    setSummaryStopConfirm(false)
    try {
      await onGenerateSummary({ stopRun })
    } catch (caught) {
      const message = caught instanceof Error ? caught.message : String(caught)
      if (!stopRun && /(running|active run)/i.test(message)) setSummaryStopConfirm(true)
    }
  }

  const requestGenerateSummary = () => {
    if (summaryBusy || !modelId || promptTabs.length === 0) return
    if (streaming) {
      setSummaryStopConfirm(true)
      return
    }
    void runGenerateSummary(false)
  }

  const toggleTabMenu = (event: ReactMouseEvent<HTMLButtonElement>, tab: PromptTab) => {
    event.stopPropagation()
    if (tabMenu?.id === tab.id) {
      setTabMenu(null)
      return
    }
    const rect = event.currentTarget.getBoundingClientRect()
    const width = 176
    const left = Math.max(8, Math.min(rect.right - width, window.innerWidth - width - 8))
    setTabMenu({ id: tab.id, left, top: rect.bottom + 6 })
  }

  const requestDeletePrompt = (tab: PromptTab, origin: 'chat' | 'prompt-page') => {
    setTabMenu(null)
    setDeleteError(null)
    setSummaryPageOpen(false)
    setSummaryStopConfirm(false)
    setAgentModePageOpen(false)
    setSubagentSummaryOpen(false)
    setDeleteOrigin(origin)
    setDeleteTarget(tab)
  }

  const cancelDeletePrompt = () => {
    setDeleteTarget(null)
    setDeleteError(null)
    setPromptPageOpen(deleteOrigin === 'prompt-page')
  }

  const confirmDeletePrompt = async () => {
    if (!deleteTarget || deletingPrompt) return
    const target = deleteTarget
    const origin = deleteOrigin
    setDeletingPrompt(true)
    setDeleteError(null)
    try {
      await onDeletePrompt(target.id)
      if (activePromptId === target.id) {
        const deletedIndex = promptTabs.findIndex((tab) => tab.id === target.id)
        const remaining = promptTabs.filter((tab) => tab.id !== target.id)
        const next = remaining[Math.min(deletedIndex, remaining.length - 1)] ?? null
        setActivePromptId(next?.id ?? null)
        if (deletedIndex > 0) setPageDirection('prev')
      }
      setDeleteTarget(null)
      setPromptPageOpen(origin === 'prompt-page')
    } catch (caught) {
      setDeleteError(caught instanceof Error ? caught.message : String(caught))
    } finally {
      setDeletingPrompt(false)
    }
  }

  const changeRunMode = (next: RunModeOptions) => {
    const normalized = normalizeRunModeOptions(next, models)
    setRunMode(normalized)
    onRunModeChange(normalized)
    try {
      window.localStorage.setItem('ks.agentMode', normalized.mode)
      window.localStorage.setItem('ks.parallelSubagents', String(normalized.parallelSubagents))
      window.localStorage.setItem('ks.delegator', String(normalized.delegator))
      window.localStorage.setItem('ks.testFailurePolicy', normalized.testFailurePolicy)
      window.localStorage.setItem('ks.previewMismatchPolicy', normalized.previewMismatchPolicy)
      window.localStorage.setItem('ks.singleAgentModel', normalized.singleAgentModelId ?? '')
      window.localStorage.setItem('ks.mainMaxSteps', String(normalized.mainMaxSteps ?? 0))
      window.localStorage.setItem(
        'ks.subagentMaxSteps',
        String(normalized.subagentMaxSteps ?? 0)
      )
      window.localStorage.setItem(
        'ks.subagentMaxParallel',
        String(normalized.subagentMaxParallel ?? 5)
      )
      for (const role of SUBAGENT_ROLES) {
        window.localStorage.setItem(
          `ks.subagentModel.${role}`,
          normalized.subagentModels?.[role] ?? ''
        )
      }
    } catch {
      // preferences still apply for this session
    }
  }

  const send = (override?: string) => {
    const content = (override ?? draft).trim()
    if (!content || streaming || !modelId) return
    stickToBottomRef.current = true
    setPageDirection('next')
    setDraft('')
    onSend(content, effectiveRunMode)
  }

  const continueRun = () => {
    if (streaming || !modelId) return
    if (draft.trim()) {
      send()
      return
    }
    send(CONTINUE_PROMPT)
  }

  const recheckRun = (task: string) => {
    if (loading) return
    send(recheckPrompt(task, effectiveRunMode.delegator))
  }

  const previewRun = (task: string) => {
    if (loading) return
    send(previewPrompt(task, effectiveRunMode.delegator))
  }

  const latestReport = runReports.find((entry) => entry.isLatest)
  const stopped = latestReport?.report.status === 'stopped'

  if (!project) {
    return (
      <main className="main">
        <header className="main-head">
          <button className="icon-btn mobile-only" onClick={onOpenSidebar} aria-label="Open sidebar">
            <MenuIcon />
          </button>
          <div className="main-title">KS Agent</div>
        </header>
        {loading ? (
          <div className="messages">
            <MessageSkeleton />
          </div>
        ) : (
          <div className="empty-state">
            <h1>Build anything, extend everything</h1>
            <p>Create a project in the sidebar, add a provider and model in Settings, then start chatting.</p>
          </div>
        )}
      </main>
    )
  }

  const renderMessage = (message: Message) => {
    if (message.role === 'user') {
      return (
        <div className="msg user book-user-msg" key={message.id}>
          <Markdown text={message.content} />
        </div>
      )
    }
    if (message.role === 'assistant') {
      const calls = (message.toolCalls ?? []).filter(
        (call) =>
          call.function.name !== 'update_plan' &&
          call.function.name !== 'set_task_report' &&
          call.function.name !== 'ask_question'
      )
      const thought = message.reasoning?.trim() ?? ''
      const hiddenOnly =
        !message.content &&
        calls.length === 0 &&
        (message.toolCalls?.length ?? 0) > 0 &&
        !thought
      if (hiddenOnly) return null
      const messageModelId = message.modelId ?? chat?.modelId ?? null
      const messageModel = messageModelId
        ? models.find((entry) => entry.id === messageModelId)
        : undefined
      return (
        <div className="msg assistant" key={message.id}>
          {thought && <ThoughtBlock reasoning={thought} thinking={false} />}
          {message.content && <Markdown text={message.content} />}
          {calls.map((call) => {
            const result = toolResults.get(call.id)
            if (call.function.name === 'delegate_task') {
              const record = recordsByParentCallId.get(call.id)
              return (
                <DelegateCard
                  key={call.id}
                  args={call.function.arguments}
                  output={result?.content}
                  running={streaming && !result}
                  record={record}
                  modelLabel={
                    record?.modelId
                      ? models.find((model) => model.id === record.modelId)?.name
                      : undefined
                  }
                  onOpen={() => openSubagentPage(call.id)}
                />
              )
            }
            return (
              <ToolCard
                key={call.id}
                name={call.function.name}
                args={call.function.arguments}
                output={result?.content}
                thought={thought || undefined}
                ok={result ? true : undefined}
                running={streaming && !result}
                rootPath={project.path}
                projectId={project.id}
              />
            )
          })}
          {!message.content && calls.length === 0 && !thought && (
            <p className="muted">(empty response)</p>
          )}
          {message.content && (
            <MessageFooter
              content={message.content}
              model={messageModel}
              modelId={messageModelId}
              durationMs={message.durationMs}
              completionTokens={message.completionTokens}
              generationMs={message.generationMs}
            />
          )}
        </div>
      )
    }
    if (message.role === 'tool') {
      const paired = messages.some(
        (entry) => entry.role === 'assistant' && entry.toolCalls?.some((call) => call.id === message.toolCallId)
      )
      if (paired) return null
      if (message.toolCallId && hiddenToolCallIds.has(message.toolCallId)) return null
      return (
        <div className="msg assistant" key={message.id}>
          <ToolCard
            name="tool result"
            args="{}"
            output={message.content}
            ok
            rootPath={project?.path}
            projectId={project?.id}
          />
        </div>
      )
    }
    return null
  }

  return (
    <main className="main">
      <header className="main-head">
        <button className="icon-btn mobile-only" onClick={onOpenSidebar} aria-label="Open sidebar">
          <MenuIcon />
        </button>
        <div className="main-title">
          <span className="main-title-row">
            <strong>{chat?.title || 'New chat'}</strong>
            {chat && (
              <button
                className="icon-btn tiny"
                title="Edit chat title and model"
                aria-label="Edit chat"
                onClick={() => onEditChat(chat)}
              >
                ✎
              </button>
            )}
          </span>
          <span>{project.name}</span>
        </div>
        <button
          className={`preview-launch${previewOpen ? ' active' : ''}`}
          onClick={onOpenPreview}
          aria-label={`Open live app preview (${previewTone})`}
          aria-pressed={previewOpen}
          title={
            previewTone === 'ok'
              ? 'Preview is running'
              : previewTone === 'starting'
                ? 'Preview is starting'
                : previewTone === 'error'
                  ? 'Preview failed — open for details'
                  : 'No preview running'
          }
        >
          <PreviewIcon />
          <span>My Agent Preview</span>
          <span
            className={`preview-dot${previewTone === 'idle' ? '' : ` ${previewTone}`}`}
            aria-hidden="true"
          />
        </button>
        <button
          className={`preview-launch android-launch${androidOpen ? ' active' : ''}`}
          onClick={onOpenAndroid}
          aria-label={`Open Android preview (${androidTone})`}
          aria-pressed={androidOpen}
          title={
            androidTone === 'ok'
              ? 'Android emulator is running'
              : androidTone === 'starting'
                ? 'Android preview is starting'
                : androidTone === 'error'
                  ? 'Android preview failed — open for details'
                  : 'No Android preview running'
          }
        >
          <AndroidIcon />
          <span>Android Preview</span>
          <span
            className={`preview-dot${androidTone === 'idle' ? '' : ` ${androidTone}`}`}
            aria-hidden="true"
          />
        </button>
        <button
          className={`icon-btn mobile-only ${rightSidebarOpen ? 'active' : ''}`}
          onClick={onToggleRightSidebar}
          aria-label="Toggle files"
          aria-pressed={rightSidebarOpen}
          title="Files"
        >
          <FilesIcon />
        </button>
        {chat && (
          <button
            type="button"
            className={`context-meter ${contextLevel}${summaryBusy ? ' summarizing' : ''}${summaryPageOpen ? ' active' : ''}`}
            onClick={toggleSummaryPage}
            title={`Estimated context usage: ${contextTokens.toLocaleString()} of ${contextWindow.toLocaleString()} tokens (${contextPercent}%)${
              summary ? '. Older messages are represented by the conversation summary.' : ''
            } Click to view or generate the conversation summary.`}
            aria-label={`Context usage ${contextPercent}%. Open conversation summary`}
            aria-expanded={summaryPageOpen}
            aria-busy={summaryBusy}
          >
            <span className="context-meter-value">
              {formatTokens(contextTokens)} / {formatTokens(contextWindow)}
            </span>
            <span className="context-meter-percent">{contextPercent}%</span>
          </button>
        )}
      </header>

      {chat && promptTabs.length > 0 && (
        <div className="prompt-tabs" aria-label="Prompt navigation">
          <div className="prompt-tabs-scroll" ref={promptTabsRef} role="tablist" aria-label="Prompt tabs">
            {promptTabs.map((tab) => {
              const isActive = activePrompt?.id === tab.id
              return (
                <div key={tab.id} className={`prompt-tab-item${isActive ? ' active' : ''}`}>
                  <button
                    ref={(node) => {
                      promptTabRefs.current[tab.id] = node
                    }}
                    type="button"
                    role="tab"
                    aria-selected={isActive}
                    className="prompt-tab"
                    onClick={() => selectPrompt(tab.id)}
                    title={`${tab.title} — ~${formatTabContextTokens(tab.contextTokens)} tokens`}
                  >
                    <span className={`prompt-tab-dot ${tab.status}`} aria-hidden="true" />
                    <span className="prompt-tab-index">#{tab.index}</span>
                    <span className="prompt-tab-title">{tab.title}</span>
                    <span
                      className="prompt-tab-context"
                      title={`Estimated context for this prompt: ${tab.contextTokens.toLocaleString()} tokens`}
                    >
                      {formatTabContextTokens(tab.contextTokens)}
                    </span>
                  </button>
                  <button
                    type="button"
                    className={`prompt-tab-more${tabMenu?.id === tab.id ? ' open' : ''}`}
                    data-prompt-tab-menu-root
                    aria-label={`Options for prompt ${tab.index}`}
                    aria-haspopup="menu"
                    aria-expanded={tabMenu?.id === tab.id}
                    title="Prompt options"
                    onClick={(event) => toggleTabMenu(event, tab)}
                  >
                    <MoreDotsIcon />
                  </button>
                </div>
              )
            })}
          </div>
          <div className="prompt-tabs-nav">
            <button
              type="button"
              className="prompt-nav-btn"
              onClick={() => {
                if (activePromptIndex > 0) selectPrompt(promptTabs[activePromptIndex - 1].id)
              }}
              disabled={activePromptIndex <= 0}
              aria-label="Previous prompt"
              title="Previous prompt"
            >
              <ChevronLeftIcon />
            </button>
            <button
              type="button"
              className="prompt-nav-btn"
              onClick={() => {
                if (activePromptIndex < promptTabs.length - 1) selectPrompt(promptTabs[activePromptIndex + 1].id)
              }}
              disabled={activePromptIndex >= promptTabs.length - 1}
              aria-label="Next prompt"
              title="Next prompt"
            >
              <ChevronRightIcon />
            </button>
            <button
              type="button"
              className={`prompt-all-btn${promptPageOpen && !deleteTarget ? ' active' : ''}`}
              onClick={() => {
                setTabMenu(null)
                setDeleteTarget(null)
                setDeleteError(null)
                setSummaryPageOpen(false)
                setSummaryStopConfirm(false)
                setAgentModePageOpen(false)
                if (promptPageOpen) {
                  setPromptPageOpen(false)
                } else {
                  setPromptQuery('')
                  setPromptPageOpen(true)
                }
              }}
              aria-label="All prompts"
              aria-pressed={promptPageOpen}
              title="All prompts"
            >
              <AllPromptsIcon />
              <span>All prompts</span>
            </button>
          </div>
        </div>
      )}

      {tabMenu && tabMenuItem && (
        <div
          className="prompt-tab-menu"
          role="menu"
          data-prompt-tab-menu-root
          style={{ left: tabMenu.left, top: tabMenu.top }}
        >
          <button
            type="button"
            role="menuitem"
            className="prompt-tab-menu-item danger"
            onClick={() => requestDeletePrompt(tabMenuItem, 'chat')}
            disabled={deleteBlocked}
            title={deleteBlocked ? 'Stop the active run before deleting prompts' : 'Delete this prompt and its replies'}
          >
            <TrashIcon />
            <span>Delete prompt</span>
          </button>
        </div>
      )}

      {!chat ? (
        loading ? (
          <div className="messages">
            <MessageSkeleton />
          </div>
        ) : (
          <div className="empty-state">
            <h1>No chat selected</h1>
            <p>Create a chat in the sidebar to start a task.</p>
          </div>
        )
      ) : (
        <>
          {deleteTarget ? (
            <section className="prompt-page prompt-delete-page" aria-label="Delete prompt confirmation">
              <div className="prompt-page-inner">
                <div className="prompt-page-head">
                  <button
                    type="button"
                    className="prompt-page-back"
                    onClick={cancelDeletePrompt}
                    aria-label="Back"
                    title="Back"
                    disabled={deletingPrompt}
                  >
                    <ArrowLeftIcon />
                  </button>
                  <div className="prompt-page-heading">
                    <h2>Delete prompt?</h2>
                    <p>
                      Prompt #{deleteTarget.index} of {promptTabs.length}
                    </p>
                  </div>
                </div>
                <div className="prompt-delete-card">
                  <span className="prompt-card-index">#{deleteTarget.index}</span>
                  <div className="prompt-card-main">
                    <strong>{deleteTarget.title}</strong>
                    {deleteTarget.summary && (
                      <span className="prompt-card-summary">{deleteTarget.summary}</span>
                    )}
                  </div>
                </div>
                <div className="prompt-delete-warning" role="note">
                  <WarningIcon />
                  <div>
                    <strong>This data will not be sent to the AI as context.</strong>
                    <p>
                      Deleting this prompt and its replies removes them from the chat history, so they
                      will not be included in the AI context window in future runs. This cannot be
                      undone.
                    </p>
                  </div>
                </div>
                {deleteError && (
                  <div className="error-banner">
                    <span>{deleteError}</span>
                  </div>
                )}
                {deleteBlocked && !deletingPrompt && (
                  <p className="prompt-delete-hint">Stop the active run before deleting prompts.</p>
                )}
                <div className="prompt-delete-actions">
                  <button
                    type="button"
                    className="btn ghost"
                    onClick={cancelDeletePrompt}
                    disabled={deletingPrompt}
                  >
                    Cancel
                  </button>
                  <button
                    type="button"
                    className="btn danger"
                    onClick={() => void confirmDeletePrompt()}
                    disabled={deletingPrompt || deleteBlocked}
                  >
                    {deletingPrompt ? 'Deleting…' : 'Delete prompt'}
                  </button>
                </div>
              </div>
            </section>
          ) : promptPageOpen ? (
            <section className="prompt-page" aria-label="All prompts">
              <div className="prompt-page-inner">
                <div className="prompt-page-head">
                  <button
                    type="button"
                    className="prompt-page-back"
                    onClick={() => setPromptPageOpen(false)}
                    aria-label="Back to chat"
                    title="Back to chat"
                  >
                    <ArrowLeftIcon />
                  </button>
                  <div className="prompt-page-heading">
                    <h2>All prompts</h2>
                    <p>
                      {promptTabs.length} {promptTabs.length === 1 ? 'prompt' : 'prompts'} in this chat
                      {promptQuery.trim() ? ` · ${filteredPromptTabs.length} matching` : ''}
                    </p>
                  </div>
                </div>
                <label className="prompt-search">
                  <SearchIcon />
                  <input
                    value={promptQuery}
                    onChange={(event) => setPromptQuery(event.target.value)}
                    placeholder="Search prompts, summaries, files…"
                    aria-label="Search prompts"
                    autoFocus
                  />
                  {promptQuery && (
                    <button
                      type="button"
                      className="prompt-search-clear"
                      onClick={() => setPromptQuery('')}
                      aria-label="Clear search"
                    >
                      ×
                    </button>
                  )}
                </label>
                <div className="prompt-page-list">
                  {filteredPromptTabs.map((tab) => {
                    const isActive = activePrompt?.id === tab.id
                    return (
                      <div
                        key={tab.id}
                        className={`prompt-page-card${isActive ? ' active' : ''}`}
                      >
                        <button
                          type="button"
                          className="prompt-page-card-main"
                          onClick={() => selectPrompt(tab.id)}
                        >
                          <span className="prompt-card-index">#{tab.index}</span>
                          <span className="prompt-card-main">
                            <strong>{tab.title}</strong>
                            {tab.summary && <span className="prompt-card-summary">{tab.summary}</span>}
                            <span className="prompt-card-foot">
                              <span className={`prompt-card-status ${tab.kind === 'chat' ? 'chat' : tab.status}`}>
                                {promptTabStatusLabel(tab.status, tab.kind)}
                              </span>
                              {tab.steps > 0 && (
                                <span>
                                  {tab.steps} {tab.steps === 1 ? 'step' : 'steps'}
                                </span>
                              )}
                              {tab.tools > 0 && (
                                <span>
                                  {tab.tools} {tab.tools === 1 ? 'tool' : 'tools'}
                                </span>
                              )}
                              {tab.files > 0 && (
                                <span>
                                  {tab.files} {tab.files === 1 ? 'file' : 'files'}
                                </span>
                              )}
                              {tab.durationMs > 0 && <span>{formatDuration(tab.durationMs)}</span>}
                            </span>
                          </span>
                          {tab.changes.length > 0 && (
                            <span className="prompt-card-files">
                              {tab.changes.slice(0, 2).map((change) => (
                                <span className="prompt-card-file" key={`${change.action}-${change.path}`}>
                                  <span className={`run-change-action ${change.action.toLowerCase()}`}>
                                    {change.action}
                                  </span>
                                  <code>{change.path}</code>
                                </span>
                              ))}
                              {tab.changes.length > 2 && (
                                <span className="prompt-card-more">+{tab.changes.length - 2}</span>
                              )}
                            </span>
                          )}
                        </button>
                        <button
                          type="button"
                          className="prompt-page-card-delete"
                          onClick={() => requestDeletePrompt(tab, 'prompt-page')}
                          disabled={deleteBlocked}
                          aria-label={`Delete prompt ${tab.index}`}
                          title={
                            deleteBlocked
                              ? 'Stop the active run before deleting prompts'
                              : 'Delete this prompt and its replies'
                          }
                        >
                          <TrashIcon />
                          <span>Delete</span>
                        </button>
                      </div>
                    )
                  })}
                  {filteredPromptTabs.length === 0 && (
                    <div className="prompt-page-empty">
                      <SearchIcon />
                      <strong>No prompts found</strong>
                      <span>Try a different search term or clear the search.</span>
                    </div>
                  )}
                </div>
              </div>
            </section>
          ) : summaryPageOpen ? (
            <SummarySubpage
              summary={summary}
              summaryBusy={summaryBusy}
              summaryError={summaryError}
              contextTokens={contextTokens}
              contextWindow={contextWindow}
              contextPercent={contextPercent}
              coveredCount={coveredCount}
              messageCount={messages.length}
              modelReady={Boolean(modelId)}
              stopConfirm={summaryStopConfirm}
              onBack={() => {
                setSummaryPageOpen(false)
                setSummaryStopConfirm(false)
              }}
              onRequestGenerate={requestGenerateSummary}
              onConfirmStopGenerate={() => {
                void runGenerateSummary(true)
              }}
              onCancelStop={() => setSummaryStopConfirm(false)}
              onDismissError={onDismissSummaryError}
              onSaveSummary={onSaveSummary}
              onDeleteSummary={onDeleteSummary}
            />
          ) : agentModePageOpen ? (
            <AgentModeSubpage
              value={effectiveRunMode}
              models={models}
              modelId={modelId}
              chatExtensions={chatExtensions}
              extensionsDisabled={streaming}
              onToggleChatExtension={onToggleChatExtension}
              onChange={changeRunMode}
              onModelChange={onModelChange}
              onBack={() => setAgentModePageOpen(false)}
            />
          ) : subagentPageCallId && subagentPageData ? (
            <SubagentPage
              args={subagentPageData.args}
              output={subagentPageData.output}
              record={subagentPageData.record}
              models={models}
              rootPath={rootPath}
              projectId={project?.id}
              streaming={streaming}
              defaultContextWindow={contextWindow}
              summaryOpen={subagentSummaryOpen}
              onOpenSummary={() => setSubagentSummaryOpen(true)}
              onBackSummary={() => setSubagentSummaryOpen(false)}
              onBack={closeSubagentPage}
            />
          ) : (
            <>
          <div className="messages" ref={messagesRef} onScroll={handleMessagesScroll}>
            {loading ? (
              <MessageSkeleton />
            ) : (
              <>
            {summaryBusy && (
              <div className="chat-summary-working" role="status">
                <span className="chat-summary-badge">Summary</span>
                <span className="chat-summary-working-dot" aria-hidden="true" />
                Summarizing older messages into a handoff summary…
              </div>
            )}

            {messages.length === 0 && !live && (
              <div className="empty-chat">
                <h2>What should we build?</h2>
                <p>
                  Ask for a feature, a bug fix, a Minecraft plugin, a web app, an Android screen — the agent
                  can use built-in tools and extensions.
                </p>
              </div>
            )}

            {messageGroups.leading.map((message) => renderMessage(message))}

            {activeGroup && activePrompt && (
              <div className="book-sheet">
                <article
                  className={`book-page turn-${pageDirection}`}
                  key={`${chat?.id ?? 'chat'}-${activePrompt.index}`}
                  aria-label={`Prompt ${activePrompt.index} of ${promptTabs.length}`}
                >
                  <div className="book-page-body">
                    {renderMessage(activeGroup.user)}
                    {activeGroup.messages.map((message) => renderMessage(message))}

                    {isLatestActive && (streaming || live) && (
                      <div className="msg assistant live">
                        {live?.reasoning.trim() ? (
                          <ThoughtBlock
                            reasoning={live.reasoning}
                            thinking={Boolean(streaming && live.thinking)}
                          />
                        ) : null}
                        {live?.content ? <Markdown text={live.content} /> : null}
                        {visibleTools(live?.tools ?? []).map((tool) => {
                          if (tool.name !== 'delegate_task') {
                            return (
                              <ToolCard
                                key={tool.id}
                                name={tool.name}
                                args={tool.arguments}
                                output={tool.output}
                                thought={live?.reasoning.trim() ? live.reasoning : undefined}
                                ok={tool.status === 'running' ? undefined : tool.status === 'ok'}
                                durationMs={tool.durationMs}
                                running={tool.status === 'running'}
                                rootPath={project.path}
                                projectId={project.id}
                              />
                            )
                          }
                          const record = recordsByParentCallId.get(tool.id)
                          return (
                            <DelegateCard
                              key={tool.id}
                              args={tool.arguments}
                              output={tool.output}
                              running={tool.status === 'running'}
                              record={record}
                              modelLabel={
                                record?.modelId
                                  ? models.find((model) => model.id === record.modelId)?.name
                                  : undefined
                              }
                              onOpen={() => openSubagentPage(tool.id)}
                            />
                          )
                        })}
                        {streaming && failure && <FailureCard failure={failure} />}
                        {streaming && !failure && retryStatus && (
                          <RetryCard retry={retryStatus} now={now} />
                        )}
                        {streaming &&
                          !failure &&
                          !retryStatus &&
                          !live?.reasoning.trim() &&
                          !live?.content &&
                          visibleTools(live?.tools ?? []).length === 0 && (
                            <div className="thinking" role="status" aria-label="Thinking" aria-live="polite">
                              <span>Thinking</span>
                              <span className="thinking-dots" aria-hidden="true">
                                <span>.</span>
                                <span>.</span>
                                <span>.</span>
                              </span>
                            </div>
                          )}
                      </div>
                    )}

                    {isLatestActive && failure && !streaming && (
                      <div className="msg assistant">
                        <FailureCard failure={failure} onContinue={continueRun} />
                      </div>
                    )}
                  </div>

                  {activeReport?.kind === 'task' &&
                    (activeReport.changes.length > 0 ||
                      activeReport.canRecheck ||
                      activeReport.canPreview ||
                      (activeReport.status === 'stopped' && activeReportEntry?.isLatest)) && (
                      <div className="book-page-foot">
                        {activeReport.changes.length > 0 && (
                          <div className="book-page-files">
                            {activeReport.changes.slice(0, 6).map((change) => (
                              <span className="run-change" key={`${change.action}-${change.path}`}>
                                <span className={`run-change-action ${change.action.toLowerCase()}`}>
                                  {change.action}
                                </span>
                                <code>{change.path}</code>
                              </span>
                            ))}
                            {activeReport.changes.length > 6 && (
                              <span className="book-page-more">+{activeReport.changes.length - 6} more</span>
                            )}
                          </div>
                        )}
                        <div className="book-page-actions">
                          {activeReport.canRecheck && (
                            <button
                              type="button"
                              className="btn small"
                              onClick={() => recheckRun(activeReport.task)}
                              disabled={streaming || loading || !modelId}
                              title="Ask the agent to verify this task again"
                            >
                              Recheck
                            </button>
                          )}
                          {activeReport.canPreview && (
                            <button
                              type="button"
                              className="btn small"
                              onClick={() => previewRun(activeReport.task)}
                              disabled={streaming || loading || !modelId}
                              title="Ask the agent to open the web app preview on its port"
                            >
                              Open preview
                            </button>
                          )}
                          {activeReport.status === 'stopped' && activeReportEntry?.isLatest && (
                            <button
                              type="button"
                              className="btn small"
                              onClick={continueRun}
                              disabled={streaming || loading || !modelId}
                            >
                              Continue
                            </button>
                          )}
                        </div>
                      </div>
                    )}
                </article>
              </div>
            )}

            {canCompose && <QuestionList questions={questions} onAnswer={onAnswerQuestion} />}
              </>
            )}
            <div ref={bottomRef} />
          </div>

          {canCompose && summaryError && (
            <div className="error-banner with-action">
              <span>Context summary failed: {summaryError}. Older messages will be trimmed instead.</span>
              <button type="button" className="btn ghost small" onClick={onDismissSummaryError}>
                Dismiss
              </button>
            </div>
          )}

          {canCompose && error && !failure && (
            <div className={`error-banner ${!streaming && modelId && !stopped ? 'with-action' : ''}`}>
              <span>{error}</span>
              {!streaming && modelId && !stopped && (
                <button type="button" className="btn ghost small" onClick={continueRun}>
                  Continue
                </button>
              )}
            </div>
          )}

          {canCompose && (
            <div className="composer">
              <textarea
                ref={composerRef}
                value={draft}
                placeholder={
                  !modelId
                    ? 'Add a provider and model in Settings first'
                    : !streaming && (stopped || error)
                      ? 'Add instructions to continue from here…'
                      : 'Describe a task… (press Send to submit)'
                }
                onChange={(event) => setDraft(event.target.value)}
                rows={2}
                disabled={!modelId}
              />
              <div className="composer-actions">
                <AgentModeMenu
                  value={effectiveRunMode}
                  disabled={streaming}
                  open={agentModePageOpen}
                  onOpen={toggleAgentModePage}
                />
                <div className="composer-right">
                  <StepMenu messages={messages} streaming={streaming} planText={planText} />
                  {streaming ? (
                    <button className="icon-action" onClick={onStop} aria-label="Stop" title="Stop">
                      <span aria-hidden="true">◼</span>
                    </button>
                  ) : (
                    <button
                      className="icon-action primary"
                      onClick={() => send()}
                      disabled={!draft.trim() || !modelId}
                      aria-label="Send"
                      title="Send"
                    >
                      <span aria-hidden="true">⌯⌲</span>
                    </button>
                  )}
                </div>
              </div>
            </div>
          )}
            </>
          )}
        </>
      )}
    </main>
  )
}
