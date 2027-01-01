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

const groupNames = () =>
  within(screen.getByRole('region', { name: 'Conversations' }))
    .getAllByRole('heading', { level: 2 })
    .map((h) => h.textContent)
const titlesIn = (name: string) =>
  within(screen.getByRole('list', { name }))
    .getAllByRole('link')
    .map((a) => a.textContent)
const button = (name: string) => fireEvent.click(screen.getByRole('button', { name }))
async function action(title: string, name: string) {
  button(`More actions for ${title}`)
  fireEvent.click(await screen.findByRole('menuitem', { name }))
}
async function select(...names: string[]) {
  button('More actions for Conversations')
  fireEvent.click(await screen.findByRole('menuitem', { name: 'Select conversations' }))
  for (const name of names) fireEvent.click(screen.getByRole('checkbox', { name: `Select ${name}` }))
}

test('waiting outranks running and unread, pins stay in their priority group, and uncertain status is explicit', async () => {
  const updated_at = '2026-12-01T10:00:00.000Z'
  localStorage.setItem('taskto:seen:1:1', JSON.stringify({ baseline: item(1, '').updated_at, seen: {} }))
  localStorage.setItem('taskto:conversation-list:1:1:pins', '[6,2,5,3,99]')
  fakeFetch({
    'GET /api/workspaces/1/conversations': {
      body: {
        conversations: [
          item(1, 'Quiet', { state_unknown: true }),
          item(2, 'Unread chat', { updated_at }),
          item(3, 'Working chat', { updated_at, running: true, state_unknown: true }),
          item(4, 'Routine chat', { origin: { kind: 'routine' } }),
          item(5, 'Question', { updated_at, running: true, pending_questions: 1 }),
          item(6, 'Pinned chat'),
          item(7, 'More news', { updated_at }),
        ],
      },
    },
  })
  render(<Page />)
  await screen.findByText('Quiet')
  expect(groupNames()).toEqual(['Waiting for your answer', 'Running now', 'Unread', 'Pinned', 'Yours', 'Routine runs'])
  expect(titlesIn('Waiting for your answer')).toEqual(['Question'])
  expect(titlesIn('Running now')).toEqual(['Working chat'])
  expect(titlesIn('Unread')).toEqual(['Unread chat', 'More news'])
  expect(titlesIn('Pinned')).toEqual(['Pinned chat'])
  expect(titlesIn('Yours')).toEqual(['Quiet'])
  expect(screen.getAllByText('Checking status')).toHaveLength(2)
})

test('bulk pins reorder, survive reload and are cleared on account switch', async () => {
  fakeFetch({
    'GET /api/workspaces/1/conversations': {
      body: { conversations: [item(1, 'One'), item(2, 'Two'), item(3, 'Three')] },
    },
  })
  const page = render(<Page />)
  await screen.findByText('One')
  await select('One', 'Three')
  button('Pin')
  expect(titlesIn('Pinned')).toEqual(['One', 'Three'])
  await action('Three', 'Move pin up')
  expect(titlesIn('Pinned')).toEqual(['Three', 'One'])
  page.unmount()
  render(<Page />)
  await screen.findByText('Three')
  expect(titlesIn('Pinned')).toEqual(['Three', 'One'])
  await action('Three', 'Move pin down')
  expect(titlesIn('Pinned')).toEqual(['One', 'Three'])
  await action('Three', 'Unpin')
  expect(titlesIn('Pinned')).toEqual(['One'])
  cleanup()
  endSession()
  beginSession(2)
  claimDrafts(2)
  expect(readState('taskto:conversation-list:1:1:pins')).toBeNull()
  render(<Page />)
  await screen.findByText('One')
  expect(groupNames()).toEqual(['Yours'])
})

