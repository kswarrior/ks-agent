import { decodeEntities, stripTags } from './webutil.js'

export interface WebSearchResult {
  title: string
  url: string
  snippet?: string
}

export interface WebSearchEngine {
  id: string
  name: string
}

export interface WebSearchOptions {
  engineId?: string
  limit?: number
  timeoutMs?: number
  signal?: AbortSignal
}

const ENGINES: WebSearchEngine[] = [{ id: 'duckduckgo', name: 'DuckDuckGo' }]

const USER_AGENT =
  'Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/124.0 Safari/537.36'

function findEngine(engineId?: string): WebSearchEngine {
  if (!engineId) return ENGINES[0]
  const wanted = engineId.trim().toLowerCase()
  const engine = ENGINES.find((item) => item.id.toLowerCase() === wanted || item.name.toLowerCase() === wanted)
  if (!engine) {
    throw new Error(`Unknown search engine: ${engineId} (available: ${ENGINES.map((item) => item.id).join(', ')})`)
  }
  return engine
}

function resolveDuckDuckGoUrl(rawHref: string): string {
  let href = decodeEntities(rawHref.trim())
  if (href.startsWith('//')) href = `https:${href}`
  try {
    const parsed = new URL(href, 'https://duckduckgo.com')
    const target = parsed.searchParams.get('uddg')
    if (target) return target
    return parsed.toString()
  } catch {
    return href
  }
}

function parseDuckDuckGoResults(html: string, limit: number): WebSearchResult[] {
  const snippetPattern = /<a[^>]*class="[^"]*result__snippet[^"]*"[^>]*>([\s\S]*?)<\/a>/gi
  const snippets: string[] = []
  for (const match of html.matchAll(snippetPattern)) {
    const text = stripTags(match[1])
    if (text) snippets.push(text)
  }

  const results: WebSearchResult[] = []
  const linkPattern =
    /<a[^>]*class="[^"]*result__a[^"]*"[^>]*href="([^"]*)"[^>]*>([\s\S]*?)<\/a>/gi
  for (const match of html.matchAll(linkPattern)) {
    const url = resolveDuckDuckGoUrl(match[1])
    const title = stripTags(match[2])
    if (!url || !title) continue
    const result: WebSearchResult = { title, url }
    const snippet = snippets[results.length]
    if (snippet) result.snippet = snippet
    results.push(result)
    if (results.length >= limit) break
  }
  return results
}

async function searchDuckDuckGo(
  query: string,
  options: Required<Pick<WebSearchOptions, 'limit' | 'timeoutMs'>> & { signal?: AbortSignal }
): Promise<WebSearchResult[]> {
  const controller = new AbortController()
  const timer = setTimeout(() => controller.abort(new Error('websearch timed out')), options.timeoutMs)
  const onAbort = () => controller.abort(options.signal?.reason)
  options.signal?.addEventListener('abort', onAbort, { once: true })
  try {
    const response = await fetch('https://html.duckduckgo.com/html/', {
      method: 'POST',
      headers: {
        'content-type': 'application/x-www-form-urlencoded',
        'user-agent': USER_AGENT,
        accept: 'text/html,application/xhtml+xml'
      },
      body: new URLSearchParams({ q: query }).toString(),
      signal: controller.signal
    })
    if (!response.ok) {
      throw new Error(`DuckDuckGo responded with ${response.status}`)
    }
    const html = await response.text()
    return parseDuckDuckGoResults(html, options.limit)
  } finally {
    clearTimeout(timer)
    options.signal?.removeEventListener('abort', onAbort)
  }
}

export async function searchWeb(
  query: string,
  options: WebSearchOptions = {}
): Promise<{ engine: WebSearchEngine; results: WebSearchResult[] }> {
  const engine = findEngine(options.engineId)
  const limit = Math.min(Math.max(options.limit ?? 8, 1), 20)
  const timeoutMs = Math.min(Math.max(options.timeoutMs ?? 30_000, 1_000), 120_000)
  const results = await searchDuckDuckGo(query, { limit, timeoutMs, signal: options.signal })
  return { engine, results }
}
