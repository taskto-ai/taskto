// @vitest-environment jsdom

import { act, cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'
import type { Me } from '../api'
import { BrowserPage } from '../browser/BrowserPage'
import type { DeskConversationNavigation } from '../conversations/ConversationsPage'
import { ConversationsPage } from '../conversations/ConversationsPage'
import { setFocusedPlace } from '../router'
import { beginSession } from '../session'
import { DeskInSidebar as Desk } from '../test/deskSlot'
import { fakeFetch, fakeStreams } from '../test/fakes'
import { resetToasts } from '../ui/Toast'

const disconnects = vi.hoisted(() => ({ count: 0 }))

vi.mock('../browser/novnc', async (original) => {
  class Fake extends EventTarget {
    viewOnly = false
    scaleViewport = false
    resizeSession = true
    focusOnClick = true
    background = ''
    constructor() {
      super()
      queueMicrotask(() => this.dispatchEvent(new Event('connect')))
    }
    disconnect() {
      disconnects.count += 1
    }
    focus() {}
  }
  return { ...(await original<object>()), loadRFB: () => Promise.resolve(Fake) }
})

class ConfirmingSocket extends EventTarget {
  readyState = 1
  send(data: string) {
    const message = JSON.parse(data)
    if (message.type !== 'take') return
    queueMicrotask(() =>
      this.dispatchEvent(new MessageEvent('message', { data: JSON.stringify({ type: 'taken', id: message.id }) })),
    )
  }
}

vi.mock('../shell/SectionPage', () => ({
  Loading: () => null,
  SectionPage: ({
    route,
    workspace,
    conversationNavigation,
  }: {
    route: { section: string; item?: string; workspace: number }
    workspace: { id: number }
    conversationNavigation?: DeskConversationNavigation
  }) => {
    if (route.section === 'conversations' && route.item === 'browser') return <BrowserPage workspace={workspace.id} />
    if (route.section === 'conversations')
      return <ConversationsPage workspace={workspace.id} open={route.item} deskNavigation={conversationNavigation} />
    return <div data-testid="page">{route.section}</div>
  },
}))

const me: Me = {
  user: { id: 1, email: 'owner@example.com', name: 'Owner' },
  workspaces: [{ id: 1, name: 'Home', role: 'admin' }],
  can_create_workspace: false,
  has_password: true,
  password_login: true,
  is_operator: false,
}

const tab = (id: string, path: string) => ({ id, path: `/w/1/${path}` })
const group = (g: string, active: string, ...tabs: { id: string; path: string }[]) => ({ group: g, active, tabs })
const side = (left: unknown, right: unknown) => ({
  v: 1,
  focus: 'gb',
  root: { split: 'row', sizes: [0.5, 0.5], children: [left, right] },
})

const beside = side(group('ga', 'ta', tab('ta', 'home')), group('gb', 'tb', tab('tb', 'conversations/browser')))
const lists = side(group('ga', 'ta', tab('ta', 'conversations')), group('gb', 'tb', tab('tb', 'conversations')))

const status = {
  enabled: true,
  browsers: {
    personal: { available: true, running: true, live: true, tabs: [] },
    testing: { available: true, running: false, live: false },
  },
}

const deskOf = (layout: unknown) => ({ id: 4, name: '', layout, version: 1, updated_at: '2026-01-01T00:00:00Z' })

async function mount(layout: unknown, at = '/w/1/conversations') {
  window.history.replaceState(null, '', at)
  fakeStreams()
  const calls = fakeFetch({
    'GET /api/workspaces/1/desks': { body: { desks: [{ id: 4, name: '', updated_at: '' }] } },
    'GET /api/workspaces/1/desks/main': { body: deskOf(layout) },
    'PUT /api/workspaces/1/desks/main/layout': (call: { body: unknown }) => {
      const sent = call.body as { version: number; layout: unknown }
      return { body: { ...deskOf(sent.layout), version: sent.version + 1 } }
    },
    'GET /api/me/browser': { body: status },
    'GET /api/workspaces/1/conversations': { body: { conversations: [] } },
  } as Parameters<typeof fakeFetch>[0])
  render(<Desk me={me} workspace={me.workspaces[0]} path={window.location.pathname} failed={null} />)
  await act(async () => {})
  return calls
}

beforeEach(() => {
  beginSession(1)
  localStorage.clear()
  resetToasts()
  disconnects.count = 0
})
afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
  vi.restoreAllMocks()
  setFocusedPlace(null)
})

test('the browser panel’s own Close closes its tab and ends the live view once', async () => {
  vi.stubGlobal('WebSocket', ConfirmingSocket)
  await mount(beside, '/w/1/conversations/browser')
  await screen.findByRole('button', { name: 'Take over' })
  fireEvent.click(screen.getByRole('button', { name: 'Take over' }))
  expect(await screen.findByText(/Your clicks and typing go to the browser/)).toBeTruthy()
  await waitFor(() => expect(document.querySelector('.ui-browser-live[data-interactive]')).toBeTruthy())
  expect(disconnects.count).toBe(0)
  fireEvent.click(screen.getByRole('button', { name: 'Close' }))
  await waitFor(() => expect(screen.queryByRole('region', { name: 'The agent’s browser' })).toBeNull())
  expect(screen.queryByRole('button', { name: 'Give the browser back' })).toBeNull()
  expect(document.querySelector('.ui-browser-live')).toBeNull()
  expect(screen.getAllByTestId('page').map((el) => el.textContent)).toEqual(['home'])
  expect(disconnects.count).toBe(1)
})

test('maximizing the other pane keeps the conversation list mounted and its scroll position', async () => {
  await mount(lists)
  await waitFor(() => expect(document.querySelector('[data-pane="ga"] .ui-chat-list')).toBeTruthy())
  const list = document.querySelector('[data-pane="ga"] .ui-chat-list') as HTMLElement
  list.scrollTop = 140
  fireEvent.click(screen.getAllByRole('button', { name: 'Pane actions and tabs' })[1])
  fireEvent.click(screen.getByRole('menuitem', { name: 'Maximize pane' }))
  expect(list.isConnected).toBe(true)
  expect(list.closest('[hidden]')).toBeTruthy()
  expect(document.querySelector('[data-pane="gb"] .ui-chat-list')).toBeTruthy()
  fireEvent.click(screen.getByRole('button', { name: 'Pane actions and tabs' }))
  fireEvent.click(screen.getByRole('menuitem', { name: 'Restore panes' }))
  expect(document.querySelector('[data-pane="ga"] .ui-chat-list')).toBe(list)
  expect(list.closest('[hidden]')).toBeNull()
  expect(list.scrollTop).toBe(140)
  expect(document.querySelector('[data-pane="gb"] .ui-chat-list')).toBeNull()
})
