import { mkdtempSync, readdirSync, readFileSync, rmSync } from 'node:fs'
import { createServer, type Server, type ServerResponse } from 'node:http'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { BACKGROUND_CONTEXT } from '@earendil-works/chord/context'
import { createModels } from '@earendil-works/pi-ai/models'
import { fauxAssistantMessage, fauxProvider, fauxText, fauxToolCall } from '@earendil-works/pi-ai/providers/faux'
import { type ConversationId, createRegistry, Harness } from '@earendil-works/pi-durable'
import { afterEach, beforeEach, describe, expect, it } from 'vitest'
import { memoryExtension, onServerModel, writeMemory } from './memory.js'
import { withMemory, withoutMemory } from './memory-part.js'
import { openHarnessStorage } from './storage.js'
import { ToolAccess, tasktoTools } from './taskto-tools.js'

const context = BACKGROUND_CONTEXT
const NOTES = '<saved_notes>["Prefers tables"]</saved_notes>'
const user = (content: string) => ({ role: 'user' as const, content, timestamp: 1 })

type Seen = { messages: { role: string; content: unknown }[] }

let dir: string
let server: Server
let socketPath: string
let asked: { url?: string; authorization?: string; provider?: string }[]
let reply: { status: number; text: string }
let misbehave: ((res: ServerResponse) => void) | undefined

const LIMIT_MS = 400

beforeEach(async () => {
  dir = mkdtempSync(join(tmpdir(), 'taskto-memory-'))
  asked = []
  reply = { status: 200, text: NOTES }
  misbehave = undefined
  server = createServer((req, res) => {
    if (req.url !== '/memory') {
      res.end('{}')
      return
    }
    asked.push({
      url: req.url,
      authorization: req.headers.authorization,
      provider: req.headers['x-taskto-provider'] as string | undefined,
    })
    if (misbehave) {
      misbehave(res)
      return
    }
    res.writeHead(reply.status, { 'Content-Type': 'application/json' })
    res.end(JSON.stringify({ text: reply.text }))
  })
  socketPath = join(dir, 'tools.sock')
  await new Promise<void>((resolve) => server.listen(socketPath, resolve))
})

afterEach(async () => {
  server.closeAllConnections()
  await new Promise((resolve) => server.close(resolve))
  rmSync(dir, { recursive: true, force: true })
})

async function chat(
  provider: string,
  say: string[],
  between: () => void = () => {},
  given: boolean | null = true,
  toolRounds = 0,
): Promise<Seen[]> {
  const seen: Seen[] = []
  const api = fauxProvider({ provider, models: [{ id: 'big' }] })
  api.setResponses(
    say.flatMap(() =>
      Array.from({ length: toolRounds + 1 }, (_, round) => (request: Seen) => {
        seen.push(JSON.parse(JSON.stringify(request)))
        return round < toolRounds
          ? fauxAssistantMessage(fauxToolCall('list_spaces', {}), { stopReason: 'toolUse' })
          : fauxAssistantMessage(fauxText('fine'))
      }),
    ) as never,
  )
  const models = createModels()
  models.setProvider(api.provider)
  const registry = createRegistry()
  registry.install(tasktoTools(socketPath, { browser: false }))
  registry.install(memoryExtension(socketPath, LIMIT_MS))
  const harness = await Harness.open(
    await openHarnessStorage(join(dir, 'agent.db')),
    { models, registry, identity: { attribution: null } },
    context,
  )
  try {
    harness.resume()
    const created = await harness.createConversation(
      { ownership: { kind: 'ownerless' }, agent: { model: { provider, modelId: 'big' } } },
      context,
    )
    const conv = await harness.conversation(created.id as ConversationId, context)
    if (!conv) throw new Error('the conversation was not created')
    await conv.commit(async (tx) => {
      ;(await tx.doc(ToolAccess, conv.id)).capability = 'ttc1.41.mac'
      if (given !== null) await writeMemory(tx, conv.id, given)
    }, context)
    for (const content of say) {
      await conv.commit((tx) => conv.submit(tx, { type: 'input', content }), context)
      await conv.waitForIdle(context)
      between()
    }
  } finally {
    await harness.close(context)
  }
  return seen
}

const firstUser = (request: Seen | undefined) =>
  JSON.stringify(request?.messages.find((message) => message.role === 'user')?.content)

