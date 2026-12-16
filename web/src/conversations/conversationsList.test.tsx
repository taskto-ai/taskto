// @vitest-environment jsdom

import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'
import type { ConversationListItem } from '../api'
import { navigate, parseRoute, usePath } from '../router'
import { beginSession, endSession } from '../session'
import { type Call, fakeFetch, fakeStreams } from '../test/fakes'
import { claimDrafts, forgetDrafts, readState } from '../uiState'
import { ConversationsPage } from './ConversationsPage'

const item = (id: number, title: string, extra: Partial<ConversationListItem> = {}): ConversationListItem => ({
  id,
  workspace_id: 1,
  title,
  archived_at: null,
  created_at: '2026-11-18T10:00:00.000Z',
  updated_at: '2026-11-18T10:00:00.000Z',
  cli_permissions: 'ask',
  origin: null,
  role: 'owner',
  owner: { id: 1, name: 'Ana' },
  running: false,
  pending_questions: 0,
  state_unknown: false,
  model: { provider: 'script', model_id: 'script-1' },
  ...extra,
})

function Page() {
  const route = parseRoute(usePath())
  return <ConversationsPage workspace={1} open={route?.item} streams={fakeStreams().factory} />
}

const listReads = (calls: Call[]) =>
  calls.filter((call) => call.path === '/api/workspaces/1/conversations' && call.method === 'GET')

const rowOf = (title: string) => screen.getByText(title).closest('li') as HTMLElement

beforeEach(() => {
  window.history.replaceState(null, '', '/w/1/conversations')
  beginSession(1)
  claimDrafts(1)
})
afterEach(() => {
  cleanup()
  endSession()
  forgetDrafts()
  vi.unstubAllGlobals()
  vi.useRealTimers()
})

test('a row names its model, and says in words when it is working, needs you or has news', async () => {
  fakeFetch({
    'GET /api/workspaces/1/conversations': {
      body: {
        conversations: [
          item(1, 'Quiet'),
          item(2, 'Busy', { running: true }),
          item(3, 'Asking', { running: true, pending_questions: 1 }),
          item(4, 'Asking more', { running: true, pending_questions: 3 }),
          item(5, 'No model', { model: null }),
        ],
      },
    },
  })
  render(<Page />)
  await screen.findByText('Quiet')
  expect(within(rowOf('Quiet')).getByText('script-1')).toBeTruthy()
  expect(within(rowOf('Quiet')).queryByText('Working')).toBeNull()
  expect(within(rowOf('Busy')).getByText('Working')).toBeTruthy()
  expect(within(rowOf('Asking')).getByText('Needs you')).toBeTruthy()
  expect(within(rowOf('Asking more')).getByText('Needs you (3)')).toBeTruthy()
  expect(within(rowOf('No model')).queryByText('script-1')).toBeNull()
})

test('a draft beside existing chats leaves the list focused and creates a conversation only on send', async () => {
  const calls = fakeFetch({
    'GET /api/workspaces/1/conversations': { body: { conversations: [item(1, 'One')] } },
    'POST /api/workspaces/1/conversations': { status: 201, body: { id: 2 } },
    'POST /api/workspaces/1/conversations/2/messages': { status: 202, body: { submission_id: 1 } },
  })
  render(<Page />)
  const mine = screen.getByRole('radio', { name: 'Mine' })
  mine.focus()
  const box = await screen.findByLabelText('Message')
  expect(document.activeElement).toBe(mine)
  fireEvent.change(box, { target: { value: 'Start another chat' } })
  const posts = () => calls.filter((call) => call.method === 'POST').map((call) => call.path)
  expect(posts()).toEqual([])
  fireEvent.click(screen.getByRole('button', { name: 'Send' }))
  await waitFor(() => expect(window.location.pathname).toBe('/w/1/conversations/2'))
  expect(posts()).toEqual(['/api/workspaces/1/conversations', '/api/workspaces/1/conversations/2/messages'])
})

test('the list heading is visible and the pane keeps its name', async () => {
  fakeFetch({ 'GET /api/workspaces/1/conversations': { body: { conversations: [item(1, 'One')] } } })
  render(<Page />)
  await screen.findByText('One')
  const heading = screen.getByRole('heading', { level: 1, name: 'Conversations' })
  expect(heading.classList.contains('ui-visually-hidden')).toBe(false)
  expect(screen.getByRole('region', { name: 'Conversations' })).toBeTruthy()
})

