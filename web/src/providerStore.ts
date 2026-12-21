import * as api from './api'
import { inferModelCapabilities } from './modelCapabilities'
import type {
  DiscoveredModel,
  ModelEntry,
  ProviderDiscoveryRequest,
  ProviderDiscoveryResult,
  ProviderPublic
} from './types'

const MODE_KEY = 'ks.security.browserProviderStorage.v1'
const PROVIDERS_KEY = 'ks.security.providers.v1'
const MODELS_KEY = 'ks.security.models.v1'

interface StoredProvider {
  id: string
  name: string
  baseUrl: string
  modelsEndpoint: string
  apiKey: string
  createdAt: number
}

export interface BrowserRunConfig {
  provider: { baseUrl: string; apiKey: string }
  model: {
    id: string
    name: string
    modelId: string
    contextWindow: number
    vision: boolean
    audio: boolean
  }
}

function readRaw(key: string): string | null {
  try {
    return localStorage.getItem(key)
  } catch {
    return null
  }
}

function writeRaw(key: string, value: string): void {
  try {
    localStorage.setItem(key, value)
  } catch {
    // ignore storage failures
  }
}

function readArray<T>(key: string): T[] {
  const raw = readRaw(key)
  if (!raw) return []
  try {
    const parsed = JSON.parse(raw)
    return Array.isArray(parsed) ? (parsed as T[]) : []
  } catch {
    return []
  }
}

function writeArray(key: string, value: unknown[]): void {
  writeRaw(key, JSON.stringify(value))
}

function newLocalId(prefix: string): string {
  if (typeof crypto !== 'undefined' && typeof crypto.randomUUID === 'function') {
    return `${prefix}-${crypto.randomUUID()}`
  }
  return `${prefix}-${Date.now().toString(36)}-${Math.random().toString(36).slice(2, 10)}`
}

function trimBaseUrl(value: string): string {
  return value.trim().replace(/\/+$/, '')
}

function readProviders(): StoredProvider[] {
  return readArray<StoredProvider>(PROVIDERS_KEY)
    .filter((entry) => entry && typeof entry.id === 'string' && typeof entry.baseUrl === 'string')
    .map((entry) => ({
      ...entry,
      modelsEndpoint: typeof entry.modelsEndpoint === 'string' ? entry.modelsEndpoint : ''
    }))
}

function readModels(): ModelEntry[] {
  return readArray<ModelEntry>(MODELS_KEY)
    .filter((entry) => entry && typeof entry.id === 'string' && typeof entry.providerId === 'string')
    .map((entry) => {
      const inferred = inferModelCapabilities(entry.modelId)
      return {
        ...entry,
        contextWindow:
          typeof entry.contextWindow === 'number' && entry.contextWindow > 0
            ? entry.contextWindow
            : 128_000,
        vision: typeof entry.vision === 'boolean' ? entry.vision : inferred.vision,
        audio: typeof entry.audio === 'boolean' ? entry.audio : inferred.audio
      }
    })
}

function providerPublic(provider: StoredProvider): ProviderPublic {
  return {
    id: provider.id,
    name: provider.name,
    baseUrl: provider.baseUrl,
    modelsEndpoint: provider.modelsEndpoint,
    hasKey: Boolean(provider.apiKey),
    createdAt: provider.createdAt
  }
}

function modelsWithProviderNames(models: ModelEntry[], providers: StoredProvider[]): ModelEntry[] {
  const names = new Map(providers.map((provider) => [provider.id, provider.name]))
  return models.map((model) => ({ ...model, providerName: names.get(model.providerId) ?? model.providerName }))
}

export function isBrowserProviderStorage(): boolean {
  return readRaw(MODE_KEY) === '1'
}

