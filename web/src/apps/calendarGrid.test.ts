import { expect, test } from 'vitest'
import { byDay, isCalendarDate, monthGrid, weekStart } from './calendarGrid'
import type { Item } from './collectionView'

test('February 2026 from a Monday has the days of the week before it', () => {
  const weeks = monthGrid(2026, 2, 1)
  expect(weeks).toHaveLength(5)
  expect(weeks[0]).toEqual([
    '2026-01-26',
    '2026-01-27',
    '2026-01-28',
    '2026-01-29',
    '2026-01-30',
    '2026-01-31',
    '2026-02-01',
  ])
  expect(weeks[4]).toEqual([
    '2026-02-23',
    '2026-02-24',
    '2026-02-25',
    '2026-02-26',
    '2026-02-27',
    '2026-02-28',
    '2026-03-01',
  ])
})

test('February 2026 from a Sunday is four weeks and starts on the first', () => {
  const weeks = monthGrid(2026, 2, 0)
  expect(weeks).toHaveLength(4)
  expect(weeks[0][0]).toBe('2026-02-01')
  expect(weeks[3][6]).toBe('2026-02-28')
  expect(weeks.flat()).toHaveLength(28)
})

test('a leap February keeps the 29th', () => {
  const weeks = monthGrid(2024, 2, 1)
  expect(weeks.flat()).toContain('2024-02-29')
  expect(weeks[0][0]).toBe('2024-01-29')
  expect(weeks.at(-1)?.at(-1)).toBe('2024-03-03')
})

test('a month that starts on the first day of the week has no days before it', () => {
  const weeks = monthGrid(2024, 1, 1)
  expect(weeks[0][0]).toBe('2024-01-01')
  expect(weeks).toHaveLength(5)
  expect(weeks.at(-1)?.at(-1)).toBe('2024-02-04')
})

test('early years keep four-digit dates and their Gregorian leap days', () => {
  expect(isCalendarDate('0050-01-01')).toBe(true)
  expect(isCalendarDate('0000-02-29')).toBe(true)
  expect(monthGrid(50, 1, 1).flat()).toContain('0050-01-01')
  expect(monthGrid(0, 2, 1).flat()).toContain('0000-02-29')
})

test('Sunday as 7 is the same start as Sunday as 0', () => {
  expect(monthGrid(2026, 2, 7)).toEqual(monthGrid(2026, 2, 0))
})

test('a date that is not a real day is refused', () => {
  expect(isCalendarDate('2026-02-31')).toBe(false)
  expect(isCalendarDate('2026-02-28')).toBe(true)
  expect(isCalendarDate('2024-02-29')).toBe(true)
  expect(isCalendarDate('26-02-01')).toBe(false)
})

test('rows land on their day, ordered by time, and a row with no date is left out', () => {
  const items: Item[] = [
    { id: 1, due: '2026-02-15', at: '10:00' },
    { id: 2, due: '2026-02-15', at: '09:00' },
    { id: 4, due: '2026-02-31' },
    { id: 5, due: '2026-02-15' },
    { id: 6, due: '2026-02-02', at: 'not-a-time' },
    { id: 3 },
    { id: 7, due: '' },
  ]
  const days = byDay(items, 'due', 'at')
  expect(Object.keys(days).sort()).toEqual(['2026-02-02', '2026-02-15'])
  expect(days['2026-02-15'].map((item) => item.id)).toEqual([5, 2, 1])
  expect(days['2026-02-02'].map((item) => item.id)).toEqual([6])
})

test('the week starts where the locale says, and on Monday when it says nothing', () => {
  const proto = Intl.Locale.prototype as Intl.Locale & { getWeekInfo?: () => { firstDay: number } }
  const info = proto.getWeekInfo?.call(new Intl.Locale('en-US'))
  if (info) expect(weekStart('en-US')).toBe(info.firstDay % 7)
  else expect(weekStart('en-US')).toBe(1)
  const original = proto.getWeekInfo
  proto.getWeekInfo = undefined
  expect(weekStart('en-US')).toBe(1)
  proto.getWeekInfo = original
})
