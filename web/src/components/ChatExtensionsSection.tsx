import { useMemo, useState } from 'react'
import type { ChatExtensionsState, ExtensionKind } from '../types'

type Scope = 'common' | 'project'

type Item = {
  kind: ExtensionKind
  name: string
  label: string
  detail?: string
  enabled: boolean
  scope: Scope
  warning?: boolean
  title?: string
}

const KIND_LABEL: Record<ExtensionKind, string> = {
  skill: 'Skills',
  knowledge: 'Knowledge',
  mcp: 'MCP servers',
  lsp: 'Language servers',
  browser: 'Browser'
}

export function ChatExtensionsSection({
  extensions,
  disabled = false,
  onToggle
}: {
  extensions: ChatExtensionsState | null
  disabled?: boolean
  onToggle: (kind: ExtensionKind, name: string, enabled: boolean) => Promise<void>
}) {
  const [pending, setPending] = useState<string | null>(null)
  const [error, setError] = useState<string | null>(null)

  const normalizeScope = (projects: string[] | null | undefined): Scope =>
    projects && projects.length > 0 ? 'project' : 'common'

  const sections = useMemo(() => {
    const sortItems = (items: Item[]) =>
      [...items].sort((a, b) => {
        if (a.scope !== b.scope) return a.scope === 'common' ? -1 : 1
        return a.label.localeCompare(b.label)
      })

    const skills: Item[] = (extensions?.skills ?? []).map((skill) => ({
      kind: 'skill',
      name: skill.name,
      label: skill.name,
      detail: skill.description,
      enabled: skill.enabled,
      scope: normalizeScope(skill.projects),
      title: skill.description
    }))
    const knowledge: Item[] = (extensions?.knowledge ?? []).map((entry) => ({
      kind: 'knowledge',
      name: entry.id,
      label: entry.title,
      detail: entry.source,
      enabled: entry.enabled,
      scope: entry.scope === 'global' ? 'common' : 'project'
    }))
    const mcp: Item[] = (extensions?.mcpServers ?? []).map((server) => {
      const unavailable = server.status === 'error'
      const toolCount = server.tools?.length ?? 0
      return {
        kind: 'mcp',
        name: server.name,
        label: server.name,
        detail: `${server.transport} · ${toolCount} tool${toolCount === 1 ? '' : 's'}${unavailable ? ' · unavailable' : ''}`,
        enabled: server.enabled,
        scope: normalizeScope(server.projects),
        warning: unavailable,
        title: server.error
      }
    })
    const lsp: Item[] = (extensions?.lspServers ?? []).map((server) => {
      const status =
        server.status === 'error'
          ? ' · unavailable'
          : server.status === 'ready'
            ? ' · running'
            : server.status === 'starting'
              ? ' · starting'
              : ''
      return {
        kind: 'lsp',
        name: server.name,
        label: server.name,
        detail: `${(server.extensions ?? []).join(', ')}${status}`,
        enabled: server.enabled,
        scope: normalizeScope(server.projects),
        warning: server.status === 'error',
        title: server.error
      }
    })

    const browser: Item[] = [
      {
        kind: 'browser',
        name: 'browser',
        label: 'AI browser (Chromium)',
        detail: 'Web search (Google/Bing), navigation, forms, downloads, tabs and sessions',
        enabled: extensions?.browserEnabled ?? true,
        scope: 'common',
        title: 'Disable to block all browser_* tools in this chat'
      }
    ]

    return [
      { kind: 'skill' as const, items: sortItems(skills) },
      { kind: 'knowledge' as const, items: sortItems(knowledge) },
      { kind: 'mcp' as const, items: sortItems(mcp) },
      { kind: 'lsp' as const, items: sortItems(lsp) },
      { kind: 'browser' as const, items: sortItems(browser) }
    ]
  }, [extensions])

  const allItems = sections.flatMap((section) => section.items)
  const total = allItems.length
  const enabledCount = allItems.filter((item) => item.enabled).length

  const toggle = async (item: Item, enabled: boolean) => {
    const key = `${item.kind}:${item.name}`
    setPending(key)
    setError(null)
    try {
      await onToggle(item.kind, item.name, enabled)
    } catch (caught) {
      setError(caught instanceof Error ? caught.message : String(caught))
    } finally {
      setPending(null)
    }
  }

  if (extensions === null) {
    return (
      <div className="chat-extensions-empty">Loading skills, knowledge, MCP servers and language servers…</div>
    )
  }

  if (total === 0) {
    return (
      <div className="chat-extensions-empty">
        No skills, knowledge, MCP servers or language servers are enabled for this project. Configure
        them in Extensions first.
      </div>
    )
  }

  return (
    <div className="chat-extensions-inline">
      <div className="chat-extensions-summary">
        <span>
          {enabledCount}/{total} enabled in this chat
        </span>
        <span className="muted">Common items apply to all projects; project items are scoped to this project.</span>
      </div>
      {error && <div className="chat-extensions-error">{error}</div>}
      <div className="chat-extensions-groups">
        {sections.map((section) =>
          section.items.length ? (
            <div className="chat-extensions-group" key={section.kind}>
              <div className="chat-extensions-group-head">
                <span>{KIND_LABEL[section.kind]}</span>
                <span className="muted">
                  {section.items.filter((item) => item.enabled).length}/{section.items.length}
                </span>
              </div>
              {section.items.map((item) => {
                const key = `${item.kind}:${item.name}`
                return (
                  <label className="chat-extension-row" key={key}>
                    <input
                      type="checkbox"
                      checked={item.enabled}
                      disabled={disabled || pending === key}
                      onChange={(event) => void toggle(item, event.target.checked)}
                    />
                    <span className="chat-extension-main">
                      <span className="chat-extension-name">{item.label}</span>
                      {item.detail && (
                        <span
                          className={`chat-extension-detail ${item.warning ? 'warn' : ''}`}
                          title={item.title}
                        >
                          {item.detail}
                        </span>
                      )}
                    </span>
                    <span
                      className={`chat-extension-scope ${item.scope}`}
                      title={
                        item.scope === 'common'
                          ? 'Enabled for all projects'
                          : 'Scoped to this project'
                      }
                    >
                      {item.scope === 'common' ? 'Common' : 'Project'}
                    </span>
                  </label>
                )
              })}
            </div>
          ) : null
        )}
      </div>
      <p className="agent-policy-note">
        Uncheck an item to disable it in this chat only. Global and project configuration stays in
        Extensions.
      </p>
    </div>
  )
}