export async function setBrowserProviderStorage(
  enabled: boolean,
  current: { providers: ProviderPublic[]; models: ModelEntry[] }
): Promise<void> {
  if (enabled) {
    if (readProviders().length === 0 && current.providers.length > 0) {
      writeArray(
        PROVIDERS_KEY,
        current.providers.map((provider) => ({
          id: provider.id,
          name: provider.name,
          baseUrl: provider.baseUrl,
          modelsEndpoint: provider.modelsEndpoint ?? '',
          apiKey: '',
          createdAt: provider.createdAt
        }))
      )
    }
    if (readModels().length === 0 && current.models.length > 0) {
      writeArray(
        MODELS_KEY,
        current.models.map((model) => {
          const inferred = inferModelCapabilities(model.modelId)
          return {
            ...model,
            vision: Boolean(model.vision ?? inferred.vision),
            audio: Boolean(model.audio ?? inferred.audio)
          }
        })
      )
    }
    writeRaw(MODE_KEY, '1')
    return
  }

  const localProviders = readProviders()
  const localModels = readModels()
  if (localProviders.length > 0 || localModels.length > 0) {
    const hostProviders = await api.listProviders()
    const hostModels = await api.listModels()
    const idMap = new Map<string, string>()
    for (const provider of localProviders) {
      const existing =
        hostProviders.find((entry) => entry.id === provider.id) ??
        hostProviders.find(
          (entry) => entry.name === provider.name && trimBaseUrl(entry.baseUrl) === trimBaseUrl(provider.baseUrl)
        )
      if (existing) {
        idMap.set(provider.id, existing.id)
        if (
          provider.apiKey ||
          existing.name !== provider.name ||
          trimBaseUrl(existing.baseUrl) !== trimBaseUrl(provider.baseUrl) ||
          (existing.modelsEndpoint ?? '') !== provider.modelsEndpoint
        ) {
          await api.updateProvider(existing.id, {
            name: provider.name,
            baseUrl: provider.baseUrl,
            modelsEndpoint: provider.modelsEndpoint,
            ...(provider.apiKey ? { apiKey: provider.apiKey } : {})
          })
        }
      } else {
        const created = await api.createProvider({
          name: provider.name,
          baseUrl: provider.baseUrl,
          modelsEndpoint: provider.modelsEndpoint,
          apiKey: provider.apiKey
        })
        idMap.set(provider.id, created.id)
      }
    }
    for (const model of localModels) {
      const providerId = idMap.get(model.providerId) ?? model.providerId
      const existing =
        hostModels.find((entry) => entry.id === model.id) ??
        hostModels.find((entry) => entry.providerId === providerId && entry.modelId === model.modelId)
      if (!existing) {
        const inferred = inferModelCapabilities(model.modelId)
        await api.createModel({
          providerId,
          name: model.name,
          modelId: model.modelId,
          contextWindow: model.contextWindow,
          vision: typeof model.vision === 'boolean' ? model.vision : inferred.vision,
          audio: typeof model.audio === 'boolean' ? model.audio : inferred.audio
        })
      } else if (existing.vision !== model.vision || existing.audio !== model.audio) {
        await api.updateModel(existing.id, {
          vision: typeof model.vision === 'boolean' ? model.vision : false,
          audio: typeof model.audio === 'boolean' ? model.audio : false
        })
      }
    }
  }
  writeRaw(MODE_KEY, '0')
}

export async function listProviders(): Promise<ProviderPublic[]> {
  if (!isBrowserProviderStorage()) return api.listProviders()
  return readProviders()
    .slice()
    .sort((a, b) => a.createdAt - b.createdAt)
    .map(providerPublic)
}

export async function createProvider(body: {
  name: string
  baseUrl: string
  apiKey: string
  modelsEndpoint?: string
}): Promise<ProviderPublic> {
  if (!isBrowserProviderStorage()) return api.createProvider(body)
  const provider: StoredProvider = {
    id: newLocalId('provider'),
    name: body.name.trim(),
    baseUrl: trimBaseUrl(body.baseUrl),
    modelsEndpoint: body.modelsEndpoint?.trim() ?? '',
    apiKey: body.apiKey.trim(),
    createdAt: Date.now()
  }
  writeArray(PROVIDERS_KEY, [...readProviders(), provider])
  return providerPublic(provider)
}

