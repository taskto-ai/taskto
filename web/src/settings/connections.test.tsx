// @vitest-environment jsdom
import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { afterEach, expect, test, vi } from 'vitest'
import type { Me } from '../api'
import type { IntegrationConnectionStatus } from '../api.gen'
import { rememberLogin } from '../offline/pendingSignOut'
import { beginSession, resetSession } from '../session'
import { type Call, fakeFetch } from '../test/fakes'
import { readLocale } from '../test/locales'
import { ConnectionsTab, consentAddress } from './ConnectionsTab'
import { SettingsPage } from './SettingsPage'

afterEach(() => {
  cleanup()
  resetSession()
  vi.unstubAllGlobals()
})

const status = (over: Partial<IntegrationConnectionStatus> = {}): IntegrationConnectionStatus => ({
  state: 'disconnected',
  account: '',
  managed_available: false,
  custom_available: true,
  ...over,
})

const spaces = {
  'GET /api/workspaces/1/spaces': { body: { spaces: [{ id: 2 }] } },
  'GET /api/workspaces/1/spaces/2/integrations': {
    body: { integrations: [{ id: 7, display_name: 'Work Drive', kind: 'files', status: 'active' }] },
  },
}
const statusPath = 'GET /api/workspaces/1/integrations/7/connection'
const startPath = 'POST /api/workspaces/1/integrations/7/managed-connect'
const finishPath = (handoff: string) => `POST /api/workspaces/1/integrations/7/managed-connect/${handoff}/finish`
const consent = 'https://accounts.google.com/o/oauth2/v2/auth?n=1'

const count = (calls: Call[], method: string, path: string) =>
  calls.filter((c) => c.method === method && c.path === path).length

const rowOf = async () => {
  const row = (await screen.findByText('Work Drive')).closest('li')
  if (!row) throw new Error('missing connection row')
  return row
}

test.each([
  ['managed', ['drive.readonly'], 'Managed Google sign-in'],
  ['custom', ['drive.readonly', 'openid', 'email'], 'Workspace Google app'],
] as const)(
  'shows only the grants saved for a %s Drive connection, even without an account label',
  async (source, scopes, label) => {
    fakeFetch({
      ...spaces,
      [statusPath]: {
        body: status({ state: 'connected', drive_source: source, drive_scopes: [...scopes, 'unknown'] }),
      },
    })
    render(<ConnectionsTab workspace={1} />)
    const row = await rowOf()
    expect(await within(row).findByText(label)).toBeTruthy()
    expect(row.textContent).toContain('Read-only Drive files (drive.readonly)')
    expect(row.textContent?.includes('Google identity (openid)')).toBe(source === 'custom')
    expect(row.textContent?.includes('Email address (email)')).toBe(source === 'custom')
    expect(row.textContent).not.toContain('unknown')
  },
)

test('shows only the caller status for each available source, with the account of a connection', async () => {
  fakeFetch({
    'GET /api/workspaces/1/spaces': { body: { spaces: [{ id: 2 }] } },
    'GET /api/workspaces/1/spaces/2/integrations': {
      body: {
        integrations: [
          { id: 7, display_name: 'Work Drive', kind: 'files', status: 'active' },
          { id: 8, display_name: 'Other Drive', kind: 'files', status: 'active' },
        ],
      },
    },
    [statusPath]: { body: status({ state: 'connected', account: 'me@example.com' }) },
    'GET /api/workspaces/1/integrations/8/connection': { body: status({ state: 'reconnect' }) },
  })
  render(<ConnectionsTab workspace={1} />)
  const connected = (await screen.findByText('Work Drive')).closest('li')
  const expired = (await screen.findByText('Other Drive')).closest('li')
  if (!connected || !expired) throw new Error('missing connection row')
  expect(await within(connected).findByText('Google account me@example.com')).toBeTruthy()
  expect(await within(expired).findByRole('button', { name: 'Reconnect Google Drive' })).toBeTruthy()
  expect(within(connected).queryByRole('button')).toBeNull()
  expect(within(expired).queryByText(/Google account/)).toBeNull()
})

test('labels the attached account and the reconnect button of a Microsoft connection as Microsoft, never Google', async () => {
  fakeFetch({
    'GET /api/workspaces/1/spaces': { body: { spaces: [{ id: 2 }] } },
    'GET /api/workspaces/1/spaces/2/integrations': {
      body: {
        integrations: [
          { id: 7, display_name: 'Work Drive', kind: 'files', provider: 'microsoft_files', status: 'active' },
          { id: 8, display_name: 'Other Drive', kind: 'files', provider: 'microsoft_files', status: 'active' },
        ],
      },
    },
    [statusPath]: { body: status({ state: 'connected', account: 'me@example.com' }) },
    'GET /api/workspaces/1/integrations/8/connection': { body: status({ state: 'reconnect' }) },
  })
  render(<ConnectionsTab workspace={1} />)
  const connected = (await screen.findByText('Work Drive')).closest('li')
  const expired = (await screen.findByText('Other Drive')).closest('li')
  if (!connected || !expired) throw new Error('missing connection row')
  expect(await within(connected).findByText('Microsoft account me@example.com')).toBeTruthy()
  expect(within(connected).queryByText(/Google/)).toBeNull()
  expect(await within(expired).findByRole('button', { name: 'Reconnect Microsoft Files' })).toBeTruthy()
  expect(within(expired).queryByText(/Google/)).toBeNull()
})

test('shows loading for source and status requests and lets users connect when status fails', async () => {
  let revealSources!: (value: { body: unknown }) => void
  let rejectStatus!: (value: { status: number; body: unknown }) => void
  fakeFetch({
    'GET /api/workspaces/1/spaces': () =>
      new Promise((resolve) => {
        revealSources = resolve
      }),
    'GET /api/workspaces/1/spaces/2/integrations': {
      body: { integrations: [{ id: 7, display_name: 'Work Drive', kind: 'files', status: 'active' }] },
    },
    [statusPath]: () =>
      new Promise((resolve) => {
        rejectStatus = resolve
      }),
  })
  render(<ConnectionsTab workspace={1} />)
  expect(screen.getByRole('status').getAttribute('aria-busy')).toBe('true')
  await act(async () => revealSources({ body: { spaces: [{ id: 2 }] } }))
  const row = await rowOf()
  expect(within(row).getByRole('status').textContent).toContain('Loading')
  await act(async () => rejectStatus({ status: 503, body: { error: 'Status unavailable' } }))
  expect(within(row).queryByRole('status')).toBeNull()
  expect(within(row).getByRole('button', { name: 'Connect Google Drive' })).toBeTruthy()
})

