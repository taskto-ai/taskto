// @vitest-environment jsdom

import { act, renderHook } from '@testing-library/react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import type { WhiteboardOp, WhiteboardShape } from '../api'
import { beginSession, endSession, resetSession } from '../session'
import { fakeFetch, fakeStreams } from '../test/fakes'
import { useBoard } from './useBoard'
import { RECONNECT_MS } from './usePresence'

const SNAP = '/api/workspaces/1/spaces/2/whiteboards/plan.whiteboard.json'
const OPS = `${SNAP}/ops`
const LIVE = `${SNAP}/live`
const RETRY_WINDOW = RECONNECT_MS * 4

const sticky = (id: string): WhiteboardShape => ({
  id,
  type: 'sticky',
  x: 0,
  y: 0,
  w: 120,
  h: 80,
  rotation: 0,
  color: 'amber',
})
const add = (id: string): WhiteboardOp => ({ op: 'add', shape: sticky(id) })

type Snapshot = { version: number; shapes: WhiteboardShape[]; seq: number; discarded: number }
const snapshot = (shapes: WhiteboardShape[], seq: number, discarded = 0): Snapshot => ({
  version: 1,
  shapes,
  seq,
  discarded,
})

describe('useBoard', () => {
  beforeEach(() => {
    vi.useFakeTimers()
    beginSession(1)
  })
  afterEach(() => {
    vi.useRealTimers()
    resetSession()
    vi.unstubAllGlobals()
  })

  const mount = (
    snapAnswer: () => { status?: number; body?: unknown },
    opsAnswer: (call: { body: unknown }) => { status?: number; body?: unknown } = () => ({ body: { seq: 6 } }),
  ) => {
    const calls = fakeFetch({
      [`GET ${SNAP}`]: () => snapAnswer(),
      [`POST ${OPS}`]: (call) => opsAnswer(call),
    })
    const streams = fakeStreams()
    const view = renderHook(() => useBoard({ snapshotUrl: SNAP, opsUrl: OPS, liveUrl: LIVE, factory: streams.factory }))
    const source = () => streams.sources.at(-1) as (typeof streams.sources)[number]
    const send = (type: string, data?: unknown) => act(() => source().send({ type, data }))
    const land = async () => {
      await act(async () => {})
    }
    return { calls, streams, view, source, send, land }
  }

  it('reads the snapshot after ready and applies the batches that follow, above its seq', async () => {
    const { view, send, land } = mount(() => ({ body: snapshot([sticky('a1')], 5) }))
    send('ready')
    await land()
    expect(view.result.current.status).toBe('live')
    expect(view.result.current.shapes.map((s) => s.id)).toEqual(['a1'])
    expect(view.result.current.seq).toBe(5)
    send('ops', { seq: 6, ops: [add('b2')] })
    expect(view.result.current.shapes.map((s) => s.id)).toEqual(['a1', 'b2'])
    expect(view.result.current.seq).toBe(6)
    send('ops', { seq: 6, ops: [add('c3')] })
    expect(view.result.current.shapes.map((s) => s.id)).toEqual(['a1', 'b2'])
  })

  it('holds the batches that arrive while the snapshot is being read and applies them after it', async () => {
    const { view, send, land } = mount(() => ({ body: snapshot([sticky('a1')], 5) }))
    send('ready')
    send('ops', { seq: 6, ops: [add('b2')] })
    send('ops', { seq: 7, ops: [{ op: 'update', id: 'a1', set: { x: 9 } }] })
    await land()
    expect(view.result.current.shapes.map((s) => s.id)).toEqual(['a1', 'b2'])
    expect(view.result.current.shapes[0].x).toBe(9)
    expect(view.result.current.seq).toBe(7)
  })

  it('tells the person the board was replaced, re-reads it and keeps what changed meanwhile', async () => {
    let read = 0
    const { calls, view, send, land } = mount(
      () => {
        read++
        return { body: read === 1 ? snapshot([sticky('a1')], 5) : snapshot([sticky('z9')], 8, 2) }
      },
      () => ({ body: { seq: 10 } }),
    )
    send('ready')
    await land()
    send('replaced', { seq: 8, discarded: 2 })
    expect(view.result.current.replaced).toEqual({ seq: 8, discarded: 2 })
    send('ops', { seq: 9, ops: [add('b2')] })
    await land()
    expect(view.result.current.shapes.map((s) => s.id)).toEqual(['z9', 'b2'])
    expect(view.result.current.seq).toBe(9)
    expect(calls.filter((c) => c.method === 'GET')).toHaveLength(2)
    act(() => view.result.current.clearNotices())
    expect(view.result.current.replaced).toBeNull()
  })

  it('applies a batch as it is sent, keeps what the stream echoes back and undoes it when refused', async () => {
    let refused = false
    let shapes = ['a1']
    let seq = 5
    const { calls, view, land, send } = mount(
      () => ({ body: snapshot(shapes.map(sticky), seq) }),
      (call) => {
        if (refused) return { status: 400, body: { error: 'not a whiteboard', code: 'whiteboard_invalid' } }
        const op = (call.body as { ops: [{ shape?: { id?: string } }] }).ops[0]
        shapes = [...shapes, op.shape?.id ?? '']
        seq += 1
        return { body: { seq } }
      },
    )
    send('ready')
    await land()
    act(() => view.result.current.send([add('b2')]))
    expect(view.result.current.shapes.map((s) => s.id)).toEqual(['a1', 'b2'])
    await land()
    expect(view.result.current.refused).toBeNull()
    send('ops', { seq: 6, ops: [add('b2')] })
    expect(view.result.current.shapes.map((s) => s.id)).toEqual(['a1', 'b2'])
    expect(view.result.current.seq).toBe(6)
    refused = true
    act(() => view.result.current.send([add('c3')]))
    expect(view.result.current.shapes.map((s) => s.id)).toEqual(['a1', 'b2', 'c3'])
    await land()
    expect(view.result.current.refused?.code).toBe('whiteboard_invalid')
    expect(view.result.current.shapes.map((s) => s.id)).toEqual(['a1', 'b2'])
    expect(calls.filter((c) => c.method === 'GET')).toHaveLength(2)
  })

  it('keeps another person’s earlier batch even when its own reply lands first', async () => {
    const { view, land, send } = mount(
      () => ({ body: snapshot([sticky('a1')], 5) }),
      () => ({ body: { seq: 7 } }),
    )
    send('ready')
    await land()
    act(() => view.result.current.send([add('b2')]))
    await land()
    send('ops', { seq: 6, ops: [{ op: 'update', id: 'a1', set: { x: 40 } }] })
    send('ops', { seq: 7, ops: [add('b2')] })
    await land()
    expect(view.result.current.shapes.map((s) => s.id)).toEqual(['a1', 'b2'])
    expect(view.result.current.shapes.find((s) => s.id === 'a1')?.x).toBe(40)
    expect(view.result.current.seq).toBe(7)
  })

  it('drops the read it had in flight when the document is replaced under it', async () => {
    let reads = 0
    const { calls, view, send, land } = mount(() => {
      reads++
      return { body: reads === 1 ? snapshot([sticky('a1')], 5) : snapshot([sticky('z9')], 8) }
    })
    send('ready')
    send('replaced', { seq: 8, discarded: 0 })
    await land()
    await land()
    expect(view.result.current.shapes.map((s) => s.id)).toEqual(['z9'])
    expect(view.result.current.replaced).toEqual({ seq: 8, discarded: 0 })
    expect(calls.filter((c) => c.method === 'GET')).toHaveLength(2)
  })

  it('still tells the person their batch was refused when the document is replaced under a read', async () => {
    const { calls, view, send, land } = mount(
      () => ({ body: snapshot([sticky('z9')], 8) }),
      () => ({ status: 400, body: { error: 'not a whiteboard', code: 'whiteboard_invalid' } }),
    )
    send('ready')
    act(() => view.result.current.send([add('b2')]))
    send('replaced', { seq: 8, discarded: 0 })
    await land()
    await land()
    await land()
    expect(view.result.current.refused?.code).toBe('whiteboard_invalid')
    expect(view.result.current.shapes.map((s) => s.id)).toEqual(['z9'])
    expect(calls.filter((c) => c.method === 'GET')).toHaveLength(3)
  })

  it('reopens the stream and re-reads the snapshot when the stream drops or falls behind', async () => {
    const { streams, view, source, send, land } = mount(() => ({ body: snapshot([sticky('a1')], 5) }))
    send('ready')
    await land()
    act(() => source().fail(true))
    expect(view.result.current.status).toBe('retrying')
    act(() => vi.advanceTimersByTime(RECONNECT_MS))
    expect(streams.sources).toHaveLength(2)
    send('ready')
    await land()
    expect(view.result.current.status).toBe('live')
    send('ops', { seq: 6, ops: [{ op: 'update', id: 'a1', set: { x: 1 } }] })
    send('resync')
    act(() => vi.advanceTimersByTime(RECONNECT_MS))
    expect(streams.sources).toHaveLength(3)
    send('ready')
    await land()
    expect(view.result.current.shapes.map((s) => s.id)).toEqual(['a1'])
  })

  it('asks again rather than guess when an event is not what the server sends', async () => {
    const { streams, send, land } = mount(() => ({ body: snapshot([sticky('a1')], 5) }))
    send('ready')
    await land()
    send('ops', { seq: 6, ops: [{ op: 'add' }] })
    act(() => vi.advanceTimersByTime(RECONNECT_MS))
    expect(streams.sources).toHaveLength(2)
    send('ready')
    await land()
  })

  it('says the board is gone when the document no longer reads as one, and stops asking', async () => {
    const { streams, view, send, land } = mount(() => ({
      status: 404,
      body: { error: 'not found', code: 'doc_not_found' },
    }))
    send('ready')
    await land()
    expect(view.result.current.status).toBe('gone')
    expect(streams.sources[0].closed).toBe(true)
    act(() => vi.advanceTimersByTime(RETRY_WINDOW))
    expect(streams.sources).toHaveLength(1)
  })

  it('says the file is not a board the app can draw, and stops asking', async () => {
    const { streams, view, send, land } = mount(() => ({
      status: 400,
      body: { error: 'not a whiteboard', code: 'whiteboard_invalid' },
    }))
    send('ready')
    await land()
    expect(view.result.current.status).toBe('invalid')
    expect(streams.sources[0].closed).toBe(true)
  })

  it('tells the person from a re-read what they missed offline, never on the first read', async () => {
    let read = 0
    const { view, source, send, land } = mount(() => {
      read++
      return { body: read === 1 ? snapshot([sticky('a1')], 5, 3) : snapshot([sticky('z9')], 8, 2) }
    })
    send('ready')
    await land()
    expect(view.result.current.replaced).toBeNull()
    act(() => source().fail(true))
    act(() => vi.advanceTimersByTime(RECONNECT_MS))
    send('ready')
    await land()
    expect(view.result.current.shapes.map((s) => s.id)).toEqual(['z9'])
    expect(view.result.current.replaced).toEqual({ seq: 8, discarded: 2 })
  })

  it('closes its stream and sends nothing once the person signs out', async () => {
    const { calls, streams, view, send, land } = mount(() => ({ body: snapshot([sticky('a1')], 5) }))
    send('ready')
    await land()
    const before = calls.length
    act(() => endSession())
    expect(streams.sources[0].closed).toBe(true)
    act(() => view.result.current.send([add('b2')]))
    await land()
    act(() => vi.advanceTimersByTime(RETRY_WINDOW))
    expect(calls.length).toBe(before)
    expect(streams.sources).toHaveLength(1)
  })
})
