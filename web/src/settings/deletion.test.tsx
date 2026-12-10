// @vitest-environment jsdom

import { readFileSync } from 'node:fs'
import { join } from 'node:path'
import { cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'
import { type DeletionStatus, type Me, type Member, type PendingDeletion, SESSION_LOST, type Workspace } from '../api'
import { ackDeletion, peekDeletion } from '../auth/deleted'
import { type Call, fakeFetch } from '../test/fakes'
import { answer } from '../test/ui'
import { claimDrafts, readState, writeState } from '../uiState'
import { SettingsPage } from './SettingsPage'

const me = (operator: boolean): Me => ({
  user: { id: 1, email: 'owner@example.com', name: 'Owner' },
  workspaces: [{ id: 1, name: 'Home', role: 'admin' }],
  can_create_workspace: false,
  has_password: true,
  password_login: true,
  is_operator: operator,
})
const admin: Workspace = { id: 1, name: 'Home', role: 'admin' }
const plain: Workspace = { id: 1, name: 'Home', role: 'member' }

const status = (over: Partial<DeletionStatus> = {}): DeletionStatus => ({
  grace_days: 14,
  method: 'password',
  two_factor: false,
  fresh: false,
  blockers: [],
  ...over,
})

const sent = (calls: Call[], method: string, path: string) =>
  calls.filter((c) => c.method === method && c.path === path)

beforeEach(() => {
  window.history.replaceState(null, '', '/')
  localStorage.clear()
  sessionStorage.clear()
  ackDeletion()
})
afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
})

test('deleting your account offers the export first, asks for the password, and ends in the sign-in screen with the date', async () => {
  const calls = fakeFetch({
    'GET /api/me/deletion': { body: status() },
    'POST /api/workspaces/1/export': { body: { download: '/api/workspaces/1/export/x', expires_in: 60 } },
    'POST /api/me/deletion': { status: 202, body: { purge_at: '2026-12-08T10:00:00.000Z' } },
  })
  const lost = vi.fn()
  window.addEventListener(SESSION_LOST, lost)
  render(<SettingsPage me={me(false)} workspace={plain} tab="data" />)
  await screen.findByRole('heading', { name: 'Delete your account' })
  expect(calls).toEqual([])
  fireEvent.click(screen.getByRole('button', { name: 'Delete my account…' }))
  await screen.findByText(/kept for 14 days/)
  screen.getByText(/shown as “Deleted user”/)
  expect(screen.getByRole('button', { name: 'Download data from this workspace' })).toBeTruthy()

  const form = screen.getByRole('form', { name: 'Delete your account' })
  expect(sent(calls, 'POST', '/api/me/deletion')).toHaveLength(0)
  expect(within(form).queryByLabelText('Two-factor code or recovery code')).toBeNull()
  fireEvent.change(within(form).getByLabelText('Your password'), { target: { value: 'fake-test-password' } })
  fireEvent.click(within(form).getByRole('button', { name: 'Delete my account' }))

  await waitFor(() => expect(sent(calls, 'POST', '/api/me/deletion')).toHaveLength(1))
  expect(sent(calls, 'POST', '/api/me/deletion')[0].body).toEqual({ password: 'fake-test-password' })
  expect(Object.values(sent(calls, 'POST', '/api/me/deletion')[0].headers)).toContain('1')
  await waitFor(() => expect(lost).toHaveBeenCalled())
  expect((lost.mock.calls[0][0] as CustomEvent).detail).toEqual({ user: 1 })
  expect(peekDeletion()).toBe('2026-12-08T10:00:00.000Z')
  expect(peekDeletion()).toBe('2026-12-08T10:00:00.000Z')
  window.removeEventListener(SESSION_LOST, lost)
})