test('manual unread and read affect only selected rows and a scope change drops the selection', async () => {
  const calls = fakeFetch({
    'GET /api/workspaces/1/conversations': {
      body: { conversations: [item(1, 'One'), item(2, 'Two'), item(3, 'Three')] },
    },
    'GET /api/workspaces/1/conversations?shared=true': {
      body: { conversations: [item(4, 'Shared row', { role: 'viewer' })] },
    },
  })
  render(<Page />)
  await screen.findByText('One')
  await select('One', 'Two')
  button('Mark unread')
  expect(titlesIn('Unread')).toEqual(['One', 'Two'])
  expect(titlesIn('Yours')).toEqual(['Three'])
  await select('One')
  fireEvent.click(screen.getByRole('radio', { name: 'Shared with me' }))
  await screen.findByText('Shared row')
  expect(screen.queryByRole('checkbox')).toBeNull()
  button('More actions for Conversations')
  expect(screen.queryByRole('menuitem', { name: 'Select conversations' })).toBeNull()
  fireEvent.keyDown(screen.getByRole('menu'), { key: 'Escape' })
  fireEvent.click(screen.getByRole('radio', { name: 'Mine' }))
  await screen.findByText('One')
  await select('One', 'Two')
  button('Mark read')
  expect(groupNames()).toEqual(['Yours'])
  expect(calls.every((c) => c.method === 'GET')).toBe(true)
})

test('every action in a row’s menu has an icon of its own, and read and unread differ', async () => {
  fakeFetch({ 'GET /api/workspaces/1/conversations': { body: { conversations: [item(1, 'One')] } } })
  render(<Page />)
  await screen.findByText('One')
  const icons = () => {
    button('More actions for One')
    const items = within(screen.getByRole('menu')).getAllByRole('menuitem')
    return new Map(items.map((el) => [el.textContent, el.querySelector('.ui-icon path')?.getAttribute('d')]))
  }
  const read = icons()
  expect([...read.values()]).not.toContain(undefined)
  expect(new Set(read.values()).size).toBe(read.size)
  fireEvent.click(screen.getByRole('menuitem', { name: 'Mark unread' }))
  const unread = icons()
  expect([...unread.values()]).not.toContain(undefined)
  expect(new Set(unread.values()).size).toBe(unread.size)
  expect(read.get('Mark unread')).toBeTruthy()
  expect(unread.get('Mark read')).toBeTruthy()
  expect(unread.get('Mark read')).not.toBe(read.get('Mark unread'))
})

test('a large list renders in batches and still promotes a waiting row at the end', async () => {
  const conversations = Array.from({ length: 3000 }, (_, i) => item(i + 1, `Chat ${i}`))
  conversations.push(item(3001, 'Late question', { running: true, pending_questions: 1 }))
  fakeFetch({ 'GET /api/workspaces/1/conversations': { body: { conversations } } })
  const { container } = render(<Page />)
  await screen.findByText('Late question')
  expect(container.querySelectorAll('.ui-chat-rows .ui-row')).toHaveLength(51)
  expect(screen.queryByText('Chat 50')).toBeNull()
  button('Show more in Yours')
  expect(screen.getByText('Chat 50')).toBeTruthy()
})

test('marking an open conversation unread lasts through an unchanged poll and clears on reopen', async () => {
  vi.useFakeTimers({ shouldAdvanceTime: true })
  const conversations = [item(1, 'One'), item(2, 'Busy', { running: true })]
  fakeFetch({ 'GET /api/workspaces/1/conversations': { body: { conversations } } })
  const changes = new EventTarget()
  const page = (openIds: number[]) => (
    <ConversationsPage workspace={1} deskNavigation={{ showList: true, openIds, changes }} />
  )
  const view = render(page([1]))
  await screen.findByText('One')
  await action('One', 'Mark unread')
  await act(async () => {
    await vi.advanceTimersByTimeAsync(10100)
  })
  expect(titlesIn('Unread')).toEqual(['One'])
  view.rerender(page([]))
  view.rerender(page([1]))
  expect(screen.queryByRole('list', { name: 'Unread' })).toBeNull()
})

