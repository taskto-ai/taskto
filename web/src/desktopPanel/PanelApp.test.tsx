// @vitest-environment jsdom

import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'
import { setPreferences } from '../i18n'
import { fakeBridge, overview } from '../test/desktopPanelBridge'
import type { Bridge, Overview } from './bridge'
import { PanelApp } from './PanelApp'

vi.mock('../i18n/source', () => import('./catalog'))

beforeEach(() => setPreferences({ user: 'en' }))
afterEach(async () => {
  cleanup()
  vi.useRealTimers()
  await act(() => setPreferences({ user: null }))
})

const show = (change: Partial<Bridge> = {}) => render(<PanelApp bridge={fakeBridge(change)} />)
const seeing = (view: Partial<Overview>, change: Partial<Bridge> = {}) =>
  show({ overview: async () => overview(view), ...change })
const button = (name: string | RegExp) => screen.findByRole('button', { name })
const openTab = async (name: string) => fireEvent.click(await screen.findByRole('tab', { name }))
const type = (label: string | RegExp, value: string) =>
  fireEvent.change(screen.getByLabelText(label), { target: { value } })

test('loading says so, and a failure to reach the app offers another try', async () => {
  let answer: (view: Overview) => void = () => {}
  const ask = vi
    .fn<Bridge['overview']>()
    .mockRejectedValueOnce(new Error('the app is busy'))
    .mockImplementation(() => new Promise((resolve) => (answer = resolve)))
  show({ overview: ask })
  expect(screen.getByText('Loading')).toBeTruthy()
  expect((await screen.findByRole('alert')).textContent).toContain('the app is busy')
  fireEvent.click(await button('Try again'))
  await act(async () => answer(overview()))
  expect(await screen.findByText('Connected')).toBeTruthy()
  expect(screen.queryByRole('alert')).toBeNull()
})

test('an app that stops answering is said, and what was read stays', async () => {
  vi.useFakeTimers({ shouldAdvanceTime: true })
  const ask = vi.fn<Bridge['overview']>().mockResolvedValueOnce(overview()).mockRejectedValue(new Error('gone'))
  show({ overview: ask })
  expect(await screen.findByText('Connected')).toBeTruthy()
  await act(() => vi.advanceTimersByTimeAsync(1600))
  expect(screen.getByRole('alert').textContent).toContain('can’t reach the app')
  expect(screen.getByText('Paired with https://taskto.example.com')).toBeTruthy()
})

test.each([
  [{ client: 'stopped', activity: null }, 'Stopped'],
  [{ client: 'stopped', paired: false, activity: null }, 'Not paired'],
  [{ client: 'failed', activity: null, problem: 'sudo works without a password' }, 'Failed'],
  [{ tunnel: 'retrying' }, 'Offline, trying again'],
  [{ tunnel: '' }, 'Starting'],
  [{ tunnel: 'something_new' }, 'Unknown state'],
  [{ activity: { paused: true, running: [] } }, 'Paused'],
] as [Partial<Overview>, string][])('%o is shown as %s', async (view, word) => {
  seeing(view)
  await waitFor(() => expect(screen.getAllByRole('status').map((status) => status.textContent)).toContain(word))
  if (view.problem) expect(screen.getByRole('alert').textContent).toContain(view.problem)
})

test('pairing gives the server and the code, then shows the phrase with the focus on it', async () => {
  const pair = vi.fn(async () => 'amber river stone')
  seeing({ paired: false, client: 'stopped', activity: null, server: '' }, { pair })
  await button('Pair')
  type('Server address', ' https://taskto.example.com ')
  type('Pairing code', 'ABCD-EFGH')
  fireEvent.click(await button('Pair'))
  const phrase = await screen.findByText('amber river stone')
  expect(pair).toHaveBeenCalledWith('https://taskto.example.com', 'ABCD-EFGH')
  expect(document.activeElement?.contains(phrase)).toBe(true)
})

test('a code word is translated, and the node’s own text is shown as it is', async () => {
  const pair = vi
    .fn<Bridge['pair']>()
    .mockRejectedValueOnce(new Error('link_invalid'))
    .mockRejectedValueOnce(new Error('the server refused the code'))
    .mockRejectedValueOnce(new Error('some_new_word'))
  seeing({ paired: false, client: 'stopped', activity: null }, { pair })
  for (const text of ['This code or link isn’t valid', 'the server refused the code', 'Something went wrong']) {
    fireEvent.submit((await button('Pair')).closest('form') as HTMLFormElement)
    await waitFor(() => expect(screen.getByRole('alert').textContent).toContain(text))
  }
})

