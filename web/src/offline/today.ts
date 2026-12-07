import { browserTimeZone } from '../browserZone'

export type Today = {
  day: string
  month: string
  anchor: Date
}

const pad = (n: number, width = 2) => String(n).padStart(width, '0')

function partsIn(zone: string, at: Date): { year: number; month: number; day: number } {
  const read = (timeZone: string) => {
    const found = new Intl.DateTimeFormat('en-US', { timeZone, year: 'numeric', month: 'numeric', day: 'numeric' })
      .formatToParts(at)
      .reduce<Record<string, number>>(
        (all, p) => (p.type === 'literal' ? all : { ...all, [p.type]: Number(p.value) }),
        {},
      )
    return { year: found.year, month: found.month, day: found.day }
  }
  try {
    return read(zone || 'UTC')
  } catch {
    return read('UTC')
  }
}

export function todayIn(zone: string = browserTimeZone(), at: Date = new Date()): Today {
  const { year, month, day } = partsIn(zone, at)
  const anchor = new Date(Date.UTC(year, month - 1, day))
  return { day: `${pad(year, 4)}-${pad(month)}-${pad(day)}`, month: `${pad(year, 4)}-${pad(month)}`, anchor }
}
