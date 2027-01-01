// @vitest-environment jsdom

import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'
import type { HomeView, Me } from '../api'
import type { KnowledgeRecentFile } from '../api.gen'
import { rememberViewed } from '../knowledge/viewed'
import { beginSession, endSession } from '../session'
import { Shell } from '../shell/Shell'
import { fakeFetch } from '../test/fakes'
import { lastUsed } from './HomeFiles'
import { HomeResume } from './HomeResume'

const me: Me = {
  user: { id: 1, email: 'ann@example.com', name: 'Ann' },
  workspaces: [{ id: 1, name: 'Home', role: 'member' }],
  can_create_workspace: false,
  has_password: true,
  password_login: true,
  is_operator: false,
}
const home = (built_ins: string[] = []): HomeView => ({
  built_ins,
  widgets: [],
  pins: [],
  hidden: [],
  limits: { widgets: 24, pins: 20 },
})
const file = (path: string, time: string, shared = true): KnowledgeRecentFile => ({
  space_id: shared ? 3 : 2,
  space_name: shared ? 'Team' : 'Private',
  space_kind: shared ? 'shared' : 'private',
  path,
  time,
})
const files = [
  file('plans/launch.md', '2026-12-20T10:00:00Z'),
  file('ideas.md', '2026-12-19T10:00:00Z', false),
  file('map.whiteboard.json', '2026-12-18T10:00:00Z'),
  file('old.md', '2026-12-17T10:00:00Z'),
]
const serve = (view: HomeView, recent: unknown, extra: Parameters<typeof fakeFetch>[0] = {}) =>
  fakeFetch({
    'GET /api/workspaces/1/home': { body: view },
    'GET /api/workspaces/1/home/available': { body: { apps: [] } },
    'GET /api/workspaces/1/models': { body: { providers: [] } },
    'GET /api/workspaces/1/conversations/recent': { body: { conversations: [] } },
    'GET /api/workspaces/1/recent-files': recent as { body: unknown },
    ...extra,
  })
const card = () => screen.findByRole('region', { name: 'Recent files' })

beforeEach(() => {
  beginSession(1)
  window.history.replaceState(null, '', '/w/1/home')
})
afterEach(() => {
  cleanup()
  endSession()
  localStorage.clear()
  vi.unstubAllGlobals()
})

test('Home lists the three files used last, each opening the file, with the name of a shared space', async () => {
  serve(home(), { body: { files } })
  render(<Shell me={me} onLogout={() => {}} />)
  const links = within(await card()).getAllByRole('link')
  expect(links.map((a) => [a.textContent, a.getAttribute('href')])).toEqual([
    ['All files', '/w/1/knowledge'],
    ['launch.md', `/w/1/knowledge/${encodeURIComponent('3:plans/launch.md')}`],
    ['ideas.md', `/w/1/knowledge/${encodeURIComponent('2:ideas.md')}`],
    ['map', `/w/1/knowledge/${encodeURIComponent('3:map.whiteboard.json')}`],
  ])
  expect(within(await card()).getAllByText('Team')).toHaveLength(2)
  expect(within(await card()).queryByText('Private')).toBeNull()
  expect(screen.queryByText('Start with Files & Docs')).toBeNull()
})

test('a file the person viewed after its last change comes first, and a view of an unlisted file adds nothing', () => {
  rememberViewed(1, 3, 'old.md')
  rememberViewed(1, 3, 'gone.md')
  rememberViewed(1, 9, 'elsewhere.md')
  expect(lastUsed(1, files).map((f) => f.path)).toEqual(['old.md', 'plans/launch.md', 'ideas.md'])
})

test.each([
  ['no files', { body: { files: [] } }],
  ['a failed request', { status: 503, body: { error: 'unavailable' } }],
])('Home draws no card for %s', async (_, answer) => {
  serve(home(), answer)
  render(<Shell me={me} onLogout={() => {}} />)
  await screen.findByText('Start with Files & Docs')
  expect(screen.queryByRole('region', { name: 'Recent files' })).toBeNull()
})

test.each([
  ['beside other items', ['boards', 'files']],
  ['as the only thing on Home', ['files']],
])('Recent files placed by the person %s says in one line that there are none', async (_, placed) => {
  serve(home(placed), { body: { files: [] } })
  render(<Shell me={me} onLogout={() => {}} />)
  const placedCard = within(await card())
  expect((await placedCard.findByText('No recent files.')).className).toBe('ui-home-quiet')
  expect(placedCard.queryByRole('list')).toBeNull()
  expect(placedCard.getByRole('link', { name: 'All files' })).toBeTruthy()
  expect(screen.queryByText('Start with Files & Docs')).toBeNull()
})

