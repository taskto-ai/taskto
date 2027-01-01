// @vitest-environment jsdom

import { cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { afterEach, expect, test, vi } from 'vitest'
import type { DataSourceApproval, Me, Workspace } from '../api'
import { type Call, fakeFetch } from '../test/fakes'
import { isPicked, pick } from '../test/select'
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
const member: Workspace = { id: 1, name: 'Home', role: 'member' }

const queue = '/api/workspaces/1/data-source-approvals'
const hash = 'e'.repeat(64)

const approval = (over: Partial<DataSourceApproval> = {}): DataSourceApproval => ({
  id: 4,
  app_id: 9,
  app_name: 'Storage',
  space_id: 12,
  space_name: 'Shop floor',
  space_kind: 'shared',
  slot: 'usage',
  kind: 'storage_usage',
  contract: { version: 1, kind: 'storage_usage', scope: 'viewer', read: ['used_mb', 'used_percent'] },
  contract_hash: hash,
  status: 'requested',
  requested_by: { id: 2, name: 'Alice', agent: false },
  requested_at: '2026-11-24T10:00:00.000Z',
  decided_by: null,
  decided_at: null,
  ...over,
})

const listed = (status: string, ...items: DataSourceApproval[]) => ({
  [`GET ${queue}?status=${status}`]: { body: { approvals: items } },
})

const kind = () => within(screen.getByRole('combobox', { name: 'Kind of request' }))

afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
})

const sent = (calls: Call[], method: string, path: string) =>
  calls.filter((c) => c.method === method && c.path === path).map((c) => c.body)

async function openDataSources(workspace: Workspace = admin) {
  render(<SettingsPage me={me} workspace={workspace} tab="integration-approvals" />)
  pick(await screen.findByRole('option', { name: 'Data sources' }))
}

test('a member sees no approvals tab, and the data source queue is never asked for', async () => {
  const calls = fakeFetch({ ...listed('requested', approval()) })
  render(<SettingsPage me={me} workspace={member} tab="integration-approvals" />)
  expect(screen.queryByRole('link', { name: 'App requests' })).toBeNull()
  expect(screen.queryByRole('option', { name: 'Data sources' })).toBeNull()
  expect(calls.filter((c) => c.path.includes('data-source-approvals'))).toEqual([])
})

test('the queue opens on data sources when only that queue has waiting requests', async () => {
  const calls = fakeFetch({
    'GET /api/workspaces/1/integration-approvals?status=requested': { body: { approvals: [], next_cursor: null } },
    ...listed('requested', approval()),
  })
  render(<SettingsPage me={me} workspace={admin} tab="integration-approvals" />)
  expect(await screen.findByRole('button', { name: 'Review the request of Storage' })).toBeTruthy()
  expect(isPicked(screen.getByRole('option', { name: 'Data sources' }))).toBe(true)
  expect(calls.filter((c) => c.path.includes('data-source-approvals')).length).toBeGreaterThan(0)
})

test('switching queues keeps the switch itself in place, so a keyboard user stays on it in both directions', async () => {
  fakeFetch({
    'GET /api/workspaces/1/integration-approvals?status=requested': { body: { approvals: [], next_cursor: null } },
    ...listed('requested'),
  })
  render(<SettingsPage me={me} workspace={admin} tab="integration-approvals" />)
  const sources = await screen.findByRole('option', { name: 'Data sources' })
  const services = kind().getByRole('option', { name: 'Outside services' })
  pick(sources)
  await screen.findByText('No requests are waiting.')
  expect(screen.getByRole('option', { name: 'Data sources' })).toBe(sources)
  pick(services)
  await screen.findByText('No requests are waiting.')
  expect(kind().getByRole('option', { name: 'Outside services' })).toBe(services)
  expect(isPicked(services)).toBe(true)
})

