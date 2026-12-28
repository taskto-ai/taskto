// @vitest-environment jsdom

import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { createRoot } from 'react-dom/client'
import { afterEach, expect, test, vi } from 'vitest'
import type { CliAccount, CliAccounts, CliLogin } from '../api'
import { CliWindows } from '../CliWindows'
import { format } from '../i18n'
import { type Call, fakeFetch } from '../test/fakes'
import { CliAccountsTab, CliLimits, LOGIN_POLL_MS, windowLabel } from './CliAccountsTab'

afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
  vi.useRealTimers()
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

const fakeCli = (routes: Parameters<typeof fakeFetch>[0]) =>
  fakeFetch({ 'GET /api/me/cli-switching': { body: { enabled: false, queue: [], available: [] } }, ...routes })

const list = (...accounts: CliAccount[]): { body: CliAccounts } => ({
  body: { enabled: true, mode: 'local', accounts },
})

const login = (cli: CliLogin['cli'], extra: Partial<CliLogin> = {}): CliLogin => ({
  cli,
  state: 'waiting',
  url_trusted: true,
  needs_code: false,
  started_at: '2026-11-19T15:10:00Z',
  ...extra,
})

const count = (calls: Call[], method: string, path: string) =>
  calls.filter((c) => c.method === method && c.path === path).length

const poll = () => act(() => vi.advanceTimersByTimeAsync(LOGIN_POLL_MS))

test('agent names and known and unknown sign-in methods are presented safely', async () => {
  fakeCli({
    'GET /api/me/cli-accounts': list(
      account('claude', 'Claude Code', { state: 'connected', auth_method: 'claude.ai' }),
      account('codex', 'Codex', { state: 'connected', auth_method: 'chatgpt' }),
      account('grok', 'Grok Build', { state: 'connected', auth_method: 'unrecognized_internal_value' }),
      account('opencode', 'OpenCode', { state: 'connected', auth_method: 'api_key' }),
    ),
  })
  render(<CliAccountsTab />)
  expect(await screen.findByText('Supported agents: Claude Code, Codex, Grok Build, OpenCode.')).toBeTruthy()
  expect(screen.getByText('Signed in with your Claude account')).toBeTruthy()
  expect(screen.getByText('Signed in with your ChatGPT account')).toBeTruthy()
  expect(within(screen.getByRole('region', { name: 'Grok Build' })).getByText('Signed in')).toBeTruthy()
  expect(screen.queryByText(/unrecognized_internal_value/)).toBeNull()
})

test('explains why adding an account is unavailable', async () => {
  fakeCli({ 'GET /api/me/cli-accounts': list(account('claude', 'Claude Code')) })
  render(<CliAccountsTab />)
  expect(await screen.findByText('Connect your existing Claude Code account before adding another.')).toBeTruthy()
})

test('CLI workers that are off say why, with no buttons', async () => {
  fakeCli({
    'GET /api/me/cli-accounts': {
      body: { enabled: false, mode: 'off', reason: 'CLI workers are off on this server', accounts: [] },
    },
  })
  render(<CliAccountsTab />)
  expect(await screen.findByText(/Coding agents are not turned on/)).toBeTruthy()
  expect(screen.queryByRole('button')).toBeNull()
})

