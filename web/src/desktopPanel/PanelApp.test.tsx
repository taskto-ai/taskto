// @vitest-environment jsdom

import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'
import { setPreferences } from '../i18n'
import { fakeBridge, overview } from '../test/desktopPanelBridge'
import type { Bridge, Overview, Service } from './bridge'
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
const installed =
  (state: Service, active = true) =>
  async () => ({ state, active })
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
  [{ refuses: 'passwordless' }, 'Refuses new work'],
  [{ refuses: 'uac', activity: { paused: true, running: [] } }, 'Refuses new work'],
  [{ refuses: 'account', tunnel: 'retrying' }, 'Offline, trying again'],
] as [Partial<Overview>, string][])('%o is shown as %s', async (view, word) => {
  seeing(view)
  await waitFor(() => expect(screen.getAllByRole('status').map((status) => status.textContent)).toContain(word))
  if (view.problem) expect(screen.getByRole('alert').textContent).toContain(view.problem)
})

test('pairing gives the server and the code, then shows the phrase with the focus on it', async () => {
  const pair = vi.fn(async () => 'amber river stone')
  seeing({ paired: false, client: 'stopped', activity: null, server: 'https://old.example' }, { pair })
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

test('each press on the way to the folders shows them, with the focus there', async () => {
  vi.useFakeTimers({ shouldAdvanceTime: true })
  let folders = 0
  show({ overview: async () => overview({ folders }) })
  const status = await screen.findByRole('tab', { name: 'Status' })
  expect(status.getAttribute('aria-selected')).toBe('true')
  for (folders = 1; folders <= 2; folders++) {
    await act(() => vi.advanceTimersByTimeAsync(1600))
    expect(screen.getByRole('tab', { name: 'Access' }).getAttribute('aria-selected')).toBe('true')
    expect(document.activeElement?.textContent).toBe('Shared folders')
    status.focus()
    fireEvent.click(status)
    expect(document.activeElement).toBe(status)
    await act(() => vi.advanceTimersByTimeAsync(1600))
    expect(status.getAttribute('aria-selected')).toBe('true')
  }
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
  seeing({ paired: false, client: 'stopped', activity: null, server: 'https://old.example' }, { setServer })
  const save = await button('Save the address')
  type('Server address', ' ')
  expect(save).toHaveProperty('disabled', true)
  type('Server address', 'https://taskto.example.com')
  fireEvent.click(save)
  expect(await screen.findByText(/You can open taskto.ai here/)).toBeTruthy()
  expect(setServer).toHaveBeenCalledWith('https://taskto.example.com')
})

test('a computer that waits to be accepted says what to do', async () => {
  seeing({ tunnel: 'no_workspaces' })
  expect((await screen.findAllByText('Waiting for you to accept it')).length).toBeGreaterThan(0)
  expect(screen.getByText(/accept this computer and choose a workspace/)).toBeTruthy()
  expect(screen.queryByText('Offline, trying again')).toBeNull()
})

test.each([
  ['en', 'This server doesn’t offer pairing', /can turn it on.*window still works/],
  ['pt-BR', 'Este servidor não oferece pareamento', /pode ativar.*continua funcionando/],
])(
  'a server without pairing says so in %s once its address is entered, and still saves',
  async (language, title, text) => {
    await act(() => setPreferences({ user: language }))
    const pairingOff = vi.fn(async (address: string) => address === 'https://off.example')
    const { container } = seeing(
      { paired: false, client: 'stopped', activity: null, server: 'https://on.example' },
      { pairingOff },
    )
    await waitFor(() => expect(container.querySelector('input[type=url]')).toBeTruthy())
    const address = container.querySelector('input[type=url]') as HTMLInputElement
    expect(pairingOff).not.toHaveBeenCalledWith('https://off.example')
    fireEvent.change(address, { target: { value: 'https://off.example' } })
    fireEvent.blur(address)
    expect(await screen.findByText(title)).toBeTruthy()
    expect(screen.getByText(text)).toBeTruthy()
    fireEvent.change(address, { target: { value: 'https://on.example' } })
    expect(screen.queryByText(title)).toBeNull()
    fireEvent.blur(address)
    await waitFor(() => expect(pairingOff).toHaveBeenLastCalledWith('https://on.example'))
    expect(screen.queryByText(title)).toBeNull()
  },
)

test('pairing with a server that offers none says it once', async () => {
  const pair = vi.fn<Bridge['pair']>().mockRejectedValue(new Error('pairing_off'))
  seeing({ paired: false, client: 'stopped', activity: null }, { pair, pairingOff: async () => true })
  expect(await screen.findByText('This server doesn’t offer pairing')).toBeTruthy()
  fireEvent.submit((await button('Pair')).closest('form') as HTMLFormElement)
  await waitFor(() => expect(screen.getByRole('alert').textContent).toContain('can turn it on'))
  expect(screen.getAllByText(/can turn it on/)).toHaveLength(1)
})

const unpaired = { paired: false, client: 'stopped', activity: null, server: '' } as const

test('with no server, the first page asks for the address only, and opens taskto there', async () => {
  let server = ''
  const openServer = vi
    .fn<Bridge['openServer']>()
    .mockRejectedValueOnce(new Error('server_invalid'))
    .mockImplementationOnce(async (address) => {
      server = address
      throw new Error('window_failed')
    })
    .mockResolvedValue()
  show({ overview: async () => overview({ ...unpaired, server }), openServer })
  expect(await screen.findByRole('heading', { name: 'Where is your taskto.ai?' })).toBeTruthy()
  await waitFor(() => expect(screen.getAllByRole('textbox')).toEqual([document.activeElement]))
  expect(screen.queryByRole('tab')).toBeNull()
  expect(await button('Open taskto.ai')).toHaveProperty('disabled', true)
  type('Server address', ' taskto.example.com ')
  for (const said of ['must start with https', 'couldn’t be opened']) {
    fireEvent.click(await button('Open taskto.ai'))
    await waitFor(() => expect(screen.getByRole('alert').textContent).toMatch(new RegExp(said, 'i')))
    expect(screen.getByLabelText(/Server address/)).toHaveProperty('value', 'taskto.example.com')
  }
  fireEvent.click(await button('Open taskto.ai'))
  expect(await screen.findByRole('heading', { name: 'This computer' })).toBeTruthy()
  expect(openServer.mock.calls).toEqual(Array.from({ length: 3 }, () => ['https://taskto.example.com']))
})

test('from the first page, Quit and This computer stay in reach, and a link is answered', async () => {
  const quit = vi.fn(async () => {})
  const first = seeing(unpaired, { quit, hasTray: async () => false })
  await screen.findByRole('heading', { name: 'Where is your taskto.ai?' })
  fireEvent.click(await button('Quit'))
  await waitFor(() => expect(quit).toHaveBeenCalledOnce())
  expect(screen.getByText(/closing this window quits the app/)).toBeTruthy()
  fireEvent.click(await button('This computer'))
  expect(await screen.findByRole('tab', { name: 'Status' })).toBeTruthy()
  first.unmount()
  seeing({ ...unpaired, pending: 'https://other.example', offer: 1, whose: 'valid' })
  expect(await button('Connect')).toBeTruthy()
})

test('the pairing code is kept aside until it is asked for', async () => {
  seeing({ ...unpaired, server: 'https://taskto.example.com' })
  const aside = (await screen.findByText('Pair with a code')).closest('details')
  expect(aside).toHaveProperty('open', false)
  expect(aside?.contains(screen.getByLabelText(/Pairing code/))).toBe(true)
  expect(aside?.contains(screen.getByLabelText(/Server address/))).toBe(false)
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
    whose: 'valid',
    account: 'ana@other.example',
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

test.each([
  ['en', 'passwordless', 'This computer refuses new work', 'too broad to accept'],
  ['en', 'rules', 'This computer refuses new work', 'Read the list on this page and accept it'],
  ['en', 'uac', 'This computer refuses new work', 'User Account Control is off'],
  ['en', 'account', 'This computer refuses new work', 'has administrator rights, or may have'],
  ['en', 'unchecked', 'This computer refuses new work', 'couldn’t check'],
  ['en', 'something_new', 'This computer refuses new work', 'may be able to act as an administrator'],
  ['pt-BR', 'passwordless', 'Este computador recusa trabalho novo', 'amplas demais para aceitar'],
  ['pt-BR', 'rules', 'Este computador recusa trabalho novo', 'Leia a lista nesta página e aceite-a'],
])('in %s, a refusal for %s says so and why, and is not a pause', async (language, refuses, title, why) => {
  await act(() => setPreferences({ user: language }))
  seeing({ refuses })
  const notice = (await screen.findByText(title)).closest('[role="alert"]')
  expect(notice?.textContent).toContain(why)
  expect(screen.queryByText(/^(Paused|Pausado)/)).toBeNull()
  expect(await button(/^(Pause|Pausar)$/)).toBeTruthy()
})

test.each([
  ['passwordless', false],
  ['unchecked', false],
  ['uac', true],
  ['account', true],
])('a refusal for %s says that running work goes on: %s', async (refuses, goesOn) => {
  seeing({ refuses })
  const notice = (await screen.findByText('This computer refuses new work')).closest('[role="alert"]')
  expect(notice?.textContent?.includes('What runs goes on')).toBe(goesOn)
  expect(notice?.textContent?.includes('may have been stopped')).toBe(!goesOn)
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
  fireEvent.click(await button('Stop'))
  fireEvent.click(within(await screen.findByRole('alertdialog')).getByRole('button', { name: 'Stop' }))
  await waitFor(() => expect(stop).toHaveBeenLastCalledWith(true))
  first.unmount()
  seeing({}, { stop })
  fireEvent.click(await button('Stop'))
  await waitFor(() => expect(stop).toHaveBeenLastCalledWith(false))
})

test('beside a service, closing the window is not said to keep agents away', async () => {
  for (const [state, away] of [
    ['none', true],
    ['user', false],
    ['protected', false],
  ] as const) {
    const shown = seeing(
      { client: 'stopped', activity: null },
      { service: installed(state), hasTray: async () => false },
    )
    await screen.findByText(/closing this window quits the app/)
    await waitFor(() => expect(screen.queryByText(/agents can’t use this computer/) !== null).toBe(away))
    shown.unmount()
  }
})

const doing = (ending: number, jobs: number): Overview['activity'] => ({
  paused: false,
  running: [
    ...Array.from({ length: ending }, () => ({ kind: 'terminal', name: '', since: 0 })),
    ...Array.from({ length: jobs }, () => ({ kind: 'job', name: '', since: 0 })),
  ],
})

test.each([
  ['en', 1, 0, ['1 thing is running. Stopping ends it.']],
  ['en', 0, 1, ['1 background job is running. It keeps running', 'can’t stop it while this computer is offline']],
  ['en', 0, 2, ['2 background jobs are running. They keep running', 'stop them first']],
  ['en', 2, 1, ['2 things are running. Stopping ends them.', '1 background job keeps running']],
  ['pt-BR', 1, 0, ['1 item está em execução. Parar encerra esse trabalho.']],
  ['pt-BR', 0, 1, ['1 tarefa em segundo plano está em execução. Ela continua', 'pare-a antes']],
  ['pt-BR', 0, 2, ['2 tarefas em segundo plano estão em execução. Elas continuam', 'pare-as antes']],
  ['pt-BR', 2, 1, ['2 itens estão em execução. Parar encerra todos.', '1 tarefa em segundo plano continua']],
] as const)(
  'in %s, Stop with %i things that end and %i jobs says what happens to each',
  async (language, ending, jobs, said) => {
    await act(() => setPreferences({ user: language }))
    const stop = vi.fn(async () => {})
    seeing({ activity: doing(ending, jobs) }, { stop })
    fireEvent.click(await button(/^(Stop|Parar)$/))
    const dialog = await screen.findByRole('alertdialog')
    for (const words of said) expect(dialog.textContent).toContain(words)
    if (ending === 0) expect(dialog.textContent).not.toMatch(/Stopping ends|Parar encerra/)
    if (jobs === 0) expect(dialog.textContent).not.toMatch(/background job|segundo plano/)
    expect(stop).not.toHaveBeenCalled()
  },
)

test('a restart asks about the work it ends, and not about jobs, which go on', async () => {
  for (const [ending, asked] of [
    [0, false],
    [1, true],
  ] as const) {
    const start = vi.fn(async () => {})
    const stop = vi.fn(async () => {})
    const shown = seeing(
      { activity: doing(ending, 1) },
      { settings: async () => [{ key: 'cli.keep_awake', value: '' }], start, stop },
    )
    await openTab('Access')
    fireEvent.click(await screen.findByRole('switch', { name: /Keep this computer awake/ }))
    fireEvent.click(await button('Restart'))
    if (asked) {
      const dialog = await screen.findByRole('alertdialog')
      expect(dialog.textContent).toContain('1 thing is running. Stopping ends it.')
      expect(start).not.toHaveBeenCalled()
      fireEvent.click(within(dialog).getByRole('button', { name: 'Restart' }))
    }
    await waitFor(() => expect(start).toHaveBeenCalledOnce())
    expect(stop.mock.calls).toEqual([[asked]])
    shown.unmount()
  }
})

test.each([
  ['service_user', 'user', true, 'taskto.ai already runs here as a background service'],
  ['service_stopped', 'user', false, 'The move to this app isn’t finished'],
  ['service_protected', 'protected', true, 'This computer has the protected install'],
] as const)('%s is said once, by the notice about the service', async (problem, state, active, title) => {
  seeing({ client: 'stopped', activity: null, problem }, { service: installed(state, active) })
  await screen.findByText(title)
  await screen.findByRole('tab', { name: 'Status' })
  await act(async () => {})
  expect(screen.queryAllByText('Something needs attention').length).toBe(0)
  cleanup()
  seeing({ client: 'stopped', activity: null, problem: 'server_not_saved' }, { service: installed(state, active) })
  expect(await screen.findByText('Something needs attention')).toBeTruthy()
})

test.each(['service_user', 'service_stopped', 'service_protected', 'service_unknown'])(
  '%s is still shown when the service can’t be read',
  async (problem) => {
    seeing(
      { client: 'stopped', activity: null, problem },
      { service: () => Promise.reject(new Error('service_unknown')) },
    )
    expect(await screen.findByText('Couldn’t tell if a background service already runs here')).toBeTruthy()
    expect(screen.getByText('Something needs attention')).toBeTruthy()
  },
)

test('a background service is moved only after consent, and hides what it holds', async () => {
  let state: Service = 'user'
  const moveFromService = vi.fn(async () => {
    state = 'none'
  })
  seeing({ client: 'stopped', activity: null }, { service: async () => ({ state, active: true }), moveFromService })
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
  seeing({ client: 'stopped', activity: null }, { service: installed('user'), moveFromService })
  fireEvent.click(await button('Move to this app'))
  const dialog = await screen.findByRole('alertdialog')
  expect(dialog.textContent).toContain('such as an agent or a background job, nothing is moved')
  fireEvent.click(within(dialog).getByRole('button', { name: 'Move to this app' }))
  expect(
    await screen.findByText(
      /Something is running on this computer, such as an agent or a background job, so nothing was moved/,
    ),
  ).toBeTruthy()
  expect(await button('Move to this app')).toHaveProperty('disabled', false)
})

test('a protected install is read only', async () => {
  seeing(
    { client: 'stopped', activity: null },
    {
      service: installed('protected'),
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
  expect(names).toEqual(['Open taskto.ai', 'Check again', 'Check again', 'Quit'])
})

test('folders: empty, shared read only unless asked, and removed after a question', async () => {
  let list: Awaited<ReturnType<Bridge['folders']>> = []
  const addFolder = vi.fn(async (path: string, write: boolean) => {
    list = [{ id: 'f1', label: 'Reports', path, write }]
  })
  const removeFolder = vi.fn(async () => {
    list = []
  })
  const chooseFolder = vi
    .fn(async () => '')
    .mockResolvedValueOnce('')
    .mockResolvedValue('/home/ana/reports')
  show({ folders: async () => list, chooseFolder, addFolder, removeFolder })
  await openTab('Access')
  expect(await screen.findByText('No shared folders')).toBeTruthy()
  expect(screen.queryByRole('button', { name: 'Share folder' })).toBeNull()
  fireEvent.click(await button('Choose a folder…'))
  await waitFor(() => expect(chooseFolder).toHaveBeenCalledOnce())
  expect(screen.queryByRole('button', { name: 'Share folder' })).toBeNull()
  fireEvent.click(await button('Choose a folder…'))
  expect(await screen.findByText('Chosen: /home/ana/reports')).toBeTruthy()
  expect(addFolder).not.toHaveBeenCalled()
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

test('each coding agent is shown by its product name, and an unknown one by its id', async () => {
  const clis = ['claude', 'codex', 'grok', 'opencode', 'antigravity', 'some-new-agent', 'constructor']
  show({ signIns: async () => clis.map((cli) => ({ cli, installed: true, state: 'signed_in' })) })
  await openTab('Access')
  const agents = await screen.findByRole('list', { name: 'Coding agents' })
  const rows = within(agents).getAllByRole('listitem')
  expect(rows.map((row) => row.textContent?.replace('Signed in', ''))).toEqual([
    'Claude Code',
    'Codex',
    'Grok Build',
    'OpenCode',
    'Antigravity',
    'some-new-agent',
    'constructor',
  ])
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
  expect(await screen.findByText('Write a number above 0, with no separator for thousands.')).toBeTruthy()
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
        { id: 'some-new-check', status: 'failed', what: 'a new check', note: 'sudo', fix: 'remove the rule' },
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

const offered = (server: string, offer: number): Partial<Overview> => ({
  paired: false,
  client: 'stopped',
  activity: null,
  pending: server,
  offer,
  whose: 'valid',
  account: 'ana@other.example',
})
const poll = () => act(() => vi.advanceTimersByTimeAsync(1600))

test.each([
  ['https://evil.example', 'not to https://first.example'],
  ['https://first.example', 'to https://first.example too'],
])(
  'an offer that changes to %s while it is shown can’t be accepted by the press that was coming',
  async (next, says) => {
    vi.useFakeTimers({ shouldAdvanceTime: true })
    let view = offered('https://first.example', 1)
    const acceptPairing = vi.fn(async () => 'amber river stone')
    show({ overview: async () => overview(view), acceptPairing })
    const connect = await button('Connect')
    connect.focus()
    view = offered(next, 2)
    await poll()
    expect(screen.getByText('The request changed')).toBeTruthy()
    expect(document.body.textContent).toContain(says)
    const now = screen.getByRole('button', { name: 'Connect' })
    expect(now).not.toBe(connect)
    expect(now).toHaveProperty('disabled', true)
    expect(document.activeElement?.textContent).toContain('The request changed')
    expect(document.activeElement?.tagName).toBe('DIV')
    fireEvent.click(connect)
    fireEvent.click(now)
    expect(acceptPairing).not.toHaveBeenCalled()

    fireEvent.click(screen.getByRole('checkbox', { name: `I opened this link myself and I trust ${next}` }))
    view = offered('https://third.example', 3)
    await poll()
    expect(screen.getByRole('button', { name: 'Connect' })).toHaveProperty('disabled', true)
    expect(screen.getByRole('checkbox')).toHaveProperty('checked', false)
    fireEvent.click(screen.getByRole('checkbox', { name: /trust https:\/\/third.example/ }))
    fireEvent.click(screen.getByRole('button', { name: 'Connect' }))
    expect(acceptPairing).toHaveBeenCalledExactlyOnceWith(3)
    await act(async () => {})
  },
)

test('a link that comes while the person types elsewhere doesn’t take the focus', async () => {
  vi.useFakeTimers({ shouldAdvanceTime: true })
  let view = offered('https://first.example', 1)
  show({ overview: async () => overview(view) })
  await button('Connect')
  const tab = screen.getByRole('tab', { name: 'Status' })
  tab.focus()
  view = offered('https://other.example', 2)
  await poll()
  expect(screen.getByText('The request changed')).toBeTruthy()
  expect(document.activeElement).toBe(tab)
})

test('an accepted offer says it is connecting until the server answers, with no form', async () => {
  vi.useFakeTimers({ shouldAdvanceTime: true })
  let view = offered('https://first.example', 1)
  let refuse: (error: Error) => void = () => {}
  const acceptPairing = vi.fn(() => {
    view = { ...view, pending: '' }
    return new Promise<string>((_, reject) => (refuse = reject))
  })
  show({ overview: async () => overview(view), acceptPairing })
  fireEvent.click(await button('Connect'))
  await poll()
  expect(document.body.textContent).toContain('Connecting to https://first.example…')
  expect(document.querySelector('.desktop-panel-notices .ui-plane')).toBeTruthy()
  expect(screen.queryByRole('button', { name: 'Pair' })).toBeNull()
  expect(screen.queryByRole('button', { name: 'Connect' })).toBeNull()
  view = offered('https://evil.example', 2)
  await poll()
  expect(document.body.textContent).not.toContain('evil.example')
  await act(async () => refuse(new Error('the server refused the code')))
  expect(document.body.textContent).toContain('the server refused the code')
  expect(screen.getByRole('button', { name: 'Connect' })).toHaveProperty('disabled', true)
})

test('until the app knows whether a service runs here, nothing can be paired, started or switched', async () => {
  const parts: Partial<Bridge> = {
    folders: async () => [{ id: '1', label: 'Reports', path: '/r', write: false }],
    terminal: async () => true,
  }
  for (const service of [() => new Promise<never>(() => {}), () => Promise.reject(new Error('service_unknown'))]) {
    const shown = seeing({ paired: false, client: 'stopped', activity: null }, { ...parts, service })
    await screen.findByText(/whether taskto.ai already runs here/)
    expect(screen.queryByRole('button', { name: 'Pair' })).toBeNull()
    await openTab('Access')
    expect(await screen.findByText('Reports')).toBeTruthy()
    expect(screen.queryByRole('button', { name: /^Choose a folder/ })).toBeNull()
    expect(await screen.findByRole('switch', { name: /open a terminal/ })).toHaveProperty('disabled', true)
    shown.unmount()
  }
  seeing({ client: 'stopped', activity: null }, { service: () => Promise.reject(new Error('service_unknown')) })
  await screen.findByText(/once the app knows/)
  expect(screen.queryByRole('button', { name: 'Start' })).toBeNull()
  cleanup()
  seeing(offered('https://a.example', 1), { service: () => Promise.reject(new Error('service_unknown')) })
  await screen.findByText(/You can answer once the app knows/)
  expect(screen.queryByRole('button', { name: 'Connect' })).toBeNull()
})

test('an answer about the service makes the panel read it again', async () => {
  let state: Service = 'none'
  const start = vi.fn(async () => {
    state = 'protected'
    throw new Error('service_protected')
  })
  seeing({ client: 'stopped', activity: null }, { service: async () => ({ state, active: true }), start })
  fireEvent.click(await button('Start'))
  expect(await screen.findByText('This computer has the protected install')).toBeTruthy()
  expect(screen.queryByRole('button', { name: 'Start' })).toBeNull()
})

test('a start that failed over a service, from the tray too, makes the panel read the service again', async () => {
  vi.useFakeTimers({ shouldAdvanceTime: true })
  let view: Partial<Overview> = { client: 'stopped', activity: null }
  let service = { state: 'none' as Service, active: false }
  show({ overview: async () => overview(view), service: async () => service })
  await button('Start')
  service = { state: 'user', active: false }
  view = { ...view, problem: 'service_stopped' }
  await poll()
  expect(await button('Finish the move')).toBeTruthy()
  expect(screen.queryAllByText('Something needs attention').length).toBe(0)
  expect(screen.queryByRole('button', { name: 'Start' })).toBeNull()
})

test('a move that was cut off is shown, and can be finished', async () => {
  let state: Service = 'user'
  const moveFromService = vi.fn(async () => {
    state = 'none'
  })
  seeing({ client: 'stopped', activity: null }, { service: async () => ({ state, active: false }), moveFromService })
  expect(await screen.findByText('The move to this app isn’t finished')).toBeTruthy()
  fireEvent.click(await button('Finish the move'))
  fireEvent.click(within(await screen.findByRole('alertdialog')).getByRole('button', { name: 'Finish the move' }))
  expect(await screen.findByText(/Moved to this app/)).toBeTruthy()
  expect(moveFromService).toHaveBeenCalledOnce()
})

test.each(['service', 'folders', 'terminal', 'settings', 'signIns'] as const)(
  'when %s can’t be read, the other parts are still shown',
  async (broken) => {
    const parts: Partial<Bridge> = {
      service: installed('none'),
      folders: async () => [{ id: '1', label: 'Reports', path: '/r', write: false }],
      terminal: async () => true,
      settings: async () => [{ key: 'cli.workdir', value: '/w' }],
      signIns: async () => [{ cli: 'codex', installed: true, state: 'signed_in' }],
    }
    show({ ...parts, [broken]: () => Promise.reject(new Error('it broke')) })
    await openTab('Access')
    await screen.findByRole('button', { name: 'Try again' })
    const seen = {
      folders: () => screen.queryByText('Reports'),
      terminal: () => screen.queryByRole('switch', { name: /open a terminal/ }),
      settings: () => screen.queryByLabelText('Working folder'),
      signIns: () => screen.queryByText('Signed in'),
    }
    await waitFor(() => {
      for (const [part, found] of Object.entries(seen)) expect(found() !== null, part).toBe(part !== broken)
    })
  },
)

function held() {
  let done = () => {}
  const saved = vi.fn(() => new Promise<void>((resolve) => (done = resolve)))
  return { saved, finish: () => act(async () => done()) }
}

test('what is typed while a save runs is kept', async () => {
  const setting = held()
  const folder = held()
  show({
    settings: async () => [{ key: 'cli.workdir', value: '/old' }],
    setSetting: setting.saved,
    chooseFolder: vi.fn(async () => '/b').mockResolvedValueOnce('/a'),
    addFolder: folder.saved,
  })
  await openTab('Access')
  await screen.findByLabelText('Working folder')
  type('Working folder', '/one')
  fireEvent.click(await button('Save Working folder'))
  type('Working folder', '/one/two')
  await setting.finish()
  expect(screen.getByLabelText('Working folder')).toHaveProperty('value', '/one/two')
  fireEvent.click(await button('Choose a folder…'))
  await screen.findByText('Chosen: /a')
  fireEvent.click(await button('Share folder'))
  fireEvent.click(await button('Choose another folder…'))
  await screen.findByText('Chosen: /b')
  await folder.finish()
  expect(screen.getByText('Chosen: /b')).toBeTruthy()
})

test('a code typed while the one before is tried is kept', async () => {
  let answer: (phrase: string) => void = () => {}
  const pair = () => new Promise<string>((resolve) => (answer = resolve))
  seeing({ paired: false, client: 'stopped', activity: null }, { pair })
  await button('Pair')
  type('Pairing code', 'FIRST')
  fireEvent.submit((await button('Pair')).closest('form') as HTMLFormElement)
  type('Pairing code', 'SECOND')
  await act(async () => answer('amber river stone'))
  expect(screen.getByLabelText(/Pairing code/)).toHaveProperty('value', 'SECOND')
})

test('a switch that was saved stays as saved when it can’t be read again', async () => {
  const again = () => Promise.reject(new Error('it broke'))
  show({
    terminal: vi.fn<Bridge['terminal']>().mockResolvedValueOnce(false).mockImplementation(again),
    settings: vi
      .fn<Bridge['settings']>()
      .mockResolvedValueOnce([{ key: 'browser.allow_lan', value: 'false' }])
      .mockImplementation(again),
  })
  await openTab('Access')
  for (const name of [/open a terminal/, /private network/]) {
    fireEvent.click(await screen.findByRole('switch', { name }))
    await screen.findAllByText('it broke')
    await act(async () => {})
    expect(screen.getByRole('switch', { name })).toHaveProperty('checked', true)
  }
})

test.each([
  ['en', '2.5', '1.5', String(1.5 * 1024 * 1024), '1,024'],
  ['en', '2.5', '1,5', String(1.5 * 1024 * 1024), '1,024'],
  ['pt-BR', '2,5', '1,5', String(1.5 * 1024 * 1024), '1.024'],
  ['pt-BR', '2,5', '1.5', String(1.5 * 1024 * 1024), '1.024'],
])('in %s a size reads %s, takes %s, and refuses thousands', async (user, shown, typed, bytes, thousands) => {
  await act(() => setPreferences({ user }))
  const setSetting = vi.fn(async () => {})
  show({ settings: async () => [{ key: 'files.max_upload', value: String(2.5 * 1024 * 1024) }], setSetting })
  fireEvent.click((await screen.findAllByRole('tab'))[1])
  const field = await screen.findByLabelText(/em MB|in MB/, { selector: 'input' })
  expect(field).toHaveProperty('value', shown)
  const form = field.closest('form') as HTMLFormElement
  fireEvent.change(field, { target: { value: thousands } })
  fireEvent.submit(form)
  expect(setSetting).not.toHaveBeenCalled()
  fireEvent.change(field, { target: { value: typed } })
  fireEvent.submit(form)
  await waitFor(() => expect(setSetting).toHaveBeenCalledWith('files.max_upload', bytes))
})

test('the request to restart goes away when the person stops and starts it', async () => {
  vi.useFakeTimers({ shouldAdvanceTime: true })
  let view: Partial<Overview> = {}
  show({ overview: async () => overview(view), settings: async () => [{ key: 'browser.allow_lan', value: 'false' }] })
  await openTab('Access')
  fireEvent.click(await screen.findByRole('switch', { name: /private network/ }))
  await button('Restart')
  view = { client: 'stopped', activity: null }
  await poll()
  view = {}
  await poll()
  expect(screen.getByText('Connected')).toBeTruthy()
  expect(screen.queryByRole('button', { name: 'Restart' })).toBeNull()
})

test('Quit is there whatever else fails, and the tray is asked about once at a time', async () => {
  vi.useFakeTimers({ shouldAdvanceTime: true })
  const broken = show({
    overview: () => Promise.reject(new Error('gone')),
    hasTray: () => Promise.reject(new Error('gone')),
  })
  expect(await button('Quit')).toBeTruthy()
  broken.unmount()
  let answer: (tray: boolean) => void = () => {}
  const hasTray = vi.fn(() => new Promise<boolean>((resolve) => (answer = resolve)))
  show({ hasTray })
  expect(await button('Quit')).toBeTruthy()
  await poll()
  await poll()
  expect(hasTray).toHaveBeenCalledOnce()
  await act(async () => answer(false))
  expect(screen.getByText(/closing this window quits the app/)).toBeTruthy()
  await poll()
  expect(hasTray).toHaveBeenCalledTimes(2)
})

test('the phrase is shown even when the connection failed right after pairing', async () => {
  vi.useFakeTimers({ shouldAdvanceTime: true })
  let view: Partial<Overview> = { paired: false, client: 'stopped', activity: null }
  const pair = async () => {
    view = { client: 'failed', tunnel: '', activity: null, problem: 'no network' }
    return 'amber river stone'
  }
  show({ overview: async () => overview(view), pair })
  fireEvent.submit((await button('Pair')).closest('form') as HTMLFormElement)
  expect(await screen.findByText('amber river stone')).toBeTruthy()
  await poll()
  expect(screen.getByText('no network')).toBeTruthy()
  expect(screen.getByText('amber river stone')).toBeTruthy()
})

test.each([
  ['running', 'client_failed', 'Look at the log'],
  ['running', 'not_saved', 'couldn’t be saved'],
  ['failed', 'client_failed', 'Look at the log'],
  ['failed', 'no network', 'no network'],
] as const)('with the client %s, the problem %s is explained', async (client, problem, says) => {
  seeing({ client, problem })
  await waitFor(() => expect(screen.getByRole('alert').textContent).toContain(says))
  expect(screen.getByRole('alert').textContent).not.toContain('_')
})

test('a known check has its name and fix in Portuguese, and keeps the node’s own note', async () => {
  await act(() => setPreferences({ user: 'pt-BR' }))
  show({
    checks: async () => ({
      ok: false,
      checks: [
        { id: 'privileges', status: 'failed', what: 'this account is not root', note: 'a note', fix: 'use another' },
        { id: 'service', status: 'needs-root', what: 'the service', note: '', fix: '' },
      ],
    }),
  })
  fireEvent.click((await screen.findAllByRole('tab'))[2])
  fireEvent.click(await button('Executar verificações'))
  const list = (await screen.findByRole('list', { name: 'Verificações' })).textContent
  expect(list).toContain('O nó roda sem direitos de administrador')
  expect(list).toContain('Use uma conta que não seja root')
  expect(list).toContain('a note')
  expect(list).toContain('Precisa de')
  expect(list).not.toMatch(/this account|use another|the service/)
})

test('once a service is gone by other means, its notice goes too', async () => {
  vi.useFakeTimers({ shouldAdvanceTime: true })
  let view: Partial<Overview> = { client: 'stopped', activity: null, problem: 'service_user' }
  let state: Service = 'user'
  show({ overview: async () => overview(view), service: async () => ({ state, active: state === 'user' }) })
  expect(await button('Move to this app')).toBeTruthy()
  state = 'none'
  view = { ...view, problem: '' }
  await poll()
  expect(screen.queryByRole('button', { name: 'Move to this app' })).toBeNull()
  expect(await button('Start')).toBeTruthy()
})

test('a move that stops half-way shows the service as it was left', async () => {
  let active = true
  const moveFromService = vi.fn(async () => {
    active = false
    throw new Error('the program could not be removed')
  })
  seeing({ client: 'stopped', activity: null }, { service: async () => ({ state: 'user', active }), moveFromService })
  fireEvent.click(await button('Move to this app'))
  fireEvent.click(
    within(await screen.findByRole('alertdialog')).getByRole('button', {
      name: 'Move to this app',
    }),
  )
  expect(await screen.findByText('the program could not be removed')).toBeTruthy()
  expect(await button('Finish the move')).toBeTruthy()
})

test('a window shown again reads the app at once, and a hidden one does not', async () => {
  const ask = vi.fn(async () => overview())
  const service = vi.fn(installed('none'))
  show({ overview: ask, service })
  await screen.findByText('Connected')
  const seen = vi.spyOn(document, 'visibilityState', 'get').mockReturnValue('hidden')
  const before = [ask.mock.calls.length, service.mock.calls.length]
  await act(async () => document.dispatchEvent(new Event('visibilitychange')))
  expect([ask.mock.calls.length, service.mock.calls.length]).toEqual(before)
  seen.mockReturnValue('visible')
  await act(async () => document.dispatchEvent(new Event('visibilitychange')))
  expect([ask.mock.calls.length, service.mock.calls.length]).toEqual(before.map((count) => count + 1))
  seen.mockRestore()
})

test('checks of a service nobody installed say so in the person’s language', async () => {
  await act(() => setPreferences({ user: 'pt-BR' }))
  const note = 'no service is installed: the taskto app runs the node, or run taskto node install'
  const checks = ['program', 'service', 'clis'].map((id) => ({ id, status: 'not-checked', what: id, note, fix: '' }))
  show({ checks: async () => ({ ok: true, checks }) })
  await openTab('Verificações e registro')
  fireEvent.click(await button('Executar verificações'))
  expect(
    await screen.findAllByText('Não há serviço em segundo plano instalado: este app mantém a conexão.'),
  ).toHaveLength(2)
  expect(screen.getAllByText(note)).toHaveLength(1)
})
