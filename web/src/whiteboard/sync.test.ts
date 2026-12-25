// @vitest-environment jsdom

import { afterEach, beforeEach, describe, expect, test, vi } from 'vitest'
import type { ApiError, WhiteboardOp } from '../api'
import { beginSession, resetSession } from '../session'
import { fakeFetch, fakeStreams } from '../test/fakes'
import { fakeUploads } from '../test/fakeUploads'
import { applyOps, boardOf, type LocalElement, type Props, targetOf } from './scene'
import { type BoardState, BoardSync, BUSY_WAIT_MS, DRAIN_MS, ECHO_WAIT_MS, type Editor, SEND_EVERY_MS } from './sync'
import { RECONNECT_MS } from './usePresence'

const SNAP = '/api/workspaces/1/spaces/2/whiteboards/plan.whiteboard.json'
const OPS = `${SNAP}/ops`
type Answer = { status?: number; body?: unknown }
const LOST: Answer = { status: 503, body: { error: 'x' } }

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
    slow: null as Promise<void> | null,
    version: 2,
    code: 'internal',
  }
  const sent: WhiteboardOp[][] = []
  const calls = fakeFetch({
    [`GET ${SNAP}?format=2`]: async () => {
      if (server.slow) await server.slow
      return server.snapshot === 200
        ? {
            body: {
              version: server.version,
              elements: server.elements,
              appState: {},
              seq: server.seq,
              discarded: server.discarded,
            },
          }
        : { status: server.snapshot, body: { error: 'no', code: server.code } }
    },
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
    editor,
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
  const sendingBack = async () => {
    let reply = (_: Answer) => {}
    const board = start({ answer: () => new Promise((done) => (reply = done as typeof reply)) as unknown as Answer })
    await board.open()
    change(board)
    await vi.advanceTimersByTimeAsync(SEND_EVERY_MS)
    expect(board.sent).toHaveLength(1)
    return { board, answer: (seq: number) => reply({ body: { seq } }), fail: () => reply(LOST) }
  }
  const settled = async (board: Board) => {
    stays(board)
    await vi.advanceTimersByTimeAsync(SEND_EVERY_MS * 2)
    stays(board)
    expect(board.sent).toHaveLength(2)
  }

  test('when the reply comes before the echo', async () => {
    const { board, answer } = await sendingBack()
    answer(6)
    await settle()
    back(board)
    board.hear('ops', { seq: 6, ops: board.sent[0] })
    await settled(board)
  })

  test('when the echo comes before the reply', async () => {
    const { board, answer } = await sendingBack()
    back(board)
    board.hear('ops', { seq: 6, ops: board.sent[0] })
    stays(board)
    answer(6)
    await settle()
    await settled(board)
  })

  test('when the board is read again instead of an echo', async () => {
    const { board, answer } = await sendingBack()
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
    const { board, answer } = await sendingBack()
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
    const { board, fail } = await sendingBack()
    back(board)
    board.server.elements = [...applyOps(boardOf([box('1')], {}), board.sent[0]).elements.values()]
    board.server.seq = 6
    fail()
    await settle()
    await vi.advanceTimersByTimeAsync(RECONNECT_MS)
    board.hear('ready')
    await settle()
    await settled(board)
  })

  test('when the stream is lost and the server takes it only after the board is read again', async () => {
    const { board, answer } = await sendingBack()
    back(board)
    board.hear('resync')
    await vi.advanceTimersByTimeAsync(RECONNECT_MS)
    board.hear('ready')
    await vi.advanceTimersByTimeAsync(1000)
    expect(board.sent).toHaveLength(1)
    board.hear('ops', { seq: 6, ops: board.sent[0] })
    answer(6)
    await settle()
    await settled(board)
  })
})

async function sending(edit: (board: Board) => void) {
  const replies: Array<(answer: Answer) => void> = []
  const board = start({ answer: () => new Promise((done) => replies.push(done)) as unknown as Answer })
  await board.open()
  edit(board)
  await vi.advanceTimersByTimeAsync(SEND_EVERY_MS)
  expect(board.sent).toHaveLength(1)
  return { board, reply: (answer: Answer) => replies.at(-1)?.(answer) }
}

const theirs = (board: Board, set: Props) => {
  board.server.elements = [box('1', set)]
  board.server.seq = 6
  board.hear('ops', { seq: 6, ops: [{ op: 'update', id: '1', set }] })
}
const later = async (board: Board) => {
  await vi.advanceTimersByTimeAsync(RECONNECT_MS)
  if (board.state().status === 'retrying') board.hear('ready')
  await vi.advanceTimersByTimeAsync(BUSY_WAIT_MS * 3)
}

