// @vitest-environment jsdom
import { act, cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { afterEach, expect, test, vi } from 'vitest'
import { resetSession } from '../session'
import { fakeFetch } from '../test/fakes'
import { VoiceMode } from './VoiceMode'

const player = vi.hoisted(() => ({ play: vi.fn(), cancel: vi.fn(), enabled: true }))
vi.mock('./Speech', () => ({ useSpeech: () => player }))

const recorder = vi.hoisted(() => ({ cancelled: 0, gate: undefined as Promise<void> | undefined }))
vi.mock('./recorder', async (original) => {
  const real = await original<typeof import('./recorder')>()
  return {
    ...real,
    startRecording: async () => {
      await recorder.gate
      return {
        seconds: () => 1,
        stop: () => new Int16Array([100, 200]),
        cancel: () => {
          recorder.cancelled++
        },
      }
    },
  }
})
const status = { engine: 'local', settings: { api: { base_url: '' } }, max_seconds: 120 }
const base = '/api/workspaces/1/conversations/7'
afterEach(() => {
  cleanup()
  recorder.gate = undefined
  player.play.mockReset()
  player.cancel.mockReset()
  player.enabled = true
  vi.useRealTimers()
  vi.unstubAllGlobals()
})

function routes(transcribe: () => { body: unknown } | Promise<{ body: unknown }>) {
  return fakeFetch({
    'GET /api/workspaces/1/dictation': { body: status },
    'POST /api/workspaces/1/dictation/transcriptions': transcribe,
    [`POST ${base}/messages`]: { body: { submission_id: 1 } },
    [`GET ${base}/submissions/1/reply`]: { body: { status: 'no_reply' } },
  })
}
async function startRecording() {
  const button = await screen.findByRole<HTMLButtonElement>('button', { name: 'Record voice message' })
  await waitFor(() => expect(button.disabled).toBe(false))
  fireEvent.click(button)
}

async function record() {
  await startRecording()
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
  await startRecording()
  view.unmount()
  await waitFor(() => expect(recorder.cancelled).toBe(1))
})

test('shows microphone acquisition before listening', async () => {
  let allow!: () => void
  recorder.gate = new Promise((resolve) => {
    allow = resolve
  })
  routes(() => ({ body: { text: 'Hello' } }))
  render(<VoiceMode workspace={1} base={base} disabled={false} onSent={() => {}} />)
  await startRecording()
  expect(screen.getByRole('status').textContent).toBe('Requesting microphone access…')
  expect(screen.queryByText('Listening…')).toBeNull()
  await act(async () => allow())
  expect(screen.getByRole('status').textContent).toBe('Listening…')
})

test('refreshes the displayed destination after a refusal without resending audio', async () => {
  const path = '/api/workspaces/1/dictation'
  let updated = false
  const calls = fakeFetch({
    [`GET ${path}`]: () => ({
      body: updated
        ? { ...status, engine: 'api', settings: { api: { base_url: 'https://voice.example/v1' } } }
        : status,
    }),
    [`POST ${path}/transcriptions`]: () => {
      updated = true
      return { status: 409, body: { code: 'dictation_destination_changed' } }
    },
  })
  render(<VoiceMode workspace={1} base={base} disabled={false} onSent={() => {}} />)
  await record()
  expect(await screen.findByText('Audio is sent to voice.example for transcription.')).toBeTruthy()
  expect(
    screen.getByText('The transcription destination changed. Review the destination and record again.'),
  ).toBeTruthy()
  const uploads = calls.filter((c) => c.path.endsWith('/transcriptions'))
  expect(uploads).toHaveLength(1)
  expect(uploads[0].body).toMatchObject({ expected_destination: { engine: 'local', base_url: '' } })
})

