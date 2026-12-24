// @vitest-environment jsdom

import { act, cleanup, render, screen } from '@testing-library/react'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'
import { ApiError } from '../api'
import { beginSession, resetSession } from '../session'
import { fakeFetch, fakeStreams } from '../test/fakes'
import { resetToasts, Toaster } from '../ui/Toast'
import { beingSaved, closeBoard, TELL_AFTER_MS } from './closing'
import type { BoardSync, Drained } from './sync'
import { useBoard } from './useBoard'

const URL = '/api/workspaces/1/spaces/2/whiteboards/plan.whiteboard.json'
let end: Drained = () => undefined
const ends: Drained[] = []

function closing({ unsaved = true } = {}) {
  const sync = {
    unsaved: () => unsaved,
    leave: vi.fn(),
    finish: (drained: Drained) => {
      end = drained
      ends.push(drained)
      return unsaved
    },
  }
  act(() => closeBoard(`${URL}/ops`, 'plan', sync as unknown as BoardSync))
  return sync
}
const leaving = () => {
  const event = new Event('beforeunload', { cancelable: true })
  window.dispatchEvent(event)
  return event.defaultPrevented
}
const shown = () => document.querySelector('.ui-toaster')?.textContent ?? ''

beforeEach(() => {
  vi.useFakeTimers()
  beginSession(1)
  render(<Toaster />)
})
afterEach(() => {
  act(() => {
    for (const each of ends.splice(0)) each('ended', null)
    resetToasts()
  })
  cleanup()
  vi.useRealTimers()
  resetSession()
  vi.unstubAllGlobals()
})

test('a board with nothing left to send holds nothing back', () => {
  closing({ unsaved: false })
  expect(beingSaved(`${URL}/ops`)).toBeNull()
  expect(leaving()).toBe(false)
})

test('the page asks before it closes while a closed board is being saved, and not after', () => {
  const sync = closing()
  expect(leaving()).toBe(true)
  window.dispatchEvent(new Event('pagehide'))
  expect(sync.leave).toHaveBeenCalledOnce()
  act(() => end('saved', null))
  expect(leaving()).toBe(false)
  expect(shown()).toBe('')
})

test('a save that takes long is told, and so is its end', async () => {
  closing()
  await act(() => vi.advanceTimersByTimeAsync(TELL_AFTER_MS))
  expect(shown()).toContain('Still saving your last changes to the whiteboard “plan”')
  act(() => end('saved', null))
  expect(shown()).not.toContain('Still saving')
  expect(shown()).toContain('Your last changes to the whiteboard “plan” are saved.')
})

test('changes that can’t be saved are told, and stay told', async () => {
  closing()
  act(() => end('lost', new ApiError(403, 'no', 'space_read_only')))
  const text = 'Your last changes to the whiteboard “plan” couldn’t all be saved. '
  expect(shown()).toContain(text)
  await act(() => vi.advanceTimersByTimeAsync(60 * 60_000))
  act(() => void window.dispatchEvent(new Event('online')))
  expect(shown()).toContain(text)
})

function Opened() {
  const { status } = useBoard({
    name: 'plan',
    snapshotUrl: URL,
    opsUrl: `${URL}/ops`,
    liveUrl: `${URL}/live`,
    canWrite: true,
    factory: streams.factory,
  })
  return <p>{status}</p>
}
let streams = fakeStreams()

test('a board opened again waits until its last changes are saved', async () => {
  streams = fakeStreams()
  fakeFetch({})
  closing()
  render(<Opened />)
  screen.getByText('saving')
  expect(streams.sources).toHaveLength(0)
  await act(async () => end('saved', null))
  expect(streams.sources).toHaveLength(1)
  screen.getByText('connecting')
})

test('two panes of one board are each saved, warned about and waited for', async () => {
  streams = fakeStreams()
  fakeFetch({})
  const [first, second] = [closing(), closing()]
  const [endFirst, endSecond] = ends
  render(<Opened />)
  await act(async () => endSecond('saved', null))
  expect(leaving()).toBe(true)
  window.dispatchEvent(new Event('pagehide'))
  expect(first.leave).toHaveBeenCalledOnce()
  expect(second.leave).not.toHaveBeenCalled()
  expect(streams.sources).toHaveLength(0)
  screen.getByText('saving')
  await act(async () => endFirst('saved', null))
  expect(leaving()).toBe(false)
  expect(beingSaved(`${URL}/ops`)).toBeNull()
  expect(streams.sources).toHaveLength(1)
})
