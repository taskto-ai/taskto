import type { AssistantMessage } from '@earendil-works/pi-ai'
import { createModels } from '@earendil-works/pi-ai/models'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { installProviders, parseConfig } from './providers.js'

const upstream = vi.hoisted(() => ({ status: undefined as number | undefined, said: '', throws: false }))

vi.mock('@earendil-works/pi-ai/api/openai-completions.lazy', () => {
  const failing = (_model: unknown, _context: unknown, options?: { fetch?: typeof globalThis.fetch }) => ({
    async *[Symbol.asyncIterator]() {
      if (upstream.status !== undefined) await options?.fetch?.('http://upstream.invalid/v1', {})
      if (upstream.throws) throw new Error(upstream.said)
      yield {
        type: 'error',
        reason: 'error',
        error: { role: 'assistant', content: [], stopReason: 'error', errorMessage: upstream.said },
      }
    },
  })
  return { openAICompletionsApi: () => ({ stream: failing, streamSimple: failing }) }
})

describe('a provider reply that failed with an HTTP status', () => {
  afterEach(() => {
    vi.unstubAllGlobals()
    upstream.status = undefined
    upstream.throws = false
  })

  const ask = async (status: number | undefined, said: string) => {
    upstream.status = status
    upstream.said = said
    vi.stubGlobal(
      'fetch',
      vi.fn(async () => new Response('{}', { status: status ?? 200 })),
    )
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

  it.each([
    [401, 'dial tcp retry:429: connect: connection refused', 'sign_in'],
    [401, 'refused at https://ollama.example/v1/billing', 'sign_in'],
    [429, 'the upstream said no', 'limit'],
    [503, 'the upstream said no', 'unavailable'],
  ] as const)('takes the reason of the status the transport saw: %i, %j', async (status, said, reason) => {
    expect((await ask(status, said)).failureReason).toBe(reason)
  })

  it('takes the reason of the status the transport saw when the stream throws', async () => {
    upstream.throws = true
    vi.spyOn(console, 'error').mockImplementation(() => undefined)
    expect((await ask(401, 'dial tcp retry:429: refused billing')).failureReason).toBe('sign_in')
    expect((await ask(undefined, 'socket closed, HTTP_STATUS:429')).failureReason).toBe('limit')
  })

  it('reads the text when the transport saw no failing status', async () => {
    expect((await ask(undefined, 'dial tcp retry:429: refused billing')).failureReason).toBe('limit')
    expect((await ask(200, 'dial tcp retry:429: refused')).failureReason).toBeUndefined()
  })
})
