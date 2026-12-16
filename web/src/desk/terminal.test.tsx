// @vitest-environment jsdom

import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'
import { t } from '../i18n'
import { beginSession, endSession } from '../session'
import { fakeFetch } from '../test/fakes'
import { DeskTerminals, useDeskTerminal } from './DeskTerminal'
import { inputPieces } from './TerminalScreen'

const view = vi.hoisted(() => ({
  write: vi.fn(),
  reset: vi.fn(),
  dispose: vi.fn(),
  webgl: vi.fn(),
  fit: vi.fn(),
  key: (_event: KeyboardEvent) => true,
  data: (_data: string) => {},
  resize: () => {},
}))

vi.mock('@xterm/xterm', () => ({
  Terminal: class {
    options = {}
    cols = 90
    rows = 28
    open() {}
    focus() {}
    loadAddon() {}
    attachCustomKeyEventHandler(fn: typeof view.key) {
      view.key = fn
    }
    onData(fn: typeof view.data) {
      view.data = fn
    }
    onResize(fn: typeof view.resize) {
      view.resize = fn
    }
    write = view.write
    reset = view.reset
    dispose = view.dispose
  },
}))
vi.mock('@xterm/addon-fit', () => ({
  FitAddon: class {
    fit = view.fit
  },
}))
vi.mock('@xterm/addon-webgl', () => ({
  WebglAddon: class {
    onContextLoss = view.webgl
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
    this.onclose()
  }
}
function Controls() {
  const { button, panel } = useDeskTerminal()
  return (
    <>
      {button}
      {panel}
    </>
  )
}

let ids: string[] = []
function desk(enabled = true) {
  fakeFetch({ 'GET /api/workspaces/4/terminals': () => ({ body: { enabled, ids } }) })
  render(
    <DeskTerminals workspace={4}>
      <Controls />
    </DeskTerminals>,
  )
}
beforeEach(() => {
  beginSession(3)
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
  vi.clearAllMocks()
  sockets.length = 0
  ids = []
})

async function launch() {
  desk()
  fireEvent.click(await screen.findByRole('button', { name: t('desk.newTerminal') }))
  await waitFor(() => expect(sockets).toHaveLength(1))
  const ws = sockets[0]
  ws.onopen()
  ids = ['abc123-456']
  ws.emit({ type: 'ready', id: ids[0] })
  return ws
}

test('disabled workspaces offer no terminal and never open a socket', async () => {
  await act(async () => desk(false))
  expect(screen.queryByRole('button')).toBeNull()
  expect(sockets).toHaveLength(0)
})

test('the desk sends resizes and control input, lets the browser paste and resumes at a byte offset', async () => {
  const ws = await launch()
  expect(ws.url.host).toBe(window.location.host)
  expect(ws.url.pathname).toBe('/api/workspaces/4/terminals/live')
  expect(ws.sent[0]).toEqual({ op: 'open', id: '', after: 0, cols: 90, rows: 28 })
  expect(view.webgl).toHaveBeenCalled()
  expect(view.fit).toHaveBeenCalled()
  view.resize()
  expect(ws.sent.at(-1)).toEqual({ op: 'resize', cols: 90, rows: 28 })
  expect(view.key(new KeyboardEvent('keydown', { ctrlKey: true, key: 'v' }))).toBe(false)
  expect(view.key(new KeyboardEvent('keydown', { ctrlKey: true, key: 'c' }))).toBe(true)
  view.data('\x03')
  expect(ws.sent.at(-1)).toEqual({ op: 'input', data: '\x03' })
  ws.emit({ type: 'output', data: btoa('\xc3\xa9') })
  expect(view.write.mock.calls[0][0]).toEqual(new Uint8Array([195, 169]))
  act(() => ws.close())
  fireEvent.click(screen.getByRole('button', { name: t('desk.reconnectTerminal') }))
  const next = sockets[1]
  next.onopen()
  expect(next.sent[0]).toMatchObject({ op: 'attach', id: ids[0], after: 2 })
  next.emit({ type: 'ready', id: ids[0] })
  next.emit({ type: 'output', start: 100, data: btoa('ok') })
  expect(view.reset).toHaveBeenCalled()
  expect(screen.getByText(t('desk.terminalGap'))).toBeTruthy()
  act(() => endSession())
  expect(next.readyState).toBe(3)
  expect(view.dispose).toHaveBeenCalled()
})

test('detaching leaves the shell available and ending it requires confirmation', async () => {
  const ws = await launch()
  fireEvent.click(screen.getByRole('button', { name: t('desk.detachTerminal') }))
  expect(ws.readyState).toBe(3)
  expect(ws.sent).not.toContainEqual({ op: 'close' })
  fireEvent.click(await screen.findByRole('button', { name: t('desk.terminal') }))
  fireEvent.click(await screen.findByText(t('desk.resumeTerminal', { id: 'abc123' })))
  await waitFor(() => expect(sockets.length).toBe(2))
  const next = sockets[1]
  next.onopen()
  expect(next.sent[0]).toMatchObject({ op: 'attach', id: ids[0], after: 0 })
  next.emit({ type: 'ready', id: ids[0] })
  fireEvent.click(screen.getByRole('button', { name: t('desk.endTerminal') }))
  expect(next.sent).not.toContainEqual({ op: 'close' })
  fireEvent.click(within(screen.getByRole('alertdialog')).getByRole('button', { name: t('desk.endTerminal') }))
  await waitFor(() => expect(next.sent.at(-1)).toEqual({ op: 'close' }))
})

test('large pastes fit the wire limit without splitting a character', () => {
  const data = `${'x'.repeat(8191)}🙂${'\x00'.repeat(17200)}`
  const parts = inputPieces(data)
  expect(parts.join('')).toBe(data)
  for (const part of parts) {
    const bytes = new TextEncoder().encode(part)
    expect(new TextDecoder().decode(bytes)).toBe(part)
    expect(bytes.length).toBeLessThanOrEqual(32768)
    expect(JSON.stringify({ op: 'input', data: part }).length).toBeLessThan(65536)
  }
})
