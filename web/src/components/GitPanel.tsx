import { useCallback, useEffect, useMemo, useState } from 'react'
import * as api from '../api'
import type { GitBranch, GitCommit, GitDiff, GitFileStatus, GitStatus, Project } from '../types'
import { ConfirmModal, PromptModal } from './Modal'

function GitBranchIcon({ className = '' }: { className?: string }) {
  return (
    <svg className={className} viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.8" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
      <line x1="6" y1="3" x2="6" y2="15" />
      <circle cx="18" cy="6" r="3" />
      <circle cx="6" cy="18" r="3" />
      <path d="M18 9a9 9 0 0 1-9 9" />
    </svg>
  )
}

function PlusIcon({ className = '' }: { className?: string }) {
  return (
    <svg className={className} viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
      <line x1="12" y1="5" x2="12" y2="19" />
      <line x1="5" y1="12" x2="19" y2="12" />
    </svg>
  )
}

function MinusIcon({ className = '' }: { className?: string }) {
  return (
    <svg className={className} viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
      <line x1="5" y1="12" x2="19" y2="12" />
    </svg>
  )
}

function RefreshIcon({ className = '' }: { className?: string }) {
  return (
    <svg className={className} viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.8" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
      <polyline points="23 4 23 10 17 10" />
      <path d="M20.49 15a9 9 0 1 1-2.12-9.36L23 10" />
    </svg>
  )
}

function ChevronLeftIcon({ className = '' }: { className?: string }) {
  return (
    <svg className={className} viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
      <polyline points="15 18 9 12 15 6" />
    </svg>
  )
}

function CheckIcon({ className = '' }: { className?: string }) {
  return (
    <svg className={className} viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="2.2" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
      <path d="m5 12 4 4L19 6" />
    </svg>
  )
}

function UndoIcon({ className = '' }: { className?: string }) {
  return (
    <svg className={className} viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.8" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
      <polyline points="9 14 4 9 9 4" />
      <path d="M20 20v-7a4 4 0 0 0-4-4H4" />
    </svg>
  )
}

function PullIcon({ className = '' }: { className?: string }) {
  return (
    <svg className={className} viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.8" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
      <path d="M12 3v12" />
      <polyline points="7 10 12 15 17 10" />
      <path d="M5 21h14" />
    </svg>
  )
}

function PushIcon({ className = '' }: { className?: string }) {
  return (
    <svg className={className} viewBox="0 0 24 24" fill="none" stroke="currentColor" strokeWidth="1.8" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
      <path d="M12 21V9" />
      <polyline points="7 14 12 9 17 14" />
      <path d="M5 3h14" />
    </svg>
  )
}

function errorMessage(error: unknown): string {
  return error instanceof Error ? error.message : String(error)
}

function formatWhen(value: string): string {
  const date = new Date(value)
  if (Number.isNaN(date.getTime())) return value
  const now = new Date()
  if (date.toDateString() === now.toDateString()) {
    return date.toLocaleTimeString([], { hour: '2-digit', minute: '2-digit' })
  }
  return date.toLocaleDateString([], {
    month: 'short',
    day: 'numeric',
    year: date.getFullYear() === now.getFullYear() ? undefined : 'numeric'
  })
}

type BadgeTone = 'add' | 'mod' | 'del' | 'conflict'

function badgeInfo(code: string, file: GitFileStatus): { label: string; tone: BadgeTone } {
  if (file.conflict || code === 'U') return { label: 'U', tone: 'conflict' }
  switch (code) {
    case '?':
      return { label: '?', tone: 'add' }
    case 'A':
      return { label: 'A', tone: 'add' }
    case 'D':
      return { label: 'D', tone: 'del' }
    case 'M':
      return { label: 'M', tone: 'mod' }
    case 'R':
      return { label: 'R', tone: 'mod' }
    case 'C':
      return { label: 'C', tone: 'add' }
    default: {
      const label = code.trim()
      return { label: label || '•', tone: 'mod' }
    }
  }
}

function diffLineClass(line: string): string {
  if (line.startsWith('+++') || line.startsWith('---')) return 'meta'
  if (line.startsWith('@@')) return 'hunk'
  if (line.startsWith('+')) return 'add'
  if (line.startsWith('-')) return 'del'
  if (
    line.startsWith('diff --git') ||
    line.startsWith('index ') ||
    line.startsWith('new file') ||
    line.startsWith('deleted file') ||
    line.startsWith('similarity index') ||
    line.startsWith('rename ')
  ) {
    return 'meta'
  }
  return 'context'
}

