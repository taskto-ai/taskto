import { mkdtempSync, rmSync } from 'node:fs'
import { createServer, type Server } from 'node:http'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { BACKGROUND_CONTEXT } from '@earendil-works/chord/context'
import { createModels } from '@earendil-works/pi-ai/models'
import { createRegistry, Harness } from '@earendil-works/pi-durable'
import { afterEach, beforeEach, describe, expect, it } from 'vitest'
import { cliTools, installCliDriver } from './cli.js'
import { openHarnessStorage } from './storage.js'
import { ToolAccess } from './taskto-tools.js'

const context = BACKGROUND_CONTEXT

describe('the output a CLI turn keeps', () => {
  let dir: string
  let server: Server | undefined
  beforeEach(() => {
    dir = mkdtempSync(join(tmpdir(), 'taskto-cli-output-'))
  })
  afterEach(async () => {
    await new Promise((resolve) => (server ? server.close(resolve) : resolve(undefined)))
    rmSync(dir, { recursive: true, force: true })
  })

  const transcriptOf = async (events: object[]) => {
    const models = createModels()
    installCliDriver(models, {
      kind: 'cli',
      id: 'cli-opencode',
      name: 'OpenCode',
      cli: 'opencode',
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
        agent: { model: { provider: 'cli-opencode', modelId: 'default' } },
        init: async (tx, id) => {
          ;(await tx.doc(ToolAccess, id)).capability = 'test-capability'
        },
      },
      context,
    )
    server = createServer((req, res) => {
      req.resume()
      req.on('end', () => {
        res.writeHead(200, { 'Content-Type': 'application/x-ndjson' })
        const all = [...events, { type: 'done', status: 'ok', text: 'done' }]
        res.end(all.map((event, i) => `${JSON.stringify({ seq: i + 1, ...event })}\n`).join(''))
      })
    })
    await new Promise<void>((resolve) => server?.listen(socket, resolve))
    await (await conv.submit({ type: 'input', content: 'do the thing' }, context)).wait(context)
    const messages = (await conv.context(context)).messages as readonly {
      role: string
      details?: { transcript?: string }
    }[]
    await harness.close(context)
    return messages.findLast((m) => m.role === 'toolResult')?.details?.transcript
  }

  it('says a command once when it is also the title, and keeps every mark', async () => {
    const find = 'find files | head -100'
    const long = `grep -rn ${'needle '.repeat(60)}`
    const title = `${long.slice(0, 190)}…`
    const tool = (name: string, input: string, status = 'in_progress') => ({
      type: 'tool',
      tool: { id: 't', name, input, status, ...(status === 'failed' ? { output: 'no such file' } : {}) },
    })
    const permission = (name: string, input: string, status = 'asked') => ({
      type: 'permission',
      permission: { id: 'p', tool: name, input, status },
    })
    expect(
      await transcriptOf([
        tool(find, find),
        permission(find, find),
        permission(find, '', 'allowed'),
        tool(find, find, 'failed'),
        tool(title, long),
        permission(title, long),
        tool('Bash', 'ls'),
        permission('Bash', 'ls'),
        tool('list', ''),
      ]),
    ).toBe(
      [
        `▸ ${find}`,
        `? OpenCode asks to use ${find}`,
        '  ✓ allowed',
        `  ✗ ${find}: no such file`,
        `▸ ${long.slice(0, 300)}`,
        `? OpenCode asks to use ${long.slice(0, 300)}`,
        '▸ Bash ls',
        '? OpenCode asks to use Bash: ls',
        '▸ list',
        '',
      ].join('\n'),
    )
  })
})