test('offers the way the integration allows and nothing else', async () => {
  fakeFetch({ ...spaces, [statusPath]: { body: status({ managed_available: true, custom_available: false }) } })
  render(<ConnectionsTab workspace={1} />)
  const row = await rowOf()
  expect(await within(row).findByRole('button', { name: 'Sign in with Google' })).toBeTruthy()
  expect(within(row).queryByRole('button', { name: 'Connect Google Drive' })).toBeNull()
  cleanup()
  fakeFetch({ ...spaces, [statusPath]: { body: status({ managed_available: false, custom_available: true }) } })
  render(<ConnectionsTab workspace={1} />)
  const own = await rowOf()
  expect(await within(own).findByRole('button', { name: 'Connect Google Drive' })).toBeTruthy()
  expect(within(own).queryByRole('button', { name: 'Sign in with Google' })).toBeNull()
  cleanup()
  fakeFetch({ ...spaces, [statusPath]: { body: status({ managed_available: false, custom_available: false }) } })
  render(<ConnectionsTab workspace={1} />)
  const none = await rowOf()
  expect(await within(none).findByText(/Ask an admin to set up Google sign-in/)).toBeTruthy()
  expect(within(none).queryByRole('button')).toBeNull()
})

test('a member signs in, confirms, and then sees the account that was attached', async () => {
  let connected = false
  let answers = 0
  const calls = fakeFetch({
    ...spaces,
    [statusPath]: () => ({
      body: connected
        ? status({ state: 'connected', account: 'picked@example.com', managed_available: true })
        : status({ managed_available: true, custom_available: false }),
    }),
    [startPath]: { body: { handoff: 'h1', url: consent } },
    [finishPath('h1')]: () => {
      answers += 1
      if (answers === 1) return { status: 202, body: { state: 'pending' } }
      connected = true
      return { body: { state: 'connected' } }
    },
  })
  render(<ConnectionsTab workspace={1} />)
  const row = await rowOf()
  const start = await within(row).findByRole('button', { name: 'Sign in with Google' })
  fireEvent.click(start)
  fireEvent.click(start)
  const link = (await within(row).findByRole('link', { name: 'Open Google' })) as HTMLAnchorElement
  expect(link.href).toBe(consent)
  expect(link.target).toBe('_blank')
  expect(link.rel).toContain('noopener')
  expect(link.rel).toContain('noreferrer')
  expect(count(calls, 'POST', '/api/workspaces/1/integrations/7/managed-connect')).toBe(1)
  expect(count(calls, 'POST', '/api/workspaces/1/integrations/7/managed-connect/h1/finish')).toBe(0)
  const confirm = within(row).getByRole('button', { name: 'I have signed in' })
  fireEvent.click(confirm)
  expect(await within(row).findByText(/hasn’t reported back yet/)).toBeTruthy()
  expect(within(row).getByRole('link', { name: 'Open Google' })).toBeTruthy()
  fireEvent.click(within(row).getByRole('button', { name: 'I have signed in' }))
  expect(await within(row).findByText('Google account picked@example.com')).toBeTruthy()
  expect(within(row).queryByRole('link', { name: 'Open Google' })).toBeNull()
  expect(count(calls, 'POST', '/api/workspaces/1/integrations/7/managed-connect/h1/finish')).toBe(2)
})

test('a confirm is sent once however many times it is pressed', async () => {
  let release!: (value: { body: unknown }) => void
  const calls = fakeFetch({
    ...spaces,
    [statusPath]: { body: status({ managed_available: true, custom_available: false }) },
    [startPath]: { body: { handoff: 'h1', url: consent } },
    [finishPath('h1')]: () =>
      new Promise((resolve) => {
        release = resolve
      }),
  })
  render(<ConnectionsTab workspace={1} />)
  const row = await rowOf()
  fireEvent.click(await within(row).findByRole('button', { name: 'Sign in with Google' }))
  const confirm = await within(row).findByRole('button', { name: 'I have signed in' })
  fireEvent.click(confirm)
  fireEvent.click(confirm)
  await waitFor(() =>
    expect(count(calls, 'POST', '/api/workspaces/1/integrations/7/managed-connect/h1/finish')).toBe(1),
  )
  await act(async () => release({ body: { state: 'connected' } }))
  expect(count(calls, 'POST', '/api/workspaces/1/integrations/7/managed-connect/h1/finish')).toBe(1)
})

test('an address that is not https is never offered', async () => {
  for (const url of [
    'http://accounts.google.com/auth',
    'javascript:alert(1)',
    'https://user:pass@accounts.google.com/',
    'not a url',
  ]) {
    fakeFetch({
      ...spaces,
      [statusPath]: { body: status({ managed_available: true, custom_available: false }) },
      [startPath]: { body: { handoff: 'h1', url } },
    })
    render(<ConnectionsTab workspace={1} />)
    const row = await rowOf()
    fireEvent.click(await within(row).findByRole('button', { name: 'Sign in with Google' }))
    expect(await within(row).findByText(/wasn’t a secure web address/)).toBeTruthy()
    expect(within(row).queryByRole('link', { name: 'Open Google' })).toBeNull()
    expect(within(row).queryByRole('button', { name: 'I have signed in' })).toBeNull()
    cleanup()
  }
})

test('a refused confirm ends the attempt, says why, and a new attempt starts without a reload', async () => {
  let handoff = 0
  const calls = fakeFetch({
    ...spaces,
    [statusPath]: { body: status({ managed_available: true, custom_available: false }) },
    [startPath]: () => {
      handoff += 1
      return { body: { handoff: `h${handoff}`, url: consent } }
    },
    [finishPath('h1')]: { status: 400, body: { error: 'expired', code: 'integration_oauth_state' } },
    [finishPath('h2')]: { body: { state: 'connected' } },
  })
  render(<ConnectionsTab workspace={1} />)
  const row = await rowOf()
  fireEvent.click(await within(row).findByRole('button', { name: 'Sign in with Google' }))
  fireEvent.click(await within(row).findByRole('button', { name: 'I have signed in' }))
  expect(await within(row).findByText('This connection attempt expired or is invalid.')).toBeTruthy()
  expect(within(row).queryByRole('button', { name: 'I have signed in' })).toBeNull()
  expect(count(calls, 'GET', '/api/workspaces/1/integrations/7/connection')).toBe(2)
  fireEvent.click(await within(row).findByRole('button', { name: 'Sign in with Google' }))
  expect(within(row).queryByText('This connection attempt expired or is invalid.')).toBeNull()
  fireEvent.click(await within(row).findByRole('button', { name: 'I have signed in' }))
  await waitFor(() =>
    expect(count(calls, 'POST', '/api/workspaces/1/integrations/7/managed-connect/h2/finish')).toBe(1),
  )
})

