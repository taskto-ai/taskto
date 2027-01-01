// @vitest-environment jsdom
import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'
import type { ChatPreferences } from '../api'
import { WorkspaceAdmin } from '../apps/admin'
import { rereadChatPreferences } from '../chatPreferences'
import { setPreferences } from '../i18n'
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
afterEach(async () => {
  await setPreferences({ user: null })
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
  await button('Effort: High')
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
  expect(creates(calls)).toEqual([{ defaults: 'all', cli_permissions: 'ask' }])
})

test('a chat shown as asking still asks when the policy allows everything by the time it is sent', async () => {
  let policy = 'never'
  let created = 'none'
  const { calls } = setup(chatPreferences(), {
    [PREFERENCES]: () => ({
      body: chatPreferences({
        model: codex,
        cli_permissions: 'allow_all',
        effective: policy === 'never' ? { cli_permissions: 'ask', notes: ['permission_denied'] } : {},
      }),
    }),
    [`POST ${CHATS}`]: (call) => {
      const asked = (call.body as { cli_permissions?: string }).cli_permissions
      created = asked ?? (policy === 'never' ? 'ask' : 'allow_all')
      return { status: 201, body: { id: 41 } }
    },
  })
  await button(/^Permissions: Ask/)
  policy = 'owner_may'
  send()
  await started()
  expect(creates(calls)).toHaveLength(1)
  expect(created).toBe('ask')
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
  await button('Choose an agent, currently Assistant')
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
  expect(creates(calls)).toEqual([{ cli_permissions: 'ask' }])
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
  expect(creates(calls)).toEqual([{ defaults: 'all', cli_permissions: 'ask' }])
})

test('nothing is created when the login changed while the defaults were being read', async () => {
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
  const first = answer
  await act(async () => {
    beginSession(2)
    first({ body: chatPreferences() })
  })
  await act(async () => {})
  expect(creates(calls)).toEqual([])
})

test.each([
  ['the list of agents cannot be read', { status: 500, body: { error: 'no', code: 'internal' } }],
  ['the agent has gone since', { body: { agents: [] } }],
])('a default agent is left to the server when %s', async (_, available) => {
  const { calls } = setup(chatPreferences({ agent_id: 9 }), {
    'GET /api/workspaces/1/agents/available': available,
  })
  await button('Choose an agent, currently Default agent')
  send()
  await started()
  expect(creates(calls)).toEqual([{ defaults: 'all', cli_permissions: 'ask' }])
})

