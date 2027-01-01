// @vitest-environment jsdom

import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'
import { App } from '../App'
import type {
  Consent,
  HomeView,
  Me,
  ProviderAccount,
  SearchSettings,
  Space,
  SpaceMember,
  Token,
  Workspace,
} from '../api'
import { AssistantConsentPage } from '../auth/AssistantConsentPage'
import { setPreferences } from '../i18n'
import { beginSession, endSession, resetSession } from '../session'
import { type Call, fakeFetch } from '../test/fakes'
import { answer, chooseFromMenu } from '../test/ui'
import { resetToasts } from '../ui/Toast'
import { AssistantGrant, restricted } from './AssistantGrant'
import { SettingsPage } from './SettingsPage'

const me: Me = {
  user: { id: 1, email: 'owner@example.com', name: 'Owner' },
  workspaces: [{ id: 1, name: 'Home', role: 'admin' }],
  can_create_workspace: false,
  has_password: true,
  password_login: true,
  is_operator: false,
}
const admin: Workspace = { id: 1, name: 'Home', role: 'admin' }
const member: Workspace = { id: 1, name: 'Home', role: 'member' }

const people = [
  { id: 1, email: 'owner@example.com', name: 'Owner', role: 'admin', joined_at: '2026-11-01T00:00:00.000Z' },
  { id: 2, email: 'alice@example.com', name: 'Alice', role: 'member', joined_at: '2026-11-02T00:00:00.000Z' },
  { id: 3, email: 'bob@example.com', name: 'Bob', role: 'member', joined_at: '2026-11-03T00:00:00.000Z' },
]

const sent = (calls: Call[], method: string, path: string) =>
  calls.filter((c) => c.method === method && c.path === path).map((c) => c.body ?? null)

beforeEach(() => {
  window.history.replaceState(null, '', '/')
  localStorage.clear()
})
afterEach(() => {
  cleanup()
  resetSession()
  act(() => resetToasts())
  vi.unstubAllGlobals()
})

const emptyHome: HomeView = {
  built_ins: [],
  widgets: [],
  pins: [],
  hidden: [],
  limits: { widgets: 24, pins: 20 },
}

test('an invite link creates the account and opens the workspace, without the token in the URL', async () => {
  window.history.replaceState(null, '', '/invite#fake-invite-token')
  const calls = fakeFetch({
    'GET /api/setup': { body: { needed: false } },
    'GET /api/me': { status: 401, body: { error: 'not logged in' } },
    'POST /api/invites/accept': {
      status: 201,
      body: {
        user: { id: 5, email: 'new@example.com', name: 'New' },
        workspaces: [{ id: 7, name: 'Team', role: 'member' }],
      },
    },
    'GET /api/workspaces/7/home': { body: emptyHome },
    'GET /api/workspaces/7/home/available': { body: { apps: [] } },
  })
  render(<App />)
  await screen.findByRole('heading', { name: 'Join a workspace' })
  fireEvent.change(screen.getByLabelText('Your name'), { target: { value: 'New' } })
  fireEvent.change(screen.getByLabelText('Password'), { target: { value: 'fake-password-123' } })
  fireEvent.click(screen.getByRole('button', { name: 'Create the account' }))
  const library = await screen.findByRole('link', { name: 'Open Files & Docs' })
  expect(sent(calls, 'POST', '/api/invites/accept')).toEqual([
    { token: 'fake-invite-token', name: 'New', password: 'fake-password-123' },
  ])
  expect(window.location.pathname).toBe('/w/7/home')
  expect(library.getAttribute('href')).toBe('/w/7/knowledge')
  expect(window.location.hash).toBe('')
})

test('an invited person with an account signs in, then joins', async () => {
  window.history.replaceState(null, '', '/invite#fake-invite-token')
  const joined: Me = {
    user: { id: 2, email: 'alice@example.com', name: 'Alice' },
    workspaces: [
      { id: 1, name: 'Home', role: 'member' },
      { id: 7, name: 'Team', role: 'member' },
    ],
    can_create_workspace: false,
    has_password: true,
    password_login: true,
    is_operator: false,
  }
  const calls = fakeFetch({
    'GET /api/setup': { body: { needed: false } },
    'GET /api/me': { status: 401, body: { error: 'not logged in' } },
    'POST /api/invites/accept': (call) =>
      (call.body as { name?: string }).name
        ? {
            status: 409,
            body: {
              error: 'an account with this email exists: log in, then accept the invite',
              code: 'invite_account_exists',
            },
          }
        : { body: joined },
    'POST /api/login': { body: { ...joined, workspaces: [joined.workspaces[0]] } },
    'GET /api/workspaces/7/home': { body: emptyHome },
    'GET /api/workspaces/7/home/available': { body: { apps: [] } },
  })
  render(<App />)
  fireEvent.change(await screen.findByLabelText('Your name'), { target: { value: 'Alice' } })
  fireEvent.change(screen.getByLabelText('Password'), { target: { value: 'fake-password-123' } })
  fireEvent.click(screen.getByRole('button', { name: 'Create the account' }))
  await screen.findByRole('heading', { name: 'Sign in to join' })
  expect(screen.getByRole('alert').textContent).toMatch(/sign in, then accept/)
  fireEvent.change(screen.getByLabelText('Email'), { target: { value: 'alice@example.com' } })
  fireEvent.change(screen.getByLabelText('Password'), { target: { value: 'fake-password-456' } })
  fireEvent.click(screen.getByRole('button', { name: 'Sign in and join' }))
  const library = await screen.findByRole('link', { name: 'Open Files & Docs' })
  expect(sent(calls, 'POST', '/api/login')).toEqual([{ email: 'alice@example.com', password: 'fake-password-456' }])
  expect(sent(calls, 'POST', '/api/invites/accept').at(-1)).toEqual({ token: 'fake-invite-token' })
  expect(window.location.pathname).toBe('/w/7/home')
  expect(library.getAttribute('href')).toBe('/w/7/knowledge')
})

test('signed in, an invite joins the new workspace and goes to it', async () => {
  window.history.replaceState(null, '', '/invite#fake-invite-token')
  const calls = fakeFetch({
    'GET /api/setup': { body: { needed: false } },
    'GET /api/me': { body: me },
    'POST /api/invites/accept': {
      body: { ...me, workspaces: [...me.workspaces, { id: 9, name: 'Club', role: 'member' }] },
    },
    'GET /api/workspaces/9/home': { body: emptyHome },
    'GET /api/workspaces/9/home/available': { body: { apps: [] } },
  })
  render(<App />)
  expect((await screen.findByText('owner@example.com')).tagName).toBe('STRONG')
  fireEvent.click(screen.getByRole('button', { name: 'Join the workspace' }))
  const library = await screen.findByRole('link', { name: 'Open Files & Docs' })
  expect(sent(calls, 'POST', '/api/invites/accept')).toEqual([{ token: 'fake-invite-token' }])
  expect(window.location.pathname).toBe('/w/9/home')
  expect(library.getAttribute('href')).toBe('/w/9/knowledge')
})

test('members see only the Settings area, an admin tab of theirs going to its first tab; admins see the workspace admin tabs in their own area', async () => {
  fakeFetch({
    'GET /api/workspaces/1/providers': { body: { providers: [] } },
    'GET /api/me/providers': { body: { providers: [] } },
  })
  render(<SettingsPage me={me} workspace={member} tab="members" />)
  const tabs = screen.getByRole('navigation', { name: 'Settings' })
  expect(
    within(tabs)
      .getAllByRole('link')
      .map((a) => a.textContent),
  ).toEqual([
    'Profile',
    'Security',
    'Your data and account',
    'Notification settings',
    'Chat defaults',
    'Memory',
    'AI and voice',
    'Personal keys',
    'Cloud files',
    'Your search',
    'Your storage',
    'Install the app',
    'About',
  ])
  expect(
    within(tabs)
      .getAllByRole('list')
      .map(
        (l) =>
          l.getAttribute('aria-labelledby') &&
          document.getElementById(l.getAttribute('aria-labelledby') ?? '')?.textContent,
      ),
  ).toEqual(['Account', 'Agent, files and notifications', 'Help'])
  expect(within(tabs).getByRole('link', { name: 'Profile' }).getAttribute('aria-current')).toBe('page')
  await waitFor(() => expect(window.location.pathname).toBe('/w/1/settings/profile'))
  cleanup()
  fakeFetch({
    'GET /api/workspaces/1/members': { body: { members: people } },
    'GET /api/workspaces/1/invites': { body: { invites: [] } },
  })
  render(<SettingsPage me={me} workspace={admin} tab="members" />)
  expect(
    within(screen.getByRole('navigation', { name: 'Workspace admin' }))
      .getAllByRole('link')
      .map((a) => [a.textContent, a.getAttribute('href')]),
  ).toEqual([
    ['General', '/w/1/admin/general'],
    ['Members', '/w/1/admin/members'],
    ['Team spaces', '/w/1/admin/spaces'],
    ['Audit log', '/w/1/admin/audit'],
    ['Routines', '/w/1/admin/routines'],
    ['Workspace export', '/w/1/admin/export'],
    ['Starter packs', '/w/1/admin/starter-packs'],
    ['AI and voice', '/w/1/admin/providers'],
    ['This workspace’s search', '/w/1/admin/search'],
    ['This workspace’s storage', '/w/1/admin/storage'],
    ['Agent policy', '/w/1/admin/agent-policy'],
    ['Adoption', '/w/1/admin/adoption'],
    ['Outside services', '/w/1/admin/integrations'],
  ])
  await screen.findByText('alice@example.com')
})

test('admins set the workspace’s default language, which members without a pick get', async () => {
  const calls = fakeFetch({
    'PATCH /api/workspaces/1': (call) => ({ body: { ...admin, ...(call.body as object) } }),
  })
  vi.spyOn(navigator, 'languages', 'get').mockReturnValue(['fr-FR'])
  render(<SettingsPage me={me} workspace={admin} area="admin" />)
  const language = await screen.findByRole('combobox', { name: 'Default language' })
  expect((language as HTMLSelectElement).value).toBe('en')
  expect(
    within(language)
      .getAllByRole('option')
      .map((o) => o.textContent),
  ).toEqual(['English', 'Português (Brasil)'])
  fireEvent.change(language, { target: { value: 'pt-BR' } })
  fireEvent.click(screen.getByRole('button', { name: 'Save' }))
  await screen.findByText('Salvo.')
  expect(screen.getByRole('heading', { name: 'Geral' })).toBeTruthy()
  expect(sent(calls, 'PATCH', '/api/workspaces/1')).toEqual([{ locale: 'pt-BR' }])
  fireEvent.change(screen.getByRole('combobox', { name: 'Idioma padrão' }), { target: { value: 'en' } })
  fireEvent.click(screen.getByRole('button', { name: 'Salvar' }))
  await screen.findByText('Saved.')
  expect(sent(calls, 'PATCH', '/api/workspaces/1')).toEqual([{ locale: 'pt-BR' }, { locale: '' }])
  vi.restoreAllMocks()
  await act(() => setPreferences({ workspace: null }))
})

test('a default language saved after the tab went (the session ended) changes nothing and says nothing', async () => {
  let answer: () => void = () => {}
  fakeFetch({
    'PATCH /api/workspaces/1': () =>
      new Promise((done) => {
        answer = () => done({ body: { ...admin, locale: 'pt-BR' } })
      }),
  })
  vi.spyOn(navigator, 'languages', 'get').mockReturnValue(['fr-FR'])
  const lang = document.documentElement.lang
  const { unmount } = render(<SettingsPage me={me} workspace={admin} area="admin" />)
  fireEvent.change(await screen.findByRole('combobox', { name: 'Default language' }), { target: { value: 'pt-BR' } })
  fireEvent.click(screen.getByRole('button', { name: 'Save' }))
  unmount()
  await act(async () => {
    answer()
    await new Promise((r) => setTimeout(r, 200))
  })
  expect(document.documentElement.lang).toBe(lang)
  expect(screen.queryByText(/^(Salvo|Saved)\.$/)).toBeNull()
  vi.restoreAllMocks()
})