test('a confirm refused for the server credential keeps the attempt and finishes once the credential is fixed', async () => {
  let connected = false
  let answers = 0
  const calls = fakeFetch({
    ...spaces,
    [statusPath]: () => ({
      body: connected
        ? status({ state: 'connected', account: 'picked@example.com', managed_available: true })
        : status({ managed_available: true, custom_available: false }),
    }),
    [startPath]: { body: { handoff: 'h1', url: consent } },
    [finishPath('h1')]: () => {
      answers += 1
      if (answers === 1)
        return { status: 409, body: { error: 'no credential', code: 'integration_managed_credential' } }
      connected = true
      return { body: { state: 'connected' } }
    },
  })
  render(<ConnectionsTab workspace={1} />)
  const row = await rowOf()
  fireEvent.click(await within(row).findByRole('button', { name: 'Sign in with Google' }))
  fireEvent.click(await within(row).findByRole('button', { name: 'I have signed in' }))
  expect(await within(row).findByText(/no accepted credential for the managed sign-in/)).toBeTruthy()
  fireEvent.click(await within(row).findByRole('button', { name: 'I have signed in' }))
  expect(await within(row).findByText('Google account picked@example.com')).toBeTruthy()
  expect(count(calls, 'POST', '/api/workspaces/1/integrations/7/managed-connect/h1/finish')).toBe(2)
  expect(count(calls, 'POST', '/api/workspaces/1/integrations/7/managed-connect')).toBe(1)
})

test('a start the broker cannot make says the provider did not answer, without naming payments', async () => {
  fakeFetch({
    ...spaces,
    [statusPath]: { body: status({ managed_available: true, custom_available: false }) },
    [startPath]: { status: 502, body: { error: 'down', code: 'integration_provider_unreachable' } },
  })
  render(<ConnectionsTab workspace={1} />)
  const row = await rowOf()
  fireEvent.click(await within(row).findByRole('button', { name: 'Sign in with Google' }))
  expect(await within(row).findByText('The provider didn’t answer. Try again in a few minutes.')).toBeTruthy()
  expect(within(row).queryByText(/payment/i)).toBeNull()
})

test('a start that answers after the person signed in as someone else opens nothing', async () => {
  beginSession(1)
  let release!: (value: { body: unknown }) => void
  fakeFetch({
    ...spaces,
    [statusPath]: { body: status({ managed_available: true, custom_available: false }) },
    [startPath]: () =>
      new Promise((resolve) => {
        release = resolve
      }),
  })
  render(<ConnectionsTab workspace={1} />)
  const row = await rowOf()
  fireEvent.click(await within(row).findByRole('button', { name: 'Sign in with Google' }))
  await waitFor(() => expect(release).toBeTypeOf('function'))
  act(() => beginSession(2))
  await act(async () => release({ body: { handoff: 'h1', url: consent } }))
  expect(within(row).queryByRole('link', { name: 'Open Google' })).toBeNull()
  expect(within(row).queryByRole('button', { name: 'I have signed in' })).toBeNull()
})

test('a confirm pressed after the person signed in as someone else sends nothing', async () => {
  beginSession(1)
  const calls = fakeFetch({
    ...spaces,
    [statusPath]: { body: status({ managed_available: true, custom_available: false }) },
    [startPath]: { body: { handoff: 'h1', url: consent } },
    [finishPath('h1')]: { body: { state: 'connected' } },
  })
  render(<ConnectionsTab workspace={1} />)
  const row = await rowOf()
  fireEvent.click(await within(row).findByRole('button', { name: 'Sign in with Google' }))
  const confirm = await within(row).findByRole('button', { name: 'I have signed in' })
  act(() => beginSession(2))
  fireEvent.click(confirm)
  expect(count(calls, 'POST', '/api/workspaces/1/integrations/7/managed-connect/h1/finish')).toBe(0)
  await waitFor(() => expect(within(row).queryByRole('button', { name: 'I have signed in' })).toBeNull())
})

test('a confirm that answers after the person signed in as someone else changes nothing', async () => {
  beginSession(1)
  let release!: (value: { body: unknown }) => void
  const calls = fakeFetch({
    ...spaces,
    [statusPath]: { body: status({ managed_available: true, custom_available: false }) },
    [startPath]: { body: { handoff: 'h1', url: consent } },
    [finishPath('h1')]: () =>
      new Promise((resolve) => {
        release = resolve
      }),
  })
  render(<ConnectionsTab workspace={1} />)
  const row = await rowOf()
  fireEvent.click(await within(row).findByRole('button', { name: 'Sign in with Google' }))
  fireEvent.click(await within(row).findByRole('button', { name: 'I have signed in' }))
  await waitFor(() => expect(release).toBeTypeOf('function'))
  act(() => beginSession(2))
  await act(async () => release({ body: { state: 'connected' } }))
  expect(count(calls, 'GET', '/api/workspaces/1/integrations/7/connection')).toBe(2)
  expect(await within(row).findByRole('button', { name: 'Sign in with Google' })).toBeTruthy()
  expect(within(row).queryByText('Connected')).toBeNull()
  expect(within(row).queryByRole('button', { name: 'I have signed in' })).toBeNull()
})

test('a status that answers after the person signed in as someone else is not shown', async () => {
  beginSession(1)
  let release!: (value: { body: unknown }) => void
  fakeFetch({
    ...spaces,
    [statusPath]: () =>
      new Promise((resolve) => {
        release = resolve
      }),
  })
  render(<ConnectionsTab workspace={1} />)
  const row = await rowOf()
  await waitFor(() => expect(release).toBeTypeOf('function'))
  act(() => beginSession(2))
  await act(async () =>
    release({ body: status({ state: 'connected', account: 'first@example.com', managed_available: true }) }),
  )
  expect(within(row).queryByText(/first@example.com/)).toBeNull()
  expect(within(row).getByRole('status').textContent).toContain('Loading')
})

