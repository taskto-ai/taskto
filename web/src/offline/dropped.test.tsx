// @vitest-environment jsdom

import 'fake-indexeddb/auto'
import { cleanup, waitFor } from '@testing-library/react'
import { IDBFactory } from 'fake-indexeddb'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'
import afterAdd from '../../../internal/apps/testdata/expenses.after-add.json'
import surface from '../../../internal/apps/testdata/expenses.surface.json'
import { NetworkError, type OfflineApp } from '../api'
import { forgetOperations, setOperationUser } from '../apps/operations'
import { httpTransport } from '../apps/transport'
import { setPreferences } from '../i18n'
import { fakeFetch } from '../test/fakes'
import { saveDropped, scopeOfBase } from './dropped'
import { activate, deactivate, rememberUser, runtimeState, setSyncDeps } from './runtime'
import { type Download, scopeKey } from './store'

const scope = { workspace: 1, space: 2, app: 1 }
const base = '/api/workspaces/1/spaces/2/apps/1'

const definition: OfflineApp['definition'] = {
  definition_version: 1,
  requires: [],
  collection: {
    fields: [
      { name: 'description', type: 'string', required: true, max_length: 200 },
      { name: 'amount', type: 'number', required: true },
    ],
  },
  actions: {
    add_expense: { kind: 'insert' },
    delete_expense: { kind: 'delete' },
    open_form: { kind: 'navigate', screen: 'form' },
  },
  screens: [{ name: 'form' }],
  summaries: { total: { kind: 'sum', field: 'amount' } },
}

function download(patch: Partial<Download> = {}): Download {
  return {
    ...scope,
    key: scopeKey(scope),
    user: 7,
    name: 'Expenses',
    release: 3,
    definition,
    messages: surface,
    scopeOf: 'all',
    records: 1,
    total: 1,
    truncated: false,
    canInsert: true,
    capturedAt: '2026-11-02T10:00:00.000Z',
    bytes: 100,
    modifiable: [],
    ...patch,
    operations: patch.operations ?? {},
  }
}

const press = (name: string, context: Record<string, unknown>, expectedRevision?: number) => ({
  name,
  surfaceId: 'app-1',
  sourceComponentId: 'add',
  timestamp: '2026-11-02T10:00:00.000Z',
  context,
  ...(expectedRevision === undefined ? {} : { expectedRevision }),
})

const online = (release = 3) =>
  httpTransport(base, release, { onNetworkError: (action, operation) => saveDropped(base, release, action, operation) })

beforeEach(async () => {
  globalThis.indexedDB = new IDBFactory()
  window.localStorage.clear()
  rememberUser({ id: 7, name: 'Pat' })
  forgetOperations()
  setOperationUser(7)
  await setPreferences({})
  setSyncDeps({ revalidate: async () => {} })
})

afterEach(async () => {
  cleanup()
  vi.unstubAllGlobals()
  vi.restoreAllMocks()
  setSyncDeps({})
  forgetOperations()
  setOperationUser(null)
  await deactivate({ purge: false })
})

async function downloaded(patch: Partial<Download> = {}) {
  await activate(7, 'Pat')
  const runtime = runtimeState().runtime
  if (!runtime) throw new Error('no runtime')
  await runtime.store.putDownload(download(patch))
  return runtime
}

function server() {
  const made = new Map<string, number>()
  const seen: string[] = []
  const calls = fakeFetch({
    [`POST ${base}/actions`]: (call) => {
      const { operation } = call.body as { operation: string }
      seen.push(operation)
      made.set(operation, (made.get(operation) ?? 0) + 1)
      if (seen.length === 1) throw new TypeError('connection lost')
      return { body: afterAdd }
    },
  })
  return { made, seen, calls }
}

