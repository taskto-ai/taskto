// @vitest-environment jsdom

import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { useState } from 'react'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'
import {
  api,
  type BrowserRouteStatus,
  type BrowserState,
  type BrowserStatus,
  type ComputerNode,
  type BrowserLocation as Location,
} from '../api'
import { setPreferences } from '../i18n'
import en from '../i18n/locales/en'
import { useLoad } from '../load'
import { rememberLogin } from '../offline/pendingSignOut'
import { beginSession, resetSession } from '../session'
import { fakeFetch } from '../test/fakes'
import { ptBR } from '../test/locales'
import { BrowserPanel } from './BrowserPanel'
import { ComputersContext } from './computers'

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
const STOPPED: BrowserState = { available: true, running: false, live: false }
const SERVER: Location = { kind: 'server', online: false }
const ON_COMPUTER: Location = { kind: 'computer', node_id: 2, name: 'Studio Mac', online: true }

const DIRECT: BrowserRouteStatus = { state: 'direct', available: true }
const ROUTED: BrowserRouteStatus = { state: 'routed', node_id: 2, name: 'Studio Mac', available: true }

const status = (route: BrowserRouteStatus | undefined, location: Location | undefined = SERVER): BrowserStatus => ({
  enabled: true,
  browsers: { personal: STOPPED, testing: STOPPED },
  ...(location ? { location } : {}),
  ...(route ? { route } : {}),
})

function Host({
  loaded,
  onInteractive,
  computers,
}: {
  loaded: { data: BrowserStatus | undefined; error: string | null; reload: () => void; loading?: boolean }
  onInteractive: (on: boolean) => void
  computers: boolean
}) {
  const [locating, setLocating] = useState(false)
  return (
    <ComputersContext value={computers}>
      <BrowserPanel
        status={loaded}
        interactive={false}
        onInteractive={onInteractive}
        onClose={vi.fn()}
        locating={locating}
        onLocating={setLocating}
      />
    </ComputersContext>
  )
}

function Loading() {
  const loaded = useLoad(() => api<BrowserStatus>('/api/me/browser'), [])
  return <Host loaded={loaded} computers={true} onInteractive={vi.fn()} />
}

function mount(data: BrowserStatus | undefined, computers = true) {
  const loaded = { data, error: null, reload: vi.fn(), loading: false }
  const onInteractive = vi.fn()
  const view = render(<Host loaded={loaded} onInteractive={onInteractive} computers={computers} />)
  return { loaded, onInteractive, ...view }
}

const nodesRoute = (nodes: ComputerNode[] = NODES) => ({ 'GET /api/me/nodes': { body: { nodes, workspaces_off: [] } } })
const selector = () => screen.getByLabelText('Where browser traffic connects from') as HTMLSelectElement
const options = () =>
  within(selector())
    .getAllByRole('option')
    .map((o) => o.textContent)
const field = (label: string) => screen.getByLabelText(label) as HTMLInputElement
const choose = (value: string) => fireEvent.change(selector(), { target: { value } })
const ready = (count: number) => waitFor(() => expect(within(selector()).getAllByRole('option')).toHaveLength(count))
const putCalls = <T extends { method: string }>(calls: T[]) => calls.filter((c) => c.method === 'PUT')

test('shows nothing without computers or without a route in the status, and asks the nodes nothing', async () => {
  const calls = fakeFetch(nodesRoute())
  const off = mount(status(DIRECT), false)
  await act(async () => {})
  expect(screen.queryByLabelText('Where browser traffic connects from')).toBeNull()
  off.unmount()
  mount(status(undefined))
  await act(async () => {})
  expect(screen.queryByLabelText('Where browser traffic connects from')).toBeNull()
  expect(calls.filter((c) => c.path === '/api/me/nodes')).toHaveLength(1)
})

test('a status that offers neither control asks the nodes nothing', async () => {
  const calls = fakeFetch(nodesRoute())
  mount({ enabled: true, browsers: { personal: STOPPED, testing: STOPPED } })
  await act(async () => {})
  expect(screen.queryByLabelText('Where browser traffic connects from')).toBeNull()
  expect(screen.queryByLabelText('Where the browser runs')).toBeNull()
  expect(calls.filter((c) => c.path === '/api/me/nodes')).toHaveLength(0)
})

