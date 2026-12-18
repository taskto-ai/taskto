// @vitest-environment jsdom

import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'
import type { ComputerNode, Me, Workspace } from '../api'
import { rememberLogin } from '../offline/pendingSignOut'
import { beginSession, endSession } from '../session'
import { type Call, fakeFetch } from '../test/fakes'
import { answer } from '../test/ui'
import { SettingsPage } from './SettingsPage'

const home: Workspace = { id: 1, name: 'Home', role: 'member' }
const team: Workspace = { id: 2, name: 'Team', role: 'member' }
const me: Me = {
  user: { id: 1, email: 'owner@example.com', name: 'Owner' },
  workspaces: [home, team],
  can_create_workspace: false,
  has_password: true,
  password_login: true,
  is_operator: false,
  computers: true,
}

const node = (over: Partial<ComputerNode>): ComputerNode => ({
  id: 7,
  name: 'Studio laptop',
  os: 'linux',
  version: '1.2.3',
  address: '192.0.2.9',
  phrase: 'amber moon pine',
  install: 'protected',
  created_at: '2026-12-03T10:00:00.000Z',
  confirmed: false,
  workspaces: [],
  behind: false,
  online: false,
  last_seen_at: null,
  last_address: null,
  doctor: null,
  ...over,
})

const CODE = 'ABCD-EFGH-IJKL-MNOP-QRST-UVWX-YZ23-4567'
const made = { code: CODE, expires_at: new Date(Date.now() + 600_000).toISOString() }

const sent = (calls: Call[], method: string, path: string) =>
  calls.filter((c) => c.method === method && c.path === path).map((c) => c.body ?? null)

beforeEach(() => {
  window.history.replaceState(null, '', '/')
  localStorage.clear()
  sessionStorage.clear()
})
afterEach(() => {
  cleanup()
  endSession()
  vi.unstubAllGlobals()
})

const open = () => render(<SettingsPage me={me} workspace={home} tab="computers" />)

async function ask(password: string, code = '') {
  fireEvent.click(screen.getAllByRole('button', { name: 'Pair a computer' })[0] as HTMLElement)
  fireEvent.change(await screen.findByLabelText('Your password'), { target: { value: password } })
  if (code) fireEvent.change(screen.getByLabelText('Second-step code'), { target: { value: code } })
}

test('a server that does not serve the routes shows no Computers tab, and a link to it opens another and calls nothing', async () => {
  const calls = fakeFetch({})
  render(<SettingsPage me={{ ...me, computers: false }} workspace={home} tab="computers" />)
  expect(screen.queryByRole('link', { name: 'Computers' })).toBeNull()
  expect(screen.queryByRole('heading', { name: 'Computers' })).toBeNull()
  await new Promise((r) => setTimeout(r, 20))
  expect(calls.filter((c) => c.path.startsWith('/api/me/nodes'))).toEqual([])
})

test('the list tells waiting from paired, names the workspaces served and refreshes on request', async () => {
  let listed = [node({}), node({ id: 8, name: 'Home server', confirmed: true, workspaces: [2] })]
  const calls = fakeFetch({ 'GET /api/me/nodes': () => ({ body: { nodes: listed } }) })
  open()
  await screen.findByText('Studio laptop')
  expect(screen.getByText('Waiting for you')).toBeTruthy()
  expect(screen.getByText('Offline')).toBeTruthy()
  expect(screen.getByText(/Serves Team/)).toBeTruthy()
  expect(screen.getByText(/Check phrase: amber moon pine/)).toBeTruthy()
  listed = []
  fireEvent.click(screen.getByRole('button', { name: 'Refresh' }))
  await screen.findByText('No computers yet')
  expect(sent(calls, 'GET', '/api/me/nodes')).toHaveLength(2)
})

test('a computer that runs an older version than the server says it is behind, and one that does not says nothing', async () => {
  fakeFetch({
    'GET /api/me/nodes': {
      body: {
        nodes: [
          node({ id: 8, name: 'Old laptop', confirmed: true, workspaces: [2], behind: true, install: 'user' }),
          node({ id: 10, name: 'Old server', confirmed: true, workspaces: [2], behind: true, install: 'protected' }),
          node({ id: 9, name: 'New laptop', confirmed: true, workspaces: [2] }),
        ],
      },
    },
  })
  open()
  await screen.findByText('Old laptop')
  expect(screen.getAllByText(/Behind this server/)).toHaveLength(2)
  expect(screen.getAllByText(/taskto node update/)).toHaveLength(1)
  expect(screen.getAllByText(/sudo taskto node install again/)).toHaveLength(1)
})

test('the pairing dialog shows the installer with its checksum check beside the pairing commands', async () => {
  fakeFetch({
    'GET /api/me/nodes': { body: { nodes: [] } },
    'POST /api/me/nodes/pairing': { status: 201, body: made },
  })
  open()
  await screen.findByText('No computers yet')
  await ask('right-pass')
  fireEvent.click(screen.getByRole('button', { name: 'Make a code' }))
  await screen.findByText(CODE)
  const text = document.body.textContent ?? ''
  expect(text).toContain('curl -fsSLO https://github.com/taskto-ai/taskto/releases/latest/download/install-node.sh')
  expect(text).toContain("grep ' install-node.sh$' SHA256SUMS | shasum -a 256 -c - &&")
  expect(text).toContain(`SHA256SUMS &&`)
  expect(text).toContain(`sh install-node.sh --server ${window.location.origin} --code ${CODE}`)
  expect(text).not.toMatch(/curl[^\n]*\|\s*(ba)?sh/)
})