test('a start that answers after another login of the same person began opens nothing and frees the row', async () => {
  beginSession(1)
  rememberLogin(1, 'login-a')
  let release!: (value: { body: unknown }) => void
  const calls = fakeFetch({
    ...spaces,
    [statusPath]: { body: status({ managed_available: true, custom_available: false }) },
    [startPath]: () =>
      new Promise((resolve) => {
        release = resolve
      }),
  })
  render(<ConnectionsTab workspace={1} />)
  const row = await rowOf()
  fireEvent.click(await within(row).findByRole('button', { name: 'Sign in with Google' }))
  await waitFor(() => expect(release).toBeTypeOf('function'))
  rememberLogin(1, 'login-b', Date.now() + 1000)
  await act(async () => release({ body: { handoff: 'h1', url: consent } }))
  expect(within(row).queryByRole('link', { name: 'Open Google' })).toBeNull()
  expect(await within(row).findByRole('button', { name: 'Sign in with Google' })).toBeTruthy()
  expect(count(calls, 'GET', '/api/workspaces/1/integrations/7/connection')).toBe(2)
})

test('a confirm pressed after another login of the same person began sends nothing', async () => {
  beginSession(1)
  rememberLogin(1, 'login-a')
  const calls = fakeFetch({
    ...spaces,
    [statusPath]: { body: status({ managed_available: true, custom_available: false }) },
    [startPath]: { body: { handoff: 'h1', url: consent } },
    [finishPath('h1')]: { body: { state: 'connected' } },
  })
  render(<ConnectionsTab workspace={1} />)
  const row = await rowOf()
  fireEvent.click(await within(row).findByRole('button', { name: 'Sign in with Google' }))
  const confirm = await within(row).findByRole('button', { name: 'I have signed in' })
  rememberLogin(1, 'login-b', Date.now() + 1000)
  fireEvent.click(confirm)
  expect(count(calls, 'POST', '/api/workspaces/1/integrations/7/managed-connect/h1/finish')).toBe(0)
  await waitFor(() => expect(within(row).queryByRole('button', { name: 'I have signed in' })).toBeNull())
})

test('an older status answer never replaces a newer one', async () => {
  const held: Array<(value: { status?: number; body: unknown }) => void> = []
  fakeFetch({
    ...spaces,
    [statusPath]: () =>
      new Promise((resolve) => {
        held.push(resolve)
      }),
  })
  render(<ConnectionsTab workspace={1} />)
  const row = await rowOf()
  await waitFor(() => expect(held).toHaveLength(1))
  await act(async () => held[0]({ status: 503, body: { error: 'down' } }))
  fireEvent.click(await within(row).findByRole('button', { name: 'Check again' }))
  await waitFor(() => expect(held).toHaveLength(2))
  fireEvent.click(within(row).getByRole('button', { name: 'Check again' }))
  await waitFor(() => expect(held).toHaveLength(3))
  await act(async () => held[2]({ body: status({ state: 'connected', account: 'new@example.com' }) }))
  await act(async () => held[1]({ body: status({ state: 'connected', account: 'old@example.com' }) }))
  expect(within(row).getByText(/new@example.com/)).toBeTruthy()
  expect(within(row).queryByText(/old@example.com/)).toBeNull()
})

test('a status that cannot be read can be read again', async () => {
  let answers = 0
  fakeFetch({
    ...spaces,
    [statusPath]: () => {
      answers += 1
      return answers === 1
        ? { status: 503, body: { error: 'down' } }
        : { body: status({ state: 'connected', account: 'me@example.com' }) }
    },
  })
  render(<ConnectionsTab workspace={1} />)
  const row = await rowOf()
  fireEvent.click(await within(row).findByRole('button', { name: 'Check again' }))
  expect(await within(row).findByText('Google account me@example.com')).toBeTruthy()
  expect(within(row).queryByRole('button', { name: 'Check again' })).toBeNull()
})

test('the status request names the person it is for', async () => {
  beginSession(5)
  const calls = fakeFetch({ ...spaces, [statusPath]: { body: status() } })
  render(<ConnectionsTab workspace={1} />)
  await rowOf()
  await waitFor(() => expect(count(calls, 'GET', '/api/workspaces/1/integrations/7/connection')).toBe(1))
  const call = calls.find((c) => c.path === '/api/workspaces/1/integrations/7/connection')
  expect(call?.headers['x-taskto-expected-user']).toBe('5')
})

test('a first status answer discarded because the login changed is read again for the new login', async () => {
  beginSession(1)
  rememberLogin(1, 'login-a')
  const held: Array<(value: { body: unknown }) => void> = []
  const calls = fakeFetch({
    ...spaces,
    [statusPath]: () =>
      new Promise((resolve) => {
        held.push(resolve)
      }),
  })
  render(<ConnectionsTab workspace={1} />)
  const row = await rowOf()
  await waitFor(() => expect(held).toHaveLength(1))
  rememberLogin(1, 'login-b', Date.now() + 1000)
  await act(async () => held[0]({ body: status({ state: 'connected', account: 'first@example.com' }) }))
  await waitFor(() => expect(held).toHaveLength(2))
  expect(within(row).queryByText(/first@example.com/)).toBeNull()
  await act(async () => held[1]({ body: status({ state: 'connected', account: 'second@example.com' }) }))
  expect(await within(row).findByText(/second@example.com/)).toBeTruthy()
  expect(count(calls, 'GET', '/api/workspaces/1/integrations/7/connection')).toBe(2)
})

const heldStatuses = () => {
  const held: Array<(value: { status?: number; body: unknown }) => void> = []
  const route = () =>
    new Promise<{ status?: number; body: unknown }>((resolve) => {
      held.push(resolve)
    })
  return { held, route }
}

test('a status failure that answers after another login of the same person began shows no error and is read again', async () => {
  beginSession(1)
  rememberLogin(1, 'login-a')
  const { held, route } = heldStatuses()
  fakeFetch({ ...spaces, [statusPath]: route })
  render(<ConnectionsTab workspace={1} />)
  const row = await rowOf()
  await waitFor(() => expect(held).toHaveLength(1))
  rememberLogin(1, 'login-b', Date.now() + 1000)
  await act(async () => held[0]({ status: 503, body: { error: 'down' } }))
  await waitFor(() => expect(held).toHaveLength(2))
  expect(within(row).queryByRole('button', { name: 'Check again' })).toBeNull()
  expect(within(row).queryByText(/the service is unavailable/)).toBeNull()
  await act(async () => held[1]({ body: status({ state: 'connected', account: 'second@example.com' }) }))
  expect(await within(row).findByText(/second@example.com/)).toBeTruthy()
})