export async function updateProvider(
  id: string,
  body: { name?: string; baseUrl?: string; apiKey?: string; modelsEndpoint?: string }
): Promise<ProviderPublic> {
  if (!isBrowserProviderStorage()) return api.updateProvider(id, body)
  const providers = readProviders()
  const index = providers.findIndex((provider) => provider.id === id)
  if (index < 0) throw new Error('provider not found')
  const current = providers[index]
  const updated: StoredProvider = {
    ...current,
    name: body.name?.trim() || current.name,
    baseUrl: body.baseUrl !== undefined ? trimBaseUrl(body.baseUrl) : current.baseUrl,
    modelsEndpoint:
      body.modelsEndpoint !== undefined ? body.modelsEndpoint.trim() : current.modelsEndpoint,
    apiKey: body.apiKey !== undefined ? body.apiKey.trim() : current.apiKey
  }
  providers[index] = updated
  writeArray(PROVIDERS_KEY, providers)
  return providerPublic(updated)
}

export async function deleteProvider(id: string): Promise<{ ok: true }> {
  if (!isBrowserProviderStorage()) return api.deleteProvider(id)
  writeArray(
    PROVIDERS_KEY,
    readProviders().filter((provider) => provider.id !== id)
  )
  writeArray(
    MODELS_KEY,
    readModels().filter((model) => model.providerId !== id)
  )
  return { ok: true }
}

export async function discoverModels(
  input: {
    providerId?: string | null
    baseUrl: string
    apiKey?: string
    useStoredKey?: boolean
    adapter?: string
    modelsEndpoint?: string
  },
  signal?: AbortSignal
): Promise<ProviderDiscoveryResult> {
  if (!isBrowserProviderStorage()) {
    const body: ProviderDiscoveryRequest = { baseUrl: input.baseUrl.trim() }
    if (input.providerId) body.providerId = input.providerId
    if (input.adapter) body.adapter = input.adapter
    if (input.modelsEndpoint !== undefined) body.modelsEndpoint = input.modelsEndpoint.trim()
    const apiKey = input.apiKey?.trim() ?? ''
    if (apiKey) body.apiKey = apiKey
    else if (input.providerId && input.useStoredKey) body.useStoredKey = true
    return api.discoverProviderModels(body, signal)
  }

  let baseUrl = input.baseUrl.trim()
  let apiKey = input.apiKey?.trim() ?? ''
  let modelsEndpoint = input.modelsEndpoint
  if (input.providerId) {
    const stored = readProviders().find((provider) => provider.id === input.providerId)
    if (!baseUrl && stored) baseUrl = trimBaseUrl(stored.baseUrl)
    if (!apiKey && input.useStoredKey && stored) apiKey = stored.apiKey.trim()
    if (modelsEndpoint === undefined) modelsEndpoint = stored?.modelsEndpoint ?? ''
  }
  const body: ProviderDiscoveryRequest = { baseUrl }
  if (apiKey) body.apiKey = apiKey
  if (input.adapter) body.adapter = input.adapter
  if (modelsEndpoint && modelsEndpoint.trim()) body.modelsEndpoint = modelsEndpoint.trim()
  return api.discoverProviderModels(body, signal)
}