test('keeps a confirmed send in flight when the conversation becomes busy', async () => {
  let accept!: (reply: { body: unknown }) => void
  const onSent = vi.fn()
  const calls = fakeFetch({
    'GET /api/workspaces/1/dictation': { body: status },
    'POST /api/workspaces/1/dictation/transcriptions': { body: { text: 'Hello there' } },
    [`POST ${base}/messages`]: () =>
      new Promise((resolve) => {
        accept = resolve
      }),
  })
  const { rerender } = render(<VoiceMode workspace={1} base={base} disabled={false} onSent={onSent} />)
  await record()
  fireEvent.click(await screen.findByRole('button', { name: 'Send message' }))
  await waitFor(() => expect(calls.some((c) => c.path.endsWith('/messages'))).toBe(true))
  rerender(<VoiceMode workspace={1} base={base} disabled onSent={onSent} />)
  expect(screen.getByText('Sending…')).toBeTruthy()
  expect(calls.find((c) => c.path.endsWith('/messages'))?.signal?.aborted).toBe(false)
  await act(async () => accept({ body: {} }))
  expect(onSent).toHaveBeenCalledTimes(1)
})

test('only an explicit spoken confirmation sends the draft', async () => {
  const phrases = ['Hello there', 'send it later', 'EnViAr!']
  const calls = routes(() => ({ body: { text: phrases.shift() } }))
  render(<VoiceMode workspace={1} base={base} disabled={false} onSent={() => {}} />)
  await record()
  await screen.findByText('Hello there')
  fireEvent.click(screen.getByRole('button', { name: 'Add more' }))
  expect(await screen.findByText('Say “send” or “enviar” to submit. Other speech is added to the draft.')).toBeTruthy()
  fireEvent.click(await screen.findByRole('button', { name: 'Finish recording' }))
  await screen.findByText('Hello there send it later')
  expect(calls.filter((c) => c.path.endsWith('/messages'))).toHaveLength(0)
  fireEvent.click(screen.getByRole('button', { name: 'Add more' }))
  fireEvent.click(await screen.findByRole('button', { name: 'Finish recording' }))
  await waitFor(() => expect(calls.filter((c) => c.path.endsWith('/messages'))).toHaveLength(1))
  expect(calls.find((c) => c.path.endsWith('/messages'))?.body).toMatchObject({ content: 'Hello there send it later' })
  expect(calls.filter((c) => c.path.endsWith('/transcriptions'))).toHaveLength(3)
  for (const call of calls.filter((c) => c.path.endsWith('/transcriptions'))) {
    expect(call.body).toMatchObject({ expected_destination: { engine: 'local', base_url: '' } })
  }
})

test('retries a lost send response with the original text and request ID', async () => {
  const onSent = vi.fn()
  const accepted = new Map<string, string>()
  const calls = fakeFetch({
    'GET /api/workspaces/1/dictation': { body: status },
    'POST /api/workspaces/1/dictation/transcriptions': { body: { text: 'Original draft' } },
    [`POST ${base}/messages`]: (call) => {
      const { request_id, content } = call.body as { request_id: string; content: string }
      if (!accepted.has(request_id)) {
        accepted.set(request_id, content)
        throw new TypeError('Response lost')
      }
      return { body: { submission_id: 1 } }
    },
  })
  render(<VoiceMode workspace={1} base={base} disabled={false} onSent={onSent} />)
  await record()
  fireEvent.click(await screen.findByRole('button', { name: 'Send message' }))
  expect(await screen.findByText(/Can’t reach the server/)).toBeTruthy()
  expect(screen.getByText('Original draft')).toBeTruthy()
  expect(screen.queryByRole('button', { name: 'Add more' })).toBeNull()
  fireEvent.click(screen.getByRole('button', { name: 'Retry send' }))
  await waitFor(() => expect(onSent).toHaveBeenCalledTimes(1))
  const sent = calls.filter((c) => c.path.endsWith('/messages'))
  expect(sent).toHaveLength(2)
  expect(sent[1].body).toEqual(sent[0].body)
  expect([...accepted.values()]).toEqual(['Original draft'])
  expect(calls.filter((c) => c.path.endsWith('/transcriptions'))).toHaveLength(1)
})

