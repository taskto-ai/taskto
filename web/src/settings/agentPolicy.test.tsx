// @vitest-environment jsdom

import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'
import type { AgentPolicy, AgentPolicyGroups, Me, Workspace } from '../api'
import { setPreferences } from '../i18n'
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

const policy: AgentPolicy = {
  version: 3,
  denied_classes: ['external'],
  approval_classes: ['browser'],
  allowed_models: ['acme/small', 'cli-claude/default'],
  deny_personal_providers: true,
  deny_personal_cli_logins: false,
  allow_all: 'owner_may',
  denied_spaces: [{ id: 9, generation: 2 }],
  updated_at: '2026-12-10T09:30:00.000Z',
}

beforeEach(() => {
  window.history.replaceState(null, '', '/')
  localStorage.clear()
})
afterEach(async () => {
  cleanup()
  vi.unstubAllGlobals()
  await act(() => setPreferences({ user: null }))
})

const groupsBody: AgentPolicyGroups = {
  groups: [
    { id: 3, name: 'Sales', members: 12, models: ['acme/small', 'acme/huge'], updated_at: '2026-12-12T09:00:00.000Z' },
    { id: 4, name: 'Support', members: 1, models: [], updated_at: null },
  ],
}
const groupsPath = '/api/workspaces/1/agent-policy/groups'

const open = () => render(<SettingsPage me={me} workspace={admin} tab="agent-policy" />)

test('an admin sees the saved policy: kinds blocked, models listed, own accounts and acting without asking', async () => {
  fakeFetch({ 'GET /api/workspaces/1/agent-policy': { body: policy } })
  open()
  expect(await screen.findByRole('heading', { name: 'Agent policy', level: 1 })).toBeTruthy()
  await screen.findByRole('button', { name: 'Save the limits' })
  expect((screen.getByRole('checkbox', { name: /^Outside:/ }) as HTMLInputElement).checked).toBe(true)
  expect((screen.getByRole('checkbox', { name: /^Write:/ }) as HTMLInputElement).checked).toBe(false)
  expect((screen.getByRole('textbox', { name: 'Models the agent may use' }) as HTMLTextAreaElement).value).toBe(
    'acme/small\ncli-claude/default',
  )
  expect(
    (screen.getByRole('checkbox', { name: 'Don’t allow models from a person’s own AI services' }) as HTMLInputElement)
      .checked,
  ).toBe(true)
  expect(
    (screen.getByRole('checkbox', { name: 'Don’t allow a person’s own Coding agents sign-in' }) as HTMLInputElement)
      .checked,
  ).toBe(false)
  expect((screen.getByRole('combobox', { name: 'Acting without asking' }) as HTMLSelectElement).value).toBe('owner_may')
  expect(screen.getByText(/Last saved .*2026/)).toBeTruthy()
})

test('saving sends the version and every field, keeps the listed spaces, and shows what the server kept', async () => {
  const calls = fakeFetch({
    'GET /api/workspaces/1/agent-policy': { body: policy },
    'PUT /api/workspaces/1/agent-policy': (call) => ({
      body: { ...policy, ...(call.body as object), version: 4, updated_at: '2026-12-11T10:00:00.000Z' },
    }),
  })
  open()
  await screen.findByRole('button', { name: 'Save the limits' })
  fireEvent.click(screen.getByRole('checkbox', { name: /^Write:/ }))
  fireEvent.click(screen.getByRole('checkbox', { name: /^Outside:/ }))
  fireEvent.change(screen.getByRole('textbox', { name: 'Models the agent may use' }), {
    target: { value: ' acme/large \n\n' },
  })
  fireEvent.change(screen.getByRole('combobox', { name: 'Acting without asking' }), { target: { value: 'never' } })
  fireEvent.click(screen.getByRole('button', { name: 'Save the limits' }))
  await waitFor(() => expect(calls.some((c) => c.method === 'PUT')).toBe(true))
  expect(calls.find((c) => c.method === 'PUT')?.body).toEqual({
    version: 3,
    denied_classes: ['write'],
    approval_classes: ['browser'],
    allowed_models: ['acme/large'],
    deny_personal_providers: true,
    deny_personal_cli_logins: false,
    allow_all: 'never',
    denied_spaces: [{ id: 9, generation: 2 }],
  })
  await waitFor(() =>
    expect((screen.getByRole('combobox', { name: 'Acting without asking' }) as HTMLSelectElement).value).toBe('never'),
  )
  expect((screen.getByRole('textbox', { name: 'Models the agent may use' }) as HTMLTextAreaElement).value).toBe(
    'acme/large',
  )
})