test('admins invite, change roles, remove members and withdraw invites', async () => {
  let invites = [
    {
      id: 4,
      email: 'pending@example.com',
      role: 'member',
      created_at: '2026-11-10T00:00:00.000Z',
      expires_at: '2026-11-17T00:00:00.000Z',
    },
  ]
  const calls = fakeFetch({
    'GET /api/workspaces/1/members': { body: { members: people } },
    'GET /api/workspaces/1/invites': () => ({ body: { invites } }),
    'PATCH /api/workspaces/1/members/2': { status: 204 },
    'DELETE /api/workspaces/1/members/3': { status: 204 },
    'POST /api/workspaces/1/invites': (call) => {
      const made = {
        id: 5,
        ...(call.body as { email: string; role: string }),
        created_at: '2026-11-18T00:00:00.000Z',
        expires_at: '2026-11-25T00:00:00.000Z',
      }
      invites = [...invites, made]
      return { status: 201, body: { ...made, token: 'fake-invite-token' } }
    },
    'DELETE /api/workspaces/1/invites/4': { status: 204 },
  })
  render(<SettingsPage me={me} workspace={admin} tab="members" />)

  expect((await screen.findByLabelText('Role of Owner')).hasAttribute('disabled')).toBe(true)
  expect(screen.queryByRole('button', { name: 'More actions for Owner' })).toBeNull()

  fireEvent.change(screen.getByLabelText('Role of Alice'), { target: { value: 'admin' } })
  expect(sent(calls, 'PATCH', '/api/workspaces/1/members/2')).toEqual([])
  await answer('Cancel')
  expect((screen.getByLabelText('Role of Alice') as HTMLSelectElement).value).toBe('member')
  expect(sent(calls, 'PATCH', '/api/workspaces/1/members/2')).toEqual([])
  fireEvent.change(screen.getByLabelText('Role of Alice'), { target: { value: 'admin' } })
  await answer('Make admin')
  await waitFor(() => expect(sent(calls, 'PATCH', '/api/workspaces/1/members/2')).toEqual([{ role: 'admin' }]))

  chooseFromMenu('More actions for Bob', 'Remove from workspace')
  expect(sent(calls, 'DELETE', '/api/workspaces/1/members/3')).toEqual([])
  expect(within(await screen.findByRole('alertdialog')).getByText('Remove Bob from the workspace?')).toBeTruthy()
  await answer('Remove member')
  await waitFor(() => expect(sent(calls, 'DELETE', '/api/workspaces/1/members/3')).toHaveLength(1))

  fireEvent.change(screen.getByLabelText('Email'), { target: { value: 'new@example.com' } })
  fireEvent.change(screen.getByLabelText('Role'), { target: { value: 'admin' } })
  fireEvent.click(screen.getByRole('button', { name: 'Invite' }))
  const link = (await screen.findByLabelText('Invite link')) as HTMLInputElement
  expect(link.value).toBe(`${window.location.origin}/invite#fake-invite-token`)
  expect(sent(calls, 'POST', '/api/workspaces/1/invites')).toEqual([{ email: 'new@example.com', role: 'admin' }])
  await within(screen.getByRole('list', { name: 'Pending invites' })).findByText('new@example.com')

  fireEvent.click(screen.getByRole('button', { name: 'Withdraw the invite for pending@example.com' }))
  await answer('Withdraw invite')
  await waitFor(() => expect(sent(calls, 'DELETE', '/api/workspaces/1/invites/4')).toHaveLength(1))
})

test('admins make a password reset link for a member, shown once, never for themselves', async () => {
  const calls = fakeFetch({
    'GET /api/workspaces/1/members': { body: { members: people } },
    'GET /api/workspaces/1/invites': { body: { invites: [] } },
    'GET /api/workspaces/1/scim/token': { body: { token: 'not set' } },
    'GET /api/workspaces/1/directory': { body: { connection: 'not set', id: '', redirect_uri: '' } },
    'POST /api/workspaces/1/members/2/password-reset': {
      status: 201,
      body: { token: 'fake-reset-token', expires_at: '2026-11-20T00:00:00.000Z' },
    },
  })
  render(<SettingsPage me={me} workspace={admin} tab="members" />)
  await screen.findByText('alice@example.com')
  expect(screen.queryByRole('button', { name: 'More actions for Owner' })).toBeNull()
  chooseFromMenu('More actions for Alice', 'Create password reset link')
  await answer('Create password reset link')
  const link = (await screen.findByLabelText('Password reset link')) as HTMLInputElement
  expect(link.value).toBe(`${window.location.origin}/reset-password#fake-reset-token`)
  expect(sent(calls, 'POST', '/api/workspaces/1/members/2/password-reset')).toEqual([null])
  await waitFor(() =>
    expect(
      screen
        .queryAllByRole('status')
        .map((node) => node.textContent)
        .join(' '),
    ).toContain('alice@example.com'),
  )
})

test('with password login off, a member has no reset link action', async () => {
  fakeFetch({
    'GET /api/workspaces/1/members': { body: { members: people } },
    'GET /api/workspaces/1/invites': { body: { invites: [] } },
    'GET /api/login/methods': { body: { password: false, sso: [{ id: 'authentik', name: 'Authentik' }] } },
  })
  render(<SettingsPage me={me} workspace={admin} tab="members" />)
  await screen.findByText('alice@example.com')
  await waitFor(() => expect(screen.queryByRole('button', { name: 'Password reset link for Alice' })).toBeNull())
  fireEvent.click(screen.getByRole('button', { name: 'More actions for Alice' }))
  expect(screen.queryByRole('menuitem', { name: 'Create password reset link' })).toBeNull()
  expect(screen.getByRole('menuitem', { name: 'Remove from workspace' })).toBeTruthy()
})

test('no reset link action until password login is confirmed, nor when the check fails', async () => {
  let reply: (v: { status: number; body: unknown }) => void = () => {}
  const pending = new Promise<{ status: number; body: unknown }>((resolve) => {
    reply = resolve
  })
  fakeFetch({
    'GET /api/workspaces/1/members': { body: { members: people } },
    'GET /api/workspaces/1/invites': { body: { invites: [] } },
    'GET /api/login/methods': () => pending,
  })
  render(<SettingsPage me={me} workspace={admin} tab="members" />)
  await screen.findByText('alice@example.com')
  fireEvent.click(screen.getByRole('button', { name: 'More actions for Alice' }))
  expect(screen.queryByRole('menuitem', { name: 'Create password reset link' })).toBeNull()
  fireEvent.keyDown(screen.getByRole('menu'), { key: 'Escape' })
  await act(async () => reply({ status: 503, body: { error: 'down' } }))
  fireEvent.click(screen.getByRole('button', { name: 'More actions for Alice' }))
  expect(screen.queryByRole('menuitem', { name: 'Create password reset link' })).toBeNull()
  expect(screen.getByRole('menuitem', { name: 'Remove from workspace' })).toBeTruthy()
})

test('an admin’s refused reset link says why', async () => {
  fakeFetch({
    'GET /api/workspaces/1/members': { body: { members: people } },
    'GET /api/workspaces/1/invites': { body: { invites: [] } },
    'GET /api/workspaces/1/scim/token': { body: { token: 'not set' } },
    'GET /api/workspaces/1/scim/mappings': { body: { groups: [] } },
    'GET /api/workspaces/1/spaces?all=true': { body: { spaces: [] } },
    'GET /api/workspaces/1/directory': { body: { connection: 'not set', id: '', redirect_uri: '' } },
    'POST /api/workspaces/1/members/3/password-reset': {
      status: 403,
      body: { error: 'this member also belongs to a workspace you aren’t an admin of', code: 'reset_elsewhere' },
    },
  })
  render(<SettingsPage me={me} workspace={admin} tab="members" />)
  await screen.findByText('bob@example.com')
  chooseFromMenu('More actions for Bob', 'Create password reset link')
  await answer('Create password reset link')
  expect((await screen.findByRole('alert')).textContent).toContain('workspace you don’t administer')
  expect(screen.queryByLabelText('Password reset link')).toBeNull()
})

test('everyone changes their own password with the current one; a wrong one is said, not a sign-out', async () => {
  const calls = fakeFetch({
    'GET /api/me/two-factor': { body: { enabled: false, recovery_codes_left: 0 } },
    'POST /api/me/password': (call) =>
      (call.body as { current_password: string }).current_password === 'fake-current-password'
        ? { status: 204 }
        : { status: 403, body: { error: 'the current password is wrong', code: 'wrong_password' } },
  })
  const lost = vi.fn()
  window.addEventListener('taskto:session-lost', lost)
  render(<SettingsPage me={me} workspace={member} tab="password" />)
  const fill = (current: string, next: string, again: string) => {
    fireEvent.change(screen.getByLabelText('Current password'), { target: { value: current } })
    fireEvent.change(screen.getByLabelText('New password'), { target: { value: next } })
    fireEvent.change(screen.getByLabelText('New password again'), { target: { value: again } })
  }
  fill('fake-current-password', 'fake-new-password', 'fake-other-password')
  const again = screen.getByLabelText('New password again')
  expect(again.getAttribute('aria-invalid')).toBe('true')
  expect(document.getElementById(again.getAttribute('aria-describedby') ?? '')?.textContent).toBe(
    'The new passwords don’t match.',
  )
  expect((screen.getByRole('button', { name: 'Change the password' }) as HTMLButtonElement).disabled).toBe(true)

  fill('not-the-password', 'fake-new-password', 'fake-new-password')
  fireEvent.click(screen.getByRole('button', { name: 'Change the password' }))
  expect((await screen.findByRole('alert')).textContent).toBe('The current password is wrong.')
  expect(lost).not.toHaveBeenCalled()

  fill('fake-current-password', 'fake-new-password', 'fake-new-password')
  fireEvent.click(screen.getByRole('button', { name: 'Change the password' }))
  expect(await screen.findByText(/your other sessions are signed out/)).toBeTruthy()
  expect(sent(calls, 'POST', '/api/me/password')).toEqual([
    { current_password: 'not-the-password', new_password: 'fake-new-password' },
    { current_password: 'fake-current-password', new_password: 'fake-new-password' },
  ])
  expect((screen.getByLabelText('Current password') as HTMLInputElement).value).toBe('')
  window.removeEventListener('taskto:session-lost', lost)
})

test('a reset link sets the password and signs in, without the token in the URL', async () => {
  window.history.replaceState(null, '', '/reset-password#fake-reset-token')
  const calls = fakeFetch({
    'GET /api/setup': { body: { needed: false } },
    'POST /api/password-reset': {
      body: {
        user: { id: 2, email: 'alice@example.com', name: 'Alice' },
        workspaces: [{ id: 1, name: 'Home', role: 'member' }],
      },
    },
    'GET /api/workspaces/1/conversations': { body: { conversations: [] } },
  })
  render(<App />)
  await screen.findByRole('heading', { name: 'Set a new password' })
  fireEvent.change(screen.getByLabelText('New password'), { target: { value: 'fake-new-password' } })
  fireEvent.change(screen.getByLabelText('New password again'), { target: { value: 'fake-typo-password' } })
  const again = screen.getByLabelText('New password again')
  expect(again.getAttribute('aria-invalid')).toBe('true')
  const described = (again.getAttribute('aria-describedby') ?? '').split(' ').map((id) => document.getElementById(id))
  expect(described.map((el) => el?.textContent ?? '').join(' ')).toContain('The passwords don’t match.')
  fireEvent.change(screen.getByLabelText('New password again'), { target: { value: 'fake-new-password' } })
  fireEvent.click(screen.getByRole('button', { name: 'Set the password' }))
  await screen.findByRole('navigation', { name: 'Sections' })
  expect(sent(calls, 'POST', '/api/password-reset')).toEqual([
    { token: 'fake-reset-token', password: 'fake-new-password' },
  ])
  expect(window.location.pathname).not.toBe('/reset-password')
  expect(window.location.hash).toBe('')
})

test('the password tab, a reset link and the reset screen follow the language', async () => {
  await act(() => setPreferences({ user: 'pt-BR' }))
  fakeFetch({
    'GET /api/workspaces/1/members': { body: { members: people } },
    'GET /api/workspaces/1/invites': { body: { invites: [] } },
    'POST /api/workspaces/1/members/2/password-reset': {
      status: 201,
      body: { token: 'fake-reset-token', expires_at: '2026-11-20T12:00:00.000Z' },
    },
  })
  render(<SettingsPage me={me} workspace={member} tab="password" />)
  expect(screen.getByRole('heading', { name: 'Segurança' })).toBeTruthy()
  expect(screen.getByLabelText('Senha atual')).toBeTruthy()
  expect(screen.getByRole('button', { name: 'Alterar a senha' })).toBeTruthy()
  cleanup()

  render(<SettingsPage me={me} workspace={admin} tab="members" />)
  await screen.findByText('alice@example.com')
  chooseFromMenu('Mais ações para Alice', 'Criar link para redefinir senha')
  await answer('Criar link para redefinir senha')
  const notice = await screen.findByText(/Envie este link para/)
  expect(notice.querySelector('strong')?.textContent).toBe('Alice')
  expect(notice.textContent).toContain('(alice@example.com)')
  expect(notice.textContent).toContain('2026')
  expect(screen.getByLabelText('Link de redefinição de senha')).toBeTruthy()
  cleanup()

  window.history.replaceState(null, '', '/reset-password#fake-reset-token')
  fakeFetch({ 'GET /api/setup': { body: { needed: false } } })
  render(<App />)
  expect(await screen.findByRole('heading', { name: 'Defina uma nova senha' })).toBeTruthy()
  expect(screen.getByLabelText('Repita a nova senha')).toBeTruthy()
  await act(() => setPreferences({ user: null }))
})

test('a used or expired reset link says so', async () => {
  window.history.replaceState(null, '', '/reset-password#fake-used-token')
  fakeFetch({
    'GET /api/setup': { body: { needed: false } },
    'POST /api/password-reset': {
      status: 404,
      body: { error: 'the reset link is unknown, used or expired: ask an admin for a new one', code: 'reset_invalid' },
    },
  })
  render(<App />)
  fireEvent.change(await screen.findByLabelText('New password'), { target: { value: 'fake-new-password' } })
  fireEvent.change(screen.getByLabelText('New password again'), { target: { value: 'fake-new-password' } })
  fireEvent.click(screen.getByRole('button', { name: 'Set the password' }))
  expect((await screen.findByRole('alert')).textContent).toContain('ask a workspace admin for a new one')
})