test('a request is listed by app, space, requester and date, and a personal space is only said to be private', async () => {
  fakeFetch({ ...listed('requested', approval(), approval({ id: 5, space_kind: 'private', space_name: 'Alice' })) })
  await openDataSources()
  const rows = within(await screen.findByRole('list', { name: 'Requests' })).getAllByRole('listitem')
  expect(rows[0].textContent).toContain('each person’s storage use and quota, Shop floor, asked by Alice')
  expect(within(rows[0]).getByText('Waiting for an admin')).toBeTruthy()
  expect(rows[1].textContent).toContain('Personal')
  expect(rows[1].textContent).not.toContain(', Alice,')
})

test('each state has its own list, and an empty one says so', async () => {
  fakeFetch({
    ...listed('requested'),
    ...listed('approved', approval({ status: 'approved' })),
    ...listed('rejected'),
    ...listed('revoked', approval({ status: 'revoked' })),
  })
  await openDataSources()
  expect(await screen.findByText('No requests are waiting.')).toBeTruthy()
  pick(screen.getByRole('option', { name: 'Approved' }))
  expect(await within(await screen.findByRole('list', { name: 'Requests' })).findByText('Approved')).toBeTruthy()
  pick(screen.getByRole('option', { name: 'Turned down' }))
  expect(await screen.findByText('Nothing was turned down.')).toBeTruthy()
  pick(screen.getByRole('option', { name: 'Revoked' }))
  expect(await within(await screen.findByRole('list', { name: 'Requests' })).findByText('Revoked')).toBeTruthy()
})

test('the contract is said in plain words, with its exact contract, before anyone decides', async () => {
  fakeFetch({ ...listed('requested', approval()) })
  await openDataSources()
  fireEvent.click(await screen.findByRole('button', { name: 'Review the request of Storage' }))
  const dialog = await screen.findByRole('dialog', { name: 'Request of Storage' })
  const text = dialog.textContent ?? ''
  expect(text).toContain('Reads each person’s storage use and quota')
  expect(text).toContain('the storage used, in MB')
  expect(text).toContain('the share of the quota used')
  expect(text).toContain('Only each person’s own data')
  expect(text).not.toContain(hash)
  expect(text).not.toContain('used_percent')
  fireEvent.click(within(dialog).getByRole('button', { name: 'Details of the exact contract' }))
  expect(dialog.textContent).toContain('used_percent')
})

test('approving sends the decision for that request and says the app can be published', async () => {
  const calls = fakeFetch({ ...listed('requested', approval()), [`POST ${queue}/4/approve`]: { body: approval() } })
  await openDataSources()
  fireEvent.click(await screen.findByRole('button', { name: 'Review the request of Storage' }))
  const dialog = await screen.findByRole('dialog', { name: 'Request of Storage' })
  fireEvent.click(within(dialog).getByRole('button', { name: 'Approve' }))
  await waitFor(() => expect(sent(calls, 'POST', `${queue}/4/approve`)).toEqual([{}]))
  expect(
    await screen.findByText('Approved the request of Storage. Other publishing checks may still apply.'),
  ).toBeTruthy()
  await waitFor(() =>
    expect(
      calls.filter((c) => c.method === 'GET' && c.path === `${queue}?status=requested`).length,
    ).toBeGreaterThanOrEqual(2),
  )
})

test('turning a request down sends nothing but the decision', async () => {
  const calls = fakeFetch({ ...listed('requested', approval()), [`POST ${queue}/4/reject`]: { body: approval() } })
  await openDataSources()
  fireEvent.click(await screen.findByRole('button', { name: 'Review the request of Storage' }))
  const dialog = await screen.findByRole('dialog', { name: 'Request of Storage' })
  fireEvent.click(within(dialog).getByRole('button', { name: 'Turn down' }))
  expect(sent(calls, 'POST', `${queue}/4/reject`)).toEqual([])
  fireEvent.click(within(await screen.findByRole('alertdialog')).getByRole('button', { name: 'Cancel' }))
  expect(sent(calls, 'POST', `${queue}/4/reject`)).toEqual([])
  fireEvent.click(within(dialog).getByRole('button', { name: 'Turn down' }))
  fireEvent.click(within(await screen.findByRole('alertdialog')).getByRole('button', { name: 'Turn down' }))
  await waitFor(() => expect(sent(calls, 'POST', `${queue}/4/reject`)).toEqual([{}]))
  expect(await screen.findByText('Turned down the request of Storage.')).toBeTruthy()
})

