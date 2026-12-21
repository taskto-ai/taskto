import { isRoutePath } from '../routePath'
import { isSideList, type SideList, sameSideList } from './side'

export const MAX_GROUPS = 6
export const MAX_TABS = 60
export const MAX_TABS_PER_GROUP = 20
export const MAX_DEPTH = 3
export const MIN_CHILDREN = 2
export const MAX_CHILDREN = 4
export const MIN_SIZE = 0.1
export const MAX_SIZE = 0.9
const SIZE_SLACK = 0.01

export type Tab = { id: string; path: string; side?: SideList }
export type GroupNode = { group: string; active: string; tabs: Tab[] }
export type SplitNode = { split: 'row' | 'column'; sizes: number[]; children: LayoutNode[] }
export type LayoutNode = GroupNode | SplitNode
export type Layout = { v: 1; focus: string; root: LayoutNode | null }
export type Reason =
  | 'too_many_groups'
  | 'too_many_tabs'
  | 'too_deep'
  | 'invalid_split'
  | 'invalid_sizes'
  | 'invalid_group'
  | 'invalid_path'
  | 'invalid_side'
  | 'duplicate_id'
  | 'active'
  | 'focus'
  | 'not_found'
  | 'last_tab'
export type Change = { layout: Layout; reason?: Reason }

export const isGroup = (n: LayoutNode): n is GroupNode => 'group' in n

export function groupsOf(l: Layout): GroupNode[] {
  const walk = (n: LayoutNode): GroupNode[] => (isGroup(n) ? [n] : n.children.flatMap(walk))
  return l.root ? walk(l.root) : []
}

export function shownGroup(l: Layout): GroupNode {
  const groups = groupsOf(l)
  return groups.find((g) => g.group === l.focus) ?? groups[0]
}

export function tabCount(l: Layout): number {
  return groupsOf(l).reduce((sum, g) => sum + g.tabs.length, 0)
}

export function focusedTab(l: Layout): Tab | null {
  const g = groupsOf(l).find((x) => x.group === l.focus)
  return g?.tabs.find((x) => x.id === g.active) ?? null
}

export function findTabByPath(l: Layout, path: string): { tabId: string; covered: string } | null {
  for (const g of groupsOf(l)) {
    const found = g.tabs.find((x) => x.path === path)
    if (found) return { tabId: found.id, covered: g.active }
  }
  return null
}

function violation(l: Layout): Reason | null {
  if (!l.root) return l.focus === '' ? null : 'focus'
  const seen = new Set<string>()
  let groups = 0
  let tabs = 0
  const walk = (n: LayoutNode, depth: number): Reason | null => {
    if (depth > MAX_DEPTH) return 'too_deep'
    if (isGroup(n)) {
      groups += 1
      tabs += n.tabs.length
      if (groups > MAX_GROUPS) return 'too_many_groups'
      if (n.tabs.length === 0) return 'invalid_group'
      if (n.tabs.length > MAX_TABS_PER_GROUP || tabs > MAX_TABS) return 'too_many_tabs'
      for (const key of [n.group, ...n.tabs.map((x) => x.id)]) {
        if (seen.has(key)) return 'duplicate_id'
        seen.add(key)
      }
      if (!n.tabs.some((x) => x.id === n.active)) return 'active'
      if (n.tabs.some((x) => !isRoutePath(stored(x.path)))) return 'invalid_path'
      return n.tabs.some((x) => x.side !== undefined && !isSideList(x.side)) ? 'invalid_side' : null
    }
    if (n.children.length < MIN_CHILDREN || n.children.length > MAX_CHILDREN || n.sizes.length !== n.children.length) {
      return 'invalid_split'
    }
    const sum = n.sizes.reduce((a, b) => a + b, 0)
    if (
      n.sizes.some((s) => !Number.isFinite(s) || s < MIN_SIZE - 1e-9 || s > MAX_SIZE + 1e-9) ||
      Math.abs(sum - 1) > SIZE_SLACK
    ) {
      return 'invalid_sizes'
    }
    for (const child of n.children) {
      const reason = walk(child, depth + 1)
      if (reason) return reason
    }
    return null
  }
  const reason = walk(l.root, 1)
  if (reason) return reason
  return groupsOf(l).some((g) => g.group === l.focus) ? null : 'focus'
}

export function readLayout(raw: unknown, workspace: number): Layout | null {
  try {
    const layout = raw as Layout
    if (layout.v !== 1 || violation(layout) !== null) return null
    return groupsOf(layout).every((g) => g.tabs.every((x) => isRoutePath(x.path, workspace))) ? layout : null
  } catch {
    return null
  }
}