test('a start refused after another login of the same person began shows no error and frees the row', async () => {
  beginSession(1)
  rememberLogin(1, 'login-a')
  let release!: (value: { status: number; body: unknown }) => void
  const calls = fakeFetch({
    ...spaces,
    [statusPath]: { body: status({ managed_available: true, custom_available: false }) },
    [startPath]: () =>
      new Promise((resolve) => {
        release = resolve
      }),
  })
  render(<ConnectionsTab workspace={1} />)
  const row = await rowOf()
  fireEvent.click(await within(row).findByRole('button', { name: 'Sign in with Google' }))
  await waitFor(() => expect(release).toBeTypeOf('function'))
  rememberLogin(1, 'login-b', Date.now() + 1000)
  await act(async () => release({ status: 400, body: { error: 'expired', code: 'integration_oauth_state' } }))
  expect(within(row).queryByText('This connection attempt expired or is invalid.')).toBeNull()
  expect(await within(row).findByRole('button', { name: 'Sign in with Google' })).toBeTruthy()
  expect(count(calls, 'GET', '/api/workspaces/1/integrations/7/connection')).toBe(2)
})

test('a confirm refused after another login of the same person began shows no error and frees the row', async () => {
  beginSession(1)
  rememberLogin(1, 'login-a')
  let release!: (value: { status: number; body: unknown }) => void
  const calls = fakeFetch({
    ...spaces,
    [statusPath]: { body: status({ managed_available: true, custom_available: false }) },
    [startPath]: { body: { handoff: 'h1', url: consent } },
    [finishPath('h1')]: () =>
      new Promise((resolve) => {
        release = resolve
      }),
  })
  render(<ConnectionsTab workspace={1} />)
  const row = await rowOf()
  fireEvent.click(await within(row).findByRole('button', { name: 'Sign in with Google' }))
  fireEvent.click(await within(row).findByRole('button', { name: 'I have signed in' }))
  await waitFor(() => expect(release).toBeTypeOf('function'))
  rememberLogin(1, 'login-b', Date.now() + 1000)
  await act(async () => release({ status: 400, body: { error: 'expired', code: 'integration_oauth_state' } }))
  expect(within(row).queryByText('This connection attempt expired or is invalid.')).toBeNull()
  expect(await within(row).findByRole('button', { name: 'Sign in with Google' })).toBeTruthy()
  expect(count(calls, 'GET', '/api/workspaces/1/integrations/7/connection')).toBe(2)
})

test('an older status failure never replaces a newer answer', async () => {
  const { held, route } = heldStatuses()
  fakeFetch({ ...spaces, [statusPath]: route })
  render(<ConnectionsTab workspace={1} />)
  const row = await rowOf()
  await waitFor(() => expect(held).toHaveLength(1))
  await act(async () => held[0]({ status: 503, body: { error: 'down' } }))
  fireEvent.click(await within(row).findByRole('button', { name: 'Check again' }))
  await waitFor(() => expect(held).toHaveLength(2))
  fireEvent.click(within(row).getByRole('button', { name: 'Check again' }))
  await waitFor(() => expect(held).toHaveLength(3))
  await act(async () => held[2]({ body: status({ state: 'connected', account: 'new@example.com' }) }))
  await act(async () => held[1]({ status: 503, body: { error: 'older failure' } }))
  expect(within(row).getByText(/new@example.com/)).toBeTruthy()
  expect(within(row).queryByText(/older failure/)).toBeNull()
  expect(within(row).queryByRole('button', { name: 'Check again' })).toBeNull()
})

test('the Open Google link does nothing once another login of the same person began', async () => {
  beginSession(1)
  rememberLogin(1, 'login-a')
  const calls = fakeFetch({
    ...spaces,
    [statusPath]: { body: status({ managed_available: true, custom_available: false }) },
    [startPath]: { body: { handoff: 'h1', url: consent } },
  })
  render(<ConnectionsTab workspace={1} />)
  const row = await rowOf()
  fireEvent.click(await within(row).findByRole('button', { name: 'Sign in with Google' }))
  const link = await within(row).findByRole('link', { name: 'Open Google' })
  expect(fireEvent.click(link)).toBe(true)
  rememberLogin(1, 'login-b', Date.now() + 1000)
  expect(fireEvent.click(link)).toBe(false)
  await waitFor(() => expect(within(row).queryByRole('link', { name: 'Open Google' })).toBeNull())
  expect(await within(row).findByRole('button', { name: 'Sign in with Google' })).toBeTruthy()
  expect(count(calls, 'GET', '/api/workspaces/1/integrations/7/connection')).toBe(2)
})

test('a middle click on the Open Google link does nothing once another login of the same person began', async () => {
  beginSession(1)
  rememberLogin(1, 'login-a')
  fakeFetch({
    ...spaces,
    [statusPath]: { body: status({ managed_available: true, custom_available: false }) },
    [startPath]: { body: { handoff: 'h1', url: consent } },
  })
  render(<ConnectionsTab workspace={1} />)
  const row = await rowOf()
  fireEvent.click(await within(row).findByRole('button', { name: 'Sign in with Google' }))
  const link = await within(row).findByRole('link', { name: 'Open Google' })
  const middle = () => fireEvent(link, new MouseEvent('auxclick', { bubbles: true, cancelable: true, button: 1 }))
  expect(middle()).toBe(true)
  rememberLogin(1, 'login-b', Date.now() + 1000)
  expect(middle()).toBe(false)
  await waitFor(() => expect(within(row).queryByRole('link', { name: 'Open Google' })).toBeNull())
})

const heldConfirmOfAnOlderLogin = async (answer: { status?: number; body: unknown }) => {
  beginSession(1)
  rememberLogin(1, 'login-a')
  let release!: (value: { status?: number; body: unknown }) => void
  let starts = 0
  const calls = fakeFetch({
    ...spaces,
    [statusPath]: { body: status({ managed_available: true, custom_available: false }) },
    [startPath]: () => {
      starts += 1
      return { body: { handoff: `h${starts}`, url: consent } }
    },
    [finishPath('h1')]: () =>
      new Promise((resolve) => {
        release = resolve
      }),
  })
  render(<ConnectionsTab workspace={1} />)
  const row = await rowOf()
  fireEvent.click(await within(row).findByRole('button', { name: 'Sign in with Google' }))
  const link = await within(row).findByRole('link', { name: 'Open Google' })
  fireEvent.click(await within(row).findByRole('button', { name: 'I have signed in' }))
  await waitFor(() =>
    expect(count(calls, 'POST', '/api/workspaces/1/integrations/7/managed-connect/h1/finish')).toBe(1),
  )
  rememberLogin(1, 'login-b', Date.now() + 1000)
  const middle = fireEvent(link, new MouseEvent('auxclick', { bubbles: true, cancelable: true, button: 1 }))
  expect(middle).toBe(false)
  const again = await within(row).findByRole('button', { name: /Sign in with Google/ })
  return { row, calls, again, settle: () => act(async () => release(answer)), starts: () => starts }
}

