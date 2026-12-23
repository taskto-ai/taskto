// @vitest-environment jsdom

import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'
import type { ComputerNode, ComputerTerminals, NodeFolder } from '../api'
import { t } from '../i18n'
import { rememberLogin } from '../offline/pendingSignOut'
import { beginSession, endSession } from '../session'
import { type Call, fakeFetch } from '../test/fakes'
import { fakeTerminalPage, sockets, view } from '../test/terminal'
import { DeskTerminals, useDeskTerminal } from './DeskTerminal'

vi.mock('@xterm/xterm', async () => ({ Terminal: (await import('../test/terminal')).FakeTerminal }))
vi.mock('@xterm/addon-fit', async () => ({ FitAddon: (await import('../test/terminal')).FakeFit }))
vi.mock('@xterm/addon-webgl', async () => ({ WebglAddon: (await import('../test/terminal')).FakeWebgl }))

const computer = (id: number, name: string, over: Partial<ComputerNode> = {}): ComputerNode => ({
  id,
  name,
  os: 'linux',
  version: '1.2.3',
  address: '192.0.2.9',
  phrase: '',
  install: 'user',
  created_at: '2026-12-03T10:00:00.000Z',
  confirmed: true,
  workspaces: [4],
  behind: false,
  online: true,
  last_seen_at: null,
  last_address: null,
  doctor: null,
  ...over,
})
const ready: ComputerTerminals = { enabled: true, on: true, computer: 'on', password_needed: false, terminals: [] }
const NOTES: NodeFolder = { id: '0123456789abcdef', label: 'Notes', write: false, state: 'offered' }
const GONE: NodeFolder = { id: 'fedcba9876543210', label: 'Old', write: false, state: 'missing' }
const ID = 'abc123def'

let nodes: ComputerNode[]
let states: Record<number, ComputerTerminals>
let container: { enabled: boolean; ids: string[] }
let opened: { status?: number; body: object }
let ended: { status?: number; body?: object }
let folders: { status?: number; body: object }
let broken: number[]
let calls: Call[]

function Controls() {
  const { button, panel } = useDeskTerminal()
  return (
    <>
      {button}
      {panel}
    </>
  )
}

function desk(computers = true) {
  const routes: Parameters<typeof fakeFetch>[0] = {
    'GET /api/workspaces/4/terminals': () => ({ body: container }),
    'GET /api/me/nodes': () => ({ body: { nodes, workspaces_off: [] } }),
  }
  for (const { id } of nodes) {
    routes[`GET /api/me/nodes/${id}/terminals`] = () =>
      broken.includes(id) ? { status: 503, body: { error: 'busy', code: 'busy_retry' } } : { body: states[id] }
    routes[`GET /api/me/nodes/${id}/folders`] = () => folders
    routes[`POST /api/me/nodes/${id}/terminals`] = () => opened
    routes[`DELETE /api/me/nodes/${id}/terminals/${ID}`] = () => ended
  }
  calls = fakeFetch(routes)
  render(
    <DeskTerminals workspace={4} user={3} computers={computers}>
      <Controls />
    </DeskTerminals>,
  )
}

beforeEach(() => {
  beginSession(3)
  localStorage.clear()
  fakeTerminalPage()
  nodes = [computer(7, 'Studio laptop')]
  states = { 7: ready, 8: ready }
  container = { enabled: false, ids: [] }
  opened = { status: 201, body: { id: ID } }
  ended = { status: 204 }
  folders = { body: { online: true, folders: [NOTES, GONE] } }
  broken = []
})
afterEach(() => {
  cleanup()
  endSession()
  vi.unstubAllGlobals()
})

const posts = () => calls.filter((c) => c.method === 'POST').map((c) => [c.path, c.body])
const start = () => screen.getByRole<HTMLButtonElement>('button', { name: t('desk.computerTerminal.start') })
const about = (folder: string, name = 'Studio laptop') => t('desk.computerTerminal.reach', { folder, computer: name })
async function ask() {
  fireEvent.click(await screen.findByRole('button', { name: t('desk.computerTerminal.open') }))
  return screen.findByRole('dialog')
}
async function launch() {
  await ask()
  await waitFor(() => expect(start().disabled).toBe(false))
  fireEvent.click(start())
  await waitFor(() => expect(sockets).toHaveLength(1))
  sockets[0].open()
  sockets[0].emit({ type: 'ready', id: ID })
  return sockets[0]
}