function freshIds(l: Layout, count: number): string[] {
  const taken = new Set(groupsOf(l).flatMap((g) => [g.group, ...g.tabs.map((x) => x.id)]))
  const made: string[] = []
  while (made.length < count) {
    const next = Math.random().toString(36).slice(2, 10)
    if (next !== '' && !taken.has(next)) {
      taken.add(next)
      made.push(next)
    }
  }
  return made
}

const MAX_PATH_BYTES = 512

const stored = (path: string): string =>
  new TextEncoder().encode(path).length > MAX_PATH_BYTES ? path.split('/').slice(0, 4).join('/') : path

export const storable = (l: Layout): Layout => JSON.parse(JSON.stringify(l), (k, v) => (k === 'path' ? stored(v) : v))

function newGroup(l: Layout, path: string): GroupNode {
  const [group, tab] = freshIds(l, 2)
  return { group, active: tab, tabs: [{ id: tab, path }] }
}

export function single(path: string): Layout {
  const g = newGroup({ v: 1, focus: '', root: null }, path)
  return { v: 1, focus: g.group, root: g }
}

const refuse = (l: Layout, reason: Reason): Change => ({ layout: l, reason })

function commit(prev: Layout, next: Layout): Change {
  const reason = violation(next)
  return reason ? refuse(prev, reason) : { layout: next }
}

type Visit = (n: LayoutNode) => LayoutNode | null | undefined

function edit(n: LayoutNode, visit: Visit): LayoutNode | null {
  const replaced = visit(n)
  if (replaced !== undefined) return replaced
  if (isGroup(n)) return n
  const kept: { node: LayoutNode; size: number }[] = []
  n.children.forEach((child, i) => {
    const next = edit(child, visit)
    if (next) kept.push({ node: next, size: n.sizes[i] })
  })
  if (kept.length === n.children.length) {
    return kept.every((k, i) => k.node === n.children[i]) ? n : { ...n, children: kept.map((k) => k.node) }
  }
  if (kept.length <= 1) return kept[0]?.node ?? null
  const total = kept.reduce((sum, k) => sum + k.size, 0)
  return { ...n, children: kept.map((k) => k.node), sizes: kept.map((k) => Math.round((k.size / total) * 1e4) / 1e4) }
}

const withGroup = (l: Layout, next: GroupNode, focus = l.focus): Layout => ({
  ...l,
  focus,
  root: l.root ? edit(l.root, (n) => (isGroup(n) && n.group === next.group ? next : undefined)) : null,
})

function locate(l: Layout, tabId: string) {
  const group = groupsOf(l).find((g) => g.tabs.some((x) => x.id === tabId))
  return group ? { group, tab: group.tabs.find((x) => x.id === tabId) as Tab } : null
}

export function focusGroup(l: Layout, groupId: string): Change {
  if (l.focus === groupId) return { layout: l }
  return groupsOf(l).some((g) => g.group === groupId) ? { layout: { ...l, focus: groupId } } : refuse(l, 'not_found')
}

export function activate(l: Layout, tabId: string): Change {
  const found = locate(l, tabId)
  if (!found) return refuse(l, 'not_found')
  if (found.group.active === tabId && l.focus === found.group.group) return { layout: l }
  return { layout: withGroup(l, { ...found.group, active: tabId }, found.group.group) }
}

export function setSide(l: Layout, tabId: string, side: SideList): Change {
  const found = locate(l, tabId)
  if (!found) return refuse(l, 'not_found')
  if (sameSideList(found.tab.side, side)) return { layout: l }
  const tabs = found.group.tabs.map((x) => (x.id === tabId ? { ...x, side } : x))
  return commit(l, withGroup(l, { ...found.group, tabs }))
}

export function openTab(l: Layout, groupId: string, path: string): Change {
  const group = groupsOf(l).find((g) => g.group === groupId)
  if (!group) return refuse(l, 'not_found')
  const [tab] = freshIds(l, 1)
  return commit(l, withGroup(l, { ...group, active: tab, tabs: [...group.tabs, { id: tab, path }] }, groupId))
}

export function openInTab(l: Layout, groupId: string, path: string): Change {
  const group = groupsOf(l).find((g) => g.group === groupId)
  if (!group) return refuse(l, 'not_found')
  const open = group.tabs.find((x) => x.path === path)
  return open ? activate(l, open.id) : openTab(l, groupId, path)
}

export function navigateTab(l: Layout, tabId: string, path: string): Change {
  const found = locate(l, tabId)
  if (!found) return refuse(l, 'not_found')
  if (found.tab.path === path) return { layout: l }
  const tabs = found.group.tabs.map((x) => (x.id === tabId ? { ...x, path } : x))
  return commit(l, withGroup(l, { ...found.group, tabs }))
}

