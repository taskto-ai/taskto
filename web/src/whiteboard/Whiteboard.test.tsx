// @vitest-environment jsdom

import { act, cleanup, fireEvent, render, screen, within } from '@testing-library/react'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import type { WhiteboardOp, WhiteboardShape } from '../api'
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
  fireEvent.pointerDown(stage, { button: 0, pointerId: 1, clientX: 300, clientY: 300 })
  fireEvent.pointerMove(stage, { pointerId: 1, clientX: 330, clientY: 290 })
  fireEvent.pointerUp(stage, { pointerId: 1 })
  expect(world()).toBe('translate(30 -10) scale(1)')
  fireEvent.wheel(stage, { deltaY: -100, clientX: 0, clientY: 0 })
  expect(world()).toBe('translate(33 -11) scale(1.1)')
})

it('turns a shape around its own centre, not the board’s', async () => {
  const rotated: WhiteboardShape = { ...sticky('r1'), x: 100, y: 50, w: 40, h: 20, rotation: 90 }
  const { board, send, land } = mount(() => ({ body: snapshot([rotated], 5) }))
  send(board, 'ready')
  await land()
  const g = document.querySelector('[data-shape="r1"]')
  expect(g?.getAttribute('transform')).toBe('translate(100 50) rotate(90 20 10)')
})

it('publishes the cursor for the view it is moving to', async () => {
  const { board, send, land, calls } = mount()
  send(board, 'ready')
  await land()
  const stage = document.querySelector('.wb-stage') as HTMLElement
  fireEvent.pointerDown(stage, { button: 0, pointerId: 1, clientX: 300, clientY: 300 })
  fireEvent.pointerMove(stage, { pointerId: 1, clientX: 330, clientY: 290 })
  const last = calls.filter((c) => c.method === 'POST' && c.path === CURSOR).at(-1)?.body as {
    x: number
    y: number
  }
  expect(last).toEqual({ x: 300, y: 300 })
})

it('keeps a zoom made during a drag, wherever the wheel sits', async () => {
  const { board, send, land } = mount()
  send(board, 'ready')
  await land()
  const stage = document.querySelector('.wb-stage') as HTMLElement
  const svg = document.querySelector('.wb-svg') as SVGSVGElement
  const world = () => svg.querySelector('g')?.getAttribute('transform')
  fireEvent.pointerDown(stage, { button: 0, pointerId: 1, clientX: 300, clientY: 300 })
  fireEvent.pointerMove(stage, { pointerId: 1, clientX: 330, clientY: 290 })
  fireEvent.wheel(stage, { deltaY: -100, clientX: 44, clientY: 22 })
  fireEvent.pointerMove(stage, { pointerId: 1, clientX: 341, clientY: 301 })
  expect(world()).toBe('translate(39.6 -2.2) scale(1.1)')
})

it('keeps a pan that has not rendered when the wheel turns', async () => {
  const { board, send, land } = mount()
  send(board, 'ready')
  await land()
  const stage = document.querySelector('.wb-stage') as HTMLElement
  const svg = document.querySelector('.wb-svg') as SVGSVGElement
  const world = () => svg.querySelector('g')?.getAttribute('transform')
  fireEvent.pointerDown(stage, { button: 0, pointerId: 1, clientX: 300, clientY: 300 })
  act(() => {
    fireEvent.pointerMove(stage, { pointerId: 1, clientX: 330, clientY: 290 })
    fireEvent.wheel(stage, { deltaY: -100, clientX: 44, clientY: 22 })
  })
  await land()
  fireEvent.pointerMove(stage, { pointerId: 1, clientX: 341, clientY: 301 })
  expect(world()).toBe('translate(39.6 -2.2) scale(1.1)')
})

