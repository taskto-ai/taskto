import { readFileSync } from 'node:fs'
import { describe, expect, test } from 'vitest'
import type { WhiteboardOp } from '../api'
import {
  altOf,
  applyOps,
  type Board,
  batchOf,
  boardOf,
  catchUp,
  diff,
  type LocalElement,
  type Marks,
  type Props,
  parseOps,
  project,
  rebase,
  rebaseView,
  revert,
  safeLink,
  seenIn,
} from './scene'

const element = (id: string, more: Props = {}): LocalElement =>
  ({
    id,
    type: 'rectangle',
    x: 0,
    y: 0,
    width: 10,
    height: 10,
    strokeColor: '#000000',
    index: `a${id}`,
    boundElements: null,
    version: 1,
    versionNonce: 1,
    updated: 1,
    ...more,
  }) as unknown as LocalElement
const local = (...elements: LocalElement[]) => new Map(elements.map((e) => [e.id, e]))
const board = (...elements: LocalElement[]): Board => boardOf(elements, {})
const update = (id: string, set: Props, bind?: object) => ({ op: 'update', id, set, ...bind }) as WhiteboardOp

describe('what is sent', () => {
  test('nothing, when only the version of an element moved', () => {
    expect(diff(board(element('1')), [element('1', { version: 9, versionNonce: 9 })], {})).toEqual([])
  })

  test('only the properties that changed, with the version', () => {
    const ops = diff(board(element('1')), [element('1', { x: 5, version: 2 })], {})
    expect(ops).toEqual([update('1', { x: 5, version: 2, versionNonce: 1, updated: 1 })])
  })

  test('a new element, a removed one and the background', () => {
    const ops = diff(board(element('1')), [element('1', { isDeleted: true }), element('2')], {
      viewBackgroundColor: '#eeeeee',
      zoom: 3,
    })
    expect(ops.map((op) => op.op)).toEqual(['delete', 'add', 'view'])
    expect(ops[2]).toEqual({ op: 'view', set: { viewBackgroundColor: '#eeeeee' } })
  })

  test('nothing for an element the canvas does not have, is still drawing or could not show', () => {
    const drawing = element('2')
    const speck = element('3', { width: 0, height: 0 })
    const blank = element('4', { type: 'text', text: ' ', originalText: ' ' })
    expect(diff(board(element('1')), [drawing, speck, blank], {}, new Set(['2']))).toEqual([])
  })

  test('never an image that names no file, nor an embedded page', () => {
    expect(diff(board(), [element('1', { type: 'image' }), element('2', { type: 'embeddable' })], {})).toEqual([])
  })

  test('the whole path when its points changed, and only the place when it moved', () => {
    const line = (more: Props) => element('1', { type: 'line', points: [[0, 0]], startBinding: null, ...more })
    const moved = diff(board(line({})), [line({ x: 4 })], {})[0]
    expect(moved).toMatchObject({ set: { x: 4 } })
    expect((moved as { set: Props }).set.points).toBeUndefined()
    const bent = diff(
      board(line({})),
      [
        line({
          points: [
            [0, 0],
            [3, 3],
          ],
        }),
      ],
      {},
    )[0]
    expect(Object.keys((bent as { set: Props }).set)).toEqual(
      expect.arrayContaining(['points', 'x', 'y', 'width', 'height', 'startBinding']),
    )
  })

  test('what an arrow or a label adds to a shape goes as an addition, never as the whole list', () => {
    const arrow = { id: 'arrow', type: 'arrow' }
    const label = { id: 'label', type: 'text' }
    const ops = diff(board(element('1', { boundElements: [arrow] })), [element('1', { boundElements: [label] })], {})
    expect(ops[0]).toMatchObject({ bind: { add: [label], remove: ['arrow'] } })
    expect((ops[0] as { set: Props }).set.boundElements).toBeUndefined()
  })

  test('an element marked clean is not compared again until it or the server changes', () => {
    const marks: Marks = new Map()
    const server = board(element('1'))
    const mine = element('1') as LocalElement & { x: number }
    expect(diff(server, [mine], {}, new Set(), marks)).toEqual([])
    Object.assign(mine, { x: 5 })
    expect(diff(server, [mine], {}, new Set(), marks)).toEqual([])
    Object.assign(mine, { version: 2 })
    expect(diff(server, [mine], {}, new Set(), marks)).toHaveLength(1)
  })
})

