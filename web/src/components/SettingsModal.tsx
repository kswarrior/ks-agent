import { useEffect, useState } from 'react'
import * as api from '../api'
import { getDatabaseSettings, getRetrySettings, moveDatabase, resetRetrySettings, updateRetrySettings } from '../api'
import type { DatabaseSettings, ModelEntry, ProviderPublic, RetrySettings } from '../types'
import { Modal } from './Modal'
import { ProvidersManager } from './ProvidersManager'
import { ToolsSettings } from './ToolsSettings'

type SettingsTab = 'providers' | 'tools' | 'retry' | 'database' | 'security'
const RETRY_STATUS_CODES = [408, 409, 425, 429]

function parseStatusCodes(value: string): { codes: number[]; invalid: string[] } {
  const parts = value.split(/[\s,]+/).filter(Boolean)
  const codes: number[] = []
  const invalid: string[] = []
  for (const part of parts) {
    const code = Number(part)
    if (Number.isInteger(code) && code >= 400 && code <= 599) {
      if (!codes.includes(code)) codes.push(code)
    } else {
      invalid.push(part)
    }
  }
  codes.sort((a, b) => a - b)
  return { codes, invalid }
}

function formatBytes(bytes: number): string {
  if (bytes < 1024) return `${bytes} B`
  const units = ['KB', 'MB', 'GB', 'TB']
  let value = bytes / 1024
  let unit = 0
  while (value >= 1024 && unit < units.length - 1) {
    value /= 1024
    unit += 1
  }
  return `${value < 10 ? value.toFixed(1) : Math.round(value)} ${units[unit]}`
}

function trimTrailingSeparators(value: string): string {
  return value.replace(/[\\/]+$/, '')
}