test('pairing asks for the password and the code, clears them, shows the code and the commands once, and forgets them on close', async () => {
  const calls = fakeFetch({
    'GET /api/me/nodes': { body: { nodes: [] } },
    'POST /api/me/nodes/pairing': (call) =>
      (call.body as { password: string }).password === 'right-pass'
        ? { status: 201, body: made }
        : { status: 403, body: { error: 'wrong', code: 'wrong_password' } },
  })
  open()
  await screen.findByText('No computers yet')
  await ask('wrong-pass', '123456')
  fireEvent.click(screen.getByRole('button', { name: 'Make a code' }))
  expect((await screen.findAllByRole('alert')).map((a) => a.textContent).join()).toContain('current password is wrong')
  expect((screen.getByLabelText('Your password') as HTMLInputElement).value).toBe('')
  expect((screen.getByLabelText('Second-step code') as HTMLInputElement).value).toBe('')

  fireEvent.change(screen.getByLabelText('Your password'), { target: { value: 'right-pass' } })
  fireEvent.click(screen.getByRole('button', { name: 'Make a code' }))
  await screen.findByText(CODE)
  expect(sent(calls, 'POST', '/api/me/nodes/pairing')).toEqual([
    { password: 'wrong-pass', code: '123456' },
    { password: 'right-pass', code: '' },
  ])
  const user = screen.getByText(/taskto node serve/).textContent ?? ''
  expect(user).toBe(`taskto node pair --server ${window.location.origin} --code ${CODE}\ntaskto node serve`)
  expect(user).not.toContain('sudo')
  const commands = screen.getByText(/sudo taskto node install/).textContent ?? ''
  expect(commands).toContain(`sudo taskto node pair --server ${window.location.origin} --code ${CODE}`)
  expect(JSON.stringify([...Object.entries(localStorage), ...Object.entries(sessionStorage)])).not.toContain(CODE)
  expect(window.location.href).not.toContain(CODE)

  fireEvent.click(screen.getByRole('button', { name: 'Done' }))
  await waitFor(() => expect(screen.queryByText(CODE)).toBeNull())
  expect(screen.queryByText(/sudo taskto node pair/)).toBeNull()
})

test('a second press while the code is being made sends one request', async () => {
  let release: () => void = () => {}
  const calls = fakeFetch({
    'GET /api/me/nodes': { body: { nodes: [] } },
    'POST /api/me/nodes/pairing': () =>
      new Promise((done) => {
        release = () => done({ status: 201, body: made })
      }),
  })
  open()
  await screen.findByText('No computers yet')
  await ask('right-pass')
  const form = screen.getByLabelText('Your password').closest('form') as HTMLFormElement
  fireEvent.submit(form)
  fireEvent.submit(form)
  await act(async () => release())
  await screen.findByText(CODE)
  expect(sent(calls, 'POST', '/api/me/nodes/pairing')).toHaveLength(1)
})

test('a computer confirmed elsewhere appears while a pairing is pending', async () => {
  let listed: ComputerNode[] = []
  const calls = fakeFetch({
    'GET /api/me/nodes': () => ({ body: { nodes: listed } }),
    'POST /api/me/nodes/pairing': { status: 201, body: made },
  })
  open()
  await screen.findByText('No computers yet')
  await ask('right-pass')
  fireEvent.click(screen.getByRole('button', { name: 'Make a code' }))
  await screen.findByText(CODE)
  expect(screen.getByRole('link', { name: 'build guide' }).getAttribute('href')).toContain('#development')
  expect(screen.getByRole('link', { name: 'computer requirements' }).getAttribute('href')).toContain(
    'docs/paired-computers.md#install-and-uninstall-linux-systemd',
  )
  expect(screen.getByText(/choose one of the two ways below/)).toBeTruthy()
  fireEvent.click(screen.getByRole('button', { name: 'Done' }))
  await waitFor(() => expect(sent(calls, 'GET', '/api/me/nodes')).toHaveLength(2))
  listed = [node({ confirmed: true, workspaces: [2] })]
  await screen.findByText('Studio laptop', {}, { timeout: 7000 })
  expect(screen.getByText(/Serves Team/)).toBeTruthy()
  expect(JSON.stringify([...Object.entries(localStorage), ...Object.entries(sessionStorage)])).not.toContain(CODE)
})

test('the setup guide and the Linux requirement show before a code is made', async () => {
  fakeFetch({ 'GET /api/me/nodes': { body: { nodes: [] } } })
  open()
  await screen.findByText('No computers yet')
  fireEvent.click(screen.getAllByRole('button', { name: 'Pair a computer' })[0] as HTMLElement)
  await screen.findByLabelText('Your password')
  expect(screen.getByText(/choose one of the two ways below/)).toBeTruthy()
  expect(screen.getByRole('link', { name: 'build guide' })).toBeTruthy()
})

test('a computer redeemed after the last poll but before the code expires still appears', async () => {
  vi.useFakeTimers({ shouldAdvanceTime: true })
  try {
    let listed: ComputerNode[] = []
    const calls = fakeFetch({
      'GET /api/me/nodes': () => ({ body: { nodes: listed } }),
      'POST /api/me/nodes/pairing': () => ({
        status: 201,
        body: { code: CODE, expires_at: new Date(Date.now() + 12_000).toISOString() },
      }),
    })
    open()
    await screen.findByText('No computers yet')
    await ask('right-pass')
    fireEvent.click(screen.getByRole('button', { name: 'Make a code' }))
    await screen.findByText(CODE)
    fireEvent.click(screen.getByRole('button', { name: 'Done' }))
    await act(async () => {
      await vi.advanceTimersByTimeAsync(10_000)
    })
    listed = [node({ confirmed: true, workspaces: [2] })]
    await act(async () => {
      await vi.advanceTimersByTimeAsync(5_000)
    })
    await screen.findByText('Studio laptop')
    const after = sent(calls, 'GET', '/api/me/nodes').length
    await act(async () => {
      await vi.advanceTimersByTimeAsync(20_000)
    })
    expect(sent(calls, 'GET', '/api/me/nodes')).toHaveLength(after)
  } finally {
    vi.useRealTimers()
  }
})

