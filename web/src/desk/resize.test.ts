import { expect, test } from 'vitest'
import { type GroupNode, groupsOf, type Layout, type LayoutNode, resize } from './layout'

const group = (g: string, ...tabs: [string, string][]): GroupNode => ({
  group: g,
  active: tabs[0][0],
  tabs: tabs.map(([id, path]) => ({ id, path: `/w/1/${path}` })),
})
const split = (axis: 'row' | 'column', sizes: number[], ...children: LayoutNode[]): LayoutNode => ({
  split: axis,
  sizes,
  children,
})

const nested = (): Layout => ({
  v: 1,
  focus: 'gb',
  root: split(
    'row',
    [0.4, 0.6],
    group('ga', ['ta', 'home']),
    split('column', [0.5, 0.5], group('gb', ['tb', 'boards']), group('gc', ['tc', 'apps'])),
  ),
})

const sizesAt = (l: Layout) => {
  const root = l.root as Extract<LayoutNode, { split: string }>
  return { outer: root.sizes, inner: (root.children[1] as Extract<LayoutNode, { split: string }>).sizes }
}

test('resizing a split changes only that split’s sizes, and leaves every group, tab and the focus as they were', () => {
  const start = nested()
  const { layout, reason } = resize(start, [1], [0.3, 0.7])
  expect(reason).toBeUndefined()
  expect(sizesAt(layout)).toEqual({ outer: [0.4, 0.6], inner: [0.3, 0.7] })
  expect(layout.focus).toBe('gb')
  expect(groupsOf(layout)).toEqual(groupsOf(start))
  expect(sizesAt(start).inner).toEqual([0.5, 0.5])
  const outer = resize(start, [], [0.25, 0.75]).layout
  expect(sizesAt(outer)).toEqual({ outer: [0.25, 0.75], inner: [0.5, 0.5] })
})

test('a path that names no split is refused and the layout is returned as it was', () => {
  const start = nested()
  for (const path of [[0], [2], [1, 0], [1, 5], [0, 0], [-1], [1, 0, 0], [1, 5, 0], [5, 0]]) {
    const refused = resize(start, path, [0.5, 0.5])
    expect(refused.reason, path.join('/')).toBe('not_found')
    expect(refused.layout).toBe(start)
  }
  const lone: Layout = { v: 1, focus: 'ga', root: group('ga', ['ta', 'home']) }
  expect(resize(lone, [], [0.5, 0.5]).reason).toBe('not_found')
  expect(resize({ v: 1, focus: '', root: null }, [], [0.5, 0.5]).reason).toBe('not_found')
})

test('sizes the server would refuse are refused here and change nothing', () => {
  const start = nested()
  const tries: [number[], string][] = [
    [[0.05, 0.95], 'invalid_sizes'],
    [[0.95, 0.05], 'invalid_sizes'],
    [[0.5, 0.2], 'invalid_sizes'],
    [[0.5, 0.5, 0.5], 'invalid_split'],
    [[1], 'invalid_split'],
    [[Number.NaN, 0.5], 'invalid_sizes'],
    [[0.5, Number.NaN], 'invalid_sizes'],
    [[Number.POSITIVE_INFINITY, 0.5], 'invalid_sizes'],
    [[0.5, Number.NEGATIVE_INFINITY], 'invalid_sizes'],
    [[-0.5, 1.5], 'invalid_sizes'],
    [[0, 1], 'invalid_sizes'],
  ]
  for (const [sizes, reason] of tries) {
    const refused = resize(start, [1], sizes)
    expect(refused.reason, sizes.join()).toBe(reason)
    expect(refused.layout).toBe(start)
  }
  expect(resize(start, [1], [0.1, 0.9]).reason).toBeUndefined()
  expect(resize(start, [1], [0.9, 0.1]).reason).toBeUndefined()
})

test('sizes that are the split’s own return the same layout, so nothing is saved', () => {
  const start = nested()
  const same = resize(start, [1], [0.5, 0.5])
  expect(same.reason).toBeUndefined()
  expect(same.layout).toBe(start)
})
