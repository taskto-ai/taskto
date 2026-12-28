// @vitest-environment jsdom
import { cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'
import type { ChatPreferences, Me, Workspace } from '../api'
import { beginSession, endSession } from '../session'
import { chatPreferences, PREFERENCES, SAVE_PREFERENCES } from '../test/chatPreferences'
import { type Call, fakeFetch } from '../test/fakes'
import { clearToasts, Toaster } from '../ui/Toast'
import { SettingsPage } from './SettingsPage'

const me: Me = {
  user: { id: 1, email: 'owner@example.com', name: 'Owner' },
  workspaces: [],
  can_create_workspace: false,
  has_password: true,
  password_login: true,
  is_operator: false,
}
const member: Workspace = { id: 1, name: 'Home', role: 'member' }
const providers = [
  {
    provider: 'ws1-a',
    name: 'Gateway',
    scope: 'workspace',
    state: 'ready',
    models: [
      { id: 'think', name: 'Thinker', state: 'ready' },
      { id: 'broken', name: 'Broken', state: 'needs_setup' },
    ],
  },
  {
    provider: 'cli-codex',
    name: 'Codex',
    scope: 'cli',
    state: 'ready',
    models: [{ id: 'gpt', name: 'gpt', state: 'ready' }],
  },
  {
    provider: 'u1-_computer7',
    name: 'Laptop',
    scope: 'computer',
    state: 'ready',
    models: [{ id: 'own', name: 'Laptop model', state: 'ready' }],
  },
]

beforeEach(() => beginSession(1))
afterEach(() => {
  cleanup()
  clearToasts()
  endSession()
  vi.unstubAllGlobals()
})

function setup(saved = chatPreferences(), extra: Parameters<typeof fakeFetch>[0] = {}) {
  let now = saved
  const calls = fakeFetch({
    [PREFERENCES]: () => ({ body: now }),
    [SAVE_PREFERENCES]: (call) => {
      now = chatPreferences({ ...now, ...(call.body as Partial<ChatPreferences>), effective: {} })
      return { body: now }
    },
    'GET /api/workspaces/1/models': { body: { providers, default: null } },
    'GET /api/workspaces/1/agents/available': {
      body: { agents: [{ id: 9, scope: 'user', name: 'sales', title: 'Sales', description: '', icon: 'file' }] },
    },
    ...extra,
  })
  render(
    <>
      <SettingsPage me={me} workspace={member} tab="chat-defaults" />
      <Toaster />
    </>,
  )
  return calls
}

const field = (name: string) => screen.findByRole('combobox', { name }) as Promise<HTMLSelectElement>
const saves = (calls: Call[]) => calls.filter((c) => c.method === 'PUT').map((c) => c.body)
const pick = async (name: string, value: string) => {
  await waitFor(async () => expect((await field(name)).disabled).toBe(false))
  fireEvent.change(await field(name), { target: { value } })
}

test('one page has every default, each saved on its own when it is chosen', async () => {
  const calls = setup()
  await screen.findByRole('option', { name: 'Sales' })
  await screen.findByRole('option', { name: 'Codex: gpt' })
  expect(screen.queryByRole('option', { name: 'Laptop model' })).toBeNull()
  await pick('Agent', '9')
  await pick('Model', JSON.stringify(['cli-codex', 'gpt']))
  await pick('Effort', 'high')
  await pick('Show agent activity', 'hidden')
  await waitFor(() => expect(saves(calls)).toHaveLength(4))
  await pick('Agent', '')
  await pick('Model', '')
  await pick('Effort', '')
  await waitFor(() =>
    expect(saves(calls)).toEqual([
      { agent_id: 9 },
      { model: { provider: 'cli-codex', model_id: 'gpt' } },
      { effort: 'high' },
      { agent_activity: 'hidden' },
      { agent_id: null },
      { model: null },
      { effort: null },
    ]),
  )
})

test('a model that cannot run cannot be chosen', async () => {
  setup()
  expect(((await screen.findByRole('option', { name: 'Broken' })) as HTMLOptionElement).disabled).toBe(true)
})

test('allowing everything is saved only after its question is answered yes, and turning it off asks nothing', async () => {
  const calls = setup()
  await pick('Permissions', 'allow_all')
  const dialog = await screen.findByRole('alertdialog', { name: 'Let every new chat act without asking?' })
  expect(dialog.textContent).toContain('every new chat you start in this workspace')
  fireEvent.click(within(dialog).getByRole('button', { name: 'Cancel' }))
  await waitFor(() => expect(screen.queryByRole('alertdialog')).toBeNull())
  expect(saves(calls)).toEqual([])
  expect((await field('Permissions')).value).toBe('ask')
  await pick('Permissions', 'allow_all')
  fireEvent.click(await screen.findByRole('button', { name: 'Allow everything in new chats' }))
  await screen.findByText(/run commands, edit files and fetch pages in your new chats without asking/)
  expect((await field('Permissions')).selectedOptions[0].textContent).toBe('Act without asking')
  await pick('Permissions', 'ask')
  await waitFor(() => expect(saves(calls)).toEqual([{ cli_permissions: 'allow_all' }, { cli_permissions: 'ask' }]))
  expect(screen.queryByRole('alertdialog')).toBeNull()
})

test.each([
  ['permission_denied', /doesn’t let chats act without asking/],
  ['permission_unreadable', /couldn’t be read, so the agent asks/],
])('a default that does not hold (%s) says so and never claims to act without asking', async (note, text) => {
  setup(chatPreferences({ cli_permissions: 'allow_all', effective: { cli_permissions: 'ask', notes: [note] } }))
  expect(await screen.findByText(text)).toBeTruthy()
  expect(screen.queryByText(/in your new chats without asking/)).toBeNull()
  expect((await field('Permissions')).selectedOptions[0].textContent).toBe('Asks (act without asking not in force)')
})

test('a refused save says why and keeps what was saved', async () => {
  setup(chatPreferences(), {
    [SAVE_PREFERENCES]: { status: 403, body: { error: 'no', code: 'agent_allow_all_denied' } },
  })
  await pick('Permissions', 'allow_all')
  fireEvent.click(await screen.findByRole('button', { name: 'Allow everything in new chats' }))
  expect((await screen.findByRole('alert')).textContent).toMatch(/agent policy doesn’t let anyone allow everything/)
  expect((await field('Permissions')).value).toBe('ask')
})

test('a saved agent or model that is gone is still named as what was saved', async () => {
  setup(
    chatPreferences({
      agent_id: 4,
      model: { provider: 'gone', model_id: 'old' },
      effective: { agent_id: null, model: null, notes: ['agent_unavailable', 'model_unavailable'] },
    }),
  )
  expect(await screen.findByRole('option', { name: 'Agent unavailable' })).toBeTruthy()
  expect(await screen.findByRole('option', { name: 'old (gone, not available)' })).toBeTruthy()
  expect(screen.getByText(/default agent isn’t available/)).toBeTruthy()
})