test('an unchecked older pin has no confirmed status and does not keep the list polling', async () => {
  vi.useFakeTimers({ shouldAdvanceTime: true })
  const conversations = Array.from({ length: 101 }, (_, i) => item(i + 1, `Chat ${i}`, { state_unchecked: i >= 100 }))
  localStorage.setItem('taskto:conversation-list:1:1:pins', '[101]')
  const calls = fakeFetch({ 'GET /api/workspaces/1/conversations': { body: { conversations } } })
  render(<Page />)
  await screen.findByText('Chat 100')
  expect(within(rowOf('Chat 100')).getByText('Status not checked')).toBeTruthy()
  await act(async () => {
    await vi.advanceTimersByTimeAsync(30100)
  })
  expect(listReads(calls)).toHaveLength(1)
})

test.each([false, true])(
  'the last visible pin cannot move down until the next pin is shown, running %s',
  async (running) => {
    const conversations = Array.from({ length: 51 }, (_, i) => item(i + 1, `Row ${i + 1}`, { running }))
    localStorage.setItem('taskto:conversation-list:1:1:pins', JSON.stringify(conversations.map((c) => c.id)))
    fakeFetch({ 'GET /api/workspaces/1/conversations': { body: { conversations } } })
    render(<Page />)
    await screen.findByText('Row 50')
    button('More actions for Row 50')
    expect(screen.getByRole('menuitem', { name: 'Move pin up' })).toBeTruthy()
    expect(screen.queryByRole('menuitem', { name: 'Move pin down' })).toBeNull()
    fireEvent.keyDown(screen.getByRole('menuitem', { name: 'Move pin up' }), { key: 'Escape' })
    const group = running ? 'Running now' : 'Pinned'
    button(`Show more in ${group}`)
    await action('Row 50', 'Move pin down')
    expect(titlesIn(group).slice(-2)).toEqual(['Row 51', 'Row 50'])
  },
)

test('at storage limits a partial list keeps existing pins and marks and refuses new ones', async () => {
  const pins = 'taskto:conversation-list:1:1:pins'
  const seen = 'taskto:seen:1:1'
  const ids = Array.from({ length: 5000 }, (_, i) => i + 1)
  const marked = Object.fromEntries(ids.map((i) => [i, '']))
  localStorage.setItem(pins, JSON.stringify(ids))
  localStorage.setItem(seen, JSON.stringify({ baseline: item(1, '').updated_at, seen: {}, marked }))
  fakeFetch({
    'GET /api/workspaces/1/conversations': { body: { conversations: [item(1, 'One'), item(5001, 'Extra')] } },
  })
  render(<Page />)
  await screen.findByText('Extra')
  await action('Extra', 'Pin')
  expect(screen.getByRole('alert').textContent).toContain('Couldn’t save')
  expect(readState(pins)).toBe(JSON.stringify(ids))
  await action('Extra', 'Mark unread')
  expect(titlesIn('Unread')).toEqual(['One'])
  expect(JSON.parse(readState(seen) ?? '{}').marked).toEqual(marked)
  await action('One', 'Mark read')
  await action('One', 'Unpin')
  expect(readState(pins)).toBe(JSON.stringify(ids.slice(1)))
  expect(Object.keys(JSON.parse(readState(seen) ?? '{}').marked)).toHaveLength(4999)
  expect(screen.queryByRole('alert')).toBeNull()
})

test('a failed browser write does not claim to have saved a pin', async () => {
  fakeFetch({ 'GET /api/workspaces/1/conversations': { body: { conversations: [item(1, 'One')] } } })
  render(<Page />)
  await screen.findByText('One')
  const save = vi.spyOn(Storage.prototype, 'setItem').mockImplementation(() => {
    throw new DOMException('Quota exceeded')
  })
  try {
    await action('One', 'Pin')
    expect(screen.getByRole('alert').textContent).toContain('Couldn’t save')
    expect(groupNames()).toEqual(['Yours'])
  } finally {
    save.mockRestore()
  }
})

