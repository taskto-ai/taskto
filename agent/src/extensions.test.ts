import { readdirSync, readFileSync } from 'node:fs'
import { dirname, join } from 'node:path'
import { fileURLToPath } from 'node:url'
import { defineTool } from '@earendil-works/pi-durable'
import { obj } from '@earendil-works/pi-schema'
import { describe, expect, it } from 'vitest'
import { CLI_TOOL } from './cli.js'
import { type ExtensionOptions, installExtensions } from './extensions.js'
import definitions from './taskto-tools.json' with { type: 'json' }
import { classedTool, isToolClass, toolClassOf } from './tool-class.js'

type Installed = Parameters<Parameters<typeof installExtensions>[0]['install']>[0]

function installed(options: Partial<ExtensionOptions> = {}) {
  const extensions: Installed[] = []
  installExtensions(
    {
      install: (extension) => {
        extensions.push(extension)
      },
    },
    {
      spikeTools: true,
      toolsSocket: '/unused.sock',
      browser: true,
      messagesOf: async () => ({ messages: [], entries: [], contributions: [] }),
      ...options,
    },
  )
  return extensions
}

function toolsOf(extensions: Installed[]) {
  return extensions.flatMap((extension) => (extension.tools ?? []).map((tool) => ({ extension: extension.name, tool })))
}

describe('the prompt the production registry builds', () => {
  it('tells the agent to draw in the reply, in an svg fence, and to show numbers in a taskto-view one', async () => {
    const reply = installed({ toolsSocket: undefined })
      .flatMap((e) => e.sections ?? [])
      .find((s) => s.key === 'reply')
    const told = reply?.render({} as never, {} as never)
    expect(told).toContain('`svg` code fence')
    expect(told).toContain('`taskto-view` code fence')
  })
})

describe('the day the production registry tells the agent', () => {
  it('is the day of the last message', async () => {
    const today = installed({ toolsSocket: undefined })
      .flatMap((e) => e.sections ?? [])
      .find((s) => s.key === 'today')
    const input = { conversationId: 1, read: { snapshot: async () => ({ date: '2027-01-01' }) } }
    expect(await today?.render(input as never, {} as never)).toContain('Friday, 2027-01-01')
  })
})

describe('the tools the production registry installs', () => {
  it.each([
    { spikeTools: true, browser: true },
    { spikeTools: false, browser: false },
    { spikeTools: false, browser: true },
  ])('each has a known class with %j', (options) => {
    const tools = toolsOf(installed(options))
    expect(tools.length).toBeGreaterThan(0)
    for (const { extension, tool } of tools) {
      expect(isToolClass(toolClassOf(tool)), `${extension}: ${tool.name} has no class`).toBe(true)
    }
  })

  it('gives the server tools the class of the shared file and the CLI tool the external class', () => {
    const byName = new Map(definitions.map((d) => [d.name, d.class]))
    const tools = toolsOf(installed({ spikeTools: false, browser: true }))
    for (const { tool } of tools) {
      const want = tool.name === CLI_TOOL ? 'external' : byName.get(tool.name)
      expect(toolClassOf(tool), tool.name).toBe(want)
    }
    expect(tools.map(({ tool }) => tool.name)).toContain(CLI_TOOL)
  })

  it('has no extension that defines a tool without a class', () => {
    const bare = defineTool({
      name: 'unclassed',
      description: 'A tool defined without a class',
      parameters: obj({}),
      replay: 'safe',
      execute: async () => ({ output: [] }),
    })
    expect(toolClassOf(bare)).toBeUndefined()
    const classed = classedTool('read')({
      name: 'classed',
      description: 'A tool defined with a class',
      parameters: obj({}),
      replay: 'safe',
      execute: async () => ({ output: [] }),
    })
    expect(toolClassOf(classed)).toBe('read')
  })

  it('refuses an unknown class', () => {
    expect(() => classedTool('everything' as never)).toThrow('unknown tool class')
  })

  it('defines no tool but through classedTool', () => {
    const dir = dirname(fileURLToPath(import.meta.url))
    const offenders = readdirSync(dir)
      .filter((name) => name.endsWith('.ts') && !name.endsWith('.test.ts') && name !== 'tool-class.ts')
      .filter((name) => /\bdefineTool\s*[(<]/.test(readFileSync(join(dir, name), 'utf8')))
    expect(offenders).toEqual([])
  })
})