test('the location control and the route control share one list of computers', async () => {
  const calls = fakeFetch(nodesRoute())
  mount(status(DIRECT))
  expect(screen.getByLabelText('Where the browser runs')).toBeTruthy()
  await ready(3)
  expect(calls.filter((c) => c.path === '/api/me/nodes')).toHaveLength(1)
  expect(
    within(screen.getByLabelText('Where the browser runs') as HTMLSelectElement).getAllByRole('option'),
  ).toHaveLength(3)
})

test('offers this server and the computers that serve a workspace, with what the computer sees', async () => {
  fakeFetch(
    nodesRoute([...NODES, node(4, 'No workspace', { workspaces: [] }), node(5, 'Unpaired', { confirmed: false })]),
  )
  mount(status(DIRECT))
  await ready(3)
  expect(options()).toEqual([
    'This server’s address',
    'Studio Mac, its network connection',
    'Desk PC, its network connection',
  ])
  expect(selector().value).toBe('server')
  expect(selector().disabled).toBe(false)
  const hint = screen.getByText(/Choose which connection websites see/)
  expect(hint.textContent).toMatch(/Changing this stops the browser until it is started again/)
  expect(screen.queryByText(/can see each site’s host and port/)).toBeNull()
})

test('what the chosen computer can see is said once a computer is the route', async () => {
  fakeFetch(nodesRoute(NODES))
  mount(status(ROUTED))
  await ready(3)
  const note = await screen.findByText(/can see each site’s host and port/)
  expect(note.textContent).toMatch(/unencrypted text/)
  expect(note.textContent).toMatch(/Local network addresses are blocked unless allowed there/)
})

test('the note shows as soon as a computer is picked, before it is confirmed, and describes the choice', async () => {
  fakeFetch(nodesRoute(NODES))
  mount(status(DIRECT))
  await ready(3)
  expect(screen.queryByText(/can see each site’s host and port/)).toBeNull()
  choose('2')
  const note = await screen.findByText(/can see each site’s host and port/)
  expect(selector().getAttribute('aria-describedby')).toBe(note.id)
})

test('sits beside the location choice and shows with the browser on this server only, or to turn a saved route off', async () => {
  fakeFetch(nodesRoute())
  const server = mount(status(DIRECT, SERVER))
  await ready(3)
  expect(screen.getByLabelText('Where the browser runs')).toBeTruthy()
  server.unmount()
  const elsewhere = mount(status(DIRECT, ON_COMPUTER))
  await screen.findByLabelText('Where the browser runs')
  expect(screen.queryByLabelText('Where browser traffic connects from')).toBeNull()
  elsewhere.unmount()
  mount(status(ROUTED, ON_COMPUTER))
  await ready(2)
  expect(selector().value).toBe('2')
})

test('with the browser on a computer, a saved route can only be turned off, never moved to another computer', async () => {
  const calls = fakeFetch({ ...nodesRoute(), 'PUT /api/me/browser/route': { body: status(DIRECT, ON_COMPUTER) } })
  mount(status(ROUTED, ON_COMPUTER))
  await ready(2)
  expect(options()).toEqual(['This server’s address', 'Studio Mac, its network connection'])
  expect(screen.queryByRole('option', { name: 'Desk PC, its network connection' })).toBeNull()
  expect(screen.queryByLabelText('Your password')).toBeNull()
  expect(putCalls(calls)).toHaveLength(0)
  choose('server')
  await waitFor(() => expect(putCalls(calls)).toHaveLength(1))
  expect(putCalls(calls)[0].body).toEqual({ node_id: null })
})