test('a computer that was paired but has no phrase to show keeps saying so', async () => {
  let paired = false
  const pair = vi.fn(async () => {
    paired = true
    throw new Error('phrase_missing')
  })
  show({ overview: async () => overview({ paired, client: 'stopped', activity: null }), pair })
  fireEvent.submit((await button('Pair')).closest('form') as HTMLFormElement)
  await button('Start')
  expect(screen.getByRole('alert').textContent).toContain('its phrase can’t be shown')
})

test('with no tray, Quit is explained, and the app alone asks about running work', async () => {
  const quit = vi.fn(async () => {})
  show({ hasTray: async () => false, quit })
  fireEvent.click(await button('Quit'))
  await waitFor(() => expect(quit).toHaveBeenCalledOnce())
  expect(screen.getByText(/closing this window quits the app/)).toBeTruthy()
  expect(screen.queryByRole('dialog')).toBeNull()
})

test('with a tray, closing the window is not said to quit', async () => {
  show()
  await button('Quit')
  expect(screen.queryByText(/closing this window quits the app/)).toBeNull()
})

test('the address can be saved without pairing', async () => {
  const setServer = vi.fn(async () => {})
  seeing({ paired: false, client: 'stopped', activity: null, server: '' }, { setServer })
  const save = await button('Only save the address')
  expect(save).toHaveProperty('disabled', true)
  type('Server address', 'https://taskto.example.com')
  fireEvent.click(save)
  expect(await screen.findByText(/You can open taskto.ai here/)).toBeTruthy()
  expect(setServer).toHaveBeenCalledWith('https://taskto.example.com')
})

test('an offered link does nothing until it is answered, and the answer names the offer shown', async () => {
  const acceptPairing = vi.fn(async () => 'amber river stone')
  const dismissPairing = vi.fn(async () => {})
  const offered = {
    paired: false,
    client: 'stopped',
    activity: null,
    pending: 'https://other.example',
    offer: 7,
  } as const
  seeing(offered, { acceptPairing, dismissPairing })
  expect(await screen.findByText('https://other.example')).toBeTruthy()
  expect(acceptPairing).not.toHaveBeenCalled()
  expect(screen.queryByRole('button', { name: 'Pair' })).toBeNull()
  fireEvent.click(await button('Not now'))
  await waitFor(() => expect(dismissPairing).toHaveBeenCalledWith(7))
  fireEvent.click(await button('Connect'))
  await waitFor(() => expect(acceptPairing).toHaveBeenCalledWith(7))
})

test('a paired computer that gets a link says so and can only dismiss it', async () => {
  seeing({ pending: 'https://other.example', offer: 1 })
  expect(await screen.findByText('This computer is already paired')).toBeTruthy()
  expect(screen.queryByRole('button', { name: 'Connect' })).toBeNull()
  expect(screen.getByRole('button', { name: 'Not now' })).toBeTruthy()
})

const working = { paused: false, running: [{ kind: 'turn', name: 'claude', since: 1_760_000_000_000 }] }

test('running work is listed, and Pause and Resume ask for the other state', async () => {
  const setPaused = vi.fn(async () => {})
  const first = seeing({ activity: working }, { setPaused })
  const list = await screen.findByRole('list', { name: 'Running now' })
  expect(within(list).getByText('Agent at work')).toBeTruthy()
  expect(within(list).getByText('Claude Code')).toBeTruthy()
  fireEvent.click(await button('Pause'))
  await waitFor(() => expect(setPaused).toHaveBeenCalledWith(true))
  first.unmount()
  seeing({ activity: { ...working, paused: true } }, { setPaused })
  fireEvent.click(await button('Resume'))
  await waitFor(() => expect(setPaused).toHaveBeenLastCalledWith(false))
})

test('stopping while work runs asks first, and at rest it does not', async () => {
  const stop = vi.fn(async () => {})
  const first = seeing({ activity: working }, { stop })
  fireEvent.click(await button('Stop'))
  const dialog = await screen.findByRole('alertdialog')
  expect(dialog.textContent).toContain('1 thing is running')
  fireEvent.click(within(dialog).getByRole('button', { name: 'Cancel' }))
  await act(async () => {})
  expect(stop).not.toHaveBeenCalled()
  first.unmount()
  seeing({}, { stop })
  fireEvent.click(await button('Stop'))
  await waitFor(() => expect(stop).toHaveBeenCalledOnce())
})

