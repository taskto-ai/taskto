import { mkdtempSync, rmSync } from 'node:fs'
import { createServer, type Server } from 'node:http'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { LiveDoc } from '@earendil-works/pi-durable'
import { afterEach, describe, expect, it } from 'vitest'
import { cliTools } from './cli.js'
import { CliTurns } from './cli-outcome.js'
import { ContinuePin } from './continue.js'
import { ModelRevision } from './revision.js'
import { ToolAccess } from './taskto-tools.js'

type Posted = {
  account?: string
  inputs?: unknown
  model_revision?: unknown
  turn?: string
  unattended?: unknown
}

const dirs: string[] = []
const servers: Server[] = []

afterEach(() => {
  for (const s of servers.splice(0)) s.close()
  for (const d of dirs.splice(0)) rmSync(d, { recursive: true, force: true })
})

async function serve(answers: string[], posted: Posted[], waits: unknown[] = []): Promise<string> {
  const dir = mkdtempSync(join(tmpdir(), 'tt-clirev-'))
  dirs.push(dir)
  const socket = join(dir, 's.sock')
  const server = createServer((req, res) => {
    let body = ''
    req.on('data', (c) => {
      body += c
    })
    req.on('end', () => {
      res.writeHead(200, { 'Content-Type': 'application/x-ndjson' })
      if (req.url === '/cli/wait') {
        waits.push(JSON.parse(body))
        res.end(`${JSON.stringify({ state: 'connected' })}\n`)
        return
      }
      posted.push(JSON.parse(body) as Posted)
      res.end(`${JSON.stringify({ type: 'done', status: answers.shift() ?? 'ok', text: 'x' })}\n`)
    })
  })
  servers.push(server)
  await new Promise<void>((resolve) => server.listen(socket, resolve))
  return socket
}

type Call = { kind: string; token?: unknown }

const nameOf = (token: unknown) =>
  token === ModelRevision ? 'model-revision' : token === ToolAccess ? 'access' : 'other'

function fakeApi(
  revision: () => number,
  calls: Call[],
  memos = new Map<string, unknown>(),
  account?: string,
  pinned = false,
  unattended = false,
) {
  const snapshot = async (token: unknown) => {
    calls.push({ kind: 'snapshot', token: nameOf(token) })
    if (token === ModelRevision) return { n: revision(), ...(account ? { account } : {}) }
    if (token === ToolAccess) return { capability: 'cap' }
    if (token === ContinuePin && pinned) return { consumed: 1, submission: 5 }
    if (token === CliTurns && unattended) return { bySubmission: { 5: { outcome: 'failed', unattended } } }
    if (token === LiveDoc && pinned) return { run: { inputs: [5] } }
    return undefined
  }
  const memo = async (name: string, a?: unknown, b?: unknown) => {
    const candidate = b === undefined ? undefined : a
    if (!memos.has(name) && candidate !== undefined) memos.set(name, candidate)
    calls.push({ kind: `memo:${name}` })
    return memos.get(name)
  }
  const turns = { bySubmission: {} }
  const commit = async (write: (tx: { doc: () => Promise<typeof turns> }) => Promise<void>) =>
    write({ doc: async () => turns })
  return { conversationId: 1, snapshot, memo, commit, turns, output: () => {} }
}

async function run(socket: string, api: ReturnType<typeof fakeApi>) {
  const ext = cliTools(socket, async () => ({
    messages: [{ role: 'user', content: 'hi' }],
    entries: [],
    contributions: [],
  })) as unknown as { tools: { execute: (a: unknown, api: unknown, ctx: unknown) => Promise<unknown> }[] }
  return ext.tools[0]?.execute({ cli: 'claude', model: 'default' }, api, {})
}