test('a stale link clicked while the older confirm is pending keeps the row busy, so no second attempt can start', async () => {
  const { row, calls, again, settle, starts } = await heldConfirmOfAnOlderLogin({
    status: 400,
    body: { error: 'expired', code: 'integration_oauth_state' },
  })
  expect(again.getAttribute('aria-busy')).toBe('true')
  fireEvent.click(again)
  expect(starts()).toBe(1)
  expect(count(calls, 'POST', '/api/workspaces/1/integrations/7/managed-connect')).toBe(1)
  await settle()
  await waitFor(() =>
    expect(within(row).getByRole('button', { name: 'Sign in with Google' }).getAttribute('aria-busy')).toBeNull(),
  )
  expect(within(row).queryByRole('link', { name: 'Open Google' })).toBeNull()
  expect(within(row).queryByText(expired)).toBeNull()
})

test('a newer login starts its attempt once the older confirm has settled, and nothing erases it', async () => {
  const { row, calls, settle, starts } = await heldConfirmOfAnOlderLogin({ body: { state: 'connected' } })
  await settle()
  await waitFor(() =>
    expect(within(row).getByRole('button', { name: 'Sign in with Google' }).getAttribute('aria-busy')).toBeNull(),
  )
  fireEvent.click(within(row).getByRole('button', { name: 'Sign in with Google' }))
  expect(await within(row).findByRole('link', { name: 'Open Google' })).toBeTruthy()
  expect(starts()).toBe(2)
  expect(within(row).getByRole('button', { name: 'I have signed in' })).toBeTruthy()
  expect(count(calls, 'POST', '/api/workspaces/1/integrations/7/managed-connect/h1/finish')).toBe(1)
})

test('a status discarded because the login changed leaves the attempt of the newer login alone', async () => {
  beginSession(1)
  rememberLogin(1, 'login-a')
  const { held, route } = heldStatuses()
  let starts = 0
  fakeFetch({
    ...spaces,
    [statusPath]: route,
    [startPath]: () => {
      starts += 1
      return { body: { handoff: `h${starts}`, url: consent } }
    },
    [finishPath('h1')]: { body: { state: 'connected' } },
  })
  render(<ConnectionsTab workspace={1} />)
  const row = await rowOf()
  await waitFor(() => expect(held).toHaveLength(1))
  await act(async () =>
    held[0]({ body: status({ state: 'connected', account: 'old@example.com', managed_available: true }) }),
  )
  fireEvent.click(await within(row).findByRole('button', { name: 'Use another Google account' }))
  fireEvent.click(await within(row).findByRole('button', { name: 'I have signed in' }))
  await waitFor(() => expect(held).toHaveLength(2))
  rememberLogin(1, 'login-b', Date.now() + 1000)
  fireEvent.click(await within(row).findByRole('button', { name: 'Use another Google account' }))
  await waitFor(() => expect(starts).toBe(2))
  expect(await within(row).findByRole('link', { name: 'Open Google' })).toBeTruthy()
  await act(async () =>
    held[1]({ body: status({ state: 'connected', account: 'late@example.com', managed_available: true }) }),
  )
  await waitFor(() => expect(held).toHaveLength(3))
  expect(within(row).queryByText(/old@example.com/)).toBeNull()
  expect(within(row).queryByText(/late@example.com/)).toBeNull()
  expect(within(row).getByRole('link', { name: 'Open Google' })).toBeTruthy()
  expect(within(row).getByRole('button', { name: 'I have signed in' })).toBeTruthy()
})

const heldReadAfterAConfirm = async (secondStart: (n: number) => { status?: number; body: unknown }) => {
  beginSession(1)
  rememberLogin(1, 'login-a')
  const { held, route } = heldStatuses()
  let starts = 0
  fakeFetch({
    ...spaces,
    [statusPath]: route,
    [startPath]: () => {
      starts += 1
      return starts === 1 ? { body: { handoff: 'h1', url: consent } } : secondStart(starts)
    },
    [finishPath('h1')]: { body: { state: 'connected' } },
  })
  render(<ConnectionsTab workspace={1} />)
  const row = await rowOf()
  await waitFor(() => expect(held).toHaveLength(1))
  await act(async () =>
    held[0]({ body: status({ state: 'connected', account: 'a@example.com', managed_available: true }) }),
  )
  fireEvent.click(await within(row).findByRole('button', { name: 'Use another Google account' }))
  fireEvent.click(await within(row).findByRole('button', { name: 'I have signed in' }))
  await waitFor(() => expect(held).toHaveLength(2))
  const another = () => within(row).findByRole('button', { name: 'Use another Google account' })
  const release = () =>
    act(async () =>
      held[1]({ body: status({ state: 'connected', account: 'b@example.com', managed_available: true }) }),
    )
  return { row, another, release, held }
}

const refusedStart = () => ({ status: 400, body: { error: 'expired', code: 'integration_oauth_state' } })
const badAddress = /The sign-in address wasn’t a secure web address/
const expired = 'This connection attempt expired or is invalid.'

test('a status discarded because the login changed clears the open attempt of the older login', async () => {
  const { row, another, release, held } = await heldReadAfterAConfirm((n) => ({
    body: { handoff: `h${n}`, url: consent },
  }))
  fireEvent.click(await another())
  expect(await within(row).findByRole('link', { name: 'Open Google' })).toBeTruthy()
  rememberLogin(1, 'login-b', Date.now() + 1000)
  await release()
  await waitFor(() => expect(held).toHaveLength(3))
  expect(within(row).queryByRole('link', { name: 'Open Google' })).toBeNull()
  expect(within(row).queryByRole('button', { name: 'I have signed in' })).toBeNull()
})

