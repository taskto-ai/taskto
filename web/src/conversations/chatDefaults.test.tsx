// @vitest-environment jsdom
import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'
import type { ChatPreferences } from '../api'
import { WorkspaceAdmin } from '../apps/admin'
import { parseRoute, usePath } from '../router'
import { beginSession, endSession } from '../session'
import { chatPreferences, PREFERENCES, SAVE_PREFERENCES } from '../test/chatPreferences'
import { type Call, fakeFetch, fakeStreams } from '../test/fakes'
import { clearToasts, Toaster } from '../ui/Toast'
import { claimDrafts, forgetDrafts } from '../uiState'
import { ConversationsPage } from './ConversationsPage'

const CHATS = '/api/workspaces/1/conversations'
const sales = {
  id: 9,
  scope: 'user',
  space_id: null,
  space_name: '',
  icon: 'file',
  name: 'sales',
  title: 'Sales',
  description: 'Pricing',
}
const providers = [
  {
    provider: 'ws1-a',
    name: 'Gateway',
    scope: 'workspace',
    state: 'ready',
    models: [
      { id: 'think', name: 'Thinker', state: 'ready', reasoning: true, effort: true },
      { id: 'plain', name: 'Plain', state: 'ready' },
    ],
  },
  {
    provider: 'cli-codex',
    name: 'Codex',
    scope: 'cli',
    state: 'ready',
    models: [{ id: 'default', name: 'its default model', state: 'ready' }],
  },
]
const thinker = { provider: 'ws1-a', model_id: 'think' }
const codex = { provider: 'cli-codex', model_id: 'default' }

const chat = (extra: object = {}) => ({
  id: 41,
  workspace_id: 1,
  title: '',
  archived_at: null,
  created_at: '2026-11-18T10:00:00.000Z',
  updated_at: '2026-11-18T10:00:00.000Z',
  cli_permissions: 'ask',
  effort: null,
  origin: null,
  role: 'owner',
  owner: { id: 1, name: 'Ana' },
  running: false,
  pending_questions: 0,
  state_unknown: false,
  model: null,
  ...extra,
})

function Page({ streams }: { streams: ReturnType<typeof fakeStreams>['factory'] }) {
  const route = parseRoute(usePath())
  return <ConversationsPage workspace={1} open={route?.item} streams={streams} />
}

function setup(saved: ChatPreferences, extra: Parameters<typeof fakeFetch>[0] = {}) {
  let now = saved
  const calls = fakeFetch({
    [PREFERENCES]: () => ({ body: now }),
    [SAVE_PREFERENCES]: (call) => {
      const change = call.body as Partial<ChatPreferences>
      now = chatPreferences({ ...now, ...change, effective: change })
      return { body: now }
    },
    [`GET ${CHATS}`]: { body: { conversations: [] } },
    'GET /api/workspaces/1/models': { body: { providers, default: null } },
    'GET /api/workspaces/1/agents/available': { body: { agents: [sales] } },
    'GET /api/me/browser': { body: { enabled: false, browsers: null } },
    'GET /api/workspaces/1/cli-accounts': { body: { mode: 'own' } },
    'GET /api/me/cli-accounts': { body: { enabled: true, mode: 'local', accounts: [] } },
    [`POST ${CHATS}`]: { status: 201, body: { id: 41 } },
    [`GET ${CHATS}/41`]: { body: chat() },
    [`POST ${CHATS}/41/messages`]: { status: 202, body: { submission_id: 1 } },
    ...extra,
  })
  const streams = fakeStreams()
  const view = render(
    <WorkspaceAdmin value>
      <Page streams={streams.factory} />
      <Toaster />
    </WorkspaceAdmin>,
  )
  return { calls, view, streams }
}

const box = () => screen.getByLabelText('Message') as HTMLTextAreaElement
const button = (name: RegExp | string) => screen.findByRole('button', { name })
const creates = (calls: Call[]) => calls.filter((c) => c.method === 'POST' && c.path === CHATS).map((c) => c.body)
const saves = (calls: Call[]) => calls.filter((c) => c.method === 'PUT').map((c) => c.body)