test('without paired computers, or where the server allows no terminals on them, nothing is offered', async () => {
  await act(async () => desk(false))
  expect(screen.queryByRole('button')).toBeNull()
  expect(calls.some((c) => c.path.startsWith('/api/me/nodes'))).toBe(false)
  cleanup()
  states[7] = { ...ready, enabled: false, computer: 'unknown' }
  desk()
  await waitFor(() => expect(calls.some((c) => c.path === '/api/me/nodes/7/terminals')).toBe(true))
  await act(async () => {})
  expect(screen.queryByRole('button')).toBeNull()
})

test('the dialog says the folder is no limit, asks the password once and sends only ids', async () => {
  states[7] = { ...ready, password_needed: true }
  desk()
  const dialog = await ask()
  await within(dialog).findByLabelText(t('desk.computerTerminal.folder'))
  expect(dialog.textContent).toContain(about(t('desk.computerTerminal.yourHome')))
  expect(dialog.textContent).toContain(t('desk.computerTerminal.noWall'))
  const folder = within(dialog).getByLabelText<HTMLSelectElement>(t('desk.computerTerminal.folder'))
  expect([...folder.options].map((o) => o.value)).toEqual(['home', NOTES.id])
  fireEvent.change(folder, { target: { value: NOTES.id } })
  expect(dialog.textContent).toContain(about('Notes'))
  expect(start().disabled).toBe(true)
  fireEvent.change(screen.getByLabelText(new RegExp(t('settings.computers.password'))), { target: { value: 'secret' } })
  fireEvent.click(start())
  await waitFor(() => expect(sockets).toHaveLength(1))
  expect(posts()).toEqual([
    ['/api/me/nodes/7/terminals', { kind: 'shell', folder: NOTES.id, cols: 80, rows: 24, password: 'secret' }],
  ])
  expect(sockets[0].url.pathname).toBe(`/api/me/nodes/7/terminals/${ID}/live`)
  sockets[0].open()
  expect(sockets[0].sent[0]).toEqual({ op: 'attach', after: 0, cols: 90, rows: 28 })
  sockets[0].emit({ type: 'ready', id: ID })
  expect(screen.getByText(about('Notes'))).toBeTruthy()
  expect(screen.queryByText(t('desk.terminalTemporary'))).toBeNull()
})

test('each switch that is off is named with where to change it, and no terminal can be opened', async () => {
  const cases: [Partial<ComputerTerminals>, string, string?][] = [
    [{ computer: 'offline' }, 'offline'],
    [{ computer: 'unsupported' }, 'unsupported'],
    [{ computer: 'off' }, 'computer', '~/.local/share/taskto/node/bin/taskto node terminal on'],
    [{ computer: 'unknown' }, 'unknown'],
    [{ on: false }, 'settings'],
  ]
  for (const [state, key, command] of cases) {
    states[7] = { ...ready, ...state }
    desk()
    const dialog = await ask()
    const text = t(`desk.computerTerminal.blocked.${key}` as Parameters<typeof t>[0], { computer: 'Studio laptop' })
    await waitFor(() => expect(dialog.textContent).toContain(text))
    expect(start().disabled).toBe(true)
    expect(dialog.querySelector('code')?.textContent).toBe(command)
    expect(within(dialog).queryByRole('link')?.getAttribute('href') ?? null).toBe(
      key === 'settings' ? '/w/4/settings/computers' : null,
    )
    fireEvent.submit(dialog.querySelector('form') as HTMLFormElement)
    expect(posts()).toEqual([])
    cleanup()
  }
})

test('a computer turned on after the dialog opened is seen with Check again', async () => {
  states[7] = { ...ready, computer: 'off' }
  desk()
  await ask()
  const again = await screen.findByRole('button', { name: t('desk.computerTerminal.checkAgain') })
  states[7] = ready
  again.focus()
  fireEvent.click(again)
  await waitFor(() => expect(start().disabled).toBe(false))
  await waitFor(() => expect(document.activeElement).toBe(screen.getByLabelText(t('desk.computerTerminal.folder'))))
})