test('chats wait for the files, so the two cards arrive together', async () => {
  let answer!: () => void
  const held = new Promise<void>((resolve) => {
    answer = resolve
  })
  const chat = { id: 7, workspace_id: 1, title: 'Plan', role: 'owner', updated_at: '2026-12-20T10:00:00Z' }
  serve(
    home(),
    async () => {
      await held
      return { body: { files } }
    },
    { 'GET /api/workspaces/1/conversations/recent': { body: { conversations: [chat] } } },
  )
  render(<Shell me={me} onLogout={() => {}} />)
  await screen.findByRole('link', { name: 'Continue “Plan”' })
  await screen.findByRole('button', { name: 'Add to Home' })
  expect(screen.queryByRole('region', { name: 'Recent conversations' })).toBeNull()
  await act(async () => answer())
  await card()
  expect(screen.getByRole('region', { name: 'Recent conversations' })).toBeTruthy()
})

test('Recent files is added and removed in Customize, and stays away once Home is arranged without it', async () => {
  let view = home(['boards'])
  const calls = serve(
    view,
    { body: { files } },
    {
      'GET /api/workspaces/1/home': () => ({ body: view }),
      'PUT /api/workspaces/1/home/built-ins/files': () => {
        view = home(['boards', 'files'])
        return { status: 204 }
      },
      'DELETE /api/workspaces/1/home/built-ins/files': () => {
        view = home(['boards'])
        return { status: 204 }
      },
    },
  )
  render(<Shell me={me} onLogout={() => {}} />)
  await screen.findByRole('navigation', { name: 'Workspace shortcuts' })
  await waitFor(() => expect(calls.some((c) => c.path.endsWith('/recent-files'))).toBe(true))
  expect(screen.queryByRole('region', { name: 'Recent files' })).toBeNull()
  fireEvent.click(screen.getByRole('button', { name: 'Customize' }))
  fireEvent.click(await screen.findByRole('button', { name: 'Add Recent files to Home' }))
  await card()
  fireEvent.click(await screen.findByRole('button', { name: 'Remove Recent files' }))
  await waitFor(() => expect(screen.queryByRole('region', { name: 'Recent files' })).toBeNull())
})

const chat = (over = {}) => ({
  id: 7,
  workspace_id: 1,
  title: 'Plan',
  role: 'owner',
  archived_at: null,
  running: false,
  state_unknown: false,
  ...over,
})
const IDLE = 'No agent is working now.'
const EMPTY = 'No active conversations or app builds to resume.'

test('Resume work says that no agent is working only once the server has answered', async () => {
  let answer!: () => void
  const held = new Promise<void>((resolve) => {
    answer = resolve
  })
  fakeFetch({
    'GET /api/workspaces/1/conversations': async () => {
      await held
      return { body: { conversations: [chat()] } }
    },
  })
  render(<HomeResume workspace={1} pins={[]} agents />)
  expect(screen.queryByText(IDLE)).toBeNull()
  await act(async () => answer())
  expect(await screen.findByText(IDLE)).toBeTruthy()
  expect(screen.queryByText(EMPTY)).toBeNull()
})

test.each([
  ['an agent is running', { body: { conversations: [chat({ running: true })] } }, true, 'Running'],
  [
    'the state of a chat is unknown',
    { body: { conversations: [chat({ state_unknown: true })] } },
    true,
    /could not be/,
  ],
  ['the state of a chat was not read', { body: { conversations: [chat({ state_unchecked: true })] } }, true, EMPTY],
  ['the request failed', { status: 503, body: { error: 'unavailable' } }, true, /could not be/],
  ['the person has no agent', { body: { conversations: [] } }, false, EMPTY],
])('Resume work does not say that no agent is working when %s', async (_, answer, agents, shown) => {
  fakeFetch({ 'GET /api/workspaces/1/conversations': answer })
  render(<HomeResume workspace={1} pins={[]} agents={agents} />)
  await screen.findByText(shown)
  expect(screen.queryByText(IDLE)).toBeNull()
})

test('Resume work lists a chat that waits for the person before three that are only running', async () => {
  const conversations = [
    chat({ id: 1, title: 'First', running: true, pending_questions: 0 }),
    chat({ id: 2, title: 'Second', running: true, pending_questions: 0 }),
    chat({ id: 3, title: 'Third', running: true, pending_questions: 0 }),
    chat({ id: 4, title: 'Asking', running: true, pending_questions: 1 }),
  ]
  fakeFetch({ 'GET /api/workspaces/1/conversations': { body: { conversations } } })
  render(<HomeResume workspace={1} pins={[]} agents />)
  await screen.findByText('Asking')
  const links = screen.getAllByRole('link')
  expect(links.map((link) => link.getAttribute('href'))).toEqual([
    '/w/1/conversations/4',
    '/w/1/conversations/1',
    '/w/1/conversations/2',
  ])
  expect(within(screen.getAllByRole('listitem')[0]).getByText('Waiting for you')).toBeTruthy()
})
