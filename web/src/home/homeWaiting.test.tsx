// @vitest-environment jsdom

import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'
import type { Me } from '../api'
import { Shell } from '../shell/Shell'
import { fakeFetch } from '../test/fakes'
import type { WaitingItem, WaitingList } from '../waiting/api'
import { waitingChanged } from '../waiting/useWaiting'

const me: Me = {
  user: { id: 1, email: 'ann@example.com', name: 'Ann' },
  workspaces: [{ id: 1, name: 'Team', role: 'member' }],
  can_create_workspace: false,
  has_password: true,
  password_login: true,
  is_operator: false,
}
const home = { built_ins: ['boards'], widgets: [], pins: [], hidden: [], limits: { widgets: 24, pins: 20 } }
const now = Date.now()
const item = (over: Partial<WaitingItem> = {}): WaitingItem => ({
  id: 'permission:7',
  kind: 'permission',
  title: 'Quarterly report',
  created_at: '2026-12-10T12:00:00Z',
  count: 1,
  since: new Date(now - 4 * 60_000).toISOString(),
  until: null,
  target: { section: 'conversations', item: '7' },
  ...over,
})
const chat = (id: number, title: string, over = {}) => ({
  id,
  workspace_id: 1,
  title,
  role: 'owner',
  archived_at: null,
  running: true,
  pending_questions: 0,
  created_at: '2026-12-10T12:00:00Z',
  ...over,
})

type Answer = { status?: number; body?: unknown }
function serve(waiting: () => Answer, conversations: () => Answer = () => ({ body: { conversations: [] } })) {
  return fakeFetch({
    'GET /api/workspaces/1/home': { body: home },
    'GET /api/workspaces/1/models': {
      body: { providers: [{ provider_id: 'x', name: 'X', models: [{ id: 'm', name: 'M' }] }] },
    },
    'GET /api/workspaces/1/waiting': waiting,
    'GET /api/workspaces/1/conversations': conversations,
  })
}
const lists = (over: Partial<WaitingList>) => () => ({ body: { items: [], unread: [], ...over } })
const needs = (name: string | RegExp = /^Needs you/) => screen.findByRole('region', { name })
const sidebarLink = (name: string) =>
  within(screen.getByRole('navigation', { name: 'Sections' })).findByRole('link', { name })

beforeEach(() => {
  window.history.replaceState(null, '', '/w/1/home')
  localStorage.clear()
})
afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
})

test('what waits is first on Home with its kind, its time and a link, and the sidebar has the same number', async () => {
  serve(
    lists({
      items: [
        item({ count: 2, until: new Date(now + 10 * 60_000 + 20_000).toISOString() }),
        item({
          id: 'routine_acceptance:3',
          kind: 'routine_acceptance',
          title: 'Weekly summary',
          target: { section: 'conversations', item: 'routines:3' },
        }),
        item({
          id: 'assistant_request:1',
          kind: 'assistant_request',
          title: '',
          created_at: undefined,
          target: { section: 'notifications' },
        }),
        item({
          id: 'suggestion:9',
          kind: 'suggestion',
          title: 'Trip',
          since: null,
          target: { section: 'conversations', item: '9' },
        }),
      ],
    }),
  )
  render(<Shell me={me} onLogout={() => {}} />)
  const card = await needs('Needs you (4)')
  expect(card.parentElement?.firstElementChild).toBe(card)
  const rows = within(card)
    .getAllByRole('listitem')
    .map((row) => row.textContent)
  expect(rows).toEqual([
    'Quarterly reportAsks for permission, 2 timesExpires in 10 minutes',
    'Weekly summaryRoutine: accept it to start4 minutes ago',
    'Connected assistantAsks to start a chat4 minutes ago',
    'TripA suggested message',
  ])
  expect(
    within(card)
      .getAllByRole('link')
      .map((link) => link.getAttribute('href')),
  ).toEqual(['/w/1/conversations/7', '/w/1/conversations/routines%3A3', '/w/1/notifications', '/w/1/conversations/9'])
  expect((await sidebarLink('Conversations, 4 need you')).textContent).toContain('4')
})

test('an answer takes the row and the number away, and an empty list shows nothing', async () => {
  let items = [item()]
  serve(() => ({ body: { items, unread: [] } }))
  render(<Shell me={me} onLogout={() => {}} />)
  await needs('Needs you (1)')
  await sidebarLink('Conversations, 1 needs you')
  items = []
  act(waitingChanged)
  await waitFor(() => expect(screen.queryByRole('region', { name: /^Needs you/ })).toBeNull())
  await sidebarLink('Conversations')
  expect(screen.queryByRole('region', { name: /^Working now/ })).toBeNull()
})

