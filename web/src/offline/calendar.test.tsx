// @vitest-environment jsdom

import 'fake-indexeddb/auto'
import { cleanup, fireEvent, render, screen } from '@testing-library/react'
import { IDBFactory } from 'fake-indexeddb'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'
import type { OfflineApp } from '../api'
import { calendarSurface } from '../apps/calendar.testing'
import { setPreferences } from '../i18n'
import { OfflineApp as OfflineAppView } from './OfflineShell'
import { deactivate, rememberUser, setSyncDeps } from './runtime'
import { type Download, OfflineStore, scopeKey } from './store'
import { SyncEngine } from './sync'
import { soleWriter } from './writer.testing'

const scope = { workspace: 1, space: 2, app: 1 }

const items = [
  { id: 1, _revision: 4, title: 'Pay rent', due_date: '2026-02-15', due_time: '09:30' },
  { id: 5, _revision: 1, title: 'March visit', due_date: '2026-03-02', due_time: '11:00' },
]

const definition: OfflineApp['definition'] = {
  definition_version: 3,
  requires: ['component.Calendar'],
  collection: {
    fields: [
      { name: 'title', type: 'string', required: true },
      { name: 'due_date', type: 'date' },
      { name: 'due_time', type: 'time' },
    ],
  },
  actions: { open_task: { kind: 'navigate', screen: 'detail' } },
  summaries: {},
}

const downloaded: Download = {
  ...scope,
  key: scopeKey(scope),
  user: 7,
  name: 'Tasks',
  release: 3,
  definition,
  messages: calendarSurface(items),
  scopeOf: 'all',
  records: 2,
  total: 2,
  truncated: false,
  canInsert: false,
  capturedAt: '2026-11-02T10:00:00.000Z',
  bytes: 100,
  operations: {},
}

beforeEach(async () => {
  vi.useFakeTimers({ toFake: ['Date'] })
  vi.setSystemTime(new Date(2026, 1, 15, 12))
  globalThis.indexedDB = new IDBFactory()
  window.localStorage.clear()
  rememberUser({ id: 7, name: 'Pat' })
  await setPreferences({})
})

afterEach(async () => {
  cleanup()
  vi.useRealTimers()
  vi.unstubAllGlobals()
  setSyncDeps({})
  await deactivate({ purge: false })
})

test('a calendar draws from a downloaded app and moves month without a connection', async () => {
  const store = await OfflineStore.open(7)
  await store.putDownload(downloaded)
  const engine = new SyncEngine(store, {
    now: () => 1_000_000,
    setTimer: () => 0,
    clearTimer: () => {},
    random: () => 0.5,
  })
  const runtime = { user: store.user, store, engine, stop: () => {}, writer: soleWriter }
  render(<OfflineAppView runtime={runtime} download={downloaded} items={[]} />)

  const table = await screen.findByRole('table', { name: 'Tasks' })
  expect(table).toBeTruthy()
  expect(screen.getByRole('button', { name: 'Pay rent' })).toBeTruthy()
  expect(screen.getByText('09:30')).toBeTruthy()
  expect(screen.queryByRole('button', { name: 'March visit' })).toBeNull()
  fireEvent.click(screen.getByRole('button', { name: 'Next month' }))
  expect(screen.getByText('March 2026')).toBeTruthy()
  expect(screen.getByRole('button', { name: 'March visit' })).toBeTruthy()
})
