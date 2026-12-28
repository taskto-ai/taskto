// @vitest-environment jsdom

import { act, cleanup, render, screen, waitFor, within } from '@testing-library/react'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'
import type { ComputerNode, Me, NodeActivity, Workspace } from '../api'
import { setPreferences } from '../i18n'
import { endSession } from '../session'
import { type Call, fakeFetch } from '../test/fakes'
import { ACTIVITY_DEADLINE_MS, ACTIVITY_POLL_MS } from './ComputerActivity'
import { SettingsPage } from './SettingsPage'

const home: Workspace = { id: 1, name: 'Home', role: 'member' }
const me: Me = {
  user: { id: 1, email: 'owner@example.com', name: 'Owner' },
  workspaces: [home],
  can_create_workspace: false,
  has_password: true,
  password_login: true,
  is_operator: false,
  computers: true,
}

const node: ComputerNode = {
  id: 7,
  name: 'Studio laptop',
  os: 'linux',
  version: '1.2.3',
  address: '192.0.2.9',
  phrase: 'amber moon pine',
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

type Report = NonNullable<NodeActivity['report']>

const path = '/api/me/nodes/7/activity'
const reported = (over: Partial<Report> = {}): NodeActivity => ({
  state: 'reported',
  report: { paused: false, refuses: false, restricted: false, app: false, version: '1.2.3', running: [], ...over },
})
const asked = (calls: Call[], p = path) => calls.filter((c) => c.path === p).length

let visibility: DocumentVisibilityState = 'visible'
const look = (now: DocumentVisibilityState) => {
  visibility = now
  document.dispatchEvent(new Event('visibilitychange'))
}

beforeEach(() => {
  visibility = 'visible'
  vi.spyOn(document, 'visibilityState', 'get').mockImplementation(() => visibility)
  window.history.replaceState(null, '', '/')
  localStorage.clear()
  sessionStorage.clear()
})
afterEach(async () => {
  cleanup()
  endSession()
  await setPreferences({ user: null })
  vi.useRealTimers()
  vi.restoreAllMocks()
  vi.unstubAllGlobals()
})

type Reply = { status?: number; body?: unknown }
const never = () => new Promise<Reply>(() => {})
const busy = () => ({ body: reported({ running: [{ kind: 'turn', name: 'codex', since: null }] }) })
const open = (calls: Call[]) => calls.filter((c) => c.path === path && !c.signal?.aborted).length

function show(activity: () => Reply | Promise<Reply>, nodes: () => ComputerNode[] = () => [node]) {
  const calls = fakeFetch({
    'GET /api/me/nodes': () => ({ body: { nodes: nodes(), workspaces_off: [] } }),
    'GET /api/me/jobs': { body: { jobs: [] } },
    [`GET ${path}`]: activity,
  })
  render(<SettingsPage me={me} workspace={home} tab="computers" />)
  return calls
}

test('a paused computer says so, says the pause is changed only at the computer, and offers no button for it', async () => {
  show(() => ({ body: reported({ paused: true }) }))
  await screen.findByText('Paused')
  expect(screen.getByText(/A pause starts and ends only at the computer itself/)).toBeTruthy()
  expect(screen.queryByRole('button', { name: /pause|resume/i })).toBeNull()
})

test('a computer that refuses new work says so, and is not shown as paused', async () => {
  show(() => ({ body: reported({ refuses: true }) }))
  await screen.findByText('Refuses new work')
  expect(
    screen.getByText(/can act as an administrator, that couldn’t be checked, or what it can do as root/),
  ).toBeTruthy()
  expect(screen.queryByText('Paused')).toBeNull()
})

test.each([
  ['en', 'Restricted', /Agents ask you before they run a command or change anything, except for reading files/],
  [
    'pt-BR',
    'Restrito',
    /Os agentes perguntam a você antes de executar um comando ou mudar algo, exceto para ler arquivos/,
  ],
])('in %s a computer in restricted mode says what that means', async (user, badge, help) => {
  await setPreferences({ user })
  show(() => ({ body: reported({ restricted: true }) }))
  await screen.findByText(badge)
  expect(screen.getByText(help)).toBeTruthy()
})

test('an idle computer says that nothing runs, and nothing about a pause or the app', async () => {
  show(() => ({ body: reported() }))
  await screen.findByText('Nothing is running.')
  expect(screen.queryByText('Refuses new work')).toBeNull()
  expect(screen.queryByText('Restricted')).toBeNull()
  expect(screen.queryByText('Paused')).toBeNull()
  expect(screen.queryByText(/desktop app/)).toBeNull()
})

test('a busy computer lists each kind with its name and start, and that the desktop app runs it', async () => {
  show(() => ({
    body: reported({
      app: true,
      version: '1.4.0',
      running: [
        { kind: 'turn', name: 'claude', since: '2026-12-03T10:00:00Z' },
        { kind: 'turn', name: 'claude', since: '2026-12-03T10:00:00Z' },
        { kind: 'job', name: '', since: '2026-12-03T10:00:00Z' },
        { kind: 'terminal', name: 'shell', since: '2026-12-03T10:00:00Z' },
        { kind: 'browser', name: 'personal', since: null },
        { kind: 'sign_in', name: 'newcli', since: null },
      ],
    }),
  }))
  const list = await screen.findByRole('list', { name: 'Running on Studio laptop' })
  const rows = within(list)
    .getAllByRole('listitem')
    .map((li) => li.textContent ?? '')
  expect(rows).toHaveLength(6)
  expect(rows[0]).toMatch(/Agent reply.*Claude Code.*Started .*2026/)
  expect(rows[2]).toMatch(/Background job.*Started/)
  expect(rows[3]).toMatch(/Terminal.*Shell.*Started/)
  expect(rows[4]).toMatch(/Browser.*Personal/)
  expect(rows[4]).not.toMatch(/Started/)
  expect(rows[5]).toMatch(/Sign-in.*newcli/)
  expect(screen.getByText('Run by the desktop app, version 1.4.0')).toBeTruthy()
  expect(screen.queryByText('Nothing is running.')).toBeNull()
})

test('an older computer reads as not reporting, never as idle', async () => {
  show(() => ({ body: { state: 'not_reported', report: null } }))
  await screen.findByText(/doesn’t report what it is doing/)
  expect(screen.queryByText('Nothing is running.')).toBeNull()
})

test('an offline computer is not asked and shows no error', async () => {
  const calls = show(
    () => ({ body: { state: 'offline', report: null } }),
    () => [{ ...node, online: false }],
  )
  await screen.findByText('Offline')
  expect(asked(calls)).toBe(0)
  expect(screen.queryByRole('alert')).toBeNull()
  expect(screen.queryByText('Nothing is running.')).toBeNull()
})

test('a computer that went offline since the list was read is shown as offline', async () => {
  let online = true
  const calls = show(
    () => {
      online = false
      return { body: { state: 'offline', report: null } }
    },
    () => [{ ...node, online }],
  )
  await screen.findByText('Offline')
  expect(asked(calls)).toBe(1)
  expect(asked(calls, '/api/me/nodes')).toBe(2)
})

test('a failed refresh takes away what was running instead of leaving it on screen', async () => {
  vi.useFakeTimers({ shouldAdvanceTime: true })
  let reply: { status?: number; body?: unknown } = {
    body: reported({ running: [{ kind: 'turn', name: 'codex', since: null }] }),
  }
  show(() => reply)
  await screen.findByText('Codex')
  reply = { status: 500, body: { error: 'x', code: 'internal' } }
  await act(() => vi.advanceTimersByTimeAsync(ACTIVITY_POLL_MS))
  await screen.findByText('Couldn’t read what this computer is doing.')
  expect(screen.queryByText('Codex')).toBeNull()
  reply = { body: { state: 'unanswered', report: null } }
  await act(() => vi.advanceTimersByTimeAsync(ACTIVITY_POLL_MS))
  expect(screen.getByText('Couldn’t read what this computer is doing.')).toBeTruthy()
})

test('the computer is asked again only while the tab is visible', async () => {
  vi.useFakeTimers({ shouldAdvanceTime: true })
  const calls = show(() => ({ body: reported() }))
  await screen.findByText('Nothing is running.')
  expect(asked(calls)).toBe(1)
  await act(() => vi.advanceTimersByTimeAsync(ACTIVITY_POLL_MS))
  expect(asked(calls)).toBe(2)
  look('hidden')
  await act(() => vi.advanceTimersByTimeAsync(5 * ACTIVITY_POLL_MS))
  expect(asked(calls)).toBe(2)
  look('visible')
  await waitFor(() => expect(asked(calls)).toBe(3))
})

test('a request that never answers is cancelled at its deadline and takes away what was running', async () => {
  vi.useFakeTimers({ shouldAdvanceTime: true })
  let reply: () => Reply | Promise<Reply> = busy
  const calls = show(() => reply())
  await screen.findByText('Codex')
  reply = never
  await act(() => vi.advanceTimersByTimeAsync(ACTIVITY_POLL_MS))
  expect(asked(calls)).toBe(2)
  expect(calls.at(-1)?.signal?.aborted).toBe(false)
  await act(() => vi.advanceTimersByTimeAsync(ACTIVITY_DEADLINE_MS))
  expect(screen.getByText('Couldn’t read what this computer is doing.')).toBeTruthy()
  expect(screen.queryByText('Codex')).toBeNull()
  expect(calls.at(-1)?.signal?.aborted).toBe(true)
  reply = busy
  await act(() => vi.advanceTimersByTimeAsync(ACTIVITY_POLL_MS))
  expect(screen.getByText('Codex')).toBeTruthy()
})

test('answers slower than the interval never pile up, and a late one is not shown', async () => {
  vi.useFakeTimers({ shouldAdvanceTime: true })
  const slow = () =>
    new Promise<Reply>((resolve) => {
      setTimeout(() => resolve(busy()), ACTIVITY_POLL_MS + 2_000)
    })
  const calls = show(slow)
  await waitFor(() => expect(asked(calls)).toBe(1))
  await act(() => vi.advanceTimersByTimeAsync(ACTIVITY_DEADLINE_MS))
  for (let second = 0; second < 60; second++) {
    await act(() => vi.advanceTimersByTimeAsync(1_000))
    expect(open(calls)).toBeLessThanOrEqual(1)
    expect(screen.getByText('Couldn’t read what this computer is doing.')).toBeTruthy()
    expect(screen.queryByText('Codex')).toBeNull()
  }
  expect(asked(calls)).toBeGreaterThan(5)
})

test('hiding the tab cancels the open request, clears the old report and shows no failure', async () => {
  vi.useFakeTimers({ shouldAdvanceTime: true })
  let reply: () => Reply | Promise<Reply> = busy
  const calls = show(() => reply())
  await screen.findByText('Codex')
  reply = never
  await act(() => vi.advanceTimersByTimeAsync(ACTIVITY_POLL_MS))
  await act(async () => look('hidden'))
  expect(calls.at(-1)?.signal?.aborted).toBe(true)
  await act(() => vi.advanceTimersByTimeAsync(ACTIVITY_DEADLINE_MS))
  await act(async () => look('visible'))
  expect(asked(calls)).toBe(3)
  expect(screen.queryByText('Codex')).toBeNull()
  expect(screen.queryByText('Couldn’t read what this computer is doing.')).toBeNull()
})

test('a tab shown again just before the next tick still has one request open', async () => {
  vi.useFakeTimers({ shouldAdvanceTime: true })
  const calls = show(never)
  await waitFor(() => expect(asked(calls)).toBe(1))
  await act(async () => look('hidden'))
  await act(() => vi.advanceTimersByTimeAsync(ACTIVITY_POLL_MS - 2_000))
  await act(async () => look('visible'))
  expect(asked(calls)).toBe(2)
  await act(() => vi.advanceTimersByTimeAsync(4_000))
  expect(asked(calls)).toBe(2)
  expect(open(calls)).toBe(1)
})

test('leaving the page cancels the open request and asks no more', async () => {
  vi.useFakeTimers({ shouldAdvanceTime: true })
  const calls = show(never)
  await waitFor(() => expect(asked(calls)).toBe(1))
  cleanup()
  expect(calls.find((c) => c.path === path)?.signal?.aborted).toBe(true)
  await act(() => vi.advanceTimersByTimeAsync(3 * ACTIVITY_POLL_MS))
  expect(asked(calls)).toBe(1)
})

test('a computer waiting to be accepted is not asked', async () => {
  const calls = show(
    () => ({ body: reported() }),
    () => [{ ...node, confirmed: false }],
  )
  await screen.findByText('Studio laptop')
  expect(asked(calls)).toBe(0)
})

test('the states are translated', async () => {
  await setPreferences({ user: 'pt-BR' })
  show(() => ({ body: reported({ paused: true, running: [{ kind: 'turn', name: 'grok', since: null }] }) }))
  await screen.findByText('Em pausa')
  expect(screen.getByRole('list', { name: 'Rodando em Studio laptop' }).textContent).toMatch(
    /Resposta do agente.*Grok Build/,
  )
})