it('stops the drag when the pointer is cancelled', async () => {
  const { board, send, land } = mount()
  send(board, 'ready')
  await land()
  const stage = document.querySelector('.wb-stage') as HTMLElement
  const svg = document.querySelector('.wb-svg') as SVGSVGElement
  const world = () => svg.querySelector('g')?.getAttribute('transform')
  fireEvent.pointerDown(stage, { button: 0, pointerId: 1, clientX: 300, clientY: 300 })
  fireEvent.pointerMove(stage, { pointerId: 1, clientX: 330, clientY: 290 })
  fireEvent.pointerCancel(stage, { pointerId: 1 })
  fireEvent.pointerMove(stage, { pointerId: 1, clientX: 400, clientY: 400 })
  expect(world()).toBe('translate(30 -10) scale(1)')
})

it('lets the person put away the notice that the board is gone', async () => {
  const { board, send, land } = mount(() => ({ status: 404, body: { error: 'not found', code: 'doc_not_found' } }))
  send(board, 'ready')
  await land()
  expect(screen.getByText(/no longer exists/)).toBeTruthy()
  fireEvent.click(screen.getByRole('button', { name: 'Dismiss' }))
  expect(screen.queryByText(/no longer exists/)).toBeNull()
})

it('lets the person put away the notice that the file is not a board', async () => {
  const { board, send, land } = mount(() => ({
    status: 400,
    body: { error: 'not a whiteboard', code: 'doc_not_whiteboard' },
  }))
  send(board, 'ready')
  await land()
  expect(screen.getByText(/not a whiteboard the canvas can draw/)).toBeTruthy()
  fireEvent.click(screen.getByRole('button', { name: 'Dismiss' }))
  expect(screen.queryByText(/not a whiteboard the canvas can draw/)).toBeNull()
})

it('draws a rectangle with one batch and takes the seq back', async () => {
  const { calls, board, send, land } = mount()
  send(board, 'ready')
  await land()
  fireEvent.click(screen.getByRole('button', { name: 'Rectangle' }))
  const stage = document.querySelector('.wb-stage') as HTMLElement
  fireEvent.pointerDown(stage, { button: 0, pointerId: 1, clientX: 200, clientY: 200 })
  fireEvent.pointerMove(stage, { pointerId: 1, clientX: 280, clientY: 240 })
  fireEvent.pointerUp(stage, { pointerId: 1, clientX: 280, clientY: 240 })
  await land()
  const ops = opsOf(calls)
  expect(ops).toHaveLength(1)
  expect(ops[0].op).toBe('add')
  const shape = ops[0].shape as WhiteboardShape
  expect(shape.type).toBe('rect')
  expect(shape.x).toBe(200)
  expect(shape.y).toBe(200)
  expect(shape.w).toBe(80)
  expect(shape.h).toBe(40)
  expect(shapesInCanvas()).toEqual(['a1', shape.id])
})

it('draws an arrow through the points it passes', async () => {
  const { calls, board, send, land } = mount()
  send(board, 'ready')
  await land()
  fireEvent.click(screen.getByRole('button', { name: 'Arrow' }))
  const stage = document.querySelector('.wb-stage') as HTMLElement
  fireEvent.pointerDown(stage, { button: 0, pointerId: 1, clientX: 200, clientY: 200 })
  fireEvent.pointerMove(stage, { pointerId: 1, clientX: 230, clientY: 220 })
  fireEvent.pointerMove(stage, { pointerId: 1, clientX: 260, clientY: 240 })
  fireEvent.pointerUp(stage, { pointerId: 1, clientX: 260, clientY: 240 })
  await land()
  const ops = opsOf(calls)
  expect(ops).toHaveLength(1)
  expect((ops[0].shape as WhiteboardShape).type).toBe('arrow')
  expect((ops[0].shape as WhiteboardShape).points).toEqual([
    [200, 200],
    [230, 220],
    [260, 240],
  ])
})

