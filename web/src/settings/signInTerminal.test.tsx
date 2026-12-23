// @vitest-environment jsdom

import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'
import type { CliAccount, ComputerNode, ComputerTerminals } from '../api'
import { t } from '../i18n'
import { rememberLogin } from '../offline/pendingSignOut'
import { beginSession, resetSession } from '../session'
import { type Call, fakeFetch } from '../test/fakes'
import { fakeTerminalPage, sockets } from '../test/terminal'
import { CliAccountsTab } from './CliAccountsTab'

vi.mock('@xterm/xterm', async () => ({ Terminal: (await import('../test/terminal')).FakeTerminal }))
vi.mock('@xterm/addon-fit', async () => ({ FitAddon: (await import('../test/terminal')).FakeFit }))
vi.mock('@xterm/addon-webgl', async () => ({ WebglAddon: (await import('../test/terminal')).FakeWebgl }))

const ID = 'abc123def'
const TERMINALS = '/api/me/nodes/7/terminals'
const CHECK = '/api/me/cli-accounts/codex-2/check'
const on: ComputerTerminals = { enabled: true, on: true, computer: 'on', password_needed: false, terminals: [] }
const names = { account: 'Codex (account 2)', computer: 'Studio laptop' }

const account = (state: CliAccount['state']): CliAccount => ({
  id: 'codex-2',
  cli: 'codex',
  slot: 2,
  label: '',
  name: 'Codex',
  available: true,
  state,
  auth_method: '',
  limits: [],
  limits_at: null,
  login:
    state === 'connected'
      ? null
      : {
          cli: 'codex',
          state: 'failed',
          reason: 'link_not_recognised',
          url_trusted: false,
          needs_code: false,
          started_at: '2026-12-04T10:00:00Z',
        },
  node_id: 7,
  node_name: 'Studio laptop',
  node_online: true,
})

