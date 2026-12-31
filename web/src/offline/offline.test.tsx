// @vitest-environment jsdom

import 'fake-indexeddb/auto'
import { Blob as NodeBlob } from 'node:buffer'
import { cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { IDBFactory } from 'fake-indexeddb'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'
import surface from '../../../internal/apps/testdata/expenses.surface.json'
import { ApiError, forAccount, type OfflineApp } from '../api'
import { AppAbout } from '../apps/AppAbout'
import { forgetOperations } from '../apps/operations'
import { UploadCancelled, uploadPhoto } from '../apps/photos'
import { forgetAccount } from '../auth/forgetAccount'
import { setPreferences } from '../i18n'
import { fakeFetch } from '../test/fakes'
import { AccountChanged } from './account'
import { downloadApp } from './download'
import { LogoutGuard } from './LogoutGuard'
import { itemsOf } from './local'
import { OfflinePanel } from './OfflinePanel'
import { OfflineApp as OfflineAppView, OfflineShell } from './OfflineShell'
import { SyncNotice } from './OutboxList'
import { recordSignOut, settleSignOut } from './pendingSignOut'
import { revalidate } from './revalidate'
import {
  activate,
  deactivate,
  discardForeign,
  lastUser,
  rememberUser,
  runtimeState,
  setSyncDeps,
  settle,
  unsentOf,
} from './runtime'
import { approvalOf, type Download, NotSaved, OfflineStore, type OutboxItem, scopeKey } from './store'
import { backoff, LEASE_MS, LOCK_RETRY_MS, MAX_ATTEMPTS, SyncEngine } from './sync'
import { localPhotos, offlineTransport } from './transport'
import { soleWriter } from './writer.testing'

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
  actions: { add_expense: { kind: 'insert' }, delete_expense: { kind: 'delete' } },
  summaries: { total: { kind: 'sum', field: 'amount' } },
}

function download(user: number, patch: Partial<Download> = {}): Download {
  return {
    ...scope,
    key: scopeKey(scope),
    user,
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
    ...patch,
    operations: patch.operations ?? {},
  }
}

function offlineApp(patch: Partial<OfflineApp> = {}): OfflineApp {
  return {
    app_id: 1,
    space_id: 2,
    name: 'Expenses',
    icon: '',
    release: 3,
    definition,
    messages: surface,
    scope: 'all',
    records: 1,
    total: 1,
    truncated: false,
    can_insert: true,
    captured_at: '2026-11-02T10:00:00.000Z',
    ...patch,
  }
}

const press = (name: string, context: Record<string, unknown>) => ({
  name,
  surfaceId: 'app-1',
  sourceComponentId: 'add',
  timestamp: '2026-11-02T10:00:00.000Z',
  context,
})

beforeEach(async () => {
  globalThis.indexedDB = new IDBFactory()
  window.localStorage.clear()
  rememberUser({ id: 7, name: 'Pat' })
  forgetOperations()
  await setPreferences({})
})

afterEach(async () => {
  cleanup()
  Reflect.deleteProperty(navigator, 'storage')
  vi.unstubAllGlobals()
  vi.restoreAllMocks()
  setSyncDeps({})
  await deactivate({ purge: false })
})

const blob = (data: string, type = '') => new NodeBlob([data], { type }) as unknown as Blob

function stubStorage(storage: Record<string, unknown>) {
  Object.defineProperty(navigator, 'storage', { value: storage, configurable: true })
}

function clock() {
  let at = 1_000_000
  return {
    now: () => at,
    advance: (ms: number) => {
      at += ms
    },
  }
}

async function openStore(user = 7) {
  return OfflineStore.open(user)
}

function engineOf(store: OfflineStore, c = clock(), extra: ConstructorParameters<typeof SyncEngine>[1] = {}) {
  return new SyncEngine(store, { now: c.now, setTimer: () => 0, clearTimer: () => {}, random: () => 0.5, ...extra })
}

function idle(store: OfflineStore) {
  return {
    user: store.user,
    store,
    engine: { run: async () => {} } as unknown as SyncEngine,
    stop: () => {},
    writer: soleWriter,
  }
}

async function queue(store: OfflineStore, context: Record<string, unknown>, d = download(store.user)) {
  const runtime = idle(store)
  await store.putDownload(d)
  const transport = offlineTransport(runtime, d)
  await transport.act(press('add_expense', context))
  return transport
}

test('an offline record is on the device before it is shown as saved, and survives a restart', async () => {
  const store = await openStore()
  await queue(store, { description: 'Lunch', amount: '12.50' })
  const [item] = await store.listItems()
  expect(item).toMatchObject({
    state: 'queued',
    user: 7,
    workspace: 1,
    space: 2,
    app: 1,
    release: 3,
    schema: 1,
    attempts: 0,
    attachments: [],
  })
  expect(item.operation).toMatch(/^[A-Za-z0-9_-]{8,64}$/)
  expect(item.record.id).toBeLessThan(0)
  store.close()
  const reopened = await openStore()
  const [again] = await reopened.listItems()
  expect(again.id).toBe(item.id)
  expect(again.operation).toBe(item.operation)
  expect(again.action.context).toEqual({ description: 'Lunch', amount: '12.50' })
  expect((await reopened.listDownloads()).map((d) => d.key)).toEqual([scopeKey(scope)])
})

test('a retried record is made once: the same operation key, and nothing is sent after the server has it', async () => {
  const store = await openStore()
  await queue(store, { description: 'Lunch', amount: '12.50' })
  const c = clock()
  let up = false
  let made = 0
  const calls = fakeFetch({
    [`POST ${base}/actions`]: (call) => {
      if (!up) throw new TypeError('network down')
      const op = (call.body as { operation: string }).operation
      seen.add(op)
      made = seen.size
      return { body: [] }
    },
  })
  const seen = new Set<string>()
  const engine = engineOf(store, c)
  await engine.run()
  let [item] = await store.listItems()
  expect(item).toMatchObject({ state: 'queued', attempts: 1 })
  expect(item.nextAttemptAt).toBeGreaterThan(c.now())
  await engine.run()
  expect(calls).toHaveLength(1)
  up = true
  c.advance(60_000)
  await engine.run()
  ;[item] = await store.listItems()
  expect(item.state).toBe('synced')
  expect(item.syncedAt).toBeTruthy()
  const ops = calls.filter((x) => x.method === 'POST').map((x) => (x.body as { operation: string }).operation)
  expect(ops).toHaveLength(2)
  expect(new Set(ops).size).toBe(1)
  expect(ops[0]).toBe(item.operation)
  expect(made).toBe(1)
  expect((calls[1].body as { release: number }).release).toBe(3)
  await engine.run()
  await engineOf(await openStore(), c).run()
  expect(calls.filter((x) => x.method === 'POST')).toHaveLength(2)
})

test('the server answering a record whose answer was lost is the same as the first: synced, not duplicated', async () => {
  const store = await openStore()
  await queue(store, { description: 'Taxi', amount: '8' })
  let first = true
  const seen = new Set<string>()
  fakeFetch({
    [`POST ${base}/actions`]: (call) => {
      seen.add((call.body as { operation: string }).operation)
      if (first) {
        first = false
        throw new TypeError('connection reset')
      }
      return { body: [] }
    },
  })
  const c = clock()
  const engine = engineOf(store, c)
  await engine.run()
  c.advance(60_000)
  await engine.run()
  expect((await store.listItems())[0].state).toBe('synced')
  expect(seen.size).toBe(1)
})

test('transient failures back off, and stop retrying for ever: the person is asked', async () => {
  expect(backoff(1, () => 0.5)).toBe(2000)
  expect(backoff(2, () => 0.5)).toBe(4000)
  expect(backoff(20, () => 0.5)).toBe(5 * 60_000)
  const store = await openStore()
  await queue(store, { description: 'Lunch', amount: '1' })
  const calls = fakeFetch({ [`POST ${base}/actions`]: { status: 503, body: { error: 'busy' } } })
  const c = clock()
  const engine = engineOf(store, c)
  for (let i = 0; i < MAX_ATTEMPTS + 2; i++) {
    c.advance(10 * 60_000)
    await engine.run()
  }
  const [item] = await store.listItems()
  expect(item).toMatchObject({ state: 'attention', attention: 'gave_up', attempts: MAX_ATTEMPTS })
  expect(calls).toHaveLength(MAX_ATTEMPTS)
  expect(item.action.context).toEqual({ description: 'Lunch', amount: '1' })
  fakeFetch({ [`POST ${base}/actions`]: { body: [] } })
  await engine.retry(item.id)
  expect((await store.listItems())[0].state).toBe('synced')
})

test.each([
  ['quota_workspace', { max_mib: 100 }],
  ['quota_user', { max_mib: 10 }],
  ['knowledge_full', undefined],
])(
  'a send refused for want of storage (%s) is not tried again on a timer: the person is asked',
  async (code, params) => {
    const store = await openStore()
    await queue(store, { description: 'Lunch', amount: '1' })
    const calls = fakeFetch({
      [`POST ${base}/actions`]: { status: 507, body: { error: 'full', code, params } },
    })
    const c = clock()
    const engine = engineOf(store, c)
    for (let i = 0; i < 3; i++) {
      c.advance(10 * 60_000)
      await engine.run()
    }
    const [item] = await store.listItems()
    expect(item).toMatchObject({ state: 'attention', attention: 'refused', error: { status: 507, code } })
    expect(calls).toHaveLength(1)
    expect(item.action.context).toEqual({ description: 'Lunch', amount: '1' })
    fakeFetch({ [`POST ${base}/actions`]: { body: [] } })
    await engine.retry(item.id)
    expect((await store.listItems())[0].state).toBe('synced')
  },
)

test('a send the storage could not measure (503) is still retried', async () => {
  const store = await openStore()
  await queue(store, { description: 'Lunch', amount: '1' })
  const calls = fakeFetch({
    [`POST ${base}/actions`]: { status: 503, body: { error: 'busy', code: 'quota_unavailable' } },
  })
  const c = clock()
  const engine = engineOf(store, c)
  c.advance(10 * 60_000)
  await engine.run()
  const [item] = await store.listItems()
  expect(item.state).toBe('queued')
  expect(calls).toHaveLength(1)
})