it('selects a shape, moves it with one update and moves it with the keyboard', async () => {
  const { calls, board, send, land } = mount()
  send(board, 'ready')
  await land()
  const stage = document.querySelector('.wb-stage') as HTMLElement
  fireEvent.pointerDown(stage, { button: 0, pointerId: 1, clientX: 60, clientY: 60 })
  fireEvent.pointerMove(stage, { pointerId: 1, clientX: 90, clientY: 50 })
  fireEvent.pointerUp(stage, { pointerId: 1, clientX: 90, clientY: 50 })
  await land()
  expect(opsOf(calls)).toEqual([{ op: 'update', id: 'a1', set: { x: 40, y: 10 } }])
  fireEvent.keyDown(stage, { key: 'ArrowRight' })
  fireEvent.keyDown(stage, { key: 'ArrowDown', shiftKey: true })
  await land()
  expect(opsOf(calls)).toEqual([
    { op: 'update', id: 'a1', set: { x: 40, y: 10 } },
    { op: 'update', id: 'a1', set: { x: 41, y: 10 } },
    { op: 'update', id: 'a1', set: { x: 41, y: 20 } },
  ])
})

it('resizes through a corner handle and deletes with the keyboard', async () => {
  const { calls, board, send, land } = mount()
  send(board, 'ready')
  await land()
  const stage = document.querySelector('.wb-stage') as HTMLElement
  fireEvent.pointerDown(stage, { button: 0, pointerId: 1, clientX: 60, clientY: 60 })
  fireEvent.pointerUp(stage, { pointerId: 1, clientX: 60, clientY: 60 })
  await land()
  expect(document.querySelectorAll('.wb-handle')).toHaveLength(4)
  fireEvent.pointerDown(stage, { button: 0, pointerId: 2, clientX: 130, clientY: 100 })
  fireEvent.pointerMove(stage, { pointerId: 2, clientX: 160, clientY: 120 })
  fireEvent.pointerUp(stage, { pointerId: 2, clientX: 160, clientY: 120 })
  await land()
  expect(opsOf(calls)).toEqual([{ op: 'update', id: 'a1', set: { x: 10, y: 20, w: 150, h: 100 } }])
  fireEvent.keyDown(stage, { key: 'Delete' })
  await land()
  expect(opsOf(calls)[1]).toEqual({ op: 'delete', id: 'a1' })
})

it('sends the selected shape to the front and the back', async () => {
  const { calls, board, send, land } = mount(() => ({
    body: snapshot([sticky('a1'), sticky('b2')], 5),
  }))
  send(board, 'ready')
  await land()
  const stage = document.querySelector('.wb-stage') as HTMLElement
  fireEvent.pointerDown(stage, { button: 0, pointerId: 1, clientX: 60, clientY: 60 })
  fireEvent.pointerUp(stage, { pointerId: 1, clientX: 60, clientY: 60 })
  await land()
  fireEvent.click(screen.getByRole('button', { name: 'Bring to the front' }))
  fireEvent.click(screen.getByRole('button', { name: 'Send to the back' }))
  await land()
  expect(opsOf(calls)).toEqual([
    { op: 'order', id: 'b2', to: 'front' },
    { op: 'order', id: 'b2', to: 'back' },
  ])
  expect(shapesInCanvas()).toEqual(['b2', 'a1'])
})

it('writes a text shape through the input and edits a sticky on a double click', async () => {
  const { calls, board, send, land } = mount()
  send(board, 'ready')
  await land()
  const stage = document.querySelector('.wb-stage') as HTMLElement
  fireEvent.click(screen.getByRole('button', { name: 'Text' }))
  fireEvent.pointerDown(stage, { button: 0, pointerId: 1, clientX: 300, clientY: 300 })
  fireEvent.pointerUp(stage, { pointerId: 1 })
  await land()
  const input = screen.getByRole('textbox', { name: "The shape's text" })
  fireEvent.change(input, { target: { value: 'launch day' } })
  fireEvent.keyDown(input, { key: 'Enter' })
  await land()
  const first = opsOf(calls)
  expect(first).toHaveLength(1)
  expect(first[0].op).toBe('add')
  expect(first[0].shape?.type).toBe('text')
  expect(first[0].shape?.text).toBe('launch day')
  fireEvent.click(screen.getByRole('button', { name: 'Select and move' }))
  fireEvent.doubleClick(stage, { clientX: 60, clientY: 60 })
  await land()
  const edit = screen.getByRole('textbox', { name: "The shape's text" })
  fireEvent.change(edit, { target: { value: 'a sticky' } })
  fireEvent.keyDown(edit, { key: 'Enter' })
  await land()
  expect(opsOf(calls)[1]).toEqual({ op: 'update', id: 'a1', set: { text: 'a sticky' } })
})

