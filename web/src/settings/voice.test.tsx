// @vitest-environment jsdom
import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { afterEach, expect, test, vi } from 'vitest'
import { fakeFetch } from '../test/fakes'
import { VoiceTab } from './VoiceTab'

afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
})
test('saves hosted voice settings and clears the key', async () => {
  const status = {
    engine: '',
    settings: {
      engine: 'off',
      api: { base_url: 'https://example.com/v1', model: 'tts', voice: 'alloy', api_key: 'not set' },
    },
  }
  const calls = fakeFetch({
    'GET /api/workspaces/1/speech': { body: status },
    'PATCH /api/workspaces/1/speech': { body: status },
  })
  render(<VoiceTab workspace={1} />)
  fireEvent.change(await screen.findByLabelText('Engine'), { target: { value: 'api' } })
  fireEvent.change(screen.getByLabelText('Voice'), { target: { value: 'nova' } })
  fireEvent.change(screen.getByLabelText('API key'), { target: { value: 'secret' } })
  fireEvent.click(screen.getByRole('button', { name: 'Save' }))
  await waitFor(() =>
    expect(calls.find((c) => c.method === 'PATCH')?.body).toEqual({
      engine: 'api',
      api: { voice: 'nova', api_key: 'secret' },
    }),
  )
})

test('the saved response is the baseline for reverting a model change', async () => {
  const status = {
    engine: 'api',
    settings: {
      engine: 'api',
      api: { base_url: 'https://example.com/v1', model: 'first', voice: 'alloy', api_key: 'set' },
    },
  }
  let loads = 0
  const calls = fakeFetch({
    'GET /api/workspaces/1/speech': () => (++loads === 1 ? { body: status } : { status: 500 }),
    'PATCH /api/workspaces/1/speech': ({ body }) => {
      const change = body as { api?: { model?: string } }
      if (change.api?.model) status.settings.api.model = change.api.model
      return { body: status }
    },
  })
  render(<VoiceTab workspace={1} />)
  const model = await screen.findByLabelText('Model')
  const save = screen.getByRole<HTMLButtonElement>('button', { name: 'Save' })
  fireEvent.change(model, { target: { value: 'second' } })
  fireEvent.click(save)
  await waitFor(() => expect(status.settings.api.model).toBe('second'))
  await waitFor(() => expect(save.disabled).toBe(false))
  fireEvent.change(model, { target: { value: 'first' } })
  fireEvent.click(save)
  await waitFor(() => expect(status.settings.api.model).toBe('first'))
  expect(calls.filter((call) => call.method === 'PATCH').map((call) => call.body)).toEqual([
    { api: { model: 'second' } },
    { api: { model: 'first' } },
  ])
  expect(loads).toBe(1)
})

test('a provider-only edit keeps another administrator’s newer engine decision', async () => {
  const settings = {
    engine: 'api',
    api: { base_url: 'https://example.com/v1', model: 'first', voice: 'alloy', api_key: 'set' },
  }
  const calls = fakeFetch({
    'GET /api/workspaces/1/speech': { body: { engine: 'api', settings } },
    'PATCH /api/workspaces/1/speech': {
      body: { engine: '', settings: { ...settings, engine: 'off', api: { ...settings.api, model: 'second' } } },
    },
  })
  render(<VoiceTab workspace={1} />)
  fireEvent.change(await screen.findByLabelText('Model'), { target: { value: 'second' } })
  fireEvent.click(screen.getByRole('button', { name: 'Save' }))
  await waitFor(() => expect(screen.getByLabelText<HTMLSelectElement>('Engine').value).toBe('off'))
  expect(calls.find((call) => call.method === 'PATCH')?.body).toEqual({ api: { model: 'second' } })
})

test('hosted fields the admin changed and then hid are not sent with another engine', async () => {
  const status = {
    engine: '',
    local_enabled: true,
    local_size_bytes: 0,
    settings: {
      engine: 'off',
      api: { base_url: 'https://example.com/v1', model: 'tts', voice: 'alloy', api_key: 'not set' },
    },
  }
  const calls = fakeFetch({
    'GET /api/workspaces/1/speech': { body: status },
    'PATCH /api/workspaces/1/speech': { body: status },
  })
  render(<VoiceTab workspace={1} />)
  const engine = await screen.findByLabelText('Engine')
  fireEvent.change(engine, { target: { value: 'api' } })
  fireEvent.change(screen.getByLabelText('Model'), { target: { value: '' } })
  fireEvent.change(screen.getByLabelText('API key'), { target: { value: 'fake-voice-key' } })
  fireEvent.change(engine, { target: { value: 'local' } })
  fireEvent.click(screen.getByRole('button', { name: 'Save' }))
  await waitFor(() => expect(calls.find((c) => c.method === 'PATCH')?.body).toEqual({ engine: 'local' }))
})

test('a local voice that can’t run here is not selectable, and says why', async () => {
  const status = {
    engine: '',
    local_enabled: true,
    local_size_bytes: 0,
    local: {
      state: 'unavailable',
      error: 'no build',
      error_code: 'speech_local_no_build',
      error_params: { platform: 'plan9/mips' },
    },
    settings: {
      engine: 'off',
      api: { base_url: 'https://example.com/v1', model: 'tts', voice: 'alloy', api_key: 'not set' },
    },
  }
  fakeFetch({ 'GET /api/workspaces/1/speech': { body: status } })
  render(<VoiceTab workspace={1} />)
  const engine = (await screen.findByLabelText('Engine')) as HTMLSelectElement
  const local = [...engine.options].find((o) => o.value === 'local')
  expect(local?.disabled).toBe(true)
  expect(screen.getByText(/plan9\/mips/)).toBeTruthy()
})

test('the download size stays beside the progress while the voice downloads', async () => {
  const status = {
    engine: 'local',
    reason: 'downloading',
    reason_code: 'speech_local_downloading',
    reason_params: { percent: 40 },
    local_enabled: true,
    local_size_bytes: 300000000,
    local: { state: 'downloading', progress: 0.4 },
    settings: {
      engine: 'local',
      api: { base_url: 'https://example.com/v1', model: 'tts', voice: 'alloy', api_key: 'not set' },
    },
  }
  fakeFetch({ 'GET /api/workspaces/1/speech': { body: status } })
  render(<VoiceTab workspace={1} />)
  expect(await screen.findByText(/needs to download \(/)).toBeTruthy()
})
