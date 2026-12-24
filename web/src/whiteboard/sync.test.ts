// @vitest-environment jsdom

import { afterEach, beforeEach, expect, test, vi } from 'vitest'
import type { WhiteboardOp } from '../api'
import { beginSession, resetSession } from '../session'
import { fakeFetch, fakeStreams } from '../test/fakes'
import type { LocalElement, Props } from './scene'
import { type BoardState, BoardSync, BUSY_WAIT_MS, type Editor, SEND_EVERY_MS } from './sync'
import { RECONNECT_MS } from './usePresence'

const SNAP = '/api/workspaces/1/spaces/2/whiteboards/plan.whiteboard.json'
const OPS = `${SNAP}/ops`
type Answer = { status?: number; body?: unknown }

const box = (id: string, more: Props = {}) =>
  ({
    id,
    type: 'rectangle',
    x: 0,
    y: 0,
    width: 5,
    height: 5,
    index: `a${id}`,
    boundElements: [],
    version: 1,
    versionNonce: 1,
    updated: 1,
    ...more,
  }) as unknown as LocalElement & Props

beforeEach(() => {
  vi.useFakeTimers()
  beginSession(1)
})
afterEach(() => {
  vi.useRealTimers()
  resetSession()
  vi.unstubAllGlobals()
})

const settle = () => vi.advanceTimersByTimeAsync(0)

function start(options: { canWrite?: boolean; answer?: (ops: WhiteboardOp[], n: number) => Answer } = {}) {
  const server = {
    elements: [box('1')] as unknown[],
    seq: 5,
    discarded: 0,
    snapshot: 200,
    version: 2,
    code: 'internal',
  }
  const sent: WhiteboardOp[][] = []
  const calls = fakeFetch({
    [`GET ${SNAP}?format=2`]: () =>
      server.snapshot === 200
        ? {
            body: {
              version: server.version,
              elements: server.elements,
              appState: {},
              seq: server.seq,
              discarded: server.discarded,
            },
          }
        : { status: server.snapshot, body: { error: 'no', code: server.code } },
    [`POST ${OPS}`]: (call) => {
      const { ops } = call.body as { ops: WhiteboardOp[] }
      sent.push(ops)
      return options.answer?.(ops, sent.length) ?? { body: { seq: ++server.seq } }
    },
  })
  const streams = fakeStreams()
  const states: BoardState[] = []
  const scene = new Map<string, LocalElement & Props>()
  const editor: Editor = {
    restore: (elements) => elements as LocalElement[],
    read: () => ({ elements: [...scene.values()], view: {}, unfinished: new Set() }),
    write: (changes) => {
      for (const change of changes) {
        const have = scene.get(change.id) as LocalElement & Props
        const set = 'set' in change ? change.set : 'remove' in change ? { isDeleted: true } : change.add
        scene.set(change.id, { ...have, ...set })
      }
    },
  }
  const sync = new BoardSync({
    snapshotUrl: SNAP,
    opsUrl: OPS,
    liveUrl: `${SNAP}/live`,
    canWrite: options.canWrite ?? true,
    factory: streams.factory,
    onState: (state) => states.push(state),
  })
  const hear = (type: string, data?: unknown) => streams.sources.at(-1)?.send({ type, data })
  const open = async () => {
    if (!states.at(-1)?.opening) {
      hear('ready')
      await settle()
    }
    const elements = (states.at(-1)?.opening?.elements ?? []) as Array<LocalElement & Props>
    for (const element of elements) scene.set(element.id, { ...element })
    sync.attach(editor, elements)
  }
  const edit = (id: string, set: Props) => {
    const have = scene.get(id) ?? box(id)
    scene.set(id, { ...have, ...set, version: Number(have.version) + 1 })
    sync.changed()
  }
  const reads = () => calls.filter((call) => call.method === 'GET').length
  return {
    server,
    sent,
    streams,
    states,
    scene,
    sync,
    hear,
    open,
    edit,
    reads,
    state: () => states.at(-1) as BoardState,
  }
}

test('opening a board sends nothing', async () => {
  const board = start()
  await board.open()
  board.sync.changed()
  await vi.advanceTimersByTimeAsync(5000)
  expect(board.state().status).toBe('live')
  expect(board.sent).toEqual([])
})