describe.each<[string, Answer]>([
  ['the server says to slow down', { status: 429, body: { error: 'slow', code: 'whiteboard_rate_limited' } }],
  ['the person may no longer write', { status: 403, body: { error: 'no', code: 'space_read_only' } }],
  ['the batch is refused', { status: 400, body: { error: 'no', code: 'whiteboard_invalid' } }],
  ['the connection is lost', LOST],
])('another person’s change that came while a batch was on its way is kept when %s', (_, answer) => {
  test('and the move under it was undone', async () => {
    const { board, reply } = await sending((b) => b.edit('1', { x: 1 }))
    board.edit('1', { x: 0 })
    theirs(board, { x: 9 })
    reply(answer)
    await later(board)
    expect(board.scene.get('1')?.x).toBe(9)
    expect(board.sent).toHaveLength(1)
  })

  test('and the removal of its shape was undone', async () => {
    const { board, reply } = await sending((b) => b.edit('1', { isDeleted: true }))
    board.edit('1', { isDeleted: false })
    theirs(board, { strokeColor: '#ff0000' })
    reply(answer)
    await later(board)
    expect(board.scene.get('1')).toMatchObject({ strokeColor: '#ff0000', isDeleted: false })
    expect(board.sent).toHaveLength(1)
  })
})

test('a batch that didn’t land leaves what was changed here meanwhile, back to an old value or not', async () => {
  const { board, reply } = await sending((b) => b.edit('1', { x: 1 }))
  theirs(board, { x: 9, y: 9 })
  board.edit('1', { y: 0, width: 7 })
  reply({ status: 429, body: { error: 'slow', code: 'whiteboard_rate_limited' } })
  await later(board)
  expect(board.scene.get('1')).toMatchObject({ x: 1, y: 0, width: 7 })
  expect(board.sent[1]).toMatchObject([{ op: 'update', id: '1', set: { x: 1, y: 0, width: 7 } }])
})

test('a shape recoloured by another person while its removal is not sent yet comes back in their colour', async () => {
  const board = start()
  await board.open()
  board.edit('1', { isDeleted: true })
  theirs(board, { strokeColor: '#ff0000' })
  board.edit('1', { isDeleted: false })
  await vi.advanceTimersByTimeAsync(SEND_EVERY_MS * 2)
  expect(board.scene.get('1')?.strokeColor).toBe('#ff0000')
  expect(board.sent).toEqual([])
})

test('another person’s move that came before a move here was sent and undone is not sent over', async () => {
  const board = start()
  await board.open()
  board.edit('1', { x: 1 })
  theirs(board, { x: 9 })
  expect(board.scene.get('1')?.x).toBe(1)
  board.edit('1', { x: 0 })
  await vi.advanceTimersByTimeAsync(SEND_EVERY_MS * 2)
  expect(board.scene.get('1')?.x).toBe(9)
  expect(board.sent).toEqual([])
})

test('leaving the page doesn’t send a move made and undone here over another person’s', async () => {
  const board = start()
  await board.open()
  board.edit('1', { x: 1 })
  theirs(board, { x: 9 })
  board.edit('1', { x: 0 })
  board.sync.leave()
  await vi.advanceTimersByTimeAsync(0)
  expect(board.sent).toEqual([])
  expect(board.scene.get('1')?.x).toBe(9)
})

