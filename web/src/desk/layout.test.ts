import { expect, test } from 'vitest'
import {
  activate,
  barsOf,
  besideAt,
  closeOthers,
  closeTab,
  findTabByPath,
  focusedTab,
  focusGroup,
  type GroupNode,
  gridOf,
  groupsOf,
  isGroup,
  type Layout,
  type LayoutNode,
  MAX_CHILDREN,
  MAX_GROUPS,
  MAX_TABS,
  MAX_TABS_PER_GROUP,
  moveTab,
  moveTabToSplit,
  navigateTab,
  neighbour,
  neighbourOnSide,
  openBeside,
  openInTab,
  openTab,
  readLayout,
  type SplitNode,
  single,
  splitGroup,
  storable,
  tabCount,
} from './layout'

const p = (name: string) => `/w/1/${name}`
const group = (g: string, ...tabs: [string, string][]): GroupNode => ({
  group: g,
  active: tabs[0][0],
  tabs: tabs.map(([id, path]) => ({ id, path: p(path) })),
})
const row = (sizes: number[], ...children: LayoutNode[]): LayoutNode => ({ split: 'row', sizes, children })
const desk = (root: LayoutNode, focus: string): Layout => ({ v: 1, focus, root })
const twoPanes = () =>
  desk(row([0.5, 0.5], group('ga', ['ta', 'home'], ['tb', 'boards']), group('gb', ['tc', 'apps'])), 'ga')
const paths = (l: Layout) => groupsOf(l).map((g) => g.tabs.map((x) => x.path))

test('single makes one pane with one tab that is focused', () => {
  const l = single(p('home'))
  expect(groupsOf(l)).toHaveLength(1)
  expect(focusedTab(l)?.path).toBe(p('home'))
  expect(l.focus).toBe(groupsOf(l)[0].group)
})

test('opening a tab adds it to the group, activates it and focuses the group', () => {
  const start = focusGroup(twoPanes(), 'ga').layout
  const { layout, reason } = openTab(start, 'gb', p('settings'))
  expect(reason).toBeUndefined()
  expect(layout.focus).toBe('gb')
  expect(paths(layout)[1]).toEqual([p('apps'), p('settings')])
  expect(focusedTab(layout)?.path).toBe(p('settings'))
})

test('opening in a tab adds a tab to the pane, or activates the tab of that pane that already has the path', () => {
  const added = openInTab(twoPanes(), 'ga', p('settings'))
  expect(added.reason).toBeUndefined()
  expect(paths(added.layout)[0]).toEqual([p('home'), p('boards'), p('settings')])
  expect(focusedTab(added.layout)?.path).toBe(p('settings'))
  const again = openInTab(twoPanes(), 'ga', p('boards'))
  expect(paths(again.layout)[0]).toEqual([p('home'), p('boards')])
  expect(focusedTab(again.layout)?.id).toBe('tb')
  const elsewhere = openInTab(twoPanes(), 'ga', p('apps'))
  expect(paths(elsewhere.layout)[0]).toEqual([p('home'), p('boards'), p('apps')])
  expect(openInTab(twoPanes(), 'gz', p('apps')).reason).toBe('not_found')
})

test('a group takes at most 20 tabs, and the desk 60, and a refused open leaves the layout as it was', () => {
  let l = single(p('home'))
  const first = groupsOf(l)[0].group
  for (let i = 1; i < MAX_TABS_PER_GROUP; i++) l = openTab(l, first, p('boards')).layout
  expect(tabCount(l)).toBe(MAX_TABS_PER_GROUP)
  const refused = openTab(l, first, p('boards'))
  expect(refused.reason).toBe('too_many_tabs')
  expect(refused.layout).toBe(l)

  let wide = single(p('home'))
  for (let i = 1; i < MAX_GROUPS; i++) wide = splitGroup(wide, wide.focus, p('home')).layout
  for (const g of groupsOf(wide)) {
    for (let i = 1; i < MAX_TABS_PER_GROUP && tabCount(wide) < MAX_TABS; i++)
      wide = openTab(wide, g.group, p('apps')).layout
  }
  expect(tabCount(wide)).toBe(MAX_TABS)
  expect(openTab(wide, wide.focus, p('apps')).reason).toBe('too_many_tabs')
})

