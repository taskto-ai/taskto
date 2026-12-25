import { altOf, type LocalElement, type Props } from './scene'

export const SHAPE_KINDS = [
  'note',
  'rectangle',
  'ellipse',
  'diamond',
  'text',
  'arrow',
  'line',
  'drawing',
  'frame',
  'image',
] as const
export type ShapeKind = (typeof SHAPE_KINDS)[number]
export const NEW_KINDS = ['note', 'rectangle', 'ellipse', 'diamond', 'text', 'arrow'] as const
export type NewKind = (typeof NEW_KINDS)[number]

export type End = { kind: ShapeKind; text: string }
export type Shape = {
  id: string
  kind: ShapeKind
  text: string
  label: string
  from?: End
  to?: End
  locked: boolean
  canHoldText: boolean
}
export type Listing = { shapes: readonly Shape[]; selected: ReadonlySet<string> }

export type ShapeEditor = {
  subscribe: (changed: () => void) => () => void
  read: () => Listing
  select: (id: string | null) => void
  move: (id: string, dx: number, dy: number, far: boolean) => void
  arrange: (id: string, to: 'front' | 'back') => void
  remove: (id: string) => void
  write: (id: string, text: string) => void
  unlock: (id: string) => void
  add: (kind: NewKind, text: string) => string | null
  undo: (again: boolean) => void
}

export const NOTHING: Listing = { shapes: [], selected: new Set() }
const SPOKEN = 300
const HOLDS_TEXT = new Set<ShapeKind>(['note', 'rectangle', 'ellipse', 'diamond', 'text', 'arrow', 'frame', 'image'])

type Listed = LocalElement & Props

const textOf = (element: Props | undefined) => String(element?.originalText ?? element?.text ?? '')

function kindOf(element: Listed, text: string): ShapeKind {
  if (element.type === 'freedraw') return 'drawing'
  if (element.type === 'rectangle' && text && element.backgroundColor !== 'transparent' && element.backgroundColor)
    return 'note'
  return SHAPE_KINDS.find((kind) => kind === element.type) ?? 'drawing'
}

const spoken = (text: string) => {
  const line = text.replace(/\s+/g, ' ').trim()
  return line.length > SPOKEN ? `${line.slice(0, SPOKEN).trimEnd()}…` : line
}

export function labelOf<T extends Props & { id: string }>(container: Props, texts: readonly T[]): T | undefined {
  const order = (container.boundElements ?? []) as readonly { id: string }[]
  const first = order.find((b) => texts.some((text) => text.id === b.id))
  return texts.find((text) => text.id === first?.id) ?? texts[0]
}

export function describe(elements: readonly LocalElement[]): Shape[] {
  const live = (elements as readonly Listed[]).filter((element) => !element.isDeleted)
  const byId = new Map(live.map((element) => [element.id, element]))
  const inside = new Map<string, Listed[]>()
  for (const element of live) {
    const container = String(element.containerId)
    if (element.type === 'text' && byId.has(container))
      inside.set(container, [...(inside.get(container) ?? []), element])
  }
  const labels = new Map([...inside].map(([id, texts]) => [id, labelOf(byId.get(id) as Listed, texts) as Listed]))
  const shown = new Set([...labels.values()].map((label) => label.id))
  const written = (element: Listed) => {
    if (element.type === 'text') return textOf(element)
    if (element.type === 'image') return altOf(element)
    return element.type === 'frame' ? String(element.name ?? '') : textOf(labels.get(element.id))
  }
  const end = (binding: unknown): End | undefined => {
    const other = byId.get(String((binding as { elementId?: unknown } | null | undefined)?.elementId))
    if (!other) return undefined
    const text = written(other)
    return { kind: kindOf(other, text), text: spoken(text) }
  }
  return live
    .filter((element) => !shown.has(element.id))
    .map((element) => {
      const text = written(element)
      const kind = kindOf(element, text)
      return {
        id: element.id,
        kind,
        text,
        label: spoken(text),
        from: end(element.startBinding),
        to: end(element.endBinding),
        locked: element.locked === true,
        canHoldText: HOLDS_TEXT.has(kind),
      }
    })
}