describe('leaving the page while a save is on its way', () => {
  const at = { x: 0, y: 0 }
  const cases: Array<[string, (b: Board) => void, (b: Board) => void, Props | undefined]> = [
    ['keeps a move', (b) => b.edit('1', { x: 7 }), () => undefined, { ...at, x: 7 }],
    ['keeps the undo of a move', (b) => b.edit('1', { x: 7 }), (b) => b.edit('1', { x: 0 }), at],
    ['keeps a later move', (b) => b.edit('1', { x: 7 }), (b) => b.edit('1', { y: 3 }), { x: 7, y: 3 }],
    ['keeps a move of an added shape', (b) => b.edit('2', {}), (b) => b.edit('2', { x: 4 }), { ...at, x: 4 }],
    ['keeps an added shape removed', (b) => b.edit('2', {}), (b) => b.edit('2', { isDeleted: true }), undefined],
    ['keeps a removal', (b) => b.edit('1', { isDeleted: true }), () => undefined, undefined],
    [
      'brings a removed shape back',
      (b) => b.edit('1', { isDeleted: true }),
      (b) => b.edit('1', { isDeleted: false }),
      at,
    ],
  ]
  test.each(cases)('%s, whether the save lands or not', async (_, first, then, wanted) => {
    const { board } = await sending(first)
    then(board)
    board.sync.leave()
    await settle()
    const [save, last] = board.sent
    const stored = boardOf([box('1')], {})
    const id = String(targetOf(save[0]).split(' ')[1])
    for (const arrived of [[last], [save, last]]) {
      const now = arrived.reduce((all, ops) => applyOps(all, ops), stored).elements.get(id)
      expect(now && { x: now.x, y: now.y }).toEqual(wanted)
    }
  })

  test('leaves another person’s value where a move was undone', async () => {
    const { board } = await sending((b) => b.edit('1', { x: 7 }))
    theirs(board, { x: 9 })
    board.edit('1', { x: 0 })
    board.sync.leave()
    await settle()
    const [save, last] = board.sent
    const stored = boardOf([box('1', { x: 9 })], {})
    expect(applyOps(applyOps(stored, save), last).elements.get('1')?.x).toBe(9)
    expect(applyOps(stored, last).elements.get('1')?.x).toBe(9)
  })

  test('keeps the undo of a move the board was read with before the save was answered', async () => {
    const { board } = await sending((b) => b.edit('1', { x: 7 }))
    board.edit('1', { x: 0 })
    board.server.elements = [box('1', { x: 7 })]
    board.server.seq = 6
    board.hear('reload', { seq: 6 })
    await settle()
    board.sync.leave()
    await settle()
    expect(board.sent[1]).toMatchObject([{ op: 'update', id: '1', set: { x: 0 } }])
  })

  test('sends what changed since when that and the save are too much for one request', async () => {
    const { board } = await sending((b) => {
      for (let i = 2; i < 390; i++) b.edit(String(i), {})
    })
    board.edit('1', { x: 3 })
    board.sync.leave()
    await settle()
    expect(board.sent[1]).toMatchObject([{ op: 'update', id: '1', set: { x: 3 } }])
  })
})

test('a value put back after a refusal is not sent over the next change to it', async () => {
  const { board, reply } = await sending((b) => b.edit('1', { x: 1 }))
  theirs(board, { x: 9 })
  reply({ status: 400, body: { error: 'x', code: 'whiteboard_invalid' } })
  await settle()
  expect(board.scene.get('1')?.x).toBe(9)
  board.hear('ops', { seq: 7, ops: [{ op: 'update', id: '1', set: { x: 12 } }] })
  await vi.advanceTimersByTimeAsync(SEND_EVERY_MS * 2)
  expect(board.scene.get('1')?.x).toBe(12)
  expect(board.sent).toHaveLength(1)
})

test('what is undone after a refusal is not sent with the other half', async () => {
  const { board, reply } = await sending((b) => {
    b.edit('2', {})
    b.edit('3', {})
  })
  board.edit('3', { isDeleted: true })
  reply({ status: 400, body: { error: 'no', code: 'whiteboard_invalid' } })
  await vi.advanceTimersByTimeAsync(SEND_EVERY_MS)
  expect(board.sent[1]).toMatchObject([{ op: 'add', element: { id: '2' } }])
  reply({ body: { seq: 6 } })
  await settle()
  board.hear('ops', { seq: 6, ops: board.sent[1] })
  await vi.advanceTimersByTimeAsync(SEND_EVERY_MS * 3)
  expect(board.sent).toHaveLength(2)
  expect(board.sync.unsaved()).toBe(false)
})

test.each([
  ['', () => undefined],
  [
    ' and the board was being read again',
    (board: Board) => {
      board.server.slow = new Promise(() => undefined)
      board.hear('reload', { seq: 5 })
      board.server.slow = null
    },
  ],
])('a shape added here and removed by another person stays removed when the reply is lost%s', async (_, first) => {
  const { board, reply } = await sending((b) => b.edit('2', {}))
  first(board)
  board.hear('ops', { seq: 6, ops: structuredClone(board.sent[0]) })
  board.hear('ops', { seq: 7, ops: [{ op: 'delete', id: '2' }] })
  board.server.seq = 7
  reply(LOST)
  await later(board)
  expect(board.scene.get('2')?.isDeleted).toBe(true)
  expect(board.sent).toHaveLength(1)
})

