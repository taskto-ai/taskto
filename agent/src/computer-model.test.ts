import { mkdtempSync, rmSync } from 'node:fs'
import { createServer, type IncomingMessage, type Server, type ServerResponse } from 'node:http'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { BACKGROUND_CONTEXT } from '@earendil-works/chord/context'
import { type AssistantMessage, normalizeContext } from '@earendil-works/pi-ai'
import { createModels } from '@earendil-works/pi-ai/models'
import { isRetryableAssistantError } from '@earendil-works/pi-ai/utils/retry'
import { AgentDoc, type ConversationId, createRegistry, Harness } from '@earendil-works/pi-durable'
import { afterEach, beforeEach, describe, expect, it } from 'vitest'
import {
  ComputerSessions,
  ComputerTools,
  computerCompaction,
  fitTools,
  giveToolsBack,
  reachComputers,
  rememberSession,
} from './computer-model.js'
import { ConfigError, hasModel, installProviders, parseConfig } from './providers.js'
import { openHarnessStorage } from './storage.js'

const context = BACKGROUND_CONTEXT
const PROVIDER = 'u7-_computer3'
const conversation = 41 as ConversationId

type Call = { headers: IncomingMessage['headers']; url: string; body: Record<string, unknown> }

const chunk = (delta: object, finish: string | null = null) =>
  `data: ${JSON.stringify({ choices: [{ index: 0, delta, finish_reason: finish }] })}\n\n`

const config = (models: object[], extra: object = {}) => ({
  providers: [{ id: PROVIDER, kind: 'computer', name: 'Own computer', models, ...extra }],
})

const big = { id: 'big', name: 'Big', contextWindow: 64_000, images: false, tools: true }
const small = { id: 'small', name: 'Small', contextWindow: 8_000, images: false, tools: false }
const unknown = { id: 'unknown', name: 'Unknown', images: false, tools: false }

const tool = {
  name: 'read_doc',
  description: 'Read a document',
  parameters: { type: 'object', properties: {} },
}

let dir: string
let server: Server
let calls: Call[]
let answer: (res: ServerResponse) => void

beforeEach(async () => {
  dir = mkdtempSync(join(tmpdir(), 'taskto-computer-'))
  calls = []
  answer = (res) => {
    res.writeHead(200, { 'Content-Type': 'text/event-stream' })
    res.end(`${chunk({ content: 'hello' })}${chunk({}, 'stop')}data: [DONE]\n\n`)
  }
  server = createServer(async (req, res) => {
    let body = ''
    for await (const part of req) body += part
    calls.push({ headers: req.headers, url: req.url ?? '', body: JSON.parse(body) })
    answer(res)
  })
  const socketPath = join(dir, 'tools.sock')
  await new Promise<void>((resolve) => server.listen(socketPath, resolve))
  reachComputers({ socketPath, capability: async (id) => (id === conversation ? 'ttc1.41.mac' : undefined) })
  rememberSession('known', conversation)
})

afterEach(async () => {
  reachComputers(undefined)
  server.closeAllConnections()
  await new Promise((resolve) => server.close(resolve))
  rmSync(dir, { recursive: true, force: true })
})

async function ask(id: string, options: { sessionId?: string; signal?: AbortSignal } = { sessionId: 'known' }) {
  const models = createModels()
  installProviders(models, parseConfig(config([big, small, unknown])))
  const model = models.getModel(PROVIDER, id)
  if (!model) throw new Error('no model')
  const asked = normalizeContext({
    systemPrompt: 'Be brief.',
    messages: [{ role: 'user', content: 'hi', timestamp: 1 }],
    tools: [tool as never],
  })
  return models.completeSimple(model, asked, options)
}

const failureOf = (message: AssistantMessage) => {
  expect(message.stopReason).toBe('error')
  return message.errorMessage ?? ''
}

describe('a computer in the providers file', () => {
  it('names models and nothing that says where they are', () => {
    expect(parseConfig(config([big]))).toEqual([
      { kind: 'computer', id: PROVIDER, name: 'Own computer', models: [big] },
    ])
    for (const extra of [
      { baseUrl: 'http://127.0.0.1:11434/v1' },
      { apiKey: { env: 'KEY' } },
      { egress: ['*'] },
      { address: '127.0.0.1:1' },
    ]) {
      expect(() => parseConfig(config([big], extra))).toThrow(ConfigError)
    }
    expect(() => parseConfig(config([{ ...big, baseUrl: 'http://10.0.0.1' }]))).toThrow(ConfigError)
  })

  it('has an id of its own kind, which no other kind may take', () => {
    expect(() => parseConfig(config([big], { id: 'ws7-_computer3' }))).toThrow(ConfigError)
    expect(() => parseConfig(config([big], { id: 'u7-laptop' }))).toThrow(ConfigError)
    expect(() => parseConfig({ providers: [{ id: PROVIDER, kind: 'script' }] })).toThrow(ConfigError)
  })

  it('is never the default model', () => {
    const catalog = installProviders(createModels(), parseConfig(config([big])))
    expect(catalog.default).toBeNull()
    expect(hasModel(catalog, { provider: PROVIDER, modelId: 'big' })).toBe(true)
  })
})