test('a status discarded because the login changed clears the error of the older login', async () => {
  const { row, another, release, held } = await heldReadAfterAConfirm(refusedStart)
  fireEvent.click(await another())
  expect(await within(row).findByText(expired)).toBeTruthy()
  rememberLogin(1, 'login-b', Date.now() + 1000)
  await release()
  await waitFor(() => expect(held).toHaveLength(3))
  expect(within(row).queryByText(expired)).toBeNull()
})

test('a status discarded because the login changed keeps the error of the newer login', async () => {
  const { row, another, release, held } = await heldReadAfterAConfirm(refusedStart)
  rememberLogin(1, 'login-b', Date.now() + 1000)
  fireEvent.click(await another())
  expect(await within(row).findByText(expired)).toBeTruthy()
  await release()
  await waitFor(() => expect(held).toHaveLength(3))
  expect(within(row).getByText(expired)).toBeTruthy()
})

test('a status discarded because the login changed clears the bad address notice of the older login', async () => {
  const { row, another, release, held } = await heldReadAfterAConfirm(() => ({
    body: { handoff: 'h2', url: 'http://accounts.example/auth' },
  }))
  fireEvent.click(await another())
  expect(await within(row).findByText(badAddress)).toBeTruthy()
  rememberLogin(1, 'login-b', Date.now() + 1000)
  await release()
  await waitFor(() => expect(held).toHaveLength(3))
  expect(within(row).queryByText(badAddress)).toBeNull()
})

test('a status discarded because the login changed keeps the bad address notice of the newer login', async () => {
  const { row, another, release, held } = await heldReadAfterAConfirm(() => ({
    body: { handoff: 'h2', url: 'http://accounts.example/auth' },
  }))
  rememberLogin(1, 'login-b', Date.now() + 1000)
  fireEvent.click(await another())
  expect(await within(row).findByText(badAddress)).toBeTruthy()
  await release()
  await waitFor(() => expect(held).toHaveLength(3))
  expect(within(row).getByText(badAddress)).toBeTruthy()
})

test('a status discarded because the login changed clears what the row showed before it is read again', async () => {
  beginSession(1)
  rememberLogin(1, 'login-a')
  const { held, route } = heldStatuses()
  fakeFetch({
    ...spaces,
    [statusPath]: route,
    [startPath]: { body: { handoff: 'h1', url: consent } },
    [finishPath('h1')]: { body: { state: 'connected' } },
  })
  render(<ConnectionsTab workspace={1} />)
  const row = await rowOf()
  await waitFor(() => expect(held).toHaveLength(1))
  await act(async () =>
    held[0]({ body: status({ state: 'connected', account: 'old@example.com', managed_available: true }) }),
  )
  fireEvent.click(await within(row).findByRole('button', { name: 'Use another Google account' }))
  fireEvent.click(await within(row).findByRole('button', { name: 'I have signed in' }))
  await waitFor(() => expect(held).toHaveLength(2))
  expect(within(row).getByText(/old@example.com/)).toBeTruthy()
  rememberLogin(1, 'login-b', Date.now() + 1000)
  await act(async () =>
    held[1]({ body: status({ state: 'connected', account: 'late@example.com', managed_available: true }) }),
  )
  await waitFor(() => expect(held).toHaveLength(3))
  expect(within(row).queryByText(/old@example.com/)).toBeNull()
  expect(within(row).queryByText(/late@example.com/)).toBeNull()
  expect(within(row).getByRole('status').textContent).toContain('Loading')
})

test('a notice that the sign-in is not reported yet belongs to its attempt and is gone when another is started', async () => {
  let starts = 0
  fakeFetch({
    ...spaces,
    [statusPath]: { body: status({ managed_available: true, custom_available: false }) },
    [startPath]: () => {
      starts += 1
      return { body: { handoff: `h${starts}`, url: consent } }
    },
    [finishPath('h1')]: { status: 202, body: { state: 'pending' } },
    [finishPath('h2')]: { status: 202, body: { state: 'pending' } },
  })
  render(<ConnectionsTab workspace={1} />)
  const row = await rowOf()
  fireEvent.click(await within(row).findByRole('button', { name: 'Sign in with Google' }))
  fireEvent.click(await within(row).findByRole('button', { name: 'I have signed in' }))
  expect(await within(row).findByText(/hasn’t reported back yet/)).toBeTruthy()
  fireEvent.click(within(row).getByRole('button', { name: 'Cancel' }))
  fireEvent.click(await within(row).findByRole('button', { name: 'Sign in with Google' }))
  expect(await within(row).findByRole('link', { name: 'Open Google' })).toBeTruthy()
  expect(starts).toBe(2)
  expect(within(row).getByRole('button', { name: 'I have signed in' })).toBeTruthy()
  expect(within(row).queryByText(/hasn’t reported back yet/)).toBeNull()
  fireEvent.click(within(row).getByRole('button', { name: 'I have signed in' }))
  expect(await within(row).findByText(/hasn’t reported back yet/)).toBeTruthy()
})

const secondFinish = '/api/workspaces/1/integrations/7/managed-connect/h2/finish'
test('a status discarded because the login changed leaves a confirm of the newer login busy and sends it once', async () => {
  beginSession(1)
  rememberLogin(1, 'login-a')
  const { held, route } = heldStatuses()
  let starts = 0
  const calls = fakeFetch({
    ...spaces,
    [statusPath]: route,
    [startPath]: () => {
      starts += 1
      return { body: { handoff: `h${starts}`, url: consent } }
    },
    [finishPath('h1')]: { body: { state: 'connected' } },
    [finishPath('h2')]: () => new Promise(() => {}),
  })
  render(<ConnectionsTab workspace={1} />)
  const row = await rowOf()
  await waitFor(() => expect(held).toHaveLength(1))
  await act(async () =>
    held[0]({ body: status({ state: 'connected', account: 'a@example.com', managed_available: true }) }),
  )
  fireEvent.click(await within(row).findByRole('button', { name: 'Use another Google account' }))
  fireEvent.click(await within(row).findByRole('button', { name: 'I have signed in' }))
  await waitFor(() => expect(held).toHaveLength(2))
  rememberLogin(1, 'login-b', Date.now() + 1000)
  fireEvent.click(await within(row).findByRole('button', { name: 'Use another Google account' }))
  fireEvent.click(await within(row).findByRole('button', { name: 'I have signed in' }))
  await waitFor(() => expect(count(calls, 'POST', secondFinish)).toBe(1))
  await act(async () =>
    held[1]({ body: status({ state: 'connected', account: 'late@example.com', managed_available: true }) }),
  )
  await waitFor(() => expect(held).toHaveLength(3))
  const confirm = within(row).getByRole('button', { name: /I have signed in/ })
  expect(confirm.getAttribute('aria-busy')).toBe('true')
  fireEvent.click(confirm)
  expect(count(calls, 'POST', secondFinish)).toBe(1)
})

