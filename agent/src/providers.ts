import { readFileSync } from 'node:fs'
import { isIP } from 'node:net'
import { isAbsolute } from 'node:path'
import {
  type AssistantMessage,
  type AssistantMessageEventStream,
  createAssistantMessageEventStream,
  createProvider,
  type Model,
  type OpenAICompletionsCompat,
  type ProviderStreams,
} from '@earendil-works/pi-ai'
import { openAICompletionsApi } from '@earendil-works/pi-ai/api/openai-completions.lazy'
import type { createModels } from '@earendil-works/pi-ai/models'
import { OpenAICompletionsCompatSchema } from '@earendil-works/pi-ai/providers/compat-schema'
import { isRetryableAssistantError } from '@earendil-works/pi-ai/utils/retry'
import { compile } from '@earendil-works/pi-schema'
import { CLI_NAMES, type CliProviderConfig, installCliDriver } from './cli.js'
import { type EgressRefused, egressFetch, type Policy, parsePolicy } from './egress.js'
import { type FailureReason, failureReason } from './failure.js'
import { installScriptModel, SCRIPT_MODEL_ID } from './model.js'

export type ModelRef = { provider: string; modelId: string }

type KeySource = { file: string } | { env: string }

type ModelConfig = {
  id: string
  name: string
  contextWindow: number
  maxTokens: number
  reasoning: boolean
  images: boolean
}

export type ProviderConfig =
  | { kind: 'script'; id: string; name: string }
  | CliProviderConfig
  | {
      kind: 'openai-compatible'
      id: string
      name: string
      baseUrl: string
      apiKey?: KeySource
      compat?: OpenAICompletionsCompat
      models: ModelConfig[]
      egress?: Policy
    }

export type Catalog = {
  providers: { id: string; name: string; kind: ProviderConfig['kind']; models: { id: string; name: string }[] }[]
  default: ModelRef
}

export class ConfigError extends Error {}

const DEFAULT_CONFIG: ProviderConfig[] = [{ kind: 'script', id: 'script', name: 'Scripted (offline)' }]

export function loadProviders(path: string | undefined): ProviderConfig[] {
  if (!path) return DEFAULT_CONFIG
  let raw: unknown
  try {
    raw = JSON.parse(readFileSync(path, 'utf8'))
  } catch (error) {
    const reason = error instanceof SyntaxError ? 'not valid JSON' : (error as NodeJS.ErrnoException).code
    throw new ConfigError(`cannot read providers file ${path}: ${reason}`)
  }
  return parseConfig(raw)
}

export function parseConfig(raw: unknown): ProviderConfig[] {
  const top = object(raw, 'config')
  only(top, ['providers'], 'config')
  if (!Array.isArray(top.providers) || top.providers.length === 0) {
    throw new ConfigError('providers must be a non-empty array')
  }
  const ids = new Set<string>()
  return top.providers.map((entry, i) => {
    const at = `providers[${i}]`
    const p = object(entry, at)
    const id = p.id
    if (typeof id !== 'string' || !/^[a-z0-9][a-z0-9._-]{0,63}$/.test(id)) {
      throw new ConfigError(`${at}.id must be 1-64 characters of a-z, 0-9, '.', '_' or '-'`)
    }
    if (ids.has(id)) throw new ConfigError(`${at}.id is a duplicate`)
    ids.add(id)
    const name = optionalString(p.name, `${at}.name`) ?? id
    if (p.kind === 'script') {
      only(p, ['id', 'kind', 'name'], at)
      return { kind: 'script', id, name }
    }
    if (p.kind === 'cli') {
      only(p, ['id', 'kind', 'name', 'cli', 'models'], at)
      if (typeof p.cli !== 'string' || !(CLI_NAMES as readonly string[]).includes(p.cli)) {
        throw new ConfigError(`${at}.cli must be one of ${CLI_NAMES.join(', ')}`)
      }
      return {
        kind: 'cli',
        id,
        name,
        cli: p.cli as CliProviderConfig['cli'],
        models: models(p.models, `${at}.models`).map((m) => ({ id: m.id, name: m.name })),
      }
    }
    if (p.kind !== 'openai-compatible') throw new ConfigError(`${at}.kind must be openai-compatible, cli or script`)
    only(p, ['id', 'kind', 'name', 'baseUrl', 'apiKey', 'compat', 'models', 'egress'], at)
    const url = baseUrl(p.baseUrl, `${at}.baseUrl`)
    if (p.apiKey !== undefined && !keySafeOver(url)) {
      throw new ConfigError(`${at}.baseUrl must use https to send an API key to another host`)
    }
    return {
      kind: 'openai-compatible',
      id,
      name,
      baseUrl: url,
      ...(p.apiKey === undefined ? {} : { apiKey: keySource(p.apiKey, `${at}.apiKey`) }),
      ...(p.compat === undefined ? {} : { compat: compat(p.compat, `${at}.compat`) }),
      models: models(p.models, `${at}.models`),
      ...(p.egress === undefined ? {} : { egress: egress(p.egress, `${at}.egress`) }),
    }
  })
}

