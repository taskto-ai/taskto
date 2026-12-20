import { mkdtempSync, rmSync } from 'node:fs'
import { createServer, type IncomingMessage, type Server, type ServerResponse } from 'node:http'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { LiveDoc } from '@earendil-works/pi-durable'
import { afterAll, afterEach, beforeAll, describe, expect, it } from 'vitest'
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
  const seen: { path?: string; auth?: string; body?: string; inputs?: string }[] = []
  let runInputs: number[] | undefined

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
  })

  async function run(name: string, args: unknown, capability: string, abort?: AbortSignal) {
    const tool = toolsOf(socket, { browser: true }).find((t) => t.name === name)
    if (!tool) throw new Error(`no tool ${name}`)
    const api = {
      conversationId: 7,
      snapshot: async (doc: unknown) => {
        if (doc === LiveDoc) return runInputs === undefined ? {} : { run: { inputs: runInputs } }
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
