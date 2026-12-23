// @vitest-environment jsdom

import { cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { afterEach, expect, test, vi } from 'vitest'
import type { CliAccount, CliAccounts, CliLogin, CliLoginReason, ComputerNode, SharedCliAccounts } from '../api'
import { ReconnectBanner } from '../conversations/ReconnectBanner'
import { setPreferences } from '../i18n'
import { resetSession } from '../session'
import { type Call, fakeFetch } from '../test/fakes'
import { CliAccountsTab } from './CliAccountsTab'
import { signInCommand } from './CliSignInFailed'

afterEach(async () => {
  cleanup()
  vi.unstubAllGlobals()
  resetSession()
  window.localStorage.clear()
  await setPreferences({ user: 'en' })
})

const account = (cli: CliAccount['cli'], name: string, extra: Partial<CliAccount> = {}): CliAccount => ({
  id: cli,
  cli,
  slot: 1,
  label: '',
  name,
  available: true,
  state: 'disconnected',
  auth_method: '',
  limits: [],
  limits_at: null,
  login: null,
  node_id: null,
  node_name: '',
  node_online: false,
  ...extra,
})

const failed = (extra: Partial<CliLogin> = {}): CliLogin => ({
  cli: 'claude',
  state: 'failed',
  url_trusted: false,
  needs_code: false,
  started_at: '2026-12-04T10:00:00Z',
  ...extra,
})

const onLaptop = (extra: Partial<CliAccount> = {}) =>
  account('claude', 'Claude Code', {
    state: 'reconnect',
    node_id: 7,
    node_name: 'Studio laptop',
    node_online: true,
    login: failed({ reason: 'link_not_recognised' }),
    ...extra,
  })

const laptop = (extra: Partial<ComputerNode> = {}): ComputerNode => ({
  id: 7,
  name: 'Studio laptop',
  os: 'linux',
  version: '1.2.3',
  address: '192.0.2.9',
  phrase: 'amber moon pine',
  install: 'user',
  created_at: '2026-12-03T10:00:00.000Z',
  confirmed: true,
  workspaces: [1],
  behind: false,
  online: true,
  last_seen_at: null,
  last_address: null,
  doctor: null,
  ...extra,
})

const listIn = (mode: string, ...accounts: CliAccount[]): { body: CliAccounts } => ({
  body: { enabled: true, mode, accounts },
})

const list = (...accounts: CliAccount[]) => listIn('container', ...accounts)

const sharing = (extra: Partial<SharedCliAccounts> = {}): { body: SharedCliAccounts } => ({
  body: {
    enabled: true,
    mode: 'own_else_shared',
    default_mode: 'own_else_shared',
    accounts: [
      {
        id: 3,
        cli: 'codex',
        name: 'Codex',
        label: 'Team',
        base_url: '',
        model: '',
        api_key: 'set',
        limits: [],
        limits_at: null,
        created_at: '2026-12-01T10:00:00Z',
      },
    ],
    ...extra,
  },
})

const fake = (routes: Parameters<typeof fakeFetch>[0], node: ComputerNode = laptop()) =>
  fakeFetch({
    'GET /api/me/cli-switching': { body: { enabled: false, queue: [], available: [] } },
    'GET /api/me/nodes': { body: { nodes: [node] } },
    ...routes,
  })

const checks = (calls: Call[], id = 'claude') =>
  calls.filter((c) => c.method === 'POST' && c.path === `/api/me/cli-accounts/${id}/check`).map((c) => c.body)

const card = (name: string) => screen.findByRole('region', { name })

const COMMAND = 'Command to sign in on the computer'

test.each<[CliLoginReason, string, string]>([
  ['not_started', 'The coding agent couldn’t start its sign-in.', 'O agente de programação não conseguiu começar'],
  ['link_not_recognised', 'The coding agent gave no sign-in link or code', 'não mostrou um link ou código'],
  ['cli_refused', 'The coding agent ended the sign-in without accepting it.', 'encerrou a tentativa de entrar'],
  ['expired', 'The sign-in expired.', 'A tentativa de entrar expirou.'],
  ['not_signed_in', 'the coding agent says it isn’t signed in', 'diz que a conta não está conectada'],
  ['status_unreadable', 'couldn’t read whether the coding agent is signed in', 'não conseguiu ler se a conta'],
])('the reason %s is told in the person’s language, never the message', async (reason, english, portuguese) => {
  fake({ 'GET /api/me/cli-accounts': list(onLaptop({ login: failed({ reason, message: 'raw words' }) })) })
  render(<CliAccountsTab user={1} computers />)
  expect((await screen.findByRole('alert')).textContent).toContain(english)
  expect(screen.queryByText(/raw words/)).toBeNull()
  await setPreferences({ user: 'pt-BR' })
  await waitFor(() => expect(screen.getByRole('alert').textContent).toContain(portuguese))
})

test.each([undefined, 'something_new' as CliLoginReason])(
  'the reason %s falls back to a plain failure',
  async (reason) => {
    fake({ 'GET /api/me/cli-accounts': list(onLaptop({ login: failed({ reason, message: 'raw words' }) })) })
    render(<CliAccountsTab user={1} computers />)
    expect((await screen.findByRole('alert')).textContent).toBe('The sign-in failed.')
  },
)

test('the command names the agent, and the account only when it is not the first', () => {
  const node = { os: 'linux', install: 'protected' }
  expect(signInCommand('claude', node)).toBe('/usr/local/libexec/taskto/taskto node login claude')
  expect(signInCommand('codex-3', node)).toBe('/usr/local/libexec/taskto/taskto node login codex --account 3')
})

test.each([
  ['linux', '~/.local/share/taskto/node/bin/taskto node login claude'],
  ['darwin', '~/"Library/Application Support/taskto/node/bin/taskto" node login claude'],
  ['windows', null],
])('on %s the command offered is %s', async (os, offered) => {
  const calls = fake({ 'GET /api/me/cli-accounts': list(onLaptop()) }, laptop({ os }))
  render(<CliAccountsTab user={1} computers />)
  const claude = await card('Claude Code')
  expect(await within(claude).findByRole('button', { name: 'Check again Claude Code' })).toBeTruthy()
  await waitFor(() => expect(calls.filter((c) => c.path === '/api/me/nodes').length).toBe(2))
  if (offered) {
    const field = (await within(claude).findByLabelText(COMMAND)) as HTMLInputElement
    expect(field.value).toBe(offered)
  } else {
    await new Promise((r) => setTimeout(r, 20))
    expect(within(claude).queryByLabelText(COMMAND)).toBeNull()
  }
})

test('Check again names the computer, says so when nobody signed in, and connects when somebody did', async () => {
  let state: CliAccount['state'] = 'disconnected'
  const calls = fake({
    'GET /api/me/cli-accounts': () => list(onLaptop({ state, login: state === 'connected' ? null : failed() })),
    'POST /api/me/cli-accounts/claude/check': () => ({ body: onLaptop({ state, login: null }) }),
  })
  render(<CliAccountsTab user={1} computers />)
  const again = await screen.findByRole('button', { name: 'Check again Claude Code' })
  fireEvent.click(again)
  expect(await screen.findByText('Claude Code still isn’t signed in on Studio laptop.')).toBeTruthy()
  expect(checks(calls)).toEqual([{ node_id: 7 }])

  state = 'connected'
  fireEvent.click(screen.getByRole('button', { name: 'Check again Claude Code' }))
  expect(await screen.findByText('Claude Code is signed in.')).toBeTruthy()
  expect(await screen.findByText('Connected')).toBeTruthy()
  expect(screen.queryByText(/still isn’t signed in/)).toBeNull()
})

test('a check refused by an offline computer says so and keeps the way back', async () => {
  fake({
    'GET /api/me/cli-accounts': list(onLaptop()),
    'POST /api/me/cli-accounts/claude/check': { status: 503, body: { error: 'x', code: 'cli_node_offline' } },
  })
  render(<CliAccountsTab user={1} computers />)
  fireEvent.click(await screen.findByRole('button', { name: 'Check again Claude Code' }))
  expect(await screen.findByText('Your computer is offline: open it and try again.')).toBeTruthy()
  expect(screen.queryByText(/still isn’t signed in/)).toBeNull()
  expect(screen.getByRole('button', { name: 'Try again' })).toBeTruthy()
})

test('a sign-in on the server offers no command and no check on a computer', async () => {
  fake({ 'GET /api/me/cli-accounts': list(account('claude', 'Claude Code', { login: failed() })) })
  render(<CliAccountsTab user={1} computers />)
  expect(await screen.findByRole('button', { name: 'Try again' })).toBeTruthy()
  expect(screen.queryByLabelText(COMMAND)).toBeNull()
  expect(screen.queryByRole('button', { name: 'Check again Claude Code' })).toBeNull()
})

test.each([
  ['claude', 'taskto cli-login claude'],
  ['claude-2', 'taskto cli-login claude --account 2'],
])('in local mode a failed sign-in of %s offers the command and Check again', async (id, command) => {
  let state: CliAccount['state'] = 'disconnected'
  const mine = () => account('claude', 'Claude Code', { id, state, login: state === 'connected' ? null : failed() })
  const calls = fake({
    'GET /api/me/cli-accounts': () => listIn('local', mine()),
    [`POST /api/me/cli-accounts/${id}/check`]: () => ({ body: mine() }),
  })
  render(<CliAccountsTab user={1} computers />)
  expect(((await screen.findByLabelText(COMMAND)) as HTMLInputElement).value).toBe(command)
  expect(screen.queryByRole('button', { name: 'Sign in in a terminal' })).toBeNull()
  const again = screen.getByRole('button', { name: /^Check again/ })
  fireEvent.click(again)
  expect(await screen.findByText('Claude Code still isn’t signed in on the server’s computer.')).toBeTruthy()
  expect(checks(calls, id)).toEqual([{ node_id: null }])
  state = 'connected'
  fireEvent.click(screen.getByRole('button', { name: /^Check again/ }))
  expect(await screen.findByText('Claude Code is signed in.')).toBeTruthy()
})

test('an account that is connected shows nothing of a sign-in that failed before', async () => {
  fake({ 'GET /api/me/cli-accounts': list(onLaptop({ state: 'connected' })) })
  render(<CliAccountsTab user={1} computers />)
  expect(await screen.findByText('Connected')).toBeTruthy()
  expect(screen.queryByRole('button', { name: 'Try again' })).toBeNull()
})

const others = [
  account('codex', 'Codex', { state: 'connected', label: 'Work' }),
  account('grok', 'Grok Build', { state: 'reconnect' }),
  account('codex', 'Codex', {
    id: 'codex-2',
    slot: 2,
    state: 'connected',
    node_id: 8,
    node_name: 'Old desktop',
    node_online: false,
  }),
]

test.each([
  ['own_else_shared', ['Codex (Work)', 'Codex (Team), shared by the workspace']],
  ['own', ['Codex (Work)']],
  ['shared', ['Codex (Team), shared by the workspace']],
] as const)('in mode %s the banner names only accounts that work and are allowed', async (mode, names) => {
  const calls = fake({
    'GET /api/me/cli-accounts': list(onLaptop(), ...others),
    'GET /api/workspaces/1/cli-accounts': sharing({ mode }),
    'POST /api/me/cli-accounts/claude/login': { body: failed({ reason: 'cli_refused' }) },
  })
  render(<ReconnectBanner workspace={1} account={onLaptop({ login: null })} onConnected={() => {}} />)
  fireEvent.click(await screen.findByRole('button', { name: /Claude Code/ }))
  const items = await screen.findAllByRole('listitem')
  expect(items.map((i) => i.textContent)).toEqual(names)
  expect(calls.filter((c) => c.method !== 'GET').map((c) => `${c.method} ${c.path}`)).toEqual([
    'POST /api/me/cli-accounts/claude/login',
  ])
})

test('a start refused because the computer is offline still names the other accounts', async () => {
  fake({
    'GET /api/me/cli-accounts': list(onLaptop({ login: null }), ...others),
    'POST /api/me/cli-accounts/claude/login': { status: 503, body: { error: 'x', code: 'cli_node_offline' } },
  })
  render(<CliAccountsTab user={1} computers />)
  const claude = await card('Claude Code')
  fireEvent.click(within(claude).getByRole('button', { name: 'Reconnect Claude Code' }))
  expect(await within(claude).findByText('Your computer is offline: open it and try again.')).toBeTruthy()
  expect((await within(claude).findAllByRole('listitem')).map((i) => i.textContent)).toEqual(['Codex (Work)'])
})