function egress(value: unknown, at: string): Policy {
  try {
    return parsePolicy(value, at)
  } catch (error) {
    throw new ConfigError((error as Error).message)
  }
}

function object(value: unknown, at: string): Record<string, unknown> {
  if (typeof value !== 'object' || value === null || Array.isArray(value)) {
    throw new ConfigError(`${at} must be an object`)
  }
  return value as Record<string, unknown>
}

function only(value: Record<string, unknown>, fields: string[], at: string): void {
  for (const field of Object.keys(value)) {
    if (!fields.includes(field)) throw new ConfigError(`${at} has an unknown field "${field.slice(0, 64)}"`)
  }
}

const compatFields = Object.keys(OpenAICompletionsCompatSchema.properties as Record<string, unknown>)
const compatValidator = compile(OpenAICompletionsCompatSchema)

function compat(value: unknown, at: string): OpenAICompletionsCompat {
  const settings = object(value, at)
  only(settings, compatFields, at)
  const [first] = compatValidator.errors(settings)
  if (first) throw new ConfigError(`${at}${first.path}: ${first.message}`)
  return settings as OpenAICompletionsCompat
}

function optionalString(value: unknown, at: string): string | undefined {
  if (value === undefined) return undefined
  if (typeof value !== 'string' || value === '' || value.length > 256) {
    throw new ConfigError(`${at} must be a string of 1-256 characters`)
  }
  return value
}

function keySafeOver(url: string): boolean {
  const { protocol, hostname } = new URL(url)
  if (protocol === 'https:') return true
  return hostname === 'localhost' || hostname === '[::1]' || /^127\.\d+\.\d+\.\d+$/.test(hostname)
}

function baseUrl(value: unknown, at: string): string {
  let url: URL
  try {
    url = new URL(String(value))
  } catch {
    throw new ConfigError(`${at} must be an http or https URL`)
  }
  if (typeof value !== 'string' || (url.protocol !== 'http:' && url.protocol !== 'https:')) {
    throw new ConfigError(`${at} must be an http or https URL`)
  }
  if (url.username || url.password) throw new ConfigError(`${at} must not contain credentials; use apiKey`)
  return value.replace(/\/+$/, '')
}

function keySource(value: unknown, at: string): KeySource {
  if (typeof value === 'string') throw new ConfigError(`${at} must name a file or env var, not hold the key`)
  const source = object(value, at)
  only(source, ['file', 'env'], at)
  if (typeof source.file === 'string' && source.env === undefined) {
    if (!isAbsolute(source.file)) throw new ConfigError(`${at}.file must be an absolute path`)
    return { file: source.file }
  }
  if (typeof source.env === 'string' && source.file === undefined) {
    if (!/^[A-Za-z_][A-Za-z0-9_]*$/.test(source.env)) throw new ConfigError(`${at}.env must be a variable name`)
    return { env: source.env }
  }
  throw new ConfigError(`${at} must have exactly one of file or env`)
}

