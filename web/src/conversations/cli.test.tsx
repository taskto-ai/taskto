// @vitest-environment jsdom

import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'
import type { CliAccount, CliAccounts } from '../api'
import { format } from '../i18n'
import { parseRoute, usePath } from '../router'
import { LOGIN_POLL_MS } from '../settings/CliAccountsTab'
import { chatPreferences, PREFERENCES } from '../test/chatPreferences'
import { isNonPresenceWrite } from '../test/chatRequests'
import { disclosureOf, isOpen } from '../test/disclosure'
import { type Call, fakeFetch, fakeStreams } from '../test/fakes'
import { QUESTIONS_POLL_MS } from './CliPermissions'
import { ConversationsPage } from './ConversationsPage'
import { ModelPicker } from './ModelPicker'
import { ReconnectBanner, reconnectAccount } from './ReconnectBanner'
import { pendingHelp, transcript } from './transcript'

const conversation = {
  id: 7,
  workspace_id: 1,
  title: 'On Claude',
  archived_at: null,
  created_at: '2026-11-18T10:00:00.000Z',
  updated_at: '2026-11-18T10:00:00.000Z',
  role: 'owner',
  owner: { id: 1, name: 'Ana' },
}

beforeEach(() => window.history.replaceState(null, '', '/w/1/conversations/7'))
afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
  vi.useRealTimers()
})

function Page({ streams }: { streams: ReturnType<typeof fakeStreams>['factory'] }) {
  const route = parseRoute(usePath())
  return <ConversationsPage workspace={1} open={route?.item} streams={streams} />
}