export function closeTab(l: Layout, tabId: string): Change {
  const found = locate(l, tabId)
  if (!found) return refuse(l, 'not_found')
  if (tabCount(l) === 1) return refuse(l, 'last_tab')
  const { group } = found
  if (group.tabs.length > 1) {
    const at = group.tabs.findIndex((x) => x.id === tabId)
    const tabs = group.tabs.filter((x) => x.id !== tabId)
    const active = group.active === tabId ? tabs[Math.min(at, tabs.length - 1)].id : group.active
    return commit(l, withGroup(l, { ...group, tabs, active }))
  }
  return closePane(l, group.group)
}

export function closePane(l: Layout, id: string, keepOnly = false): Change {
  const before = groupsOf(l)
  const group = before.find((g) => g.group === id)
  if (!group) return refuse(l, 'not_found')
  if (before.length === 1) return refuse(l, 'last_tab')
  if (keepOnly) return commit(l, { ...l, root: group, focus: id })
  const rest = before.filter((g) => g.group !== group.group)
  const focus = l.focus === group.group ? rest[Math.min(before.indexOf(group), rest.length - 1)].group : l.focus
  const root = l.root ? edit(l.root, (n) => (isGroup(n) && n.group === group.group ? null : undefined)) : null
  return commit(l, { ...l, focus, root })
}

export function resize(l: Layout, splitPath: number[], sizes: number[]): Change {
  const target = (n: LayoutNode, rest: number[]): LayoutNode | undefined => {
    if (rest.length === 0) return n
    const child = isGroup(n) ? undefined : n.children[rest[0]]
    return child ? target(child, rest.slice(1)) : undefined
  }
  const node = l.root ? target(l.root, splitPath) : undefined
  if (!node || isGroup(node)) return refuse(l, 'not_found')
  if (sizes.length === node.sizes.length && sizes.every((s, i) => s === node.sizes[i])) return { layout: l }
  const root = edit(l.root as LayoutNode, (n) => (n === node ? { ...node, sizes } : undefined))
  return commit(l, { ...l, root })
}

export type Rect = { x: number; y: number; w: number; h: number }

export function placements(l: Layout): Record<string, Rect> {
  const placed: Record<string, Rect> = {}
  const walk = (n: LayoutNode, at: Rect) => {
    if (isGroup(n)) {
      placed[n.group] = at
      return
    }
    const total = n.sizes.reduce((a, b) => a + b, 0)
    let offset = 0
    n.children.forEach((child, i) => {
      const share = n.sizes[i] / total
      walk(
        child,
        n.split === 'row'
          ? { x: at.x + at.w * offset, y: at.y, w: at.w * share, h: at.h }
          : { x: at.x, y: at.y + at.h * offset, w: at.w, h: at.h * share },
      )
      offset += share
    })
  }
  if (l.root) walk(l.root, { x: 0, y: 0, w: 1, h: 1 })
  return placed
}

export type Span = [number, number]
export type Grid = { columns: number[]; rows: number[]; cells: Record<string, { column: Span; row: Span }> }

const SCALE = 1e4

export function gridOf(l: Layout): Grid {
  const placed = placements(l)
  const lines = (from: (r: Rect) => number, size: (r: Rect) => number) => {
    const at = new Set<number>()
    for (const r of Object.values(placed)) {
      at.add(Math.round(from(r) * SCALE))
      at.add(Math.round((from(r) + size(r)) * SCALE))
    }
    return [...at].sort((a, b) => a - b)
  }
  const across = lines(
    (r) => r.x,
    (r) => r.w,
  )
  const down = lines(
    (r) => r.y,
    (r) => r.h,
  )
  const gaps = (all: number[]) => all.slice(1).map((v, i) => v - all[i])
  const span = (all: number[], from: number, size: number): Span => [
    all.indexOf(Math.round(from * SCALE)) + 1,
    all.indexOf(Math.round((from + size) * SCALE)) + 1,
  ]
  return {
    columns: gaps(across),
    rows: gaps(down),
    cells: Object.fromEntries(
      Object.entries(placed).map(([group, r]) => [
        group,
        { column: span(across, r.x, r.w), row: span(down, r.y, r.h) },
      ]),
    ),
  }
}

export type Bar = {
  key: string
  path: number[]
  axis: SplitNode['split']
  index: number
  sizes: number[]
  extent: number
  column: Span
  row: Span
}

const leavesOf = (n: LayoutNode): string => (isGroup(n) ? n.group : n.children.map(leavesOf).join(','))