test('a change is sent once, and the next waits for its echo', async () => {
  const board = start()
  await board.open()
  board.edit('1', { x: 1 })
  await vi.advanceTimersByTimeAsync(SEND_EVERY_MS)
  expect(board.sent).toHaveLength(1)
  board.edit('1', { x: 2 })
  await vi.advanceTimersByTimeAsync(1000)
  expect(board.sent).toHaveLength(1)
  board.hear('ops', { seq: 6, ops: board.sent[0] })
  await vi.advanceTimersByTimeAsync(SEND_EVERY_MS)
  expect(board.sent[1]).toMatchObject([{ op: 'update', id: '1', set: { x: 2 } }])
  expect(board.scene.get('1')?.x).toBe(2)
})

test('another person’s change lands beside one not sent yet', async () => {
  const board = start()
  await board.open()
  board.edit('1', { x: 1 })
  board.hear('ops', { seq: 6, ops: [{ op: 'update', id: '1', set: { x: 9, y: 9 } }] })
  expect(board.scene.get('1')).toMatchObject({ x: 1, y: 9 })
  await vi.advanceTimersByTimeAsync(SEND_EVERY_MS)
  expect(board.sent[0]).toMatchObject([{ op: 'update', id: '1', set: { x: 1 } }])
})

test('what arrives while the canvas is loading is in it when it opens', async () => {
  const board = start()
  board.hear('ready')
  await settle()
  board.hear('ops', { seq: 6, ops: [{ op: 'add', element: box('2') }] })
  await board.open()
  expect([...board.scene.keys()]).toEqual(['1', '2'])
  expect(board.sent).toEqual([])
})

test('a change made while the connection is lost is sent when it returns, and nobody’s is lost', async () => {
  const board = start()
  await board.open()
  board.hear('resync')
  expect(board.state().status).toBe('retrying')
  board.edit('1', { x: 3 })
  await vi.advanceTimersByTimeAsync(SEND_EVERY_MS)
  expect(board.sent).toEqual([])
  expect(board.sync.unsaved()).toBe(true)
  board.server.elements = [box('1', { y: 8 }), box('2')]
  board.server.seq = 9
  await vi.advanceTimersByTimeAsync(RECONNECT_MS)
  board.hear('ready')
  await vi.advanceTimersByTimeAsync(SEND_EVERY_MS)
  expect(board.scene.get('1')).toMatchObject({ x: 3, y: 8 })
  expect(board.scene.has('2')).toBe(true)
  expect(board.sent).toHaveLength(1)
  expect(board.sent[0]).toMatchObject([{ op: 'update', id: '1', set: { x: 3 } }])
})

test('another person’s later change to what was just sent is kept when the board is read again', async () => {
  const board = start()
  await board.open()
  board.edit('1', { x: 3 })
  await vi.advanceTimersByTimeAsync(SEND_EVERY_MS)
  board.server.elements = [box('1', { x: 40 })]
  board.server.seq = 7
  board.hear('reload', { seq: 7 })
  await vi.advanceTimersByTimeAsync(1000)
  expect(board.scene.get('1')?.x).toBe(40)
  expect(board.sent).toHaveLength(1)
})

test('one refused operation is found, undone and told, and the rest is kept', async () => {
  const refuse = { status: 400, body: { error: 'no', code: 'whiteboard_invalid' } }
  let seq = 5
  const board = start({
    answer: (ops) => (ops.some((op) => op.op === 'add' && op.element.id === '3') ? refuse : { body: { seq: ++seq } }),
  })
  await board.open()
  for (const id of ['2', '3', '4']) board.edit(id, {})
  for (let i = 0; i < 12; i++) {
    await vi.advanceTimersByTimeAsync(SEND_EVERY_MS)
    const last = board.sent.at(-1) ?? []
    if (!last.some((op) => op.op === 'add' && op.element.id === '3')) board.hear('ops', { seq, ops: last })
  }
  expect(board.state().refused?.code).toBe('whiteboard_invalid')
  expect(board.scene.get('3')?.isDeleted).toBe(true)
  expect(board.scene.get('2')?.isDeleted).toBeUndefined()
  expect(board.scene.get('4')?.isDeleted).toBeUndefined()
  expect(board.sync.unsaved()).toBe(false)
})