test('plays the exact submitted reply and reopens the microphone after completion', async () => {
  let complete!: (result: string) => void
  player.play.mockReturnValue(
    new Promise((resolve) => {
      complete = resolve
    }),
  )
  let reads = 0
  let recordings = 0
  const calls = fakeFetch({
    'GET /api/workspaces/1/dictation': { body: status },
    'POST /api/workspaces/1/dictation/transcriptions': () => ({
      body: { text: ++recordings === 1 ? 'Hello' : 'send' },
    }),
    [`POST ${base}/messages`]: { body: { submission_id: 42 } },
    [`GET ${base}/submissions/42/reply`]: () => ({
      body: ++reads === 1 ? { status: 'pending' } : { status: 'ready', entry: 17, index: 2 },
    }),
  })
  render(<VoiceMode workspace={1} base={base} disabled={false} onSent={() => {}} />)
  await record()
  fireEvent.click(await screen.findByRole('button', { name: 'Add more' }))
  fireEvent.click(await screen.findByRole('button', { name: 'Finish recording' }))
  await waitFor(() => expect(player.play).toHaveBeenCalledWith('17.2'), { timeout: 2500 })
  expect(calls.filter((c) => c.path.endsWith('/messages'))).toHaveLength(1)
  await act(async () => complete('completed'))
  fireEvent.click(await screen.findByRole('button', { name: 'Finish recording' }))
  expect(await screen.findByText('send')).toBeTruthy()
  expect(screen.getByRole('button', { name: 'Send message' })).toBeTruthy()
  expect(calls.filter((c) => c.path.endsWith('/messages'))).toHaveLength(1)
})

test('session change cancels playback and never reopens recording', async () => {
  let complete!: (result: string) => void
  player.play.mockReturnValue(
    new Promise((resolve) => {
      complete = resolve
    }),
  )
  fakeFetch({
    'GET /api/workspaces/1/dictation': { body: status },
    'POST /api/workspaces/1/dictation/transcriptions': { body: { text: 'Hello' } },
    [`POST ${base}/messages`]: { body: { submission_id: 42 } },
    [`GET ${base}/submissions/42/reply`]: { body: { status: 'ready', entry: 17, index: 2 } },
  })
  render(<VoiceMode workspace={1} base={base} disabled={false} onSent={() => {}} />)
  await record()
  fireEvent.click(await screen.findByRole('button', { name: 'Send message' }))
  await waitFor(() => expect(player.play).toHaveBeenCalledWith('17.2'))
  act(() => resetSession())
  expect(player.cancel).toHaveBeenCalledWith('17.2')
  await act(async () => complete('completed'))
  expect(screen.queryByRole('button', { name: 'Finish recording' })).toBeNull()
})

test('disabling during playback cancels it without reopening the microphone', async () => {
  let complete!: (result: string) => void
  player.play.mockReturnValue(
    new Promise((resolve) => {
      complete = resolve
    }),
  )
  fakeFetch({
    'GET /api/workspaces/1/dictation': { body: status },
    'POST /api/workspaces/1/dictation/transcriptions': { body: { text: 'Hello' } },
    [`POST ${base}/messages`]: { body: { submission_id: 42 } },
    [`GET ${base}/submissions/42/reply`]: { body: { status: 'ready', entry: 17, index: 2 } },
  })
  const onSent = vi.fn()
  const view = render(<VoiceMode workspace={1} base={base} disabled={false} onSent={onSent} />)
  await record()
  fireEvent.click(await screen.findByRole('button', { name: 'Send message' }))
  await waitFor(() => expect(player.play).toHaveBeenCalledWith('17.2'))
  view.rerender(<VoiceMode workspace={1} base={base} disabled onSent={onSent} />)
  expect(player.cancel).toHaveBeenCalledWith('17.2')
  await act(async () => complete('completed'))
  view.rerender(<VoiceMode workspace={1} base={base} disabled={false} onSent={onSent} />)
  expect(screen.queryByRole('button', { name: 'Finish recording' })).toBeNull()
})

