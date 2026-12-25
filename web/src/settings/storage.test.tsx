// @vitest-environment jsdom

import { cleanup, render, screen, within } from '@testing-library/react'
import { afterEach, expect, test, vi } from 'vitest'
import type { Me, MyStorage, SpaceUsage, StorageReport, Workspace } from '../api'
import { fakeFetch } from '../test/fakes'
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

afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
})

const MB = 1_000_000

function space(over: Partial<SpaceUsage>): SpaceUsage {
  return {
    id: 1,
    kind: 'shared',
    name: 'Team',
    knowledge_versioned: 0,
    knowledge_unversioned: 0,
    attachments: 0,
    records: 0,
    total: 0,
    limit: 0,
    ...over,
  }
}

const report: StorageReport = {
  quota: { workspace: 100 * MB, user: 10 * MB },
  quota_sources: { workspace: 'server', user: 'server' },
  total: 14 * MB,
  spaces: [
    space({ id: 1, name: 'Team', knowledge_versioned: MB, knowledge_unversioned: 2 * MB, total: 3 * MB }),
    space({
      id: 2,
      kind: 'private',
      name: 'Private',
      owner: { id: 7, name: 'Bob', email: 'bob@example.com' },
      knowledge_unversioned: 8 * MB,
      attachments: 3 * MB,
      total: 11 * MB,
      limit: 10 * MB,
    }),
  ],
}

test('admins see every space, the biggest first, and each personal space under its owner', async () => {
  const calls = fakeFetch({ 'GET /api/workspaces/1/usage': { body: report } })
  render(<SettingsPage me={me} workspace={admin} area="admin" tab="storage" />)
  expect(await screen.findByText('14 MB of 100 MB')).toBeTruthy()
  expect(screen.getByText('Each member’s personal space may store up to 10 MB.')).toBeTruthy()
  const rows = within(screen.getByRole('list', { name: 'Spaces' })).getAllByRole('listitem')
  expect(within(rows[0]).getByText('Bob’s personal space')).toBeTruthy()
  expect(within(rows[0]).getByText('Full')).toBeTruthy()
  expect(within(rows[1]).queryByText('Full')).toBeNull()
  expect(within(rows[0]).getByText('bob@example.com')).toBeTruthy()
  expect(within(rows[0]).getByText('Files with history 0 B')).toBeTruthy()
  expect(within(rows[0]).getByText('Files without history 8 MB')).toBeTruthy()
  expect(within(rows[0]).getByText('App photos and whiteboard images 3 MB')).toBeTruthy()
  expect(within(rows[0]).getByText('11 MB of 10 MB')).toBeTruthy()
  expect(within(rows[0]).getByRole('progressbar', { name: 'Bob’s personal space' })).toBeTruthy()
  expect(within(rows[1]).getByText('Team')).toBeTruthy()
  expect(within(rows[1]).queryByRole('progressbar')).toBeNull()
  expect(calls.map((c) => c.path)).toEqual(['/api/workspaces/1/usage'])
})

test('without quotas the figures are shown with no bar', async () => {
  fakeFetch({ 'GET /api/workspaces/1/usage': { body: { ...report, quota: { workspace: 0, user: 0 } } } })
  render(<SettingsPage me={me} workspace={admin} area="admin" tab="storage" />)
  expect(await screen.findByText('14 MB, no limit')).toBeTruthy()
  expect(screen.getByText('A member’s personal space has no limit.')).toBeTruthy()
})

test('an empty workspace report shows its total and an explanation in place of the list', async () => {
  fakeFetch({ 'GET /api/workspaces/1/usage': { body: { ...report, total: 0, spaces: [] } } })
  render(<SettingsPage me={me} workspace={admin} area="admin" tab="storage" />)
  expect(await screen.findByText('0 B of 100 MB')).toBeTruthy()
  expect(screen.getByText('There are no spaces to report.')).toBeTruthy()
  expect(screen.queryByRole('list', { name: 'Spaces' })).toBeNull()
})

