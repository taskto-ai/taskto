// @vitest-environment jsdom

import { afterEach, expect, test, vi } from 'vitest'
import { whiteboardOps, whiteboardSnapshot } from '../api'
import { fakeFetch } from '../test/fakes'

afterEach(() => {
  vi.unstubAllGlobals()
})

test('the snapshot comes from the whiteboard route, a GET that stores nothing', async () => {
  const calls = fakeFetch({
    'GET /api/workspaces/1/spaces/2/whiteboards/plan.whiteboard.json': {
      body: {
        version: 1,
        shapes: [{ id: 'one', type: 'sticky', x: 10, y: 20, w: 5, h: 5, rotation: 0, text: 'hi', color: 'amber' }],
        seq: 7,
        discarded: 0,
      },
    },
  })
  const snap = await whiteboardSnapshot('/api/workspaces/1/spaces/2/whiteboards/plan.whiteboard.json')
  expect(snap).toEqual({
    version: 1,
    shapes: [{ id: 'one', type: 'sticky', x: 10, y: 20, w: 5, h: 5, rotation: 0, text: 'hi', color: 'amber' }],
    seq: 7,
    discarded: 0,
  })
  expect(calls).toHaveLength(1)
  expect(calls[0].method).toBe('GET')
})

test('a batch is posted to the ops route as one JSON body, and the reply carries the new seq', async () => {
  const calls = fakeFetch({
    'POST /api/workspaces/1/spaces/2/whiteboards/plan.whiteboard.json/ops': { body: { seq: 9 } },
  })
  const reply = await whiteboardOps('/api/workspaces/1/spaces/2/whiteboards/plan.whiteboard.json/ops', [
    { op: 'add', shape: { id: 'two', type: 'rect', x: 0, y: 0, w: 1, h: 1, rotation: 0, color: 'blue' } },
    { op: 'update', id: 'one', set: { x: 3 } },
  ])
  expect(reply).toEqual({ seq: 9 })
  expect(calls[0].method).toBe('POST')
  expect(calls[0].body).toEqual({
    ops: [
      { op: 'add', shape: { id: 'two', type: 'rect', x: 0, y: 0, w: 1, h: 1, rotation: 0, color: 'blue' } },
      { op: 'update', id: 'one', set: { x: 3 } },
    ],
  })
  expect(calls[0].headers['content-type']).toBe('application/json')
})
