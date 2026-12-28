import { mkdtempSync, rmSync } from 'node:fs'
import { createServer, type IncomingMessage, type Server, type ServerResponse } from 'node:http'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { AgentDoc, LiveDoc } from '@earendil-works/pi-durable'
import { afterAll, afterEach, beforeAll, beforeEach, describe, expect, it } from 'vitest'
import { serverToolNamesOfClasses, ToolAccess, type ToolSpec, tasktoTools, validCapability } from './taskto-tools.js'
import definitions from './taskto-tools.json' with { type: 'json' }
import { testHooks } from './test-hooks.js'

const specs = definitions as ToolSpec[]

function toolsOf(socket: string, options?: { browser?: boolean }) {
  const { tools } = tasktoTools(socket, options)
  if (!tools) throw new Error('the extension has no tools')
  return tools
}

function names(options?: { browser?: boolean }) {
  return toolsOf('/unused.sock', options).map((tool) => tool.name)
}

describe('validCapability', () => {
  it.each(['a', 'tt_abc123-._~', '!~', 'x'.repeat(256)])('accepts %j', (value) => {
    expect(validCapability(value)).toBe(true)
  })

  it.each(['', 'x'.repeat(257), 'has space', 'tab\t', 'new\nline', 'é', '\u0000', undefined, null, 7, {}])(
    'refuses %j',
    (value) => {
      expect(validCapability(value)).toBe(false)
    },
  )
})

describe('the server tools file', () => {
  it('has a unique name, a description and an object schema for every tool', () => {
    expect(specs.length).toBeGreaterThan(0)
    expect(new Set(specs.map((s) => s.name)).size).toBe(specs.length)
    for (const spec of specs) {
      expect(spec.name, 'name').toMatch(/^[a-z][a-z0-9_]*$/)
      expect(typeof spec.description, spec.name).toBe('string')
      expect(spec.description.trim(), spec.name).not.toBe('')
      expect(typeof spec.read_only, spec.name).toBe('boolean')
      expect(['read', 'write', 'destructive', 'external', 'browser', 'computer'], spec.name).toContain(spec.class)
      expect(spec.input_schema.type, spec.name).toBe('object')
    }
  })

  it('keeps the agent browser tools conversation-only', () => {
    const browser = specs.filter((s) => s.name.startsWith('browser_'))
    expect(browser.length).toBeGreaterThan(0)
    for (const spec of browser) expect(spec.conversation_only, spec.name).toBe(true)
  })
})

describe('tool selection', () => {
  it('never offers the built-in agent a tool that is only for a computer, where the owner is asked', () => {
    const computerOnly = specs.filter((s) => s.computer_only).map((s) => s.name)
    expect(computerOnly).toContain('write_computer_file')
    for (const options of [undefined, {}, { browser: false }, { browser: true }]) {
      for (const name of computerOnly) expect(names(options), name).not.toContain(name)
    }
  })

  afterEach(() => {
    testHooks.extraToolSpecs = []
  })

  it('offers conversation tools that do not need the browser while it is off', () => {
    const expected = specs.filter((s) => !s.computer_only && (!s.conversation_only || s.no_mcp)).map((s) => s.name)
    expect(names()).toEqual(expected)
    expect(names({})).toEqual(expected)
    expect(names({ browser: false })).toEqual(expected)
    expect(names().some((n) => n.startsWith('browser_'))).toBe(false)
  })

  it("offers all of them, in the server's order, with the browser on", () => {
    expect(names({ browser: true })).toEqual(specs.filter((s) => !s.computer_only).map((s) => s.name))
  })

  it('names the extension, and its test hooks are off by default', () => {
    expect(tasktoTools('/unused.sock').name).toBe('taskto-tools')
    expect(testHooks.extraToolSpecs).toEqual([])
    expect(testHooks.spikeTools).toBe(false)
  })

  it("filters the integration tests' fixture tools by the same flag, after the server's", () => {
    const schema = { type: 'object', properties: {}, additionalProperties: false } as ToolSpec['input_schema']
    testHooks.extraToolSpecs = [
      {
        name: 'fixture_flagged',
        description: 'A fixture',
        read_only: true,
        class: 'read',
        conversation_only: true,
        input_schema: schema,
      },
      { name: 'browser_unflagged', description: 'A fixture', read_only: true, class: 'read', input_schema: schema },
    ]
    const off = names({ browser: false })
    expect(off.slice(-1)).toEqual(['browser_unflagged'])
    expect(off).not.toContain('fixture_flagged')
    const on = names({ browser: true })
    expect(on.slice(-2)).toEqual(['fixture_flagged', 'browser_unflagged'])
  })

  it('replays only the reads after a crash', () => {
    const byName = new Map(toolsOf('/unused.sock', { browser: true }).map((t) => [t.name, t.replay]))
    for (const spec of specs.filter((s) => !s.computer_only))
      expect(byName.get(spec.name), spec.name).toBe(spec.read_only ? 'safe' : 'unsafe')
    expect(specs.some((s) => s.read_only)).toBe(true)
    expect(specs.some((s) => !s.read_only)).toBe(true)
  })
})