export function GitPanel({ project }: { project: Project }) {
  const [status, setStatus] = useState<GitStatus | null>(null)
  const [branches, setBranches] = useState<GitBranch[]>([])
  const [commits, setCommits] = useState<GitCommit[]>([])
  const [loading, setLoading] = useState(true)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<string | null>(null)
  const [notice, setNotice] = useState<string | null>(null)
  const [view, setView] = useState<'changes' | 'history'>('changes')
  const [commitMessage, setCommitMessage] = useState('')
  const [diffTarget, setDiffTarget] = useState<{ path: string; staged: boolean } | null>(null)
  const [diff, setDiff] = useState<GitDiff | null>(null)
  const [diffLoading, setDiffLoading] = useState(false)
  const [newBranchOpen, setNewBranchOpen] = useState(false)
  const [discardTarget, setDiscardTarget] = useState<GitFileStatus | null>(null)

  const fetchGit = useCallback(
    async (showLoading: boolean, reportError = true) => {
      if (showLoading) setLoading(true)
      try {
        const next = await api.getProjectGitStatus(project.id)
        setStatus(next)
        if (next.isRepo) {
          const [nextBranches, nextCommits] = await Promise.all([
            api.getProjectGitBranches(project.id),
            api.getProjectGitLog(project.id, 30)
          ])
          setBranches(nextBranches)
          setCommits(nextCommits)
        } else {
          setBranches([])
          setCommits([])
        }
        if (reportError) setError(null)
      } catch (caught) {
        if (reportError) setError(errorMessage(caught))
      } finally {
        if (showLoading) setLoading(false)
      }
    },
    [project.id]
  )

  useEffect(() => {
    setStatus(null)
    setBranches([])
    setCommits([])
    setLoading(true)
    setError(null)
    setNotice(null)
    setView('changes')
    setCommitMessage('')
    setDiffTarget(null)
    setDiff(null)
    setDiffLoading(false)
    setNewBranchOpen(false)
    setDiscardTarget(null)
  }, [project.id])

  useEffect(() => {
    void fetchGit(true)
  }, [fetchGit])

  useEffect(() => {
    if (!notice) return
    const timer = setTimeout(() => setNotice(null), 4000)
    return () => clearTimeout(timer)
  }, [notice])

  useEffect(() => {
    if (!status?.isRepo) return
    const timer = setInterval(() => {
      if (document.hidden || busy || diffTarget) return
      void fetchGit(false, false)
    }, 5000)
    return () => clearInterval(timer)
  }, [status?.isRepo, busy, diffTarget, fetchGit])

  const runAction = async (action: () => Promise<unknown>, successNotice?: string) => {
    setBusy(true)
    setError(null)
    try {
      await action()
      await fetchGit(false)
      if (successNotice) setNotice(successNotice)
    } catch (caught) {
      setError(errorMessage(caught))
    } finally {
      setBusy(false)
    }
  }

  const loadDiff = async (path: string, staged: boolean) => {
    setDiff(null)
    setDiffLoading(true)
    try {
      setDiff(await api.getProjectGitDiff(project.id, path, staged))
      setError(null)
    } catch (caught) {
      setError(errorMessage(caught))
    } finally {
      setDiffLoading(false)
    }
  }

  const openDiff = (path: string, staged: boolean) => {
    setDiffTarget({ path, staged })
    void loadDiff(path, staged)
  }

  const closeDiff = () => {
    setDiffTarget(null)
    setDiff(null)
    setDiffLoading(false)
  }

  const initRepo = () => runAction(() => api.initProjectGit(project.id), 'Initialized git repository')

  const stage = (paths: string[]) => runAction(() => api.stageProjectGitPaths(project.id, paths))
  const unstage = (paths: string[]) => runAction(() => api.unstageProjectGitPaths(project.id, paths))

  const discardFile = async (file: GitFileStatus) => {
    await runAction(
      () => api.discardProjectGitPaths(project.id, [file.path]),
      `Discarded changes in ${file.path}`
    )
  }

  const commit = async () => {
    const message = commitMessage.trim()
    if (!message || busy) return
    setBusy(true)
    setError(null)
    try {
      const result = await api.commitProjectGit(project.id, message)
      setCommitMessage('')
      await fetchGit(false)
      setNotice(result.hash ? `Committed ${result.hash}` : 'Committed')
    } catch (caught) {
      setError(errorMessage(caught))
    } finally {
      setBusy(false)
    }
  }

  const checkout = (branchName: string, create = false) => {
    const name = branchName.trim()
    if (!name || busy) return
    if (!create && name === status?.branch) return
    void runAction(
      () => api.checkoutProjectGitBranch(project.id, name, create),
      create ? `Created branch ${name}` : `Switched to ${name}`
    )
  }

  const sync = async (kind: 'push' | 'pull') => {
    if (busy) return
    setBusy(true)
    setError(null)
    try {
      const result =
        kind === 'push' ? await api.pushProjectGit(project.id) : await api.pullProjectGit(project.id)
      await fetchGit(false)
      const lines = result.output
        .split('\n')
        .map((line) => line.trim())
        .filter(Boolean)
      setNotice(lines[lines.length - 1] || (kind === 'push' ? 'Pushed' : 'Pulled'))
    } catch (caught) {
      setError(errorMessage(caught))
    } finally {
      setBusy(false)
    }
  }

  const files = status?.files ?? []
  const stagedFiles = useMemo(() => files.filter((file) => file.staged), [files])
  const changeFiles = useMemo(
    () => files.filter((file) => file.untracked || (file.worktree !== ' ' && file.worktree !== '!')),
    [files]
  )
  const stagedPaths = useMemo(() => stagedFiles.map((file) => file.path), [stagedFiles])
  const changePaths = useMemo(() => changeFiles.map((file) => file.path), [changeFiles])
  const branchNames = useMemo(() => {
    const names = branches.map((branch) => branch.name)
    if (status?.branch && !names.includes(status.branch)) names.unshift(status.branch)
    return names
  }, [branches, status?.branch])

  if (diffTarget) {
    return (
      <div className="git-panel">
        <div className="git-diff-head">
          <button className="icon-btn" onClick={closeDiff} aria-label="Back to changes" title="Back">
            <ChevronLeftIcon className="icon-btn-icon" />
          </button>
          <span className="git-diff-path" title={diffTarget.path}>
            {diffTarget.path}
          </span>
          <span className={`git-badge ${diffTarget.staged ? 'add' : 'mod'}`}>
            {diffTarget.staged ? 'staged' : 'worktree'}
          </span>
          <button
            className="icon-btn"
            onClick={() => void loadDiff(diffTarget.path, diffTarget.staged)}
            disabled={diffLoading}
            aria-label="Refresh diff"
            title="Refresh diff"
          >
            <RefreshIcon className="icon-btn-icon" />
          </button>
        </div>
        {error && <div className="error-banner small">{error}</div>}
        {diffLoading ? (
          <div className="files-empty">Loading diff…</div>
        ) : !diff || !diff.text ? (
          <div className="files-empty">No diff to show</div>
        ) : (
          <>
            <div className="git-diff" role="region" aria-label={`Diff for ${diff.path}`}>
              <div className="git-diff-text">
                {diff.text.split('\n').map((line, index) => (
                  <div key={index} className={`git-diff-line ${diffLineClass(line)}`}>
                    {line === '' ? '\u00a0' : line}
                  </div>
                ))}
              </div>
            </div>
            {diff.truncated && <div className="git-truncated">Diff truncated — showing the first part.</div>}
          </>
        )}
      </div>
    )
  }

  const renderFileRow = (file: GitFileStatus, staged: boolean) => {
    const code = staged ? file.index : file.untracked ? '?' : file.worktree
    const info = badgeInfo(code, file)
    const canDiscard =
      !staged && !file.untracked && !file.conflict && file.worktree !== ' ' && file.worktree !== '?'
    return (
      <div key={`${staged ? 'staged' : 'change'}-${file.path}`} className="git-file-row">
        <button
          className="git-file-main"
          onClick={() => openDiff(file.path, staged)}
          title={file.oldPath ? `${file.oldPath} → ${file.path}` : file.path}
        >
          <span className={`git-badge ${info.tone}`}>{info.label}</span>
          <span className="git-file-name">{file.path}</span>
        </button>
        {staged ? (
          <button
            className="git-file-btn"
            onClick={() => void unstage([file.path])}
            disabled={busy}
            aria-label={`Unstage ${file.path}`}
            title="Unstage"
          >
            <MinusIcon className="git-file-btn-icon" />
          </button>
        ) : (
          <>
            {canDiscard && (
              <button
                className="git-file-btn danger"
                onClick={() => setDiscardTarget(file)}
                disabled={busy}
                aria-label={`Discard changes in ${file.path}`}
                title="Discard changes"
              >
                <UndoIcon className="git-file-btn-icon" />
              </button>
            )}
            <button
              className="git-file-btn"
              onClick={() => void stage([file.path])}
              disabled={busy}
              aria-label={`Stage ${file.path}`}
              title="Stage"
            >
              <PlusIcon className="git-file-btn-icon" />
            </button>
          </>
        )}
      </div>
    )
  }

  return (
    <div className="git-panel">
      {loading && !status ? (
        <div className="files-empty">Loading git status…</div>
      ) : !status ? (
        <div className="git-empty">
          <GitBranchIcon className="git-empty-icon" />
          <strong>Git status unavailable</strong>
          {error && <div className="error-banner small">{error}</div>}
          <button className="btn ghost small" onClick={() => void fetchGit(true)} disabled={busy}>
            Retry
          </button>
        </div>
      ) : !status.available ? (
        <div className="git-empty">
          <GitBranchIcon className="git-empty-icon" />
          <strong>Git not installed</strong>
          <p>Install git on the server to manage version control from this panel.</p>
        </div>
      ) : !status.isRepo ? (
        <div className="git-empty">
          <GitBranchIcon className="git-empty-icon" />
          <strong>Not a git repository</strong>
          <p>Initialize a repository to track changes, commit and switch branches.</p>
          {error && <div className="error-banner small">{error}</div>}
          <button className="btn primary small" onClick={() => void initRepo()} disabled={busy}>
            {busy ? 'Initializing…' : 'Initialize repository'}
          </button>
        </div>
      ) : (
        <>
          <div className="git-toolbar">
            <select
              className="input git-branch-select"
              value={status.detached ? '' : status.branch}
              onChange={(event) => checkout(event.target.value)}
              disabled={busy || (branches.length === 0 && !status.detached)}
              aria-label="Current branch"
              title="Switch branch"
            >
              {status.detached && <option value="">Detached at {status.branch}</option>}
              {branchNames.map((name) => (
                <option key={name} value={name}>
                  {name}
                </option>
              ))}
            </select>
            <button
              className="icon-btn"
              onClick={() => setNewBranchOpen(true)}
              disabled={busy}
              aria-label="New branch"
              title="New branch"
            >
              <PlusIcon className="icon-btn-icon" />
            </button>
            <button
              className="icon-btn"
              onClick={() => void fetchGit(true)}
              disabled={busy}
              aria-label="Refresh git status"
              title="Refresh"
            >
              <RefreshIcon className="icon-btn-icon" />
            </button>
          </div>

          <div className="git-sync">
            <div className="git-sync-info">
              <span className="git-upstream" title={status.upstream || status.remote || 'No remote'}>
                {status.upstream ?? (status.remote ? status.remote : 'No remote')}
              </span>
              {status.ahead > 0 && <span className="git-chip ahead">↑{status.ahead}</span>}
              {status.behind > 0 && <span className="git-chip behind">↓{status.behind}</span>}
            </div>
            {status.remote && (
              <div className="git-sync-actions">
                <button
                  className="btn ghost small"
                  onClick={() => void sync('pull')}
                  disabled={busy || status.detached}
                  title="Pull from remote"
                >
                  <PullIcon className="btn-icon" />
                  Pull
                </button>
                <button
                  className="btn ghost small"
                  onClick={() => void sync('push')}
                  disabled={busy || status.detached}
                  title="Push to remote"
                >
                  <PushIcon className="btn-icon" />
                  Push
                </button>
              </div>
            )}
          </div>

          {error && <div className="error-banner small">{error}</div>}
          {notice && <div className="files-notice">{notice}</div>}

          <div className="git-subtabs" role="tablist" aria-label="Git sections">
            <button
              role="tab"
              aria-selected={view === 'changes'}
              className={`git-subtab ${view === 'changes' ? 'active' : ''}`}
              onClick={() => setView('changes')}
            >
              Changes{files.length > 0 ? ` ${files.length}` : ''}
            </button>
            <button
              role="tab"
              aria-selected={view === 'history'}
              className={`git-subtab ${view === 'history' ? 'active' : ''}`}
              onClick={() => setView('history')}
            >
              History{commits.length > 0 ? ` ${commits.length}` : ''}
            </button>
          </div>

          {view === 'history' ? (
            <div className="git-scroll">
              {commits.length === 0 ? (
                <div className="files-empty">No commits yet</div>
              ) : (
                <div className="git-log">
                  {commits.map((entry) => (
                    <div key={entry.hash} className="git-log-row">
                      <div className="git-log-top">
                        <code className="git-log-hash">{entry.shortHash}</code>
                        <span className="git-log-subject" title={entry.subject}>
                          {entry.subject}
                        </span>
                      </div>
                      <div className="git-log-meta">
                        <span>{entry.author}</span>
                        <span>{formatWhen(entry.date)}</span>
                      </div>
                      {entry.refs && (
                        <div className="git-log-refs">
                          {entry.refs
                            .split(',')
                            .map((ref) => ref.trim().replace(/^HEAD -> /, ''))
                            .filter(Boolean)
                            .map((ref) => (
                              <span key={ref} className="git-ref">
                                {ref}
                              </span>
                            ))}
                        </div>
                      )}
                    </div>
                  ))}
                </div>
              )}
            </div>
          ) : (
            <>
              <div className="git-scroll">
                {stagedFiles.length === 0 && changeFiles.length === 0 ? (
                  <div className="git-clean">
                    <CheckIcon className="git-clean-icon" />
                    <strong>Working tree clean</strong>
                    <p>No uncommitted changes in this project.</p>
                  </div>
                ) : (
                  <>
                    {stagedFiles.length > 0 && (
                      <section className="git-section" aria-label="Staged changes">
                        <div className="git-section-head">
                          <span>
                            Staged changes <span className="git-count">{stagedFiles.length}</span>
                          </span>
                          <button
                            className="btn ghost small"
                            onClick={() => void unstage(stagedPaths)}
                            disabled={busy}
                          >
                            Unstage all
                          </button>
                        </div>
                        {stagedFiles.map((file) => renderFileRow(file, true))}
                      </section>
                    )}
                    {changeFiles.length > 0 && (
                      <section className="git-section" aria-label="Changes">
                        <div className="git-section-head">
                          <span>
                            Changes <span className="git-count">{changeFiles.length}</span>
                          </span>
                          <button
                            className="btn ghost small"
                            onClick={() => void stage(changePaths)}
                            disabled={busy}
                          >
                            Stage all
                          </button>
                        </div>
                        {changeFiles.map((file) => renderFileRow(file, false))}
                      </section>
                    )}
                  </>
                )}
              </div>
              <div className="git-commit">
                <textarea
                  className="input git-commit-input"
                  rows={2}
                  value={commitMessage}
                  onChange={(event) => setCommitMessage(event.target.value)}
                  onKeyDown={(event) => {
                    if (event.key === 'Enter' && (event.metaKey || event.ctrlKey)) {
                      event.preventDefault()
                      void commit()
                    }
                  }}
                  placeholder={stagedFiles.length > 0 ? 'Commit message' : 'Stage changes to commit'}
                  aria-label="Commit message"
                />
                <div className="git-commit-foot">
                  <span className="git-commit-hint">
                    {stagedFiles.length > 0
                      ? `${stagedFiles.length} staged${commitMessage.trim() ? ' · Ctrl+Enter' : ''}`
                      : 'Nothing staged'}
                  </span>
                  <button
                    className="btn primary small"
                    onClick={() => void commit()}
                    disabled={busy || stagedFiles.length === 0 || !commitMessage.trim()}
                  >
                    Commit
                  </button>
                </div>
              </div>
            </>
          )}
        </>
      )}

      {newBranchOpen && (
        <PromptModal
          title="New branch"
          label="Branch name"
          initialValue=""
          onClose={() => setNewBranchOpen(false)}
          onSubmit={(name) => checkout(name, true)}
        />
      )}
      {discardTarget && (
        <ConfirmModal
          title="Discard changes"
          message={`Discard uncommitted changes in "${discardTarget.path}"? This cannot be undone.`}
          confirmLabel="Discard"
          onConfirm={() => void discardFile(discardTarget)}
          onClose={() => setDiscardTarget(null)}
        />
      )}
    </div>
  )
}
