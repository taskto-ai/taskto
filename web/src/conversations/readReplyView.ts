export const VIEW_LANG = 'taskto-view'

export const VIEW_LIMITS = {
  bytes: 50_000,
  title: 120,
  label: 80,
  unit: 16,
  cell: 300,
  points: 120,
  series: 6,
  items: 8,
  columns: 12,
  rows: 200,
  smallest: 1e-6,
  largest: 1e15,
}

export type ViewCell = string | number | null
export type ChartReply = {
  type: 'chart'
  title: string
  variant: 'line' | 'bar' | 'area'
  stacked: boolean
  unit: string
  x: string[]
  series: { name: string; values: (number | null)[] }[]
}
export type StatsReply = {
  type: 'stats'
  title: string
  items: { label: string; value: string | number; unit: string }[]
}
export type TableReply = { type: 'table'; title: string; columns: string[]; rows: ViewCell[][] }
export type ReplyViewData = ChartReply | StatsReply | TableReply

type Fields = Record<string, unknown>

class Refused extends Error {}

const CONTROL = /[\p{Cc}\u061c\u200e\u200f\u2028-\u202e\u2066-\u2069]/u
const SHOWS = /[^\p{Z}\p{Cc}\p{Cf}]/u
const STRINGS = /"(?:[^"\\]|\\.)*"/g
const NUMBERS = /-?\d[\d.eE+-]*/g
const VARIANTS = ['line', 'bar', 'area'] as const

function check(holds: boolean): asserts holds {
  if (!holds) throw new Refused()
}

function fields(value: unknown, needed: readonly string[], optional: readonly string[] = []): Fields {
  check(typeof value === 'object' && value !== null && !Array.isArray(value))
  const keys = Object.keys(value)
  check(needed.every((key) => keys.includes(key)))
  check(keys.every((key) => needed.includes(key) || optional.includes(key)))
  return value as Fields
}

function list<V>(value: unknown, most: number, read: (item: unknown) => V): V[] {
  check(Array.isArray(value) && value.length > 0 && value.length <= most)
  return value.map(read)
}

function text(value: unknown, most: number): string {
  check(typeof value === 'string' && !CONTROL.test(value) && Array.from(value).length <= most)
  return value
}

function words(value: unknown, most: number): string {
  const read = text(value, most)
  check(SHOWS.test(read))
  return read
}

function number(value: unknown): number {
  check(typeof value === 'number' && Number.isFinite(value))
  const size = Math.abs(value)
  check(size === 0 || (size >= VIEW_LIMITS.smallest && size <= VIEW_LIMITS.largest))
  return size === 0 ? 0 : value
}

const numberOrNull = (value: unknown) => (value === null ? null : number(value))
const label = (value: unknown) => words(value, VIEW_LIMITS.label)
const unit = (value: unknown) => (value === undefined ? '' : text(value, VIEW_LIMITS.unit))

function readChart(value: unknown): ChartReply {
  const chart = fields(value, ['type', 'title', 'variant', 'x', 'series'], ['unit', 'stacked'])
  const variant = VARIANTS.find((v) => v === chart.variant)
  check(variant !== undefined)
  check(chart.stacked === undefined || typeof chart.stacked === 'boolean')
  const x = list(chart.x, VIEW_LIMITS.points, label)
  const series = list(chart.series, VIEW_LIMITS.series, (item) => {
    const line = fields(item, ['name', 'values'])
    const values = list(line.values, VIEW_LIMITS.points, numberOrNull)
    check(values.length === x.length)
    return { name: label(line.name), values }
  })
  check(series.some((line) => line.values.some((v) => v !== null)))
  return {
    type: 'chart',
    title: words(chart.title, VIEW_LIMITS.title),
    variant,
    stacked: chart.stacked === true,
    unit: unit(chart.unit),
    x,
    series,
  }
}

function readStats(value: unknown): StatsReply {
  const stats = fields(value, ['type', 'title', 'items'])
  const items = list(stats.items, VIEW_LIMITS.items, (item) => {
    const stat = fields(item, ['label', 'value'], ['unit'])
    return {
      label: label(stat.label),
      value: typeof stat.value === 'string' ? label(stat.value) : number(stat.value),
      unit: unit(stat.unit),
    }
  })
  return { type: 'stats', title: words(stats.title, VIEW_LIMITS.title), items }
}

function readTable(value: unknown): TableReply {
  const table = fields(value, ['type', 'title', 'columns', 'rows'])
  const columns = list(table.columns, VIEW_LIMITS.columns, label)
  const rows = list(table.rows, VIEW_LIMITS.rows, (row) => {
    const cells = list(row, VIEW_LIMITS.columns, (cell) =>
      typeof cell === 'string' ? text(cell, VIEW_LIMITS.cell) : numberOrNull(cell),
    )
    check(cells.length === columns.length)
    return cells
  })
  return { type: 'table', title: words(table.title, VIEW_LIMITS.title), columns, rows }
}

const READERS = new Map<unknown, (value: unknown) => ReplyViewData>([
  ['chart', readChart],
  ['stats', readStats],
  ['table', readTable],
])

function keysIn(value: unknown): number {
  if (typeof value !== 'object' || value === null) return 0
  const inside = Object.values(value)
  return (Array.isArray(value) ? 0 : inside.length) + inside.reduce<number>((sum, v) => sum + keysIn(v), 0)
}

const vanishes = (written: string) => Number(written) === 0 && /[1-9]/.test(written.split(/e/i)[0])

function writtenPlainly(source: string, value: unknown): boolean {
  const bare = source.replace(STRINGS, '')
  return keysIn(value) === bare.split(':').length - 1 && !(bare.match(NUMBERS) ?? []).some(vanishes)
}

export function tooLongForAView(source: string): boolean {
  return source.length > VIEW_LIMITS.bytes || new TextEncoder().encode(source).length > VIEW_LIMITS.bytes
}

export function readReplyView(source: string): ReplyViewData | null {
  if (tooLongForAView(source)) return null
  try {
    const value: unknown = JSON.parse(source)
    const read = READERS.get((value as Fields | null)?.type)?.(value)
    return read && writtenPlainly(source, value) ? read : null
  } catch (e) {
    if (e instanceof Refused || e instanceof SyntaxError || e instanceof RangeError) return null
    throw e
  }
}

export function isViewFence(lang: string | undefined): boolean {
  return lang?.toLowerCase() === VIEW_LANG
}

export function mayBecomeAView(lang: string | undefined): boolean {
  return Boolean(lang) && VIEW_LANG.startsWith((lang ?? '').toLowerCase())
}
