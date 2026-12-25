import type { WhiteboardBound, WhiteboardOp } from '../api'

export type Props = Record<string, unknown>
export type LocalElement = { readonly id: string; readonly type: string; readonly isDeleted?: boolean }
export type Board = { elements: ReadonlyMap<string, Props>; view: Props }
export type Change = { id: string; add: Props } | { id: string; set: Props } | { id: string; remove: true }
type UpdateOp = Extract<WhiteboardOp, { op: 'update' }>
export type Marks = Map<string, { version: unknown; nonce: unknown; server: Props }>

const COMMON = [
  'id',
  'type',
  'x',
  'y',
  'width',
  'height',
  'angle',
  'strokeColor',
  'backgroundColor',
  'fillStyle',
  'strokeWidth',
  'strokeStyle',
  'roundness',
  'roughness',
  'opacity',
  'seed',
  'version',
  'versionNonce',
  'updated',
  'index',
  'groupIds',
  'frameId',
  'boundElements',
  'link',
  'locked',
]
const LINEAR = ['points', 'startBinding', 'endBinding', 'startArrowhead', 'endArrowhead']
const OWN: Record<string, readonly string[]> = {
  rectangle: [],
  diamond: [],
  ellipse: [],
  frame: ['name'],
  line: LINEAR,
  arrow: [...LINEAR, 'elbowed', 'fixedSegments', 'startIsSpecial', 'endIsSpecial'],
  freedraw: ['points', 'pressures', 'simulatePressure'],
  image: ['fileId', 'status', 'scale', 'crop', 'customData'],
  text: [
    'text',
    'originalText',
    'fontSize',
    'fontFamily',
    'textAlign',
    'verticalAlign',
    'containerId',
    'autoResize',
    'lineHeight',
  ],
}
const STAMPS = ['version', 'versionNonce', 'updated']
const FIXED = ['id', 'type', 'fileId', 'boundElements', ...STAMPS]
const PATH_GROUP = [
  'points',
  'pressures',
  'x',
  'y',
  'width',
  'height',
  'startBinding',
  'endBinding',
  'fixedSegments',
  'startIsSpecial',
  'endIsSpecial',
]
const TEXT_GROUP = ['originalText', 'text', 'width', 'height']
const CROP_GROUP = ['crop', 'x', 'y', 'width', 'height']
const GROUPS: ReadonlyArray<readonly string[]> = [PATH_GROUP, TEXT_GROUP, CROP_GROUP]
const VIEW: Props = { viewBackgroundColor: '#ffffff', gridSize: 20, gridStep: 5, gridModeEnabled: false }
const NAME_BYTES = 200
const LINK_BYTES = 2048
const ALT_BYTES = 2000
const DECIMALS = 1000

export const EMPTY_BOARD: Board = { elements: new Map(), view: VIEW }

export const canHold = (type: string) => Object.hasOwn(OWN, type)