test('a background service is moved only after consent, and hides what it holds', async () => {
  let state: 'user' | 'none' = 'user'
  const moveFromService = vi.fn(async () => {
    state = 'none'
  })
  seeing({ client: 'stopped', activity: null }, { service: async () => state, moveFromService })
  fireEvent.click(await button('Move to this app'))
  expect(screen.queryByRole('button', { name: 'Start' })).toBeNull()
  fireEvent.click(within(await screen.findByRole('alertdialog')).getByRole('button', { name: 'Cancel' }))
  await waitFor(() => expect(screen.queryByRole('alertdialog')).toBeNull())
  expect(moveFromService).not.toHaveBeenCalled()
  fireEvent.click(await button('Move to this app'))
  const dialog = await screen.findByRole('alertdialog')
  fireEvent.click(within(dialog).getByRole('button', { name: 'Move to this app' }))
  expect(await screen.findByText('Moved to this app. The pairing, folders and sign-ins were kept.')).toBeTruthy()
  expect(await button('Start')).toBeTruthy()
})

test('a move refused because an agent works says so, and can be tried again', async () => {
  const moveFromService = vi.fn(async () => {
    throw new Error('work_running')
  })
  seeing({ client: 'stopped', activity: null }, { service: async () => 'user', moveFromService })
  fireEvent.click(await button('Move to this app'))
  const dialog = await screen.findByRole('alertdialog')
  expect(dialog.textContent).toContain('If an agent is working now, nothing is moved')
  fireEvent.click(within(dialog).getByRole('button', { name: 'Move to this app' }))
  expect(await screen.findByText(/An agent is working on this computer, so nothing was moved/)).toBeTruthy()
  expect(await button('Move to this app')).toHaveProperty('disabled', false)
})

test('a protected install is read only', async () => {
  seeing(
    { client: 'stopped', activity: null },
    {
      service: async () => 'protected',
      folders: async () => [{ id: '1', label: 'Reports', path: '/r', write: false }],
      settings: async () => [
        { key: 'browser.allow_lan', value: 'false' },
        { key: 'cli.workdir', value: '/w' },
      ],
    },
  )
  expect(await screen.findByText('This computer has the protected install')).toBeTruthy()
  await openTab('Access')
  expect(await screen.findByText('Reports')).toBeTruthy()
  for (const control of await screen.findAllByRole('switch')) expect(control).toHaveProperty('disabled', true)
  expect(screen.getByLabelText('Working folder')).toHaveProperty('readOnly', true)
  const names = screen.getAllByRole('button').map((control) => control.textContent)
  expect(names).toEqual(['Open taskto.ai', 'Check again', 'Quit'])
})

test('folders: empty, shared read only unless asked, and removed after a question', async () => {
  let list: Awaited<ReturnType<Bridge['folders']>> = []
  const addFolder = vi.fn(async (path: string, write: boolean) => {
    list = [{ id: 'f1', label: 'Reports', path, write }]
  })
  const removeFolder = vi.fn(async () => {
    list = []
  })
  show({ folders: async () => list, addFolder, removeFolder })
  await openTab('Access')
  expect(await screen.findByText('No shared folders')).toBeTruthy()
  type('Folder to share', '/home/ana/reports')
  fireEvent.click(await button('Share folder'))
  expect(await screen.findByText('Read only')).toBeTruthy()
  expect(addFolder).toHaveBeenCalledWith('/home/ana/reports', false)
  fireEvent.click(await button('Stop sharing Reports'))
  const dialog = await screen.findByRole('alertdialog')
  expect(removeFolder).not.toHaveBeenCalled()
  fireEvent.click(within(dialog).getByRole('button', { name: 'Stop sharing' }))
  await waitFor(() => expect(document.activeElement?.textContent).toBe('Shared folders'))
  expect(removeFolder).toHaveBeenCalledWith('f1')
})

test('one part that fails says so and leaves the others', async () => {
  show({
    folders: async () => {
      throw new Error('folder list failed')
    },
    signIns: async () => [
      { cli: 'claude', installed: true, state: 'signed_in' },
      { cli: 'codex', installed: false, state: 'unknown' },
    ],
  })
  await openTab('Access')
  expect((await screen.findByRole('alert')).textContent).toContain('folder list failed')
  const agents = await screen.findByRole('list', { name: 'Coding agents' })
  expect(within(agents).getByText('Signed in')).toBeTruthy()
  expect(within(agents).getByText('Not installed')).toBeTruthy()
})

