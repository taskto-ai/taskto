// @vitest-environment jsdom

import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { afterEach, expect, test, vi } from 'vitest'
import { resetSession } from '../session'
import { fakeFetch } from '../test/fakes'
import { desktopRequestOf, returnsToTheApp } from './desktopHandOff'

vi.mock('../shell/Shell', () => ({ Shell: () => <p>the shell</p> }))

const { App } = await import('../App')

const challenge = 'c'.repeat(43)
const state = 's'.repeat(43)
const code = 'k'.repeat(43)
const verifier = 'v'.repeat(43)
const ada = { user: { id: 1, email: 'ada@example.com', name: 'Ada' }, workspaces: [], session: 'a1' }
const signedIn = { 'GET /api/setup': { body: { needed: false } }, 'GET /api/me': { body: ada } }
const request = `#challenge=${challenge}&state=${state}&port=49152`
const CHECK = 'POST /api/desktop/sign-in/check'
const EXCHANGE = 'POST /api/desktop/sign-in/exchange'
const APPROVE = 'POST /api/desktop/sign-in/approve'

function open(address: string) {
  window.history.replaceState(null, '', address)
  render(<App />)
}

function stubReplace() {
  const replace = vi.fn()
  const { pathname, search, hash, href, origin } = window.location
  vi.stubGlobal('location', { pathname, search, hash, href, origin, replace })
  return replace
}

afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
  vi.restoreAllMocks()
  resetSession()
  localStorage.clear()
  window.history.replaceState(null, '', '/')
})

test('only the exact request of the app is read', () => {
  expect(desktopRequestOf(request)).toEqual({ challenge, state, port: 49152 })
  for (const bad of [
    '',
    `${request}&next=https://evil.example`,
    `${request}&port=80`,
    request.replace('49152', '80'),
    request.replace('49152', '65536'),
    request.replace('49152', '49152@evil.example'),
    request.replace(challenge, 'c'.repeat(42)),
    request.replace(state, `${'s'.repeat(42)}!`),
  ]) {
    expect(desktopRequestOf(bad), bad).toBeNull()
  }
})

test('only the loopback address of that request is a way back', () => {
  const asked = { challenge, state, port: 49152 }
  expect(returnsToTheApp(`http://127.0.0.1:49152/signin?code=${code}&state=${state}`, asked)).toBe(true)
  for (const bad of [
    `http://127.0.0.1:49153/signin?code=${code}&state=${state}`,
    `http://127.0.0.1:49152@evil.example/signin?state=${state}`,
    `https://evil.example/signin?state=${state}`,
    `http://127.0.0.1:49152/signin?code=${code}&state=other`,
  ]) {
    expect(returnsToTheApp(bad, asked), bad).toBe(false)
  }
})

test('nothing is approved until the person says so, for the account on the page', async () => {
  const redirect = `http://127.0.0.1:49152/signin?code=${code}&state=${state}`
  const calls = fakeFetch({ ...signedIn, [APPROVE]: { body: { redirect } } })
  open(`/desktop/sign-in${request}`)
  await screen.findByRole('heading', { name: 'Sign in to the desktop app' })
  screen.getByText(/signed in as Ada \(ada@example.com\)/)
  expect(calls.some((c) => c.method === 'POST')).toBe(false)
  const replace = stubReplace()
  fireEvent.click(screen.getByRole('button', { name: 'Sign in to the app' }))
  await waitFor(() => expect(replace).toHaveBeenCalledWith(redirect))
  const sent = calls.find((c) => c.method === 'POST')
  expect(sent?.body).toEqual({ challenge, state, port: 49152, allow: true })
  expect(sent?.headers['x-taskto-expected-user']).toBe('1')
})

test('cancelling tells the app, and an answer that leads elsewhere is not followed', async () => {
  const calls = fakeFetch({ ...signedIn, [APPROVE]: { body: { redirect: 'https://evil.example/' } } })
  open(`/desktop/sign-in${request}`)
  const cancel = await screen.findByRole('button', { name: 'Cancel' })
  const replace = stubReplace()
  fireEvent.click(cancel)
  await screen.findByText('This sign-in request isn’t valid. Start again in the app.')
  expect(calls.find((c) => c.method === 'POST')?.body).toMatchObject({ allow: false })
  expect(replace).not.toHaveBeenCalled()
})

test('the exchange clears the address, names the account and signs in only on a yes', async () => {
  const calls = fakeFetch({
    [CHECK]: { body: { name: 'Ada', email: 'ada@example.com', current_email: 'bob@example.com' } },
    [EXCHANGE]: { body: ada },
  })
  open(`/desktop/exchange#code=${code}&verifier=${verifier}`)
  const yes = await screen.findByRole('button', { name: 'Sign in as ada@example.com' })
  expect(window.location.href).not.toMatch(/code|verifier|#/)
  screen.getByText('bob@example.com is signed in here now and will be signed out.')
  expect(calls.map((c) => `${c.method} ${c.path}`)).toEqual([CHECK])
  fireEvent.click(yes)
  await screen.findByText('the shell')
  expect(calls.filter((c) => c.path.endsWith('/exchange')).map((c) => c.body)).toEqual([{ code, verifier }])
  expect(window.location.pathname).toBe('/')
})

test('a refused code says so, and a new link in the same window starts again', async () => {
  let email = ''
  fakeFetch({
    [CHECK]: () =>
      email
        ? { body: { name: 'Ada', email, current_email: '' } }
        : { status: 400, body: { error: 'used', code: 'desktop_sign_in_invalid' } },
  })
  open(`/desktop/exchange#code=${code}&verifier=${verifier}`)
  await screen.findByText('This sign-in ran out of time or was already used. Start again in the app.')
  email = 'ada@example.com'
  window.location.hash = `#code=${'n'.repeat(43)}&verifier=${verifier}`
  await screen.findByRole('button', { name: 'Sign in as ada@example.com' })
  expect(window.location.hash).toBe('')
})

test('an exchange page with no code asks the server nothing', async () => {
  const calls = fakeFetch({})
  open('/desktop/exchange')
  await screen.findByRole('button', { name: 'Go to taskto.ai' })
  expect(calls).toEqual([])
})