describe('the cli_turn tool and the model revision', () => {
  it('reads the model revision before any other await and sends it with the turn', async () => {
    const posted: Posted[] = []
    const socket = await serve([], posted)
    const calls: Call[] = []
    let revision = 7
    const api = fakeApi(() => revision, calls)
    const first = api.snapshot
    api.snapshot = async (token) => {
      const r = await first(token)
      revision = 99
      return r
    }
    await run(socket, api)
    expect(calls[0]).toEqual({ kind: 'snapshot', token: 'model-revision' })
    expect(posted).toHaveLength(1)
    expect(posted[0]?.model_revision).toBe(7)
  })

  it('says which submissions the turn answers', async () => {
    const posted: Posted[] = []
    const socket = await serve([], posted)
    await run(
      socket,
      fakeApi(() => 7, [], new Map(), undefined, true),
    )
    expect(posted[0]?.inputs).toEqual([5])
  })

  it('keeps the revision it first read when the tool runs again', async () => {
    const posted: Posted[] = []
    const socket = await serve([], posted)
    const memos = new Map<string, unknown>()
    let revision = 7
    await run(
      socket,
      fakeApi(() => revision, [], memos),
    )
    revision = 12
    await run(
      socket,
      fakeApi(() => revision, [], memos),
    )
    expect(posted.map((p) => p.model_revision)).toEqual([7, 7])
  })

  it('replays the first account and revision together, including a legacy revision without an account', async () => {
    const posted: Posted[] = []
    const socket = await serve([], posted)
    const memos = new Map<string, unknown>()
    await run(
      socket,
      fakeApi(() => 7, [], memos, 'claude.1'),
    )
    await run(
      socket,
      fakeApi(() => 8, [], memos, 'claude-2.2'),
    )
    memos.set('model-revision-1', 5)
    await run(
      socket,
      fakeApi(() => 9, [], memos, 'claude-2.2'),
    )
    expect(posted.map((p) => [p.model_revision, p.account])).toEqual([
      [7, 'claude.1'],
      [7, 'claude.1'],
      [5, undefined],
    ])
  })

  it('reads the revision again for the turn that goes on after a sign-in, which the one before it may have raised', async () => {
    const posted: Posted[] = []
    const socket = await serve(['login_required', 'ok'], posted)
    let revision = 7
    const api = fakeApi(() => revision, [])
    const first = api.snapshot
    api.snapshot = async (token) => {
      const r = await first(token)
      if (token === ModelRevision) revision = 9
      return r
    }
    await run(socket, api)
    expect(posted.map((p) => p.model_revision)).toEqual([7, 9])
  })

  it('does not adopt the current revision for a call an earlier sidecar had already started', async () => {
    const posted: Posted[] = []
    const socket = await serve([], posted)
    const memos = new Map<string, unknown>([
      ['attempt-1', 1],
      ['turn-1', 'old-turn'],
    ])
    await run(
      socket,
      fakeApi(() => 12, [], memos),
    )
    expect(posted).toHaveLength(1)
    expect(posted[0]?.model_revision).toBe(-1)
  })

  it('stores the revision of a round before its turn, so a crash between them is not taken for an older call', async () => {
    const posted: Posted[] = []
    const socket = await serve([], posted)
    const calls: Call[] = []
    await run(
      socket,
      fakeApi(() => 7, calls),
    )
    const names = calls.map((c) => c.kind)
    expect(names.indexOf('memo:model-revision-1')).toBeLessThan(names.lastIndexOf('memo:turn-1'))
    expect(posted[0]?.model_revision).toBe(7)
  })

  it('keeps a continued turn that failed as a failure the person can continue again', async () => {
    const outcome = async (pinned: boolean) => {
      const socket = await serve(['failed'], [])
      return (await run(
        socket,
        fakeApi(() => 7, [], new Map(), 'claude.1', pinned),
      )) as {
        isError?: boolean
        details?: { limited?: boolean }
      }
    }
    expect(await outcome(true)).toMatchObject({ isError: true, details: { limited: true } })
    expect((await outcome(false)).details?.limited).toBeUndefined()
  })

  it('says which submissions the turn is for, so the server knows the work it may do', async () => {
    const posted: Posted[] = []
    const socket = await serve([], posted)
    await run(
      socket,
      fakeApi(() => 7, [], new Map(), 'claude.1', true),
    )
    expect(posted.map((p) => p.inputs)).toEqual([[5]])
  })

  it('says that nobody is there for a turn, and nothing for one a person sent', async () => {
    const posted: Posted[] = []
    const socket = await serve([], posted)
    for (const unattended of [true, false]) {
      await run(
        socket,
        fakeApi(() => 7, [], new Map(), 'claude.1', true, unattended),
      )
    }
    expect(posted.map((p) => p.unattended)).toEqual([true, undefined])
  })

  it('ends a turn nobody is there for at a missing sign-in, with no second round', async () => {
    const posted: Posted[] = []
    const waits: unknown[] = []
    const socket = await serve(['login_required', 'ok'], posted, waits)
    await run(
      socket,
      fakeApi(() => 7, [], new Map(), 'claude.1', true, true),
    )
    expect(posted).toHaveLength(1)
    expect(waits).toEqual([])
  })

  it('waits for the sign-in of the account the person selected, not the automatic one', async () => {
    const waits: unknown[] = []
    const socket = await serve(['login_required', 'ok'], [], waits)
    await run(
      socket,
      fakeApi(() => 7, [], new Map(), 'claude-2.2'),
    )
    expect(waits).toEqual([{ cli: 'claude', account: 'claude-2.2' }])
  })
})