test('admins create, rename and archive team spaces, and manage who is in them', async () => {
  const team: Space = {
    id: 4,
    workspace_id: 1,
    kind: 'shared',
    name: 'Team',
    archived_at: null,
    access: 'none',
  }
  let spaces: Space[] = [
    { id: 2, workspace_id: 1, kind: 'private', name: 'Private', archived_at: null, role: 'owner', access: 'write' },
    team,
  ]
  let teamMembers: SpaceMember[] = [{ id: 2, email: 'alice@example.com', name: 'Alice', role: 'editor', added_at: '' }]
  const calls = fakeFetch({
    'GET /api/workspaces/1/spaces?all=true': () => ({ body: { spaces } }),
    'GET /api/workspaces/1/space-access-requests': {
      body: { requests: [{ space_id: 4, user_id: 3, name: 'Bob', email: 'bob@example.com', created_at: '' }] },
    },
    'GET /api/workspaces/1/members': { body: { members: people } },
    'GET /api/workspaces/1/spaces/4/members': () => ({ body: { members: teamMembers } }),
    'GET /api/workspaces/1/spaces/6/members': { body: { members: [] } },
    'POST /api/workspaces/1/spaces': (call) => {
      const made: Space = {
        ...team,
        id: 6,
        name: (call.body as { name: string }).name,
        role: 'editor',
        access: 'write',
      }
      spaces = [...spaces, made]
      return { status: 201, body: made }
    },
    'PATCH /api/workspaces/1/spaces/4': (call) => {
      const body = call.body as { name?: string; archived?: boolean }
      spaces = spaces.map((s) =>
        s.id === 4
          ? { ...s, ...(body.name ? { name: body.name } : {}), archived_at: body.archived ? '2026-11-18' : null }
          : s,
      )
      return { body: spaces.find((s) => s.id === 4) }
    },
    'POST /api/workspaces/1/spaces/4/members': (call) => {
      const b = call.body as { user_id: number; role: 'editor' | 'viewer' }
      const p = people.find((x) => x.id === b.user_id)
      if (p) teamMembers = [...teamMembers, { ...p, role: b.role, added_at: '' }]
      return { status: 204 }
    },
    'PATCH /api/workspaces/1/spaces/4/members/2': { status: 204 },
    'DELETE /api/workspaces/1/spaces/4/members/2': () => {
      teamMembers = teamMembers.filter((m) => m.id !== 2)
      return { status: 204 }
    },
  })
  render(<SettingsPage me={me} workspace={admin} tab="spaces" />)
  const list = await screen.findByRole('list', { name: 'Team spaces' })
  expect(within(list).queryByText('Private')).toBeNull()
  expect(within(list).getByText('You are not a member; you can still manage this space')).toBeTruthy()

  fireEvent.click(within(list).getByRole('button', { name: 'Manage Team' }))
  const panel = await screen.findByRole('dialog', { name: 'Team' })
  await within(panel).findByText('alice@example.com')
  expect(within(list).getByText('Access requests')).toBeTruthy()
  fireEvent.click(within(panel).getByRole('button', { name: 'Choose role' }))
  expect((within(panel).getByLabelText('Add a member') as HTMLSelectElement).value).toBe('3')
  expect((within(panel).getByLabelText('As') as HTMLSelectElement).value).toBe('viewer')

  fireEvent.change(within(panel).getByLabelText('Space role of Alice'), { target: { value: 'viewer' } })
  await answer('Change role')
  await waitFor(() =>
    expect(sent(calls, 'PATCH', '/api/workspaces/1/spaces/4/members/2')).toEqual([{ role: 'viewer' }]),
  )

  const who = within(panel).getByLabelText('Add a member') as HTMLSelectElement
  expect([...who.options].map((o) => o.textContent)).toEqual([
    'Choose…',
    'Owner (owner@example.com)',
    'Bob (bob@example.com)',
  ])
  fireEvent.change(who, { target: { value: '1' } })
  fireEvent.change(within(panel).getByLabelText('As'), { target: { value: 'viewer' } })
  fireEvent.click(within(panel).getByRole('button', { name: 'Add' }))
  await waitFor(() =>
    expect(sent(calls, 'POST', '/api/workspaces/1/spaces/4/members')).toEqual([{ user_id: 1, role: 'viewer' }]),
  )
  await within(panel).findByText('owner@example.com')

  fireEvent.click(within(panel).getByRole('button', { name: 'Remove Alice' }))
  await answer('Remove member')
  await waitFor(() => expect(within(panel).queryByText('alice@example.com')).toBeNull())

  fireEvent.change(within(panel).getByLabelText('Name'), { target: { value: 'Crew' } })
  fireEvent.click(within(panel).getByRole('button', { name: 'Rename' }))
  const crew = await screen.findByRole('dialog', { name: 'Crew' })
  fireEvent.click(within(crew).getByRole('button', { name: 'Archive' }))
  const archiving = await screen.findByRole('alertdialog', { name: 'Archive Crew? It becomes read-only.' })
  const describedBy = archiving.getAttribute('aria-describedby')
  expect(describedBy).toBeTruthy()
  expect(document.getElementById(describedBy ?? '')?.textContent).toMatch(/Links published from it stop working/)
  await answer('Archive space')
  await within(crew).findByRole('button', { name: 'Unarchive' })
  expect(sent(calls, 'PATCH', '/api/workspaces/1/spaces/4')).toEqual([{ name: 'Crew' }, { archived: true }])
  fireEvent.click(within(crew).getByRole('button', { name: 'Close' }))
  expect(await within(await screen.findByRole('list', { name: 'Team spaces' })).findByText('Archived')).toBeTruthy()

  fireEvent.change(screen.getByLabelText('Name of the new space'), { target: { value: 'Garden' } })
  fireEvent.click(screen.getByRole('button', { name: 'Create' }))
  await screen.findByRole('dialog', { name: 'Garden' })
  expect(sent(calls, 'POST', '/api/workspaces/1/spaces')).toEqual([{ name: 'Garden' }])
})

const account = (over: Partial<ProviderAccount>): ProviderAccount => ({
  id: 4,
  scope: 'workspace',
  provider: 'ws1-gateway',
  name: 'gateway',
  display_name: 'Team gateway',
  kind: 'openai-compatible',
  base_url: 'https://llm.example.com/v1',
  api_key: 'set',
  models: [{ id: 'chat-model', name: 'Chat model', context_window: 32768, reasoning: true }],
  created_at: '',
  updated_at: '',
  ...over,
})

test('creates a personal provider account from the OpenCode Go preset', async () => {
  const gateway = 'https://opencode.ai/inference/go/openai/v1'
  const calls = fakeFetch({
    'GET /api/workspaces/1/providers': { body: { providers: [] } },
    'GET /api/me/providers': { body: { providers: [] } },
    'POST /api/me/providers': {
      status: 201,
      body: account({
        id: 9,
        scope: 'user',
        provider: 'u1-opencode-go',
        name: 'opencode-go',
        display_name: 'OpenCode Go',
        base_url: gateway,
        models: [{ id: 'custom-model' }],
      }),
    },
  })
  render(<SettingsPage me={me} workspace={member} tab="providers" />)

  const own = await screen.findByRole('region', { name: 'Your own AI services' })
  fireEvent.click(within(own).getByRole('button', { name: 'Add an AI service' }))
  const form = within(screen.getByRole('dialog', { name: 'New AI service' }))
  fireEvent.click(form.getByRole('button', { name: 'Use OpenCode Go' }))
  expect((form.getByLabelText('Address of the AI service') as HTMLInputElement).value).toBe(gateway)
  expect((form.getByLabelText('Models') as HTMLTextAreaElement).value).toBe('glm-5.3-flash')
  fireEvent.change(form.getByLabelText('Models'), { target: { value: 'custom-model' } })
  fireEvent.change(form.getByLabelText('API key'), { target: { value: 'fixture-go-key' } })
  fireEvent.click(form.getByRole('button', { name: 'Add' }))

  await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
  expect(sent(calls, 'POST', '/api/me/providers')).toEqual([
    {
      name: expect.stringMatching(/^s-[a-f0-9]{32}$/),
      display_name: 'OpenCode Go',
      base_url: gateway,
      models: [{ id: 'custom-model' }],
      api_key: 'fixture-go-key',
    },
  ])
})

test('members read the workspace accounts; everyone adds, edits, tests and removes their own', async () => {
  let mine: ProviderAccount[] = []
  const calls = fakeFetch({
    'GET /api/workspaces/1/providers': { body: { providers: [account({})] } },
    'GET /api/me/providers': () => ({ body: { providers: mine } }),
    'POST /api/me/providers': (call) => {
      const b = call.body as {
        name: string
        display_name: string
        base_url: string
        api_key?: string
        models: { id: string }[]
      }
      const made = account({
        id: 9,
        scope: 'user',
        provider: `u1-${b.name}`,
        name: b.name,
        display_name: b.display_name,
        base_url: b.base_url,
        api_key: b.api_key ? 'set' : 'not set',
        models: b.models,
      })
      mine = [made]
      return { status: 201, body: made }
    },
    'PATCH /api/me/providers/9': (call) => {
      const b = call.body as { api_key?: string | null; models: { id: string }[] }
      mine = [{ ...mine[0], models: b.models, api_key: b.api_key === null ? 'not set' : mine[0].api_key }]
      return { body: mine[0] }
    },
    'POST /api/me/providers/9/test': { body: { ok: true, missing: ['other-model'] } },
    'DELETE /api/me/providers/9': () => {
      mine = []
      return { status: 204 }
    },
  })
  render(<SettingsPage me={me} workspace={member} tab="providers" />)

  const shared = await screen.findByRole('region', { name: 'This workspace’s AI services' })
  await within(shared).findByText('Team gateway')
  expect(within(shared).queryByRole('button')).toBeNull()

  const own = screen.getByRole('region', { name: 'Your own AI services' })
  await within(own).findByText('No AI services yet.')
  fireEvent.click(within(own).getByRole('button', { name: 'Add an AI service' }))
  const form = screen.getByRole('dialog', { name: 'New AI service' })
  fireEvent.change(within(form).getByLabelText('Name'), { target: { value: 'home' } })
  fireEvent.change(within(form).getByLabelText('Address of the AI service'), {
    target: { value: 'http://localhost:11434/v1' },
  })
  fireEvent.change(within(form).getByLabelText('API key'), { target: { value: 'fake-key-not-real-123' } })
  fireEvent.change(within(form).getByLabelText('Models'), { target: { value: 'chat-model\n\n other-model \n' } })
  fireEvent.click(within(form).getByRole('button', { name: 'Add' }))
  await within(own).findByText('home')
  expect(sent(calls, 'POST', '/api/me/providers')).toEqual([
    {
      name: expect.stringMatching(/^s-[a-f0-9]{32}$/),
      display_name: 'home',
      base_url: 'http://localhost:11434/v1',
      api_key: 'fake-key-not-real-123',
      models: [{ id: 'chat-model' }, { id: 'other-model' }],
    },
  ])
  expect(document.body.innerHTML).not.toContain('fake-key-not-real-123')

  fireEvent.click(within(own).getByRole('button', { name: 'Test home' }))
  expect((await within(own).findByRole('status')).textContent).toBe(
    'The service answered. It didn’t list: other-model.',
  )

  chooseFromMenu('More actions for home', 'Edit')
  let edit = screen.getByRole('dialog', { name: 'Edit home' })
  expect((within(edit).getByLabelText('New API key') as HTMLInputElement).value).toBe('')
  fireEvent.change(within(edit).getByLabelText('Models'), { target: { value: 'chat-model' } })
  fireEvent.click(within(edit).getByRole('button', { name: 'Save' }))
  await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
  expect(sent(calls, 'PATCH', '/api/me/providers/9')[0]).toEqual({
    display_name: 'home',
    base_url: 'http://localhost:11434/v1',
    models: [{ id: 'chat-model' }],
  })

  chooseFromMenu('More actions for home', 'Edit')
  edit = screen.getByRole('dialog', { name: 'Edit home' })
  fireEvent.click(within(edit).getByLabelText('Remove the stored key'))
  fireEvent.click(within(edit).getByRole('button', { name: 'Save' }))
  await within(own).findByText(/Key not set/)
  expect((sent(calls, 'PATCH', '/api/me/providers/9')[1] as { api_key: unknown }).api_key).toBeNull()

  chooseFromMenu('More actions for home', 'Remove')
  await answer('Yes, remove')
  await within(own).findByText('No AI services yet.')
})

test('editing a workspace account keeps its models settings, and a failed test says why', async () => {
  const calls = fakeFetch({
    'GET /api/workspaces/1/providers': { body: { providers: [account({})] } },
    'GET /api/me/providers': { body: { providers: [] } },
    'PATCH /api/workspaces/1/providers/4': { body: account({}) },
    'POST /api/workspaces/1/providers/4/test': {
      body: { ok: false, error: 'in English', code: 'endpoint_key_refused', params: { status: 401 } },
    },
  })
  render(<SettingsPage me={me} workspace={admin} area="admin" tab="providers" />)
  const shared = await screen.findByRole('region', { name: 'This workspace’s AI services' })
  fireEvent.click(await within(shared).findByRole('button', { name: 'Test Team gateway' }))
  expect((await within(shared).findByRole('alert')).textContent).toBe('The AI service answered 401: check the API key.')

  chooseFromMenu('More actions for Team gateway', 'Edit')
  const edit = screen.getByRole('dialog', { name: 'Edit Team gateway' })
  fireEvent.change(within(edit).getByLabelText('Models'), { target: { value: 'chat-model\nnew-model' } })
  fireEvent.change(within(edit).getByLabelText('New API key'), { target: { value: 'fake-rotated-key-123' } })
  fireEvent.click(within(edit).getByRole('button', { name: 'Save' }))
  await waitFor(() =>
    expect(sent(calls, 'PATCH', '/api/workspaces/1/providers/4')).toEqual([
      {
        display_name: 'Team gateway',
        base_url: 'https://llm.example.com/v1',
        api_key: 'fake-rotated-key-123',
        models: [{ id: 'chat-model', name: 'Chat model', context_window: 32768, reasoning: true }, { id: 'new-model' }],
      },
    ]),
  )
})