function models(value: unknown, at: string): ModelConfig[] {
  if (!Array.isArray(value) || value.length === 0) throw new ConfigError(`${at} must be a non-empty array`)
  const ids = new Set<string>()
  return value.map((entry, i) => {
    const m = object(entry, `${at}[${i}]`)
    only(m, ['id', 'name', 'contextWindow', 'maxTokens', 'reasoning', 'images'], `${at}[${i}]`)
    const id = optionalString(m.id, `${at}[${i}].id`)
    if (!id) throw new ConfigError(`${at}[${i}].id is required`)
    if (ids.has(id)) throw new ConfigError(`${at}[${i}].id is a duplicate`)
    ids.add(id)
    if (m.reasoning !== undefined && typeof m.reasoning !== 'boolean') {
      throw new ConfigError(`${at}[${i}].reasoning must be a boolean`)
    }
    if (m.images !== undefined && typeof m.images !== 'boolean') {
      throw new ConfigError(`${at}[${i}].images must be a boolean`)
    }
    return {
      id,
      name: optionalString(m.name, `${at}[${i}].name`) ?? id,
      contextWindow: positiveInt(m.contextWindow, `${at}[${i}].contextWindow`) ?? 128_000,
      maxTokens: positiveInt(m.maxTokens, `${at}[${i}].maxTokens`) ?? 8_192,
      reasoning: m.reasoning === true,
      images: m.images === true,
    }
  })
}

function positiveInt(value: unknown, at: string): number | undefined {
  if (value === undefined) return undefined
  if (!Number.isSafeInteger(value) || (value as number) < 1) throw new ConfigError(`${at} must be a positive integer`)
  return value as number
}

const secrets = new Set<string>()
const MIN_KEY_LENGTH = 8

export function redact(text: string): string {
  for (const secret of secrets) {
    text = text
      .replaceAll(secret, '[redacted]')
      .replaceAll(JSON.stringify(secret).slice(1, -1), '[redacted]')
      .replaceAll(encodeURIComponent(secret), '[redacted]')
  }
  return text
}

