import { request } from 'node:http'
import { Readable } from 'node:stream'
import type { Context as RunContext } from '@earendil-works/chord/context'
import type { JsonValue } from '@earendil-works/chord/json'
import {
  type AssistantMessage,
  type AssistantMessageEventStream,
  createAssistantMessageEventStream,
  createProvider,
  type Model,
  normalizeContext,
  type ProviderStreams,
  type StreamOptions,
  type TranscriptContext,
} from '@earendil-works/pi-ai'
import { openAICompletionsApi } from '@earendil-works/pi-ai/api/openai-completions.lazy'
import type { createModels } from '@earendil-works/pi-ai/models'
import {
  AgentDoc,
  CompactionTask,
  type ConversationId,
  defineDoc,
  defineExtension,
  GenerationTask,
  type HarnessSettings,
  type HookApi,
  hook,
  ProviderDoc,
  type Tx,
} from '@earendil-works/pi-durable'
import { withoutMemory } from './memory-part.js'

export type ComputerModel = {
  id: string
  name: string
  contextWindow?: number
  images: boolean
  tools: boolean
}

export type ComputerProviderConfig = { kind: 'computer'; id: string; name: string; models: ComputerModel[] }

const COMPUTER_ID = /^u[1-9][0-9]*-_computer[1-9][0-9]*$/

export function isComputerProvider(id: string): boolean {
  return COMPUTER_ID.test(id)
}

export const PROVIDER_HEADER = 'X-Taskto-Provider'

const MODEL_PATH = '/model/chat'
const NOWHERE = 'http://computer.invalid/v1'
const WHOLE_REPLY_MS = 45 * 60_000
const MAX_ANSWER_TOKENS = 8_192
const MAX_SESSIONS = 10_000

const NO_TOOLS =
  'You have no tools in this conversation: the model it runs on has a small or unknown context, or can’t use tools. You can’t read or change documents, boards, apps or anything else in the workspace. When the user asks for that, say so plainly and say that a model with a larger context, or another model, can. Never pretend that you did it.'

