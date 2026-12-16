// @vitest-environment jsdom

import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'
import { beginSession, endSession } from '../session'
import { fakeFetch, fakeStreams } from '../test/fakes'
import { claimDrafts, forgetDrafts } from '../uiState'
import { ConversationsPage } from './ConversationsPage'

const stamp = '2026-11-30T00:00:00.000Z'
const item = (id: number) => ({ id, title: `Thread ${id}`, role: 'owner', updated_at: stamp, created_at: stamp })
const list = { 'GET /api/workspaces/1/conversations': { body: { conversations: [item(1), item(2), item(3)] } } }
const result = {
  conversation_id: 15,
  title: 'Old journey',
  updated_at: stamp,
  archived: true,
  snippet: [{ text: 'coast', match: true }],
}
const shortcut = (code: string) =>
  fireEvent.keyDown(screen.getByRole('button', { name: 'New' }), { code, altKey: true, shiftKey: true })
function search(query: string) {
  const input = screen.getByRole('searchbox', { name: 'Title or message' })
  fireEvent.change(input, { target: { value: query } })
  fireEvent.click(screen.getByRole('button', { name: 'Search' }))
}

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

test('list search uses only personal search, pins each page to the account and opens an archived transcript match', async () => {
  const calls = fakeFetch({
    ...list,
    'GET /api/workspaces/1/search/conversations?q=coast%20%26%20bay': { body: { results: [result], next_offset: 1 } },
    'GET /api/workspaces/1/search/conversations?q=coast%20%26%20bay&offset=1': {
      body: { results: [{ ...result, conversation_id: 21, title: 'Later journey', archived: false, completed: true }] },
    },
  })
  render(<ConversationsPage workspace={1} streams={fakeStreams().factory} />)
  await screen.findByText('Thread 1')
  shortcut('KeyF')
  expect(document.activeElement).toBe(screen.getByRole('searchbox'))
  search('coast & bay')
  const dialog = within(screen.getByRole('dialog'))
  await dialog.findByText('Old journey')
  expect(dialog.getByText('coast').tagName).toBe('MARK')
  expect(dialog.getByText('Archived')).toBeTruthy()
  fireEvent.click(dialog.getByRole('button', { name: 'More conversations' }))
  await dialog.findByText('Later journey')
  expect(dialog.getByText('Done')).toBeTruthy()
  expect(dialog.queryByText('Archived')).toBeNull()
  expect(dialog.queryByText('Old journey')).toBeNull()
  const searches = calls.filter((c) => c.path.includes('/search'))
  expect(searches.map((c) => c.headers['x-taskto-expected-user'])).toEqual(['1', '1'])
  fireEvent.click(dialog.getByRole('button', { name: 'First page' }))
  fireEvent.click(await dialog.findByText('Old journey'))
  expect(window.location.pathname).toBe('/w/1/conversations/15')
  expect(screen.queryByRole('dialog')).toBeNull()
})

test('sign-out closes search and drops a late private reply', async () => {
  let release = () => {}
  const pending = new Promise<void>((resolve) => {
    release = resolve
  })
  fakeFetch({
    ...list,
    'GET /api/workspaces/1/search/conversations': async () => {
      await pending
      return { body: { results: [result] } }
    },
  })
  render(<ConversationsPage workspace={1} />)
  await screen.findByText('Thread 1')
  fireEvent.click(screen.getByRole('button', { name: 'Search my conversations' }))
  search('coast')
  await screen.findByText('Searching your conversations…')
  act(() => {
    endSession()
    beginSession(2)
    claimDrafts(2)
  })
  await act(async () => {
    release()
    await pending
  })
  expect(screen.queryByRole('dialog')).toBeNull()
  expect(screen.queryByText('Old journey')).toBeNull()
})

