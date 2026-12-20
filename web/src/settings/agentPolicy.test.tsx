// @vitest-environment jsdom

import { act, cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'
import type { AgentPolicy, Me, Workspace } from '../api'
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