describe('a call to a model on a computer', () => {
  it('goes to the server with the conversation’s capability, the provider and no address', async () => {
    const reply = await ask('big')
    expect(reply.stopReason).toBe('stop')
    expect(calls).toHaveLength(1)
    const [{ headers, url, body }] = calls
    expect(url).toBe('/model/chat')
    expect(headers.authorization).toBe('Bearer ttc1.41.mac')
    expect(headers['x-taskto-provider']).toBe(PROVIDER)
    expect(Object.keys(body).sort()).toEqual(['max_tokens', 'messages', 'model', 'stream', 'stream_options', 'tools'])
    expect(body.max_tokens).toBe(8_192)
    expect((body.messages as { role: string }[]).map((m) => m.role)).toEqual(['system', 'user'])
  })

  it('is refused for a session it doesn’t know, and never sent', async () => {
    for (const sessionId of [undefined, 'another']) {
      expect(failureOf(await ask('big', { sessionId }))).toContain('computer_model_refused')
    }
    expect(calls).toHaveLength(0)
  })

  it('has no tools, and says so, when the model’s context is small or unknown', async () => {
    for (const [id, max] of [
      ['small', 2_000],
      ['unknown', undefined],
    ] as const) {
      calls = []
      await ask(id)
      const { body } = calls[0]
      expect(body.tools).toBeUndefined()
      expect(body.max_tokens).toBe(max)
      expect(JSON.stringify(body.messages)).toContain('You have no tools in this conversation')
    }
  })

  it('leaves counts the program didn’t give unknown, never zero', async () => {
    const silent = await ask('big')
    expect(silent.usage).toMatchObject({ input: null, output: null, cacheRead: null, cacheWrite: null })
    answer = (res) => {
      res.writeHead(200, { 'Content-Type': 'text/event-stream' })
      const usage = JSON.stringify({ choices: [], usage: { prompt_tokens: 12, completion_tokens: 3 } })
      res.end(`${chunk({ content: 'x' })}${chunk({}, 'stop')}data: ${usage}\n\ndata: [DONE]\n\n`)
    }
    expect((await ask('big')).usage).toMatchObject({ input: 12, output: 3, cacheRead: null, cacheWrite: null })
  })

  it('keeps a refusal’s code and isn’t tried again', async () => {
    for (const code of ['offline', 'paused', 'busy', 'off', 'slow', 'too_large', 'program', 'failed']) {
      answer = (res) => {
        res.writeHead(409, { 'Content-Type': 'application/json' })
        res.end(JSON.stringify({ error: { code: `computer_model_${code}`, message: `computer_model_${code}: words` } }))
      }
      const reply = await ask('big')
      expect(failureOf(reply)).toBe(`computer_model_${code}: words`)
      expect(isRetryableAssistantError(reply)).toBe(false)
    }
    expect(calls).toHaveLength(8)
  })

  it('never takes a cut reply for a complete one', async () => {
    const endings: ((res: ServerResponse) => void)[] = [
      (res) => res.end(),
      (res) => void setTimeout(() => res.destroy(), 20),
      (res) =>
        res.end('data: {"error":{"code":"computer_model_cut","message":"computer_model_cut: connection lost"}}\n\n'),
    ]
    for (const end of endings) {
      answer = (res) => {
        res.writeHead(200, { 'Content-Type': 'text/event-stream' })
        res.write(chunk({ content: 'half' }))
        end(res)
      }
      const reply = await ask('big')
      expect(failureOf(reply)).toContain('computer_model_cut')
      expect(isRetryableAssistantError(reply)).toBe(true)
    }
  })

  it('ends at the server when the person stops the reply', async () => {
    const closed = new Promise<void>((resolve) => {
      answer = (res) => {
        res.writeHead(200, { 'Content-Type': 'text/event-stream' })
        res.write(chunk({ content: 'half' }))
        res.on('close', () => resolve())
      }
    })
    const stop = new AbortController()
    const reply = ask('big', { sessionId: 'known', signal: stop.signal })
    await expect.poll(() => calls.length).toBe(1)
    stop.abort()
    await closed
    expect((await reply).stopReason).toBe('aborted')
  })
})

describe('compaction', () => {
  it('leaves room that fits each model’s own context', () => {
    installProviders(createModels(), parseConfig(config([small, unknown])))
    expect(computerCompaction().modelOverrides).toEqual({
      [`${PROVIDER}/small`]: { reserveTokens: 2_000, keepRecentTokens: 2_000, backgroundTokens: 1_000 },
    })
  })
})

describe('a conversation’s tools', () => {
  it('are taken away on a model without them and given back as they were', async () => {
    const models = createModels()
    installProviders(models, parseConfig(config([big, small])))
    const registry = createRegistry()
    registry.install(ComputerSessions)
    const harness = await Harness.open(
      await openHarnessStorage(join(dir, 'agent.db')),
      { models, registry, identity: { attribution: null } },
      context,
    )
    try {
      const conv = await harness.createConversation(
        { ownership: { kind: 'ownerless' }, agent: { model: { provider: PROVIDER, modelId: 'small' } } },
        context,
      )
      const offered = async () => (await harness.snapshot(AgentDoc, conv.id, context))?.modelTools
      await conv.commit(async (tx) => {
        ;(await tx.doc(AgentDoc, conv.id)).modelTools = { remove: ['write_doc'] }
        await fitTools(tx, conv.id)
      }, context)
      expect(await offered()).toEqual([])
      await conv.commit(async (tx) => {
        ;(await tx.doc(AgentDoc, conv.id)).model = { provider: PROVIDER, modelId: 'big' }
        await fitTools(tx, conv.id)
      }, context)
      expect(await offered()).toEqual({ remove: ['write_doc'] })
      await conv.commit((tx) => giveToolsBack(tx, conv.id), context)
      expect((await harness.snapshot(ComputerTools, conv.id, context))?.held).toBe(false)
    } finally {
      await harness.close(context)
    }
  })
})