test('a code made after the session ended is not shown: it may be the next person’s screen', async () => {
  let release: () => void = () => {}
  fakeFetch({
    'GET /api/me/nodes': { body: { nodes: [] } },
    'POST /api/me/nodes/pairing': () =>
      new Promise((done) => {
        release = () => done({ status: 201, body: made })
      }),
  })
  beginSession(1)
  open()
  await screen.findByText('No computers yet')
  await ask('right-pass')
  fireEvent.click(screen.getByRole('button', { name: 'Make a code' }))
  endSession()
  await act(async () => release())
  await new Promise((r) => setTimeout(r, 20))
  expect(screen.queryByText(CODE)).toBeNull()
})

test('a code made after leaving the tab is not shown', async () => {
  let release: () => void = () => {}
  fakeFetch({
    'GET /api/me/nodes': { body: { nodes: [] } },
    'POST /api/me/nodes/pairing': () =>
      new Promise((done) => {
        release = () => done({ status: 201, body: made })
      }),
  })
  const { unmount } = open()
  await screen.findByText('No computers yet')
  await ask('right-pass')
  fireEvent.click(screen.getByRole('button', { name: 'Make a code' }))
  unmount()
  await act(async () => release())
  await new Promise((r) => setTimeout(r, 20))
  expect(screen.queryByText(CODE)).toBeNull()
})

test('a full quota is said in words and the form can be tried again', async () => {
  let full = true
  fakeFetch({
    'GET /api/me/nodes': { body: { nodes: [] } },
    'POST /api/me/nodes/pairing': () =>
      full ? { status: 409, body: { error: 'x', code: 'node_pairing_limit' } } : { status: 201, body: made },
  })
  open()
  await screen.findByText('No computers yet')
  await ask('right-pass')
  fireEvent.click(screen.getByRole('button', { name: 'Make a code' }))
  expect((await screen.findAllByRole('alert')).map((a) => a.textContent).join()).toContain('Three pairing codes')
  full = false
  fireEvent.change(screen.getByLabelText('Your password'), { target: { value: 'right-pass' } })
  fireEvent.click(screen.getByRole('button', { name: 'Make a code' }))
  await screen.findByText(CODE)
})

test('reviewing a waiting computer shows its phrase, starts with no workspace chosen and confirms with the password', async () => {
  let listed = [node({})]
  const calls = fakeFetch({
    'GET /api/me/nodes': () => ({ body: { nodes: listed } }),
    'POST /api/me/nodes/7/confirm': () => {
      listed = [node({ confirmed: true, workspaces: [2] })]
      return { status: 204 }
    },
  })
  open()
  fireEvent.click(await screen.findByRole('button', { name: 'Check and accept Studio laptop' }))
  const dialog = await screen.findByRole('dialog')
  expect(within(dialog).getByText('amber moon pine')).toBeTruthy()
  for (const box of within(dialog).getAllByRole('checkbox')) expect((box as HTMLInputElement).checked).toBe(false)
  fireEvent.click(within(dialog).getByRole('checkbox', { name: 'Team' }))
  fireEvent.change(within(dialog).getByLabelText('Your password'), { target: { value: 'right-pass' } })
  fireEvent.change(within(dialog).getByLabelText('Second-step code'), { target: { value: ' abcd-efgh ' } })
  fireEvent.click(within(dialog).getByRole('button', { name: 'Accept this computer' }))
  await screen.findByText(/Serves Team/)
  expect(sent(calls, 'POST', '/api/me/nodes/7/confirm')).toEqual([
    { password: 'right-pass', code: 'abcd-efgh', workspaces: [2] },
  ])
})

test('the consent for a computer that runs as the account is shown for that kind only and names offline removal and allow-all', async () => {
  const review = async (install: string) => {
    fakeFetch({ 'GET /api/me/nodes': () => ({ body: { nodes: [node({ install })] } }) })
    const view = open()
    fireEvent.click(await screen.findByRole('button', { name: 'Check and accept Studio laptop' }))
    const dialog = await screen.findByRole('dialog')
    return { dialog, view }
  }
  const user = await review('user')
  expect(within(user.dialog).getByText(/keeps its key in a file of your account/)).toBeTruthy()
  expect(within(user.dialog).getByText(/offline when you remove it.*grace period/)).toBeTruthy()
  expect(within(user.dialog).getByText(/allow everything/)).toBeTruthy()
  user.view.unmount()
  cleanup()
  const protectedKind = await review('protected')
  expect(within(protectedKind.dialog).queryByText(/keeps its key in a file of your account/)).toBeNull()
})

test('the elevation warning is shown for a Windows computer and only for Windows', async () => {
  const review = async (os: string) => {
    fakeFetch({ 'GET /api/me/nodes': () => ({ body: { nodes: [node({ os, install: 'user' })] } }) })
    const view = open()
    fireEvent.click(await screen.findByRole('button', { name: 'Check and accept Studio laptop' }))
    const dialog = await screen.findByRole('dialog')
    return { dialog, view }
  }
  const windows = await review('windows')
  expect(within(windows.dialog).getByText(/administrator rights without asking you/)).toBeTruthy()
  windows.view.unmount()
  cleanup()
  for (const os of ['linux', 'darwin']) {
    const other = await review(os)
    expect(within(other.dialog).queryByText(/administrator rights without asking you/)).toBeNull()
    other.view.unmount()
    cleanup()
  }
})