test('an agent the person picked is still refused once it is gone', async () => {
  const first = setup(chatPreferences())
  fireEvent.click(await button('Choose an agent, currently Assistant'))
  fireEvent.click(await screen.findByRole('button', { name: 'Sales' }))
  await button('Choose an agent, currently Sales')
  first.view.unmount()
  const { calls } = setup(chatPreferences(), {
    'GET /api/workspaces/1/agents/available': { body: { agents: [] } },
  })
  await button('Choose an agent, currently Agent unavailable')
  send()
  expect(await screen.findByText(/no longer available/)).toBeTruthy()
  expect(creates(calls)).toEqual([])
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

test.each([
  {
    locale: 'en',
    name: 'Assistant',
    picker: 'Choose an agent, currently',
    note: 'Your default agent isn’t available. Assistant is used instead.',
  },
  {
    locale: 'pt-BR',
    name: 'Assistente',
    picker: 'Escolha um agente, atual',
    note: 'Seu agente padrão não está disponível. O Assistente é usado no lugar dele.',
  },
])('the built-in assistant is $name in $locale, and a saved agent keeps its own name', async (words) => {
  await setPreferences({ user: words.locale })
  const own = { ...sales, title: 'Standard assistant' }
  setup(chatPreferences({ agent_id: 9, effective: { agent_id: null, notes: ['agent_unavailable'] } }), {
    'GET /api/workspaces/1/agents/available': { body: { agents: [own] } },
  })
  expect(await screen.findByText(words.note)).toBeTruthy()
  const picker = await button(`${words.picker} ${words.name}`)
  expect(picker.textContent).toBe(words.name)
  fireEvent.click(picker)
  const builtIn = await screen.findByRole('button', { name: words.name })
  expect(builtIn.getAttribute('aria-current')).toBe('true')
  fireEvent.click(await screen.findByRole('button', { name: own.title }))
  expect((await button(`${words.picker} ${own.title}`)).textContent).toBe(own.title)
})

test('the built-in assistant chosen on purpose is kept apart from nothing chosen, in a saved draft too', async () => {
  const saved = chatPreferences({ agent_id: 9 })
  const first = setup(saved)
  fireEvent.click(await button('Choose an agent, currently Sales'))
  fireEvent.click(await screen.findByRole('button', { name: 'Assistant' }))
  await button('Choose an agent, currently Assistant')
  fireEvent.change(box(), { target: { value: 'half' } })
  first.view.unmount()
  const again = setup(saved)
  await button('Choose an agent, currently Assistant')
  send()
  await started()
  expect(creates(again.calls)).toEqual([{ defaults: 'all', standard_agent: true, cli_permissions: 'ask' }])
})

test('a default agent that is gone falls back without stopping the chat, unlike one chosen for the draft', async () => {
  const { calls } = setup(chatPreferences({ agent_id: 9, effective: { agent_id: null, notes: ['agent_unavailable'] } }))
  await button('Choose an agent, currently Assistant')
  send()
  await started()
  expect(creates(calls)).toEqual([{ defaults: 'all', cli_permissions: 'ask' }])
})

test('choices made for one chat are sent on top of the defaults', async () => {
  const { calls } = setup(chatPreferences({ agent_id: 9, model: thinker, effort: 'high' }))
  fireEvent.click(await button('Effort: High'))
  fireEvent.click(screen.getByRole('menuitemradio', { name: 'Default' }))
  await button('Effort: Default effort')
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

test('defaults changed elsewhere reach an unsent message without touching what was typed or picked in it', async () => {
  let now = chatPreferences({ model: thinker, effort: 'high' })
  const { calls } = setup(now, { [PREFERENCES]: () => ({ body: now }) })
  fireEvent.click(await button('Model: Thinker'))
  fireEvent.click(await screen.findByRole('menuitemradio', { name: /Plain/ }))
  await button('Model: Plain')
  fireEvent.change(box(), { target: { value: 'half a thought' } })
  now = chatPreferences({ agent_id: 9, model: codex })
  await act(() => rereadChatPreferences(1))
  await button('Choose an agent, currently Sales')
  await button('Model: Plain')
  expect(box().value).toBe('half a thought')
  fireEvent.click(screen.getByRole('button', { name: 'Send' }))
  await started()
  expect(creates(calls)).toEqual([
    { defaults: 'all', model: { provider: 'ws1-a', model_id: 'plain' }, cli_permissions: 'ask' },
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

const refusedSend = { [`POST ${CHATS}/41/messages`]: { status: 500, body: { error: 'no', code: 'internal' } } }

test('a retry waits until the permission of the chat already created is known', async () => {
  let readable = false
  let sendable = false
  const { calls } = setup(chatPreferences({ model: codex, cli_permissions: 'allow_all' }), {
    [`POST ${CHATS}/41/messages`]: () =>
      sendable ? { status: 202, body: { submission_id: 1 } } : { status: 500, body: { error: 'no', code: 'internal' } },
    [`GET ${CHATS}/41`]: () =>
      readable
        ? { body: chat({ cli_permissions: 'allow_all' }) }
        : { status: 500, body: { error: 'no', code: 'internal' } },
  })
  const sends = () => calls.filter((c) => c.path === `${CHATS}/41/messages`)
  await button(/^Permissions: Acts without/)
  send()
  await screen.findByText(/Couldn’t read the permission of the chat already started/)
  expect((screen.getByRole('button', { name: 'Send' }) as HTMLButtonElement).disabled).toBe(true)
  fireEvent.keyDown(box(), { key: 'Enter' })
  await act(async () => {})
  expect(sends()).toHaveLength(1)
  readable = true
  sendable = true
  fireEvent.click(screen.getByRole('button', { name: 'Try again' }))
  await button(/^Permissions: Acts without/)
  expect(screen.queryByText(/Couldn’t read the permission/)).toBeNull()
  fireEvent.click(screen.getByRole('button', { name: 'Send' }))
  await started()
  expect(sends()).toHaveLength(2)
  expect(creates(calls)).toHaveLength(1)
})

test('a retry is held while the chat already created is being read', async () => {
  setup(chatPreferences(), { ...refusedSend, [`GET ${CHATS}/41`]: () => new Promise(() => {}) })
  await button('Choose an agent, currently Assistant')
  send()
  await button('Choose an agent for a new chat')
  await act(async () => {})
  expect((screen.getByRole('button', { name: 'Send' }) as HTMLButtonElement).disabled).toBe(true)
})

test('a chat already created that is gone lets the message start another', async () => {
  const { calls } = setup(chatPreferences(), {
    ...refusedSend,
    [`GET ${CHATS}/41`]: { status: 404, body: { error: 'no', code: 'conversation_not_found' } },
  })
  await button('Choose an agent, currently Assistant')
  send()
  await waitFor(() => expect(calls.some((c) => c.method === 'GET' && c.path === `${CHATS}/41`)).toBe(true))
  await button('Choose an agent, currently Assistant')
  await waitFor(() => expect((screen.getByRole('button', { name: 'Send' }) as HTMLButtonElement).disabled).toBe(false))
  fireEvent.click(screen.getByRole('button', { name: 'Send' }))
  await waitFor(() => expect(creates(calls)).toHaveLength(2))
})

test('asking chosen on any model keeps the menu and the focus, and can be undone before the first message', async () => {
  const { calls } = setup(chatPreferences({ model: thinker, cli_permissions: 'allow_all' }))
  fireEvent.click(await button(/^Permissions: Acts without/))
  fireEvent.click(screen.getByRole('menuitemradio', { name: 'Ask before acting' }))
  const asking = await button(/^Permissions: Ask/)
  expect(document.activeElement).toBe(asking)
  fireEvent.click(asking)
  fireEvent.click(screen.getByRole('menuitemradio', { name: /in this conversation/ }))
  await button(/^Permissions: Acts without/)
  send()
  await started()
  expect(creates(calls)).toEqual([{ defaults: 'all' }])
})

test('an agent kept for new chats leaves the focus on what says so, and never takes it from elsewhere', async () => {
  setup(chatPreferences())
  fireEvent.click(await button('Choose an agent, currently Assistant'))
  fireEvent.click(await screen.findByRole('button', { name: 'Sales' }))
  fireEvent.click(await button('Choose an agent, currently Sales'))
  const use = await button('Use for new chats')
  use.focus()
  fireEvent.click(use)
  const said = await screen.findByText('Sales is used for new chats.')
  await waitFor(() => expect(document.activeElement).toBe(said))
  fireEvent.click(screen.getByRole('button', { name: 'Close' }))

  fireEvent.click(await button('Choose an agent, currently Sales'))
  fireEvent.click(await screen.findByRole('button', { name: 'Assistant' }))
  fireEvent.click(await button('Choose an agent, currently Assistant'))
  fireEvent.click(await button('Use for new chats'))
  const search = screen.getByRole('searchbox')
  search.focus()
  await screen.findByText('Assistant is used for new chats.')
  expect(document.activeElement).toBe(search)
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
  fireEvent.click(await button('Choose an agent, currently Assistant'))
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
  fireEvent.click(await button('Effort: Low'))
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

async function openChat(extra: object, saved = chatPreferences(), replies: Parameters<typeof fakeFetch>[0] = {}) {
  window.history.replaceState(null, '', '/w/1/conversations/41')
  const page = setup(saved, {
    [`GET ${CHATS}`]: { body: { conversations: [chat(extra)] } },
    [`GET ${CHATS}/41`]: { body: chat(extra) },
    [`GET ${CHATS}/41/model`]: { body: thinker },
    ...replies,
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

test('a chat that allows everything no longer says why it started asking, but keeps its other notes', async () => {
  await openChat({ cli_permissions: 'allow_all', start_notes: ['model_unavailable', 'permission_denied'] })
  await button(/^Permissions: Acts without/)
  expect(await screen.findByText(/default model isn’t available/)).toBeTruthy()
  expect(screen.queryByText(/doesn’t let chats act without asking/)).toBeNull()
})

test('turning a chat back to asking on any model keeps its menu and the focus', async () => {
  let permission = 'allow_all'
  await openChat({}, chatPreferences(), {
    [`GET ${CHATS}/41`]: () => ({ body: chat({ cli_permissions: permission }) }),
    [`PATCH ${CHATS}/41`]: (call) => {
      permission = (call.body as { cli_permissions: string }).cli_permissions
      return { body: chat({ cli_permissions: permission }) }
    },
  })
  fireEvent.click(await button(/^Permissions: Acts without/))
  fireEvent.click(screen.getByRole('menuitemradio', { name: 'Ask before acting' }))
  expect(document.activeElement).toBe(await button(/^Permissions: Ask/))
})

const worked = {
  type: 'value',
  value: {
    entries: [
      { id: 1, kind: 'pi.user', model: [{ role: 'user', content: 'Hi' }] },
      {
        id: 2,
        kind: 'pi.assistant',
        model: [
          {
            role: 'assistant',
            content: [
              { type: 'text', text: 'Looking' },
              { type: 'toolCall', id: 'a', name: 'read_doc', arguments: {} },
              { type: 'toolCall', id: 'b', name: 'list_docs', arguments: {} },
            ],
          },
        ],
      },
      {
        id: 3,
        kind: 'pi.tool_result',
        model: [
          { role: 'toolResult', toolCallId: 'a', toolName: 'read_doc', isError: true, content: [] },
          { role: 'toolResult', toolCallId: 'b', toolName: 'list_docs', isError: false, content: [] },
        ],
      },
    ],
    docs: { 'pi.live': {} },
  },
}
const steps = () => document.querySelectorAll('.ui-chat-tool').length

test('while the choice of activity is being read only failures show, and a failed read shows the work', async () => {
  let answer = (_: { status?: number; body: unknown }) => {}
  const page = await openChat({}, chatPreferences(), {
    [PREFERENCES]: () =>
      new Promise((resolve) => {
        answer = resolve
      }),
  })
  act(() => page.streams.sources[0].send(worked))
  await screen.findByText('Looking')
  expect(steps()).toBe(1)
  expect(document.querySelector('.ui-chat-tool[data-state="failed"]')).toBeTruthy()
  await act(async () => answer({ status: 500, body: { error: 'no', code: 'internal' } }))
  fireEvent.click(await screen.findByText('Used 2 tools'))
  expect(steps()).toBe(2)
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

test('an empty chat is reused after defaults are read again, unless they changed elsewhere', async () => {
  let id = 40
  let now = chatPreferences()
  const { calls } = setup(now, {
    [PREFERENCES]: () => ({ body: now }),
    [`POST ${CHATS}`]: () => ({ status: 201, body: chat({ id: ++id }) }),
  })
  fireEvent.click(await button('New'))
  await started()
  await act(() => rereadChatPreferences(1))
  fireEvent.click(await button('New'))
  await act(async () => {
    await new Promise((resolve) => setTimeout(resolve, 20))
  })
  expect(creates(calls)).toHaveLength(1)
  now = chatPreferences({ effort: 'high' })
  await act(() => rereadChatPreferences(1))
  fireEvent.click(await button('New'))
  await waitFor(() => expect(window.location.pathname).toBe('/w/1/conversations/42'))
  expect(creates(calls)).toHaveLength(2)
})