test('a server that says to slow down is asked again later', async () => {
  const board = start({
    answer: (_, n) =>
      n === 1 ? { status: 429, body: { error: 'slow', code: 'whiteboard_rate_limited' } } : { body: { seq: 6 } },
  })
  await board.open()
  board.edit('1', { x: 1 })
  await vi.advanceTimersByTimeAsync(SEND_EVERY_MS)
  expect(board.sent).toHaveLength(1)
  await vi.advanceTimersByTimeAsync(BUSY_WAIT_MS)
  expect(board.sent).toHaveLength(2)
  expect(board.state().refused).toBeNull()
})

test('a person who may no longer write is told and sends nothing more', async () => {
  const board = start({ answer: () => ({ status: 403, body: { error: 'no', code: 'space_read_only' } }) })
  await board.open()
  board.edit('1', { x: 1 })
  await vi.advanceTimersByTimeAsync(SEND_EVERY_MS)
  expect(board.state()).toMatchObject({ readOnly: true, refused: { code: 'space_read_only' } })
  board.edit('1', { x: 2 })
  await vi.advanceTimersByTimeAsync(5000)
  expect(board.sent).toHaveLength(1)
})

test('a reader never sends, and still sees what others do', async () => {
  const board = start({ canWrite: false })
  await board.open()
  board.edit('1', { x: 1 })
  board.sync.detach()
  await vi.advanceTimersByTimeAsync(5000)
  expect(board.sent).toEqual([])
})

test('a document changed elsewhere is read again and told', async () => {
  const board = start()
  await board.open()
  board.server.elements = [box('9')]
  board.server.seq = 8
  board.hear('replaced', { seq: 8, discarded: 2 })
  await vi.advanceTimersByTimeAsync(1000)
  expect(board.state().replaced).toEqual({ seq: 8, discarded: 2 })
  expect(board.scene.get('1')?.isDeleted).toBe(true)
  expect(board.scene.has('9')).toBe(true)
  expect(board.sent).toEqual([])
  board.sync.clearNotices()
  expect(board.state().replaced).toBeNull()
})

test('closing the board sends what was not sent yet', async () => {
  const board = start()
  await board.open()
  board.edit('1', { x: 1 })
  board.sync.detach()
  board.sync.end()
  await vi.advanceTimersByTimeAsync(1000)
  expect(board.sent).toHaveLength(1)
  expect(board.sent[0]).toMatchObject([{ id: '1', set: { x: 1 } }])
})

test.each([
  [404, 'gone'],
  [400, 'invalid'],
])('a board that answers %i is never opened, so nothing can be saved over it', async (status, name) => {
  const board = start()
  board.server.snapshot = status
  board.hear('ready')
  await settle()
  expect(board.state()).toMatchObject({ status: name, opening: null })
  await vi.advanceTimersByTimeAsync(60_000)
  expect(board.reads()).toBe(1)
  expect(board.streams.sources).toHaveLength(1)
})

test.each([
  ['a server that no longer speaks this format', { snapshot: 400, code: 'whiteboard_outdated' }],
  ['the answer of an older server', { version: 1 }],
])('%s is told as another version, and nothing is opened', async (_, answer) => {
  const board = start()
  Object.assign(board.server, answer)
  board.hear('ready')
  await settle()
  expect(board.state()).toMatchObject({ status: 'outdated', opening: null })
  await vi.advanceTimersByTimeAsync(60_000)
  expect(board.reads()).toBe(1)
})

test.each(['whiteboard_outdated', 'invalid_json'])(
  'a batch refused with %s stops the board and undoes nothing on the canvas',
  async (code) => {
    const board = start({ answer: () => ({ status: 400, body: { error: 'no', code } }) })
    await board.open()
    board.edit('1', { x: 9 })
    await vi.advanceTimersByTimeAsync(60_000)
    expect(board.state()).toMatchObject({ status: 'outdated', refused: null })
    expect(board.sent).toHaveLength(1)
    expect(board.scene.get('1')).toMatchObject({ x: 9 })
    expect(board.sync.unsaved()).toBe(true)
  },
)

test('a login that ends stops the board', async () => {
  const board = start()
  await board.open()
  board.edit('1', { x: 1 })
  beginSession(2)
  await vi.advanceTimersByTimeAsync(5000)
  expect(board.sent).toEqual([])
})