test('an ended session pauses sending, loses nothing, and resumes once someone signs in', async () => {
  const store = await openStore()
  await queue(store, { description: 'Lunch', amount: '12' })
  let signedIn = false
  const calls = fakeFetch({
    [`POST ${base}/actions`]: () => (signedIn ? { body: [] } : { status: 401, body: { error: 'sign in' } }),
  })
  const engine = engineOf(store)
  const stop = engine.start()
  await waitFor(() => expect(engine.status().paused).toBe('session'))
  let [item] = await store.listItems()
  expect(item).toMatchObject({ state: 'queued', attempts: 0 })
  expect(item.error).toBeUndefined()
  const sent = calls.length
  window.dispatchEvent(new Event('online'))
  await engine.run()
  expect(calls).toHaveLength(sent)
  signedIn = true
  engine.resume()
  await waitFor(async () => expect((await store.listItems())[0].state).toBe('synced'))
  ;[item] = await store.listItems()
  expect(item.operation).toBe((calls[calls.length - 1].body as { operation: string }).operation)
  stop()
})

test('the server refusing for good, or access lost, needs attention at once and keeps the input', async () => {
  const store = await openStore()
  await queue(store, { description: 'A', amount: '1' })
  await queue(store, { description: 'B', amount: '2' })
  fakeFetch({
    [`POST ${base}/actions`]: (call) =>
      (call.body as { context: { description: string } }).context.description === 'A'
        ? {
            status: 422,
            body: { error: 'amount too small', code: 'app_field_too_small', params: { field: 'amount', min: 5 } },
          }
        : { status: 409, body: { error: 'archived', code: 'space_archived' } },
  })
  const engine = engineOf(store)
  await engine.run()
  const [a, b] = await store.listItems()
  expect(a).toMatchObject({ state: 'attention', attention: 'refused', attempts: 0 })
  expect(a.error?.code).toBe('app_field_too_small')
  expect(b).toMatchObject({ state: 'attention', attention: 'archived' })
  expect(a.action.context).toEqual({ description: 'A', amount: '1' })
  const calls = fakeFetch({ [`POST ${base}/actions`]: { body: [] } })
  await engine.run()
  expect(calls).toHaveLength(0)
})

test('confirmed revocation: replay stops, the downloaded copy is removed, the input stays', async () => {
  const store = await openStore()
  await queue(store, { description: 'A', amount: '1' })
  const removed: string[] = []
  const calls = fakeFetch({
    [`POST ${base}/actions`]: { status: 404, body: { error: 'not found', code: 'not_found' } },
    [`GET ${base}`]: { status: 404, body: { error: 'not found', code: 'not_found' } },
  })
  const engine = new SyncEngine(store, {
    now: clock().now,
    setTimer: () => 0,
    onRevoked: async (item) => {
      removed.push(item.scopeKey)
      await store.removeDownload(item)
    },
  })
  await engine.run()
  expect(removed).toEqual([scopeKey(scope)])
  expect(await store.listDownloads()).toEqual([])
  const [item] = await store.listItems()
  expect(item).toMatchObject({ state: 'attention', attention: 'access' })
  expect(item.action.context.description).toBe('A')
  const before = calls.length
  await engine.run()
  expect(calls).toHaveLength(before)
})

test('a 403 with the app still reachable is a refusal of this record, not a revocation', async () => {
  const store = await openStore()
  await queue(store, { description: 'A', amount: '1' })
  fakeFetch({
    [`POST ${base}/actions`]: {
      status: 403,
      body: { error: 'no', code: 'app_forbidden', params: { capability: 'submit' } },
    },
    [`GET ${base}`]: { body: { id: 1 } },
  })
  await engineOf(store).run()
  expect(await store.listDownloads()).toHaveLength(1)
  expect((await store.listItems())[0]).toMatchObject({ state: 'attention', attention: 'access' })
})

test('revalidating removes a copy the server no longer allows, and keeps one when the network is down', async () => {
  const store = await openStore()
  await store.putDownload(download(7))
  fakeFetch({})
  vi.stubGlobal(
    'fetch',
    vi.fn(async () => Promise.reject(new TypeError('offline'))),
  )
  expect(await revalidate(store)).toEqual([])
  expect(await store.listDownloads()).toHaveLength(1)
  fakeFetch({ 'GET /api/workspaces/1/spaces/2': { body: { id: 2, offline_downloads: false } } })
  expect((await revalidate(store)).map((d) => d.key)).toEqual([scopeKey(scope)])
  expect(await store.listDownloads()).toEqual([])
})

test('a write the device refuses is never shown as saved, and the input is still there', async () => {
  const store = await openStore()
  const d = download(7)
  await store.putDownload(d)
  const runtime = idle(store)
  const put = IDBObjectStore.prototype.put
  vi.spyOn(IDBObjectStore.prototype, 'put').mockImplementation(function (this: IDBObjectStore, ...args) {
    if (this.name === 'outbox') throw new DOMException('The quota has been exceeded.', 'QuotaExceededError')
    return put.apply(this, args as Parameters<typeof put>)
  })
  const saved = vi.fn()
  render(<OfflineAppView runtime={runtime} download={d} items={[]} />)
  void saved
  await screen.findByText('Expense tracker')
  fireEvent.input(inputOf('Description'), { target: { value: 'Lunch' } })
  fireEvent.input(inputOf('Amount'), { target: { value: '12.25' } })
  fireEvent.click(screen.getByRole('button', { name: 'Add' }))
  const alert = await screen.findByRole('alert')
  expect(alert.textContent).toMatch(/NOT saved/)
  expect(alert.textContent).toMatch(/no room left/)
  expect(screen.queryByText(/Saved on this device/)).toBeNull()
  expect(await store.listItems()).toEqual([])
  expect(inputOf('Description').value).toBe('Lunch')
  const transport = offlineTransport(runtime, d)
  await expect(transport.act(press('add_expense', { description: 'x', amount: '1' }))).rejects.toThrow(/NOT saved/)
  await expect(store.enqueue({ ...(await fakeItem(store)) }, [])).rejects.toBeInstanceOf(NotSaved)
  await expect(store.enqueue({ ...(await fakeItem(store)) }, [])).rejects.toMatchObject({ reason: 'quota' })
})

async function fakeItem(store: OfflineStore): Promise<Omit<OutboxItem, 'seq' | 'version'>> {
  const now = new Date().toISOString()
  return {
    kind: 'insert',
    id: 'x',
    user: store.user,
    scopeKey: scopeKey(scope),
    ...scope,
    base,
    release: 1,
    schema: 1,
    action: { name: 'add_expense', surfaceId: 'app-1', sourceComponentId: 'add', timestamp: now, context: {} },
    operation: 'op-0000000001',
    record: { id: -1, revision: null },
    attachments: [],
    state: 'queued',
    attempts: 0,
    createdAt: now,
    updatedAt: now,
  }
}

function inputOf(label: string): HTMLInputElement {
  const input = screen.getByText(label).closest('a2ui-basic-textfield')?.querySelector('input')
  if (!input) throw new Error(`no input for ${label}`)
  return input
}

function stat(label: string): string {
  return screen.getByText(label).closest('dl')?.querySelector('dd')?.textContent ?? ''
}

test('the offline screen is the downloaded release, its numbers say what they cover, and "saved" follows the write', async () => {
  const store = await openStore()
  const d = download(7)
  await store.putDownload(d)
  const runtime = idle(store)
  const items: OutboxItem[] = []
  render(<OfflineAppView runtime={runtime} download={d} items={items} />)
  await screen.findByText('Expense tracker')
  expect(stat('Total spent')).toBe('4.50')
  const note = screen.getByRole('note')
  expect(note.textContent).toMatch(/Offline copy/)
  expect(note.textContent).toMatch(/not the server’s totals/)
  expect(note.textContent).toMatch(/downloaded: 1/)
  expect(note.textContent).toMatch(/saved here: 0/)

  fireEvent.input(inputOf('Description'), { target: { value: 'Lunch' } })
  fireEvent.input(inputOf('Amount'), { target: { value: '12.25' } })
  fireEvent.click(screen.getByRole('button', { name: 'Add' }))
  await screen.findByText('Lunch')
  expect(stat('Total spent')).toBe('16.75')
  expect((await screen.findByRole('status')).textContent).toMatch(/Saved on this device/)
  const [item] = await store.listItems()
  expect(item.action.context).toEqual({ description: 'Lunch', amount: '12.25' })
  fireEvent.input(inputOf('Description'), { target: { value: 'No amount' } })
  fireEvent.input(inputOf('Amount'), { target: { value: 'abc' } })
  fireEvent.click(screen.getByRole('button', { name: 'Add' }))
  expect((await screen.findByRole('alert')).textContent).toMatch(/must be a number|amount/i)
  expect(await store.listItems()).toHaveLength(1)
})

test('what needs the server stays online: nothing that is not a change to a record, and no change from a copy that was never told which records may change', async () => {
  const store = await openStore()
  const d = download(7)
  const runtime = idle(store)
  const transport = offlineTransport(runtime, d)
  await expect(transport.act(press('delete_expense', { id: 1 }))).rejects.toMatchObject({
    code: 'offline_edit_unavailable',
  })
  await expect(transport.act(press('nope', {}))).rejects.toBeInstanceOf(ApiError)
  expect(await store.listItems()).toEqual([])
})

test('a release this client cannot draw shows the update-required state, not a broken app', async () => {
  const store = await openStore()
  const d = download(7, {
    definition: { ...definition, definition_version: 99, requires: ['component.FromTheFuture'] },
  })
  const runtime = idle(store)
  render(<OfflineAppView runtime={runtime} download={d} items={[]} />)
  expect((await screen.findByRole('status')).textContent).toMatch(/update/i)
  expect(screen.queryByText('Expense tracker')).toBeNull()
})