test('the terminal switch goes back when the change is refused', async () => {
  const setTerminal = vi.fn(async () => {
    throw new Error('node.json can’t be written')
  })
  show({ setTerminal })
  await openTab('Access')
  const control = await screen.findByRole('switch', { name: /open a terminal/ })
  fireEvent.click(control)
  expect((await screen.findByRole('alert')).textContent).toContain('node.json')
  expect(setTerminal).toHaveBeenCalledWith(true)
  await waitFor(() => expect(control).toHaveProperty('checked', false))
})

test('settings are saved as the node takes them, and ask for a restart while it runs', async () => {
  const values = new Map([
    ['browser.allow_lan', ''],
    ['cli.keep_awake', ''],
    ['files.max_upload', String(2 * 1024 * 1024)],
    ['updates', 'auto'],
    ['some.new_key', 'x'],
  ])
  const setSetting = vi.fn(async (key: string, value: string) => void values.set(key, value))
  const stop = vi.fn(async () => {})
  const start = vi.fn(async () => {})
  show({ settings: async () => [...values].map(([key, value]) => ({ key, value })), setSetting, stop, start })
  await openTab('Access')
  expect(await screen.findByRole('switch', { name: /Keep this computer awake/ })).toHaveProperty('checked', true)
  expect(screen.getByLabelText('Largest file, in MB')).toHaveProperty('value', '2')
  expect(screen.getByText('some.new_key')).toBeTruthy()
  expect(screen.queryByText('updates')).toBeNull()

  fireEvent.click(screen.getByRole('switch', { name: /private network/ }))
  await waitFor(() => expect(setSetting).toHaveBeenCalledWith('browser.allow_lan', 'true'))
  type('Largest file, in MB', 'many')
  fireEvent.click(await button('Save Largest file, in MB'))
  expect(await screen.findByText('Write a number above 0.')).toBeTruthy()
  type('Largest file, in MB', '5')
  fireEvent.click(await button('Save Largest file, in MB'))
  await waitFor(() => expect(setSetting).toHaveBeenLastCalledWith('files.max_upload', String(5 * 1024 * 1024)))
  type('Largest file, in MB', '')
  fireEvent.click(await button('Save Largest file, in MB'))
  await waitFor(() => expect(setSetting).toHaveBeenLastCalledWith('files.max_upload', ''))

  fireEvent.click(await button('Restart'))
  await waitFor(() => expect(start).toHaveBeenCalledOnce())
  expect(stop).toHaveBeenCalledOnce()
  await waitFor(() => expect(screen.queryByRole('button', { name: 'Restart' })).toBeNull())
})

test('checks put what needs attention first, each with how to fix it', async () => {
  show({
    checks: async () => ({
      ok: false,
      checks: [
        { id: 'platform', status: 'ok', what: 'the system', note: '', fix: 'never shown' },
        { id: 'privileges', status: 'failed', what: 'no administrator rights', note: 'sudo', fix: 'remove the rule' },
      ],
    }),
  })
  await openTab('Checks and log')
  fireEvent.click(await button('Run checks'))
  const rows = within(await screen.findByRole('list', { name: 'Checks' })).getAllByRole('listitem')
  expect(rows[0].textContent).toContain('remove the rule')
  expect(rows[1].textContent).not.toContain('never shown')
  expect(screen.getByRole('alert').textContent).toBe('1 check needs attention.')
  expect(screen.getByLabelText('The connection’s latest lines')).toHaveProperty('value', 'connected')
})

test('the tabs move with the arrow keys, and a part is read only when it is opened', async () => {
  const folders = vi.fn(async () => [])
  show({ folders })
  const status = await screen.findByRole('tab', { name: 'Status' })
  expect(folders).not.toHaveBeenCalled()
  status.focus()
  fireEvent.keyDown(status, { key: 'ArrowRight' })
  expect(document.activeElement?.textContent).toBe('Access')
  await waitFor(() => expect(folders).toHaveBeenCalledOnce())
  expect(screen.getByRole('tabpanel', { name: 'Access' })).toBeTruthy()
})

test('it speaks Brazilian Portuguese when the system does, shared words included', async () => {
  await act(() => setPreferences({ user: 'pt-BR' }))
  seeing({ activity: working })
  expect(await screen.findByRole('heading', { level: 1, name: 'Este computador' })).toBeTruthy()
  expect(document.title).toBe('Este computador')
  expect(document.documentElement.lang).toBe('pt-BR')
  fireEvent.click(await button('Parar'))
  expect(within(await screen.findByRole('alertdialog')).getByRole('button', { name: 'Cancelar' })).toBeTruthy()
})