test('with coding agents off the notice appears once, above both sections, and the legal links stay', async () => {
  fakeCli({
    'GET /api/me/cli-accounts': {
      body: { enabled: false, mode: 'off', reason: 'off', reason_code: 'cli_workers_off', accounts: [] },
    },
    'GET /api/workspaces/1/cli-accounts': {
      body: {
        enabled: false,
        reason: 'off',
        reason_code: 'cli_workers_off',
        mode: 'own_else_shared',
        default_mode: 'own_else_shared',
        accounts: [],
      },
    },
  })
  render(<CliAccountsTab workspace={1} operator />)
  await screen.findByText('No shared accounts yet.')
  expect(screen.getAllByText(/Coding agents are not turned on/)).toHaveLength(1)
  expect(screen.getAllByRole('link', { name: 'Read the coding agent installation guide' })).toHaveLength(1)
  const notice = screen.getByText(/Coding agents are not turned on/)
  const sections = screen.getAllByRole('region')
  for (const section of sections) {
    expect(section.contains(notice)).toBe(false)
    expect(notice.compareDocumentPosition(section) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy()
  }
  expect(screen.queryByText(/Your conversations here use your own account/)).toBeNull()
  expect(screen.getByRole('list', { name: 'The providers’ terms for API keys' })).toBeTruthy()
})

test('the reason’s code shows in the user’s language, not the server’s words', async () => {
  fakeCli({
    'GET /api/me/cli-accounts': {
      body: { enabled: false, mode: 'off', reason: 'in English', reason_code: 'cli_workers_off', accounts: [] },
    },
  })
  render(<CliAccountsTab />)
  expect(await screen.findByText(/Coding agents are not turned on/)).toBeTruthy()
  expect(screen.queryByText('in English')).toBeNull()
})

test('one card per CLI: its state, how it signed in, terms next to Connect, and one not installed', async () => {
  fakeCli({
    'GET /api/me/cli-accounts': list(
      account('claude', 'Claude Code', { state: 'connected', auth_method: 'claude.ai' }),
      account('codex', 'Codex', { state: 'reconnect', auth_method: 'chatgpt' }),
      account('grok', 'Grok Build', { available: false }),
    ),
  })
  render(<CliAccountsTab />)
  const claude = await screen.findByRole('region', { name: 'Claude Code' })
  expect(within(claude).getByText('Connected')).toBeTruthy()
  expect(within(claude).getByText('Signed in with your Claude account')).toBeTruthy()
  expect(within(claude).queryByRole('button', { name: 'Connect Claude Code' })).toBeNull()
  expect(within(claude).getByRole('button', { name: 'Check Claude Code' })).toBeTruthy()
  expect(within(claude).getByRole('button', { name: 'Disconnect Claude Code' })).toBeTruthy()
  const terms = within(claude).getByRole('link', { name: 'Claude Code’s terms' })
  expect(terms.getAttribute('href')).toBe('https://code.claude.com/docs/en/legal-and-compliance')
  expect(terms.getAttribute('rel')).toBe('noopener noreferrer')
  expect(within(claude).getByText(/Your sign-in stays on this server/)).toBeTruthy()

  const codex = screen.getByRole('region', { name: 'Codex' })
  expect(within(codex).getByText('Needs you to sign in again')).toBeTruthy()
  expect(within(codex).getByRole('button', { name: 'Reconnect Codex' })).toBeTruthy()
  expect(within(codex).getByRole('link', { name: 'Codex’s terms' }).getAttribute('href')).toBe(
    'https://openai.com/policies/terms-of-use/',
  )

  const grok = screen.getByRole('region', { name: 'Grok Build' })
  expect(within(grok).getByText(/Grok Build is not installed on this server/)).toBeTruthy()
  expect(within(grok).queryByRole('button')).toBeNull()
  expect(within(grok).getByText('Grok Build doesn’t report usage limits.')).toBeTruthy()
})

test('a trusted sign-in URL is a link, with the one-time code, until the login connects', async () => {
  vi.useFakeTimers({ shouldAdvanceTime: true })
  let state: CliLogin['state'] = 'waiting'
  let connected = false
  const calls = fakeCli({
    'GET /api/me/cli-accounts': () =>
      list(account('codex', 'Codex', connected ? { state: 'connected', auth_method: 'chatgpt' } : {})),
    'POST /api/me/cli-accounts/codex/login': {
      body: login('codex', { url: 'https://auth.openai.com/codex/device', code: 'ABCD-EFGHI' }),
    },
    'GET /api/me/cli-accounts/codex/login': () => {
      if (state === 'connected') connected = true
      return { body: login('codex', { state, url: 'https://auth.openai.com/codex/device', code: 'ABCD-EFGHI' }) }
    },
  })
  render(<CliAccountsTab />)
  fireEvent.click(await screen.findByRole('button', { name: 'Connect Codex' }))

  const link = await screen.findByRole('link', { name: 'https://auth.openai.com/codex/device' })
  expect(link.getAttribute('href')).toBe('https://auth.openai.com/codex/device')
  expect(link.getAttribute('target')).toBe('_blank')
  expect(link.getAttribute('rel')).toBe('noopener noreferrer')
  expect((screen.getByLabelText('One-time code') as HTMLInputElement).value).toBe('ABCD-EFGHI')
  expect(screen.getByRole('button', { name: 'Copy the code' })).toBeTruthy()
  expect(screen.queryByText(/known sign-in page/)).toBeNull()
  expect(screen.queryByLabelText('Paste the code the sign-in page shows')).toBeNull()
  expect(calls.find((c) => c.method === 'POST')?.body).toEqual({})

  await poll()
  expect(count(calls, 'GET', '/api/me/cli-accounts/codex/login')).toBe(1)
  await poll()
  expect(count(calls, 'GET', '/api/me/cli-accounts/codex/login')).toBe(2)

  state = 'connected'
  await poll()
  await waitFor(() => expect(screen.getByText('Connected')).toBeTruthy())
  expect(count(calls, 'GET', '/api/me/cli-accounts')).toBe(2)
  expect(screen.queryByRole('link', { name: 'https://auth.openai.com/codex/device' })).toBeNull()
  expect(screen.queryByRole('button', { name: 'Connect Codex' })).toBeNull()
  await poll()
  expect(count(calls, 'GET', '/api/me/cli-accounts/codex/login')).toBe(3)
})

test('an untrusted URL is text with a warning; Claude Code’s code is pasted back', async () => {
  vi.useFakeTimers({ shouldAdvanceTime: true })
  const waiting = login('claude', {
    url: 'https://example.com/<b>not</b>-claude',
    url_trusted: false,
    needs_code: true,
  })
  const calls = fakeCli({
    'GET /api/me/cli-accounts': list(account('claude', 'Claude Code')),
    'POST /api/me/cli-accounts/claude/login': { body: waiting },
    'GET /api/me/cli-accounts/claude/login': { body: waiting },
    'POST /api/me/cli-accounts/claude/login/code': { status: 202, body: waiting },
  })
  render(<CliAccountsTab />)
  fireEvent.click(await screen.findByRole('button', { name: 'Connect Claude Code' }))

  const url = await screen.findByText('https://example.com/<b>not</b>-claude')
  expect(url.tagName).toBe('CODE')
  expect(url.closest('a')).toBeNull()
  expect(screen.queryByRole('link', { name: /example\.com/ })).toBeNull()
  expect(document.querySelector('b')).toBeNull()
  expect(screen.getAllByRole('alert').map((a) => a.textContent)).toContain(
    'This address isn’t Claude Code’s known sign-in page. Check it before you open it.',
  )

  fireEvent.change(screen.getByLabelText('Paste the code the sign-in page shows'), {
    target: { value: '  fake-code#state  ' },
  })
  fireEvent.click(screen.getByRole('button', { name: 'Send the code' }))
  await waitFor(() =>
    expect(calls.filter((c) => c.path.endsWith('/login/code')).map((c) => c.body)).toEqual([
      { code: 'fake-code#state' },
    ]),
  )
  await waitFor(() =>
    expect((screen.getByLabelText('Paste the code the sign-in page shows') as HTMLInputElement).value).toBe(''),
  )
})

test('a failed login shows why and can be tried again; Cancel ends one', async () => {
  vi.useFakeTimers({ shouldAdvanceTime: true })
  let polled: CliLogin = login('grok', { url: 'https://accounts.x.ai/device', code: 'WXYZ-1234' })
  const calls = fakeCli({
    'GET /api/me/cli-accounts': list(account('grok', 'Grok Build')),
    'POST /api/me/cli-accounts/grok/login': { body: login('grok', { state: 'starting' }) },
    'GET /api/me/cli-accounts/grok/login': () => ({ body: polled }),
    'DELETE /api/me/cli-accounts/grok/login': { status: 204 },
  })
  render(<CliAccountsTab />)
  fireEvent.click(await screen.findByRole('button', { name: 'Connect Grok Build' }))
  expect(await screen.findByText('Starting Grok Build’s sign-in…')).toBeTruthy()
  await poll()
  expect(await screen.findByRole('link', { name: 'https://accounts.x.ai/device' })).toBeTruthy()

  polled = login('grok', { state: 'failed', reason: 'cli_refused', message: 'grok login: the device code was denied' })
  await poll()
  expect((await screen.findByRole('alert')).textContent).toBe(
    'The coding agent ended the sign-in without accepting it.',
  )
  expect(screen.queryByText(/the device code was denied/)).toBeNull()
  expect(screen.getByRole('button', { name: 'Check again Grok Build' })).toBeTruthy()
  const before = count(calls, 'GET', '/api/me/cli-accounts/grok/login')
  await poll()
  expect(count(calls, 'GET', '/api/me/cli-accounts/grok/login')).toBe(before)

  polled = login('grok', { url: 'https://accounts.x.ai/device', code: 'WXYZ-1234' })
  fireEvent.click(screen.getByRole('button', { name: 'Try again' }))
  expect(await screen.findByText('Starting Grok Build’s sign-in…')).toBeTruthy()
  await poll()
  expect(await screen.findByRole('link', { name: 'https://accounts.x.ai/device' })).toBeTruthy()
  expect(count(calls, 'POST', '/api/me/cli-accounts/grok/login')).toBe(2)

  fireEvent.click(screen.getByRole('button', { name: 'Cancel' }))
  expect(await screen.findByRole('button', { name: 'Connect Grok Build' })).toBeTruthy()
  expect(count(calls, 'DELETE', '/api/me/cli-accounts/grok/login')).toBe(1)
})

test('a login already in progress is picked up from the list, and an expired one says so', async () => {
  vi.useFakeTimers({ shouldAdvanceTime: true })
  fakeCli({
    'GET /api/me/cli-accounts': list(
      account('codex', 'Codex', {
        login: login('codex', { url: 'https://auth.openai.com/codex/device', code: 'AB-CD' }),
      }),
    ),
    'GET /api/me/cli-accounts/codex/login': { body: login('codex', { state: 'expired' }) },
  })
  render(<CliAccountsTab />)
  expect(await screen.findByRole('link', { name: 'https://auth.openai.com/codex/device' })).toBeTruthy()
  await poll()
  expect((await screen.findByRole('alert')).textContent).toBe('The sign-in expired.')
  expect(screen.getByRole('button', { name: 'Try again' })).toBeTruthy()
})

test('Check asks the CLI; Disconnect asks first, then signs it out', async () => {
  let state: CliAccount['state'] = 'connected'
  const calls = fakeCli({
    'GET /api/me/cli-accounts': () => list(account('claude', 'Claude Code', { state })),
    'POST /api/me/cli-accounts/claude/check': () => {
      state = 'reconnect'
      return { body: account('claude', 'Claude Code', { state }) }
    },
    'DELETE /api/me/cli-accounts/claude': () => {
      state = 'disconnected'
      return { status: 204 }
    },
  })
  render(<CliAccountsTab />)
  fireEvent.click(await screen.findByRole('button', { name: 'Check Claude Code' }))
  expect(await screen.findByText('Needs you to sign in again')).toBeTruthy()
  expect(calls.find((c) => c.path.endsWith('/check'))?.body).toEqual({})

  fireEvent.click(screen.getByRole('button', { name: 'Disconnect Claude Code' }))
  expect(count(calls, 'DELETE', '/api/me/cli-accounts/claude')).toBe(0)
  expect(screen.getByText(/signs the agent out on the server and removes its session data/)).toBeTruthy()
  fireEvent.click(screen.getByRole('button', { name: 'Yes, disconnect' }))
  expect(await screen.findByText('Not connected')).toBeTruthy()
  expect(count(calls, 'DELETE', '/api/me/cli-accounts/claude')).toBe(1)
})

test('usage limits: each window with how much is used, when it resets, warnings and the CLI words', () => {
  vi.useFakeTimers()
  vi.setSystemTime(new Date('2026-11-19T15:10:00Z'))
  const resets = '2026-11-19T18:00:00Z'
  const asOf = '2026-11-19T15:02:11.120Z'
  render(
    <CliLimits
      account={account('claude', 'Claude Code', {
        state: 'connected',
        limits: [
          { window: 'five_hour', used_percent: 42, resets_at: resets, status: 'allowed' },
          { window: 'seven_day', used_percent: 91.4, status: 'allowed_warning' },
          { window: 'seven_day_opus', status: 'rejected', detail: 'Usage limit reached · resets 3pm' },
        ],
        limits_at: asOf,
      })}
    />,
  )
  const five = screen.getByRole('listitem', { name: '5-hour limit' })
  expect((within(five).getByLabelText('5-hour limit used') as HTMLMeterElement).value).toBe(42)
  expect(within(five).getByText('42% used')).toBeTruthy()
  expect(within(five).getByText(`Resets ${format().dateTime(resets)}`)).toBeTruthy()
  expect(within(five).queryByText(/limit reached|close to/i)).toBeNull()

  const week = screen.getByRole('listitem', { name: 'Weekly limit' })
  expect(within(week).getByText('91% used')).toBeTruthy()
  expect(within(week).getByText('Close to the limit').className).toContain('ui-badge-warning')

  const opus = screen.getByRole('listitem', { name: 'Weekly limit (Opus)' })
  expect(within(opus).getByText('Limit reached').className).toContain('ui-badge-danger')
  expect(within(opus).getByText('Usage limit reached · resets 3pm')).toBeTruthy()
  expect(within(opus).queryByRole('meter')).toBeNull()

  expect(screen.getByText(`As of ${format().dateTime(asOf)}`)).toBeTruthy()
})

test('no limits yet, Grok’s none, and Codex’s windows named by their length', () => {
  render(<CliLimits account={account('codex', 'Codex', { state: 'connected' })} />)
  expect(screen.getByText('No usage reported yet.')).toBeTruthy()
  cleanup()
  render(<CliLimits account={account('grok', 'Grok Build', { state: 'connected' })} />)
  expect(screen.getByText('Grok Build doesn’t report usage limits.')).toBeTruthy()
  expect(windowLabel({ window: 'primary', window_minutes: 300 })).toBe('5-hour limit')
  expect(windowLabel({ window: 'secondary', window_minutes: 10080 })).toBe('Weekly limit')
  expect(windowLabel({ window: 'secondary', window_minutes: 1440 })).toBe('1-day limit')
  expect(windowLabel({ window: 'secondary', window_minutes: 20160 })).toBe('2-week limit')
  expect(windowLabel({ window: 'secondary', window_minutes: 90 })).toBe('90-minute limit')
  expect(windowLabel({ window: 'overage_extra' })).toBe('Limit')
})

test('a sign-in the server keeps failing to report is read again less and less often', async () => {
  vi.useFakeTimers({ shouldAdvanceTime: true })
  const calls = fakeCli({
    'GET /api/me/cli-accounts': list(
      account('codex', 'Codex', {
        login: login('codex', { url: 'https://auth.openai.com/codex/device', code: 'AB-CD' }),
      }),
    ),
    'GET /api/me/cli-accounts/codex/login': { status: 500, body: { error: 'internal error' } },
  })
  render(<CliAccountsTab />)
  await screen.findByRole('link', { name: 'https://auth.openai.com/codex/device' })
  const reads = () => count(calls, 'GET', '/api/me/cli-accounts/codex/login')
  await poll()
  await waitFor(() => expect(reads()).toBe(1))
  await poll()
  expect(reads()).toBe(1)
  await poll()
  await waitFor(() => expect(reads()).toBe(2))
  expect((await screen.findByRole('alert')).textContent).toContain('Something unexpected happened (error 500)')
})

test('several accounts of one CLI: each its own card, a name, and another one added on the next number', async () => {
  const calls = fakeCli({
    'GET /api/me/cli-accounts': list(
      account('claude', 'Claude Code', { state: 'connected', label: 'Personal' }),
      account('claude', 'Claude Code', { id: 'claude-3', slot: 3, state: 'reconnect' }),
      account('codex', 'Codex'),
    ),
    'PATCH /api/me/cli-accounts/claude-3': {
      body: account('claude', 'Claude Code', { id: 'claude-3', slot: 3, label: 'Work' }),
    },
    'POST /api/me/cli-accounts/claude-2/login': {
      body: login('claude', { slot: '2', url: 'https://claude.com/cai/oauth/authorize?x=1', needs_code: true }),
    },
  })
  render(<CliAccountsTab />)
  const personal = await screen.findByRole('region', { name: 'Claude Code (Personal)' })
  expect(within(personal).getByRole('button', { name: 'Disconnect Claude Code (Personal)' })).toBeTruthy()
  const third = screen.getByRole('region', { name: 'Claude Code (account 3)' })
  expect(within(third).getByRole('button', { name: 'Reconnect Claude Code (account 3)' })).toBeTruthy()

  const name = within(third).getByRole('form', { name: 'Name of Claude Code (account 3)' })
  fireEvent.change(within(name).getByLabelText('Name'), { target: { value: ' Work ' } })
  fireEvent.click(within(name).getByRole('button', { name: 'Save' }))
  await waitFor(() => expect(count(calls, 'PATCH', '/api/me/cli-accounts/claude-3')).toBe(1))
  expect(calls.find((c) => c.method === 'PATCH')?.body).toEqual({ label: 'Work' })

  expect(screen.getByText(/extra accounts to get around a plan’s limits may break its terms/)).toBeTruthy()
  fireEvent.click(screen.getByRole('button', { name: 'Add another account Claude Code' }))
  await waitFor(() => expect(count(calls, 'POST', '/api/me/cli-accounts/claude-2/login')).toBe(1))
  expect(screen.queryByRole('button', { name: 'Add another account Codex' })).toBeNull()
})

test('a name typed right after the cards appear is kept: the form does not reset its draft in an effect that runs after the first commit', async () => {
  fakeCli({
    'GET /api/me/cli-accounts': list(account('claude', 'Claude Code', { state: 'connected', label: 'Personal' })),
  })
  const flag = globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }
  flag.IS_REACT_ACT_ENVIRONMENT = false
  const host = document.createElement('div')
  document.body.append(host)
  const root = createRoot(host)
  try {
    root.render(<CliAccountsTab />)
    await new Promise<void>((resolve) => {
      const seen = new MutationObserver(() => {
        if (!host.querySelector('form[aria-label^="Name of"]')) return
        seen.disconnect()
        resolve()
      })
      seen.observe(host, { childList: true, subtree: true })
    })
    const input = host.querySelector('form[aria-label^="Name of"] input') as HTMLInputElement
    fireEvent.change(input, { target: { value: 'Work' } })
    await new Promise((resolve) => setTimeout(resolve, 50))
    expect(input.value).toBe('Work')
  } finally {
    root.unmount()
    host.remove()
    flag.IS_REACT_ACT_ENVIRONMENT = true
  }
})

