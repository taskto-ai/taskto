// @vitest-environment jsdom

import { readFileSync } from 'node:fs'
import { resolve } from 'node:path'
import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { afterEach, expect, test, vi } from 'vitest'
import type { CliAccount, CliAccounts, CliLogin, ComputerNode, Me, Workspace } from '../api'
import { rememberLogin } from '../offline/pendingSignOut'
import { beginSession, resetSession } from '../session'
import { type Call, fakeFetch } from '../test/fakes'
import { CliAccountsTab } from './CliAccountsTab'
import { SettingsPage } from './SettingsPage'

afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
  resetSession()
  window.localStorage.clear()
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

const onLaptop = (online: boolean, extra: Partial<CliAccount> = {}) =>
  account('claude', 'Claude Code', {
    state: 'connected',
    auth_method: 'claude.ai',
    node_id: 7,
    node_name: 'Studio laptop',
    node_online: online,
    ...extra,
  })

const computer = (extra: Partial<ComputerNode> = {}): ComputerNode => ({
  id: 7,
  name: 'Studio laptop',
  os: 'linux',
  version: '1.2.3',
  address: '192.0.2.9',
  phrase: 'amber moon pine',
  install: 'protected',
  created_at: '2026-12-03T10:00:00.000Z',
  confirmed: true,
  workspaces: [1],
  behind: false,
  online: false,
  last_seen_at: null,
  last_address: null,
  doctor: null,
  ...extra,
})

const list = (...accounts: CliAccount[]): { body: CliAccounts } => ({
  body: { enabled: true, mode: 'local', accounts },
})

const login = (extra: Partial<CliLogin> = {}): CliLogin => ({
  cli: 'claude',
  state: 'waiting',
  url: 'https://claude.ai/oauth/authorize?x=1',
  url_trusted: true,
  needs_code: true,
  started_at: '2026-12-04T10:00:00Z',
  ...extra,
})

const fake = (routes: Parameters<typeof fakeFetch>[0], nodes: ComputerNode[] = [computer()]) =>
  fakeFetch({
    'GET /api/me/cli-switching': { body: { enabled: false, queue: [], available: [] } },
    'GET /api/me/nodes': { body: { nodes } },
    ...routes,
  })

const open = () => render(<CliAccountsTab user={1} computers />)

const sent = (calls: Call[], method: string, path: string) =>
  calls.filter((c) => c.method === method && c.path === path).map((c) => c.body ?? null)

const card = (name: string) => screen.findByRole('region', { name })

const picker = (region: HTMLElement, name: string) =>
  within(region).getByLabelText(`Runs on ${name}`) as HTMLSelectElement

test('a server without paired computers shows no place and asks for no computers', async () => {
  const calls = fake({ 'GET /api/me/cli-accounts': list(account('claude', 'Claude Code')) })
  render(<CliAccountsTab user={1} />)
  const claude = await card('Claude Code')
  expect(within(claude).queryByText('Runs on')).toBeNull()
  expect(within(claude).queryByText(/Studio laptop/)).toBeNull()
  expect(sent(calls, 'GET', '/api/me/nodes')).toEqual([])
})

test('Antigravity runs only on the server: it offers no computer to move to and no second account', async () => {
  fake({ 'GET /api/me/cli-accounts': list(account('antigravity', 'Antigravity', { state: 'connected' })) })
  open()
  const agy = await card('Antigravity')
  expect(within(agy).queryByLabelText('Runs on Antigravity')).toBeNull()
  expect(screen.queryByRole('button', { name: 'Add another account Antigravity' })).toBeNull()
})

test('the settings page passes the server’s computers switch and the signed-in user to the tab', async () => {
  const home: Workspace = { id: 1, name: 'Home', role: 'member' }
  const me: Me = {
    user: { id: 4, email: 'owner@example.com', name: 'Owner' },
    workspaces: [home],
    can_create_workspace: false,
    has_password: true,
    password_login: true,
    is_operator: false,
    computers: true,
  }
  const calls = fake({
    'GET /api/me/cli-accounts': list(account('claude', 'Claude Code', { state: 'connected' })),
    'GET /api/workspaces/1/cli-accounts': { body: { mode: 'own_else_shared', default_mode: 'own', accounts: [] } },
  })
  render(<SettingsPage me={me} workspace={home} tab="cli-accounts" />)
  const claude = await card('Claude Code')
  expect(picker(claude, 'Claude Code').value).toBe('server')
  expect(calls.find((c) => c.path === '/api/me/nodes')?.headers['x-taskto-expected-user']).toBe('4')
})

test('a server that does not serve the computers routes shows the settings page tab with no place and asks for none', async () => {
  const home: Workspace = { id: 1, name: 'Home', role: 'member' }
  const me: Me = {
    user: { id: 4, email: 'owner@example.com', name: 'Owner' },
    workspaces: [home],
    can_create_workspace: false,
    has_password: true,
    password_login: true,
    is_operator: false,
    computers: false,
  }
  const calls = fake({
    'GET /api/me/cli-accounts': list(account('claude', 'Claude Code', { state: 'connected' })),
    'GET /api/workspaces/1/cli-accounts': { body: { mode: 'own_else_shared', default_mode: 'own', accounts: [] } },
  })
  render(<SettingsPage me={me} workspace={home} tab="cli-accounts" />)
  const claude = await card('Claude Code')
  expect(within(claude).queryByText('Runs on')).toBeNull()
  expect(sent(calls, 'GET', '/api/me/nodes')).toEqual([])
})