describe('saved notes', () => {
  it('go in front of the first message, are asked for again at each request and are never stored', async () => {
    const seen = await chat('anthropic', ['hello', 'again'], () => {
      reply = { status: 200, text: '' }
    })
    expect(asked[0]).toEqual({ url: '/memory', authorization: 'Bearer ttc1.41.mac', provider: 'anthropic' })
    expect(asked).toHaveLength(2)
    expect(firstUser(seen[0])).toContain('Prefers tables')
    expect(seen[0].messages.filter((message) => message.role === 'system')).not.toContainEqual(
      expect.objectContaining({ content: expect.stringContaining('Prefers tables') }),
    )
    expect(JSON.stringify(seen[1])).not.toContain('Prefers tables')
    for (const file of readdirSync(dir).filter((name) => name.startsWith('agent.db')))
      expect(readFileSync(join(dir, file)).includes('Prefers tables')).toBe(false)
  })

  it('are never asked for by a coding agent or a model on a computer', async () => {
    for (const provider of ['cli-claude', 'u7-_computer3']) {
      const seen = await chat(provider, ['hello'])
      expect(JSON.stringify(seen)).not.toContain('Prefers tables')
      rmSync(join(dir, 'agent.db'), { force: true })
    }
    expect(asked).toEqual([])
    expect(onServerModel('')).toBe(false)
  })

  it('are never asked for in a chat that has none', async () => {
    for (const given of [false, null]) {
      expect(JSON.stringify(await chat('anthropic', ['hello'], () => {}, given))).not.toContain('Prefers tables')
      rmSync(join(dir, 'agent.db'), { force: true })
    }
    expect(asked).toEqual([])
  })

  it('leave the chat working when the server refuses', async () => {
    reply = { status: 500, text: NOTES }
    const seen = await chat('anthropic', ['hello'])
    expect(seen).toHaveLength(1)
    expect(JSON.stringify(seen)).not.toContain('Prefers tables')
  })

  it.each<[string, (res: ServerResponse) => void]>([
    ['never answers', () => {}],
    [
      'answers a byte at a time without end',
      (res) => {
        res.writeHead(200).write(`{"text":${JSON.stringify(NOTES)}`)
        const drip = setInterval(() => res.write(' '), 50)
        res.on('close', () => clearInterval(drip))
      },
    ],
    [
      'hangs up in the middle of the notes',
      (res) => {
        res.writeHead(200, { 'Content-Length': '900' }).write(`{"text":${JSON.stringify(NOTES)}}`)
        setTimeout(() => res.destroy(), 20)
      },
    ],
    ['answers something else', (res) => res.writeHead(200).end(NOTES)],
    ['answers with too much', (res) => res.writeHead(200).end(JSON.stringify({ text: NOTES + 'x'.repeat(65 << 10) }))],
  ])('leave the chat working, without notes, when the server %s', async (_, how) => {
    misbehave = how
    const began = Date.now()
    const seen = await chat('anthropic', ['hello'])
    expect(Date.now() - began).toBeLessThan(LIMIT_MS + 3_000)
    expect(asked).toHaveLength(1)
    expect(seen).toHaveLength(1)
    expect(JSON.stringify(seen)).not.toContain('Prefers tables')
  })

  it('are asked for once in a turn whose server hangs, and again at the next message', async () => {
    misbehave = () => {}
    const perTurn: number[] = []
    const seen = await chat(
      'anthropic',
      ['hello', 'again'],
      () => {
        perTurn.push(asked.length)
        misbehave = undefined
      },
      true,
      3,
    )
    expect(seen).toHaveLength(8)
    expect(perTurn).toEqual([1, 5])
    expect(JSON.stringify(seen.slice(0, 4))).not.toContain('Prefers tables')
    for (const request of seen.slice(4)) expect(firstUser(request)).toContain('Prefers tables')
  })

  it('leave the chat working, without the notes it had, when the server is gone', async () => {
    const seen = await chat('anthropic', ['hello', 'again'], () => {
      server.closeAllConnections()
      server.close()
    })
    expect(JSON.stringify(seen[0])).toContain('Prefers tables')
    expect(seen).toHaveLength(2)
    expect(JSON.stringify(seen[1])).not.toContain('Prefers tables')
  })

  it('come off again without touching what the person wrote', () => {
    const messages = [user('hello'), user('again')]
    const given = withMemory(messages, NOTES)
    expect(messages[0].content).toBe('hello')
    expect(JSON.stringify(given[0])).toContain('Prefers tables')
    expect(given[1]).toBe(messages[1])
    expect(JSON.stringify(withoutMemory(given))).not.toContain('Prefers tables')
    expect(withoutMemory(given)[0].content).toEqual([{ type: 'text', text: 'hello' }])
    expect(withMemory(messages, '')).toBe(messages)
  })
})
