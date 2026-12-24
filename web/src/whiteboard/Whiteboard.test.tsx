// @vitest-environment jsdom

import { act, cleanup, fireEvent, render, screen } from '@testing-library/react'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'
import { beginSession, resetSession } from '../session'
import { fakeFetch, fakeStreams } from '../test/fakes'
import type { CanvasProps } from './ExcalidrawCanvas'
import { Whiteboard } from './Whiteboard'

const canvas = vi.hoisted(() => ({ props: null as CanvasProps | null }))
vi.mock('./ExcalidrawCanvas', () => ({
  default: (props: CanvasProps) => {
    canvas.props = props
    return <div data-testid="canvas" />
  },
}))

const SNAP = '/api/workspaces/1/spaces/2/whiteboards/plan.whiteboard.json'

beforeEach(() => {
  canvas.props = null
  beginSession(1)
})
afterEach(() => {
  cleanup()
  resetSession()
  vi.unstubAllGlobals()
})

const mount = (answer: { status?: number; body?: unknown }, canWrite = true) => {
  const calls = fakeFetch({ [`GET ${SNAP}?format=2`]: answer, [`POST ${SNAP}/cursor`]: { body: {} } })
  const streams = fakeStreams()
  render(
    <Whiteboard
      base="/api/workspaces/1/spaces/2"
      path="plan.whiteboard.json"
      canWrite={canWrite}
      streams={streams.factory}
    />,
  )
  const hear = (source: number, type: string, data?: unknown) =>
    act(async () => streams.sources[source].send({ type, data }))
  const refuse = (source: number) => act(async () => streams.sources[source].fail(true))
  return { calls, hear, refuse }
}
const snapshot = { body: { version: 2, elements: [], appState: {}, seq: 1, discarded: 0 } }

test('the canvas is loaded only when the board has been read', async () => {
  const { hear } = mount(snapshot)
  expect(screen.queryByTestId('canvas')).toBeNull()
  await hear(0, 'ready')
  await screen.findByTestId('canvas')
  expect(canvas.props).toMatchObject({ canWrite: true, name: 'plan' })
})

test('the fonts’ address is on this server before the canvas is loaded', async () => {
  const { hear } = mount(snapshot)
  await hear(0, 'ready')
  await screen.findByTestId('canvas')
  const { EXCALIDRAW_ASSET_PATH } = window as unknown as { EXCALIDRAW_ASSET_PATH: string }
  expect(EXCALIDRAW_ASSET_PATH).toMatch(/^\/assets\/excalidraw-[\d.]+\/$/)
})

test('a reader is told so and gets a canvas that can’t be changed', async () => {
  const { hear } = mount(snapshot, false)
  await hear(0, 'ready')
  await screen.findByTestId('canvas')
  expect(canvas.props?.canWrite).toBe(false)
  screen.getByText('You can read this whiteboard, but not change it.')
})

test.each([
  [400, 'whiteboard_invalid', /can’t be opened as a whiteboard/],
  [413, 'whiteboard_limit', /is over the limits, so it can’t be opened here/],
])('a file that can’t be opened (%i) says why and shows no canvas', async (status, code, text) => {
  const { refuse } = mount({ status, body: { error: 'no', code } })
  await refuse(0)
  await screen.findByText(text)
  expect(screen.queryByText(/The connection was lost/)).toBeNull()
  expect(screen.queryByTestId('canvas')).toBeNull()
  fireEvent.click(screen.getByRole('button', { name: 'Dismiss' }))
  expect(screen.queryByText(text)).toBeNull()
})

test('a page of another version than the server says so and offers to reload', async () => {
  const { refuse } = mount({ status: 400, body: { error: 'no', code: 'whiteboard_outdated' } })
  await refuse(0)
  await screen.findByText(/different versions of the whiteboards/)
  expect(screen.queryByTestId('canvas')).toBeNull()
  screen.getByRole('button', { name: 'Reload the page' })
})

test('a board changed elsewhere and content that can’t be kept are told', async () => {
  const { hear } = mount(snapshot)
  await hear(0, 'ready')
  await screen.findByTestId('canvas')
  await hear(0, 'replaced', { seq: 4, discarded: 0 })
  screen.getByText(/has been reloaded from its document/)
  act(() => canvas.props?.onDropped('content'))
  screen.getByText(/Images and embedded pages can’t be kept/)
  act(() => canvas.props?.onDropped('image'))
  screen.getByText(/An image you drop here is uploaded to the space’s files instead/)
})

test('the people on the board and their pointers reach the canvas, and this pointer is sent', async () => {
  const { calls, hear } = mount(snapshot)
  await hear(0, 'ready')
  await hear(1, 'presence', { members: [{ user: 7, name: 'Bob', color: 'pink' }] })
  await hear(1, 'cursor', { user: 7, x: 3, y: 4 })
  await screen.findByTestId('canvas')
  screen.getByTitle('Bob is here')
  expect(canvas.props?.people.cursors).toMatchObject([{ user: 7, x: 3, y: 4 }])
  act(() => canvas.props?.onPointer(8, 9))
  expect(calls.find((call) => call.path.endsWith('/cursor'))?.body).toEqual({ x: 8, y: 9 })
})