export function SettingsModal({
  providers,
  models,
  browserProviderStorage,
  onBrowserProviderStorageChange,
  onClose,
  onRefresh
}: {
  providers: ProviderPublic[]
  models: ModelEntry[]
  browserProviderStorage: boolean
  onBrowserProviderStorageChange: (enabled: boolean) => Promise<void>
  onClose: () => void
  onRefresh: () => Promise<void>
}) {
  const [tab, setTab] = useState<SettingsTab>('providers')
  const [error, setError] = useState<string | null>(null)
  const [securityBusy, setSecurityBusy] = useState(false)
  const [securityNotice, setSecurityNotice] = useState<string | null>(null)
  const [retrySettings, setRetrySettings] = useState<RetrySettings | null>(null)
  const [retryDraft, setRetryDraft] = useState<RetrySettings | null>(null)
  const [retryCodes, setRetryCodes] = useState('')
  const [retryLoading, setRetryLoading] = useState(true)
  const [retrySaving, setRetrySaving] = useState(false)
  const [retrySaved, setRetrySaved] = useState(false)
  const [databaseSettings, setDatabaseSettings] = useState<DatabaseSettings | null>(null)
  const [databaseTarget, setDatabaseTarget] = useState('')
  const [databaseLoading, setDatabaseLoading] = useState(true)
  const [databaseSaving, setDatabaseSaving] = useState(false)
  const [databaseSaved, setDatabaseSaved] = useState(false)
  const [loginSettings, setLoginSettings] = useState<api.LoginSettings | null>(null)
  const [loginBusy, setLoginBusy] = useState(false)
  useEffect(() => {
    let cancelled = false
    setRetryLoading(true)
    void getRetrySettings()
      .then((settings) => {
        if (cancelled) return
        setRetrySettings(settings)
        setRetryDraft(settings)
        setRetryCodes(settings.retryOnStatusCodes.join(', '))
      })
      .catch((caught) => {
        if (!cancelled) setError(caught instanceof Error ? caught.message : String(caught))
      })
      .finally(() => {
        if (!cancelled) setRetryLoading(false)
      })
    return () => {
      cancelled = true
    }
  }, [])

  useEffect(() => {
    let cancelled = false
    setDatabaseLoading(true)
    void getDatabaseSettings()
      .then((settings) => {
        if (!cancelled) setDatabaseSettings(settings)
      })
      .catch((caught) => {
        if (!cancelled) setError(caught instanceof Error ? caught.message : String(caught))
      })
      .finally(() => {
        if (!cancelled) setDatabaseLoading(false)
      })
    return () => {
      cancelled = true
    }
  }, [])

  const openTab = (next: SettingsTab) => {
    setTab(next)
    setError(null)
  }
  useEffect(() => {
    let cancelled = false
    void api
      .getLoginSettings()
      .then((settings) => {
        if (!cancelled) setLoginSettings(settings)
      })
      .catch(() => {
        if (!cancelled) setLoginSettings(null)
      })
    return () => {
      cancelled = true
    }
  }, [])

  const changeLoginEnabled = async (enabled: boolean) => {
    setLoginBusy(true)
    setError(null)
    setSecurityNotice(null)
    try {
      const settings = await api.setLoginEnabled(enabled)
      setLoginSettings(settings)
      setSecurityNotice(
        enabled
          ? 'Login is on. New sessions must sign in with the server password; this browser stays signed in.'
          : 'Login is off. KS Agent no longer requires a password.'
      )
    } catch (caught) {
      if (caught instanceof api.LoginRequiredError && window.confirm('Login is now required. Reload and sign in with the server password?')) {
        window.location.reload()
      } else {
        setError(caught instanceof Error ? caught.message : String(caught))
      }
    } finally {
      setLoginBusy(false)
    }
  }

  const signOut = async () => {
    setLoginBusy(true)
    setError(null)
    setSecurityNotice(null)
    try {
      await api.logout()
      setLoginSettings((current) => (current ? { ...current, effectiveEnabled: false } : current))
      setSecurityNotice('Signed out. Reload and sign in with the password to continue.')
    } catch (caught) {
      if (caught instanceof api.LoginRequiredError) {
        setSecurityNotice('Signed out. Reload and sign in with the password to continue.')
      } else {
        setError(caught instanceof Error ? caught.message : String(caught))
      }
    } finally {
      setLoginBusy(false)
    }
  }

  const changeSecurityStorage = async (enabled: boolean) => {
    setSecurityBusy(true)
    setError(null)
    setSecurityNotice(null)
    try {
      await onBrowserProviderStorageChange(enabled)
      setSecurityNotice(
        enabled
          ? 'Providers and models are now stored in this browser. Existing entries were copied without API keys — re-enter each key on the Providers tab.'
          : 'Providers and models are saved on the host again. Browser entries were merged into the host database.'
      )
    } catch (caught) {
      setError(caught instanceof Error ? caught.message : String(caught))
    } finally {
      setSecurityBusy(false)
    }
  }
  const updateRetry = <K extends keyof RetrySettings>(key: K, value: RetrySettings[K]) => {
    setRetrySaved(false)
    setRetryDraft((current) => (current ? { ...current, [key]: value } : current))
  }

  const parsedCodes = parseStatusCodes(retryCodes)

  const toggleStatusCode = (code: number) => {
    const next = parsedCodes.codes.includes(code)
      ? parsedCodes.codes.filter((entry) => entry !== code)
      : [...parsedCodes.codes, code]
    next.sort((a, b) => a - b)
    setRetrySaved(false)
    setRetryCodes(next.join(', '))
  }

  const retryDirty =
    Boolean(retryDraft && retrySettings) &&
    JSON.stringify({ ...retryDraft, retryOnStatusCodes: parsedCodes.codes }) !==
      JSON.stringify(retrySettings)

  const saveRetry = async () => {
    if (!retryDraft) return
    if (parsedCodes.invalid.length) {
      setError(`Invalid HTTP status code: ${parsedCodes.invalid.join(', ')}. Use 400–599.`)
      return
    }
    if (retryDraft.baseDelayMs < 100 || retryDraft.baseDelayMs > 120_000) {
      setError('Initial delay must be between 100 and 120000 ms.')
      return
    }
    if (retryDraft.maxDelayMs < retryDraft.baseDelayMs || retryDraft.maxDelayMs > 600_000) {
      setError('Max delay must be at least the initial delay and at most 600000 ms.')
      return
    }
    if (retryDraft.maxRetries < 0 || retryDraft.maxRetries > 100) {
      setError('Retries must be between 0 and 100, or use unlimited.')
      return
    }
    if (retryDraft.multiplier < 1 || retryDraft.multiplier > 10) {
      setError('Backoff multiplier must be between 1 and 10.')
      return
    }
    setRetrySaving(true)
    setError(null)
    setRetrySaved(false)
    try {
      const saved = await updateRetrySettings({ ...retryDraft, retryOnStatusCodes: parsedCodes.codes })
      setRetrySettings(saved)
      setRetryDraft(saved)
      setRetryCodes(saved.retryOnStatusCodes.join(', '))
      setRetrySaved(true)
    } catch (caught) {
      setError(caught instanceof Error ? caught.message : String(caught))
    } finally {
      setRetrySaving(false)
    }
  }

  const resetRetry = async () => {
    setRetrySaving(true)
    setError(null)
    setRetrySaved(false)
    try {
      const saved = await resetRetrySettings()
      setRetrySettings(saved)
      setRetryDraft(saved)
      setRetryCodes(saved.retryOnStatusCodes.join(', '))
      setRetrySaved(true)
    } catch (caught) {
      setError(caught instanceof Error ? caught.message : String(caught))
    } finally {
      setRetrySaving(false)
    }
  }

  const moveDatabaseLocation = async () => {
    const target = databaseTarget.trim()
    if (!target || !databaseSettings) return
    setDatabaseSaving(true)
    setError(null)
    setDatabaseSaved(false)
    try {
      const next = await moveDatabase(target)
      setDatabaseSettings(next)
      setDatabaseTarget('')
      setDatabaseSaved(true)
      await onRefresh()
    } catch (caught) {
      setError(caught instanceof Error ? caught.message : String(caught))
    } finally {
      setDatabaseSaving(false)
    }
  }
  const retryPanel = !retryDraft ? (
    <p className="empty-hint">{retryLoading ? 'Loading retry settings…' : 'Retry settings are unavailable.'}</p>
  ) : (
    <>
      <div className="settings-toolbar">
        <h3>Retry</h3>
        {retrySaved && <span className="settings-saved">Saved</span>}
      </div>
      <div className="settings-card retry-master">
        <div className="settings-card-main">
          <strong>Automatic retry</strong>
          <span className="muted small">
            Retry provider requests after transient failures such as rate limits, server errors and network
            timeouts.
          </span>
        </div>
        <label className="switch">
          <input
            type="checkbox"
            checked={retryDraft.enabled}
            onChange={(event) => updateRetry('enabled', event.target.checked)}
            aria-label="Enable automatic retry"
          />
          <span className="switch-track" aria-hidden="true" />
        </label>
      </div>

      <fieldset className="retry-fields" disabled={!retryDraft.enabled}>
        <div className="settings-section">
          <div className="settings-section-head">
            <h4>Attempts</h4>
            <div className="segmented" role="group" aria-label="Retry limit">
              <button
                type="button"
                className={!retryDraft.unlimited ? 'active' : ''}
                onClick={() => updateRetry('unlimited', false)}
              >
                Limited
              </button>
              <button
                type="button"
                className={retryDraft.unlimited ? 'active' : ''}
                onClick={() => updateRetry('unlimited', true)}
              >
                Unlimited
              </button>
            </div>
          </div>
          <label className="field">
            <span>Retries after the first attempt</span>
            <input
              type="number"
              min={0}
              max={100}
              step={1}
              value={retryDraft.maxRetries}
              disabled={retryDraft.unlimited}
              onChange={(event) => updateRetry('maxRetries', Number(event.target.value))}
            />
          </label>
          <p className="muted small">
            {retryDraft.unlimited
              ? 'Keeps retrying until the request succeeds, you stop the run, or the error is not retryable.'
              : `Up to ${retryDraft.maxRetries + 1} total attempt${retryDraft.maxRetries === 0 ? '' : 's'} (the first try plus ${retryDraft.maxRetries} retr${retryDraft.maxRetries === 1 ? 'y' : 'ies'}).`}
          </p>
        </div>

        <div className="settings-section">
          <h4>Backoff</h4>
          <div className="settings-inline-grid">
            <label className="field">
              <span>Initial delay (ms)</span>
              <input
                type="number"
                min={100}
                max={120000}
                step={100}
                value={retryDraft.baseDelayMs}
                onChange={(event) => updateRetry('baseDelayMs', Number(event.target.value))}
              />
            </label>
            <label className="field">
              <span>Max delay (ms)</span>
              <input
                type="number"
                min={100}
                max={600000}
                step={100}
                value={retryDraft.maxDelayMs}
                onChange={(event) => updateRetry('maxDelayMs', Number(event.target.value))}
              />
            </label>
            <label className="field">
              <span>Backoff multiplier</span>
              <input
                type="number"
                min={1}
                max={10}
                step={0.1}
                value={retryDraft.multiplier}
                onChange={(event) => updateRetry('multiplier', Number(event.target.value))}
              />
            </label>
          </div>
          <div className="settings-checks">
            <label className="check-row">
              <input
                type="checkbox"
                checked={retryDraft.jitter}
                onChange={(event) => updateRetry('jitter', event.target.checked)}
              />
              Add random jitter (75–100% of the delay)
            </label>
            <label className="check-row">
              <input
                type="checkbox"
                checked={retryDraft.honorRetryAfter}
                onChange={(event) => updateRetry('honorRetryAfter', event.target.checked)}
              />
              Honor the Retry-After response header
            </label>
          </div>
        </div>

        <div className="settings-section">
          <h4>Retry when</h4>
          <div className="settings-checks">
            <label className="check-row">
              <input
                type="checkbox"
                checked={retryDraft.retryOnNetwork}
                onChange={(event) => updateRetry('retryOnNetwork', event.target.checked)}
              />
              Network errors and timeouts
            </label>
            <label className="check-row">
              <input
                type="checkbox"
                checked={retryDraft.retryOnServerErrors}
                onChange={(event) => updateRetry('retryOnServerErrors', event.target.checked)}
              />
              Server errors (5xx)
            </label>
          </div>
          <div className="settings-field">
            <span className="field-label">Additional HTTP status codes</span>
            <div className="code-chips">
              {RETRY_STATUS_CODES.map((code) => (
                <button
                  type="button"
                  key={code}
                  className={`code-chip ${parsedCodes.codes.includes(code) ? 'active' : ''}`}
                  onClick={() => toggleStatusCode(code)}
                  aria-pressed={parsedCodes.codes.includes(code)}
                >
                  {code}
                </button>
              ))}
            </div>
            <input
              value={retryCodes}
              onChange={(event) => {
                setRetrySaved(false)
                setRetryCodes(event.target.value)
              }}
              placeholder="e.g. 429, 503"
              aria-label="Retry status codes"
            />
            <p className={`muted small ${parsedCodes.invalid.length ? 'field-error' : ''}`}>
              {parsedCodes.invalid.length
                ? `Invalid code${parsedCodes.invalid.length === 1 ? '' : 's'}: ${parsedCodes.invalid.join(', ')}`
                : 'Comma-separated status codes between 400 and 599. 429 is the usual rate-limit code.'}
            </p>
          </div>
        </div>
      </fieldset>

      <div className="settings-form-actions">
        <button type="button" className="btn ghost" onClick={() => void resetRetry()} disabled={retrySaving}>
          Reset defaults
        </button>
        <button
          type="button"
          className="btn primary"
          onClick={() => void saveRetry()}
          disabled={retrySaving || !retryDirty || parsedCodes.invalid.length > 0}
        >
          {retrySaving ? 'Saving…' : 'Save retry settings'}
        </button>
      </div>
    </>
  )

  const databaseTargetValue = databaseTarget.trim()
  const databaseTargetSame =
    Boolean(databaseSettings && databaseTargetValue) &&
    trimTrailingSeparators(databaseTargetValue) === trimTrailingSeparators(databaseSettings?.directory ?? '')

  const databasePanel = !databaseSettings ? (
    <p className="empty-hint">
      {databaseLoading ? 'Loading database settings…' : 'Database settings are unavailable.'}
    </p>
  ) : (
    <>
      <div className="settings-toolbar">
        <h3>Database</h3>
        {databaseSaved && <span className="settings-saved">Database moved</span>}
      </div>
      <div className="settings-section">
        <h4>Current location</h4>
        <code className="database-path">{databaseSettings.path}</code>
        <p className="muted small">
          {formatBytes(databaseSettings.sizeBytes)} on disk · Default: <code>{databaseSettings.defaultPath}</code>
        </p>
      </div>
      <form
        className="settings-form"
        onSubmit={(event) => {
          event.preventDefault()
          void moveDatabaseLocation()
        }}
      >
        <div className="settings-section">
          <h4>Move database</h4>
          <label className="field">
            <span>New folder</span>
            <input
              value={databaseTarget}
              onChange={(event) => {
                setDatabaseTarget(event.target.value)
                setDatabaseSaved(false)
                setError(null)
              }}
              placeholder={databaseSettings.defaultDirectory}
              disabled={databaseSaving || databaseSettings.managedByEnv}
            />
            <small className="muted">Absolute folder path. The database file keeps its current name.</small>
          </label>
          <p className="muted small">
            The database is checkpointed, copied and verified before the old copy is removed. If anything goes
            wrong, the current database stays in place.
          </p>
        </div>
        {databaseSettings.managedByEnv && (
          <p className="muted small field-error">
            Database location is pinned by KS_DB_PATH. Unset it and restart to move the database here.
          </p>
        )}
        <div className="settings-form-actions">
          <button
            type="button"
            className="btn ghost"
            onClick={() => {
              setDatabaseTarget(databaseSettings.defaultDirectory)
              setDatabaseSaved(false)
              setError(null)
            }}
            disabled={databaseSaving || databaseSettings.managedByEnv}
          >
            Use default folder
          </button>
          <button
            className="btn primary"
            type="submit"
            disabled={
              databaseSaving || !databaseTargetValue || databaseTargetSame || databaseSettings.managedByEnv
            }
          >
            {databaseSaving ? 'Moving…' : 'Move database'}
          </button>
        </div>
      </form>
    </>
  )

  const securityPanel = (
    <>
      <div className="settings-toolbar">
        <h3>Security</h3>
        {securityNotice && <span className="settings-saved">Saved</span>}
      </div>
      <div className="settings-card retry-master">
        <div className="settings-card-main">
          <strong>Login</strong>
          <span className="muted small">
            {loginSettings === null
              ? 'Checking login status…'
              : loginSettings.passwordSet
                ? 'Require a password to use KS Agent. Set it on the server with the KS_LOGIN_PASSWORD environment variable; sessions last 7 days.'
                : 'Set the KS_LOGIN_PASSWORD environment variable on the server to enable password sign-in, then turn this on.'}
          </span>
        </div>
        <label className="switch">
          <input
            type="checkbox"
            checked={loginSettings?.enabled ?? false}
            onChange={(event) => void changeLoginEnabled((event.target as HTMLInputElement).checked)}
            disabled={loginBusy || loginSettings === null || (loginSettings.passwordSet === false && !loginSettings.enabled)}
            aria-label="Login"
          />
          <span className="switch-track" aria-hidden="true" />
        </label>
      </div>
      {loginSettings && loginSettings.passwordSet && loginSettings.enabled && (
        <button className="btn" onClick={() => void signOut()} disabled={loginBusy}>
          Sign out
        </button>
      )}
      <div className="settings-card retry-master">
        <div className="settings-card-main">
          <strong>Store providers and models in this browser</strong>
          <span className="muted small">
            Off: providers, models and API keys are saved in the host SQLite database. On: they are saved in this
            browser's localStorage; the selected provider endpoint and key are sent to the host only to discover
            models or run a chat.
          </span>
        </div>
        <label className="switch">
          <input
            type="checkbox"
            checked={browserProviderStorage}
            onChange={(event) => void changeSecurityStorage(event.target.checked)}
            disabled={securityBusy}
            aria-label="Store providers and models in this browser"
          />
          <span className="switch-track" aria-hidden="true" />
        </label>
      </div>
      <div className="settings-section">
        <h4>How it works</h4>
        <p className="muted small">
          With browser storage enabled, provider entries and model entries never touch the host database. Model
          discovery requests and chat runs include the selected provider endpoint and key in the request body;
          the host uses them for that request and does not save them to the database.
        </p>
        <p className="muted small">
          The first time you enable this, the host providers and models are copied into this browser without API
          keys. Re-enter the keys on the Providers tab. Turning the option off merges browser entries back into the
          host database.
        </p>
      </div>
      {browserProviderStorage && (
        <p className="muted small field-error">
          Providers and models are currently browser-only. Other browsers will not see them until you add them
          again or turn this option off.
        </p>
      )}
      {securityNotice && <p className="muted small">{securityNotice}</p>}
    </>
  )
  return (
    <Modal title="Settings" onClose={onClose} wide fullHeight>
      <div className="settings-tabs" role="tablist" aria-label="Settings">
        <button
          className={`settings-tab ${tab === 'providers' ? 'active' : ''}`}
          onClick={() => openTab('providers')}
          role="tab"
          aria-selected={tab === 'providers'}
        >
          Providers
        </button>
        <button
          className={`settings-tab ${tab === 'tools' ? 'active' : ''}`}
          onClick={() => openTab('tools')}
          role="tab"
          aria-selected={tab === 'tools'}
        >
          Tools
        </button>
        <button
          className={`settings-tab ${tab === 'retry' ? 'active' : ''}`}
          onClick={() => openTab('retry')}
          role="tab"
          aria-selected={tab === 'retry'}
        >
          Retry
        </button>
        <button
          className={`settings-tab ${tab === 'database' ? 'active' : ''}`}
          onClick={() => openTab('database')}
          role="tab"
          aria-selected={tab === 'database'}
        >
          Database
        </button>
        <button
          className={`settings-tab ${tab === 'security' ? 'active' : ''}`}
          onClick={() => openTab('security')}
          role="tab"
          aria-selected={tab === 'security'}
        >
          Security
        </button>
      </div>

      {error && <div className="error-banner">{error}</div>}

      {tab === 'providers' ? (
        <ProvidersManager
          providers={providers}
          models={models}
          browserProviderStorage={browserProviderStorage}
          onRefresh={onRefresh}
        />
      ) : tab === 'tools' ? (
        <ToolsSettings />
      ) : tab === 'retry' ? (
        retryPanel
      ) : tab === 'database' ? (
        databasePanel
      ) : (
        securityPanel
      )}
    </Modal>
  )
}