test('does not request a ready reply again while posting remains disabled', async () => {
  let ready!: (answer: { body: unknown }) => void
  const pending = new Promise<{ body: unknown }>((resolve) => {
    ready = resolve
  })
  const calls = fakeFetch({
    'GET /api/workspaces/1/dictation': { body: status },
    'POST /api/workspaces/1/dictation/transcriptions': { body: { text: 'Hello' } },
    [`POST ${base}/messages`]: { body: { submission_id: 42 } },
    [`GET ${base}/submissions/42/reply`]: () => pending,
  })
  player.play.mockResolvedValue('completed')
  const onSent = vi.fn()
  const view = render(<VoiceMode workspace={1} base={base} disabled={false} onSent={onSent} />)
  await record()
  fireEvent.click(await screen.findByRole('button', { name: 'Send message' }))
  const reads = () => calls.filter((c) => c.path.endsWith('/reply'))
  await waitFor(() => expect(reads()).toHaveLength(1))
  view.rerender(<VoiceMode workspace={1} base={base} disabled onSent={onSent} />)
  vi.useFakeTimers()
  await act(async () => ready({ body: { status: 'ready', entry: 17, index: 2 } }))
  await act(async () => vi.advanceTimersByTimeAsync(1500))
  expect(reads()).toHaveLength(1)
  expect(player.play).not.toHaveBeenCalled()
  vi.useRealTimers()
  view.rerender(<VoiceMode workspace={1} base={base} disabled={false} onSent={onSent} />)
  await waitFor(() => expect(player.play).toHaveBeenCalledWith('17.2'))
  expect(reads()).toHaveLength(1)
})

test('ends reply lookup at its deadline and ignores a late result', async () => {
  let ready!: (answer: { body: unknown }) => void
  const pending = new Promise<{ body: unknown }>((resolve) => {
    ready = resolve
  })
  const calls = fakeFetch({
    'GET /api/workspaces/1/dictation': { body: status },
    'POST /api/workspaces/1/dictation/transcriptions': { body: { text: 'Hello' } },
    [`POST ${base}/messages`]: { body: { submission_id: 42 } },
    [`GET ${base}/submissions/42/reply`]: () => pending,
  })
  render(<VoiceMode workspace={1} base={base} disabled={false} onSent={() => {}} />)
  await record()
  const send = await screen.findByRole('button', { name: 'Send message' })
  vi.useFakeTimers()
  await act(async () => fireEvent.click(send))
  const lookup = calls.find((c) => c.path.endsWith('/reply'))
  expect(lookup).toBeDefined()
  await act(async () => vi.advanceTimersByTimeAsync(5 * 60_000))
  expect(lookup?.signal?.aborted).toBe(true)
  expect(screen.getByText(/taking longer than expected/)).toBeTruthy()
  await act(async () => ready({ body: { status: 'ready', entry: 17, index: 2 } }))
  expect(player.play).not.toHaveBeenCalled()
})

test('a permission cancels recording, speaks once, and blocks voice input until answered', async () => {
  recorder.cancelled = 0
  player.play.mockReturnValue(new Promise(() => {}))
  const calls = routes(() => ({ body: { text: 'send' } }))
  const onSent = vi.fn()
  const view = render(<VoiceMode workspace={1} base={base} disabled={false} onSent={onSent} />)
  await startRecording()
  await screen.findByRole('button', { name: 'Finish recording' })
  view.rerender(<VoiceMode workspace={1} base={base} disabled={false} onSent={onSent} permission="q1" />)
  expect(recorder.cancelled).toBe(1)
  expect(player.play).toHaveBeenCalledWith('permission:q1')
  expect(screen.getByRole<HTMLButtonElement>('button', { name: 'Record voice message' }).disabled).toBe(true)
  view.rerender(<VoiceMode workspace={1} base={base} disabled={false} onSent={onSent} permission="q1" />)
  expect(player.play).toHaveBeenCalledTimes(1)
  view.rerender(<VoiceMode workspace={1} base={base} disabled={false} onSent={onSent} permission="q2" />)
  expect(player.cancel).toHaveBeenCalledWith('permission:q1')
  expect(player.play).toHaveBeenCalledWith('permission:q2')
  view.rerender(<VoiceMode workspace={1} base={base} disabled={false} onSent={onSent} />)
  expect(player.cancel).toHaveBeenCalledWith('permission:q2')
  expect(calls.filter((c) => c.path.endsWith('/messages') || c.path.includes('/cli-permissions/'))).toHaveLength(0)
})

