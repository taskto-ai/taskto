// @vitest-environment jsdom

import { afterEach, beforeEach, describe, expect, test, vi } from 'vitest'
import type { WhiteboardOp } from '../api'
import { beginSession, resetSession } from '../session'
import { fakeFetch, fakeStreams } from '../test/fakes'
import { applyOps, boardOf, type LocalElement, type Props } from './scene'
import { type BoardState, BoardSync, BUSY_WAIT_MS, DRAIN_MS, type Editor, SEND_EVERY_MS } from './sync'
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
  const unfinished = new Set<string>()
  const editor: Editor = {
    restore: (elements) => elements as LocalElement[],
    read: () => ({ elements: [...scene.values()], view: {}, unfinished }),
    write: (changes) => {
      for (const change of changes) {
        const have = scene.get(change.id) as LocalElement & Props
        const set =
          'set' in change ? change.set : 'remove' in change ? { isDeleted: true } : { ...change.add, isDeleted: false }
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
    unfinished,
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

type Board = ReturnType<typeof start>
const undoCases: Array<[string, (board: Board) => void, (board: Board) => void, (board: Board) => void]> = [
  [
    'a shape added and taken back',
    (board) => board.edit('2', {}),
    (board) => board.edit('2', { isDeleted: true }),
    (board) => expect(board.scene.get('2')?.isDeleted).toBe(true),
  ],
  [
    'a shape removed and brought back',
    (board) => board.edit('1', { isDeleted: true }),
    (board) => board.edit('1', { isDeleted: false }),
    (board) => expect(board.scene.get('1')?.isDeleted).toBe(false),
  ],
  [
    'a shape moved and moved back',
    (board) => board.edit('1', { x: 1 }),
    (board) => board.edit('1', { x: 0 }),
    (board) => expect(board.scene.get('1')?.x).toBe(0),
  ],
]

describe.each(undoCases)('%s while its save is being answered stays so', (_, change, back, stays) => {
  const sending = async () => {
    let reply = (_: Answer) => {}
    const board = start({ answer: () => new Promise((done) => (reply = done as typeof reply)) as unknown as Answer })
    await board.open()
    change(board)
    await vi.advanceTimersByTimeAsync(SEND_EVERY_MS)
    expect(board.sent).toHaveLength(1)
    return { board, answer: (seq: number) => reply({ body: { seq } }) }
  }
  const settled = async (board: Board) => {
    stays(board)
    await vi.advanceTimersByTimeAsync(SEND_EVERY_MS * 2)
    stays(board)
    expect(board.sent).toHaveLength(2)
  }

  test('when the reply comes before the echo', async () => {
    const { board, answer } = await sending()
    answer(6)
    await settle()
    back(board)
    board.hear('ops', { seq: 6, ops: board.sent[0] })
    await settled(board)
  })

  test('when the echo comes before the reply', async () => {
    const { board, answer } = await sending()
    back(board)
    board.hear('ops', { seq: 6, ops: board.sent[0] })
    stays(board)
    answer(6)
    await settle()
    await settled(board)
  })

  test('when the board is read again instead of an echo', async () => {
    const { board, answer } = await sending()
    back(board)
    board.server.elements = [...applyOps(boardOf([box('1')], {}), board.sent[0]).elements.values()]
    board.server.seq = 6
    board.hear('reload', { seq: 6 })
    await settle()
    stays(board)
    answer(6)
    await settle()
    await settled(board)
  })

  test('when another person’s batch is read again first', async () => {
    const { board, answer } = await sending()
    back(board)
    board.server.elements = [box('1'), box('7')]
    board.server.seq = 6
    board.hear('reload', { seq: 6 })
    await settle()
    expect(board.scene.has('7')).toBe(true)
    answer(7)
    await settle()
    board.hear('ops', { seq: 7, ops: board.sent[0] })
    await settled(board)
  })

  test('when the connection is lost after the server took it', async () => {
    const { board } = await sending()
    back(board)
    board.server.elements = [...applyOps(boardOf([box('1')], {}), board.sent[0]).elements.values()]
    board.server.seq = 6
    board.hear('resync')
    await vi.advanceTimersByTimeAsync(RECONNECT_MS)
    board.hear('ready')
    await settle()
    await settled(board)
  })
})

test('another person’s change that comes between a save and its reply is shown once the reply is here', async () => {
  let reply = (_: Answer) => {}
  const board = start({ answer: () => new Promise((done) => (reply = done as typeof reply)) as unknown as Answer })
  await board.open()
  board.edit('1', { x: 1 })
  await vi.advanceTimersByTimeAsync(SEND_EVERY_MS)
  board.hear('ops', { seq: 6, ops: board.sent[0] })
  board.hear('ops', { seq: 7, ops: [{ op: 'update', id: '1', set: { x: 9, y: 9 } }] })
  expect(board.scene.get('1')?.y).toBe(9)
  reply({ body: { seq: 6 } })
  await vi.advanceTimersByTimeAsync(SEND_EVERY_MS * 2)
  expect(board.scene.get('1')).toMatchObject({ x: 9, y: 9 })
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

const closed = (board: ReturnType<typeof start>) => {
  const left: unknown[] = []
  board.sync.detach()
  const goesOn = board.sync.finish((how, reason) => left.push([how, reason?.code ?? null]))
  return { left, goesOn }
}
const offline = () => Promise.reject(new TypeError('Failed to fetch')) as unknown as Answer

test('a board closed with nothing unsent ends at once', async () => {
  const board = start()
  await board.open()
  expect(closed(board)).toEqual({ left: [], goesOn: false })
  expect(board.streams.sources[0].closed).toBe(true)
})

test('closing the board sends what was not sent yet, and then ends', async () => {
  const board = start()
  await board.open()
  board.edit('1', { x: 1 })
  const { left } = closed(board)
  await vi.advanceTimersByTimeAsync(SEND_EVERY_MS)
  expect(board.sent[0]).toMatchObject([{ id: '1', set: { x: 1 } }])
  expect(left).toEqual([])
  board.hear('ops', { seq: 6, ops: board.sent[0] })
  expect(left).toEqual([['saved', null]])
  expect(board.streams.sources[0].closed).toBe(true)
  await vi.advanceTimersByTimeAsync(60_000)
  expect(board.sent).toHaveLength(1)
})

test('a shape still being drawn when the board closes is saved as it is', async () => {
  const board = start()
  await board.open()
  board.unfinished.add('9')
  board.edit('9', { x: 9 })
  await vi.advanceTimersByTimeAsync(SEND_EVERY_MS)
  expect(board.sent).toEqual([])
  const { left, goesOn } = closed(board)
  expect(goesOn).toBe(true)
  await vi.advanceTimersByTimeAsync(SEND_EVERY_MS)
  expect(board.sent).toMatchObject([[{ op: 'add', element: { id: '9', x: 9 } }]])
  board.hear('ops', { seq: 6, ops: board.sent[0] })
  expect(left).toEqual([['saved', null]])
})

test('a board closed while the connection is lost sends its changes when it returns', async () => {
  let down = true
  const board = start({ answer: () => (down ? offline() : { body: { seq: 6 } }) })
  await board.open()
  board.edit('1', { x: 1 })
  await vi.advanceTimersByTimeAsync(SEND_EVERY_MS)
  expect(board.state().status).toBe('retrying')
  board.edit('1', { x: 2 })
  board.edit('9', { x: 9 })
  const { left } = closed(board)
  await vi.advanceTimersByTimeAsync(RECONNECT_MS * 3)
  expect(left).toEqual([])
  expect(board.sync.unsaved()).toBe(true)
  down = false
  const before = board.sent.length
  window.dispatchEvent(new Event('online'))
  board.hear('ready')
  await vi.advanceTimersByTimeAsync(SEND_EVERY_MS)
  expect(board.sent).toHaveLength(before + 1)
  expect(board.sent.at(-1)).toMatchObject([
    { op: 'update', id: '1', set: { x: 2 } },
    { op: 'add', element: { id: '9' } },
  ])
  board.hear('ops', { seq: 6, ops: board.sent.at(-1) })
  expect(left).toEqual([['saved', null]])
})

test.each([429, 500, 503])('a board closed while a batch is on its way sends it again after a %i', async (status) => {
  const board = start({ answer: (_, n) => (n === 1 ? { status, body: { error: 'busy' } } : { body: { seq: 6 } }) })
  await board.open()
  board.edit('1', { x: 1 })
  await vi.advanceTimersByTimeAsync(SEND_EVERY_MS - 1)
  vi.advanceTimersByTime(1)
  const { left } = closed(board)
  await vi.advanceTimersByTimeAsync(RECONNECT_MS)
  if (status !== 429) board.hear('ready')
  await vi.advanceTimersByTimeAsync(BUSY_WAIT_MS)
  expect(board.sent).toHaveLength(2)
  expect(board.sent[1]).toMatchObject([{ op: 'update', id: '1', set: { x: 1 } }])
  board.hear('ops', { seq: 6, ops: board.sent[1] })
  expect(left).toEqual([['saved', null]])
})

test('what is sent after closing waits for the batch before it', async () => {
  let answer = (_: Answer) => {}
  const board = start({
    answer: (_, n) =>
      n === 1
        ? (new Promise<Answer>((resolve) => {
            answer = resolve
          }) as unknown as Answer)
        : { body: { seq: 7 } },
  })
  await board.open()
  board.edit('1', { x: 1 })
  await vi.advanceTimersByTimeAsync(SEND_EVERY_MS)
  board.edit('1', { x: 2 })
  const { left } = closed(board)
  await vi.advanceTimersByTimeAsync(5000)
  expect(board.sent).toHaveLength(1)
  answer({ body: { seq: 6 } })
  await settle()
  board.hear('ops', { seq: 6, ops: board.sent[0] })
  await vi.advanceTimersByTimeAsync(SEND_EVERY_MS)
  expect(board.sent[1]).toMatchObject([{ id: '1', set: { x: 2 } }])
  board.hear('ops', { seq: 7, ops: board.sent[1] })
  expect(left).toEqual([['saved', null]])
})

test('a closed board whose last batch is partly refused saves the rest and says so', async () => {
  const refuse = { status: 400, body: { error: 'no', code: 'whiteboard_invalid' } }
  let seq = 5
  const board = start({
    answer: (ops) => (ops.some((op) => op.op === 'add' && op.element.id === '3') ? refuse : { body: { seq: ++seq } }),
  })
  await board.open()
  for (const id of ['2', '3', '4']) board.edit(id, {})
  const { left } = closed(board)
  const kept = new Set<string>()
  for (let i = 0; i < 12; i++) {
    await vi.advanceTimersByTimeAsync(SEND_EVERY_MS)
    const last = board.sent.at(-1) ?? []
    if (last.some((op) => op.op === 'add' && op.element.id === '3')) continue
    for (const op of last) if (op.op === 'add') kept.add(String(op.element.id))
    board.hear('ops', { seq, ops: last })
  }
  expect([...kept].sort()).toEqual(['2', '4'])
  expect(left).toEqual([['lost', 'whiteboard_invalid']])
})

test('a closed board that can’t be saved gives up after a while and says so', async () => {
  const board = start({ answer: () => offline() })
  await board.open()
  board.edit('1', { x: 1 })
  const { left } = closed(board)
  await vi.advanceTimersByTimeAsync(DRAIN_MS - 1)
  expect(left).toEqual([])
  await vi.advanceTimersByTimeAsync(1)
  expect(left).toEqual([['lost', null]])
  const tried = board.sent.length
  await vi.advanceTimersByTimeAsync(DRAIN_MS)
  expect(board.sent).toHaveLength(tried)
})

test.each([
  [403, 'space_read_only'],
  [404, 'doc_not_found'],
])('a closed board whose access is lost (%i) says so and stops', async (status, code) => {
  const board = start({ answer: () => ({ status, body: { error: 'no', code } }) })
  await board.open()
  board.server.snapshot = status
  board.edit('1', { x: 1 })
  const { left } = closed(board)
  await vi.advanceTimersByTimeAsync(RECONNECT_MS + SEND_EVERY_MS)
  if (status === 404) board.streams.sources.at(-1)?.fail(true)
  await settle()
  expect(left).toEqual([['lost', status === 403 ? code : null]])
  await vi.advanceTimersByTimeAsync(60_000)
  expect(board.sent).toHaveLength(1)
})

test('nothing of a closed board is sent for the next login', async () => {
  const board = start({ answer: () => offline() })
  await board.open()
  board.edit('1', { x: 1 })
  const { left } = closed(board)
  await vi.advanceTimersByTimeAsync(SEND_EVERY_MS)
  beginSession(2)
  expect(left).toEqual([['ended', null]])
  const tried = board.sent.length
  window.dispatchEvent(new Event('online'))
  await vi.advanceTimersByTimeAsync(60_000)
  expect(board.sent).toHaveLength(tried)
})

test('a batch over the limit is halved, so only the operation over it is undone', async () => {
  const limit = { status: 413, body: { error: 'no', code: 'whiteboard_limit' } }
  let seq = 5
  const board = start({
    answer: (ops) => (ops.some((op) => op.op === 'add' && op.element.id === '3') ? limit : { body: { seq: ++seq } }),
  })
  await board.open()
  board.edit('1', { x: 7 })
  for (const id of ['2', '3', '4']) board.edit(id, {})
  for (let i = 0; i < 12; i++) {
    await vi.advanceTimersByTimeAsync(SEND_EVERY_MS)
    const last = board.sent.at(-1) ?? []
    if (!last.some((op) => op.op === 'add' && op.element.id === '3')) board.hear('ops', { seq, ops: last })
  }
  expect(board.state().refused?.code).toBe('whiteboard_limit')
  expect([...board.scene.values()].filter((e) => e.isDeleted).map((e) => e.id)).toEqual(['3'])
  expect(board.scene.get('1')?.x).toBe(7)
  expect(board.sync.unsaved()).toBe(false)
})

test.each([
  [404, 'doc_not_found', 'gone'],
  [400, 'whiteboard_invalid', 'invalid'],
  [413, 'whiteboard_limit', 'large'],
  [400, 'whiteboard_outdated', 'outdated'],
])('a board that answers %i %s says why, though its stream is refused first', async (snapshot, code, name) => {
  const board = start()
  Object.assign(board.server, { snapshot, code })
  board.streams.sources[0].fail(true)
  await settle()
  expect(board.state()).toMatchObject({ status: name, opening: null })
  await vi.advanceTimersByTimeAsync(60_000)
  expect(board.reads()).toBe(1)
  expect(board.streams.sources).toHaveLength(1)
})

test('a board removed between its stream and its reading says so too', async () => {
  const board = start()
  board.server.snapshot = 404
  board.hear('ready')
  await settle()
  expect(board.state()).toMatchObject({ status: 'gone', opening: null })
})

test('a stream refused for a board that can be read is tried again', async () => {
  const board = start()
  board.streams.sources[0].fail(true)
  await settle()
  expect(board.state()).toMatchObject({ status: 'retrying', opening: null })
  await vi.advanceTimersByTimeAsync(RECONNECT_MS)
  await board.open()
  expect(board.state().status).toBe('live')
})

test('the answer of an older server is told as another version, and nothing is opened', async () => {
  const board = start()
  board.server.version = 1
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