test('turning it on asks the password, sends it once, forgets it, and restarts the view', async () => {
  let release: () => void = () => {}
  const held = new Promise<void>((resolve) => {
    release = resolve
  })
  const calls = fakeFetch({
    ...nodesRoute(),
    'PUT /api/me/browser/route': async () => {
      await held
      return { body: status(ROUTED) }
    },
  })
  const { loaded, onInteractive } = mount(status(DIRECT))
  await ready(3)
  choose('3')
  expect(putCalls(calls)).toHaveLength(0)
  const submit = screen.getByRole('button', { name: 'Use this computer' }) as HTMLButtonElement
  expect(submit.disabled).toBe(true)
  expect(screen.getByText(/changes where its traffic comes from/)).toBeTruthy()
  fireEvent.change(field('Your password'), { target: { value: 'correct horse' } })
  await screen.findByLabelText('Second-step code')
  fireEvent.change(field('Second-step code'), { target: { value: ' 123456 ' } })
  fireEvent.click(submit)
  await waitFor(() => expect(putCalls(calls)).toHaveLength(1))
  expect(field('Your password').value).toBe('')
  expect(field('Second-step code').value).toBe('')
  expect(selector().disabled).toBe(true)
  expect(putCalls(calls)[0]).toMatchObject({
    path: '/api/me/browser/route',
    body: { node_id: 3, password: 'correct horse', code: '123456' },
  })
  release()
  await waitFor(() => expect(loaded.reload).toHaveBeenCalledTimes(1))
  expect(onInteractive).toHaveBeenCalledWith(false)
  expect(screen.queryByLabelText('Your password')).toBeNull()
})

test('a password alone is sent when there is no second step', async () => {
  const calls = fakeFetch({ ...nodesRoute(), 'PUT /api/me/browser/route': { body: status(ROUTED) } })
  mount(status(DIRECT))
  await ready(3)
  choose('2')
  fireEvent.change(field('Your password'), { target: { value: 'pw' } })
  fireEvent.submit(field('Your password').closest('form') as HTMLFormElement)
  await waitFor(() => expect(putCalls(calls)).toHaveLength(1))
  expect(putCalls(calls)[0].body).toEqual({ node_id: 2, password: 'pw' })
})

test('turning it off asks nothing and sends exactly a null', async () => {
  const calls = fakeFetch({ ...nodesRoute(), 'PUT /api/me/browser/route': { body: status(DIRECT) } })
  const { loaded } = mount(status(ROUTED))
  await ready(3)
  choose('server')
  await waitFor(() => expect(loaded.reload).toHaveBeenCalledTimes(1))
  expect(screen.queryByLabelText('Your password')).toBeNull()
  expect(putCalls(calls)[0].body).toEqual({ node_id: null })
})

test('cancelling forgets what was typed, choosing the same computer asks nothing, and choosing the server closes the step', async () => {
  const calls = fakeFetch(nodesRoute())
  mount(status(ROUTED))
  await ready(3)
  choose('3')
  fireEvent.change(field('Your password'), { target: { value: 'typed' } })
  await screen.findByLabelText('Second-step code')
  fireEvent.change(field('Second-step code'), { target: { value: '654321' } })
  fireEvent.click(screen.getByRole('button', { name: 'Cancel' }))
  expect(screen.queryByLabelText('Your password')).toBeNull()
  choose('3')
  await screen.findByLabelText('Second-step code')
  expect(field('Your password').value).toBe('')
  expect(field('Second-step code').value).toBe('')
  choose('2')
  expect(screen.queryByLabelText('Your password')).toBeNull()
  expect(putCalls(calls)).toHaveLength(0)
})

test('shows a routed browser and its computer by name, as text', async () => {
  const name = '<img src=x onerror=alert(1)> **Mac**'
  fakeFetch(nodesRoute([node(2, name)]))
  const { container } = mount(status({ ...ROUTED, name }))
  await ready(2)
  expect(
    screen.getByText(
      `The browser is set to connect through ${name}, so sites should see that computer’s network address instead of this server’s.`,
    ),
  ).toBeTruthy()
  expect(container.querySelector('img, strong')).toBeNull()
  expect(selector().value).toBe('2')
})

test('changing the choice while the step is open forgets what was typed, and backing out to the server sends nothing', async () => {
  const calls = fakeFetch(nodesRoute())
  mount(status(DIRECT))
  await ready(3)
  choose('3')
  fireEvent.change(field('Your password'), { target: { value: 'typed' } })
  await screen.findByLabelText('Second-step code')
  fireEvent.change(field('Second-step code'), { target: { value: '654321' } })
  choose('2')
  expect(field('Your password').value).toBe('')
  expect(field('Second-step code').value).toBe('')
  fireEvent.change(field('Your password'), { target: { value: 'typed again' } })
  choose('server')
  expect(screen.queryByLabelText('Your password')).toBeNull()
  choose('3')
  await screen.findByLabelText('Second-step code')
  expect(field('Your password').value).toBe('')
  expect(putCalls(calls)).toHaveLength(0)
})