test('splitting puts the new pane on the asked side, focuses it, and keeps the sizes valid', () => {
  const start = single(p('home'))
  const first = start.focus
  const after = splitGroup(start, first, p('boards')).layout
  const root = after.root as LayoutNode
  expect(isGroup(root)).toBe(false)
  if (!isGroup(root)) {
    expect(root.split).toBe('row')
    expect(root.sizes).toEqual([0.5, 0.5])
    expect((root.children[0] as GroupNode).group).toBe(first)
  }
  expect(after.focus).not.toBe(first)
  expect(focusedTab(after)?.path).toBe(p('boards'))
})

test('splitting along the axis of the parent adds a sibling and halves the size of the one split', () => {
  const l = desk(row([0.4, 0.6], group('ga', ['ta', 'home']), group('gb', ['tb', 'boards'])), 'ga')
  const next = splitGroup(l, 'gb', p('apps')).layout
  const root = next.root as { sizes: number[]; children: LayoutNode[] }
  expect(root.children).toHaveLength(3)
  expect(root.sizes[0]).toBe(0.4)
  expect(root.sizes[1]).toBeCloseTo(0.3)
  expect(root.sizes[2]).toBeCloseTo(0.3)
})

test('a split refuses a seventh pane, a fifth sibling and a fourth level', () => {
  let l = single(p('home'))
  for (let i = 1; i < MAX_GROUPS; i++) l = splitGroup(l, l.focus, p('home')).layout
  expect(groupsOf(l)).toHaveLength(MAX_GROUPS)
  const seventh = splitGroup(l, l.focus, p('home'))
  expect(seventh.reason).toBe('too_many_groups')
  expect(seventh.layout).toBe(l)

  let siblings = single(p('home'))
  for (let i = 1; i < MAX_CHILDREN; i++) siblings = splitGroup(siblings, siblings.focus, p('home')).layout
  expect((siblings.root as { children: LayoutNode[] }).children).toHaveLength(MAX_CHILDREN)
  const fifth = splitGroup(siblings, siblings.focus, p('home')).layout
  expect((fifth.root as { children: LayoutNode[] }).children).toHaveLength(MAX_CHILDREN)
  expect(groupsOf(fifth)).toHaveLength(MAX_CHILDREN + 1)

  const column: LayoutNode = {
    split: 'column',
    sizes: [0.5, 0.5],
    children: [group('ga', ['ta', 'home']), group('gb', ['tb', 'home'])],
  }
  const deep = desk(row([0.5, 0.5], column, group('gc', ['tc', 'home'])), 'ga')
  expect(splitGroup(deep, 'ga', p('home')).reason).toBe('too_deep')
})

test('closing the active tab activates its neighbour; closing another keeps the active one', () => {
  const l = desk(
    row([0.5, 0.5], group('ga', ['ta', 'home'], ['tb', 'boards'], ['tc', 'apps']), group('gb', ['td', 'settings'])),
    'ga',
  )
  const mid = activate(l, 'tb').layout
  expect(groupsOf(closeTab(mid, 'tb').layout)[0].active).toBe('tc')
  const last = activate(l, 'tc').layout
  expect(groupsOf(closeTab(last, 'tc').layout)[0].active).toBe('tb')
  expect(groupsOf(closeTab(mid, 'ta').layout)[0].active).toBe('tb')
})

test('closing the last tab of a pane removes it, collapses the split and moves the focus', () => {
  const l = twoPanes()
  const closed = closeTab(focusGroup(l, 'gb').layout, 'tc').layout
  expect(isGroup(closed.root as LayoutNode)).toBe(true)
  expect(closed.focus).toBe('ga')
  expect(paths(closed)).toEqual([[p('home'), p('boards')]])
})

test('closing a pane in a split of three keeps the others and spreads its size over them', () => {
  const l = desk(
    row([0.2, 0.3, 0.5], group('ga', ['ta', 'home']), group('gb', ['tb', 'boards']), group('gc', ['tc', 'apps'])),
    'gb',
  )
  const closed = closeTab(l, 'tb').layout
  const root = closed.root as { sizes: number[]; children: LayoutNode[] }
  expect(root.children).toHaveLength(2)
  expect(root.sizes.reduce((a, b) => a + b, 0)).toBeCloseTo(1)
  expect(root.sizes[0]).toBeCloseTo(0.2 / 0.7, 3)
  expect(closed.focus).toBe('gc')
})