test('closing or changing sessions cancels a permission prompt', async () => {
  player.play.mockReturnValue(new Promise(() => {}))
  routes(() => ({ body: { text: 'Hello' } }))
  const view = render(<VoiceMode workspace={1} base={base} disabled={false} onSent={() => {}} permission="q1" />)
  await waitFor(() => expect(player.play).toHaveBeenCalledWith('permission:q1'))
  act(() => resetSession())
  expect(player.cancel).toHaveBeenCalledWith('permission:q1')
  view.unmount()
})

test('keeps a ready reply queued while a permission outlasts the lookup deadline', async () => {
  let ready!: (answer: { body: unknown }) => void
  const pending = new Promise<{ body: unknown }>((resolve) => {
    ready = resolve
  })
  fakeFetch({
    'GET /api/workspaces/1/dictation': { body: status },
    'POST /api/workspaces/1/dictation/transcriptions': { body: { text: 'Hello' } },
    [`POST ${base}/messages`]: { body: { submission_id: 42 } },
    [`GET ${base}/submissions/42/reply`]: () => pending,
  })
  player.play.mockResolvedValue('completed')
  const onSent = vi.fn()
  const view = render(<VoiceMode workspace={1} base={base} disabled={false} onSent={onSent} />)
  await record()
  const send = await screen.findByRole('button', { name: 'Send message' })
  vi.useFakeTimers()
  await act(async () => fireEvent.click(send))
  view.rerender(<VoiceMode workspace={1} base={base} disabled={false} onSent={onSent} permission="q1" />)
  await act(async () => ready({ body: { status: 'ready', entry: 17, index: 2 } }))
  await act(async () => vi.advanceTimersByTimeAsync(5 * 60_000))
  expect(player.play.mock.calls).toEqual([['permission:q1']])
  expect(screen.queryByText(/taking longer than expected/)).toBeNull()
  view.rerender(<VoiceMode workspace={1} base={base} disabled={false} onSent={onSent} />)
  expect(player.play.mock.calls).toEqual([['permission:q1'], ['17.2']])
})

test('a permission interrupts a reply and resumes it only after the question is gone', async () => {
  player.play.mockReturnValue(new Promise(() => {}))
  fakeFetch({
    'GET /api/workspaces/1/dictation': { body: status },
    'POST /api/workspaces/1/dictation/transcriptions': { body: { text: 'Hello' } },
    [`POST ${base}/messages`]: { body: { submission_id: 42 } },
    [`GET ${base}/submissions/42/reply`]: { body: { status: 'ready', entry: 17, index: 2 } },
  })
  const onSent = vi.fn()
  const view = render(<VoiceMode workspace={1} base={base} disabled={false} onSent={onSent} />)
  await record()
  fireEvent.click(await screen.findByRole('button', { name: 'Send message' }))
  await waitFor(() => expect(player.play).toHaveBeenCalledWith('17.2'))
  view.rerender(<VoiceMode workspace={1} base={base} disabled={false} onSent={onSent} permission="q1" />)
  expect(player.cancel).toHaveBeenCalledWith('17.2')
  expect(player.play).toHaveBeenCalledWith('permission:q1')
  expect(player.play.mock.calls.filter(([key]) => key === '17.2')).toHaveLength(1)
  view.rerender(<VoiceMode workspace={1} base={base} disabled={false} onSent={onSent} />)
  await waitFor(() => expect(player.play.mock.calls.filter(([key]) => key === '17.2')).toHaveLength(2))
})