const endpoint = { account: 4, provider: 'ws1-gateway', model: 'embed-model', base_url: 'https://llm.example.com/v1' }

test('admins choose the embeddings model, and are told what a change does to consent', async () => {
  let settings: SearchSettings = { embeddings: null, documents: 3, pending: 0 }
  const calls = fakeFetch({
    'GET /api/workspaces/1/search/settings': () => ({ body: settings }),
    'PUT /api/workspaces/1/search/settings': (call) => {
      const e = (call.body as { embeddings: { account: number; model: string } }).embeddings
      if (e.model === 'chat-model') {
        return {
          status: 400,
          body: { error: 'the account’s endpoint didn’t return embeddings for this model', code: 'embeddings_failed' },
        }
      }
      settings = { embeddings: { ...e, provider: 'ws1-gateway' }, documents: 3, pending: 3 }
      return { body: settings }
    },
    'GET /api/workspaces/1/providers': { body: { providers: [account({})] } },
    'GET /api/workspaces/1/spaces': { body: { spaces: [] } },
    'GET /api/workspaces/1/members': { body: { members: people } },
  })
  render(<SettingsPage me={me} workspace={admin} area="admin" tab="search" />)
  await screen.findByText('Search by meaning is off. Results match words only.')
  const form = screen.getByRole('form', { name: 'Search by meaning' })
  expect(within(form).getByText(/stops search by meaning in every space/)).toBeTruthy()
  expect(within(form).getByText('https://llm.example.com/v1')).toBeTruthy()

  fireEvent.change(within(form).getByLabelText('Model'), { target: { value: 'chat-model' } })
  fireEvent.click(within(form).getByRole('button', { name: 'Save' }))
  expect((await within(form).findByRole('alert')).textContent).toMatch(/couldn’t do search by meaning with this model/)

  fireEvent.change(within(form).getByLabelText('Model'), { target: { value: 'embed-model' } })
  fireEvent.click(within(form).getByRole('button', { name: 'Save' }))
  await screen.findByText(/3 waiting for search by meaning/)
  expect(sent(calls, 'PUT', '/api/workspaces/1/search/settings').at(-1)).toEqual({
    embeddings: { account: 4, model: 'embed-model' },
  })
  expect(screen.queryByRole('heading', { name: 'Your spaces' })).toBeNull()
  expect(calls.filter((c) => c.path.endsWith('/spaces') || c.path.endsWith('/members'))).toEqual([])
})

test('after a save, the embeddings form shows what the server has, not what it held', async () => {
  let settings: SearchSettings = { embeddings: null, documents: 3, pending: 0 }
  fakeFetch({
    'GET /api/workspaces/1/search/settings': () => ({ body: settings }),
    'PUT /api/workspaces/1/search/settings': (call) => {
      const e = (call.body as { embeddings: { account: number; model: string } }).embeddings
      settings = { embeddings: { ...e, model: 'their-model', provider: 'ws1-gateway' }, documents: 3, pending: 3 }
      return { body: { embeddings: { ...e, provider: 'ws1-gateway' }, documents: 3, pending: 3 } }
    },
    'GET /api/workspaces/1/providers': { body: { providers: [account({})] } },
    'GET /api/workspaces/1/spaces': { body: { spaces: [] } },
    'GET /api/workspaces/1/members': { body: { members: people } },
  })
  render(<SettingsPage me={me} workspace={admin} area="admin" tab="search" />)
  const form = await screen.findByRole('form', { name: 'Search by meaning' })
  fireEvent.change(within(form).getByLabelText('Model'), { target: { value: 'my-model' } })
  fireEvent.click(within(form).getByRole('button', { name: 'Save' }))
  await waitFor(() => {
    const field = within(screen.getByRole('form', { name: 'Search by meaning' })).getByLabelText(
      'Model',
    ) as HTMLInputElement
    expect(field.value).toBe('their-model')
  })
})

test('consent shows the exact endpoint, names it back, and a changed endpoint must be reviewed again', async () => {
  const spaces = [
    { id: 2, workspace_id: 1, kind: 'private', name: 'Private', archived_at: null, role: 'owner', access: 'write' },
    { id: 4, workspace_id: 1, kind: 'shared', name: 'Team', archived_at: null, role: 'viewer', access: 'read' },
  ]
  let current = endpoint
  let given: Consent = { enabled: false, endpoint: current, given_by: null, given_at: null }
  const team: Consent = { enabled: true, endpoint: current, given_by: 2, given_at: '2026-11-18T14:03:11.204Z' }
  const calls = fakeFetch({
    'GET /api/workspaces/1/search/settings': {
      body: { embeddings: { account: 4, provider: 'ws1-gateway', model: 'embed-model' }, documents: 3, pending: 0 },
    },
    'GET /api/workspaces/1/providers': { body: { providers: [account({})] } },
    'GET /api/workspaces/1/spaces': { body: { spaces } },
    'GET /api/workspaces/1/members': { body: { members: people } },
    'GET /api/workspaces/1/spaces/2/search/embedding': () => ({ body: { ...given, endpoint: current } }),
    'GET /api/workspaces/1/spaces/4/search/embedding': { body: team },
    'PUT /api/workspaces/1/spaces/2/search/embedding': (call) => {
      const b = call.body as { enabled: boolean; endpoint?: typeof endpoint }
      if (b.enabled && b.endpoint?.base_url !== current.base_url) {
        return {
          status: 409,
          body: {
            error: 'the workspace’s embeddings endpoint has changed: review it, then consent again',
            code: 'consent_endpoint_changed',
          },
        }
      }
      given = b.enabled
        ? { enabled: true, endpoint: current, given_by: 1, given_at: '2026-11-18T15:00:00.000Z' }
        : { enabled: false, endpoint: current, given_by: null, given_at: null }
      return { body: given }
    },
  })
  render(<SettingsPage me={me} workspace={admin} tab="search" />)

  const mine = await screen.findByRole('region', { name: 'Personal' })
  await within(mine).findByText(/Off\./)
  for (const value of ['Team gateway', 'embed-model', 'https://llm.example.com/v1']) {
    expect(within(mine).getAllByText(value, { exact: false }).length).toBeGreaterThan(0)
  }

  const shared = screen.getByRole('region', { name: 'Team' })
  await within(shared).findByText(/with the consent of Alice/)
  expect(within(shared).queryByRole('button')).toBeNull()
  expect(within(shared).getByText('Only this space’s editors can change this.')).toBeTruthy()

  current = { ...endpoint, base_url: 'https://elsewhere.example.com/v1' }
  fireEvent.click(within(mine).getByRole('button', { name: 'Turn on search by meaning…' }))
  const ask = within(mine).getByRole('group', { name: 'Turn on search by meaning for Personal' })
  expect(ask.textContent).toMatch(/to https:\/\/llm\.example\.com\/v1 for the model embed-model/)
  fireEvent.click(within(ask).getByRole('button', { name: 'Yes, send them there' }))
  expect((await within(mine).findByRole('alert')).textContent).toMatch(/has a new address: review it/)
  expect(sent(calls, 'PUT', '/api/workspaces/1/spaces/2/search/embedding')).toEqual([{ enabled: true, endpoint }])
  await within(mine).findByText('https://elsewhere.example.com/v1')

  fireEvent.click(within(mine).getByRole('button', { name: 'Turn on search by meaning…' }))
  fireEvent.click(within(mine).getByRole('button', { name: 'Yes, send them there' }))
  await within(mine).findByText(/On\./)
  expect(sent(calls, 'PUT', '/api/workspaces/1/spaces/2/search/embedding').at(-1)).toEqual({
    enabled: true,
    endpoint: current,
  })

  fireEvent.click(within(mine).getByRole('button', { name: 'Turn off search by meaning' }))
  const dialog = await screen.findByRole('alertdialog')
  fireEvent.click(within(dialog).getByRole('button', { name: 'Turn off search by meaning' }))
  await within(mine).findByText(/Off\./)
  expect(sent(calls, 'PUT', '/api/workspaces/1/spaces/2/search/embedding').at(-1)).toEqual({ enabled: false })
})

test('consent given for an earlier endpoint says that sending stopped', async () => {
  fakeFetch({
    'GET /api/workspaces/1/search/settings': {
      body: { embeddings: { account: 4, provider: 'ws1-gateway', model: 'embed-model' }, documents: 0, pending: 0 },
    },
    'GET /api/workspaces/1/providers': { body: { providers: [account({})] } },
    'GET /api/workspaces/1/spaces': {
      body: {
        spaces: [
          {
            id: 2,
            workspace_id: 1,
            kind: 'private',
            name: 'Private',
            archived_at: null,
            role: 'owner',
            access: 'write',
          },
        ],
      },
    },
    'GET /api/workspaces/1/members': { body: { members: people } },
    'GET /api/workspaces/1/spaces/2/search/embedding': {
      body: { enabled: false, endpoint, given_by: 1, given_at: '2026-11-01T00:00:00.000Z' },
    },
  })
  render(<SettingsPage me={me} workspace={member} tab="search" />)
  const mine = await screen.findByRole('region', { name: 'Personal' })
  expect((await within(mine).findByText(/Paused\./)).parentElement?.textContent).toMatch(/nothing is sent until/i)
  expect(screen.queryByRole('form', { name: 'Search by meaning' })).toBeNull()
})

async function createToken(name: string, expires?: string) {
  fireEvent.click(screen.getByRole('button', { name: 'Create token' }))
  const dialog = await screen.findByRole('dialog', { name: 'New access token' })
  fireEvent.change(within(dialog).getByLabelText('Token name'), { target: { value: name } })
  if (expires !== undefined) fireEvent.change(within(dialog).getByLabelText('Expires'), { target: { value: expires } })
  fireEvent.click(within(dialog).getByRole('button', { name: 'Create token' }))
  return dialog
}

const snippet = (name: string) => screen.getByRole('region', { name }).querySelector('pre')?.textContent

const token = (over: Partial<Token>): Token => ({
  id: 3,
  workspace_id: 1,
  name: 'laptop: Claude Code',
  created_at: '2026-11-01T00:00:00.000Z',
  expires_at: null,
  last_used_at: null,
  read_conversations: false,
  audit_read: false,
  file_tools: true,
  app_control: false,
  scope_revision: 'initial',
  ...over,
})

test('members list their tokens: name, created, last used, expires', async () => {
  fakeFetch({
    'GET /api/workspaces/1/tokens': {
      body: {
        tokens: [
          token({ last_used_at: '2026-11-17T12:00:00.000Z' }),
          token({ id: 4, name: 'ci script', expires_at: '2026-11-10T00:00:00.000Z' }),
          token({ id: 5, name: 'desktop: Codex', expires_at: '2099-01-01T00:00:00.000Z' }),
        ],
      },
    },
  })
  render(<SettingsPage me={me} workspace={member} tab="tokens" />)
  const list = await screen.findByRole('list', { name: 'Your tokens' })
  const rows = within(list)
    .getAllByRole('listitem')
    .map((li) => li.textContent)
  const d = (t: string) => new Date(t).toLocaleDateString(undefined, { dateStyle: 'medium' })
  expect(rows).toEqual([
    expect.stringMatching(
      `^laptop: Claude CodeCreated ${d('2026-11-01T00:00:00.000Z')}, last used ${d('2026-11-17T12:00:00.000Z')}, never expires`,
    ),
    expect.stringMatching(`^ci scriptCreated .*, never used, expired ${d('2026-11-10T00:00:00.000Z')}`),
    expect.stringMatching(`^desktop: CodexCreated .*, never used, expires ${d('2099-01-01T00:00:00.000Z')}`),
  ])
  const url = `${window.location.origin}/mcp`
  expect(snippet('Codex setup')).toBe(`codex mcp add taskto --url ${url} --bearer-token-env-var TASKTO_TOKEN`)
  expect(snippet('Claude Code setup')).toContain(`taskto ${url}`)
  expect(snippet('Environment variable setup')).toBe("export TASKTO_TOKEN='ttp_…'")
  expect(snippet('Any other MCP client setup')).toContain('"Authorization": "Bearer ttp_…"')
})