test('a photo is kept with its record, uploaded first, and resumes after the page is reopened; the record waits for it', async () => {
  const store = await openStore()
  const photoDefinition: OfflineApp['definition'] = {
    ...definition,
    collection: {
      fields: [{ name: 'description', type: 'string' }, { name: 'photos', type: 'attachment', max_files: 2 } as never],
    },
  }
  const d = download(7, { definition: photoDefinition })
  await store.putDownload(d)
  const runtime = idle(store)
  const transport = offlineTransport(runtime, d)
  const photo = blob('not really a picture', 'image/png')
  const localId = transport.photos.stage(photo)
  await transport.act(press('add_expense', { description: 'Receipt', photos: [localId] }))
  const [item] = await store.listItems()
  expect(item.attachments).toEqual([
    expect.objectContaining({ localId, field: 'photos', state: 'pending', size: photo.size, type: 'image/png' }),
  ])
  expect(await (await store.getBlob(item.attachments[0].blobId))?.text()).toBe('not really a picture')

  const order: string[] = []
  fakeFetch({
    [`POST ${base}/actions`]: (call) => {
      order.push('record')
      expect((call.body as { context: { photos: string[] } }).context.photos).toEqual(['f'.repeat(32)])
      return { body: [] }
    },
  })
  const c = clock()
  let attempt = 0
  const upload = vi.fn(
    async (
      _base: string,
      _field: string,
      blob: Blob,
      opts: { resume?: string; onStarted?: (id: string) => void } = {},
    ) => {
      order.push(`upload${opts.resume ? ` resumed ${opts.resume}` : ''}`)
      expect(blob.size).toBe(photo.size)
      opts.onStarted?.('u'.repeat(32))
      if (attempt++ === 0) throw new TypeError('network down')
      return {
        id: 'f'.repeat(32),
        field: 'photos',
        status: 'ready' as const,
        size: blob.size,
        received: blob.size,
        attached: false,
      }
    },
  )
  await engineOf(store, c, { upload }).run()
  let [after] = await store.listItems()
  expect(after.state).toBe('queued')
  expect(order).toEqual(['upload'])
  expect(after.attachments[0]).toMatchObject({ uploadId: 'u'.repeat(32), state: 'uploading' })

  store.close()
  const reopened = await openStore()
  c.advance(60_000)
  await engineOf(reopened, c, { upload }).run()
  ;[after] = await reopened.listItems()
  expect(order).toEqual(['upload', `upload resumed ${'u'.repeat(32)}`, 'record'])
  expect(after.state).toBe('synced')
  expect(after.attachments[0]).toMatchObject({ state: 'uploaded', serverId: 'f'.repeat(32) })
  expect(await reopened.getBlob(after.attachments[0].blobId)).toBeUndefined()
})

test('a photo the server refuses is uploaded again when the person tries again, never silently skipped', async () => {
  const store = await openStore()
  const d = download(7, {
    definition: { ...definition, collection: { fields: [{ name: 'photos', type: 'attachment' } as never] } },
  })
  await store.putDownload(d)
  const runtime = idle(store)
  const transport = offlineTransport(runtime, d)
  await transport.act(press('add_expense', { photos: [transport.photos.stage(blob('x', 'image/png'))] }))
  let reply: { status?: number; body: unknown } = {
    status: 400,
    body: { error: 'bad photo', code: 'app_attachment_bad' },
  }
  fakeFetch({ [`POST ${base}/actions`]: () => reply })
  const upload = vi.fn(async () => ({
    id: 'a'.repeat(32),
    field: 'photos',
    status: 'ready' as const,
    size: 1,
    received: 1,
    attached: false,
  }))
  const engine = engineOf(store, clock(), { upload })
  await engine.run()
  let [item] = await store.listItems()
  expect(item).toMatchObject({ state: 'attention', attention: 'photo' })
  expect(item.attachments[0].state).toBe('pending')
  reply = { body: [] }
  await engine.retry(item.id)
  ;[item] = await store.listItems()
  expect(item.state).toBe('synced')
  expect(upload).toHaveBeenCalledTimes(2)
})

test('local drafts are held on the device and sent on purpose', async () => {
  const store = await openStore()
  await queue(store, { description: 'Later', amount: '3' })
  const calls = fakeFetch({ [`POST ${base}/actions`]: { body: [] } })
  const engine = engineOf(store)
  const [item] = await store.listItems()
  await engine.hold(item.id)
  expect((await store.listItems())[0].state).toBe('draft')
  await engine.run()
  expect(calls).toHaveLength(0)
  await engine.release(item.id)
  expect((await store.listItems())[0].state).toBe('synced')
})

test('another account on this browser finds none of the last one’s data', async () => {
  await activate(1, 'Alice')
  const alice = runtimeState().runtime
  expect(alice).not.toBeNull()
  if (!alice) return
  await alice.store.putDownload(download(1))
  await queue(alice.store, { description: 'Alice’s secret', amount: '1' }, download(1))
  alice.engine.pause('manual')
  await activate(2, 'Bob')
  const bob = runtimeState().runtime
  expect(bob?.user).toBe(2)
  expect(await bob?.store.listDownloads()).toEqual([])
  expect(await bob?.store.listItems()).toEqual([])
  expect(lastUser()).toEqual({ id: 2, name: 'Bob' })
  const sealed = await OfflineStore.open(1)
  expect(await sealed.listDownloads()).toEqual([])
  expect(await sealed.listItems()).toHaveLength(1)
  sealed.close()
  const names = (await indexedDB.databases()).map((x) => x.name)
  expect(names).toContain('taskto-offline-2')
  await bob?.store.putDownload(download(2))
  expect(JSON.stringify(await bob?.store.listDownloads())).not.toContain('Alice')

  await deactivate({ purge: true })
  await activate(3, 'Carol')
  const carol = runtimeState().runtime
  await carol?.store.putDownload(download(3))
  await activate(4, 'Dan')
  const left = (await indexedDB.databases()).map((x) => x.name)
  expect(left).not.toContain('taskto-offline-3')
  expect(left).toContain('taskto-offline-4')
})

test('signing out deletes the account’s database, the downloads and the queue with it', async () => {
  await activate(7, 'Pat')
  const runtime = runtimeState().runtime
  if (!runtime) throw new Error('no runtime')
  await runtime.store.putDownload(download(7))
  await queue(runtime.store, { description: 'x', amount: '1' }, download(7))
  expect((await indexedDB.databases()).map((x) => x.name)).toContain('taskto-offline-7')
  const shown = await unsentOf(7)
  await deactivate({ purge: true, approved: approvalOf(shown.items) })
  expect((await indexedDB.databases()).map((x) => x.name)).not.toContain('taskto-offline-7')
  expect(lastUser()).toBeNull()
  expect(runtimeState().runtime).toBeNull()
  await activate(7, 'Pat')
  expect(await runtimeState().runtime?.store.listDownloads()).toEqual([])
  expect(await runtimeState().runtime?.store.listItems()).toEqual([])
})

test('signing out with records not sent offers to sync or discard, and syncing sends them first', async () => {
  const store = await openStore()
  await queue(store, { description: 'A', amount: '1' })
  const engine = engineOf(store)
  const runtime = { user: 7, store, engine, stop: () => {}, writer: soleWriter }
  let up = false
  const calls = fakeFetch({
    [`POST ${base}/actions`]: () => (up ? { body: [] } : { status: 503, body: { error: 'busy' } }),
  })
  const out = vi.fn()
  const cancel = vi.fn()
  render(<LogoutGuard runtime={runtime} count={1} onSignOut={out} onCancel={cancel} />)
  expect(screen.getByRole('alertdialog').textContent).toMatch(/1 record on this device hasn’t reached the server/)
  fireEvent.click(screen.getByRole('button', { name: 'Sync now' }))
  expect((await screen.findByRole('alert')).textContent).toMatch(/still waiting/)
  expect(out).not.toHaveBeenCalled()
  up = true
  fireEvent.click(screen.getByRole('button', { name: 'Sync now' }))
  await waitFor(() => expect(out).toHaveBeenCalledOnce())
  expect(calls.filter((c) => c.method === 'POST').length).toBeGreaterThanOrEqual(2)
  out.mockClear()
  fireEvent.click(screen.getByRole('button', { name: 'Discard and sign out' }))
  fireEvent.click(screen.getByRole('button', { name: 'Yes, discard' }))
  expect(out).toHaveBeenCalledOnce()
  fireEvent.click(screen.getByRole('button', { name: 'Cancel' }))
  expect(cancel).toHaveBeenCalledOnce()
})

test('a database written by a newer version is left alone, and the page asks to be updated', async () => {
  await new Promise<void>((resolve, reject) => {
    const open = indexedDB.open('taskto-offline-9', 99)
    open.onupgradeneeded = () => open.result.createObjectStore('future')
    open.onsuccess = () => {
      open.result.close()
      resolve()
    }
    open.onerror = () => reject(open.error)
  })
  const state = await activate(9, 'Future')
  expect(state).toMatchObject({ runtime: null, problem: 'schema' })
  const version = await new Promise<number>((resolve) => {
    const open = indexedDB.open('taskto-offline-9')
    open.onsuccess = () => {
      const v = open.result.version
      open.result.close()
      resolve(v)
    }
  })
  expect(version).toBe(99)
})

test('downloading keeps the release and the records, asks the browser to keep them, and says what it is', async () => {
  const store = await openStore()
  const persist = vi.fn(async () => true)
  stubStorage({ persist, estimate: async () => ({ usage: 1e6, quota: 5e8 }), persisted: async () => false })
  fakeFetch({ [`GET ${base}/offline`]: { body: offlineApp({ records: 1, total: 40, truncated: true, scope: 'own' }) } })
  const d = await downloadApp(store, scope)
  expect(d).toMatchObject({ release: 3, records: 1, total: 40, truncated: true, scopeOf: 'own', canInsert: true })
  expect((await store.getDownload(scope))?.capturedAt).toBe('2026-11-02T10:00:00.000Z')
  await waitFor(() => expect(persist).toHaveBeenCalled())
})

test('a download keeps the app’s icon, and the offline list and the app’s header show it; a copy from before has the initials', async () => {
  const store = await openStore()
  fakeFetch({ [`GET ${base}/offline`]: { body: offlineApp({ icon: '🧾' }) } })
  const d = await downloadApp(store, scope)
  expect(d.icon).toBe('🧾')
  expect((await store.getDownload(scope))?.icon).toBe('🧾')

  const runtime = idle(store)
  const shown = render(<OfflineAppView runtime={runtime} download={d} items={[]} />)
  const heading = await screen.findByRole('heading', { name: 'Expenses' })
  expect(within(heading.parentElement as HTMLElement).getByText('🧾')).toBeTruthy()
  shown.unmount()

  const before = download(7)
  expect(before.icon).toBeUndefined()
  render(<OfflineAppView runtime={runtime} download={before} items={[]} />)
  const older = await screen.findByRole('heading', { name: 'Expenses' })
  expect(within(older.parentElement as HTMLElement).getByText('E')).toBeTruthy()
})