test('a save the network dropped is queued once, under the key of the dropped request, and the server makes it once', async () => {
  const runtime = await downloaded()
  const { made, seen } = server()
  const answer = await online().act(press('add_expense', { description: 'Lunch', amount: '12.50' }))
  expect(Array.isArray(answer)).toBe(true)
  const items = await runtime.store.listItems()
  expect(items).toHaveLength(1)
  expect(items[0]).toMatchObject({ kind: 'insert', operation: seen[0], action: { name: 'add_expense' } })
  await waitFor(async () => expect((await runtime.store.listItems())[0].state).toBe('synced'))
  expect(seen).toHaveLength(2)
  expect(seen[1]).toBe(seen[0])
  expect(made.get(seen[0])).toBe(2)
  expect(await runtime.store.listItems()).toHaveLength(1)
})

test('a save the server answered is never queued', async () => {
  const runtime = await downloaded()
  fakeFetch({ [`POST ${base}/actions`]: { body: afterAdd } })
  await online().act(press('add_expense', { description: 'Lunch', amount: '12.50' }))
  expect(await runtime.store.listItems()).toEqual([])
})

test('a save the server refused is not queued', async () => {
  const runtime = await downloaded()
  fakeFetch({
    [`POST ${base}/actions`]: { status: 422, body: { error: 'bad', code: 'app_field_invalid' } },
  })
  await expect(online().act(press('add_expense', { description: 'Lunch', amount: '12.50' }))).rejects.toMatchObject({
    status: 422,
  })
  expect(await runtime.store.listItems()).toEqual([])
})

test('a dropped save of an app that is not downloaded stays the network error', async () => {
  const runtime = await downloaded()
  await runtime.store.removeDownload(download())
  fakeFetch({
    [`POST ${base}/actions`]: () => {
      throw new TypeError('connection lost')
    },
  })
  await expect(online().act(press('add_expense', { description: 'Lunch', amount: '12.50' }))).rejects.toBeInstanceOf(
    NetworkError,
  )
  expect(await runtime.store.listItems()).toEqual([])
})

test('a dropped save made on another release than the downloaded one is not queued', async () => {
  const runtime = await downloaded({ release: 2 })
  fakeFetch({
    [`POST ${base}/actions`]: () => {
      throw new TypeError('connection lost')
    },
  })
  await expect(online(3).act(press('add_expense', { description: 'Lunch', amount: '12.50' }))).rejects.toBeInstanceOf(
    NetworkError,
  )
  expect(await runtime.store.listItems()).toEqual([])
})

test('a dropped action that is not a record change is not queued', async () => {
  const runtime = await downloaded()
  fakeFetch({
    [`POST ${base}/actions`]: () => {
      throw new TypeError('connection lost')
    },
  })
  await expect(online().act(press('open_form', {}))).rejects.toBeInstanceOf(NetworkError)
  expect(await runtime.store.listItems()).toEqual([])
})

test('a dropped save with no offline copy of the signed-in account is not queued', async () => {
  fakeFetch({
    [`POST ${base}/actions`]: () => {
      throw new TypeError('connection lost')
    },
  })
  expect(runtimeState().runtime).toBeNull()
  await expect(online().act(press('add_expense', { description: 'Lunch', amount: '12.50' }))).rejects.toBeInstanceOf(
    NetworkError,
  )
})

test('a dropped deletion keeps its context and key', async () => {
  const runtime = await downloaded({ modifiable: [1] })
  const { seen, calls } = server()
  await online().act(press('delete_expense', { id: 1, note: 'x' }, 1))
  const [item] = await runtime.store.listItems()
  expect(item).toMatchObject({
    kind: 'delete',
    operation: seen[0],
    record: { id: 1, revision: 1 },
    action: { context: { id: 1, note: 'x' } },
  })
  expect(calls.filter((c) => c.method === 'POST')[0].body).toMatchObject({ expectedRevision: 1, release: 3 })
})

test('the base of an app route names its workspace, space and app', () => {
  expect(scopeOfBase(base)).toEqual(scope)
  expect(scopeOfBase(`${base}/actions`)).toBeUndefined()
  expect(scopeOfBase('/api/workspaces/1/spaces/2/apps/x')).toBeUndefined()
})
