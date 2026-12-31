// @vitest-environment jsdom

import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { useState } from 'react'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'
import type { BrowserState, BrowserStatus, ComputerNode, BrowserLocation as Location } from '../api'
import { EXPECTED_USER_HEADER } from '../api'
import en from '../i18n/locales/en'
import { rememberLogin } from '../offline/pendingSignOut'
import { beginSession, resetSession } from '../session'
import { fakeFetch } from '../test/fakes'
import { ptBR } from '../test/locales'
import { BrowserPanel } from './BrowserPanel'
import { ComputersContext } from './computers'
import { HelpCard } from './HelpCard'
import type { RFBConstructor } from './novnc'

beforeEach(() => {
  resetSession()
  beginSession(1)
})
afterEach(() => {
  cleanup()
  resetSession()
  vi.unstubAllGlobals()
})

const node = (id: number, name: string, over: Partial<ComputerNode> = {}): ComputerNode => ({
  id,
  name,
  os: 'linux',
  version: '1',
  address: '',
  phrase: 'amber',
  install: 'protected',
  created_at: '2026-12-01T10:00:00.000Z',
  confirmed: true,
  workspaces: [1],
  behind: false,
  online: true,
  last_seen_at: null,
  last_address: null,
  doctor: null,
  ...over,
})

const NODES = [node(2, 'Studio Mac'), node(3, 'Desk PC')]

const RUNNING = { available: true, running: true, live: false, tabs: [] }
const STOPPED = { available: true, running: false, live: false }

const status = (
  location: Location | undefined,
  personal: BrowserState = RUNNING,
  over: Partial<BrowserStatus> = {},
): BrowserStatus => ({
  enabled: true,
  browsers: { personal, testing: STOPPED },
  ...(location ? { location } : {}),
  ...over,
})

const SERVER: Location = { kind: 'server', online: false }
const ON = (id: number, name: string, extra: Partial<Location> = {}): Location => ({
  kind: 'computer',
  node_id: id,
  name,
  online: true,
  ...extra,
})

type Props = { workspace?: number; load?: () => Promise<RFBConstructor> }

type Loaded = { data: BrowserStatus | undefined; error: string | null; reload: () => void; loading: boolean }

function Host({
  loaded,
  onInteractive,
  computers,
  props,
  shown,
}: {
  loaded: Loaded
  onInteractive: (on: boolean) => void
  computers: boolean
  props: Props
  shown: boolean
}) {
  const [locating, setLocating] = useState(false)
  return (
    <ComputersContext value={computers}>
      {shown && (
        <BrowserPanel
          status={loaded}
          interactive={false}
          onInteractive={onInteractive}
          onClose={vi.fn()}
          locating={locating}
          onLocating={setLocating}
          {...props}
        />
      )}
    </ComputersContext>
  )
}

function mount(
  data: BrowserStatus | undefined,
  computers = true,
  props: Props = {},
  loading = false,
  error: string | null = null,
) {
  const loaded = { data, error, reload: vi.fn(), loading }
  const onInteractive = vi.fn()
  const host = (shown: boolean) => (
    <Host loaded={loaded} onInteractive={onInteractive} computers={computers} props={props} shown={shown} />
  )
  const view = render(host(true))
  return { loaded, onInteractive, ...view, show: (shown: boolean) => view.rerender(host(shown)) }
}

const nodesRoute = (nodes: ComputerNode[] = NODES) => ({ 'GET /api/me/nodes': { body: { nodes, workspaces_off: [] } } })
const selector = () => screen.getByLabelText('Where the browser runs') as HTMLSelectElement
const choose = (value: string) => fireEvent.change(selector(), { target: { value } })
const never = () => Promise.reject(new Error('the live view was loaded'))

test('hides the location part without computers, and asks the nodes nothing', async () => {
  const calls = fakeFetch(nodesRoute())
  mount(status(undefined), false)
  expect(screen.queryByLabelText('Where the browser runs')).toBeNull()
  await act(async () => {})
  expect(calls.filter((c) => c.path === '/api/me/nodes')).toHaveLength(0)
  expect(screen.getByRole('button', { name: 'Take over' })).toBeTruthy()
})

test('shows the computer and hides the live view', async () => {
  fakeFetch(nodesRoute())
  const load = vi.fn(never)
  const { container } = mount(status(ON(2, 'Studio Mac')), true, { load })
  expect(
    await screen.findByText(
      'The browser runs in a window on Studio Mac, which comes to the front when the agent clicks, types or presses a key. There is no live view here.',
    ),
  ).toBeTruthy()
  expect(screen.getByText(/can’t open or stay signed in to this server/)).toBeTruthy()
  expect(screen.queryByRole('button', { name: 'Take over' })).toBeNull()
  expect(screen.getByRole('button', { name: 'Stop' })).toBeTruthy()
  expect(container.querySelector('.ui-browser-live')).toBeNull()
  expect(load).not.toHaveBeenCalled()
  expect(selector().value).toBe('2')
})