test('the list of downloads on the offline screen shows each app’s icon, and the initials for a copy made before icons', async () => {
  const { runtime } = await activate(7, 'Pat')
  if (!runtime) throw new Error('no runtime')
  await runtime.store.putDownload(download(7, { icon: '🧾' }))
  await runtime.store.putDownload(download(7, { app: 2, key: scopeKey({ ...scope, app: 2 }), name: 'Tools' }))
  render(<OfflineShell user="Pat" onReconnect={() => {}} />)
  const rows = await screen.findByRole('list', { name: 'Offline use' })
  const expenses = within(rows).getByText('Expenses').closest('li') as HTMLElement
  expect(within(expenses).getByText('🧾')).toBeTruthy()
  const tools = within(rows).getByText('Tools').closest('li') as HTMLElement
  expect(within(tools).getByText('T')).toBeTruthy()
  expect(within(tools).queryByText('🧾')).toBeNull()
})

test('the panel is one line and a button until a download, then shows readiness and storage', async () => {
  await activate(7, 'Pat')
  const runtime = runtimeState().runtime
  if (!runtime) throw new Error('no runtime')
  stubStorage({
    persist: async () => false,
    estimate: async () => ({ usage: 2e6, quota: 4e9 }),
    persisted: async () => false,
  })
  fakeFetch({ [`GET ${base}/offline`]: { body: offlineApp() } })
  const app = { id: 1, name: 'Expenses', live: { number: 5, definition_version: 1, requires: [] } } as never
  render(<OfflinePanel workspace={1} space={2} app={app} spaceInfo={{ offline_downloads: true } as never} />)
  const panel = await screen.findByRole('region', { name: 'Offline use' })
  expect(within(panel).getByText('Not downloaded')).toBeTruthy()
  await new Promise((resolve) => setTimeout(resolve, 20))
  expect(panel.textContent).not.toMatch(/Storage on this device/)
  expect(panel.textContent).not.toMatch(/may clear downloaded data/)
  expect(panel.textContent).not.toMatch(/Building with AI/)
  expect(within(panel).getAllByRole('button')).toHaveLength(1)
  const download = within(panel).getByRole('button', { name: 'Download Expenses for offline use' })
  expect(download.className).toContain('ui-button-secondary')
  fireEvent.click(download)
  expect(await within(panel).findByText(/^Ready offline, 1 record, downloaded /)).toBeTruthy()
  expect(panel.textContent).toMatch(/A newer version \(number 5\) is live/)
  expect(within(panel).getByRole('button', { name: 'Download Expenses again' })).toBeTruthy()
  expect(within(panel).getByRole('button', { name: 'Remove the download of Expenses' })).toBeTruthy()
  await waitFor(() => expect(panel.textContent).toMatch(/Storage on this device: about .* used of/))
  expect(panel.textContent).toMatch(/may clear downloaded data/)
  fireEvent.click(within(panel).getByRole('button', { name: 'Remove the download of Expenses' }))
  expect(await within(panel).findByText('Not downloaded')).toBeTruthy()
})

test('every state of a copy is still said: truncated, own records only, cannot add, newer version', async () => {
  await activate(7, 'Pat')
  const runtime = runtimeState().runtime
  if (!runtime) throw new Error('no runtime')
  await runtime.store.putDownload(
    download(7, { records: 5, total: 40, truncated: true, scopeOf: 'own', canInsert: false }),
  )
  const app = { id: 1, name: 'Expenses', live: { number: 4, definition_version: 1, requires: [] } } as never
  render(<OfflinePanel workspace={1} space={2} app={app} spaceInfo={{ offline_downloads: true } as never} />)
  const panel = await screen.findByRole('region', { name: 'Offline use' })
  expect(await within(panel).findByText(/^Ready offline, 5 records, downloaded /)).toBeTruthy()
  expect(within(panel).getByText('Only the latest 5 of your 40 records are downloaded.')).toBeTruthy()
  expect(within(panel).getByText('Only the records you added are downloaded.')).toBeTruthy()
  expect(within(panel).getByText('You can look at this copy offline, but not add records.')).toBeTruthy()
  expect(within(panel).getByText(/A newer version \(number 4\) is live/)).toBeTruthy()
  await waitFor(() => expect(panel.textContent).toMatch(/Storage on this device|doesn’t say how much storage/))
})

test('the panel tells the About area what needs attention, and a quiet one leaves it closed', async () => {
  await activate(7, 'Pat')
  const runtime = runtimeState().runtime
  if (!runtime) throw new Error('no runtime')
  const quiet = { id: 1, name: 'Expenses', live: { number: 3, definition_version: 1, requires: [] } } as never
  const { unmount } = render(
    <AppAbout>
      <OfflinePanel workspace={1} space={2} app={quiet} spaceInfo={{ offline_downloads: true } as never} />
    </AppAbout>,
  )
  const toggle = await screen.findByRole('button', { name: 'About this app' })
  await new Promise((resolve) => setTimeout(resolve, 20))
  expect(toggle.getAttribute('aria-expanded')).toBe('false')
  expect(screen.queryByText('Needs attention')).toBeNull()
  fireEvent.click(toggle)
  const downloadButton = within(await screen.findByRole('region', { name: 'Offline use' })).getByRole('button', {
    name: 'Download Expenses for offline use',
  })
  downloadButton.focus()
  expect(document.activeElement).toBe(downloadButton)
  unmount()

  await runtime.store.putDownload(download(7, { records: 1 }))
  const stale = { id: 1, name: 'Expenses', live: { number: 4, definition_version: 1, requires: [] } } as never
  render(
    <AppAbout>
      <OfflinePanel workspace={1} space={2} app={stale} spaceInfo={{ offline_downloads: true } as never} />
    </AppAbout>,
  )
  const open = await screen.findByRole('button', { name: 'About this app' })
  await waitFor(() => expect(open.getAttribute('aria-expanded')).toBe('true'))
  expect(screen.getByText('Needs attention').closest('p')?.textContent).toContain('Offline use')
  fireEvent.click(open)
  expect(open.getAttribute('aria-expanded')).toBe('false')
  expect(screen.getByText('Needs attention')).toBeTruthy()
})

test('a release this client cannot run and an offline store from a newer version need attention too', async () => {
  await activate(7, 'Pat')
  const unsupported = { id: 1, name: 'Expenses', live: { number: 3, definition_version: 99, requires: [] } } as never
  const first = render(
    <AppAbout>
      <OfflinePanel workspace={1} space={2} app={unsupported} spaceInfo={{ offline_downloads: true } as never} />
    </AppAbout>,
  )
  await waitFor(() => expect(screen.getByText('Needs attention')).toBeTruthy())
  expect(screen.getByRole('button', { name: 'About this app' }).getAttribute('aria-expanded')).toBe('true')
  first.unmount()
  await new Promise<void>((resolve, reject) => {
    const open = indexedDB.open('taskto-offline-9', 99)
    open.onupgradeneeded = () => open.result.createObjectStore('future')
    open.onsuccess = () => {
      open.result.close()
      resolve()
    }
    open.onerror = () => reject(open.error)
  })
  await activate(9, 'Future')
  const app = { id: 1, name: 'Expenses', live: { number: 3, definition_version: 1, requires: [] } } as never
  render(
    <AppAbout>
      <OfflinePanel workspace={1} space={2} app={app} spaceInfo={{ offline_downloads: true } as never} />
    </AppAbout>,
  )
  await waitFor(() => expect(screen.getByText('Needs attention')).toBeTruthy())
  expect(screen.getByText(/written by a newer version of taskto\.ai/)).toBeTruthy()
})

test('a release this client cannot run is not downloadable, and says to update', async () => {
  await activate(7, 'Pat')
  const app = { id: 1, name: 'Expenses', live: { number: 3, definition_version: 99, requires: [] } } as never
  render(<OfflinePanel workspace={1} space={2} app={app} spaceInfo={{ offline_downloads: true } as never} />)
  const panel = await screen.findByRole('region', { name: 'Offline use' })
  const button = within(panel).getByRole('button', { name: 'Download Expenses for offline use' })
  expect((button as HTMLButtonElement).disabled).toBe(true)
  expect(panel.textContent).toMatch(/doesn’t have yet/)
})

test('storage and persistence are said before a download only when the device is nearly full', async () => {
  await activate(7, 'Pat')
  stubStorage({
    persist: async () => false,
    estimate: async () => ({ usage: 95, quota: 100 }),
    persisted: async () => false,
  })
  const app = { id: 1, name: 'Expenses', live: { number: 3, definition_version: 1, requires: [] } } as never
  render(<OfflinePanel workspace={1} space={2} app={app} spaceInfo={{ offline_downloads: true } as never} />)
  const panel = await screen.findByRole('region', { name: 'Offline use' })
  await waitFor(() => expect(panel.textContent).toMatch(/Storage on this device: about .* used of/))
  expect(panel.textContent).toMatch(/may clear downloaded data/)
})

test('offline data written by a newer version, and a browser with no offline storage, are said', async () => {
  await new Promise<void>((resolve, reject) => {
    const open = indexedDB.open('taskto-offline-9', 99)
    open.onupgradeneeded = () => open.result.createObjectStore('future')
    open.onsuccess = () => {
      open.result.close()
      resolve()
    }
    open.onerror = () => reject(open.error)
  })
  await activate(9, 'Future')
  const app = { id: 1, name: 'Expenses', live: { number: 3, definition_version: 1, requires: [] } } as never
  render(<OfflinePanel workspace={1} space={2} app={app} spaceInfo={{ offline_downloads: true } as never} />)
  const panel = await screen.findByRole('region', { name: 'Offline use' })
  expect(panel.textContent).toMatch(/written by a newer version of taskto\.ai/)
  expect(within(panel).queryByRole('button', { name: /Download/ })).toBeNull()
})

test('an admin who turned downloads off: the panel offers none, and the server’s refusal is shown', async () => {
  await activate(7, 'Pat')
  const app = { id: 1, name: 'Expenses', live: { number: 3, definition_version: 1, requires: [] } } as never
  const { unmount } = render(
    <OfflinePanel workspace={1} space={2} app={app} spaceInfo={{ offline_downloads: false } as never} />,
  )
  const panel = await screen.findByRole('region', { name: 'Offline use' })
  expect(within(panel).getByText(/turned off offline downloads for this space/)).toBeTruthy()
  expect(within(panel).queryByRole('button', { name: /Download/ })).toBeNull()
  unmount()
  fakeFetch({ [`GET ${base}/offline`]: { status: 403, body: { error: 'off', code: 'offline_downloads_disabled' } } })
  render(<OfflinePanel workspace={1} space={2} app={app} spaceInfo={{ offline_downloads: true } as never} />)
  fireEvent.click(await screen.findByRole('button', { name: 'Download Expenses for offline use' }))
  expect((await screen.findByRole('alert')).textContent).toMatch(/turned off offline downloads/)
  expect(await runtimeState().runtime?.store.listDownloads()).toEqual([])
})

