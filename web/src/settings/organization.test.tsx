// @vitest-environment jsdom

import { cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { afterEach, expect, test, vi } from 'vitest'
import type { Me, OrganizationState, Workspace } from '../api'
import { setPreferences } from '../i18n'
import { forgetLogin } from '../offline/pendingSignOut'
import { resetSession } from '../session'
import { fakeFetch } from '../test/fakes'
import { SettingsPage } from './SettingsPage'

const me: Me = {
  user: { id: 1, email: 'owner@example.com', name: 'Owner' },
  workspaces: [],
  can_create_workspace: false,
  has_password: true,
  password_login: true,
  is_operator: true,
}
const admin: Workspace = { id: 1, name: 'Home', role: 'admin' }
const path = '/api/workspaces/1/organization'

afterEach(() => {
  cleanup()
  resetSession()
  forgetLogin(1, 'first')
  window.localStorage.clear()
  setPreferences({ user: null })
  vi.unstubAllGlobals()
})

const none: OrganizationState = { organization: null, defaults: null, workspaces: [], admins: [] }
const made: OrganizationState = {
  organization: { id: 1, name: 'Acme', created_at: '2026-12-18T09:00:00.000Z' },
  defaults: { storage_quota_workspace: 0, storage_quota_user: 0, workspace_creation: 'anyone' },
  workspaces: [
    { id: 1, name: 'Home', in_organization: true },
    { id: 2, name: 'Finance', in_organization: false },
  ],
  admins: [{ user_id: 3, name: 'Dana', email: 'dana@example.com', granted_at: '2026-12-18T09:05:00.000Z' }],
}

function show(state: OrganizationState, routes: Parameters<typeof fakeFetch>[0] = {}) {
  const calls = fakeFetch({
    [`GET ${path}`]: () => ({ body: state }),
    'GET /api/workspaces/1/server-settings': { body: { settings: [] } },
    ...routes,
  })
  render(<SettingsPage me={me} workspace={admin} area="server" tab="organization" />)
  return calls
}

test('a server with no organization offers to create one and sends the name', async () => {
  const state = { ...none }
  const calls = show(state, {
    [`POST ${path}`]: () => {
      Object.assign(state, made)
      return { status: 201, body: made }
    },
  })
  fireEvent.change(await screen.findByLabelText(/Organization name/), { target: { value: 'Acme' } })
  fireEvent.click(screen.getByRole('button', { name: 'Create organization' }))
  expect(await screen.findByRole('table', { name: 'Workspaces and whether they are in the organization' })).toBeTruthy()
  expect(calls.find((c) => c.method === 'POST')?.body).toEqual({ name: 'Acme' })
})

test('the operator adds a workspace, and removes one only after confirming', async () => {
  const state = structuredClone(made)
  const calls = show(state, {
    'PUT /api/workspaces/1/organization/workspaces/2': () => {
      state.workspaces[1].in_organization = true
      return { status: 204 }
    },
    'DELETE /api/workspaces/1/organization/workspaces/2': () => {
      state.workspaces[1].in_organization = false
      return { status: 204 }
    },
  })
  const table = await screen.findByRole('table', { name: 'Workspaces and whether they are in the organization' })
  expect(within(table).getByText('Not in the organization')).toBeTruthy()
  fireEvent.click(within(table).getByRole('button', { name: 'Add Finance' }))
  await waitFor(() => expect(calls.some((c) => c.method === 'PUT')).toBe(true))
  fireEvent.click(await screen.findByRole('button', { name: 'Remove Finance' }))
  expect(calls.some((c) => c.method === 'DELETE')).toBe(false)
  fireEvent.click(await screen.findByRole('button', { name: 'Remove workspace' }))
  await waitFor(() => expect(calls.some((c) => c.method === 'DELETE')).toBe(true))
})

test('the operator names an org admin by address, including themselves', async () => {
  const state = structuredClone(made)
  const calls = show(state, {
    [`POST ${path}/admins`]: (call) => {
      const email = (call.body as { email: string }).email
      state.admins.push({ user_id: 9, name: 'Owner', email, granted_at: '2026-12-18T10:00:00.000Z' })
      return { status: 201, body: state.admins[state.admins.length - 1] }
    },
  })
  fireEvent.click(await screen.findByRole('button', { name: 'Make me an org admin' }))
  await waitFor(() => expect(screen.queryByRole('button', { name: 'Make me an org admin' })).toBeNull())
  expect(calls.find((c) => c.method === 'POST')?.body).toEqual({ email: 'owner@example.com' })
  fireEvent.change(await screen.findByLabelText(/Email address/), { target: { value: 'dana2@example.com' } })
  fireEvent.click(screen.getByRole('button', { name: 'Make org admin' }))
  await waitFor(() => expect(calls.filter((c) => c.method === 'POST')).toHaveLength(2))
})

test('an org admin is taken off the list only after confirming, and stays a member', async () => {
  const state = structuredClone(made)
  const calls = show(state, {
    [`DELETE ${path}/admins/3`]: () => {
      state.admins = []
      return { status: 204 }
    },
  })
  fireEvent.click(await screen.findByRole('button', { name: 'Remove role Dana' }))
  expect(calls.some((c) => c.method === 'DELETE')).toBe(false)
  expect(await screen.findByText(/stay a member of every workspace/)).toBeTruthy()
  fireEvent.click(screen.getByRole('button', { name: 'Remove role' }))
  expect(await screen.findByText('Nobody is an org admin yet.')).toBeTruthy()
})

test('a refused request shows its translated error', async () => {
  const calls = show(made, {
    [`POST ${path}/admins`]: { status: 404, body: { error: 'member not found', code: 'member_not_found' } },
  })
  fireEvent.change(await screen.findByLabelText(/Email address/), { target: { value: 'nobody@example.com' } })
  fireEvent.click(screen.getByRole('button', { name: 'Make org admin' }))
  expect(await screen.findByRole('alert')).toBeTruthy()
  expect(calls.filter((c) => c.method === 'POST')).toHaveLength(1)
})

test('the page is in Brazilian Portuguese too', async () => {
  setPreferences({ user: 'pt-BR' })
  show(made)
  expect(await screen.findByRole('table', { name: 'Espaços de trabalho e se estão na organização' })).toBeTruthy()
  expect(screen.getByRole('button', { name: 'Tornar-me pessoa administradora da organização' })).toBeTruthy()
})
