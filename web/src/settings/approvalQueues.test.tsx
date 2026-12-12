// @vitest-environment jsdom

import { cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { afterEach, expect, test, vi } from 'vitest'
import type { DataSourceApproval, Me, Workspace } from '../api'
import { type Call, fakeFetch } from '../test/fakes'
import { approval } from '../test/integrations'
import { SettingsPage } from './SettingsPage'

const me: Me = {
  user: { id: 1, email: 'owner@example.com', name: 'Owner' },
  workspaces: [],
  can_create_workspace: false,
  has_password: true,
  password_login: true,
  is_operator: false,
}
const admin: Workspace = { id: 1, name: 'Home', role: 'admin' }
const other: Workspace = { id: 2, name: 'Other', role: 'admin' }

const services = (id = 1) => `/api/workspaces/${id}/integration-approvals`
const sources = (id = 1) => `/api/workspaces/${id}/data-source-approvals`

const sourceApproval = (over: Partial<DataSourceApproval> = {}): DataSourceApproval => ({
  id: 4,
  app_id: 9,
  app_name: 'Storage',
  space_id: 12,
  space_name: 'Shop floor',
  space_kind: 'shared',
  slot: 'usage',
  kind: 'storage_usage',
  contract: { version: 1, kind: 'storage_usage', scope: 'viewer', read: ['used_mb'] },
  contract_hash: 'e'.repeat(64),
  status: 'requested',
  requested_by: { id: 2, name: 'Alice', agent: false },
  requested_at: '2026-11-24T10:00:00.000Z',
  decided_by: null,
  decided_at: null,
  ...over,
})

const serviceList = (
  status: string,
  items: ReturnType<typeof approval>[] = [],
  next: string | null = null,
  id = 1,
) => ({
  [`GET ${services(id)}?status=${status}`]: { body: { approvals: items, next_cursor: next } },
})
const sourceList = (status: string, items: DataSourceApproval[] = [], id = 1) => ({
  [`GET ${sources(id)}?status=${status}`]: { body: { approvals: items } },
})

const reads = (calls: Call[], path: string) => calls.filter((c) => c.method === 'GET' && c.path === path)

function deferred<T>() {
  let resolve!: (value: T) => void
  const promise = new Promise<T>((r) => {
    resolve = r
  })
  return { promise, resolve }
}

afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
})

const open = (workspace: Workspace = admin) =>
  render(<SettingsPage me={me} workspace={workspace} tab="integration-approvals" />)

const queueIs = (name: 'Outside services' | 'Data sources') =>
  (screen.getByRole('radio', { name }) as HTMLInputElement).checked

test('with requests in both queues the services queue stays selected and shows its first page', async () => {
  fakeFetch({
    ...serviceList('requested', [approval({ id: 6, app_name: 'Invoices' })]),
    ...sourceList('requested', [sourceApproval()]),
  })
  open()
  expect(await screen.findByRole('button', { name: 'Review the request of Invoices' })).toBeTruthy()
  expect(queueIs('Outside services')).toBe(true)
  expect(screen.queryByText('Storage')).toBeNull()
})

test('the sources queue opens by itself, with its own first page, when only it has waiting requests', async () => {
  fakeFetch({
    ...serviceList('requested'),
    ...sourceList('requested', [
      sourceApproval({ id: 5, app_name: 'Disk' }),
      sourceApproval({ id: 6, app_name: 'Cpu' }),
    ]),
  })
  open()
  const list = await screen.findByRole('list', { name: 'Requests' })
  expect(within(list).getAllByRole('listitem')).toHaveLength(2)
  expect(queueIs('Data sources')).toBe(true)
})

test('both queues empty leaves the services queue selected and empty', async () => {
  fakeFetch({ ...serviceList('requested'), ...sourceList('requested') })
  open()
  expect(await screen.findByText('No requests are waiting.')).toBeTruthy()
  expect(queueIs('Outside services')).toBe(true)
})

test('a queue the admin chose before the first reads came back is not switched away', async () => {
  const slow = deferred<{ body: unknown }>()
  fakeFetch({
    [`GET ${services()}?status=requested`]: () => slow.promise,
    ...sourceList('requested', [sourceApproval()]),
  })
  open()
  fireEvent.click(screen.getByRole('radio', { name: 'Data sources' }))
  fireEvent.click(screen.getByRole('radio', { name: 'Outside services' }))
  slow.resolve({ body: { approvals: [], next_cursor: null } })
  expect(await screen.findByText('No requests are waiting.')).toBeTruthy()
  expect(queueIs('Outside services')).toBe(true)
  expect(screen.queryByText('Storage')).toBeNull()
})

