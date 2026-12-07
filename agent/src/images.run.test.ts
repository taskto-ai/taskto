import { mkdtempSync, rmSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { BACKGROUND_CONTEXT } from '@earendil-works/chord/context'
import { createModels } from '@earendil-works/pi-ai/models'
import { fauxAssistantMessage, fauxProvider, fauxText } from '@earendil-works/pi-ai/providers/faux'
import { type ConversationId, createRegistry, Harness } from '@earendil-works/pi-durable'
import { afterEach, beforeEach, describe, expect, it } from 'vitest'
import { parseImages, userContent } from './images.js'
import { openHarnessStorage } from './storage.js'

const context = BACKGROUND_CONTEXT
const PNG = Buffer.from([0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a, 9, 9])

describe('an attached image', () => {
  let dir: string
  beforeEach(() => {
    dir = mkdtempSync(join(tmpdir(), 'taskto-images-run-'))
  })
  afterEach(() => rmSync(dir, { recursive: true, force: true }))

  it('reaches the provider request as an image part next to the text', async () => {
    const requests: { role: string; content: unknown }[][] = []
    const api = fauxProvider({ provider: 'api', models: [{ id: 'vision', input: ['text', 'image'] }] })
    api.setResponses([
      (c: { messages: { role: string; content: unknown }[] }) => {
        requests.push(c.messages)
        return fauxAssistantMessage(fauxText('I see it'))
      },
    ] as never)
    const models = createModels()
    models.setProvider(api.provider)
    const registry = createRegistry()
    const harness = await Harness.open(
      await openHarnessStorage(join(dir, 'agent.db')),
      { models, registry, identity: { attribution: null } },
      context,
    )
    harness.resume()
    try {
      const created = await harness.createConversation(
        { ownership: { kind: 'ownerless' }, agent: { model: { provider: 'api', modelId: 'vision' } } },
        context,
      )
      const conv = await harness.conversation(created.id as ConversationId, context)
      if (!conv) throw new Error('the conversation was not created')
      const images = parseImages([{ mime: 'image/png', data: PNG.toString('base64') }])
      await conv.commit(async (tx) => {
        await conv.submit(tx, { type: 'input', content: userContent('what is this?', images) })
      }, context)
      await conv.waitForIdle(context)

      const user = requests[0]?.findLast((m) => m.role === 'user')
      expect(user?.content).toEqual([
        { type: 'text', text: 'what is this?' },
        { type: 'image', data: PNG.toString('base64'), mimeType: 'image/png' },
      ])
    } finally {
      await harness.close(context)
    }
  })
})
