// @vitest-environment jsdom
import { cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'
import { HomeComposer } from '../home/HomeComposer'
import { fakeFetch, fakeStreams } from '../test/fakes'
import { forgetDrafts } from '../uiState'
import { ConversationView } from './ConversationView'
import type { ModelProvider } from './ModelPicker'
import { hasModelChoices, hasReadyModel } from './modelReadiness'

const base = '/api/workspaces/1/conversations/7'
const owner = { id: 1, name: 'Ana' }
const conversation = { id: 7, workspace_id: 1, title: 'Talk 7', role: 'owner', owner }
const noModel = { status: 409, body: { error: 'conversation has no model', code: 'conversation_no_model' } }

const operator: ModelProvider = {
  provider: 'script',
  name: 'Script',
  scope: 'instance',
  state: 'ready',
  models: [{ id: 's', name: 's', state: 'ready' }],
}
const cli = (name: string, product: string, state: string, reason?: string): ModelProvider => ({
  provider: `cli-${name}`,
  name: product,
  scope: 'cli',
  state: state as ModelProvider['state'],
  reason: reason as ModelProvider['reason'],
  models: [{ id: 'default', name: 'its default', state: state as 'ready', reason: reason as 'cli_reconnect' }],
})

const account = (name: string, label: string, state: string) => ({
  id: name,
  cli: name,
  slot: 1,
  label: '',
  name: label,
  available: true,
  state,
  auth_method: '',
  limits: [],
  limits_at: null,
  login: null,
  node_id: null,
  node_name: '',
  node_online: false,
})

const rows = (menu: HTMLElement, group: string) =>
  within(within(menu).getByRole('group', { name: group }))
    .getAllByRole('menuitemradio')
    .map((o) => o.querySelector('.ui-chat-model-meta')?.textContent)

beforeEach(() => window.history.replaceState(null, '', '/w/1/conversations/7'))
afterEach(() => {
  cleanup()
  forgetDrafts()
  window.localStorage.clear()
  vi.unstubAllGlobals()
})

function openChat(routes: Parameters<typeof fakeFetch>[0]) {
  const calls = fakeFetch({
    [`GET ${base}`]: { body: conversation },
    'GET /api/workspaces/1/conversations': { body: { conversations: [conversation] } },
    ...routes,
  })
  render(
    <ConversationView
      workspace={1}
      id={7}
      backHref="/w/1/conversations"
      onChanged={() => {}}
      streams={fakeStreams().factory}
    />,
  )
  return calls
}

test('the helpers read the server state: ready, needs setup, unavailable, and a list with no state at all', () => {
  const listed: ModelProvider = {
    provider: 'u1-x',
    name: 'X',
    scope: 'user',
    models: [],
    listed: [{ id: 'l', name: 'l' }],
  }
  expect(hasReadyModel([operator])).toBe(true)
  expect(hasReadyModel([listed])).toBe(true)
  expect(hasReadyModel([cli('claude', 'Claude Code', 'needs_setup', 'cli_not_connected')])).toBe(false)
  expect(hasModelChoices([cli('claude', 'Claude Code', 'needs_setup', 'cli_not_connected')])).toBe(true)
  expect(hasModelChoices([cli('claude', 'Claude Code', 'unavailable', 'cli_off')])).toBe(false)
  expect(hasModelChoices([])).toBe(false)
  expect(hasModelChoices(undefined)).toBe(false)
  const noState: ModelProvider = { provider: 'ws1-a', name: 'A', scope: 'workspace', models: [{ id: 'm', name: 'm' }] }
  expect(hasReadyModel([noState])).toBe(true)
})

test("OpenCode's free models are not marked as needing a sign-in just because its account list says disconnected", async () => {
  const calls = openChat({
    'GET /api/workspaces/1/models': {
      body: { providers: [operator, cli('opencode', 'OpenCode', 'ready')], default: null },
    },
    [`GET ${base}/model`]: { body: { provider: 'script', model_id: 's' } },
    'GET /api/me/cli-accounts': {
      body: { enabled: true, mode: 'local', accounts: [account('opencode', 'OpenCode', 'disconnected')] },
    },
    [`PUT ${base}/model`]: (call) => ({ body: call.body }),
  })
  fireEvent.click(await screen.findByRole('button', { name: /^Model:/ }))
  const menu = await screen.findByRole('menu')
  expect(rows(menu, 'OpenCode')).toEqual([undefined])
  expect(within(menu).queryByRole('menuitem', { name: /Sign in to OpenCode/ })).toBeNull()

  fireEvent.click(within(within(menu).getByRole('group', { name: 'OpenCode' })).getByRole('menuitemradio'))
  await waitFor(() =>
    expect(calls.filter((c) => c.method === 'PUT').map((c) => c.body)).toEqual([
      { provider: 'cli-opencode', model_id: 'default' },
    ]),
  )
  await screen.findByRole('button', { name: /OpenCode: default model/ })
  expect(screen.queryByText(/isn't connected/)).toBeNull()
  expect(screen.queryByText(/sign in again/)).toBeNull()
})

test('each reason is named on its rows, a CLI that needs a new sign-in links to it, and every row stays selectable', async () => {
  const calls = openChat({
    'GET /api/workspaces/1/models': {
      body: {
        providers: [
          operator,
          cli('claude', 'Claude Code', 'needs_setup', 'cli_reconnect'),
          cli('codex', 'Codex', 'needs_setup', 'cli_shared_none'),
          cli('grok', 'Grok Build', 'unavailable', 'cli_model_pinned'),
        ],
        default: { provider: 'script', model_id: 's' },
      },
    },
    [`GET ${base}/model`]: { body: { provider: 'script', model_id: 's' } },
    [`PUT ${base}/model`]: (call) => ({ body: call.body }),
  })
  fireEvent.click(await screen.findByRole('button', { name: /^Model:/ }))
  const menu = await screen.findByRole('menu')
  expect(rows(menu, 'Claude Code')).toEqual(['Sign in again'])
  expect(rows(menu, 'Codex')).toEqual(['Needs a shared account'])
  expect(rows(menu, 'Grok Build')).toEqual(['Not on the shared account'])
  expect(rows(menu, 'Script')).toEqual([undefined])
  expect(within(menu).getByRole('menuitem', { name: 'Sign in to Claude Code again' }).getAttribute('href')).toBe(
    '/w/1/settings/cli-accounts',
  )
  expect(within(menu).queryByRole('menuitem', { name: /Sign in to Codex/ })).toBeNull()
  expect(within(menu).queryByRole('menuitem', { name: /Sign in to Grok/ })).toBeNull()

  fireEvent.click(within(within(menu).getByRole('group', { name: 'Grok Build' })).getByRole('menuitemradio'))
  await waitFor(() =>
    expect(calls.filter((c) => c.method === 'PUT').map((c) => c.body)).toEqual([
      { provider: 'cli-grok', model_id: 'default' },
    ]),
  )
  await screen.findByText(/shared account for Grok Build runs a different model/)
})

test('a selected model that is ready shows no note, and one that needs setup shows the note of its reason', async () => {
  openChat({
    'GET /api/workspaces/1/models': {
      body: { providers: [operator, cli('codex', 'Codex', 'needs_setup', 'cli_shared_unusable')], default: null },
    },
    [`GET ${base}/model`]: { body: { provider: 'cli-codex', model_id: 'default' } },
    'GET /api/me/cli-accounts': { body: { enabled: true, mode: 'local', accounts: [] } },
  })
  await screen.findByText(/shared account for Codex can’t be used/)
})

test('a conversation with no model and only a CLI to sign in to gets the picker and guidance for both ways forward', async () => {
  const calls = openChat({
    'GET /api/workspaces/1/models': {
      body: { providers: [cli('claude', 'Claude Code', 'needs_setup', 'cli_not_connected')], default: null },
    },
    [`GET ${base}/model`]: noModel,
    [`PUT ${base}/model`]: (call) => ({ body: call.body }),
    'GET /api/me/cli-accounts': { body: { enabled: true, mode: 'local', accounts: [] } },
  })
  const notice = await screen.findByText(/None of your models can run yet/)
  expect(
    within(notice.closest('.ui-notice') as HTMLElement)
      .getAllByRole('link')
      .map((a) => a.getAttribute('href')),
  ).toEqual(['/w/1/settings/cli-accounts', '/w/1/settings/providers'])
  expect(screen.queryByText(/This conversation has no model yet/)).toBeNull()
  expect(screen.queryByText(/no AI service is set up/)).toBeNull()
  fireEvent.click(await screen.findByRole('button', { name: 'Model: Choose a model' }))
  fireEvent.click(await screen.findByRole('menuitemradio'))
  await waitFor(() =>
    expect(calls.filter((c) => c.method === 'PUT').map((c) => c.body)).toEqual([
      { provider: 'cli-claude', model_id: 'default' },
    ]),
  )
})

test('a conversation with no model and nothing but unavailable CLIs is told to set up a service', async () => {
  openChat({
    'GET /api/workspaces/1/models': {
      body: { providers: [cli('claude', 'Claude Code', 'unavailable', 'cli_off')], default: null },
    },
    [`GET ${base}/model`]: noModel,
    'GET /api/me/cli-accounts': { body: { enabled: false, mode: 'off', accounts: [] } },
  })
  await screen.findByText(/no AI service is set up/)
  expect(screen.queryByText(/None of your models can run yet/)).toBeNull()
  expect(screen.queryByRole('button', { name: /^Model:/ })).toBeNull()
})

test('Home tells a first message with only a CLI to sign in to the same thing the chat does', async () => {
  window.history.replaceState(null, '', '/w/1')
  fakeFetch({
    'GET /api/workspaces/1/models': {
      body: { providers: [cli('codex', 'Codex', 'needs_setup', 'cli_not_connected')], default: null },
    },
    'POST /api/workspaces/1/conversations': { status: 201, body: { id: 41 } },
    'POST /api/workspaces/1/conversations/41/messages': noModel,
  })
  render(<HomeComposer workspace={1} />)
  fireEvent.change(screen.getByLabelText('Message'), { target: { value: 'hello' } })
  fireEvent.click(screen.getByRole('button', { name: 'Send' }))
  await screen.findByText(/None of your models can run yet/)
  expect((screen.getByLabelText('Message') as HTMLTextAreaElement).value).toBe('hello')
  expect(await screen.findByRole('button', { name: 'Model: Choose a model' })).toBeTruthy()
})

test('a group with a model that can run offers no sign-in link, even when another of its models needs one', async () => {
  const mixed: ModelProvider = {
    provider: 'cli-claude',
    name: 'Claude Code',
    scope: 'cli',
    state: 'ready',
    models: [
      { id: 'a', name: 'a', state: 'ready' },
      { id: 'b', name: 'b', state: 'needs_setup', reason: 'cli_not_connected' },
    ],
  }
  openChat({
    'GET /api/workspaces/1/models': {
      body: { providers: [operator, mixed], default: { provider: 'script', model_id: 's' } },
    },
    [`GET ${base}/model`]: { body: { provider: 'script', model_id: 's' } },
  })
  fireEvent.click(await screen.findByRole('button', { name: /^Model:/ }))
  const menu = await screen.findByRole('menu')
  expect(rows(menu, 'Claude Code')).toEqual([undefined, 'Not signed in'])
  expect(within(menu).queryByRole('menuitem', { name: /Sign in to Claude Code/ })).toBeNull()
})

test('a conversation whose model the policy no longer offers shows it as not available while the menu lists only what is offered', async () => {
  openChat({
    'GET /api/workspaces/1/models': { body: { providers: [operator], default: { provider: 'script', model_id: 's' } } },
    [`GET ${base}/model`]: { body: { provider: 'team', model_id: 'hidden' } },
  })
  const button = await screen.findByRole('button', { name: /^Model:/ })
  await waitFor(() => expect(button.textContent).toContain('hidden (team, not available)'))
  fireEvent.click(button)
  const menu = await screen.findByRole('menu')
  const items = within(menu).getAllByRole('menuitemradio')
  expect(items.map((i) => i.textContent)).toEqual(['hidden (team, not available)', 's'])
  expect(within(menu).queryByRole('menuitemradio', { name: /^team/ })).toBeNull()
})