test('a batch whose reply never comes after the stream was lost is sent again after a while', async () => {
  const { board } = await sending((b) => b.edit('1', { x: 1 }))
  board.hear('resync')
  await vi.advanceTimersByTimeAsync(RECONNECT_MS)
  board.hear('ready')
  await vi.advanceTimersByTimeAsync(ECHO_WAIT_MS - 1000)
  expect(board.sent).toHaveLength(1)
  await vi.advanceTimersByTimeAsync(2000)
  expect(board.sent).toHaveLength(2)
})

test.each(['ready', 'reload'])(
  'a save never answered doesn’t stop the saving after a %s, however many come',
  async (type) => {
    const { board } = await sending((b) => b.edit('1', { x: 1 }))
    board.edit('1', { y: 2 })
    for (let waited = 0; waited < ECHO_WAIT_MS + 2000; waited += 1000) {
      board.hear(type, { seq: 5 })
      await vi.advanceTimersByTimeAsync(1000)
      if (waited < ECHO_WAIT_MS - 2000) expect(board.sent).toHaveLength(1)
    }
    expect(board.sent).toHaveLength(2)
    expect(board.sent[1]).toMatchObject([{ op: 'update', id: '1', set: { x: 1, y: 2 } }])
  },
)

test('an answer that comes after the wait changes nothing', async () => {
  const replies: Array<(answer: Answer) => void> = []
  const board = start({ answer: () => new Promise((done) => replies.push(done)) as unknown as Answer })
  await board.open()
  board.edit('1', { x: 1 })
  await vi.advanceTimersByTimeAsync(SEND_EVERY_MS)
  board.hear('reload', { seq: 5 })
  await vi.advanceTimersByTimeAsync(ECHO_WAIT_MS + 1000)
  expect(board.sent).toHaveLength(2)
  board.hear('ops', { seq: 6, ops: board.sent[0] })
  replies[0]({ body: { seq: 6 } })
  await settle()
  board.edit('1', { x: 2 })
  board.hear('ops', { seq: 7, ops: board.sent[1] })
  replies[1]({ body: { seq: 7 } })
  await vi.advanceTimersByTimeAsync(1000)
  expect(board.scene.get('1')?.x).toBe(2)
  expect(board.sent[2]).toMatchObject([{ op: 'update', id: '1', set: { x: 2 } }])
})

test('a shape another person restored first is no sign that the batch restoring it too was saved', async () => {
  const { board, reply } = await sending((b) => {
    b.edit('1', { x: 5 })
    b.edit('2', { versionNonce: 21 })
  })
  board.hear('ops', { seq: 6, ops: [{ op: 'add', element: box('2', { versionNonce: 22 }) }] })
  board.hear('ops', { seq: 7, ops: [{ op: 'update', id: '1', set: { y: 8 } }] })
  reply({ status: 429, body: { error: 'x', code: 'whiteboard_rate_limited' } })
  board.hear('ops', { seq: 8, ops: [{ op: 'update', id: '1', set: { strokeColor: '#ff0000' } }] })
  await vi.advanceTimersByTimeAsync(BUSY_WAIT_MS + SEND_EVERY_MS)
  expect(board.scene.get('1')).toMatchObject({ x: 5, y: 8 })
  expect(board.sent[1]).toContainEqual(expect.objectContaining({ id: '1', set: expect.objectContaining({ x: 5 }) }))
})

test('a board numbered lower than the batch it accepted doesn’t stop the sending', async () => {
  const { board, reply } = await sending((b) => b.edit('1', { x: 1 }))
  reply({ body: { seq: 9 } })
  await settle()
  board.hear('reload', { seq: 5 })
  await settle()
  board.edit('1', { x: 5 })
  await vi.advanceTimersByTimeAsync(ECHO_WAIT_MS + 1000)
  expect(board.sent[1]).toMatchObject([{ op: 'update', id: '1', set: { x: 5 } }])
})

