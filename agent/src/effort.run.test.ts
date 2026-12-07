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
import { EffortExtension, replyRuns, writeEffort } from './effort.js'
import { openHarnessStorage } from './storage.js'

const context = BACKGROUND_CONTEXT

describe('a level change made while a reply runs', () => {
  let dir: string
  beforeEach(() => {
    dir = mkdtempSync(join(tmpdir(), 'taskto-effort-run-'))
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
    const levels: (string | undefined)[] = []
    const api = fauxProvider({ provider: 'api', models: [{ id: 'big', reasoning: true }] })
    const record =
      (answer: () => ReturnType<typeof fauxAssistantMessage>) => (_c: unknown, options?: { reasoning?: string }) => {
        levels.push(options?.reasoning)
        return answer()
      }
    api.setResponses([
      record(() => fauxAssistantMessage(fauxToolCall('hold', { n: 1 }), { stopReason: 'toolUse' })),
      record(() => fauxAssistantMessage(fauxText('first reply'))),
      record(() => fauxAssistantMessage(fauxText('second reply'))),
    ] as never)
    const models = createModels()
    models.setProvider(api.provider)
    const registry = createRegistry()
    registry.install(hold)
    registry.install(EffortExtension)
    const harness = await Harness.open(
      await openHarnessStorage(join(dir, 'agent.db')),
      { models, registry, identity: { attribution: null } },
      context,
    )
    harness.resume()
    const created = await harness.createConversation(
      { ownership: { kind: 'ownerless' }, agent: { model: { provider: 'api', modelId: 'big' } } },
      context,
    )
    const conv = await harness.conversation(created.id as ConversationId, context)
    if (!conv) throw new Error('the conversation was not created')
    return { harness, conv, levels, release, running }
  }

  it('does not reach the running reply, and applies from the next one', async () => {
    const { harness, conv, levels, release, running } = await setUp()
    try {
      await conv.commit(async (tx) => {
        const replyRunning = await replyRuns(tx, conv.id)
        await conv.submit(tx, { type: 'input', content: 'first' })
        await writeEffort(tx, conv.id, 'high', replyRunning)
      }, context)
      await running
      await conv.commit(async (tx) => {
        const replyRunning = await replyRuns(tx, conv.id)
        await conv.submit(tx, { type: 'input', content: 'again', whenBusy: 'followUp' })
        await writeEffort(tx, conv.id, 'low', replyRunning)
      }, context)
      release()
      await conv.waitForIdle(context)
      expect(levels).toEqual(['high', 'high', 'low'])
      const level = await conv.commit(async (tx) => (await tx.doc(AgentDoc, conv.id)).thinkingLevel, context)
      expect(level).toBe('low')
    } finally {
      await harness.close(context)
    }
  })
})