function send(text = 'hello') {
  fireEvent.change(box(), { target: { value: text } })
  fireEvent.click(screen.getByRole('button', { name: 'Send' }))
}

async function started() {
  await waitFor(() => expect(window.location.pathname).toBe('/w/1/conversations/41'))
}

beforeEach(() => {
  window.history.replaceState(null, '', '/w/1/conversations')
  beginSession(1)
  claimDrafts(1)
  vi.stubGlobal('matchMedia', (media: string) => ({
    matches: false,
    media,
    addEventListener: () => {},
    removeEventListener: () => {},
  }))
})
afterEach(() => {
  clearToasts()
  cleanup()
  endSession()
  forgetDrafts()
  window.localStorage.clear()
  vi.unstubAllGlobals()
})

test('the box shows the agent, model, effort and permission a new chat gets, and asks the server for all of them', async () => {
  const { calls } = setup(
    chatPreferences({ agent_id: 9, model: thinker, effort: 'high', cli_permissions: 'allow_all' }),
  )
  await button('Choose an agent, currently Sales')
  await button('Model: Thinker')
  await button('Effort: High effort')
  await button(/^Permissions: Acts without/)
  expect(screen.getByText(/If a coding agent answers here, it runs commands/)).toBeTruthy()
  send()
  await started()
  expect(creates(calls)).toEqual([{ defaults: 'all' }])
})

test('a default of asking is sent as asking, so nothing changed elsewhere can widen the chat', async () => {
  const { calls } = setup(chatPreferences({ model: codex }))
  await button(/^Permissions: Ask/)
  send()
  await started()
  expect(creates(calls)).toEqual([{ defaults: 'all', cli_permissions: 'ask' }])
})

test('asking chosen for one chat beats a default that allows everything', async () => {
  const { calls } = setup(chatPreferences({ model: codex, cli_permissions: 'allow_all' }))
  fireEvent.click(await button(/^Permissions: Acts without/))
  fireEvent.click(screen.getByRole('menuitemradio', { name: 'Ask before acting' }))
  await button(/^Permissions: Ask/)
  send()
  await started()
  expect(creates(calls)).toEqual([{ defaults: 'all', cli_permissions: 'ask' }])
})

test('a chat that cannot allow everything yet offers no such choice before its first message', async () => {
  setup(chatPreferences({ model: codex }))
  fireEvent.click(await button(/^Permissions: Ask/))
  expect(screen.queryByRole('menuitemradio', { name: /in this conversation/ })).toBeNull()
})

test.each([
  ['permission_denied', /doesn’t let chats act without asking/],
  ['permission_unreadable', /couldn’t be read, so the agent asks/],
])('a default of everything that fell back (%s) shows asking and says why', async (note, text) => {
  const { calls } = setup(
    chatPreferences({
      model: codex,
      cli_permissions: 'allow_all',
      effective: { cli_permissions: 'ask', notes: [note] },
    }),
  )
  await button(/^Permissions: Ask/)
  expect(await screen.findByText(text)).toBeTruthy()
  expect(screen.queryByText(/without asking\. A change applies/)).toBeNull()
  send()
  await started()
  expect(creates(calls)).toEqual([{ defaults: 'all' }])
})

test.each([
  ['agent_unavailable', /default agent isn’t available/],
  ['model_unavailable', /default model isn’t available/],
  ['model_denied', /doesn’t allow the default model/],
  ['model_unreadable', /models can’t be read right now/],
])('a default that could not be used says so before the first message (%s)', async (note, text) => {
  setup(chatPreferences({ effective: { notes: [note] } }))
  expect(await screen.findByText(text)).toBeTruthy()
})

test('choosing another model takes the note about the default one away', async () => {
  setup(
    chatPreferences({
      model: { provider: 'gone', model_id: 'x' },
      effective: { model: thinker, notes: ['model_unavailable'] },
    }),
  )
  await screen.findByText(/default model isn’t available/)
  fireEvent.click(await button('Model: Thinker'))
  fireEvent.click(await screen.findByRole('menuitemradio', { name: /Plain/ }))
  await waitFor(() => expect(screen.queryByText(/default model isn’t available/)).toBeNull())
})

