// @vitest-environment jsdom

import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { afterEach, expect, test, vi } from 'vitest'
import { endSession } from '../session'
import { fakeFetch } from '../test/fakes'
import { DirectoryPanel } from './DirectoryPanel'

afterEach(() => {
  cleanup()
  endSession()
  window.localStorage.clear()
  vi.unstubAllGlobals()
})

const PATH = '/api/workspaces/1/directory'
const SECRET = 'fake-client-secret-0001'
const REDIRECT = 'https://taskto.example.test/directory/google/callback'

type Status = Record<string, unknown>

function status(over: Status = {}): Status {
  return {
    connection: 'not set',
    id: '',
    provider: 'google',
    client_id: '',
    redirect_uri: REDIRECT,
    last_run_at: null,
    last_outcome: null,
    last_error: null,
    created: 0,
    updated: 0,
    deactivated: 0,
    removed: 0,
    skipped: 0,
    ...over,
  }
}

test('with no connection the panel shows the address to register and starts the consent with the client', async () => {
  const assign = vi.fn()
  vi.stubGlobal('location', { ...window.location, assign })
  const calls = fakeFetch({
    [`GET ${PATH}`]: () => ({ body: status() }),
    [`POST ${PATH}/google/start`]: () => ({ body: { url: 'https://accounts.google.com/o/oauth2/v2/auth?state=x' } }),
  })
  render(<DirectoryPanel workspace={1} />)
  expect(((await screen.findByLabelText('Redirect URI to register at Google')) as HTMLInputElement).value).toBe(
    REDIRECT,
  )
  fireEvent.change(screen.getByLabelText('Client ID'), {
    target: { value: '123456789012-abc.apps.googleusercontent.com' },
  })
  fireEvent.change(screen.getByLabelText('Client secret'), { target: { value: SECRET } })
  fireEvent.click(screen.getByRole('button', { name: 'Connect with Google' }))
  await waitFor(() => expect(assign).toHaveBeenCalledWith('https://accounts.google.com/o/oauth2/v2/auth?state=x'))
  expect(calls.filter((c) => c.method === 'POST').map((c) => c.body)).toEqual([
    { client_id: '123456789012-abc.apps.googleusercontent.com', client_secret: SECRET, current: '' },
  ])
  expect(document.body.textContent).not.toContain(SECRET)
})

test('a connected panel shows the last pull and disconnects with the connection it saw', async () => {
  let connected = true
  const calls = fakeFetch({
    [`GET ${PATH}`]: () => ({
      body: connected
        ? status({
            connection: 'set',
            id: 'aaaaaaaaaaaaaaaa',
            client_id: 'c',
            last_run_at: '2026-12-19T10:00:00Z',
            last_outcome: 'ok',
            created: 3,
            skipped: 1,
          })
        : status(),
    }),
    [`DELETE ${PATH}`]: () => {
      connected = false
      return { body: status() }
    },
  })
  render(<DirectoryPanel workspace={1} />)
  expect(await screen.findByText(/3 added/)).toBeTruthy()
  fireEvent.click(screen.getByRole('button', { name: 'Disconnect' }))
  fireEvent.click(await screen.findByRole('button', { name: 'Yes, disconnect' }))
  await waitFor(() => expect(screen.getByText('Not connected')).toBeTruthy())
  expect(calls.filter((c) => c.method === 'DELETE').map((c) => c.body)).toEqual([{ current: 'aaaaaaaaaaaaaaaa' }])
})

test('without a public address the panel says so and offers no form', async () => {
  fakeFetch({ [`GET ${PATH}`]: () => ({ body: status({ redirect_uri: '' }) }) })
  render(<DirectoryPanel workspace={1} />)
  expect(await screen.findByText(/Set this server’s public https address first/)).toBeTruthy()
  expect(screen.queryByLabelText('Client secret')).toBeNull()
})

test('a failed pull shows what to do, never text from Google', async () => {
  fakeFetch({
    [`GET ${PATH}`]: () => ({
      body: status({
        connection: 'set',
        id: 'aaaaaaaaaaaaaaaa',
        last_run_at: '2026-12-19T10:00:00Z',
        last_outcome: 'failed',
        last_error: 'consent_revoked',
      }),
    }),
  })
  render(<DirectoryPanel workspace={1} />)
  expect(await screen.findByText('Google no longer accepts the connection. Connect again.')).toBeTruthy()
})

test.each([
  ['removals_held', /Too many people would have been removed in one pull/],
  ['incomplete', /A first sync is still being applied in steps/],
  ['timed_out', /The last pull took too long/],
])('the pull code %s is explained', async (code, text) => {
  fakeFetch({
    [`GET ${PATH}`]: () => ({
      body: status({
        connection: 'set',
        id: 'aaaaaaaaaaaaaaaa',
        last_run_at: '2026-12-19T10:00:00Z',
        last_outcome: 'failed',
        last_error: code,
      }),
    }),
  })
  render(<DirectoryPanel workspace={1} />)
  expect(await screen.findByText(text)).toBeTruthy()
})