test('a refused confirmation keeps the dialog, empties the secrets and can be tried again', async () => {
  let ok = false
  const calls = fakeFetch({
    'GET /api/me/nodes': { body: { nodes: [node({})] } },
    'POST /api/me/nodes/7/confirm': () =>
      ok ? { status: 204 } : { status: 403, body: { error: 'x', code: 'wrong_two_factor_code' } },
  })
  open()
  fireEvent.click(await screen.findByRole('button', { name: 'Check and accept Studio laptop' }))
  const dialog = await screen.findByRole('dialog')
  fireEvent.change(within(dialog).getByLabelText('Your password'), { target: { value: 'right-pass' } })
  fireEvent.click(within(dialog).getByRole('button', { name: 'Accept this computer' }))
  await waitFor(() => expect(within(dialog).getAllByRole('alert').length).toBeGreaterThan(0))
  expect((within(dialog).getByLabelText('Your password') as HTMLInputElement).value).toBe('')
  ok = true
  fireEvent.change(within(dialog).getByLabelText('Your password'), { target: { value: 'right-pass' } })
  fireEvent.click(within(dialog).getByRole('button', { name: 'Accept this computer' }))
  await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
  expect(sent(calls, 'POST', '/api/me/nodes/7/confirm')).toHaveLength(2)
})

test('renaming, choosing workspaces and removing send what was chosen, and removing asks first', async () => {
  const calls = fakeFetch({
    'GET /api/me/nodes': { body: { nodes: [node({ confirmed: true, workspaces: [1] })] } },
    'PATCH /api/me/nodes/7': { status: 204 },
    'PUT /api/me/nodes/7/workspaces': { status: 204 },
    'DELETE /api/me/nodes/7': { status: 204 },
  })
  open()
  fireEvent.click(await screen.findByRole('button', { name: 'Rename Studio laptop' }))
  const rename = await screen.findByRole('dialog')
  fireEvent.change(within(rename).getByLabelText(/Name/), { target: { value: 'Desk' } })
  fireEvent.click(within(rename).getByRole('button', { name: 'Save' }))
  await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
  expect(sent(calls, 'PATCH', '/api/me/nodes/7')).toEqual([{ name: 'Desk' }])

  fireEvent.click(screen.getByRole('button', { name: 'Choose workspaces Studio laptop' }))
  const picker = await screen.findByRole('dialog')
  expect((within(picker).getByRole('checkbox', { name: 'Home' }) as HTMLInputElement).checked).toBe(true)
  fireEvent.click(within(picker).getByRole('checkbox', { name: 'Home' }))
  fireEvent.click(within(picker).getByRole('checkbox', { name: 'Team' }))
  fireEvent.change(within(picker).getByLabelText('Your password'), { target: { value: 'right-pass' } })
  fireEvent.click(within(picker).getByRole('button', { name: 'Save' }))
  await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
  expect(sent(calls, 'PUT', '/api/me/nodes/7/workspaces')).toEqual([
    { workspaces: [2], password: 'right-pass', code: '' },
  ])

  fireEvent.click(screen.getByRole('button', { name: 'Remove Studio laptop' }))
  expect(sent(calls, 'DELETE', '/api/me/nodes/7')).toHaveLength(0)
  const removal = (await screen.findByRole('alertdialog')).textContent ?? ''
  expect(removal).toContain('Work still running on it is ended')
  expect(removal).toContain('what that work already did is not undone')
  expect(removal).not.toContain('not recalled')
  await answer('Remove')
  await waitFor(() => expect(sent(calls, 'DELETE', '/api/me/nodes/7')).toHaveLength(1))
})

test('a code that expires is taken off the screen and the person is told', async () => {
  fakeFetch({
    'GET /api/me/nodes': { body: { nodes: [] } },
    'POST /api/me/nodes/pairing': {
      status: 201,
      body: { code: CODE, expires_at: new Date(Date.now() + 60).toISOString() },
    },
  })
  open()
  await screen.findByText('No computers yet')
  await ask('right-pass')
  fireEvent.click(screen.getByRole('button', { name: 'Make a code' }))
  await waitFor(() => expect(screen.queryByText(CODE)).toBeNull())
  await screen.findByText(/The code expired before it was used/)
})

test('another account signing in leaves nothing of the first person’s open form or code', async () => {
  fakeFetch({
    'GET /api/me/nodes': { body: { nodes: [] } },
    'POST /api/me/nodes/pairing': { status: 201, body: made },
  })
  const view = open()
  await screen.findByText('No computers yet')
  await ask('right-pass')
  fireEvent.click(screen.getByRole('button', { name: 'Make a code' }))
  await screen.findByText(CODE)
  view.rerender(<SettingsPage me={{ ...me, user: { ...me.user, id: 2 } }} workspace={home} tab="computers" />)
  await screen.findByText('No computers yet')
  expect(screen.queryByText(CODE)).toBeNull()
  expect(screen.queryByLabelText('Your password')).toBeNull()
})