test('the first page keeps its cursor, and older pages chain on from the last one', async () => {
  const calls = fakeFetch({
    ...serviceList('requested', [approval({ id: 8, app_name: 'First' })], 'c/1'),
    [`GET ${services()}?status=requested&cursor=c%2F1`]: {
      body: { approvals: [approval({ id: 7, app_name: 'Second' })], next_cursor: 'c/2' },
    },
    [`GET ${services()}?status=requested&cursor=c%2F2`]: {
      body: { approvals: [approval({ id: 6, app_name: 'Third' })], next_cursor: null },
    },
    ...sourceList('requested'),
  })
  open()
  fireEvent.click(await screen.findByRole('button', { name: 'Show older requests' }))
  await screen.findByText('Second')
  fireEvent.click(screen.getByRole('button', { name: 'Show older requests' }))
  await screen.findByText('Third')
  const names = within(screen.getByRole('list', { name: 'Requests' }))
    .getAllByRole('listitem')
    .map((row) => row.textContent ?? '')
  expect(names[0]).toContain('First')
  expect(names[1]).toContain('Second')
  expect(names[2]).toContain('Third')
  expect(screen.queryByRole('button', { name: 'Show older requests' })).toBeNull()
  expect(calls.filter((c) => c.path.includes('cursor')).map((c) => c.path)).toEqual([
    `${services()}?status=requested&cursor=c%2F1`,
    `${services()}?status=requested&cursor=c%2F2`,
  ])
})

test('a decision on the services queue tells the sidebar and reads the first page again, replacing it', async () => {
  let decided = false
  const changed = vi.fn()
  window.addEventListener('taskto:approvals-changed', changed)
  const calls = fakeFetch({
    [`GET ${services()}?status=requested`]: () =>
      decided
        ? { body: { approvals: [approval({ id: 5, app_name: 'Receipts' })], next_cursor: null } }
        : { body: { approvals: [approval({ id: 4, app_name: 'Invoices' })], next_cursor: 'c/9' } },
    ...sourceList('requested'),
    'GET /api/workspaces/1/integrations': { body: { integrations: [] } },
    [`POST ${services()}/4/reject`]: () => {
      decided = true
      return { body: approval({ status: 'rejected' }) }
    },
  })
  open()
  fireEvent.click(await screen.findByRole('button', { name: 'Review the request of Invoices' }))
  const dialog = await screen.findByRole('dialog', { name: 'Request of Invoices' })
  fireEvent.click(within(dialog).getByRole('button', { name: 'Turn down' }))
  fireEvent.click(within(await screen.findByRole('alertdialog')).getByRole('button', { name: 'Turn down' }))
  expect(await screen.findByText('Turned down the request of Invoices.')).toBeTruthy()
  expect(await screen.findByText('Receipts')).toBeTruthy()
  expect(screen.queryByText('Invoices', { selector: '.ui-row-title, strong, span' })).toBeNull()
  expect(screen.queryByRole('button', { name: 'Show older requests' })).toBeNull()
  expect(changed).toHaveBeenCalledTimes(1)
  expect(calls.filter((c) => c.method === 'POST')).toHaveLength(1)
  window.removeEventListener('taskto:approvals-changed', changed)
})

test('a decision on the sources queue tells the sidebar and reads its list again', async () => {
  let decided = false
  const changed = vi.fn()
  window.addEventListener('taskto:approvals-changed', changed)
  fakeFetch({
    ...serviceList('requested'),
    [`GET ${sources()}?status=requested`]: () => ({ body: { approvals: decided ? [] : [sourceApproval()] } }),
    [`POST ${sources()}/4/approve`]: () => {
      decided = true
      return { body: sourceApproval() }
    },
  })
  open()
  fireEvent.click(await screen.findByRole('button', { name: 'Review the request of Storage' }))
  const dialog = await screen.findByRole('dialog', { name: 'Request of Storage' })
  fireEvent.click(within(dialog).getByRole('button', { name: 'Approve' }))
  expect(await screen.findByText('No requests are waiting.')).toBeTruthy()
  expect(changed).toHaveBeenCalledTimes(1)
  expect(queueIs('Data sources')).toBe(true)
  window.removeEventListener('taskto:approvals-changed', changed)
})