export function barsOf(l: Layout): Bar[] {
  const grid = gridOf(l)
  const lines = (gaps: number[]) => gaps.reduce((all, gap) => [...all, all[all.length - 1] + gap], [0])
  const across = lines(grid.columns)
  const down = lines(grid.rows)
  const line = (all: number[], at: number) => all.indexOf(Math.round(at * SCALE)) + 1
  const span = (all: number[], from: number, size: number): Span => [line(all, from), line(all, from + size)]
  const bars: Bar[] = []
  const walk = (n: LayoutNode, at: Rect, path: number[]) => {
    if (isGroup(n)) return
    const row = n.split === 'row'
    const total = n.sizes.reduce((a, b) => a + b, 0)
    let offset = 0
    n.children.forEach((child, i) => {
      const share = n.sizes[i] / total
      const x = row ? at.x + at.w * offset : at.x
      const y = row ? at.y : at.y + at.h * offset
      if (i > 0) {
        const edge = row ? line(across, x) : line(down, y)
        bars.push({
          key: `${leavesOf(n.children[i - 1])}|${leavesOf(child)}`,
          path,
          axis: n.split,
          index: i - 1,
          sizes: n.sizes,
          extent: row ? at.w : at.h,
          column: row ? [edge, edge + 1] : span(across, at.x, at.w),
          row: row ? span(down, at.y, at.h) : [edge, edge + 1],
        })
      }
      walk(child, row ? { x, y, w: at.w * share, h: at.h } : { x, y, w: at.w, h: at.h * share }, [...path, i])
      offset += share
    })
  }
  if (l.root) walk(l.root, { x: 0, y: 0, w: 1, h: 1 }, [])
  return bars
}

export type Side = 'inline-start' | 'inline-end' | 'block-start' | 'block-end'
export type Step = 'previous' | 'next'

const axisOf = (side: Side): SplitNode['split'] => (side.startsWith('inline') ? 'row' : 'column')
const comesFirst = (side: Side) => side.endsWith('start')

function beside(root: LayoutNode | null, groupId: string, added: GroupNode, side: Side): LayoutNode | null {
  if (!root) return null
  const axis = axisOf(side)
  const first = comesFirst(side)
  return edit(root, (n) => {
    if (isGroup(n)) {
      return n.group === groupId
        ? { split: axis, sizes: [0.5, 0.5], children: first ? [added, n] : [n, added] }
        : undefined
    }
    const at = n.children.findIndex((c) => isGroup(c) && c.group === groupId)
    if (at < 0 || n.split !== axis || n.children.length >= MAX_CHILDREN) return undefined
    const children = [...n.children]
    children.splice(first ? at : at + 1, 0, added)
    const sizes = [...n.sizes]
    sizes.splice(at, 1, n.sizes[at] / 2, n.sizes[at] / 2)
    return { ...n, children, sizes }
  })
}

export function splitGroup(l: Layout, groupId: string, path: string, axis: SplitNode['split'] = 'row'): Change {
  if (!groupsOf(l).some((g) => g.group === groupId)) return refuse(l, 'not_found')
  const added = newGroup(l, path)
  const side: Side = axis === 'row' ? 'inline-end' : 'block-end'
  return commit(l, { ...l, focus: added.group, root: beside(l.root, groupId, added, side) })
}

function without(l: Layout, found: NonNullable<ReturnType<typeof locate>>): Layout {
  const { group, tab } = found
  if (group.tabs.length === 1) {
    const root = l.root ? edit(l.root, (n) => (isGroup(n) && n.group === group.group ? null : undefined)) : null
    return { ...l, root }
  }
  const at = group.tabs.findIndex((x) => x.id === tab.id)
  const tabs = group.tabs.filter((x) => x.id !== tab.id)
  const active = group.active === tab.id ? tabs[Math.min(at, tabs.length - 1)].id : group.active
  return withGroup(l, { ...group, tabs, active })
}

export function moveTab(l: Layout, tabId: string, toGroupId: string, index?: number): Change {
  const from = locate(l, tabId)
  const to = groupsOf(l).find((g) => g.group === toGroupId)
  if (!from || !to) return refuse(l, 'not_found')
  const before = from.group.group === toGroupId ? to.tabs.findIndex((x) => x.id === tabId) : -1
  const others = to.tabs.filter((x) => x.id !== tabId)
  const at =
    index === undefined
      ? others.length
      : Math.max(0, Math.min(others.length, index - (before >= 0 && before < index ? 1 : 0)))
  const tabs = [...others.slice(0, at), from.tab, ...others.slice(at)]
  if (before >= 0) {
    const unchanged = tabs.every((x, i) => x.id === to.tabs[i].id)
    return unchanged ? { layout: l } : commit(l, withGroup(l, { ...to, tabs }))
  }
  return commit(l, withGroup(without(l, from), { ...to, tabs, active: tabId }, toGroupId))
}