test('the only tab of the desk is never closed', () => {
  const l = single(p('home'))
  const refused = closeTab(l, focusedTab(l)?.id ?? '')
  expect(refused.reason).toBe('last_tab')
  expect(refused.layout).toBe(l)
  expect(closeTab(l, 'nope').reason).toBe('not_found')
})

test('activating a tab focuses its pane, and focusing a missing pane changes nothing', () => {
  const l = twoPanes()
  const next = activate(l, 'tb').layout
  expect(next.focus).toBe('ga')
  expect(groupsOf(next)[0].active).toBe('tb')
  expect(activate(next, 'tb').layout).toBe(next)
  expect(focusGroup(l, 'gb').layout.focus).toBe('gb')
  expect(focusGroup(l, 'zz').layout).toBe(l)
  expect(focusGroup(l, 'zz').reason).toBe('not_found')
})

test('navigating a tab changes only its path, and a refused path keeps the layout', () => {
  const l = twoPanes()
  const next = navigateTab(l, 'tc', p('settings')).layout
  expect(paths(next)).toEqual([[p('home'), p('boards')], [p('settings')]])
  expect(navigateTab(l, 'tc', p('apps')).layout).toBe(l)
  const refused = navigateTab(l, 'tc', 'https://example.com')
  expect(refused.reason).toBe('invalid_path')
  expect(refused.layout).toBe(l)
})

test('findTabByPath finds the first tab with exactly that path', () => {
  const l = twoPanes()
  expect(findTabByPath(l, p('apps'))).toEqual({ tabId: 'tc', covered: 'tc' })
  expect(findTabByPath(l, p('boards'))).toEqual({ tabId: 'tb', covered: 'ta' })
  expect(findTabByPath(l, p('apps/1'))).toBeNull()
  expect(findTabByPath(l, '/w/2/apps')).toBeNull()
})

test('a layout from the server is read only when it holds every rule and stays in the workspace', () => {
  const good = twoPanes()
  expect(readLayout(JSON.parse(JSON.stringify(good)), 1)).toEqual(good)
  expect(readLayout(good, 2)).toBeNull()
  expect(readLayout({ v: 1, focus: '', root: null }, 1)).toEqual({ v: 1, focus: '', root: null })
  expect(readLayout({ ...good, v: 2 }, 1)).toBeNull()
  expect(readLayout({ ...good, focus: 'zz' }, 1)).toBeNull()
  expect(readLayout(row([0.5], group('ga', ['ta', 'home'])), 1)).toBeNull()
  expect(
    readLayout(
      { v: 1, focus: 'ga', root: row([0.95, 0.05], group('ga', ['ta', 'home']), group('gb', ['tb', 'apps'])) },
      1,
    ),
  ).toBeNull()
  expect(readLayout({ v: 1, focus: 'ga', root: group('ga', ['ta', 'home'], ['ta', 'apps']) }, 1)).toBeNull()
  expect(readLayout({ v: 1, focus: 'ga', root: { ...group('ga', ['ta', 'home']), active: 'zz' } }, 1)).toBeNull()
  expect(readLayout({ v: 1, focus: 'ga', root: { group: 'ga', active: 'ta', tabs: [] } }, 1)).toBeNull()
  expect(readLayout('nope', 1)).toBeNull()
  expect(readLayout({ v: 1, focus: 'ga', root: { group: 'ga' } }, 1)).toBeNull()
})

test('a path longer than the server keeps is stored as its section, and a layout is otherwise stored as it is', () => {
  const long = `knowledge/${encodeURIComponent('字'.repeat(60))}`
  expect(new TextEncoder().encode(p(long)).length).toBeGreaterThan(512)
  const l = desk(row([0.5, 0.5], group('ga', ['ta', long], ['tb', 'boards']), group('gb', ['tc', 'apps'])), 'ga')
  const stored = storable(l)
  expect(paths(stored)).toEqual([[p('knowledge'), p('boards')], [p('apps')]])
  expect(paths(l)[0][0]).toBe(p(long))
  expect(storable(twoPanes())).toEqual(twoPanes())
})

const beside = (l: Layout, from: string, path: string, stays = true) => openBeside(l, from, p(path), stays)

