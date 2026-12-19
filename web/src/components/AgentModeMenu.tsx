import type {
  AgentMode,
  ChatExtensionsState,
  ExtensionKind,
  FailurePolicy,
  ModelEntry,
  RunModeOptions,
  SubagentRole
} from '../types'
import { ChatExtensionsSection } from './ChatExtensionsSection'
import { ModelSelect } from './ModelSelect'

const SUBAGENT_ROLES: Array<{
  role: SubagentRole
  label: string
  description: string
}> = [
  {
    role: 'explore',
    label: 'Explore',
    description: 'Read-only reconnaissance of files, symbols and constraints.'
  },
  {
    role: 'execute',
    label: 'Execute',
    description: 'Implement changes and run practical checks.'
  },
  {
    role: 'debug',
    label: 'Debug & Fix',
    description: 'Reproduce, diagnose and fix bugs with evidence.'
  },
  {
    role: 'test',
    label: 'Test & Fix',
    description: 'Run tests, build, typecheck or lint and handle failures.'
  },
  {
    role: 'preview',
    label: 'Preview & Match',
    description: 'Start or inspect the live preview and verify it matches.'
  }
]

const TEST_POLICY_TEXT: Record<FailurePolicy, string> = {
  autofix: 'Test subagent fixes failures and reruns checks (up to 3 attempts).',
  report: 'Test subagent reports exact failures to the main agent without editing code.'
}

const PREVIEW_POLICY_TEXT: Record<FailurePolicy, string> = {
  autofix: 'Preview subagent fixes mismatches and rechecks (up to 3 attempts).',
  report: 'Preview subagent reports exact mismatches with evidence without editing code.'
}

function ArrowLeftIcon() {
  return (
    <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.8" aria-hidden="true">
      <path d="M14.5 5.5 8 12l6.5 6.5" strokeLinecap="round" strokeLinejoin="round" />
    </svg>
  )
}

function ModeIcon({ mode }: { mode: AgentMode }) {
  return (
    <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.8" aria-hidden="true">
      {mode === 'multi' ? (
        <>
          <circle cx="12" cy="5" r="2.2" />
          <circle cx="5" cy="18" r="2.2" />
          <circle cx="19" cy="18" r="2.2" />
          <path d="M12 7.2v4.3M10.2 13.4 6.6 16.2M13.8 13.4l3.6 2.8" />
        </>
      ) : mode === 'parallel' ? (
        <>
          <circle cx="7" cy="6" r="2" />
          <circle cx="17" cy="6" r="2" />
          <circle cx="7" cy="18" r="2" />
          <circle cx="17" cy="18" r="2" />
          <path d="M12 9v6M9 6h6M9 18h6M9 8l6 8M15 8l-6 8" />
        </>
      ) : mode === 'delegate' ? (
        <>
          <circle cx="5.5" cy="12" r="2.2" />
          <circle cx="18.5" cy="7" r="2.2" />
          <circle cx="18.5" cy="17" r="2.2" />
          <path d="M7.7 11.1 16.3 7.8M7.7 12.9l8.6 3.3" />
        </>
      ) : (
        <>
          <circle cx="12" cy="8" r="3.2" />
          <path d="M5.5 20c.7-3.3 3.2-5.2 6.5-5.2s5.8 1.9 6.5 5.2" />
        </>
      )}
    </svg>
  )
}

export function AgentModeMenu({
  value,
  disabled = false,
  open = false,
  onOpen
}: {
  value: RunModeOptions
  disabled?: boolean
  open?: boolean
  onOpen: () => void
}) {
  const modeLabel =
    value.mode === 'multi'
      ? 'Multi'
      : value.mode === 'delegate'
        ? 'Delegate'
        : value.mode === 'parallel'
          ? 'Parallel'
          : 'Single'
  return (
    <div className="agent-mode-menu">
      <button
        type="button"
        className={`agent-mode-btn ${open ? 'open' : ''} ${value.mode}`}
        onClick={onOpen}
        disabled={disabled}
        aria-expanded={open}
        aria-label="Agent mode settings"
        title="Open agent mode settings: Single Agent, Multi-Agent, Parallel Subagents, or Delegator (main agent only chats and delegates work to subagents)"
      >
        <ModeIcon mode={value.mode} />
        <span className="agent-mode-prefix">Mode: </span>
        <span className="agent-mode-value">{modeLabel}</span>
        <span className="agent-mode-caret" aria-hidden="true">
          ▾
        </span>
      </button>
    </div>
  )
}