test.each([
  ['ArrowDown', 2],
  ['ArrowUp', 3],
] as const)('list shortcut %s skips read rows and leaves typing alone', async (code, id) => {
  localStorage.setItem('taskto:seen:1:1', JSON.stringify({ baseline: '', seen: { 1: stamp } }))
  fakeFetch(list)
  render(<ConversationsPage workspace={1} />)
  const input = await screen.findByLabelText('Message')
  fireEvent.keyDown(input, { code, altKey: true, shiftKey: true })
  expect(window.location.pathname).toBe('/w/1/conversations')
  shortcut(code)
  expect(window.location.pathname).toBe(`/w/1/conversations/${id}`)
})

test('the new shortcut uses the existing creation path once', async () => {
  const calls = fakeFetch({ ...list, 'POST /api/workspaces/1/conversations': { body: item(4), status: 201 } })
  render(<ConversationsPage workspace={1} />)
  await screen.findByText('Thread 1')
  shortcut('KeyN')
  await waitFor(() => expect(window.location.pathname).toBe('/w/1/conversations/4'))
  expect(calls.filter((c) => c.method === 'POST')).toHaveLength(1)
})

test('incomplete personal search explains missing matches instead of claiming the result is empty', async () => {
  fakeFetch({ ...list, 'GET /api/workspaces/1/search/conversations': { body: { results: [], incomplete: true } } })
  render(<ConversationsPage workspace={1} />)
  await screen.findByText('Thread 1')
  shortcut('KeyF')
  expect(screen.getByText(/newest 256 KiB/)).toBeTruthy()
  search('older notes')
  await screen.findByText(/Some conversations changed just now/)
  expect(screen.queryByText('Nothing found.')).toBeNull()
})

const sharedPath = '/api/workspaces/1/conversations/search-shared'
const sharedList = {
  ...list,
  'GET /api/workspaces/1/conversations?shared=true': {
    body: { conversations: [{ ...item(10), role: 'viewer', owner: { id: 2, name: 'Ana' } }] },
  },
}
async function findShared() {
  render(<ConversationsPage workspace={1} streams={fakeStreams().factory} />)
  await screen.findByText('Thread 1')
  fireEvent.click(screen.getByRole('radio', { name: 'Shared with me' }))
  await screen.findByText('Thread 10')
  expect(screen.queryByRole('button', { name: 'Search my conversations' })).toBeNull()
  shortcut('KeyF')
  expect(screen.getByRole('dialog', { name: 'Search conversations shared with me' })).toBeTruthy()
  search('coast')
}

test('Shared searches only on submission and can continue past an empty batch to an archived excerpt', async () => {
  const calls = fakeFetch({
    ...sharedList,
    [`POST ${sharedPath}`]: ({ body }) => ({
      body:
        (body as { before: number }).before === 0
          ? { results: [], next_before: 21, version: 'one' }
          : { results: [result], version: 'two' },
    }),
  })
  await findShared()
  await screen.findByText('No matches in this group of conversations.')
  expect(screen.queryByText('Nothing found.')).toBeNull()
  fireEvent.click(screen.getByRole('button', { name: 'Search older conversations' }))
  await screen.findByText('Old journey')
  const dialog = within(screen.getByRole('dialog'))
  expect(dialog.getByText('coast').tagName).toBe('MARK')
  expect(dialog.getByText('Archived')).toBeTruthy()
  expect(
    calls.filter((c) => c.path.includes('search')).map((c) => [c.path, c.body, c.headers['x-taskto-expected-user']]),
  ).toEqual([
    [sharedPath, { before: 0, q: 'coast' }, '1'],
    [sharedPath, { before: 21, q: 'coast' }, '1'],
  ])
  expect(JSON.stringify(localStorage)).not.toContain('coast')
  fireEvent.click(dialog.getByText('Old journey'))
  expect(window.location.pathname).toBe('/w/1/conversations/15')
  expect(screen.queryByRole('dialog')).toBeNull()
})