test('opening beside a path another pane already has activates that tab and adds none', () => {
  const l = desk(row([0.5, 0.5], group('ga', ['ta', 'home']), group('gb', ['tc', 'apps'], ['td', 'boards'])), 'ga')
  const { layout, reason } = beside(l, 'ga', 'boards')
  expect(reason).toBeUndefined()
  expect(tabCount(layout)).toBe(3)
  expect(groupsOf(layout)[1].active).toBe('td')
  expect(paths(layout)[0]).toEqual([p('home')])
})

test('a path that only the source pane has is opened in the next pane, and the source keeps its page', () => {
  const { layout, reason } = beside(twoPanes(), 'ga', 'settings')
  expect(reason).toBeUndefined()
  expect(paths(layout)).toEqual([
    [p('home'), p('boards')],
    [p('apps'), p('settings')],
  ])
  expect(groupsOf(layout)[0].active).toBe('ta')
  expect(groupsOf(layout)[1].active).not.toBe('tc')
})

test('the last pane splits at the inline end, and the source keeps its page', () => {
  const l = single(p('conversations'))
  const from = l.focus
  const { layout, reason } = openBeside(l, from, p('knowledge'), true)
  expect(reason).toBeUndefined()
  expect(paths(layout)).toEqual([[p('conversations')], [p('knowledge')]])
  expect(layout.focus).toBe(from)
})

test('the source pane keeps the focus when asked, and the new pane takes it otherwise', () => {
  const l = twoPanes()
  expect(beside(l, 'ga', 'settings', true).layout.focus).toBe('ga')
  expect(beside(l, 'ga', 'settings', false).layout.focus).toBe('gb')
  const existing = desk(row([0.5, 0.5], group('ga', ['ta', 'home']), group('gb', ['tc', 'apps'])), 'ga')
  expect(beside(existing, 'ga', 'apps', true).layout.focus).toBe('ga')
  expect(beside(existing, 'ga', 'apps', false).layout.focus).toBe('gb')
})

const sixPanes = (lastTabs: number) =>
  desk(
    row(
      [0.25, 0.25, 0.25, 0.25],
      group('g1', ['a1', 'home']),
      group('g2', ['a2', 'home']),
      group('g3', ['a3', 'home']),
      row(
        [0.34, 0.33, 0.33],
        group('g4', ['a4', 'home']),
        group('g5', ['a5', 'home']),
        group('g6', ...Array.from({ length: lastTabs }, (_, i): [string, string] => [`x${i}`, 'boards'])),
      ),
    ),
    'g6',
  )

test('when the next pane is full the source splits', () => {
  const crowd = Array.from({ length: MAX_TABS_PER_GROUP }, (_, i): [string, string] => [`x${i}`, 'boards'])
  const full = desk(row([0.5, 0.5], group('ga', ['ta', 'home']), group('gb', ...crowd)), 'ga')
  const { layout, reason } = beside(full, 'ga', 'settings')
  expect(reason).toBeUndefined()
  expect(groupsOf(layout)).toHaveLength(3)
  expect(paths(layout)[1]).toEqual([p('settings')])
})

test('when no pane can be added a tab opens in the source pane, which keeps its page', () => {
  const l = sixPanes(1)
  expect(groupsOf(l)).toHaveLength(MAX_GROUPS)
  const { layout, reason } = beside(l, 'g6', 'settings')
  expect(reason).toBeUndefined()
  expect(groupsOf(layout)).toHaveLength(MAX_GROUPS)
  expect(paths(layout).at(-1)).toEqual([p('boards'), p('settings')])
  expect(layout.focus).toBe('g6')
  expect(groupsOf(layout).at(-1)?.active).toBe('x0')
  expect(besideAt(l, 'g6', p('settings'), true)).toMatchObject({ kind: 'inline', replaces: null })
  const moved = beside(l, 'g6', 'settings', false)
  expect(focusedTab(moved.layout)?.path).toBe(p('settings'))
  expect(besideAt(l, 'g6', p('settings'), false)).toMatchObject({ kind: 'inline', replaces: 'x0' })
})

test('nothing fits: the layout comes back as it was with a reason, and an unknown pane is refused', () => {
  const l = sixPanes(MAX_TABS_PER_GROUP)
  const refused = beside(l, 'g6', 'settings')
  expect(refused.reason).toBe('too_many_tabs')
  expect(refused.layout).toBe(l)
  expect(beside(l, 'nope', 'settings')).toEqual({ layout: l, reason: 'not_found' })
})

