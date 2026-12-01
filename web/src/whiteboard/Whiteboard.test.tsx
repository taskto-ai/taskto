// @vitest-environment jsdom

import { act, cleanup, fireEvent, render, screen } from '@testing-library/react'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import type { WhiteboardShape } from '../api'
import { isWhiteboard } from '../knowledge/docs'
import { beginSession, resetSession } from '../session'
import { fakeFetch, fakeStreams } from '../test/fakes'
import { Whiteboard } from './Whiteboard'

const SNAP = '/api/workspaces/1/spaces/2/whiteboards/plan.whiteboard.json'
const OPS = `${SNAP}/ops`
const CURSOR = `${SNAP}/cursor`

const sticky = (id: string): WhiteboardShape => ({
  id,
  type: 'sticky',
  x: 10,
  y: 20,
  w: 120,
  h: 80,
  rotation: 0,
  color: 'amber',
})
type Snapshot = { version: number; shapes: WhiteboardShape[]; seq: number; discarded: number }
const snapshot = (shapes: WhiteboardShape[], seq: number, discarded = 0): Snapshot => ({
  version: 1,
  shapes,
  seq,
  discarded,
})

beforeEach(() => {
  vi.useFakeTimers()
  beginSession(1)
})
afterEach(() => {
  vi.useRealTimers()
  resetSession()
  cleanup()
  vi.unstubAllGlobals()
})

const mount = (
  snapAnswer: () => { status?: number; body?: unknown } = () => ({ body: snapshot([sticky('a1')], 5) }),
) => {
  const calls = fakeFetch({
    [`GET ${SNAP}`]: () => snapAnswer(),
    [`POST ${OPS}`]: { body: { seq: 6 } },
    [`POST ${CURSOR}`]: { body: {} },
  })
  const streams = fakeStreams()
  const utils = render(
    <Whiteboard base="/api/workspaces/1/spaces/2" path="plan.whiteboard.json" streams={streams.factory} />,
  )
  const board = () => streams.sources[0] as (typeof streams.sources)[number]
  const presence = () => streams.sources[1] as (typeof streams.sources)[number]
  const send = (source: () => (typeof streams.sources)[number], type: string, data?: unknown) =>
    act(() => source().send({ type, data }))
  const land = async () => {
    await act(async () => {})
  }
  return { calls, streams, ...utils, board, presence, send, land }
}

const shapesInCanvas = () => {
  const svg = document.querySelector('.wb-svg')
  return [...(svg?.querySelectorAll('[data-shape]') ?? [])].map((el) => el.getAttribute('data-shape'))
}

it('opens for a whiteboard path and nothing else', () => {
  expect(isWhiteboard('plan.whiteboard.json')).toBe(true)
  expect(isWhiteboard('Deep/PLAN.Whiteboard.JSON')).toBe(true)
  expect(isWhiteboard('plan.json')).toBe(false)
  expect(isWhiteboard('plan.whiteboard.json5')).toBe(false)
})

it('draws the snapshot after ready and the ops that follow, above its seq', async () => {
  const { board, send, land } = mount()
  send(board, 'ready')
  await land()
  expect(shapesInCanvas()).toEqual(['a1'])
  send(board, 'ops', { seq: 6, ops: [{ op: 'add', shape: sticky('b2') }] })
  await land()
  expect(shapesInCanvas()).toEqual(['a1', 'b2'])
  send(board, 'ops', { seq: 6, ops: [{ op: 'add', shape: sticky('c3') }] })
  await land()
  expect(shapesInCanvas()).toEqual(['a1', 'b2'])
})

it('reloads the document and tells the person when it is replaced', async () => {
  let shapes = [sticky('a1')]
  const { board, send, land, calls } = mount(() => ({ body: snapshot(shapes, 5) }))
  send(board, 'ready')
  await land()
  expect(shapesInCanvas()).toEqual(['a1'])
  shapes = [sticky('z9')]
  send(board, 'replaced', { seq: 9, discarded: 2 })
  await land()
  expect(shapesInCanvas()).toEqual(['z9'])
  expect(calls.filter((c) => c.method === 'GET')).toHaveLength(2)
  expect(screen.getByText(/changed outside the canvas/)).toBeTruthy()
  expect(screen.getByText(/2 unsaved batches/)).toBeTruthy()
})

it('draws the people the presence stream reports', async () => {
  const { board, presence, send, land } = mount()
  send(board, 'ready')
  await land()
  send(presence, 'presence', { members: [{ user: 2, name: 'Bea', color: 'blue' }] })
  await land()
  expect(screen.getByTitle('Bea is here')).toBeTruthy()
})

it('pans with a drag and zooms at the pointer', async () => {
  const { board, send, land } = mount()
  send(board, 'ready')
  await land()
  const stage = document.querySelector('.wb-stage') as HTMLElement
  const svg = document.querySelector('.wb-svg') as SVGSVGElement
  const world = () => svg.querySelector('g')?.getAttribute('transform')
  expect(world()).toBe('translate(0 0) scale(1)')
  fireEvent.pointerDown(stage, { button: 0, pointerId: 1, clientX: 100, clientY: 100 })
  fireEvent.pointerMove(stage, { pointerId: 1, clientX: 130, clientY: 90 })
  fireEvent.pointerUp(stage, { pointerId: 1 })
  expect(world()).toBe('translate(30 -10) scale(1)')
  fireEvent.wheel(stage, { deltaY: -100, clientX: 0, clientY: 0 })
  expect(world()).toBe('translate(33 -11) scale(1.1)')
})
