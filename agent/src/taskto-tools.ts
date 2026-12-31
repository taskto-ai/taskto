import { request } from 'node:http'
import { setTimeout as sleep } from 'node:timers/promises'
import { AgentDoc, defineDoc, defineExtension, LiveDoc, type ToolExecutionApi } from '@earendil-works/pi-durable'
import type { Schema } from '@earendil-works/pi-schema'
import { isComputerProvider, PROVIDER_HEADER } from './computer-model.js'
import definitions from './taskto-tools.json' with { type: 'json' }
import { testHooks } from './test-hooks.js'
import { classedTool, type ToolClass } from './tool-class.js'

export const ToolAccess = defineDoc({
  kind: 'taskto.tool-access',
  version: 1,
  scope: 'conversation',
  history: 'latest',
  fork: 'initial',
  initial: (): { capability: string; memory?: boolean } => ({ capability: '' }),
  checkpointWhen: () => true,
})

export function validCapability(value: unknown): value is string {
  return typeof value === 'string' && value.length > 0 && value.length <= 256 && /^[\x21-\x7e]+$/.test(value)
}

const MAX_OUTPUT = 65 << 10
const MAX_REPLY = 128 << 10
const MAX_IMAGE_REPLY = 8 << 20
const IMAGE_REPLY = 'application/vnd.taskto.image+json'
const CALL_TIMEOUT_MS = 60_000
const CONNECT_RETRY_MS = 5_000
const RUN_INPUTS_HEADER = 'X-Taskto-Run-Inputs'
const MAX_RUN_INPUTS = 16
const APPROVAL_POLL_MS = 3_000
const APPROVAL_POLL_TIMEOUT_MS = 10_000
const APPROVAL_LIFE_MS = 20 * 60_000
const APPROVAL_CODE = 'agent_tool_approval'
const APPROVAL_ID = /^ta_[0-9a-f]{32}$/

type Reply = { status: number; body: string; image: boolean }

type Exchange = {
  method: 'GET' | 'POST'
  path: string
  body?: string
  inputs?: readonly number[]
  provider?: string
  timeoutMs: number
}

function exchange(socketPath: string, capability: string, call: Exchange, signal?: AbortSignal): Promise<Reply> {
  const body = call.body ?? ''
  const inputs = call.inputs ?? []
  return new Promise((resolve, reject) => {
    const req = request(
      {
        socketPath,
        path: call.path,
        method: call.method,
        headers: {
          Authorization: `Bearer ${capability}`,
          ...(call.method === 'POST'
            ? { 'Content-Type': 'application/json', 'Content-Length': Buffer.byteLength(body) }
            : {}),
          ...(inputs.length > 0 ? { [RUN_INPUTS_HEADER]: inputs.join(',') } : {}),
          ...(call.provider ? { [PROVIDER_HEADER]: call.provider } : {}),
        },
        timeout: call.timeoutMs,
        signal,
      },
      (res) => {
        const chunks: Buffer[] = []
        let size = 0
        const image = res.statusCode === 200 && res.headers['content-type'] === IMAGE_REPLY
        const limit = image ? MAX_IMAGE_REPLY : MAX_REPLY
        res.on('data', (chunk: Buffer) => {
          size += chunk.length
          if (size > limit) {
            req.destroy(new Error(`the server replied with more than ${limit >> 10} KiB`))
            return
          }
          chunks.push(chunk)
        })
        res.on('end', () =>
          resolve({ status: res.statusCode ?? 0, body: Buffer.concat(chunks).toString('utf8'), image }),
        )
        res.on('error', reject)
      },
    )
    req.on('timeout', () => req.destroy(new Error('the server did not answer in time')))
    req.on('error', reject)
    req.end(call.method === 'POST' ? body : undefined)
  })
}

export async function send(socketPath: string, capability: string, call: Exchange, signal?: AbortSignal) {
  const deadline = Date.now() + CONNECT_RETRY_MS
  for (;;) {
    try {
      return await exchange(socketPath, capability, call, signal)
    } catch (error) {
      const code = (error as NodeJS.ErrnoException).code
      if ((code !== 'ENOENT' && code !== 'ECONNREFUSED') || Date.now() > deadline || signal?.aborted) throw error
      await new Promise((resolve) => setTimeout(resolve, 200))
    }
  }
}

function callServer(
  socketPath: string,
  name: string,
  capability: string,
  args: unknown,
  from: { inputs: readonly number[]; provider: string | undefined },
  signal?: AbortSignal,
) {
  return send(
    socketPath,
    capability,
    { method: 'POST', path: `/tools/${name}`, body: JSON.stringify(args), ...from, timeoutMs: CALL_TIMEOUT_MS },
    signal,
  )
}

function approvalQuestion(reply: Reply): string | undefined {
  if (reply.status !== 409) return undefined
  try {
    const parsed = JSON.parse(reply.body) as { code?: unknown; params?: { id?: unknown } }
    const id = parsed.params?.id
    if (parsed.code === APPROVAL_CODE && typeof id === 'string' && APPROVAL_ID.test(id)) return id
  } catch {}
  return undefined
}

type Wait = { repeat: true } | { repeat: false; reply?: Reply }

