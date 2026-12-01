// @vitest-environment jsdom
import { act, cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { afterEach, expect, test, vi } from 'vitest'
import { fakeFetch } from '../test/fakes'
import { VoiceMode } from './VoiceMode'

const recorder = vi.hoisted(() => ({ cancelled: 0 }))
vi.mock('./recorder', async (original) => {
  const real = await original<typeof import('./recorder')>()
  return {
    ...real,
    startRecording: async () => ({
      seconds: () => 1,
      stop: () => new Int16Array([100, 200]),
      cancel: () => {
        recorder.cancelled++
      },
    }),
  }
})
const status = { engine: 'local', settings: { api: { base_url: '' } }, max_seconds: 120 }
const base = '/api/workspaces/1/conversations/7'
afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
})

function routes(transcribe: () => { body: unknown } | Promise<{ body: unknown }>) {
  return fakeFetch({
    'GET /api/workspaces/1/dictation': { body: status },
    'POST /api/workspaces/1/dictation/transcriptions': transcribe,
    [`POST ${base}/messages`]: { body: {} },
  })
}
async function record() {
  fireEvent.click(await screen.findByRole('button', { name: 'Record voice message' }))
  fireEvent.click(await screen.findByRole('button', { name: 'Finish recording' }))
}

test('requires a tap to send the displayed transcription', async () => {
  const calls = routes(() => ({ body: { text: 'Hello there' } }))
  render(<VoiceMode workspace={1} base={base} disabled={false} onSent={() => {}} />)
  await record()
  expect(await screen.findByText('Hello there')).toBeTruthy()
  expect(calls.filter((c) => c.path.endsWith('/messages'))).toHaveLength(0)
  fireEvent.click(screen.getByRole('button', { name: 'Send message' }))
  await waitFor(() => expect(calls.filter((c) => c.path.endsWith('/messages'))).toHaveLength(1))
  expect(calls.find((c) => c.path.endsWith('/messages'))?.body).toMatchObject({ content: 'Hello there' })
})

test('discard prevents sending and ignores a late transcription', async () => {
  let resolve!: (value: { body: unknown }) => void
  const calls = routes(
    () =>
      new Promise((r) => {
        resolve = r
      }),
  )
  render(<VoiceMode workspace={1} base={base} disabled={false} onSent={() => {}} />)
  await record()
  await waitFor(() => expect(calls.some((c) => c.path.endsWith('/transcriptions'))).toBe(true))
  fireEvent.click(screen.getByRole('button', { name: 'Discard' }))
  await act(async () => resolve({ body: { text: 'Too late' } }))
  expect(screen.queryByText('Too late')).toBeNull()
  expect(calls.some((c) => c.path.endsWith('/messages'))).toBe(false)
})

test('closing while the microphone starts cancels the late recording', async () => {
  recorder.cancelled = 0
  routes(() => ({ body: { text: 'Hello' } }))
  const view = render(<VoiceMode workspace={1} base={base} disabled={false} onSent={() => {}} />)
  const button = await screen.findByRole('button', { name: 'Record voice message' })
  await waitFor(() => expect((button as HTMLButtonElement).disabled).toBe(false))
  fireEvent.click(button)
  view.unmount()
  await waitFor(() => expect(recorder.cancelled).toBe(1))
})