describe('what comes in', () => {
  const change = (server: Board, ops: WhiteboardOp[], ...mine: LocalElement[]) => {
    const after = applyOps(server, ops)
    return rebase(server, after, local(...mine))
  }

  test('another person’s property is taken and one changed here is kept', () => {
    const changes = change(
      board(element('1')),
      [update('1', { x: 50, strokeColor: '#ff0000' })],
      element('1', { x: 7, version: 2 }),
    )
    expect(changes).toEqual([{ id: '1', set: { strokeColor: '#ff0000' } }])
  })

  test('the echo of what was sent changes nothing, even when it was changed again since', () => {
    expect(change(board(element('1')), [update('1', { x: 7 })], element('1', { x: 9 }))).toEqual([])
  })

  test('an element removed by another person goes, even one changed here', () => {
    expect(change(board(element('1')), [{ op: 'delete', id: '1' }], element('1', { x: 7 }))).toEqual([
      { id: '1', remove: true },
    ])
  })

  test('an element removed here stays removed, and comes back when another person restores it', () => {
    const gone = element('1', { isDeleted: true })
    expect(change(board(element('1')), [update('1', { x: 7 })], gone)).toEqual([{ id: '1', set: { x: 7 } }])
    const back = change(board(), [{ op: 'add', element: project(element('1')) }], gone)
    expect(back).toMatchObject([{ id: '1', add: { id: '1' } }])
  })

  test('two arrows attached to one shape by two people both stay', () => {
    const theirs = { id: 'theirs', type: 'arrow' }
    const mine = { id: 'mine', type: 'arrow' }
    const changes = change(
      board(element('1')),
      [{ op: 'update', id: '1', bind: { add: [theirs] } }],
      element('1', { boundElements: [mine] }),
    )
    expect(changes).toEqual([{ id: '1', set: { boundElements: [theirs, mine] } }])
  })

  test('two people who label one shape at once hold its labels in the server’s order', () => {
    const bind = (id: string) => update('1', {}, { bind: { add: [{ id, type: 'text' }] } })
    const server = [bind('a'), bind('b')]
    const orders = ['a', 'b'].map((mine) => {
      let known = board(element('1'))
      let here = element('1', { boundElements: [{ id: mine, type: 'text' }] })
      for (const op of server) {
        const next = applyOps(known, [op])
        for (const c of rebase(known, next, local(here))) here = { ...here, ...('set' in c ? c.set : {}) }
        known = next
      }
      return (here as unknown as { boundElements: { id: string }[] }).boundElements.map((b) => b.id)
    })
    expect(orders).toEqual([
      ['a', 'b'],
      ['a', 'b'],
    ])
  })

  test('a path being changed here is not mixed with another person’s', () => {
    const line = (more: Props) => element('1', { type: 'line', points: [[0, 0]], ...more })
    const theirs = update('1', { points: [[1, 1]], width: 99, strokeColor: '#ff0000' })
    const changes = change(board(line({})), [theirs], line({ points: [[2, 2]] }))
    expect(changes).toEqual([{ id: '1', set: { strokeColor: '#ff0000' } }])
  })

  test('the background follows the server unless it was changed here', () => {
    const before = { viewBackgroundColor: '#ffffff', gridSize: 20 }
    const after = { viewBackgroundColor: '#eeeeee', gridSize: 10 }
    expect(rebaseView(before, after, { viewBackgroundColor: '#000000', gridSize: 20 })).toEqual({ gridSize: 10 })
    expect(rebaseView(before, before, before)).toBeNull()
  })
})

test('two people who change different things and swap their changes end with the same board', () => {
  let server = board(element('1'), element('2'))
  const seen = { a: server, b: server }
  const canvas = {
    a: local(element('1', { x: 5, version: 2 }), element('2')),
    b: local(element('1', { strokeColor: '#ff0000', version: 2 }), element('2', { isDeleted: true, version: 2 })),
  }
  const batches = [diff(seen.a, canvas.a.values(), {}), diff(seen.b, canvas.b.values(), {})]
  for (const batch of batches) {
    server = applyOps(server, batch)
    for (const who of ['a', 'b'] as const) {
      const next = applyOps(seen[who], batch)
      for (const one of rebase(seen[who], next, canvas[who])) {
        const have = canvas[who].get(one.id) as LocalElement
        const set = 'set' in one ? one.set : 'remove' in one ? { isDeleted: true } : one.add
        canvas[who].set(one.id, { ...have, ...set })
      }
      seen[who] = next
    }
  }
  expect(server.elements.get('1')).toMatchObject({ x: 5, strokeColor: '#ff0000' })
  for (const who of ['a', 'b'] as const) {
    expect(canvas[who].get('1')).toMatchObject({ x: 5, strokeColor: '#ff0000' })
    expect(canvas[who].get('2')?.isDeleted).toBe(true)
    expect(diff(server, canvas[who].values(), {})).toEqual([])
  }
})

