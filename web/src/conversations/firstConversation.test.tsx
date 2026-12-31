// @vitest-environment jsdom
import { cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'
import { WorkspaceAdmin } from '../apps/admin'
import { beginSession, endSession } from '../session'
import { fakeFetch, fakeStreams } from '../test/fakes'
import { claimDrafts, forgetDrafts } from '../uiState'
import { ConversationsPage } from './ConversationsPage'

const withModel = {
  providers: [
    {
      provider: 'ws1-a',
      name: 'A',
      scope: 'workspace',
      state: 'ready',
      models: [{ id: 'm', name: 'm', state: 'ready' }],
    },
  ],
  default: null,
}

const stubPhone = (phone: boolean) =>
  vi.stubGlobal('matchMedia', (q: string) => ({
    matches: phone && q === '(max-width: 48rem)',
    media: q,
    addEventListener: () => {},
    removeEventListener: () => {},
  }))

const box = () => screen.getByLabelText('Message') as HTMLTextAreaElement

function setup(extra: Parameters<typeof fakeFetch>[0] = {}, admin = true) {
  let created = 0
  const calls = fakeFetch({
    'GET /api/workspaces/1/conversations': { body: { conversations: [] } },
    'GET /api/workspaces/1/models': { body: withModel },
    'GET /api/me/browser': { body: { enabled: false, browsers: null } },
    'POST /api/workspaces/1/conversations': () => ({ status: 201, body: { id: 40 + ++created } }),
    'GET /api/workspaces/1/conversations/41': { body: { id: 41, workspace_id: 1, cli_permissions: 'ask' } },
    'POST /api/workspaces/1/conversations/41/messages': { status: 202, body: { submission_id: 1 } },
    ...extra,
  })
  const page = (
    <WorkspaceAdmin value={admin}>
      <ConversationsPage workspace={1} streams={fakeStreams().factory} />
    </WorkspaceAdmin>
  )
  const view = render(page)
  return { calls, view, page }
}

beforeEach(() => {
  window.history.replaceState(null, '', '/w/1/conversations')
  beginSession(1)
  claimDrafts(1)
  stubPhone(false)
})
afterEach(() => {
  cleanup()
  endSession()
  forgetDrafts()
  window.localStorage.clear()
  vi.unstubAllGlobals()
})

test.each([true, false])(
  'with no conversations the empty pane is the message box, focused, with one New on the screen (admin: %s)',
  async (admin) => {
    setup({}, admin)
    await screen.findByRole('heading', { name: 'Ask the agent' })
    await waitFor(() => expect(document.activeElement).toBe(box()))
    expect(screen.getAllByRole('button', { name: 'New' })).toHaveLength(1)
    expect(screen.queryByRole('button', { name: 'New conversation' })).toBeNull()
    expect(screen.getAllByLabelText('Message')).toHaveLength(1)
  },
)

test('typing and sending from the empty pane creates one conversation, sends the message and opens it', async () => {
  const { calls } = setup()
  await screen.findByRole('heading', { name: 'Ask the agent' })
  fireEvent.change(box(), { target: { value: 'hello there' } })
  fireEvent.click(screen.getByRole('button', { name: 'Send' }))
  await waitFor(() => expect(window.location.pathname).toBe('/w/1/conversations/41'))
  expect(calls.filter((c) => c.method === 'POST' && c.path === '/api/workspaces/1/conversations')).toHaveLength(1)
  const messages = calls.filter((c) => c.path === '/api/workspaces/1/conversations/41/messages')
  expect(messages).toHaveLength(1)
  expect(messages[0].body).toMatchObject({ content: 'hello there' })
  await waitFor(() =>
    expect(
      calls.filter((c) => c.method === 'GET' && c.path === '/api/workspaces/1/conversations').length,
    ).toBeGreaterThan(1),
  )
})

test('a first message whose link makes the conversation owner-only says so in the conversation it opens', async () => {
  const { view } = setup({
    'GET /api/workspaces/1/conversations/41': {
      body: {
        id: 41,
        workspace_id: 1,
        title: 'Follow-up',
        archived_at: null,
        created_at: '2026-11-18T10:00:00.000Z',
        updated_at: '2026-11-18T10:00:00.000Z',
        role: 'owner',
        owner: { id: 1, name: 'Ana' },
        cli_permissions: 'ask',
        owner_only: true,
      },
    },
    'GET /api/workspaces/1/conversations/41/members': { body: { members: [] } },
  })
  await screen.findByRole('heading', { name: 'Ask the agent' })
  fireEvent.change(box(), { target: { value: 'from /w/1/conversations/12' } })
  fireEvent.click(screen.getByRole('button', { name: 'Send' }))
  await waitFor(() => expect(window.location.pathname).toBe('/w/1/conversations/41'))
  view.rerender(<ConversationsPage workspace={1} open="41" streams={fakeStreams().factory} />)
  expect(await screen.findByText(/^Only you can read this conversation, and it can’t be shared/)).toBeTruthy()
})

test('a first message that fails after its conversation became owner-only says so where it is sent again', async () => {
  let tries = 0
  setup({
    'GET /api/workspaces/1/conversations/41': () => ({
      body: { id: 41, workspace_id: 1, cli_permissions: 'ask', role: 'owner', owner_only: tries > 1 },
    }),
    'POST /api/workspaces/1/conversations/41/messages': () => {
      tries++
      return { status: 503, body: { error: 'down', code: 'agent_not_ready' } }
    },
  })
  await screen.findByRole('heading', { name: 'Ask the agent' })
  fireEvent.change(box(), { target: { value: 'from /w/1/conversations/12' } })
  fireEvent.click(screen.getByRole('button', { name: 'Send' }))
  await waitFor(() => expect(tries).toBe(1))
  await waitFor(() => expect((screen.getByRole('button', { name: 'Send' }) as HTMLButtonElement).disabled).toBe(false))
  expect(screen.queryByText(/^Only you can read this conversation/)).toBeNull()
  fireEvent.click(screen.getByRole('button', { name: 'Send' }))
  expect(await screen.findByText(/^Only you can read this conversation, and it can’t be shared/)).toBeTruthy()
})

test('the draft in the empty pane survives a reload', async () => {
  const first = setup()
  await screen.findByRole('heading', { name: 'Ask the agent' })
  fireEvent.change(box(), { target: { value: 'half written' } })
  first.view.unmount()
  setup()
  await screen.findByRole('heading', { name: 'Ask the agent' })
  expect(box().value).toBe('half written')
})

test('the examples fill the box when chosen, and the browser one is offered only where the browser is on', async () => {
  setup()
  await screen.findByRole('heading', { name: 'Ask the agent' })
  const examples = within(screen.getByRole('list', { name: 'Things you can ask' }))
  expect(examples.getByRole('button', { name: 'Build a small app for you' })).toBeTruthy()
  expect(examples.queryByRole('button', { name: /agent’s browser/ })).toBeNull()
  fireEvent.click(examples.getByRole('button', { name: 'Add a card to a board' }))
  await waitFor(() => expect(box().value).toBe('Add a card to a board'))
  expect(document.activeElement).toBe(box())
  fireEvent.click(examples.getByRole('button', { name: 'Find something in Files & Docs and summarise it' }))
  await waitFor(() => expect(box().value).toBe('Find something in Files & Docs and summarise it'))
})

test('the browser example is offered when the agent browser is on', async () => {
  setup({ 'GET /api/me/browser': { body: { enabled: true, browsers: null } } })
  expect(await screen.findByRole('button', { name: /Look something up in the agent’s browser/ })).toBeTruthy()
})

test('on a phone the message box is under the list, once and not focused', async () => {
  stubPhone(true)
  setup()
  await screen.findByRole('heading', { name: 'Ask the agent' })
  const list = screen.getByRole('region', { name: 'Conversations' })
  expect(list.compareDocumentPosition(box()) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()
  expect(screen.getAllByLabelText('Message')).toHaveLength(1)
  expect(document.activeElement).not.toBe(box())
  expect(screen.getAllByRole('button', { name: 'New' })).toHaveLength(1)
})

test('no agent: an admin reads what to set up and a member whom to ask, above the box', async () => {
  setup({ 'GET /api/workspaces/1/models': { body: { providers: [], default: null } } }, false)
  expect(await screen.findByText(/Ask a workspace admin to connect one/)).toBeTruthy()
  expect(box()).toBeTruthy()
  cleanup()
  setup({ 'GET /api/workspaces/1/models': { body: { providers: [], default: null } } }, true)
  expect(await screen.findByRole('link', { name: 'Connect an AI service' })).toBeTruthy()
})

test('a first message refused for lack of a model keeps the draft and says what to do', async () => {
  const { calls } = setup({
    'POST /api/workspaces/1/conversations/41/messages': {
      status: 409,
      body: { error: 'conversation has no model', code: 'conversation_no_model' },
    },
  })
  await screen.findByRole('heading', { name: 'Ask the agent' })
  fireEvent.change(box(), { target: { value: 'hello' } })
  fireEvent.click(screen.getByRole('button', { name: 'Send' }))
  await screen.findByText(/This conversation has no model yet/)
  expect(box().value).toBe('hello')
  expect(window.location.pathname).toBe('/w/1/conversations')
  expect(calls.filter((c) => c.method === 'POST' && c.path === '/api/workspaces/1/conversations')).toHaveLength(1)
})

test('the shared and archived lists keep their own empty lines and have no message box', async () => {
  setup({
    'GET /api/workspaces/1/conversations?shared=true': { body: { conversations: [] } },
    'GET /api/workspaces/1/conversations?archived=true': { body: { conversations: [] } },
  })
  await screen.findByRole('heading', { name: 'Ask the agent' })
  fireEvent.click(screen.getByRole('radio', { name: 'Shared with me' }))
  await screen.findByText('Nobody has shared a conversation with you.')
  expect(screen.queryByLabelText('Message')).toBeNull()
  fireEvent.click(screen.getByRole('radio', { name: 'Archived' }))
  await screen.findByText('Nothing archived.')
  expect(screen.queryByLabelText('Message')).toBeNull()
})

test('the box does not take the focus from a control the person is already using', async () => {
  const other = document.body.appendChild(document.createElement('button'))
  other.focus()
  setup()
  await screen.findByRole('heading', { name: 'Ask the agent' })
  expect(document.activeElement).toBe(other)
  other.remove()
})

test('a first message that could not be sent keeps its box and draft after a reload, with the conversation already listed', async () => {
  const listed = { conversations: [] as unknown[] }
  const row = {
    id: 41,
    workspace_id: 1,
    title: '',
    archived_at: null,
    created_at: '2026-11-18T10:00:00.000Z',
    updated_at: '2026-11-18T10:00:00.000Z',
    cli_permissions: 'ask',
    origin: null,
    role: 'owner',
    owner: { id: 1, name: 'Ana' },
    running: false,
    pending_questions: 0,
    state_unknown: false,
    model: null,
  }
  const routes = {
    'GET /api/workspaces/1/conversations': () => ({ body: listed }),
    'POST /api/workspaces/1/conversations': () => {
      listed.conversations = [row]
      return { status: 201, body: { id: 41 } }
    },
    'POST /api/workspaces/1/conversations/41/messages': {
      status: 409,
      body: { error: 'conversation has no model', code: 'conversation_no_model' },
    },
  }
  const first = setup(routes)
  await screen.findByRole('heading', { name: 'Ask the agent' })
  fireEvent.change(box(), { target: { value: 'unsent words' } })
  fireEvent.click(screen.getByRole('button', { name: 'Send' }))
  await screen.findByText(/This conversation has no model yet/)
  first.view.unmount()
  setup(routes)
  await screen.findAllByRole('link')
  expect(box().value).toBe('unsent words')
})

test('on a phone no first-message box is mounted behind an open conversation', async () => {
  stubPhone(true)
  window.history.replaceState(null, '', '/w/1/conversations/9')
  fakeFetch({
    'GET /api/workspaces/1/conversations': { body: { conversations: [] } },
    'GET /api/workspaces/1/models': { body: withModel },
    'GET /api/me/browser': { body: { enabled: false, browsers: null } },
  })
  render(
    <WorkspaceAdmin value>
      <ConversationsPage workspace={1} open="9" streams={fakeStreams().factory} />
    </WorkspaceAdmin>,
  )
  await screen.findByText('No conversations yet.')
  expect(screen.queryByRole('heading', { name: 'Ask the agent' })).toBeNull()
})

test('the first message offers no invitations: an @name there never searches the workspace roster', async () => {
  const { calls } = setup({
    'GET /api/workspaces/1/members': {
      body: { members: [{ id: 3, name: 'Cy', email: 'cy@example.com', role: 'member', disabled: false }] },
    },
  })
  await screen.findByRole('heading', { name: 'Ask the agent' })
  fireEvent.change(box(), { target: { value: 'Ask @Cy' } })
  await waitFor(() => expect(calls.some((c) => c.path.includes('/search'))).toBe(true))
  expect(screen.queryByRole('option', { name: /Invite to read after sending/ })).toBeNull()
  expect(calls.some((c) => c.method === 'GET' && c.path === '/api/workspaces/1/members')).toBe(false)
})

const withAccounts = {
  'GET /api/workspaces/1/models': {
    body: {
      providers: [{ scope: 'cli', provider: 'cli-codex', name: 'Codex', models: [{ id: 'default', name: 'Default' }] }],
    },
  },
  'GET /api/workspaces/1/cli-accounts': { body: { mode: 'own' } },
  'GET /api/me/cli-accounts': {
    body: {
      enabled: true,
      accounts: [
        {
          id: 'codex-2',
          name: 'Codex',
          slot: 2,
          selection: 'codex-2.7',
          cli: 'codex',
          available: true,
          state: 'connected',
          label: 'Work',
          limits: [
            { window: 'primary', window_minutes: 300, used_percent: 42 },
            { window: 'seven_day', used_percent: 100, resets_at: '2000-01-01T00:00:00Z' },
          ],
          limits_at: new Date().toISOString(),
        },
      ],
    },
  },
}
test('a new conversation starts on the selected personal account, with the reported window visible', async () => {
  const { calls } = setup(withAccounts)
  fireEvent.click(await screen.findByRole('button', { name: /^Account: Automatic/ }))
  expect(screen.getByLabelText('5-hour limit used').getAttribute('value')).toBe('42')
  expect(screen.getByText('Reset time unknown')).toBeTruthy()
  expect(screen.getByText(/Worker report from/)).toBeTruthy()
  expect(screen.getByText('Weekly limit (report expired)')).toBeTruthy()
  expect(screen.queryByText('Limit reached')).toBeNull()
  fireEvent.click(screen.getByRole('menuitemradio', { name: /Codex \(Work\)/ }))
  fireEvent.change(box(), { target: { value: 'hello there' } })
  fireEvent.click(screen.getByRole('button', { name: 'Send' }))
  await waitFor(() => expect(window.location.pathname).toBe('/w/1/conversations/41'))
  expect(calls.find((c) => c.method === 'POST' && c.path.endsWith('/conversations'))?.body).toEqual({
    model: { provider: 'cli-codex', model_id: 'default', account: 'codex-2.7' },
    cli_permissions: 'ask',
  })
})

test('retrying a first message after a reload keeps the conversation already created on the chosen account', async () => {
  const first = setup({
    ...withAccounts,
    'POST /api/workspaces/1/conversations/41/messages': {
      status: 409,
      body: { error: 'no model', code: 'conversation_no_model' },
    },
  })
  fireEvent.click(await screen.findByRole('button', { name: /^Account: Automatic/ }))
  fireEvent.click(screen.getByRole('menuitemradio', { name: /Codex \(Work\)/ }))
  fireEvent.change(box(), { target: { value: 'start' } })
  fireEvent.click(screen.getByRole('button', { name: 'Send' }))
  await screen.findByText(/This conversation has no model yet/)
  first.view.unmount()
  const retry = setup(withAccounts)
  await screen.findByRole('heading', { name: 'Ask the agent' })
  expect(screen.queryByRole('button', { name: /^Account:/ })).toBeNull()
  await screen.findByRole('button', { name: /^Permissions: Ask/ })
  fireEvent.click(screen.getByRole('button', { name: 'Send' }))
  await waitFor(() => expect(window.location.pathname).toBe('/w/1/conversations/41'))
  expect(retry.calls.filter((c) => c.method === 'POST').map((c) => c.path)).toEqual([
    '/api/workspaces/1/conversations/41/messages',
  ])
})

test('reloading after a first delegated message was lost keeps the toggle on and retries the same request', async () => {
  const routes = {
    'POST /api/workspaces/1/conversations/41/messages': {
      status: 409,
      body: { error: 'no model', code: 'conversation_no_model' },
    },
  }
  const first = setup(routes)
  await screen.findByRole('heading', { name: 'Ask the agent' })
  fireEvent.change(box(), { target: { value: 'split this up' } })
  fireEvent.click(screen.getByRole('button', { name: 'Allow child conversations for this message' }))
  fireEvent.click(screen.getByRole('button', { name: 'Send' }))
  await screen.findByText(/This conversation has no model yet/)
  const sent = first.calls.filter((c) => c.path === '/api/workspaces/1/conversations/41/messages')
  expect(sent).toHaveLength(1)
  expect(sent[0].body).toMatchObject({ delegate: true })
  first.view.unmount()
  const retry = setup({
    'POST /api/workspaces/1/conversations/41/messages': { status: 202, body: { submission_id: 1 } },
  })
  await screen.findByRole('heading', { name: 'Ask the agent' })
  await waitFor(() => expect(box().value).toBe('split this up'))
  expect(
    screen.getByRole('button', { name: 'Allow child conversations for this message' }).getAttribute('aria-pressed'),
  ).toBe('true')
  await screen.findByRole('button', { name: /^Permissions: Ask/ })
  fireEvent.click(screen.getByRole('button', { name: 'Send' }))
  await waitFor(() => expect(window.location.pathname).toBe('/w/1/conversations/41'))
  const again = retry.calls.filter((c) => c.path === '/api/workspaces/1/conversations/41/messages')
  expect(again).toHaveLength(1)
  expect(again[0].body).toMatchObject({
    delegate: true,
    request_id: (sent[0].body as { request_id: string }).request_id,
  })
})

test('choosing a team agent keeps the account and model mention and only sets agent_id on create', async () => {
  const { calls } = setup({
    ...withAccounts,
    'GET /api/workspaces/1/agents/available': {
      body: {
        agents: [
          {
            id: 24,
            scope: 'space',
            space_id: 2,
            space_name: 'Finance',
            icon: 'file',
            title: 'Estimator',
            name: 'estimator',
            description: 'Prepare estimates',
          },
        ],
      },
    },
  })
  fireEvent.click(await screen.findByRole('button', { name: /^Account: Automatic/ }))
  fireEvent.click(screen.getByRole('menuitemradio', { name: /Codex \(Work\)/ }))
  const content = '@[Codex](agent:cli-codex/default) Draft a quote'
  fireEvent.change(box(), { target: { value: content } })
  fireEvent.click(screen.getByRole('button', { name: /Choose an agent, currently Standard assistant/ }))
  const option = await screen.findByRole('button', { name: 'Estimator' })
  expect(screen.getByText('Team — Finance')).toBeTruthy()
  expect(screen.getByText('Prepare estimates')).toBeTruthy()
  fireEvent.click(option)
  fireEvent.click(screen.getByRole('button', { name: 'Send' }))
  await waitFor(() => expect(window.location.pathname).toBe('/w/1/conversations/41'))
  const posts = calls.filter((c) => c.method === 'POST')
  expect(posts[0].body).toEqual({
    agent_id: 24,
    model: { provider: 'cli-codex', model_id: 'default', account: 'codex-2.7' },
    cli_permissions: 'ask',
  })
  expect(posts[1].body).toMatchObject({ content })
  expect(posts[1].body).not.toHaveProperty('agent_id')
})

test('the draft slash menu checks the selected agent twice and uses the captured chat after a failed send', async () => {
  const available = '/api/me/workspaces/1/skills/available'
  const skill = { id: 5, name: 'quote', title: 'Quote', description: 'Estimate', scope: 'user' }
  const { calls } = setup({
    'GET /api/workspaces/1/agents/available': {
      body: { agents: [{ id: 9, scope: 'user', name: 'sales', title: 'Sales', description: 'Pricing', icon: 'file' }] },
    },
    [`GET ${available}?agent=9`]: { body: { skills: [skill] } },
    [`GET ${available}?conversation=41`]: { body: { skills: [] } },
    'POST /api/workspaces/1/conversations/41/messages': { status: 500, body: { error: 'Try again' } },
  })
  fireEvent.click(await screen.findByRole('button', { name: /Choose an agent, currently Standard assistant/ }))
  fireEvent.click(await screen.findByRole('button', { name: 'Sales' }))
  fireEvent.change(box(), { target: { value: '/' } })
  fireEvent.click(await screen.findByRole('option', { name: /quote/ }))
  await waitFor(() => expect(box().value).toBe('Use the quote skill. '))
  fireEvent.click(screen.getByRole('button', { name: 'Send' }))
  await screen.findByRole('button', { name: 'Choose an agent for a new chat' })
  fireEvent.change(box(), { target: { value: '/' } })
  await screen.findByText(/You have no skills yet/)
  expect(calls.filter((call) => call.path.startsWith(available)).map((call) => call.path)).toEqual([
    `${available}?agent=9`,
    `${available}?agent=9`,
    `${available}?conversation=41`,
  ])
})

test('a deleted choice never silently falls back to standard, and the person can retry the same draft', async () => {
  let stale = false
  const { calls } = setup({
    'GET /api/workspaces/1/agents/available': () => ({
      body: {
        agents: stale
          ? []
          : [{ id: 9, scope: 'user', name: 'quote', title: 'Quote', description: 'Pricing', icon: 'file' }],
      },
    }),
    'POST /api/workspaces/1/conversations': () => {
      if (!stale) {
        stale = true
        return { status: 404, body: { code: 'agent_profile_not_found' } }
      }
      return { body: { id: 41 } }
    },
  })
  fireEvent.click(await screen.findByRole('button', { name: /Choose an agent, currently Standard assistant/ }))
  fireEvent.click(await screen.findByRole('button', { name: 'Quote' }))
  fireEvent.change(box(), { target: { value: 'Ten seats' } })
  const send = () => fireEvent.click(screen.getByRole('button', { name: 'Send' }))
  send()
  await screen.findByText(/This agent is no longer available/)
  expect(box().value).toBe('Ten seats')
  send()
  const choose = await screen.findByRole('button', { name: /currently Agent unavailable/ })
  fireEvent.click(choose)
  fireEvent.click(await screen.findByRole('button', { name: 'Standard assistant' }))
  send()
  await waitFor(() => expect(window.location.pathname).toBe('/w/1/conversations/41'))
  expect(calls.filter((c) => c.method === 'POST' && c.path.endsWith('/conversations')).map((c) => c.body)).toEqual([
    { agent_id: 9, cli_permissions: 'ask' },
    { standard_agent: true, cli_permissions: 'ask' },
  ])
})