test('a policy changed by someone else is shown with a warning and its current values, and nothing is overwritten', async () => {
  fakeFetch({
    'GET /api/workspaces/1/agent-policy': { body: policy },
    'PUT /api/workspaces/1/agent-policy': {
      status: 409,
      body: {
        error: 'the agent policy changed since you opened it',
        code: 'agent_policy_changed',
        current: { ...policy, version: 5, allow_all: 'never', denied_classes: [] },
      },
    },
  })
  open()
  await screen.findByRole('button', { name: 'Save the limits' })
  fireEvent.click(screen.getByRole('button', { name: 'Save the limits' }))
  expect(await screen.findByText(/Someone changed the agent policy since you opened it/)).toBeTruthy()
  expect((screen.getByRole('combobox', { name: 'Acting without asking' }) as HTMLSelectElement).value).toBe('never')
  expect((screen.getByRole('checkbox', { name: /^Outside:/ }) as HTMLInputElement).checked).toBe(false)
})

test('a refusal of the save is shown in words and keeps what was typed', async () => {
  fakeFetch({
    'GET /api/workspaces/1/agent-policy': { body: policy },
    'PUT /api/workspaces/1/agent-policy': {
      status: 400,
      body: { error: 'x', code: 'agent_policy_invalid', params: { reason: 'model' } },
    },
  })
  open()
  await screen.findByRole('button', { name: 'Save the limits' })
  fireEvent.change(screen.getByRole('textbox', { name: 'Models the agent may use' }), { target: { value: 'bad' } })
  fireEvent.click(screen.getByRole('button', { name: 'Save the limits' }))
  expect(await screen.findByText(/can’t be saved: a model name is empty/)).toBeTruthy()
  expect((screen.getByRole('textbox', { name: 'Models the agent may use' }) as HTMLTextAreaElement).value).toBe('bad')
})

test('the screen is in Portuguese for a Portuguese reader', async () => {
  fakeFetch({ 'GET /api/workspaces/1/agent-policy': { body: policy } })
  await act(() => setPreferences({ user: 'pt-BR' }))
  open()
  expect(await screen.findByRole('button', { name: 'Salvar os limites' })).toBeTruthy()
  expect(screen.getByRole('heading', { name: 'Política do agente', level: 1 })).toBeTruthy()
})

test('a member is sent away from the policy and nothing about it is requested', async () => {
  const calls = fakeFetch({ 'GET /api/workspaces/1/agent-policy': { body: policy } })
  window.history.replaceState(null, '', '/w/1/admin/agent-policy')
  render(<SettingsPage me={me} workspace={member} tab="agent-policy" />)
  await waitFor(() => expect(window.location.pathname).toBe('/w/1/settings/profile'))
  expect(screen.queryByRole('link', { name: 'Agent policy' })).toBeNull()
  expect(calls.filter((c) => c.path.includes('agent-'))).toEqual([])
})

function openWithGroups(extra: Parameters<typeof fakeFetch>[0] = {}, workspaceModels = policy) {
  const calls = fakeFetch({
    'GET /api/workspaces/1/agent-policy': { body: workspaceModels },
    [`GET ${groupsPath}`]: { body: groupsBody },
    ...extra,
  })
  open()
  return calls
}

const groupForm = (name: string) => within(screen.getByRole('form', { name: `Models for ${name}` }))

test('each group shows its people and its saved list, and marks a name the workspace list does not allow', async () => {
  openWithGroups()
  await screen.findByRole('form', { name: 'Models for Sales' })
  expect(screen.getByText('12 people')).toBeTruthy()
  expect(screen.getByText('1 person')).toBeTruthy()
  expect((groupForm('Sales').getByRole('textbox') as HTMLTextAreaElement).value).toBe('acme/small\nacme/huge')
  const list = groupForm('Sales').getByRole('list', { name: 'Saved models' })
  expect(within(list).getAllByRole('listitem')).toHaveLength(2)
  expect(within(within(list).getByText('acme/huge').closest('li') as HTMLElement).getByText('No effect')).toBeTruthy()
  expect(within(within(list).getByText('acme/small').closest('li') as HTMLElement).queryByText('No effect')).toBeNull()
  expect(groupForm('Support').queryByRole('button', { name: 'Remove the list' })).toBeNull()
  expect(screen.getByText(/can only narrow the workspace list/)).toBeTruthy()
})

