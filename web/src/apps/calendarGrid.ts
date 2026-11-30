import type { Item } from './collectionView'

const CALENDAR_DATE = /^(\d{4})-(\d{2})-(\d{2})$/
const CLOCK = /^([01]\d|2[0-3]):[0-5]\d$/

function utcDate(year: number, month: number, day: number): Date {
  const date = new Date(0)
  date.setUTCFullYear(year, month - 1, day)
  return date
}

export function isCalendarDate(value: unknown): value is string {
  if (typeof value !== 'string') return false
  const match = CALENDAR_DATE.exec(value)
  if (!match) return false
  const year = Number(match[1])
  const month = Number(match[2])
  const day = Number(match[3])
  if (month < 1 || month > 12 || day < 1) return false
  const date = utcDate(year, month, day)
  return date.getUTCFullYear() === year && date.getUTCMonth() === month - 1 && date.getUTCDate() === day
}

type WeekLocale = Intl.Locale & { getWeekInfo?: () => { firstDay?: number } }

export function weekStart(locale: string): number {
  const first = (new Intl.Locale(locale) as WeekLocale).getWeekInfo?.().firstDay
  if (typeof first !== 'number' || first < 1 || first > 7) return 1
  return first % 7
}

function pad(n: number): string {
  return String(n).padStart(2, '0')
}

function ymd(year: number, month: number, day: number): string {
  const date = utcDate(year, month, day)
  return `${String(date.getUTCFullYear()).padStart(4, '0')}-${pad(date.getUTCMonth() + 1)}-${pad(date.getUTCDate())}`
}

export function monthGrid(year: number, month: number, firstDay: number): string[][] {
  const start = ((firstDay % 7) + 7) % 7
  const lead = (utcDate(year, month, 1).getUTCDay() - start + 7) % 7
  const days = utcDate(year, month + 1, 0).getUTCDate()
  const weeks: string[][] = []
  for (let index = 0; index < lead + days; index += 7) {
    const week: string[] = []
    for (let column = 0; column < 7; column++) week.push(ymd(year, month, 1 - lead + index + column))
    weeks.push(week)
  }
  return weeks
}

export function clockOf(item: Item, timeField: string | undefined): string {
  if (timeField === undefined) return ''
  const value = item[timeField]
  return typeof value === 'string' && CLOCK.test(value) ? value : ''
}

export function byDay(items: readonly Item[], dateField: string, timeField?: string): Record<string, Item[]> {
  const days: Record<string, Item[]> = {}
  for (const item of items) {
    const date = item[dateField]
    if (!isCalendarDate(date)) continue
    const list = days[date] ?? []
    list.push(item)
    days[date] = list
  }
  for (const list of Object.values(days)) {
    list.sort((a, b) => clockOf(a, timeField).localeCompare(clockOf(b, timeField)) || a.id - b.id)
  }
  return days
}

export function inMonth(ymdValue: string, year: number, month: number): boolean {
  const [y, m] = ymdValue.split('-').map(Number)
  return y === year && m === month
}