test('a status failure discarded because the login changed clears the error and its retry button before it is read again', async () => {
  beginSession(1)
  rememberLogin(1, 'login-a')
  const { held, route } = heldStatuses()
  fakeFetch({ ...spaces, [statusPath]: route })
  render(<ConnectionsTab workspace={1} />)
  const row = await rowOf()
  await waitFor(() => expect(held).toHaveLength(1))
  await act(async () => held[0]({ status: 503, body: { error: 'down' } }))
  fireEvent.click(await within(row).findByRole('button', { name: 'Check again' }))
  await waitFor(() => expect(held).toHaveLength(2))
  expect(within(row).getByText(/the service is unavailable/)).toBeTruthy()
  rememberLogin(1, 'login-b', Date.now() + 1000)
  await act(async () => held[1]({ body: status({ managed_available: true, custom_available: false }) }))
  await waitFor(() => expect(held).toHaveLength(3))
  expect(within(row).queryByRole('button', { name: 'Check again' })).toBeNull()
  expect(within(row).queryByText(/the service is unavailable/)).toBeNull()
})

test('a consent address with a user name or a password alone is refused, and a plain https one is kept', () => {
  expect(consentAddress('https://user@accounts.google.com/auth')).toBeNull()
  expect(consentAddress('https://:secret@accounts.google.com/auth')).toBeNull()
  expect(consentAddress('http://accounts.google.com/auth')).toBeNull()
  expect(consentAddress(consent)).toBe(consent)
})

test('the error for a provider that does not answer names no payment in any language', () => {
  for (const file of ['en', 'pt-BR']) {
    const messages = readLocale(file)
    const text: string = messages.errors.integration_provider_unreachable
    expect(text, file).not.toMatch(/payment|pagamento/i)
  }
})

test('when the status cannot be read, both actions sit below the title so they wrap on a phone', async () => {
  let answers = 0
  fakeFetch({
    ...spaces,
    [statusPath]: () => {
      answers += 1
      return answers === 1
        ? { status: 503, body: { error: 'down' } }
        : { body: status({ state: 'connected', account: 'me@example.com' }) }
    },
  })
  render(<ConnectionsTab workspace={1} />)
  const row = await rowOf()
  const retry = await within(row).findByRole('button', { name: 'Check again' })
  expect(within(row).getByRole('button', { name: 'Connect Google Drive' })).toBeTruthy()
  expect(row.dataset.actionsBelow).toBe('true')
  fireEvent.click(retry)
  await within(row).findByText('Google account me@example.com')
  expect(row.dataset.actionsBelow).toBeUndefined()
})

const settingsMe: Me = {
  user: { id: 1, email: 'owner@example.com', name: 'Owner' },
  workspaces: [{ id: 1, name: 'Home', role: 'member' }],
  can_create_workspace: false,
  is_operator: false,
  has_password: true,
  password_login: true,
}

test('a member is told to ask an admin when no cloud files are available', async () => {
  fakeFetch({ 'GET /api/workspaces/1/spaces': { body: { spaces: [] } } })
  render(<SettingsPage me={settingsMe} workspace={{ id: 1, name: 'Home', role: 'member' }} tab="connections" />)
  expect(await screen.findByText(/Ask a workspace admin to set up Google Drive/)).toBeTruthy()
  expect(screen.queryByRole('link', { name: 'Open outside services' })).toBeNull()
})

test('an admin gets a link to outside services when no cloud files are available', async () => {
  fakeFetch({ 'GET /api/workspaces/1/spaces': { body: { spaces: [] } } })
  render(<SettingsPage me={settingsMe} workspace={{ id: 1, name: 'Home', role: 'admin' }} tab="connections" />)
  expect(
    await screen.findByText(/Set up Google Drive, Gmail, Google Calendar or Microsoft Files in Workspace admin/),
  ).toBeTruthy()
  expect(screen.getByRole('link', { name: 'Open outside services' }).getAttribute('href')).toContain(
    '/admin/integrations',
  )
})

test('the introduction says files are browsed in Files & Docs and sent to a conversation as a reference', async () => {
  fakeFetch({ 'GET /api/workspaces/1/spaces': { body: { spaces: [] } } })
  render(<SettingsPage me={settingsMe} workspace={{ id: 1, name: 'Home', role: 'member' }} tab="connections" />)
  const intro = await screen.findByText(/browse its files in Files & Docs/)
  expect(intro.textContent).not.toMatch(/attach/i)
  const more = screen.getByText(/send a file reference to a conversation/)
  expect(more.closest('.ui-info-tip-panel')?.hasAttribute('data-open')).toBe(false)
  expect(more.textContent).not.toMatch(/attach/i)
})

test('Gmail disconnect leaves Calendar available and uses the signed-in account', async () => {
  beginSession(1)
  let connected = true
  const calls = fakeFetch({
    ...spaces,
    'GET /api/workspaces/1/spaces/2/integrations': {
      body: {
        integrations: [
          { id: 7, display_name: 'Mail', kind: 'gmail', provider: 'google_gmail', status: 'active' },
          { id: 8, display_name: 'Agenda', kind: 'calendar', provider: 'google_calendar', status: 'active' },
        ],
      },
    },
    [statusPath]: () => ({ body: status({ state: connected ? 'connected' : 'disconnected' }) }),
    'GET /api/workspaces/1/integrations/8/connection': { body: status() },
    'DELETE /api/workspaces/1/integrations/7/connection': () => {
      connected = false
      return { status: 204 }
    },
  })
  render(<ConnectionsTab workspace={1} />)
  expect(await screen.findByText('Read-only Gmail (gmail.readonly)')).toBeTruthy()
  fireEvent.click(await screen.findByRole('button', { name: 'Disconnect' }))
  expect(await screen.findByRole('button', { name: 'Connect Gmail' })).toBeTruthy()
  expect(screen.getByRole('button', { name: 'Connect Google Calendar' })).toBeTruthy()
  expect(count(calls, 'DELETE', '/api/workspaces/1/integrations/7/connection')).toBe(1)
})