test('a path that another tab of the source pane has does not switch the source pane away from its page', () => {
  const l = desk(row([0.5, 0.5], group('ga', ['ta', 'home'], ['tb', 'boards']), group('gb', ['tc', 'apps'])), 'ga')
  const { layout } = beside(l, 'ga', 'boards')
  expect(groupsOf(layout)[0].active).toBe('ta')
  expect(paths(layout)[1]).toEqual([p('apps'), p('boards')])
})

const column = (sizes: number[], ...children: LayoutNode[]): LayoutNode => ({ split: 'column', sizes, children })
const ids = (l: Layout) => groupsOf(l).map((g) => g.tabs.map((x) => x.id))

test('moving a tab within its pane reorders it before the tab at that index, and no index appends', () => {
  const l = desk(
    row([0.5, 0.5], group('ga', ['ta', 'home'], ['tb', 'boards'], ['tc', 'apps']), group('gb', ['td', 'settings'])),
    'gb',
  )
  expect(ids(moveTab(l, 'tc', 'ga', 0).layout)[0]).toEqual(['tc', 'ta', 'tb'])
  expect(ids(moveTab(l, 'ta', 'ga', 2).layout)[0]).toEqual(['tb', 'ta', 'tc'])
  expect(ids(moveTab(l, 'ta', 'ga').layout)[0]).toEqual(['tb', 'tc', 'ta'])
  const moved = moveTab(l, 'tb', 'ga', 0).layout
  expect(moved.focus).toBe('gb')
  expect(groupsOf(moved)[0].active).toBe('ta')
  const same = moveTab(l, 'ta', 'ga', 0).layout
  expect(ids(same)[0]).toEqual(['ta', 'tb', 'tc'])
  const quiet = moveTab(focusGroup(l, 'ga').layout, 'ta', 'ga', 1).layout
  expect(quiet.focus).toBe('ga')
  expect(moveTab(activate(l, 'ta').layout, 'ta', 'ga', 1).layout).toEqual(activate(l, 'ta').layout)
})

test('reordering inside a pane never changes which tab is shown or which pane is focused', () => {
  const l = desk(row([0.5, 0.5], group('ga', ['ta', 'home'], ['tb', 'boards']), group('gb', ['tc', 'apps'])), 'gb')
  const { layout } = moveTab(l, 'tb', 'ga', 0)
  expect(ids(layout)[0]).toEqual(['tb', 'ta'])
  expect(groupsOf(layout)[0].active).toBe('ta')
  expect(layout.focus).toBe('gb')
})

test('moving a tab to another pane puts it there, active and focused, and leaves the source its next tab', () => {
  const l = desk(row([0.5, 0.5], group('ga', ['ta', 'home'], ['tb', 'boards']), group('gb', ['tc', 'apps'])), 'ga')
  const { layout, reason } = moveTab(l, 'ta', 'gb', 0)
  expect(reason).toBeUndefined()
  expect(ids(layout)).toEqual([['tb'], ['ta', 'tc']])
  expect(layout.focus).toBe('gb')
  expect(groupsOf(layout)[1].active).toBe('ta')
  expect(groupsOf(layout)[0].active).toBe('tb')
  expect(ids(moveTab(l, 'tb', 'gb').layout)).toEqual([['ta'], ['tc', 'tb']])
})

test('moving the last tab of a pane removes the pane and a split left with one child gives way to it', () => {
  const l = desk(row([0.5, 0.5], group('ga', ['ta', 'home'], ['tb', 'boards']), group('gb', ['tc', 'apps'])), 'gb')
  const { layout } = moveTab(l, 'tc', 'ga')
  expect(isGroup(layout.root as LayoutNode)).toBe(true)
  expect(ids(layout)).toEqual([['ta', 'tb', 'tc']])
  const three = desk(
    row([0.2, 0.3, 0.5], group('ga', ['ta', 'home']), group('gb', ['tb', 'boards']), group('gc', ['tc', 'apps'])),
    'ga',
  )
  const fewer = moveTab(three, 'tb', 'gc').layout
  const root = fewer.root as Extract<LayoutNode, { split: string }>
  expect(root.children).toHaveLength(2)
  expect(root.sizes.reduce((a, b) => a + b, 0)).toBeCloseTo(1)
})