export function safeLink(link: string): string | null {
  const trimmed = wellFormed(link.trim())
  const full = /^[a-z][a-z0-9+.-]*:/i.test(trimmed) ? trimmed : `https://${trimmed}`
  if (!/^(?:https?:\/\/[^/?#\\]|mailto:[^/])/i.test(full) || /[\s\p{Cc}]/u.test(full)) return null
  return new TextEncoder().encode(full).length > LINK_BYTES ? null : full
}

const wellFormed = (s: string) => s.replace(/\p{Surrogate}/gu, '\ufffd')
const rounded = (n: number) => Math.round(n * DECIMALS) / DECIMALS

function shortened(text: string, bytes: number): string {
  let out = wellFormed(text.slice(0, bytes))
  while (new TextEncoder().encode(out).length > bytes) out = [...out].slice(0, -1).join('')
  return out
}

export function altOf(element: Props): string {
  const { alt } = (element.customData ?? {}) as { alt?: unknown }
  return typeof alt === 'string' ? shortened(alt, ALT_BYTES) : ''
}

export function imageOf(element: LocalElement | Props): string | null {
  const { type, fileId } = element as Props
  return type === 'image' && typeof fileId === 'string' ? fileId : null
}

export function imagesOf(elements: Iterable<LocalElement | Props>): Set<string> {
  const ids = new Set<string>()
  for (const element of elements) {
    const id = (element as Props).isDeleted ? null : imageOf(element)
    if (id) ids.add(id)
  }
  return ids
}

function clean(value: unknown): unknown {
  if (typeof value === 'number') return Number.isFinite(value) ? value : 0
  if (typeof value === 'string') return wellFormed(value)
  if (Array.isArray(value)) return value.map(clean)
  if (typeof value === 'object' && value !== null) {
    return Object.fromEntries(
      Object.entries(value)
        .filter(([, v]) => v !== undefined)
        .map(([k, v]) => [k, clean(v)]),
    )
  }
  return value
}

const pick = (value: unknown, keys: readonly string[]) => {
  if (typeof value !== 'object' || value === null) return null
  return Object.fromEntries(Object.entries(value).filter(([k, v]) => keys.includes(k) && v !== undefined))
}

function kept(key: string, value: unknown): unknown {
  switch (key) {
    case 'link':
      return typeof value === 'string' ? safeLink(value) : null
    case 'name':
      return typeof value === 'string' ? shortened(value, NAME_BYTES) : null
    case 'startBinding':
    case 'endBinding':
      return clean(pick(value, ['elementId', 'focus', 'gap', 'fixedPoint']))
    case 'boundElements':
      return boundOf(value)
    case 'status':
      return 'saved'
    case 'customData':
      return { alt: altOf({ customData: value }) }
    default:
      return clean(value)
  }
}

export function project(element: LocalElement): Props {
  const from = element as unknown as Props
  const out: Props = {}
  for (const key of [...COMMON, ...(OWN[element.type] ?? [])]) {
    if (from[key] !== undefined) out[key] = kept(key, from[key])
  }
  if (element.type === 'freedraw') {
    out.points = (out.points as [number, number][]).map(([x, y]) => [rounded(x), rounded(y)])
    if (Array.isArray(out.pressures)) out.pressures = out.pressures.map(rounded)
  }
  return out
}

export function boardOf(elements: Iterable<unknown>, view: Props): Board {
  const map = new Map<string, Props>()
  for (const element of elements as Iterable<LocalElement>) {
    if (canHold(element.type) && !element.isDeleted) map.set(element.id, project(element))
  }
  return { elements: map, view: { ...VIEW, ...viewOf(view) } }
}

export const viewOf = (from: object): Props =>
  Object.fromEntries(Object.entries(from).filter(([k, v]) => Object.hasOwn(VIEW, k) && v !== undefined))

function boundOf(value: unknown): WhiteboardBound[] {
  if (!Array.isArray(value)) return []
  return value.map((b: WhiteboardBound) => ({ id: b.id, type: b.type }))
}

function same(a: unknown, b: unknown): boolean {
  if (a === b || (a ?? null) === (b ?? null)) return true
  if (typeof a !== 'object' || typeof b !== 'object' || a === null || b === null) return false
  const left = Object.entries(a).filter(([, v]) => v !== undefined)
  const right = Object.entries(b).filter(([, v]) => v !== undefined)
  return left.length === right.length && left.every(([k, v]) => same(v, (b as Props)[k]))
}

function differing(a: Props, b: Props): string[] {
  const keys = new Set([...Object.keys(a), ...Object.keys(b)])
  return [...keys].filter((key) => !FIXED.includes(key) && !same(a[key], b[key]))
}

function withGroups(keys: readonly string[]): Set<string> {
  const out = new Set(keys)
  for (const group of GROUPS) if (out.has(group[0])) for (const key of group) out.add(key)
  return out
}

function bindOf(from: unknown, to: unknown) {
  const before = boundOf(from)
  const after = boundOf(to)
  const add = after.filter((b) => !before.some((a) => a.id === b.id))
  const remove = before.filter((b) => !after.some((a) => a.id === b.id)).map((b) => b.id)
  if (!add.length && !remove.length) return null
  return { ...(add.length ? { add } : {}), ...(remove.length ? { remove } : {}) }
}

function nothingToSee(props: Props): boolean {
  if (props.type === 'image' && imageOf(props) === null) return true
  if (props.type === 'text') return !String(props.originalText ?? props.text ?? '').trim()
  if (Array.isArray(props.points)) return props.points.length < 2
  return props.width === 0 && props.height === 0
}

function updateOf(id: string, server: Props, local: Props): WhiteboardOp | null {
  const keys = withGroups(differing(server, local))
  const set: Props = {}
  for (const key of keys) {
    if (local[key] !== undefined && !(key === 'index' && local[key] === null)) set[key] = local[key]
  }
  const bind = bindOf(server.boundElements, local.boundElements)
  if (!Object.keys(set).length && !bind) return null
  for (const key of STAMPS) if (local[key] !== undefined) set[key] = local[key]
  return { op: 'update', id, set, ...(bind ? { bind } : {}) }
}

export function diff(
  server: Board,
  local: Iterable<LocalElement>,
  view: Props,
  unfinished: ReadonlySet<string> = new Set(),
  marks: Marks = new Map(),
): WhiteboardOp[] {
  const ops: WhiteboardOp[] = []
  for (const element of local) {
    if (!canHold(element.type)) continue
    const known = server.elements.get(element.id)
    if (element.isDeleted) {
      if (known) ops.push({ op: 'delete', id: element.id })
      continue
    }
    if (unfinished.has(element.id)) continue
    const { version, versionNonce: nonce } = element as unknown as Props
    const mark = marks.get(element.id)
    if (known && mark && mark.server === known && mark.version === version && mark.nonce === nonce) continue
    const props = project(element)
    if (known) {
      const update = updateOf(element.id, known, props)
      if (update) ops.push(update)
      else marks.set(element.id, { version, nonce, server: known })
    } else if (props.index && !nothingToSee(props)) {
      ops.push({ op: 'add', element: props })
    }
  }
  const changed = Object.entries(viewOf(view)).filter(([k, v]) => !same(v, server.view[k]))
  if (changed.length) ops.push({ op: 'view', set: Object.fromEntries(changed) })
  return ops
}

function bound(current: unknown, bind: { add?: WhiteboardBound[]; remove?: string[] }): WhiteboardBound[] {
  const list = boundOf(current).filter((b) => !bind.remove?.includes(b.id))
  for (const b of bind.add ?? []) if (!list.some((have) => have.id === b.id)) list.push(b)
  return list
}

export function applyOps(board: Board, ops: readonly WhiteboardOp[]): Board {
  const elements = new Map(board.elements)
  let view = board.view
  for (const op of ops) {
    if (op.op === 'add') {
      const id = String(op.element.id)
      if (!elements.has(id)) elements.set(id, project(op.element as unknown as LocalElement))
    } else if (op.op === 'delete') {
      elements.delete(op.id)
    } else if (op.op === 'view') {
      view = { ...view, ...op.set }
    } else {
      const have = elements.get(op.id)
      if (!have) continue
      const next = { ...have, ...op.set }
      if (op.bind) next.boundElements = bound(have.boundElements, op.bind)
      elements.set(op.id, next)
    }
  }
  return { elements, view }
}

export const targetOf = (op: WhiteboardOp): string =>
  op.op === 'view' ? 'view' : `element ${op.op === 'add' ? op.element.id : op.id}`

const nonceOf = (op: WhiteboardOp) =>
  op.op === 'add' ? op.element.versionNonce : op.op === 'update' ? op.set?.versionNonce : undefined

export function sameBatch(a: readonly WhiteboardOp[], b: readonly WhiteboardOp[]): boolean {
  return (
    a.length === b.length &&
    a.every((op, i) => {
      const other = b[i]
      if (op.op !== other.op || targetOf(op) !== targetOf(other) || nonceOf(op) !== nonceOf(other)) return false
      return op.op === 'add' || op.op === 'delete' || same(op.set, (other as typeof op).set)
    })
  )
}

function agreed(was: Props, now: Props, mine: Props, unsettled: Iterable<string>): Props {
  const out = { ...now }
  let kept = false
  for (const key of unsettled) {
    if (FIXED.includes(key) || same(mine[key], now[key])) continue
    kept = true
    if (was[key] === undefined) delete out[key]
    else out[key] = was[key]
  }
  return kept ? out : now
}

function agreedOn(was: Props, now: Props, mine: Props, sent: Props, op: UpdateOp | undefined): Props {
  const next = agreed(was, now, mine, [...Object.keys(op?.set ?? {}), ...withGroups(differing(sent, mine))])
  const has = (of: Props, id: string) => boundOf(of.boundElements).some((b) => b.id === id)
  const detached = boundOf(was.boundElements).filter(
    ({ id }) => !has(now, id) && (op?.bind?.remove?.includes(id) || !has(mine, id)),
  )
  return detached.length ? { ...next, boundElements: bound(now.boundElements, { add: detached }) } : next
}

export function catchUp(
  base: Board,
  server: Board,
  sending: readonly WhiteboardOp[],
  local: ReadonlyMap<string, LocalElement>,
  view: Props,
): Board {
  const sent = applyOps(base, sending)
  const updates = new Map(sending.flatMap((op) => (op.op === 'update' ? [[op.id, op] as const] : [])))
  const elements = new Map<string, Props>()
  for (const [id, now] of server.elements) {
    const was = base.elements.get(id)
    const mine = local.get(id)
    const mySent = sent.elements.get(id)
    if (!was || was === now || !mine) elements.set(id, now)
    else elements.set(id, mySent ? agreedOn(was, now, project(mine), mySent, updates.get(id)) : was)
  }
  const views = sending.flatMap((op) => (op.op === 'view' ? Object.keys(op.set) : []))
  const changed = Object.keys(server.view).filter((key) => !same(sent.view[key], view[key]))
  return { elements, view: agreed(base.view, server.view, { ...VIEW, ...view }, [...views, ...changed]) }
}

export function seenIn(ops: readonly WhiteboardOp[], board: Board): WhiteboardOp[] {
  const kept = (set: Props | undefined, have: Props) =>
    Object.fromEntries(Object.entries(set ?? {}).filter(([key, value]) => same(value, have[key])))
  return ops.flatMap((op): WhiteboardOp[] => {
    if (op.op === 'view') return [{ ...op, set: kept(op.set, board.view) }]
    const have = board.elements.get(op.op === 'add' ? String(op.element.id) : op.id)
    if (op.op === 'add') return have ? [op] : []
    if (op.op === 'delete') return have ? [] : [op]
    if (!have) return []
    const ids = new Set(boundOf(have.boundElements).map((b) => b.id))
    const add = op.bind?.add?.filter((b) => ids.has(b.id))
    const remove = op.bind?.remove?.filter((id) => !ids.has(id))
    return [{ ...op, set: kept(op.set, have), bind: { add, remove } }]
  })
}

function incoming(before: Props, after: Props, local: Props): Props | null {
  const mine = withGroups(differing(before, local))
  const set: Props = {}
  for (const key of differing(before, after)) if (!mine.has(key)) set[key] = after[key]
  if (!same(boundOf(before.boundElements), boundOf(after.boundElements))) {
    const merged = bound(after.boundElements, bindOf(before.boundElements, local.boundElements) ?? {})
    if (!same(boundOf(local.boundElements), merged)) set.boundElements = merged
  }
  return Object.keys(set).length ? set : null
}

export function rebase(before: Board, after: Board, local: ReadonlyMap<string, LocalElement>): Change[] {
  const changes: Change[] = []
  for (const id of new Set([...before.elements.keys(), ...after.elements.keys()])) {
    const was = before.elements.get(id)
    const now = after.elements.get(id)
    if (was === now) continue
    const mine = local.get(id)
    if (!now) {
      if (mine && !mine.isDeleted) changes.push({ id, remove: true })
    } else if (!mine) {
      changes.push({ id, add: now })
    } else if (mine.isDeleted && !was) {
      changes.push({ id, add: now })
    } else if (was) {
      const set = incoming(was, now, project(mine))
      if (set) changes.push({ id, set })
    }
  }
  return changes
}

export function rebaseView(before: Props, after: Props, local: Props): Props | null {
  const set = Object.entries(after).filter(([k, v]) => !same(before[k], v) && same(before[k], local[k]))
  return set.length ? Object.fromEntries(set) : null
}

export function revert(ops: readonly WhiteboardOp[], server: Board): Change[] {
  const changes: Change[] = []
  for (const op of ops) {
    if (op.op === 'view') continue
    const id = op.op === 'add' ? String(op.element.id) : op.id
    const known = server.elements.get(id)
    changes.push(known ? { id, add: known } : { id, remove: true })
  }
  return changes
}

export function batchOf(ops: readonly WhiteboardOp[], most: number, bytes: number): WhiteboardOp[] {
  const batch: WhiteboardOp[] = []
  let size = 0
  for (const op of ops) {
    const cost = new TextEncoder().encode(JSON.stringify(op)).length + 1
    if (batch.length && (batch.length >= most || size + cost > bytes)) break
    batch.push(op)
    size += cost
  }
  return batch
}

const isRecord = (v: unknown): v is Props => typeof v === 'object' && v !== null && !Array.isArray(v)

export function parseOps(data: unknown): { seq: number; ops: WhiteboardOp[] } | null {
  if (!isRecord(data) || !Number.isSafeInteger(data.seq) || !Array.isArray(data.ops)) return null
  const known = data.ops.every(
    (op) =>
      isRecord(op) &&
      (op.op === 'add'
        ? isRecord(op.element) && typeof op.element.id === 'string'
        : op.op === 'view'
          ? isRecord(op.set)
          : (op.op === 'update' || op.op === 'delete') && typeof op.id === 'string'),
  )
  return known ? { seq: data.seq as number, ops: data.ops as WhiteboardOp[] } : null
}

export type Replaced = { seq: number; discarded: number }

export function parseReplaced(data: unknown): Replaced | null {
  if (!isRecord(data) || !Number.isSafeInteger(data.seq)) return null
  return { seq: data.seq as number, discarded: Number.isSafeInteger(data.discarded) ? (data.discarded as number) : 0 }
}