test('the terminal opens on the chosen computer only, and an offline one never falls back to another', async () => {
  nodes = [computer(7, 'Studio laptop'), computer(8, 'Office tower'), computer(9, 'New one', { confirmed: false })]
  states[7] = { ...ready, computer: 'offline' }
  desk()
  const dialog = await ask()
  const choice = await within(dialog).findByLabelText<HTMLSelectElement>(t('desk.computerTerminal.computer'))
  expect([...choice.options].map((o) => o.text)).toEqual(['Studio laptop', 'Office tower'])
  expect(choice.value).toBe('8')
  fireEvent.change(choice, { target: { value: '7' } })
  await waitFor(() =>
    expect(dialog.textContent).toContain(t('desk.computerTerminal.blocked.offline', { computer: 'Studio laptop' })),
  )
  expect(start().disabled).toBe(true)
  fireEvent.change(choice, { target: { value: '8' } })
  await waitFor(() => expect(start().disabled).toBe(false))
  fireEvent.click(start())
  await waitFor(() =>
    expect(posts()).toEqual([['/api/me/nodes/8/terminals', { kind: 'shell', folder: 'home', cols: 80, rows: 24 }]]),
  )
})

test('a chosen computer that leaves the list is never replaced by another', async () => {
  nodes = [computer(7, 'Studio laptop'), computer(8, 'Office tower')]
  desk()
  const dialog = await ask()
  const choice = await within(dialog).findByLabelText<HTMLSelectElement>(t('desk.computerTerminal.computer'))
  fireEvent.change(choice, { target: { value: '8' } })
  await waitFor(() => expect(start().disabled).toBe(false))
  const asked = () => calls.filter((c) => c.path === '/api/me/nodes/8/terminals').length
  const before = asked()
  broken = [8]
  fireEvent.focus(window)
  await waitFor(() => expect(asked()).toBeGreaterThan(before))
  await act(async () => {})
  expect(choice.value).toBe('8')
  expect(start().disabled).toBe(false)
  nodes = [computer(7, 'Studio laptop')]
  fireEvent.focus(window)
  expect(await screen.findByText(t('desk.computerTerminal.left', { computer: 'Office tower' }))).toBeTruthy()
  expect(choice.value).toBe('8')
  expect(start().disabled).toBe(true)
  fireEvent.submit(dialog.querySelector('form') as HTMLFormElement)
  expect(posts()).toEqual([])
})

test('folders that can’t be listed are said, and the home folder still works', async () => {
  folders = { status: 503, body: { error: 'busy', code: 'busy_retry' } }
  desk()
  await ask()
  expect(await screen.findByText(t('desk.computerTerminal.foldersFailed', { computer: 'Studio laptop' }))).toBeTruthy()
  expect(start().disabled).toBe(false)
  folders = { body: { online: true, folders: [NOTES] } }
  fireEvent.click(screen.getByRole('button', { name: t('desk.computerTerminal.checkAgain') }))
  expect(await screen.findByRole('option', { name: 'Notes' })).toBeTruthy()
})

test('a refusal is said in the dialog, asks the computer again and opens no screen', async () => {
  opened = { status: 409, body: { error: 'gone', code: 'node_terminal_folder_gone' } }
  desk()
  await ask()
  await waitFor(() => expect(start().disabled).toBe(false))
  const before = calls.filter((c) => c.path === '/api/me/nodes/7/terminals' && c.method === 'GET').length
  fireEvent.click(start())
  expect(await screen.findByText(t('errors.node_terminal_folder_gone'))).toBeTruthy()
  await waitFor(() =>
    expect(calls.filter((c) => c.path === '/api/me/nodes/7/terminals' && c.method === 'GET').length).toBeGreaterThan(
      before,
    ),
  )
  expect(sockets).toHaveLength(0)
})

test('an account with no password is told so', async () => {
  states[7] = { ...ready, password_needed: true }
  opened = { status: 403, body: { error: 'no password', code: 'reauth_unavailable' } }
  desk()
  await ask()
  fireEvent.change(await screen.findByLabelText(new RegExp(t('settings.computers.password'))), {
    target: { value: 'x' },
  })
  fireEvent.click(start())
  expect(await screen.findByText(t('desk.computerTerminal.noPassword'))).toBeTruthy()
})