test('a second turn-off while one is in flight sends nothing more', async () => {
  let release: () => void = () => {}
  const held = new Promise<void>((resolve) => {
    release = resolve
  })
  const calls = fakeFetch({
    ...nodesRoute(),
    'PUT /api/me/browser/route': async () => {
      await held
      return { body: status(DIRECT) }
    },
  })
  mount(status(ROUTED))
  await ready(3)
  choose('server')
  await waitFor(() => expect(putCalls(calls)).toHaveLength(1))
  choose('server')
  choose('server')
  expect(putCalls(calls)).toHaveLength(1)
  await act(async () => {
    release()
    await held
  })
})

test('the selector and an open step stay locked while the location is being changed', async () => {
  let release: () => void = () => {}
  const held = new Promise<void>((resolve) => {
    release = resolve
  })
  const calls = fakeFetch({
    ...nodesRoute(),
    'PUT /api/me/browser/location': async () => {
      await held
      return { body: status(DIRECT, ON_COMPUTER) }
    },
    'PUT /api/me/browser/route': { body: status(ROUTED) },
  })
  mount(status(DIRECT))
  await ready(3)
  const where = screen.getByLabelText('Where the browser runs')
  await within(where).findByRole('option', { name: 'Studio Mac' })
  choose('3')
  fireEvent.change(where, { target: { value: '2' } })
  const [locationPassword, routePassword] = screen.getAllByLabelText('Your password')
  const locationForm = locationPassword.closest('form') as HTMLFormElement
  const routeForm = routePassword.closest('form') as HTMLFormElement
  fireEvent.change(locationPassword, { target: { value: 'first' } })
  fireEvent.change(routePassword, { target: { value: 'second' } })
  fireEvent.click(within(locationForm).getByRole('button', { name: 'Use this computer' }))
  await waitFor(() => expect(putCalls(calls).map((c) => c.path)).toEqual(['/api/me/browser/location']))
  expect(selector().disabled).toBe(true)
  const routeSubmit = within(routeForm).getByRole('button', { name: 'Use this computer' }) as HTMLButtonElement
  expect(routeSubmit.disabled).toBe(true)
  fireEvent.submit(routeForm)
  expect(putCalls(calls).map((c) => c.path)).toEqual(['/api/me/browser/location'])
  await act(async () => {
    release()
    await held
  })
})

test('a failed list of computers says so and can be tried again', async () => {
  let count = 0
  const calls = fakeFetch({
    'GET /api/me/nodes': () => {
      count += 1
      return count === 1 ? { status: 500, body: { code: 'internal' } } : { body: { nodes: NODES, workspaces_off: [] } }
    },
  })
  mount(status(DIRECT))
  await screen.findByText('Your computers couldn’t be listed, so none can be offered here.')
  expect(options()).toEqual(['This server’s address'])
  fireEvent.click(screen.getByRole('button', { name: 'Try again' }))
  await ready(3)
  expect(calls.filter((c) => c.path === '/api/me/nodes')).toHaveLength(2)
  expect(screen.queryByText('Your computers couldn’t be listed, so none can be offered here.')).toBeNull()
})

test('a list of computers that arrives after a newer login is not used, and is asked for again', async () => {
  const key = 'taskto:login'
  const before = window.localStorage.getItem(key)
  rememberLogin(1, 'first-login', 1)
  try {
    let release: () => void = () => {}
    const held = new Promise<void>((resolve) => {
      release = resolve
    })
    let asked = 0
    const calls = fakeFetch({
      'GET /api/me/nodes': async () => {
        asked += 1
        if (asked > 1) return { body: { nodes: NODES, workspaces_off: [] } }
        await held
        return { body: { nodes: [node(7, 'Stale PC')], workspaces_off: [] } }
      },
    })
    mount(status(DIRECT))
    await waitFor(() => expect(calls.filter((c) => c.path === '/api/me/nodes')).toHaveLength(1))
    expect(rememberLogin(1, 'second-login', 2)).toBe('ok')
    await act(async () => {
      release()
      await held
    })
    await ready(3)
    expect(options()).toEqual([
      'This server’s address',
      'Studio Mac, its network connection',
      'Desk PC, its network connection',
    ])
    expect(screen.queryByText(/Stale PC/)).toBeNull()
  } finally {
    if (before === null) window.localStorage.removeItem(key)
    else window.localStorage.setItem(key, before)
  }
})