test('deletion offers a separate export for each workspace', async () => {
  const calls = fakeFetch({
    'GET /api/me/deletion': { body: status() },
    'POST /api/workspaces/2/export': { body: { download: '/api/workspaces/2/export/y', expires_in: 60 } },
  })
  const assign = vi.fn()
  vi.stubGlobal('location', { ...window.location, assign })
  const person = { ...me(false), workspaces: [plain, { id: 2, name: 'Team', role: 'member' as const }] }
  render(<SettingsPage me={person} workspace={plain} tab="data" />)
  fireEvent.click(await screen.findByRole('button', { name: 'Delete my account…' }))
  await screen.findByRole('button', { name: 'Download data from this workspace' })
  expect(screen.getByText('Home')).toBeTruthy()
  fireEvent.click(screen.getByRole('button', { name: 'Download data from Team' }))
  await waitFor(() => expect(sent(calls, 'POST', '/api/workspaces/2/export')).toHaveLength(1))
  await waitFor(() => expect(assign).toHaveBeenCalledWith('/api/workspaces/2/export/y'))
  expect(sent(calls, 'POST', '/api/workspaces/1/export')).toHaveLength(0)
  expect(screen.getByLabelText('Your password')).toBeTruthy()
  screen.getByText(/count toward the same few exports an hour/)
})

test('the export buttons may wrap a long workspace name so they fit a narrow screen', () => {
  const css = readFileSync(join(__dirname, 'Settings.css'), 'utf8')
  const rule = css.match(/\.settings-export-button\s*\{([^}]*)\}/)?.[1] ?? ''
  expect(rule).toMatch(/white-space:\s*normal/)
  expect(rule).toMatch(/max-inline-size:\s*100%/)
  expect(rule).toMatch(/block-size:\s*auto/)
})

test('the export copy lists what an export holds', () => {
  const en = JSON.parse(readFileSync(join(__dirname, '../i18n/locales/en.json'), 'utf8')) as {
    settings: { delete: { exportScope: string } }
  }
  for (const word of ['desk layouts', 'personal skills', 'photos are listed, not included']) {
    expect(en.settings.delete.exportScope).toContain(word)
  }
})

test('the answer arriving after another account signed in here, in another tab, erases only the deleted account’s drafts', async () => {
  claimDrafts(1)
  writeState('taskto:message:1:c1', 'the leaver’s unsent text')
  fakeFetch({
    'GET /api/me/deletion': { body: status() },
    'POST /api/me/deletion': () => {
      writeState('taskto:drafts-of', '2')
      writeState('taskto:message:2:c1', 'the other account’s unsent text')
      return { status: 202, body: { purge_at: '2026-12-08T10:00:00.000Z' } }
    },
  })
  const lost = vi.fn()
  window.addEventListener(SESSION_LOST, lost)
  render(<SettingsPage me={me(false)} workspace={plain} tab="data" />)
  fireEvent.click(await screen.findByRole('button', { name: 'Delete my account…' }))
  const form = await screen.findByRole('form', { name: 'Delete your account' })
  fireEvent.change(within(form).getByLabelText('Your password'), { target: { value: 'fake-test-password' } })
  fireEvent.click(within(form).getByRole('button', { name: 'Delete my account' }))
  await waitFor(() => expect(lost).toHaveBeenCalled())
  expect(readState('taskto:message:1:c1')).toBeNull()
  expect(readState('taskto:message:2:c1')).toBe('the other account’s unsent text')
  expect(readState('taskto:drafts-of')).toBe('2')
  window.removeEventListener(SESSION_LOST, lost)
})

test('an account with two-factor sign-in sends its code too, and a wrong password is shown and nothing ends', async () => {
  const calls = fakeFetch({
    'GET /api/me/deletion': { body: status({ two_factor: true }) },
    'POST /api/me/deletion': { status: 403, body: { error: 'x', code: 'wrong_password' } },
  })
  const lost = vi.fn()
  window.addEventListener(SESSION_LOST, lost)
  render(<SettingsPage me={me(false)} workspace={plain} tab="data" />)
  fireEvent.click(await screen.findByRole('button', { name: 'Delete my account…' }))
  const form = await screen.findByRole('form', { name: 'Delete your account' })
  fireEvent.change(within(form).getByLabelText('Your password'), { target: { value: 'wrong-password-here' } })
  fireEvent.change(within(form).getByLabelText('Two-factor code or recovery code'), { target: { value: '123456' } })
  fireEvent.click(within(form).getByRole('button', { name: 'Delete my account' }))
  await screen.findByRole('alert')
  expect(sent(calls, 'POST', '/api/me/deletion')[0].body).toEqual({ password: 'wrong-password-here', code: '123456' })
  expect(lost).not.toHaveBeenCalled()
  expect(peekDeletion()).toBeNull()
  window.removeEventListener(SESSION_LOST, lost)
})