test('a child stays next to its parent across activity groups', async () => {
  fakeFetch({
    'GET /api/workspaces/1/conversations': {
      body: {
        conversations: [item(3, 'Child', { parent_id: 1, running: true }), item(2, 'Unrelated'), item(1, 'Parent')],
      },
    },
  })
  render(<Page />)
  await screen.findByText('Parent')
  const parent = rowOf('Parent')
  expect(parent.nextElementSibling).toBe(rowOf('Child'))
})

test('Done is collapsed, and completing or reopening changes no archive state', async () => {
  let completed = false
  let version = 0
  const calls = fakeFetch({
    'GET /api/workspaces/1/conversations': () => ({
      body: {
        conversations: [
          item(1, 'One', { completed, ...(version ? { completion_version: version } : {}) }),
          item(2, 'Two'),
        ],
      },
    }),
    'PUT /api/workspaces/1/conversations/1/completion': ({ body }) => {
      completed = (body as { completed: boolean }).completed
      version++
      return { status: 204 }
    },
  })
  render(<Page />)
  await screen.findByText('One')
  await action('One', 'Complete')
  const toggle = await screen.findByRole('button', { name: 'Done (1)' })
  expect(screen.queryByText('One')).toBeNull()
  expect(toggle.getAttribute('aria-expanded')).toBe('false')
  fireEvent.click(toggle)
  expect(titlesIn('Done')).toEqual(['One'])
  await action('One', 'Mark unread')
  expect(titlesIn('Unread')).toEqual(['One'])
  await action('One', 'Mark read')
  expect(titlesIn('Done')).toEqual(['One'])
  await action('One', 'Reopen')
  await waitFor(() => expect(titlesIn('Yours')).toEqual(['One', 'Two']))
  const { created_at, updated_at } = item(1, 'One')
  expect(calls.filter((c) => c.method !== 'GET').map((c) => c.body)).toEqual(
    [true, false].map((completed, completion_version) => ({ completed, completion_version, created_at, updated_at })),
  )
})

test('unknown and active rows stay visible and cannot be bulk completed', async () => {
  fakeFetch({
    'GET /api/workspaces/1/conversations': {
      body: {
        conversations: [
          item(1, 'Working chat', { running: true, completed: true }),
          item(2, 'Question', { running: true, pending_questions: 1, completed: true }),
          item(3, 'Checking', { state_unknown: true, completed: true }),
          item(4, 'Unknown', { state_unknown: true }),
          item(5, 'Busy', { running: true }),
        ],
      },
    },
  })
  render(<Page />)
  await screen.findByText('Checking')
  expect(groupNames()).toEqual(['Waiting for your answer', 'Running now', 'Yours'])
  await select('Unknown')
  expect(screen.queryByRole('button', { name: 'Complete' })).toBeNull()
  fireEvent.click(screen.getByRole('checkbox', { name: 'Select Unknown' }))
  fireEvent.click(screen.getByRole('checkbox', { name: 'Select Busy' }))
  expect(screen.queryByRole('button', { name: 'Complete' })).toBeNull()
})

test('a bulk completion stops at a changed row and leaves unsaved rows selected', async () => {
  let saved = false
  const calls = fakeFetch({
    'GET /api/workspaces/1/conversations': () => ({
      body: { conversations: [item(1, 'One', { completed: saved }), item(2, 'Two'), item(3, 'Three')] },
    }),
    'PUT /api/workspaces/1/conversations/1/completion': () => {
      saved = true
      return { status: 204 }
    },
    'PUT /api/workspaces/1/conversations/2/completion': {
      status: 409,
      body: { code: 'conversation_moved', error: 'changed' },
    },
  })
  render(<Page />)
  await screen.findByText('One')
  await select('One', 'Two', 'Three')
  button('Complete')
  expect((await screen.findByRole('alert')).textContent).toContain('Saved 1')
  await screen.findByRole('button', { name: 'Done (1)' })
  expect(screen.getByText('2 selected')).toBeTruthy()
  expect(calls.filter((c) => c.method === 'PUT')).toHaveLength(2)
})