test('two lists in a row that arrive after a newer login are each asked for again', async () => {
  const key = 'taskto:login'
  const before = window.localStorage.getItem(key)
  rememberLogin(1, 'first-login', 1)
  try {
    const releases: (() => void)[] = []
    let asked = 0
    const calls = fakeFetch({
      'GET /api/me/nodes': async () => {
        asked += 1
        if (asked > 2) return { body: { nodes: NODES, workspaces_off: [] } }
        await new Promise<void>((resolve) => releases.push(resolve))
        return { body: { nodes: [node(7, 'Stale PC')], workspaces_off: [] } }
      },
    })
    mount(status(DIRECT))
    await waitFor(() => expect(releases).toHaveLength(1))
    expect(rememberLogin(1, 'second-login', 2)).toBe('ok')
    await act(async () => releases[0]())
    await waitFor(() => expect(releases).toHaveLength(2))
    expect(rememberLogin(1, 'third-login', 3)).toBe('ok')
    await act(async () => releases[1]())
    await ready(3)
    expect(calls.filter((c) => c.path === '/api/me/nodes')).toHaveLength(3)
    expect(screen.queryByText(/Stale PC/)).toBeNull()
  } finally {
    if (before === null) window.localStorage.removeItem(key)
    else window.localStorage.setItem(key, before)
  }
})

const STATES: [string, BrowserRouteStatus, ComputerNode[], string, boolean][] = [
  [
    'offline',
    { state: 'offline', node_id: 2, name: 'Studio Mac', available: true },
    NODES,
    'Studio Mac isn’t connected, so the browser won’t start, and never falls back to this server’s address. Choose this server’s address to turn this off.',
    false,
  ],
  [
    'gone',
    { state: 'gone', node_id: 9, available: true },
    NODES,
    'The computer was removed, so the browser won’t start. Choose this server’s address, or another computer.',
    false,
  ],
  [
    'unavailable on the server',
    { state: 'direct', available: false },
    NODES,
    'This server can’t use a computer’s connection right now. Ask the server operator for help.',
    true,
  ],
  [
    'no computer serving',
    DIRECT,
    [node(4, 'No workspace', { workspaces: [] })],
    'None of your computers is available to a workspace. Pair one in Settings → Your computers to use its connection.',
    false,
  ],
  [
    'a chosen computer that cannot do it',
    { ...ROUTED, available: false },
    NODES,
    'The browser can’t connect through Studio Mac: the server may not support it, or taskto.ai there may need an update. It won’t use the server’s address instead.',
    false,
  ],
]

test.each(STATES)('says why, for a route that is %s', async (_, route, nodes, text, disabled) => {
  fakeFetch(nodesRoute(nodes))
  mount(status(route))
  expect(await screen.findByText(text)).toBeTruthy()
  expect(selector().disabled).toBe(disabled)
})

test('a route that is not available can still be turned off, and a removed computer is kept as the choice', async () => {
  const calls = fakeFetch({ ...nodesRoute(), 'PUT /api/me/browser/route': { body: status(DIRECT) } })
  mount(status({ state: 'gone', node_id: 9, available: false }))
  await ready(4)
  expect(selector().value).toBe('9')
  expect(
    screen.getByRole('option', { name: 'A computer that is no longer available, its network connection' }),
  ).toBeTruthy()
  expect(selector().disabled).toBe(false)
  choose('server')
  await waitFor(() => expect(putCalls(calls)).toHaveLength(1))
  expect(putCalls(calls)[0].body).toEqual({ node_id: null })
})

test('warns before choosing a computer that is offline, and still lets it be chosen', async () => {
  fakeFetch(nodesRoute([node(2, 'Studio Mac', { online: false }), node(3, 'Desk PC')]))
  mount(status(DIRECT))
  await ready(3)
  choose('3')
  expect(screen.queryByText(/isn’t connected now/)).toBeNull()
  choose('2')
  expect(
    screen.getByText(
      'That computer isn’t connected now. You can choose it, but the browser won’t start until it is back.',
    ),
  ).toBeTruthy()
  expect((screen.getByRole('button', { name: 'Use this computer' }) as HTMLButtonElement).disabled).toBe(true)
})

