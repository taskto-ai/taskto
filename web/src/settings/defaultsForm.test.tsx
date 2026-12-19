// @vitest-environment jsdom

import { cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { afterEach, expect, test, vi } from 'vitest'
import type { Me, OrganizationDefaultValues, OrganizationState, ServerSetting, Workspace } from '../api'
import { setPreferences } from '../i18n'
import { forgetLogin } from '../offline/pendingSignOut'
import { resetSession } from '../session'
import { fakeFetch } from '../test/fakes'
import { bytesOfDraft, modeInForce, quotaInForce, serverQuota, sizeDraft } from './defaultsInForce'
import { SettingsPage } from './SettingsPage'

const MiB = 1024 ** 2
const GiB = 1024 ** 3

const me: Me = {
  user: { id: 1, email: 'owner@example.com', name: 'Owner' },
  workspaces: [],
  can_create_workspace: false,
  has_password: true,
  password_login: true,
  is_operator: true,
}
const admin: Workspace = { id: 1, name: 'Home', role: 'admin' }
const member: Workspace = { id: 1, name: 'Home', role: 'member' }
const organizationPath = '/api/workspaces/1/organization'
const settingsPath = '/api/workspaces/1/server-settings'

afterEach(() => {
  cleanup()
  resetSession()
  forgetLogin(1, 'first')
  window.localStorage.clear()
  setPreferences({ user: null })
  vi.unstubAllGlobals()
})

const setting = (name: string, value: string): ServerSetting => ({
  name,
  group: 'limits',
  value,
  source: 'default',
  secret: false,
  editable: true,
  restart_required: false,
  pending_restart: false,
  saved_ignored: false,
  guarded: false,
})

const serverSettings = (workspace: string, user: string, creation: string) => ({
  settings: [
    setting('storage_quota_workspace', workspace),
    setting('storage_quota_user', user),
    setting('workspace_creation', creation),
  ],
})

const stateOf = (defaults: OrganizationDefaultValues): OrganizationState => ({
  organization: { id: 1, name: 'Acme', created_at: '2026-12-18T09:00:00.000Z' },
  defaults,
  workspaces: [{ id: 1, name: 'Home', in_organization: true }],
  admins: [],
})

function show(
  state: OrganizationState,
  server = serverSettings('1GiB', '', 'anyone'),
  routes: Parameters<typeof fakeFetch>[0] = {},
) {
  const calls = fakeFetch({
    [`GET ${organizationPath}`]: () => ({ body: state }),
    [`GET ${settingsPath}`]: { body: server },
    ...routes,
  })
  render(<SettingsPage me={me} workspace={admin} area="server" tab="organization" />)
  return calls
}

const row = async (name: string) => {
  const field = await screen.findByLabelText(name)
  return field.closest('li') as HTMLElement
}

test('each default shows the server’s value beside it and which of the two is in force', async () => {
  show(stateOf({ storage_quota_workspace: 500 * MiB, storage_quota_user: 2 * GiB, workspace_creation: 'admins' }))
  const workspaces = within(await row('Storage for each workspace'))
  expect(workspaces.getByText('Server’s value').nextElementSibling?.textContent).toBe('1 GiB')
  expect(workspaces.getByText('In force').nextElementSibling?.textContent).toContain('500 MiB')
  expect(workspaces.getByText('From the organization')).toBeTruthy()
  const users = within(await row('Storage for each personal space'))
  expect(users.getByText('Server’s value').nextElementSibling?.textContent).toBe('Unlimited')
  expect(users.getByText('In force').nextElementSibling?.textContent).toContain('2 GiB')
  expect(users.getByText('From the organization')).toBeTruthy()
  const creation = within(await row('Who may create workspaces'))
  expect(creation.getByText('Server’s value').nextElementSibling?.textContent).toBe('Anyone signed in')
  expect(creation.getByText('In force').nextElementSibling?.textContent).toContain('Admins')
  expect(creation.getByText('From the organization')).toBeTruthy()
})

test('a default that is looser than the server’s is shown as not in force', async () => {
  show(
    stateOf({ storage_quota_workspace: 2 * GiB, storage_quota_user: 0, workspace_creation: 'anyone' }),
    serverSettings('1GiB', '', 'off'),
  )
  const workspaces = within(await row('Storage for each workspace'))
  expect(workspaces.getByText('In force').nextElementSibling?.textContent).toContain('1 GiB')
  expect(workspaces.getByText('From the server')).toBeTruthy()
  const creation = within(await row('Who may create workspaces'))
  expect(creation.getByText('In force').nextElementSibling?.textContent).toContain('Nobody')
  expect(creation.getByText('From the server')).toBeTruthy()
})

test('editing a default updates what is in force before it is saved', async () => {
  show(stateOf({ storage_quota_workspace: 0, storage_quota_user: 0, workspace_creation: 'anyone' }))
  fireEvent.change(await screen.findByLabelText('Storage for each workspace'), { target: { value: '300 MiB' } })
  const workspaces = within(await row('Storage for each workspace'))
  expect(workspaces.getByText('In force').nextElementSibling?.textContent).toContain('300 MiB')
  expect(workspaces.getByText('From the organization')).toBeTruthy()
})

test('saving sends only what changed and shows the saved values', async () => {
  const state = stateOf({ storage_quota_workspace: 0, storage_quota_user: 0, workspace_creation: 'anyone' })
  const calls = show(state, serverSettings('1GiB', '', 'anyone'), {
    [`PATCH ${organizationPath}/defaults`]: (call) => {
      Object.assign(state.defaults as OrganizationDefaultValues, call.body)
      return { body: state }
    },
  })
  const save = await screen.findByRole('button', { name: 'Save defaults' })
  expect((save as HTMLButtonElement).disabled).toBe(true)
  fireEvent.change(screen.getByLabelText('Storage for each personal space'), { target: { value: '5 GiB' } })
  fireEvent.change(screen.getByLabelText('Who may create workspaces'), { target: { value: 'off' } })
  fireEvent.click(screen.getByRole('button', { name: 'Save defaults' }))
  await waitFor(() => expect(calls.some((c) => c.method === 'PATCH')).toBe(true))
  expect(calls.find((c) => c.method === 'PATCH')?.body).toEqual({
    storage_quota_user: 5 * GiB,
    workspace_creation: 'off',
  })
  await waitFor(() =>
    expect((screen.getByRole('button', { name: 'Save defaults' }) as HTMLButtonElement).disabled).toBe(true),
  )
  expect((screen.getByLabelText('Storage for each personal space') as HTMLInputElement).value).toBe('5 GiB')
})

test('clearing a quota sends 0, which is no default', async () => {
  const state = stateOf({ storage_quota_workspace: 500 * MiB, storage_quota_user: 0, workspace_creation: 'anyone' })
  const calls = show(state, serverSettings('1GiB', '', 'anyone'), {
    [`PATCH ${organizationPath}/defaults`]: () => ({ body: state }),
  })
  fireEvent.change(await screen.findByLabelText('Storage for each workspace'), { target: { value: '' } })
  fireEvent.click(screen.getByRole('button', { name: 'Save defaults' }))
  await waitFor(() => expect(calls.some((c) => c.method === 'PATCH')).toBe(true))
  expect(calls.find((c) => c.method === 'PATCH')?.body).toEqual({ storage_quota_workspace: 0 })
})

test('a failed read of the server’s settings still shows the form, saves, and says the server’s value is not available', async () => {
  const state = stateOf({ storage_quota_workspace: 500 * MiB, storage_quota_user: 0, workspace_creation: 'anyone' })
  const calls = show(state, serverSettings('', '', 'anyone'), {
    [`GET ${settingsPath}`]: { status: 500, body: { error: 'broken' } },
    [`PATCH ${organizationPath}/defaults`]: (call) => {
      Object.assign(state.defaults as OrganizationDefaultValues, call.body)
      return { body: state }
    },
  })
  const workspaces = within(await row('Storage for each workspace'))
  expect(workspaces.getByText('Server’s value').nextElementSibling?.textContent).toBe('Not available')
  expect(workspaces.getByText('In force').nextElementSibling?.textContent).toBe('Not available')
  const creation = within(await row('Who may create workspaces'))
  expect(creation.getByText('Server’s value').nextElementSibling?.textContent).toBe('Not available')
  expect(creation.getByText('In force').nextElementSibling?.textContent).toBe('Not available')
  expect(screen.getAllByRole('alert').length).toBeGreaterThan(0)
  expect((screen.getByLabelText('Storage for each workspace') as HTMLInputElement).value).toBe('500 MiB')
  fireEvent.change(screen.getByLabelText('Storage for each workspace'), { target: { value: '1 GiB' } })
  fireEvent.click(screen.getByRole('button', { name: 'Save defaults' }))
  await waitFor(() => expect(calls.some((c) => c.method === 'PATCH')).toBe(true))
  expect(calls.find((c) => c.method === 'PATCH')?.body).toEqual({ storage_quota_workspace: GiB })
})

test('an unknown creation mode on the server is shown as not available', async () => {
  show(
    stateOf({ storage_quota_workspace: 0, storage_quota_user: 0, workspace_creation: 'anyone' }),
    serverSettings('', '', 'everyone'),
  )
  const creation = within(await row('Who may create workspaces'))
  expect(creation.getByText('Server’s value').nextElementSibling?.textContent).toBe('Not available')
  expect(creation.getByText('In force').nextElementSibling?.textContent).toBe('Not available')
})

test('what is in force is announced when it changes', async () => {
  show(stateOf({ storage_quota_workspace: 0, storage_quota_user: 0, workspace_creation: 'anyone' }))
  const rows = [
    await row('Storage for each workspace'),
    await row('Storage for each personal space'),
    await row('Who may create workspaces'),
  ]
  for (const item of rows) {
    expect(within(item).getByText('In force').nextElementSibling?.getAttribute('role')).toBe('status')
  }
})

test('the hint under a size is its help text alone', async () => {
  show(stateOf({ storage_quota_workspace: 500 * MiB, storage_quota_user: 0, workspace_creation: 'anyone' }))
  const input = await screen.findByLabelText('Storage for each workspace')
  const hint = document.getElementById(input.getAttribute('aria-describedby')?.split(' ')[0] ?? '')
  expect(hint?.textContent).toBe('The most a workspace in the organization may store.')
})

test('the largest whole number of bytes is accepted and one more is refused', async () => {
  const state = stateOf({ storage_quota_workspace: 0, storage_quota_user: 0, workspace_creation: 'anyone' })
  const calls = show(state, serverSettings('', '', 'anyone'), {
    [`PATCH ${organizationPath}/defaults`]: () => ({ body: state }),
  })
  const input = await screen.findByLabelText('Storage for each workspace')
  fireEvent.change(input, { target: { value: '9007199254740992' } })
  expect(await screen.findByText(/Use a size such as 512 MiB/)).toBeTruthy()
  expect((screen.getByRole('button', { name: 'Save defaults' }) as HTMLButtonElement).disabled).toBe(true)
  fireEvent.change(input, { target: { value: '9007199254740991' } })
  await waitFor(() => expect(screen.queryByText(/Use a size such as 512 MiB/)).toBeNull())
  fireEvent.click(screen.getByRole('button', { name: 'Save defaults' }))
  await waitFor(() => expect(calls.some((c) => c.method === 'PATCH')).toBe(true))
  expect(calls.find((c) => c.method === 'PATCH')?.body).toEqual({ storage_quota_workspace: 9007199254740991 })
})

test('0 GiB clears the default like an empty field', async () => {
  const state = stateOf({ storage_quota_workspace: 0, storage_quota_user: 2 * GiB, workspace_creation: 'anyone' })
  const calls = show(state, serverSettings('', '', 'anyone'), {
    [`PATCH ${organizationPath}/defaults`]: () => ({ body: state }),
  })
  fireEvent.change(await screen.findByLabelText('Storage for each personal space'), { target: { value: '0 GiB' } })
  expect(screen.queryByText(/Use a size such as 512 MiB/)).toBeNull()
  fireEvent.click(screen.getByRole('button', { name: 'Save defaults' }))
  await waitFor(() => expect(calls.some((c) => c.method === 'PATCH')).toBe(true))
  expect(calls.find((c) => c.method === 'PATCH')?.body).toEqual({ storage_quota_user: 0 })
})

test('a save refused because the caller doesn’t run the server shows its error and keeps the draft', async () => {
  const calls = show(
    stateOf({ storage_quota_workspace: 0, storage_quota_user: 0, workspace_creation: 'anyone' }),
    serverSettings('', '', 'anyone'),
    {
      [`PATCH ${organizationPath}/defaults`]: {
        status: 403,
        body: { error: 'operators only', code: 'operator_only' },
      },
    },
  )
  fireEvent.change(await screen.findByLabelText('Storage for each workspace'), { target: { value: '1 GiB' } })
  fireEvent.click(screen.getByRole('button', { name: 'Save defaults' }))
  expect(await screen.findByText('Only the people who run this server can do this.')).toBeTruthy()
  expect(calls.filter((c) => c.method === 'PATCH')).toHaveLength(1)
  expect((screen.getByLabelText('Storage for each workspace') as HTMLInputElement).value).toBe('1 GiB')
})

test('after a save the form takes the defaults the server answers with', async () => {
  const state = stateOf({ storage_quota_workspace: 0, storage_quota_user: 0, workspace_creation: 'anyone' })
  show(state, serverSettings('', '', 'anyone'), {
    [`PATCH ${organizationPath}/defaults`]: (call) => {
      Object.assign(state.defaults as OrganizationDefaultValues, call.body, { workspace_creation: 'off' })
      return { body: state }
    },
  })
  fireEvent.change(await screen.findByLabelText('Storage for each workspace'), { target: { value: '1 GiB' } })
  fireEvent.click(screen.getByRole('button', { name: 'Save defaults' }))
  await waitFor(() =>
    expect((screen.getByLabelText('Who may create workspaces') as HTMLSelectElement).value).toBe('off'),
  )
  expect((screen.getByLabelText('Storage for each workspace') as HTMLInputElement).value).toBe('1 GiB')
  const creation = within(await row('Who may create workspaces'))
  expect(creation.getByText('In force').nextElementSibling?.textContent).toContain('Nobody')
  expect((screen.getByRole('button', { name: 'Save defaults' }) as HTMLButtonElement).disabled).toBe(true)
})

test('a size that isn’t one blocks the save and says why', async () => {
  const calls = show(stateOf({ storage_quota_workspace: 0, storage_quota_user: 0, workspace_creation: 'anyone' }))
  fireEvent.change(await screen.findByLabelText('Storage for each workspace'), { target: { value: 'lots' } })
  expect(await screen.findByText(/Use a size such as 512 MiB/)).toBeTruthy()
  expect((screen.getByRole('button', { name: 'Save defaults' }) as HTMLButtonElement).disabled).toBe(true)
  expect(calls.some((c) => c.method === 'PATCH')).toBe(false)
})

test('a refused save shows its translated error and keeps the draft', async () => {
  const calls = show(
    stateOf({ storage_quota_workspace: 0, storage_quota_user: 0, workspace_creation: 'anyone' }),
    serverSettings('', '', 'anyone'),
    {
      [`PATCH ${organizationPath}/defaults`]: {
        status: 400,
        body: { error: 'invalid', code: 'organization_defaults_invalid', params: { field: 'storage_quota_user' } },
      },
    },
  )
  fireEvent.change(await screen.findByLabelText('Storage for each personal space'), { target: { value: '1 GiB' } })
  fireEvent.click(screen.getByRole('button', { name: 'Save defaults' }))
  expect(await screen.findByRole('alert')).toBeTruthy()
  expect(calls.filter((c) => c.method === 'PATCH')).toHaveLength(1)
  expect((screen.getByLabelText('Storage for each personal space') as HTMLInputElement).value).toBe('1 GiB')
})

test('the form is not shown while the server has no organization', async () => {
  const calls = fakeFetch({
    [`GET ${organizationPath}`]: { body: { organization: null, defaults: null, workspaces: [], admins: [] } },
  })
  render(<SettingsPage me={me} workspace={admin} area="server" tab="organization" />)
  await screen.findByRole('button', { name: 'Create organization' })
  expect(screen.queryByText('Defaults for the organization’s workspaces')).toBeNull()
  expect(calls.filter((c) => c.path === settingsPath)).toEqual([])
})

test('someone who doesn’t run the server neither sees the form nor asks for it', async () => {
  const calls = fakeFetch({})
  render(<SettingsPage me={me} workspace={member} area="server" tab="organization" />)
  await screen.findByRole('heading', { name: 'Profile', level: 1 })
  cleanup()
  render(<SettingsPage me={{ ...me, is_operator: false }} workspace={admin} area="server" tab="organization" />)
  await screen.findByRole('heading', { name: 'Profile', level: 1 })
  expect(screen.queryByText('Defaults for the organization’s workspaces')).toBeNull()
  expect(screen.queryByRole('button', { name: 'Save defaults' })).toBeNull()
  expect(calls.filter((c) => c.path === organizationPath || c.path === settingsPath)).toEqual([])
})

test('the form is in Brazilian Portuguese too', async () => {
  setPreferences({ user: 'pt-BR' })
  show(stateOf({ storage_quota_workspace: 500 * MiB, storage_quota_user: 0, workspace_creation: 'anyone' }))
  const workspaces = within(await row('Armazenamento de cada espaço de trabalho'))
  expect(workspaces.getByText('Valor do servidor')).toBeTruthy()
  expect(workspaces.getByText('Da organização')).toBeTruthy()
  expect(screen.getByRole('button', { name: 'Salvar padrões' })).toBeTruthy()
})

test('the stricter quota is in force, the smaller non-zero one, and equal values are the server’s', () => {
  expect(quotaInForce(GiB, 500 * MiB)).toEqual({ value: 500 * MiB, source: 'organization' })
  expect(quotaInForce(300 * MiB, 500 * MiB)).toEqual({ value: 300 * MiB, source: 'server' })
  expect(quotaInForce(0, 500 * MiB)).toEqual({ value: 500 * MiB, source: 'organization' })
  expect(quotaInForce(500 * MiB, 0)).toEqual({ value: 500 * MiB, source: 'server' })
  expect(quotaInForce(500 * MiB, 500 * MiB)).toEqual({ value: 500 * MiB, source: 'server' })
  expect(quotaInForce(0, 0)).toEqual({ value: 0, source: 'server' })
})

test('the stricter creation mode is in force, and equal modes are the server’s', () => {
  expect(modeInForce('anyone', 'admins')).toEqual({ value: 'admins', source: 'organization' })
  expect(modeInForce('admins', 'off')).toEqual({ value: 'off', source: 'organization' })
  expect(modeInForce('off', 'anyone')).toEqual({ value: 'off', source: 'server' })
  expect(modeInForce('admins', 'admins')).toEqual({ value: 'admins', source: 'server' })
})

test('sizes are read and written the way the server settings do', () => {
  expect(sizeDraft(0)).toBe('')
  expect(sizeDraft(2 * GiB)).toBe('2 GiB')
  expect(sizeDraft(1536 * MiB)).toBe('1536 MiB')
  expect(sizeDraft(1000)).toBe('1000')
  expect(bytesOfDraft('')).toBe(0)
  expect(bytesOfDraft('512MiB')).toBe(512 * MiB)
  expect(bytesOfDraft('lots')).toBeNull()
  expect(bytesOfDraft('9007199254740993')).toBeNull()
  expect(serverQuota('')).toBe(0)
  expect(serverQuota('1GiB')).toBe(GiB)
  expect(serverQuota(undefined)).toBeNull()
})
