import { mkdtempSync, rmSync } from 'node:fs'
import { createServer, type Server } from 'node:http'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { BACKGROUND_CONTEXT } from '@earendil-works/chord/context'
import { createModels } from '@earendil-works/pi-ai/models'
import { type Conversation, configure, createRegistry, Harness } from '@earendil-works/pi-durable'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { type CliDetails, cliTools, installCliDriver } from './cli.js'
import { continueDraft, reopenEndedCLI } from './continue.js'
import { openHarnessStorage } from './storage.js'
import { ToolAccess } from './taskto-tools.js'

const context = BACKGROUND_CONTEXT
const model = { provider: 'cli-claude', modelId: 'default' }

type Message = { role: string; toolName?: string; stopReason?: string; details?: CliDetails }

describe('going on from an attempt that ended', () => {
  let dir: string
  let server: Server
  let harness: Harness
  let conv: Conversation
  let turns: Record<string, unknown>[]
  let sent: { prompt: string; resume_attempt?: string }[]

  const messages = async () => [...(await conv.context(context)).messages] as Message[]
  const roles = async () => (await messages()).map((m) => m.role).filter((role) => role !== 'system')
  const said = async (content: string) => {
    const submission = await conv.submit({ type: 'input', content }, context)
    await submission.wait(context)
    return Number(submission.id)
  }
  const goesOn = async (submission: number) => {
    let next = 0
    await conv.commit(async (tx) => {
      const reopen = await reopenEndedCLI(tx, conv.id, submission)
      next = Number(await conv.submit(tx, continueDraft('0'.repeat(32), false)))
      await reopen?.()
    }, context)
    await harness.waitForIdle(context)
    return next
  }
  const reopened = (submission: number) =>
    conv.commit(async (tx) => {
      const reopen = await reopenEndedCLI(tx, conv.id, submission)
      await reopen?.()
      return reopen !== undefined
    }, context)

  beforeEach(async () => {
    dir = mkdtempSync(join(tmpdir(), 'taskto-reopen-'))
    turns = []
    sent = []
    const socket = join(dir, 'tools.sock')
    server = createServer((req, res) => {
      let body = ''
      req.on('data', (chunk) => {
        body += chunk
      })
      req.on('end', () => {
        if (req.url === '/cli/turn') sent.push(JSON.parse(body))
        res.writeHead(200, { 'Content-Type': 'application/x-ndjson' })
        const reply = req.url === '/cli/wait' ? { state: 'connected' } : turns.shift()
        if (reply !== held) res.end(`${JSON.stringify(reply)}\n`)
      })
    })
    await new Promise<void>((resolve) => server.listen(socket, resolve))
    const models = createModels()
    installCliDriver(models, {
      kind: 'cli',
      id: 'cli-claude',
      name: 'Claude Code',
      cli: 'claude',
      models: [{ id: 'default', name: 'default' }],
    })
    const registry = createRegistry()
    registry.install(cliTools(socket, async () => (await conv.context(context)) as never))
    harness = await Harness.open(
      await openHarnessStorage(join(dir, 'agent.db')),
      { models, registry, identity: { attribution: null } },
      context,
    )
    harness.resume()
    conv = await harness.createConversation(
      {
        ownership: { kind: 'ownerless' },
        agent: { model },
        init: async (tx, id) => {
          ;(await tx.doc(ToolAccess, id)).capability = 'test-capability'
        },
      },
      context,
    )
    await conv.commit(async (tx) => configure(tx, conv.id, { model }), context)
  })
  afterEach(async () => {
    await harness.close(context)
    await new Promise((resolve) => server.close(resolve))
    rmSync(dir, { recursive: true, force: true })
  })

  const held = { seq: 0, type: 'held' }
  const failed = { seq: 1, type: 'done', status: 'error', text: '' }
  const worked = { seq: 1, type: 'done', status: 'ok', text: 'done' }

  it('leaves the failure out and marks the turn as one a new attempt goes on from', async () => {
    turns = [failed]
    const first = await said('do the thing')
    expect(await roles()).toEqual(['user', 'assistant', 'toolResult', 'assistant'])
    expect(await reopened(first)).toBe(true)
    expect(await roles()).toEqual(['user', 'assistant', 'toolResult'])
    expect((await messages()).at(-1)?.details).toMatchObject({ continued: true, reopened: true })
  })

  it('goes on from the attempt that was itself a new one', async () => {
    turns = [failed, failed, worked, worked]
    const first = await said('do the thing')
    const second = await goesOn(first)
    expect(sent.map((turn) => turn.prompt.endsWith('do the thing'))).toEqual([true, true])
    expect(sent[1]?.prompt).toContain('No answer to an earlier question counts')
    expect(await reopened(first)).toBe(false)
    await goesOn(second)
    expect(sent[2]?.prompt.endsWith('do the thing')).toBe(true)
    await said('and another')
    expect(sent[3]?.prompt).toBe('and another')
  })

  it('changes nothing once the chat went on, or for a submission it does not have', async () => {
    turns = [failed, worked]
    const first = await said('do the thing')
    await said('something else')
    const before = await messages()
    expect(await reopened(first)).toBe(false)
    expect(await reopened(987654)).toBe(false)
    expect(await messages()).toEqual(before)
  })
  it('goes on from a stopped attempt only in its own chat, and only until a message comes', async () => {
    turns = [held]
    const stopped = await conv.submit({ type: 'input', content: 'do the thing' }, context)
    await vi.waitFor(() => expect(sent).toHaveLength(1))
    await conv.abort(context)
    const other = await harness.createConversation({ ownership: { kind: 'ownerless' }, agent: { model } }, context)
    const from = (id: Conversation['id']) =>
      conv.commit(async (tx) => (await reopenEndedCLI(tx, id, Number(stopped.id))) !== undefined, context)
    expect((await stopped.wait(context)).status).toBe('unanswered')
    expect(await from(conv.id)).toBe(true)
    await other.commit(async (tx) => {
      const cut = {
        role: 'toolResult',
        toolCallId: 'c',
        toolName: 'cli_turn',
        content: [],
        isError: true,
        timestamp: 1,
      }
      await tx.appendEntry(other.id, { kind: 'pi.user', model: [cut as never] })
    }, context)
    expect(await from(other.id)).toBe(false)
    await conv.commit(async (tx) => {
      await tx.appendEntry(conv.id, { kind: 'pi.user', model: [{ role: 'user', content: 'wait', timestamp: 1 }] })
    }, context)
    expect(await from(conv.id)).toBe(false)
  })
})