test('a quota failure while downloading is said, and no copy is kept as if it were', async () => {
  await activate(7, 'Pat')
  const runtime = runtimeState().runtime
  if (!runtime) throw new Error('no runtime')
  const put = IDBObjectStore.prototype.put
  vi.spyOn(IDBObjectStore.prototype, 'put').mockImplementation(function (this: IDBObjectStore, ...args) {
    if (this.name === 'downloads') throw new DOMException('full', 'QuotaExceededError')
    return put.apply(this, args as Parameters<typeof put>)
  })
  fakeFetch({ [`GET ${base}/offline`]: { body: offlineApp() } })
  const app = { id: 1, name: 'Expenses', live: { number: 3, definition_version: 1, requires: [] } } as never
  render(<OfflinePanel workspace={1} space={2} app={app} spaceInfo={{ offline_downloads: true } as never} />)
  fireEvent.click(await screen.findByRole('button', { name: 'Download Expenses for offline use' }))
  expect((await screen.findByRole('alert')).textContent).toMatch(/NOT saved/)
  expect(screen.queryByText(/^Ready offline/)).toBeNull()
  expect(await runtime.store.listDownloads()).toEqual([])
})

test('staged photos are shown from memory and forgotten when removed', () => {
  const photos = localPhotos()
  const id = photos.stage(blob('x'))
  expect(id).toMatch(/^[0-9a-f]{32}$/)
  expect(photos.take(id)).toBeDefined()
  photos.forget(id)
  expect(photos.take(id)).toBeUndefined()
  expect(photos.url(id)).toBeUndefined()
})

const EXPECTED = 'x-taskto-expected-user'
const wrongAccount = { status: 409, body: { error: 'another account', code: 'session_account_changed' } }

test('a queue is sent only as its owner: every request names the account, and another one pauses it', async () => {
  const store = await openStore(7)
  await queue(store, { description: 'Alice’s', amount: '1' })
  let who: number | null = 8
  const calls = fakeFetch({ [`POST ${base}/actions`]: { body: [] } })
  const engine = engineOf(store, clock(), { signedIn: () => who })
  await engine.run()
  expect(calls).toHaveLength(0)
  expect(engine.status().paused).toBe('account')
  expect((await store.listItems())[0]).toMatchObject({ state: 'queued', attempts: 0 })
  who = 7
  engine.resume()
  await waitFor(async () => expect((await store.listItems())[0].state).toBe('synced'))
  expect(calls[0].headers[EXPECTED]).toBe('7')
})

test('the server refusing the session as another account pauses sending, and is never the item’s failure', async () => {
  const store = await openStore(7)
  await queue(store, { description: 'Alice’s', amount: '1' })
  const calls = fakeFetch({ [`POST ${base}/actions`]: wrongAccount })
  const engine = engineOf(store)
  await engine.run()
  expect(calls).toHaveLength(1)
  expect(calls[0].headers[EXPECTED]).toBe('7')
  expect(engine.status().paused).toBe('account')
  const [item] = await store.listItems()
  expect(item).toMatchObject({ state: 'queued', attempts: 0 })
  expect(item.error).toBeUndefined()
  const photoDef = { ...definition, collection: { fields: [{ name: 'photos', type: 'attachment' } as never] } }
  const second = await openStore(8)
  const d = download(8, { definition: photoDef })
  await second.putDownload(d)
  const transport = offlineTransport(idle(second), d)
  await transport.act(press('add_expense', { photos: [transport.photos.stage(blob('x', 'image/png'))] }))
  const upload = vi.fn(async () => {
    throw new ApiError(409, 'another account', { code: 'session_account_changed' })
  })
  const photos = engineOf(second, clock(), { upload })
  await photos.run()
  expect(photos.status().paused).toBe('account')
  const [queued] = await second.listItems()
  expect(queued).toMatchObject({ state: 'queued', attempts: 0 })
  expect(queued.attention).toBeUndefined()
})

test('an upload carries the account it is for on every request', async () => {
  const calls = fakeFetch({
    [`POST ${base}/uploads`]: {
      status: 201,
      body: { id: 'u'.repeat(32), status: 'uploading', received: 0, size: 1, chunk_size: 10 },
    },
    [`PUT ${base}/uploads/${'u'.repeat(32)}?offset=0`]: {
      body: { id: 'u'.repeat(32), status: 'uploading', received: 1, size: 1 },
    },
    [`POST ${base}/uploads/${'u'.repeat(32)}/finalize`]: {
      body: { id: 'u'.repeat(32), status: 'ready', received: 1, size: 1 },
    },
  })
  await uploadPhoto(base, 'photos', blob('x', 'image/png'), { headers: forAccount(7) })
  expect(calls).toHaveLength(3)
  for (const c of calls) expect(c.headers[EXPECTED]).toBe('7')
})

test('a database that can’t be opened never shows the last account’s: the marker moves first, and the error is said', async () => {
  await activate(1, 'Alice')
  const alice = runtimeState().runtime
  if (!alice) throw new Error('no runtime')
  await queue(alice.store, { description: 'Alice’s secret', amount: '1' }, download(1))
  await deactivate({ purge: false })
  await new Promise<void>((resolve, reject) => {
    const open = indexedDB.open('taskto-offline-2', 99)
    open.onupgradeneeded = () => open.result.createObjectStore('future')
    open.onsuccess = () => {
      open.result.close()
      resolve()
    }
    open.onerror = () => reject(open.error)
  })
  window.localStorage.setItem('taskto:offline-users', '[1,2]')
  expect(await activate(2, 'Bob')).toMatchObject({ runtime: null, problem: 'schema' })
  expect(lastUser()).toEqual({ id: 2, name: 'Bob' })
  const before = lastUser()
  if (!before) throw new Error('no marker')
  expect(await activate(before.id)).toMatchObject({ runtime: null, problem: 'schema' })
  expect(runtimeState().runtime).toBeNull()
})

test('another account signing in: the last one’s downloads, synced records and photos go at once, unsent ones wait for a choice', async () => {
  await activate(1, 'Alice')
  const alice = runtimeState().runtime
  if (!alice) throw new Error('no runtime')
  alice.engine.pause('manual')
  await alice.store.putDownload(download(1))
  await queue(alice.store, { description: 'Sent already', amount: '1' }, download(1))
  await queue(alice.store, { description: 'Not sent', amount: '2' }, download(1))
  const [sent] = await alice.store.listItems()
  await alice.store.updateItem(sent.id, (i) => ({ ...i, state: 'synced' }))
  const state = await activate(2, 'Bob')
  expect(state.foreign).toMatchObject({ users: [1], count: 1 })
  expect(state.runtime?.user).toBe(2)
  expect(await state.runtime?.store.listItems()).toEqual([])
  const sealed = await OfflineStore.open(1)
  expect(await sealed.listDownloads()).toEqual([])
  expect((await sealed.listItems()).map((i) => i.action.context.description)).toEqual(['Not sent'])
  sealed.close()
  await discardForeign()
  expect(runtimeState().foreign).toBeNull()
  expect((await indexedDB.databases()).map((x) => x.name)).not.toContain('taskto-offline-1')
  await activate(3, 'Carol')
  expect(runtimeState().foreign).toBeNull()
  expect((await indexedDB.databases()).map((x) => x.name)).not.toContain('taskto-offline-2')
})

test('signing out deletes the account’s database even when it was never opened here', async () => {
  const store = await openStore(7)
  await queue(store, { description: 'x', amount: '1' })
  store.close()
  window.localStorage.setItem('taskto:offline-users', '[7]')
  rememberUser({ id: 7, name: 'Pat' })
  expect(runtimeState().runtime).toBeNull()
  expect(await deactivate({ purge: true, user: 7 })).toHaveLength(1)
  expect((await indexedDB.databases()).map((x) => x.name)).toContain('taskto-offline-7')
  const shown = await unsentOf(7)
  expect(await deactivate({ purge: true, user: 7, approved: approvalOf(shown.items) })).toEqual([])
  expect((await indexedDB.databases()).map((x) => x.name)).not.toContain('taskto-offline-7')
  expect(lastUser()).toBeNull()
})

test('a deleted account’s late answer removes that account’s database only: the one now signed in here, and its queue, stay', async () => {
  await activate(1, 'Alice')
  const alice = runtimeState().runtime
  if (!alice) throw new Error('no runtime')
  alice.engine.pause('manual')
  await queue(alice.store, { description: 'Alice unsent', amount: '1' }, download(1))
  await activate(2, 'Bob')
  const bob = runtimeState().runtime
  if (!bob) throw new Error('no runtime')
  bob.engine.pause('manual')
  await queue(bob.store, { description: 'Bob unsent', amount: '2' }, download(2))

  await forgetAccount(1)

  const names = (await indexedDB.databases()).map((x) => x.name)
  expect(names).not.toContain('taskto-offline-1')
  expect(names).toContain('taskto-offline-2')
  expect(runtimeState().runtime?.user).toBe(2)
  expect((await bob.store.listItems()).map((i) => i.action.context.description)).toEqual(['Bob unsent'])
  expect((await unsentOf(2)).count).toBe(1)
  expect(lastUser()?.id).toBe(2)
  expect(JSON.parse(window.localStorage.getItem('taskto:offline-users') ?? '[]')).toEqual([2])
})

test('a deleted account’s answer in a tab with no runtime leaves another account’s database alone', async () => {
  const mine = await openStore(1)
  await queue(mine, { description: 'Alice unsent', amount: '1' })
  mine.close()
  const theirs = await openStore(2)
  await queue(theirs, { description: 'Bob unsent', amount: '2' })
  theirs.close()
  window.localStorage.setItem('taskto:offline-users', '[1,2]')
  rememberUser({ id: 2, name: 'Bob' })

  await forgetAccount(1)

  const names = (await indexedDB.databases()).map((x) => x.name)
  expect(names).not.toContain('taskto-offline-1')
  expect(names).toContain('taskto-offline-2')
  expect((await unsentOf(2)).count).toBe(1)
  expect(lastUser()?.id).toBe(2)
})