test('a new token is shown once, filled into the setup, and gone after leaving the tab', async () => {
  const secret = 'ttp_fake-test-token-not-real'
  let tokens: Token[] = []
  const calls = fakeFetch({
    'GET /api/workspaces/1/tokens': () => ({ body: { tokens } }),
    'POST /api/workspaces/1/tokens': (call) => {
      const made = token({ id: 7, name: (call.body as { name: string }).name })
      tokens = [made]
      return { status: 201, body: { ...made, token: secret } }
    },
    'GET /api/workspaces/1/providers': { body: { providers: [] } },
    'GET /api/me/providers': { body: { providers: [] } },
  })
  const logs = (['log', 'info', 'warn', 'error', 'debug'] as const).map((m) => vi.spyOn(console, m))
  const { rerender } = render(<SettingsPage me={me} workspace={member} tab="tokens" />)
  await screen.findByText('No tokens yet.')

  await createToken('laptop: Claude Code', '')
  expect(((await screen.findByLabelText('New token')) as HTMLInputElement).value).toBe(secret)
  expect(screen.queryByRole('dialog')).toBeNull()
  expect(screen.getByRole('status').textContent).toMatch(/won’t be shown again/)
  expect(sent(calls, 'POST', '/api/workspaces/1/tokens')).toEqual([{ name: 'laptop: Claude Code' }])
  await within(await screen.findByRole('list', { name: 'Your tokens' })).findByText('laptop: Claude Code')
  expect(snippet('Environment variable setup')).toBe(`export TASKTO_TOKEN='${secret}'`)
  expect(snippet('Any other MCP client setup')).toContain(`"Authorization": "Bearer ${secret}"`)

  const writeText = vi.fn(async () => {})
  vi.stubGlobal('navigator', { ...navigator, clipboard: { writeText } })
  fireEvent.click(within(screen.getByRole('status')).getByRole('button', { name: 'Copy' }))
  await within(screen.getByRole('status')).findByRole('button', { name: 'Copied' })
  expect(writeText).toHaveBeenCalledWith(secret)

  expect(JSON.stringify({ ...localStorage, ...sessionStorage })).not.toContain(secret)
  expect(JSON.stringify(logs.flatMap((l) => l.mock.calls))).not.toContain(secret)
  for (const l of logs) l.mockRestore()
  rerender(<SettingsPage me={me} workspace={member} tab="providers" />)
  await screen.findByRole('region', { name: 'Your own AI services' })
  rerender(<SettingsPage me={me} workspace={member} tab="tokens" />)
  await within(await screen.findByRole('list', { name: 'Your tokens' })).findByText('laptop: Claude Code')
  expect(screen.queryByLabelText('New token')).toBeNull()
  expect(document.body.textContent).not.toContain(secret)
  expect(snippet('Environment variable setup')).toBe("export TASKTO_TOKEN='ttp_…'")
})

test('a new token expires when chosen, and Done hides it', async () => {
  const calls = fakeFetch({
    'GET /api/workspaces/1/tokens': { body: { tokens: [] } },
    'POST /api/workspaces/1/tokens': { status: 201, body: { ...token({}), token: 'ttp_fake-test-token' } },
  })
  render(<SettingsPage me={me} workspace={member} tab="tokens" />)
  await screen.findByText('No tokens yet.')
  const before = Date.now()
  await createToken('ci script', '30')
  await screen.findByLabelText('New token')
  const [body] = sent(calls, 'POST', '/api/workspaces/1/tokens') as { name: string; expires_at: string }[]
  expect(body.name).toBe('ci script')
  const days = (Date.parse(body.expires_at) - before) / 86_400_000
  expect(days).toBeGreaterThanOrEqual(30)
  expect(days).toBeLessThan(30.01)
  fireEvent.click(screen.getByRole('button', { name: 'Done' }))
  expect(screen.queryByLabelText('New token')).toBeNull()
  expect(document.body.textContent).not.toContain('ttp_fake-test-token')
})

test('with the operator’s cap the token form says the limit and offers only expiries within it', async () => {
  const calls = fakeFetch({
    'GET /api/workspaces/1/tokens': { body: { tokens: [], max_days: 45 } },
    'POST /api/workspaces/1/tokens': { status: 201, body: { ...token({}), token: 'ttp_fake-test-token' } },
  })
  render(<SettingsPage me={me} workspace={member} tab="tokens" />)
  await screen.findByText('No tokens yet.')
  fireEvent.click(screen.getByRole('button', { name: 'Create token' }))
  const dialog = await screen.findByRole('dialog', { name: 'New access token' })
  expect(dialog.textContent).toContain('This server limits access tokens to 45 days')
  const choices = within(dialog)
    .getAllByRole('option')
    .map((o) => o.textContent)
  expect(choices).toEqual(['In 30 days', 'In 45 days'])
  expect((within(dialog).getByLabelText('Expires') as HTMLSelectElement).value).toBe('45')
  fireEvent.change(within(dialog).getByLabelText('Token name'), { target: { value: 'ci' } })
  const before = Date.now()
  fireEvent.click(within(dialog).getByRole('button', { name: 'Create token' }))
  await screen.findByLabelText('New token')
  const [body] = sent(calls, 'POST', '/api/workspaces/1/tokens') as { expires_at: string }[]
  const days = (Date.parse(body.expires_at) - before) / 86_400_000
  expect(days).toBeGreaterThan(44.9)
  expect(days).toBeLessThan(45)
})

test('with the cap above the usual choices the form keeps them and drops never', async () => {
  fakeFetch({ 'GET /api/workspaces/1/tokens': { body: { tokens: [], max_days: 365 } } })
  render(<SettingsPage me={me} workspace={member} tab="tokens" />)
  await screen.findByText('No tokens yet.')
  fireEvent.click(screen.getByRole('button', { name: 'Create token' }))
  const dialog = await screen.findByRole('dialog', { name: 'New access token' })
  expect(
    within(dialog)
      .getAllByRole('option')
      .map((o) => o.textContent),
  ).toEqual(['In 30 days', 'In 90 days', 'In a year'])
  expect((within(dialog).getByLabelText('Expires') as HTMLSelectElement).value).toBe('90')
})

test('the server refusing an expiry over the cap is shown in words', async () => {
  fakeFetch({
    'GET /api/workspaces/1/tokens': { body: { tokens: [] } },
    'POST /api/workspaces/1/tokens': {
      status: 400,
      body: { error: 'x', code: 'token_expiry_over_limit', params: { max_days: 30 } },
    },
  })
  render(<SettingsPage me={me} workspace={member} tab="tokens" />)
  await screen.findByText('No tokens yet.')
  const dialog = await createToken('ci', '')
  expect((await within(dialog).findByRole('alert')).textContent).toContain('within its 30-day limit')
})

test('only an admin is offered the audit log scope, and an audit token has no other controls', async () => {
  const calls = fakeFetch({
    'GET /api/workspaces/1/tokens': () => ({
      body: { tokens: [token({ id: 7, name: 'siem', audit_read: true }), token({ id: 8, name: 'plain' })] },
    }),
    'POST /api/workspaces/1/tokens': {
      status: 201,
      body: { ...token({ audit_read: true }), token: 'ttp_fake-test-token' },
    },
  })
  const { unmount } = render(<SettingsPage me={me} workspace={member} tab="tokens" />)
  await screen.findByRole('list', { name: 'Your tokens' })
  fireEvent.click(screen.getByRole('button', { name: 'Create token' }))
  const memberDialog = await screen.findByRole('dialog', { name: 'New access token' })
  expect(within(memberDialog).queryByLabelText('Export the audit log')).toBeNull()
  unmount()

  render(<SettingsPage me={me} workspace={admin} tab="tokens" />)
  const list = await screen.findByRole('list', { name: 'Your tokens' })
  expect(within(list).getByText('Audit log only')).toBeTruthy()
  expect(within(list).getAllByRole('switch', { name: /Read my conversations via MCP/ })).toHaveLength(1)
  fireEvent.click(screen.getByRole('button', { name: 'Create token' }))
  const dialog = await screen.findByRole('dialog', { name: 'New access token' })
  fireEvent.change(within(dialog).getByLabelText('Token name'), { target: { value: 'siem' } })
  fireEvent.click(within(dialog).getByLabelText('Export the audit log'))
  expect((within(dialog).getByLabelText('Read my conversations via MCP') as HTMLInputElement).disabled).toBe(true)
  fireEvent.click(within(dialog).getByRole('button', { name: 'Create token' }))
  await screen.findByLabelText('New token')
  expect(sent(calls, 'POST', '/api/workspaces/1/tokens')).toMatchObject([{ name: 'siem', audit_read: true }])
})

const proof = { password: 'fake-password', code: '' }

async function prove(name: string) {
  const dialog = within(await screen.findByRole('dialog'))
  const allow = dialog.getByRole('button', { name }) as HTMLButtonElement
  expect(allow.disabled).toBe(true)
  fireEvent.change(dialog.getByLabelText('Your password'), { target: { value: proof.password } })
  fireEvent.click(allow)
}

async function leave() {
  fireEvent.click(within(await screen.findByRole('dialog')).getByRole('button', { name: 'Cancel' }))
}

test('conversation reads need confirmation per token and can be disabled immediately', async () => {
  let client = token({})
  const calls = fakeFetch({
    'GET /api/workspaces/1/tokens': () => ({ body: { tokens: [client, token({ id: 4, name: 'other' })] } }),
    'PATCH /api/workspaces/1/tokens/3': () => {
      client = token({ read_conversations: !client.read_conversations, scope_revision: 'changed' })
      return { status: 204 }
    },
  })
  render(<SettingsPage me={me} workspace={member} tab="tokens" />)
  const toggle = (await screen.findByRole('switch', {
    name: 'Read my conversations via MCP laptop: Claude Code',
  })) as HTMLInputElement
  expect(toggle.checked).toBe(false)
  fireEvent.click(toggle)
  await leave()
  expect(sent(calls, 'PATCH', '/api/workspaces/1/tokens/3')).toEqual([])
  fireEvent.click(toggle)
  await prove('Allow access')
  await waitFor(() => expect(toggle.checked).toBe(true))
  expect(
    (screen.getByRole('switch', { name: 'Read my conversations via MCP other' }) as HTMLInputElement).checked,
  ).toBe(false)
  fireEvent.click(toggle)
  await waitFor(() => expect(toggle.checked).toBe(false))
  expect(sent(calls, 'PATCH', '/api/workspaces/1/tokens/3')).toEqual([
    { read_conversations: true, scope_revision: 'initial', ...proof },
    { read_conversations: false, scope_revision: 'changed' },
  ])
})

test('the cloud file tools are on for a new token, and on a token they go off at once and come back after confirming', async () => {
  let client = token({})
  const calls = fakeFetch({
    'GET /api/workspaces/1/tokens': () => ({
      body: { tokens: [client, token({ id: 5, name: 'siem', audit_read: true, file_tools: false })] },
    }),
    'PATCH /api/workspaces/1/tokens/3': () => {
      client = token({ file_tools: !client.file_tools, scope_revision: 'changed' })
      return { status: 204 }
    },
    'POST /api/workspaces/1/tokens': {
      status: 201,
      body: { ...token({ id: 6, name: 'ci', file_tools: false }), token: 'ttp_fake-test-token' },
    },
  })
  render(<SettingsPage me={me} workspace={member} tab="tokens" />)
  const list = await screen.findByRole('list', { name: 'Your tokens' })
  expect(within(list).getAllByRole('switch', { name: /Use my cloud files via MCP/ })).toHaveLength(1)
  const toggle = screen.getByRole('switch', {
    name: 'Use my cloud files via MCP laptop: Claude Code',
  }) as HTMLInputElement
  expect(toggle.checked).toBe(true)
  fireEvent.click(toggle)
  await waitFor(() => expect(toggle.checked).toBe(false))
  fireEvent.click(toggle)
  await leave()
  expect(sent(calls, 'PATCH', '/api/workspaces/1/tokens/3')).toHaveLength(1)
  fireEvent.click(toggle)
  await prove('Allow access')
  await waitFor(() => expect(toggle.checked).toBe(true))
  expect(sent(calls, 'PATCH', '/api/workspaces/1/tokens/3')).toEqual([
    { read_conversations: false, file_tools: false, scope_revision: 'initial' },
    { read_conversations: false, file_tools: true, scope_revision: 'changed', ...proof },
  ])

  fireEvent.click(screen.getByRole('button', { name: 'Create token' }))
  const dialog = await screen.findByRole('dialog', { name: 'New access token' })
  const files = within(dialog).getByLabelText('Use my cloud files via MCP') as HTMLInputElement
  expect(files.checked).toBe(true)
  fireEvent.change(within(dialog).getByLabelText('Token name'), { target: { value: 'ci' } })
  fireEvent.click(files)
  fireEvent.click(within(dialog).getByRole('button', { name: 'Create token' }))
  await screen.findByLabelText('New token')
  expect(sent(calls, 'POST', '/api/workspaces/1/tokens')).toMatchObject([{ name: 'ci', file_tools: false }])
})

test('opening screens and changing settings is off for a new token, turns on after confirming and off at once', async () => {
  let client = token({})
  const calls = fakeFetch({
    'GET /api/workspaces/1/tokens': () => ({
      body: { tokens: [client, token({ id: 5, name: 'siem', audit_read: true, file_tools: false })] },
    }),
    'PATCH /api/workspaces/1/tokens/3': () => {
      client = token({ app_control: !client.app_control, scope_revision: 'changed' })
      return { status: 204 }
    },
    'POST /api/workspaces/1/tokens': {
      status: 201,
      body: { ...token({ id: 6, name: 'ci', app_control: true }), token: 'ttp_fake-test-token' },
    },
  })
  render(<SettingsPage me={me} workspace={member} tab="tokens" />)
  const list = await screen.findByRole('list', { name: 'Your tokens' })
  expect(within(list).getAllByRole('switch', { name: /Open screens and change settings via MCP/ })).toHaveLength(1)
  const toggle = screen.getByRole('switch', {
    name: 'Open screens and change settings via MCP laptop: Claude Code',
  }) as HTMLInputElement
  expect(toggle.checked).toBe(false)
  fireEvent.click(toggle)
  await leave()
  expect(sent(calls, 'PATCH', '/api/workspaces/1/tokens/3')).toHaveLength(0)
  fireEvent.click(toggle)
  await prove('Allow')
  await waitFor(() => expect(toggle.checked).toBe(true))
  fireEvent.click(toggle)
  await waitFor(() => expect(toggle.checked).toBe(false))
  expect(sent(calls, 'PATCH', '/api/workspaces/1/tokens/3')).toEqual([
    { read_conversations: false, app_control: true, scope_revision: 'initial', ...proof },
    { read_conversations: false, app_control: false, scope_revision: 'changed' },
  ])

  fireEvent.click(screen.getByRole('button', { name: 'Create token' }))
  const dialog = await screen.findByRole('dialog', { name: 'New access token' })
  const control = within(dialog).getByLabelText('Open screens and change settings via MCP') as HTMLInputElement
  expect(control.checked).toBe(false)
  fireEvent.change(within(dialog).getByLabelText('Token name'), { target: { value: 'ci' } })
  fireEvent.click(control)
  fireEvent.click(within(dialog).getByRole('button', { name: 'Create token' }))
  await screen.findByLabelText('New token')
  expect(sent(calls, 'POST', '/api/workspaces/1/tokens')).toMatchObject([{ name: 'ci', app_control: true }])
})