async function waitForOwner(socketPath: string, capability: string, id: string, signal?: AbortSignal): Promise<Wait> {
  const pollMs = testHooks.approvalPollMs ?? APPROVAL_POLL_MS
  const until = Date.now() + (testHooks.approvalLifeMs ?? APPROVAL_LIFE_MS)
  for (;;) {
    await sleep(pollMs, undefined, { signal })
    if (Date.now() >= until) return { repeat: false }
    let reply: Reply
    try {
      reply = await send(
        socketPath,
        capability,
        { method: 'GET', path: `/approvals/${id}`, timeoutMs: APPROVAL_POLL_TIMEOUT_MS },
        signal,
      )
    } catch (error) {
      if (signal?.aborted) throw error
      console.error('approval wait: the server is unreachable:', (error as Error).message)
      return { repeat: false }
    }
    if (reply.status === 404) return { repeat: false }
    if (reply.status !== 200) return { repeat: false, reply }
    let state: unknown
    try {
      state = (JSON.parse(reply.body) as { state?: unknown }).state
    } catch {}
    if (state === 'allowed' || state === 'denied') return { repeat: true }
    if (state !== 'pending') return { repeat: false }
  }
}

function text(value: string, isError = false) {
  return { output: [{ type: 'text' as const, text: value }], ...(isError ? { isError: true } : {}) }
}

const IMAGE_TYPES = new Set(['image/png', 'image/jpeg', 'image/gif', 'image/webp'])

function imageResult(body: string) {
  try {
    const parsed = JSON.parse(body) as { meta?: unknown; image?: { mime?: unknown; data?: unknown } }
    const { mime, data } = parsed.image ?? {}
    if (typeof mime === 'string' && IMAGE_TYPES.has(mime) && typeof data === 'string' && data.length > 0) {
      return {
        output: [
          { type: 'text' as const, text: JSON.stringify(parsed.meta ?? {}) },
          { type: 'image' as const, data, mimeType: mime },
        ],
      }
    }
  } catch {}
  return text('error: the server sent an image the agent could not read', true)
}

function refusal(reply: Reply): string {
  try {
    const parsed = JSON.parse(reply.body) as { error?: unknown }
    if (typeof parsed.error === 'string') return parsed.error
  } catch {}
  return `the server answered ${reply.status}`
}

export type ToolSpec = {
  name: string
  description: string
  read_only: boolean
  class: ToolClass
  conversation_only?: boolean
  no_token?: boolean
  no_mcp?: boolean
  computer_only?: boolean
  no_computer?: boolean
  input_schema: Schema<object>
}

function serverTool(socketPath: string, spec: ToolSpec) {
  return classedTool(spec.class)({
    name: spec.name,
    description: spec.description,
    parameters: spec.input_schema,
    replay: spec.read_only ? 'safe' : 'unsafe',
    outputLimits: { maxBytes: MAX_OUTPUT },
    execute: async (args, api: ToolExecutionApi, context) => {
      const access = await api.snapshot(ToolAccess, api.conversationId, context)
      if (!access?.capability) {
        return text(
          'the knowledge base, boards and apps are not available in this conversation yet: they will be from the next message',
          true,
        )
      }
      const live = await api.snapshot(LiveDoc, api.conversationId, context)
      const inputs = (live?.run?.inputs ?? []).map(Number).filter(Number.isSafeInteger).slice(0, MAX_RUN_INPUTS)
      const provider = (await api.snapshot(AgentDoc, api.conversationId, context))?.model?.provider ?? ''
      const from = { inputs, provider: isComputerProvider(provider) ? provider : undefined }
      let reply: Reply
      try {
        reply = await callServer(socketPath, spec.name, access.capability, args, from, context.abortSignal)
        const question = approvalQuestion(reply)
        if (question) {
          const wait = await waitForOwner(socketPath, access.capability, question, context.abortSignal)
          if (wait.repeat) {
            reply = await callServer(socketPath, spec.name, access.capability, args, from, context.abortSignal)
          } else if (wait.reply) {
            reply = wait.reply
          }
        }
      } catch (error) {
        if (context.abortSignal?.aborted) throw error
        console.error(`tool ${spec.name}: the server is unreachable:`, (error as Error).message)
        return text('the server is unreachable right now: try again shortly', true)
      }
      if (reply.status !== 200) return text(`error: ${refusal(reply)}`, true)
      if (reply.image) return imageResult(reply.body)
      return text(reply.body)
    },
  })
}

const specs = definitions as ToolSpec[]

export function serverToolNamesOfClasses(classes: readonly ToolClass[]): string[] {
  return [...specs, ...testHooks.extraToolSpecs].filter((spec) => classes.includes(spec.class)).map((spec) => spec.name)
}

export function isServerTool(name: string): boolean {
  return [...specs, ...testHooks.extraToolSpecs].some((spec) => spec.name === name)
}

export function tasktoTools(socketPath: string, options: { browser?: boolean } = {}) {
  return defineExtension({
    name: 'taskto-tools',
    tools: [...specs, ...testHooks.extraToolSpecs]
      .filter((spec) => !spec.computer_only && (options.browser || !spec.conversation_only || spec.no_mcp))
      .map((spec) => serverTool(socketPath, spec)),
  })
}
