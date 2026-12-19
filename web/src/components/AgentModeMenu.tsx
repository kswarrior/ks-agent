import { useEffect, useRef, useState } from 'react'
import { createPortal } from 'react-dom'
import type {
  AgentMode,
  FailurePolicy,
  ModelEntry,
  RunModeOptions,
  SubagentRole
} from '../types'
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

export function AgentModeMenu({
  value,
  models,
  modelId,
  disabled = false,
  onChange,
  onModelChange
}: {
  value: RunModeOptions
  models: ModelEntry[]
  modelId: string
  disabled?: boolean
  onChange: (value: RunModeOptions) => void
  onModelChange: (id: string) => void
}) {
  const [open, setOpen] = useState(false)
  const [rect, setRect] = useState<DOMRect | null>(null)
  const [placement, setPlacement] = useState<'down' | 'up'>('up')
  const triggerRef = useRef<HTMLButtonElement | null>(null)
  const popupRef = useRef<HTMLDivElement | null>(null)
  const modeLabel = value.mode === 'multi' ? 'Multi' : 'Single'

  const position = () => {
    const next = triggerRef.current?.getBoundingClientRect()
    if (!next) return
    setRect(next)
    const spaceBelow = window.innerHeight - next.bottom
    setPlacement(spaceBelow < 620 && next.top > spaceBelow ? 'up' : 'down')
  }

  useEffect(() => {
    if (!open) return
    position()
    const onPointerDown = (event: MouseEvent) => {
      const target = event.target as Node
      if (target instanceof Element && target.closest('.select-popup')) return
      if (!triggerRef.current?.contains(target) && !popupRef.current?.contains(target)) {
        setOpen(false)
      }
    }
    const onKeyDown = (event: KeyboardEvent) => {
      if (event.key === 'Escape') {
        setOpen(false)
        triggerRef.current?.focus()
      }
    }
    window.addEventListener('mousedown', onPointerDown)
    window.addEventListener('keydown', onKeyDown)
    window.addEventListener('resize', position)
    window.addEventListener('scroll', position, true)
    return () => {
      window.removeEventListener('mousedown', onPointerDown)
      window.removeEventListener('keydown', onKeyDown)
      window.removeEventListener('resize', position)
      window.removeEventListener('scroll', position, true)
    }
  }, [open])

  useEffect(() => {
    if (disabled) setOpen(false)
  }, [disabled])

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

  return (
    <div className="agent-mode-menu">
      <button
        ref={triggerRef}
        type="button"
        className={`agent-mode-btn ${open ? 'open' : ''} ${value.mode === 'multi' ? 'multi' : ''}`}
        onClick={() => {
          if (!open) position()
          setOpen((current) => !current)
        }}
        disabled={disabled}
        aria-haspopup="dialog"
        aria-expanded={open}
        aria-label="Agent mode and subagent settings"
        title="Agent mode: Single Agent or Multi-Agent with Explore, Execute, Test & Fix and Preview & Match subagents"
      >
        <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.8" aria-hidden="true">
          {value.mode === 'multi' ? (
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
        <span className="agent-mode-prefix">Mode: </span>
        <span className="agent-mode-value">{modeLabel}</span>
        <span className="agent-mode-caret" aria-hidden="true">
          ▾
        </span>
      </button>

      {open &&
        rect &&
        createPortal(
          <div
            ref={popupRef}
            className={`agent-mode-popup ${placement}`}
            style={{
              left: Math.max(8, Math.min(rect.left, window.innerWidth - 372)),
              ...(placement === 'up'
                ? { bottom: window.innerHeight - rect.top + 6 }
                : { top: rect.bottom + 6 })
            }}
            role="dialog"
            aria-label="Agent mode"
          >
            <div className="agent-mode-head">
              <strong>Mode</strong>
              <span className="muted small">Choose how tasks are handled before sending.</span>
            </div>

            <div className="agent-mode-options">
              <button
                type="button"
                className={`agent-mode-card ${value.mode === 'single' ? 'active' : ''}`}
                aria-pressed={value.mode === 'single'}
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
                className={`agent-mode-card ${value.mode === 'multi' ? 'active' : ''}`}
                aria-pressed={value.mode === 'multi'}
                onClick={() => setMode('multi')}
              >
                <span className="agent-mode-radio" aria-hidden="true" />
                <span className="agent-mode-card-text">
                  <strong>Multi-Agent</strong>
                  <span>Main agent orchestrates specialist subagents.</span>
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
                    disabled={disabled || models.length === 0 || !singleMode}
                    ariaLabel="Single agent model"
                  />
                </div>
                <div className={`agent-model-row main ${multiMode ? '' : 'is-disabled'}`}>
                  <div className="agent-model-meta">
                    <span className="agent-role-tag main">Main Agent</span>
                    <span className="agent-role-desc">
                      Orchestrates the run and reviews subagent reports.
                    </span>
                  </div>
                  <ModelSelect
                    className="agent-model-select"
                    value={modelId}
                    models={models}
                    onChange={onModelChange}
                    placeholder="Select model"
                    disabled={disabled || models.length === 0 || !multiMode}
                    ariaLabel="Main agent model"
                  />
                </div>
                {SUBAGENT_ROLES.map((item) => {
                  const stored = value.subagentModels?.[item.role] ?? ''
                  const selected =
                    stored && models.some((model) => model.id === stored) ? stored : ''
                  return (
                    <div
                      className={`agent-model-row ${item.role} ${multiMode ? '' : 'is-disabled'}`}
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
                        disabled={disabled || models.length === 0 || !multiMode}
                        ariaLabel={`${item.label} model`}
                      />
                    </div>
                  )
                })}
              </div>
              <p className="agent-policy-note">
                {multiMode
                  ? 'The Single Agent model applies when Single Agent mode is selected.'
                  : 'Subagent models and failure policies apply in Multi-Agent mode.'}
              </p>
            </div>

            <div className={`agent-policy-section ${multiMode ? '' : 'is-disabled'}`}>
              <div className="agent-mode-section-title">If a test fails</div>
              <div className="agent-policy-toggle" role="group" aria-label="Test failure policy">
                <button
                  type="button"
                  className={value.testFailurePolicy === 'autofix' ? 'active' : ''}
                  aria-pressed={value.testFailurePolicy === 'autofix'}
                  disabled={!multiMode}
                  onClick={() => setTestPolicy('autofix')}
                >
                  Fix it itself
                </button>
                <button
                  type="button"
                  className={value.testFailurePolicy === 'report' ? 'active' : ''}
                  aria-pressed={value.testFailurePolicy === 'report'}
                  disabled={!multiMode}
                  onClick={() => setTestPolicy('report')}
                >
                  Report to main agent
                </button>
              </div>
              <p className="agent-policy-note">{TEST_POLICY_TEXT[value.testFailurePolicy]}</p>
            </div>

            <div className={`agent-policy-section ${multiMode ? '' : 'is-disabled'}`}>
              <div className="agent-mode-section-title">If the preview does not match</div>
              <div className="agent-policy-toggle" role="group" aria-label="Preview mismatch policy">
                <button
                  type="button"
                  className={value.previewMismatchPolicy === 'autofix' ? 'active' : ''}
                  aria-pressed={value.previewMismatchPolicy === 'autofix'}
                  disabled={!multiMode}
                  onClick={() => setPreviewPolicy('autofix')}
                >
                  Fix it itself
                </button>
                <button
                  type="button"
                  className={value.previewMismatchPolicy === 'report' ? 'active' : ''}
                  aria-pressed={value.previewMismatchPolicy === 'report'}
                  disabled={!multiMode}
                  onClick={() => setPreviewPolicy('report')}
                >
                  Report to main agent
                </button>
              </div>
              <p className="agent-policy-note">{PREVIEW_POLICY_TEXT[value.previewMismatchPolicy]}</p>
            </div>
          </div>,
          document.body
        )}
    </div>
  )
}