test('an unknown note is left out', async () => {
  setup(chatPreferences({ effective: { notes: ['later_code'] } }))
  await button('Choose an agent, currently Standard assistant')
  expect(screen.queryByText(/later_code/)).toBeNull()
})

test('defaults that cannot be read are said, and the chat starts without them', async () => {
  const { calls } = setup(chatPreferences(), {
    [PREFERENCES]: { status: 500, body: { error: 'no', code: 'internal' } },
  })
  expect(await screen.findByText(/chat defaults couldn’t be read/)).toBeTruthy()
  expect(screen.getByRole('button', { name: 'Try again' })).toBeTruthy()
  send()
  await started()
  expect(creates(calls)).toEqual([{}])
})

test('a message sent while the defaults are being read waits for them', async () => {
  let answer = (_: { body: unknown }) => {}
  const { calls } = setup(chatPreferences(), {
    [PREFERENCES]: () =>
      new Promise((resolve) => {
        answer = resolve
      }),
  })
  await screen.findByRole('heading', { name: 'Ask the agent' })
  send()
  await act(async () => {})
  expect(creates(calls)).toEqual([])
  await act(async () => answer({ body: chatPreferences({ cli_permissions: 'allow_all' }) }))
  await started()
  expect(creates(calls)).toHaveLength(1)
  expect(creates(calls)[0]).toMatchObject({ defaults: 'all' })
})

test('skill suggestions come from the default agent', async () => {
  const available = '/api/me/workspaces/1/skills/available'
  const { calls } = setup(chatPreferences({ agent_id: 9 }), {
    [`GET ${available}?agent=9`]: {
      body: { skills: [{ id: 5, name: 'quote', title: 'Quote', description: 'Estimate', scope: 'user' }] },
    },
  })
  await button('Choose an agent, currently Sales')
  fireEvent.change(box(), { target: { value: '/' } })
  await screen.findByRole('option', { name: /quote/ })
  expect([...new Set(calls.filter((c) => c.path.startsWith(available)).map((c) => c.path))]).toEqual([
    `${available}?agent=9`,
  ])
})

test('the standard assistant chosen on purpose is kept apart from nothing chosen, in a saved draft too', async () => {
  const saved = chatPreferences({ agent_id: 9 })
  const first = setup(saved)
  fireEvent.click(await button('Choose an agent, currently Sales'))
  fireEvent.click(await screen.findByRole('button', { name: 'Standard assistant' }))
  await button('Choose an agent, currently Standard assistant')
  fireEvent.change(box(), { target: { value: 'half' } })
  first.view.unmount()
  const again = setup(saved)
  await button('Choose an agent, currently Standard assistant')
  send()
  await started()
  expect(creates(again.calls)).toEqual([{ defaults: 'all', standard_agent: true, cli_permissions: 'ask' }])
})

test('a default agent that is gone falls back without stopping the chat, unlike one chosen for the draft', async () => {
  const { calls } = setup(chatPreferences({ agent_id: 9, effective: { agent_id: null, notes: ['agent_unavailable'] } }))
  await button('Choose an agent, currently Standard assistant')
  send()
  await started()
  expect(creates(calls)).toEqual([{ defaults: 'all', cli_permissions: 'ask' }])
})

test('choices made for one chat are sent on top of the defaults', async () => {
  const { calls } = setup(chatPreferences({ agent_id: 9, model: thinker, effort: 'high' }))
  fireEvent.click(await button('Effort: High effort'))
  fireEvent.click(screen.getByRole('menuitemradio', { name: 'Default' }))
  await button('Effort: Effort: default')
  fireEvent.click(await button('Model: Thinker'))
  fireEvent.click(await screen.findByRole('menuitemradio', { name: /Plain/ }))
  await button('Model: Plain')
  send()
  await started()
  expect(creates(calls)).toEqual([
    {
      defaults: 'all',
      model: { provider: 'ws1-a', model_id: 'plain' },
      effort: 'default',
      cli_permissions: 'ask',
    },
  ])
})

