// @vitest-environment jsdom

import { cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'
import type { ConversationListItem } from '../api'
import { parseRoute, usePath } from '../router'
import { beginSession, endSession } from '../session'
import { fakeFetch, fakeStreams } from '../test/fakes'
import { claimDrafts, forgetDrafts } from '../uiState'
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
  model: null,
  ...extra,
})

function Page() {
  const route = parseRoute(usePath())
  return <ConversationsPage workspace={1} open={route?.item} streams={fakeStreams().factory} />
}

const LISTS = {
  'GET /api/workspaces/1/conversations': { body: { conversations: [item(1, 'Own one')] } },
  'GET /api/workspaces/1/conversations?shared=true': {
    body: { conversations: [item(2, 'Theirs', { role: 'viewer', owner: { id: 2, name: 'Eve' } })] },
  },
  'GET /api/workspaces/1/conversations?archived=true': {
    body: { conversations: [item(3, 'Old one', { archived_at: '2026-11-01T00:00:00.000Z' })] },
  },
  'GET /api/workspaces/1/conversations?archived=true&shared=true': {
    body: {
      conversations: [
        item(4, 'Theirs old', {
          role: 'viewer',
          owner: { id: 2, name: 'Eve' },
          archived_at: '2026-11-01T00:00:00.000Z',
        }),
      ],
    },
  },
}

const list = () => within(screen.getByRole('region', { name: 'Conversations' }))
const choice = (name: string) => list().getByRole('radio', { name }) as HTMLInputElement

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
})

test('the header is one row with the title, search, New, the menu and Hide list, then the filter and Routines', async () => {
  fakeFetch(LISTS)
  const { container } = render(<Page />)
  await screen.findByText('Own one')
  const head = container.querySelector('.ui-pane-head') as HTMLElement
  expect(head.children).toHaveLength(3)
  const bar = head.children[0] as HTMLElement
  expect(
    within(bar)
      .getAllByRole('button')
      .map((b) => b.getAttribute('aria-label') ?? b.textContent),
  ).toEqual(['Search my conversations', 'New', 'More actions for Conversations', 'Hide list'])
  expect(within(bar).getByRole('heading', { level: 1, name: 'Conversations' })).toBeTruthy()
  expect(within(bar).getByRole('button', { name: 'New' }).className).toContain('ui-button-primary')
  const group = within(head).getByRole('radiogroup', { name: 'Which conversations' })
  expect(
    within(group)
      .getAllByRole('radio')
      .map((r) => r.getAttribute('aria-label') ?? r.closest('label')?.textContent),
  ).toEqual(['Mine', 'Shared with me', 'Archived'])
  expect(choice('Mine').checked).toBe(true)
  expect(
    new Set(
      within(group)
        .getAllByRole('radio')
        .map((r) => r.getAttribute('name')),
    ).size,
  ).toBe(1)
})

test('each of the three lists can be reached, and the shared list can also show what was archived', async () => {
  const calls = fakeFetch(LISTS)
  render(<Page />)
  await screen.findByText('Own one')
  fireEvent.click(choice('Shared with me'))
  await screen.findByText('Theirs')
  expect(calls.at(-1)?.path).toBe('/api/workspaces/1/conversations?shared=true')
  fireEvent.click(list().getByRole('button', { name: 'Shared archive' }))
  await screen.findByText('Theirs old')
  expect(calls.at(-1)?.path).toBe('/api/workspaces/1/conversations?archived=true&shared=true')
  expect(choice('Shared with me').checked).toBe(true)
  fireEvent.click(choice('Archived'))
  await screen.findByText('Old one')
  expect(calls.at(-1)?.path).toBe('/api/workspaces/1/conversations?archived=true')
  expect(list().queryByRole('button', { name: 'Shared archive' })).toBeNull()
  fireEvent.click(choice('Mine'))
  await screen.findByText('Own one')
  expect(calls.findLast((call) => call.path.includes('/conversations'))?.path).toBe('/api/workspaces/1/conversations')
})