test('an account on this server offers this server and each paired computer that serves a workspace', async () => {
  fake({ 'GET /api/me/cli-accounts': list(account('claude', 'Claude Code', { state: 'connected' })) }, [
    computer(),
    computer({ id: 8, name: 'Waiting laptop', confirmed: false }),
    computer({ id: 9, name: 'Idle desktop', workspaces: [] }),
  ])
  open()
  const claude = await card('Claude Code')
  await waitFor(() => expect(picker(claude, 'Claude Code').options.length).toBe(2))
  const select = picker(claude, 'Claude Code')
  expect([...select.options].map((o) => o.textContent)).toEqual(['This server', 'Studio laptop'])
  expect(select.value).toBe('server')
  expect(within(claude).queryByText(/is online|is offline/)).toBeNull()
})

test('with no computer to choose, a server account shows no place', async () => {
  fake({ 'GET /api/me/cli-accounts': list(account('claude', 'Claude Code', { state: 'connected' })) }, [])
  open()
  const claude = await card('Claude Code')
  await waitFor(() => expect(within(claude).getByText('Check')).toBeTruthy())
  expect(within(claude).queryByText('Runs on')).toBeNull()
})

test('an account on an online computer says so, signs in there and keeps its terms next to it', async () => {
  fake({ 'GET /api/me/cli-accounts': list(onLaptop(true)) })
  open()
  const claude = await card('Claude Code')
  expect(await within(claude).findByText('Studio laptop is online')).toBeTruthy()
  expect(picker(claude, 'Claude Code').value).toBe('7')
  expect(within(claude).getByText(/where your sign-in stays/)).toBeTruthy()
  expect(within(claude).getByRole('button', { name: 'Check Claude Code' })).toBeTruthy()
  expect(within(claude).queryByText(/Not installed/)).toBeNull()
})

test('a computer that is offline is shown as offline: no check or sign-in, but moving or disconnecting still work', async () => {
  const calls = fake({
    'GET /api/me/cli-accounts': list(onLaptop(false, { available: true, state: 'reconnect' })),
    'DELETE /api/me/cli-accounts/claude': { status: 204 },
  })
  open()
  const claude = await card('Claude Code')
  expect(await within(claude).findByText('Studio laptop is offline')).toBeTruthy()
  expect(within(claude).getByText(/Turn it on and let it connect/)).toBeTruthy()
  expect(within(claude).queryByRole('button', { name: 'Check Claude Code' })).toBeNull()
  expect(within(claude).queryByRole('button', { name: 'Reconnect Claude Code' })).toBeNull()
  expect(within(claude).queryByText(/Claude Code is not installed on this server/)).toBeNull()
  expect(picker(claude, 'Claude Code').disabled).toBe(false)
  fireEvent.click(within(claude).getByRole('button', { name: 'Check again Claude Code' }))
  await waitFor(() => expect(sent(calls, 'GET', '/api/me/cli-accounts')).toHaveLength(2))
  fireEvent.click(within(claude).getByRole('button', { name: 'Disconnect Claude Code' }))
  expect(await screen.findByText(/The sign-in remains on Studio laptop/)).toBeTruthy()
  fireEvent.click(screen.getByRole('button', { name: 'Yes, disconnect' }))
  await waitFor(() => expect(sent(calls, 'DELETE', '/api/me/cli-accounts/claude')).toHaveLength(1))
})

test('a computer that is online but lacks the CLI says so', async () => {
  fake({ 'GET /api/me/cli-accounts': list(onLaptop(true, { available: false })) })
  open()
  const claude = await card('Claude Code')
  expect(await within(claude).findByText('This coding agent is not installed on Studio laptop.')).toBeTruthy()
  expect(within(claude).queryByRole('button', { name: 'Check Claude Code' })).toBeNull()
})

test('a computer that was removed is not shown as this server, and offers no sign-in', async () => {
  fake({ 'GET /api/me/cli-accounts': list(onLaptop(false, { node_name: '', available: false })) })
  open()
  const claude = await card('Claude Code')
  expect(await within(claude).findByText(/isn’t paired any more/)).toBeTruthy()
  const select = picker(claude, 'Claude Code')
  expect(select.value).toBe('gone')
  expect(
    (within(claude).getByRole('option', { name: 'A computer that is no longer paired' }) as HTMLOptionElement).disabled,
  ).toBe(true)
  expect(within(claude).queryByRole('button', { name: 'Check Claude Code' })).toBeNull()
  expect(within(claude).queryByRole('button', { name: /^Re?connect/ })).toBeNull()
})

test('moving an account asks first, then patches the computer and reloads; cancelling changes nothing', async () => {
  let moved = false
  const calls = fake({
    'GET /api/me/cli-accounts': () =>
      list(
        moved
          ? onLaptop(true, { state: 'reconnect', auth_method: '' })
          : account('claude', 'Claude Code', { state: 'connected' }),
      ),
    'PATCH /api/me/cli-accounts/claude': () => {
      moved = true
      return { body: onLaptop(true, { state: 'reconnect' }) }
    },
  })
  open()
  const claude = await card('Claude Code')
  await waitFor(() => expect(picker(claude, 'Claude Code').options.length).toBe(2))
  fireEvent.change(picker(claude, 'Claude Code'), { target: { value: '7' } })
  expect(await screen.findByText('Run Claude Code on Studio laptop?')).toBeTruthy()
  expect(screen.getByText(/you will need to sign in again there/)).toBeTruthy()
  fireEvent.click(screen.getByRole('button', { name: 'Cancel' }))
  await waitFor(() => expect(screen.queryByText('Run Claude Code on Studio laptop?')).toBeNull())
  expect(sent(calls, 'PATCH', '/api/me/cli-accounts/claude')).toEqual([])
  expect(picker(claude, 'Claude Code').value).toBe('server')

  fireEvent.change(picker(claude, 'Claude Code'), { target: { value: '7' } })
  fireEvent.click(await screen.findByRole('button', { name: 'Yes, move it' }))
  await waitFor(() => expect(sent(calls, 'PATCH', '/api/me/cli-accounts/claude')).toEqual([{ node_id: 7 }]))
  await waitFor(() => expect(picker(claude, 'Claude Code').value).toBe('7'))
  expect(within(claude).getByText('Needs you to sign in again')).toBeTruthy()
  expect(within(claude).getByRole('button', { name: 'Reconnect Claude Code' })).toBeTruthy()
})