test.each(['changed', 'refused', 'timeout'])(
  'a %s access check clears shared excerpts without polling transcripts',
  async (failure) => {
    vi.useFakeTimers({ shouldAdvanceTime: true })
    const calls = fakeFetch({
      ...sharedList,
      [`POST ${sharedPath}`]: ({ body }) => {
        if (!(body as { check_only?: boolean }).check_only) return { body: { results: [result], version: 'original' } }
        if (failure === 'timeout') return new Promise<never>(() => {})
        if (failure === 'refused') return { status: 403 }
        return { body: { results: [], version: 'changed' } }
      },
    })
    await findShared()
    await screen.findByText('Old journey')
    await act(async () => {
      await vi.advanceTimersByTimeAsync(16000)
    })
    expect(screen.queryByText('Old journey')).toBeNull()
    expect(screen.queryByText('coast')).toBeNull()
    expect(screen.getByText(/Shared results have expired/)).toBeTruthy()
    expect(calls.filter((c) => c.path === sharedPath).map((c) => c.body)).toEqual([
      { q: 'coast', before: 0 },
      { check_only: true, before: 0 },
    ])
  },
)

test('shared excerpts disappear within a few seconds of the conversation being unshared', async () => {
  vi.useFakeTimers({ shouldAdvanceTime: true })
  let unshared = false
  fakeFetch({
    ...sharedList,
    [`POST ${sharedPath}`]: ({ body }) => {
      if (!(body as { check_only?: boolean }).check_only) return { body: { results: [result], version: 'before' } }
      return { body: { results: [], version: unshared ? 'after' : 'before' } }
    },
  })
  await findShared()
  await screen.findByText('Old journey')
  await act(async () => {
    await vi.advanceTimersByTimeAsync(3500)
  })
  expect(screen.getByText('Old journey')).toBeTruthy()
  unshared = true
  await act(async () => {
    await vi.advanceTimersByTimeAsync(3500)
  })
  expect(screen.queryByText('Old journey')).toBeNull()
  expect(screen.getByText(/Shared results have expired/)).toBeTruthy()
})

test('an unchanged recheck keeps shared excerpts until the tab is hidden', async () => {
  vi.useFakeTimers({ shouldAdvanceTime: true })
  fakeFetch({
    ...sharedList,
    [`POST ${sharedPath}`]: ({ body }) => ({
      body: { results: (body as { check_only?: boolean }).check_only ? [] : [result], version: 'same' },
    }),
  })
  await findShared()
  await screen.findByText('Old journey')
  await act(async () => {
    await vi.advanceTimersByTimeAsync(11000)
  })
  expect(screen.getByText('Old journey')).toBeTruthy()
  const hidden = vi.spyOn(document, 'hidden', 'get').mockReturnValue(true)
  try {
    fireEvent(document, new Event('visibilitychange'))
    expect(screen.queryByText('Old journey')).toBeNull()
  } finally {
    hidden.mockRestore()
  }
})

test('sign-out cancels an in-flight shared search and refuses its late reply', async () => {
  let release = () => {}
  const held = new Promise<void>((resolve) => {
    release = resolve
  })
  const calls = fakeFetch({
    ...sharedList,
    [`POST ${sharedPath}`]: async () => {
      await held
      return { body: { results: [result], version: 'stale' } }
    },
  })
  await findShared()
  await screen.findByText('Searching shared conversations…')
  act(() => {
    endSession()
    beginSession(2)
    claimDrafts(2)
  })
  expect(calls.find((c) => c.path === sharedPath)?.signal?.aborted).toBe(true)
  await act(async () => {
    release()
    await held
  })
  expect(screen.queryByRole('dialog')).toBeNull()
  expect(screen.queryByText('Old journey')).toBeNull()
})

test('an incomplete shared search warns even when no message could be read', async () => {
  fakeFetch({ ...sharedList, [`POST ${sharedPath}`]: { body: { results: [], incomplete: true, version: 'partial' } } })
  await findShared()
  await screen.findByText(/messages were unavailable/)
  expect(screen.queryByText('Nothing found.')).toBeNull()
})