const REFUSALS: [number, string, string][] = [
  [400, 'current_password_required', 'Enter your current password.'],
  [403, 'wrong_password', 'The current password is wrong.'],
  [
    403,
    'wrong_two_factor_code',
    'That code is wrong, or it was already used. Wait for the next code in your app, or use a recovery code.',
  ],
  [404, 'node_not_found', 'That computer isn’t one of yours, or it isn’t paired any more.'],
  [
    503,
    'browser_route_unavailable',
    'This server can’t send the agent browser through your computer now. If you were changing the setting, nothing was changed.',
  ],
  [
    409,
    'browser_route_node_gone',
    'The computer your agent browser is set to browse through is no longer available. Choose this server or another computer.',
  ],
  [
    503,
    'browser_route_node_offline',
    'The computer your agent browser browses through isn’t connected: check that it is on and online.',
  ],
  [503, 'browser_busy', 'Too many browsers are open on this server: try again in a few minutes.'],
  [403, 'token_refused', 'Access tokens can’t be used here: this needs a browser sign-in.'],
]

test.each(REFUSALS)('a refusal %i %s is shown translated and keeps the choice', async (httpStatus, code, text) => {
  fakeFetch({
    ...nodesRoute(),
    'PUT /api/me/browser/route': { status: httpStatus, body: { error: 'raw server text', code } },
  })
  const { loaded } = mount(status(DIRECT))
  await ready(3)
  choose('3')
  fireEvent.change(field('Your password'), { target: { value: 'nope' } })
  fireEvent.click(screen.getByRole('button', { name: 'Use this computer' }))
  expect(await screen.findByText(text)).toBeTruthy()
  expect(screen.queryByText('raw server text')).toBeNull()
  expect(field('Your password').value).toBe('')
  if (httpStatus < 500) expect(loaded.reload).not.toHaveBeenCalled()
  else await waitFor(() => expect(loaded.reload).toHaveBeenCalledTimes(1))
})

test('every code the route answers has a text in both languages, and so has each line of the control', () => {
  const english: Record<string, unknown> = en.errors
  const portuguese: Record<string, unknown> = ptBR.errors
  for (const code of [...REFUSALS.map(([, c]) => c), 'not_logged_in']) {
    expect(english[code], code).toBeTruthy()
    expect(portuguese[code], code).toBeTruthy()
  }
  expect(Object.keys(ptBR.browser.route).sort()).toEqual(Object.keys(en.browser.route).sort())
})

test('a refusal that needs no reload is not lost when the panel reads the status again', async () => {
  const calls = fakeFetch({
    ...nodesRoute(),
    'GET /api/me/browser': { body: status(DIRECT) },
    'PUT /api/me/browser/route': { status: 503, body: { code: 'browser_route_unavailable' } },
  })
  render(<Loading />)
  await screen.findByLabelText('Where browser traffic connects from')
  await ready(3)
  choose('3')
  fireEvent.change(field('Your password'), { target: { value: 'nope' } })
  fireEvent.click(screen.getByRole('button', { name: 'Use this computer' }))
  await waitFor(() => expect(calls.filter((c) => c.path === '/api/me/browser')).toHaveLength(2))
  await act(async () => {})
  expect(await screen.findByText(/If you were changing the setting/)).toBeTruthy()
})

test('an answer without a known code, or no answer at all, never shows the server text', async () => {
  const answers: Array<() => { status: number; body: unknown }> = [
    () => ({ status: 502, body: { error: 'raw gateway text' } }),
    () => {
      throw new TypeError('raw network text')
    },
  ]
  for (const answer of answers) {
    fakeFetch({ ...nodesRoute(), 'PUT /api/me/browser/route': answer })
    const { unmount } = mount(status(DIRECT))
    await ready(3)
    choose('3')
    fireEvent.change(field('Your password'), { target: { value: 'nope' } })
    fireEvent.click(screen.getByRole('button', { name: 'Use this computer' }))
    await screen.findByRole('alert')
    expect(screen.queryByText(/raw (gateway|network) text/)).toBeNull()
    unmount()
  }
  expect(en.errors.http).toBeTruthy()
})