test('the choice is kept for this person and workspace, and is gone once they sign out', async () => {
  fakeFetch(LISTS)
  const first = render(<Page />)
  await screen.findByText('Own one')
  fireEvent.click(choice('Archived'))
  await screen.findByText('Old one')
  first.unmount()
  render(<Page />)
  await screen.findByText('Old one')
  expect(choice('Archived').checked).toBe(true)
  cleanup()
  forgetDrafts()
  claimDrafts(1)
  render(<Page />)
  await screen.findByText('Own one')
  expect(choice('Mine').checked).toBe(true)
})

test('shared and archived together come back as they were left', async () => {
  fakeFetch(LISTS)
  const first = render(<Page />)
  await screen.findByText('Own one')
  fireEvent.click(choice('Shared with me'))
  fireEvent.click(await list().findByRole('button', { name: 'Shared archive' }))
  await screen.findByText('Theirs old')
  first.unmount()
  render(<Page />)
  await screen.findByText('Theirs old')
  expect(choice('Shared with me').checked).toBe(true)
  expect(list().getByRole('button', { name: 'Shared archive' }).getAttribute('aria-pressed')).toBe('true')
})

test('the choices are one native radio group, so one tab stop and the arrow keys move inside it', async () => {
  fakeFetch(LISTS)
  render(<Page />)
  await screen.findByText('Own one')
  const radios = within(list().getByRole('radiogroup')).getAllByRole('radio') as HTMLInputElement[]
  expect(radios.every((r) => r.type === 'radio' && r.name === radios[0].name)).toBe(true)
  const checked = radios.filter((r) => r.checked)
  expect(checked).toHaveLength(1)
  expect(checked[0].closest('label')?.textContent).toBe('Mine')
})

test('the list offers Hide list directly while Routines has its own link', async () => {
  fakeFetch({ ...LISTS, 'GET /api/workspaces/1/routines': { body: { routines: [] } } })
  render(<Page />)
  await screen.findByText('Own one')
  expect(list().getByRole('button', { name: 'Hide list' })).toBeTruthy()
  expect(screen.queryByRole('menuitem', { name: 'Routines' })).toBeNull()
})

test('Routines is a row of its own under the filter, in the tab order, and opens its page', async () => {
  fakeFetch({ ...LISTS, 'GET /api/workspaces/1/routines': { body: { routines: [] } } })
  const { container } = render(<Page />)
  await screen.findByText('Own one')
  const head = container.querySelector('.ui-pane-head') as HTMLElement
  const group = within(head).getByRole('radiogroup', { name: 'Which conversations' })
  const link = within(head).getByRole('link', { name: 'Routines' }) as HTMLAnchorElement
  expect(group.nextElementSibling?.contains(link)).toBe(true)
  expect(link.getAttribute('href')).toBe('/w/1/conversations/routines')
  expect(link.tabIndex).toBe(0)
  link.focus()
  expect(document.activeElement).toBe(link)
  fireEvent.click(link)
  await waitFor(() => expect(window.location.pathname).toBe('/w/1/conversations/routines'))
})

test('the menu always has Trash, and offers to select only where there are conversations of your own', async () => {
  fakeFetch(LISTS)
  render(<Page />)
  await screen.findByText('Own one')
  const items = async () => {
    fireEvent.click(list().getByRole('button', { name: 'More actions for Conversations' }))
    const found = (await screen.findAllByRole('menuitem')).map((i) => i.textContent)
    fireEvent.keyDown(screen.getByRole('menu'), { key: 'Escape' })
    return found
  }
  expect(await items()).toEqual(['Select conversations', 'Trash'])
  fireEvent.click(choice('Archived'))
  await screen.findByText('Old one')
  expect(await items()).toEqual(['Trash'])
})