export function AgentModeSubpage({
  value,
  models,
  modelId,
  chatExtensions,
  extensionsDisabled = false,
  onChange,
  onModelChange,
  onToggleChatExtension,
  onBack
}: {
  value: RunModeOptions
  models: ModelEntry[]
  modelId: string
  chatExtensions: ChatExtensionsState | null
  extensionsDisabled?: boolean
  onChange: (value: RunModeOptions) => void
  onModelChange: (id: string) => void
  onToggleChatExtension: (kind: ExtensionKind, name: string, enabled: boolean) => Promise<void>
  onBack: () => void
}) {
  const setMode = (mode: AgentMode) => onChange({ ...value, mode })
  const setTestPolicy = (testFailurePolicy: FailurePolicy) =>
    onChange({ ...value, testFailurePolicy })
  const setPreviewPolicy = (previewMismatchPolicy: FailurePolicy) =>
    onChange({ ...value, previewMismatchPolicy })
  const setSingleAgentModel = (id: string) => onChange({ ...value, singleAgentModelId: id })
  const setSubagentModel = (role: SubagentRole, id: string) =>
    onChange({
      ...value,
      subagentModels: { ...value.subagentModels, [role]: id }
    })
  const singleMode = value.mode === 'single'
  const multiMode = value.mode === 'multi'
  const delegateMode = value.mode === 'delegate'
  const parallelMode = value.mode === 'parallel'
  const teamMode = multiMode || delegateMode || parallelMode

  return (
    <section className="prompt-page agent-mode-page" aria-label="Agent mode">
      <div className="prompt-page-inner agent-mode-page-inner">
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
            <h2>Agent mode</h2>
            <p>Choose how the agent plans, delegates and verifies your task before sending.</p>
          </div>
          <button type="button" className="btn small primary" onClick={onBack}>
            Done
          </button>
        </div>

        <div className="agent-mode-options">
          <button
            type="button"
            className={`agent-mode-card ${singleMode ? 'active' : ''}`}
            aria-pressed={singleMode}
            onClick={() => setMode('single')}
          >
            <span className="agent-mode-radio" aria-hidden="true" />
            <span className="agent-mode-card-text">
              <strong>Single Agent</strong>
              <span>One agent plans, edits, tests and verifies the task.</span>
            </span>
          </button>
          <button
            type="button"
            className={`agent-mode-card ${multiMode ? 'active' : ''}`}
            aria-pressed={multiMode}
            onClick={() => setMode('multi')}
          >
            <span className="agent-mode-radio" aria-hidden="true" />
            <span className="agent-mode-card-text">
              <strong>Multi-Agent</strong>
              <span>Main agent orchestrates specialist subagents.</span>
            </span>
          </button>
          <button
            type="button"
            className={`agent-mode-card ${parallelMode ? 'active' : ''}`}
            aria-pressed={parallelMode}
            onClick={() => setMode('parallel')}
          >
            <span className="agent-mode-radio" aria-hidden="true" />
            <span className="agent-mode-card-text">
              <strong>Parallel Subagents</strong>
              <span>Main agent runs many specialist subagents at the same time.</span>
            </span>
          </button>
          <button
            type="button"
            className={`agent-mode-card ${delegateMode ? 'active' : ''}`}
            aria-pressed={delegateMode}
            onClick={() => setMode('delegate')}
          >
            <span className="agent-mode-radio" aria-hidden="true" />
            <span className="agent-mode-card-text">
              <strong>Delegator</strong>
              <span>Main agent only chats and forwards work to subagents.</span>
            </span>
          </button>
        </div>

        <div className="agent-models-section">
          <div className="agent-mode-section-title">Agent models</div>
          <div className="agent-model-list">
            <div className={`agent-model-row single ${singleMode ? '' : 'is-disabled'}`}>
              <div className="agent-model-meta">
                <span className="agent-role-tag single">Single Agent</span>
                <span className="agent-role-desc">
                  Handles the whole task itself in Single Agent mode.
                </span>
              </div>
              <ModelSelect
                className="agent-model-select"
                value={value.singleAgentModelId ?? ''}
                models={models}
                onChange={setSingleAgentModel}
                placeholder="Use default model"
                allowEmpty
                emptyLabel="Use default model"
                disabled={models.length === 0 || !singleMode}
                ariaLabel="Single agent model"
              />
            </div>
            <div className={`agent-model-row main ${teamMode ? '' : 'is-disabled'}`}>
              <div className="agent-model-meta">
                <span className="agent-role-tag main">Main Agent</span>
                <span className="agent-role-desc">
                  {delegateMode
                    ? 'Chats with you and forwards work to subagents; never edits or runs tools itself.'
                    : parallelMode
                      ? 'Orchestrates many subagents running in parallel and combines their reports.'
                      : 'Orchestrates the run and reviews subagent reports.'}
                </span>
              </div>
              <ModelSelect
                className="agent-model-select"
                value={modelId}
                models={models}
                onChange={onModelChange}
                placeholder="Select model"
                disabled={models.length === 0 || !teamMode}
                ariaLabel="Main agent model"
              />
            </div>
            {SUBAGENT_ROLES.map((item) => {
              const stored = value.subagentModels?.[item.role] ?? ''
              const selected =
                stored && models.some((model) => model.id === stored) ? stored : ''
              return (
                <div
                  className={`agent-model-row ${item.role} ${teamMode ? '' : 'is-disabled'}`}
                  key={item.role}
                >
                  <div className="agent-model-meta">
                    <span className={`agent-role-tag ${item.role}`}>{item.label}</span>
                    <span className="agent-role-desc">{item.description}</span>
                  </div>
                  <ModelSelect
                    className="agent-model-select"
                    value={selected}
                    models={models}
                    onChange={(id) => setSubagentModel(item.role, id)}
                    placeholder="Same as main agent"
                    allowEmpty
                    emptyLabel="Same as main agent"
                    disabled={models.length === 0 || !teamMode}
                    ariaLabel={`${item.label} model`}
                  />
                </div>
              )
            })}
          </div>
          <p className="agent-policy-note">
            {singleMode
              ? 'The Single Agent model applies when Single Agent mode is selected.'
              : delegateMode
                ? 'In Delegator mode the main agent only talks and delegates; subagents do all project work.'
                : parallelMode
                  ? 'In Parallel Subagents mode the main agent launches independent delegate_task calls together and reviews every report.'
                  : 'Subagent models and failure policies apply in Multi-Agent mode.'}
          </p>
        </div>

        <div className={`agent-policy-section ${teamMode ? '' : 'is-disabled'}`}>
          <div className="agent-mode-section-title">If a test fails</div>
          <div className="agent-policy-toggle" role="group" aria-label="Test failure policy">
            <button
              type="button"
              className={value.testFailurePolicy === 'autofix' ? 'active' : ''}
              aria-pressed={value.testFailurePolicy === 'autofix'}
              disabled={!teamMode}
              onClick={() => setTestPolicy('autofix')}
            >
              Fix it itself
            </button>
            <button
              type="button"
              className={value.testFailurePolicy === 'report' ? 'active' : ''}
              aria-pressed={value.testFailurePolicy === 'report'}
              disabled={!teamMode}
              onClick={() => setTestPolicy('report')}
            >
              Report to main agent
            </button>
          </div>
          <p className="agent-policy-note">{TEST_POLICY_TEXT[value.testFailurePolicy]}</p>
        </div>

        <div className={`agent-policy-section ${teamMode ? '' : 'is-disabled'}`}>
          <div className="agent-mode-section-title">If the preview does not match</div>
          <div className="agent-policy-toggle" role="group" aria-label="Preview mismatch policy">
            <button
              type="button"
              className={value.previewMismatchPolicy === 'autofix' ? 'active' : ''}
              aria-pressed={value.previewMismatchPolicy === 'autofix'}
              disabled={!teamMode}
              onClick={() => setPreviewPolicy('autofix')}
            >
              Fix it itself
            </button>
            <button
              type="button"
              className={value.previewMismatchPolicy === 'report' ? 'active' : ''}
              aria-pressed={value.previewMismatchPolicy === 'report'}
              disabled={!teamMode}
              onClick={() => setPreviewPolicy('report')}
            >
              Report to main agent
            </button>
          </div>
          <p className="agent-policy-note">{PREVIEW_POLICY_TEXT[value.previewMismatchPolicy]}</p>
        </div>

        <div className={`agent-extensions-section ${extensionsDisabled ? 'is-disabled' : ''}`}>
          <div className="agent-mode-section-title">Chat tools: skills, MCP, LSP & knowledge</div>
          <ChatExtensionsSection
            extensions={chatExtensions}
            disabled={extensionsDisabled}
            onToggle={onToggleChatExtension}
          />
        </div>
      </div>
    </section>
  )
}