test('a services list that failed says why, is not read as empty, and is read again by switching the filter', async () => {
  let failing = true
  fakeFetch({
    [`GET ${services()}?status=requested`]: () =>
      failing
        ? { status: 500, body: { error: 'Services failed', code: 'internal' } }
        : { body: { approvals: [approval({ app_name: 'Invoices' })], next_cursor: null } },
    ...serviceList('approved'),
    ...sourceList('requested', [sourceApproval()]),
  })
  open()
  expect(await screen.findByRole('alert')).toBeTruthy()
  expect(screen.queryByText('No requests are waiting.')).toBeNull()
  expect(queueIs('Outside services')).toBe(true)
  failing = false
  fireEvent.click(screen.getByRole('radio', { name: 'Approved' }))
  await screen.findByText('Nothing is approved.')
  fireEvent.click(screen.getByRole('radio', { name: 'Waiting' }))
  expect(await screen.findByRole('button', { name: 'Review the request of Invoices' })).toBeTruthy()
  expect(screen.queryByRole('alert')).toBeNull()
})

test('a sources list that failed says why and is read again by switching the filter', async () => {
  let failing = true
  fakeFetch({
    ...serviceList('requested'),
    [`GET ${sources()}?status=requested`]: () =>
      failing
        ? { status: 500, body: { error: 'Sources failed', code: 'internal' } }
        : { body: { approvals: [sourceApproval()] } },
    ...sourceList('approved'),
  })
  open()
  fireEvent.click(await screen.findByRole('radio', { name: 'Data sources' }))
  expect(await screen.findByRole('alert')).toBeTruthy()
  expect(screen.queryByText('No requests are waiting.')).toBeNull()
  failing = false
  fireEvent.click(screen.getByRole('radio', { name: 'Approved' }))
  await screen.findByText('Nothing is approved.')
  fireEvent.click(screen.getByRole('radio', { name: 'Waiting' }))
  expect(await screen.findByRole('button', { name: 'Review the request of Storage' })).toBeTruthy()
  expect(screen.queryByRole('alert')).toBeNull()
})

test('a failed read of the services queue does not open the sources queue', async () => {
  fakeFetch({
    [`GET ${services()}?status=requested`]: { status: 500, body: { error: 'x', code: 'internal' } },
    ...sourceList('requested', [sourceApproval()]),
  })
  open()
  expect(await screen.findByRole('alert')).toBeTruthy()
  expect(queueIs('Outside services')).toBe(true)
})

test('opening the sources queue by hand reads its waiting list', async () => {
  fakeFetch({
    ...serviceList('requested', [approval({ app_name: 'Invoices' })]),
    ...sourceList('requested', [sourceApproval()]),
  })
  open()
  await screen.findByRole('button', { name: 'Review the request of Invoices' })
  fireEvent.click(screen.getByRole('radio', { name: 'Data sources' }))
  expect(await screen.findByRole('button', { name: 'Review the request of Storage' })).toBeTruthy()
  expect(screen.queryByText('Invoices')).toBeNull()
  fireEvent.click(screen.getByRole('radio', { name: 'Outside services' }))
  expect(await screen.findByRole('button', { name: 'Review the request of Invoices' })).toBeTruthy()
})

test('switching workspace shows nothing of the one left, whether its answer is late or not', async () => {
  const late = deferred<{ body: unknown }>()
  fakeFetch({
    ...serviceList('requested', [approval({ app_name: 'Invoices' })]),
    ...sourceList('requested'),
    [`GET ${services(2)}?status=requested`]: () => late.promise,
    ...sourceList('requested', [sourceApproval({ app_name: 'Elsewhere' })], 2),
  })
  const view = open()
  await screen.findByRole('button', { name: 'Review the request of Invoices' })
  view.rerender(<SettingsPage me={me} workspace={other} tab="integration-approvals" />)
  await waitFor(() => expect(screen.queryByText('Invoices')).toBeNull())
  expect(screen.getByRole('status').textContent).toContain('Loading')
  late.resolve({ body: { approvals: [], next_cursor: null } })
  expect(await screen.findByRole('button', { name: 'Review the request of Elsewhere' })).toBeTruthy()
  expect(queueIs('Data sources')).toBe(true)
  expect(screen.queryByText('Invoices')).toBeNull()
})