test('a batch found in a reading that its reply overtook is not waited for any more', async () => {
  const { board, reply } = await sending((b) => b.edit('1', { x: 1 }))
  let read = () => {}
  board.server.slow = new Promise((done) => (read = done))
  board.server.elements = [box('1', { x: 1 })]
  board.server.seq = 6
  board.hear('reload', { seq: 6 })
  reply({ body: { seq: 6 } })
  await settle()
  read()
  await settle()
  const reads = board.reads()
  await vi.advanceTimersByTimeAsync(ECHO_WAIT_MS * 2)
  expect(board.reads()).toBe(reads)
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
  const goesOn = board.sync.finish((how, reason) => left.push([how, (reason as ApiError | null)?.code ?? null]))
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

const PIXELS = `data:image/png;base64,${btoa('\x89PNG\r\n\x1a\n1234')}`
const image = (id: string, fileId: string) => box(id, { type: 'image', fileId, status: 'saved', scale: [1, 1] })

async function withImage(options: Parameters<typeof start>[0] = {}) {
  const uploads = fakeUploads()
  const board = start(options)
  await board.open()
  board.sync.images.add('f1', new Blob(['x'], { type: 'image/png' }), 'cat.png')
  board.scene.set('pic', image('pic', 'f1'))
  board.edit('1', { x: 4 })
  await vi.advanceTimersByTimeAsync(SEND_EVERY_MS)
  return { ...board, uploads }
}

test('an image is sent only after its file is on the server, and the rest is not held up by it', async () => {
  const board = await withImage()
  expect(board.sent).toHaveLength(1)
  expect(board.sent[0]).toMatchObject([{ op: 'update', id: '1' }])
  board.hear('ops', { seq: 6, ops: board.sent[0] })
  await vi.advanceTimersByTimeAsync(5000)
  expect(board.sent).toHaveLength(1)
  expect(board.sync.unsaved()).toBe(true)
  expect(board.state().adding).toMatchObject({ count: 1 })
  board.uploads[0].answer(200)
  await vi.advanceTimersByTimeAsync(SEND_EVERY_MS)
  expect(board.sent[1]).toMatchObject([{ op: 'add', element: { id: 'pic', fileId: 'f1' } }])
  expect(board.state().adding).toBeNull()
})

test('an image the server refuses is taken off the canvas with the reason, and never sent', async () => {
  const board = await withImage()
  board.uploads[0].answer(507, { error: 'full', code: 'quota_user' })
  await vi.advanceTimersByTimeAsync(5000)
  expect(board.scene.get('pic')?.isDeleted).toBe(true)
  expect(board.state().failed).toMatchObject([{ name: 'cat.png', error: { code: 'quota_user' } }])
  expect(board.sent.flat().some((op) => op.op === 'add')).toBe(false)
  board.sync.clearNotices()
  expect(board.state().failed).toEqual([])
})

test('a board closed while an image is on its way waits for it, then saves the element', async () => {
  const board = await withImage()
  board.hear('ops', { seq: 6, ops: board.sent[0] })
  const { left, goesOn } = closed(board)
  expect(goesOn).toBe(true)
  await vi.advanceTimersByTimeAsync(5000)
  expect(left).toEqual([])
  board.uploads[0].answer(200)
  await vi.advanceTimersByTimeAsync(SEND_EVERY_MS)
  expect(board.sent[1]).toMatchObject([{ op: 'add', element: { id: 'pic' } }])
  board.hear('ops', { seq: 7, ops: board.sent[1] })
  await settle()
  expect(left).toEqual([['saved', null]])
})

test('an image refused after its board was closed is told as lost, with the reason', async () => {
  const board = await withImage()
  board.hear('ops', { seq: 6, ops: board.sent[0] })
  const { left } = closed(board)
  board.uploads[0].answer(413, { error: 'full', code: 'whiteboard_images_limit' })
  await settle()
  expect(left).toEqual([['lost', 'whiteboard_images_limit']])
})

test('an image the server no longer has is sent again from this page once, and then undone', async () => {
  const gone = { status: 409, body: { error: 'no', code: 'whiteboard_image_missing' } }
  const uploads = fakeUploads()
  const board = start({ answer: () => gone })
  await board.open()
  board.editor.files = () => ({ f1: { dataURL: PIXELS } })
  board.sync.images.note(['f1'])
  board.scene.set('pic', image('pic', 'f1'))
  board.sync.changed()
  await vi.advanceTimersByTimeAsync(SEND_EVERY_MS)
  expect(uploads).toHaveLength(1)
  expect(board.scene.get('pic')?.isDeleted).toBeFalsy()
  uploads[0].answer(200)
  await vi.advanceTimersByTimeAsync(5000)
  expect(board.sent).toHaveLength(2)
  expect(uploads).toHaveLength(1)
  expect(board.scene.get('pic')?.isDeleted).toBe(true)
  expect(board.state().refused?.code).toBe('whiteboard_image_missing')
})