test('a routine that asks or stopped and notes to remember have their rows, and a kind this page does not know is left out', async () => {
  const unknown = { ...item({ id: 'later:1', title: 'From a newer server' }), kind: 'later' } as unknown as WaitingItem
  serve(
    lists({
      items: [
        item({ id: 'routine_permission:4', kind: 'routine_permission', title: 'Daily check' }),
        item({
          id: 'routine_continue:3',
          kind: 'routine_continue',
          title: 'Weekly summary',
          target: { section: 'conversations', item: 'routines:3' },
        }),
        item({ id: 'memory:9', kind: 'memory', title: 'Trip', count: 2 }),
        unknown,
      ],
    }),
  )
  render(<Shell me={me} onLogout={() => {}} />)
  const card = await needs('Needs you (3)')
  expect(
    within(card)
      .getAllByRole('listitem')
      .map((row) => row.textContent),
  ).toEqual([
    'Daily checkRoutine: asks for permission4 minutes ago',
    'Weekly summaryRoutine: stopped, continue it or leave it4 minutes ago',
    'Trip2 notes to remember4 minutes ago',
  ])
  await sidebarLink('Conversations, 3 need you')
})

test('what was not read is named, with nothing else waiting, and can be tried again', async () => {
  let list: WaitingList = {
    items: [],
    unread: [
      {
        kind: 'permission',
        title: 'On my laptop',
        computer: 'laptop',
        target: { section: 'conversations', item: '15' },
      },
      { kind: 'browser', title: 'Trip', target: { section: 'conversations', item: '9' } },
    ],
  }
  serve(() => ({ body: list }))
  render(<Shell me={me} onLogout={() => {}} />)
  const card = within(await needs('Needs you'))
  expect(card.getAllByRole('listitem').map((row) => row.textContent)).toEqual([
    'On my laptoplaptop didn’t answer, so its questions aren’t listed',
    'TripCouldn’t be checked',
  ])
  expect(card.getByRole('link', { name: 'On my laptop' }).getAttribute('href')).toBe('/w/1/conversations/15')
  card.getByText('Some of what waits for you couldn’t be checked.')
  list = { items: [], unread: [{ kind: 'routine_acceptance' }] }
  fireEvent.click(card.getByRole('button', { name: 'Try again' }))
  await waitFor(() => expect(card.queryAllByRole('listitem')).toHaveLength(0))
  card.getByText('Some of what waits for you couldn’t be checked.')
  expect(document.activeElement).toBe(card.getByRole('heading', { name: 'Needs you' }))
})

test('a failed read keeps what was known and says so, and a refusal shows nothing', async () => {
  let answer: Answer = { body: { items: [item()], unread: [] } }
  serve(() => answer)
  render(<Shell me={me} onLogout={() => {}} />)
  const card = within(await needs('Needs you (1)'))
  answer = { status: 503, body: { error: 'unavailable' } }
  act(waitingChanged)
  await card.findByText('What waits for you couldn’t be checked.')
  card.getByRole('link', { name: 'Quarterly report' })
  answer = { status: 404, body: { error: 'not found', code: 'workspace_not_found' } }
  act(waitingChanged)
  await waitFor(() => expect(screen.queryByRole('region', { name: /^Needs you/ })).toBeNull())
})

test('Working now has the running chats of the person, without the one that waits', async () => {
  const running = [7, 8, 9, 10, 11, 12, 13].map((id) => chat(id, `Chat ${id}`))
  serve(lists({ items: [item()] }), () => ({
    body: {
      conversations: [
        ...running,
        chat(20, 'Idle', { running: false }),
        chat(21, 'Shared with me', { role: 'viewer' }),
        chat(22, 'Archived', { archived_at: '2026-12-10T12:00:00Z' }),
      ],
    },
  }))
  render(<Shell me={me} onLogout={() => {}} />)
  const card = within(await screen.findByRole('region', { name: 'Working now (6)' }))
  expect(card.getAllByRole('link').map((link) => link.textContent)).toEqual(
    [8, 9, 10, 11, 12].map((id) => `Chat ${id}`),
  )
  const all = card.getByRole('button', { name: 'Show all (6)' })
  expect(all.getAttribute('aria-expanded')).toBe('false')
  fireEvent.click(all)
  expect(card.getAllByRole('link')).toHaveLength(6)
  card.getByRole('button', { name: 'Show fewer' })
})

test('Working now lists a chat that waits for the person first when Needs you could not be read', async () => {
  const running = [1, 2, 3, 4, 5].map((id) => chat(id, `Chat ${id}`))
  serve(
    () => ({ status: 503, body: { error: 'unavailable' } }),
    () => ({ body: { conversations: [...running, chat(6, 'Asking', { pending_questions: 1 })] } }),
  )
  render(<Shell me={me} onLogout={() => {}} />)
  const card = within(await screen.findByRole('region', { name: 'Working now (6)' }))
  expect(card.getAllByRole('link').map((link) => link.textContent)).toEqual([
    'Asking',
    ...[1, 2, 3, 4].map((id) => `Chat ${id}`),
  ])
  within(card.getAllByRole('listitem')[0]).getByText('Waiting for you')
})

test('Working now says when the state of a chat is unknown', async () => {
  serve(lists({}), () => ({ body: { conversations: [chat(8, 'Plan', { running: false, state_unknown: true })] } }))
  render(<Shell me={me} onLogout={() => {}} />)
  const card = within(await screen.findByRole('region', { name: 'Working now' }))
  card.getByText('Some work could not be checked.')
})