describe('a tool call', () => {
  let dir: string
  let server: Server
  let socket: string
  let handler: (req: IncomingMessage, res: ServerResponse, body: string) => void
  const seen: { path?: string; auth?: string; body?: string; inputs?: string; computer?: string }[] = []
  let runInputs: number[] | undefined
  let provider = 'ws1-main'

  beforeAll(async () => {
    dir = mkdtempSync(join(tmpdir(), 'tt-agent-'))
    socket = join(dir, 't.sock')
    server = createServer((req, res) => {
      const chunks: Buffer[] = []
      req.on('data', (c: Buffer) => chunks.push(c))
      req.on('end', () => {
        const body = Buffer.concat(chunks).toString('utf8')
        seen.push({
          path: req.url,
          auth: req.headers.authorization,
          body,
          inputs: req.headers['x-taskto-run-inputs'] as string | undefined,
          computer: req.headers['x-taskto-provider'] as string | undefined,
        })
        handler(req, res, body)
      })
    })
    await new Promise<void>((resolve) => server.listen(socket, resolve))
  })

  afterAll(async () => {
    server.closeAllConnections()
    await new Promise((resolve) => server.close(resolve))
    rmSync(dir, { recursive: true, force: true })
  })

  afterEach(() => {
    seen.length = 0
    runInputs = undefined
    provider = 'ws1-main'
  })

  async function run(name: string, args: unknown, capability: string, abort?: AbortSignal) {
    const tool = toolsOf(socket, { browser: true }).find((t) => t.name === name)
    if (!tool) throw new Error(`no tool ${name}`)
    const api = {
      conversationId: 7,
      snapshot: async (doc: unknown) => {
        if (doc === LiveDoc) return runInputs === undefined ? {} : { run: { inputs: runInputs } }
        if (doc === AgentDoc) return { model: { provider, modelId: 'm' } }
        expect(doc).toBe(ToolAccess)
        return { capability }
      },
    }
    return (await tool.execute(args as never, api as never, { abortSignal: abort } as never)) as {
      output: { type: string; text: string }[]
      isError?: boolean
    }
  }

  it("posts the arguments to the tool's route with the conversation's capability, and returns the body", async () => {
    handler = (_req, res) => {
      res.writeHead(200, { 'Content-Type': 'application/json' }).end('{"spaces":[]}')
    }
    const result = await run('list_spaces', {}, 'cap-123')
    expect(result.output).toEqual([{ type: 'text', text: '{"spaces":[]}' }])
    expect(result.isError).toBeUndefined()
    expect(seen).toEqual([{ path: '/tools/list_spaces', auth: 'Bearer cap-123', body: '{}' }])
  })

  it('names the submissions of the run that made the call, and none when there is no run', async () => {
    handler = (_req, res) => {
      res.writeHead(200, { 'Content-Type': 'application/json' }).end('{}')
    }
    runInputs = [41, 42]
    await run('open_conversation', {}, 'cap-123')
    await run('list_spaces', {}, 'cap-123')
    runInputs = undefined
    await run('list_spaces', {}, 'cap-123')
    expect(seen.map((s) => s.inputs)).toEqual(['41,42', '41,42', undefined])
  })

  it('says when the conversation’s model is on a person’s own computer, and only then', async () => {
    handler = (_req, res) => {
      res.writeHead(200, { 'Content-Type': 'application/json' }).end('{}')
    }
    await run('list_spaces', {}, 'cap-123')
    provider = 'u7-_computer3'
    await run('list_spaces', {}, 'cap-123')
    expect(seen.map((s) => s.computer)).toEqual([undefined, 'u7-_computer3'])
  })

  it('returns an image the server sends as an image part, with its details as text', async () => {
    const data = Buffer.from('\x89PNG\r\n\x1a\n', 'latin1').toString('base64')
    handler = (_req, res) => {
      res
        .writeHead(200, { 'Content-Type': 'application/vnd.taskto.image+json' })
        .end(JSON.stringify({ meta: { path: 'a.png', size: 8 }, image: { mime: 'image/png', data } }))
    }
    const result = await run('read_doc', { space_id: 1, path: 'a.png' }, 'cap-123')
    expect(result.isError).toBeUndefined()
    expect(result.output).toEqual([
      { type: 'text', text: '{"path":"a.png","size":8}' },
      { type: 'image', data, mimeType: 'image/png' },
    ])
  })

  it('takes an image reply of several MiB but still refuses a long text reply', async () => {
    const data = Buffer.alloc(4 << 20, 1).toString('base64')
    handler = (_req, res) => {
      res
        .writeHead(200, { 'Content-Type': 'application/vnd.taskto.image+json' })
        .end(JSON.stringify({ meta: {}, image: { mime: 'image/jpeg', data } }))
    }
    const image = await run('read_doc', { space_id: 1, path: 'a.jpg' }, 'cap-123')
    expect(image.output[1]).toMatchObject({ type: 'image', mimeType: 'image/jpeg' })
    handler = (_req, res) => {
      res.writeHead(200, { 'Content-Type': 'application/json' }).end(`"${'x'.repeat(200 << 10)}"`)
    }
    const text = await run('read_doc', { space_id: 1, path: 'a.md' }, 'cap-123')
    expect(text.isError).toBe(true)
  })

  it('refuses an image reply of a type the models do not take', async () => {
    handler = (_req, res) => {
      res
        .writeHead(200, { 'Content-Type': 'application/vnd.taskto.image+json' })
        .end(JSON.stringify({ meta: {}, image: { mime: 'image/svg+xml', data: 'PHN2Zy8+' } }))
    }
    const result = await run('read_doc', { space_id: 1, path: 'a.png' }, 'cap-123')
    expect(result.isError).toBe(true)
    expect(result.output).toHaveLength(1)
  })

  it('tells the model to wait for the next message while the conversation has no capability', async () => {
    handler = () => {
      throw new Error('the server must not be called without a capability')
    }
    const result = await run('list_spaces', {}, '')
    expect(result.isError).toBe(true)
    expect(result.output[0]?.text).toContain('not available in this conversation yet')
    expect(seen).toEqual([])
  })

  it("returns the server's refusal as an error and nothing else it sent", async () => {
    handler = (_req, res) => {
      res
        .writeHead(403, { 'Content-Type': 'application/json' })
        .end('{"error":"no access","code":"forbidden","internal":"secret detail"}')
    }
    const result = await run('list_spaces', {}, 'cap-123')
    expect(result.isError).toBe(true)
    expect(result.output[0]?.text).toBe('error: no access')
  })

  it('names the status when the refusal is not JSON', async () => {
    handler = (_req, res) => {
      res.writeHead(502).end('<html>bad gateway</html>')
    }
    const result = await run('list_spaces', {}, 'cap-123')
    expect(result.isError).toBe(true)
    expect(result.output[0]?.text).toBe('error: the server answered 502')
  })

  it('says the server is unreachable instead of throwing', async () => {
    handler = (req) => {
      req.socket.destroy()
    }
    const result = await run('list_spaces', {}, 'cap-123')
    expect(result.isError).toBe(true)
    expect(result.output[0]?.text).toBe('the server is unreachable right now: try again shortly')
  })

  it('rejects when the call was aborted, rather than reporting an unreachable server', async () => {
    const controller = new AbortController()
    let arrived!: () => void
    const requestArrived = new Promise<void>((resolve) => {
      arrived = resolve
    })
    handler = () => {
      arrived()
    }
    const call = run('list_spaces', {}, 'cap-123', controller.signal)
    const rejection = expect(call).rejects.toMatchObject({ name: 'AbortError' })
    await requestArrived
    controller.abort()
    await rejection
  })
})