test('a retry stays with the chat already created, whatever the defaults say by then', async () => {
  const refused = { status: 500, body: { error: 'no', code: 'internal' } }
  const first = setup(chatPreferences({ agent_id: 9 }), { [`POST ${CHATS}/41/messages`]: refused })
  await button('Choose an agent, currently Sales')
  send()
  await button('Choose an agent for a new chat')
  first.view.unmount()
  const again = setup(chatPreferences({ model: codex, cli_permissions: 'allow_all' }), {
    [`GET ${CHATS}/41`]: { body: chat({ start_notes: ['agent_unavailable'] }) },
  })
  await button(/^Permissions: Ask/)
  expect(await screen.findByText(/default agent isn’t available/)).toBeTruthy()
  expect(screen.queryByRole('button', { name: /^Model:/ })).toBeNull()
  fireEvent.click(screen.getByRole('button', { name: 'Send' }))
  await started()
  expect(creates(again.calls)).toEqual([])
})

test('a computer that always asks refuses the first message, says why, and the same chat can be turned back', async () => {
  let permission = 'allow_all'
  const { calls } = setup(chatPreferences({ model: codex, cli_permissions: 'allow_all' }), {
    [`GET ${CHATS}/41`]: () => ({ body: chat({ cli_permissions: permission }) }),
    [`PATCH ${CHATS}/41`]: (call) => {
      permission = (call.body as { cli_permissions: string }).cli_permissions
      return { body: chat({ cli_permissions: permission }) }
    },
    [`POST ${CHATS}/41/messages`]: () =>
      permission === 'ask'
        ? { status: 202, body: { submission_id: 1 } }
        : { status: 409, body: { error: 'no', code: 'node_asks_always' } },
  })
  await button(/^Permissions: Acts without/)
  send()
  expect(await screen.findByText(/works in restricted mode/)).toBeTruthy()
  await waitFor(() => expect(calls.some((c) => c.method === 'GET' && c.path === `${CHATS}/41`)).toBe(true))
  fireEvent.click(await button(/^Permissions: Acts without/))
  fireEvent.click(screen.getByRole('menuitemradio', { name: 'Ask before acting' }))
  await button(/^Permissions: Ask/)
  fireEvent.click(screen.getByRole('button', { name: 'Send' }))
  await started()
  expect(creates(calls)).toHaveLength(1)
})

test('the agent, model and effort menus each keep their choice for new chats', async () => {
  const { calls } = setup(chatPreferences({ model: thinker }))
  fireEvent.click(await button('Choose an agent, currently Standard assistant'))
  fireEvent.click(await screen.findByRole('button', { name: 'Sales' }))
  fireEvent.click(await button('Choose an agent, currently Sales'))
  fireEvent.click(await button('Use for new chats'))
  await screen.findByText('Sales is used for new chats.')
  fireEvent.click(screen.getByRole('button', { name: 'Close' }))

  fireEvent.click(await button('Model: Thinker'))
  const already = await screen.findByRole('menuitemcheckbox', { name: /Use for new chats/ })
  expect(already.getAttribute('aria-checked')).toBe('true')
  expect(already.getAttribute('aria-disabled')).toBe('true')
  fireEvent.click(await screen.findByRole('menuitemradio', { name: /Plain/ }))
  fireEvent.click(await button('Model: Plain'))
  fireEvent.click(await screen.findByRole('menuitemcheckbox', { name: /Use for new chats/ }))
  await waitFor(() => expect(saves(calls)).toHaveLength(2))

  fireEvent.click(await button('Model: Plain'))
  fireEvent.click(await screen.findByRole('menuitemradio', { name: /Thinker/ }))
  fireEvent.click(await button(/^Effort:/))
  fireEvent.click(screen.getByRole('menuitemradio', { name: 'Low' }))
  fireEvent.click(await button('Effort: Low effort'))
  fireEvent.click(screen.getByRole('menuitemcheckbox', { name: /Use for new chats/ }))
  await waitFor(() => expect(saves(calls)).toHaveLength(3))
  expect(saves(calls)).toEqual([
    { agent_id: 9 },
    { model: { provider: 'ws1-a', model_id: 'plain' } },
    { effort: 'low' },
  ])
})