test('moving back to this server sends null', async () => {
  const calls = fake({
    'GET /api/me/cli-accounts': list(onLaptop(true)),
    'PATCH /api/me/cli-accounts/claude': { body: account('claude', 'Claude Code') },
  })
  open()
  const claude = await card('Claude Code')
  fireEvent.change(picker(claude, 'Claude Code'), { target: { value: 'server' } })
  expect(await screen.findByText('Run Claude Code on This server?')).toBeTruthy()
  fireEvent.click(screen.getByRole('button', { name: 'Yes, move it' }))
  await waitFor(() => expect(sent(calls, 'PATCH', '/api/me/cli-accounts/claude')).toEqual([{ node_id: null }]))
})

test.each([
  ['cli_node_offline', 503, undefined, 'Your computer is offline: open it and try again.'],
  ['cli_not_on_computer', 503, { cli: 'Claude Code' }, 'Claude Code is not installed on your computer.'],
  ['cli_account_elsewhere', 409, undefined, 'This account runs somewhere else: move it first, then sign in.'],
  ['cli_account_not_connected', 404, undefined, 'This account isn’t connected: connect it first.'],
  [
    'not_found',
    404,
    undefined,
    'That isn’t there any more: it may have been removed, or you may not have access to it. Go back and choose again.',
  ],
])('a move refused with %s shows its translated message and the place stays', async (code, status, params, text) => {
  fake({
    'GET /api/me/cli-accounts': list(account('claude', 'Claude Code', { state: 'connected' })),
    'PATCH /api/me/cli-accounts/claude': { status, body: { error: 'x', code, params } },
  })
  open()
  const claude = await card('Claude Code')
  await waitFor(() => expect(picker(claude, 'Claude Code').options.length).toBe(2))
  fireEvent.change(picker(claude, 'Claude Code'), { target: { value: '7' } })
  fireEvent.click(await screen.findByRole('button', { name: 'Yes, move it' }))
  expect(await within(claude).findByText(text)).toBeTruthy()
  expect(picker(claude, 'Claude Code').value).toBe('server')
})

test('a computer is chosen before the first sign-in, which names it and shows its link and code', async () => {
  const calls = fake({
    'GET /api/me/cli-accounts': list(account('claude', 'Claude Code')),
    'POST /api/me/cli-accounts/claude/login': { body: login() },
  })
  open()
  const claude = await card('Claude Code')
  await waitFor(() => expect(picker(claude, 'Claude Code').options.length).toBe(2))
  fireEvent.change(picker(claude, 'Claude Code'), { target: { value: '7' } })
  expect(within(claude).getByText(/where your sign-in stays/)).toBeTruthy()
  fireEvent.click(within(claude).getByRole('button', { name: 'Connect Claude Code' }))
  const link = await within(claude).findByRole('link', { name: 'https://claude.ai/oauth/authorize?x=1' })
  expect(link.getAttribute('rel')).toBe('noopener noreferrer')
  expect(
    within(claude).getByText('The sign-in runs on Studio laptop. Keep it on and connected until you finish.'),
  ).toBeTruthy()
  expect(within(claude).getByLabelText('Paste the code the sign-in page shows')).toBeTruthy()
  expect(sent(calls, 'POST', '/api/me/cli-accounts/claude/login')).toEqual([{ node_id: 7 }])
})

test('the first sign-in on this server names no computer and sends this server', async () => {
  const calls = fake({
    'GET /api/me/cli-accounts': list(account('claude', 'Claude Code')),
    'POST /api/me/cli-accounts/claude/login': { body: login({ needs_code: false }) },
  })
  open()
  const claude = await card('Claude Code')
  await waitFor(() => expect(picker(claude, 'Claude Code').options.length).toBe(2))
  fireEvent.click(within(claude).getByRole('button', { name: 'Connect Claude Code' }))
  await within(claude).findByRole('link', { name: 'https://claude.ai/oauth/authorize?x=1' })
  expect(within(claude).queryByText(/The sign-in runs on/)).toBeNull()
  expect(sent(calls, 'POST', '/api/me/cli-accounts/claude/login')).toEqual([{ node_id: null }])
})

test('a CLI missing on this server can still be signed in on a computer', async () => {
  const calls = fake({
    'GET /api/me/cli-accounts': list(account('claude', 'Claude Code', { available: false })),
    'POST /api/me/cli-accounts/claude/login': { body: login() },
  })
  open()
  const claude = await card('Claude Code')
  await waitFor(() => expect(picker(claude, 'Claude Code').options.length).toBe(2))
  expect(within(claude).getByText(/Claude Code is not installed on this server/)).toBeTruthy()
  expect(within(claude).queryByRole('button', { name: 'Connect Claude Code' })).toBeNull()
  fireEvent.change(picker(claude, 'Claude Code'), { target: { value: '7' } })
  expect(within(claude).queryByText(/Claude Code is not installed on this server/)).toBeNull()
  fireEvent.click(within(claude).getByRole('button', { name: 'Connect Claude Code' }))
  await within(claude).findByRole('link', { name: 'https://claude.ai/oauth/authorize?x=1' })
  expect(sent(calls, 'POST', '/api/me/cli-accounts/claude/login')).toEqual([{ node_id: 7 }])
})

