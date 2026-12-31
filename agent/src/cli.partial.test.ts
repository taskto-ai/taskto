import { mkdtempSync, rmSync } from 'node:fs'
import { createServer, type Server } from 'node:http'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { BACKGROUND_CONTEXT } from '@earendil-works/chord/context'
import { createModels } from '@earendil-works/pi-ai/models'
import { configure, createRegistry, Harness } from '@earendil-works/pi-durable'
import { afterEach, beforeEach, describe, expect, it } from 'vitest'
import { type CliDetails, cliTools, installCliDriver } from './cli.js'
import { openHarnessStorage } from './storage.js'
import { ToolAccess } from './taskto-tools.js'

const context = BACKGROUND_CONTEXT

type Message = { role: string; toolName?: string; details?: CliDetails }

describe('the tools a CLI turn is known to have used, when its event lines are damaged', () => {
  let dir: string
  let server: Server | undefined
  beforeEach(() => {
    dir = mkdtempSync(join(tmpdir(), 'taskto-cli-partial-'))
  })
  afterEach(async () => {
    await new Promise((resolve) => (server ? server.close(resolve) : resolve(undefined)))
    rmSync(dir, { recursive: true, force: true })
  })

  const run = async (lines: string[]) => {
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
    server = createServer((req, res) => {
      req.resume()
      req.on('end', () => {
        res.writeHead(200, { 'Content-Type': 'application/x-ndjson' })
        if (req.url === '/cli/wait') {
          res.end(`${JSON.stringify({ state: 'connected' })}\n`)
          return
        }
        res.end(lines.map((l) => `${l}\n`).join(''))
      })
    })
    await new Promise<void>((resolve) => server?.listen(socket, resolve))
    const submission = await conv.submit({ type: 'input', content: 'do the thing' }, context)
    await submission.wait(context)
    const messages = [...(await conv.context(context)).messages] as Message[]
    await harness.close(context)
    return messages.findLast((m) => m.role === 'toolResult' && m.toolName === 'cli_turn')
  }

  const line = (event: Record<string, unknown>) => JSON.stringify(event)
  const done = line({ seq: 3, type: 'done', status: 'ok', text: 'hi' })

  it('keeps with its result how a turn ended and where it handed the browser over', async () => {
    const help = { id: 'x', name: 'mcp__taskto__browser_help', input: '{"message":"sign in"}' }
    const asks = line({ seq: 1, type: 'tool', tool: { ...help, status: 'in_progress' } })
    const asked = (status: string) => line({ seq: 2, type: 'tool', tool: { id: 'x', name: help.name, status } })
    const worked = await run([asks, asked('completed'), done])
    expect(worked?.details).toMatchObject({ outcome: 'ok', handedOver: expect.any(Number) })
    expect(worked?.details?.handedOver).toBeGreaterThan(0)
  })

  it('has no place for a hand-over that did not work, and says that the turn hit its limit', async () => {
    const help = { id: 'x', name: 'mcp__taskto__browser_help', input: '{"message":"sign in"}' }
    const kept = await run([
      line({ seq: 1, type: 'tool', tool: { ...help, status: 'in_progress' } }),
      line({ seq: 2, type: 'tool', tool: { id: 'x', name: help.name, status: 'failed' } }),
      line({ seq: 3, type: 'done', status: 'error', limited: true, text: '' }),
    ])
    expect(kept?.details?.outcome).toBe('limit')
    expect(kept?.details?.handedOver).toBeUndefined()
  })

  it('is not partial when every line parses and the sequence has no gap', async () => {
    const kept = await run([line({ seq: 1, type: 'text', text: 'a' }), line({ seq: 2, type: 'text', text: 'b' }), done])
    expect(kept?.details?.toolsPartial).toBeUndefined()
  })

  it('is partial when a line cannot be parsed', async () => {
    const kept = await run([line({ seq: 1, type: 'text', text: 'a' }), '{"seq":2,"type":"tool', done])
    expect(kept?.details?.toolsPartial).toBe(true)
  })

  it('is partial when the sequence skips a number', async () => {
    const kept = await run([line({ seq: 1, type: 'text', text: 'a' }), done])
    expect(kept?.details?.toolsPartial).toBe(true)
  })
})
