// @vitest-environment jsdom

import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { afterEach, expect, test, vi } from 'vitest'
import type { CliAccount, CliAccounts } from '../api'
import { rememberLogin } from '../offline/pendingSignOut'
import { beginSession } from '../session'
import { fakeFetch } from '../test/fakes'
import { CliAccountsTab } from './CliAccountsTab'

afterEach(() => {
  cleanup()
  window.localStorage.clear()
  vi.unstubAllGlobals()
  vi.useRealTimers()
})

const synthetic = 'synthetic-opencode-key-for-tests'

const account = (id: string, slot: number, extra: Partial<CliAccount> = {}): CliAccount => ({
  id,
  cli: 'opencode',
  slot,
  label: '',
  name: 'OpenCode',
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

const list = (...accounts: CliAccount[]): { body: CliAccounts } => ({
  body: { enabled: true, mode: 'local', accounts },
})

const fake = (routes: Parameters<typeof fakeFetch>[0]) =>
  fakeFetch({ 'GET /api/me/cli-switching': { body: { enabled: false, queue: [], available: [] } }, ...routes })

const posts = (calls: ReturnType<typeof fakeFetch>, path: string) =>
  calls.filter((c) => c.method === 'POST' && c.path === path)

test('OpenCode is connected by importing a key: sent once, never shown again, and no sign-in is offered', async () => {
  let state: CliAccount['state'] = 'disconnected'
  const calls = fake({
    'GET /api/me/cli-accounts': () =>
      list(account('opencode', 1, { state, auth_method: state === 'connected' ? 'api_key' : '' })),
    'POST /api/me/cli-accounts/opencode/key': () => {
      state = 'connected'
      return { body: account('opencode', 1, { state, auth_method: 'api_key' }) }
    },
  })
  render(<CliAccountsTab />)
  const card = await screen.findByRole('region', { name: 'OpenCode' })
  expect(within(card).queryByRole('button', { name: /Connect|Reconnect/ })).toBeNull()
  const input = within(card).getByLabelText('OpenAI API key') as HTMLInputElement
  expect(input.type).toBe('password')
  fireEvent.change(input, { target: { value: `  ${synthetic}  ` } })
  fireEvent.click(within(card).getByRole('button', { name: 'Import key OpenCode' }))
  expect(await screen.findByText('Connected')).toBeTruthy()
  expect(posts(calls, '/api/me/cli-accounts/opencode/key')).toHaveLength(1)
  expect(calls.find((c) => c.path.endsWith('/key'))?.body).toEqual({ key: synthetic })
  expect(document.body.innerHTML).not.toContain(synthetic)
  expect((within(card).getByLabelText('OpenAI API key') as HTMLInputElement).value).toBe('')
  expect(screen.getByText(/Conversations can run on this account/)).toBeTruthy()
})

test('an import that could not be confirmed is explained, is not sent again, and can be checked or disconnected', async () => {
  vi.useFakeTimers({ shouldAdvanceTime: true })
  let state: CliAccount['state'] = 'disconnected'
  const calls = fake({
    'GET /api/me/cli-accounts': () => list(account('opencode', 1, { state })),
    'POST /api/me/cli-accounts/opencode/key': {
      status: 502,
      body: { error: 'x', code: 'cli_opencode_import_unconfirmed' },
    },
    'POST /api/me/cli-accounts/opencode/check': () => {
      state = 'connected'
      return { body: account('opencode', 1, { state: 'connected' }) }
    },
    'DELETE /api/me/cli-accounts/opencode': () => {
      state = 'disconnected'
      return { status: 204 }
    },
  })
  render(<CliAccountsTab />)
  const card = await screen.findByRole('region', { name: 'OpenCode' })
  fireEvent.change(within(card).getByLabelText('OpenAI API key'), { target: { value: synthetic } })
  fireEvent.click(within(card).getByRole('button', { name: 'Import key OpenCode' }))
  expect(await screen.findByText(/could not confirm that OpenCode accepted the key/)).toBeTruthy()
  expect(screen.getByText(/It was not sent again/)).toBeTruthy()
  await act(() => vi.advanceTimersByTimeAsync(60_000))
  expect(posts(calls, '/api/me/cli-accounts/opencode/key')).toHaveLength(1)
  expect((screen.getByLabelText('OpenAI API key') as HTMLInputElement).value).toBe('')
  expect(document.body.innerHTML).not.toContain(synthetic)

  fireEvent.click(screen.getByRole('button', { name: 'Check OpenCode' }))
  expect(await screen.findByText('Connected')).toBeTruthy()
  expect(screen.queryByText(/could not confirm that OpenCode accepted the key/)).toBeNull()
  expect(posts(calls, '/api/me/cli-accounts/opencode/key')).toHaveLength(1)

  fireEvent.click(screen.getByRole('button', { name: 'Disconnect OpenCode' }))
  expect(calls.filter((c) => c.method === 'DELETE')).toHaveLength(0)
  expect(screen.getByText(/deletes the imported key and everything OpenCode kept/)).toBeTruthy()
  fireEvent.click(screen.getByRole('button', { name: 'Yes, disconnect' }))
  expect(await screen.findByText('Not connected')).toBeTruthy()
  expect(calls.filter((c) => c.method === 'DELETE')).toHaveLength(1)
})

test('submitting twice before the reply sends the key once', async () => {
  let release: () => void = () => {}
  const held = new Promise<void>((resolve) => {
    release = resolve
  })
  let state: CliAccount['state'] = 'disconnected'
  const calls = fake({
    'GET /api/me/cli-accounts': () => list(account('opencode', 1, { state })),
    'POST /api/me/cli-accounts/opencode/key': async () => {
      await held
      state = 'connected'
      return { body: account('opencode', 1, { state }) }
    },
  })
  render(<CliAccountsTab />)
  const card = await screen.findByRole('region', { name: 'OpenCode' })
  const form = within(card).getByRole('form', { name: 'API key for OpenCode' })
  fireEvent.change(within(card).getByLabelText('OpenAI API key'), { target: { value: synthetic } })
  fireEvent.submit(form)
  fireEvent.submit(form)
  release()
  await waitFor(() => expect(screen.getByText('Connected')).toBeTruthy())
  expect(posts(calls, '/api/me/cli-accounts/opencode/key')).toHaveLength(1)
})

test('another account can be added from a free slot, and a missing binary says so', async () => {
  const calls = fake({
    'GET /api/me/cli-accounts': () => list(account('opencode', 1, { state: 'connected', auth_method: 'api_key' })),
    'POST /api/me/cli-accounts/opencode-2/key': { body: account('opencode-2', 2, { state: 'connected' }) },
  })
  render(<CliAccountsTab />)
  await screen.findByRole('region', { name: 'OpenCode' })
  const form = screen.getByRole('form', { name: 'API key for OpenCode · account 2' })
  fireEvent.change(within(form).getByLabelText('OpenAI API key'), { target: { value: synthetic } })
  fireEvent.click(within(form).getByRole('button', { name: /Import key/ }))
  await waitFor(() => expect(posts(calls, '/api/me/cli-accounts/opencode-2/key')).toHaveLength(1))
  cleanup()

  fake({ 'GET /api/me/cli-accounts': () => list(account('opencode', 1, { available: false })) })
  render(<CliAccountsTab />)
  const card = await screen.findByRole('region', { name: 'OpenCode' })
  expect(within(card).getByText(/OpenCode is not installed on this server/)).toBeTruthy()
  expect(within(card).queryByLabelText('OpenAI API key')).toBeNull()
  expect(within(card).queryByRole('button', { name: /Disconnect|Check/ })).toBeNull()
})

test('an unconfirmed import into a new slot keeps its explanation and can be checked from that form', async () => {
  let second: CliAccount['state'] | null = null
  const calls = fake({
    'GET /api/me/cli-accounts': () =>
      list(
        account('opencode', 1, { state: 'connected', auth_method: 'api_key' }),
        ...(second ? [account('opencode-2', 2, { state: second })] : []),
      ),
    'POST /api/me/cli-accounts/opencode-2/key': () => {
      second = 'disconnected'
      return { status: 502, body: { error: 'x', code: 'cli_opencode_import_unconfirmed' } }
    },
    'POST /api/me/cli-accounts/opencode-2/check': () => {
      second = 'connected'
      return { body: account('opencode-2', 2, { state: 'connected', auth_method: 'api_key' }) }
    },
  })
  render(<CliAccountsTab />)
  await screen.findByRole('region', { name: 'OpenCode' })
  const form = screen.getByRole('form', { name: 'API key for OpenCode · account 2' })
  fireEvent.change(within(form).getByLabelText('OpenAI API key'), { target: { value: synthetic } })
  fireEvent.click(within(form).getByRole('button', { name: /Import key/ }))
  expect(await screen.findByText(/could not confirm that OpenCode accepted the key/)).toBeTruthy()
  await act(() => new Promise((resolve) => setTimeout(resolve, 50)))
  expect(screen.getByText(/could not confirm that OpenCode accepted the key/)).toBeTruthy()
  expect(screen.queryByRole('region', { name: 'OpenCode · account 2' })).toBeNull()
  const again = screen.getByRole('form', { name: 'API key for OpenCode · account 2' })
  expect((within(again).getByLabelText('OpenAI API key') as HTMLInputElement).value).toBe('')
  expect(posts(calls, '/api/me/cli-accounts/opencode-2/key')).toHaveLength(1)

  fireEvent.click(screen.getByRole('button', { name: 'Check OpenCode · account 2' }))
  expect(await screen.findByRole('region', { name: 'OpenCode · account 2' })).toBeTruthy()
  expect(screen.queryByText(/could not confirm that OpenCode accepted the key/)).toBeNull()
  expect(posts(calls, '/api/me/cli-accounts/opencode-2/key')).toHaveLength(1)
})

test('a key import that finishes after the login changed does not reload the list', async () => {
  beginSession(1)
  let release: () => void = () => {}
  const held = new Promise<void>((resolve) => {
    release = resolve
  })
  const calls = fake({
    'GET /api/me/cli-accounts': () => list(account('opencode', 1)),
    'POST /api/me/cli-accounts/opencode/key': async () => {
      await held
      return { body: account('opencode', 1, { state: 'connected' }) }
    },
  })
  render(<CliAccountsTab />)
  const card = await screen.findByRole('region', { name: 'OpenCode' })
  fireEvent.change(within(card).getByLabelText('OpenAI API key'), { target: { value: synthetic } })
  fireEvent.click(within(card).getByRole('button', { name: 'Import key OpenCode' }))
  await waitFor(() => expect(posts(calls, '/api/me/cli-accounts/opencode/key')).toHaveLength(1))
  const loads = () => calls.filter((c) => c.method === 'GET' && c.path === '/api/me/cli-accounts').length
  const before = loads()
  act(() => beginSession(2))
  release()
  await act(() => new Promise((resolve) => setTimeout(resolve, 50)))
  expect(loads()).toBe(before)
})

test('a disconnect confirmed after the login was replaced sends nothing', async () => {
  rememberLogin(1, 'first', 1)
  const calls = fake({
    'GET /api/me/cli-accounts': () => list(account('opencode', 1, { state: 'connected', auth_method: 'api_key' })),
    'DELETE /api/me/cli-accounts/opencode': { status: 204 },
  })
  render(<CliAccountsTab />)
  await screen.findByRole('region', { name: 'OpenCode' })
  fireEvent.click(screen.getByRole('button', { name: 'Disconnect OpenCode' }))
  rememberLogin(1, 'second', 2)
  fireEvent.click(await screen.findByRole('button', { name: 'Yes, disconnect' }))
  await act(() => new Promise((resolve) => setTimeout(resolve, 50)))
  expect(calls.filter((c) => c.method === 'DELETE')).toHaveLength(0)
})

test('the card says an API key was imported in words, never the stored code', async () => {
  fake({
    'GET /api/me/cli-accounts': () => list(account('opencode', 1, { state: 'connected', auth_method: 'api_key' })),
  })
  render(<CliAccountsTab />)
  const card = await screen.findByRole('region', { name: 'OpenCode' })
  expect(within(card).getByText('API key imported')).toBeTruthy()
  expect(document.body.textContent).not.toContain('api_key')
  expect(screen.getByText(/Each key must be your own/)).toBeTruthy()
  expect(screen.queryByText(/Each account must be your own login\. Providers/)).toBeNull()
})

test('a key import that finishes after the same user signed in again elsewhere does not reload the list', async () => {
  rememberLogin(1, 'first', 1)
  let release: () => void = () => {}
  const held = new Promise<void>((resolve) => {
    release = resolve
  })
  const calls = fake({
    'GET /api/me/cli-accounts': () => list(account('opencode', 1)),
    'POST /api/me/cli-accounts/opencode/key': async () => {
      await held
      return { body: account('opencode', 1, { state: 'connected' }) }
    },
  })
  render(<CliAccountsTab />)
  const card = await screen.findByRole('region', { name: 'OpenCode' })
  fireEvent.change(within(card).getByLabelText('OpenAI API key'), { target: { value: synthetic } })
  fireEvent.click(within(card).getByRole('button', { name: 'Import key OpenCode' }))
  await waitFor(() => expect(posts(calls, '/api/me/cli-accounts/opencode/key')).toHaveLength(1))
  const loads = () => calls.filter((c) => c.method === 'GET' && c.path === '/api/me/cli-accounts').length
  const before = loads()
  rememberLogin(1, 'second', 2)
  release()
  await act(() => new Promise((resolve) => setTimeout(resolve, 50)))
  expect(loads()).toBe(before)
})

test('a slot that cannot be checked can still be disconnected from its form', async () => {
  const calls = fake({
    'GET /api/me/cli-accounts': () => list(account('opencode', 1, { state: 'connected', auth_method: 'api_key' })),
    'POST /api/me/cli-accounts/opencode-2/check': { status: 500, body: { error: 'x', code: 'internal' } },
    'DELETE /api/me/cli-accounts/opencode-2': { status: 204 },
  })
  render(<CliAccountsTab />)
  await screen.findByRole('region', { name: 'OpenCode' })
  const form = screen.getByRole('form', { name: 'API key for OpenCode · account 2' })
  expect(within(form).queryByRole('button', { name: /^Disconnect/ })).toBeNull()
  fireEvent.click(within(form).getByRole('button', { name: 'Check OpenCode · account 2' }))
  const disconnect = await within(form).findByRole('button', { name: 'Disconnect OpenCode · account 2' })
  fireEvent.click(disconnect)
  expect(calls.filter((c) => c.method === 'DELETE')).toHaveLength(0)
  fireEvent.click(await screen.findByRole('button', { name: 'Yes, disconnect' }))
  await waitFor(() => expect(calls.filter((c) => c.method === 'DELETE')).toHaveLength(1))
  expect(calls.find((c) => c.method === 'DELETE')?.path).toBe('/api/me/cli-accounts/opencode-2')
})

test('a check that finishes after the same user signed in again elsewhere does not reload the list', async () => {
  rememberLogin(1, 'first', 1)
  let release: () => void = () => {}
  const held = new Promise<void>((resolve) => {
    release = resolve
  })
  const calls = fake({
    'GET /api/me/cli-accounts': () => list(account('opencode', 1)),
    'POST /api/me/cli-accounts/opencode/check': async () => {
      await held
      return { body: account('opencode', 1) }
    },
  })
  render(<CliAccountsTab />)
  await screen.findByRole('region', { name: 'OpenCode' })
  fireEvent.click(screen.getByRole('button', { name: 'Check OpenCode' }))
  await waitFor(() => expect(posts(calls, '/api/me/cli-accounts/opencode/check')).toHaveLength(1))
  const loads = () => calls.filter((c) => c.method === 'GET' && c.path === '/api/me/cli-accounts').length
  const before = loads()
  rememberLogin(1, 'second', 2)
  release()
  await act(() => new Promise((resolve) => setTimeout(resolve, 50)))
  expect(loads()).toBe(before)
})

test('a disconnect that finishes after the same user signed in again elsewhere does not reload the list', async () => {
  rememberLogin(1, 'first', 1)
  let release: () => void = () => {}
  const held = new Promise<void>((resolve) => {
    release = resolve
  })
  const calls = fake({
    'GET /api/me/cli-accounts': () => list(account('opencode', 1, { state: 'connected', auth_method: 'api_key' })),
    'DELETE /api/me/cli-accounts/opencode': async () => {
      await held
      return { status: 204 }
    },
  })
  render(<CliAccountsTab />)
  await screen.findByRole('region', { name: 'OpenCode' })
  fireEvent.click(screen.getByRole('button', { name: 'Disconnect OpenCode' }))
  fireEvent.click(await screen.findByRole('button', { name: 'Yes, disconnect' }))
  await waitFor(() => expect(calls.filter((c) => c.method === 'DELETE')).toHaveLength(1))
  const loads = () => calls.filter((c) => c.method === 'GET' && c.path === '/api/me/cli-accounts').length
  const before = loads()
  rememberLogin(1, 'second', 2)
  release()
  await act(() => new Promise((resolve) => setTimeout(resolve, 50)))
  expect(loads()).toBe(before)
})

test('only the first OpenCode account, or a free one, says it runs on the free models', async () => {
  fake({
    'GET /api/me/cli-accounts': () =>
      list(
        account('opencode', 1, { state: 'connected', auth_method: 'free' }),
        account('opencode-2', 2, { state: 'disconnected' }),
      ),
  })
  render(<CliAccountsTab />)
  const free = /Free models, no key needed/
  const first = await screen.findByRole('region', { name: 'OpenCode' })
  expect(within(first).getByText(free)).toBeTruthy()
  const regions = screen
    .getAllByRole('region')
    .filter((r) => r !== first && /OpenCode/.test(r.getAttribute('aria-label') ?? ''))
  expect(regions).toHaveLength(1)
  expect(within(regions[0] as HTMLElement).queryByText(free)).toBeNull()
})