test('says a computer can open local network addresses only when that computer allows them', async () => {
  fakeFetch(nodesRoute([node(2, 'Studio Mac')]))
  mount(status(ON(2, 'Studio Mac')), true)
  const note = await screen.findByText(/unless that computer allows them/)
  expect(note.textContent).toMatch(/can’t open private or local network addresses/)
  expect(note.textContent).not.toMatch(/can’t open private or local network addresses;/)
})

test('the computer note shows when a computer is picked, before it is confirmed', async () => {
  fakeFetch(nodesRoute([node(2, 'Studio Mac')]))
  mount(status(SERVER), true)
  await screen.findByRole('option', { name: 'Studio Mac' })
  expect(screen.queryByText(/unless that computer allows them/)).toBeNull()
  choose('2')
  const note = await screen.findByText(/unless that computer allows them/)
  expect(selector().getAttribute('aria-describedby')).toBe(note.id)
})

test('the server location keeps the live view', async () => {
  fakeFetch(nodesRoute())
  const load = vi.fn(never)
  mount(status(SERVER), true, { load })
  await screen.findByRole('button', { name: 'Take over' })
  await waitFor(() => expect(load).toHaveBeenCalledTimes(1))
  expect(selector().value).toBe('server')
})

test('an unknown or loading location mounts nothing of the live view', async () => {
  fakeFetch(nodesRoute())
  const load = vi.fn(never)
  const unknown = mount(undefined, true, { load })
  expect(screen.getByText('Checking where the browser runs…')).toBeTruthy()
  unknown.unmount()
  mount(status(SERVER), true, { load }, true)
  expect(screen.getByText('Checking where the browser runs…')).toBeTruthy()
  expect(screen.queryByRole('button', { name: 'Take over' })).toBeNull()
  expect(screen.queryByRole('button', { name: 'Start the browser' })).toBeNull()
  await act(async () => {})
  expect(load).not.toHaveBeenCalled()
})

const STATUSES: [string, BrowserStatus, string][] = [
  [
    'offline',
    status(ON(2, 'Studio Mac', { online: false }), STOPPED, {
      enabled: false,
      reason: 'x',
      reason_code: 'browser_node_offline',
      browsers: {},
    }),
    'Your computer isn’t connected. Check that it is on and online, then try again.',
  ],
  [
    'gone',
    status({ kind: 'computer', node_id: 2, online: false, gone: true }, STOPPED, {
      enabled: false,
      reason: 'x',
      reason_code: 'browser_node_gone',
      browsers: {},
    }),
    'The computer your agent browser ran on was removed. Choose where it runs again.',
  ],
  [
    'no display',
    status(ON(2, 'Studio Mac'), { available: false, running: false, live: false, reason: 'no_display' }),
    'Nobody is signed in to the desktop on your computer, so the browser has no screen to open on. Sign in there and try again.',
  ],
  [
    'no chrome',
    status(ON(2, 'Studio Mac'), { available: false, running: false, live: false, reason: 'no_chrome' }),
    'Chrome or Chromium isn’t installed on that computer. Install it there, then refresh.',
  ],
  [
    'no chrome on either browser',
    status(
      ON(2, 'Studio Mac'),
      { available: false, running: false, live: false, reason: 'no_chrome' },
      {
        enabled: false,
        reason: 'x',
        reason_code: 'browser_not_installed',
      },
    ),
    'Chrome or Chromium isn’t installed on that computer. Install it there, then refresh.',
  ],
  [
    'operator off',
    status(ON(2, 'Studio Mac', { online: false }), STOPPED, {
      enabled: false,
      reason: 'x',
      reason_code: 'browser_off',
      browsers: {},
    }),
    'The agent browser is off on this server.',
  ],
  [
    'an unknown code',
    status(ON(2, 'Studio Mac'), STOPPED, {
      enabled: false,
      reason: 'raw server text',
      reason_code: 'new_code',
      browsers: {},
    }),
    'That didn’t work (code: new_code). If you were saving, check whether it went through before trying again. If it keeps happening, tell whoever runs this server.',
  ],
  ['not running', status(ON(2, 'Studio Mac'), STOPPED), 'It isn’t running: it starts when the agent needs it, or now.'],
]

test.each(STATUSES)('shows each status of a computer: %s', async (_, data, text) => {
  fakeFetch(nodesRoute())
  const { loaded } = mount(data)
  expect(await screen.findByText(text)).toBeTruthy()
  expect(screen.queryByText('raw server text')).toBeNull()
  if (data.enabled === false || data.browsers?.personal?.available === false) {
    fireEvent.click(screen.getByRole('button', { name: 'Refresh' }))
    expect(loaded.reload).toHaveBeenCalledTimes(1)
  }
})

test('a failed re-read leaves the location unknown, never the stale server view, and can be retried', async () => {
  fakeFetch(nodesRoute())
  const load = vi.fn(never)
  const { loaded } = mount(status(SERVER), true, { load }, false, 'the server did not answer')
  expect(screen.getByText('the server did not answer')).toBeTruthy()
  expect(screen.queryByRole('button', { name: 'Take over' })).toBeNull()
  await act(async () => {})
  expect(load).not.toHaveBeenCalled()
  fireEvent.click(screen.getByRole('button', { name: 'Refresh' }))
  expect(loaded.reload).toHaveBeenCalledTimes(1)
})