test.each([
  ['direct', DIRECT],
  ['routed', ROUTED],
])(
  'a step opened for a computer is dropped, and locked meanwhile, when the browser moves to a computer (%s)',
  async (_, route) => {
    let current = status(route, SERVER)
    let gate: Promise<void> = Promise.resolve()
    const calls = fakeFetch({
      ...nodesRoute(),
      'GET /api/me/browser': async () => {
        await gate
        return { body: current }
      },
      'PUT /api/me/browser/location': (call) => {
        current = status(route, (call.body as { node_id: number | null }).node_id === null ? SERVER : ON_COMPUTER)
        return { body: current }
      },
      'PUT /api/me/browser/route': { body: status(ROUTED, ON_COMPUTER) },
    })
    render(<Loading />)
    await ready(3)
    const where = screen.getByLabelText('Where the browser runs')
    await within(where).findByRole('option', { name: 'Studio Mac' })
    choose('3')
    fireEvent.change(where, { target: { value: '2' } })
    const [locationPassword, routePassword] = screen.getAllByLabelText('Your password')
    const locationForm = locationPassword.closest('form') as HTMLFormElement
    const routeForm = routePassword.closest('form') as HTMLFormElement
    fireEvent.change(locationPassword, { target: { value: 'first' } })
    fireEvent.change(routePassword, { target: { value: 'second' } })
    let release: () => void = () => {}
    gate = new Promise<void>((resolve) => {
      release = resolve
    })
    fireEvent.click(within(locationForm).getByRole('button', { name: 'Use this computer' }))
    await waitFor(() => expect(calls.filter((c) => c.path === '/api/me/browser')).toHaveLength(2))
    const submit = within(routeForm).getByRole('button', { name: 'Use this computer' }) as HTMLButtonElement
    expect(submit.disabled).toBe(true)
    fireEvent.submit(routeForm)
    expect(putCalls(calls).map((c) => c.path)).toEqual(['/api/me/browser/location'])
    await act(async () => release())
    await waitFor(() => expect(screen.queryByLabelText('Your password')).toBeNull())
    expect(putCalls(calls).map((c) => c.path)).toEqual(['/api/me/browser/location'])
    if (route.state === 'routed') {
      expect(options()).toEqual(['This server’s address', 'Studio Mac, its network connection'])
      expect(selector().value).toBe('2')
    }
    fireEvent.change(where, { target: { value: 'server' } })
    await ready(3)
    expect(screen.queryByLabelText('Your password')).toBeNull()
    choose('3')
    await screen.findByLabelText('Second-step code')
    expect(field('Your password').value).toBe('')
    expect(field('Second-step code').value).toBe('')
  },
)

test('a failed list of computers that comes after a newer login of the same account shows nothing and is asked for again', async () => {
  const key = 'taskto:login'
  const before = window.localStorage.getItem(key)
  rememberLogin(1, 'first-login', 1)
  try {
    let release: () => void = () => {}
    const held = new Promise<void>((resolve) => {
      release = resolve
    })
    let asked = 0
    const calls = fakeFetch({
      'GET /api/me/nodes': async () => {
        asked += 1
        if (asked > 1) return { body: { nodes: NODES, workspaces_off: [] } }
        await held
        return { status: 500, body: { code: 'internal' } }
      },
    })
    mount(status(DIRECT))
    await waitFor(() => expect(calls.filter((c) => c.path === '/api/me/nodes')).toHaveLength(1))
    expect(rememberLogin(1, 'second-login', 2)).toBe('ok')
    await act(async () => {
      release()
      await held
    })
    await ready(3)
    expect(screen.queryByText('Your computers couldn’t be listed, so none can be offered here.')).toBeNull()
    expect(screen.queryByRole('button', { name: 'Try again' })).toBeNull()
    expect(screen.queryByText(/None of your computers is serving a workspace/)).toBeNull()
  } finally {
    if (before === null) window.localStorage.removeItem(key)
    else window.localStorage.setItem(key, before)
  }
})

