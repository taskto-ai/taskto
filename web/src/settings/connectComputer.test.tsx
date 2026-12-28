// @vitest-environment jsdom

import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'
import type { Me, Workspace } from '../api'
import { endSession } from '../session'
import { fakeFetch } from '../test/fakes'
import { inDesktopApp, pairLink } from './desktopApp'
import { SettingsPage } from './SettingsPage'

const home: Workspace = { id: 1, name: 'Home', role: 'member' }
const me: Me = {
  user: { id: 1, email: 'owner@example.com', name: 'Owner' },
  workspaces: [home],
  can_create_workspace: false,
  has_password: true,
  password_login: true,
  is_operator: false,
  computers: true,
}
const CODE = 'ABCD-EFGH-IJKL-MNOP-QRST-UVWX-YZ23-4567'
const LINK = `taskto://pair?server=http%3A%2F%2Flocalhost%3A3000&code=${CODE}`
const PAIRING = '/api/me/nodes/pairing'

const browse = (agent: string) => vi.spyOn(navigator, 'userAgent', 'get').mockReturnValue(agent)
const links = () => [...document.querySelectorAll('a')].filter((a) => a.href.startsWith('taskto:'))

function open(who: Me = me) {
  const calls = fakeFetch({
    'GET /api/me/nodes': { body: { nodes: [], workspaces_off: [] } },
    [`POST ${PAIRING}`]: {
      status: 201,
      body: { code: CODE, expires_at: new Date(Date.now() + 600_000).toISOString() },
    },
  })
  render(<SettingsPage me={who} workspace={home} tab="computers" />)
  return calls
}

const press = (name: string) => fireEvent.click(screen.getAllByRole('button', { name })[0] as HTMLElement)
const give = async (password: string) =>
  fireEvent.change(await screen.findByLabelText('Your password'), { target: { value: password } })

beforeEach(() => {
  window.history.replaceState(null, '', '/')
  localStorage.clear()
  sessionStorage.clear()
})
afterEach(() => {
  cleanup()
  endSession()
  vi.unstubAllGlobals()
  vi.restoreAllMocks()
})

test('only the app’s own mark in the User-Agent counts as the desktop app', () => {
  for (const [agent, app] of [
    ['Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/605.1.15 taskto-desktop/1.4.0', true],
    ['taskto-desktop/dev', true],
    ['Mozilla/5.0 (X11; Linux x86_64) AppleWebKit/605.1.15 taskto-desktop/1.4.0 taskto-folders/1', true],
    ['Mozilla/5.0 (X11; Linux x86_64) Chrome/140.0', false],
    ['Mozilla/5.0 not-taskto-desktop/1.0', false],
    ['Mozilla/5.0 taskto-desktop', false],
  ] as const) {
    browse(agent)
    expect(inDesktopApp(), agent).toBe(app)
  }
})

test('the link holds the server and the code and nothing else, in the form the app reads', () => {
  expect(pairLink('http://localhost:3000', CODE)).toBe(LINK)
})

test('in the app the password comes first, and the link waits for a click of its own', async () => {
  browse('Mozilla/5.0 taskto-desktop/1.4.0')
  const calls = open()
  await screen.findByText('No computers yet')
  press('Connect this computer')
  await give('right-pass')
  expect(links()).toEqual([])
  press('Continue')
  const link = await screen.findByRole('link', { name: 'Ask the app to connect' })
  expect(link.getAttribute('href')).toBe(pairLink(window.location.origin, CODE))
  expect(calls.filter((c) => c.path === PAIRING).map((c) => c.body)).toEqual([{ password: 'right-pass', code: '' }])
  expect(screen.queryByText(/The app asks now/)).toBeNull()
  link.addEventListener('click', (e) => e.preventDefault())
  fireEvent.click(link)
  await screen.findByText(/The app asks now/)
  expect(window.location.href).not.toContain(CODE)
  expect(JSON.stringify([...Object.entries(localStorage), ...Object.entries(sessionStorage)])).not.toContain(CODE)
  press('Done')
  await waitFor(() => expect(links()).toEqual([]))
})

test('the app still offers the code and the commands for another computer', async () => {
  browse('Mozilla/5.0 taskto-desktop/1.4.0')
  open()
  await screen.findByText('No computers yet')
  press('Pair another computer')
  await give('right-pass')
  press('Make a code')
  await screen.findByText(CODE)
  expect(screen.getByText(/taskto node serve/)).toBeTruthy()
  expect(links()).toEqual([])
})

test('an ordinary browser gets the code and the commands and never a link it may not open', async () => {
  browse('Mozilla/5.0 (X11; Linux x86_64) Chrome/140.0')
  open()
  await screen.findByText('No computers yet')
  expect(screen.queryByRole('button', { name: 'Connect this computer' })).toBeNull()
  press('Pair a computer')
  await give('right-pass')
  press('Make a code')
  await screen.findByText(CODE)
  expect(screen.getByText(/open This computer in the app.*choose Pair with a code/)).toBeTruthy()
  expect(links()).toEqual([])
})

test.each([
  ['Mozilla/5.0 taskto-desktop/1.4.0', 'Connect this computer'],
  ['Mozilla/5.0 Chrome/140.0', 'Pair a computer'],
])('an account with no password is told so and asked for none (%s)', async (agent, name) => {
  browse(agent)
  const calls = open({ ...me, has_password: false })
  await screen.findByText('No computers yet')
  press(name)
  await screen.findByText(/this account has none/)
  expect(screen.queryByLabelText('Your password')).toBeNull()
  expect(calls.filter((c) => c.path === PAIRING)).toEqual([])
})