const account = (cli: CliAccount['cli'], name: string, state: CliAccount['state']): CliAccount => ({
  id: cli,
  cli,
  slot: 1,
  label: '',
  name,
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

const accounts = (...list: CliAccount[]): CliAccounts => ({ enabled: true, mode: 'local', accounts: list })

const MODELS = {
  body: {
    providers: [
      { provider: 'script', name: 'Scripted', scope: 'instance', models: [{ id: 'script-1', name: 'Scripted' }] },
      {
        provider: 'cli-claude',
        name: 'Claude Code',
        scope: 'cli',
        models: [
          { id: 'default', name: 'its default model' },
          { id: 'opus', name: 'opus' },
        ],
      },
      {
        provider: 'cli-codex',
        name: 'Codex',
        scope: 'cli',
        state: 'needs_setup',
        reason: 'cli_not_connected',
        models: [{ id: 'default', name: 'its default model' }],
      },
      { provider: 'u2-home', name: 'My Ollama', scope: 'user', models: [{ id: 'llama', name: 'Llama' }] },
    ],
  },
}

const cliEntries = [
  { id: 1, kind: 'pi.user', model: [{ role: 'user', content: 'Fix the tests' }] },
  {
    id: 2,
    kind: 'pi.assistant',
    model: [
      {
        role: 'assistant',
        content: [{ type: 'toolCall', id: 'call-1', name: 'cli_turn', arguments: { cli: 'claude', model: 'default' } }],
        stopReason: 'toolUse',
      },
    ],
  },
]

const running = (output: string) => ({
  type: 'value',
  value: {
    entries: cliEntries,
    docs: {
      'pi.live': {
        run: { taskId: 3 },
        tools: [{ callId: 'call-1', name: 'cli_turn', status: 'running', output }],
      },
    },
  },
})

async function open(routes: Parameters<typeof fakeFetch>[0], view: unknown) {
  const calls = fakeFetch({
    'GET /api/workspaces/1/conversations': { body: { conversations: [conversation] } },
    'GET /api/workspaces/1/conversations/7': { body: conversation },
    ...routes,
  })
  const { sources, factory } = fakeStreams()
  render(<Page streams={factory} />)
  await waitFor(() => expect(sources).toHaveLength(1))
  act(() => {
    sources[0].open()
    sources[0].send(view)
  })
  return { calls, es: sources[0] }
}

const count = (calls: Call[], method: string, path: string) =>
  calls.filter((c) => c.method === method && c.path === path).length

test('the banner shows only for a conversation on a CLI whose login needs signing in again', () => {
  const list = accounts(account('claude', 'Claude Code', 'reconnect'), account('codex', 'Codex', 'connected'))
  expect(reconnectAccount({ provider: 'cli-claude', model_id: 'default' }, list)?.cli).toBe('claude')
  expect(reconnectAccount({ provider: 'cli-codex', model_id: 'default' }, list)).toBeNull()
  expect(reconnectAccount({ provider: 'cli-grok', model_id: 'default' }, list)).toBeNull()
  expect(
    reconnectAccount(
      { provider: 'cli-opencode', model_id: 'default' },
      accounts(account('opencode', 'OpenCode', 'reconnect')),
    )?.cli,
  ).toBe('opencode')
  expect(reconnectAccount({ provider: 'script', model_id: 'script-1' }, list)).toBeNull()
  expect(reconnectAccount({ provider: 'u2-cli-claude', model_id: 'x' }, list)).toBeNull()
  expect(reconnectAccount(undefined, list)).toBeNull()
  expect(reconnectAccount({ provider: 'cli-claude', model_id: 'default' }, null)).toBeNull()
  expect(reconnectAccount({ provider: 'cli-claude', model_id: 'default' }, { ...list, enabled: false })).toBeNull()
})

test('OpenCode’s reconnect banner points to Settings, since the generic login route refuses OpenCode', () => {
  const calls = fakeFetch({})
  const { rerender } = render(
    <ReconnectBanner workspace={1} account={account('opencode', 'OpenCode', 'reconnect')} onConnected={() => {}} />,
  )
  const banner = screen.getByRole('region', { name: 'Reconnect OpenCode' })
  expect(within(banner).queryByRole('button')).toBeNull()
  const link = within(banner).getByRole('link', { name: 'Open Settings → Coding agents' })
  expect(link.getAttribute('href')).toBe('/w/1/settings/cli-accounts')
  expect(calls).toHaveLength(0)
  rerender(
    <ReconnectBanner workspace={1} account={account('claude', 'Claude Code', 'reconnect')} onConnected={() => {}} />,
  )
  expect(screen.getByRole('button', { name: 'Reconnect Claude Code' })).toBeTruthy()
})

test('no banner while another of the user’s accounts for the CLI is connected: the turn runs there', () => {
  const second = { ...account('claude', 'Claude Code', 'connected'), id: 'claude-2', slot: 2 }
  const both = accounts(account('claude', 'Claude Code', 'reconnect'), second)
  expect(reconnectAccount({ provider: 'cli-claude', model_id: 'default' }, both)).toBeNull()
  const neither = accounts(account('claude', 'Claude Code', 'reconnect'), { ...second, state: 'reconnect' })
  expect(reconnectAccount({ provider: 'cli-claude', model_id: 'default' }, neither)?.id).toBe('claude')
})

test('a CLI’s turn shows as that CLI’s work, in steps, with the raw output one step away', async () => {
  const output = 'Looking at the tests\n▸ Bash npm test\n<img src=x onerror=alert(1)> **not bold**\n'
  await open(
    {
      [PREFERENCES]: { body: chatPreferences({ agent_activity: 'while_working' }) },
      'GET /api/workspaces/1/models': MODELS,
      'GET /api/workspaces/1/conversations/7/model': { body: { provider: 'cli-claude', model_id: 'default' } },
      'GET /api/me/cli-accounts': { body: accounts(account('claude', 'Claude Code', 'connected')) },
    },
    running(output),
  )
  expect(screen.getByText('Claude Code is working')).toBeTruthy()
  expect(screen.queryByText(/Used cli_turn/)).toBeNull()
  const work = screen.getByRole('region', { name: 'Steps: Claude Code is working' })
  expect(isOpen(disclosureOf(work))).toBe(true)
  expect([...work.querySelectorAll('.ui-chat-step')].map((step) => step.textContent)).toEqual([
    'Looking at the tests',
    'npm test',
    '<img src=x onerror=alert(1)> not bold',
  ])
  expect(work.querySelector('strong')?.textContent).toBe('not bold')
  expect([...document.images].filter((img) => !img.closest('.ui-provider-mark'))).toEqual([])
  expect(screen.queryByRole('region', { name: /^Output:/ })).toBeNull()
  fireEvent.click(screen.getByText('Show raw output'))
  const raw = await screen.findByRole('region', { name: 'Output: Claude Code is working' })
  expect(raw.textContent).toBe(output)
  expect(raw.querySelector('img, strong')).toBeNull()
  expect(screen.getByRole('region', { name: 'Details: Claude Code is working' }).textContent).toContain('cli_turn')
  expect(screen.queryByText('Details')).toBeNull()
  expect(screen.queryByRole('region', { name: /Reconnect/ })).toBeNull()
})

test('a finished CLI turn says the CLI worked', () => {
  const t = transcript({
    entries: [
      ...cliEntries,
      {
        id: 3,
        kind: 'pi.toolResult',
        model: [
          { role: 'toolResult', toolCallId: 'call-1', toolName: 'cli_turn', content: [{ type: 'text', text: 'Done' }] },
        ],
      },
      { id: 4, kind: 'pi.assistant', model: [{ role: 'assistant', content: [{ type: 'text', text: 'Done' }] }] },
    ],
    docs: { 'pi.live': {} },
  })
  expect(t.messages[1].tools).toEqual([
    { id: 'call-1', input: { cli: 'claude', model: 'default' }, key: '2.0.0', name: 'cli_turn', cli: 'claude' },
  ])
})

test('a finished CLI turn keeps showing what the CLI did, from its result', () => {
  const kept = '▸ Bash echo hi\nhi\nDone'
  const t = transcript({
    entries: [
      ...cliEntries,
      {
        id: 3,
        kind: 'pi.toolResult',
        model: [
          {
            role: 'toolResult',
            toolCallId: 'call-1',
            toolName: 'cli_turn',
            content: [{ type: 'text', text: 'Done' }],
            details: { transcript: kept },
          },
        ],
      },
      { id: 4, kind: 'pi.assistant', model: [{ role: 'assistant', content: [{ type: 'text', text: 'Done' }] }] },
    ],
    docs: { 'pi.live': {} },
  })
  expect(t.messages[1].tools).toEqual([
    {
      id: 'call-1',
      input: { cli: 'claude', model: 'default' },
      key: '2.0.0',
      name: 'cli_turn',
      cli: 'claude',
      output: kept,
    },
  ])
})

test('a turn waiting for a new login shows the banner; Reconnect signs in right there and it goes', async () => {
  vi.useFakeTimers({ shouldAdvanceTime: true })
  let state: CliAccount['state'] = 'connected'
  let loginState = 'waiting'
  const { calls, es } = await open(
    {
      'GET /api/workspaces/1/models': MODELS,
      'GET /api/workspaces/1/conversations/7/model': { body: { provider: 'cli-claude', model_id: 'default' } },
      'GET /api/me/cli-accounts': () => ({ body: accounts(account('claude', 'Claude Code', state)) }),
      'POST /api/me/cli-accounts/claude/login': {
        body: {
          cli: 'claude',
          state: 'waiting',
          url: 'https://claude.ai/oauth/authorize?code=true',
          url_trusted: true,
          needs_code: true,
          started_at: '2026-11-19T15:10:00Z',
        },
      },
      'GET /api/me/cli-accounts/claude/login': () => {
        if (loginState === 'connected') state = 'connected'
        return {
          body: {
            cli: 'claude',
            state: loginState,
            url_trusted: true,
            needs_code: true,
            started_at: '2026-11-19T15:10:00Z',
          },
        }
      },
      'POST /api/me/cli-accounts/claude/login/code': {
        status: 202,
        body: {
          cli: 'claude',
          state: 'waiting',
          url_trusted: true,
          needs_code: true,
          started_at: '2026-11-19T15:10:00Z',
        },
      },
    },
    running('Looking at the tests\n'),
  )
  await screen.findByRole('button', { name: /^Model:/ })
  await waitFor(() => expect(count(calls, 'GET', '/api/me/cli-accounts')).toBeGreaterThan(0))
  const before = count(calls, 'GET', '/api/me/cli-accounts')
  expect(screen.queryByRole('region', { name: 'Reconnect Claude Code' })).toBeNull()

  state = 'reconnect'
  act(() =>
    es.send(
      running(
        'Looking at the tests\n⚠ Claude Code needs you to sign in again: reconnect it (Settings → Coding agents).\n',
      ),
    ),
  )
  const banner = await screen.findByRole('region', { name: 'Reconnect Claude Code' })
  expect(count(calls, 'GET', '/api/me/cli-accounts')).toBe(before + 1)
  expect(
    within(banner).getByText('Claude Code needs you to sign in again — this conversation continues once you have.'),
  ).toBeTruthy()

  fireEvent.click(within(banner).getByRole('button', { name: 'Reconnect Claude Code' }))
  const link = await within(banner).findByRole('link', { name: 'https://claude.ai/oauth/authorize?code=true' })
  expect(link.getAttribute('target')).toBe('_blank')
  fireEvent.change(within(banner).getByLabelText('Paste the code the sign-in page shows'), {
    target: { value: 'fake-code' },
  })
  fireEvent.click(within(banner).getByRole('button', { name: 'Send the code' }))
  await waitFor(() => expect(count(calls, 'POST', '/api/me/cli-accounts/claude/login/code')).toBe(1))

  loginState = 'connected'
  await act(() => vi.advanceTimersByTimeAsync(LOGIN_POLL_MS))
  await waitFor(() => expect(screen.queryByRole('region', { name: 'Reconnect Claude Code' })).toBeNull())
})

test('each CLI is its own group; one not signed in is still offered, with a sign-in link and a hint', async () => {
  const { calls } = await open(
    {
      'GET /api/workspaces/1/models': MODELS,
      'GET /api/workspaces/1/conversations/7/model': { body: { provider: 'script', model_id: 'script-1' } },
      'GET /api/me/cli-accounts': {
        body: accounts(account('claude', 'Claude Code', 'connected'), account('codex', 'Codex', 'disconnected')),
      },
      'PUT /api/workspaces/1/conversations/7/model': (call) => ({ body: call.body }),
    },
    { type: 'value', value: { entries: [], docs: { 'pi.live': {} } } },
  )
  const chip = await screen.findByRole('button', { name: /^Model:/ })
  await waitFor(() => expect(count(calls, 'GET', '/api/me/cli-accounts')).toBeGreaterThan(0))
  fireEvent.click(chip)
  const menu = await screen.findByRole('menu')
  const rows = (group: string) =>
    within(within(menu).getByRole('group', { name: group }))
      .getAllByRole('menuitemradio')
      .map((o) => [
        o.querySelector('.ui-chat-model-item > span')?.textContent,
        o.querySelector('.ui-chat-model-meta')?.textContent,
      ])
  await waitFor(() => expect(rows('Codex')).toEqual([['Default model', 'Not signed in']]))
  expect(rows('Scripted')).toEqual([['Scripted', undefined]])
  expect(rows('Claude Code')).toEqual([
    ['Default model', undefined],
    ['opus', undefined],
  ])
  expect(rows('My Ollama')).toEqual([['Llama', undefined]])
  expect(within(menu).getByRole('menuitem', { name: 'Sign in to Codex' }).getAttribute('href')).toBe(
    '/w/1/settings/cli-accounts',
  )
  expect(within(menu).queryByRole('menuitem', { name: 'Sign in to Claude Code' })).toBeNull()
  expect(screen.queryByText(/isn’t connected/)).toBeNull()

  fireEvent.click(within(within(menu).getByRole('group', { name: 'Codex' })).getByRole('menuitemradio'))
  await waitFor(() =>
    expect(calls.filter((c) => c.method === 'PUT').map((c) => c.body)).toEqual([
      { provider: 'cli-codex', model_id: 'default' },
    ]),
  )
  const hint = await screen.findByText(/Codex isn’t connected: connect it in/)
  expect(within(hint).getByRole('link', { name: 'Settings → Coding agents' }).getAttribute('href')).toBe(
    '/w/1/settings/cli-accounts',
  )
  expect(screen.queryByRole('region', { name: /Reconnect/ })).toBeNull()
})

test('without CLI models, the CLI accounts are never asked for', async () => {
  const { calls } = await open(
    {
      'GET /api/workspaces/1/models': {
        body: {
          providers: [
            { provider: 'script', name: 'Scripted', scope: 'instance', models: [{ id: 'script-1', name: 'Scripted' }] },
          ],
        },
      },
      'GET /api/workspaces/1/conversations/7/model': { body: { provider: 'script', model_id: 'script-1' } },
    },
    { type: 'value', value: { entries: [], docs: { 'pi.live': {} } } },
  )
  await screen.findByRole('button', { name: /^Model:/ })
  expect(count(calls, 'GET', '/api/me/cli-accounts')).toBe(0)
})

test('a CLI’s question shows with Allow and Deny; the answer goes to the server and the question goes', async () => {
  let waiting = true
  const { calls, es } = await open(
    {
      'GET /api/workspaces/1/models': MODELS,
      'GET /api/workspaces/1/conversations/7/model': { body: { provider: 'cli-claude', model_id: 'default' } },
      'GET /api/me/cli-accounts': { body: accounts(account('claude', 'Claude Code', 'connected')) },
      'GET /api/workspaces/1/conversations/7/cli-permissions': () => ({
        body: {
          requests: waiting
            ? [
                {
                  id: 'q1',
                  turn: 'c7-t1',
                  cli: 'claude',
                  tool: 'Bash',
                  input: 'echo hello <b>x</b>',
                  asked_at: '2026-11-19T15:10:00Z',
                },
              ]
            : [],
        },
      }),
      'POST /api/workspaces/1/conversations/7/cli-permissions/q1': () => {
        waiting = false
        return { status: 204 }
      },
    },
    running('Looking at the tests\n'),
  )
  await screen.findByRole('button', { name: /^Model:/ })
  act(() => es.send(running('Looking at the tests\n? Claude Code asks to use Bash: echo hello\n')))
  const question = await screen.findByRole('region', { name: 'Claude Code asks to use Bash' })
  expect(question.textContent).toContain('Claude Code wants to run a command.')
  expect(within(question).queryByText('Tool: Bash')).toBeNull()
  fireEvent.click(within(question).getByText('Details'))
  expect(within(question).getByText('Tool: Bash')).toBeTruthy()
  expect(within(question).getByText('echo hello <b>x</b>').tagName).toBe('PRE')
  fireEvent.click(within(question).getByRole('button', { name: 'Deny' }))
  await waitFor(() => expect(screen.queryByRole('region', { name: 'Claude Code asks to use Bash' })).toBeNull())
  const answers = calls.filter((c) => c.method === 'POST' && c.path.endsWith('/cli-permissions/q1'))
  expect(answers.map((c) => c.body)).toEqual([{ allow: false }])
})

test('a question sits outside the scrolling notices, the sign-in notice waits behind it, and the message box says so', async () => {
  let waiting = false
  const { es } = await open(
    {
      'GET /api/workspaces/1/models': MODELS,
      'GET /api/workspaces/1/conversations/7/model': { body: { provider: 'cli-claude', model_id: 'default' } },
      'GET /api/me/cli-accounts': { body: accounts(account('claude', 'Claude Code', 'reconnect')) },
      'GET /api/workspaces/1/conversations/7/cli-permissions': () => ({
        body: {
          requests: waiting
            ? [
                {
                  id: 'q1',
                  turn: 'c7-t1',
                  cli: 'claude',
                  tool: 'Bash',
                  input: 'echo hello',
                  asked_at: '2026-11-19T15:10:00Z',
                },
              ]
            : [],
        },
      }),
      'POST /api/workspaces/1/conversations/7/cli-permissions/q1': () => {
        waiting = false
        return { status: 204 }
      },
    },
    running('Looking at the tests\n'),
  )
  await screen.findByRole('button', { name: /^Model:/ })
  expect(await screen.findByRole('region', { name: 'Reconnect Claude Code' })).toBeTruthy()
  waiting = true
  act(() => es.send(running('Looking at the tests\n? Claude Code asks to use Bash: echo hello\n')))
  const question = await screen.findByRole('region', { name: 'Claude Code asks to use Bash' })
  expect(question.closest('.ui-chat-notices')).toBeNull()
  expect(question.closest('.ui-chat-ask')).not.toBeNull()
  expect(screen.queryByRole('region', { name: 'Reconnect Claude Code' })).toBeNull()
  expect(screen.getByText('Answer the request above to go on')).toBeTruthy()
  expect(screen.queryByText(/^The agent is working\. Send now/)).toBeNull()
  expect(
    within(question).getByRole('button', { name: 'Allow this request' }).classList.contains('ui-button-primary'),
  ).toBe(true)
  expect(within(question).getByRole('button', { name: 'Deny' }).classList.contains('ui-button-primary')).toBe(false)
  fireEvent.click(within(question).getByRole('button', { name: 'Deny' }))
  await waitFor(() => expect(screen.queryByRole('region', { name: 'Claude Code asks to use Bash' })).toBeNull())
  expect(await screen.findByRole('region', { name: 'Reconnect Claude Code' })).toBeTruthy()
  expect(screen.queryByText('Answer the request above to go on')).toBeNull()
})

test('allowing everything in a conversation asks first, and only for that conversation', async () => {
  let perms = 'ask'
  const { calls } = await open(
    {
      'GET /api/workspaces/1/conversations/7': () => ({ body: { ...conversation, cli_permissions: perms } }),
      'PATCH /api/workspaces/1/conversations/7': (call) => {
        perms = (call.body as { cli_permissions: string }).cli_permissions
        return { body: { ...conversation, cli_permissions: perms } }
      },
      'GET /api/workspaces/1/models': MODELS,
      'GET /api/workspaces/1/conversations/7/model': { body: { provider: 'cli-codex', model_id: 'default' } },
      'GET /api/me/cli-accounts': { body: accounts(account('codex', 'Codex', 'connected')) },
      'GET /api/workspaces/1/conversations/7/cli-permissions': { body: { requests: [] } },
    },
    running(''),
  )
  const chip = await screen.findByRole('button', { name: /^Permissions:/ })
  const mode = () => chip.querySelector('.ui-menu-button-value')?.textContent
  const choose = async (name: string) => {
    fireEvent.click(chip)
    fireEvent.click(await screen.findByRole('menuitemradio', { name }))
  }
  expect(mode()).toBe('Asks first')

  const ask = () => screen.findByRole('alertdialog', { name: 'Let Codex act without asking?' })
  await choose('Let Codex act without asking in this conversation')
  const question = await ask()
  expect(question.textContent).toContain('without asking you first')
  expect(mode()).toBe('Asks first')
  fireEvent.click(within(question).getByRole('button', { name: 'Cancel' }))
  await waitFor(() => expect(screen.queryByRole('alertdialog')).toBeNull())
  expect(mode()).toBe('Asks first')
  expect(calls.filter((c) => c.method === 'PATCH')).toHaveLength(0)

  await choose('Let Codex act without asking in this conversation')
  fireEvent.click(within(await ask()).getByRole('button', { name: 'Allow everything' }))
  await waitFor(() => expect(mode()).toBe('Acts without asking'))
  expect(calls.filter((c) => c.method === 'PATCH').map((c) => c.body)).toEqual([{ cli_permissions: 'allow_all' }])

  await choose('Ask before acting')
  await waitFor(() => expect(mode()).toBe('Asks first'))
  expect(screen.queryByRole('alertdialog')).toBeNull()
  expect(calls.filter((c) => c.method === 'PATCH').map((c) => c.body)).toEqual([
    { cli_permissions: 'allow_all' },
    { cli_permissions: 'ask' },
  ])
})

test('Antigravity says it cannot ask, and allowing everything explains why it is needed', async () => {
  let perms = 'ask'
  const models = {
    body: {
      providers: [
        {
          provider: 'cli-antigravity',
          name: 'Antigravity',
          scope: 'cli',
          models: [{ id: 'gemini-4-hydrogen-medium', name: 'gemini-4-hydrogen-medium' }],
        },
      ],
    },
  }
  await open(
    {
      'GET /api/workspaces/1/conversations/7': () => ({ body: { ...conversation, cli_permissions: perms } }),
      'PATCH /api/workspaces/1/conversations/7': (call) => {
        perms = (call.body as { cli_permissions: string }).cli_permissions
        return { body: { ...conversation, cli_permissions: perms } }
      },
      'GET /api/workspaces/1/models': models,
      'GET /api/workspaces/1/conversations/7/model': {
        body: { provider: 'cli-antigravity', model_id: 'gemini-4-hydrogen-medium' },
      },
      'GET /api/me/cli-accounts': { body: accounts(account('antigravity', 'Antigravity', 'connected')) },
      'GET /api/workspaces/1/conversations/7/cli-permissions': { body: { requests: [] } },
    },
    running(''),
  )
  const chip = await screen.findByRole('button', { name: /^Permissions:/ })
  expect(
    await screen.findByText('Antigravity can’t ask before it acts. It runs here only after you allow everything.', {
      selector: '.ui-chat-model-note',
    }),
  ).toBeTruthy()
  fireEvent.click(chip)
  fireEvent.click(
    await screen.findByRole('menuitemradio', { name: 'Let Antigravity act without asking in this conversation' }),
  )
  const question = await screen.findByRole('alertdialog', { name: 'Let Antigravity act without asking?' })
  expect(question.textContent).toContain('including when it takes over from another agent or a routine runs it')
})

test('a CLI’s questions are read again once for each new question line, and not for other output', async () => {
  const { calls, es } = await open(
    {
      'GET /api/workspaces/1/models': MODELS,
      'GET /api/workspaces/1/conversations/7/model': { body: { provider: 'cli-claude', model_id: 'default' } },
      'GET /api/me/cli-accounts': { body: accounts(account('claude', 'Claude Code', 'connected')) },
      'GET /api/workspaces/1/conversations/7/cli-permissions': { body: { requests: [] } },
    },
    running('Looking at the tests\n'),
  )
  await screen.findByRole('button', { name: /^Model:/ })
  const reads = () => count(calls, 'GET', '/api/workspaces/1/conversations/7/cli-permissions')
  await waitFor(() => expect(reads()).toBeGreaterThan(0))
  await new Promise((done) => setTimeout(done, 50))
  const before = reads()
  act(() => es.send(running('Looking at the tests\n? Claude Code asks to use Bash: ls\n')))
  await waitFor(() => expect(reads()).toBe(before + 1))
  act(() => es.send(running('Looking at the tests\n? Claude Code asks to use Bash: ls\nStill looking\n')))
  act(() => es.send(running('Looking at the tests\n? Claude Code asks to use Bash: ls\nStill looking\n  ✓ Allowed\n')))
  await waitFor(() => expect(reads()).toBe(before + 2))
  await new Promise((done) => setTimeout(done, 50))
  expect(reads()).toBe(before + 2)
})

test('while a CLI works, its questions are read again now and then, even without a line saying so', async () => {
  vi.useFakeTimers({ shouldAdvanceTime: true })
  const { calls } = await open(
    {
      'GET /api/workspaces/1/models': MODELS,
      'GET /api/workspaces/1/conversations/7/model': { body: { provider: 'cli-claude', model_id: 'default' } },
      'GET /api/me/cli-accounts': { body: accounts(account('claude', 'Claude Code', 'connected')) },
      'GET /api/workspaces/1/conversations/7/cli-permissions': { body: { requests: [] } },
    },
    running('Working\n'),
  )
  await screen.findByRole('button', { name: /^Model:/ })
  const reads = () => count(calls, 'GET', '/api/workspaces/1/conversations/7/cli-permissions')
  await waitFor(() => expect(reads()).toBeGreaterThan(0))
  const before = reads()
  await act(() => vi.advanceTimersByTimeAsync(QUESTIONS_POLL_MS))
  expect(reads()).toBeGreaterThan(before)
})

test('a CLI’s request to take over the browser is shown as the built-in agent’s', () => {
  const help = { reason: 'login', message: 'Sign in to the shop, then press Done.' }
  const result = (details: unknown) =>
    transcript({
      entries: [
        ...cliEntries,
        {
          id: 3,
          kind: 'pi.toolResult',
          model: [
            {
              role: 'toolResult',
              toolCallId: 'call-1',
              toolName: 'cli_turn',
              content: [{ type: 'text', text: 'Waiting for you.' }],
              details,
            },
          ],
        },
        {
          id: 4,
          kind: 'pi.assistant',
          model: [{ role: 'assistant', content: [{ type: 'text', text: 'Waiting for you.' }] }],
        },
      ],
      docs: { 'pi.live': {} },
    })
  const t = result({ transcript: '▸ mcp__taskto__browser_help', help })
  expect(t.messages[1].tools).toEqual([
    {
      id: 'call-1',
      input: { cli: 'claude', model: 'default' },
      key: '2.0.0',
      name: 'cli_turn',
      cli: 'claude',
      output: '▸ mcp__taskto__browser_help',
      help,
    },
  ])
  expect(pendingHelp(t.messages)).toEqual(help)

  expect(pendingHelp(result({ help: { reason: 'login', message: '  ' } }).messages)).toBeNull()
  expect(pendingHelp(result({ help: 'sign in' }).messages)).toBeNull()

  const answered = result({ help }).messages
  answered.push({ key: '5.0', role: 'user', text: 'Done', tools: [] })
  expect(pendingHelp(answered)).toBeNull()
})

const done = (kept: string) => ({
  type: 'value',
  value: {
    entries: [
      ...cliEntries,
      {
        id: 3,
        kind: 'pi.toolResult',
        model: [
          {
            role: 'toolResult',
            toolCallId: 'call-1',
            toolName: 'cli_turn',
            content: [{ type: 'text', text: 'Done' }],
            details: { transcript: kept },
          },
        ],
      },
    ],
    docs: { 'pi.live': {} },
  },
})

const cliRoutes = {
  [PREFERENCES]: { body: chatPreferences({ agent_activity: 'while_working' }) },
  'GET /api/workspaces/1/models': MODELS,
  'GET /api/workspaces/1/conversations/7/model': { body: { provider: 'cli-claude', model_id: 'default' } },
  'GET /api/me/cli-accounts': { body: accounts(account('claude', 'Claude Code', 'connected')) },
}

const workFold = () => document.querySelector('.ui-chat-tool')

test('a CLI’s work is open while it works and folds once it is done', async () => {
  const { es } = await open(cliRoutes, running('Testing\n'))
  expect(isOpen(workFold())).toBe(true)
  act(() => es.send(done('Testing\nok')))
  await waitFor(() => expect(screen.getByText('Claude Code worked')).toBeTruthy())
  expect(isOpen(workFold())).toBe(false)
  fireEvent.click(screen.getByText('Claude Code worked'))
  expect((await screen.findByRole('region', { name: 'Steps: Claude Code worked' })).textContent).toContain('ok')
})

test.each([
  ['pointer', (el: HTMLElement) => fireEvent.pointerDown(el)],
  ['wheel', (el: HTMLElement) => fireEvent.wheel(el)],
  ['keyboard', (el: HTMLElement) => fireEvent.keyDown(el, { key: 'Tab' })],
])('work the person reads with the %s stays open when the CLI is done', async (_, touch) => {
  const { es } = await open(cliRoutes, running('Testing\n'))
  touch(screen.getByRole('region', { name: 'Steps: Claude Code is working' }))
  act(() => es.send(done('Testing\nok')))
  await waitFor(() => expect(screen.getByText('Claude Code worked')).toBeTruthy())
  expect(isOpen(workFold())).toBe(true)
})

test('work the person closed stays closed while the CLI goes on', async () => {
  const { es } = await open(cliRoutes, running('Testing\n'))
  fireEvent.click(screen.getByText('Claude Code is working'))
  await waitFor(() => expect(screen.queryByRole('region', { name: /^Steps:/ })).toBeNull())
  act(() => es.send(running('Testing\nmore\n')))
  expect(isOpen(workFold())).toBe(false)
})

test('the answer on its way shows on its own button', async () => {
  await open(
    {
      ...cliRoutes,
      'GET /api/workspaces/1/conversations/7/cli-permissions': {
        body: { requests: [{ id: 'q1', turn: 't1', cli: 'claude', tool: 'Bash', asked_at: '2026-11-19T15:10:00Z' }] },
      },
      'POST /api/workspaces/1/conversations/7/cli-permissions/q1': () => new Promise(() => {}),
    },
    running(''),
  )
  const question = await screen.findByRole('region', { name: 'Claude Code asks to use Bash' })
  fireEvent.click(within(question).getByRole('button', { name: 'Deny' }))
  await waitFor(() =>
    expect(within(question).getByRole('button', { name: /^Deny/ }).getAttribute('aria-busy')).toBe('true'),
  )
  const allow = within(question).getByRole('button', { name: 'Allow this request' }) as HTMLButtonElement
  expect(allow.getAttribute('aria-busy')).toBeNull()
  expect(allow.disabled).toBe(true)
})

test('voice mode sits in the composer, and a pending question stays above it, outside the notices', async () => {
  await open(
    {
      ...cliRoutes,
      'GET /api/workspaces/1/dictation': {
        body: { engine: 'local', settings: { api: { base_url: '' } }, max_seconds: 120 },
      },
      'GET /api/workspaces/1/conversations/7/cli-permissions': {
        body: { requests: [{ id: 'q1', turn: 't1', cli: 'claude', tool: 'Bash', asked_at: '2026-11-19T15:10:00Z' }] },
      },
    },
    running(''),
  )
  const question = await screen.findByRole('region', { name: 'Claude Code asks to use Bash' })
  fireEvent.click(screen.getByRole('button', { name: 'Talk to the agent' }))
  const panel = await screen.findByRole('region', { name: 'Talk to the agent' })
  expect(panel.closest('.ui-chat-notices')).toBeNull()
  expect(panel.closest('.ui-chat-composer')).not.toBeNull()
  expect(panel.contains(question)).toBe(false)
  expect(question.closest('.ui-chat-notices')).toBeNull()
  expect(question.closest('.ui-chat-ask')).not.toBeNull()
  expect(within(panel).getByText(/Voice input is paused/)).toBeTruthy()
  expect(
    panel.compareDocumentPosition(screen.getByLabelText('Message')) & Node.DOCUMENT_POSITION_FOLLOWING,
  ).toBeTruthy()
})

test('a // note after an agent chip never steers or switches the running CLI', async () => {
  const { calls } = await open(
    {
      ...cliRoutes,
      'POST /api/workspaces/1/conversations/7/notes': { status: 202, body: { submission_id: 8 } },
    },
    running('working'),
  )
  const box = screen.getByLabelText('Message') as HTMLTextAreaElement
  fireEvent.change(box, { target: { value: '@[Codex](agent:cli-codex/default) //private' } })
  expect(box.value).toBe('//private')
  expect(screen.queryByRole('button', { name: 'Send' })).toBeNull()
  fireEvent.keyDown(box, { key: 'Enter' })
  await waitFor(() => expect(box.value).toBe(''))
  const writes = calls.filter(isNonPresenceWrite)
  expect(writes.map((call) => call.path)).toEqual(['/api/workspaces/1/conversations/7/notes'])
  expect(writes[0].body).toEqual({ content: 'private', request_id: expect.any(String) })
})

test('the open picker refreshes own windows, clears failed reads and stops on close', async () => {
  vi.useFakeTimers()
  const now = Date.parse('2026-12-01T15:00:00Z')
  vi.setSystemTime(now)
  const observed_at = new Date(now - 1000).toISOString()
  const resets_at = new Date(now + 60000).toISOString()
  let fail = false
  const calls = fakeFetch({
    'GET /api/me/cli-switching': () =>
      fail
        ? { status: 503 }
        : {
            body: {
              available: [
                {
                  kind: 'own',
                  cli: 'claude',
                  id: 'claude',
                  connected: true,
                  label: 'Work',
                  limits: [
                    { window: 'five_hour', used_percent: 42, resets_at, observed_at },
                    { window: 'seven_day', used_percent: 99.9, observed_at },
                    { window: 'plan', status: 'rejected', observed_at: new Date(now - 3600000).toISOString() },
                    { window: 'seven_day_opus', used_percent: 50, resets_at: observed_at },
                  ],
                },
              ],
            },
          },
  })
  render(
    <ModelPicker
      workspace={1}
      url="/model"
      providers={MODELS.body.providers
        .slice(0, 2)
        .map(({ provider, name, scope, models }) => ({ provider, name, scope, models }))}
      disabled={false}
      claim={() => () => {}}
    />,
  )
  expect(calls).toHaveLength(0)
  fireEvent.click(screen.getByRole('button'))
  await act(() => vi.advanceTimersByTimeAsync(0))
  expect(screen.getByText('Claude Code (Work)')).toBeTruthy()
  expect(screen.getByLabelText('5-hour limit used').getAttribute('value')).toBe('42')
  expect(screen.getByText('99.9% used')).toBeTruthy()
  expect(screen.getByText('Reset time unknown')).toBeTruthy()
  expect(screen.getByText(`Resets ${format().dateTime(resets_at)}`)).toBeTruthy()
  expect(screen.queryByText('Limit reached')).toBeNull()
  expect(screen.queryByText('Weekly limit (Opus)')).toBeNull()
  fail = true
  await act(() => vi.advanceTimersByTimeAsync(30000))
  expect(screen.queryByText('Claude Code (Work)')).toBeNull()
  expect(calls).toHaveLength(2)
  fireEvent.keyDown(screen.getByRole('menu'), { key: 'Escape' })
  await act(() => vi.advanceTimersByTimeAsync(60000))
  expect(calls).toHaveLength(2)
})
