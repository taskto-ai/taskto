// @vitest-environment jsdom
import { act, cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { afterEach, expect, test, vi } from 'vitest'
import { beginSession, resetSession } from '../session'
import { type PlaybackResult, SpeakButton, SpeechProvider, useSpeech } from './Speech'

const view = (enabled = true, conversation = 7, key?: number) => (
  <SpeechProvider key={key} workspace={1} conversation={conversation} enabled={enabled}>
    <SpeakButton messageKey="12.0" text="hello" />
    <SpeakButton messageKey="13.1" text="next" />
  </SpeechProvider>
)
afterEach(() => {
  cleanup()
  resetSession()
  vi.unstubAllGlobals()
  vi.restoreAllMocks()
})

test('plays the referenced reply and stops it before playing another', async () => {
  const play = vi.fn().mockResolvedValue(undefined)
  const pause = vi.fn()
  vi.stubGlobal(
    'Audio',
    class {
      play = play
      pause = pause
      src = ''
    },
  )
  vi.stubGlobal(
    'fetch',
    vi.fn(async () => new Response(new Uint8Array([1]), { status: 200 })),
  )
  URL.createObjectURL = vi.fn().mockReturnValue('blob:test')
  URL.revokeObjectURL = vi.fn()
  render(view())
  fireEvent.click(screen.getAllByRole('button', { name: 'Play reply' })[0])
  await waitFor(() => expect(play).toHaveBeenCalledTimes(1))
  expect(JSON.parse(vi.mocked(fetch).mock.calls[0][1]?.body as string)).toEqual({
    conversation: 7,
    entry: 12,
    index: 0,
    language: expect.any(String),
  })
  fireEvent.click(screen.getByRole('button', { name: 'Play reply' }))
  await waitFor(() => expect(play).toHaveBeenCalledTimes(2))
  expect(pause).toHaveBeenCalledTimes(1)
  expect(URL.revokeObjectURL).toHaveBeenCalledWith('blob:test')
  fireEvent.click(screen.getByRole('button', { name: 'Stop playback' }))
  expect(pause).toHaveBeenCalledTimes(2)
})

test.each(['session', 'conversation', 'keyed conversation'])(
  'discards a late response when the %s changes',
  async (change) => {
    beginSession(1)
    let resolve!: (r: Response) => void
    vi.stubGlobal(
      'fetch',
      vi.fn(
        () =>
          new Promise<Response>((r) => {
            resolve = r
          }),
      ),
    )
    const audio = vi.fn()
    vi.stubGlobal('Audio', audio)
    const { rerender } = render(view())
    fireEvent.click(screen.getAllByRole('button', { name: 'Play reply' })[0])
    if (change === 'session') act(() => beginSession(2))
    else rerender(view(true, 8, change === 'keyed conversation' ? 8 : undefined))
    await act(async () => {
      resolve(
        new Response(new Uint8Array([1]), { status: 200, headers: { 'X-Speech-Digest': 'abc', 'X-Speech-Next': '0' } }),
      )
      await Promise.resolve()
    })
    expect(audio).not.toHaveBeenCalled()
  },
)

test('hides controls when off and shows synthesis errors', async () => {
  const { rerender } = render(view(false))
  expect(screen.queryByRole('button', { name: 'Play reply' })).toBeNull()
  vi.stubGlobal(
    'fetch',
    vi.fn().mockResolvedValue(new Response(JSON.stringify({ code: 'speech_reply_too_long' }), { status: 422 })),
  )
  rerender(view())
  fireEvent.click(screen.getAllByRole('button', { name: 'Play reply' })[0])
  expect(await screen.findByText('That reply is too long to read aloud.')).toBeTruthy()
})

test('reports a network failure without playing stale audio', async () => {
  vi.stubGlobal('fetch', vi.fn().mockRejectedValue(new TypeError('Offline')))
  const audio = vi.fn()
  vi.stubGlobal('Audio', audio)
  render(view())
  fireEvent.click(screen.getAllByRole('button', { name: 'Play reply' })[0])
  expect(await screen.findByText(/Can’t reach the server/)).toBeTruthy()
  expect(audio).not.toHaveBeenCalled()
})

test('plays parts in order and stops before requesting the next part', async () => {
  const audios: { onended?: () => void; play: () => Promise<void>; pause: () => void; src: string }[] = []
  vi.stubGlobal(
    'Audio',
    class {
      onended?: () => void
      play = vi.fn().mockResolvedValue(undefined)
      pause = vi.fn()
      src = ''
      constructor() {
        audios.push(this)
      }
    },
  )
  let calls = 0
  const fetcher = vi.fn(
    async (_path: string, _init: RequestInit) =>
      new Response(new Uint8Array([1]), {
        status: 200,
        headers: { 'X-Speech-Digest': 'abc', 'X-Speech-Next': String(++calls * 4000) },
      }),
  )
  vi.stubGlobal('fetch', fetcher)
  URL.createObjectURL = vi.fn().mockReturnValue('blob:test')
  URL.revokeObjectURL = vi.fn()
  render(view())
  fireEvent.click(screen.getAllByRole('button', { name: 'Play reply' })[0])
  await waitFor(() => expect(audios).toHaveLength(1))
  expect(fetcher).toHaveBeenCalledTimes(1)
  expect(fetcher.mock.calls[0][1].headers).toMatchObject({ 'X-Speech-Parts': '1' })
  act(() => audios[0].onended?.())
  await waitFor(() => expect(audios).toHaveLength(2))
  expect(JSON.parse(fetcher.mock.calls[1][1]?.body as string)).toMatchObject({ offset: 4000, digest: 'abc' })
  await act(async () => {
    fireEvent.click(screen.getByRole('button', { name: 'Stop playback' }))
    audios[1].onended?.()
  })
  expect(fetcher).toHaveBeenCalledTimes(2)
})

function SpeechConsumer({ capture }: { capture: (speech: NonNullable<ReturnType<typeof useSpeech>>) => void }) {
  const speech = useSpeech()
  if (speech) capture(speech)
  return null
}

test('awaits every part and reports completion, cancellation and failure', async () => {
  const audios: { onended?: () => void; play: () => Promise<void>; pause: () => void; src: string }[] = []
  vi.stubGlobal(
    'Audio',
    class {
      onended?: () => void
      play = vi.fn().mockResolvedValue(undefined)
      pause = vi.fn()
      src = ''
      constructor() {
        audios.push(this)
      }
    },
  )
  let calls = 0
  vi.stubGlobal(
    'fetch',
    vi.fn(
      async () =>
        new Response(new Uint8Array([1]), {
          headers: { 'X-Speech-Digest': 'abc', 'X-Speech-Next': ++calls === 1 ? '4' : '0' },
        }),
    ),
  )
  URL.createObjectURL = vi.fn().mockReturnValue('blob:test')
  URL.revokeObjectURL = vi.fn()
  let speech: NonNullable<ReturnType<typeof useSpeech>>
  const { rerender } = render(
    <SpeechProvider workspace={1} conversation={7} enabled>
      <SpeechConsumer
        capture={(value) => {
          speech = value
        }}
      />
    </SpeechProvider>,
  )
  let result!: Promise<PlaybackResult>
  act(() => {
    result = speech.play('12.0')
  })
  const settled = vi.fn()
  void result.then(settled)
  await waitFor(() => expect(audios).toHaveLength(1))
  act(() => audios[0].onended?.())
  await waitFor(() => expect(audios).toHaveLength(2))
  expect(settled).not.toHaveBeenCalled()
  await act(async () => {
    audios[1].onended?.()
    expect(await result).toBe('completed')
  })
  act(() => {
    result = speech.play('12.0')
  })
  await waitFor(() => expect(audios).toHaveLength(3))
  rerender(
    <SpeechProvider workspace={1} conversation={8} enabled>
      <SpeechConsumer
        capture={(value) => {
          speech = value
        }}
      />
    </SpeechProvider>,
  )
  expect(await result).toBe('cancelled')
  vi.stubGlobal('fetch', vi.fn().mockRejectedValue(new TypeError('Offline')))
  await act(async () => {
    result = speech.play('12.0')
    expect(await result).toBe('failed')
  })
})

function Prompt() {
  const speech = useSpeech()
  return (
    <button type="button" onClick={() => void speech?.play('permission:q-1')}>
      Prompt
    </button>
  )
}

test('synthesizes a permission by locator without sending question text', async () => {
  vi.stubGlobal('fetch', vi.fn().mockResolvedValue(new Response(new Uint8Array([1]), { status: 200 })))
  vi.stubGlobal(
    'Audio',
    class {
      play = vi.fn().mockResolvedValue(undefined)
      pause = vi.fn()
      src = ''
    },
  )
  URL.createObjectURL = vi.fn().mockReturnValue('blob:test')
  URL.revokeObjectURL = vi.fn()
  render(
    <SpeechProvider workspace={1} conversation={7} enabled>
      <Prompt />
    </SpeechProvider>,
  )
  fireEvent.click(screen.getByRole('button', { name: 'Prompt' }))
  await waitFor(() => expect(fetch).toHaveBeenCalled())
  expect(JSON.parse(vi.mocked(fetch).mock.calls[0][1]?.body as string)).toEqual({
    conversation: 7,
    permission: 'q-1',
    language: expect.any(String),
  })
})