test('a code made after the same account signed in again elsewhere is not shown', async () => {
  let release: () => void = () => {}
  fakeFetch({
    'GET /api/me/nodes': { body: { nodes: [] } },
    'POST /api/me/nodes/pairing': () =>
      new Promise((done) => {
        release = () => done({ status: 201, body: made })
      }),
  })
  beginSession(1)
  rememberLogin(1, 'first-login')
  open()
  await screen.findByText('No computers yet')
  await ask('right-pass')
  fireEvent.click(screen.getByRole('button', { name: 'Make a code' }))
  rememberLogin(1, 'second-login', Date.now() + 1000)
  await act(async () => release())
  await new Promise((r) => setTimeout(r, 20))
  expect(screen.queryByText(CODE)).toBeNull()
})

test('a removal confirmed after the same account signed in again elsewhere is not sent', async () => {
  const calls = fakeFetch({
    'GET /api/me/nodes': { body: { nodes: [node({ confirmed: true })] } },
    'DELETE /api/me/nodes/7': { status: 204 },
  })
  beginSession(1)
  rememberLogin(1, 'first-login')
  open()
  fireEvent.click(await screen.findByRole('button', { name: 'Remove Studio laptop' }))
  rememberLogin(1, 'second-login', Date.now() + 1000)
  await answer('Remove')
  await new Promise((r) => setTimeout(r, 20))
  expect(sent(calls, 'DELETE', '/api/me/nodes/7')).toHaveLength(0)
})

test('the list is asked for as the account that owns the panel', async () => {
  const calls = fakeFetch({ 'GET /api/me/nodes': { body: { nodes: [] } } })
  open()
  await screen.findByText('No computers yet')
  expect(calls.find((c) => c.method === 'GET' && c.path === '/api/me/nodes')?.headers['x-taskto-expected-user']).toBe(
    '1',
  )
})

test('a refused confirmation puts the error where the person is looking', async () => {
  fakeFetch({
    'GET /api/me/nodes': { body: { nodes: [] } },
    'POST /api/me/nodes/pairing': { status: 403, body: { error: 'wrong', code: 'wrong_password' } },
  })
  open()
  await screen.findByText('No computers yet')
  await ask('wrong-pass')
  fireEvent.click(screen.getByRole('button', { name: 'Make a code' }))
  await screen.findAllByRole('alert')
  await waitFor(() => expect(document.activeElement?.classList.contains('settings-form-error')).toBe(true))
})

test('a refusal that arrives after the same account signed in again elsewhere shows no error', async () => {
  let release: () => void = () => {}
  fakeFetch({
    'GET /api/me/nodes': { body: { nodes: [] } },
    'POST /api/me/nodes/pairing': () =>
      new Promise((done) => {
        release = () => done({ status: 403, body: { error: 'wrong', code: 'wrong_password' } })
      }),
  })
  beginSession(1)
  rememberLogin(1, 'first-login')
  open()
  await screen.findByText('No computers yet')
  await ask('wrong-pass')
  fireEvent.click(screen.getByRole('button', { name: 'Make a code' }))
  rememberLogin(1, 'second-login', Date.now() + 1000)
  await act(async () => release())
  await new Promise((r) => setTimeout(r, 20))
  expect(screen.queryAllByRole('alert')).toEqual([])
  expect(document.activeElement?.classList.contains('settings-form-error')).toBe(false)
})

const put = '/api/me/nodes/7/workspaces'

async function openWorkspaces() {
  open()
  fireEvent.click(await screen.findByRole('button', { name: 'Choose workspaces Studio laptop' }))
  return screen.findByRole('dialog')
}

test('removing a workspace asks for no password and sends none', async () => {
  const calls = fakeFetch({
    'GET /api/me/nodes': { body: { nodes: [node({ confirmed: true, workspaces: [1, 2] })] } },
    [`PUT ${put}`]: { status: 204 },
  })
  const dialog = await openWorkspaces()
  expect(within(dialog).queryByLabelText('Your password')).toBeNull()
  fireEvent.click(within(dialog).getByRole('checkbox', { name: 'Team' }))
  expect(within(dialog).queryByLabelText('Your password')).toBeNull()
  fireEvent.click(within(dialog).getByRole('button', { name: 'Save' }))
  await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
  expect(sent(calls, 'PUT', put)).toEqual([{ workspaces: [1] }])
})

test('adding a workspace shows the password fields, needs the password to save, and hides and empties them when the addition is undone', async () => {
  fakeFetch({
    'GET /api/me/nodes': { body: { nodes: [node({ confirmed: true, workspaces: [1] })] } },
    [`PUT ${put}`]: { status: 204 },
  })
  const dialog = await openWorkspaces()
  fireEvent.click(within(dialog).getByRole('checkbox', { name: 'Team' }))
  const save = within(dialog).getByRole('button', { name: 'Save' }) as HTMLButtonElement
  expect(save.disabled).toBe(true)
  fireEvent.change(within(dialog).getByLabelText('Your password'), { target: { value: 'typed-pass' } })
  expect(save.disabled).toBe(false)
  fireEvent.click(within(dialog).getByRole('checkbox', { name: 'Team' }))
  expect(within(dialog).queryByLabelText('Your password')).toBeNull()
  fireEvent.click(within(dialog).getByRole('checkbox', { name: 'Team' }))
  expect((within(dialog).getByLabelText('Your password') as HTMLInputElement).value).toBe('')
})