test.each([
  ['cli_node_offline', 503, undefined, 'Your computer is offline: open it and try again.'],
  ['cli_not_on_computer', 503, { cli: 'Claude Code' }, 'Claude Code is not installed on your computer.'],
  ['cli_account_elsewhere', 409, undefined, 'This account runs somewhere else: move it first, then sign in.'],
  [
    'not_found',
    404,
    undefined,
    'That isn’t there any more: it may have been removed, or you may not have access to it. Go back and choose again.',
  ],
])(
  'a sign-in on a computer refused with %s shows its translated message and no sign-in panel',
  async (code, status, params, text) => {
    fake({
      'GET /api/me/cli-accounts': list(account('claude', 'Claude Code')),
      'POST /api/me/cli-accounts/claude/login': { status, body: { error: 'x', code, params } },
    })
    open()
    const claude = await card('Claude Code')
    await waitFor(() => expect(picker(claude, 'Claude Code').options.length).toBe(2))
    fireEvent.change(picker(claude, 'Claude Code'), { target: { value: '7' } })
    fireEvent.click(within(claude).getByRole('button', { name: 'Connect Claude Code' }))
    expect(await within(claude).findByText(text)).toBeTruthy()
    expect(within(claude).queryByLabelText('Signing in to Claude Code')).toBeNull()
    expect(within(claude).getByRole('button', { name: 'Connect Claude Code' })).toBeTruthy()
  },
)

test('an account on a computer that needs a new sign-in signs in on that computer', async () => {
  const calls = fake({
    'GET /api/me/cli-accounts': list(onLaptop(true, { state: 'reconnect', auth_method: '' })),
    'POST /api/me/cli-accounts/claude/login': { body: login() },
  })
  open()
  const claude = await card('Claude Code')
  fireEvent.click(await within(claude).findByRole('button', { name: 'Reconnect Claude Code' }))
  await within(claude).findByRole('link', { name: 'https://claude.ai/oauth/authorize?x=1' })
  expect(sent(calls, 'POST', '/api/me/cli-accounts/claude/login')).toEqual([{ node_id: 7 }])
  expect(within(claude).getByText(/The sign-in runs on Studio laptop/)).toBeTruthy()
})

test('another account can be added on a computer', async () => {
  const calls = fake({
    'GET /api/me/cli-accounts': list(
      account('claude', 'Claude Code', { state: 'connected', auth_method: 'claude.ai' }),
    ),
    'POST /api/me/cli-accounts/claude-2/login': { body: login() },
  })
  open()
  await card('Claude Code')
  const add = (await screen.findByRole('button', { name: 'Add another account Claude Code' })).closest(
    '.settings-cli-add',
  ) as HTMLElement
  fireEvent.change(within(add).getByLabelText('Runs on Claude Code'), { target: { value: '7' } })
  fireEvent.click(within(add).getByRole('button', { name: 'Add another account Claude Code' }))
  await within(add).findByRole('link', { name: 'https://claude.ai/oauth/authorize?x=1' })
  expect(sent(calls, 'POST', '/api/me/cli-accounts/claude-2/login')).toEqual([{ node_id: 7 }])
})

const settle = () => new Promise((r) => setTimeout(r, 20))

test('a sign-in restored for a computer after a reload shows that computer and names it', async () => {
  fake({
    'GET /api/me/cli-accounts': list(
      account('claude', 'Claude Code', { node_id: 7, node_name: 'Studio laptop', node_online: true, login: login() }),
    ),
  })
  open()
  const claude = await card('Claude Code')
  await waitFor(() => expect(picker(claude, 'Claude Code').value).toBe('7'))
  expect(
    within(claude).getByText('The sign-in runs on Studio laptop. Keep it on and connected until you finish.'),
  ).toBeTruthy()
})

test.each([
  ['still loading', () => new Promise<never>(() => {})],
  ['refused', () => ({ status: 500, body: { error: 'x' } })],
])('while the computers list is %s, an account on an offline computer stays offline there', async (_, nodes) => {
  fake(
    {
      'GET /api/me/cli-accounts': list(onLaptop(false, { available: false, state: 'reconnect' })),
      'GET /api/me/nodes': nodes,
    },
    [],
  )
  open()
  const claude = await card('Claude Code')
  expect(await within(claude).findByText('Studio laptop is offline')).toBeTruthy()
  expect(within(claude).queryByText(/Claude Code is not installed on this server/)).toBeNull()
  expect(within(claude).getByRole('button', { name: 'Disconnect Claude Code' })).toBeTruthy()
  expect(within(claude).queryByRole('button', { name: 'Check Claude Code' })).toBeNull()
})

test('while the computers list is loading, an offline account with a stale available flag offers no check or sign-in', async () => {
  fake({
    'GET /api/me/cli-accounts': list(onLaptop(false, { available: true, state: 'reconnect' })),
    'GET /api/me/nodes': () => new Promise<never>(() => {}),
  })
  open()
  const claude = await card('Claude Code')
  expect(await within(claude).findByText('Studio laptop is offline')).toBeTruthy()
  expect(within(claude).queryByRole('button', { name: 'Check Claude Code' })).toBeNull()
  expect(within(claude).queryByRole('button', { name: 'Reconnect Claude Code' })).toBeNull()
})