test.each([
  ['running', RUNNING],
  ['stopped', STOPPED],
])('Refresh stays beside an available computer that is %s', async (_, personal) => {
  fakeFetch(nodesRoute())
  const { loaded } = mount(status(ON(2, 'Studio Mac'), personal))
  fireEvent.click(await screen.findByRole('button', { name: 'Refresh' }))
  expect(loaded.reload).toHaveBeenCalledTimes(1)
})

test('the operator switch wins over a computer that is offline', async () => {
  fakeFetch(nodesRoute())
  mount(STATUSES[5][1])
  expect(await screen.findByText('The agent browser is off on this server.')).toBeTruthy()
  expect(screen.queryByText(/isn’t connected/)).toBeNull()
})

test('shows the computer name as text', async () => {
  const name = '<img src=x onerror=alert(1)> **Mac**'
  fakeFetch(nodesRoute([node(2, name)]))
  const { container } = mount(status(ON(2, name)))
  expect(
    await screen.findByText(
      `The browser runs in a window on ${name}, which comes to the front when the agent clicks, types or presses a key. There is no live view here.`,
    ),
  ).toBeTruthy()
  const option = within(selector()).getByRole('option', { name })
  expect(option.textContent).toBe(name)
  expect(container.querySelector('img, strong')).toBeNull()
})

test('offers only confirmed computers that serve a workspace, and keeps a saved choice that is not offered', async () => {
  fakeFetch(
    nodesRoute([
      node(2, 'Studio Mac'),
      node(3, 'No workspace', { workspaces: [] }),
      node(4, 'Not confirmed', { confirmed: false }),
      node(5, 'Elsewhere', { workspaces: [9] }),
    ]),
  )
  mount(status(SERVER), true, { workspace: 1 })
  await waitFor(() => expect(within(selector()).getAllByRole('option')).toHaveLength(3))
  expect(
    within(selector())
      .getAllByRole('option')
      .map((o) => o.textContent),
  ).toEqual(['This server', 'Studio Mac', 'Elsewhere'])
  cleanup()
  fakeFetch(nodesRoute([node(2, 'Studio Mac')]))
  mount(status({ kind: 'computer', node_id: 99, online: false, gone: true }, STOPPED, { enabled: false, browsers: {} }))
  await waitFor(() => expect(selector().value).toBe('99'))
  expect(within(selector()).getByRole('option', { name: 'A computer that is no longer available' })).toBeTruthy()
})

test('says when the chosen computer does not serve this conversation’s workspace', async () => {
  fakeFetch(nodesRoute([node(2, 'Studio Mac', { workspaces: [9] })]))
  mount(status(ON(2, 'Studio Mac')), true, { workspace: 1 })
  expect(await screen.findByText(/doesn’t serve this conversation’s workspace/)).toBeTruthy()
  cleanup()
  fakeFetch(nodesRoute([node(2, 'Studio Mac', { workspaces: [1] })]))
  mount(status(ON(2, 'Studio Mac')), true, { workspace: 1 })
  await screen.findByText(
    'The browser runs in a window on Studio Mac, which comes to the front when the agent clicks, types or presses a key. There is no live view here.',
  )
  expect(screen.queryByText(/doesn’t serve this conversation’s workspace/)).toBeNull()
})

const field = (label: string) => screen.getByLabelText(label) as HTMLInputElement

test('asks the password before moving to a computer, sends it once, and forgets it', async () => {
  let release: () => void = () => {}
  const held = new Promise<void>((resolve) => {
    release = resolve
  })
  const calls = fakeFetch({
    ...nodesRoute(),
    'PUT /api/me/browser/location': async () => {
      await held
      return { body: { enabled: true, browsers: {}, location: ON(3, 'Desk PC') } }
    },
  })
  const { loaded, onInteractive } = mount(status(SERVER))
  await waitFor(() => expect(within(selector()).getAllByRole('option')).toHaveLength(3))
  choose('3')
  expect(calls.some((c) => c.method === 'PUT')).toBe(false)
  const submit = screen.getByRole('button', { name: 'Use this computer' }) as HTMLButtonElement
  expect(submit.disabled).toBe(true)
  fireEvent.change(field('Your password'), { target: { value: 'correct horse' } })
  await screen.findByLabelText('Second-step code')
  fireEvent.change(field('Second-step code'), { target: { value: ' 123456 ' } })
  fireEvent.click(submit)
  await waitFor(() => expect(calls.some((c) => c.method === 'PUT')).toBe(true))
  expect(field('Your password').value).toBe('')
  expect(field('Second-step code').value).toBe('')
  expect(selector().disabled).toBe(true)
  expect(calls.find((c) => c.method === 'PUT')).toMatchObject({
    path: '/api/me/browser/location',
    body: { node_id: 3, password: 'correct horse', code: '123456' },
  })
  release()
  await waitFor(() => expect(loaded.reload).toHaveBeenCalledTimes(1))
  expect(onInteractive).toHaveBeenCalledWith(false)
  expect(screen.queryByLabelText('Your password')).toBeNull()
})

