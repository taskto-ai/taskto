// @vitest-environment jsdom
import { cleanup, fireEvent, render, screen } from '@testing-library/react'
import { afterEach, expect, test, vi } from 'vitest'
import { SpeakTurn } from './SpeakTurn'
import type { PlaybackResult } from './Speech'

const speech = vi.hoisted(() => ({ current: null as unknown }))

vi.mock('./Speech', () => ({ useSpeech: () => speech.current }))

afterEach(cleanup)

test('a part that finishes after the person stopped the turn starts no next part', async () => {
  const release: Array<(result: PlaybackResult) => void> = []
  const play = vi.fn(
    () =>
      new Promise<PlaybackResult>((resolve) => {
        release.push(resolve)
      }),
  )
  speech.current = { enabled: true, active: null, error: null, play, cancel: vi.fn() }
  render(<SpeakTurn keys={['12.0', '14.1']} />)
  fireEvent.click(screen.getByRole('button', { name: 'Play reply' }))
  expect(play).toHaveBeenCalledTimes(1)
  fireEvent.click(screen.getByRole('button', { name: 'Stop playback' }))
  release[0]('completed')
  await new Promise((r) => setTimeout(r, 0))
  expect(play).toHaveBeenCalledTimes(1)
})
