// @vitest-environment jsdom

import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { useState } from 'react'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'
import type { BrowserRouteStatus, BrowserState, BrowserStatus, ComputerNode, BrowserLocation as Location } from '../api'
import en from '../i18n/locales/en.json'
import ptBR from '../i18n/locales/pt-BR.json'
import { beginSession, resetSession } from '../session'
import { fakeFetch } from '../test/fakes'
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
  created_at: '2026-12-01T10:00:00.000Z',
  confirmed: true,
  workspaces: [1],
  online: true,
  last_seen_at: null,
  last_address: null,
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
  loaded: { data: BrowserStatus | undefined; error: string | null; reload: () => void; loading: boolean }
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

function mount(data: BrowserStatus | undefined, computers = true) {
  const loaded = { data, error: null, reload: vi.fn(), loading: false }
  const onInteractive = vi.fn()
  const view = render(<Host loaded={loaded} onInteractive={onInteractive} computers={computers} />)
  return { loaded, onInteractive, ...view }
}

const nodesRoute = (nodes: ComputerNode[] = NODES) => ({ 'GET /api/me/nodes': { body: { nodes, workspaces_off: [] } } })
const selector = () => screen.getByLabelText('The agent browser connects from') as HTMLSelectElement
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
  expect(screen.queryByLabelText('The agent browser connects from')).toBeNull()
  off.unmount()
  mount(status(undefined))
  await act(async () => {})
  expect(screen.queryByLabelText('The agent browser connects from')).toBeNull()
  expect(calls.filter((c) => c.path === '/api/me/nodes')).toHaveLength(1)
})

test('offers this server and the computers that serve a workspace, with what the computer sees', async () => {
  fakeFetch(
    nodesRoute([...NODES, node(4, 'No workspace', { workspaces: [] }), node(5, 'Unpaired', { confirmed: false })]),
  )
  mount(status(DIRECT))
  await ready(3)
  expect(options()).toEqual([
    "This server's address",
    'Studio Mac, your home connection',
    'Desk PC, your home connection',
  ])
  expect(selector().value).toBe('server')
  expect(selector().disabled).toBe(false)
  const hint = screen.getByText(/sees the host and port of every site/)
  expect(hint.textContent).toMatch(/plain text/)
  expect(hint.textContent).toMatch(/local network/)
  expect(hint.textContent).toMatch(/restarts/)
})

test('sits beside the location choice and shows with the browser on this server only, or to turn a saved route off', async () => {
  fakeFetch(nodesRoute())
  const server = mount(status(DIRECT, SERVER))
  await ready(3)
  expect(screen.getByLabelText('The agent browser runs on')).toBeTruthy()
  server.unmount()
  const elsewhere = mount(status(DIRECT, ON_COMPUTER))
  await screen.findByLabelText('The agent browser runs on')
  expect(screen.queryByLabelText('The agent browser connects from')).toBeNull()
  elsewhere.unmount()
  mount(status(ROUTED, ON_COMPUTER))
  await ready(3)
  expect(selector().value).toBe('2')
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
  fireEvent.change(field('Second-step code'), { target: { value: ' 123456 ' } })
  fireEvent.click(submit)
  await waitFor(() => expect(putCalls(calls)).toHaveLength(1))
  expect(field('Your password').value).toBe('')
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
  fireEvent.click(screen.getByRole('button', { name: 'Cancel' }))
  expect(screen.queryByLabelText('Your password')).toBeNull()
  choose('3')
  expect(field('Your password').value).toBe('')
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
      `The browser is set to connect through ${name}, so sites should see that home address instead of this server's.`,
    ),
  ).toBeTruthy()
  expect(container.querySelector('img, strong')).toBeNull()
  expect(selector().value).toBe('2')
})

const STATES: [string, BrowserRouteStatus, ComputerNode[], string, boolean][] = [
  [
    'offline',
    { state: 'offline', node_id: 2, name: 'Studio Mac', available: true },
    NODES,
    "Studio Mac isn't connected, so the browser won't start until it is back. It never starts from this server's address while this is set. Choose this server's address to turn it off.",
    false,
  ],
  [
    'gone',
    { state: 'gone', node_id: 9, available: true },
    NODES,
    "The computer was removed, so the browser won't start. Choose this server's address, or another computer.",
    false,
  ],
  [
    'unavailable on the server',
    { state: 'direct', available: false },
    NODES,
    "This server can't send the browser through a computer now. The operator may not have turned it on, or the browser's worker can't do it.",
    true,
  ],
  [
    'no computer serving',
    DIRECT,
    [node(4, 'No workspace', { workspaces: [] })],
    'None of your computers is serving a workspace. Pair one in Settings, under Computers, and it will be offered here.',
    false,
  ],
  [
    'a chosen computer that cannot do it',
    { ...ROUTED, available: false },
    NODES,
    "The browser can't start through Studio Mac now: this server can't do it, or that computer's taskto is too old to offer its home connection. It won't start from this server's address instead.",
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
    screen.getByRole('option', { name: 'A computer that is no longer available, your home connection' }),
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
  expect(screen.queryByText(/isn't connected now/)).toBeNull()
  choose('2')
  expect(
    screen.getByText(
      "That computer isn't connected now. You can choose it, but the browser won't start until it is back.",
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
  [404, 'node_not_found', "That computer isn't one of yours, or it isn't paired any more."],
  [
    503,
    'browser_route_unavailable',
    "This server can't send the agent browser through your computer now. If you were changing the setting, nothing was changed.",
  ],
  [
    409,
    'browser_route_node_gone',
    'The computer your agent browser is set to browse through is no longer available. Choose this server or another computer.',
  ],
  [
    503,
    'browser_route_node_offline',
    "The computer your agent browser browses through isn't connected: check that it is on and online.",
  ],
  [503, 'browser_busy', 'Too many browsers are open on this server: try again in a few minutes.'],
  [403, 'token_refused', "Access tokens can't be used here: this needs a login in the browser."],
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
