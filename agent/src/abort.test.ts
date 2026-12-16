import { mkdtempSync, rmSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { BACKGROUND_CONTEXT } from '@earendil-works/chord/context'
import { createModels } from '@earendil-works/pi-ai/models'
import { fauxAssistantMessage, fauxProvider, fauxText, fauxToolCall } from '@earendil-works/pi-ai/providers/faux'
import {
  type ConversationId,
  createRegistry,
  defineExtension,
  defineTool,
  Harness,
  type SubmissionId,
} from '@earendil-works/pi-durable'
import { num, obj } from '@earendil-works/pi-schema'
import { afterEach, beforeEach, describe, expect, it } from 'vitest'
import { abortSubmission } from './abort.js'
import { openHarnessStorage } from './storage.js'

const context = BACKGROUND_CONTEXT

describe('aborting one submission', () => {
  let dir: string
  beforeEach(() => {
    dir = mkdtempSync(join(tmpdir(), 'taskto-abort-'))
  })
  afterEach(() => rmSync(dir, { recursive: true, force: true }))

  const setUp = async (holds: number) => {
    let release: () => void = () => {}
    const gate = new Promise<void>((resolve) => {
      release = resolve
    })
    let started: () => void = () => {}
    let running = new Promise<void>((resolve) => {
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
          execute: async (_args, _api, ctx) => {
            started()
            await Promise.race([
              gate,
              new Promise<void>((resolve) => ctx.abortSignal?.addEventListener('abort', () => resolve())),
            ])
            return { output: [{ type: 'text', text: 'held' }] }
          },
        }),
      ],
    })
    const api = fauxProvider({ provider: 'api', models: [{ id: 'big' }] })
    const responses: Parameters<typeof api.setResponses>[0] = [fauxAssistantMessage(fauxText('first reply'))]
    for (let i = 0; i < holds; i++) {
      responses.push(fauxAssistantMessage(fauxToolCall('hold', { n: i }), { stopReason: 'toolUse' }))
      responses.push(fauxAssistantMessage(fauxText(`held ${i}`)))
    }
    api.setResponses(responses as never)
    const models = createModels()
    models.setProvider(api.provider)
    const registry = createRegistry()
    registry.install(hold)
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
    return {
      harness,
      conv,
      release,
      armed: () => running,
      rearm: () => {
        running = new Promise<void>((resolve) => {
          started = resolve
        })
      },
    }
  }

  it('leaves a newer turn running when the submission it names has already finished', async () => {
    const { harness, conv, release, armed } = await setUp(1)
    try {
      const first = await conv.submit({ type: 'input', content: 'first' }, context)
      await first.wait(context)
      const second = await conv.submit({ type: 'input', content: 'second' }, context)
      await armed()
      expect(await abortSubmission(harness, conv.id, { submission: first.id }, context)).toBe('settled')
      expect((await second.status(context)).status).toBe('placed')
      release()
      const settled = await second.wait(context)
      expect(settled.status).toBe('done')
    } finally {
      release()
      await harness.close(context)
    }
  })

  it('stops the run that holds the submission it names', async () => {
    const { harness, conv, release, armed } = await setUp(1)
    try {
      const first = await conv.submit({ type: 'input', content: 'first' }, context)
      await first.wait(context)
      const second = await conv.submit({ type: 'input', content: 'second' }, context)
      await armed()
      expect(await abortSubmission(harness, conv.id, { submission: second.id }, context)).toBe('aborted')
      const settled = await second.wait(context)
      expect(settled.status).toBe('unanswered')
      expect(await abortSubmission(harness, conv.id, { submission: second.id }, context)).toBe('settled')
    } finally {
      release()
      await harness.close(context)
    }
  })

  it('finds the submission a request id admitted, and stops only that one', async () => {
    const { harness, conv, release, armed } = await setUp(1)
    try {
      const first = await conv.submit({ type: 'input', content: 'first', requestId: 'origin:a' }, context)
      await first.wait(context)
      const second = await conv.submit({ type: 'input', content: 'second', requestId: 'origin:b' }, context)
      await armed()
      expect(await abortSubmission(harness, conv.id, { requestId: 'origin:a' }, context)).toBe('settled')
      expect(await abortSubmission(harness, conv.id, { requestId: 'origin:none' }, context)).toBe('not_found')
      expect(await abortSubmission(harness, conv.id, { requestId: 'origin:b' }, context)).toBe('aborted')
      expect((await second.wait(context)).status).toBe('unanswered')
    } finally {
      release()
      await harness.close(context)
    }
  })

  it('refuses a submission of another conversation and an unknown one', async () => {
    const { harness, conv } = await setUp(0)
    try {
      const other = await harness.createConversation(
        { ownership: { kind: 'ownerless' }, agent: { model: { provider: 'api', modelId: 'big' } } },
        context,
      )
      const first = await conv.submit({ type: 'input', content: 'first' }, context)
      await first.wait(context)
      expect(await abortSubmission(harness, other.id as ConversationId, { submission: first.id }, context)).toBe(
        'not_found',
      )
      expect(await abortSubmission(harness, conv.id, { submission: 999999 as SubmissionId }, context)).toBe('not_found')
    } finally {
      await harness.close(context)
    }
  })
})