test('a refused addition keeps the dialog, empties the secrets and can be tried again, and a double press sends one request', async () => {
  let ok = false
  let release: () => void = () => {}
  const calls = fakeFetch({
    'GET /api/me/nodes': { body: { nodes: [node({ confirmed: true, workspaces: [1] })] } },
    [`PUT ${put}`]: () =>
      new Promise((done) => {
        release = () => done(ok ? { status: 204 } : { status: 403, body: { error: 'x', code: 'wrong_password' } })
      }),
  })
  const dialog = await openWorkspaces()
  fireEvent.click(within(dialog).getByRole('checkbox', { name: 'Team' }))
  fireEvent.change(within(dialog).getByLabelText('Your password'), { target: { value: 'wrong-pass' } })
  const form = within(dialog).getByLabelText('Your password').closest('form') as HTMLFormElement
  fireEvent.submit(form)
  fireEvent.submit(form)
  await act(async () => release())
  await waitFor(() => expect(within(dialog).getAllByRole('alert').length).toBeGreaterThan(0))
  expect((within(dialog).getByLabelText('Your password') as HTMLInputElement).value).toBe('')
  expect(sent(calls, 'PUT', put)).toHaveLength(1)
  ok = true
  fireEvent.change(within(dialog).getByLabelText('Your password'), { target: { value: 'right-pass' } })
  fireEvent.click(within(dialog).getByRole('button', { name: 'Save' }))
  await act(async () => release())
  await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
  expect(sent(calls, 'PUT', put)).toEqual([
    { workspaces: [1, 2], password: 'wrong-pass', code: '' },
    { workspaces: [1, 2], password: 'right-pass', code: '' },
  ])
})

test('when the server says the set changed and a password is needed, the fields appear for the next try', async () => {
  const calls = fakeFetch({
    'GET /api/me/nodes': { body: { nodes: [node({ confirmed: true, workspaces: [1, 2] })] } },
    [`PUT ${put}`]: (call) =>
      (call.body as { password?: string }).password
        ? { status: 204 }
        : { status: 400, body: { error: 'x', code: 'current_password_required' } },
  })
  const dialog = await openWorkspaces()
  fireEvent.click(within(dialog).getByRole('checkbox', { name: 'Team' }))
  fireEvent.click(within(dialog).getByRole('button', { name: 'Save' }))
  await waitFor(() => expect(within(dialog).getByLabelText('Your password')).toBeTruthy())
  fireEvent.change(within(dialog).getByLabelText('Your password'), { target: { value: 'right-pass' } })
  fireEvent.click(within(dialog).getByRole('button', { name: 'Save' }))
  await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
  expect(sent(calls, 'PUT', put)).toEqual([{ workspaces: [1] }, { workspaces: [1], password: 'right-pass', code: '' }])
})

test('an addition refused after the same account signed in again elsewhere shows no error and a held one is not shown to the next login', async () => {
  let release: () => void = () => {}
  fakeFetch({
    'GET /api/me/nodes': { body: { nodes: [node({ confirmed: true, workspaces: [1] })] } },
    'GET /api/me/jobs': { body: { jobs: [] } },
    [`PUT ${put}`]: () =>
      new Promise((done) => {
        release = () => done({ status: 403, body: { error: 'x', code: 'wrong_password' } })
      }),
  })
  beginSession(1)
  rememberLogin(1, 'first-login')
  const dialog = await openWorkspaces()
  fireEvent.click(within(dialog).getByRole('checkbox', { name: 'Team' }))
  fireEvent.change(within(dialog).getByLabelText('Your password'), { target: { value: 'wrong-pass' } })
  fireEvent.click(within(dialog).getByRole('button', { name: 'Save' }))
  rememberLogin(1, 'second-login', Date.now() + 1000)
  await act(async () => release())
  await new Promise((r) => setTimeout(r, 20))
  expect(screen.queryAllByRole('alert')).toEqual([])
})

test('secrets typed for an addition that was then undone are not sent with the removal', async () => {
  const calls = fakeFetch({
    'GET /api/me/nodes': { body: { nodes: [node({ confirmed: true, workspaces: [1, 2] })] } },
    [`PUT ${put}`]: { status: 204 },
  })
  const dialog = await openWorkspaces()
  fireEvent.click(within(dialog).getByRole('checkbox', { name: 'Team' }))
  fireEvent.click(within(dialog).getByRole('checkbox', { name: 'Team' }))
  fireEvent.click(within(dialog).getByRole('checkbox', { name: 'Home' }))
  fireEvent.click(within(dialog).getByRole('checkbox', { name: 'Team' }))
  fireEvent.click(within(dialog).getByRole('button', { name: 'Save' }))
  await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
  expect(sent(calls, 'PUT', put)).toEqual([{ workspaces: [] }])
})

test('after the server asks for the password, a selection that no longer adds asks for nothing', async () => {
  const calls = fakeFetch({
    'GET /api/me/nodes': { body: { nodes: [node({ confirmed: true, workspaces: [1, 2] })] } },
    [`PUT ${put}`]: (call) =>
      (call.body as { workspaces: number[] }).workspaces.length === 1
        ? { status: 400, body: { error: 'x', code: 'current_password_required' } }
        : { status: 204 },
  })
  const dialog = await openWorkspaces()
  fireEvent.click(within(dialog).getByRole('checkbox', { name: 'Team' }))
  fireEvent.click(within(dialog).getByRole('button', { name: 'Save' }))
  await waitFor(() => expect(within(dialog).getByLabelText('Your password')).toBeTruthy())
  fireEvent.click(within(dialog).getByRole('checkbox', { name: 'Home' }))
  expect(within(dialog).queryByLabelText('Your password')).toBeNull()
  fireEvent.click(within(dialog).getByRole('button', { name: 'Save' }))
  await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
  expect(sent(calls, 'PUT', put)).toEqual([{ workspaces: [1] }, { workspaces: [] }])
})

