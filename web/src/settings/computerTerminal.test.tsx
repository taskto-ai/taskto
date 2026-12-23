// @vitest-environment jsdom

import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'
import type { ComputerNode, ComputerTerminals, Me, Workspace } from '../api'
import { t } from '../i18n'
import { endSession } from '../session'
import { type Call, fakeFetch } from '../test/fakes'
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
const node: ComputerNode = {
  id: 7,
  name: 'Studio laptop',
  os: 'linux',
  version: '1.2.3',
  address: '192.0.2.9',
  phrase: '',
  install: 'user',
  created_at: '2026-12-03T10:00:00.000Z',
  confirmed: true,
  workspaces: [1],
  behind: false,
  online: true,
  last_seen_at: null,
  last_address: null,
  doctor: null,
}
const FOLDER = '0123456789abcdef'
const shell = {
  id: 'abc123def',
  kind: 'shell',
  folder: FOLDER,
  account: '',
  opened_at: '2026-12-22T21:04:05Z',
  attachable: true,
}
const s = 'settings.computers.terminal'
const words = (key: string, params = {}) => t(`${s}.${key}` as Parameters<typeof t>[0], params)

let state: ComputerTerminals
let put: { status?: number; body?: object }
let ended: { status?: number; body?: object }
let calls: Call[]

beforeEach(() => {
  window.history.replaceState(null, '', '/')
  localStorage.clear()
  sessionStorage.clear()
  state = { enabled: true, on: false, computer: 'on', password_needed: true, terminals: [] }
  put = { status: 204 }
  ended = { status: 204 }
})
afterEach(() => {
  cleanup()
  endSession()
  vi.unstubAllGlobals()
})

async function open(over: Partial<ComputerNode> = {}) {
  calls = fakeFetch({
    'GET /api/me/nodes': { body: { nodes: [{ ...node, ...over }], workspaces_off: [] } },
    'GET /api/me/jobs': { body: { jobs: [] } },
    'GET /api/me/nodes/7/terminals': () => ({ body: state }),
    'GET /api/me/nodes/7/folders': {
      body: { online: true, folders: [{ id: FOLDER, label: 'Notes', write: false, state: 'offered' }] },
    },
    'PUT /api/me/nodes/7/terminal': () => put,
    'DELETE /api/me/nodes/7/terminals/abc123def': () => ended,
  })
  render(<SettingsPage me={me} workspace={home} tab="computers" />)
  fireEvent.click(await screen.findByRole('button', { name: 'Terminal Studio laptop' }))
  const dialog = await screen.findByRole('dialog', { name: words('title', { name: 'Studio laptop' }) })
  await waitFor(() => expect(calls.some((c) => c.path === '/api/me/nodes/7/terminals')).toBe(true))
  await act(async () => {})
  return dialog
}
const changes = () => calls.filter((c) => c.method !== 'GET').map((c) => [c.method, c.path, c.body])
const turnOn = () => screen.getByRole<HTMLButtonElement>('button', { name: words('turnOn') })
const password = () => screen.getByLabelText(new RegExp(t('settings.computers.password')))

test('turning it on says what it means and needs the password, which is sent once', async () => {
  const dialog = await open()
  for (const key of ['consent', 'consentServer', 'askAgain'])
    expect(dialog.textContent).toContain(words(key, { name: 'Studio laptop' }))
  expect(dialog.textContent).not.toContain(words('consentMac'))
  expect(turnOn().disabled).toBe(true)
  fireEvent.submit(dialog.querySelector('form') as HTMLFormElement)
  expect(changes()).toEqual([])
  fireEvent.change(password(), { target: { value: 'secret' } })
  state = { ...state, on: true }
  fireEvent.click(turnOn())
  const off = await screen.findByRole('button', { name: words('turnOff') })
  await waitFor(() => expect(document.activeElement).toBe(off))
  expect(changes()).toEqual([['PUT', '/api/me/nodes/7/terminal', { on: true, password: 'secret' }]])
  expect(screen.queryByLabelText(new RegExp(t('settings.computers.password')))).toBeNull()
})

test('a Mac says what sudo gives', async () => {
  const dialog = await open({ os: 'darwin' })
  expect(dialog.textContent).toContain(words('consentMac'))
})

test('a wrong password is said, and nothing shows as on', async () => {
  put = { status: 403, body: { error: 'wrong', code: 'wrong_password' } }
  await open()
  fireEvent.change(password(), { target: { value: 'nope' } })
  fireEvent.click(turnOn())
  expect(await screen.findByText(t('errors.wrong_password'))).toBeTruthy()
  expect(screen.queryByRole('button', { name: words('turnOff') })).toBeNull()
})

test('the computer’s own switch is shown with its command and can’t be changed here', async () => {
  for (const [computer, badge, command] of [
    ['off', 'off', '~/.local/share/taskto/node/bin/taskto node terminal on'],
    ['on', 'on', '~/.local/share/taskto/node/bin/taskto node terminal off'],
    ['offline', 'offline', null],
    ['unsupported', 'unsupported', null],
    ['unknown', 'unknown', null],
  ] as const) {
    state = { ...state, on: true, computer }
    const dialog = await open()
    const row = within(dialog).getByText(words('atComputer')).closest('li') as HTMLElement
    expect(within(row).getByText(words(badge))).toBeTruthy()
    expect(within(row).queryByRole('switch')).toBeNull()
    expect(within(row).queryAllByRole('button')).toHaveLength(command ? 1 : 0)
    expect(row.querySelector('code')?.textContent ?? null).toBe(command)
    cleanup()
  }
})