it('selects and moves a text shape by its words, not only its origin', async () => {
  const word: WhiteboardShape = {
    id: 't1',
    type: 'text',
    x: 100,
    y: 100,
    w: 0,
    h: 0,
    rotation: 0,
    color: 'amber',
    text: 'launch day',
  }
  const { calls, board, send, land } = mount(() => ({ body: snapshot([word], 5) }))
  send(board, 'ready')
  await land()
  const stage = document.querySelector('.wb-stage') as HTMLElement
  fireEvent.pointerDown(stage, { button: 0, pointerId: 1, clientX: 150, clientY: 110 })
  fireEvent.pointerMove(stage, { pointerId: 1, clientX: 170, clientY: 110 })
  fireEvent.pointerUp(stage, { pointerId: 1, clientX: 170, clientY: 110 })
  await land()
  expect(opsOf(calls)).toEqual([{ op: 'update', id: 't1', set: { x: 120, y: 100 } }])
  fireEvent.pointerDown(stage, { button: 0, pointerId: 2, clientX: 400, clientY: 400 })
  fireEvent.pointerMove(stage, { pointerId: 2, clientX: 430, clientY: 400 })
  fireEvent.pointerUp(stage, { pointerId: 2 })
  await land()
  expect(opsOf(calls)).toHaveLength(1)
})

it('keeps the text editor open when its own input is clicked', async () => {
  const { calls, board, send, land } = mount()
  send(board, 'ready')
  await land()
  const stage = document.querySelector('.wb-stage') as HTMLElement
  fireEvent.click(screen.getByRole('button', { name: 'Text' }))
  fireEvent.pointerDown(stage, { button: 0, pointerId: 1, clientX: 300, clientY: 300 })
  fireEvent.pointerUp(stage, { pointerId: 1 })
  await land()
  const input = screen.getByRole('textbox', { name: "The shape's text" })
  fireEvent.change(input, { target: { value: 'launch day' } })
  fireEvent.pointerDown(input, { button: 0, pointerId: 2, clientX: 310, clientY: 305 })
  fireEvent.pointerUp(input, { pointerId: 2 })
  fireEvent.doubleClick(input)
  await land()
  expect(screen.getByRole('textbox', { name: "The shape's text" })).toBeTruthy()
  fireEvent.keyDown(input, { key: 'Enter' })
  await land()
  const ops = opsOf(calls)
  expect(ops).toHaveLength(1)
  expect(ops[0].shape?.text).toBe('launch day')
})

it('moves an arrow by its points, with the pointer and the keyboard', async () => {
  const flight: WhiteboardShape = {
    id: 'f1',
    type: 'arrow',
    x: 100,
    y: 100,
    w: 60,
    h: 40,
    rotation: 0,
    color: 'blue',
    points: [
      [100, 100],
      [160, 140],
    ],
  }
  const { calls, board, send, land } = mount(() => ({ body: snapshot([flight], 5) }))
  send(board, 'ready')
  await land()
  const stage = document.querySelector('.wb-stage') as HTMLElement
  fireEvent.pointerDown(stage, { button: 0, pointerId: 1, clientX: 100, clientY: 100 })
  fireEvent.pointerMove(stage, { pointerId: 1, clientX: 120, clientY: 100 })
  fireEvent.pointerUp(stage, { pointerId: 1, clientX: 120, clientY: 100 })
  await land()
  expect(opsOf(calls)).toEqual([
    {
      op: 'update',
      id: 'f1',
      set: {
        x: 120,
        y: 100,
        points: [
          [120, 100],
          [180, 140],
        ],
      },
    },
  ])
  fireEvent.keyDown(stage, { key: 'ArrowRight' })
  await land()
  expect(opsOf(calls)[1]).toEqual({
    op: 'update',
    id: 'f1',
    set: {
      x: 121,
      y: 100,
      points: [
        [121, 100],
        [181, 140],
      ],
    },
  })
})