describe('a call that needs the owner', () => {
  const ID = `ta_${'ab'.repeat(16)}`
  const question = JSON.stringify({
    error: 'the owner must approve this call',
    code: 'agent_tool_approval',
    params: { id: ID, class: 'write' },
  })
  const args = { space_id: 3, path: 'a.md', content: 'x' }
  let dir: string
  let server: Server
  let socket: string
  let calls: { method?: string; url?: string; body: string; auth?: string }[]
  let answers: string[]
  let replies: string[]

  beforeAll(async () => {
    dir = mkdtempSync(join(tmpdir(), 'tt-approval-'))
    socket = join(dir, 't.sock')
    server = createServer((req, res) => {
      const chunks: Buffer[] = []
      req.on('data', (c: Buffer) => chunks.push(c))
      req.on('end', () => {
        calls.push({
          method: req.method,
          url: req.url,
          body: Buffer.concat(chunks).toString('utf8'),
          auth: req.headers.authorization,
        })
        if (req.method === 'GET') {
          const answer = answers.shift() ?? 'pending'
          if (answer === 'destroy') return req.socket.destroy()
          if (answer.startsWith('status:')) return res.writeHead(Number(answer.slice(7))).end('{"error":"no"}')
          return res.writeHead(200, { 'Content-Type': 'application/json' }).end(JSON.stringify({ state: answer }))
        }
        const reply = replies[Math.min(posts().length, replies.length) - 1] as string
        res
          .writeHead(reply === 'ran' ? 200 : 409, { 'Content-Type': 'application/json' })
          .end(reply === 'ran' ? '{"ok":true}' : reply)
      })
    })
    await new Promise<void>((resolve) => server.listen(socket, resolve))
  })

  afterAll(async () => {
    server.closeAllConnections()
    await new Promise((resolve) => server.close(resolve))
    rmSync(dir, { recursive: true, force: true })
  })

  beforeEach(() => {
    calls = []
    answers = []
    replies = [question]
    testHooks.approvalPollMs = 5
    testHooks.approvalLifeMs = undefined
  })

  afterEach(() => {
    testHooks.approvalPollMs = undefined
    testHooks.approvalLifeMs = undefined
  })

  const posts = () => calls.filter((c) => c.method === 'POST')
  const polls = () => calls.filter((c) => c.method === 'GET')

  async function run(signal?: AbortSignal) {
    const tool = toolsOf(socket).find((t) => t.name === 'write_doc')
    if (!tool) throw new Error('no write_doc')
    const api = {
      conversationId: 7,
      snapshot: async (doc: unknown) => (doc === LiveDoc ? {} : { capability: 'cap-7' }),
    }
    return (await tool.execute(args as never, api as never, { abortSignal: signal } as never)) as {
      output: { type: string; text: string }[]
      isError?: boolean
    }
  }

  it('repeats the identical call once, and only after the owner allowed it', async () => {
    answers = ['pending', 'pending', 'allowed']
    replies = [question, 'ran']
    const result = await run()
    expect(result).toEqual({ output: [{ type: 'text', text: '{"ok":true}' }] })
    expect(calls.map((c) => `${c.method} ${c.url}`)).toEqual([
      'POST /tools/write_doc',
      `GET /approvals/${ID}`,
      `GET /approvals/${ID}`,
      `GET /approvals/${ID}`,
      'POST /tools/write_doc',
    ])
    expect(posts()[1]).toEqual(posts()[0])
    expect(calls.every((c) => c.auth === 'Bearer cap-7')).toBe(true)
  })

  it('does not repeat the call while the answer is pending', async () => {
    testHooks.approvalLifeMs = 60
    const result = await run()
    expect(result.isError).toBe(true)
    expect(posts()).toHaveLength(1)
    expect(polls().length).toBeGreaterThan(1)
  })

  it("ends a wait that outlives the approval with the server's first refusal", async () => {
    testHooks.approvalLifeMs = 40
    const result = await run()
    expect(result).toEqual({
      output: [{ type: 'text', text: 'error: the owner must approve this call' }],
      isError: true,
    })
    expect(posts()).toHaveLength(1)
  })

  it('asks the server again after a Deny so the refusal is the server own, and runs nothing', async () => {
    answers = ['denied']
    const refused = JSON.stringify({ error: 'the owner did not approve', code: 'agent_tool_approval_refused' })
    replies = [question, refused]
    const result = await run()
    expect(result.isError).toBe(true)
    expect(result.output[0]?.text).toBe('error: the owner did not approve')
    expect(posts()).toHaveLength(2)
  })

  it.each([
    ['expired', 'expired'],
    ['gone', 'gone'],
    ['a state it does not know', 'sideways'],
    ['an approval the server does not know', 'status:404'],
  ])('ends the wait without repeating the call when the answer is %s', async (_name, answer) => {
    answers = [answer]
    const result = await run()
    expect(result.isError).toBe(true)
    expect(result.output[0]?.text).toBe('error: the owner must approve this call')
    expect(posts()).toHaveLength(1)
    expect(polls()).toHaveLength(1)
  })

  it('returns the poll own refusal when the server refuses the poll', async () => {
    answers = ['status:403']
    const result = await run()
    expect(result).toEqual({ output: [{ type: 'text', text: 'error: no' }], isError: true })
    expect(posts()).toHaveLength(1)
  })

  it('ends the wait with the first refusal when the server goes away, and never repeats the call', async () => {
    answers = ['pending', 'destroy']
    const result = await run()
    expect(result.isError).toBe(true)
    expect(result.output[0]?.text).toBe('error: the owner must approve this call')
    expect(posts()).toHaveLength(1)
  })

  it('does not wait again when the repeated call is asked about again', async () => {
    answers = ['allowed']
    const result = await run()
    expect(result.isError).toBe(true)
    expect(posts()).toHaveLength(2)
    expect(polls()).toHaveLength(1)
  })

  it('stops polling at once when the turn is stopped, and polls no more afterwards', async () => {
    testHooks.approvalPollMs = 20
    const controller = new AbortController()
    const outcome = expect(run(controller.signal)).rejects.toMatchObject({ name: 'AbortError' })
    while (polls().length < 2) await new Promise((resolve) => setTimeout(resolve, 5))
    controller.abort()
    await outcome
    const seenAtStop = calls.length
    await new Promise((resolve) => setTimeout(resolve, 120))
    expect(calls).toHaveLength(seenAtStop)
    expect(posts()).toHaveLength(1)
  })

  it('does not start waiting for a turn that is already stopped', async () => {
    const controller = new AbortController()
    controller.abort()
    await expect(run(controller.signal)).rejects.toBeDefined()
    expect(polls()).toHaveLength(0)
  })

  it.each([
    ['another coded 409', JSON.stringify({ error: 'busy', code: 'conversation_busy', params: { id: ID } })],
    [
      'the approval code with an id that is not one',
      JSON.stringify({ error: 'x', code: 'agent_tool_approval', params: { id: '../x' } }),
    ],
    ['the approval code with no id', JSON.stringify({ error: 'x', code: 'agent_tool_approval' })],
    ['a body that is not JSON', 'busy'],
  ])('passes %s through without waiting', async (_name, reply) => {
    replies = [reply]
    const result = await run()
    expect(result.isError).toBe(true)
    expect(polls()).toHaveLength(0)
    expect(posts()).toHaveLength(1)
  })

  it('leaves a refusal of another status alone, even with the approval code', async () => {
    const refusal = JSON.stringify({ error: 'no', code: 'agent_tool_approval', params: { id: ID } })
    const other = createServer((_req, res) => res.writeHead(403, { 'Content-Type': 'application/json' }).end(refusal))
    const path = join(dir, 'o.sock')
    await new Promise<void>((resolve) => other.listen(path, resolve))
    try {
      const tool = toolsOf(path).find((t) => t.name === 'write_doc')
      const api = {
        conversationId: 7,
        snapshot: async (doc: unknown) => (doc === LiveDoc ? {} : { capability: 'cap-7' }),
      }
      const result = (await tool?.execute(args as never, api as never, {} as never)) as { isError?: boolean }
      expect(result.isError).toBe(true)
      expect(polls()).toHaveLength(0)
    } finally {
      await new Promise((resolve) => other.close(resolve))
    }
  })

  it('keeps the tools that change something pinned to never being replayed', () => {
    const write = toolsOf(socket).find((t) => t.name === 'write_doc')
    expect(write?.replay).toBe('unsafe')
  })
})

describe('the tool names of a class', () => {
  it.each(['read', 'write', 'destructive', 'external', 'browser', 'computer'] as const)(
    'are those of %s in the file',
    (c) => {
      expect(serverToolNamesOfClasses([c])).toEqual(specs.filter((spec) => spec.class === c).map((spec) => spec.name))
    },
  )

  it('are empty for no class, and never name the CLI tool', () => {
    expect(serverToolNamesOfClasses([])).toEqual([])
    expect(serverToolNamesOfClasses(['read', 'write', 'destructive', 'external', 'browser', 'computer'])).not.toContain(
      'cli_turn',
    )
  })
})
