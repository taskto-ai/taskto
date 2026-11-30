// @vitest-environment jsdom

import { act, render, renderHook, screen } from '@testing-library/react'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { beginSession, endSession, resetSession } from '../session'
import { fakeFetch, fakeStreams } from '../test/fakes'
import { CursorLayer } from './CursorLayer'
import { PresenceBar } from './PresenceBar'
import { CURSOR_IDLE_MS, EMPTY_PRESENCE, reduce } from './presence'
import { RECONNECT_MS, usePresence } from './usePresence'

const ana = { user: 1, name: 'Ana', color: 'blue' }
const ben = { user: 2, name: 'Ben', color: 'amber' }
const LIVE = '/api/workspaces/1/spaces/2/whiteboards/plan.whiteboard.json/live'
const CURSOR = '/api/workspaces/1/spaces/2/whiteboards/plan.whiteboard.json/cursor'

describe('the presence reducer', () => {
  const here = reduce(EMPTY_PRESENCE, { type: 'presence', data: { members: [ana, ben] } }, 1, 0)

  it('takes the list on connect, joins and leaves', () => {
    expect(here.members.map((m) => m.name)).toEqual(['Ana', 'Ben'])
    const joined = reduce(here, { type: 'join', data: { user: 3, name: 'Cy', color: 'teal' } }, 1, 0)
    expect(joined.members).toHaveLength(3)
    const left = reduce(joined, { type: 'leave', data: { user: 3 } }, 1, 0)
    expect(left.members).toHaveLength(2)
  })

  it('takes a list that arrives in parts as one, and knows no one until the last part', () => {
    const cy = { user: 3, name: 'Cy', color: 'teal' }
    const first = reduce(EMPTY_PRESENCE, { type: 'presence', data: { members: [ana, ben], last: false } }, 1, 0)
    expect(first.members).toEqual([])
    expect(reduce(first, { type: 'cursor', data: { user: 2, x: 5, y: 6 } }, 1, 10).cursors).toEqual([])
    const second = reduce(first, { type: 'presence', data: { members: [cy], last: false } }, 1, 0)
    expect(second.members).toEqual([])
    const done = reduce(second, { type: 'presence', data: { members: [], last: true } }, 1, 0)
    expect(done.members.map((m) => m.name)).toEqual(['Ana', 'Ben', 'Cy'])
    expect(done.arriving).toBeUndefined()
    expect(reduce(done, { type: 'cursor', data: { user: 3, x: 5, y: 6 } }, 1, 10).cursors).toHaveLength(1)
  })

  it('starts a new list from nothing after a resync cut the old one short', () => {
    const cut = reduce(EMPTY_PRESENCE, { type: 'presence', data: { members: [ana], last: false } }, 1, 0)
    const again = reduce(
      reduce(cut, { type: 'resync' }, 1, 0),
      { type: 'presence', data: { members: [ben], last: true } },
      1,
      0,
    )
    expect(again.members.map((m) => m.name)).toEqual(['Ben'])
  })

  it("draws another member's cursor, never mine, and never a stranger's", () => {
    expect(reduce(here, { type: 'cursor', data: { user: 2, x: 5, y: 6 } }, 1, 10).cursors).toEqual([
      { user: 2, x: 5, y: 6, at: 10 },
    ])
    expect(reduce(here, { type: 'cursor', data: { user: 1, x: 5, y: 6 } }, 1, 10).cursors).toEqual([])
    expect(reduce(here, { type: 'cursor', data: { user: 9, x: 5, y: 6 } }, 1, 10).cursors).toEqual([])
    expect(reduce(here, { type: 'cursor', data: { user: 2, x: 'a', y: 6 } }, 1, 10).cursors).toEqual([])
  })

  it('removes the cursor of a person who leaves and everything on a resync', () => {
    const moved = reduce(here, { type: 'cursor', data: { user: 2, x: 5, y: 6 } }, 1, 10)
    expect(reduce(moved, { type: 'leave', data: { user: 2 } }, 1, 11).cursors).toEqual([])
    expect(reduce(moved, { type: 'resync' }, 1, 11)).toEqual(EMPTY_PRESENCE)
  })

  it('refuses a member with a colour outside the label roles', () => {
    const odd = reduce(EMPTY_PRESENCE, { type: 'join', data: { user: 4, name: 'X', color: 'url(x)' } }, 1, 0)
    expect(odd.members).toEqual([])
  })
})

describe('the presence bar and the cursor layer', () => {
  it('names each person who is here and folds the rest into a count', () => {
    const many = Array.from({ length: 7 }, (_, i) => ({ user: i + 1, name: `Person ${i}`, color: 'blue' as const }))
    render(<PresenceBar members={many} />)
    expect(screen.getByRole('list', { name: 'People on this whiteboard' })).toBeTruthy()
    expect(screen.getAllByRole('listitem')).toHaveLength(5)
    expect(screen.getByLabelText('3 more')).toBeTruthy()
    expect(screen.getByTitle('Person 0 is here')).toBeTruthy()
  })

  it('draws a named cursor in the colour of its person and marks it idle', () => {
    const { container, rerender } = render(
      <CursorLayer
        cursors={[{ user: 2, x: 10, y: 20, at: 0 }]}
        members={[{ user: 2, name: 'Ben', color: 'amber' }]}
        now={0}
        view={{ x: 0, y: 0, scale: 2 }}
      />,
    )
    const cursor = container.querySelector('.wb-cursor') as HTMLElement
    expect(cursor.textContent).toBe('Ben')
    expect(cursor.className).toContain('ui-hue-amber')
    expect(cursor.style.getPropertyValue('--wb-x')).toBe('20px')
    expect(cursor.dataset.idle).toBe('false')
    rerender(
      <CursorLayer
        cursors={[{ user: 2, x: 10, y: 20, at: 0 }]}
        members={[{ user: 2, name: 'Ben', color: 'amber' }]}
        now={CURSOR_IDLE_MS}
      />,
    )
    expect((container.querySelector('.wb-cursor') as HTMLElement).dataset.idle).toBe('true')
  })
})