test('a password alone is enough when there is no second step, and then no code is sent', async () => {
  const calls = fakeFetch({ ...nodesRoute(), 'PUT /api/me/browser/location': { body: status(SERVER) } })
  mount(status(SERVER))
  await waitFor(() => expect(within(selector()).getAllByRole('option')).toHaveLength(3))
  choose('2')
  fireEvent.change(field('Your password'), { target: { value: 'pw' } })
  fireEvent.click(screen.getByRole('button', { name: 'Use this computer' }))
  await waitFor(() => expect(calls.some((c) => c.method === 'PUT')).toBe(true))
  expect(calls.find((c) => c.method === 'PUT')?.body).toEqual({ node_id: 2, password: 'pw' })
})

test('a refused password keeps the old choice and shows the translated code', async () => {
  fakeFetch({
    ...nodesRoute(),
    'PUT /api/me/browser/location': { status: 403, body: { error: 'wrong', code: 'wrong_password' } },
  })
  const { loaded } = mount(status(ON(2, 'Studio Mac')))
  await waitFor(() => expect(within(selector()).getAllByRole('option')).toHaveLength(3))
  choose('3')
  fireEvent.change(field('Your password'), { target: { value: 'nope' } })
  fireEvent.click(screen.getByRole('button', { name: 'Use this computer' }))
  expect(await screen.findByText('The current password is wrong.')).toBeTruthy()
  expect(field('Your password').value).toBe('')
  expect(loaded.reload).not.toHaveBeenCalled()
  cleanup()
})

test('cancelling forgets what was typed, and choosing the same computer asks nothing', async () => {
  const calls = fakeFetch(nodesRoute())
  mount(status(ON(2, 'Studio Mac')))
  await waitFor(() => expect(within(selector()).getAllByRole('option')).toHaveLength(3))
  choose('3')
  fireEvent.change(field('Your password'), { target: { value: 'typed' } })
  fireEvent.click(screen.getByRole('button', { name: 'Cancel' }))
  expect(screen.queryByLabelText('Your password')).toBeNull()
  choose('3')
  expect(field('Your password').value).toBe('')
  choose('2')
  expect(screen.queryByLabelText('Your password')).toBeNull()
  expect(calls.some((c) => c.method === 'PUT')).toBe(false)
})

test('moving from one computer to another forgets what was typed for the first', async () => {
  fakeFetch(nodesRoute())
  mount(status(SERVER))
  await waitFor(() => expect(within(selector()).getAllByRole('option')).toHaveLength(3))
  choose('2')
  fireEvent.change(field('Your password'), { target: { value: 'typed for the first' } })
  choose('3')
  expect(field('Your password').value).toBe('')
})

test('going back to the server while choosing a computer closes the step and sends nothing', async () => {
  const calls = fakeFetch(nodesRoute())
  const { loaded } = mount(status(SERVER))
  await waitFor(() => expect(within(selector()).getAllByRole('option')).toHaveLength(3))
  choose('3')
  fireEvent.change(field('Your password'), { target: { value: 'typed' } })
  choose('server')
  expect(screen.queryByLabelText('Your password')).toBeNull()
  expect(calls.some((c) => c.method === 'PUT')).toBe(false)
  expect(loaded.reload).not.toHaveBeenCalled()
})

test('moving back to the server asks nothing and sends exactly a null', async () => {
  const calls = fakeFetch({ ...nodesRoute(), 'PUT /api/me/browser/location': { body: status(SERVER) } })
  const { loaded } = mount(status(ON(2, 'Studio Mac')))
  await waitFor(() => expect(within(selector()).getAllByRole('option')).toHaveLength(3))
  choose('server')
  await waitFor(() => expect(loaded.reload).toHaveBeenCalledTimes(1))
  expect(screen.queryByLabelText('Your password')).toBeNull()
  expect(calls.find((c) => c.method === 'PUT')?.body).toEqual({ node_id: null })
})

test('drops a location answer after the login changed', async () => {
  let release: () => void = () => {}
  const held = new Promise<void>((resolve) => {
    release = resolve
  })
  const calls = fakeFetch({
    ...nodesRoute(),
    'PUT /api/me/browser/location': async () => {
      await held
      return { body: status(SERVER) }
    },
  })
  const { loaded, onInteractive } = mount(status(ON(2, 'Studio Mac')))
  await waitFor(() => expect(within(selector()).getAllByRole('option')).toHaveLength(3))
  choose('server')
  await waitFor(() => expect(calls.some((c) => c.method === 'PUT')).toBe(true))
  act(() => {
    resetSession()
    beginSession(2)
  })
  release()
  await act(async () => {
    await held
  })
  expect(loaded.reload).not.toHaveBeenCalled()
  expect(onInteractive).not.toHaveBeenCalled()
})