test('a computers list that failed can be asked for again', async () => {
  let asked = 0
  fake({
    'GET /api/me/cli-accounts': list(account('claude', 'Claude Code', { state: 'connected' })),
    'GET /api/me/nodes': () =>
      asked++ === 0 ? { status: 500, body: { error: 'x' } } : { body: { nodes: [computer()] } },
  })
  open()
  const claude = await card('Claude Code')
  fireEvent.click(await screen.findByRole('button', { name: 'Try again' }))
  await waitFor(() => expect(picker(claude, 'Claude Code').options.length).toBe(2))
})

test('a move confirmed after the same account signed in again elsewhere is not sent', async () => {
  const calls = fake({
    'GET /api/me/cli-accounts': list(account('claude', 'Claude Code', { state: 'connected' })),
    'PATCH /api/me/cli-accounts/claude': { body: onLaptop(true) },
  })
  beginSession(1)
  rememberLogin(1, 'first-login')
  open()
  const claude = await card('Claude Code')
  await waitFor(() => expect(picker(claude, 'Claude Code').options.length).toBe(2))
  fireEvent.change(picker(claude, 'Claude Code'), { target: { value: '7' } })
  await screen.findByText('Run Claude Code on Studio laptop?')
  rememberLogin(1, 'second-login', Date.now() + 1000)
  fireEvent.click(screen.getByRole('button', { name: 'Yes, move it' }))
  await settle()
  expect(sent(calls, 'PATCH', '/api/me/cli-accounts/claude')).toEqual([])
})

test('a disconnect confirmed after the same account signed in again elsewhere is not sent', async () => {
  const calls = fake({
    'GET /api/me/cli-accounts': list(onLaptop(true)),
    'DELETE /api/me/cli-accounts/claude': { status: 204 },
  })
  beginSession(1)
  rememberLogin(1, 'first-login')
  open()
  const claude = await card('Claude Code')
  fireEvent.click(await within(claude).findByRole('button', { name: 'Disconnect Claude Code' }))
  await screen.findByText(/The sign-in remains on Studio laptop/)
  rememberLogin(1, 'second-login', Date.now() + 1000)
  fireEvent.click(screen.getByRole('button', { name: 'Yes, disconnect' }))
  await settle()
  expect(sent(calls, 'DELETE', '/api/me/cli-accounts/claude')).toEqual([])
})

test('a sign-in start answered after the same account signed in again elsewhere opens nothing', async () => {
  let release: () => void = () => {}
  fake({
    'GET /api/me/cli-accounts': list(account('claude', 'Claude Code')),
    'POST /api/me/cli-accounts/claude/login': () =>
      new Promise((done) => {
        release = () => done({ body: login() })
      }),
  })
  beginSession(1)
  rememberLogin(1, 'first-login')
  open()
  const claude = await card('Claude Code')
  await waitFor(() => expect(picker(claude, 'Claude Code').options.length).toBe(2))
  fireEvent.change(picker(claude, 'Claude Code'), { target: { value: '7' } })
  fireEvent.click(within(claude).getByRole('button', { name: 'Connect Claude Code' }))
  rememberLogin(1, 'second-login', Date.now() + 1000)
  await act(async () => release())
  await settle()
  expect(within(claude).queryByLabelText('Signing in to Claude Code')).toBeNull()
  expect(within(claude).queryByRole('link', { name: 'https://claude.ai/oauth/authorize?x=1' })).toBeNull()
})

test('another account can be added on another computer while the first account is on one that is offline', async () => {
  const calls = fake(
    {
      'GET /api/me/cli-accounts': list(onLaptop(false, { available: false })),
      'POST /api/me/cli-accounts/claude-2/login': { body: login() },
    },
    [computer(), computer({ id: 8, name: 'Desk machine' })],
  )
  open()
  const add = (await screen.findByLabelText('Runs on Claude Code', { selector: '.settings-cli-add select' })).closest(
    '.settings-cli-add',
  ) as HTMLElement
  fireEvent.change(within(add).getByLabelText('Runs on Claude Code'), { target: { value: '8' } })
  fireEvent.click(within(add).getByRole('button', { name: 'Add another account Claude Code' }))
  await within(add).findByRole('link', { name: 'https://claude.ai/oauth/authorize?x=1' })
  expect(sent(calls, 'POST', '/api/me/cli-accounts/claude-2/login')).toEqual([{ node_id: 8 }])
})

test('with the first account on a computer and the second on a server without the CLI, adding is offered on computers only', async () => {
  const calls = fake(
    {
      'GET /api/me/cli-accounts': list(
        onLaptop(true),
        account('claude', 'Claude Code', { id: 'claude-2', slot: 2, state: 'connected', available: false }),
      ),
      'POST /api/me/cli-accounts/claude-3/login': { body: login() },
    },
    [computer(), computer({ id: 8, name: 'Desk machine' })],
  )
  open()
  const add = (await screen.findByLabelText('Runs on Claude Code', { selector: '.settings-cli-add select' })).closest(
    '.settings-cli-add',
  ) as HTMLElement
  expect(within(add).queryByRole('button', { name: 'Add another account Claude Code' })).toBeNull()
  fireEvent.change(within(add).getByLabelText('Runs on Claude Code'), { target: { value: '8' } })
  fireEvent.click(within(add).getByRole('button', { name: 'Add another account Claude Code' }))
  await within(add).findByRole('link', { name: 'https://claude.ai/oauth/authorize?x=1' })
  expect(sent(calls, 'POST', '/api/me/cli-accounts/claude-3/login')).toEqual([{ node_id: 8 }])
})