test('the first load marks nothing new; later activity in another conversation does, and the one open does not', async () => {
  let rows = [item(1, 'First'), item(2, 'Second')]
  fakeFetch({ 'GET /api/workspaces/1/conversations': () => ({ body: { conversations: rows } }) })
  render(<Page />)
  await screen.findByText('First')
  expect(screen.queryByText('New activity')).toBeNull()
  rows = [item(1, 'First', { updated_at: '2026-11-19T10:00:00.000Z' }), item(2, 'Second')]
  fireEvent.click(screen.getByRole('radio', { name: 'Shared with me' }))
  fireEvent.click(screen.getByRole('radio', { name: 'Mine' }))
  await waitFor(() => expect(within(rowOf('First')).getByText('New activity')).toBeTruthy())
  expect(within(rowOf('Second')).queryByText('New activity')).toBeNull()
  act(() => navigate('/w/1/conversations/1'))
  await waitFor(() => expect(within(rowOf('First')).queryByText('New activity')).toBeNull())
})

test('the unread map is each person’s own, on one browser', async () => {
  fakeFetch({ 'GET /api/workspaces/1/conversations': { body: { conversations: [item(1, 'First')] } } })
  render(<Page />)
  await screen.findByText('First')
  await waitFor(() => expect(readState('taskto:seen:1:1')).not.toBeNull())
  const mine = readState('taskto:seen:1:1')
  cleanup()
  endSession()
  beginSession(2)
  claimDrafts(2)
  expect(readState('taskto:seen:1:1')).toBeNull()
  render(<Page />)
  await screen.findByText('First')
  await waitFor(() => expect(readState('taskto:seen:2:1')).not.toBeNull())
  expect(readState('taskto:seen:1:1')).toBeNull()
  expect(mine).not.toBeNull()
})

test('the list is read again every ten seconds only while a row is working', async () => {
  vi.useFakeTimers({ shouldAdvanceTime: true })
  let rows = [item(1, 'Busy', { running: true })]
  const calls = fakeFetch({ 'GET /api/workspaces/1/conversations': () => ({ body: { conversations: rows } }) })
  render(<Page />)
  await screen.findByText('Busy')
  expect(listReads(calls)).toHaveLength(1)
  await act(async () => {
    await vi.advanceTimersByTimeAsync(10_100)
  })
  expect(listReads(calls)).toHaveLength(2)
  rows = [item(1, 'Busy', { running: false })]
  await act(async () => {
    await vi.advanceTimersByTimeAsync(10_100)
  })
  await waitFor(() => expect(within(rowOf('Busy')).queryByText('Working')).toBeNull())
  const settled = listReads(calls).length
  await act(async () => {
    await vi.advanceTimersByTimeAsync(60_000)
  })
  expect(listReads(calls)).toHaveLength(settled)
})

test('the list request and every poll of it are pinned to the account that started them', async () => {
  vi.useFakeTimers({ shouldAdvanceTime: true })
  const calls = fakeFetch({
    'GET /api/workspaces/1/conversations': () => ({ body: { conversations: [item(1, 'Busy', { running: true })] } }),
  })
  render(<Page />)
  await screen.findByText('Busy')
  await act(async () => {
    await vi.advanceTimersByTimeAsync(10_100)
  })
  expect(listReads(calls)).toHaveLength(2)
  expect(listReads(calls).map((c) => c.headers['x-taskto-expected-user'])).toEqual(['1', '1'])
})

test('the timer ends with the page', async () => {
  vi.useFakeTimers({ shouldAdvanceTime: true })
  const calls = fakeFetch({
    'GET /api/workspaces/1/conversations': { body: { conversations: [item(1, 'Busy', { running: true })] } },
  })
  const view = render(<Page />)
  await screen.findByText('Busy')
  view.unmount()
  await act(async () => {
    await vi.advanceTimersByTimeAsync(60_000)
  })
  expect(listReads(calls)).toHaveLength(1)
})