it('selects a turned shape where it is drawn, with its handles at the turned corners', async () => {
  const turned: WhiteboardShape = {
    id: 'r1',
    type: 'rect',
    x: 100,
    y: 100,
    w: 100,
    h: 20,
    rotation: 90,
    color: 'green',
  }
  const { calls, board, send, land } = mount(() => ({ body: snapshot([turned], 5) }))
  send(board, 'ready')
  await land()
  const stage = document.querySelector('.wb-stage') as HTMLElement
  fireEvent.pointerDown(stage, { button: 0, pointerId: 1, clientX: 150, clientY: 70 })
  fireEvent.pointerUp(stage, { pointerId: 1, clientX: 150, clientY: 70 })
  await land()
  expect(
    [...document.querySelectorAll('.wb-handle')].map((el) => `${el.getAttribute('x')},${el.getAttribute('y')}`),
  ).toEqual(['155,55', '155,155', '135,55', '135,155'])
  fireEvent.pointerDown(stage, { button: 0, pointerId: 2, clientX: 150, clientY: 70 })
  fireEvent.pointerMove(stage, { pointerId: 2, clientX: 150, clientY: 90 })
  fireEvent.pointerUp(stage, { pointerId: 2, clientX: 150, clientY: 90 })
  await land()
  expect(opsOf(calls)).toEqual([{ op: 'update', id: 'r1', set: { x: 100, y: 120 } }])
})

it('takes the release position into a stroke that no move reported', async () => {
  const { calls, board, send, land } = mount()
  send(board, 'ready')
  await land()
  fireEvent.click(screen.getByRole('button', { name: 'Arrow' }))
  const stage = document.querySelector('.wb-stage') as HTMLElement
  fireEvent.pointerDown(stage, { button: 0, pointerId: 1, clientX: 200, clientY: 200 })
  fireEvent.pointerUp(stage, { pointerId: 1, clientX: 260, clientY: 240 })
  await land()
  const ops = opsOf(calls)
  expect(ops).toHaveLength(1)
  expect(ops[0].shape?.points).toEqual([
    [200, 200],
    [260, 240],
  ])
})

it('lists the shapes for the keyboard and selects one without the pointer', async () => {
  const note: WhiteboardShape = { ...sticky('a1'), text: 'a sticky' }
  const word: WhiteboardShape = {
    id: 't1',
    type: 'text',
    x: 100,
    y: 100,
    w: 0,
    h: 0,
    rotation: 0,
    color: 'blue',
    text: 'launch day',
  }
  const { calls, board, send, land } = mount(() => ({ body: snapshot([note, word], 5) }))
  send(board, 'ready')
  await land()
  const list = screen.getByRole('list', { name: 'Shapes on the whiteboard' })
  expect(
    within(list)
      .getAllByRole('button')
      .map((b) => b.textContent),
  ).toEqual(['Sticky note: a sticky', 'Text: launch day'])
  const wordButton = within(list).getByRole('button', { name: 'Text: launch day' })
  fireEvent.click(wordButton)
  await land()
  expect(wordButton.getAttribute('aria-pressed')).toBe('true')
  const stage = document.querySelector('.wb-stage') as HTMLElement
  fireEvent.keyDown(stage, { key: 'ArrowRight' })
  fireEvent.keyDown(stage, { key: 'Delete' })
  await land()
  expect(opsOf(calls)).toEqual([
    { op: 'update', id: 't1', set: { x: 101, y: 100 } },
    { op: 'delete', id: 't1' },
  ])
})

const opsOf = (calls: ReadonlyArray<{ method: string; path: string; body: unknown }>): WhiteboardOp[] => {
  const posts = calls.filter((c) => c.method === 'POST' && c.path.endsWith('/ops'))
  return posts.flatMap((c) => (c.body as { ops: WhiteboardOp[] }).ops)
}