test('a deletion refused because its session ended already, in another tab, ends the session of this account only and remembers no date', async () => {
  fakeFetch({
    'GET /api/me/deletion': { body: status() },
    'POST /api/me/deletion': { status: 401, body: { error: 'log in first', code: 'not_logged_in' } },
  })
  const lost = vi.fn()
  window.addEventListener(SESSION_LOST, lost)
  render(<SettingsPage me={me(false)} workspace={plain} tab="data" />)
  fireEvent.click(await screen.findByRole('button', { name: 'Delete my account…' }))
  const form = await screen.findByRole('form', { name: 'Delete your account' })
  fireEvent.change(within(form).getByLabelText('Your password'), { target: { value: 'fake-test-password' } })
  fireEvent.click(within(form).getByRole('button', { name: 'Delete my account' }))
  await waitFor(() => expect(lost).toHaveBeenCalled())
  expect((lost.mock.calls[0][0] as CustomEvent).detail).toEqual({ user: 1 })
  expect(peekDeletion()).toBeNull()
  window.removeEventListener(SESSION_LOST, lost)
})

test('the only admin of a workspace is told which, and can not start', async () => {
  fakeFetch({
    'GET /api/me/deletion': {
      body: status({ blockers: [{ workspace_id: 1, workspace: 'Home', operator: true }] }),
    },
  })
  render(<SettingsPage me={me(true)} workspace={admin} tab="data" />)
  fireEvent.click(await screen.findByRole('button', { name: 'Delete my account…' }))
  await screen.findByText(/You are the only admin of Home, which runs this server/)
  const form = screen.getByRole('form', { name: 'Delete your account' })
  expect((within(form).getByRole('button', { name: 'Delete my account' }) as HTMLButtonElement).disabled).toBe(true)
})

test('an account with no password needs a recent sign-in, and then sends no password', async () => {
  let fresh = false
  const calls = fakeFetch({
    'GET /api/me/deletion': () => ({ body: status({ method: 'fresh_login', fresh }) }),
    'POST /api/me/deletion': { status: 202, body: { purge_at: '2026-12-08T10:00:00.000Z' } },
  })
  const view = render(<SettingsPage me={me(false)} workspace={plain} tab="data" />)
  fireEvent.click(await screen.findByRole('button', { name: 'Delete my account…' }))
  await screen.findByText(/Sign in again with your provider/)
  expect(screen.queryByRole('form', { name: 'Delete your account' })).toBeNull()
  view.unmount()

  fresh = true
  render(<SettingsPage me={me(false)} workspace={plain} tab="data" />)
  fireEvent.click(await screen.findByRole('button', { name: 'Delete my account…' }))
  const form = await screen.findByRole('form', { name: 'Delete your account' })
  expect(within(form).queryByLabelText('Your password')).toBeNull()
  fireEvent.click(within(form).getByRole('button', { name: 'Delete my account' }))
  await waitFor(() => expect(sent(calls, 'POST', '/api/me/deletion')).toHaveLength(1))
  expect(sent(calls, 'POST', '/api/me/deletion')[0].body).toEqual({})
})

const member = (over: Partial<Member>): Member => ({
  id: 2,
  email: 'alice@example.com',
  name: 'Alice',
  role: 'member',
  joined_at: '2026-11-02T00:00:00.000Z',
  disabled: false,
  deletion_at: null,
  ...over,
})

