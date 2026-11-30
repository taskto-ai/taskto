// @vitest-environment jsdom

import { cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'
import { setPreferences } from '../i18n'
import { AppView } from './AppView'
import { calendarSurface } from './calendar.testing'
import { DEFINITION_VERSION } from './catalog'
import type { ActionPayload } from './transport'

beforeEach(() => {
  vi.useFakeTimers({ toFake: ['Date'] })
  vi.setSystemTime(new Date(2026, 1, 15, 12))
})

afterEach(async () => {
  cleanup()
  vi.useRealTimers()
  vi.unstubAllGlobals()
  await setPreferences({ user: null })
})

function app(messages: unknown[], sent: ActionPayload[] = []) {
  return (
    <AppView
      surfaceId="app-1"
      label="Tasks app"
      release={{ definition_version: DEFINITION_VERSION, requires: ['component.Calendar'] }}
      transport={{
        load: async () => structuredClone(messages),
        act: async (action) => {
          sent.push(action)
          return []
        },
      }}
    />
  )
}

function narrowObserver(width: number) {
  class ResizeObserver {
    private readonly cb: ResizeObserverCallback
    constructor(cb: ResizeObserverCallback) {
      this.cb = cb
    }
    observe(target: Element) {
      this.cb(
        [
          {
            target,
            contentRect: {
              width,
              height: 100,
              x: 0,
              y: 0,
              top: 0,
              left: 0,
              bottom: 100,
              right: width,
              toJSON() {
                return {}
              },
            },
          } as ResizeObserverEntry,
        ],
        this,
      )
    }
    unobserve() {}
    disconnect() {}
  }
  vi.stubGlobal('ResizeObserver', ResizeObserver)
}

const dayCell = (title: string) => screen.getByRole('cell', { name: new RegExp(title) })

test('records land on their day, three at a time, and a row with no date is counted', async () => {
  render(app(calendarSurface()))
  const table = await screen.findByRole('table', { name: 'Tasks' })
  expect(screen.getByText('February 2026')).toBeTruthy()
  const day = dayCell('Pay rent')
  expect(within(day).getAllByText('09:30')).toHaveLength(2)
  const shown = within(day)
    .getAllByRole('button')
    .map((button) => button.textContent)
  expect(shown).toEqual(['Call the bank', 'Also early', 'Pay rent', '+1 more'])
  expect(within(day).queryByRole('button', { name: 'Fix the shelf' })).toBeNull()
  expect(screen.queryByRole('button', { name: 'March visit' })).toBeNull()
  fireEvent.click(within(day).getByRole('button', { name: '+1 more' }))
  expect(within(day).getByRole('button', { name: 'Fix the shelf' })).toBeTruthy()
  expect(within(table).getAllByRole('columnheader')).toHaveLength(7)
  expect(screen.getByRole('status').textContent).toBe('1 record has no date')
})

test('next, previous and today move the month', async () => {
  render(app(calendarSurface()))
  await screen.findByRole('table', { name: 'Tasks' })
  fireEvent.click(screen.getByRole('button', { name: 'Next month' }))
  expect(screen.getByText('March 2026')).toBeTruthy()
  expect(screen.getByRole('button', { name: 'March visit' })).toBeTruthy()
  expect(screen.queryByRole('button', { name: 'Pay rent' })).toBeNull()
  fireEvent.click(screen.getByRole('button', { name: 'Previous month' }))
  expect(screen.getByText('February 2026')).toBeTruthy()
  fireEvent.click(screen.getByRole('button', { name: 'Next month' }))
  fireEvent.click(screen.getByRole('button', { name: 'Today' }))
  expect(screen.getByText('February 2026')).toBeTruthy()
  fireEvent.click(screen.getByRole('button', { name: 'Previous month' }))
  expect(screen.getByText('Nothing this month')).toBeTruthy()
})

test('opening a record dispatches the action with its id', async () => {
  const sent: ActionPayload[] = []
  render(app(calendarSurface(), sent))
  await screen.findByRole('table', { name: 'Tasks' })
  fireEvent.click(screen.getByRole('button', { name: 'Pay rent' }))
  await waitFor(() => expect(sent).toHaveLength(1))
  expect(sent[0]).toMatchObject({ name: 'open_task', context: { id: 1 } })
})

test('a narrow calendar lists the days that have records', async () => {
  narrowObserver(320)
  render(app(calendarSurface()))
  const agenda = await screen.findByRole('region', { name: 'Tasks' })
  expect(screen.queryByRole('table')).toBeNull()
  expect(within(agenda).getByText('Feb 15, 2026')).toBeTruthy()
  expect(within(agenda).queryByText('Mar 2, 2026')).toBeNull()
  expect(within(agenda).getByRole('button', { name: 'Pay rent' })).toBeTruthy()
})

test('the month and the controls follow the app’s language', async () => {
  await setPreferences({ user: 'pt-BR' })
  render(app(calendarSurface()))
  await screen.findByRole('table', { name: 'Tasks' })
  expect(screen.getByRole('button', { name: 'Hoje' })).toBeTruthy()
  expect(screen.getByRole('button', { name: 'Mês anterior' })).toBeTruthy()
  expect(screen.getByText('fevereiro de 2026')).toBeTruthy()
  expect(screen.getByRole('status').textContent).toBe('1 registro sem data')
})