test('with the first account on a computer and the second on a server that has the CLI, adding on the server is offered', async () => {
  fake({
    'GET /api/me/cli-accounts': list(
      onLaptop(true),
      account('claude', 'Claude Code', { id: 'claude-2', slot: 2, state: 'connected' }),
    ),
  })
  open()
  const add = (await screen.findByLabelText('Runs on Claude Code', { selector: '.settings-cli-add select' })).closest(
    '.settings-cli-add',
  ) as HTMLElement
  expect(within(add).getByRole('button', { name: 'Add another account Claude Code' })).toBeTruthy()
})

test('no add button when the first account is unavailable and there is no computer to add one on', async () => {
  fake(
    { 'GET /api/me/cli-accounts': list(account('claude', 'Claude Code', { available: false, state: 'connected' })) },
    [],
  )
  open()
  await card('Claude Code')
  await settle()
  expect(screen.queryByRole('button', { name: 'Add another account Claude Code' })).toBeNull()
})

test('when the server stops offering computers, a chosen computer is no longer shown or used', async () => {
  const calls = fake({
    'GET /api/me/cli-accounts': list(account('claude', 'Claude Code')),
    'POST /api/me/cli-accounts/claude/login': { body: login() },
  })
  const view = open()
  const claude = await card('Claude Code')
  await waitFor(() => expect(picker(claude, 'Claude Code').options.length).toBe(2))
  fireEvent.change(picker(claude, 'Claude Code'), { target: { value: '7' } })
  expect(within(claude).getByText(/where your sign-in stays/)).toBeTruthy()
  view.rerender(<CliAccountsTab user={1} />)
  await waitFor(() => expect(within(claude).queryByText('Runs on')).toBeNull())
  expect(within(claude).queryByText(/Studio laptop/)).toBeNull()
  fireEvent.click(within(claude).getByRole('button', { name: 'Connect Claude Code' }))
  await within(claude).findByRole('link', { name: 'https://claude.ai/oauth/authorize?x=1' })
  expect(sent(calls, 'POST', '/api/me/cli-accounts/claude/login')).toEqual([{}])
})

test.each([
  [
    'not_found',
    'That isn’t there any more: it may have been removed, or you may not have access to it. Go back and choose again.',
  ],
  ['cli_no_login', 'The sign-in ended on the server. Start it again.'],
])(
  'a sign-in that is waiting and then answered with 404 %s shows the matching message',
  async (code, text) => {
    fake({
      'GET /api/me/cli-accounts': list(account('claude', 'Claude Code', { login: login() })),
      'GET /api/me/cli-accounts/claude/login': { status: 404, body: { error: 'x', code } },
    })
    open()
    const claude = await card('Claude Code')
    expect(await within(claude).findByText(text, {}, { timeout: 6000 })).toBeTruthy()
    expect(within(claude).queryByLabelText('Signing in to Claude Code')).toBeNull()
  },
  10_000,
)

test('an unused slot whose computer is chosen offers no check', async () => {
  fake({ 'GET /api/me/cli-accounts': list(account('claude', 'Claude Code')) })
  open()
  const claude = await card('Claude Code')
  await waitFor(() => expect(picker(claude, 'Claude Code').options.length).toBe(2))
  expect(within(claude).getByRole('button', { name: 'Check Claude Code' })).toBeTruthy()
  fireEvent.change(picker(claude, 'Claude Code'), { target: { value: '7' } })
  expect(within(claude).queryByRole('button', { name: 'Check Claude Code' })).toBeNull()
})

test('the status of a computer with a long unbroken name wraps inside its card', () => {
  const css = readFileSync(resolve(__dirname, 'CliPlace.css'), 'utf8')
  const rule = css.match(/\.cli-place-status \.ui-badge\s*\{([^}]*)\}/)?.[1] ?? ''
  expect(rule).toMatch(/white-space:\s*normal/)
  expect(rule).toMatch(/overflow-wrap:\s*anywhere/)
  expect(rule).toMatch(/max-inline-size:\s*100%/)
  expect(rule).toMatch(/block-size:\s*auto/)
})

test('a first sign-in restored for a computer that is now offline keeps it chosen, says it is offline and offers no connect', async () => {
  fake({
    'GET /api/me/cli-accounts': list(
      account('claude', 'Claude Code', {
        available: false,
        node_id: 7,
        node_name: 'Studio laptop',
        node_online: false,
      }),
    ),
  })
  open()
  const claude = await card('Claude Code')
  expect(await within(claude).findByText('Studio laptop is offline')).toBeTruthy()
  expect(picker(claude, 'Claude Code').value).toBe('7')
  expect(picker(claude, 'Claude Code').disabled).toBe(false)
  expect(within(claude).queryByRole('button', { name: 'Connect Claude Code' })).toBeNull()
})

test('a sign-in start refused after the same account signed in again elsewhere shows no message', async () => {
  let release: () => void = () => {}
  fake({
    'GET /api/me/cli-accounts': list(account('claude', 'Claude Code')),
    'POST /api/me/cli-accounts/claude/login': () =>
      new Promise((done) => {
        release = () => done({ status: 503, body: { error: 'x', code: 'cli_node_offline' } })
      }),
  })
  beginSession(1)
  rememberLogin(1, 'first-login')
  open()
  const claude = await card('Claude Code')
  await waitFor(() => expect(picker(claude, 'Claude Code').options.length).toBe(2))
  fireEvent.change(picker(claude, 'Claude Code'), { target: { value: '7' } })
  fireEvent.click(within(claude).getByRole('button', { name: 'Connect Claude Code' }))
  rememberLogin(1, 'second-login', Date.now() + 1000)
  await act(async () => release())
  await settle()
  expect(within(claude).queryByText('Your computer is offline: open it and try again.')).toBeNull()
})