test('a detached terminal says it may still run, and attaches again after the last byte, with a gap said', async () => {
  desk()
  const ws = await launch()
  ws.emit({ type: 'output', start: 0, data: btoa('hello') })
  ws.drop()
  expect(screen.getByText(t('desk.computerTerminal.detached', { computer: 'Studio laptop' }))).toBeTruthy()
  fireEvent.click(screen.getByRole('button', { name: t('desk.reconnectTerminal') }))
  sockets[1].open()
  expect(sockets[1].sent[0]).toEqual({ op: 'attach', after: 5, cols: 90, rows: 28 })
  sockets[1].emit({ type: 'ready', id: ID })
  sockets[1].emit({ type: 'output', start: 400, data: btoa('later') })
  expect(view.resets).toBe(1)
  expect(screen.getByText(t('desk.terminalGap'))).toBeTruthy()
  expect(screen.getByText(about(t('desk.computerTerminal.yourHome')))).toBeTruthy()
})

const REASONS = [
  'exited',
  'closed',
  'idle',
  'expired',
  'lost',
  'off',
  'lease',
  'no_grant',
  'removed',
  'signed_out',
  'turned_off',
  'access_lost',
  'server_stopped',
  'failed',
] as const

test('each way a terminal ends is said in its own words, and an unknown one in general words', async () => {
  const said = new Set<string>()
  for (const reason of REASONS) {
    desk()
    const ws = await launch()
    ws.emit({ type: 'ended', reason })
    const text = t(`desk.computerTerminal.ended.${reason}`, { computer: 'Studio laptop' })
    expect(screen.getByRole('status').textContent).toBe(text)
    expect(screen.queryByRole('button', { name: t('desk.reconnectTerminal') })).toBeNull()
    said.add(text)
    cleanup()
    sockets.length = 0
  }
  expect(said.size).toBe(REASONS.length)
  desk()
  const ws = await launch()
  ws.emit({ type: 'ended', reason: 'constructor' })
  expect(screen.getByRole('status').textContent).toBe(t('desk.terminalEnded'))
})

test('the menu resumes only this sign-in’s terminals, beside the container’s own', async () => {
  container = { enabled: true, ids: [] }
  const mine = {
    id: ID,
    kind: 'shell',
    folder: NOTES.id,
    account: '',
    opened_at: '2026-12-22T21:04:05Z',
    attachable: true,
  }
  states[7] = { ...ready, terminals: [mine, { ...mine, id: 'ffffff999', attachable: false }] }
  desk()
  await waitFor(() => expect(calls.some((c) => c.path === '/api/me/nodes/7/terminals')).toBe(true))
  await act(async () => {})
  fireEvent.click(await screen.findByRole('button', { name: t('desk.terminal') }))
  expect(screen.getAllByRole('menuitem').map((x) => x.textContent)).toEqual([
    t('desk.newTerminal'),
    t('desk.computerTerminal.open'),
    t('desk.computerTerminal.resume', { id: 'abc123', computer: 'Studio laptop' }),
  ])
  fireEvent.click(screen.getByText(t('desk.computerTerminal.resume', { id: 'abc123', computer: 'Studio laptop' })))
  await waitFor(() => expect(sockets).toHaveLength(1))
  sockets[0].open()
  sockets[0].emit({ type: 'ready', id: ID })
  expect(await screen.findByText(about('Notes'))).toBeTruthy()
  expect(sockets).toHaveLength(1)
})

test('the menu names a sign-in by its account, and shows it as one', async () => {
  const signIn = { id: ID, kind: 'sign_in', folder: '', account: 'codex-2', opened_at: '', attachable: true }
  const names = { account: 'Codex (account 2)', computer: 'Studio laptop' }
  states[7] = { ...ready, terminals: [signIn] }
  desk()
  fireEvent.click(await screen.findByRole('button', { name: t('desk.terminal') }))
  fireEvent.click(screen.getByText(t('desk.computerTerminal.signIn.resume', names)))
  await waitFor(() => expect(sockets).toHaveLength(1))
  expect(screen.getByRole('region', { name: t('desk.computerTerminal.signIn.name', names) }).textContent).toContain(
    t('desk.computerTerminal.signIn.about', names),
  )
})

const deletes = () => calls.filter((c) => c.method === 'DELETE').map((c) => c.path)
async function endIt() {
  fireEvent.click(screen.getByRole('button', { name: t('desk.endTerminal') }))
  fireEvent.click(within(screen.getByRole('alertdialog')).getByRole('button', { name: t('desk.endTerminal') }))
  await act(async () => {})
}