test('revoking a token asks first', async () => {
  let tokens = [token({}), token({ id: 4, name: 'ci script' })]
  const calls = fakeFetch({
    'GET /api/workspaces/1/tokens': () => ({ body: { tokens } }),
    'DELETE /api/workspaces/1/tokens/4': () => {
      tokens = tokens.filter((t) => t.id !== 4)
      return { status: 204 }
    },
  })
  render(<SettingsPage me={me} workspace={member} tab="tokens" />)
  const list = await screen.findByRole('list', { name: 'Your tokens' })
  fireEvent.click(within(list).getByRole('button', { name: 'Revoke ci script' }))
  expect(sent(calls, 'DELETE', '/api/workspaces/1/tokens/4')).toEqual([])
  await answer('Cancel')
  expect(screen.queryByRole('alertdialog')).toBeNull()
  expect(sent(calls, 'DELETE', '/api/workspaces/1/tokens/4')).toEqual([])
  fireEvent.click(within(list).getByRole('button', { name: 'Revoke ci script' }))
  expect(
    (await screen.findByRole('alertdialog', { name: 'Revoke ci script? Agents using it lose access at once.' }))
      .textContent,
  ).toBeTruthy()
  await answer('Yes, revoke')
  await waitFor(() => expect(within(list).queryByText('ci script')).toBeNull())
  expect(sent(calls, 'DELETE', '/api/workspaces/1/tokens/4')).toHaveLength(1)
  expect(within(list).getByText('laptop: Claude Code')).toBeTruthy()
})

test('the server’s refusals are shown: listing, creating and revoking', async () => {
  fakeFetch({ 'GET /api/workspaces/1/tokens': { status: 500, body: { error: 'database is locked' } } })
  render(<SettingsPage me={me} workspace={member} tab="tokens" />)
  expect((await screen.findByRole('alert')).textContent).toContain('Something unexpected happened (error 500)')
  cleanup()

  fakeFetch({
    'GET /api/workspaces/1/tokens': { body: { tokens: [token({})] } },
    'POST /api/workspaces/1/tokens': {
      status: 409,
      body: { error: 'too many tokens: at most 50 per member', code: 'too_many_tokens', params: { max: 50 } },
    },
    'DELETE /api/workspaces/1/tokens/3': { status: 404, body: { error: 'token not found', code: 'token_not_found' } },
  })
  render(<SettingsPage me={me} workspace={member} tab="tokens" />)
  await screen.findByRole('list', { name: 'Your tokens' })
  const dialog = await createToken('one more')
  expect((await within(dialog).findByRole('alert')).textContent).toBe(
    'You can have at most 50 access tokens in a workspace: revoke one first.',
  )
  expect(screen.queryByLabelText('New token')).toBeNull()
  fireEvent.click(within(dialog).getByRole('button', { name: 'Cancel' }))

  fireEvent.click(screen.getByRole('button', { name: 'Revoke laptop: Claude Code' }))
  await answer('Yes, revoke')
  await screen.findByText('That access token isn’t there any more: it may already have been revoked. Reload the list.')
})

test('a failed revoke of the new token keeps it on screen, since it still works', async () => {
  const secret = 'ttp_fake-test-token-kept'
  let tokens: Token[] = []
  fakeFetch({
    'GET /api/workspaces/1/tokens': () => ({ body: { tokens } }),
    'POST /api/workspaces/1/tokens': () => {
      const made = token({ id: 7, name: 'ci' })
      tokens = [made]
      return { status: 201, body: { ...made, token: secret } }
    },
    'DELETE /api/workspaces/1/tokens/7': { status: 500, body: { error: 'database is locked' } },
  })
  render(<SettingsPage me={me} workspace={member} tab="tokens" />)
  await screen.findByText('No tokens yet.')
  await createToken('ci')
  expect(((await screen.findByLabelText('New token')) as HTMLInputElement).value).toBe(secret)
  fireEvent.click(await screen.findByRole('button', { name: 'Revoke ci' }))
  await answer('Yes, revoke')
  await screen.findByText(/Something unexpected happened \(error 500\)/)
  expect((screen.getByLabelText('New token') as HTMLInputElement).value).toBe(secret)
})

test('a second token waits until the first new one is done with', async () => {
  let tokens: Token[] = []
  const calls = fakeFetch({
    'GET /api/workspaces/1/tokens': () => ({ body: { tokens } }),
    'POST /api/workspaces/1/tokens': () => {
      const made = token({ id: tokens.length + 7, name: `t${tokens.length}` })
      tokens = [...tokens, made]
      return { status: 201, body: { ...made, token: `ttp_fake-${made.id}` } }
    },
  })
  render(<SettingsPage me={me} workspace={member} tab="tokens" />)
  await screen.findByText('No tokens yet.')
  await createToken('first')
  expect(((await screen.findByLabelText('New token')) as HTMLInputElement).value).toBe('ttp_fake-7')
  const create = (await screen.findByRole('button', { name: 'Create token' })) as HTMLButtonElement
  expect(create.disabled).toBe(true)
  fireEvent.click(create)
  expect(screen.queryByRole('dialog')).toBeNull()
  expect(sent(calls, 'POST', '/api/workspaces/1/tokens')).toHaveLength(1)
  expect((screen.getByLabelText('New token') as HTMLInputElement).value).toBe('ttp_fake-7')
  fireEvent.click(screen.getByRole('button', { name: 'Done' }))
  expect((screen.getByRole('button', { name: 'Create token' }) as HTMLButtonElement).disabled).toBe(false)
})

function stubAssign() {
  const assign = vi.fn()
  const { pathname, search, hash, href } = window.location
  vi.stubGlobal('location', { pathname, search, hash, href, assign })
  return assign
}

test('the data tab starts the export with a POST, then goes to the address it answers', async () => {
  const assign = stubAssign()
  const calls = fakeFetch({
    'POST /api/workspaces/1/export': { body: { download: '/api/workspaces/1/export/abc', expires_in: 60 } },
  })
  render(<SettingsPage me={me} workspace={member} tab="data" />)
  expect(screen.getByRole('heading', { name: 'Export your data' })).toBeTruthy()
  expect(calls).toEqual([])
  expect(screen.queryByRole('link', { name: 'Download my data' })).toBeNull()
  fireEvent.click(screen.getByRole('button', { name: 'Download my data' }))
  await waitFor(() => expect(assign).toHaveBeenCalledWith('/api/workspaces/1/export/abc'))
  expect(calls).toEqual([{ method: 'POST', path: '/api/workspaces/1/export', body: {} }])
})

test('the data tab says plainly that a moved app and the conversations come with what is in them', () => {
  fakeFetch({})
  render(<SettingsPage me={me} workspace={member} tab="data" />)
  fireEvent.click(screen.getByRole('button', { name: 'What is not included' }))
  expect(screen.getByText(/moved there from a team space/)).toBeTruthy()
  expect(screen.getByText(/teammates’ too/)).toBeTruthy()
  expect(screen.getByText(/shared documents the agent read for you/)).toBeTruthy()
})

test.each([
  [409, 'export_running', 'You already have an export running. Wait for it to finish.'],
  [
    429,
    'export_rate_limited',
    'You exported a few times in the last hour, or the server is busy making other exports. Wait a little and try again.',
  ],
])('the data tab shows the translated reason for a %i', async (status, code, text) => {
  const assign = stubAssign()
  fakeFetch({ 'POST /api/workspaces/1/export': { status, body: { error: 'x', code } } })
  render(<SettingsPage me={me} workspace={member} tab="data" />)
  fireEvent.click(screen.getByRole('button', { name: 'Download my data' }))
  expect((await screen.findByRole('alert')).textContent).toBe(text)
  expect(assign).not.toHaveBeenCalled()
  expect((screen.getByRole('button', { name: 'Download my data' }) as HTMLButtonElement).disabled).toBe(false)
})

test('an admin has a second export, for the workspace, and says it holds only the spaces they are in', async () => {
  const assign = stubAssign()
  const calls = fakeFetch({
    'POST /api/workspaces/1/export/workspace': {
      body: { download: '/api/workspaces/1/export/workspace/xyz', expires_in: 60 },
    },
  })
  render(<SettingsPage me={me} workspace={admin} area="admin" tab="export" />)
  expect(screen.getByRole('heading', { name: 'Workspace export', level: 1 })).toBeTruthy()
  expect(screen.queryByRole('button', { name: 'Download my data' })).toBeNull()
  expect(screen.getByText(/join it first/)).toBeTruthy()
  expect(calls).toEqual([])
  fireEvent.click(screen.getByRole('button', { name: 'Download the workspace' }))
  await waitFor(() => expect(assign).toHaveBeenCalledWith('/api/workspaces/1/export/workspace/xyz'))
  expect(calls).toEqual([{ method: 'POST', path: '/api/workspaces/1/export/workspace', body: {} }])
})

test('nobody has the workspace export on their data tab, and a member at its address gets their first tab', async () => {
  fakeFetch({})
  render(<SettingsPage me={me} workspace={admin} tab="data" />)
  expect(screen.queryByRole('heading', { name: 'Workspace export' })).toBeNull()
  expect(screen.queryByRole('button', { name: 'Download the workspace' })).toBeNull()
  cleanup()
  window.history.replaceState(null, '', '/w/1/admin/export')
  render(<SettingsPage me={me} workspace={member} area="admin" tab="export" />)
  expect(screen.queryByRole('button', { name: 'Download the workspace' })).toBeNull()
  await waitFor(() => expect(window.location.pathname).toBe('/w/1/settings/profile'))
})

test('on a phone, a choice at the top of the page goes to a tab, in the same groups', async () => {
  fakeFetch({
    'GET /api/workspaces/1/providers': { body: { providers: [] } },
    'GET /api/me/providers': { body: { providers: [] } },
  })
  render(<SettingsPage me={me} workspace={member} tab="providers" />)
  const picker = screen.getByRole('combobox', { name: 'Settings page' }) as HTMLSelectElement
  expect(picker.value).toBe('providers')
  expect([...picker.querySelectorAll('optgroup')].map((g) => g.label)).toEqual([
    'Account',
    'Agent, files and notifications',
    'Help',
  ])
  expect([...picker.options].map((o) => o.value)).not.toContain('members')
  const options = [...picker.options].map((o) => o.value)
  expect(options).toContain('password')
  expect(options).not.toContain('tokens')
  expect(options).not.toContain('sessions')
  fireEvent.change(picker, { target: { value: 'password' } })
  expect(window.location.pathname).toBe('/w/1/settings/password')
})

test('a member’s actions are reached by keyboard, and Escape leaves the question unanswered', async () => {
  const calls = fakeFetch({
    'GET /api/workspaces/1/members': { body: { members: people } },
    'GET /api/workspaces/1/invites': { body: { invites: [] } },
    'GET /api/login/methods': { body: { password: true } },
  })
  render(<SettingsPage me={me} workspace={admin} tab="members" />)
  await screen.findByText('bob@example.com')
  const more = screen.getByRole('button', { name: 'More actions for Bob' })
  fireEvent.keyDown(more, { key: 'ArrowUp' })
  const remove = await screen.findByRole('menuitem', { name: 'Remove from workspace' })
  await waitFor(() => expect(document.activeElement).toBe(remove))
  fireEvent.click(remove)
  const ask = await screen.findByRole('alertdialog', { name: 'Remove Bob from the workspace?' })
  expect(document.activeElement?.textContent).toBe('Cancel')
  fireEvent.keyDown(ask, { key: 'Escape' })
  fireEvent(ask, new Event('cancel'))
  await waitFor(() => expect(screen.queryByRole('alertdialog')).toBeNull())
  expect(sent(calls, 'DELETE', '/api/workspaces/1/members/3')).toEqual([])
})

test('a cancelled new-token dialog forgets what was typed and what failed', async () => {
  fakeFetch({
    'GET /api/workspaces/1/tokens': { body: { tokens: [token({})] } },
    'POST /api/workspaces/1/tokens': {
      status: 409,
      body: { error: 'too many tokens: at most 50 per member', code: 'too_many_tokens', params: { max: 50 } },
    },
  })
  render(<SettingsPage me={me} workspace={member} tab="tokens" />)
  await screen.findByRole('list', { name: 'Your tokens' })
  const dialog = await createToken('half typed')
  await within(dialog).findByRole('alert')
  fireEvent.click(within(dialog).getByRole('button', { name: 'Cancel' }))
  await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
  fireEvent.click(screen.getByRole('button', { name: 'Create token' }))
  const again = await screen.findByRole('dialog', { name: 'New access token' })
  expect((within(again).getByLabelText('Token name') as HTMLInputElement).value).toBe('')
  expect(within(again).queryByRole('alert')).toBeNull()
})