test('drops a failed location answer after the login changed too', async () => {
  let fail: () => void = () => {}
  const held = new Promise<void>((resolve) => {
    fail = resolve
  })
  const calls = fakeFetch({
    ...nodesRoute(),
    'PUT /api/me/browser/location': async () => {
      await held
      return { status: 503, body: { error: 'the held failure', code: 'wrong_password' } }
    },
  })
  const { loaded } = mount(status(ON(2, 'Studio Mac')))
  await waitFor(() => expect(within(selector()).getAllByRole('option')).toHaveLength(3))
  choose('server')
  await waitFor(() => expect(calls.some((c) => c.method === 'PUT')).toBe(true))
  act(() => {
    resetSession()
    beginSession(2)
  })
  fail()
  await act(async () => {
    await held
  })
  expect(loaded.reload).not.toHaveBeenCalled()
  expect(screen.queryByText('The current password is wrong.')).toBeNull()
})

test('the nodes list names the login that asked', async () => {
  const calls = fakeFetch(nodesRoute())
  mount(status(SERVER))
  await waitFor(() => expect(calls.some((c) => c.path === '/api/me/nodes')).toBe(true))
  expect(calls.find((c) => c.path === '/api/me/nodes')?.headers[EXPECTED_USER_HEADER.toLowerCase()]).toBe('1')
})

test('a nodes list that answers after the login changed is not used, and is asked for again', async () => {
  let release: () => void = () => {}
  const held = new Promise<void>((resolve) => {
    release = resolve
  })
  let asked = 0
  const calls = fakeFetch({
    'GET /api/me/nodes': async () => {
      asked += 1
      if (asked > 1) return { body: { nodes: [node(3, 'Fresh PC')], workspaces_off: [] } }
      await held
      return { body: { nodes: NODES, workspaces_off: [] } }
    },
  })
  mount(status(SERVER))
  act(() => {
    resetSession()
    beginSession(2)
  })
  release()
  await act(async () => {
    await held
  })
  await waitFor(() => expect(within(selector()).getAllByRole('option')).toHaveLength(2))
  expect(
    within(selector())
      .getAllByRole('option')
      .map((o) => o.textContent),
  ).toEqual(['This server', 'Fresh PC'])
  expect(calls.filter((c) => c.path === '/api/me/nodes')).toHaveLength(2)
})

const help = { reason: 'login', message: '<b>Sign in</b> **now**' }

test('the help card for a computer says to look at it and never offers the live view', async () => {
  const calls = fakeFetch({ 'POST /api/workspaces/1/conversations/7/messages': { status: 202, body: {} } })
  const { container } = render(
    <HelpCard
      help={help}
      conversation="/api/workspaces/1/conversations/7"
      where={{ kind: 'computer', name: '<i>Mac</i>', online: true, gone: false }}
      canTakeOver={false}
      onTakeOver={vi.fn()}
      onAnswered={vi.fn()}
    />,
  )
  expect(screen.getByText('Look at the browser window on <i>Mac</i>, then press Done.')).toBeTruthy()
  expect(screen.queryByRole('button', { name: 'Take over' })).toBeNull()
  expect(screen.getByRole('button', { name: 'Not now' })).toBeTruthy()
  expect(container.querySelector('i, b, strong')).toBeNull()
  expect(screen.getByText(help.message).textContent).toBe(help.message)
  fireEvent.click(screen.getByRole('button', { name: 'Done' }))
  fireEvent.change(screen.getByRole('textbox', { name: 'What did you do?' }), { target: { value: 'Signed in.' } })
  fireEvent.click(screen.getByRole('button', { name: 'Send reply' }))
  await waitFor(() => expect(calls.some((c) => c.method === 'POST')).toBe(true))
  expect(calls.find((c) => c.method === 'POST')?.body).toEqual({
    content: 'Signed in.',
    request_id: expect.any(String),
  })
})

test('the help card gives neutral directions while the location is unknown, and Take over only on the server', () => {
  const props = { help, conversation: '/c', canTakeOver: true, onTakeOver: vi.fn(), onAnswered: vi.fn() }
  const unknown = render(<HelpCard {...props} where={null} />)
  expect(screen.getByText('Look at the browser where it runs, then press Done.')).toBeTruthy()
  expect(screen.queryByRole('button', { name: 'Take over' })).toBeNull()
  unknown.unmount()
  render(<HelpCard {...props} where={{ kind: 'server' }} />)
  expect(screen.getByRole('button', { name: 'Take over' })).toBeTruthy()
})

const holdTwo = () => {
  const releases: (() => void)[] = []
  const answers = [0, 1].map(
    () =>
      new Promise<void>((resolve) => {
        releases.push(resolve)
      }),
  )
  let n = 0
  const route = async () => {
    await answers[Math.min(n++, 1)]
    return { body: status(SERVER) }
  }
  return { releases, route, answers }
}

const newLogin = () =>
  act(() => {
    resetSession()
    beginSession(2)
  })

test('a second move while the first is pending sends nothing more', async () => {
  const held = holdTwo()
  const calls = fakeFetch({ ...nodesRoute(), 'PUT /api/me/browser/location': held.route })
  mount(status(ON(2, 'Studio Mac')))
  await waitFor(() => expect(within(selector()).getAllByRole('option')).toHaveLength(3))
  choose('server')
  choose('server')
  await waitFor(() => expect(calls.filter((c) => c.method === 'PUT')).toHaveLength(1))
  held.releases.forEach((r) => {
    r()
  })
  await act(async () => {
    await held.answers[0]
  })
  expect(calls.filter((c) => c.method === 'PUT')).toHaveLength(1)
})

