import { expect, test } from 'vitest'
import {
  activate,
  closeOthers,
  type GroupNode,
  groupsOf,
  type Layout,
  moveTab,
  moveTabToSplit,
  navigateTab,
  openTab,
  readLayout,
  setSide,
  storable,
} from './layout'
import { clampSideWidth, isSideList } from './side'

const p = (name: string) => `/w/1/${name}`
const side = (width: number, collapsed = false) => ({ collapsed, width })
const group = (g: string, ...tabs: { id: string; path: string; side?: ReturnType<typeof side> }[]): GroupNode => ({
  group: g,
  active: tabs[0].id,
  tabs,
})
const withSide = (): Layout => ({
  v: 1,
  focus: 'ga',
  root: {
    split: 'row',
    sizes: [0.5, 0.5],
    children: [
      group('ga', { id: 'ta', path: p('conversations'), side: side(320, true) }, { id: 'tb', path: p('boards') }),
      group('gb', { id: 'tc', path: p('apps') }),
    ],
  },
})
const sideOf = (l: Layout, id: string) =>
  groupsOf(l)
    .flatMap((g) => g.tabs)
    .find((x) => x.id === id)?.side

test('a side list is two fields and a whole width from 200 to 600, and nothing else', () => {
  expect(isSideList(side(200))).toBe(true)
  expect(isSideList(side(600, true))).toBe(true)
  for (const bad of [
    side(199),
    side(601),
    side(0),
    side(300.5),
    { collapsed: false },
    { width: 300 },
    { collapsed: 'no', width: 300 },
    { collapsed: false, width: '300' },
    { collapsed: false, width: 300, extra: 1 },
    [300],
    null,
  ]) {
    expect(isSideList(bad)).toBe(false)
  }
})

test('a layout with a bad side list is refused with its own reason, and one without is read as before', () => {
  const bad = withSide()
  groupsOf(bad)[0].tabs[0].side = side(9000)
  expect(readLayout(bad, 1)).toBeNull()
  expect(setSide(withSide(), 'ta', side(9000))).toMatchObject({ reason: 'invalid_side' })
  expect(setSide(withSide(), 'ta', side(300.5))).toMatchObject({ reason: 'invalid_side' })
  const plain = readLayout(withSide(), 1)
  expect(plain).not.toBeNull()
  const none: Layout = { v: 1, focus: 'ga', root: group('ga', { id: 'ta', path: p('home') }) }
  expect(readLayout(JSON.parse(JSON.stringify(none)), 1)).toEqual(none)
})

test('setSide changes one tab, and setting the same value returns the same layout', () => {
  const l = withSide()
  const same = setSide(l, 'ta', side(320, true))
  expect(same.layout).toBe(l)
  const next = setSide(l, 'tc', side(400)).layout
  expect(sideOf(next, 'tc')).toEqual(side(400))
  expect(sideOf(next, 'ta')).toEqual(side(320, true))
  expect(sideOf(next, 'tb')).toBeUndefined()
  expect(setSide(l, 'nope', side(400))).toMatchObject({ reason: 'not_found' })
})

test('every operation keeps a tab’s side list', () => {
  const l = withSide()
  expect(sideOf(navigateTab(l, 'ta', p('conversations/4')).layout, 'ta')).toEqual(side(320, true))
  expect(sideOf(activate(l, 'ta').layout, 'ta')).toEqual(side(320, true))
  expect(sideOf(moveTab(l, 'ta', 'gb').layout, 'ta')).toEqual(side(320, true))
  expect(sideOf(moveTabToSplit(l, 'ta', 'gb', 'inline-end').layout, 'ta')).toEqual(side(320, true))
  expect(sideOf(openTab(l, 'ga', p('home')).layout, 'ta')).toEqual(side(320, true))
  expect(sideOf(closeOthers(l, 'tb').layout, 'ta')).toBeUndefined()
  expect(sideOf(closeOthers(l, 'ta').layout, 'ta')).toEqual(side(320, true))
  expect(sideOf(storable(l), 'ta')).toEqual(side(320, true))
})

test('a width is rounded and held between 200 and 600', () => {
  expect(clampSideWidth(100)).toBe(200)
  expect(clampSideWidth(900)).toBe(600)
  expect(clampSideWidth(300.6)).toBe(301)
  expect(clampSideWidth(Number.NaN)).toBe(304)
})
