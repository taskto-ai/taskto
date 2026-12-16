import { mkdtempSync, rmSync } from 'node:fs'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { BACKGROUND_CONTEXT } from '@earendil-works/chord/context'
import { createModels } from '@earendil-works/pi-ai/models'
import { fauxAssistantMessage, fauxProvider, fauxText } from '@earendil-works/pi-ai/providers/faux'
import { createRegistry, Harness } from '@earendil-works/pi-durable'
import { expect, it } from 'vitest'
import { SpeakerExtension, speakerContent } from './speaker.js'
import { openHarnessStorage } from './storage.js'

it('addresses each shared input separately without rewriting the stored text', async () => {
  const dir = mkdtempSync(join(tmpdir(), 'taskto-speaker-'))
  const context = BACKGROUND_CONTEXT
  const api = fauxProvider({ provider: 'api', models: [{ id: 'chat' }] })
  const requests: unknown[][] = []
  function reply(c: { messages: { role: string; content: unknown }[] }) {
    requests.push(c.messages.filter((m) => m.role === 'user').map((m) => m.content))
    return fauxAssistantMessage(fauxText('ok'))
  }
  api.setResponses([reply, reply] as never)
  const models = createModels()
  models.setProvider(api.provider)
  const registry = createRegistry()
  registry.install(SpeakerExtension)
  const harness = await Harness.open(
    await openHarnessStorage(join(dir, 'agent.db')),
    { models, registry, identity: { attribution: null } },
    context,
  )
  harness.resume()
  try {
    const created = await harness.createConversation(
      { ownership: { kind: 'ownerless' }, agent: { model: { provider: 'api', modelId: 'chat' } } },
      context,
    )
    const conv = await harness.conversation(created.id, context)
    if (!conv) throw new Error('missing conversation')
    for (const name of ['Ana', 'Bo\n"']) {
      await conv.commit(async (tx) => {
        await conv.submit(tx, { type: 'input', content: speakerContent('hello', name), whenBusy: 'followUp' })
      }, context)
      await conv.waitForIdle(context)
    }
    expect(requests.at(-1)).toEqual([
      expect.stringContaining('"Ana"\n\nhello'),
      expect.stringContaining(JSON.stringify('Bo\n"') + '\n\nhello'),
    ])
    expect((await conv.context(context)).messages.filter((m) => m.role === 'user').map((m) => m.content)).toEqual([
      speakerContent('hello', 'Ana'),
      speakerContent('hello', 'Bo\n"'),
    ])
  } finally {
    await harness.close(context)
    rmSync(dir, { recursive: true, force: true })
  }
})