const PT_STATES: [string, BrowserRouteStatus, ComputerNode[], keyof typeof ptBR.browser.route, boolean][] = [
  ['routed', ROUTED, NODES, 'routed', false],
  ['offline', { state: 'offline', node_id: 2, name: 'Studio Mac', available: true }, NODES, 'offline', false],
  ['unavailable', { state: 'direct', available: false }, NODES, 'unavailable', false],
  ['no computer serving', DIRECT, [node(4, 'No workspace', { workspaces: [] })], 'noComputer', false],
  ['a chosen computer that cannot do it', { ...ROUTED, available: false }, NODES, 'cannotNow', false],
  [
    'a target that is offline',
    DIRECT,
    [node(2, 'Studio Mac', { online: false }), node(3, 'Desk PC')],
    'targetOffline',
    true,
  ],
]

test.each(PT_STATES)('says the %s state in Portuguese', async (_, route, nodes, key, pick) => {
  await setPreferences({ user: 'pt-BR' })
  try {
    fakeFetch(nodesRoute(nodes))
    mount(status(route))
    const chooser = (await screen.findByLabelText(ptBR.browser.route.label)) as HTMLSelectElement
    if (pick) {
      await waitFor(() => expect(within(chooser).getAllByRole('option')).toHaveLength(3))
      fireEvent.change(chooser, { target: { value: '2' } })
    }
    expect(await screen.findByText(ptBR.browser.route[key].replace('{name}', 'Studio Mac'))).toBeTruthy()
  } finally {
    await setPreferences({ user: null })
  }
})

test('says each state in the language of the person', async () => {
  await setPreferences({ user: 'pt-BR' })
  try {
    fakeFetch(nodesRoute())
    mount(status({ state: 'gone', node_id: 9, available: true }))
    expect(await screen.findByText(ptBR.browser.route.gone)).toBeTruthy()
    expect(screen.getByText(ptBR.browser.route.label)).toBeTruthy()
  } finally {
    await setPreferences({ user: null })
  }
})

test('a late refusal after the login changed shows nothing and reads nothing', async () => {
  let release: () => void = () => {}
  const held = new Promise<void>((resolve) => {
    release = resolve
  })
  const calls = fakeFetch({
    ...nodesRoute(),
    'PUT /api/me/browser/route': async () => {
      await held
      return { status: 503, body: { code: 'browser_route_unavailable' } }
    },
  })
  const { loaded } = mount(status(DIRECT))
  await ready(3)
  choose('3')
  fireEvent.change(field('Your password'), { target: { value: 'nope' } })
  fireEvent.click(screen.getByRole('button', { name: 'Use this computer' }))
  await waitFor(() => expect(putCalls(calls)).toHaveLength(1))
  act(() => {
    resetSession()
    beginSession(2)
  })
  release()
  await act(async () => {
    await held
  })
  expect(screen.queryByText(/If you were changing the setting/)).toBeNull()
  expect(loaded.reload).not.toHaveBeenCalled()
})

test('an answer that comes after a newer login of the same account is not used, and the status is read again once', async () => {
  const key = 'taskto:login'
  const before = window.localStorage.getItem(key)
  rememberLogin(1, 'first-login', 1)
  try {
    let release: () => void = () => {}
    const held = new Promise<void>((resolve) => {
      release = resolve
    })
    const calls = fakeFetch({
      ...nodesRoute(),
      'PUT /api/me/browser/route': async () => {
        await held
        return { body: status(DIRECT) }
      },
    })
    const { loaded, onInteractive } = mount(status(ROUTED))
    await ready(3)
    choose('server')
    await waitFor(() => expect(putCalls(calls)).toHaveLength(1))
    expect(rememberLogin(1, 'second-login', 2)).toBe('ok')
    await act(async () => {
      release()
      await held
    })
    expect(onInteractive).not.toHaveBeenCalled()
    expect(loaded.reload).toHaveBeenCalledTimes(1)
  } finally {
    if (before === null) window.localStorage.removeItem(key)
    else window.localStorage.setItem(key, before)
  }
})

test('drops an answer after the login changed', async () => {
  let release: () => void = () => {}
  const held = new Promise<void>((resolve) => {
    release = resolve
  })
  const calls = fakeFetch({
    ...nodesRoute(),
    'PUT /api/me/browser/route': async () => {
      await held
      return { body: status(DIRECT) }
    },
  })
  const { loaded, onInteractive } = mount(status(ROUTED))
  await ready(3)
  choose('server')
  await waitFor(() => expect(putCalls(calls)).toHaveLength(1))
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