describe('usePresence', () => {
  beforeEach(() => {
    vi.useFakeTimers()
    beginSession(1)
  })
  afterEach(() => {
    vi.useRealTimers()
    resetSession()
    vi.unstubAllGlobals()
  })

  const mount = () => {
    const calls = fakeFetch({ [`POST ${CURSOR}`]: { status: 204 } })
    const streams = fakeStreams()
    const view = renderHook(() => usePresence({ liveUrl: LIVE, cursorUrl: CURSOR, factory: streams.factory }))
    const source = streams.sources[0]
    const send = (type: string, data?: unknown) => act(() => source.send({ seq: 1, type, data }))
    return { calls, streams, view, source, send }
  }

  it('shows who is here and where their pointers are, and fades an idle one after 5 seconds', () => {
    const { view, send } = mount()
    send('presence', { members: [ana, ben] })
    send('cursor', { user: 2, x: 5, y: 6 })
    expect(view.result.current.members).toHaveLength(2)
    expect(view.result.current.cursors).toHaveLength(1)
    act(() => vi.advanceTimersByTime(CURSOR_IDLE_MS - 1000))
    expect(view.result.current.now - view.result.current.cursors[0].at).toBeLessThan(CURSOR_IDLE_MS)
    act(() => vi.advanceTimersByTime(1000))
    expect(view.result.current.now - view.result.current.cursors[0].at).toBeGreaterThanOrEqual(CURSOR_IDLE_MS)
    send('cursor', { user: 2, x: 7, y: 6 })
    expect(view.result.current.now - view.result.current.cursors[0].at).toBe(0)
    send('leave', { user: 2 })
    expect(view.result.current.cursors).toEqual([])
  })

  it('shows no one until the last part of a list sent in parts has arrived, then all of them', () => {
    const { view, send } = mount()
    send('presence', { members: [ana], last: false })
    send('cursor', { user: 2, x: 5, y: 6 })
    expect(view.result.current.members).toEqual([])
    expect(view.result.current.cursors).toEqual([])
    send('presence', { members: [ben], last: true })
    expect(view.result.current.members.map((m) => m.name)).toEqual(['Ana', 'Ben'])
    send('cursor', { user: 2, x: 5, y: 6 })
    expect(view.result.current.cursors).toHaveLength(1)
  })

  it('sends at most ten positions a second, the latest last', () => {
    const { calls, view } = mount()
    for (let i = 0; i < 50; i++) {
      act(() => view.result.current.sendCursor(i, i))
      act(() => vi.advanceTimersByTime(20))
    }
    act(() => vi.advanceTimersByTime(200))
    const posts = calls.filter((c) => c.method === 'POST')
    expect(posts.length).toBeLessThanOrEqual(11)
    expect(posts.length).toBeGreaterThan(5)
    expect(posts.at(-1)?.body).toEqual({ x: 49, y: 49 })
  })

  it('drops everyone when the stream drops and asks again later', () => {
    const { streams, view, source, send } = mount()
    send('presence', { members: [ana, ben] })
    act(() => source.fail(true))
    expect(view.result.current.members).toEqual([])
    act(() => vi.advanceTimersByTime(RECONNECT_MS))
    expect(streams.sources).toHaveLength(2)
  })

  it('stops its stream, forgets everyone and posts nothing once the person signs out', () => {
    const { calls, streams, view, source, send } = mount()
    send('presence', { members: [ana, ben] })
    act(() => view.result.current.sendCursor(1, 1))
    act(() => view.result.current.sendCursor(2, 2))
    const before = calls.length
    act(() => endSession())
    expect(source.closed).toBe(true)
    expect(view.result.current.members).toEqual([])
    act(() => vi.advanceTimersByTime(1000))
    act(() => view.result.current.sendCursor(3, 3))
    act(() => vi.advanceTimersByTime(1000))
    expect(calls.length).toBe(before)
    expect(streams.sources).toHaveLength(1)
  })

  it("does not carry one person's pointer to the next account that signs in", () => {
    const { calls, streams, view, source, send } = mount()
    send('presence', { members: [ana, ben] })
    act(() => view.result.current.sendCursor(1, 1))
    act(() => view.result.current.sendCursor(2, 2))
    const before = calls.length
    act(() => beginSession(7))
    expect(source.closed).toBe(true)
    act(() => vi.advanceTimersByTime(1000))
    expect(calls.length).toBe(before)
    send('presence', { members: [ana, ben] })
    expect(view.result.current.members).toEqual([])
    expect(streams.sources).toHaveLength(1)
  })

  it('closes its stream and sends nothing after the board is left', () => {
    const { calls, view, source } = mount()
    act(() => view.result.current.sendCursor(1, 1))
    act(() => view.result.current.sendCursor(2, 2))
    const before = calls.length
    view.unmount()
    act(() => vi.advanceTimersByTime(1000))
    expect(source.closed).toBe(true)
    expect(calls.length).toBe(before)
  })
})