test('a move that would break a limit, or name a missing tab or pane, changes nothing and says why', () => {
  let l = single(p('home'))
  const first = l.focus
  l = splitGroup(l, first, p('apps')).layout
  const other = l.focus
  for (let i = 1; i < MAX_TABS_PER_GROUP; i++) l = openTab(l, first, p('boards')).layout
  const full = moveTab(l, groupsOf(l)[1].tabs[0].id, first)
  expect(full.reason).toBe('too_many_tabs')
  expect(full.layout).toBe(l)
  expect(moveTab(l, 'nope', first).reason).toBe('not_found')
  expect(moveTab(l, groupsOf(l)[1].tabs[0].id, 'zz').reason).toBe('not_found')
  expect(moveTabToSplit(l, 'nope', first, 'inline-end').reason).toBe('not_found')
  expect(moveTabToSplit(l, groupsOf(l)[0].tabs[0].id, 'zz', 'inline-end').reason).toBe('not_found')
  expect(other).not.toBe(first)
})

test('moving a tab to a side splits that pane and puts the tab in the new half, on each side', () => {
  const l = desk(row([0.5, 0.5], group('ga', ['ta', 'home'], ['tb', 'boards']), group('gb', ['tc', 'apps'])), 'ga')
  const start = moveTabToSplit(l, 'tb', 'gb', 'inline-start').layout
  expect(ids(start)).toEqual([['ta'], ['tb'], ['tc']])
  expect((start.root as Extract<LayoutNode, { split: string }>).split).toBe('row')
  expect(start.focus).toBe(groupsOf(start)[1].group)
  expect(groupsOf(start)[1].active).toBe('tb')
  expect(ids(moveTabToSplit(l, 'tb', 'gb', 'inline-end').layout)).toEqual([['ta'], ['tc'], ['tb']])

  const above = moveTabToSplit(l, 'tb', 'gb', 'block-start').layout
  const nested = (above.root as Extract<LayoutNode, { split: string }>).children[1] as Extract<
    LayoutNode,
    { split: string }
  >
  expect(nested.split).toBe('column')
  expect(ids({ ...above, root: nested })).toEqual([['tb'], ['tc']])
  const below = moveTabToSplit(l, 'tb', 'gb', 'block-end').layout
  const under = (below.root as Extract<LayoutNode, { split: string }>).children[1] as Extract<
    LayoutNode,
    { split: string }
  >
  expect(ids({ ...below, root: under })).toEqual([['tc'], ['tb']])
  expect(under.sizes).toEqual([0.5, 0.5])
})

test('moving to a side of the pane the tab is in splits that pane, and its only tab has nowhere to split to', () => {
  const l = desk(row([0.5, 0.5], group('ga', ['ta', 'home'], ['tb', 'boards']), group('gb', ['tc', 'apps'])), 'gb')
  expect(ids(moveTabToSplit(l, 'tb', 'ga', 'inline-end').layout)).toEqual([['ta'], ['tb'], ['tc']])
  const alone = moveTabToSplit(l, 'tc', 'gb', 'block-end')
  expect(alone.layout).toBe(l)
  expect(alone.reason).toBeUndefined()
})

test('a split of the same direction takes the new pane as a sibling, and a limit refuses the rest', () => {
  const four = desk(
    row(
      [0.25, 0.25, 0.25, 0.25],
      group('ga', ['ta', 'home'], ['t0', 'boards']),
      group('gb', ['tb', 'boards']),
      group('gc', ['tc', 'apps']),
      group('gd', ['td', 'settings']),
    ),
    'ga',
  )
  const full = moveTabToSplit(four, 't0', 'gb', 'inline-end')
  expect(groupsOf(full.layout)).toHaveLength(5)
  const fullRoot = full.layout.root as Extract<LayoutNode, { split: string }>
  expect(fullRoot.children).toHaveLength(4)
  expect(ids({ ...full.layout, root: fullRoot.children[1] })).toEqual([['tb'], ['t0']])
  const mid = desk(row([0.5, 0.5], group('ga', ['ta', 'home'], ['t0', 'boards']), group('gb', ['tb', 'boards'])), 'ga')
  const sibling = moveTabToSplit(mid, 't0', 'gb', 'inline-start').layout
  const root = sibling.root as Extract<LayoutNode, { split: string }>
  expect(root.children).toHaveLength(3)
  expect(root.sizes).toEqual([0.5, 0.25, 0.25])

  let six = single(p('home'))
  for (let i = 1; i < MAX_GROUPS; i++) six = splitGroup(six, six.focus, p('home')).layout
  six = openTab(six, groupsOf(six)[0].group, p('apps')).layout
  const refused = moveTabToSplit(six, focusedTab(six)?.id ?? '', groupsOf(six)[1].group, 'block-end')
  expect(refused.reason).toBe('too_many_groups')
  expect(refused.layout).toBe(six)
  const swap = desk(row([0.5, 0.5], group('ga', ['ta', 'home']), group('gb', ['tb', 'boards'])), 'ga')
  expect(moveTabToSplit(swap, 'ta', 'gb', 'block-end').reason).toBeUndefined()
})