describe('a batch whose answer was lost', () => {
  const view = (viewBackgroundColor: string) => ({ op: 'view', set: { viewBackgroundColor } }) as WhiteboardOp
  const arrow = (id: string) => ({ id, type: 'arrow' })

  test('is seen in the background only when it is the one it set', () => {
    const now = applyOps(board(), [view('#111111')])
    expect(seenIn([view('#111111')], now)).toEqual([view('#111111')])
    expect(seenIn([view('#222222')], now)).toEqual([{ op: 'view', set: {} }])
  })

  test('is seen in the arrows it attached and detached, and not in the others', () => {
    const bind = { add: [arrow('new'), arrow('missing')], remove: ['old', 'kept'] }
    const now = board(element('1', { boundElements: [arrow('kept'), arrow('new')] }))
    expect(seenIn([update('1', {}, { bind })], now)).toMatchObject([{ bind: { add: [arrow('new')], remove: ['old'] } }])
  })

  test('is seen in an element that is gone', () => {
    const gone = { op: 'delete', id: '1' } as WhiteboardOp
    expect(seenIn([gone], board())).toEqual([gone])
    expect(seenIn([gone], board(element('1')))).toEqual([])
  })
})

describe('what the canvas last agreed on with the server', () => {
  const view = (viewBackgroundColor: string) => ({ op: 'view', set: { viewBackgroundColor } }) as WhiteboardOp
  const arrow = (id: string) => ({ id, type: 'arrow' })
  const white = { viewBackgroundColor: '#ffffff' }

  test('follows the server, except where something was changed here or is on its way', () => {
    const base = board(element('1'), element('2'))
    const server = applyOps(base, [update('1', { x: 9, y: 9, angle: 9 }), update('2', { x: 9 })])
    const mine = local(element('1', { x: 5 }), element('2'))
    const next = catchUp(base, server, [update('1', { y: 1 })], mine, white)
    expect(next.elements.get('1')).toMatchObject({ x: 0, y: 0, angle: 9 })
    expect(next.elements.get('2')).toBe(server.elements.get('2'))
  })

  test('keeps where a line was while its points are changed here', () => {
    const line = (more: Props) => element('1', { type: 'line', points: [[0, 0]], ...more })
    const base = board(line({}))
    const server = applyOps(base, [update('1', { x: 9 })])
    const next = catchUp(base, server, [], local(line({ points: [[5, 5]] })), white)
    expect(next.elements.get('1')).toMatchObject({ x: 0 })
    expect(rebase(next, server, local(line({})))).toEqual([{ id: '1', set: { x: 9 } }])
  })

  test('keeps an element whose removal is on its way as it was', () => {
    const base = board(element('1'))
    const server = applyOps(base, [update('1', { x: 9 })])
    const next = catchUp(base, server, [{ op: 'delete', id: '1' }], local(element('1')), white)
    expect(next.elements.get('1')).toMatchObject({ x: 0 })
  })

  test('keeps a background being changed here or on its way', () => {
    const base = board()
    const server = applyOps(base, [view('#222222')])
    expect(catchUp(base, server, [], local(), white).view).toEqual(server.view)
    expect(catchUp(base, server, [], local(), { viewBackgroundColor: '#111111' }).view).toEqual(base.view)
    expect(catchUp(base, server, [view('#111111')], local(), white).view).toEqual(base.view)
  })

  test('keeps an arrow another person detached while it was being detached here', () => {
    const base = board(element('1', { boundElements: [arrow('a'), arrow('b')] }))
    const detach = [update('1', {}, { bind: { remove: ['a'] } })]
    const server = applyOps(base, [...detach, update('1', {}, { bind: { add: [arrow('c')] } })])
    const back = local(element('1', { boundElements: [arrow('a'), arrow('b'), arrow('c')] }))
    const next = catchUp(base, server, detach, back, white)
    expect(rebase(next, server, back)).toEqual([{ id: '1', set: { boundElements: [arrow('b'), arrow('c')] } }])
  })
})

