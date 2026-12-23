// @vitest-environment jsdom

import { act, cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'
import type { LocalTerminalList } from '../api.gen'
import { t } from '../i18n'
import { beginSession } from '../session'
import { fakeFetch } from '../test/fakes'
import { DeskTerminals, useDeskTerminal } from './DeskTerminal'

vi.mock('@xterm/xterm', () => ({
  Terminal: class {
    options = {}
    cols = 90
    rows = 28
    open() {}
    focus() {}
    loadAddon() {}
    attachCustomKeyEventHandler() {}
    onData() {}
    onResize() {}
    write() {}
    reset() {}
    dispose() {}
  },
}))
vi.mock('@xterm/addon-fit', () => ({
  FitAddon: class {
    fit() {}
  },
}))
vi.mock('@xterm/addon-webgl', () => ({
  WebglAddon: class {
    onContextLoss() {}
  },
}))

const sockets: Socket[] = []
class Socket {
  static OPEN = 1
  readyState = 1
  sent: unknown[] = []
  onopen = () => {}
  onmessage = (_e: { data: string }) => {}
  onclose = () => {}
  constructor(readonly url: URL) {
    sockets.push(this)
  }
  send(data: string) {
    this.sent.push(JSON.parse(data))
  }
  emit(event: object) {
    act(() => this.onmessage({ data: JSON.stringify(event) }))
  }
  close() {
    this.readyState = 3
  }
}

const HOME = { id: 'home', path: '/home/ana' }
const CODE = { id: '5f1c', path: '/srv/code' }
let list: LocalTerminalList
let answer: { status?: number; body: object }
let posted: unknown[]

function Controls() {
  const { button, panel } = useDeskTerminal()
  return (
    <>
      {button}
      {panel}
    </>
  )
}

function desk(container = false) {
  const net = fakeFetch({
    'GET /api/workspaces/4/terminals': () => ({ body: { enabled: container, ids: [] } }),
    'GET /api/me/local-terminals': () => ({ body: list }),
    'POST /api/me/local-terminals': ({ body }: { body?: unknown }) => {
      posted.push(body)
      return answer
    },
  })
  render(
    <DeskTerminals workspace={4}>
      <Controls />
    </DeskTerminals>,
  )
  return net
}

beforeEach(() => {
  beginSession(3)
  posted = []
  list = { enabled: true, password_needed: true, folders: [HOME, CODE], terminals: [] }
  answer = { status: 201, body: { id: 'abc123def' } }
  vi.stubGlobal('WebSocket', Socket)
  vi.stubGlobal(
    'ResizeObserver',
    class {
      observe() {}
      disconnect() {}
    },
  )
  vi.stubGlobal('matchMedia', () => ({ addEventListener: vi.fn(), removeEventListener: vi.fn() }))
})
afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
  sockets.length = 0
})

const ask = async () => fireEvent.click(await screen.findByRole('button', { name: t('desk.localTerminal.new') }))
const start = () => screen.getByRole<HTMLButtonElement>('button', { name: t('desk.localTerminal.start') })

test('the dialog says what the shell reaches, asks the password and sends only a folder of the list', async () => {
  desk()
  await ask()
  expect(screen.getByText(t('desk.localTerminal.reach'))).toBeTruthy()
  expect(start().disabled).toBe(true)
  fireEvent.change(screen.getByLabelText(t('desk.localTerminal.folder')), { target: { value: CODE.id } })
  fireEvent.change(screen.getByLabelText(new RegExp(t('settings.computers.password'))), { target: { value: 'secret' } })
  fireEvent.click(start())
  await waitFor(() => expect(sockets).toHaveLength(1))
  expect(posted).toEqual([{ folder: CODE.id, cols: 80, rows: 24, password: 'secret' }])
  const ws = sockets[0]
  expect(ws.url.pathname).toBe('/api/me/local-terminals/abc123def/live')
  ws.onopen()
  expect(ws.sent[0]).toEqual({ op: 'attach', after: 0, cols: 90, rows: 28 })
  ws.emit({ type: 'ready', id: 'abc123def' })
  expect(screen.getByText(t('desk.localTerminal.about', { path: CODE.path }))).toBeTruthy()
  expect(screen.queryByText(t('desk.terminalTemporary'))).toBeNull()
  fireEvent.click(screen.getByRole('button', { name: t('desk.endTerminal') }))
  expect(screen.getByText(t('desk.localTerminal.endWarning'))).toBeTruthy()
})

test('later terminals of the sign-in ask for no password', async () => {
  list.password_needed = false
  desk()
  await ask()
  expect(screen.queryByLabelText(new RegExp(t('settings.computers.password')))).toBeNull()
  fireEvent.click(start())
  await waitFor(() => expect(posted).toEqual([{ folder: 'home', cols: 80, rows: 24 }]))
})

test('a refusal is shown in the dialog and opens no screen', async () => {
  answer = { status: 409, body: { error: 'gone', code: 'local_terminal_folder' } }
  list.password_needed = false
  desk()
  await ask()
  fireEvent.click(start())
  expect(await screen.findByText(t('errors.local_terminal_folder'))).toBeTruthy()
  expect(sockets).toHaveLength(0)
})

test('a running terminal is resumed with the folder it started in, and its ending says why', async () => {
  list.terminals = [{ id: 'abc123def', folder: CODE.id, opened: '2026-12-22T21:04:05Z' }]
  desk()
  fireEvent.click(await screen.findByRole('button', { name: t('desk.terminal') }))
  fireEvent.click(await screen.findByText(t('desk.resumeTerminal', { id: 'abc123' })))
  await waitFor(() => expect(sockets).toHaveLength(1))
  sockets[0].onopen()
  sockets[0].emit({ type: 'ready', id: 'abc123def' })
  expect(screen.getByText(t('desk.localTerminal.about', { path: CODE.path }))).toBeTruthy()
  list = { enabled: false, password_needed: false, folders: [], terminals: [] }
  sockets[0].emit({ type: 'ended', reason: 'another_account' })
  await waitFor(() => expect(screen.queryByRole('button', { name: t('desk.detachTerminal') })).toBeNull())
  expect(screen.getByText(t('desk.localTerminal.ended.another_account'))).toBeTruthy()
})

test('with local terminals off, or the container terminal on, nothing of it is offered', async () => {
  list = { enabled: false, password_needed: false, folders: [], terminals: [] }
  await act(async () => {
    desk()
  })
  expect(screen.queryByRole('button')).toBeNull()
  cleanup()
  list = { enabled: true, password_needed: true, folders: [HOME], terminals: [] }
  desk(true)
  expect(await screen.findByRole('button', { name: t('desk.newTerminal') })).toBeTruthy()
  expect(screen.queryByRole('button', { name: t('desk.localTerminal.new') })).toBeNull()
})
