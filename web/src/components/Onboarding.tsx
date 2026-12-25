import { useState } from 'react'
import type { CreateProjectInput, ModelEntry, Project, ProviderPublic } from '../types'
import { Logo } from './Logo'
import { ProjectForm } from './ProjectForm'
import { ProvidersManager } from './ProvidersManager'

type OnboardingStep = 'welcome' | 'setup'

const FEATURES = [
  {
    title: 'Your code stays local',
    body: 'Projects, files, terminals and agent runs live on your machine. Only model requests go to the provider you choose.',
    icon: (
      <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.8" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
        <rect x="4" y="10" width="16" height="10" rx="2" />
        <path d="M8 10V7a4 4 0 0 1 8 0v3" />
      </svg>
    )
  },
  {
    title: 'Bring any model',
    body: 'Connect OpenAI, Gemini, DeepSeek, OpenRouter, Ollama or any OpenAI-compatible endpoint and pick its models.',
    icon: (
      <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.8" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
        <path d="M12 3v4M12 17v4M3 12h4M17 12h4M5.6 5.6l2.8 2.8M15.6 15.6l2.8 2.8M18.4 5.6l-2.8 2.8M8.4 15.6l-2.8 2.8" />
        <circle cx="12" cy="12" r="3" />
      </svg>
    )
  },
  {
    title: 'Real dev tools',
    body: 'Chat with an agent that reads and edits files, runs commands, checks git, uses MCP tools, skills and language servers.',
    icon: (
      <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.8" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
        <path d="m8 9-3 3 3 3M16 9l3 3-3 3M13.5 6l-3 12" />
      </svg>
    )
  },
  {
    title: 'Built for projects',
    body: 'Keep chats, summaries, previews and Android runs organized per project so every task stays in context.',
    icon: (
      <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.8" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
        <path d="M3.5 7.5A2 2 0 0 1 5.5 5.5h4l2 2h7a2 2 0 0 1 2 2v8a2 2 0 0 1-2 2h-13a2 2 0 0 1-2-2Z" />
      </svg>
    )
  }
] as const

function OnboardingHeader() {
  return (
    <header className="onboarding-head">
      <div className="onboarding-brand">
        <Logo className="onboarding-logo" />
        <div className="onboarding-brand-text">
          <strong>KS Agent</strong>
          <span>Local-first coding agent</span>
        </div>
      </div>
      <div className="onboarding-owner">
        <span className="onboarding-owner-label">Owner</span>
        <strong>KS Warrior</strong>
      </div>
    </header>
  )
}

export function Onboarding({
  projects,
  providers,
  models,
  browserProviderStorage,
  onCreateProject,
  onRefreshSettings,
  onFinish
}: {
  projects: Project[]
  providers: ProviderPublic[]
  models: ModelEntry[]
  browserProviderStorage: boolean
  onCreateProject: (input: CreateProjectInput) => Promise<void>
  onRefreshSettings: () => Promise<void>
  onFinish: () => Promise<void>
}) {
  const [step, setStep] = useState<OnboardingStep>('welcome')
  const [finishing, setFinishing] = useState(false)
  const [finishError, setFinishError] = useState<string | null>(null)

  const finish = async () => {
    if (finishing) return
    setFinishing(true)
    setFinishError(null)
    try {
      await onFinish()
    } catch (caught) {
      setFinishError(caught instanceof Error ? caught.message : String(caught))
    } finally {
      setFinishing(false)
    }
  }

  if (step === 'welcome') {
    return (
      <div className="onboarding onboarding-welcome">
        <OnboardingHeader />
        <main className="onboarding-welcome-main">
          <div className="onboarding-hero">
            <span className="onboarding-kicker">Welcome to KS Agent</span>
            <h1>Your local-first coding agent</h1>
            <p>
              KS Agent works directly inside your project folders with the models and tools you choose.
              Set up a project, provider and model once, then start building.
            </p>
          </div>
          <div className="onboarding-features">
            {FEATURES.map((feature) => (
              <article className="onboarding-feature" key={feature.title}>
                <span className="onboarding-feature-icon">{feature.icon}</span>
                <div>
                  <strong>{feature.title}</strong>
                  <p>{feature.body}</p>
                </div>
              </article>
            ))}
          </div>
        </main>
        <footer className="onboarding-welcome-foot">
          <button
            type="button"
            className="btn primary onboarding-setup-btn"
            onClick={() => setStep('setup')}
          >
            Setup
            <svg viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
              <path d="M5 12h14M13 6l6 6-6 6" />
            </svg>
          </button>
          <span className="muted small">Takes a minute — add a project and connect a provider.</span>
        </footer>
      </div>
    )
  }

  return (
    <div className="onboarding onboarding-setup-page">
      <OnboardingHeader />
      <main className="onboarding-setup-main">
        <div className="onboarding-setup-title">
          <button type="button" className="btn ghost small" onClick={() => setStep('welcome')}>
            ← Back
          </button>
          <h1>Set up KS Agent</h1>
          <p className="muted">
            Add a project and connect a provider with models. Everything here can also be changed later
            from the sidebar and Settings.
          </p>
        </div>

        {finishError && <div className="error-banner">{finishError}</div>}

        <section className="onboarding-section">
          <div className="onboarding-section-head">
            <span className="onboarding-step-badge">1</span>
            <div>
              <h2>Add a project</h2>
              <p className="muted small">
                Create a new folder, use an existing folder in place, or copy or move a folder into KS
                Agent.
              </p>
            </div>
          </div>
          {projects.length > 0 && (
            <div className="onboarding-ready" role="status">
              <span className="muted small">Projects ready:</span>
              {projects.map((project) => (
                <span className="onboarding-chip" key={project.id}>
                  {project.name}
                </span>
              ))}
            </div>
          )}
          <ProjectForm onCreate={onCreateProject} />
        </section>

        <section className="onboarding-section">
          <div className="onboarding-section-head">
            <span className="onboarding-step-badge">2</span>
            <div>
              <h2>Add providers &amp; models</h2>
              <p className="muted small">
                Pick a provider preset or use any OpenAI-compatible endpoint, find models from its
                endpoint, or add a model ID manually.
              </p>
            </div>
          </div>
          <ProvidersManager
            providers={providers}
            models={models}
            browserProviderStorage={browserProviderStorage}
            onRefresh={onRefreshSettings}
          />
        </section>

        <div className="onboarding-finish">
          <p className="muted small">
            Providers, models, retry, database and security settings stay available later in Settings.
          </p>
          <button
            type="button"
            className="btn primary onboarding-finish-btn"
            onClick={() => void finish()}
            disabled={finishing}
          >
            {finishing ? 'Starting…' : 'Start using KS Agent'}
          </button>
        </div>
      </main>
    </div>
  )
}