const narrowed = { id: 1, name: 'Expenses', access: { read_records: 'own' } }

test('revalidating a copy of all the records, when the person now reads only their own, downloads it again', async () => {
  const store = await openStore()
  await store.putDownload(download(7, { scopeOf: 'all', records: 5, total: 5 }))
  fakeFetch({
    'GET /api/workspaces/1/spaces/2': { body: { id: 2, offline_downloads: true } },
    [`GET ${base}`]: { body: narrowed },
    [`GET ${base}/offline`]: { body: offlineApp({ scope: 'own', records: 1, total: 1 }) },
  })
  expect(await revalidate(store)).toEqual([])
  expect(await store.getDownload(scope)).toMatchObject({ scopeOf: 'own', records: 1 })
  await store.putDownload(download(7, { scopeOf: 'all', records: 5, total: 5 }))
  fakeFetch({
    'GET /api/workspaces/1/spaces/2': { body: { id: 2, offline_downloads: true } },
    [`GET ${base}`]: { body: narrowed },
    [`GET ${base}/offline`]: { status: 503, body: { error: 'busy' } },
  })
  expect((await revalidate(store)).map((d) => d.key)).toEqual([scopeKey(scope)])
  expect(await store.listDownloads()).toEqual([])
})

test('the same person back online after an offline start: downloads an admin turned off are removed', async () => {
  await activate(7, 'Pat')
  const runtime = runtimeState().runtime
  if (!runtime) throw new Error('no runtime')
  await runtime.store.putDownload(download(7))
  vi.stubGlobal(
    'fetch',
    vi.fn(async () => Promise.reject(new TypeError('offline'))),
  )
  await revalidate(runtime.store)
  expect(await runtime.store.listDownloads()).toHaveLength(1)
  fakeFetch({ 'GET /api/workspaces/1/spaces/2': { body: { id: 2, offline_downloads: false } } })
  await activate(7, 'Pat')
  await waitFor(async () => expect(await runtime.store.listDownloads()).toEqual([]))
})

test('an item added while a pass runs is sent by it, not left queued', async () => {
  const store = await openStore()
  await queue(store, { description: 'First', amount: '1' })
  let added = false
  const engine = engineOf(store)
  fakeFetch({
    [`POST ${base}/actions`]: async () => {
      if (!added) {
        added = true
        await queue(store, { description: 'Second', amount: '2' })
        void engine.run()
      }
      return { body: [] }
    },
  })
  await engine.run()
  expect((await store.listItems()).map((i) => i.state)).toEqual(['synced', 'synced'])
})

test('a tab that finds another one sending looks again soon, and sends its item once the lock is free', async () => {
  const store = await openStore()
  await queue(store, { description: 'Personal', amount: '1' })
  const calls = fakeFetch({ [`POST ${base}/actions`]: { body: [] } })
  let held = true
  Object.defineProperty(navigator, 'locks', {
    configurable: true,
    value: { request: async (_n: string, _o: unknown, cb: (lock: unknown) => Promise<void>) => cb(held ? null : {}) },
  })
  const timers: { fn: () => void; ms: number }[] = []
  const c = clock()
  const engine = new SyncEngine(store, {
    now: c.now,
    setTimer: (fn, ms) => timers.push({ fn, ms }),
    clearTimer: () => {},
  })
  try {
    await engine.run()
    expect(calls).toHaveLength(0)
    expect(timers.map((t) => t.ms)).toEqual([LOCK_RETRY_MS])
    held = false
    timers[0].fn()
    await waitFor(async () => expect((await store.listItems())[0].state).toBe('synced'))
    expect(calls).toHaveLength(1)
  } finally {
    Reflect.deleteProperty(navigator, 'locks')
  }
})

test('two tabs without Web Locks send a record with a photo once: it stays synced, never needs attention', async () => {
  const a = await openStore()
  const d = download(7, {
    definition: { ...definition, collection: { fields: [{ name: 'photos', type: 'attachment' } as never] } },
  })
  await a.putDownload(d)
  const transport = offlineTransport(idle(a), d)
  await transport.act(press('add_expense', { photos: [transport.photos.stage(blob('x', 'image/png'))] }))
  const b = await openStore()
  const seen = new Map<string, string>()
  let posts = 0
  fakeFetch({
    [`POST ${base}/actions`]: (call) => {
      posts++
      const body = call.body as { operation: string; context: unknown }
      const first = seen.get(body.operation)
      seen.set(body.operation, first ?? JSON.stringify(body.context))
      return first && first !== JSON.stringify(body.context)
        ? { status: 409, body: { error: 'reused', code: 'app_operation_reused' } }
        : { body: [] }
    },
  })
  let uploads = 0
  const upload = vi.fn(async (_base: string, _field: string, file: Blob) => {
    const n = ++uploads
    await new Promise((resolve) => setTimeout(resolve, 20))
    return {
      id: String(n).padStart(32, '0'),
      field: 'photos',
      status: 'ready' as const,
      size: file.size,
      received: file.size,
      attached: false,
    }
  })
  await Promise.all([engineOf(a, clock(), { upload }).run(), engineOf(b, clock(), { upload }).run()])
  const [item] = await a.listItems()
  expect(item).toMatchObject({ state: 'synced' })
  expect(item.attention).toBeUndefined()
  expect(uploads).toBe(1)
  expect(posts).toBe(1)
})

test('a download that holds a record the device sent is not counted twice, and drops the device’s synced entry', async () => {
  const store = await openStore()
  const d = download(7)
  await store.putDownload(d)
  await queue(store, { description: 'Taxi', amount: '8' }, d)
  await queue(store, { description: 'Bus', amount: '2' }, d)
  const [taxi, bus] = await store.listItems()
  await store.updateItem(taxi.id, (i) => ({ ...i, state: 'synced' }))
  const rows = (dl: Download) => itemsOf(dl, [taxi, bus]).length
  expect(rows(d)).toBe(1 + 2)
  const withTaxi = download(7, { operations: { [taxi.operation]: 41 } })
  expect(rows(withTaxi)).toBe(1 + 1)
  fakeFetch({
    [`GET ${base}/offline`]: { body: { ...offlineApp(), operations: { [taxi.operation]: 41 } } },
  })
  await downloadApp(store, scope)
  expect((await store.listItems()).map((i) => i.id)).toEqual([bus.id])
})

const LAST_KEY = 'taskto:offline-last'

function breakMarker(removeToo: boolean) {
  const set = Storage.prototype.setItem
  const remove = Storage.prototype.removeItem
  vi.spyOn(Storage.prototype, 'setItem').mockImplementation(function (this: Storage, key: string, value: string) {
    if (key === LAST_KEY) throw new DOMException('full', 'QuotaExceededError')
    return set.call(this, key, value)
  })
  if (removeToo) {
    vi.spyOn(Storage.prototype, 'removeItem').mockImplementation(function (this: Storage, key: string) {
      if (key === LAST_KEY) throw new DOMException('blocked', 'SecurityError')
      return remove.call(this, key)
    })
  }
}

test('a download and the checks of its copies are made for the database’s owner, and refused for another session', async () => {
  const store = await openStore(7)
  await store.putDownload(download(7, { scopeOf: 'all' }))
  const calls = fakeFetch({
    [`GET ${base}/offline`]: { body: offlineApp() },
    'GET /api/workspaces/1/spaces/2': { body: { id: 2, offline_downloads: true } },
    [`GET ${base}`]: { body: { id: 1, name: 'Expenses', access: { read_records: 'all' } } },
  })
  await downloadApp(store, scope)
  await revalidate(store)
  expect(calls.map((c) => c.path)).toEqual([`${base}/offline`, '/api/workspaces/1/spaces/2', base])
  for (const c of calls) expect(c.headers[EXPECTED]).toBe('7')
  const refused = fakeFetch({
    'GET /api/workspaces/1/spaces/2': wrongAccount,
    [`GET ${base}/offline`]: wrongAccount,
  })
  expect(await revalidate(store)).toEqual([])
  expect((await store.listDownloads()).map((d) => d.key)).toEqual([scopeKey(scope)])
  await expect(downloadApp(store, scope)).rejects.toMatchObject({ code: 'session_account_changed' })
  expect(refused.length).toBeGreaterThan(0)
})

test('a response is never written into a database whose owner is no longer the account signed in here', async () => {
  const store = await openStore(7)
  fakeFetch({ [`GET ${base}/offline`]: { body: offlineApp() } })
  rememberUser({ id: 8, name: 'Bob' })
  await expect(downloadApp(store, scope)).rejects.toBeInstanceOf(AccountChanged)
  expect(await store.listDownloads()).toEqual([])
  window.localStorage.removeItem(LAST_KEY)
  await expect(downloadApp(store, scope)).rejects.toBeInstanceOf(AccountChanged)
  expect(await store.listDownloads()).toEqual([])
})

test('a transient storage error while another account signs in never deletes unsent work: it stays, sealed', async () => {
  await activate(1, 'Alice')
  const alice = runtimeState().runtime
  if (!alice) throw new Error('no runtime')
  await queue(alice.store, { description: 'Alice’s unsent', amount: '1' }, download(1))
  await deactivate({ purge: false })
  const open = indexedDB.open.bind(indexedDB)
  vi.spyOn(indexedDB, 'open').mockImplementation((name: string, version?: number) => {
    if (name === 'taskto-offline-1') throw new DOMException('try again', 'UnknownError')
    return open(name, version)
  })
  const state = await activate(2, 'Bob')
  vi.restoreAllMocks()
  expect(state.runtime?.user).toBe(2)
  expect(JSON.parse(window.localStorage.getItem('taskto:offline-users') ?? '[]')).toContain(1)
  const sealed = await OfflineStore.open(1)
  expect((await sealed.listItems()).map((i) => i.action.context.description)).toEqual(['Alice’s unsent'])
  sealed.close()
  expect(await state.runtime?.store.listItems()).toEqual([])
})

test('a marker that can’t be written is cleared, so an offline start never opens the last account’s', async () => {
  await activate(1, 'Alice')
  expect(lastUser()).toEqual({ id: 1, name: 'Alice' })
  breakMarker(false)
  await activate(2, 'Bob')
  expect(lastUser()).toBeNull()
  expect(window.localStorage.getItem(LAST_KEY)).toBeNull()
})

