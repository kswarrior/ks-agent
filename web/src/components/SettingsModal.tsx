import { useEffect, useState } from 'react'
import { createPortal } from 'react-dom'
import * as api from '../api'
import { getDatabaseSettings, getRetrySettings, moveDatabase, resetRetrySettings, updateRetrySettings } from '../api'
import {
  createModel,
  createProvider,
  deleteModel,
  deleteProvider,
  discoverModels,
  syncProviderModels,
  updateModel,
  updateModelContext,
  updateProvider
} from '../providerStore'
import type {
  DatabaseSettings,
  DiscoveredModel,
  ModelEntry,
  ProviderPublic,
  RetrySettings
} from '../types'
import { inferModelCapabilities } from '../modelCapabilities'
import { Modal, PromptModal } from './Modal'
import { SelectMenu } from './SelectMenu'

type SettingsTab = 'providers' | 'retry' | 'database' | 'security'
type SettingsView =
  | 'list'
  | 'provider-picker'
  | 'add-provider'
  | 'edit-provider'
  | 'discover-models'
  | 'add-model'
  | 'edit-model'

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

type ProviderPreset = {
  id: string
  name: string
  baseUrl: string
  hint: string
  mark: string
}

const PROVIDER_PRESETS: ProviderPreset[] = [
  {
    id: 'openai',
    name: 'OpenAI',
    baseUrl: 'https://api.openai.com/v1',
    hint: 'GPT and o-series models',
    mark: 'AI'
  },
  {
    id: 'google',
    name: 'Google Gemini',
    baseUrl: 'https://generativelanguage.googleapis.com/v1beta/openai',
    hint: 'Gemini via the OpenAI-compatible API',
    mark: 'G'
  },
  {
    id: 'nvidia',
    name: 'NVIDIA NIM',
    baseUrl: 'https://integrate.api.nvidia.com/v1',
    hint: 'Nemotron and hosted NIM models',
    mark: 'N'
  },
  {
    id: 'deepseek',
    name: 'DeepSeek',
    baseUrl: 'https://api.deepseek.com/v1',
    hint: 'DeepSeek Chat and Reasoner',
    mark: 'DS'
  },
  {
    id: 'openrouter',
    name: 'OpenRouter',
    baseUrl: 'https://openrouter.ai/api/v1',
    hint: 'Hundreds of models with one key',
    mark: 'OR'
  },
  {
    id: 'groq',
    name: 'Groq',
    baseUrl: 'https://api.groq.com/openai/v1',
    hint: 'Very fast inference',
    mark: 'GQ'
  },
  {
    id: 'mistral',
    name: 'Mistral AI',
    baseUrl: 'https://api.mistral.ai/v1',
    hint: 'Mistral and Codestral models',
    mark: 'M'
  },
  {
    id: 'xai',
    name: 'xAI',
    baseUrl: 'https://api.x.ai/v1',
    hint: 'Grok models',
    mark: 'X'
  },
  {
    id: 'together',
    name: 'Together AI',
    baseUrl: 'https://api.together.xyz/v1',
    hint: 'Open models at scale',
    mark: 'T'
  },
  {
    id: 'fireworks',
    name: 'Fireworks AI',
    baseUrl: 'https://api.fireworks.ai/inference/v1',
    hint: 'Fast open-model inference',
    mark: 'F'
  },
  {
    id: 'cerebras',
    name: 'Cerebras',
    baseUrl: 'https://api.cerebras.ai/v1',
    hint: 'Ultra-fast inference',
    mark: 'C'
  },
  {
    id: 'moonshot',
    name: 'Moonshot (Kimi)',
    baseUrl: 'https://api.moonshot.ai/v1',
    hint: 'Kimi models',
    mark: 'K'
  },
  {
    id: 'ollama',
    name: 'Ollama',
    baseUrl: 'http://localhost:11434/v1',
    hint: 'Local models · no key needed',
    mark: 'OL'
  },
  {
    id: 'lmstudio',
    name: 'LM Studio',
    baseUrl: 'http://localhost:1234/v1',
    hint: 'Local models · no key needed',
    mark: 'LM'
  },
  {
    id: 'custom',
    name: 'Custom',
    baseUrl: '',
    hint: 'Any OpenAI-compatible endpoint',
    mark: '+'
  }
]

const CUSTOM_PRESET = PROVIDER_PRESETS[PROVIDER_PRESETS.length - 1]
const DEFAULT_CONTEXT_WINDOW = 128_000

const DISCOVERY_ADAPTERS = [
  { value: 'auto', label: 'Auto-detect' },
  { value: 'openai', label: 'OpenAI-compatible' },
  { value: 'ollama', label: 'Ollama' },
  { value: 'list', label: 'Model list / array' }
]
const DISCOVERY_ADAPTER_OPTIONS = DISCOVERY_ADAPTERS.map((adapter) => ({ ...adapter }))
const DISCOVERY_DEBOUNCE_MS = 450

type DiscoveryStatus = 'idle' | 'loading' | 'success' | 'error' | 'unsupported'

type ModelDiscoveryState = {
  status: DiscoveryStatus
  requestKey: string
  models: DiscoveredModel[]
  adapter: string | null
  error: string | null
  supported: boolean
}

function discoveryAdapterLabel(value: string | null | undefined): string {
  const match = DISCOVERY_ADAPTERS.find((entry) => entry.value === value)
  return match && match.value !== 'auto' ? match.label : 'Auto-detect'
}

function normalizeBaseUrl(value: string): string {
  return value.trim().replace(/\/+$/, '')
}

function isValidHttpUrl(value: string): boolean {
  return /^https?:\/\/\S+$/i.test(value.trim())
}