test('ending asks first, says the files stay, and hides the terminal once the server ended it', async () => {
  desk()
  await launch()
  fireEvent.click(screen.getByRole('button', { name: t('desk.endTerminal') }))
  const question = screen.getByRole('alertdialog')
  expect(question.textContent).toContain(t('desk.computerTerminal.endWarning'))
  expect(deletes()).toEqual([])
  fireEvent.click(within(question).getByRole('button', { name: t('desk.endTerminal') }))
  await waitFor(() => expect(screen.queryByRole('region')).toBeNull())
  expect(deletes()).toEqual([`/api/me/nodes/7/terminals/${ID}`])
})

test('an ending the server refused leaves the terminal on the screen, and one with no connection still works', async () => {
  ended = { status: 502, body: { error: 'failed', code: 'node_terminal_failed' } }
  desk()
  const ws = await launch()
  ws.drop()
  await endIt()
  expect((await screen.findByRole('alert')).textContent).toBe(t('errors.node_terminal_failed'))
  expect(screen.getByRole('region')).toBeTruthy()
  ended = { status: 404, body: { error: 'gone', code: 'node_terminal_not_found' } }
  await endIt()
  await waitFor(() => expect(screen.queryByRole('region')).toBeNull())
  expect(deletes()).toHaveLength(2)
})

test('hiding only detaches, and gives the keyboard back to the terminal button', async () => {
  desk()
  const ws = await launch()
  fireEvent.click(screen.getByRole('button', { name: t('desk.hideTerminal') }))
  expect(ws.readyState).toBe(3)
  expect(deletes()).toEqual([])
  expect(document.activeElement).toBe(screen.getByRole('button', { name: t('desk.computerTerminal.open') }))
})

test('the same person signing in again in another tab closes the screen of the old login', async () => {
  rememberLogin(3, 's1')
  desk()
  const ws = await launch()
  fireEvent(window, new StorageEvent('storage'))
  expect(screen.getByRole('region')).toBeTruthy()
  rememberLogin(3, 's2')
  fireEvent(window, new StorageEvent('storage'))
  expect(screen.queryByRole('region')).toBeNull()
  expect(ws.readyState).toBe(3)
})

test('nothing typed or shown is kept in the browser', async () => {
  const kept = vi.spyOn(Storage.prototype, 'setItem')
  desk()
  const ws = await launch()
  act(() => view.data('typed-marker'))
  ws.emit({ type: 'output', start: 0, data: btoa('shown-marker') })
  fireEvent.click(screen.getByRole('button', { name: t('desk.hideTerminal') }))
  expect(ws.sent).toContainEqual({ op: 'input', data: 'typed-marker' })
  expect(JSON.stringify(kept.mock.calls)).not.toMatch(/typed-marker|shown-marker/)
  expect(document.body.innerHTML).not.toMatch(/shown-marker/)
  kept.mockRestore()
})

test('a computer that was removed still leaves its reason on the screen', async () => {
  desk()
  const ws = await launch()
  nodes = []
  ws.emit({ type: 'ended', reason: 'removed' })
  await waitFor(() => expect(calls.filter((c) => c.path === '/api/me/nodes').length).toBeGreaterThan(2))
  await act(async () => {})
  expect(screen.getByText(t('desk.computerTerminal.ended.removed', { computer: 'Studio laptop' }))).toBeTruthy()
  fireEvent.click(screen.getByRole('button', { name: t('desk.hideTerminal') }))
  expect(screen.queryByRole('button')).toBeNull()
})

test('signing out while a terminal is open closes the page’s side and offers nothing more', async () => {
  desk()
  const ws = await launch()
  act(() => endSession())
  expect(ws.readyState).toBe(3)
  expect(screen.queryByRole('button')).toBeNull()
})

test('a screen whose login was replaced shows and sends nothing more, even before it closes', async () => {
  rememberLogin(3, 's1')
  desk()
  const ws = await launch()
  rememberLogin(3, 's2')
  const sent = ws.sent.length
  ws.emit({ type: 'output', start: 0, data: btoa('late') })
  act(() => view.data('late'))
  expect(view.written).toHaveLength(0)
  expect(ws.sent).toHaveLength(sent)
})