test('the command names the program where that computer’s install put it', async () => {
  const mac = 'Library/Application Support/taskto/node'
  for (const [os, install, program] of [
    ['linux', 'user', '~/.local/share/taskto/node/bin/taskto'],
    ['linux', 'protected', '/usr/local/libexec/taskto/taskto'],
    ['darwin', 'user', `~/"${mac}/bin/taskto"`],
    ['darwin', 'protected', `"/${mac}/libexec/taskto"`],
    ['windows', 'user', '& "$env:LOCALAPPDATA\\taskto\\node\\bin\\taskto.exe"'],
    ['windows', 'protected', null],
    ['linux', '', null],
    ['constructor', 'name', null],
  ] as const) {
    for (const [computer, turn] of [
      ['off', 'on'],
      ['on', 'off'],
    ] as const) {
      state = { ...state, computer }
      const dialog = await open({ os, install })
      expect(dialog.querySelector('code')?.textContent).toBe(`${program ?? 'taskto'} node terminal ${turn}`)
      const said = t('desk.computerTerminal.command.program', { computer: 'Studio laptop' })
      expect(dialog.textContent?.includes(said)).toBe(program === null)
      const powershell = t('desk.computerTerminal.command.powershell')
      expect(dialog.textContent?.includes(powershell)).toBe(os === 'windows' && program !== null)
      cleanup()
    }
  }
})

test('turning it off needs no password and says it is ending the open terminals', async () => {
  state = { ...state, on: true, terminals: [shell] }
  const dialog = await open()
  let finish = () => {}
  const waiting = new Promise<void>((resolve) => {
    finish = resolve
  })
  const real = globalThis.fetch
  vi.stubGlobal('fetch', async (...args: Parameters<typeof fetch>) => {
    if (args[1]?.method === 'PUT') await waiting
    return real(...args)
  })
  fireEvent.click(within(dialog).getByRole('button', { name: words('turnOff') }))
  expect(await screen.findByText(words('turningOff'))).toBeTruthy()
  state = { ...state, on: false, terminals: [] }
  finish()
  await waitFor(() => expect(turnOn()).toBeTruthy())
  expect(changes()).toEqual([['PUT', '/api/me/nodes/7/terminal', { on: false }]])
})

test('where the server allows none it says so and offers no way to turn it on, but still off', async () => {
  state = { ...state, enabled: false, computer: 'unknown' }
  const dialog = await open()
  expect(dialog.textContent).toContain(t('desk.computerTerminal.blocked.server'))
  expect(screen.queryByRole('button', { name: words('turnOn') })).toBeNull()
  cleanup()
  state = { ...state, on: true }
  await open()
  expect(screen.getByRole('button', { name: words('turnOff') })).toBeTruthy()
})

test('open terminals are listed with their folder, and any of them can be ended after a question', async () => {
  state = { ...state, on: true, terminals: [{ ...shell, attachable: false }] }
  const dialog = await open()
  const list = await within(dialog).findByRole('list', { name: words('list') })
  await waitFor(() => expect(list.textContent).toContain('Notes'))
  expect(list.textContent).toContain(words('otherSignIn'))
  fireEvent.click(within(list).getByRole('button', { name: /Notes/ }))
  expect(changes()).toEqual([])
  fireEvent.click(within(await screen.findByRole('alertdialog')).getByRole('button', { name: t('common.cancel') }))
  await act(async () => {})
  expect(changes()).toEqual([])
  fireEvent.click(within(list).getByRole('button', { name: /Notes/ }))
  const question = await screen.findByRole('alertdialog')
  expect(question.textContent).toContain(t('desk.computerTerminal.endWarning'))
  state = { ...state, terminals: [] }
  fireEvent.click(within(question).getByRole('button', { name: words('end') }))
  expect(await screen.findByText(words('none'))).toBeTruthy()
  expect(changes()).toEqual([['DELETE', '/api/me/nodes/7/terminals/abc123def', undefined]])
})

test('an open sign-in is listed by its account, not by a folder', async () => {
  state = { ...state, on: true, terminals: [{ ...shell, kind: 'sign_in', folder: '', account: 'grok' }] }
  const dialog = await open()
  const list = await within(dialog).findByRole('list', { name: words('list') })
  expect(list.textContent).toContain(t('desk.computerTerminal.signIn.listed', { account: 'Grok Build' }))
  expect(list.textContent).not.toContain(words('unlisted'))
})

test('a terminal that is already over leaves the list with no error', async () => {
  state = { ...state, on: true, terminals: [shell] }
  ended = { status: 404, body: { error: 'gone', code: 'node_terminal_not_found' } }
  const dialog = await open()
  fireEvent.click(await within(dialog).findByRole('button', { name: /Notes/ }))
  state = { ...state, terminals: [] }
  fireEvent.click(within(await screen.findByRole('alertdialog')).getByRole('button', { name: words('end') }))
  expect(await screen.findByText(words('none'))).toBeTruthy()
  expect(screen.queryByRole('alert')).toBeNull()
})