test('a marker that can’t be written or cleared turns offline starts off: no database is opened from it', async () => {
  await activate(1, 'Alice')
  await deactivate({ purge: false })
  breakMarker(true)
  await activate(2, 'Bob')
  expect(window.localStorage.getItem(LAST_KEY)).toContain('Alice')
  expect(lastUser()).toBeNull()
  await deactivate({ purge: false })
  expect(await activate(1)).toMatchObject({ runtime: null, problem: 'unavailable' })
  expect(runtimeState().runtime).toBeNull()
})

test('a tab told that another account is signed in lets go of the offline view and says only that', async () => {
  await activate(7, 'Pat')
  const runtime = runtimeState().runtime
  if (!runtime) throw new Error('no runtime')
  await queue(runtime.store, { description: 'Pat’s secret', amount: '1' }, download(7))
  window.localStorage.setItem(LAST_KEY, JSON.stringify({ id: 8, name: 'Bob' }))
  window.dispatchEvent(new StorageEvent('storage', { key: LAST_KEY, newValue: localStorage.getItem(LAST_KEY) }))
  expect(runtimeState()).toMatchObject({ runtime: null, problem: 'account' })
  await waitFor(() => expect(runtime.store.listItems()).rejects.toThrow())
  await activate(7, 'Pat')
  expect(runtimeState().runtime?.user).toBe(7)
  window.localStorage.removeItem(LAST_KEY)
  window.dispatchEvent(new StorageEvent('storage', { key: LAST_KEY, newValue: localStorage.getItem(LAST_KEY) }))
  expect(runtimeState()).toMatchObject({ runtime: null, problem: 'account' })
  await activate(7, 'Pat')
  window.dispatchEvent(new StorageEvent('storage', { key: LAST_KEY, newValue: localStorage.getItem(LAST_KEY) }))
  expect(runtimeState().runtime?.user).toBe(7)
})

test('a request refused as another account’s retires the tab that made it, not one that has moved on', async () => {
  await activate(7, 'Pat')
  const runtime = runtimeState().runtime
  if (!runtime) throw new Error('no runtime')
  fakeFetch({ [`GET ${base}`]: wrongAccount })
  await expect(import('../api').then((m) => m.api(base, { headers: forAccount(9) }))).rejects.toMatchObject({
    status: 409,
  })
  expect(runtimeState().runtime?.user).toBe(7)
  await expect(import('../api').then((m) => m.api(base, { headers: forAccount(7) }))).rejects.toMatchObject({
    status: 409,
  })
  expect(runtimeState()).toMatchObject({ runtime: null, problem: 'account' })
})

test('coming back online asks about the copies before the queue is sent', async () => {
  const store = await openStore()
  const order: string[] = []
  let answer: () => void = () => {}
  const calls = fakeFetch({
    [`POST ${base}/actions`]: () => {
      order.push('send')
      return { body: [] }
    },
  })
  const engine = engineOf(store, clock(), {
    revalidate: () =>
      new Promise<void>((resolve) => {
        order.push('revalidate')
        answer = resolve
      }),
  })
  const stop = engine.start()
  try {
    await queue(store, { description: 'Made offline', amount: '1' })
    window.dispatchEvent(new Event('online'))
    await waitFor(() => expect(order).toEqual(['revalidate']))
    expect(calls).toHaveLength(0)
    answer()
    await waitFor(async () => expect((await store.listItems())[0].state).toBe('synced'))
    expect(order).toEqual(['revalidate', 'send'])
  } finally {
    stop()
  }
})

test('an item that has run out of tries does not hold back the next, and the earliest retry is scheduled', async () => {
  const store = await openStore()
  await queue(store, { description: 'First', amount: '1' })
  await queue(store, { description: 'Second', amount: '2' })
  await queue(store, { description: 'Third', amount: '3' })
  const [first] = await store.listItems()
  await store.updateItem(first.id, (i) => ({ ...i, attempts: MAX_ATTEMPTS - 1 }))
  const calls = fakeFetch({
    [`POST ${base}/actions`]: { status: 503, body: { error: 'busy' } },
  })
  const timers: { fn: () => void; ms: number }[] = []
  const c = clock()
  const engine = new SyncEngine(store, {
    now: c.now,
    setTimer: (fn, ms) => timers.push({ fn, ms }),
    clearTimer: () => {},
    random: () => 0.5,
  })
  await engine.run()
  const [one, two, three] = await store.listItems()
  expect(one).toMatchObject({ state: 'attention', attention: 'gave_up' })
  expect(two).toMatchObject({ state: 'queued', attempts: 1 })
  expect(three).toMatchObject({ state: 'queued', attempts: 0 })
  expect(calls.map((x) => (x.body as { context: { description: string } }).context.description)).toEqual([
    'First',
    'Second',
  ])
  expect(timers.map((t) => t.ms)).toEqual([backoff(1, () => 0.5)])
})

async function photoItem(store: OfflineStore) {
  const d = download(store.user, {
    definition: { ...definition, collection: { fields: [{ name: 'photos', type: 'attachment' } as never] } },
  })
  await store.putDownload(d)
  const transport = offlineTransport(idle(store), d)
  await transport.act(press('add_expense', { photos: [transport.photos.stage(blob('x', 'image/png'))] }))
  return (await store.listItems())[0]
}

test('without Web Locks, a stalled upload keeps its claim, so no other tab starts it again; a lost claim aborts it', async () => {
  const a = await openStore()
  const item = await photoItem(a)
  const b = await openStore()
  const c = clock()
  let beat: (() => void) | undefined
  let signal: AbortSignal | undefined
  const stalled = vi.fn(
    (_base: string, _field: string, _file: Blob, opts?: { signal?: AbortSignal }) =>
      new Promise<never>((_resolve, reject) => {
        signal = opts?.signal
        opts?.signal?.addEventListener('abort', () => reject(new UploadCancelled()))
      }),
  )
  const first = engineOf(a, c, {
    upload: stalled as never,
    heartbeat: (fn) => {
      beat = fn
      return () => {
        beat = undefined
      }
    },
  })
  const running = first.run()
  await waitFor(() => expect(stalled).toHaveBeenCalledTimes(1))
  for (let i = 0; i < 4; i++) {
    c.advance(LEASE_MS / 3)
    beat?.()
    await waitFor(async () => expect((await a.getItem(item.id))?.lease?.until).toBe(c.now() + LEASE_MS))
  }
  const other = vi.fn()
  await engineOf(b, c, { upload: other as never }).run()
  expect(other).not.toHaveBeenCalled()
  expect((await b.getItem(item.id))?.state).toBe('syncing')
  await b.updateItem(item.id, (i) => ({ ...i, lease: { owner: 'another-tab', until: c.now() + LEASE_MS } }))
  beat?.()
  await running
  expect(signal?.aborted).toBe(true)
  expect(await b.getItem(item.id)).toMatchObject({ state: 'syncing', attempts: 0, lease: { owner: 'another-tab' } })
})

test('an engine stopped in the middle of a send aborts it and lets the item go, not counting a try', async () => {
  const store = await openStore()
  const item = await photoItem(store)
  let signal: AbortSignal | undefined
  const stalled = vi.fn(
    (_base: string, _field: string, _file: Blob, opts?: { signal?: AbortSignal }) =>
      new Promise<never>((_resolve, reject) => {
        signal = opts?.signal
        opts?.signal?.addEventListener('abort', () => reject(new UploadCancelled()))
      }),
  )
  const engine = engineOf(store, clock(), { upload: stalled as never, heartbeat: () => () => {} })
  const stop = engine.start()
  await waitFor(() => expect(stalled).toHaveBeenCalledTimes(1))
  expect((await store.getItem(item.id))?.state).toBe('syncing')
  stop()
  await engine.idle()
  expect(signal?.aborted).toBe(true)
  expect(await store.getItem(item.id)).toMatchObject({ state: 'queued', attempts: 0, lease: undefined })
})

test('a tab hears over the broadcast channel too that another account signed in', async () => {
  const channels: { listeners: ((e: MessageEvent) => void)[]; posted: unknown[] }[] = []
  class FakeChannel {
    listeners: ((e: MessageEvent) => void)[] = []
    posted: unknown[] = []
    constructor() {
      channels.push(this)
    }
    addEventListener(_type: string, fn: (e: MessageEvent) => void) {
      this.listeners.push(fn)
    }
    postMessage(m: unknown) {
      this.posted.push(m)
    }
  }
  vi.stubGlobal('BroadcastChannel', FakeChannel)
  await activate(7, 'Pat')
  const runtime = runtimeState().runtime
  if (!runtime) throw new Error('no runtime')
  expect(channels[0].posted).toContainEqual({ user: 7 })
  for (const fn of channels[0].listeners) fn(new MessageEvent('message', { data: { user: 7 } }))
  expect(runtimeState().runtime?.user).toBe(7)
  for (const fn of channels[0].listeners) fn(new MessageEvent('message', { data: { user: 8 } }))
  expect(runtimeState()).toMatchObject({ runtime: null, problem: 'account' })
})

function gate() {
  let open: () => void = () => {}
  const opened = new Promise<void>((resolve) => {
    open = resolve
  })
  return { opened, open }
}

test('an account that signs in while another one’s database is still opening is never shown it', async () => {
  const calls = fakeFetch({})
  const held = gate()
  const original = OfflineStore.open.bind(OfflineStore)
  const opening = vi.spyOn(OfflineStore, 'open').mockImplementation(async (user: number) => {
    await held.opened
    return original(user)
  })
  const attempt = activate(7, 'Pat')
  await waitFor(() => expect(opening).toHaveBeenCalledWith(7, expect.anything()))
  window.localStorage.setItem(LAST_KEY, JSON.stringify({ id: 8, name: 'Bob' }))
  window.dispatchEvent(new StorageEvent('storage', { key: LAST_KEY, newValue: localStorage.getItem(LAST_KEY) }))
  held.open()
  expect(await attempt).toMatchObject({ runtime: null, problem: 'account' })
  expect(runtimeState().runtime).toBeNull()
  expect(calls).toHaveLength(0)
})