test('a refused batch goes back to what the server has', () => {
  const server = board(element('1'))
  const ops: WhiteboardOp[] = [update('1', { x: 9 }), { op: 'add', element: { id: 'new' } }]
  expect(revert(ops, server)).toMatchObject([
    { id: '1', add: { id: '1', x: 0 } },
    { id: 'new', remove: true },
  ])
})

test('only what the server accepts is kept of an element', () => {
  const kept = project(
    element('1', {
      customData: { a: 1 },
      link: 'javascript:alert(1)',
      x: Number.NaN,
      type: 'frame',
      name: 'é'.repeat(300),
    }),
  )
  expect(kept).toMatchObject({ link: null, x: 0 })
  expect(kept.customData).toBeUndefined()
  expect(new TextEncoder().encode(kept.name as string).length).toBeLessThanOrEqual(200)
  expect(project(element('1', { type: 'text', text: 'a\ud800b' })).text).toBe('a\ufffdb')
})

test.each([
  ['https://example.com/a', 'https://example.com/a'],
  ['example.com', 'https://example.com'],
  ['mailto:ana@example.com', 'mailto:ana@example.com'],
  ['javascript:alert(1)', null],
  ['data:text/html,x', null],
  ['https://', null],
  ['two words', null],
  ['', null],
])('the link %s is kept as %s', (link, kept) => {
  expect(safeLink(link)).toBe(kept)
})

test('the links kept here are those the server keeps', () => {
  const cases: { link: string; kept: boolean }[] = JSON.parse(
    readFileSync('../internal/whiteboard/scene/testdata/links.json', 'utf8'),
  )
  expect(cases.length).toBeGreaterThan(20)
  for (const { link, kept } of cases) expect([link, safeLink(link) === link]).toEqual([link, kept])
})

test('a long stroke is sent with short numbers, and says the same once it is stored', () => {
  const points = Array.from({ length: 7000 }, (_, i) => [i / 3, Math.sin(i) * 100])
  const stroke = element('1', { type: 'freedraw', points, pressures: points.map((_, i) => (i % 7) / 7) })
  const [op] = diff(board(), [stroke], {})
  expect(new TextEncoder().encode(JSON.stringify(op)).length).toBeLessThan(200 << 10)
  const stored = applyOps(board(), [op])
  expect(diff(stored, [stroke], {})).toEqual([])
  const sent = (stored.elements.get('1') as { points: number[][] }).points
  expect(sent.every(([x, y], i) => Math.abs(x - points[i][0]) < 0.001 && Math.abs(y - points[i][1]) < 0.001)).toBe(true)
})

test('a batch holds so many operations and bytes, and always at least one', () => {
  const ops: WhiteboardOp[] = Array.from({ length: 5 }, (_, i) => ({ op: 'delete', id: `element-${i}` }))
  expect(batchOf(ops, 3, 1000)).toHaveLength(3)
  expect(batchOf(ops, 5, 80)).toHaveLength(2)
  expect(batchOf(ops, 5, 1)).toHaveLength(1)
})

test('an event that is not a batch of operations is refused', () => {
  const add = { op: 'add', element: { id: '1' } }
  expect(parseOps({ seq: 2, ops: [add, { op: 'view', set: {} }, { op: 'delete', id: '1' }] })?.ops).toHaveLength(3)
  for (const bad of [
    null,
    {},
    { seq: 'x', ops: [] },
    { seq: 1, ops: [{ op: 'order', id: '1' }] },
    { seq: 1, ops: [{ op: 'add' }] },
  ]) {
    expect(parseOps(bad)).toBeNull()
  }
})

test('an image is sent with its description alone, and one named by no file is not sent', () => {
  const picture = element('1', {
    type: 'image',
    fileId: 'f',
    status: 'error',
    scale: [1, 1],
    crop: null,
    customData: { alt: 'é'.repeat(1500), from: 'elsewhere' },
  })
  const [op] = diff(board(), [picture], {})
  const sent = op.op === 'add' ? op.element : {}
  expect(sent).toMatchObject({ fileId: 'f', status: 'saved', crop: null })
  expect(Object.keys(sent.customData as object)).toEqual(['alt'])
  expect(altOf(sent)).toBe('é'.repeat(1000))
})
