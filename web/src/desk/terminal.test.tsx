// @vitest-environment jsdom

import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'
import { t } from '../i18n'
import { beginSession, endSession } from '../session'
import { fakeFetch } from '../test/fakes'
import { fakeTerminalPage, sockets, view } from '../test/terminal'
import { DeskTerminals, useDeskTerminal } from './DeskTerminal'
import { inputPieces } from './TerminalScreen'

vi.mock('@xterm/xterm', async () => ({ Terminal: (await import('../test/terminal')).FakeTerminal }))
vi.mock('@xterm/addon-fit', async () => ({ FitAddon: (await import('../test/terminal')).FakeFit }))
vi.mock('@xterm/addon-webgl', async () => ({ WebglAddon: (await import('../test/terminal')).FakeWebgl }))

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
    <DeskTerminals workspace={4} user={3} computers={false}>
      <Controls />
    </DeskTerminals>,
  )
}
beforeEach(() => {
  beginSession(3)
  fakeTerminalPage()
})
afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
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
  expect(view.addons).toEqual(['FakeFit', 'FakeWebgl'])
  expect(view.fits).toBeGreaterThan(0)
  view.resize()
  expect(ws.sent.at(-1)).toEqual({ op: 'resize', cols: 90, rows: 28 })
  expect(view.key(new KeyboardEvent('keydown', { ctrlKey: true, key: 'v' }))).toBe(false)
  expect(view.key(new KeyboardEvent('keydown', { ctrlKey: true, key: 'c' }))).toBe(true)
  view.data('\x03')
  expect(ws.sent.at(-1)).toEqual({ op: 'input', data: '\x03' })
  ws.emit({ type: 'output', data: btoa('\xc3\xa9') })
  expect(view.written[0]).toEqual(new Uint8Array([195, 169]))
  act(() => ws.close())
  fireEvent.click(screen.getByRole('button', { name: t('desk.reconnectTerminal') }))
  const next = sockets[1]
  expect(document.querySelector('.desk-terminal .ui-spinner')).toBeTruthy()
  next.onopen()
  expect(next.sent[0]).toMatchObject({ op: 'attach', id: ids[0], after: 2 })
  next.emit({ type: 'ready', id: ids[0] })
  expect(document.querySelector('.desk-terminal .ui-spinner')).toBeNull()
  next.emit({ type: 'output', start: 100, data: btoa('ok') })
  expect(view.resets).toBe(1)
  expect(screen.getByText(t('desk.terminalGap'))).toBeTruthy()
  act(() => endSession())
  expect(next.readyState).toBe(3)
  expect(view.disposed).toBe(1)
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

test('a link in the output opens nothing', async () => {
  const opened = vi.spyOn(window, 'open').mockReturnValue(null)
  const asked = vi.fn()
  vi.stubGlobal('confirm', asked)
  await launch()
  view.options.linkHandler?.activate(new MouseEvent('click'), 'https://example.com/')
  expect(view.options.linkHandler).toBeTruthy()
  expect(opened).not.toHaveBeenCalled()
  expect(asked).not.toHaveBeenCalled()
  opened.mockRestore()
})

test('the keyboard can leave the terminal, and the way out is said on the screen and to a screen reader', async () => {
  const ws = await launch()
  const before = ws.sent.length
  expect(document.activeElement).toBe(view.textarea)
  expect(view.key(new KeyboardEvent('keydown', { key: 'Enter' }))).toBe(true)
  expect(document.activeElement).toBe(view.textarea)
  act(() => {
    expect(view.key(new KeyboardEvent('keydown', { ctrlKey: true, shiftKey: true, key: 'Enter' }))).toBe(false)
  })
  expect(document.activeElement).toBe(screen.getByRole('button', { name: t('desk.hideTerminal') }))
  expect(ws.sent).toHaveLength(before)
  const described = view.textarea.getAttribute('aria-describedby') ?? ''
  expect(document.getElementById(described)?.textContent).toContain(t('desk.leaveTerminal'))
})

test('the key row types the keys a phone keyboard lacks and leaves the focus in the terminal', async () => {
  const ws = await launch()
  const row = screen.getByRole('group', { name: t('desk.terminalKeys') })
  const press = (name: string) => {
    const button = within(row).getByRole('button', { name })
    expect(fireEvent.pointerDown(button)).toBe(false)
    fireEvent.click(button)
    return (ws.sent.at(-1) as { data: string }).data
  }
  expect(press('Esc')).toBe('\x1b')
  expect(press('Tab')).toBe('\t')
  expect(press('Ctrl+C')).toBe('\x03')
  expect(press(t('desk.keyUp'))).toBe('\x1b[A')
  expect(press(t('desk.keyLeft'))).toBe('\x1b[D')
  expect(press(t('desk.keyRight'))).toBe('\x1b[C')
  view.appCursor = true
  expect(press(t('desk.keyDown'))).toBe('\x1bOB')
  expect(document.activeElement).toBe(view.textarea)
})

test('reading aloud is a choice the browser remembers', async () => {
  localStorage.clear()
  await launch()
  expect(view.options.screenReaderMode).toBe(false)
  const toggle = screen.getByRole('button', { name: t('desk.terminalScreenReader') })
  expect(toggle.getAttribute('aria-pressed')).toBe('false')
  fireEvent.click(toggle)
  expect(toggle.getAttribute('aria-pressed')).toBe('true')
  expect(view.options.screenReaderMode).toBe(true)
  cleanup()
  sockets.length = 0
  ids = []
  await launch()
  expect(view.options.screenReaderMode).toBe(true)
  localStorage.clear()
})