const URL_PATTERN = /\b[a-z][a-z0-9+.-]*:\/\/[^\s"'<>]+/gi
const BRACKETED_PATTERN = /\[[0-9a-f:.]*:[0-9a-f:.]*\](?::\d{1,5})?/gi
const IPV4_PATTERN = /(?<![\w.])(?:\d{1,3}\.){3}\d{1,3}(?::\d{1,5})?(?![\w])/g
const IPV6_PATTERN = /(?<![\w:.])[0-9a-f:.]*:[0-9a-f:.]*(?![\w:])/gi
const HOST_PORT_PATTERN = /(?<![\w.-])[a-z0-9_-]+(?:\.[a-z0-9_-]+)*:\d{1,5}(?![\w])/gi
const DOTTED_HOST_PATTERN = /(?<![\w.-])(?:[a-z0-9_-]+\.)+[a-z]{2,}(?![\w-])/gi
const LOCALHOST_PATTERN = /(?<![\w.-])localhost(?![\w-])/gi
const LOOKUP_HOST_PATTERN = /\b((?:ENOTFOUND|EAI_[A-Z]+)\s+)(?!\[redacted\])[a-z0-9_-]+(?:\.[a-z0-9_-]+)*\.?(?![\w-])/gi

function redactHostPort(candidate: string): string {
  const label = candidate.split(':')[0] ?? ''
  return /[a-z_-]/i.test(label) ? '[redacted]' : candidate
}

export function redactAddresses(text: string): string {
  return text
    .replace(URL_PATTERN, '[redacted]')
    .replace(BRACKETED_PATTERN, '[redacted]')
    .replace(IPV4_PATTERN, '[redacted]')
    .replace(IPV6_PATTERN, (candidate) => (isIP(candidate) === 6 ? '[redacted]' : candidate))
    .replace(HOST_PORT_PATTERN, redactHostPort)
    .replace(DOTTED_HOST_PATTERN, '[redacted]')
    .replace(LOCALHOST_PATTERN, '[redacted]')
    .replace(LOOKUP_HOST_PATTERN, '$1[redacted]')
}

const RETRY_STATUS_PATTERN = /(?<![a-z0-9])(?:429|500|502|503|504|520|524)(?![a-z0-9])/i

function retryable(errorMessage: string): boolean {
  return isRetryableAssistantError({ stopReason: 'error', errorMessage } as AssistantMessage)
}

export function storedFailureText(raw: string): string {
  const keyless = redact(raw)
  const text = redactAddresses(keyless)
  if (retryable(keyless) && !retryable(text)) {
    const code = RETRY_STATUS_PATTERN.exec(keyless)?.[0]
    if (code) return `${text} (retry signal ${code})`
  }
  return text
}

function describe(source: KeySource): string {
  return 'file' in source ? `file ${source.file}` : `env var ${source.env}`
}

function readKey(provider: string, source: KeySource): string {
  let key: string | undefined
  if ('file' in source) {
    try {
      key = readFileSync(source.file, 'utf8').trim()
    } catch (error) {
      throw new ConfigError(
        `API key of provider ${provider}: cannot read ${describe(source)}: ${(error as NodeJS.ErrnoException).code}`,
      )
    }
  } else {
    key = process.env[source.env]?.trim()
  }
  if (!key) throw new ConfigError(`API key of provider ${provider}: ${describe(source)} is empty or unset`)
  if (key.length < MIN_KEY_LENGTH) {
    throw new ConfigError(`API key of provider ${provider}: ${describe(source)} is under ${MIN_KEY_LENGTH} characters`)
  }
  secrets.add(key)
  return key
}

function stored(error: AssistantMessage, raw: string, status?: number): AssistantMessage {
  const reason = failureReason(raw, status)
  return {
    ...error,
    errorMessage: storedFailureText(raw),
    ...(reason ? { failureReason: reason } : {}),
  } as AssistantMessage
}

function failure(model: Model<string>, errorMessage: string, reason?: FailureReason): AssistantMessage {
  const zero = { input: 0, output: 0, cacheRead: 0, cacheWrite: 0 }
  return {
    role: 'assistant',
    content: [],
    api: model.api,
    provider: model.provider,
    model: model.id,
    usage: { ...zero, totalTokens: 0, cost: { ...zero, total: 0 } },
    stopReason: 'error',
    errorMessage,
    ...(reason ? { failureReason: reason } : {}),
    timestamp: Date.now(),
  } as AssistantMessage
}

function redacting(api: ProviderStreams, policy?: Policy): ProviderStreams {
  const fetcher = policy ? egressFetch(policy) : undefined
  const wrap = (
    source: AssistantMessageEventStream,
    model: Model<string>,
    refusal: () => EgressRefused | undefined,
    status: () => number | undefined,
  ): AssistantMessageEventStream => {
    const out = createAssistantMessageEventStream()
    void (async () => {
      for await (const event of source) {
        const refused = event.type === 'error' ? refusal() : undefined
        if (event.type === 'error' && refused) {
          console.warn(`provider ${model.provider}: ${refused.message}`)
          out.push({ ...event, error: stored(event.error, refused.message, status()) })
        } else if (event.type === 'error' && event.error.errorMessage) {
          out.push({ ...event, error: stored(event.error, event.error.errorMessage, status()) })
        } else {
          out.push(event)
        }
      }
      out.end()
    })().catch((error: unknown) => {
      const message = refusal()?.message ?? redact(error instanceof Error ? error.message : String(error))
      console.error(`provider stream failed: ${message}`)
      out.push({
        type: 'error',
        reason: 'error',
        error: failure(
          model,
          storedFailureText(`provider stream failed: ${message}`),
          failureReason(message, status()),
        ),
      })
      out.end()
    })
    return out
  }
  const guard = <
    T extends { fetch?: typeof globalThis.fetch; sessionId?: string; headers?: Record<string, string | null> },
  >(
    options: T | undefined,
    model: Model<string>,
  ) => {
    let refused: EgressRefused | undefined
    let failedWith: number | undefined
    const go = model.baseUrl.replace(/\/$/, '') === 'https://opencode.ai/inference/go/openai/v1'
    const policyFetch = fetcher?.((r) => (refused = r))
    const transport = (input: Parameters<typeof globalThis.fetch>[0], init?: RequestInit) =>
      (policyFetch ?? options?.fetch ?? globalThis.fetch)(input, init)
    const noRedirect: typeof globalThis.fetch = (input, init) => transport(input, { ...init, redirect: 'error' })
    const sent = go ? noRedirect : transport
    const recording: typeof globalThis.fetch = async (input, init) => {
      const response = await sent(input, init)
      failedWith = response.status >= 400 ? response.status : undefined
      return response
    }
    const guarded = {
      ...options,
      fetch: recording,
      ...(go
        ? {
            headers: {
              ...options?.headers,
              'user-agent': 'taskto/1.0',
              ...(options?.sessionId ? { 'x-opencode-session': options.sessionId } : {}),
            },
          }
        : {}),
    }
    return { options: guarded as T | undefined, refusal: () => refused, status: () => failedWith }
  }
  return {
    stream: (model, context, options) => {
      const g = guard(options, model)
      return wrap(api.stream(model, context, g.options), model, g.refusal, g.status)
    },
    streamSimple: (model, context, options) => {
      const g = guard(options, model)
      return wrap(api.streamSimple(model, context, g.options), model, g.refusal, g.status)
    },
  }
}

export function installProviders(
  models: ReturnType<typeof createModels>,
  config: ProviderConfig[],
  previous?: Catalog,
): Catalog {
  if (config.length === 0) throw new ConfigError('no models configured')
  for (const p of config) {
    if (p.kind === 'openai-compatible' && p.apiKey) readKey(p.id, p.apiKey)
  }
  const catalog: Catalog['providers'] = []
  for (const p of config) {
    if (p.kind === 'script') {
      installScriptModel(models, p.id)
      catalog.push({ id: p.id, name: p.name, kind: p.kind, models: [{ id: SCRIPT_MODEL_ID, name: 'Scripted' }] })
      continue
    }
    if (p.kind === 'cli') {
      installCliDriver(models, p)
      catalog.push({ id: p.id, name: p.name, kind: p.kind, models: p.models })
      continue
    }
    const { apiKey } = p
    const list: Model<'openai-completions'>[] = p.models.map((m) => ({
      id: m.id,
      name: m.name,
      api: 'openai-completions',
      provider: p.id,
      baseUrl: p.baseUrl,
      reasoning: m.reasoning,
      input: m.images ? ['text', 'image'] : ['text'],
      cost: { input: 0, output: 0, cacheRead: 0, cacheWrite: 0 },
      contextWindow: m.contextWindow,
      maxTokens: m.maxTokens,
      compat: { supportsDeveloperRole: false, supportsReasoningEffort: false, ...p.compat },
    }))
    models.setProvider(
      createProvider({
        id: p.id,
        name: p.name,
        baseUrl: p.baseUrl,
        auth: {
          apiKey: {
            name: `${p.name} API key`,
            resolve: async () => ({ auth: { apiKey: apiKey ? readKey(p.id, apiKey) : 'unused' } }),
          },
        },
        models: list,
        api: redacting(openAICompletionsApi(), p.egress),
      }),
    )
    catalog.push({ id: p.id, name: p.name, kind: p.kind, models: p.models.map((m) => ({ id: m.id, name: m.name })) })
  }
  for (const old of previous?.providers ?? []) {
    if (!config.some((p) => p.id === old.id)) models.deleteProvider(old.id)
  }
  const first = catalog[0]?.models[0]
  if (!first || !catalog[0]) throw new ConfigError('no models configured')
  return { providers: catalog, default: { provider: catalog[0].id, modelId: first.id } }
}

export function hasModel(catalog: Catalog, ref: ModelRef): boolean {
  return catalog.providers.some((p) => p.id === ref.provider && p.models.some((m) => m.id === ref.modelId))
}