test('a reply that arrives after the person signed out shows nothing and writes no map for the next person', async () => {
  let release: () => void = () => {}
  const held = new Promise<void>((resolve) => {
    release = resolve
  })
  fakeFetch({
    'GET /api/workspaces/1/conversations': async () => {
      await held
      return { body: { conversations: [item(1, 'Private of one')] } }
    },
  })
  render(<Page />)
  act(() => {
    endSession()
    beginSession(2)
    claimDrafts(2)
  })
  await act(async () => {
    release()
    await held
  })
  expect(screen.queryByText('Private of one')).toBeNull()
  expect(readState('taskto:seen:1:1')).toBeNull()
  expect(readState('taskto:seen:2:1')).toBeNull()
})

test('a first load of the archived list does not set the baseline, so nothing is marked new from it', async () => {
  fakeFetch({
    'GET /api/workspaces/1/conversations': { body: { conversations: [item(1, 'Live')] } },
    'GET /api/workspaces/1/conversations?archived=true': {
      body: { conversations: [item(9, 'Old', { archived_at: '2026-11-01T00:00:00.000Z' })] },
    },
  })
  window.history.replaceState(null, '', '/w/1/conversations')
  render(<Page />)
  await screen.findByText('Live')
  await waitFor(() => expect(readState('taskto:seen:1:1')).not.toBeNull())
  forgetDrafts()
  claimDrafts(1)
  expect(readState('taskto:seen:1:1')).toBeNull()
  fireEvent.click(screen.getByRole('radio', { name: 'Archived' }))
  await screen.findByText('Old')
  expect(screen.queryByText('New activity')).toBeNull()
  expect(readState('taskto:seen:1:1')).toBeNull()
})

test('a row that is working shows that, not that it has news', async () => {
  let rows = [item(1, 'Both')]
  fakeFetch({ 'GET /api/workspaces/1/conversations': () => ({ body: { conversations: rows } }) })
  render(<Page />)
  await screen.findByText('Both')
  rows = [item(1, 'Both', { running: true, updated_at: '2026-11-19T10:00:00.000Z' })]
  fireEvent.click(screen.getByRole('radio', { name: 'Shared with me' }))
  fireEvent.click(screen.getByRole('radio', { name: 'Mine' }))
  await waitFor(() => expect(within(rowOf('Both')).getByText('Working')).toBeTruthy())
  expect(within(rowOf('Both')).queryByText('New activity')).toBeNull()
})

test('a row the server could not read keeps the list polling until it is read', async () => {
  vi.useFakeTimers({ shouldAdvanceTime: true })
  let rows = [item(1, 'Unsure', { state_unknown: true })]
  const calls = fakeFetch({ 'GET /api/workspaces/1/conversations': () => ({ body: { conversations: rows } }) })
  render(<Page />)
  await screen.findByText('Unsure')
  await act(async () => {
    await vi.advanceTimersByTimeAsync(10_100)
  })
  expect(listReads(calls)).toHaveLength(2)
  rows = [item(1, 'Unsure', { running: true })]
  await act(async () => {
    await vi.advanceTimersByTimeAsync(10_100)
  })
  await waitFor(() => expect(within(rowOf('Unsure')).getByText('Working')).toBeTruthy())
})

test('rows of another view that are still on screen never set the baseline of the main list', async () => {
  let release: () => void = () => {}
  const held = new Promise<void>((resolve) => {
    release = resolve
  })
  fakeFetch({
    'GET /api/workspaces/1/conversations': async () => {
      await held
      return { body: { conversations: [item(1, 'Own')] } }
    },
    'GET /api/workspaces/1/conversations?shared=true': {
      body: {
        conversations: [
          item(7, 'Theirs', { role: 'viewer', owner: { id: 2, name: 'Eve' }, updated_at: '2026-12-30T10:00:00.000Z' }),
        ],
      },
    },
  })
  render(<Page />)
  fireEvent.click(screen.getByRole('radio', { name: 'Shared with me' }))
  await screen.findByText('Theirs')
  fireEvent.click(screen.getByRole('radio', { name: 'Mine' }))
  expect(screen.queryByText('Theirs')).toBeNull()
  expect(readState('taskto:seen:1:1')).toBeNull()
  await act(async () => {
    release()
    await held
  })
  await screen.findByText('Own')
  await waitFor(() => expect(readState('taskto:seen:1:1')).not.toBeNull())
  expect(readState('taskto:seen:1:1')).not.toContain('2026-12-30')
})
