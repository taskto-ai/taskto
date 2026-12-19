// @vitest-environment jsdom

import { cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { afterEach, expect, test, vi } from 'vitest'
import type { Invite, Me, Member, OrganizationView, Workspace } from '../api'
import { setPreferences } from '../i18n'
import { forgetLogin } from '../offline/pendingSignOut'
import { resetSession } from '../session'
import { fakeFetch } from '../test/fakes'
import { SettingsPage } from './SettingsPage'

const me: Me = {
  user: { id: 5, email: 'ola@example.com', name: 'Ola' },
  workspaces: [],
  can_create_workspace: false,
  has_password: true,
  password_login: true,
  is_operator: false,
  is_org_admin: true,
}
const member: Workspace = { id: 1, name: 'Home', role: 'member' }

afterEach(() => {
  cleanup()
  resetSession()
  forgetLogin(1, 'first')
  window.localStorage.clear()
  setPreferences({ user: null })
  vi.unstubAllGlobals()
})

const view: OrganizationView = {
  organization: { id: 1, name: 'Acme', created_at: '2026-12-18T09:00:00.000Z' },
  workspaces: [
    { id: 1, name: 'Home', members: 2 },
    { id: 2, name: 'Finance', members: 1 },
  ],
}
const dana: Member = {
  id: 7,
  email: 'dana@example.com',
  name: 'Dana',
  role: 'admin',
  joined_at: '2026-12-01T09:00:00.000Z',
}
const lee: Member = {
  id: 8,
  email: 'lee@example.com',
  name: 'Lee',
  role: 'member',
  joined_at: '2026-12-02T09:00:00.000Z',
}

function show(routes: Parameters<typeof fakeFetch>[0] = {}, who: Me = me) {
  const members = [dana, lee]
  const invites: Invite[] = []
  const calls = fakeFetch({
    'GET /api/organization': { body: view },
    'GET /api/organization/workspaces/1/members': () => ({ body: { members } }),
    'GET /api/organization/workspaces/1/invites': () => ({ body: { invites } }),
    'GET /api/organization/workspaces/2/members': { body: { members: [dana] } },
    'GET /api/organization/workspaces/2/invites': { body: { invites: [] } },
    ...routes,
  })
  render(<SettingsPage me={who} workspace={member} area="settings" tab="organization-members" />)
  return calls
}

test('an org admin sees the organization’s workspaces and the members of the one they pick', async () => {
  const calls = show()
  const table = await screen.findByRole('table', { name: 'Members of Home' })
  expect(within(table).getByText('Dana')).toBeTruthy()
  expect(within(table).getByText('lee@example.com')).toBeTruthy()
  fireEvent.change(screen.getByLabelText('Workspace'), { target: { value: '2' } })
  expect(await screen.findByRole('table', { name: 'Members of Finance' })).toBeTruthy()
  expect(calls.some((c) => c.path === '/api/organization/workspaces/2/members')).toBe(true)
  expect(calls.every((c) => c.path.startsWith('/api/organization'))).toBe(true)
})

test('a role changes only after confirming, through the organization’s route', async () => {
  const calls = show({ 'PATCH /api/organization/workspaces/1/members/8': { status: 204 } })
  const table = await screen.findByRole('table', { name: 'Members of Home' })
  fireEvent.change(within(table).getByLabelText('Role of Lee'), { target: { value: 'admin' } })
  expect(calls.some((c) => c.method === 'PATCH')).toBe(false)
  fireEvent.click(await screen.findByRole('button', { name: 'Make admin' }))
  await waitFor(() => expect(calls.find((c) => c.method === 'PATCH')?.body).toEqual({ role: 'admin' }))
})

test('removing the last admin shows the translated refusal and changes nothing on screen', async () => {
  show({
    'DELETE /api/organization/workspaces/1/members/7': {
      status: 409,
      body: { error: 'a workspace needs at least one admin', code: 'last_admin' },
    },
  })
  const table = await screen.findByRole('table', { name: 'Members of Home' })
  fireEvent.click(within(table).getByRole('button', { name: 'Remove member Dana' }))
  fireEvent.click(await screen.findByRole('button', { name: 'Remove member' }))
  expect(await screen.findByRole('alert')).toBeTruthy()
  expect(within(screen.getByRole('table', { name: 'Members of Home' })).getByText('Dana')).toBeTruthy()
})

test('an invitation goes to the organization’s route and shows its link once', async () => {
  const calls = show({
    'POST /api/organization/workspaces/1/invites': {
      status: 201,
      body: {
        id: 3,
        email: 'new@example.com',
        role: 'member',
        created_at: '2026-12-18T09:00:00.000Z',
        expires_at: '2026-12-25T09:00:00.000Z',
        token: 'tok123',
      },
    },
  })
  fireEvent.change(await screen.findByLabelText(/Email/), { target: { value: 'new@example.com' } })
  fireEvent.click(screen.getByRole('button', { name: 'Invite' }))
  expect(await screen.findByDisplayValue(/\/invite#tok123$/)).toBeTruthy()
  expect(calls.find((c) => c.method === 'POST')?.body).toEqual({ email: 'new@example.com', role: 'member' })
})

test('a person who is not an org admin is told the page is not theirs', async () => {
  const calls = fakeFetch({})
  render(
    <SettingsPage me={{ ...me, is_org_admin: false }} workspace={member} area="settings" tab="organization-members" />,
  )
  expect(await screen.findByText(/Only org admins can open this page/)).toBeTruthy()
  expect(calls.filter((c) => c.path.startsWith('/api/organization'))).toHaveLength(0)
})

test('the page is in Brazilian Portuguese too', async () => {
  setPreferences({ user: 'pt-BR' })
  show()
  expect(await screen.findByRole('table', { name: 'Membros de Home' })).toBeTruthy()
})

test('an org admin who is also a member cannot change their own role, and the refusal is translated', async () => {
  const self: Member = { ...lee, id: 5, name: 'Ola', email: 'ola@example.com' }
  show({
    'GET /api/organization/workspaces/1/members': { body: { members: [dana, self] } },
    'POST /api/organization/workspaces/1/invites': {
      status: 403,
      body: { error: 'an org admin cannot grant themselves access', code: 'org_admin_self_grant' },
    },
  })
  const table = await screen.findByRole('table', { name: 'Members of Home' })
  expect((within(table).getByLabelText('Role of Ola') as HTMLSelectElement).disabled).toBe(true)
  expect((within(table).getByLabelText('Role of Dana') as HTMLSelectElement).disabled).toBe(false)
  fireEvent.change(await screen.findByLabelText(/Email/), { target: { value: 'ola@example.com' } })
  fireEvent.click(screen.getByRole('button', { name: 'Invite' }))
  expect((await screen.findByRole('alert')).textContent).toMatch(/can’t invite themselves/)
})