test('an answer from before the login changed does not close a newer step', async () => {
  const held = holdTwo()
  const calls = fakeFetch({ ...nodesRoute(), 'PUT /api/me/browser/location': held.route })
  mount(status(ON(2, 'Studio Mac')))
  await waitFor(() => expect(within(selector()).getAllByRole('option')).toHaveLength(3))
  choose('server')
  await waitFor(() => expect(calls.some((c) => c.method === 'PUT')).toBe(true))
  newLogin()
  choose('3')
  fireEvent.change(field('Your password'), { target: { value: 'typed' } })
  held.releases[0]()
  await act(async () => {
    await held.answers[0]
  })
  expect(field('Your password').value).toBe('typed')
})

test('an answer from before the login changed does not free a newer request', async () => {
  const held = holdTwo()
  const calls = fakeFetch({ ...nodesRoute(), 'PUT /api/me/browser/location': held.route })
  mount(status(ON(2, 'Studio Mac')))
  await waitFor(() => expect(within(selector()).getAllByRole('option')).toHaveLength(3))
  choose('server')
  await waitFor(() => expect(calls.filter((c) => c.method === 'PUT')).toHaveLength(1))
  newLogin()
  expect(selector().disabled).toBe(false)
  choose('server')
  await waitFor(() => expect(calls.filter((c) => c.method === 'PUT')).toHaveLength(2))
  held.releases[0]()
  await act(async () => {
    await held.answers[0]
  })
  expect(selector().disabled).toBe(true)
  expect((screen.getByRole('button', { name: 'Stop' }) as HTMLButtonElement).disabled).toBe(true)
  choose('server')
  expect(calls.filter((c) => c.method === 'PUT')).toHaveLength(2)
})

test('Start and Stop wait for a pending move, so they never act on the other computer', async () => {
  const held = holdTwo()
  fakeFetch({ ...nodesRoute(), 'PUT /api/me/browser/location': held.route })
  mount(status(ON(2, 'Studio Mac')))
  await waitFor(() => expect(within(selector()).getAllByRole('option')).toHaveLength(3))
  expect((screen.getByRole('button', { name: 'Stop' }) as HTMLButtonElement).disabled).toBe(false)
  choose('server')
  await waitFor(() => expect((screen.getByRole('button', { name: 'Stop' }) as HTMLButtonElement).disabled).toBe(true))
  held.releases[0]()
  await act(async () => {
    await held.answers[0]
  })
  await waitFor(() => expect((screen.getByRole('button', { name: 'Stop' }) as HTMLButtonElement).disabled).toBe(false))
  cleanup()
  const stopped = holdTwo()
  fakeFetch({ ...nodesRoute(), 'PUT /api/me/browser/location': stopped.route })
  mount(status(ON(2, 'Studio Mac'), STOPPED))
  await waitFor(() => expect(within(selector()).getAllByRole('option')).toHaveLength(3))
  choose('server')
  await waitFor(() =>
    expect((screen.getByRole('button', { name: 'Start the browser' }) as HTMLButtonElement).disabled).toBe(true),
  )
})

test('a server without a location keeps today’s panel: live view, no chooser, nothing asked', async () => {
  const calls = fakeFetch(nodesRoute())
  const load = vi.fn(never)
  mount(status(undefined), true, { load })
  await screen.findByRole('button', { name: 'Take over' })
  await waitFor(() => expect(load).toHaveBeenCalledTimes(1))
  expect(screen.queryByLabelText('Where the browser runs')).toBeNull()
  expect(screen.queryByText('Checking where the browser runs…')).toBeNull()
  expect(calls.filter((c) => c.path === '/api/me/nodes' || c.method === 'PUT')).toHaveLength(0)
})

test('the workspace warning does not send a person to a setting an admin turned off', async () => {
  fakeFetch({
    'GET /api/me/nodes': { body: { nodes: [node(2, 'Studio Mac', { workspaces: [9] })], workspaces_off: [1] } },
  })
  mount(status(ON(2, 'Studio Mac')), true, { workspace: 1 })
  expect(await screen.findByText(/turned off computers for this workspace/)).toBeTruthy()
  expect(screen.queryByText(/Add the workspace to the computer/)).toBeNull()
})

test('a pending help card does not follow the browser to another place', () => {
  const props = { help, conversation: '/c', canTakeOver: true, onTakeOver: vi.fn(), onAnswered: vi.fn() }
  const mac = { kind: 'computer', id: 2, name: 'Mac', online: true, gone: false } as const
  const view = render(<HelpCard {...props} where={mac} />)
  expect(screen.getByText('Look at the browser window on Mac, then press Done.')).toBeTruthy()
  view.rerender(<HelpCard {...props} where={{ kind: 'server' }} />)
  expect(screen.queryByRole('button', { name: 'Take over' })).toBeNull()
  expect(screen.getByText('Look at the browser where it runs, then press Done.')).toBeTruthy()
  view.rerender(<HelpCard {...props} where={{ ...mac, id: 3, name: 'Desktop' }} />)
  expect(screen.queryByText(/Desk/)).toBeNull()
  view.rerender(<HelpCard {...props} where={mac} />)
  expect(screen.getByText('Look at the browser window on Mac, then press Done.')).toBeTruthy()
})