test('with no workspace list every name has an effect', async () => {
  openWithGroups({}, { ...policy, allowed_models: [] })
  await screen.findByRole('form', { name: 'Models for Sales' })
  expect(screen.queryByText('No effect')).toBeNull()
})

test('a group’s list is saved one name per line and cleared, without the policy’s version', async () => {
  const calls = openWithGroups({
    [`PUT ${groupsPath}/4`]: { body: groupsBody.groups[1] },
    [`DELETE ${groupsPath}/3`]: { body: groupsBody.groups[1] },
  })
  await screen.findByRole('form', { name: 'Models for Support' })
  fireEvent.change(groupForm('Support').getByRole('textbox'), {
    target: { value: ' acme/small \n\ncli-claude/default ' },
  })
  fireEvent.click(groupForm('Support').getByRole('button', { name: 'Save the list' }))
  await waitFor(() => expect(calls.some((c) => c.method === 'PUT')).toBe(true))
  const put = calls.find((c) => c.method === 'PUT')
  expect(put?.path).toBe(`${groupsPath}/4`)
  expect(put?.body).toEqual({ models: ['acme/small', 'cli-claude/default'] })

  fireEvent.click(await screen.findByRole('button', { name: 'Remove the list' }))
  await waitFor(() => expect(calls.some((c) => c.method === 'DELETE')).toBe(true))
  expect(calls.find((c) => c.method === 'DELETE')?.path).toBe(`${groupsPath}/3`)
  expect(calls.some((c) => c.method === 'PUT' && c.path === '/api/workspaces/1/agent-policy')).toBe(false)
})

test('a workspace with no groups says they come from the directory and links to the Members page', async () => {
  openWithGroups({ [`GET ${groupsPath}`]: { body: { groups: [] } } })
  expect(await screen.findByText('No groups yet')).toBeTruthy()
  expect(screen.getByRole('link', { name: 'See the groups on the Members page' }).getAttribute('href')).toBe(
    '/w/1/admin/members',
  )
})

test('a refused list shows its translated reason and keeps what was typed', async () => {
  openWithGroups({
    [`PUT ${groupsPath}/4`]: {
      status: 400,
      body: { error: 'bad', code: 'agent_policy_invalid', params: { reason: 'model' } },
    },
  })
  await screen.findByRole('form', { name: 'Models for Support' })
  fireEvent.change(groupForm('Support').getByRole('textbox'), { target: { value: 'no spaces allowed' } })
  fireEvent.click(groupForm('Support').getByRole('button', { name: 'Save the list' }))
  expect(await screen.findByText(/This agent policy can’t be saved/)).toBeTruthy()
  expect((groupForm('Support').getByRole('textbox') as HTMLTextAreaElement).value).toBe('no spaces allowed')
})

test('a refusal for an access token or a non-admin shows its message', async () => {
  openWithGroups({ [`PUT ${groupsPath}/4`]: { status: 403, body: { error: 'x', code: 'admin_only' } } })
  await screen.findByRole('form', { name: 'Models for Support' })
  fireEvent.change(groupForm('Support').getByRole('textbox'), { target: { value: 'acme/small' } })
  fireEvent.click(groupForm('Support').getByRole('button', { name: 'Save the list' }))
  expect(await screen.findByText('Only a workspace admin can do this.')).toBeTruthy()
})

test('a group deleted meanwhile reloads the list instead of leaving a stale form', async () => {
  let loads = 0
  openWithGroups({
    [`GET ${groupsPath}`]: () => {
      loads += 1
      return { body: loads === 1 ? groupsBody : { groups: [groupsBody.groups[0]] } }
    },
    [`PUT ${groupsPath}/4`]: { status: 404, body: { error: 'x', code: 'scim_group_not_found' } },
  })
  await screen.findByRole('form', { name: 'Models for Support' })
  fireEvent.change(groupForm('Support').getByRole('textbox'), { target: { value: 'acme/small' } })
  fireEvent.click(groupForm('Support').getByRole('button', { name: 'Save the list' }))
  expect(await screen.findByText('This group doesn’t exist in this workspace.')).toBeTruthy()
  await waitFor(() => expect(screen.queryByRole('form', { name: 'Models for Support' })).toBeNull())
  expect(screen.getByRole('form', { name: 'Models for Sales' })).toBeTruthy()
})

test('the groups section is translated into Brazilian Portuguese', async () => {
  await act(() => setPreferences({ user: 'pt-BR' }))
  openWithGroups()
  expect(await screen.findByRole('form', { name: 'Modelos de Sales' })).toBeTruthy()
  expect(screen.getByText('12 pessoas')).toBeTruthy()
})