test('an account that signs in while the others’ databases are swept is left alone by that sweep', async () => {
  const bob = await OfflineStore.open(8)
  await bob.putDownload(download(8))
  bob.close()
  window.localStorage.setItem('taskto:offline-users', '[1,8]')
  const held = gate()
  const original = OfflineStore.open.bind(OfflineStore)
  vi.spyOn(OfflineStore, 'open').mockImplementation(async (user: number) => {
    if (user === 1) await held.opened
    return original(user)
  })
  const attempt = activate(7, 'Pat')
  await waitFor(() => expect(OfflineStore.open).toHaveBeenCalledWith(1, expect.anything()))
  window.localStorage.setItem(LAST_KEY, JSON.stringify({ id: 8, name: 'Bob' }))
  held.open()
  expect(await attempt).toMatchObject({ runtime: null, problem: 'account' })
  vi.restoreAllMocks()
  const kept = await OfflineStore.open(8)
  expect(await kept.listDownloads()).toHaveLength(1)
  kept.close()
})

async function freshPage() {
  vi.resetModules()
  return import('./runtime')
}

test('a marker that can’t be moved or cleared is refused by every page that opens after, not only this one', async () => {
  await activate(1, 'Alice')
  await deactivate({ purge: false })
  breakMarker(true)
  await activate(2, 'Bob')
  expect(window.localStorage.getItem(LAST_KEY)).toContain('Alice')
  vi.restoreAllMocks()
  const page = await freshPage()
  expect(page.lastUser()).toBeNull()
  expect(await page.activate(1)).toMatchObject({ runtime: null, problem: 'unavailable' })
  await page.deactivate({ purge: false })
  await page.activate(3, 'Carol')
  expect(page.lastUser()).toEqual({ id: 3, name: 'Carol' })
  expect(window.localStorage.getItem('taskto:offline-refused')).toBeNull()
})

test('…also where the refusal can only be kept in the small database of its own', async () => {
  await activate(1, 'Alice')
  await deactivate({ purge: false })
  breakMarker(true)
  const set = Storage.prototype.setItem
  vi.spyOn(Storage.prototype, 'setItem').mockImplementation(function (this: Storage, key: string, value: string) {
    if (key === LAST_KEY || key === 'taskto:offline-refused') throw new DOMException('full', 'QuotaExceededError')
    return set.call(this, key, value)
  })
  await activate(2, 'Bob')
  const { offlineRefused } = await import('./account')
  expect(await offlineRefused()).toBe(true)
  vi.restoreAllMocks()
  const page = await freshPage()
  expect(await page.activate(1)).toMatchObject({ runtime: null, problem: 'unavailable' })
})

test('what is unsent that the person was not shown is never deleted by signing out: it stays, and is the answer', async () => {
  await activate(7, 'Pat')
  const runtime = runtimeState().runtime
  if (!runtime) throw new Error('no runtime')
  runtime.engine.pause('manual')
  const asked = await unsentOf(7)
  expect(asked.count).toBe(0)
  const other = await OfflineStore.open(7)
  await queue(other, { description: 'Made just now', amount: '1' })
  other.close()
  const left = await deactivate({ purge: true, user: 7, approved: approvalOf(asked.items) })
  expect(left).toHaveLength(1)
  expect(runtimeState().runtime?.user).toBe(7)
  expect(await runtime.store.listItems()).toHaveLength(1)
  expect(await runtime.store.listDownloads()).toHaveLength(1)
})

test('a database found empty is marked as it is deleted: a stale tab can no longer commit a record to it', async () => {
  await activate(7, 'Pat')
  const runtime = runtimeState().runtime
  if (!runtime) throw new Error('no runtime')
  const stale = await OfflineStore.open(7)
  expect(await settle(7)).toEqual({ left: [], unreadable: false })
  const item: Omit<OutboxItem, 'seq' | 'version'> = {
    kind: 'insert',
    id: 'late',
    user: 7,
    scopeKey: scopeKey(scope),
    ...scope,
    base,
    release: 3,
    schema: 1,
    action: { ...press('add_expense', { description: 'Too late', amount: '1' }) },
    operation: 'op-late-0000001',
    record: { id: -9, revision: null },
    attachments: [],
    state: 'queued',
    attempts: 0,
    createdAt: '2026-11-02T10:00:00.000Z',
    updatedAt: '2026-11-02T10:00:00.000Z',
  }
  await expect(stale.enqueue(item, [])).rejects.toBeInstanceOf(NotSaved)
  stale.close()
  const again = await OfflineStore.open(7)
  expect(await again.listItems()).toEqual([])
  await expect(queue(again, { description: 'Fresh start', amount: '1' })).resolves.toBeDefined()
  again.close()
})

test('a pass waits for a revalidation in flight, whoever asked for it', async () => {
  const store = await openStore()
  await queue(store, { description: 'Made offline', amount: '1' })
  const calls = fakeFetch({ [`POST ${base}/actions`]: { body: [] } })
  const held = gate()
  const engine = engineOf(store, clock(), { revalidate: () => held.opened })
  const stop = engine.start()
  try {
    await waitFor(async () => expect((await store.listItems())[0].state).toBe('synced'))
    calls.length = 0
    await queue(store, { description: 'Second', amount: '2' })
    window.dispatchEvent(new Event('online'))
    const run = engine.run()
    await new Promise((resolve) => setTimeout(resolve, 20))
    expect(calls).toHaveLength(0)
    held.open()
    await run
    await waitFor(() => expect(calls).toHaveLength(1))
  } finally {
    stop()
  }
})

test('after a 403 the follow-up probe is aborted with the send, and a late answer changes nothing', async () => {
  const store = await openStore()
  await queue(store, { description: 'Refused', amount: '1' })
  await store.putDownload(download(7))
  const probe = gate()
  const signals: (AbortSignal | undefined)[] = []
  const request = vi.fn(async (path: string, init?: { signal?: AbortSignal }) => {
    signals.push(init?.signal)
    if (path.endsWith('/actions')) throw new ApiError(404, 'gone', { code: 'app_not_found' })
    await probe.opened
    throw new ApiError(404, 'gone', { code: 'app_not_found' })
  })
  const revoked = vi.fn()
  const engine = engineOf(store, clock(), { request: request as never, onRevoked: revoked })
  const stop = engine.start()
  await waitFor(() => expect(request).toHaveBeenCalledTimes(2))
  expect(signals[1]).toBeDefined()
  stop()
  expect(signals[1]?.aborted).toBe(true)
  probe.open()
  await engine.idle()
  await new Promise((resolve) => setTimeout(resolve, 20))
  expect(revoked).not.toHaveBeenCalled()
  expect(await store.listDownloads()).toHaveLength(1)
  expect(await store.listItems()).toMatchObject([{ state: 'queued', attempts: 0 }])
})

test('an answer that arrives after the engine stopped is not written: the record is sent again, not marked sent', async () => {
  const store = await openStore()
  await queue(store, { description: 'In flight', amount: '1' })
  const held = gate()
  const calls = fakeFetch({
    [`POST ${base}/actions`]: async () => {
      await held.opened
      return { body: [] }
    },
  })
  const engine = engineOf(store)
  const stop = engine.start()
  await waitFor(() => expect(calls).toHaveLength(1))
  stop()
  held.open()
  await engine.idle()
  await new Promise((resolve) => setTimeout(resolve, 20))
  expect(await store.listItems()).toMatchObject([{ state: 'queued', attempts: 0 }])
})

test('a body cut short by an abort is an AbortError, not an empty answer', async () => {
  const { api } = await import('../api')
  const controller = new AbortController()
  vi.stubGlobal(
    'fetch',
    vi.fn(async () => ({
      ok: true,
      status: 200,
      headers: new Headers(),
      json: async () => {
        controller.abort()
        throw new DOMException('aborted', 'AbortError')
      },
    })),
  )
  await expect(api('/api/x', { signal: controller.signal })).rejects.toMatchObject({ name: 'AbortError' })
  vi.stubGlobal(
    'fetch',
    vi.fn(async () => new Response('not json', { status: 200 })),
  )
  await expect(api('/api/x')).resolves.toBeNull()
})

test('a tab that finds another sending waits the retry delay, even when an item’s own wait is long over', async () => {
  const store = await openStore()
  await queue(store, { description: 'Waited', amount: '1' })
  const c = clock()
  await store.updateItem((await store.listItems())[0].id, (i) => ({ ...i, nextAttemptAt: c.now() - 10_000 }))
  Object.defineProperty(navigator, 'locks', {
    configurable: true,
    value: { request: async (_n: string, _o: unknown, cb: (lock: unknown) => Promise<void>) => cb(null) },
  })
  const timers: { fn: () => void; ms: number }[] = []
  const engine = new SyncEngine(store, {
    now: c.now,
    setTimer: (fn, ms) => timers.push({ fn, ms }),
    clearTimer: () => {},
  })
  try {
    await engine.run()
    expect(timers.map((t) => t.ms)).toEqual([LOCK_RETRY_MS])
  } finally {
    Reflect.deleteProperty(navigator, 'locks')
  }
})

test('a sign-out that becomes certain between two photos stops the send before the next photo goes up', async () => {
  const store = await openStore()
  const photoDefinition: OfflineApp['definition'] = {
    ...definition,
    collection: {
      fields: [{ name: 'description', type: 'string' }, { name: 'photos', type: 'attachment', max_files: 2 } as never],
    },
  }
  const d = download(7, { definition: photoDefinition })
  await store.putDownload(d)
  const transport = offlineTransport(idle(store), d)
  const photos = [transport.photos.stage(blob('one', 'image/png')), transport.photos.stage(blob('two', 'image/png'))]
  await transport.act(press('add_expense', { description: 'Receipts', photos }))
  const calls = fakeFetch({ [`POST ${base}/actions`]: { body: [] } })
  let uploads = 0
  const upload = vi.fn(async (_base: string, _field: string, file: Blob) => {
    uploads++
    recordSignOut(7, 's1', false, new Map())
    return {
      id: String(uploads).padStart(32, '0'),
      field: 'photos',
      status: 'ready' as const,
      size: file.size,
      received: file.size,
      attached: false,
    }
  })
  await engineOf(store, clock(), { upload }).run()
  expect(uploads).toBe(1)
  expect(calls.filter((c) => c.path === `${base}/actions`)).toHaveLength(0)
  settleSignOut(7)
})

test('only a running online sync flies, once for the queue', () => {
  const running = { online: true, paused: null, running: true }
  const { container, rerender } = render(<SyncNotice waiting={12} status={running} />)
  expect(container.querySelectorAll('.ui-spinner')).toHaveLength(1)
  for (const change of [{ running: false }, { online: false }, { paused: 'session' }, { paused: 'account' }] as const) {
    rerender(<SyncNotice waiting={12} status={{ ...running, ...change }} />)
    expect(container.querySelector('.ui-spinner')).toBeNull()
  }
})