test('a pane too small to halve refuses a split beside it', () => {
  const narrow = desk(
    row([0.15, 0.85], group('ga', ['ta', 'home'], ['t0', 'boards']), group('gb', ['tb', 'apps'])),
    'gb',
  )
  const refused = moveTabToSplit(narrow, 't0', 'ga', 'inline-end')
  expect(refused.reason).toBe('invalid_sizes')
  expect(refused.layout).toBe(narrow)
})

test('the pane before and after one in reading order, and none past either end', () => {
  const l = desk(
    row(
      [0.5, 0.5],
      group('ga', ['ta', 'home']),
      column([0.5, 0.5], group('gb', ['tb', 'boards']), group('gc', ['tc', 'apps'])),
    ),
    'ga',
  )
  expect(neighbour(l, 'ga', 'next')?.group).toBe('gb')
  expect(neighbour(l, 'gb', 'next')?.group).toBe('gc')
  expect(neighbour(l, 'gc', 'previous')?.group).toBe('gb')
  expect(neighbour(l, 'gb', 'previous')?.group).toBe('ga')
  expect(neighbour(l, 'ga', 'previous')).toBeNull()
  expect(neighbour(l, 'gc', 'next')).toBeNull()
  expect(neighbour(l, 'zz', 'next')).toBeNull()
})

test('the pane on a side of one is found across the split that has it, and none where there is none', () => {
  const l = desk(
    row(
      [0.5, 0.5],
      group('ga', ['ta', 'home']),
      column([0.5, 0.5], group('gb', ['tb', 'boards']), group('gc', ['tc', 'apps'])),
    ),
    'ga',
  )
  expect(neighbourOnSide(l, 'ga', 'inline-end')?.group).toBe('gb')
  expect(neighbourOnSide(l, 'gc', 'inline-start')?.group).toBe('ga')
  expect(neighbourOnSide(l, 'gb', 'block-end')?.group).toBe('gc')
  expect(neighbourOnSide(l, 'gc', 'block-start')?.group).toBe('gb')
  expect(neighbourOnSide(l, 'ga', 'inline-start')).toBeNull()
  expect(neighbourOnSide(l, 'ga', 'block-end')).toBeNull()
  expect(neighbourOnSide(l, 'gb', 'block-start')).toBeNull()
  expect(neighbourOnSide(l, 'gc', 'inline-end')).toBeNull()
  const wide = desk(
    row(
      [0.5, 0.5],
      column([0.5, 0.5], group('gb', ['tb', 'boards']), group('gc', ['tc', 'apps'])),
      group('ga', ['ta', 'home']),
    ),
    'ga',
  )
  expect(neighbourOnSide(wide, 'ga', 'inline-start')?.group).toBe('gb')
  expect(neighbourOnSide(wide, 'gb', 'inline-end')?.group).toBe('ga')
})

test('closing the other tabs keeps the one asked, active and focused, and a pane of one changes nothing', () => {
  const l = desk(
    row([0.5, 0.5], group('ga', ['ta', 'home'], ['tb', 'boards'], ['t0', 'apps']), group('gb', ['tc', 'apps'])),
    'gb',
  )
  const { layout } = closeOthers(l, 'tb')
  expect(ids(layout)).toEqual([['tb'], ['tc']])
  expect(groupsOf(layout)[0].active).toBe('tb')
  expect(layout.focus).toBe('ga')
  expect(closeOthers(l, 'tc').layout).toBe(l)
  expect(closeOthers(l, 'nope').reason).toBe('not_found')
})