function isValidModelsEndpoint(value: string): boolean {
  const trimmed = value.trim()
  if (!trimmed) return true
  if (trimmed.length > 500 || /[\s\u0000-\u001f\u007f]/.test(trimmed) || trimmed.includes('#')) {
    return false
  }
  if (/^https?:\/\//i.test(trimmed)) {
    try {
      const parsed = new URL(trimmed)
      return (parsed.protocol === 'http:' || parsed.protocol === 'https:') && Boolean(parsed.host)
    } catch {
      return false
    }
  }
  if (/^[a-z][a-z0-9+.-]*:\/\//i.test(trimmed)) return false
  if (trimmed.startsWith('//')) return false
  return trimmed.split('?', 1)[0].length > 0
}

function deriveProviderName(baseUrl: string): string {
  try {
    const parsed = new URL(baseUrl.trim())
    return parsed.hostname.replace(/^www\./i, '') || 'Custom provider'
  } catch {
    return 'Custom provider'
  }
}

function discoveryRequestKey(input: {
  providerId: string | null
  baseUrl: string
  apiKey: string
  useStoredKey: boolean
  adapter: string
  modelsEndpoint: string
}): string {
  const modelsEndpoint = input.modelsEndpoint.trim()
  const raw = [
    input.providerId ?? '',
    normalizeBaseUrl(input.baseUrl),
    input.useStoredKey ? 'saved' : 'direct',
    input.apiKey.trim(),
    input.adapter,
    modelsEndpoint
  ].join('\n')
  let hash = 2166136261
  for (let index = 0; index < raw.length; index += 1) {
    hash ^= raw.charCodeAt(index)
    hash = Math.imul(hash, 16777619)
  }
  return [
    input.providerId ?? '',
    normalizeBaseUrl(input.baseUrl),
    input.useStoredKey ? 'saved' : 'direct',
    input.adapter,
    modelsEndpoint,
    (hash >>> 0).toString(16)
  ].join('|')
}

function idleDiscoveryState(requestKey = ''): ModelDiscoveryState {
  return { status: 'idle', requestKey, models: [], adapter: null, error: null, supported: false }
}

function loadingDiscoveryState(requestKey: string): ModelDiscoveryState {
  return { status: 'loading', requestKey, models: [], adapter: null, error: null, supported: false }
}

function useProviderModelDiscovery({
  enabled,
  providerId,
  baseUrl,
  apiKey,
  useStoredKey,
  adapter,
  modelsEndpoint
}: {
  enabled: boolean
  providerId: string | null
  baseUrl: string
  apiKey: string
  useStoredKey: boolean
  adapter: string
  modelsEndpoint: string
}): {
  state: ModelDiscoveryState
  requestKey: string
  matchesCurrent: boolean
  retry: () => void
} {
  const [rawState, setRawState] = useState<ModelDiscoveryState>(() => idleDiscoveryState())
  const [reloadToken, setReloadToken] = useState(0)
  const normalizedBaseUrl = normalizeBaseUrl(baseUrl)
  const normalizedModelsEndpoint = modelsEndpoint.trim()
  const requestKey = discoveryRequestKey({
    providerId,
    baseUrl,
    apiKey,
    useStoredKey,
    adapter,
    modelsEndpoint: normalizedModelsEndpoint
  })
  const validUrl = isValidHttpUrl(normalizedBaseUrl)

  useEffect(() => {
    if (!enabled || !validUrl) {
      setRawState((current) =>
        current.status === 'idle' && current.requestKey === '' ? current : idleDiscoveryState()
      )
      return
    }
    let cancelled = false
    const controller = new AbortController()
    setRawState(loadingDiscoveryState(requestKey))
    const timer = window.setTimeout(() => {
      void discoverModels(
        {
          providerId,
          baseUrl: normalizedBaseUrl,
          apiKey,
          useStoredKey,
          adapter,
          modelsEndpoint: normalizedModelsEndpoint
        },
        controller.signal
      )
        .then((result) => {
          if (cancelled) return
          if (!result.supported || result.error) {
            setRawState({
              status: result.supported ? 'error' : 'unsupported',
              requestKey,
              models: [],
              adapter: result.adapter ?? null,
              error: result.error || (result.supported ? null : 'Model discovery is not supported by this provider.'),
              supported: Boolean(result.supported)
            })
            return
          }
          const models = Array.isArray(result.models)
            ? result.models
                .filter((entry) => {
                  if (!entry || typeof entry.id !== 'string') return false
                  const id = entry.id.trim()
                  return Boolean(id) && id.length <= 500 && !id.includes('\0')
                })
                .map((entry) => ({
                  id: entry.id.trim(),
                  name: typeof entry.name === 'string' && entry.name.trim() ? entry.name.trim() : undefined
                }))
            : []
          setRawState({
            status: 'success',
            requestKey,
            models,
            adapter: result.adapter ?? null,
            error: null,
            supported: true
          })
        })
        .catch((caught) => {
          if (cancelled || controller.signal.aborted) return
          setRawState({
            status: 'error',
            requestKey,
            models: [],
            adapter: null,
            error: caught instanceof Error ? caught.message : String(caught),
            supported: true
          })
        })
    }, DISCOVERY_DEBOUNCE_MS)
    return () => {
      cancelled = true
      window.clearTimeout(timer)
      controller.abort()
    }
  }, [
    enabled,
    validUrl,
    requestKey,
    providerId,
    normalizedBaseUrl,
    apiKey,
    useStoredKey,
    adapter,
    normalizedModelsEndpoint,
    reloadToken
  ])

  const state: ModelDiscoveryState =
    !enabled || !validUrl
      ? idleDiscoveryState(enabled ? requestKey : '')
      : rawState.requestKey === requestKey
        ? rawState
        : loadingDiscoveryState(requestKey)
  return {
    state,
    requestKey,
    matchesCurrent: state.requestKey === requestKey,
    retry: () => setReloadToken((token) => token + 1)
  }
}


function ModelContextEditor({
  model,
  disabled,
  onSave
}: {
  model: ModelEntry
  disabled: boolean
  onSave: (contextWindow: number) => Promise<void>
}) {
  const [value, setValue] = useState(String(model.contextWindow))
  const [saving, setSaving] = useState(false)

  useEffect(() => {
    setValue(String(model.contextWindow))
  }, [model.contextWindow])

  const save = async () => {
    const next = Math.round(Number(value))
    if (!Number.isFinite(next) || next < 1_000 || next > 10_000_000 || next === model.contextWindow) {
      setValue(String(model.contextWindow))
      return
    }
    setSaving(true)
    try {
      await onSave(next)
    } catch {
      setValue(String(model.contextWindow))
    } finally {
      setSaving(false)
    }
  }

  return (
    <label className="model-context" title="Maximum context window in tokens">
      <span className="muted small">Context window</span>
      <input
        type="number"
        min={1_000}
        max={10_000_000}
        step={1_000}
        value={value}
        onChange={(event) => setValue(event.target.value)}
        onBlur={() => void save()}
        onKeyDown={(event) => {
          if (event.key === 'Enter') {
            event.preventDefault()
            event.currentTarget.blur()
          }
        }}
        disabled={disabled || saving}
      />
    </label>
  )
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
  const [view, setView] = useState<SettingsView>('list')
  const [selectedPresetId, setSelectedPresetId] = useState('custom')
  const [providerName, setProviderName] = useState('')
  const [baseUrl, setBaseUrl] = useState('')
  const [modelsEndpoint, setModelsEndpoint] = useState('')
  const [apiKey, setApiKey] = useState('')
  const [clearProviderKey, setClearProviderKey] = useState(false)
  const [editingProviderId, setEditingProviderId] = useState<string | null>(null)
  const [providerId, setProviderId] = useState(providers[0]?.id ?? '')
  const [modelName, setModelName] = useState('')
  const [modelId, setModelId] = useState('')
  const [modelContextWindow, setModelContextWindow] = useState(String(DEFAULT_CONTEXT_WINDOW))
  const [modelVision, setModelVision] = useState(false)
  const [modelAudio, setModelAudio] = useState(false)
  const [modelCapabilitiesTouched, setModelCapabilitiesTouched] = useState(false)
  const [discoveryAdapter, setDiscoveryAdapter] = useState('auto')
  const [providerModelQuery, setProviderModelQuery] = useState('')
  const [manualModelId, setManualModelId] = useState('')
  const [modelAdapter, setModelAdapter] = useState('auto')
  const [editingModelId, setEditingModelId] = useState<string | null>(null)
  const [modelFormReturnView, setModelFormReturnView] = useState<SettingsView>('list')
  const [discoverProviderId, setDiscoverProviderId] = useState<string | null>(null)
  const [discoverReturnView, setDiscoverReturnView] = useState<SettingsView>('list')
  const [discoverModelsEndpoint, setDiscoverModelsEndpoint] = useState('')
  const [discoverAdapter, setDiscoverAdapter] = useState('auto')
  const [discoverModelSearch, setDiscoverModelSearch] = useState('')
  const [discoverSelected, setDiscoverSelected] = useState<Set<string>>(() => new Set())
  const [discoverNotice, setDiscoverNotice] = useState<string | null>(null)
  const [discoverManualId, setDiscoverManualId] = useState('')
  const [error, setError] = useState<string | null>(null)
  const [busy, setBusy] = useState(false)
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
  const [openModelMenuId, setOpenModelMenuId] = useState<string | null>(null)
  const [modelMenuRect, setModelMenuRect] = useState<DOMRect | null>(null)
  const [openProviderMenuId, setOpenProviderMenuId] = useState<string | null>(null)
  const [providerMenuRect, setProviderMenuRect] = useState<DOMRect | null>(null)
  const [contextTarget, setContextTarget] = useState<ModelEntry | null>(null)

  const selectedPreset = PROVIDER_PRESETS.find((preset) => preset.id === selectedPresetId) ?? CUSTOM_PRESET
  const isLocalEndpoint = /^https?:\/\/(?:localhost|127\.0\.0\.1)(?::|\/|$)/i.test(baseUrl)
  const modelContextValue = Math.round(Number(modelContextWindow))
  const modelContextValid =
    Number.isFinite(modelContextValue) && modelContextValue >= 1_000 && modelContextValue <= 10_000_000
  const modelsEndpointValue = modelsEndpoint.trim()
  const modelsEndpointValid = isValidModelsEndpoint(modelsEndpoint)
  const discoverEndpointValue = discoverModelsEndpoint.trim()
  const discoverEndpointValid = isValidModelsEndpoint(discoverModelsEndpoint)

  const providerFormOpen = view === 'add-provider' || view === 'edit-provider'
  const providerDiscovery = useProviderModelDiscovery({
    enabled: providerFormOpen && modelsEndpointValid,
    providerId: editingProviderId,
    baseUrl,
    apiKey,
    useStoredKey: Boolean(editingProviderId && !apiKey.trim() && !clearProviderKey),
    adapter: discoveryAdapter,
    modelsEndpoint
  })
  const modelFormOpen = view === 'add-model' || view === 'edit-model'
  const modelFormProvider = providers.find((provider) => provider.id === providerId)
  const modelDiscovery = useProviderModelDiscovery({
    enabled: modelFormOpen && Boolean(modelFormProvider),
    providerId: modelFormProvider?.id ?? null,
    baseUrl: modelFormProvider?.baseUrl ?? '',
    apiKey: '',
    useStoredKey: true,
    adapter: modelAdapter,
    modelsEndpoint: modelFormProvider?.modelsEndpoint ?? ''
  })
  const discoverProvider = discoverProviderId
    ? providers.find((provider) => provider.id === discoverProviderId) ?? null
    : null
  const editingProvider = editingProviderId
    ? providers.find((provider) => provider.id === editingProviderId) ?? null
    : null
  const editingProviderModels = editingProvider
    ? models.filter((model) => model.providerId === editingProvider.id)
    : []
  const discoverModelDiscovery = useProviderModelDiscovery({
    enabled: view === 'discover-models' && Boolean(discoverProvider) && discoverEndpointValid,
    providerId: discoverProvider?.id ?? null,
    baseUrl: discoverProvider?.baseUrl ?? '',
    apiKey: '',
    useStoredKey: true,
    adapter: discoverAdapter,
    modelsEndpoint: discoverModelsEndpoint
  })
  const providerDiscoveryState = providerDiscovery.state
  const providerModelQueryValue = providerModelQuery.trim().toLowerCase()
  const filteredProviderDiscoveredModels = providerModelQueryValue
    ? providerDiscoveryState.models.filter((model) => {
        const haystack = `${model.id} ${model.name ?? ''}`.toLowerCase()
        return haystack.includes(providerModelQueryValue)
      })
    : providerDiscoveryState.models
  const showManualModelField = isValidHttpUrl(baseUrl)
  const manualModelIdValue = manualModelId.trim()
  const manualModelIdTooLong = showManualModelField && manualModelIdValue.length > 500
  const existingModelIdsForProvider = new Set(
    models
      .filter((model) => model.providerId === providerId && model.id !== editingModelId)
      .map((model) => model.modelId)
  )
  const discoveredModels = modelDiscovery.state.status === 'success' ? modelDiscovery.state.models : []
  const discoveredModelOptions = discoveredModels
    .filter((model) => !existingModelIdsForProvider.has(model.id))
    .map((model) => ({
      value: model.id,
      label: model.name && model.name !== model.id ? `${model.name} (${model.id})` : model.id
    }))
  const selectedDiscoveredModelValue =
    modelDiscovery.state.status === 'success' &&
    discoveredModelOptions.some((option) => option.value === modelId)
      ? modelId
      : ''

  const discoverState = discoverModelDiscovery.state
  const discoverModelList = discoverState.status === 'success' ? discoverState.models : []
  const discoverAddedIds = new Set(
    models
      .filter((model) => model.providerId === discoverProvider?.id)
      .map((model) => model.modelId)
  )
  const discoverSelectableModels = discoverModelList.filter((model) => !discoverAddedIds.has(model.id))
  const discoverAddedCount = discoverModelList.filter((model) => discoverAddedIds.has(model.id)).length
  const discoverSelectableIds = new Set(discoverSelectableModels.map((model) => model.id))
  const effectiveDiscoverSelected = new Set(
    [...discoverSelected].filter((modelIdValue) => discoverSelectableIds.has(modelIdValue))
  )
  const discoverQueryValue = discoverModelSearch.trim().toLowerCase()
  const discoverFilteredModels = discoverQueryValue
    ? discoverModelList.filter((model) => {
        const haystack = `${model.id} ${model.name ?? ''}`.toLowerCase()
        return haystack.includes(discoverQueryValue)
      })
    : discoverModelList
  const discoverFilteredSelectable = discoverFilteredModels.filter(
    (model) => !discoverAddedIds.has(model.id)
  )
  const discoverBulkAllSelected =
    discoverFilteredSelectable.length > 0 &&
    discoverFilteredSelectable.every((model) => effectiveDiscoverSelected.has(model.id))
  const discoverManualIdValue = discoverManualId.trim()
  const discoverManualTooLong = discoverManualIdValue.length > 500
  const discoverManualAlreadyAdded =
    discoverManualIdValue.length > 0 && discoverAddedIds.has(discoverManualIdValue)
  const discoverEndpointDirty =
    discoverEndpointValue !== (discoverProvider?.modelsEndpoint ?? '').trim()
  const discoverEndpointHint = discoverProvider
    ? discoverEndpointValue
      ? `Using custom endpoint: ${discoverEndpointValue}`
      : `Default discovery: GET ${normalizeBaseUrl(discoverProvider.baseUrl)}/models with Bearer auth when a key is set.`
    : ''

  useEffect(() => {
    if (!providers.some((provider) => provider.id === providerId)) {
      setProviderId(providers[0]?.id ?? '')
    }
  }, [providerId, providers])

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

  useEffect(() => {
    if (!openModelMenuId) return
    const onPointerDown = (event: MouseEvent) => {
      const target = event.target as Node
      if (!document.querySelector('.model-menu-popup')?.contains(target) && !document.querySelector('.model-menu-trigger')?.contains(target)) {
        setOpenModelMenuId(null)
        setModelMenuRect(null)
      }
    }
    const onKeyDown = (event: KeyboardEvent) => {
      if (event.key === 'Escape') {
        setOpenModelMenuId(null)
        setModelMenuRect(null)
      }
    }
    const onScroll = () => {
      setOpenModelMenuId(null)
      setModelMenuRect(null)
    }
    window.addEventListener('mousedown', onPointerDown)
    window.addEventListener('keydown', onKeyDown)
    window.addEventListener('scroll', onScroll, true)
    return () => {
      window.removeEventListener('mousedown', onPointerDown)
      window.removeEventListener('keydown', onKeyDown)
      window.removeEventListener('scroll', onScroll, true)
    }
  }, [openModelMenuId])

  useEffect(() => {
    if (!openProviderMenuId) return
    const onPointerDown = (event: MouseEvent) => {
      const target = event.target as Node
      if (!document.querySelector('.provider-menu-popup')?.contains(target) && !document.querySelector('.provider-menu-trigger')?.contains(target)) {
        setOpenProviderMenuId(null)
        setProviderMenuRect(null)
      }
    }
    const onKeyDown = (event: KeyboardEvent) => {
      if (event.key === 'Escape') {
        setOpenProviderMenuId(null)
        setProviderMenuRect(null)
      }
    }
    const onScroll = () => {
      setOpenProviderMenuId(null)
      setProviderMenuRect(null)
    }
    window.addEventListener('mousedown', onPointerDown)
    window.addEventListener('keydown', onKeyDown)
    window.addEventListener('scroll', onScroll, true)
    return () => {
      window.removeEventListener('mousedown', onPointerDown)
      window.removeEventListener('keydown', onKeyDown)
      window.removeEventListener('scroll', onScroll, true)
    }
  }, [openProviderMenuId])

  const run = async (task: () => Promise<unknown>) => {
    setBusy(true)
    setError(null)
    try {
      await task()
      await onRefresh()
    } catch (caught) {
      setError(caught instanceof Error ? caught.message : String(caught))
    } finally {
      setBusy(false)
    }
  }

  const saveModelContext = async (id: string, contextWindow: number) => {
    setBusy(true)
    setError(null)
    try {
      await updateModelContext(id, contextWindow)
      await onRefresh()
    } catch (caught) {
      setError(caught instanceof Error ? caught.message : String(caught))
      throw caught
    } finally {
      setBusy(false)
    }
  }

  const toggleDiscoveredSelection = (modelIdValue: string, checked: boolean) => {
    setDiscoverSelected((current) => {
      const next = new Set(current)
      if (checked) next.add(modelIdValue)
      else next.delete(modelIdValue)
      return next
    })
  }

  const addDiscoveredModels = async (entries: DiscoveredModel[]) => {
    if (!discoverProvider || entries.length === 0) return
    setBusy(true)
    setError(null)
    setDiscoverNotice(null)
    const manualId = discoverManualId.trim()
    try {
      const result = await syncProviderModels(discoverProvider.id, entries)
      setDiscoverSelected(new Set())
      if (manualId && entries.length === 1 && entries[0].id === manualId) {
        setDiscoverManualId('')
      }
      setDiscoverNotice(
        result.added > 0
          ? `Added ${result.added} model${result.added === 1 ? '' : 's'}.`
          : 'No new models were added — they are already in the list.'
      )
      await onRefresh()
    } catch (caught) {
      setError(caught instanceof Error ? caught.message : String(caught))
    } finally {
      setBusy(false)
    }
  }

  const saveDiscoverEndpoint = async () => {
    if (!discoverProvider) return
    if (!discoverEndpointValid) {
      setError('Models endpoint must be a valid http(s) URL or path without whitespace or fragments.')
      return
    }
    setBusy(true)
    setError(null)
    setDiscoverNotice(null)
    try {
      await updateProvider(discoverProvider.id, { modelsEndpoint: discoverEndpointValue })
      await onRefresh()
      setDiscoverNotice(
        discoverEndpointValue ? 'Custom models endpoint saved.' : 'Models endpoint reset to the default.'
      )
    } catch (caught) {
      setError(caught instanceof Error ? caught.message : String(caught))
    } finally {
      setBusy(false)
    }
  }

  const toggleDiscoverBulkSelection = () => {
    setDiscoverSelected((current) => {
      const next = new Set(current)
      if (discoverBulkAllSelected) {
        for (const model of discoverFilteredSelectable) next.delete(model.id)
      } else {
        for (const model of discoverFilteredSelectable) next.add(model.id)
      }
      return next
    })
  }

  const startDiscoverProvider = (provider: ProviderPublic, returnTo: SettingsView = 'list') => {
    setOpenProviderMenuId(null)
    setProviderMenuRect(null)
    setDiscoverProviderId(provider.id)
    setDiscoverModelsEndpoint(provider.modelsEndpoint ?? '')
    setDiscoverAdapter('auto')
    setDiscoverModelSearch('')
    setDiscoverSelected(new Set())
    setDiscoverNotice(null)
    setDiscoverManualId('')
    setDiscoverReturnView(returnTo)
    setError(null)
    setView('discover-models')
  }

  const openTab = (next: SettingsTab) => {
    setTab(next)
    setView('list')
    setError(null)
  }

  const [loginSettings, setLoginSettings] = useState<api.LoginSettings | null>(null)
  const [loginBusy, setLoginBusy] = useState(false)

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

  const back = () => {
    setError(null)
    if (view === 'add-provider') {
      setView('provider-picker')
      return
    }
    if (view === 'add-model' || view === 'edit-model') {
      setView(modelFormReturnView)
      return
    }
    if (view === 'discover-models') {
      setView(
        discoverReturnView === 'edit-provider' && editingProviderId ? 'edit-provider' : 'list'
      )
      return
    }
    if (view === 'edit-provider') {
      setEditingProviderId(null)
      setClearProviderKey(false)
      setModelsEndpoint('')
      setDiscoveryAdapter('auto')
      setProviderModelQuery('')
      setManualModelId('')
    }
    setView('list')
  }

  const cancel = () => {
    setView('list')
    setError(null)
  }

  const chooseProvider = (preset: ProviderPreset) => {
    setSelectedPresetId(preset.id)
    setProviderName(preset.id === 'custom' ? '' : preset.name)
    setBaseUrl(preset.baseUrl)
    setModelsEndpoint('')
    setApiKey('')
    setClearProviderKey(false)
    setDiscoveryAdapter('auto')
    setProviderModelQuery('')
    setManualModelId('')
    setEditingProviderId(null)
    setError(null)
    setView('add-provider')
  }

  const startEditProvider = (provider: ProviderPublic) => {
    setEditingProviderId(provider.id)
    setProviderName(provider.name)
    setBaseUrl(provider.baseUrl)
    setModelsEndpoint(provider.modelsEndpoint ?? '')
    setApiKey('')
    setClearProviderKey(false)
    setDiscoveryAdapter('auto')
    setProviderModelQuery('')
    setManualModelId('')
    setError(null)
    setView('edit-provider')
  }

  const startEditModel = (model: ModelEntry, returnTo: SettingsView = 'list') => {
    const inferred = inferModelCapabilities(model.modelId)
    setEditingModelId(model.id)
    setProviderId(model.providerId)
    setModelName(model.name)
    setModelId(model.modelId)
    setModelContextWindow(String(model.contextWindow))
    setModelVision(typeof model.vision === 'boolean' ? model.vision : inferred.vision)
    setModelAudio(typeof model.audio === 'boolean' ? model.audio : inferred.audio)
    setModelCapabilitiesTouched(false)
    setModelAdapter('auto')
    setModelFormReturnView(returnTo)
    setError(null)
    setView('edit-model')
  }

  const startAddModel = (targetProviderId: string, returnTo: SettingsView = 'list') => {
    setProviderId(targetProviderId)
    setEditingModelId(null)
    setModelName('')
    setModelId('')
    setModelContextWindow(String(DEFAULT_CONTEXT_WINDOW))
    setModelVision(false)
    setModelAudio(false)
    setModelCapabilitiesTouched(false)
    setModelAdapter('auto')
    setModelFormReturnView(returnTo)
    setError(null)
    setView('add-model')
  }

  const cancelProviderForm = () => {
    setEditingProviderId(null)
    setClearProviderKey(false)
    setModelsEndpoint('')
    setDiscoveryAdapter('auto')
    setProviderModelQuery('')
    setManualModelId('')
    setView('list')
    setError(null)
  }

  const cancelModelForm = () => {
    setEditingModelId(null)
    setModelVision(false)
    setModelAudio(false)
    setModelCapabilitiesTouched(false)
    setModelAdapter('auto')
    setView(modelFormReturnView)
    setError(null)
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

  const providerForm = (
    <form
      className="settings-form"
      onSubmit={(event) => {
        event.preventDefault()
        if (!modelsEndpointValid) {
          setError('Models endpoint must be a valid http(s) URL or path without whitespace or fragments.')
          return
        }
        if (manualModelIdTooLong) {
          setError('Model ID must be 500 characters or fewer.')
          return
        }
        void run(async () => {
          const finalName = providerName.trim() || deriveProviderName(baseUrl)
          const saved = editingProviderId
            ? await updateProvider(editingProviderId, {
                name: finalName,
                baseUrl,
                modelsEndpoint: modelsEndpointValue,
                ...(clearProviderKey ? { apiKey: '' } : apiKey.trim() ? { apiKey: apiKey.trim() } : {})
              })
            : await createProvider({
                name: finalName,
                baseUrl,
                apiKey,
                modelsEndpoint: modelsEndpointValue
              })

          const currentDiscovered =
            providerDiscoveryState.status === 'success' && providerDiscovery.matchesCurrent
              ? providerDiscoveryState.models
              : []
          const manualId = showManualModelField ? manualModelIdValue : ''
          const seeds = new Map<string, DiscoveredModel>()
          for (const model of currentDiscovered) {
            const id = model.id.trim()
            if (id) seeds.set(id, { id, name: model.name })
          }
          if (manualId && !seeds.has(manualId)) seeds.set(manualId, { id: manualId })

          if (seeds.size > 0) {
            try {
              await syncProviderModels(saved.id, [...seeds.values()])
            } catch (caught) {
              setError(
                `Provider saved, but adding discovered models failed: ${
                  caught instanceof Error ? caught.message : String(caught)
                }`
              )
            }
          }

          if (providerDiscoveryState.status === 'loading') {
            // Discovery was still in flight and will be aborted when the form
            // closes, so finish it against the saved provider in the background.
            const adapter = discoveryAdapter
            void (async () => {
              try {
                const result = await discoverModels({
                  providerId: saved.id,
                  baseUrl: saved.baseUrl,
                  useStoredKey: true,
                  adapter,
                  modelsEndpoint: modelsEndpointValue
                })
                if (result.supported && !result.error && result.models.length > 0) {
                  await syncProviderModels(saved.id, result.models)
                  await onRefresh()
                }
              } catch {
                // The provider stays saved; models can still be added manually later.
              }
            })()
          }

          setProviderName('')
          setBaseUrl('')
          setModelsEndpoint('')
          setApiKey('')
          setClearProviderKey(false)
          setDiscoveryAdapter('auto')
          setProviderModelQuery('')
          setManualModelId('')
          setEditingProviderId(null)
          setView('list')
        })
      }}
    >
      <p className="muted">
        {browserProviderStorage
          ? 'Local endpoints usually need no API key. Providers stay in this browser; keys are sent to the host only to discover models and run chats.'
          : isLocalEndpoint
            ? 'Local endpoints usually need no API key. Keys stay in SQLite on the server and are never returned to the browser.'
            : 'Any OpenAI-compatible endpoint works. Keys stay in SQLite on the server and are never returned to the browser.'}
      </p>
      <label className="field">
        <span>Name</span>
        <input
          value={providerName}
          onChange={(event) => setProviderName(event.target.value)}
          placeholder={
            selectedPreset.id === 'custom'
              ? deriveProviderName(baseUrl)
              : selectedPreset.name
          }
          autoFocus={selectedPreset.id === 'custom' || Boolean(editingProviderId)}
        />
        {selectedPreset.id === 'custom' && !editingProviderId && (
          <small className="muted">Optional — defaults to the endpoint hostname.</small>
        )}
      </label>
      <label className="field">
        <span>Base URL</span>
        <input
          value={baseUrl}
          onChange={(event) => setBaseUrl(event.target.value)}
          placeholder={selectedPreset.baseUrl || 'https://api.example.com/v1'}
        />
      </label>
      <label className="field">
        <span>Models endpoint (optional)</span>
        <input
          value={modelsEndpoint}
          onChange={(event) => setModelsEndpoint(event.target.value)}
          placeholder={
            isValidHttpUrl(baseUrl)
              ? `${normalizeBaseUrl(baseUrl)}/models or /api/tags`
              : '/models or full URL'
          }
          autoComplete="off"
        />
        <small className={modelsEndpointValid ? 'muted' : 'field-error'}>
          {modelsEndpointValid
            ? 'Custom path or full URL used to search models. Leave blank to use the provider default.'
            : 'Enter a valid http(s) URL or path without whitespace or fragments.'}
        </small>
      </label>
      <label className="field">
        <span>API key {editingProviderId ? '(leave blank to keep the saved key)' : '(optional)'}</span>
        <input
          value={apiKey}
          onChange={(event) => {
            setApiKey(event.target.value)
            if (event.target.value.trim()) setClearProviderKey(false)
          }}
          placeholder={
            editingProviderId
              ? providers.find((provider) => provider.id === editingProviderId)?.hasKey
                ? 'Saved key stays unless replaced'
                : 'No key saved'
              : isLocalEndpoint
                ? 'No key needed for local endpoints'
                : 'sk-…'
          }
          type="password"
          autoComplete="off"
          autoFocus={selectedPreset.id !== 'custom' && !editingProviderId}
        />
      </label>
      {editingProviderId && providers.find((provider) => provider.id === editingProviderId)?.hasKey && (
        <label className="check-row">
          <input
            type="checkbox"
            checked={clearProviderKey}
            onChange={(event) => {
              setClearProviderKey(event.target.checked)
              if (event.target.checked) setApiKey('')
            }}
            disabled={Boolean(apiKey.trim())}
          />
          <span>Remove the saved API key</span>
        </label>
      )}
      <div className="discovery-panel" aria-live="polite">
        <div className="discovery-head">
          <div className="discovery-title">
            <strong>Available models</strong>
            <span className="muted small">
              {modelsEndpointValue
                ? `Custom models endpoint: ${modelsEndpointValue}`
                : 'GET /models with Bearer auth when a key is set.'}
            </span>
          </div>
          <div className="discovery-actions">
            <SelectMenu
              className="discovery-adapter"
              value={discoveryAdapter}
              options={DISCOVERY_ADAPTER_OPTIONS}
              onChange={setDiscoveryAdapter}
              disabled={busy}
              ariaLabel="Endpoint format"
            />
            <button
              type="button"
              className="btn ghost small"
              onClick={providerDiscovery.retry}
              disabled={
                busy ||
                !isValidHttpUrl(baseUrl) ||
                !modelsEndpointValid ||
                providerDiscoveryState.status === 'loading'
              }
            >
              {providerDiscoveryState.status === 'loading' ? 'Loading…' : 'Refresh'}
            </button>
          </div>
        </div>
        {providerDiscoveryState.status === 'idle' ? (
          <p className="empty-hint discovery-message">
            {!isValidHttpUrl(baseUrl)
              ? 'Enter a Base URL to load available models.'
              : !modelsEndpointValid
                ? 'Fix the models endpoint above to search for models.'
                : 'Preparing to search this provider…'}
          </p>
        ) : providerDiscoveryState.status === 'loading' ? (
          <div className="discovery-status" role="status">
            <span className="discovery-spinner" aria-hidden="true" />
            Fetching available models…
          </div>
        ) : providerDiscoveryState.status === 'error' ? (
          <div className="error-banner small" role="alert">
            {providerDiscoveryState.error || 'Model discovery failed.'} You can still save this provider
            and enter a Model ID manually.
          </div>
        ) : providerDiscoveryState.status === 'unsupported' ? (
          <div className="error-banner small" role="alert">
            {providerDiscoveryState.error || 'Model discovery is not supported by this endpoint.'}{' '}
            Choose another endpoint format or enter a Model ID manually.
          </div>
        ) : providerDiscoveryState.models.length === 0 ? (
          <p className="empty-hint discovery-message">
            The provider returned no models. Enter a Model ID manually or choose another endpoint
            format.
          </p>
        ) : (
          <>
            <div className="discovery-status" role="status">
              <strong className="discovery-count">
                {providerDiscoveryState.models.length} model
                {providerDiscoveryState.models.length === 1 ? '' : 's'} found
              </strong>
              <span className="muted small">
                via {discoveryAdapterLabel(providerDiscoveryState.adapter)}
              </span>
            </div>
            {providerDiscoveryState.models.length > 8 && (
              <input
                className="discovery-search-input"
                value={providerModelQuery}
                onChange={(event) => setProviderModelQuery(event.target.value)}
                placeholder={`Search ${providerDiscoveryState.models.length} discovered models…`}
                aria-label="Search discovered models"
                autoComplete="off"
              />
            )}
            <div className="discovery-model-list" aria-label="Discovered models">
              {filteredProviderDiscoveredModels.slice(0, 60).map((model) => (
                <span
                  className="discovery-model-chip"
                  key={model.id}
                  title={model.name && model.name !== model.id ? `${model.name} — ${model.id}` : model.id}
                >
                  {model.name && model.name !== model.id ? `${model.name} (${model.id})` : model.id}
                </span>
              ))}
              {filteredProviderDiscoveredModels.length === 0 && (
                <span className="discovery-more">No discovered models match your search.</span>
              )}
              {filteredProviderDiscoveredModels.length > 60 && (
                <span className="discovery-more">
                  +{filteredProviderDiscoveredModels.length - 60} more
                </span>
              )}
            </div>
            <p className="muted small discovery-note">
              Newly discovered models are added to the model selector when you save this provider.
            </p>
          </>
        )}
        {showManualModelField && (
          <label className="field discovery-manual">
            <span>Model ID (manual, optional)</span>
            <input
              value={manualModelId}
              onChange={(event) => setManualModelId(event.target.value)}
              placeholder="e.g. deepseek-chat"
              autoComplete="off"
            />
            <small className={manualModelIdTooLong ? 'field-error' : 'muted'}>
              {manualModelIdTooLong
                ? 'Model ID must be 500 characters or fewer.'
                : 'Use this if discovery is unsupported or you want to add a specific model ID. It is added to the model selector when you save.'}
            </small>
          </label>
        )}
      </div>
      {editingProvider && (
        <div className="provider-models">
          <div className="provider-models-head">
            <div className="settings-card-main">
              <strong>Models</strong>
              <span className="muted small">
                {editingProviderModels.length === 0
                  ? 'No models saved for this provider yet.'
                  : `${editingProviderModels.length} model${
                      editingProviderModels.length === 1 ? '' : 's'
                    } saved for this provider.`}
              </span>
            </div>
            <div className="provider-card-actions">
              <button
                type="button"
                className="btn ghost small"
                disabled={busy}
                onClick={() => startDiscoverProvider(editingProvider, 'edit-provider')}
              >
                Find models
              </button>
              <button
                type="button"
                className="btn primary small"
                disabled={busy}
                onClick={() => startAddModel(editingProvider.id, 'edit-provider')}
              >
                + Add model
              </button>
            </div>
          </div>
          {editingProviderModels.length === 0 ? (
            <p className="empty-hint provider-models-empty">
              No models yet. Use Find models or add one manually.
            </p>
          ) : (
            <div className="provider-models-list">
              {editingProviderModels.map((model) => (
                <div className="provider-model-row" key={model.id}>
                  <div className="settings-card-main">
                    <strong title={model.name}>{model.name}</strong>
                    <span
                      className="muted small"
                      title={`${model.modelId} · ${model.contextWindow.toLocaleString()} tokens`}
                    >
                      {model.modelId} · {model.contextWindow.toLocaleString()} tokens
                    </span>
                    {(model.vision || model.audio) && (
                      <span className="model-capabilities">
                        {model.vision && <span className="model-capability-badge">Vision</span>}
                        {model.audio && <span className="model-capability-badge">Audio</span>}
                      </span>
                    )}
                  </div>
                  <div className="provider-model-actions">
                    <button
                      type="button"
                      className="btn ghost small"
                      disabled={busy}
                      onClick={() => startEditModel(model, 'edit-provider')}
                    >
                      Edit
                    </button>
                    <div className="model-menu" style={{ position: 'relative' }}>
                      <button
                        type="button"
                        className="icon-btn model-menu-trigger"
                        aria-label={`Model actions for ${model.name}`}
                        aria-haspopup="menu"
                        aria-expanded={openModelMenuId === model.id}
                        disabled={busy}
                        onClick={(event) => {
                          const rect = (event.currentTarget as HTMLElement).getBoundingClientRect()
                          if (openModelMenuId === model.id) {
                            setOpenModelMenuId(null)
                            setModelMenuRect(null)
                          } else {
                            setOpenModelMenuId(model.id)
                            setModelMenuRect(rect)
                          }
                        }}
                      >
                        ⋯
                      </button>
                      {openModelMenuId === model.id && modelMenuRect && createPortal(
                        <div
                          className="model-menu-popup"
                          role="menu"
                          style={{
                            position: 'fixed',
                            top: modelMenuRect.bottom + 6,
                            left: modelMenuRect.left,
                            zIndex: 1000
                          }}
                        >
                          <button
                            className="model-menu-item"
                            role="menuitem"
                            disabled={busy}
                            onClick={() => {
                              setOpenModelMenuId(null)
                              setModelMenuRect(null)
                              setContextTarget(model)
                            }}
                          >
                            Set context window
                          </button>
                          <button
                            className="model-menu-item danger"
                            role="menuitem"
                            disabled={busy}
                            onClick={() => {
                              setOpenModelMenuId(null)
                              setModelMenuRect(null)
                              void run(() => deleteModel(model.id))
                            }}
                          >
                            Delete
                          </button>
                        </div>,
                        document.body
                      )}
                    </div>
                  </div>
                </div>
              ))}
            </div>
          )}
        </div>
      )}
      <div className="settings-form-actions">
        <button
          type="button"
          className="btn ghost"
          onClick={editingProviderId ? cancelProviderForm : cancel}
        >
          Cancel
        </button>
        <button
          className="btn primary"
          type="submit"
          disabled={
            busy || !isValidHttpUrl(baseUrl) || !modelsEndpointValid || manualModelIdTooLong
          }
        >
          {editingProviderId ? 'Save provider' : 'Add provider'}
        </button>
      </div>
    </form>
  )

  const providerPicker = (
    <>
      <p className="muted">
        Pick a provider to prefill its API endpoint, or choose Custom for any OpenAI-compatible API.
        Available models are discovered automatically from the provider.
      </p>
      <div className="provider-preset-grid">
        {PROVIDER_PRESETS.map((preset) => (
          <button
            key={preset.id}
            type="button"
            className={`provider-preset ${preset.id === 'custom' ? 'custom' : ''}`}
            onClick={() => chooseProvider(preset)}
          >
            <span className="provider-preset-mark" aria-hidden="true">
              {preset.mark}
            </span>
            <span className="provider-preset-text">
              <strong>{preset.name}</strong>
              <span>{preset.hint}</span>
              <code>{preset.baseUrl || 'Custom endpoint'}</code>
            </span>
          </button>
        ))}
      </div>
    </>
  )

  const modelForm = (
    <form
      className="settings-form"
      onSubmit={(event) => {
        event.preventDefault()
        void run(async () => {
          if (editingModelId) {
            await updateModel(editingModelId, {
              providerId,
              name: modelName,
              modelId,
              contextWindow: modelContextValue,
              vision: modelVision,
              audio: modelAudio
            })
          } else {
            await createModel({
              providerId,
              name: modelName,
              modelId,
              contextWindow: modelContextValue,
              vision: modelVision,
              audio: modelAudio
            })
          }
          setModelName('')
          setModelId('')
          setModelContextWindow(String(DEFAULT_CONTEXT_WINDOW))
          setModelVision(false)
          setModelAudio(false)
          setModelCapabilitiesTouched(false)
          setModelAdapter('auto')
          setEditingModelId(null)
          setView(modelFormReturnView)
        })
      }}
    >
      <p className="muted">
        {editingModelId
          ? `Change the display label, model id, context window or supported inputs for ${
              modelFormProvider?.name ?? 'this provider'
            }. Existing chats keep using this model.`
          : `Add a model to ${
              modelFormProvider?.name ?? 'this provider'
            }. Pick a discovered model or enter its Model ID manually.`}
      </p>
      <div className="discovery-panel" aria-live="polite">
        <div className="discovery-head">
          <div className="discovery-title">
            <strong>Available models</strong>
            <span className="muted small">Select a discovered model or enter a Model ID manually.</span>
          </div>
          <div className="discovery-actions">
            <SelectMenu
              className="discovery-adapter"
              value={modelAdapter}
              options={DISCOVERY_ADAPTER_OPTIONS}
              onChange={setModelAdapter}
              disabled={busy || !modelFormProvider}
              ariaLabel="Endpoint format"
            />
            <button
              type="button"
              className="btn ghost small"
              onClick={modelDiscovery.retry}
              disabled={busy || !modelFormProvider || modelDiscovery.state.status === 'loading'}
            >
              {modelDiscovery.state.status === 'loading' ? 'Loading…' : 'Refresh'}
            </button>
          </div>
        </div>
        {!modelFormProvider ? (
          <p className="empty-hint discovery-message">
            Add a provider first, then choose from its discovered models or enter a Model ID manually.
          </p>
        ) : modelDiscovery.state.status === 'loading' ? (
          <div className="discovery-status" role="status">
            <span className="discovery-spinner" aria-hidden="true" />
            Fetching available models…
          </div>
        ) : modelDiscovery.state.status === 'error' ? (
          <div className="error-banner small" role="alert">
            {modelDiscovery.state.error || 'Model discovery failed.'} You can still enter a Model ID
            manually below.
          </div>
        ) : modelDiscovery.state.status === 'unsupported' ? (
          <div className="error-banner small" role="alert">
            {modelDiscovery.state.error || 'Model discovery is not supported by this provider.'} Enter
            a Model ID manually below.
          </div>
        ) : modelDiscovery.state.status === 'idle' ? (
          <p className="empty-hint discovery-message">Loading available models…</p>
        ) : discoveredModels.length === 0 ? (
          <p className="empty-hint discovery-message">
            The provider returned no models. Enter a Model ID manually below.
          </p>
        ) : discoveredModelOptions.length === 0 ? (
          <p className="empty-hint discovery-message">
            All discovered models are already added for this provider. Enter another Model ID manually
            if needed.
          </p>
        ) : (
          <>
            <SelectMenu
              value={selectedDiscoveredModelValue}
              options={discoveredModelOptions}
              onChange={(selectedId) => {
                const chosen = discoveredModels.find((model) => model.id === selectedId)
                const previousModelId = modelId
                const previousAutoLabel =
                  discoveredModels.find((model) => model.id === previousModelId)?.name || previousModelId
                setModelId(selectedId)
                if (!modelCapabilitiesTouched) {
                  const inferred = inferModelCapabilities(selectedId)
                  setModelVision(inferred.vision)
                  setModelAudio(inferred.audio)
                }
                if (chosen) {
                  const nextLabel = chosen.name || chosen.id
                  setModelName((current) => {
                    const trimmed = current.trim()
                    if (!trimmed || trimmed === previousModelId || trimmed === previousAutoLabel) {
                      return nextLabel
                    }
                    return current
                  })
                }
              }}
              placeholder={`Choose a discovered model (${discoveredModelOptions.length})`}
              disabled={busy}
              ariaLabel="Discovered models"
              searchable
              searchPlaceholder="Search models…"
            />
            <span className="muted small">
              via {discoveryAdapterLabel(modelDiscovery.state.adapter)} ·{' '}
              {discoveredModelOptions.length} available
            </span>
          </>
        )}
      </div>
      <label className="field">
        <span>Label</span>
        <input
          value={modelName}
          onChange={(event) => setModelName(event.target.value)}
          placeholder="DeepSeek Chat"
          autoFocus
        />
      </label>
      <label className="field">
        <span>Model ID</span>
        <input
          value={modelId}
          onChange={(event) => {
            const nextId = event.target.value
            setModelId(nextId)
            if (!modelCapabilitiesTouched) {
              const inferred = inferModelCapabilities(nextId)
              setModelVision(inferred.vision)
              setModelAudio(inferred.audio)
            }
          }}
          placeholder="deepseek-chat or choose a discovered model"
        />
        <small className="muted">
          Choose a discovered model above or enter any model identifier manually.
        </small>
      </label>
      <label className="field">
        <span>Context window (tokens)</span>
        <input
          type="number"
          min={1_000}
          max={10_000_000}
          step={1_000}
          value={modelContextWindow}
          onChange={(event) => setModelContextWindow(event.target.value)}
          placeholder="128000"
        />
        <small className="muted">Used by the chat header context meter. Default 128,000 tokens.</small>
      </label>
      <div className="model-capabilities-field">
        <span className="field-label">Input capabilities</span>
        <label className="check-row">
          <input
            type="checkbox"
            checked={modelVision}
            onChange={(event) => {
              setModelVision(event.target.checked)
              setModelCapabilitiesTouched(true)
            }}
          />
          <span>Vision — allow image and video frame analysis</span>
        </label>
        <label className="check-row">
          <input
            type="checkbox"
            checked={modelAudio}
            onChange={(event) => {
              setModelAudio(event.target.checked)
              setModelCapabilitiesTouched(true)
            }}
          />
          <span>Audio — allow audio track analysis</span>
        </label>
        <small className="muted">
          Only enable inputs the model/provider actually accepts. Text-only models will return an
          explicit capability error instead of guessing media content.
        </small>
      </div>
      <div className="settings-form-actions">
        <button
          type="button"
          className="btn ghost"
          onClick={cancelModelForm}
        >
          Cancel
        </button>
        <button
          className="btn primary"
          type="submit"
          disabled={busy || !providerId || !modelName.trim() || !modelId.trim() || !modelContextValid}
        >
          {editingModelId ? 'Save model' : 'Add model'}
        </button>
      </div>
    </form>
  )

  const discoverPanel = !discoverProvider ? (
    <div className="discovery-panel">
      <p className="empty-hint discovery-message">This provider no longer exists.</p>
      <div className="settings-form-actions">
        <button type="button" className="btn ghost small" onClick={() => setView('list')}>
          Back to providers
        </button>
      </div>
    </div>
  ) : (
    <>
      <p className="muted">
        Search models from <strong>{discoverProvider.name}</strong>, add selected models to the
        selector, or enter a Model ID manually.
      </p>
      <div className="discovery-panel" aria-live="polite">
        <div className="discovery-card-summary">
          <div className="discovery-summary-main">
            <strong>{discoverProvider.name}</strong>
            <span className="muted small">
              {discoverProvider.hasKey
                ? browserProviderStorage
                  ? 'API key saved in this browser'
                  : 'API key saved on server'
                : 'No API key saved'}
            </span>
          </div>
          <span className="muted small">Base URL: {discoverProvider.baseUrl}</span>
          <span className="muted small">
            Models endpoint: {discoverProvider.modelsEndpoint || 'default (GET /models)'}
          </span>
        </div>
        <div className="discovery-endpoint-form">
          <label className="field discovery-endpoint-field">
            <span>Models endpoint (optional)</span>
            <input
              value={discoverModelsEndpoint}
              onChange={(event) => {
                setDiscoverModelsEndpoint(event.target.value)
                setDiscoverNotice(null)
              }}
              placeholder={`${normalizeBaseUrl(discoverProvider.baseUrl)}/models or /api/tags`}
              autoComplete="off"
            />
            <small className={discoverEndpointValid ? 'muted' : 'field-error'}>
              {discoverEndpointValid
                ? 'Full URL or path. Changes are searched immediately; save to keep them.'
                : 'Enter a valid http(s) URL or path without whitespace or fragments.'}
            </small>
          </label>
          <div className="discovery-endpoint-actions">
            <button
              type="button"
              className="btn ghost small"
              disabled={busy || !discoverEndpointDirty}
              onClick={() => {
                setDiscoverModelsEndpoint(discoverProvider.modelsEndpoint ?? '')
                setDiscoverNotice(null)
              }}
            >
              Reset
            </button>
            <button
              type="button"
              className="btn primary small"
              disabled={busy || !discoverEndpointValid || !discoverEndpointDirty}
              onClick={() => void saveDiscoverEndpoint()}
            >
              Save endpoint
            </button>
          </div>
        </div>
        <div className="discovery-head">
          <div className="discovery-title">
            <strong>Available models</strong>
            <span className="muted small">{discoverEndpointHint}</span>
          </div>
          <div className="discovery-actions">
            <SelectMenu
              className="discovery-adapter"
              value={discoverAdapter}
              options={DISCOVERY_ADAPTER_OPTIONS}
              onChange={setDiscoverAdapter}
              disabled={busy}
              ariaLabel="Endpoint format"
            />
            <button
              type="button"
              className="btn ghost small"
              onClick={discoverModelDiscovery.retry}
              disabled={
                busy || !discoverEndpointValid || discoverState.status === 'loading'
              }
            >
              {discoverState.status === 'loading' ? 'Loading…' : 'Refresh'}
            </button>
          </div>
        </div>
        {!discoverEndpointValid ? (
          <p className="empty-hint discovery-message">
            Fix the models endpoint above to search for models.
          </p>
        ) : discoverState.status === 'idle' ? (
          <p className="empty-hint discovery-message">Preparing to search this provider…</p>
        ) : discoverState.status === 'loading' ? (
          <div className="discovery-status" role="status">
            <span className="discovery-spinner" aria-hidden="true" />
            Fetching available models…
          </div>
        ) : discoverState.status === 'error' ? (
          <div className="error-banner small" role="alert">
            {discoverState.error || 'Model discovery failed.'} You can still add a Model ID
            manually below.
          </div>
        ) : discoverState.status === 'unsupported' ? (
          <div className="error-banner small" role="alert">
            {discoverState.error || 'Model discovery is not supported by this endpoint.'} Edit the
            models endpoint above, choose another endpoint format, or add a Model ID manually.
          </div>
        ) : discoverModelList.length === 0 ? (
          <p className="empty-hint discovery-message">
            The provider returned no models. Try another endpoint or adapter, or enter a Model ID
            manually below.
          </p>
        ) : (
          <>
            <div className="discovery-status" role="status">
              <strong className="discovery-count">
                {discoverModelList.length} model
                {discoverModelList.length === 1 ? '' : 's'} found
              </strong>
              <span className="muted small">
                via {discoveryAdapterLabel(discoverState.adapter)}
              </span>
              {discoverAddedCount > 0 && (
                <span className="muted small">· {discoverAddedCount} already added</span>
              )}
            </div>
            <input
              className="discovery-search-input"
              value={discoverModelSearch}
              onChange={(event) => setDiscoverModelSearch(event.target.value)}
              placeholder="Search models by name or ID…"
              aria-label="Search discovered models"
              autoComplete="off"
            />
            {discoverFilteredModels.length === 0 ? (
              <p className="empty-hint discovery-message">No models match your search.</p>
            ) : (
              <>
                <div className="discovery-select-list" aria-label="Discovered models">
                  {discoverFilteredModels.map((model) => {
                    const added = discoverAddedIds.has(model.id)
                    const checked = added || effectiveDiscoverSelected.has(model.id)
                    return (
                      <label
                        key={model.id}
                        className={`discovery-select-item ${added ? 'added' : ''}`}
                        title={
                          model.name && model.name !== model.id
                            ? `${model.name} — ${model.id}`
                            : model.id
                        }
                      >
                        <input
                          type="checkbox"
                          checked={checked}
                          disabled={added || busy}
                          onChange={(event) =>
                            toggleDiscoveredSelection(model.id, event.target.checked)
                          }
                        />
                        <span className="discovery-select-text">
                          <strong>
                            {model.name && model.name !== model.id ? model.name : model.id}
                          </strong>
                          {model.name && model.name !== model.id && <code>{model.id}</code>}
                        </span>
                        {added && <span className="discovery-added-badge">Added</span>}
                      </label>
                    )
                  })}
                </div>
                <div className="discovery-bulk-row">
                  <button
                    type="button"
                    className="btn ghost small"
                    disabled={busy || discoverFilteredSelectable.length === 0}
                    onClick={toggleDiscoverBulkSelection}
                  >
                    {discoverBulkAllSelected
                      ? discoverQueryValue
                        ? `Clear matching (${discoverFilteredSelectable.length})`
                        : `Clear all (${discoverFilteredSelectable.length})`
                      : discoverQueryValue
                        ? `Select matching (${discoverFilteredSelectable.length})`
                        : `Select all (${discoverFilteredSelectable.length})`}
                  </button>
                  <button
                    type="button"
                    className="btn primary small"
                    disabled={busy || effectiveDiscoverSelected.size === 0}
                    onClick={() =>
                      void addDiscoveredModels(
                        discoverSelectableModels.filter((model) =>
                          effectiveDiscoverSelected.has(model.id)
                        )
                      )
                    }
                  >
                    Add selected ({effectiveDiscoverSelected.size})
                  </button>
                  <button
                    type="button"
                    className="btn ghost small"
                    disabled={busy || discoverSelectableModels.length === 0}
                    onClick={() => void addDiscoveredModels(discoverSelectableModels)}
                  >
                    Add all ({discoverSelectableModels.length})
                  </button>
                </div>
              </>
            )}
          </>
        )}
        {discoverNotice && (
          <p className="muted small discovery-note" role="status">
            {discoverNotice}
          </p>
        )}
        <div className="discovery-manual-row">
          <label className="field discovery-manual">
            <span>Model ID (manual)</span>
            <input
              value={discoverManualId}
              onChange={(event) => setDiscoverManualId(event.target.value)}
              placeholder="e.g. deepseek-chat"
              autoComplete="off"
            />
            <small
              className={
                discoverManualTooLong || discoverManualAlreadyAdded ? 'field-error' : 'muted'
              }
            >
              {discoverManualTooLong
                ? 'Model ID must be 500 characters or fewer.'
                : discoverManualAlreadyAdded
                  ? 'This model is already added to the provider.'
                  : 'Add a specific model ID if discovery is unsupported or incomplete.'}
            </small>
          </label>
          <button
            type="button"
            className="btn ghost small discovery-manual-add"
            disabled={
              busy ||
              !discoverManualIdValue ||
              discoverManualTooLong ||
              discoverManualAlreadyAdded
            }
            onClick={() => void addDiscoveredModels([{ id: discoverManualIdValue }])}
          >
            Add model
          </button>
        </div>
      </div>
      <div className="settings-form-actions">
        <button
          type="button"
          className="btn ghost"
          onClick={() => startEditProvider(discoverProvider)}
        >
          Edit provider
        </button>
        <button
          type="button"
          className="btn primary"
          onClick={() =>
            setView(
              discoverReturnView === 'edit-provider' && editingProviderId
                ? 'edit-provider'
                : 'list'
            )
          }
        >
          Done
        </button>
      </div>
    </>
  )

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
    <>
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

      {view !== 'list' ? (
        <>
          <div className="settings-subhead">
            <button className="icon-btn" onClick={back} aria-label="Back">
              ←
            </button>
            <h3>
              {view === 'provider-picker'
                ? 'Add provider'
                : view === 'add-provider'
                  ? selectedPreset.id === 'custom'
                    ? 'Custom provider'
                    : `Add ${selectedPreset.name}`
                  : view === 'edit-provider'
                    ? 'Edit provider'
                    : view === 'discover-models'
                      ? 'Find models'
                      : view === 'edit-model'
                        ? 'Edit model'
                        : 'Add model'}
            </h3>
          </div>
          {view === 'provider-picker'
            ? providerPicker
            : view === 'add-provider' || view === 'edit-provider'
              ? providerForm
              : view === 'discover-models'
                ? discoverPanel
                : modelForm}
        </>
      ) : tab === 'providers' ? (
        <>
          <div className="settings-toolbar">
            <h3>Providers</h3>
            <button className="btn primary small" onClick={() => setView('provider-picker')}>
              + Add
            </button>
          </div>
          <div className="settings-cards">
            {providers.map((provider) => {
              const providerModelCount = models.filter((model) => model.providerId === provider.id).length
              return (
                <div className="settings-card provider-card" key={provider.id}>
                  <div className="provider-card-head">
                    <div className="settings-card-main">
                      <strong title={provider.name}>{provider.name}</strong>
                      <span
                        className="muted small"
                        title={`${provider.baseUrl}${
                          provider.modelsEndpoint ? ` · models endpoint: ${provider.modelsEndpoint}` : ''
                        } · ${providerModelCount} model${providerModelCount === 1 ? '' : 's'} · ${
                          provider.hasKey ? 'key saved' : 'no key'
                        }`}
                      >
                        {provider.baseUrl}
                        {provider.modelsEndpoint ? ` · models: ${provider.modelsEndpoint}` : ''} ·{' '}
                        {providerModelCount} model{providerModelCount === 1 ? '' : 's'} ·{' '}
                        {provider.hasKey ? 'key saved' : 'no key'}
                      </span>
                    </div>
                    <div className="provider-card-actions">
                      <button
                        type="button"
                        className="btn ghost small"
                        disabled={busy}
                        onClick={() => startDiscoverProvider(provider)}
                      >
                        Find models
                      </button>
                      <div className="provider-menu" style={{ position: 'relative' }}>
                        <button
                          className="icon-btn provider-menu-trigger"
                          aria-label="Provider actions"
                          aria-haspopup="menu"
                          aria-expanded={openProviderMenuId === provider.id}
                          disabled={busy}
                          onClick={(event) => {
                            const rect = (event.currentTarget as HTMLElement).getBoundingClientRect()
                            if (openProviderMenuId === provider.id) {
                              setOpenProviderMenuId(null)
                              setProviderMenuRect(null)
                            } else {
                              setOpenProviderMenuId(provider.id)
                              setProviderMenuRect(rect)
                            }
                          }}
                        >
                          ⋯
                        </button>
                        {openProviderMenuId === provider.id && providerMenuRect && createPortal(
                          <div
                            className="provider-menu-popup"
                            role="menu"
                            style={{
                              position: 'fixed',
                              top: providerMenuRect.bottom + 6,
                              left: providerMenuRect.left,
                              zIndex: 1000
                            }}
                          >
                            <button
                              className="model-menu-item"
                              role="menuitem"
                              disabled={busy}
                              onClick={() => startDiscoverProvider(provider)}
                            >
                              Find models
                            </button>
                            <button
                              className="model-menu-item"
                              role="menuitem"
                              disabled={busy}
                              onClick={() => {
                                setOpenProviderMenuId(null)
                                setProviderMenuRect(null)
                                startEditProvider(provider)
                              }}
                            >
                              Edit
                            </button>
                            <button
                              className="model-menu-item danger"
                              role="menuitem"
                              disabled={busy}
                              onClick={() => {
                                setOpenProviderMenuId(null)
                                setProviderMenuRect(null)
                                void run(() => deleteProvider(provider.id))
                              }}
                            >
                              Delete
                            </button>
                          </div>,
                          document.body
                        )}
                      </div>
                    </div>
                  </div>
                </div>
              )
            })}
            {providers.length === 0 && <p className="empty-hint">No providers yet.</p>}
          </div>
        </>
      ) : tab === 'retry' ? (
        retryPanel
      ) : tab === 'database' ? (
        databasePanel
      ) : (
        securityPanel
      )}
    </Modal>
      {contextTarget && (
        <PromptModal
          title="Set context window"
          label="Context window (tokens)"
          initialValue={String(contextTarget.contextWindow)}
          onSubmit={(value) => {
            const next = Math.round(Number(value))
            if (Number.isFinite(next) && next >= 1_000 && next <= 10_000_000) {
              void saveModelContext(contextTarget.id, next)
            }
            setContextTarget(null)
          }}
          onClose={() => setContextTarget(null)}
        />
      )}
    </>
  )
}