test('a sign-in waiting on a computer ends on the screen when the server stops offering computers', async () => {
  fake({
    'GET /api/me/cli-accounts': list(account('claude', 'Claude Code')),
    'POST /api/me/cli-accounts/claude/login': { body: login() },
  })
  const view = open()
  const claude = await card('Claude Code')
  await waitFor(() => expect(picker(claude, 'Claude Code').options.length).toBe(2))
  fireEvent.change(picker(claude, 'Claude Code'), { target: { value: '7' } })
  fireEvent.click(within(claude).getByRole('button', { name: 'Connect Claude Code' }))
  await within(claude).findByRole('link', { name: 'https://claude.ai/oauth/authorize?x=1' })
  view.rerender(<CliAccountsTab user={1} />)
  await settle()
  expect(within(claude).queryByLabelText('Signing in to Claude Code')).toBeNull()
  expect(within(claude).queryByText(/Studio laptop/)).toBeNull()
})

test('a move confirmed after the server stopped offering computers is not sent', async () => {
  const calls = fake({
    'GET /api/me/cli-accounts': list(account('claude', 'Claude Code', { state: 'connected' })),
    'PATCH /api/me/cli-accounts/claude': { body: onLaptop(true) },
  })
  const view = open()
  const claude = await card('Claude Code')
  await waitFor(() => expect(picker(claude, 'Claude Code').options.length).toBe(2))
  fireEvent.change(picker(claude, 'Claude Code'), { target: { value: '7' } })
  await screen.findByText('Run Claude Code on Studio laptop?')
  view.rerender(<CliAccountsTab user={1} />)
  fireEvent.click(screen.getByRole('button', { name: 'Yes, move it' }))
  await settle()
  expect(sent(calls, 'PATCH', '/api/me/cli-accounts/claude')).toEqual([])
})

test('a move answered after the same account signed in again elsewhere does not reload the list', async () => {
  let release: () => void = () => {}
  const calls = fake({
    'GET /api/me/cli-accounts': list(account('claude', 'Claude Code', { state: 'connected' })),
    'PATCH /api/me/cli-accounts/claude': () =>
      new Promise((done) => {
        release = () => done({ body: onLaptop(true) })
      }),
  })
  beginSession(1)
  rememberLogin(1, 'first-login')
  open()
  const claude = await card('Claude Code')
  await waitFor(() => expect(picker(claude, 'Claude Code').options.length).toBe(2))
  fireEvent.change(picker(claude, 'Claude Code'), { target: { value: '7' } })
  fireEvent.click(await screen.findByRole('button', { name: 'Yes, move it' }))
  await waitFor(() => expect(sent(calls, 'PATCH', '/api/me/cli-accounts/claude')).toHaveLength(1))
  rememberLogin(1, 'second-login', Date.now() + 1000)
  await act(async () => release())
  await settle()
  expect(sent(calls, 'GET', '/api/me/cli-accounts')).toHaveLength(1)
})

test('a disconnect answered after the same account signed in again elsewhere does not reload the list', async () => {
  let release: () => void = () => {}
  const calls = fake({
    'GET /api/me/cli-accounts': list(onLaptop(true)),
    'DELETE /api/me/cli-accounts/claude': () =>
      new Promise((done) => {
        release = () => done({ status: 204 })
      }),
  })
  beginSession(1)
  rememberLogin(1, 'first-login')
  open()
  const claude = await card('Claude Code')
  fireEvent.click(await within(claude).findByRole('button', { name: 'Disconnect Claude Code' }))
  fireEvent.click(await screen.findByRole('button', { name: 'Yes, disconnect' }))
  await waitFor(() => expect(sent(calls, 'DELETE', '/api/me/cli-accounts/claude')).toHaveLength(1))
  rememberLogin(1, 'second-login', Date.now() + 1000)
  await act(async () => release())
  await settle()
  expect(sent(calls, 'GET', '/api/me/cli-accounts')).toHaveLength(1)
})

test('the place cannot be changed while a sign-in is waiting, so the sign-in stays', async () => {
  fake({
    'GET /api/me/cli-accounts': list(account('claude', 'Claude Code', { available: false })),
    'POST /api/me/cli-accounts/claude/login': { body: login() },
    'DELETE /api/me/cli-accounts/claude/login': { status: 204 },
  })
  open()
  const claude = await card('Claude Code')
  await waitFor(() => expect(picker(claude, 'Claude Code').options.length).toBe(2))
  fireEvent.change(picker(claude, 'Claude Code'), { target: { value: '7' } })
  expect(picker(claude, 'Claude Code').disabled).toBe(false)
  fireEvent.click(within(claude).getByRole('button', { name: 'Connect Claude Code' }))
  await within(claude).findByRole('link', { name: 'https://claude.ai/oauth/authorize?x=1' })
  expect(picker(claude, 'Claude Code').disabled).toBe(true)
  fireEvent.click(within(claude).getByRole('button', { name: 'Cancel' }))
  await waitFor(() => expect(picker(claude, 'Claude Code').disabled).toBe(false))
})