export function moveTabToSplit(l: Layout, tabId: string, toGroupId: string, side: Side): Change {
  const from = locate(l, tabId)
  if (!from || !groupsOf(l).some((g) => g.group === toGroupId)) return refuse(l, 'not_found')
  if (from.group.tabs.length === 1 && from.group.group === toGroupId) return { layout: l }
  const [group] = freshIds(l, 1)
  const added: GroupNode = { group, active: tabId, tabs: [from.tab] }
  return commit(l, { ...l, focus: group, root: beside(without(l, from).root, toGroupId, added, side) })
}

export function neighbour(l: Layout, groupId: string, step: Step): GroupNode | null {
  const all = groupsOf(l)
  const at = all.findIndex((g) => g.group === groupId)
  return at < 0 ? null : (all[at + (step === 'next' ? 1 : -1)] ?? null)
}

function entry(n: LayoutNode, axis: SplitNode['split'], forward: boolean): GroupNode {
  if (isGroup(n)) return n
  return entry(n.children[n.split === axis && !forward ? n.children.length - 1 : 0], axis, forward)
}

function across(
  n: LayoutNode,
  groupId: string,
  axis: SplitNode['split'],
  forward: boolean,
): { holds: boolean; to: GroupNode | null } {
  if (isGroup(n)) return { holds: n.group === groupId, to: null }
  for (let i = 0; i < n.children.length; i++) {
    const inner = across(n.children[i], groupId, axis, forward)
    if (!inner.holds) continue
    if (inner.to || n.split !== axis) return inner
    const next = n.children[i + (forward ? 1 : -1)]
    return { holds: true, to: next ? entry(next, axis, forward) : null }
  }
  return { holds: false, to: null }
}

export function neighbourOnSide(l: Layout, groupId: string, side: Side): GroupNode | null {
  return l.root ? across(l.root, groupId, axisOf(side), !comesFirst(side)).to : null
}

export function closeOthers(l: Layout, tabId: string): Change {
  const found = locate(l, tabId)
  if (!found) return refuse(l, 'not_found')
  if (found.group.tabs.length === 1) return { layout: l }
  return { layout: withGroup(l, { ...found.group, tabs: [found.tab], active: tabId }, found.group.group) }
}

export type Beside =
  | { kind: 'existing'; group: string; tab: string; replaces: string | null }
  | { kind: 'next'; group: string; replaces: string }
  | { kind: 'split'; group: string }
  | { kind: 'inline'; group: string; replaces: string | null }

export function besideAt(l: Layout, groupId: string, path: string, focusStays = false): Beside | null {
  const groups = groupsOf(l)
  const at = groups.findIndex((g) => g.group === groupId)
  if (at < 0) return null
  const existing = groups.find((g) => g.group !== groupId && g.tabs.some((x) => x.path === path))
  if (existing) {
    const tab = existing.tabs.find((x) => x.path === path) as Tab
    const replaces = existing.active === tab.id ? null : existing.active
    return { kind: 'existing', group: existing.group, tab: tab.id, replaces }
  }
  const next = groups.at(at + 1)
  if (next && !openTab(l, next.group, path).reason) return { kind: 'next', group: next.group, replaces: next.active }
  if (!splitGroup(l, groupId, path).reason) return { kind: 'split', group: groupId }
  if (!openTab(l, groupId, path).reason)
    return { kind: 'inline', group: groupId, replaces: focusStays ? null : groups[at].active }
  return null
}

export function openBeside(l: Layout, groupId: string, path: string, focusStays: boolean): Change {
  const at = besideAt(l, groupId, path, focusStays)
  if (!at) return refuse(l, groupsOf(l).some((g) => g.group === groupId) ? 'too_many_tabs' : 'not_found')
  const done =
    at.kind === 'existing'
      ? activate(l, at.tab)
      : at.kind === 'split'
        ? splitGroup(l, groupId, path)
        : openTab(l, at.group, path)
  if (!focusStays || done.reason) return done
  const kept = at.kind === 'inline' ? groupsOf(l).find((g) => g.group === groupId) : undefined
  const opened = kept ? groupsOf(done.layout).find((g) => g.group === groupId) : undefined
  const layout = kept && opened ? withGroup(done.layout, { ...opened, active: kept.active }) : done.layout
  return { layout: { ...layout, focus: groupId } }
}