const FAILURE = /\bcomputer_model_[a-z_]+: [^"\\\n]+/

type Settings = NonNullable<HarnessSettings['compaction']>

type Installed = Map<string, ComputerModel>

let installed: Installed = new Map()
const sessions = new Map<string, ConversationId>()

export type Reach = { socketPath: string; capability(conversation: ConversationId): Promise<string | undefined> }

let reach: Reach | undefined

export function reachComputers(by: Reach | undefined): void {
  reach = by
}

export function rememberSession(session: string, conversation: ConversationId): void {
  sessions.delete(session)
  sessions.set(session, conversation)
  if (sessions.size > MAX_SESSIONS) sessions.delete(sessions.keys().next().value as string)
}

function failed(code: string, message: string): Response {
  return Response.json({ error: { code, message: `${code}: ${message}` } }, { status: 409 })
}

const refused = () => failed('computer_model_refused', "this conversation can't use that computer's model")

function overSocket(provider: string, session: string | undefined): typeof globalThis.fetch {
  return async (_input, init) => {
    const conversation = session === undefined ? undefined : sessions.get(session)
    if (!reach || conversation === undefined || typeof init?.body !== 'string') return refused()
    const capability = await reach.capability(conversation)
    if (!capability) return refused()
    const { socketPath } = reach
    const { body, signal } = init
    return new Promise<Response>((resolve, reject) => {
      const req = request(
        {
          socketPath,
          path: MODEL_PATH,
          method: 'POST',
          headers: {
            Authorization: `Bearer ${capability}`,
            [PROVIDER_HEADER]: provider,
            'Content-Type': 'application/json',
            'Content-Length': Buffer.byteLength(body),
          },
          ...(signal ? { signal } : {}),
        },
        (res) =>
          resolve(
            new Response(Readable.toWeb(res) as ReadableStream<Uint8Array>, {
              status: res.statusCode ?? 502,
              headers: { 'Content-Type': res.headers['content-type'] ?? 'application/json' },
            }),
          ),
      )
      req.on('error', (error) => {
        if (signal?.aborted) return reject(error)
        console.error('a computer’s model: the server is unreachable:', error.message)
        resolve(failed('computer_model_failed', 'the server did not take the call'))
      })
      req.end(body)
    })
  }
}

export function withoutTools(context: TranscriptContext): TranscriptContext {
  const messages = context.messages.map((message) => {
    if (message.role !== 'system') return message
    const { toolsAdded: _added, toolsRemoved: _removed, ...rest } = message
    return rest
  })
  const first = messages.findIndex((message) => message.role !== 'system')
  messages.splice(first < 0 ? messages.length : first, 0, { role: 'system', content: NO_TOOLS, timestamp: 0 })
  return normalizeContext({ messages })
}

function plainFailure(text: string | undefined, answered: boolean): string {
  const said = text?.match(FAILURE)?.[0]
  if (said) return said
  return answered
    ? 'computer_model_cut: connection lost before the reply’s end'
    : 'computer_model_failed: the model on the computer failed'
}

function honest(message: AssistantMessage): AssistantMessage {
  const { usage } = message
  const unknown = null as unknown as number
  const reported = usage.input > 0 || usage.output > 0
  return {
    ...message,
    usage: {
      ...usage,
      ...(reported ? {} : { input: unknown, output: unknown }),
      cacheRead: unknown,
      cacheWrite: unknown,
    },
  }
}

function relayed(source: AssistantMessageEventStream, answered: () => boolean): AssistantMessageEventStream {
  const out = createAssistantMessageEventStream()
  void (async () => {
    for await (const event of source) {
      if (event.type === 'done') out.push({ ...event, message: honest(event.message) })
      else if (event.type === 'error' && event.reason === 'error') {
        const errorMessage = plainFailure(event.error.errorMessage, answered())
        out.push({ ...event, error: { ...honest(event.error), errorMessage } })
      } else if (event.type === 'error') out.push({ ...event, error: honest(event.error) })
      else out.push(event)
    }
    out.end()
  })()
  return out
}

function withoutLimit(onPayload: StreamOptions['onPayload']): StreamOptions['onPayload'] {
  return async (payload, model) => {
    const { max_tokens: _limit, ...rest } = ((await onPayload?.(payload, model)) ?? payload) as Record<string, unknown>
    return rest
  }
}

function throughServer(provider: string, tools: ReadonlySet<string>): ProviderStreams {
  const api = openAICompletionsApi()
  const call = (
    send: ProviderStreams['stream'] | ProviderStreams['streamSimple'],
    model: Model<string>,
    context: TranscriptContext,
    options: Parameters<ProviderStreams['stream']>[2],
  ) => {
    let answered = false
    const own = normalizeContext({ messages: withoutMemory(context.messages) })
    const fetcher = overSocket(provider, options?.sessionId)
    const source = (send as ProviderStreams['stream'])(model, tools.has(model.id) ? own : withoutTools(own), {
      ...options,
      timeoutMs: WHOLE_REPLY_MS,
      maxRetries: 0,
      ...(model.contextWindow > 0 ? {} : { onPayload: withoutLimit(options?.onPayload) }),
      fetch: async (input, init) => {
        const response = await fetcher(input, init)
        answered = response.ok
        return response
      },
    })
    return relayed(source, () => answered)
  }
  return {
    stream: (model, context, options) => call(api.stream, model, context, options),
    streamSimple: (model, context, options) => call(api.streamSimple, model, context, options),
  }
}

export function installComputer(models: ReturnType<typeof createModels>, p: ComputerProviderConfig): void {
  models.setProvider(
    createProvider({
      id: p.id,
      name: p.name,
      baseUrl: NOWHERE,
      auth: { apiKey: { name: p.name, resolve: async () => ({ auth: { apiKey: 'unused' } }) } },
      models: p.models.map((m) => ({
        id: m.id,
        name: m.name,
        api: 'openai-completions',
        provider: p.id,
        baseUrl: NOWHERE,
        reasoning: false,
        input: m.images ? ['text', 'image'] : ['text'],
        cost: { input: 0, output: 0, cacheRead: 0, cacheWrite: 0 },
        contextWindow: m.contextWindow ?? 0,
        maxTokens: m.contextWindow ? Math.max(1, Math.min(MAX_ANSWER_TOKENS, Math.floor(m.contextWindow / 4))) : 0,
        compat: {
          supportsDeveloperRole: false,
          supportsReasoningEffort: false,
          supportsStore: false,
          supportsStrictMode: false,
          supportsLongCacheRetention: false,
          maxTokensField: 'max_tokens',
        },
      })),
      api: throughServer(p.id, new Set(p.models.filter((m) => m.tools).map((m) => m.id))),
    }),
  )
}

export function computersInstalled(providers: readonly ComputerProviderConfig[]): void {
  installed = new Map(providers.flatMap((p) => p.models.map((m) => [`${p.id}/${m.id}`, m] as const)))
}

export function computerCompaction(): Settings {
  const modelOverrides: Record<string, { reserveTokens: number; keepRecentTokens: number; backgroundTokens: number }> =
    {}
  for (const [ref, { contextWindow }] of installed) {
    if (!contextWindow) continue
    const share = Math.floor(contextWindow / 4)
    modelOverrides[ref] = {
      reserveTokens: Math.min(16_384, share),
      keepRecentTokens: Math.min(20_000, share),
      backgroundTokens: Math.min(32_768, Math.floor(share / 2)),
    }
  }
  return { modelOverrides }
}

type HeldTools = { held: boolean; tools: string[] | { remove: string[] } | null }

export const ComputerTools = defineDoc<HeldTools>({
  kind: 'taskto.computer-tools',
  version: 1,
  scope: 'conversation',
  history: 'latest',
  fork: 'current',
  initial: () => ({ held: false, tools: null }),
  checkpointWhen: () => true,
})

function plain<T extends JsonValue>(value: T): T {
  return JSON.parse(JSON.stringify(value)) as T
}

export async function giveToolsBack(tx: Tx, conversation: ConversationId): Promise<void> {
  const kept = await tx.doc(ComputerTools, conversation)
  if (!kept.held) return
  const state = await tx.doc(AgentDoc, conversation)
  if (kept.tools === null) delete state.modelTools
  else state.modelTools = plain(kept.tools)
  kept.held = false
  kept.tools = null
}

export async function fitTools(tx: Tx, conversation: ConversationId): Promise<void> {
  const state = await tx.doc(AgentDoc, conversation)
  const model = state.model && installed.get(`${state.model.provider}/${state.model.modelId}`)
  if (!model || model.tools) return giveToolsBack(tx, conversation)
  const kept = await tx.doc(ComputerTools, conversation)
  if (kept.held) return
  kept.tools = state.modelTools === undefined ? null : plain(state.modelTools as NonNullable<HeldTools['tools']>)
  kept.held = true
  state.modelTools = []
}

async function remember(api: HookApi, context: RunContext): Promise<undefined> {
  const provider = await api.snapshot(ProviderDoc, api.conversationId, context)
  if (provider) rememberSession(provider.sessionId, api.conversationId)
  return undefined
}

export const ComputerSessions = defineExtension({
  name: 'taskto-computer-sessions',
  hooks: [
    hook(GenerationTask, { beforeRequest: (_request, api, context) => remember(api, context) }),
    hook(CompactionTask, { beforeCompact: (_compaction, api, context) => remember(api, context) }),
  ],
})
