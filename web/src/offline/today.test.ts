import { expect, test } from 'vitest'
import { todayIn } from './today'

const at = new Date('2026-12-07T00:35:00Z')

test('today is the date in the named zone, with its month and the anchor the buckets count back from', () => {
  const newYork = todayIn('America/New_York', at)
  expect(newYork.day).toBe('2026-12-06')
  expect(newYork.month).toBe('2026-12')
  expect(newYork.anchor.toISOString()).toBe('2026-12-06T00:00:00.000Z')
  expect(todayIn('Pacific/Auckland', at).day).toBe('2026-12-07')
})

test('the month changes with the zone at the turn of a month', () => {
  const turn = new Date('2026-12-01T03:00:00Z')
  expect(todayIn('America/New_York', turn).month).toBe('2026-11')
  expect(todayIn('UTC', turn).month).toBe('2026-12')
})

test('a missing or unknown zone is UTC', () => {
  expect(todayIn('', at).day).toBe('2026-12-07')
  expect(todayIn('Not/AZone', at).day).toBe('2026-12-07')
})