test('an answer of the workspace left behind, arriving late, is never shown', async () => {
  const late = deferred<{ body: unknown }>()
  fakeFetch({
    [`GET ${services()}?status=requested`]: () => late.promise,
    ...sourceList('requested'),
    ...serviceList('requested', [approval({ app_name: 'Second' })], null, 2),
    ...sourceList('requested', [], 2),
  })
  const view = open()
  view.rerender(<SettingsPage me={me} workspace={other} tab="integration-approvals" />)
  expect(await screen.findByRole('button', { name: 'Review the request of Second' })).toBeTruthy()
  late.resolve({ body: { approvals: [approval({ id: 9, app_name: 'First' })], next_cursor: null } })
  await new Promise((r) => setTimeout(r, 20))
  expect(screen.queryByText('First')).toBeNull()
  expect(screen.getByText('Second')).toBeTruthy()
})

test('an answer for a filter left behind, arriving late, is never shown over the current one', async () => {
  const late = deferred<{ body: unknown }>()
  fakeFetch({
    ...serviceList('requested'),
    ...sourceList('requested'),
    [`GET ${services()}?status=approved`]: () => late.promise,
    ...serviceList('rejected', [approval({ id: 8, app_name: 'Turned' })]),
  })
  open()
  await screen.findByText('No requests are waiting.')
  fireEvent.click(screen.getByRole('radio', { name: 'Approved' }))
  fireEvent.click(screen.getByRole('radio', { name: 'Turned down' }))
  expect(await screen.findByText('Turned')).toBeTruthy()
  late.resolve({ body: { approvals: [approval({ id: 9, app_name: 'Approved late' })], next_cursor: null } })
  await new Promise((r) => setTimeout(r, 20))
  expect(screen.queryByText('Approved late')).toBeNull()
  expect(screen.getByText('Turned')).toBeTruthy()
})

test('the sources queue also drops the answer of a filter left behind', async () => {
  const late = deferred<{ body: unknown }>()
  fakeFetch({
    ...serviceList('requested'),
    ...sourceList('requested', [sourceApproval()]),
    [`GET ${sources()}?status=approved`]: () => late.promise,
    ...sourceList('rejected', [sourceApproval({ id: 8, app_name: 'Turned', status: 'rejected' })]),
  })
  open()
  await screen.findByRole('button', { name: 'Review the request of Storage' })
  fireEvent.click(screen.getByRole('radio', { name: 'Approved' }))
  fireEvent.click(screen.getByRole('radio', { name: 'Turned down' }))
  expect(await screen.findByText('Turned')).toBeTruthy()
  late.resolve({ body: { approvals: [sourceApproval({ id: 9, app_name: 'Approved late', status: 'approved' })] } })
  await new Promise((r) => setTimeout(r, 20))
  expect(screen.queryByText('Approved late')).toBeNull()
})

test('on entry each queue is read once for the waiting filter, and the visible one is not read again', async () => {
  const calls = fakeFetch({
    ...serviceList('requested', [approval({ app_name: 'Invoices' })], 'c/1'),
    ...sourceList('requested', [sourceApproval()]),
  })
  open()
  await screen.findByRole('button', { name: 'Review the request of Invoices' })
  await new Promise((r) => setTimeout(r, 20))
  expect(reads(calls, `${services()}?status=requested`)).toHaveLength(1)
  expect(reads(calls, `${sources()}?status=requested`)).toHaveLength(1)
})

test('when the sources queue opens by itself each queue is still read once', async () => {
  const calls = fakeFetch({ ...serviceList('requested'), ...sourceList('requested', [sourceApproval()]) })
  open()
  await screen.findByRole('button', { name: 'Review the request of Storage' })
  await new Promise((r) => setTimeout(r, 20))
  expect(reads(calls, `${services()}?status=requested`)).toHaveLength(1)
  expect(reads(calls, `${sources()}?status=requested`)).toHaveLength(1)
})

test('empty and failed first reads are not repeated on entry either', async () => {
  const calls = fakeFetch({
    [`GET ${services()}?status=requested`]: { status: 500, body: { error: 'x', code: 'internal' } },
    ...sourceList('requested'),
  })
  open()
  await screen.findByRole('alert')
  await new Promise((r) => setTimeout(r, 20))
  expect(reads(calls, `${services()}?status=requested`)).toHaveLength(1)
  expect(reads(calls, `${sources()}?status=requested`)).toHaveLength(1)
})

test('switching workspace reads each queue once for the new workspace', async () => {
  const calls = fakeFetch({
    ...serviceList('requested', [approval({ app_name: 'Invoices' })]),
    ...sourceList('requested'),
    ...serviceList('requested', [approval({ app_name: 'Second' })], null, 2),
    ...sourceList('requested', [], 2),
  })
  const view = open()
  await screen.findByRole('button', { name: 'Review the request of Invoices' })
  view.rerender(<SettingsPage me={me} workspace={other} tab="integration-approvals" />)
  await screen.findByRole('button', { name: 'Review the request of Second' })
  await new Promise((r) => setTimeout(r, 20))
  expect(reads(calls, `${services(2)}?status=requested`)).toHaveLength(1)
  expect(reads(calls, `${sources(2)}?status=requested`)).toHaveLength(1)
})

