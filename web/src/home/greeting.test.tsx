// @vitest-environment jsdom
import { act, cleanup, render, screen } from '@testing-library/react'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'
import { firstName, HomeDate, partOfDay, ShortDate, useGreeting } from './greeting'

beforeEach(() => vi.useFakeTimers())
afterEach(() => {
  cleanup()
  vi.useRealTimers()
})

function Greeting({ name }: { name?: string }) {
  return (
    <>
      <h1>{useGreeting(name)}</h1>
      <HomeDate />
    </>
  )
}

test('the night before five still belongs to the evening', () => {
  expect([0, 4, 5, 11, 12, 17, 18, 23].map(partOfDay)).toEqual([
    'evening',
    'evening',
    'morning',
    'morning',
    'afternoon',
    'afternoon',
    'evening',
    'evening',
  ])
})

test('the greeting takes the first name, and stands without one', () => {
  expect(firstName('  Ana  Ribeiro ')).toBe('Ana')
  vi.setSystemTime(new Date(2026, 11, 31, 9))
  const { rerender } = render(<Greeting name="Ana Ribeiro" />)
  expect(screen.getByRole('heading').textContent).toBe('Good morning, Ana')
  rerender(<Greeting name=" " />)
  expect(screen.getByRole('heading').textContent).toBe('Good morning')
})

test('a Home left open follows the hour and the day', () => {
  vi.setSystemTime(new Date(2026, 11, 31, 23, 59, 30))
  render(<Greeting name="Ana" />)
  expect(screen.getByText('Thursday, December 31')).toBeTruthy()
  act(() => vi.advanceTimersByTime(31_000))
  expect(screen.getByText('Friday, January 1')).toBeTruthy()
  for (let hour = 0; hour < 5; hour++) act(() => vi.advanceTimersByTime(3_600_000))
  expect(screen.getByRole('heading').textContent).toBe('Good morning, Ana')
})

test('a short date names the hour today and the year only when it differs', () => {
  vi.setSystemTime(new Date(2026, 11, 31, 18))
  const text = (at: Date) => {
    const { container, unmount } = render(<ShortDate at={at.toISOString()} />)
    const shown = container.textContent
    unmount()
    return shown
  }
  expect(text(new Date(2026, 11, 31, 9, 5))).toMatch(/^9:05/)
  expect(text(new Date(2026, 11, 28, 9))).toBe('Dec 28')
  expect(text(new Date(2025, 11, 28, 9))).toBe('Dec 28, 2025')
})