test('a workspace’s shared accounts: terms for API keys, the member’s mode, and admins add one and set modes', async () => {
  const shared = {
    id: 4,
    cli: 'codex' as const,
    name: 'Codex',
    label: 'Company key',
    base_url: 'https://api.openai.com',
    model: '',
    api_key: 'set' as const,
    limits: [],
    limits_at: null,
    created_at: '2026-11-19T10:00:00Z',
  }
  const calls = fakeCli({
    'GET /api/me/cli-accounts': list(account('codex', 'Codex')),
    'GET /api/workspaces/1/cli-accounts': {
      body: { enabled: true, mode: 'own_else_shared', default_mode: 'own_else_shared', accounts: [shared] },
    },
    'GET /api/workspaces/1/cli-accounts/modes': {
      body: {
        default_mode: 'own_else_shared',
        members: [{ user_id: 2, name: 'Bea', email: 'bea@example.com', mode: null }],
      },
    },
    'POST /api/workspaces/1/cli-accounts': { status: 201, body: shared },
    'PATCH /api/workspaces/1/cli-accounts/modes': {
      body: { default_mode: 'own_else_shared', members: [] },
    },
    'POST /api/workspaces/1/cli-accounts/4/test': { body: { ok: true, message: 'the provider accepted the key' } },
  })
  render(<CliAccountsTab workspace={1} scope="workspace" />)
  const panel = await screen.findByRole('region', { name: 'This workspace’s shared coding agent accounts' })
  expect(within(panel).getByText(/not subscription sign-ins/)).toBeTruthy()
  expect(within(panel).getByRole('link', { name: 'OpenAI’s Services Agreement' }).getAttribute('href')).toBe(
    'https://openai.com/policies/services-agreement/',
  )
  expect(within(panel).getByRole('link', { name: 'Anthropic’s Commercial Terms' })).toBeTruthy()
  expect(within(panel).queryByText(/use your own account when connected/)).toBeNull()
  expect(
    await within(panel).findByRole('option', { name: /Use the default \(Personal account if connected/ }),
  ).toBeTruthy()

  const row = within(panel).getByText('Codex (Company key)').closest('li') as HTMLElement
  fireEvent.click(within(row).getByRole('button', { name: 'Test Codex (Company key)' }))
  expect(await within(row).findByText(/The provider accepted the key for its model list/)).toBeTruthy()

  fireEvent.click(within(panel).getByRole('button', { name: 'Add a shared account' }))
  const form = screen.getByRole('dialog', { name: 'New shared account' })
  expect(
    within(within(form).getByLabelText('Coding agent'))
      .getAllByRole('option')
      .map((o) => o.textContent),
  ).toEqual(['Claude Code', 'Codex', 'Grok Build'])
  fireEvent.change(within(form).getByLabelText('Coding agent'), { target: { value: 'claude' } })
  fireEvent.change(within(form).getByLabelText('Name'), { target: { value: 'Anthropic key' } })
  fireEvent.change(within(form).getByLabelText('API key'), { target: { value: 'fake-key-for-the-test' } })
  fireEvent.click(within(form).getByRole('button', { name: 'Add' }))
  await waitFor(() => expect(count(calls, 'POST', '/api/workspaces/1/cli-accounts')).toBe(1))
  expect(calls.find((c) => c.method === 'POST' && c.path === '/api/workspaces/1/cli-accounts')?.body).toEqual({
    cli: 'claude',
    label: 'Anthropic key',
    model: '',
    api_key: 'fake-key-for-the-test',
  })

  fireEvent.change(await within(panel).findByLabelText('Accounts for Bea'), { target: { value: 'shared' } })
  await waitFor(() => expect(count(calls, 'PATCH', '/api/workspaces/1/cli-accounts/modes')).toBe(1))
  expect(calls.find((c) => c.method === 'PATCH')?.body).toEqual({ members: { 2: 'shared' } })
})

test('members see the shared accounts without the buttons that change them', async () => {
  fakeCli({
    'GET /api/me/cli-accounts': list(account('codex', 'Codex')),
    'GET /api/workspaces/1/cli-accounts': {
      body: {
        enabled: false,
        reason: 'this server has no proxy for the CLIs',
        mode: 'shared',
        default_mode: 'own_else_shared',
        accounts: [],
      },
    },
  })
  render(<CliAccountsTab workspace={1} />)
  const panel = await screen.findByRole('region', { name: 'This workspace’s shared coding agent accounts' })
  expect(await within(panel).findByText('this server has no proxy for the CLIs')).toBeTruthy()
  expect(within(panel).getByText(/use only this workspace’s accounts/)).toBeTruthy()
  expect(within(panel).queryByRole('button')).toBeNull()
})

test('automatic switching: off until turned on, with the warning and terms; the queue is ordered and added to', async () => {
  const own = (id: string, title: string, more: { label?: string; number?: number } = {}) => ({
    kind: 'own' as const,
    id,
    cli: 'claude' as const,
    title,
    limited: false,
    ...more,
  })
  const shared = {
    kind: 'shared' as const,
    id: '4',
    cli: 'codex' as const,
    title: 'Codex (Company key, Home)',
    workspace: 1,
    workspace_name: 'Home',
    limited: true,
    limited_until: '2026-11-19T18:00:00Z',
  }
  const calls = fakeFetch({
    'GET /api/me/cli-accounts': list(account('claude', 'Claude Code', { state: 'connected' })),
    'GET /api/me/cli-switching': {
      body: {
        enabled: false,
        queue: [own('claude', 'Claude Code'), shared],
        available: [
          own('claude', 'Claude Code'),
          own('claude-2', 'Claude Code (Work)'),
          own('claude-3', 'server title', { number: 3 }),
          shared,
        ],
      },
    },
    'PUT /api/me/cli-switching': { body: { enabled: true, queue: [], available: [] } },
  })
  render(<CliAccountsTab />)
  const panel = await screen.findByRole('region', { name: 'Automatic switching' })
  const toggle = (await within(panel).findByRole('switch', {
    name: 'Switch automatically when an account stops',
  })) as HTMLInputElement
  expect(toggle.checked).toBe(false)
  expect(within(panel).getByText(/may break its terms/)).toBeTruthy()
  expect(within(panel).getByText(/At its limit until/)).toBeTruthy()
  expect(within(panel).getByRole('option', { name: 'Claude Code (account 3)' })).toBeTruthy()

  fireEvent.click(toggle)
  await waitFor(() => expect(count(calls, 'PUT', '/api/me/cli-switching')).toBe(1))
  expect(calls.filter((c) => c.method === 'PUT')[0].body).toEqual({ enabled: true })

  fireEvent.click(within(panel).getByRole('button', { name: 'Move Claude Code down' }))
  await waitFor(() => expect(count(calls, 'PUT', '/api/me/cli-switching')).toBe(2))
  expect(calls.filter((c) => c.method === 'PUT')[1].body).toEqual({ queue: [{ shared: 4 }, { account: 'claude' }] })

  fireEvent.change(within(panel).getByLabelText('Add to the queue'), { target: { value: 'own:claude-2' } })
  await waitFor(() => expect(count(calls, 'PUT', '/api/me/cli-switching')).toBe(3))
  expect(calls.filter((c) => c.method === 'PUT')[2].body).toEqual({
    queue: [{ account: 'claude' }, { shared: 4 }, { account: 'claude-2' }],
  })
})

test('switching explains the empty list and shows terms when enabled', async () => {
  fakeCli({
    'GET /api/me/cli-accounts': list(account('claude', 'Claude Code', { state: 'connected' })),
    'GET /api/me/cli-switching': { body: { enabled: true, queue: [], available: [] } },
  })
  render(<CliAccountsTab />)
  const panel = await screen.findByRole('region', { name: 'Automatic switching' })
  expect(await within(panel).findByText(/Connect an account or add an AI service/)).toBeTruthy()
  expect(within(panel).getByText(/may break its terms/)).toBeTruthy()
  expect(within(panel).queryByLabelText('Add to the queue')).toBeNull()
})

test('automatic switching: a model of the workspace can end the queue, and a CLI provider is never offered', async () => {
  const calls = fakeFetch({
    'GET /api/me/cli-accounts': list(account('claude', 'Claude Code', { state: 'connected' })),
    'GET /api/workspaces/1/cli-accounts': {
      body: { enabled: true, mode: 'own_else_shared', default_mode: 'own_else_shared', accounts: [] },
    },
    'GET /api/workspaces/1/models': {
      body: {
        providers: [
          { provider: 'cli-claude', name: 'Claude Code', scope: 'cli', models: [{ id: 'default', name: 'default' }] },
          { provider: 'ws1-team', name: 'Team', scope: 'workspace', models: [{ id: 'big', name: 'Big model' }] },
        ],
      },
    },
    'GET /api/me/cli-switching': {
      body: {
        enabled: true,
        queue: [
          { kind: 'own', id: 'claude', cli: 'claude', title: 'Claude Code', limited: false },
          { kind: 'model', id: 'ws1-team', model_id: 'big', cli: '', title: 'big', limited: false },
        ],
        available: [{ kind: 'own', id: 'claude', cli: 'claude', title: 'Claude Code', limited: false }],
      },
    },
    'PUT /api/me/cli-switching': { body: { enabled: true, queue: [], available: [] } },
  })
  render(<CliAccountsTab workspace={1} />)
  const panel = await screen.findByRole('region', { name: 'Automatic switching' })
  expect(await within(panel).findByText('2. Model: Big model (Team)')).toBeTruthy()
  expect(within(panel).queryByRole('option', { name: /Model: default/ })).toBeNull()
  fireEvent.click(within(panel).getByRole('button', { name: 'Move Model: Big model (Team) up' }))
  await waitFor(() => expect(count(calls, 'PUT', '/api/me/cli-switching')).toBe(1))
  expect(calls.filter((c) => c.method === 'PUT')[0].body).toEqual({
    queue: [{ provider: 'ws1-team', model_id: 'big' }, { account: 'claude' }],
  })
})

test('automatic switching: a model can be added from the workspace models', async () => {
  const calls = fakeFetch({
    'GET /api/me/cli-accounts': list(account('claude', 'Claude Code', { state: 'connected' })),
    'GET /api/workspaces/1/cli-accounts': {
      body: { enabled: true, mode: 'own_else_shared', default_mode: 'own_else_shared', accounts: [] },
    },
    'GET /api/workspaces/1/models': {
      body: {
        providers: [
          { provider: 'cli-claude', name: 'Claude Code', scope: 'cli', models: [{ id: 'default', name: 'default' }] },
          { provider: 'u2-mine', name: 'Mine', scope: 'user', models: [{ id: 'small', name: 'Small model' }] },
          {
            provider: 'u2-_computer7',
            name: 'Laptop',
            scope: 'computer',
            models: [{ id: 'own', name: 'Laptop model' }],
          },
        ],
      },
    },
    'GET /api/me/cli-switching': {
      body: {
        enabled: true,
        queue: [{ kind: 'own', id: 'claude', cli: 'claude', title: 'Claude Code', limited: false }],
        available: [{ kind: 'own', id: 'claude', cli: 'claude', title: 'Claude Code', limited: false }],
      },
    },
    'PUT /api/me/cli-switching': { body: { enabled: true, queue: [], available: [] } },
  })
  render(<CliAccountsTab workspace={1} />)
  const panel = await screen.findByRole('region', { name: 'Automatic switching' })
  const add = await within(panel).findByLabelText('Add to the queue')
  await within(panel).findByRole('option', { name: 'Model: Small model (Mine)' })
  expect(within(panel).queryByRole('option', { name: /Model: default/ })).toBeNull()
  expect(within(panel).queryByRole('option', { name: /Laptop model/ })).toBeNull()
  fireEvent.change(add, { target: { value: 'model:["u2-mine","small"]' } })
  await waitFor(() => expect(count(calls, 'PUT', '/api/me/cli-switching')).toBe(1))
  expect(calls.filter((c) => c.method === 'PUT')[0].body).toEqual({
    queue: [{ account: 'claude' }, { provider: 'u2-mine', model_id: 'small' }],
  })
})

test('automatic switching: a failed models request says so, keeps the accounts editable and can be retried', async () => {
  let attempts = 0
  const calls = fakeFetch({
    'GET /api/me/cli-accounts': list(account('claude', 'Claude Code', { state: 'connected' })),
    'GET /api/workspaces/1/cli-accounts': {
      body: { enabled: true, mode: 'own_else_shared', default_mode: 'own_else_shared', accounts: [] },
    },
    'GET /api/workspaces/1/models': () => {
      attempts++
      return attempts === 1
        ? { status: 500, body: { error: 'models are down', code: 'internal' } }
        : {
            body: {
              providers: [
                { provider: 'ws1-team', name: 'Team', scope: 'workspace', models: [{ id: 'big', name: 'Big model' }] },
              ],
            },
          }
    },
    'GET /api/me/cli-switching': {
      body: {
        enabled: true,
        queue: [],
        available: [{ kind: 'own', id: 'claude', cli: 'claude', title: 'Claude Code', limited: false }],
      },
    },
  })
  render(<CliAccountsTab workspace={1} />)
  const panel = await screen.findByRole('region', { name: 'Automatic switching' })
  expect(await within(panel).findByText(/Couldn’t load the models you can add/)).toBeTruthy()
  expect(within(panel).getByRole('option', { name: 'Claude Code' })).toBeTruthy()
  fireEvent.click(within(panel).getByRole('button', { name: 'Try again' }))
  expect(await within(panel).findByRole('option', { name: 'Model: Big model (Team)' })).toBeTruthy()
  expect(within(panel).queryByText(/Couldn’t load the models/)).toBeNull()
  expect(count(calls, 'GET', '/api/workspaces/1/models')).toBe(2)
})

test('automatic switching: two models whose provider and model ids join to the same text are still two entries', async () => {
  fakeFetch({
    'GET /api/me/cli-accounts': list(account('claude', 'Claude Code', { state: 'connected' })),
    'GET /api/workspaces/1/cli-accounts': {
      body: { enabled: true, mode: 'own_else_shared', default_mode: 'own_else_shared', accounts: [] },
    },
    'GET /api/workspaces/1/models': {
      body: {
        providers: [
          { provider: 'gateway', name: 'First', scope: 'instance', models: [{ id: 'x:y', name: 'Queued one' }] },
          { provider: 'gateway:x', name: 'Second', scope: 'instance', models: [{ id: 'y', name: 'Other one' }] },
        ],
      },
    },
    'GET /api/me/cli-switching': {
      body: {
        enabled: true,
        queue: [{ kind: 'model', id: 'gateway', model_id: 'x:y', cli: '', title: 'x:y', limited: false }],
        available: [],
      },
    },
  })
  render(<CliAccountsTab workspace={1} />)
  const panel = await screen.findByRole('region', { name: 'Automatic switching' })
  await within(panel).findByRole('option', { name: 'Model: Other one (Second)' })
  expect(within(panel).queryByRole('option', { name: 'Model: Queued one (First)' })).toBeNull()
})

test('automatic switching: two providers that offer a model of the same name are told apart by the provider', async () => {
  fakeFetch({
    'GET /api/me/cli-accounts': list(account('claude', 'Claude Code', { state: 'connected' })),
    'GET /api/workspaces/1/cli-accounts': {
      body: { enabled: true, mode: 'own_else_shared', default_mode: 'own_else_shared', accounts: [] },
    },
    'GET /api/workspaces/1/models': {
      body: {
        providers: [
          { provider: 'ws1-team', name: 'Team', scope: 'workspace', models: [{ id: 'big', name: 'Big model' }] },
          { provider: 'u2-mine', name: 'Mine', scope: 'user', models: [{ id: 'big', name: 'Big model' }] },
        ],
      },
    },
    'GET /api/me/cli-switching': {
      body: {
        enabled: true,
        queue: [{ kind: 'model', id: 'u2-mine', model_id: 'big', cli: '', title: 'big', limited: false }],
        available: [],
      },
    },
  })
  render(<CliAccountsTab workspace={1} />)
  const panel = await screen.findByRole('region', { name: 'Automatic switching' })
  expect(await within(panel).findByText('1. Model: Big model (Mine)')).toBeTruthy()
  expect(within(panel).getByRole('option', { name: 'Model: Big model (Team)' })).toBeTruthy()
  expect(within(panel).queryByRole('option', { name: 'Model: Big model (Mine)' })).toBeNull()
})

test('automatic switching: two providers with the same display name are told apart by their account', async () => {
  fakeFetch({
    'GET /api/me/cli-accounts': list(account('claude', 'Claude Code', { state: 'connected' })),
    'GET /api/workspaces/1/cli-accounts': {
      body: { enabled: true, mode: 'own_else_shared', default_mode: 'own_else_shared', accounts: [] },
    },
    'GET /api/workspaces/1/models': {
      body: {
        providers: [
          { provider: 'ws1-team', name: 'Gateway', scope: 'workspace', models: [{ id: 'big', name: 'Big model' }] },
          { provider: 'u2-mine', name: 'Gateway', scope: 'user', models: [{ id: 'big', name: 'Big model' }] },
        ],
      },
    },
    'GET /api/me/cli-switching': {
      body: {
        enabled: true,
        queue: [{ kind: 'model', id: 'u2-mine', model_id: 'big', cli: '', title: 'big', limited: false }],
        available: [],
      },
    },
  })
  render(<CliAccountsTab workspace={1} />)
  const panel = await screen.findByRole('region', { name: 'Automatic switching' })
  expect(await within(panel).findByText('1. Model: Big model (Gateway, u2-mine)')).toBeTruthy()
  expect(within(panel).getByRole('option', { name: 'Model: Big model (Gateway, ws1-team)' })).toBeTruthy()
  expect(within(panel).queryByRole('option', { name: 'Model: Big model (Gateway)' })).toBeNull()
})

test('automatic switching: entries that would read the same are told apart by the provider id, whatever the names are', async () => {
  fakeFetch({
    'GET /api/me/cli-accounts': list(account('claude', 'Claude Code', { state: 'connected' })),
    'GET /api/workspaces/1/cli-accounts': {
      body: { enabled: true, mode: 'own_else_shared', default_mode: 'own_else_shared', accounts: [] },
    },
    'GET /api/workspaces/1/models': {
      body: {
        providers: [
          { provider: 'ws1-team', name: 'Gateway', scope: 'workspace', models: [{ id: 'big', name: 'Big model' }] },
          { provider: 'u2-mine', name: 'Gateway', scope: 'user', models: [{ id: 'big', name: 'Big model' }] },
          {
            provider: 'u2-third',
            name: 'Gateway · u2-mine',
            scope: 'user',
            models: [{ id: 'big', name: 'Big model' }],
          },
        ],
      },
    },
    'GET /api/me/cli-switching': {
      body: {
        enabled: true,
        queue: [{ kind: 'model', id: 'u2-mine', model_id: 'big', cli: '', title: 'big', limited: false }],
        available: [],
      },
    },
  })
  render(<CliAccountsTab workspace={1} />)
  const panel = await screen.findByRole('region', { name: 'Automatic switching' })
  await within(panel).findByText(/^1\. Model: /)
  const shown = [
    ...within(panel)
      .getAllByRole('listitem')
      .map((li) => li.getAttribute('aria-label')),
    ...within(panel)
      .getAllByRole('option')
      .map((o) => o.textContent)
      .filter((text) => text?.startsWith('Model:')),
  ]
  expect(shown).toHaveLength(3)
  expect(new Set(shown).size).toBe(3)
  expect(shown[0]).toContain('u2-mine')
})

test('automatic switching: two models of one provider with the same name are still told apart', async () => {
  fakeFetch({
    'GET /api/me/cli-accounts': list(account('claude', 'Claude Code', { state: 'connected' })),
    'GET /api/workspaces/1/cli-accounts': {
      body: { enabled: true, mode: 'own_else_shared', default_mode: 'own_else_shared', accounts: [] },
    },
    'GET /api/workspaces/1/models': {
      body: {
        providers: [
          {
            provider: 'ws1-team',
            name: 'Team',
            scope: 'workspace',
            models: [
              { id: 'big-1', name: 'Big model' },
              { id: 'big-2', name: 'Big model' },
            ],
          },
        ],
      },
    },
    'GET /api/me/cli-switching': {
      body: {
        enabled: true,
        queue: [{ kind: 'model', id: 'ws1-team', model_id: 'big-1', cli: '', title: 'big-1', limited: false }],
        available: [],
      },
    },
  })
  render(<CliAccountsTab workspace={1} />)
  const panel = await screen.findByRole('region', { name: 'Automatic switching' })
  await within(panel).findByText(/^1\. Model: /)
  const queued = within(panel).getAllByRole('listitem')[0].getAttribute('aria-label')
  const offered = within(panel)
    .getAllByRole('option')
    .map((o) => o.textContent)
    .filter((text) => text?.startsWith('Model:'))
  expect(offered).toHaveLength(1)
  expect(queued).not.toBe(offered[0])
})

test('operators see the installation guide when coding agents are off', async () => {
  fakeCli({
    'GET /api/me/cli-accounts': {
      body: { enabled: false, mode: 'off', reason_code: 'cli_workers_off', accounts: [] },
    },
  })
  render(<CliAccountsTab operator />)
  const guide = await screen.findByRole('link', { name: 'Read the coding agent installation guide' })
  expect(guide.getAttribute('href')).toContain('docs/install.md#cli-workers')
  expect(screen.queryByText(/Ask the person who runs/)).toBeNull()
})

test('workspace admins can still add shared accounts while coding agents are off, and are told they will not run yet', async () => {
  fakeCli({
    'GET /api/workspaces/1/cli-accounts': {
      body: {
        enabled: false,
        reason: 'off',
        reason_code: 'cli_workers_off',
        mode: 'own',
        default_mode: 'own',
        accounts: [],
      },
    },
    'GET /api/workspaces/1/cli-accounts/modes': { body: { default_mode: 'own', members: [] } },
  })
  render(<CliAccountsTab workspace={1} scope="workspace" operator />)
  expect(await screen.findByText(/Coding agents are not turned on/)).toBeTruthy()
  expect(screen.getByText(/They will not run until coding agents and the proxy/)).toBeTruthy()
  expect(screen.getAllByRole('button', { name: /Add a shared account/i }).length).toBeGreaterThan(0)
})

test('workspace admins are offered no shared account where the server refuses to make them', async () => {
  fakeCli({
    'GET /api/workspaces/1/cli-accounts': {
      body: {
        enabled: false,
        reason: 'shared accounts are off on this server',
        reason_code: 'shared_accounts_off',
        mode: 'own',
        default_mode: 'own',
        accounts: [],
      },
    },
    'GET /api/workspaces/1/cli-accounts/modes': { body: { default_mode: 'own', members: [] } },
  })
  render(<CliAccountsTab workspace={1} scope="workspace" operator />)
  expect(await screen.findByText('Shared accounts are off on this server.')).toBeTruthy()
  expect(screen.queryByRole('button', { name: /Add a shared account/i })).toBeNull()
  expect(screen.queryByText(/They will not run until/)).toBeNull()
})

test('the queue and account card refresh a reported Codex window and retire it at reset', async () => {
  vi.useFakeTimers()
  const now = Date.now()
  vi.setSystemTime(now)
  const limits = [
    {
      window: 'primary',
      plan: 'plus',
      window_minutes: 300,
      used_percent: 100,
      observed_at: new Date(now - 1000).toISOString(),
      resets_at: new Date(now + 20000).toISOString(),
    },
  ]
  const own = {
    kind: 'own',
    id: 'codex',
    cli: 'codex',
    title: 'Codex',
    number: 1,
    connected: true,
    limited: false,
    limits,
  }
  fakeCli({
    'GET /api/me/cli-accounts': list(account('codex', 'Codex', { state: 'connected', limits })),
    'GET /api/me/cli-switching': { body: { enabled: true, queue: [own], available: [own] } },
  })
  render(<CliAccountsTab />)
  await act(() => vi.advanceTimersByTimeAsync(0))
  expect(screen.getAllByText('plus plan')).toHaveLength(2)
  expect(screen.getAllByLabelText('5-hour limit used')).toHaveLength(2)
  await act(() => vi.advanceTimersByTimeAsync(30000))
  expect(screen.queryByText('plus plan')).toBeNull()
  expect(screen.queryByLabelText('5-hour limit used')).toBeNull()
})

test('the picker and Settings agree on full windows, legacy timestamps and clock lag', () => {
  const now = Date.now()
  const limits = [
    { window: 'five_hour', used_percent: 130, observed_at: new Date(now + 60000).toISOString() },
    { window: 'seven_day', used_percent: -2, observed_at: new Date(now - 60000).toISOString() },
  ]
  render(
    <>
      <CliWindows account={{ kind: 'own', id: 'claude', title: 'Claude Code', cli: 'claude', limited: true, limits }} />
      <CliLimits
        account={account('claude', 'Claude Code', {
          limits: [...limits, { window: 'seven_day_opus', used_percent: 27 }],
          limits_at: new Date(now - 2000).toISOString(),
        })}
      />
    </>,
  )
  expect(screen.getAllByText('Limit reached')).toHaveLength(2)
  expect(screen.getAllByText('100% used')).toHaveLength(2)
  expect(screen.getAllByText('0% used')).toHaveLength(2)
  expect(screen.getByText('27% used')).toBeTruthy()
  for (const meter of screen.getAllByLabelText('5-hour limit used')) expect(meter.getAttribute('value')).toBe('100')
})

test('waiting for limits is off by default and independent of switching', async () => {
  const calls = fakeFetch({
    'GET /api/me/cli-accounts': list(account('claude', 'Claude Code', { state: 'connected' })),
    'GET /api/me/cli-switching': { body: { enabled: false, queue: [], available: [] } },
    'PUT /api/me/cli-switching': { body: { enabled: false, wait_for_limit: true, queue: [], available: [] } },
  })
  render(<CliAccountsTab />)
  const toggle = await screen.findByRole('switch', { name: /Wait for the usage limit/ })
  expect((toggle as HTMLInputElement).checked).toBe(false)
  fireEvent.click(toggle)
  await waitFor(() => expect(calls.find((c) => c.method === 'PUT')?.body).toEqual({ wait_for_limit: true }))
})