test('an admin has no action that deletes a member’s account: only the person deletes theirs', async () => {
  const people = [
    member({ id: 1, name: 'Owner', email: 'owner@example.com', role: 'admin' }),
    member({}),
    member({ id: 3, name: 'Bob', email: 'bob@example.com', disabled: true, deletion_at: '2026-12-08T10:00:00.000Z' }),
  ]
  const calls = fakeFetch({
    'GET /api/workspaces/1/members': { body: { members: people } },
    'GET /api/workspaces/1/invites': { body: { invites: [] } },
    'GET /api/login/methods': { body: { password: true } },
  })
  render(<SettingsPage me={me(false)} workspace={admin} tab="members" />)
  await screen.findByText('alice@example.com')

  fireEvent.click(screen.getByRole('button', { name: 'More actions for Alice' }))
  expect(screen.getByRole('menuitem', { name: 'Remove from workspace' })).toBeTruthy()
  expect(screen.queryByRole('menuitem', { name: /Delete account/ })).toBeNull()
  fireEvent.keyDown(screen.getByRole('menuitem', { name: 'Remove from workspace' }), { key: 'Escape' })
  const row = screen.getByText('bob@example.com').closest('tr') as HTMLElement
  await within(row).findByText(/Deleting on/)
  fireEvent.click(screen.getByRole('button', { name: 'More actions for Bob' }))
  expect(screen.queryByRole('menuitem', { name: /Delete account/ })).toBeNull()
  expect(screen.queryByRole('menuitem', { name: 'Enable' })).toBeNull()
  expect(screen.queryByRole('menuitem', { name: 'Disable account' })).toBeNull()
  expect(screen.queryByRole('heading', { name: 'Accounts waiting to be deleted' })).toBeNull()
  expect(sent(calls, 'GET', '/api/workspaces/1/account-deletions')).toHaveLength(0)
  expect(calls.filter((c) => c.path.endsWith('/deletion'))).toHaveLength(0)
})

test('an operator sees every account waiting to be deleted and cancels one', async () => {
  let pending: PendingDeletion[] = [
    {
      user: { id: 2, email: 'alice@example.com', name: 'Alice' },
      requested_at: '2026-11-24T10:00:00.000Z',
      purge_at: '2026-12-08T10:00:00.000Z',
      purging: false,
    },
    {
      user: { id: 3, email: 'bob@example.com', name: 'Bob' },
      requested_at: '2026-11-01T10:00:00.000Z',
      purge_at: '2026-11-15T10:00:00.000Z',
      purging: true,
    },
  ]
  const calls = fakeFetch({
    'GET /api/workspaces/1/members': {
      body: { members: [member({ id: 1, name: 'Owner', email: 'owner@example.com', role: 'admin' })] },
    },
    'GET /api/workspaces/1/invites': { body: { invites: [] } },
    'GET /api/login/methods': { body: { password: true } },
    'GET /api/workspaces/1/account-deletions': () => ({ body: { deletions: pending } }),
    'DELETE /api/workspaces/1/account-deletions/2': () => {
      pending = pending.filter((p) => p.user.id !== 2)
      return { status: 204 }
    },
  })
  render(<SettingsPage me={me(true)} workspace={admin} tab="members" />)
  const list = await screen.findByRole('list', { name: 'Accounts waiting to be deleted' })
  const alice = within(list).getByText('Alice').closest('li') as HTMLElement
  const bob = within(list).getByText('Bob').closest('li') as HTMLElement
  expect(within(alice).getByText(/Purged on/)).toBeTruthy()
  expect(within(bob).getByText(/Being purged now/)).toBeTruthy()
  expect(within(bob).queryByRole('button')).toBeNull()

  fireEvent.click(within(alice).getByRole('button', { name: 'Cancel deletion Alice' }))
  expect(sent(calls, 'DELETE', '/api/workspaces/1/account-deletions/2')).toHaveLength(0)
  await answer('Yes, cancel it')
  await waitFor(() => expect(sent(calls, 'DELETE', '/api/workspaces/1/account-deletions/2')).toHaveLength(1))
  await waitFor(() => expect(within(list).queryByText('Alice')).toBeNull())
})