test('the new-token dialog stays open while the token is being made, so its one showing is not lost', async () => {
  let reply: (v: { status: number; body: unknown }) => void = () => {}
  const pending = new Promise<{ status: number; body: unknown }>((resolve) => {
    reply = resolve
  })
  const calls = fakeFetch({
    'GET /api/workspaces/1/tokens': { body: { tokens: [] } },
    'POST /api/workspaces/1/tokens': () => pending,
  })
  render(<SettingsPage me={me} workspace={member} tab="tokens" />)
  await screen.findByText('No tokens yet.')
  const dialog = await createToken('laptop')
  await waitFor(() =>
    expect((within(dialog).getByRole('button', { name: 'Cancel' }) as HTMLButtonElement).disabled).toBe(true),
  )
  fireEvent.keyDown(dialog, { key: 'Escape' })
  fireEvent(dialog, new Event('cancel'))
  expect(screen.getByRole('dialog', { name: 'New access token' })).toBeTruthy()
  fireEvent.submit(within(dialog).getByLabelText('Token name').closest('form') as HTMLFormElement)
  expect(sent(calls, 'POST', '/api/workspaces/1/tokens')).toHaveLength(1)
  await act(async () =>
    reply({ status: 201, body: { ...token({ id: 7, name: 'laptop' }), token: 'ttp_fake-test-token-pending' } }),
  )
  expect(((await screen.findByLabelText('New token')) as HTMLInputElement).value).toBe('ttp_fake-test-token-pending')
  expect(screen.queryByRole('dialog')).toBeNull()
})

for (const ending of ['the person leaves the tab', 'the session ends'] as const) {
  test(`an export that answers after ${ending} doesn’t take the tab to its download`, async () => {
    const assign = stubAssign()
    let answer: (() => void) | null = null
    fakeFetch({
      'POST /api/workspaces/1/export': () =>
        new Promise((done) => {
          answer = () => done({ body: { download: '/api/workspaces/1/export/abc', expires_in: 60 } })
        }),
    })
    beginSession(1)
    const { unmount } = render(<SettingsPage me={me} workspace={member} tab="data" />)
    fireEvent.click(screen.getByRole('button', { name: 'Download my data' }))
    await waitFor(() => expect(answer).not.toBeNull())
    if (ending === 'the person leaves the tab') unmount()
    else endSession()
    await act(async () => answer?.())
    await new Promise((r) => setTimeout(r, 20))
    expect(assign).not.toHaveBeenCalled()
  })
}

test('twin settings identify their scope and link only to accessible pages', () => {
  const twins = [
    ['providers', 'AI services'],
    ['cli-accounts', 'coding agents'],
    ['skills', 'skills'],
    ['search', 'search'],
    ['dictation', 'dictation'],
    ['storage', 'storage'],
  ] as const
  const manageLinks: Partial<Record<(typeof twins)[number][0], string>> = {
    search: 'Change the search model in Workspace admin → This workspace’s search',
    storage: 'View workspace storage',
  }
  for (const [tab, name] of twins) {
    fakeFetch({})
    render(<SettingsPage me={me} workspace={member} tab={tab} />)
    expect(screen.getByRole('heading', { name: `Your ${name}` })).toBeTruthy()
    expect(screen.getByText('Workspace-wide settings are managed by your workspace’s admins.')).toBeTruthy()
    expect(screen.queryByRole('link', { name: 'Change these in Workspace admin' })).toBeNull()
    if (tab === 'dictation') {
      expect(screen.getByText(/The microphone in the chat box/)).toBeTruthy()
      expect(screen.getByText('glossary.md')).toBeTruthy()
    }
    cleanup()
    render(<SettingsPage me={me} workspace={admin} tab={tab} />)
    expect(
      screen.getByRole('link', { name: manageLinks[tab] ?? 'Change these in Workspace admin' }).getAttribute('href'),
    ).toBe(`/w/1/admin/${tab}`)
    cleanup()
    render(<SettingsPage me={me} workspace={admin} area="admin" tab={tab} />)
    expect(screen.getByRole('heading', { level: 1, name: `This workspace’s ${name}` })).toBeTruthy()
    expect(screen.getByRole('link', { name: 'Open your settings' }).getAttribute('href')).toBe(`/w/1/settings/${tab}`)
    cleanup()
  }
})

const twoFactorOff = { 'GET /api/me/two-factor': { body: { enabled: false, recovery_codes_left: 0 } } }

test.each([
  ['en', false, true, 'This account has no password.', 'does not work for an account without a password'],
  ['en', false, false, 'Password sign-in is turned off on this server.', 'Continue with your sign-in provider'],
  ['pt-BR', false, true, 'Esta conta não tem senha.', 'não funciona para uma conta sem senha'],
  ['pt-BR', false, false, 'Entrar com senha está desativado neste servidor.', 'Continue com seu provedor de acesso'],
] as const)(
  'an account with no password sees no form and no two-factor start: %s, sign-in %s',
  async (locale, hasPassword, passwordLogin, message, rest) => {
    await act(() => setPreferences({ user: locale }))
    fakeFetch(twoFactorOff)
    render(
      <SettingsPage
        me={{ ...me, has_password: hasPassword, password_login: passwordLogin }}
        workspace={member}
        tab="password"
      />,
    )
    const text = (await screen.findByText(new RegExp(message.replace(/[.*+?^${}()|[\]\\]/g, '\\$&')))).textContent ?? ''
    expect(text).toContain(rest)
    expect(text).not.toMatch(/may also be available|também pode estar disponível/)
    expect(screen.queryByLabelText(/Current password|Senha atual/)).toBeNull()
    expect(screen.queryByRole('button', { name: /Turn on two-factor|Ativar autenticação/ })).toBeNull()
    await act(() => setPreferences({ user: null }))
  },
)

test('with password sign-in off, a password can still be changed but two-factor cannot be started', async () => {
  const calls = fakeFetch({ ...twoFactorOff, 'POST /api/me/password': { status: 204 } })
  render(<SettingsPage me={{ ...me, has_password: true, password_login: false }} workspace={member} tab="password" />)
  expect(await screen.findByText(/Password sign-in is turned off on this server, so this password/)).toBeTruthy()
  expect(await screen.findByText(/Two-factor sign-in here protects password sign-in/)).toBeTruthy()
  expect(screen.queryByRole('button', { name: 'Turn on two-factor sign-in' })).toBeNull()
  fireEvent.change(screen.getByLabelText('Current password'), { target: { value: 'fake-current-password' } })
  fireEvent.change(screen.getByLabelText('New password'), { target: { value: 'fake-new-password' } })
  fireEvent.change(screen.getByLabelText('New password again'), { target: { value: 'fake-new-password' } })
  fireEvent.click(screen.getByRole('button', { name: 'Change the password' }))
  await waitFor(() =>
    expect(sent(calls, 'POST', '/api/me/password')).toEqual([
      { current_password: 'fake-current-password', new_password: 'fake-new-password' },
    ]),
  )
})

test('with a password and password sign-in on, two-factor can be started', async () => {
  fakeFetch(twoFactorOff)
  render(<SettingsPage me={{ ...me, has_password: true, password_login: true }} workspace={member} tab="password" />)
  expect(await screen.findByRole('button', { name: 'Turn on two-factor sign-in' })).toBeTruthy()
  expect(screen.queryByText(/Two-factor sign-in here protects password sign-in/)).toBeNull()
})

test('the password-changed toast is text with an action, so its live region holds no link', async () => {
  fakeFetch({ ...twoFactorOff, 'POST /api/me/password': { status: 204 } })
  render(<SettingsPage me={me} workspace={member} tab="password" />)
  fireEvent.change(screen.getByLabelText('Current password'), { target: { value: 'fake-current-password' } })
  fireEvent.change(screen.getByLabelText('New password'), { target: { value: 'fake-new-password' } })
  fireEvent.change(screen.getByLabelText('New password again'), { target: { value: 'fake-new-password' } })
  fireEvent.click(screen.getByRole('button', { name: 'Change the password' }))
  const message = await screen.findAllByText(/your other sessions are signed out/)
  expect(message.length).toBeGreaterThan(0)
  for (const node of message) expect(node.querySelector('a')).toBeNull()
  fireEvent.click(await screen.findByRole('button', { name: 'Access tokens' }))
  expect(window.location.pathname).toBe('/w/1/settings/tokens')
})

test('changing or turning off search by meaning asks before deleting stored data', async () => {
  const calls = fakeFetch({
    'GET /api/workspaces/1/search/settings': {
      body: { embeddings: { account: 4, provider: 'ws1-gateway', model: 'embed-model' }, documents: 3, pending: 0 },
    },
    'GET /api/workspaces/1/providers': { body: { providers: [account({})] } },
    'PUT /api/workspaces/1/search/settings': { body: {} },
  })
  render(<SettingsPage me={me} workspace={admin} area="admin" tab="search" />)
  const form = await screen.findByRole('form', { name: 'Search by meaning' })
  fireEvent.change(within(form).getByLabelText('Model'), { target: { value: 'another-model' } })
  fireEvent.click(within(form).getByRole('button', { name: 'Save' }))
  let dialog = await screen.findByRole('alertdialog', { name: 'Change the search service?' })
  expect(within(dialog).getByText(/deleted across the workspace/)).toBeTruthy()
  fireEvent.click(within(dialog).getByRole('button', { name: 'Cancel' }))
  expect(sent(calls, 'PUT', '/api/workspaces/1/search/settings')).toEqual([])
  fireEvent.click(within(form).getByRole('button', { name: 'Turn off search by meaning' }))
  dialog = await screen.findByRole('alertdialog', { name: 'Turn off search by meaning?' })
  fireEvent.click(within(dialog).getByRole('button', { name: 'Turn off search by meaning' }))
  await waitFor(() => expect(sent(calls, 'PUT', '/api/workspaces/1/search/settings')).toEqual([{ embeddings: null }]))
})

test('a member consents to a restricted assistant with no automatic mode', async () => {
  const calls = fakeFetch({
    'GET /api/workspaces/1/tokens': { body: { tokens: [] } },
    'POST /api/workspaces/1/tokens': { status: 201, body: { ...token({}), token: 'ttp_fake-test-token' } },
  })
  render(<SettingsPage me={me} workspace={member} tab="tokens" />)
  fireEvent.click(await screen.findByRole('button', { name: 'Connect assistant' }))
  const dialog = within(await screen.findByRole('dialog', { name: 'Connect assistant' }))
  expect(dialog.queryByRole('option', { name: 'Automatic' })).toBeNull()
  expect((dialog.getByLabelText('Open new conversations') as HTMLSelectElement).value).toBe('blocked')
  fireEvent.change(dialog.getByLabelText('Destination host (optional)'), { target: { value: 'client.example' } })
  fireEvent.change(dialog.getByLabelText('Token name'), { target: { value: 'Agent' } })
  fireEvent.change(dialog.getByLabelText('Open new conversations'), { target: { value: 'ask' } })
  fireEvent.click(dialog.getByRole('switch', { name: 'Read my conversations via MCP' }))
  const skills = dialog.getByRole('switch', { name: 'List and read the skills I can use' }) as HTMLInputElement
  expect(skills.checked).toBe(false)
  fireEvent.click(skills)
  const questions = dialog.getByRole('switch', {
    name: 'Answer questions in conversations this assistant opened',
  }) as HTMLInputElement
  expect(questions.checked).toBe(false)
  fireEvent.click(questions)
  const files = dialog.getByRole('switch', { name: 'Search and read documents in my spaces' }) as HTMLInputElement
  const turnFiles = dialog.getByRole('switch', {
    name: 'Let conversations this assistant opened read my documents',
  }) as HTMLInputElement
  expect(turnFiles.disabled).toBe(true)
  fireEvent.click(files)
  expect(turnFiles.disabled).toBe(false)
  const attach = dialog.getByRole('switch', { name: 'Attach files from My files to its messages' }) as HTMLInputElement
  expect(attach.disabled).toBe(true)
  fireEvent.click(turnFiles)
  expect(turnFiles.checked).toBe(true)
  expect(attach.disabled).toBe(false)
  fireEvent.click(attach)
  expect(attach.checked).toBe(true)
  fireEvent.click(files)
  expect(turnFiles.checked).toBe(false)
  expect(attach.checked).toBe(false)
  const cli = dialog.getByLabelText('Run my coding agents') as HTMLSelectElement
  expect(cli.value).toBe('off')
  expect([...cli.options].map((o) => o.value)).toEqual(['off', 'ask'])
  const accounts = () =>
    dialog.getByRole('switch', { name: 'Propose which of my coding agent accounts to use' }) as HTMLInputElement
  expect(accounts().disabled).toBe(true)
  fireEvent.change(cli, { target: { value: 'ask' } })
  expect(accounts().checked).toBe(false)
  fireEvent.click(accounts())
  fireEvent.change(cli, { target: { value: 'off' } })
  expect(accounts().checked).toBe(false)
  fireEvent.change(cli, { target: { value: 'ask' } })
  expect(accounts().checked).toBe(false)
  fireEvent.click(accounts())
  const waiting = dialog.getByRole('switch', {
    name: 'See which of my conversations wait for my permission',
  }) as HTMLInputElement
  expect(waiting.checked).toBe(false)
  fireEvent.click(waiting)
  fireEvent.click(dialog.getByRole('button', { name: 'Create token' }))
  await waitFor(() =>
    expect(sent(calls, 'POST', '/api/workspaces/1/tokens')).toEqual([
      expect.objectContaining({
        name: 'Agent',
        read_conversations: true,
        assistant: {
          open: 'ask',
          host: 'client.example',
          files: false,
          change: false,
          shared: false,
          routines: false,
          skills: true,
          questions: true,
          turn_files: false,
          attach: false,
          cli: 'ask',
          cli_accounts: true,
          waiting: true,
          load: false,
          write_docs: false,
          boards: false,
          apps: false,
        },
      }),
    ]),
  )
})