test('a help card that started on the server keeps Take over on the server', () => {
  const props = { help, conversation: '/c', canTakeOver: true, onTakeOver: vi.fn(), onAnswered: vi.fn() }
  const view = render(<HelpCard {...props} where={{ kind: 'server' }} />)
  view.rerender(<HelpCard {...props} where={null} />)
  expect(screen.queryByRole('button', { name: 'Take over' })).toBeNull()
  view.rerender(<HelpCard {...props} where={{ kind: 'server' }} />)
  expect(screen.getByRole('button', { name: 'Take over' })).toBeTruthy()
})

test('an answer from before the same account signed in again elsewhere changes nothing but a fresh status read', async () => {
  localStorage.removeItem('taskto:login')
  try {
    expect(rememberLogin(1, 'first-login', 1)).toBe('ok')
    const held = holdTwo()
    const calls = fakeFetch({ ...nodesRoute(), 'PUT /api/me/browser/location': held.route })
    const { loaded, onInteractive } = mount(status(ON(2, 'Studio Mac')))
    await waitFor(() => expect(within(selector()).getAllByRole('option')).toHaveLength(3))
    choose('server')
    await waitFor(() => expect(calls.filter((c) => c.method === 'PUT')).toHaveLength(1))
    expect(rememberLogin(1, 'second-login', 2)).toBe('ok')
    held.releases[0]()
    await act(async () => {
      await calls.find((c) => c.method === 'PUT')?.read
    })
    expect(loaded.reload).toHaveBeenCalledTimes(1)
    expect(onInteractive).not.toHaveBeenCalled()
  } finally {
    localStorage.removeItem('taskto:login')
  }
})

test('closing and reopening the panel during a move keeps Stop and Start waiting', async () => {
  const held = holdTwo()
  const calls = fakeFetch({ ...nodesRoute(), 'PUT /api/me/browser/location': held.route })
  const { show } = mount(status(ON(2, 'Studio Mac')))
  await waitFor(() => expect(within(selector()).getAllByRole('option')).toHaveLength(3))
  choose('server')
  await waitFor(() => expect(calls.filter((c) => c.method === 'PUT')).toHaveLength(1))
  show(false)
  show(true)
  expect((screen.getByRole('button', { name: 'Stop' }) as HTMLButtonElement).disabled).toBe(true)
  expect(selector().disabled).toBe(true)
  held.releases[0]()
  await act(async () => {
    await calls.find((c) => c.method === 'PUT')?.read
  })
  await waitFor(() => expect((screen.getByRole('button', { name: 'Stop' }) as HTMLButtonElement).disabled).toBe(false))
  expect(selector().disabled).toBe(false)
})

test('Take over waits for a move that starts on the server', async () => {
  const held = holdTwo()
  fakeFetch({ ...nodesRoute(), 'PUT /api/me/browser/location': held.route })
  mount(status(SERVER), true, { load: never })
  await waitFor(() => expect(within(selector()).getAllByRole('option')).toHaveLength(3))
  expect((screen.getByRole('button', { name: 'Take over' }) as HTMLButtonElement).disabled).toBe(false)
  choose('2')
  fireEvent.change(field('Your password'), { target: { value: 'typed' } })
  fireEvent.click(screen.getByRole('button', { name: 'Use this computer' }))
  await waitFor(() =>
    expect((screen.getByRole('button', { name: 'Take over' }) as HTMLButtonElement).disabled).toBe(true),
  )
})

test('no Chrome on a computer is never reported as a server fault, even with both browsers unavailable', async () => {
  fakeFetch(nodesRoute())
  const gone = { available: false, running: false, live: false, reason: 'no_chrome' }
  mount(
    status(ON(2, 'Studio Mac'), gone, {
      enabled: false,
      reason: 'x',
      reason_code: 'browser_not_installed',
      browsers: { personal: gone, testing: gone },
    }),
  )
  expect(await screen.findByText(/Chrome or Chromium isn’t installed on that computer/)).toBeTruthy()
  expect(screen.queryByText(/isn’t installed on this server/)).toBeNull()
})

test('a computer that refused its Chrome says why, and a detail outside the closed list says nothing more', async () => {
  fakeFetch(nodesRoute())
  const refused = (detail: string) => ({ available: false, running: false, live: false, reason: 'no_chrome', detail })
  const view = mount(status(ON(2, 'Studio Mac'), refused('writable')))
  expect(await screen.findByText(/can be changed by other users on that computer/)).toBeTruthy()
  expect(screen.queryByText(/isn’t installed on that computer/)).toBeNull()
  view.unmount()
  mount(status(ON(2, 'Studio Mac'), refused('/home/person/chromium is broken')))
  expect(await screen.findByText(/Chrome or Chromium isn’t installed on that computer/)).toBeTruthy()
  expect(screen.queryByText(/broken/)).toBeNull()
})