test('coming back to the waiting filter reads the list again rather than showing what it showed before', async () => {
  let returned = false
  const calls = fakeFetch({
    [`GET ${services()}?status=requested`]: () => ({
      body: { approvals: [approval({ app_name: returned ? 'New' : 'Old' })], next_cursor: null },
    }),
    ...serviceList('approved'),
    ...sourceList('requested'),
  })
  open()
  await screen.findByText('Old')
  fireEvent.click(screen.getByRole('radio', { name: 'Approved' }))
  await screen.findByText('Nothing is approved.')
  returned = true
  fireEvent.click(screen.getByRole('radio', { name: 'Waiting' }))
  expect(await screen.findByText('New')).toBeTruthy()
  expect(screen.queryByText('Old')).toBeNull()
  expect(reads(calls, `${services()}?status=requested`)).toHaveLength(2)
})

test('the services queue shows its first page while the sources read is still pending', async () => {
  const slow = deferred<{ body: unknown }>()
  const calls = fakeFetch({
    ...serviceList('requested', [approval({ app_name: 'Invoices' })]),
    [`GET ${sources()}?status=requested`]: () => slow.promise,
  })
  open()
  expect(await screen.findByRole('button', { name: 'Review the request of Invoices' })).toBeTruthy()
  expect(queueIs('Outside services')).toBe(true)
  slow.resolve({ body: { approvals: [], next_cursor: null } })
  await new Promise((r) => setTimeout(r, 20))
  expect(reads(calls, `${services()}?status=requested`)).toHaveLength(1)
  expect(reads(calls, `${sources()}?status=requested`)).toHaveLength(1)
})

test('a failed services read is shown while the sources read is still pending', async () => {
  const slow = deferred<{ body: unknown }>()
  fakeFetch({
    [`GET ${services()}?status=requested`]: { status: 500, body: { error: 'Services failed', code: 'internal' } },
    [`GET ${sources()}?status=requested`]: () => slow.promise,
  })
  open()
  expect(await screen.findByRole('alert')).toBeTruthy()
  slow.resolve({ body: { approvals: [sourceApproval()] } })
  await new Promise((r) => setTimeout(r, 20))
  expect(queueIs('Outside services')).toBe(true)
})

test('an empty services queue still opens the sources queue once the late sources read has requests', async () => {
  const slow = deferred<{ body: unknown }>()
  const calls = fakeFetch({
    ...serviceList('requested'),
    [`GET ${sources()}?status=requested`]: () => slow.promise,
  })
  open()
  expect(await screen.findByText('No requests are waiting.')).toBeTruthy()
  expect(queueIs('Outside services')).toBe(true)
  slow.resolve({ body: { approvals: [sourceApproval()] } })
  expect(await screen.findByRole('button', { name: 'Review the request of Storage' })).toBeTruthy()
  expect(queueIs('Data sources')).toBe(true)
  await new Promise((r) => setTimeout(r, 20))
  expect(reads(calls, `${sources()}?status=requested`)).toHaveLength(1)
})

test('leaving the waiting filter before the first read arrives drops it, and coming back reads the list again', async () => {
  const slow = deferred<{ body: unknown }>()
  let reached = 0
  const calls = fakeFetch({
    [`GET ${services()}?status=requested`]: () => {
      reached++
      return reached === 1
        ? slow.promise
        : Promise.resolve({ body: { approvals: [approval({ app_name: 'New' })], next_cursor: null } })
    },
    ...serviceList('approved'),
    ...sourceList('requested'),
  })
  open()
  fireEvent.click(screen.getByRole('radio', { name: 'Approved' }))
  await screen.findByText('Nothing is approved.')
  fireEvent.click(screen.getByRole('radio', { name: 'Waiting' }))
  expect(await screen.findByText('New')).toBeTruthy()
  slow.resolve({ body: { approvals: [approval({ id: 9, app_name: 'Old' })], next_cursor: null } })
  await new Promise((r) => setTimeout(r, 20))
  expect(screen.queryByText('Old')).toBeNull()
  expect(screen.getByText('New')).toBeTruthy()
  expect(reads(calls, `${services()}?status=requested`)).toHaveLength(2)
})