test('an assistant whose conversations may read documents is saved with its switches', async () => {
  const calls = fakeFetch({
    'GET /api/workspaces/1/tokens': { body: { tokens: [] } },
    'POST /api/workspaces/1/tokens': { status: 201, body: { ...token({}), token: 'ttp_fake-test-token' } },
  })
  render(<SettingsPage me={me} workspace={member} tab="tokens" />)
  fireEvent.click(await screen.findByRole('button', { name: 'Connect assistant' }))
  const dialog = within(await screen.findByRole('dialog', { name: 'Connect assistant' }))
  fireEvent.change(dialog.getByLabelText('Token name'), { target: { value: 'Reader' } })
  fireEvent.change(dialog.getByLabelText('Open new conversations'), { target: { value: 'ask' } })
  fireEvent.click(dialog.getByRole('switch', { name: 'Search and read documents in my spaces' }))
  fireEvent.click(dialog.getByRole('switch', { name: 'Let conversations this assistant opened read my documents' }))
  fireEvent.click(dialog.getByRole('switch', { name: 'Attach files from My files to its messages' }))
  fireEvent.click(dialog.getByRole('button', { name: 'Create token' }))
  await waitFor(() =>
    expect(sent(calls, 'POST', '/api/workspaces/1/tokens')).toEqual([
      expect.objectContaining({ assistant: expect.objectContaining({ files: true, turn_files: true, attach: true }) }),
    ]),
  )
})

test('admins edit one connected assistant using the displayed revision', async () => {
  const assistant = {
    open: 'blocked',
    host: 'client.example',
    files: false,
    change: false,
    shared: false,
    routines: false,
  }
  const calls = fakeFetch({
    'GET /api/workspaces/1/tokens': { body: { tokens: [token({ assistant })] } },
    'PATCH /api/workspaces/1/tokens/3': { status: 204 },
  })
  render(<SettingsPage me={me} workspace={admin} tab="tokens" />)
  fireEvent.click(await screen.findByRole('button', { name: 'Edit permissions' }))
  const dialog = within(await screen.findByRole('dialog'))
  const skills = dialog.getByRole('switch', { name: 'List and read the skills I can use' }) as HTMLInputElement
  expect(skills.checked).toBe(false)
  fireEvent.change(dialog.getByLabelText('Open new conversations'), { target: { value: 'automatic' } })
  fireEvent.click(dialog.getByRole('switch', { name: 'Manage my routines' }))
  fireEvent.click(dialog.getByRole('button', { name: 'Save permissions' }))
  await waitFor(() =>
    expect(sent(calls, 'PATCH', '/api/workspaces/1/tokens/3')).toEqual([
      {
        scope_revision: 'initial',
        read_conversations: false,
        assistant: { ...assistant, open: 'automatic', routines: true },
      },
    ]),
  )
})

test('widening a connected assistant asks for the password only once the server says so', async () => {
  const assistant = { open: 'blocked', host: '', files: false, change: false, shared: false, routines: false }
  const calls = fakeFetch({
    'GET /api/workspaces/1/tokens': { body: { tokens: [token({ assistant })] } },
    'PATCH /api/workspaces/1/tokens/3': (call) =>
      (call.body as { password?: string }).password
        ? { status: 204 }
        : { status: 403, body: { code: 'access_reauth_required', error: 'x' } },
  })
  render(<SettingsPage me={me} workspace={admin} tab="tokens" />)
  fireEvent.click(await screen.findByRole('button', { name: 'Edit permissions' }))
  const dialog = within(await screen.findByRole('dialog'))
  fireEvent.click(dialog.getByRole('switch', { name: 'Manage my routines' }))
  expect(dialog.queryByLabelText('Your password')).toBeNull()
  fireEvent.click(dialog.getByRole('button', { name: 'Save permissions' }))
  const password = await dialog.findByLabelText('Your password')
  const save = dialog.getByRole('button', { name: 'Save permissions' }) as HTMLButtonElement
  expect(save.disabled).toBe(true)
  fireEvent.change(password, { target: { value: proof.password } })
  fireEvent.click(save)
  await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
  expect(sent(calls, 'PATCH', '/api/workspaces/1/tokens/3')).toEqual([
    expect.not.objectContaining({ password: expect.anything() }),
    expect.objectContaining({ ...proof, assistant: { ...assistant, routines: true } }),
  ])
})

test('an account with no password is told it cannot widen a token', async () => {
  const calls = fakeFetch({ 'GET /api/workspaces/1/tokens': { body: { tokens: [token({})] } } })
  render(<SettingsPage me={{ ...me, has_password: false }} workspace={member} tab="tokens" />)
  fireEvent.click(await screen.findByRole('switch', { name: 'Read my conversations via MCP laptop: Claude Code' }))
  const dialog = within(await screen.findByRole('dialog'))
  expect(dialog.getByText(/this account has none/)).toBeTruthy()
  expect(dialog.queryByRole('button', { name: 'Allow access' })).toBeNull()
  expect(sent(calls, 'PATCH', '/api/workspaces/1/tokens/3')).toEqual([])
})

test('the consent page leaves out the load switch, for an operator too', () => {
  const grant = { ...restricted, load: true }
  const { rerender } = render(<AssistantGrant value={grant} admin operator onChange={() => {}} />)
  expect(screen.getByRole('switch', { name: /^Read a summary of this server/ })).toBeDefined()
  rerender(<AssistantGrant value={grant} admin operator fixedHost onChange={() => {}} />)
  expect(screen.queryByRole('switch', { name: /^Read a summary of this server/ })).toBeNull()
  expect(screen.getByRole('switch', { name: 'See which of my conversations wait for my permission' })).toBeDefined()
})

test('only an operator is offered the load switch, and a token that has it can lose it', async () => {
  const name = /^Read a summary of this server/
  const assistant = { open: 'blocked', host: '', files: false, change: false, shared: false, routines: false }
  const calls = fakeFetch({
    'GET /api/workspaces/1/tokens': { body: { tokens: [token({ assistant: { ...assistant, load: true } })] } },
    'POST /api/workspaces/1/tokens': { status: 201, body: { ...token({}), token: 'ttp_fake-test-token' } },
    'PATCH /api/workspaces/1/tokens/3': { status: 204 },
  })
  const page = render(<SettingsPage me={me} workspace={admin} tab="tokens" />)
  fireEvent.click(await screen.findByRole('button', { name: 'Connect assistant' }))
  const plain = within(await screen.findByRole('dialog', { name: 'Connect assistant' }))
  expect(plain.queryByRole('switch', { name })).toBeNull()
  page.unmount()

  const again = render(<SettingsPage me={me} workspace={admin} tab="tokens" />)
  fireEvent.click(await screen.findByRole('button', { name: 'Edit permissions' }))
  fireEvent.click(within(await screen.findByRole('dialog')).getByRole('switch', { name }))
  fireEvent.click(within(screen.getByRole('dialog')).getByRole('button', { name: 'Save permissions' }))
  await waitFor(() =>
    expect(sent(calls, 'PATCH', '/api/workspaces/1/tokens/3')).toEqual([
      expect.objectContaining({ assistant: { ...assistant, load: false } }),
    ]),
  )
  again.unmount()

  render(<SettingsPage me={{ ...me, is_operator: true }} workspace={admin} tab="tokens" />)
  fireEvent.click(await screen.findByRole('button', { name: 'Connect assistant' }))
  const dialog = within(await screen.findByRole('dialog', { name: 'Connect assistant' }))
  const load = dialog.getByRole('switch', { name }) as HTMLInputElement
  expect(load.checked).toBe(false)
  fireEvent.click(load)
  fireEvent.change(dialog.getByLabelText('Token name'), { target: { value: 'Monitor' } })
  fireEvent.click(dialog.getByRole('button', { name: 'Create token' }))
  await waitFor(() =>
    expect(sent(calls, 'POST', '/api/workspaces/1/tokens')).toEqual([
      expect.objectContaining({ assistant: expect.objectContaining({ load: true, waiting: false }) }),
    ]),
  )
})

test('OAuth shows the server-checked destination and clears permissions when changing workspace', async () => {
  window.history.replaceState(null, '', '/oauth/authorize?client_id=test')
  const calls = fakeFetch({
    'POST /api/me/assistant-consent': { body: { name: 'Studio', host: 'assistant.example' } },
    'POST /api/workspaces/2/assistant-consent': { status: 400, body: { code: 'bad_request', error: 'expired' } },
  })
  render(<AssistantConsentPage me={{ ...me, workspaces: [admin, { id: 2, name: 'Other', role: 'member' }] }} />)
  await screen.findByText('assistant.example')
  expect(screen.getByText('Studio')).toBeTruthy()
  expect(screen.queryByLabelText('Destination host (optional)')).toBeNull()
  expect(screen.queryByRole('switch', { name: /^Read a summary of this server/ })).toBeNull()
  expect(calls.filter((c) => c.path.includes('/workspaces/'))).toHaveLength(0)
  fireEvent.change(screen.getByLabelText('Open new conversations'), { target: { value: 'automatic' } })
  fireEvent.click(screen.getByRole('switch', { name: 'Read my conversations via MCP' }))
  fireEvent.change(screen.getByLabelText('Workspace'), { target: { value: '2' } })
  expect(screen.queryByRole('option', { name: 'Automatic' })).toBeNull()
  expect((screen.getByLabelText('Open new conversations') as HTMLSelectElement).value).toBe('blocked')
  expect(screen.queryByLabelText('Run my coding agents')).toBeNull()
  expect(screen.queryByRole('switch', { name: /coding agent accounts/ })).toBeNull()
  fireEvent.click(screen.getByRole('button', { name: 'Allow access' }))
  await waitFor(() =>
    expect(sent(calls, 'POST', '/api/workspaces/2/assistant-consent')).toEqual([
      {
        query: 'client_id=test',
        allow: true,
        read_conversations: false,
        assistant: {
          open: 'blocked',
          host: '',
          files: false,
          routines: false,
          shared: false,
          change: false,
          skills: false,
          questions: false,
          turn_files: false,
          attach: false,
          waiting: false,
          load: false,
          write_docs: false,
          boards: false,
          apps: false,
        },
      },
    ]),
  )
})

test('the approval page offers documents, boards and apps apart, each off, and sends only what was ticked', async () => {
  window.history.replaceState(null, '', '/oauth/authorize?client_id=test&boards=true&apps=true')
  const calls = fakeFetch({
    'POST /api/me/assistant-consent': { body: { name: 'Studio', host: 'assistant.example' } },
    'POST /api/workspaces/1/assistant-consent': { status: 400, body: { code: 'bad_request', error: 'expired' } },
  })
  render(<AssistantConsentPage me={me} />)
  const group = within(await screen.findByRole('region', { name: 'Documents, boards and apps' }))
  const names = ['Write documents', 'Use boards', 'Use apps']
  const choices = names.map((name) => group.getByRole('switch', { name }) as HTMLInputElement)
  expect(group.getAllByRole('switch')).toHaveLength(names.length)
  for (const choice of choices) {
    expect(choice.checked).toBe(false)
    const hint = document.getElementById(choice.getAttribute('aria-describedby') ?? '')
    expect(hint?.textContent).toBeTruthy()
  }
  fireEvent.click(choices[1])
  expect(choices.map((x) => x.checked)).toEqual([false, true, false])
  fireEvent.click(screen.getByRole('button', { name: 'Allow access' }))
  await waitFor(() =>
    expect(sent(calls, 'POST', '/api/workspaces/1/assistant-consent')).toEqual([
      expect.objectContaining({
        assistant: expect.objectContaining({ write_docs: false, boards: true, apps: false, files: false }),
      }),
    ]),
  )
})

test('the list says what each connection may change', async () => {
  const assistant = { open: 'blocked', host: '', files: true, change: false, shared: false, routines: false }
  fakeFetch({
    'GET /api/workspaces/1/tokens': {
      body: {
        tokens: [
          token({ id: 3, name: 'Reader', assistant }),
          token({ id: 4, name: 'Writer', assistant: { ...assistant, write_docs: true, apps: true } }),
          token({ id: 5, name: 'Planner', assistant: { ...assistant, boards: true } }),
        ],
      },
    },
  })
  render(<SettingsPage me={me} workspace={admin} tab="tokens" />)
  const row = async (name: string) => (await screen.findByText(name)).closest('li')?.textContent ?? ''
  const reader = await row('Reader')
  expect(reader).toContain('can’t write documents or use boards or apps')
  const writer = await row('Writer')
  expect(writer).toContain('may write documents')
  expect(writer).toContain('may use apps')
  expect(writer).not.toContain('may use boards')
  const planner = await row('Planner')
  expect(planner).toContain('may use boards')
  expect(planner).not.toContain('may use apps')
})
