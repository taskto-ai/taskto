// @vitest-environment jsdom

import { cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { afterEach, expect, test, vi } from 'vitest'
import type { App, AppDraft, DataSourceSlotStatus, Space } from '../api'
import { setPreferences } from '../i18n'
import { type Call, fakeFetch } from '../test/fakes'
import { slot as integrationSlot, shop } from '../test/integrations'
import { PublishPanel } from './AppPublish'
import { WorkspaceAdmin } from './admin'

afterEach(async () => {
  cleanup()
  vi.unstubAllGlobals()
  await setPreferences({ user: null })
})

const team: Space = {
  id: 3,
  workspace_id: 1,
  kind: 'shared',
  name: 'Team',
  archived_at: null,
  role: 'editor',
  access: 'write',
}

const access = {
  roles: ['builder', 'publisher', 'user', 'data_manager', 'reader'],
  restricted: false,
  view: true,
  design: true,
  publish: true,
  submit: true,
  manage_roles: true,
  read_records: 'all',
  modify_records: 'all',
}

const draft = {
  definition_version: 3,
  requires: ['data.sources'],
  data_sources: { usage: { kind: 'storage_usage', read: ['quota_mb', 'used_mb', 'used_percent'] } },
} as unknown as AppDraft

const appOf = (over: Partial<App> = {}): App =>
  ({
    id: 9,
    space_id: 3,
    name: 'Storage',
    archived_at: null,
    version: 2,
    rows: 0,
    access,
    live: null,
    unpublished_changes: true,
    draft,
    ...over,
  }) as unknown as App

const hash = 'c'.repeat(64)
const slot = (over: Partial<DataSourceSlotStatus> = {}): DataSourceSlotStatus => ({
  slot: 'usage',
  kind: 'storage_usage',
  contract: { version: 1, kind: 'storage_usage', scope: 'viewer', read: ['quota_mb', 'used_mb', 'used_percent'] },
  contract_hash: hash,
  status: 'none',
  approval_id: null,
  ...over,
})
const status = (...slots: DataSourceSlotStatus[]) => ({ body: { slots } })

function panel(app: App, admin = false) {
  const changed = vi.fn()
  render(
    <WorkspaceAdmin value={admin}>
      <PublishPanel base="/api/x" spaceBase="/api/y" app={app} space={team} onChanged={changed} />
    </WorkspaceAdmin>,
  )
  return changed
}

const sent = (calls: Call[], method: string, path: string) =>
  calls.filter((c) => c.method === method && c.path === path).map((c) => c.body)
const posts = (calls: Call[]) => calls.filter((c) => c.method === 'POST').map((c) => c.path)
const reads = (calls: Call[]) => calls.filter((c) => c.method === 'GET' && c.path === '/api/x/data-sources').length

test('the panel says in words what the app reads and for whom, and where its approval stands', async () => {
  fakeFetch({ 'GET /api/x/data-sources': status(slot()) })
  panel(appOf())
  expect(await screen.findByText('Data this app reads')).toBeTruthy()
  const section = screen.getByRole('region', { name: 'each person’s storage use and quota' })
  expect(within(section).getByText('Not asked for yet')).toBeTruthy()
  expect(section.textContent).toContain('Reads each person’s storage use and quota')
  expect(section.textContent).toContain('the storage quota, in MB')
  expect(section.textContent).toContain('the share of the quota used')
  expect(section.textContent).toContain('Only each person’s own data')
  expect(screen.queryByRole('button', { name: /publish/i })).toBeNull()
  const rules = screen.getAllByRole('listitem').map((li) => li.textContent)
  expect(rules).toContain('An admin has to approve exactly what is listed before it can be published.')
  expect(rules).toContain(
    'Changing any of it needs a new approval. To change what it reads, ask the agent in the conversation.',
  )
})

test('an app that reads no data source shows no section and asks the server for none', () => {
  const calls = fakeFetch({})
  panel(appOf({ draft: { ...draft, data_sources: undefined } as unknown as AppDraft }))
  expect(screen.queryByText('Data this app reads')).toBeNull()
  expect(calls.filter((c) => c.path.includes('data-sources'))).toEqual([])
})

test('a publisher asks for the approval of the contract hash they read, and publishing waits for it', async () => {
  let asked = false
  const calls = fakeFetch({
    'GET /api/x/data-sources': () => status(asked ? slot({ status: 'requested', approval_id: 4 }) : slot()),
    'POST /api/x/data-sources/usage/request': () => {
      asked = true
      return { body: { id: 4, contract_hash: hash, status: 'requested', admins_notified: true } }
    },
  })
  panel(appOf())
  expect(
    await screen.findByText(
      'Publishing waits for an admin to approve what this app asks of each person’s storage use and quota.',
    ),
  ).toBeTruthy()
  fireEvent.click(screen.getByRole('button', { name: 'Ask an admin to approve' }))
  await waitFor(() => expect(screen.getByText('Waiting for an admin')).toBeTruthy())
  expect(
    screen.getByText('Admins have been told. They can review this request in Workspace admin → App requests.'),
  ).toBeTruthy()
  expect(sent(calls, 'POST', '/api/x/data-sources/usage/request')).toEqual([{ contract_hash: hash }])
  expect(screen.queryByRole('button', { name: 'Ask an admin to approve' })).toBeNull()
})

test('a second click on the request while the first is out sends no second request', async () => {
  let answer: () => void = () => {}
  const calls = fakeFetch({
    'GET /api/x/data-sources': status(slot()),
    'POST /api/x/data-sources/usage/request': () =>
      new Promise((resolve) => {
        answer = () => resolve({ body: { id: 4, contract_hash: hash } })
      }),
  })
  panel(appOf())
  const ask = await screen.findByRole('button', { name: 'Ask an admin to approve' })
  fireEvent.click(ask)
  fireEvent.click(ask)
  fireEvent.click(ask)
  answer()
  await waitFor(() => expect(reads(calls)).toBeGreaterThan(1))
  expect(sent(calls, 'POST', '/api/x/data-sources/usage/request')).toHaveLength(1)
})

test('an approved slot gives the usual publish back', async () => {
  fakeFetch({ 'GET /api/x/data-sources': status(slot({ status: 'approved', approval_id: 4 })) })
  panel(appOf())
  expect(await screen.findByText('Approved')).toBeTruthy()
  expect(await screen.findByRole('button', { name: 'Publish…' })).toBeTruthy()
  expect(screen.queryByText(/Publishing waits/)).toBeNull()
})

test('publishing stays closed while the status of the data sources can’t be read', async () => {
  fakeFetch({ 'GET /api/x/data-sources': { status: 500, body: { error: 'boom', code: 'internal' } } })
  panel(appOf(), true)
  await waitFor(() => expect(screen.getByRole('alert')).toBeTruthy())
  expect(screen.queryByRole('button', { name: /publish/i })).toBeNull()
})

test('an admin approves and publishes in one step: request, approval, then the publish, in that order', async () => {
  let approved = false
  const calls = fakeFetch({
    'GET /api/x/data-sources': () => status(approved ? slot({ status: 'approved', approval_id: 4 }) : slot()),
    'GET /api/workspaces/1/integrations': { body: { integrations: [] } },
    'POST /api/x/data-sources/usage/request': { body: { id: 4, contract_hash: hash } },
    'POST /api/workspaces/1/data-source-approvals/4/approve': () => {
      approved = true
      return { body: { id: 4 } }
    },
    'POST /api/x/publish': { body: { id: 9, live: { number: 1 } } },
  })
  const changed = panel(appOf(), true)
  fireEvent.click(await screen.findByRole('button', { name: 'Approve and publish…' }))
  const dialog = await screen.findByRole('dialog', { name: 'Approve and publish' })
  expect(within(dialog).getByText(/Reads each person’s storage use and quota/)).toBeTruthy()
  expect(calls.filter((c) => c.method === 'POST')).toEqual([])
  fireEvent.click(within(dialog).getByRole('button', { name: 'Approve and publish' }))
  await waitFor(() => expect(sent(calls, 'POST', '/api/x/publish')).toHaveLength(1))
  expect(posts(calls)).toEqual([
    '/api/x/data-sources/usage/request',
    '/api/workspaces/1/data-source-approvals/4/approve',
    '/api/x/publish',
  ])
  expect(sent(calls, 'POST', '/api/x/data-sources/usage/request')[0]).toEqual({ contract_hash: hash })
  expect(sent(calls, 'POST', '/api/workspaces/1/data-source-approvals/4/approve')[0]).toEqual({})
  await waitFor(() => expect(changed).toHaveBeenCalled())
})

test('a request that already waits is approved as it is, with no second request', async () => {
  let decided = false
  const calls = fakeFetch({
    'GET /api/x/data-sources': () => status(slot({ status: decided ? 'approved' : 'requested', approval_id: 4 })),
    'GET /api/workspaces/1/integrations': { body: { integrations: [] } },
    'POST /api/workspaces/1/data-source-approvals/4/approve': () => {
      decided = true
      return { body: { id: 4 } }
    },
    'POST /api/x/publish': { body: { id: 9, live: { number: 1 } } },
  })
  panel(appOf(), true)
  fireEvent.click(await screen.findByRole('button', { name: 'Approve and publish…' }))
  const dialog = await screen.findByRole('dialog', { name: 'Approve and publish' })
  fireEvent.click(within(dialog).getByRole('button', { name: 'Approve and publish' }))
  await waitFor(() => expect(sent(calls, 'POST', '/api/x/publish')).toHaveLength(1))
  expect(posts(calls)).toEqual(['/api/workspaces/1/data-source-approvals/4/approve', '/api/x/publish'])
})

test('a request that answers another contract’s hash is never approved', async () => {
  const calls = fakeFetch({
    'GET /api/x/data-sources': status(slot()),
    'GET /api/workspaces/1/integrations': { body: { integrations: [] } },
    'POST /api/x/data-sources/usage/request': { body: { id: 4, contract_hash: 'd'.repeat(64) } },
  })
  const changed = panel(appOf(), true)
  fireEvent.click(await screen.findByRole('button', { name: 'Approve and publish…' }))
  const dialog = await screen.findByRole('dialog', { name: 'Approve and publish' })
  fireEvent.click(within(dialog).getByRole('button', { name: 'Approve and publish' }))
  await waitFor(() => expect(changed).toHaveBeenCalled())
  expect(posts(calls)).toEqual(['/api/x/data-sources/usage/request'])
  expect(await screen.findByText(/The draft changed/)).toBeTruthy()
})

test('a draft that changed while it was read says so, and the slots are read again', async () => {
  const calls = fakeFetch({
    'GET /api/x/data-sources': status(slot()),
    'GET /api/workspaces/1/integrations': { body: { integrations: [] } },
    'POST /api/x/data-sources/usage/request': {
      status: 409,
      body: { error: 'x', code: 'app_data_source_contract_changed' },
    },
  })
  const changed = panel(appOf(), true)
  fireEvent.click(await screen.findByRole('button', { name: 'Approve and publish…' }))
  const before = reads(calls)
  const dialog = await screen.findByRole('dialog', { name: 'Approve and publish' })
  fireEvent.click(within(dialog).getByRole('button', { name: 'Approve and publish' }))
  await waitFor(() => expect(changed).toHaveBeenCalled())
  await waitFor(() => expect(reads(calls)).toBeGreaterThan(before))
  expect(await screen.findByText(/The draft changed/)).toBeTruthy()
  expect(calls.filter((c) => c.path.endsWith('/approve'))).toEqual([])
  expect(sent(calls, 'POST', '/api/x/publish')).toEqual([])
})

test('a publish the server refuses for an unapproved slot reads the slots again', async () => {
  const calls = fakeFetch({
    'GET /api/x/data-sources': status(slot({ status: 'approved', approval_id: 4 })),
    'POST /api/x/publish': { status: 409, body: { error: 'x', code: 'app_data_source_unapproved' } },
  })
  panel(appOf(), true)
  fireEvent.click(await screen.findByRole('button', { name: 'Publish…' }))
  const before = reads(calls)
  fireEvent.click(
    within(await screen.findByRole('dialog', { name: 'Publish for Team' })).getByRole('button', {
      name: 'Publish for Team',
    }),
  )
  await waitFor(() => expect(reads(calls)).toBeGreaterThan(before))
})

test('a re-read of the slots that fails closes publishing even though the last answer said approved', async () => {
  let broken = false
  fakeFetch({
    'GET /api/x/data-sources': () =>
      broken
        ? { status: 500, body: { error: 'boom', code: 'internal' } }
        : status(slot({ status: 'approved', approval_id: 4 })),
    'POST /api/x/publish': () => {
      broken = true
      return { status: 409, body: { error: 'x', code: 'app_data_source_unapproved' } }
    },
  })
  panel(appOf(), true)
  fireEvent.click(await screen.findByRole('button', { name: 'Publish…' }))
  fireEvent.click(
    within(await screen.findByRole('dialog', { name: 'Publish for Team' })).getByRole('button', {
      name: 'Publish for Team',
    }),
  )
  await waitFor(() => expect(screen.queryByRole('button', { name: /^Publish/ })).toBeNull())
})

test('a status that could not be read is read again when the person comes back', async () => {
  let broken = true
  fakeFetch({
    'GET /api/x/data-sources': () =>
      broken ? { status: 500, body: { error: 'boom', code: 'internal' } } : status(slot()),
  })
  panel(appOf())
  await waitFor(() => expect(screen.getByRole('alert')).toBeTruthy())
  broken = false
  fireEvent.focus(window)
  expect(await screen.findByText('Not asked for yet')).toBeTruthy()
  expect(screen.queryByRole('alert')).toBeNull()
})

test('a focus while the status is still being read is not lost when that read fails', async () => {
  let release: (answer: { status: number; body: unknown }) => void = () => {}
  let n = 0
  fakeFetch({
    'GET /api/x/data-sources': () => {
      n += 1
      if (n === 1)
        return new Promise((resolve) => {
          release = resolve
        })
      return status(slot())
    },
  })
  panel(appOf())
  await waitFor(() => expect(n).toBe(1))
  fireEvent.focus(window)
  release({ status: 500, body: { error: 'boom', code: 'internal' } })
  expect(await screen.findByText('Not asked for yet')).toBeTruthy()
  expect(screen.queryByRole('alert')).toBeNull()
})

test('a status that is already shown, and not waiting, is left as it is when the window is focused', async () => {
  const calls = fakeFetch({ 'GET /api/x/data-sources': status(slot()) })
  panel(appOf())
  await screen.findByText('Not asked for yet')
  const before = reads(calls)
  fireEvent.focus(window)
  expect(reads(calls)).toBe(before)
})

test('an admin who may not publish the app is offered no approve and publish', async () => {
  const calls = fakeFetch({ 'GET /api/x/data-sources': status(slot()) })
  panel(appOf({ access: { ...access, publish: false } } as Partial<App>), true)
  expect(await screen.findByText('Not asked for yet')).toBeTruthy()
  expect(screen.queryByRole('button', { name: 'Approve and publish…' })).toBeNull()
  expect(calls.filter((c) => c.method === 'POST')).toEqual([])
})

test('an unreadable data-source status cannot be bypassed by an integration awaiting approval', async () => {
  const both = {
    ...draft,
    integrations: { payments: { kind: 'payments' } },
  } as unknown as AppDraft
  const calls = fakeFetch({
    'GET /api/x/data-sources': { status: 500, body: { error: 'boom', code: 'internal' } },
    'GET /api/x/integrations': { body: { slots: [integrationSlot()] } },
    'GET /api/workspaces/1/integrations': { body: { integrations: [] } },
    'POST /api/x/publish': { body: { id: 9, live: { number: 1 } } },
  })
  panel(appOf({ draft: both }), true)
  await waitFor(() => expect(screen.getByRole('alert')).toBeTruthy())
  expect(await screen.findByText('Not asked for yet')).toBeTruthy()
  expect(screen.queryByRole('button', { name: /publish/i })).toBeNull()
  expect(sent(calls, 'POST', '/api/x/publish')).toEqual([])
})

test('the data-source status is read again before an approval publishes, and a failed read publishes nothing', async () => {
  const both = {
    ...draft,
    integrations: { payments: { kind: 'payments' } },
  } as unknown as AppDraft
  let reading = 0
  const calls = fakeFetch({
    'GET /api/x/data-sources': () => {
      reading += 1
      return reading === 1
        ? status(slot({ status: 'approved', approval_id: 4 }))
        : { status: 500, body: { error: 'boom', code: 'internal' } }
    },
    'GET /api/x/integrations': { body: { slots: [integrationSlot()] } },
    'GET /api/workspaces/1/integrations': { body: { integrations: [{ ...shop, spaces: [3] }] } },
    'POST /api/x/integrations/payments/request': { body: { id: 4 } },
    'POST /api/workspaces/1/integration-approvals/4/approve': { body: { id: 4 } },
    'POST /api/x/publish': { body: { id: 9, live: { number: 1 } } },
  })
  panel(appOf({ draft: both }), true)
  fireEvent.click(await screen.findByRole('button', { name: 'Approve and publish…' }))
  const dialog = await screen.findByRole('dialog', { name: 'Approve and publish' })
  fireEvent.click(within(dialog).getByRole('button', { name: 'Approve and publish' }))
  await waitFor(() => expect(posts(calls)).toContain('/api/workspaces/1/integration-approvals/4/approve'))
  await waitFor(() => expect(reading).toBeGreaterThan(1))
  expect(sent(calls, 'POST', '/api/x/publish')).toEqual([])
})