test.each(Object.entries(en.browser.location.noChromeWhy))(
  'a refused Chrome with the detail %s says its own words',
  async (detail, words) => {
    fakeFetch(nodesRoute())
    mount(status(ON(2, 'Studio Mac'), { available: false, running: false, live: false, reason: 'no_chrome', detail }))
    expect(await screen.findByText(words)).toBeTruthy()
    expect(screen.queryByText(/isn’t installed on that computer/)).toBeNull()
  },
)

test('two computers with the same name are two places for a pending help card', async () => {
  const { whereOf } = await import('./computers')
  const props = { help, conversation: '/c', canTakeOver: true, onTakeOver: vi.fn(), onAnswered: vi.fn() }
  const at = (id: number) => whereOf({ data: status(ON(id, 'Studio Mac')) }, true)
  const view = render(<HelpCard {...props} where={at(2)} />)
  expect(screen.getByText('Look at the browser window on Studio Mac, then press Done.')).toBeTruthy()
  view.rerender(<HelpCard {...props} where={at(3)} />)
  expect(screen.getByText('Look at the browser where it runs, then press Done.')).toBeTruthy()
})

const keys = (o: Record<string, unknown>, prefix = ''): string[] =>
  Object.entries(o).flatMap(([k, v]) =>
    typeof v === 'object' && v !== null ? keys(v as Record<string, unknown>, `${prefix}${k}.`) : [`${prefix}${k}`],
  )

test('every string of the browser location has a Portuguese translation', () => {
  const have = new Set(keys(ptBR.browser))
  const missing = keys({ location: en.browser.location, help: en.browser.help }).filter((k) => !have.has(k))
  expect(missing).toEqual([])
  const used = [
    'errors.browser_node_offline',
    'errors.browser_node_gone',
    'errors.browser_no_display',
    'errors.browser_off',
    'errors.browser_not_installed',
    'errors.wrong_password',
    'settings.computers.password',
    'settings.computers.code',
    'settings.computers.codeHint',
  ]
  const haveAll = new Set(keys(ptBR))
  expect(used.filter((k) => !haveAll.has(k))).toEqual([])
})

test('Stop is bound to the computer the person saw, and a moved browser is refused and reloaded', async () => {
  const calls = fakeFetch({
    ...nodesRoute(),
    'POST /api/me/browser/stop': {
      status: 409,
      body: { error: 'moved', code: 'browser_location_changed' },
    },
  })
  const { loaded } = mount(status(ON(2, 'Studio Mac')))
  fireEvent.click(screen.getByRole('button', { name: 'Stop' }))
  fireEvent.click(within(screen.getByRole('alertdialog')).getByRole('button', { name: 'Stop' }))
  await waitFor(() => expect(calls.some((c) => c.path === '/api/me/browser/stop')).toBe(true))
  expect(calls.find((c) => c.path === '/api/me/browser/stop')?.body).toEqual({
    browser: 'personal',
    where: { kind: 'computer', node_id: 2 },
  })
  expect(await screen.findByText(/The choice of where your agent browser runs changed/)).toBeTruthy()
  expect(loaded.reload).toHaveBeenCalled()
})

test('Stop for the server says so, and Start carries the place too', async () => {
  const calls = fakeFetch({
    ...nodesRoute(),
    'POST /api/me/browser/stop': { body: {} },
    'POST /api/me/browser/start': { body: status(SERVER) },
  })
  mount(status(SERVER))
  fireEvent.click(screen.getByRole('button', { name: 'Stop' }))
  fireEvent.click(within(screen.getByRole('alertdialog')).getByRole('button', { name: 'Stop' }))
  await waitFor(() => expect(calls.some((c) => c.path === '/api/me/browser/stop')).toBe(true))
  expect(calls.find((c) => c.path === '/api/me/browser/stop')?.body).toEqual({
    browser: 'personal',
    where: { kind: 'server' },
  })
  cleanup()
  const starts = fakeFetch({ ...nodesRoute(), 'POST /api/me/browser/start': { body: status(ON(2, 'Studio Mac')) } })
  mount(status(ON(2, 'Studio Mac'), STOPPED))
  fireEvent.click(await screen.findByRole('button', { name: 'Start the browser' }))
  await waitFor(() => expect(starts.some((c) => c.path === '/api/me/browser/start')).toBe(true))
  expect(starts.find((c) => c.path === '/api/me/browser/start')?.body).toEqual({
    browser: 'personal',
    where: { kind: 'computer', node_id: 2 },
  })
})

test('cancelling the reply returns focus to Done', async () => {
  const props = { help, conversation: '/c', canTakeOver: true, onTakeOver: vi.fn(), onAnswered: vi.fn() }
  render(<HelpCard {...props} where={{ kind: 'server' }} />)
  fireEvent.click(screen.getByRole('button', { name: 'Done' }))
  const cancel = screen.getByRole('button', { name: 'Cancel' })
  cancel.focus()
  expect(document.activeElement).toBe(cancel)
  fireEvent.click(cancel)
  await waitFor(() => expect(document.activeElement).toBe(screen.getByRole('button', { name: 'Done' })))
  expect(screen.queryByRole('textbox', { name: 'What did you do?' })).toBeNull()
})
