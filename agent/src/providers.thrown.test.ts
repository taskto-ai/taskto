import type { AssistantMessage } from '@earendil-works/pi-ai'
import { createModels } from '@earendil-works/pi-ai/models'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { installProviders, parseConfig } from './providers.js'

const thrown = vi.hoisted(() => ({ message: '' }))

vi.mock('@earendil-works/pi-ai/api/openai-completions.lazy', () => {
  const broken = () => ({
    [Symbol.asyncIterator]: () => ({
      next: () => Promise.reject(new Error(thrown.message)),
    }),
  })
  return { openAICompletionsApi: () => ({ stream: broken, streamSimple: broken }) }
})

describe('a provider stream that throws', () => {
  afterEach(() => {
    vi.restoreAllMocks()
  })

  const ask = async (message: string) => {
    thrown.message = message
    vi.spyOn(console, 'error').mockImplementation(() => undefined)
    const models = createModels()
    installProviders(
      models,
      parseConfig({
        providers: [
          { id: 'broken', kind: 'openai-compatible', baseUrl: 'http://127.0.0.1:1/v1', models: [{ id: 'm' }] },
        ],
      }),
    )
    const model = models.getModel('broken', 'm')
    if (!model) throw new Error('no model')
    return (await models.completeSimple(model, {
      messages: [{ role: 'user', content: 'hi', timestamp: Date.now() }],
    })) as AssistantMessage & { failureReason?: string }
  }

  it('is stored as an error with no address, URL or host in its text', async () => {
    const reply = await ask('socket to http://10.4.5.6:9000/v1 and db.corp.internal and ollama:9 closed, status:429')
    expect(reply.stopReason).toBe('error')
    expect(reply.errorMessage).toContain('provider stream failed:')
    expect(reply.errorMessage).not.toContain('status:429')
    for (const leaked of ['10.4.5.6', 'http://', 'corp.internal', 'ollama']) {
      expect(reply.errorMessage).not.toContain(leaked)
    }
  })

  it('carries the reason worked out from the raw text', async () => {
    const reply = await ask('socket to ollama:9 closed, HTTP_STATUS:429')
    expect(reply.failureReason).toBe('limit')
    expect((await ask('socket to ollama:9 closed')).failureReason).toBe('unavailable')
    expect((await ask('the stream broke')).failureReason).toBeUndefined()
  })
})