test('shows how long it has been listening, out of how long it may', async () => {
  routes(() => ({ body: { text: 'Hello' } }))
  render(<VoiceMode workspace={1} base={base} disabled={false} onSent={() => {}} />)
  await startRecording()
  const clock = await screen.findByRole('timer')
  await waitFor(() => expect(clock.textContent).toBe('0:01 / 2:00'))
  expect(screen.getByRole('status').textContent).toBe('Listening…')
  fireEvent.click(screen.getByRole('button', { name: 'Finish recording' }))
  await screen.findByText('Hello')
  expect(screen.queryByRole('timer')).toBeNull()
})

test('the follow-up recording shows its own, shorter limit', async () => {
  routes(() => ({ body: { text: 'Hello' } }))
  render(<VoiceMode workspace={1} base={base} disabled={false} onSent={() => {}} />)
  await record()
  fireEvent.click(await screen.findByRole('button', { name: 'Add more' }))
  const clock = await screen.findByRole('timer')
  await waitFor(() => expect(clock.textContent).toBe('0:01 / 0:10'))
})

test('each state offers its own actions, each with its own name', async () => {
  let complete!: (result: string) => void
  player.play.mockReturnValue(
    new Promise((resolve) => {
      complete = resolve
    }),
  )
  let ready = false
  const calls = fakeFetch({
    'GET /api/workspaces/1/dictation': { body: status },
    'POST /api/workspaces/1/dictation/transcriptions': { body: { text: 'Hello' } },
    [`POST ${base}/messages`]: { body: { submission_id: 42 } },
    [`GET ${base}/submissions/42/reply`]: () => ({
      body: ready ? { status: 'ready', entry: 17, index: 2 } : { status: 'pending' },
    }),
  })
  render(<VoiceMode workspace={1} base={base} disabled={false} onSent={() => {}} />)
  const names = () => screen.getAllByRole('button').map((b) => b.textContent)
  expect(await screen.findByText('Speak, check the text, then send.')).toBeTruthy()
  await waitFor(() => expect(names()).toEqual(['Record voice message']))
  fireEvent.click(screen.getByRole('button', { name: 'Record voice message' }))
  await screen.findByRole('button', { name: 'Finish recording' })
  expect(names()).toEqual(['Finish recording', 'Discard'])
  fireEvent.click(screen.getByRole('button', { name: 'Finish recording' }))
  await screen.findByText('Hello')
  expect(names()).toEqual(['Send message', 'Add more', 'Discard'])
  fireEvent.click(screen.getByRole('button', { name: 'Send message' }))
  await waitFor(() => expect(calls.some((c) => c.path.endsWith('/reply'))).toBe(true))
  expect(names()).toEqual(['Stop waiting'])
  ready = true
  await waitFor(() => expect(player.play).toHaveBeenCalledWith('17.2'), { timeout: 2500 })
  expect(names()).toEqual(['Stop playback'])
  expect(screen.queryByRole('button', { name: 'Discard' })).toBeNull()
  fireEvent.click(screen.getByRole('button', { name: 'Stop playback' }))
  expect(player.cancel).toHaveBeenCalledWith('17.2')
  await act(async () => complete('stopped'))
  expect(names()).toEqual(['Record voice message'])
})

test('the privacy statement of the engine stays in a quiet footnote in every state', async () => {
  routes(() => ({ body: { text: 'Hello' } }))
  render(<VoiceMode workspace={1} base={base} disabled={false} onSent={() => {}} />)
  const note = await screen.findByText('Audio is transcribed on this server.')
  expect(note.className).toBe('ui-voice-footnote')
  await record()
  await screen.findByText('Hello')
  expect(screen.getByText('Audio is transcribed on this server.')).toBe(note)
})