test.each([
  ['a member', member],
  ['an admin in their own Settings', admin],
])('%s sees their own space only, and never asks for the workspace’s report', async (_who, workspace) => {
  const mine: MyStorage = {
    quota: { workspace: 0, user: 10 * MB },
    quota_sources: { workspace: 'server', user: 'server' },
    space: space({
      id: 5,
      kind: 'private',
      name: 'Private',
      total: 4 * MB,
      knowledge_versioned: 4 * MB,
      limit: 10 * MB,
    }),
  }
  const calls = fakeFetch({ 'GET /api/workspaces/1/usage/me': { body: mine } })
  render(<SettingsPage me={me} workspace={workspace} tab="storage" />)
  expect(await screen.findByText('Your personal space')).toBeTruthy()
  expect(screen.getByText('4 MB of 10 MB')).toBeTruthy()
  expect(calls.map((c) => c.path)).toEqual(['/api/workspaces/1/usage/me'])
})

test.each([
  [
    'a member is told to ask an admin to remove old versions',
    member,
    /ask a workspace admin to remove old document versions/,
  ],
  ['an admin is told to remove old versions from History', admin, /or remove old document versions from History/],
])('a full personal space: %s', async (_who, workspace, advice) => {
  const mine: MyStorage = {
    quota: { workspace: 0, user: 10 * MB },
    quota_sources: { workspace: 'server', user: 'server' },
    space: space({
      id: 5,
      kind: 'private',
      name: 'Private',
      total: 10 * MB,
      knowledge_versioned: 10 * MB,
      limit: 10 * MB,
    }),
  }
  fakeFetch({ 'GET /api/workspaces/1/usage/me': { body: mine } })
  render(<SettingsPage me={me} workspace={workspace} tab="storage" />)
  expect((await screen.findByText(/Uploads and other changes that add storage may be refused/)).textContent).toMatch(
    advice,
  )
})

test('a refused report is shown as an error', async () => {
  fakeFetch({ 'GET /api/workspaces/1/usage': { status: 403, body: { error: 'no', code: 'admin_only' } } })
  render(<SettingsPage me={me} workspace={admin} area="admin" tab="storage" />)
  expect((await screen.findByRole('alert')).textContent).toBeTruthy()
})

test('a space without a limit labels its figure as the total, after the breakdown', async () => {
  fakeFetch({ 'GET /api/workspaces/1/usage': { body: { ...report, quota: { workspace: 0, user: 0 } } } })
  render(<SettingsPage me={me} workspace={admin} area="admin" tab="storage" />)
  const rows = within(await screen.findByRole('list', { name: 'Spaces' })).getAllByRole('listitem')
  expect(within(rows[1]).getByText('Files with history 1 MB')).toBeTruthy()
  expect(within(rows[1]).getByText('Files without history 2 MB')).toBeTruthy()
  expect(within(rows[1]).getByText('App photos and whiteboard images 0 B')).toBeTruthy()
  expect(within(rows[1]).getByText('Total 3 MB')).toBeTruthy()
})

test('a limit that comes from the organization is said so', async () => {
  fakeFetch({
    'GET /api/workspaces/1/usage': {
      body: { ...report, quota_sources: { workspace: 'server', user: 'organization' } },
    },
  })
  render(<SettingsPage me={me} workspace={admin} area="admin" tab="storage" />)
  expect(await screen.findByText(/comes from your organization’s defaults/)).toBeTruthy()
})

test('server limits do not mention the organization', async () => {
  fakeFetch({ 'GET /api/workspaces/1/usage': { body: report } })
  render(<SettingsPage me={me} workspace={admin} area="admin" tab="storage" />)
  expect(await screen.findByText('14 MB of 100 MB')).toBeTruthy()
  expect(screen.queryByText(/organization’s defaults/)).toBeNull()
})