test('every change of the selection empties the secrets, even when it still adds', async () => {
  fakeFetch({ 'GET /api/me/nodes': { body: { nodes: [node({ confirmed: true, workspaces: [1] })] } } })
  const dialog = await openWorkspaces()
  fireEvent.click(within(dialog).getByRole('checkbox', { name: 'Team' }))
  fireEvent.change(within(dialog).getByLabelText('Your password'), { target: { value: 'typed-pass' } })
  fireEvent.change(within(dialog).getByLabelText('Second-step code'), { target: { value: '123456' } })
  fireEvent.click(within(dialog).getByRole('checkbox', { name: 'Home' }))
  expect((within(dialog).getByLabelText('Your password') as HTMLInputElement).value).toBe('')
  expect((within(dialog).getByLabelText('Second-step code') as HTMLInputElement).value).toBe('')
})

test('a password challenge that arrives after the selection changed does not reopen the prompt', async () => {
  let release: () => void = () => {}
  fakeFetch({
    'GET /api/me/nodes': { body: { nodes: [node({ confirmed: true, workspaces: [1, 2] })] } },
    [`PUT ${put}`]: () =>
      new Promise((done) => {
        release = () => done({ status: 400, body: { error: 'x', code: 'current_password_required' } })
      }),
  })
  const dialog = await openWorkspaces()
  fireEvent.click(within(dialog).getByRole('checkbox', { name: 'Team' }))
  fireEvent.click(within(dialog).getByRole('button', { name: 'Save' }))
  fireEvent.click(within(dialog).getByRole('checkbox', { name: 'Home' }))
  await act(async () => release())
  await new Promise((r) => setTimeout(r, 20))
  expect(within(dialog).queryAllByRole('alert')).toEqual([])
  expect(within(dialog).queryByLabelText('Your password')).toBeNull()
  expect(screen.queryByRole('dialog')).not.toBeNull()
})

test('a challenge received after the same account signed in again elsewhere leaves the password prompt hidden', async () => {
  let release: () => void = () => {}
  fakeFetch({
    'GET /api/me/nodes': { body: { nodes: [node({ confirmed: true, workspaces: [1, 2] })] } },
    'GET /api/me/jobs': { body: { jobs: [] } },
    [`PUT ${put}`]: () =>
      new Promise((done) => {
        release = () => done({ status: 400, body: { error: 'x', code: 'current_password_required' } })
      }),
  })
  beginSession(1)
  rememberLogin(1, 'first-login')
  const dialog = await openWorkspaces()
  fireEvent.click(within(dialog).getByRole('checkbox', { name: 'Team' }))
  fireEvent.click(within(dialog).getByRole('button', { name: 'Save' }))
  rememberLogin(1, 'second-login', Date.now() + 1000)
  await act(async () => release())
  await new Promise((r) => setTimeout(r, 20))
  expect(screen.queryAllByRole('alert')).toEqual([])
  expect(within(dialog).queryByLabelText('Your password')).toBeNull()
})

test('a dialog opened before the login changed sends nothing for the next login', async () => {
  const calls = fakeFetch({
    'GET /api/me/nodes': { body: { nodes: [node({ confirmed: true, workspaces: [1] })] } },
    'PATCH /api/me/nodes/7': { status: 204 },
  })
  beginSession(1)
  rememberLogin(1, 'first-login')
  open()
  fireEvent.click(await screen.findByRole('button', { name: 'Rename Studio laptop' }))
  const rename = await screen.findByRole('dialog')
  fireEvent.change(within(rename).getByLabelText(/Name/), { target: { value: 'Desk' } })
  rememberLogin(1, 'second-login', Date.now() + 1000)
  fireEvent.click(within(rename).getByRole('button', { name: 'Save' }))
  await new Promise((r) => setTimeout(r, 20))
  expect(sent(calls, 'PATCH', '/api/me/nodes/7')).toHaveLength(0)
})

test('a workspaces dialog opened before the login changed sends nothing for the next login', async () => {
  const calls = fakeFetch({
    'GET /api/me/nodes': { body: { nodes: [node({ confirmed: true, workspaces: [1] })] } },
    'PUT /api/me/nodes/7/workspaces': { status: 204 },
  })
  beginSession(1)
  rememberLogin(1, 'first-login')
  const picker = await openWorkspaces()
  fireEvent.click(within(picker).getByRole('checkbox', { name: 'Home' }))
  rememberLogin(1, 'second-login', Date.now() + 1000)
  fireEvent.click(within(picker).getByRole('button', { name: 'Save' }))
  await new Promise((r) => setTimeout(r, 20))
  expect(sent(calls, 'PUT', put)).toHaveLength(0)
})

test('a pairing code already on screen goes away when the same account signs in again elsewhere', async () => {
  fakeFetch({
    'GET /api/me/nodes': { body: { nodes: [] } },
    'POST /api/me/nodes/pairing': { status: 201, body: made },
  })
  beginSession(1)
  rememberLogin(1, 'first-login')
  open()
  await screen.findByText('No computers yet')
  await ask('right-pass')
  fireEvent.click(screen.getByRole('button', { name: 'Make a code' }))
  await screen.findByText(CODE)
  rememberLogin(1, 'second-login', Date.now() + 1000)
  await act(async () => {
    window.dispatchEvent(new StorageEvent('storage'))
  })
  expect(screen.queryByText(CODE)).toBeNull()
  expect(screen.queryByRole('dialog')).toBeNull()
})