const laptop: ComputerNode = {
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

let terminals: ComputerTerminals
let node: ComputerNode
let state: CliAccount['state']
let opened: { status?: number; body: object }
let checked: () => object | Promise<object>
let ending: Promise<void>
let calls: Call[]

function show() {
  calls = fakeFetch({
    'GET /api/me/cli-switching': { body: { enabled: false, queue: [], available: [] } },
    'GET /api/me/nodes': () => ({ body: { nodes: [node] } }),
    'GET /api/me/cli-accounts': () => ({ body: { enabled: true, mode: 'local', accounts: [account(state)] } }),
    [`GET ${TERMINALS}`]: () => ({ body: terminals }),
    [`POST ${TERMINALS}`]: () => opened,
    [`DELETE ${TERMINALS}/${ID}`]: () => ending.then(() => ({ status: 204 })),
    [`POST ${CHECK}`]: () => checked(),
  })
  render(<CliAccountsTab user={3} computers />)
}

beforeEach(() => {
  beginSession(3)
  fakeTerminalPage()
  terminals = on
  node = laptop
  state = 'reconnect'
  checked = () => ({ body: account(state) })
  ending = Promise.resolve()
  opened = { status: 201, body: { id: ID } }
})
afterEach(() => {
  cleanup()
  resetSession()
  vi.unstubAllGlobals()
  localStorage.clear()
})

const posts = (path: string) => calls.filter((c) => c.method === 'POST' && c.path === path).map((c) => c.body)
const toggle = () => screen.findByRole('button', { name: t('settings.cliAccounts.onComputer.terminal') })
const start = () => screen.getByRole<HTMLButtonElement>('button', { name: t('settings.cliAccounts.onComputer.start') })
const screenOf = () => screen.queryByRole('region', { name: t('desk.computerTerminal.signIn.name', names) })
const stillOut = () => screen.queryByText(/still isn’t signed in on Studio laptop/)

async function launch() {
  show()
  fireEvent.click(await toggle())
  fireEvent.click(start())
  await waitFor(() => expect(sockets).toHaveLength(1))
  sockets[0].open()
  sockets[0].emit({ type: 'ready', id: ID })
}

test('the terminal is opened for the account alone, with no folder and no command', async () => {
  terminals = { ...on, password_needed: true }
  show()
  fireEvent.click(await toggle())
  expect(start().disabled).toBe(true)
  fireEvent.change(screen.getByLabelText(new RegExp(t('settings.computers.password'))), { target: { value: 'secret' } })
  fireEvent.click(start())
  await waitFor(() => expect(sockets).toHaveLength(1))
  expect(posts(TERMINALS)).toEqual([{ kind: 'sign_in', account: 'codex-2', cols: 80, rows: 24, password: 'secret' }])
  expect(sockets[0].url.pathname).toBe(`${TERMINALS}/${ID}/live`)
  expect(screenOf()?.textContent).toContain(t('desk.computerTerminal.signIn.about', names))
  expect(document.body.innerHTML).not.toContain('secret')
})

test('on a server in local mode an account on a computer gets that computer’s command alone', async () => {
  show()
  await toggle()
  const command = screen.getByLabelText<HTMLInputElement>(t('settings.cliAccounts.onComputer.command'))
  expect(command.value).toBe('~/.local/share/taskto/node/bin/taskto node login codex --account 2')
  expect(screen.queryByText(t('settings.cliAccounts.onServer.help'))).toBeNull()
})

test('its end asks the computer once, and only a yes shows the account as signed in', async () => {
  await launch()
  expect(posts(CHECK)).toEqual([])
  sockets[0].emit({ type: 'ended', reason: 'exited' })
  await waitFor(() => expect(stillOut()).toBeTruthy())
  expect(posts(CHECK)).toEqual([{ node_id: 7 }])
  expect(screenOf()?.textContent).toContain(t('desk.computerTerminal.signIn.exited'))

  fireEvent.click(await toggle())
  await waitFor(() => expect(screenOf()).toBeNull())
  fireEvent.click(await toggle())
  opened = { status: 201, body: { id: 'second99' } }
  await waitFor(() => expect(start().disabled).toBe(false))
  fireEvent.click(start())
  await waitFor(() => expect(sockets).toHaveLength(2))
  expect(stillOut()).toBeNull()
  sockets[1].open()
  sockets[1].emit({ type: 'ready', id: 'second99' })
  state = 'connected'
  sockets[1].emit({ type: 'ended', reason: 'exited' })
  expect(await screen.findByText('Connected')).toBeTruthy()
  expect(posts(CHECK)).toHaveLength(2)
  expect(screenOf()).toBeNull()
})

test('a terminal that is gone when the page comes back asks the computer too', async () => {
  await launch()
  sockets[0].emit({ type: 'gone' })
  await waitFor(() => expect(stillOut()).toBeTruthy())
  expect(posts(CHECK)).toEqual([{ node_id: 7 }])
})

test('it is not offered on Windows, where no command signs in', async () => {
  node = { ...laptop, os: 'windows' }
  show()
  await waitFor(() => expect(calls.filter((c) => c.path === '/api/me/nodes').length).toBe(2))
  await act(async () => {})
  expect(screen.queryByRole('button', { name: t('settings.cliAccounts.onComputer.terminal') })).toBeNull()
})

test.each([true, false])('ending it by hand asks the computer once, with its last word seen: %s', async (said) => {
  let end = () => {}
  ending = new Promise((resolve) => (end = resolve))
  await launch()
  fireEvent.click(screen.getByRole('button', { name: t('desk.endTerminal') }))
  const question = screen.getByRole('alertdialog')
  expect(question.textContent).toContain(t('desk.computerTerminal.signIn.endWarning'))
  fireEvent.click(within(question).getByRole('button', { name: t('desk.endTerminal') }))
  await waitFor(() => expect(calls.some((c) => c.method === 'DELETE')).toBe(true))
  if (said) sockets[0].emit({ type: 'ended', reason: 'closed' })
  await act(async () => {})
  expect(posts(CHECK)).toEqual([])
  end()
  await waitFor(() => expect(stillOut()).toBeTruthy())
  await act(async () => {})
  expect(posts(CHECK)).toHaveLength(1)
  expect(screenOf()).toBeNull()
})

test('a hidden sign-in is found again and not started twice', async () => {
  await launch()
  terminals = {
    ...on,
    terminals: [
      { id: 'other1', kind: 'sign_in', folder: '', account: 'codex', opened_at: '', attachable: true },
      { id: 'other2', kind: 'sign_in', folder: '', account: 'codex-2', opened_at: '', attachable: false },
      { id: ID, kind: 'sign_in', folder: '', account: 'codex-2', opened_at: '', attachable: true },
    ],
  }
  const reads = () => calls.filter((c) => c.method === 'GET' && c.path === TERMINALS).length
  const before = reads()
  fireEvent.click(screen.getByRole('button', { name: t('desk.hideTerminal') }))
  expect(document.activeElement).toBe(await toggle())
  await waitFor(() => expect(reads()).toBeGreaterThan(before))
  await act(async () => {})
  expect(posts(CHECK)).toEqual([])
  fireEvent.click(await toggle())
  await waitFor(() => expect(sockets).toHaveLength(2))
  expect(sockets[1].url.pathname).toBe(`${TERMINALS}/${ID}/live`)
  expect(posts(TERMINALS)).toHaveLength(1)
})

test('a switch that is off is named, and nothing can be started', async () => {
  terminals = { ...on, computer: 'off' }
  show()
  fireEvent.click(await toggle())
  expect(screen.getByText(/taskto node terminal on$/)).toBeTruthy()
  expect(screen.queryByRole('button', { name: t('settings.cliAccounts.onComputer.start') })).toBeNull()
  terminals = on
  fireEvent.click(screen.getByRole('button', { name: t('desk.computerTerminal.checkAgain') }))
  await waitFor(() => expect(start().disabled).toBe(false))
})

test.each<Partial<ComputerTerminals>>([{ enabled: false, computer: 'unknown' }, { computer: 'unsupported' }])(
  'it is not offered where it can’t work: %o',
  async (over) => {
    terminals = { ...on, ...over }
    show()
    await waitFor(() => expect(calls.some((c) => c.path === TERMINALS)).toBe(true))
    await act(async () => {})
    expect(screen.queryByRole('button', { name: t('settings.cliAccounts.onComputer.terminal') })).toBeNull()
    expect(screen.getByRole('button', { name: 'Try again' })).toBeTruthy()
  },
)

test('a refusal is said and leaves the way to try again', async () => {
  opened = { status: 409, body: { error: 'x', code: 'cli_account_elsewhere' } }
  show()
  fireEvent.click(await toggle())
  fireEvent.click(start())
  expect(await screen.findByText(t('errors.cli_account_elsewhere'))).toBeTruthy()
  await waitFor(() => expect(start().disabled).toBe(false))
  expect(sockets).toHaveLength(0)
})

test('another login of the same person closes the terminal and forgets what was typed', async () => {
  rememberLogin(3, 's1')
  await launch()
  sockets[0].emit({ type: 'output', start: 0, data: btoa('one-time code') })
  terminals = { ...on, password_needed: true }
  rememberLogin(3, 's2')
  fireEvent(window, new StorageEvent('storage'))
  await waitFor(() => expect(screenOf()).toBeNull())
  expect(sockets[0].readyState).toBe(3)
  fireEvent.click(await toggle())
  const password = await screen.findByLabelText<HTMLInputElement>(new RegExp(t('settings.computers.password')))
  fireEvent.change(password, { target: { value: 'half' } })
  rememberLogin(3, 's3')
  fireEvent(window, new StorageEvent('storage'))
  await waitFor(() => expect(screen.queryByLabelText(new RegExp(t('settings.computers.password')))).toBeNull())
  fireEvent.click(await toggle())
  expect((await screen.findByLabelText<HTMLInputElement>(new RegExp(t('settings.computers.password')))).value).toBe('')
})

test('an answer about the terminal before says nothing about the one that runs now', async () => {
  let answer = (_: object) => {}
  await launch()
  checked = () => new Promise((resolve) => (answer = resolve))
  sockets[0].emit({ type: 'ended', reason: 'exited' })
  await waitFor(() => expect(posts(CHECK)).toHaveLength(1))
  fireEvent.click(await toggle())
  fireEvent.click(await toggle())
  opened = { status: 201, body: { id: 'second99' } }
  await waitFor(() => expect(start().disabled).toBe(false))
  fireEvent.click(start())
  await waitFor(() => expect(sockets).toHaveLength(2))
  await act(async () => answer({ body: account('reconnect') }))
  expect(stillOut()).toBeNull()
})

test('a sign-in that worked keeps the keyboard in the account', async () => {
  await launch()
  screen.getByRole('button', { name: t('desk.hideTerminal') }).focus()
  state = 'connected'
  sockets[0].emit({ type: 'ended', reason: 'exited' })
  const said = await screen.findByText(/is signed in\.$/)
  await waitFor(() => expect(document.activeElement?.contains(said)).toBe(true))
  expect(document.activeElement).not.toBe(document.body)
})