test('allowing everything in new chats asks first, and only a yes saves it', async () => {
  const { calls } = setup(chatPreferences({ model: codex }))
  const choose = async () => {
    fireEvent.click(await button(/^Permissions: Ask/))
    fireEvent.click(screen.getByRole('menuitemradio', { name: 'New chats act without asking' }))
    return screen.findByRole('alertdialog', { name: 'Let every new chat act without asking?' })
  }
  const dialog = await choose()
  expect(dialog.textContent).toContain('every new chat you start in this workspace')
  expect(within(dialog).getByRole('button', { name: 'Allow everything in new chats' }).className).toContain(
    'ui-button-danger',
  )
  fireEvent.click(within(dialog).getByRole('button', { name: 'Cancel' }))
  await waitFor(() => expect(screen.queryByRole('alertdialog')).toBeNull())
  expect(saves(calls)).toEqual([])
  fireEvent.click(within(await choose()).getByRole('button', { name: 'Allow everything in new chats' }))
  await screen.findByText('New chats act without asking.')
  expect(saves(calls)).toEqual([{ cli_permissions: 'allow_all' }])
})

test('a policy that never allows it refuses the default and the reason is shown', async () => {
  setup(chatPreferences({ model: codex }), {
    [SAVE_PREFERENCES]: { status: 403, body: { error: 'no', code: 'agent_allow_all_denied' } },
  })
  fireEvent.click(await button(/^Permissions: Ask/))
  fireEvent.click(screen.getByRole('menuitemradio', { name: 'New chats act without asking' }))
  fireEvent.click(await button('Allow everything in new chats'))
  expect(await screen.findByText(/policy/)).toBeTruthy()
  await button(/^Permissions: Ask/)
})

const told = {
  type: 'value',
  value: { entries: [{ id: 1, kind: 'pi.user', model: [{ role: 'user', content: 'Hi' }] }], docs: { 'pi.live': {} } },
}

async function openChat(extra: object, saved = chatPreferences()) {
  window.history.replaceState(null, '', '/w/1/conversations/41')
  const page = setup(saved, {
    [`GET ${CHATS}`]: { body: { conversations: [chat(extra)] } },
    [`GET ${CHATS}/41`]: { body: chat(extra) },
    [`GET ${CHATS}/41/model`]: { body: thinker },
  })
  await waitFor(() => expect(page.streams.sources).toHaveLength(1))
  act(() => {
    page.streams.sources[0].open()
    page.streams.sources[0].send(told)
  })
  return page
}

test('the notes of a chat are there each time its owner opens it', async () => {
  for (let open = 0; open < 2; open++) {
    await openChat({ start_notes: ['model_unavailable', 'permission_denied'] })
    expect(await screen.findByText(/default model isn’t available/)).toBeTruthy()
    expect(screen.getByText(/doesn’t let chats act without asking/)).toBeTruthy()
    cleanup()
  }
})

test('a chat that allows everything says so on any model', async () => {
  await openChat({ cli_permissions: 'allow_all' })
  await button(/^Permissions: Acts without/)
  expect(screen.getByText(/If a coding agent answers here, it runs commands/)).toBeTruthy()
})

test('an empty chat made before a default was saved is not reused for the next one', async () => {
  let id = 40
  const { calls } = setup(chatPreferences(), {
    [`POST ${CHATS}`]: () => ({ status: 201, body: chat({ id: ++id }) }),
    [`GET ${CHATS}/41/model`]: { body: thinker },
  })
  fireEvent.click(await button('New'))
  await started()
  fireEvent.click(await button(/^Model: /))
  fireEvent.click(await screen.findByRole('menuitemcheckbox', { name: /Use for new chats/ }))
  await waitFor(() => expect(saves(calls)).toEqual([{ model: thinker }]))
  fireEvent.click(await button('New'))
  await waitFor(() => expect(window.location.pathname).toBe('/w/1/conversations/42'))
  expect(creates(calls)).toEqual([{ defaults: 'all' }, { defaults: 'all' }])
})
