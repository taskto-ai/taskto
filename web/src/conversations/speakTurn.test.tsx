// @vitest-environment jsdom
import { act, cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { afterEach, expect, test, vi } from 'vitest'
import { beginSession, resetSession } from '../session'
import { SpeakTurn } from './SpeakTurn'
import { SpeechProvider } from './Speech'

afterEach(() => {
  cleanup()
  resetSession()
  vi.unstubAllGlobals()
})

function sounds(ends: boolean) {
  const fetches = vi.fn(async (_url: string, _init?: RequestInit) => new Response(new Uint8Array([1]), { status: 200 }))
  vi.stubGlobal('fetch', fetches)
  vi.stubGlobal(
    'Audio',
    class {
      onended: (() => void) | null = null
      src = ''
      pause() {}
      play() {
        if (ends) queueMicrotask(() => this.onended?.())
        return Promise.resolve()
      }
    },
  )
  URL.createObjectURL = vi.fn().mockReturnValue('blob:test')
  URL.revokeObjectURL = vi.fn()
  return () =>
    fetches.mock.calls.map((c) => (JSON.parse(String((c[1] as RequestInit).body)) as { entry: number }).entry)
}

const view = (conversation = 7) => (
  <SpeechProvider workspace={1} conversation={conversation} enabled>
    <SpeakTurn keys={['12.0', '14.1']} />
  </SpeechProvider>
)

test('every reply of a turn is read in order, with text on both sides of the tools', async () => {
  const entries = sounds(true)
  render(view())
  fireEvent.click(screen.getByRole('button', { name: 'Play reply' }))
  await waitFor(() => expect(entries()).toEqual([12, 14]))
  await waitFor(() => expect(screen.queryByRole('button', { name: 'Play reply' })).not.toBeNull())
})

test('stopping stops the whole turn and starts no next part', async () => {
  const entries = sounds(false)
  render(view())
  fireEvent.click(screen.getByRole('button', { name: 'Play reply' }))
  await waitFor(() => expect(entries()).toEqual([12]))
  fireEvent.click(screen.getByRole('button', { name: 'Stop playback' }))
  await act(async () => {
    await Promise.resolve()
  })
  expect(entries()).toEqual([12])
  expect(screen.queryByRole('button', { name: 'Play reply' })).not.toBeNull()
})

test.each(['conversation', 'session'])('a change of %s ends the turn without reading the next part', async (change) => {
  beginSession(1)
  const entries = sounds(false)
  const { rerender } = render(view())
  fireEvent.click(screen.getByRole('button', { name: 'Play reply' }))
  await waitFor(() => expect(entries()).toEqual([12]))
  if (change === 'session') act(() => beginSession(2))
  else rerender(view(8))
  await act(async () => {
    await Promise.resolve()
  })
  expect(entries()).toEqual([12])
  await waitFor(() => expect(screen.queryByRole('button', { name: 'Play reply' })).not.toBeNull())
})

test('the control is back to Play when the turn gains a part while it plays', async () => {
  sounds(false)
  const parts = (keys: string[]) => (
    <SpeechProvider workspace={1} conversation={7} enabled>
      <SpeakTurn keys={keys} />
    </SpeechProvider>
  )
  const { rerender } = render(parts(['14.1']))
  fireEvent.click(screen.getByRole('button', { name: 'Play reply' }))
  await screen.findByRole('button', { name: 'Stop playback' })
  rerender(parts(['12.0', '14.1']))
  await screen.findByRole('button', { name: 'Play reply' })
})