test('choosing to select moves the focus to the selection bar, and Cancel gives it back to the menu', async () => {
  fakeFetch(LISTS)
  render(<Page />)
  await screen.findByText('Own one')
  const menu = () => list().getByRole('button', { name: 'More actions for Conversations' })
  fireEvent.click(menu())
  fireEvent.click(await screen.findByRole('menuitem', { name: 'Select conversations' }))
  const cancel = list().getByRole('button', { name: 'Cancel' })
  await waitFor(() => expect(document.activeElement).toBe(cancel))
  fireEvent.click(list().getByRole('checkbox', { name: 'Select Own one' }))
  expect(list().getByText('1 selected')).toBeTruthy()
  fireEvent.click(cancel)
  expect(list().queryByRole('checkbox')).toBeNull()
  await waitFor(() => expect(document.activeElement).toBe(menu()))
})

test('moving an owned conversation to Trash requires confirmation and restore uses its own route', async () => {
  let trashed = false
  const calls = fakeFetch({
    'GET /api/workspaces/1/conversations': () => ({ body: { conversations: trashed ? [] : [item(7, 'Notes')] } }),
    'POST /api/workspaces/1/conversations/7/trash': () => {
      trashed = true
      return { status: 204 }
    },
    'GET /api/workspaces/1/conversations/trash': {
      body: {
        conversations: [
          { id: 7, title: 'Notes', trashed_at: '2026-12-01T00:00:00Z', restore_before: '2026-12-31T00:00:00Z' },
        ],
      },
    },
    'POST /api/workspaces/1/conversations/7/restore': () => {
      trashed = false
      return { status: 204 }
    },
  })
  render(<Page />)
  const confirm = async () => {
    fireEvent.click(await screen.findByRole('button', { name: 'More actions for Notes' }))
    fireEvent.click(await screen.findByRole('menuitem', { name: 'Move to Trash' }))
    await screen.findByText(/restore it for 30 days/)
  }
  await confirm()
  fireEvent.click(screen.getByRole('button', { name: 'Cancel' }))
  expect(calls.some((c) => c.method === 'POST')).toBe(false)
  await confirm()
  fireEvent.click(screen.getByRole('button', { name: 'Move to Trash' }))
  await waitFor(() => expect(list().queryByText('Notes')).toBeNull())
  fireEvent.click(screen.getByRole('button', { name: 'More actions for Conversations' }))
  fireEvent.click(await screen.findByRole('menuitem', { name: 'Trash' }))
  await screen.findByText(/Restore before/)
  fireEvent.click(screen.getByRole('button', { name: 'Restore Notes' }))
  await waitFor(() => expect(list().getByText('Notes')).toBeTruthy())
  expect(calls.filter((c) => c.method === 'POST').map((c) => c.path)).toEqual([
    '/api/workspaces/1/conversations/7/trash',
    '/api/workspaces/1/conversations/7/restore',
  ])
})

test('the list blocks deletion when waiting or unknown and offers no delete action to a guest', async () => {
  fakeFetch({
    ...LISTS,
    'GET /api/workspaces/1/conversations': {
      body: {
        conversations: [item(1, 'Waiting', { pending_questions: 1 }), item(2, 'Unknown', { state_unknown: true })],
      },
    },
  })
  render(<Page />)
  for (const name of ['Waiting', 'Unknown']) {
    fireEvent.click(await screen.findByRole('button', { name: `More actions for ${name}` }))
    const action = await screen.findByRole('menuitem', { name: 'Move to Trash' })
    expect(action.getAttribute('aria-disabled')).toBe('true')
    fireEvent.keyDown(action, { key: 'Escape' })
  }
  fireEvent.click(choice('Shared with me'))
  await screen.findByText('Theirs')
  expect(screen.queryByRole('button', { name: 'More actions for Theirs' })).toBeNull()
})

test('a conversation’s row menu ends with Move to Trash, after a line', async () => {
  fakeFetch(LISTS)
  render(<Page />)
  await screen.findByText('Own one')
  fireEvent.click(list().getByRole('button', { name: 'More actions for Own one' }))
  const trash = await screen.findByRole('menuitem', { name: 'Move to Trash' })
  expect(screen.getAllByRole('menuitem').at(-1)).toBe(trash)
  expect(trash.previousElementSibling?.tagName).toBe('HR')
})
