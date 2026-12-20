import { useState } from 'react'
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
import { SelectMenu } from './SelectMenu'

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

function ModeIcon({ value }: { value: RunModeOptions }) {
  const multi = value.mode === 'multi'
  const parallel = multi && value.parallelSubagents
  const delegator = multi && value.delegator
  return (
    <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.8" aria-hidden="true">
      {parallel ? (
        <>
          <circle cx="7" cy="6" r="2" />
          <circle cx="17" cy="6" r="2" />
          <circle cx="7" cy="18" r="2" />
          <circle cx="17" cy="18" r="2" />
          <path d="M12 9v6M9 6h6M9 18h6M9 8l6 8M15 8l-6 8" />
        </>
      ) : delegator ? (
        <>
          <circle cx="5.5" cy="12" r="2.2" />
          <circle cx="18.5" cy="7" r="2.2" />
          <circle cx="18.5" cy="17" r="2.2" />
          <path d="M7.7 11.1 16.3 7.8M7.7 12.9l8.6 3.3" />
        </>
      ) : multi ? (
        <>
          <circle cx="12" cy="5" r="2.2" />
          <circle cx="5" cy="18" r="2.2" />
          <circle cx="19" cy="18" r="2.2" />
          <path d="M12 7.2v4.3M10.2 13.4 6.6 16.2M13.8 13.4l3.6 2.8" />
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

function runModeLabel(value: RunModeOptions): string {
  if (value.mode !== 'multi') return 'Single'
  if (value.parallelSubagents && value.delegator) return 'Delegator + Parallel'
  if (value.delegator) return 'Delegator'
  if (value.parallelSubagents) return 'Multi + Parallel'
  return 'Multi'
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
  const visualClasses = [
    value.mode,
    value.parallelSubagents ? 'parallel' : '',
    value.delegator ? 'delegate' : ''
  ]
    .filter(Boolean)
    .join(' ')
  return (
    <div className="agent-mode-menu">
      <button
        type="button"
        className={`agent-mode-btn ${open ? 'open' : ''} ${visualClasses}`}
        onClick={onOpen}
        disabled={disabled}
        aria-expanded={open}
        aria-label="Agent mode settings"
        title="Open agent mode settings: Single Agent or Multi-Agent with Parallel Subagents and Delegator options"
      >
        <ModeIcon value={value} />
        <span className="agent-mode-prefix">Mode: </span>
        <span className="agent-mode-value">{runModeLabel(value)}</span>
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
  const setMode = (mode: AgentMode) => {
    if (mode === 'single') {
      onChange({ ...value, mode: 'single', parallelSubagents: false, delegator: false })
      return
    }
    onChange({ ...value, mode: 'multi' })
  }
  const setParallelSubagents = (parallelSubagents: boolean) =>
    onChange({ ...value, parallelSubagents })
  const setDelegator = (delegator: boolean) => onChange({ ...value, delegator })
  const setTestPolicy = (testFailurePolicy: FailurePolicy) =>
    onChange({ ...value, testFailurePolicy })
  const setPreviewPolicy = (previewMismatchPolicy: FailurePolicy) =>
    onChange({ ...value, previewMismatchPolicy })
  const setMainMaxSteps = (mainMaxSteps: number) => onChange({ ...value, mainMaxSteps })
  const setSubagentMaxSteps = (subagentMaxSteps: number) =>
    onChange({ ...value, subagentMaxSteps })
  const setSubagentMaxParallel = (subagentMaxParallel: number) =>
    onChange({ ...value, subagentMaxParallel })
  const setSingleAgentModel = (id: string) => onChange({ ...value, singleAgentModelId: id })
  const setSubagentModel = (role: SubagentRole, id: string) =>
    onChange({
      ...value,
      subagentModels: { ...value.subagentModels, [role]: id }
    })
  const [openModelCard, setOpenModelCard] = useState<string | null>(null)
  const toggleModelCard = (key: string) =>
    setOpenModelCard((current) => (current === key ? null : key))
  const baseSingle = value.mode === 'single'
  const baseMulti = value.mode === 'multi'
  const parallel = baseMulti && value.parallelSubagents
  const delegator = baseMulti && value.delegator
  const mainMaxSteps =
    Number.isFinite(value.mainMaxSteps) && value.mainMaxSteps > 0
      ? Math.floor(value.mainMaxSteps)
      : 0
  const subagentMaxSteps =
    Number.isFinite(value.subagentMaxSteps) && value.subagentMaxSteps > 0
      ? Math.floor(value.subagentMaxSteps)
      : 0
  const subagentMaxParallel =
    Number.isFinite(value.subagentMaxParallel) && value.subagentMaxParallel > 0
      ? Math.floor(value.subagentMaxParallel)
      : 5
  const singleMode = baseSingle
  const teamMode = baseMulti
  const mainMaxStepsField = (hint: string) => (
    <div className="agent-model-field">
      <span className="agent-model-field-label">Max steps</span>
      <div className="agent-model-steps-row">
        <span className="agent-model-steps-hint">{hint}</span>
        <input
          type="number"
          className="agent-mode-steps-input"
          min={0}
          step={1}
          value={mainMaxSteps}
          onChange={(event) => {
            const next = Number.parseInt(event.target.value, 10)
            setMainMaxSteps(Number.isFinite(next) && next > 0 ? next : 0)
          }}
          aria-label="Main agent max steps"
          title="Set 0 for unlimited"
        />
      </div>
    </div>
  )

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
          <div className="agent-mode-section-title">Base agent mode</div>
          <div className="agent-mode-base-row">
            <div className="agent-mode-base-meta">
              <strong>{baseMulti ? 'Multi-Agent' : 'Single Agent'}</strong>
              <span>
                {baseMulti
                  ? 'Main agent orchestrates specialist subagents.'
                  : 'One agent plans, edits, tests and verifies the task.'}
              </span>
            </div>
            <SelectMenu
              className="agent-mode-dropdown"
              value={value.mode}
              options={[
                { value: 'single', label: 'Single Agent' },
                { value: 'multi', label: 'Multi-Agent' }
              ]}
              onChange={(next) => setMode(next === 'multi' ? 'multi' : 'single')}
              ariaLabel="Base agent mode"
            />
          </div>

          {baseMulti && (
            <>
              <div className="agent-mode-toggles">
                <label className={`agent-mode-toggle ${parallel ? 'active' : ''}`}>
                  <span className="agent-mode-toggle-copy">
                    <strong>Parallel Subagents</strong>
                    <span>Main agent runs many specialist subagents at the same time.</span>
                  </span>
                  <span className="switch">
                    <input
                      type="checkbox"
                      checked={parallel}
                      onChange={(event) => setParallelSubagents(event.target.checked)}
                      aria-label="Parallel Subagents"
                    />
                    <span className="switch-track" aria-hidden="true" />
                  </span>
                </label>
              </div>
              <p className="agent-policy-note">
                {parallel && delegator
                  ? 'Parallel Subagents is on and Delegator is enabled inside Main Agent: the main agent only chats and delegates, and can run many subagents together.'
                  : parallel
                    ? 'Parallel Subagents is on: the main agent can run many specialist subagents at the same time.'
                    : 'Delegator is configured inside the Main Agent card.'}
              </p>
              <div className="agent-mode-base-row agent-mode-steps-row">
                <div className="agent-mode-base-meta">
                  <strong>Subagent max steps</strong>
                  <span>Maximum steps per subagent. Set 0 for unlimited.</span>
                </div>
                <input
                  type="number"
                  className="agent-mode-steps-input"
                  min={0}
                  step={1}
                  value={subagentMaxSteps}
                  onChange={(event) => {
                    const next = Number.parseInt(event.target.value, 10)
                    setSubagentMaxSteps(Number.isFinite(next) && next > 0 ? next : 0)
                  }}
                  aria-label="Subagent max steps"
                  title="Set 0 for unlimited"
                />
              </div>
              <div className="agent-mode-base-row agent-mode-steps-row">
                <div className="agent-mode-base-meta">
                  <strong>Max Subagent parallel</strong>
                  <span>Maximum subagents running at the same time. Default 5.</span>
                </div>
                <input
                  type="number"
                  className="agent-mode-steps-input"
                  min={1}
                  step={1}
                  value={subagentMaxParallel}
                  onChange={(event) => {
                    const next = Number.parseInt(event.target.value, 10)
                    if (Number.isFinite(next)) setSubagentMaxParallel(Math.max(1, next))
                  }}
                  aria-label="Max Subagent parallel"
                  title="Maximum subagents running at the same time"
                />
              </div>
            </>
          )}
        </div>

        <div className="agent-models-section">
          <div className="agent-mode-section-title">Agent models</div>
          <div className="agent-model-list">
            {singleMode && (
              <div className={`agent-model-row single${openModelCard === 'single' ? ' open' : ''}`}>
                <button
                  type="button"
                  className="agent-model-card-header"
                  onClick={() => toggleModelCard('single')}
                  aria-expanded={openModelCard === 'single'}
                >
                  <span className="agent-role-tag single">Single Agent</span>
                  <span className="agent-model-caret" aria-hidden="true">
                    ▾
                  </span>
                </button>
                {openModelCard === 'single' && (
                  <div className="agent-model-card-body">
                    <span className="agent-role-desc">
                      Handles the whole task itself in Single Agent mode.
                    </span>
                    <div className="agent-model-field">
                      <span className="agent-model-field-label">Model selection</span>
                      <ModelSelect
                        className="agent-model-select"
                        value={value.singleAgentModelId ?? ''}
                        models={models}
                        onChange={setSingleAgentModel}
                        placeholder="Use default model"
                        allowEmpty
                        emptyLabel="Use default model"
                        disabled={models.length === 0}
                        ariaLabel="Single agent model"
                      />
                    </div>
                    {mainMaxStepsField('Maximum steps for this agent. Set 0 for unlimited.')}
                  </div>
                )}
              </div>
            )}
            {teamMode && (
              <>
                <div className={`agent-model-row main${openModelCard === 'main' ? ' open' : ''}`}>
                  <button
                    type="button"
                    className="agent-model-card-header"
                    onClick={() => toggleModelCard('main')}
                    aria-expanded={openModelCard === 'main'}
                  >
                    <span className="agent-role-tag main">Main Agent</span>
                    <span className="agent-model-caret" aria-hidden="true">
                      ▾
                    </span>
                  </button>
                  {openModelCard === 'main' && (
                    <div className="agent-model-card-body">
                      <span className="agent-role-desc">
                        {delegator && parallel
                          ? 'Chats with you and forwards work to subagents; launches independent subagents together; never edits or runs tools itself.'
                          : delegator
                            ? 'Chats with you and forwards work to subagents; never edits or runs tools itself.'
                            : parallel
                              ? 'Orchestrates many subagents running in parallel and combines their reports.'
                              : 'Orchestrates the run and reviews subagent reports.'}
                      </span>
                      <div className="agent-model-field">
                        <span className="agent-model-field-label">Model selection</span>
                        <ModelSelect
                          className="agent-model-select"
                          value={modelId}
                          models={models}
                          onChange={onModelChange}
                          placeholder="Select model"
                          disabled={models.length === 0}
                          ariaLabel="Main agent model"
                        />
                      </div>
                      {mainMaxStepsField('Maximum steps for the main agent. Set 0 for unlimited.')}
                      <label className={`agent-mode-toggle ${delegator ? 'active' : ''}`}>
                        <span className="agent-mode-toggle-copy">
                          <strong>Delegator</strong>
                          <span>Main agent only chats and forwards work to subagents.</span>
                        </span>
                        <span className="switch">
                          <input
                            type="checkbox"
                            checked={delegator}
                            onChange={(event) => setDelegator(event.target.checked)}
                            aria-label="Delegator"
                          />
                          <span className="switch-track" aria-hidden="true" />
                        </span>
                      </label>
                    </div>
                  )}
                </div>
                {SUBAGENT_ROLES.map((item) => {
                  const stored = value.subagentModels?.[item.role] ?? ''
                  const selected =
                    stored && models.some((model) => model.id === stored) ? stored : ''
                  const open = openModelCard === item.role
                  return (
                    <div className={`agent-model-row ${item.role}${open ? ' open' : ''}`} key={item.role}>
                      <button
                        type="button"
                        className="agent-model-card-header"
                        onClick={() => toggleModelCard(item.role)}
                        aria-expanded={open}
                      >
                        <span className={`agent-role-tag ${item.role}`}>{item.label}</span>
                        <span className="agent-model-caret" aria-hidden="true">
                          ▾
                        </span>
                      </button>
                      {open && (
                        <div className="agent-model-card-body">
                          <span className="agent-role-desc">{item.description}</span>
                          <div className="agent-model-field">
                            <span className="agent-model-field-label">Model selection</span>
                            <ModelSelect
                              className="agent-model-select"
                              value={selected}
                              models={models}
                              onChange={(id) => setSubagentModel(item.role, id)}
                              placeholder="Same as main agent"
                              allowEmpty
                              emptyLabel="Same as main agent"
                              disabled={models.length === 0}
                              ariaLabel={`${item.label} model`}
                            />
                          </div>
                          {item.role === 'test' && (
                            <div className="agent-model-policy">
                              <span className="agent-model-field-label">If a test fails</span>
                              <div
                                className="agent-policy-toggle"
                                role="group"
                                aria-label="Test failure policy"
                              >
                                <button
                                  type="button"
                                  className={value.testFailurePolicy === 'autofix' ? 'active' : ''}
                                  aria-pressed={value.testFailurePolicy === 'autofix'}
                                  onClick={() => setTestPolicy('autofix')}
                                >
                                  Fix it itself
                                </button>
                                <button
                                  type="button"
                                  className={value.testFailurePolicy === 'report' ? 'active' : ''}
                                  aria-pressed={value.testFailurePolicy === 'report'}
                                  onClick={() => setTestPolicy('report')}
                                >
                                  Report to main agent
                                </button>
                              </div>
                              <p className="agent-policy-note">
                                {TEST_POLICY_TEXT[value.testFailurePolicy]}
                              </p>
                            </div>
                          )}
                          {item.role === 'preview' && (
                            <div className="agent-model-policy">
                              <span className="agent-model-field-label">
                                If the preview does not match
                              </span>
                              <div
                                className="agent-policy-toggle"
                                role="group"
                                aria-label="Preview mismatch policy"
                              >
                                <button
                                  type="button"
                                  className={value.previewMismatchPolicy === 'autofix' ? 'active' : ''}
                                  aria-pressed={value.previewMismatchPolicy === 'autofix'}
                                  onClick={() => setPreviewPolicy('autofix')}
                                >
                                  Fix it itself
                                </button>
                                <button
                                  type="button"
                                  className={value.previewMismatchPolicy === 'report' ? 'active' : ''}
                                  aria-pressed={value.previewMismatchPolicy === 'report'}
                                  onClick={() => setPreviewPolicy('report')}
                                >
                                  Report to main agent
                                </button>
                              </div>
                              <p className="agent-policy-note">
                                {PREVIEW_POLICY_TEXT[value.previewMismatchPolicy]}
                              </p>
                            </div>
                          )}
                        </div>
                      )}
                    </div>
                  )
                })}
              </>
            )}
          </div>
          <p className="agent-policy-note">
            {singleMode
              ? 'The Single Agent model applies when Single Agent mode is selected.'
              : delegator && parallel
                ? 'In Delegator + Parallel Subagents mode, the main agent only talks and launches multiple subagents concurrently.'
                : delegator
                  ? 'In Delegator mode the main agent only talks and delegates; subagents do all project work.'
                  : parallel
                    ? 'In Parallel Subagents mode the main agent launches independent delegate_task calls together and reviews every report.'
                    : 'Click an agent card to choose its model, max steps, test policy or preview policy.'}
          </p>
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
