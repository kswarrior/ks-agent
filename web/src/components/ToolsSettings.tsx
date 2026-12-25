import { useEffect, useMemo, useRef, useState } from 'react'
import { getToolSettings, setToolEnabled } from '../api'
import type { ToolInfo, ToolSettings } from '../types'

type ToolFilter = 'all' | 'on' | 'off'

export function ToolsSettings() {
  const [settings, setSettings] = useState<ToolSettings | null>(null)
  const [loading, setLoading] = useState(true)
  const [error, setError] = useState<string | null>(null)
  const [query, setQuery] = useState('')
  const [filter, setFilter] = useState<ToolFilter>('all')
  const [pending, setPending] = useState<Set<string>>(() => new Set())
  const [saved, setSaved] = useState(false)
  const savedTimer = useRef<number | null>(null)

  useEffect(() => {
    let cancelled = false
    setLoading(true)
    void getToolSettings()
      .then((next) => {
        if (!cancelled) setSettings(next)
      })
      .catch((caught) => {
        if (!cancelled) setError(caught instanceof Error ? caught.message : String(caught))
      })
      .finally(() => {
        if (!cancelled) setLoading(false)
      })
    return () => {
      cancelled = true
      if (savedTimer.current !== null) window.clearTimeout(savedTimer.current)
    }
  }, [])

  const disabledSet = useMemo(() => new Set(settings?.disabled ?? []), [settings])

  const visibleTools = useMemo(() => {
    const needle = query.trim().toLowerCase()
    return (settings?.tools ?? []).filter((tool) => {
      const isOff = disabledSet.has(tool.name)
      if (filter === 'on' && isOff) return false
      if (filter === 'off' && !isOff) return false
      if (!needle) return true
      return `${tool.name} ${tool.description ?? ''} ${tool.category}`.toLowerCase().includes(needle)
    })
  }, [settings, disabledSet, query, filter])

  const groups = useMemo(() => {
    const out: Array<{ category: string; tools: ToolInfo[] }> = []
    for (const tool of visibleTools) {
      const category = tool.category || 'Other'
      const last = out[out.length - 1]
      if (last && last.category === category) last.tools.push(tool)
      else out.push({ category, tools: [tool] })
    }
    return out
  }, [visibleTools])

  const total = settings?.tools.length ?? 0
  const enabledCount = (settings?.tools ?? []).filter((tool) => !disabledSet.has(tool.name)).length

  const markSaved = () => {
    setSaved(true)
    if (savedTimer.current !== null) window.clearTimeout(savedTimer.current)
    savedTimer.current = window.setTimeout(() => setSaved(false), 2000)
  }

  const toggle = async (name: string, enabled: boolean) => {
    setError(null)
    setSaved(false)
    setPending((current) => new Set(current).add(name))
    setSettings((current) => {
      if (!current) return current
      const next = new Set(current.disabled)
      if (enabled) next.delete(name)
      else next.add(name)
      return { ...current, disabled: [...next].sort() }
    })
    try {
      await setToolEnabled(name, enabled)
      markSaved()
    } catch (caught) {
      setError(caught instanceof Error ? caught.message : String(caught))
      setSettings((current) => {
        if (!current) return current
        const next = new Set(current.disabled)
        if (enabled) next.add(name)
        else next.delete(name)
        return { ...current, disabled: [...next].sort() }
      })
    } finally {
      setPending((current) => {
        const next = new Set(current)
        next.delete(name)
        return next
      })
    }
  }

  const toolbarStatus =
    pending.size > 0 ? 'Saving…' : saved ? 'Saved' : null

  if (!settings) {
    return (
      <>
        <div className="settings-toolbar">
          <h3>Tools</h3>
        </div>
        {error && <div className="error-banner small">{error}</div>}
        <p className="empty-hint">{loading ? 'Loading tools…' : 'Tool settings are unavailable.'}</p>
      </>
    )
  }

  return (
    <>
      <div className="settings-toolbar">
        <h3>Tools</h3>
        {toolbarStatus && <span className="settings-saved">{toolbarStatus}</span>}
      </div>
      <p className="muted small tools-intro">
        Turn a tool off to hide it from the agent and block it from running in every chat. Per-chat
        extension toggles remain in the chat sidebar.
      </p>
      <div className="tools-controls">
        <input
          className="tools-search-input"
          type="search"
          value={query}
          onChange={(event) => setQuery(event.target.value)}
          placeholder="Search tools…"
          aria-label="Search tools"
        />
        <div className="segmented" role="group" aria-label="Filter tools">
          <button
            type="button"
            className={filter === 'all' ? 'active' : ''}
            onClick={() => setFilter('all')}
          >
            All
          </button>
          <button
            type="button"
            className={filter === 'on' ? 'active' : ''}
            onClick={() => setFilter('on')}
          >
            On
          </button>
          <button
            type="button"
            className={filter === 'off' ? 'active' : ''}
            onClick={() => setFilter('off')}
          >
            Off
          </button>
        </div>
        <span className="tools-count muted small">
          {enabledCount}/{total} on
          {(query.trim() || filter !== 'all') && ` · ${visibleTools.length} shown`}
        </span>
      </div>
      {error && <div className="error-banner small">{error}</div>}
      {groups.length === 0 ? (
        <p className="empty-hint">
          {query.trim() || filter !== 'all' ? 'No tools match the current search or filter.' : 'No tools available.'}
        </p>
      ) : (
        <div className="tools-groups">
          {groups.map((group) => {
            const groupOn = group.tools.filter((tool) => !disabledSet.has(tool.name)).length
            return (
              <section className="tools-group" key={group.category}>
                <div className="tools-group-head">
                  <h4>{group.category}</h4>
                  <span className="muted small">
                    {groupOn}/{group.tools.length} on
                  </span>
                </div>
                <div className="tools-grid">
                  {group.tools.map((tool) => {
                    const enabled = !disabledSet.has(tool.name)
                    const isPending = pending.has(tool.name)
                    return (
                      <div className={`tool-row ${enabled ? '' : 'off'}`.trim()} key={tool.name}>
                        <div className="tool-row-main">
                          <code className="tool-name" title={tool.name}>
                            {tool.name}
                          </code>
                          {tool.description && (
                            <span className="tool-description" title={tool.description}>
                              {tool.description}
                            </span>
                          )}
                        </div>
                        <label className="switch" title={enabled ? 'Tool is on' : 'Tool is off'}>
                          <input
                            type="checkbox"
                            checked={enabled}
                            disabled={isPending}
                            onChange={(event) => void toggle(tool.name, event.target.checked)}
                            aria-label={`${tool.name} ${enabled ? 'on' : 'off'}`}
                          />
                          <span className="switch-track" aria-hidden="true" />
                        </label>
                      </div>
                    )
                  })}
                </div>
              </section>
            )
          })}
        </div>
      )}
    </>
  )
}
