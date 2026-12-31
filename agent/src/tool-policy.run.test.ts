import { mkdtempSync, rmSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { BACKGROUND_CONTEXT } from '@earendil-works/chord/context'
import { createModels } from '@earendil-works/pi-ai/models'
import { fauxAssistantMessage, fauxProvider, fauxText, fauxToolCall } from '@earendil-works/pi-ai/providers/faux'
import {
  AgentDoc,
  type ConversationId,
  createRegistry,
  defineExtension,
  defineTool,
  Harness,
} from '@earendil-works/pi-durable'
import { num, obj } from '@earendil-works/pi-schema'
import { afterEach, beforeEach, describe, expect, it } from 'vitest'
import { replyRuns } from './effort.js'
import { openHarnessStorage } from './storage.js'
import { type ToolSpec, tasktoTools } from './taskto-tools.js'
import definitions from './taskto-tools.json' with { type: 'json' }
import { TOOL_CLASSES, type ToolClass } from './tool-class.js'
import {
  ToolPolicyExtension,
  validDeniedClasses,
  validOfferedTools,
  writeOfferedTools,
  writeToolPolicy,
} from './tool-policy.js'

const context = BACKGROUND_CONTEXT
const specs = definitions as ToolSpec[]

type Request = { messages: { role: string; toolsAdded?: { name: string }[]; toolsRemoved?: { name: string }[] }[] }

function offeredIn(request: Request): string[] {
  const tools = new Map<string, true>()
  for (const message of request.messages) {
    if (message.role !== 'system') continue
    for (const tool of message.toolsRemoved ?? []) tools.delete(tool.name)
    for (const tool of message.toolsAdded ?? []) tools.set(tool.name, true)
  }
  return [...tools.keys()]
}

const namesOf = (classes: readonly ToolClass[]) =>
  specs.filter((spec) => !spec.computer_only && classes.includes(spec.class)).map((spec) => spec.name)

describe('validDeniedClasses', () => {
  it.each([[[]], [['external']], [['external', 'browser']], [[...TOOL_CLASSES]]])('accepts %j', (value) => {
    expect(validDeniedClasses(value)).toBe(true)
  })

  it.each([
    [['everything']],
    [['external', 'external']],
    [['Read']],
    [[...TOOL_CLASSES, 'read']],
    ['external'],
    [[1]],
    [{}],
    [null],
    [undefined],
  ])('refuses %j', (value) => {
    expect(validDeniedClasses(value)).toBe(false)
  })
})

describe('validOfferedTools', () => {
  it.each([[[]], [['ask_question']], [['ask_question', 'read_doc']]])('accepts %j', (value) => {
    expect(validOfferedTools(value)).toBe(true)
  })

  it.each([
    [['ask_question', 'ask_question']],
    [['cli_turn']],
    [['not_a_tool']],
    ['ask_question'],
    [[1]],
    [{}],
    [null],
    [undefined],
  ])('refuses %j', (value) => {
    expect(validOfferedTools(value)).toBe(false)
  })
})

describe('the tool classes a policy denies', () => {
  let dir: string
  beforeEach(() => {
    dir = mkdtempSync(join(tmpdir(), 'taskto-tool-policy-'))
  })
  afterEach(() => rmSync(dir, { recursive: true, force: true }))

  const setUp = async () => {
    let release: () => void = () => {}
    const gate = new Promise<void>((resolve) => {
      release = resolve
    })
    let started: () => void = () => {}
    const running = new Promise<void>((resolve) => {
      started = resolve
    })
    const hold = defineExtension({
      name: 'test-hold',
      tools: [
        defineTool({
          name: 'hold',
          description: 'Wait until the test lets go',
          parameters: obj({ n: num() }),
          replay: 'safe',
          execute: async () => {
            started()
            await gate
            return { output: [{ type: 'text', text: 'held' }] }
          },
        }),
      ],
    })
    const offered: string[][] = []
    const api = fauxProvider({ provider: 'api', models: [{ id: 'big', reasoning: true }] })
    const record = (answer: () => ReturnType<typeof fauxAssistantMessage>) => (request: Request) => {
      offered.push(offeredIn(request))
      return answer()
    }
    const reply = (text: string) => record(() => fauxAssistantMessage(fauxText(text)))
    const models = createModels()
    models.setProvider(api.provider)
    const open = async () => {
      const registry = createRegistry()
      registry.install(hold)
      registry.install(tasktoTools('/unused.sock', { browser: true }))
      registry.install(ToolPolicyExtension)
      const harness = await Harness.open(
        await openHarnessStorage(join(dir, 'agent.db')),
        { models, registry, identity: { attribution: null } },
        context,
      )
      harness.resume()
      return harness
    }
    const harness = await open()
    const created = await harness.createConversation(
      { ownership: { kind: 'ownerless' }, agent: { model: { provider: 'api', modelId: 'big' } } },
      context,
    )
    const conversationOf = async (h: Awaited<ReturnType<typeof open>>) => {
      const conv = await h.conversation(created.id as ConversationId, context)
      if (!conv) throw new Error('the conversation was not created')
      return conv
    }
    const storedFilter = (conv: Awaited<ReturnType<typeof conversationOf>>) =>
      conv.commit(async (tx) => {
        const filter = (await tx.doc(AgentDoc, conv.id)).modelTools
        return filter === undefined ? undefined : JSON.parse(JSON.stringify(filter))
      }, context)
    const send = async (
      conv: Awaited<ReturnType<typeof conversationOf>>,
      denied: ToolClass[],
      content: string,
      whenBusy?: 'followUp',
      hide: string[] = [],
    ) =>
      conv.commit(async (tx) => {
        const replyRunning = await replyRuns(tx, conv.id)
        await conv.submit(tx, { type: 'input', content, ...(whenBusy ? { whenBusy } : {}) })
        await writeToolPolicy(tx, conv.id, denied, replyRunning, hide)
      }, context)
    const offer = async (
      conv: Awaited<ReturnType<typeof conversationOf>>,
      names: string[],
      content: string,
      whenBusy?: 'followUp',
    ) =>
      conv.commit(async (tx) => {
        const replyRunning = await replyRuns(tx, conv.id)
        await conv.submit(tx, { type: 'input', content, ...(whenBusy ? { whenBusy } : {}) })
        await writeOfferedTools(tx, conv.id, names, replyRunning)
      }, context)
    return { api, harness, offered, release, running, open, conversationOf, storedFilter, send, offer, reply }
  }

  it('are not offered to the model, and the other tools keep their order', async () => {
    const { api, harness, offered, reply, conversationOf, send } = await setUp()
    try {
      api.setResponses([reply('one'), reply('two')] as never)
      const conv = await conversationOf(harness)
      await send(conv, [], 'all tools')
      await conv.waitForIdle(context)
      await send(conv, ['external', 'browser'], 'fewer tools')
      await conv.waitForIdle(context)
      const [everything, fewer] = offered
      const denied = new Set(namesOf(['external', 'browser']))
      expect(denied.size).toBeGreaterThan(0)
      expect(everything).toEqual(expect.arrayContaining([...denied]))
      expect(fewer).toEqual(everything.filter((name) => !denied.has(name)))
      expect(fewer).toContain('list_spaces')
    } finally {
      await harness.close(context)
    }
  })

  it('leave every tool offered when the policy denies none', async () => {
    const { api, harness, offered, reply, conversationOf, storedFilter, send } = await setUp()
    try {
      api.setResponses([reply('one')] as never)
      const conv = await conversationOf(harness)
      await send(conv, [], 'all tools')
      await conv.waitForIdle(context)
      expect(offered[0]).toEqual(
        expect.arrayContaining(namesOf(['read', 'write', 'destructive', 'external', 'browser'])),
      )
      const stored = await storedFilter(conv)
      expect(stored).toBeUndefined()
    } finally {
      await harness.close(context)
    }
  })

  it('are joined by a tool the server hides by name, until it no longer does', async () => {
    const { api, harness, offered, release, running, reply, conversationOf, send } = await setUp()
    try {
      api.setResponses([
        (request: Request) => {
          offered.push(offeredIn(request))
          return fauxAssistantMessage(fauxToolCall('hold', { n: 1 }), { stopReason: 'toolUse' })
        },
        reply('first'),
        reply('second'),
        reply('third'),
      ] as never)
      const conv = await conversationOf(harness)
      await send(conv, [], 'first')
      await running
      await send(conv, ['browser'], 'again', 'followUp', ['propose_memory'])
      release()
      await conv.waitForIdle(context)
      await send(conv, [], 'last')
      await conv.waitForIdle(context)
      expect(offered[0]).toContain('propose_memory')
      expect(offered[2]).not.toContain('propose_memory')
      expect(offered[2]).not.toEqual(expect.arrayContaining(namesOf(['browser'])))
      expect(offered[3]).toContain('propose_memory')
    } finally {
      await harness.close(context)
    }
  })

  it('do not reach a running reply and apply from the next one', async () => {
    const { api, harness, offered, release, running, reply, conversationOf, send } = await setUp()
    try {
      api.setResponses([
        (request: Request) => {
          offered.push(offeredIn(request))
          return fauxAssistantMessage(fauxToolCall('hold', { n: 1 }), { stopReason: 'toolUse' })
        },
        reply('first reply'),
        reply('second reply'),
      ] as never)
      const conv = await conversationOf(harness)
      await send(conv, [], 'first')
      await running
      await send(conv, ['external'], 'again', 'followUp')
      release()
      await conv.waitForIdle(context)
      const external = namesOf(['external'])
      expect(offered).toHaveLength(3)
      expect(offered[0]).toEqual(expect.arrayContaining(external))
      expect(offered[1]).toEqual(expect.arrayContaining(external))
      for (const name of external) expect(offered[2]).not.toContain(name)
    } finally {
      await harness.close(context)
    }
  })

  it('are read again from the next message after a restart', async () => {
    const { api, harness, offered, open, reply, conversationOf, storedFilter, send } = await setUp()
    api.setResponses([reply('one'), reply('two')] as never)
    const conv = await conversationOf(harness)
    await send(conv, ['browser'], 'before')
    await conv.waitForIdle(context)
    await harness.close(context)
    const reopened = await open()
    try {
      const again = await conversationOf(reopened)
      const stored = await storedFilter(again)
      expect(stored).toEqual({ remove: namesOf(['browser']) })
      await send(again, [], 'after')
      await again.waitForIdle(context)
      expect(offered[0]).not.toEqual(expect.arrayContaining(namesOf(['browser'])))
      expect(offered[1]).toEqual(expect.arrayContaining(namesOf(['browser'])))
    } finally {
      await reopened.close(context)
    }
  })

  it('give way to a list of names, which offers exactly those and nothing for an empty one', async () => {
    const { api, harness, offered, reply, conversationOf, storedFilter, send, offer } = await setUp()
    try {
      api.setResponses([reply('one'), reply('two'), reply('three')] as never)
      const conv = await conversationOf(harness)
      await offer(conv, ['ask_question'], 'one tool')
      await conv.waitForIdle(context)
      await offer(conv, [], 'no tool')
      await conv.waitForIdle(context)
      expect(offered[0]).toEqual(['ask_question'])
      expect(offered[1]).toEqual([])
      await send(conv, [], 'the owner took over')
      await conv.waitForIdle(context)
      expect(await storedFilter(conv)).toBeUndefined()
      expect(offered[2]).toEqual(expect.arrayContaining(['hold', ...namesOf(['read', 'write', 'destructive'])]))
    } finally {
      await harness.close(context)
    }
  })

  it('refuse a call to a tool that is not in the list', async () => {
    const { api, harness, offered, reply, conversationOf, offer } = await setUp()
    try {
      let result = ''
      api.setResponses([
        () => fauxAssistantMessage(fauxToolCall('list_spaces', {}), { stopReason: 'toolUse' }),
        (request: Request) => {
          result = JSON.stringify(request.messages.at(-1))
          return reply('done')(request)
        },
      ] as never)
      const conv = await conversationOf(harness)
      await offer(conv, ['ask_question'], 'call another')
      await conv.waitForIdle(context)
      expect(offered).toEqual([['ask_question']])
      expect(result).toContain('list_spaces is not available')
    } finally {
      await harness.close(context)
    }
  })

  it.each(['names', 'classes'])(
    'and a list of names replace each other while a reply runs, the last one (%s) applying after it',
    async (last) => {
      const { api, harness, offered, release, running, reply, conversationOf, send, offer } = await setUp()
      try {
        api.setResponses([
          (request: Request) => {
            offered.push(offeredIn(request))
            return fauxAssistantMessage(fauxToolCall('hold', { n: 1 }), { stopReason: 'toolUse' })
          },
          reply('first reply'),
          reply('later reply'),
          reply('later reply'),
        ] as never)
        const conv = await conversationOf(harness)
        await send(conv, [], 'first')
        await running
        const steps = [
          () => send(conv, ['external'], 'denied', 'followUp'),
          () => offer(conv, ['ask_question'], 'named', 'followUp'),
        ]
        for (const step of last === 'names' ? steps : steps.reverse()) await step()
        release()
        await conv.waitForIdle(context)
        expect(offered[1]).toContain('list_spaces')
        if (last === 'names') {
          expect(offered.at(-1)).toEqual(['ask_question'])
        } else {
          expect(offered.at(-1)).toContain('list_spaces')
          for (const name of namesOf(['external'])) expect(offered.at(-1)).not.toContain(name)
        }
      } finally {
        await harness.close(context)
      }
    },
  )
})