test('a pairing code already on screen goes away when the session ends', async () => {
  fakeFetch({
    'GET /api/me/nodes': { body: { nodes: [] } },
    'POST /api/me/nodes/pairing': { status: 201, body: made },
  })
  beginSession(1)
  open()
  await screen.findByText('No computers yet')
  await ask('right-pass')
  fireEvent.click(screen.getByRole('button', { name: 'Make a code' }))
  await screen.findByText(CODE)
  await act(async () => endSession())
  expect(screen.queryByText(CODE)).toBeNull()
})

test('a code on screen stays while nothing about the login changed', async () => {
  fakeFetch({
    'GET /api/me/nodes': { body: { nodes: [] } },
    'POST /api/me/nodes/pairing': { status: 201, body: made },
  })
  beginSession(1)
  rememberLogin(1, 'first-login')
  open()
  await screen.findByText('No computers yet')
  await ask('right-pass')
  fireEvent.click(screen.getByRole('button', { name: 'Make a code' }))
  await screen.findByText(CODE)
  await act(async () => {
    window.dispatchEvent(new StorageEvent('storage'))
  })
  expect(screen.getByText(CODE)).toBeTruthy()
})

for (const [word, confirmed] of [
  ['Remove', true],
  ['Reject', false],
] as const) {
  test(`a ${word.toLowerCase()} question already on screen goes away when the same account signs in again elsewhere`, async () => {
    const calls = fakeFetch({
      'GET /api/me/nodes': { body: { nodes: [node({ confirmed })] } },
      'DELETE /api/me/nodes/7': { status: 204 },
    })
    beginSession(1)
    rememberLogin(1, 'first-login')
    open()
    fireEvent.click(await screen.findByRole('button', { name: `${word} Studio laptop` }))
    await screen.findByRole('alertdialog')
    rememberLogin(1, 'second-login', Date.now() + 1000)
    await act(async () => {
      window.dispatchEvent(new StorageEvent('storage'))
    })
    expect(screen.queryByRole('alertdialog')).toBeNull()
    await new Promise((r) => setTimeout(r, 20))
    expect(sent(calls, 'DELETE', '/api/me/nodes/7')).toHaveLength(0)
  })
}

test('a removal sent before the login changed does not reload the list for the next login', async () => {
  let release = () => {}
  const calls = fakeFetch({
    'GET /api/me/nodes': { body: { nodes: [node({ confirmed: true })] } },
    'DELETE /api/me/nodes/7': () =>
      new Promise((done) => {
        release = () => done({ status: 204 })
      }),
  })
  beginSession(1)
  rememberLogin(1, 'first-login')
  open()
  fireEvent.click(await screen.findByRole('button', { name: 'Remove Studio laptop' }))
  await answer('Remove')
  await waitFor(() => expect(sent(calls, 'DELETE', '/api/me/nodes/7')).toHaveLength(1))
  rememberLogin(1, 'second-login', Date.now() + 1000)
  await act(async () => release())
  await new Promise((r) => setTimeout(r, 20))
  expect(sent(calls, 'GET', '/api/me/nodes')).toHaveLength(1)
})

test('a refusal that comes after the login changed is not shown to the next login', async () => {
  let release = () => {}
  const calls = fakeFetch({
    'GET /api/me/nodes': { body: { nodes: [node({ confirmed: false })] } },
    'DELETE /api/me/nodes/7': () =>
      new Promise((done) => {
        release = () => done({ status: 404, body: { error: 'x', code: 'not_found' } })
      }),
  })
  beginSession(1)
  rememberLogin(1, 'first-login')
  open()
  fireEvent.click(await screen.findByRole('button', { name: 'Reject Studio laptop' }))
  await answer('Reject')
  await waitFor(() => expect(sent(calls, 'DELETE', '/api/me/nodes/7')).toHaveLength(1))
  rememberLogin(1, 'second-login', Date.now() + 1000)
  await act(async () => release())
  await new Promise((r) => setTimeout(r, 20))
  expect(screen.queryAllByRole('alert')).toEqual([])
})

function changeLoginRightAfterTheNextClick() {
  document.addEventListener('click', () => rememberLogin(1, 'second-login', Date.now() + 1000), { once: true })
}

for (const [word, confirmed] of [
  ['Remove', true],
  ['Reject', false],
] as const) {
  test(`a ${word.toLowerCase()} question whose login changed between the click and the listener still goes away`, async () => {
    const calls = fakeFetch({
      'GET /api/me/nodes': { body: { nodes: [node({ confirmed })] } },
      'DELETE /api/me/nodes/7': { status: 204 },
    })
    beginSession(1)
    rememberLogin(1, 'first-login')
    open()
    const button = await screen.findByRole('button', { name: `${word} Studio laptop` })
    changeLoginRightAfterTheNextClick()
    fireEvent.click(button)
    await screen.findByRole('alertdialog')
    await act(async () => {
      window.dispatchEvent(new StorageEvent('storage'))
    })
    expect(screen.queryByRole('alertdialog')).toBeNull()
    expect(sent(calls, 'DELETE', '/api/me/nodes/7')).toHaveLength(0)
  })
}

test('a rename dialog whose login changed between the click and the listener still goes away', async () => {
  fakeFetch({ 'GET /api/me/nodes': { body: { nodes: [node({ confirmed: true, workspaces: [1] })] } } })
  beginSession(1)
  rememberLogin(1, 'first-login')
  open()
  const button = await screen.findByRole('button', { name: 'Rename Studio laptop' })
  changeLoginRightAfterTheNextClick()
  fireEvent.click(button)
  await screen.findByRole('dialog')
  await act(async () => {
    window.dispatchEvent(new StorageEvent('storage'))
  })
  expect(screen.queryByRole('dialog')).toBeNull()
})
