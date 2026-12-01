import { describe, expect, test } from 'vitest'
import type { WhiteboardOp, WhiteboardShape } from '../api'
import { applyOps, parseOpsEvent, parseReplacedEvent } from './ops'

const sticky = (id: string, over: Partial<WhiteboardShape> = {}): WhiteboardShape => ({
  id,
  type: 'sticky',
  x: 0,
  y: 0,
  w: 120,
  h: 80,
  rotation: 0,
  color: 'amber',
  ...over,
})

const shape = (id: string): WhiteboardOp => ({ op: 'add', shape: sticky(id) })

describe('applyOps', () => {
  test('adds a shape at the end, back to front, and a resent add changes nothing', () => {
    const afterAdd = applyOps([], [shape('a1')])
    expect(afterAdd).toHaveLength(1)
    const resent = applyOps(afterAdd, [shape('a1')])
    expect(resent).toHaveLength(1)
    expect(resent[0]).toEqual(afterAdd[0])
  })

  test('sets only the named properties, and an update for a missing shape does nothing', () => {
    const board = applyOps([], [shape('a1')])
    const moved = applyOps(board, [{ op: 'update', id: 'a1', set: { x: 10, text: 'Ship it' } }])
    expect(moved[0].x).toBe(10)
    expect(moved[0].text).toBe('Ship it')
    expect(moved[0].w).toBe(120)
    expect(applyOps(board, [{ op: 'update', id: 'gone', set: { x: 1 } }])).toEqual(board)
  })

  test('deletes a shape, and a delete for a missing shape does nothing', () => {
    const board = applyOps([], [shape('a1'), shape('b2')])
    expect(applyOps(board, [{ op: 'delete', id: 'a1' }]).map((s) => s.id)).toEqual(['b2'])
    expect(applyOps(board, [{ op: 'delete', id: 'gone' }])).toEqual(board)
  })

  test('moves a shape to the front or the back, and order for a missing shape does nothing', () => {
    const board = applyOps([], [shape('a1'), shape('b2'), shape('c3')])
    expect(applyOps(board, [{ op: 'order', id: 'a1', to: 'front' }]).map((s) => s.id)).toEqual(['b2', 'c3', 'a1'])
    expect(applyOps(board, [{ op: 'order', id: 'c3', to: 'back' }]).map((s) => s.id)).toEqual(['c3', 'a1', 'b2'])
    expect(applyOps(board, [{ op: 'order', id: 'gone', to: 'front' }])).toEqual(board)
  })

  test('applies a batch in order and all at once', () => {
    const batch: WhiteboardOp[] = [
      shape('a1'),
      { op: 'update', id: 'a1', set: { color: 'blue' } },
      { op: 'order', id: 'a1', to: 'back' },
      shape('b2'),
      { op: 'delete', id: 'b2' },
    ]
    expect(applyOps([], batch)).toEqual([sticky('a1', { color: 'blue' })])
  })
})

describe('the live events', () => {
  test('parses an ops event with its batch', () => {
    expect(parseOpsEvent({ seq: 3, ops: [shape('a1')] })).toEqual({ seq: 3, ops: [shape('a1')] })
    expect(parseOpsEvent({ seq: 3, ops: [] })).toEqual({ seq: 3, ops: [] })
    expect(
      parseOpsEvent({
        seq: 3,
        ops: [
          { op: 'add', shape: sticky('a1', { text: 'Ship it' }) },
          {
            op: 'add',
            shape: sticky('p1', {
              points: [
                [0, 0],
                [1, 2],
              ],
            }),
          },
        ],
      }),
    ).toEqual({
      seq: 3,
      ops: [
        { op: 'add', shape: sticky('a1', { text: 'Ship it' }) },
        {
          op: 'add',
          shape: sticky('p1', {
            points: [
              [0, 0],
              [1, 2],
            ],
          }),
        },
      ],
    })
  })

  test('refuses an ops event that is not what the server sends', () => {
    expect(parseOpsEvent(null)).toBeNull()
    expect(parseOpsEvent({ ops: [] })).toBeNull()
    expect(parseOpsEvent({ seq: '3', ops: [] })).toBeNull()
    expect(parseOpsEvent({ seq: 3, ops: {} })).toBeNull()
    expect(parseOpsEvent({ seq: 3, ops: [{ op: 'nope' }] })).toBeNull()
    expect(parseOpsEvent({ seq: 3, ops: [{ op: 'add' }] })).toBeNull()
    expect(parseOpsEvent({ seq: 3, ops: [{ op: 'update', id: 'a1', set: { id: 'b2' } }] })).toBeNull()
    expect(parseOpsEvent({ seq: 3, ops: [{ op: 'update', id: 'a1', set: { x: null } }] })).toBeNull()
    expect(parseOpsEvent({ seq: 3, ops: [{ op: 'add', shape: sticky('a1'), id: 'a1' }] })).toBeNull()
    expect(parseOpsEvent({ seq: 3, ops: [{ op: 'add', shape: { text: 42, ...sticky('a1') } }] })).toBeNull()
    expect(parseOpsEvent({ seq: 3, ops: [{ op: 'add', shape: { points: 'bad', ...sticky('a1') } }] })).toBeNull()
    expect(parseOpsEvent({ seq: 3, ops: [{ op: 'add', shape: { points: [[0, 0, 0]], ...sticky('a1') } }] })).toBeNull()
  })

  test('parses a replaced event with the count of dropped batches', () => {
    expect(parseReplacedEvent({ seq: 9, discarded: 2 })).toEqual({ seq: 9, discarded: 2 })
    expect(parseReplacedEvent({ seq: 9 })).toBeNull()
    expect(parseReplacedEvent({ seq: '9', discarded: 2 })).toBeNull()
  })
})