test('revoking asks first, and nothing is sent when the admin declines', async () => {
  const calls = fakeFetch({
    ...listed('requested'),
    ...listed('approved', approval({ status: 'approved' })),
    [`POST ${queue}/4/revoke`]: { body: approval() },
  })
  await openDataSources()
  pick(await screen.findByRole('option', { name: 'Approved' }))
  fireEvent.click(await screen.findByRole('button', { name: 'Review the request of Storage' }))
  const dialog = await screen.findByRole('dialog', { name: 'Request of Storage' })
  fireEvent.click(within(dialog).getByRole('button', { name: 'Revoke approval' }))
  const ask = await screen.findByRole('alertdialog')
  expect(ask.textContent).toContain('The app stops showing these values at once.')
  fireEvent.click(within(ask).getByRole('button', { name: 'Cancel' }))
  await waitFor(() => expect(screen.queryByRole('alertdialog')).toBeNull())
  expect(calls.filter((c) => c.method === 'POST')).toEqual([])
  fireEvent.click(within(dialog).getByRole('button', { name: 'Revoke approval' }))
  fireEvent.click(within(await screen.findByRole('alertdialog')).getByRole('button', { name: 'Revoke approval' }))
  await waitFor(() => expect(sent(calls, 'POST', `${queue}/4/revoke`)).toEqual([{}]))
  expect(await screen.findByText('Revoked the approval of Storage.')).toBeTruthy()
})

test('a refusal is said in the dialog, which stays open and can be tried again', async () => {
  let refuse = true
  const calls = fakeFetch({
    ...listed('requested', approval()),
    [`POST ${queue}/4/approve`]: () =>
      refuse ? { status: 403, body: { error: 'x', code: 'operator_only' } } : { body: approval() },
  })
  await openDataSources()
  fireEvent.click(await screen.findByRole('button', { name: 'Review the request of Storage' }))
  const dialog = await screen.findByRole('dialog', { name: 'Request of Storage' })
  fireEvent.click(within(dialog).getByRole('button', { name: 'Approve' }))
  await waitFor(() => expect(within(dialog).getByRole('alert')).toBeTruthy())
  expect(screen.getByRole('dialog', { name: 'Request of Storage' })).toBeTruthy()
  refuse = false
  fireEvent.click(within(dialog).getByRole('button', { name: 'Approve' }))
  await waitFor(() => expect(sent(calls, 'POST', `${queue}/4/approve`)).toHaveLength(2))
  expect(
    await screen.findByText('Approved the request of Storage. Other publishing checks may still apply.'),
  ).toBeTruthy()
})

test('a request that is no longer in the state the decision needs is said, and the list is read again', async () => {
  const calls = fakeFetch({
    ...listed('requested', approval()),
    [`POST ${queue}/4/approve`]: { status: 409, body: { error: 'x', code: 'app_integration_not_pending' } },
  })
  await openDataSources()
  fireEvent.click(await screen.findByRole('button', { name: 'Review the request of Storage' }))
  const dialog = await screen.findByRole('dialog', { name: 'Request of Storage' })
  fireEvent.click(within(dialog).getByRole('button', { name: 'Approve' }))
  await waitFor(() => expect(screen.queryByRole('dialog', { name: 'Request of Storage' })).toBeNull())
  expect(screen.getByRole('alert')).toBeTruthy()
  await waitFor(() =>
    expect(
      calls.filter((c) => c.method === 'GET' && c.path === `${queue}?status=requested`).length,
    ).toBeGreaterThanOrEqual(2),
  )
})
