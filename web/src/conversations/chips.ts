import { parseBoardItem, parseDocumentItem } from '../router'

export type ChipKind = 'document' | 'card'

export type Chip = {
  kind: ChipKind
  label: string
  href: string
  rawStart: number
  rawEnd: number
  start: number
  end: number
}

export type ChipView = {
  display: string
  chips: Chip[]
  toDisplay: (raw: number) => number
  toRaw: (display: number) => number
  snap: (start: number, end: number) => [number, number]
  chipEndingAt: (display: number) => Chip | null
  chipStartingAt: (display: number) => Chip | null
}

export type Edit = { body: string; caret: number }

export const CHIP_GAP = ' '

const LINK = /(?<![!\\])\[([^\][\\\n\r]{1,100})\]\((\/w\/(\d+)\/(knowledge|boards)\/([^\s()?#/]+))\)/gu

function kindOf(section: string, item: string): ChipKind | null {
  let decoded: string
  try {
    decoded = decodeURIComponent(item)
  } catch {
    return null
  }
  if (section === 'knowledge') return parseDocumentItem(decoded)?.path ? 'document' : null
  return parseBoardItem(decoded)?.card !== undefined ? 'card' : null
}

export function chipView(body: string, workspace: number | null): ChipView {
  const chips: Chip[] = []
  let display = ''
  let last = 0
  if (workspace !== null) {
    for (const m of body.matchAll(LINK)) {
      if (Number(m[3]) !== workspace) continue
      const kind = kindOf(m[4], m[5])
      if (!kind) continue
      const index = m.index ?? 0
      display += body.slice(last, index)
      const shown = `${CHIP_GAP}${m[1]}`
      chips.push({
        kind,
        label: m[1],
        href: m[2],
        rawStart: index,
        rawEnd: index + m[0].length,
        start: display.length,
        end: display.length + shown.length,
      })
      display += shown
      last = index + m[0].length
    }
  }
  display += body.slice(last)

  const inside = (at: number, from: 'start' | 'rawStart', to: 'end' | 'rawEnd') =>
    chips.find((c) => c[from] < at && at < c[to]) ?? null

  const toDisplay = (raw: number) => {
    const within = inside(raw, 'rawStart', 'rawEnd')
    if (within) return raw - within.rawStart < within.rawEnd - raw ? within.start : within.end
    let shift = 0
    for (const c of chips) {
      if (c.rawEnd <= raw) shift += c.end - c.start - (c.rawEnd - c.rawStart)
    }
    return raw + shift
  }

  const toRaw = (at: number) => {
    const within = inside(at, 'start', 'end')
    if (within) return at - within.start < within.end - at ? within.rawStart : within.rawEnd
    let shift = 0
    for (const c of chips) {
      if (c.end <= at) shift += c.end - c.start - (c.rawEnd - c.rawStart)
    }
    return at - shift
  }

  const snap = (start: number, end: number): [number, number] => {
    if (start === end) {
      const within = inside(start, 'start', 'end')
      if (!within) return [start, end]
      const edge = start - within.start < within.end - start ? within.start : within.end
      return [edge, edge]
    }
    return [inside(start, 'start', 'end')?.start ?? start, inside(end, 'start', 'end')?.end ?? end]
  }

  return {
    display,
    chips,
    toDisplay,
    toRaw,
    snap,
    chipEndingAt: (at) => chips.find((c) => c.end === at) ?? null,
    chipStartingAt: (at) => chips.find((c) => c.start === at) ?? null,
  }
}

type Change = { from: number; oldTo: number; newTo: number }

function replacedSelection(old: string, next: string, [start, end]: [number, number]): Change | null {
  if (end <= start || start < 0 || end > old.length) return null
  const newTo = next.length - (old.length - end)
  if (newTo < start) return null
  if (next.slice(0, start) !== old.slice(0, start) || next.slice(newTo) !== old.slice(end)) return null
  return { from: start, oldTo: end, newTo }
}

function scannedChange(old: string, next: string, caret: number): Change {
  const room = Math.min(old.length, next.length)
  let from = 0
  while (from < room && old[from] === next[from]) from++
  let back = 0
  while (back < room - from && old[old.length - 1 - back] === next[next.length - 1 - back]) back++
  let oldTo = old.length - back
  let newTo = next.length - back
  const added = next.slice(from, newTo)
  const removed = oldTo - from
  if (removed === 0 && added.length > 0) {
    const at = caret - added.length
    if (at >= 0 && at <= old.length && old.slice(0, at) + added + old.slice(at) === next) {
      from = at
      oldTo = at
      newTo = caret
    }
  } else if (added.length === 0 && removed > 0) {
    if (caret >= 0 && caret + removed <= old.length && old.slice(0, caret) + old.slice(caret + removed) === next) {
      from = caret
      oldTo = caret + removed
    }
  }
  return { from, oldTo, newTo }
}

export function editThroughChips(
  body: string,
  view: ChipView,
  next: string,
  caret: number,
  selection?: [number, number] | null,
): Edit {
  const old = view.display
  const { from, oldTo, newTo } =
    (selection && replacedSelection(old, next, selection)) || scannedChange(old, next, caret)
  const inserted = next.slice(from, newTo)
  const [a, b] = view.snap(from, oldTo)
  const rawA = view.toRaw(a)
  const rawB = view.toRaw(b)
  return { body: body.slice(0, rawA) + inserted + body.slice(rawB), caret: rawA + inserted.length }
}

export function withoutChip(body: string, chip: Chip): Edit {
  return { body: body.slice(0, chip.rawStart) + body.slice(chip.rawEnd), caret: chip.rawStart }
}

export function sentChipPath(chip: Chip, workspace: number): string | null {
  const item = chip.href.split('/').pop() ?? ''
  if (item.includes('\\')) return null
  let decoded: string
  try {
    decoded = decodeURIComponent(item)
  } catch {
    return null
  }
  if (decoded.split(/[\\/]/u).some((segment) => segment === '..' || segment === '.')) return null
  let url: URL
  try {
    url = new URL(chip.href, window.location.origin)
  } catch {
    return null
  }
  const section = chip.kind === 'document' ? 'knowledge' : 'boards'
  if (url.origin !== window.location.origin) return null
  if (!url.pathname.startsWith(`/w/${workspace}/${section}/`)) return null
  return url.pathname
}