const addForm = async () =>
  (await screen.findByRole('button', { name: 'Add another account Claude Code' })).closest(
    '.settings-cli-add',
  ) as HTMLElement

test('another account added after computers came back with none to choose is signed in on this server', async () => {
  let asked = 0
  const calls = fake({
    'GET /api/me/cli-accounts': list(
      account('claude', 'Claude Code', { state: 'connected', auth_method: 'claude.ai' }),
    ),
    'GET /api/me/nodes': () => ({ body: { nodes: asked++ === 0 ? [computer()] : [] } }),
    'POST /api/me/cli-accounts/claude-2/login': { body: login() },
  })
  const view = open()
  const add = await addForm()
  await waitFor(() => expect(within(add).getByLabelText('Runs on Claude Code')).toBeTruthy())
  fireEvent.change(within(add).getByLabelText('Runs on Claude Code'), { target: { value: '7' } })
  view.rerender(<CliAccountsTab user={1} />)
  view.rerender(<CliAccountsTab user={1} computers />)
  await waitFor(() => expect(sent(calls, 'GET', '/api/me/nodes')).toHaveLength(2))
  await waitFor(() => expect(within(add).queryByLabelText('Runs on Claude Code')).toBeNull())
  fireEvent.click(within(add).getByRole('button', { name: 'Add another account Claude Code' }))
  await within(add).findByRole('link', { name: 'https://claude.ai/oauth/authorize?x=1' })
  expect(sent(calls, 'POST', '/api/me/cli-accounts/claude-2/login')).toEqual([{ node_id: null }])
})

test('choosing another computer and then the offline one again keeps it offline with no connect', async () => {
  fake(
    {
      'GET /api/me/cli-accounts': list(
        account('claude', 'Claude Code', {
          available: false,
          node_id: 7,
          node_name: 'Studio laptop',
          node_online: false,
        }),
      ),
    },
    [computer(), computer({ id: 8, name: 'Desk machine' })],
  )
  open()
  const claude = await card('Claude Code')
  expect(await within(claude).findByText('Studio laptop is offline')).toBeTruthy()
  fireEvent.change(picker(claude, 'Claude Code'), { target: { value: '8' } })
  expect(within(claude).getByRole('button', { name: 'Connect Claude Code' })).toBeTruthy()
  expect(within(claude).queryByText('Studio laptop is offline')).toBeNull()
  fireEvent.change(picker(claude, 'Claude Code'), { target: { value: '7' } })
  expect(within(claude).getByText('Studio laptop is offline')).toBeTruthy()
  expect(within(claude).queryByRole('button', { name: 'Connect Claude Code' })).toBeNull()
})

test('a sign-in poll error from a computer is not left beside the server button when computers go off', async () => {
  fake({
    'GET /api/me/cli-accounts': list(account('claude', 'Claude Code')),
    'POST /api/me/cli-accounts/claude/login': { body: login() },
    'GET /api/me/cli-accounts/claude/login': { status: 503, body: { error: 'x', code: 'cli_node_offline' } },
  })
  const view = open()
  const claude = await card('Claude Code')
  await waitFor(() => expect(picker(claude, 'Claude Code').options.length).toBe(2))
  fireEvent.change(picker(claude, 'Claude Code'), { target: { value: '7' } })
  fireEvent.click(within(claude).getByRole('button', { name: 'Connect Claude Code' }))
  const text = 'Your computer is offline: open it and try again.'
  expect(await within(claude).findByText(text, {}, { timeout: 6000 })).toBeTruthy()
  view.rerender(<CliAccountsTab user={1} />)
  await settle()
  expect(within(claude).queryByText(text)).toBeNull()
}, 10_000)

test('the place is locked from the moment a sign-in start is sent, so the computer shown is the one it started on', async () => {
  let release: () => void = () => {}
  fake(
    {
      'GET /api/me/cli-accounts': list(account('claude', 'Claude Code')),
      'POST /api/me/cli-accounts/claude/login': () =>
        new Promise((done) => {
          release = () => done({ body: login() })
        }),
    },
    [computer(), computer({ id: 8, name: 'Desk machine' })],
  )
  open()
  const claude = await card('Claude Code')
  await waitFor(() => expect(picker(claude, 'Claude Code').options.length).toBe(3))
  fireEvent.change(picker(claude, 'Claude Code'), { target: { value: '7' } })
  fireEvent.click(within(claude).getByRole('button', { name: 'Connect Claude Code' }))
  await waitFor(() => expect(picker(claude, 'Claude Code').disabled).toBe(true))
  await act(async () => release())
  await within(claude).findByRole('link', { name: 'https://claude.ai/oauth/authorize?x=1' })
  expect(picker(claude, 'Claude Code').value).toBe('7')
})

test('the place in Add another account cannot be changed while its sign-in is waiting', async () => {
  fake({
    'GET /api/me/cli-accounts': list(
      account('claude', 'Claude Code', { state: 'connected', auth_method: 'claude.ai' }),
    ),
    'POST /api/me/cli-accounts/claude-2/login': { body: login() },
  })
  open()
  const add = await addForm()
  await waitFor(() => expect(within(add).getByLabelText('Runs on Claude Code')).toBeTruthy())
  fireEvent.change(within(add).getByLabelText('Runs on Claude Code'), { target: { value: '7' } })
  fireEvent.click(within(add).getByRole('button', { name: 'Add another account Claude Code' }))
  await within(add).findByRole('link', { name: 'https://claude.ai/oauth/authorize?x=1' })
  expect((within(add).getByLabelText('Runs on Claude Code') as HTMLSelectElement).disabled).toBe(true)
})