export async function syncProviderModels(
  providerId: string,
  discovered: DiscoveredModel[]
): Promise<{ ok: true; added: number }> {
  if (!isBrowserProviderStorage()) return api.syncProviderModels(providerId, discovered)
  if (!readProviders().some((provider) => provider.id === providerId)) {
    throw new Error('provider not found')
  }
  const existing = readModels()
  const seen = new Set(
    existing.filter((model) => model.providerId === providerId).map((model) => model.modelId)
  )
  const now = Date.now()
  const additions: ModelEntry[] = []
  for (const item of discovered) {
    const modelId = typeof item?.id === 'string' ? item.id.trim() : ''
    if (!modelId || modelId.length > 500 || modelId.includes('\0') || seen.has(modelId)) continue
    seen.add(modelId)
    const providedName = typeof item?.name === 'string' ? item.name.replace(/\0/g, '').trim() : ''
    const rawName = providedName && providedName !== modelId ? providedName : modelId
    const name = rawName.slice(0, 100).trim() || modelId.slice(0, 100)
    const inferred = inferModelCapabilities(modelId)
    additions.push({
      id: newLocalId('model'),
      providerId,
      name,
      modelId,
      contextWindow: 128_000,
      vision: inferred.vision,
      audio: inferred.audio,
      createdAt: now + additions.length
    })
  }
  if (additions.length > 0) writeArray(MODELS_KEY, [...existing, ...additions])
  return { ok: true, added: additions.length }
}

export async function listModels(): Promise<ModelEntry[]> {
  if (!isBrowserProviderStorage()) return api.listModels()
  return modelsWithProviderNames(readModels(), readProviders())
    .slice()
    .sort((a, b) => a.createdAt - b.createdAt)
}

export async function createModel(body: {
  providerId: string
  name: string
  modelId: string
  contextWindow?: number
  vision?: boolean
  audio?: boolean
}): Promise<ModelEntry> {
  if (!isBrowserProviderStorage()) return api.createModel(body)
  const inferred = inferModelCapabilities(body.modelId)
  const model: ModelEntry = {
    id: newLocalId('model'),
    providerId: body.providerId,
    name: body.name.trim(),
    modelId: body.modelId.trim(),
    contextWindow: body.contextWindow ?? 128_000,
    vision: body.vision ?? inferred.vision,
    audio: body.audio ?? inferred.audio,
    createdAt: Date.now()
  }
  writeArray(MODELS_KEY, [...readModels(), model])
  return modelsWithProviderNames([model], readProviders())[0]
}

export async function updateModel(
  id: string,
  body: {
    providerId?: string
    name?: string
    modelId?: string
    contextWindow?: number
    vision?: boolean
    audio?: boolean
  }
): Promise<ModelEntry> {
  if (!isBrowserProviderStorage()) return api.updateModel(id, body)
  const models = readModels()
  const index = models.findIndex((model) => model.id === id)
  if (index < 0) throw new Error('model not found')
  const current = models[index]
  const updated: ModelEntry = {
    ...current,
    providerId: body.providerId ?? current.providerId,
    name: body.name?.trim() || current.name,
    modelId: body.modelId?.trim() || current.modelId,
    contextWindow: body.contextWindow ?? current.contextWindow,
    vision: body.vision ?? current.vision,
    audio: body.audio ?? current.audio
  }
  models[index] = updated
  writeArray(MODELS_KEY, models)
  return modelsWithProviderNames([updated], readProviders())[0]
}

export async function updateModelContext(id: string, contextWindow: number): Promise<ModelEntry> {
  return updateModel(id, { contextWindow })
}

export async function deleteModel(id: string): Promise<{ ok: true }> {
  if (!isBrowserProviderStorage()) return api.deleteModel(id)
  writeArray(
    MODELS_KEY,
    readModels().filter((model) => model.id !== id)
  )
  return { ok: true }
}

export function browserRunConfig(modelId: string): BrowserRunConfig | null {
  if (!isBrowserProviderStorage()) return null
  const providerMap = new Map(readProviders().map((provider) => [provider.id, provider]))
  const model = readModels().find((entry) => entry.id === modelId)
  const provider = model ? providerMap.get(model.providerId) : undefined
  if (!model || !provider) {
    throw new Error('The selected model is not stored in this browser. Add it again in Settings → Models.')
  }
  return {
    provider: { baseUrl: provider.baseUrl, apiKey: provider.apiKey },
    model: {
      id: model.id,
      name: model.name,
      modelId: model.modelId,
      contextWindow: model.contextWindow,
      vision: model.vision,
      audio: model.audio
    }
  }
}
