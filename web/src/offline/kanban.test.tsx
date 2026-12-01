// @vitest-environment jsdom

import 'fake-indexeddb/auto'
import { cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { IDBFactory } from 'fake-indexeddb'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'
import type { OfflineApp } from '../api'
import { APPS_CATALOG_ID } from '../apps/catalog'
import { setPreferences } from '../i18n'
import { OfflineApp as OfflineAppView } from './OfflineShell'
import { deactivate, rememberUser, setSyncDeps } from './runtime'
import { type Download, OfflineStore, scopeKey } from './store'
import { SyncEngine } from './sync'
import { soleWriter } from './writer.testing'

const scope = { workspace: 1, space: 2, app: 1 }

const definition: OfflineApp['definition'] = {
  definition_version: 4,
  requires: ['component.Kanban'],
  collection: {
    fields: [
      { name: 'title', type: 'string', required: true },
      {
        name: 'status',
        type: 'choice',
        options: ['open', 'done'],
        option_labels: { open: 'Open', done: 'Done' },
      },
    ],
  },
  actions: { set_status: { kind: 'update' } },
  summaries: {},
}

const messages = [
  { version: 'v0.9', createSurface: { surfaceId: 'app-1', catalogId: APPS_CATALOG_ID } },
  {
    version: 'v0.9',
    updateComponents: {
      surfaceId: 'app-1',
      components: [
        {
          id: 'root',
          component: 'Kanban',
          items: { path: '/items' },
          field: 'status',
          title: 'title',
          label: 'Deals',
          move: 'set_status',
        },
      ],
    },
  },
  {
    version: 'v0.9',
    updateDataModel: {
      surfaceId: 'app-1',
      path: '/',
      value: {
        items: [{ id: 3, _revision: 2, title: 'Call the bank', status: 'open' }],
        draft: {},
        _fields: {
          status: {
            required: false,
            editable: false,
            options: [
              { value: 'open', label: 'Open' },
              { value: 'done', label: 'Done' },
            ],
          },
        },
      },
    },
  },
]

const downloaded: Download = {
  ...scope,
  key: scopeKey(scope),
  user: 7,
  name: 'Deals',
  release: 1,
  definition,
  messages,
  scopeOf: 'all',
  records: 1,
  total: 1,
  truncated: false,
  canInsert: false,
  capturedAt: '2026-11-02T10:00:00.000Z',
  bytes: 100,
  modifiable: [3],
  operations: {},
}

class GatedEngine extends SyncEngine {
  override run(): Promise<void> {
    return Promise.resolve()
  }
}

beforeEach(async () => {
  globalThis.indexedDB = new IDBFactory()
  window.localStorage.clear()
  rememberUser({ id: 7, name: 'Pat' })
  await setPreferences({})
})

afterEach(async () => {
  cleanup()
  vi.unstubAllGlobals()
  setSyncDeps({})
  await deactivate({ purge: false })
})

test('a move made offline is queued, and the card is shown in the new column', async () => {
  const store = await OfflineStore.open(7)
  await store.putDownload(downloaded)
  const engine = new GatedEngine(store, {
    now: () => 1_000_000,
    setTimer: () => 0,
    clearTimer: () => {},
    random: () => 0.5,
  })
  const runtime = { user: store.user, store, engine, stop: () => {}, writer: soleWriter }
  render(<OfflineAppView runtime={runtime} download={downloaded} items={[]} />)

  const open = () => screen.findByRole('list', { name: /^Open\b/ })
  fireEvent.click(within(await open()).getByRole('button', { name: 'Move to Call the bank' }))
  fireEvent.click(screen.getByRole('menuitem', { name: 'Move to Done' }))

  const done = await screen.findByRole('list', { name: /^Done\b/ })
  await within(done).findByRole('heading', { name: 'Call the bank' })
  expect(within(await open()).queryByRole('heading', { name: 'Call the bank' })).toBeNull()

  await waitFor(async () => {
    const queued = await store.listItems()
    expect(queued).toHaveLength(1)
    expect(queued[0]).toMatchObject({
      kind: 'update',
      state: 'queued',
      record: { id: 3, revision: 2 },
      action: { name: 'set_status', context: { id: 3, status: 'done' } },
    })
  })
})
