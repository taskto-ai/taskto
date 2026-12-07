import { mkdtempSync, rmSync } from 'node:fs'
import { createServer, type Server } from 'node:http'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { BACKGROUND_CONTEXT } from '@earendil-works/chord/context'
import { createModels } from '@earendil-works/pi-ai/models'
import { configure, createRegistry, Harness } from '@earendil-works/pi-durable'
import { afterEach, beforeEach, describe, expect, it } from 'vitest'
import { type CliUsage, cliTools, installCliDriver, result, usageOf } from './cli.js'
import { openHarnessStorage } from './storage.js'
import { ToolAccess } from './taskto-tools.js'

const context = BACKGROUND_CONTEXT

type Message = { role: string; toolName?: string; details?: { usage?: CliUsage } }

type Reply = { status: string; text: string; tokens?: unknown; last?: unknown }

describe('the usage a CLI turn leaves on its result', () => {
  let dir: string
  let server: Server | undefined
  beforeEach(() => {
    dir = mkdtempSync(join(tmpdir(), 'taskto-cli-usage-'))
  })
  afterEach(async () => {
    await new Promise((resolve) => (server ? server.close(resolve) : resolve(undefined)))
    rmSync(dir, { recursive: true, force: true })
  })

  const run = async (replies: Reply[]) => {
    const models = createModels()
    installCliDriver(models, {
      kind: 'cli',
      id: 'cli-claude',
      name: 'Claude Code',
      cli: 'claude',
      models: [{ id: 'default', name: 'default' }],
    })
    const socket = join(dir, 'tools.sock')
    const registry = createRegistry()
    registry.install(
      cliTools(socket, async () => ({
        messages: [{ role: 'user', content: 'do the thing' }],
        entries: [],
        contributions: [],
      })),
    )
    const harness = await Harness.open(
      await openHarnessStorage(join(dir, 'agent.db')),
      { models, registry, identity: { attribution: null } },
      context,
    )
    harness.resume()
    const conv = await harness.createConversation(
      {
        ownership: { kind: 'ownerless' },
        agent: { model: { provider: 'cli-claude', modelId: 'default' } },
        init: async (tx, id) => {
          ;(await tx.doc(ToolAccess, id)).capability = 'test-capability'
        },
      },
      context,
    )
    await conv.commit(async (tx) => {
      await configure(tx, conv.id, { model: { provider: 'cli-claude', modelId: 'default' } })
    }, context)
    let turn = 0
    server = createServer((req, res) => {
      req.resume()
      req.on('end', () => {
        res.writeHead(200, { 'Content-Type': 'application/x-ndjson' })
        if (req.url === '/cli/wait') {
          res.end(`${JSON.stringify({ state: 'connected' })}\n`)
          return
        }
        const reply = replies[Math.min(turn++, replies.length - 1)] as Reply
        res.end(`${JSON.stringify({ seq: 1, type: 'done', ...reply })}\n`)
      })
    })
    await new Promise<void>((resolve) => server?.listen(socket, resolve))
    const submission = await conv.submit({ type: 'input', content: 'do the thing' }, context)
    await submission.wait(context)
    const messages = [...(await conv.context(context)).messages] as Message[]
    await harness.close(context)
    return messages.findLast((m) => m.role === 'toolResult' && m.toolName === 'cli_turn')
  }

  const tokens = (input: number, output: number, cache_read: number, cache_write: number) => ({
    input,
    output,
    cache_read,
    cache_write,
  })

  it('keeps the four counts of the server done event as the result details', async () => {
    const kept = await run([{ status: 'ok', text: 'hi', tokens: tokens(1, 2, 3, 4) }])
    expect(kept?.details?.usage).toEqual({ input: 1, output: 2, cacheRead: 3, cacheWrite: 4 })
  })

  it('adds the rounds of a turn that waited for a new sign-in', async () => {
    const kept = await run([
      { status: 'login_required', text: 'sign in again', tokens: tokens(10, 20, 30, 40) },
      { status: 'ok', text: 'hi', tokens: tokens(1, 2, 3, 4) },
    ])
    expect(kept?.details?.usage).toEqual({ input: 11, output: 22, cacheRead: 33, cacheWrite: 44 })
  })

  it('keeps the last call of the turn beside the counts, and the sums stay sums', async () => {
    const kept = await run([
      { status: 'ok', text: 'hi', tokens: tokens(900, 20, 3000, 400), last: tokens(30, 0, 300, 7) },
    ])
    expect(kept?.details?.usage).toEqual({
      input: 900,
      output: 20,
      cacheRead: 3000,
      cacheWrite: 400,
      last: { input: 30, cacheRead: 300, cacheWrite: 7 },
    })
  })

  it('takes the last call from the last round that had one', async () => {
    const kept = await run([
      { status: 'login_required', text: 'sign in again', tokens: tokens(10, 20, 30, 40), last: tokens(1, 0, 2, 3) },
      { status: 'ok', text: 'hi', tokens: tokens(1, 2, 3, 4), last: tokens(5, 0, 6, 7) },
    ])
    expect(kept?.details?.usage?.last).toEqual({ input: 5, cacheRead: 6, cacheWrite: 7 })
  })

  it('drops an earlier round’s last call when the final round reported usage without one, and sums the counts', async () => {
    const later = await run([
      { status: 'login_required', text: 'sign in again', tokens: tokens(10, 20, 30, 40), last: tokens(1, 0, 2, 3) },
      { status: 'ok', text: 'hi', tokens: tokens(1, 2, 3, 4) },
    ])
    expect(later?.details?.usage?.last).toBeUndefined()
    expect(later?.details?.usage).toMatchObject({ input: 11, output: 22, cacheRead: 33, cacheWrite: 44 })
  })

  it('leaves no usage when the server sent none', async () => {
    const kept = await run([{ status: 'ok', text: 'hi' }])
    expect(kept?.details?.usage).toBeUndefined()
  })
})

describe('reading the counts of a done event', () => {
  it('turns anything that is not a safe count into zero and caps the rest', () => {
    expect(usageOf({ input: -1, output: '5', cache_read: Number.NaN, cache_write: 2 ** 60 })).toEqual({
      input: 0,
      output: 0,
      cacheRead: 0,
      cacheWrite: 2 ** 40,
    })
    expect(usageOf({ input: 1.9 })).toEqual({ input: 1, output: 0, cacheRead: 0, cacheWrite: 0 })
    expect(usageOf({})).toBeUndefined()
    expect(usageOf(undefined)).toBeUndefined()
    expect(usageOf('x' as never)).toBeUndefined()
  })

  it('reads a last call figure as safe counts and drops one with nothing in it', () => {
    const totals = { input: 1, output: 2, cache_read: 3, cache_write: 4 }
    expect(usageOf(totals, { input: -1, cache_read: '5', cache_write: 2 ** 60 })?.last).toEqual({
      input: 0,
      cacheRead: 0,
      cacheWrite: 2 ** 40,
    })
    expect(usageOf(totals, { input: 0, cache_read: 0, cache_write: 0 })).not.toHaveProperty('last')
    expect(usageOf(totals, 'x' as never)).not.toHaveProperty('last')
    expect(usageOf(undefined, { input: 5 })).toBeUndefined()
  })

  it('puts usage in the details only when there is some', () => {
    const usage = { input: 1, output: 2, cacheRead: 3, cacheWrite: 4 }
    expect(result('ok', '', false, undefined, [], [], usage).details).toEqual({ usage })
    expect(result('ok', '').details).toBeUndefined()
  })
})