test('splitting below puts the new pane under the one split, and a split of another axis wraps only that pane', () => {
  const start = desk(row([0.5, 0.5], group('ga', ['ta', 'home']), group('gb', ['tb', 'home'])), 'ga')
  const below = splitGroup(start, 'ga', p('boards'), 'column').layout
  const root = below.root as SplitNode
  const first = root.children[0] as SplitNode
  expect(root.split).toBe('row')
  expect(first.split).toBe('column')
  expect(first.children.map((c) => (c as GroupNode).group)[0]).toBe('ga')
  expect(first.sizes).toEqual([0.5, 0.5])
  expect(root.children[1]).toBe(start.root && (start.root as SplitNode).children[1])
  expect(below.focus).toBe((first.children[1] as GroupNode).group)
  const again = splitGroup(below, below.focus, p('apps'), 'column').layout
  expect(((again.root as SplitNode).children[0] as SplitNode).children).toHaveLength(3)
})

test('the grid gives each pane the tracks between the edges of the splits around it', () => {
  const column: LayoutNode = {
    split: 'column',
    sizes: [0.25, 0.75],
    children: [group('gb', ['tb', 'home']), group('gc', ['tc', 'home'])],
  }
  const grid = gridOf(desk(row([0.4, 0.6], group('ga', ['ta', 'home']), column), 'ga'))
  expect(grid.columns).toEqual([4000, 6000])
  expect(grid.rows).toEqual([2500, 7500])
  expect(grid.cells.ga).toEqual({ column: [1, 2], row: [1, 3] })
  expect(grid.cells.gb).toEqual({ column: [2, 3], row: [1, 2] })
  expect(grid.cells.gc).toEqual({ column: [2, 3], row: [2, 3] })
})

test('panes of splits that do not line up share a grid that spans both', () => {
  const left: LayoutNode = {
    split: 'column',
    sizes: [0.5, 0.5],
    children: [group('ga', ['ta', 'home']), group('gb', ['tb', 'home'])],
  }
  const right: LayoutNode = {
    split: 'column',
    sizes: [0.25, 0.75],
    children: [group('gc', ['tc', 'home']), group('gd', ['td', 'home'])],
  }
  const grid = gridOf(desk(row([0.5, 0.5], left, right), 'ga'))
  expect(grid.rows).toEqual([2500, 2500, 5000])
  expect(grid.cells.ga.row).toEqual([1, 3])
  expect(grid.cells.gb.row).toEqual([3, 4])
  expect(grid.cells.gc.row).toEqual([1, 2])
  expect(grid.cells.gd.row).toEqual([2, 4])
})

test('each bar sits on the edge between two children and spans only the split it belongs to', () => {
  const left: LayoutNode = {
    split: 'column',
    sizes: [0.5, 0.5],
    children: [group('ga', ['ta', 'home']), group('gb', ['tb', 'home'])],
  }
  const right: LayoutNode = {
    split: 'column',
    sizes: [0.25, 0.75],
    children: [group('gc', ['tc', 'home']), group('gd', ['td', 'home'])],
  }
  const bars = barsOf(desk(row([0.5, 0.5], left, right), 'ga'))
  expect(bars.map((b) => [b.path, b.axis, b.index])).toEqual([
    [[0], 'column', 0],
    [[], 'row', 0],
    [[1], 'column', 0],
  ])
  expect(bars[0]).toMatchObject({ column: [1, 2], row: [3, 4], extent: 1 })
  expect(bars[1]).toMatchObject({ column: [2, 3], row: [1, 4], extent: 1 })
  expect(bars[2]).toMatchObject({ column: [2, 3], row: [2, 3], extent: 1 })
  const beside = barsOf(
    desk(
      row(
        [0.5, 0.5],
        row([0.4, 0.6], group('ga', ['ta', 'home']), group('gb', ['tb', 'home'])),
        group('gc', ['tc', 'home']),
      ),
      'ga',
    ),
  )
  expect(beside.map((b) => [b.path, b.extent])).toEqual([
    [[0], 0.5],
    [[], 1],
  ])
  expect(barsOf(desk(group('ga', ['ta', 'home']), 'ga'))).toEqual([])
})
