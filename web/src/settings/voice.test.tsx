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
