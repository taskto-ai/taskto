// @vitest-environment jsdom

import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'
import type { Me } from '../api'
import { type BeforeLeave, setFocusedPlace, useOpenInTab, usePath } from '../router'
import { beginSession } from '../session'
import { DeskInSidebar as Desk } from '../test/deskSlot'
import { fakeFetch } from '../test/fakes'
import { resetToasts } from '../ui/Toast'
import { openTabHandler } from './open'

const guards = vi.hoisted(() => ({ by: {} as Record<string, BeforeLeave> }))

vi.mock('../shell/SectionPage', async () => {
  const { useBeforeLeave: guard, useOpenInTab: useOpen } = await import('../router')
  return {
    Loading: () => null,
    SectionPage: ({ route }: { route: { section: string; item?: string } }) => {
      guard(guards.by[`${route.section}:${route.item ?? ''}`] ?? null)
      const open = useOpen()
      return (
        <div data-testid="page" data-page={`${route.section}${route.item ? `:${route.item}` : ''}`}>
          <button type="button" onClick={() => open('/w/1/conversations/7')}>
            Open 7
          </button>
        </div>
      )
    },
  }
})

const me: Me = {
  user: { id: 1, email: 'owner@example.com', name: 'Owner' },
  workspaces: [{ id: 1, name: 'Home', role: 'admin' }],
  can_create_workspace: false,
  has_password: true,
  password_login: true,
  is_operator: false,
}

const group = (g: string, active: string, ...tabs: [string, string][]) => ({
  group: g,
  active,
  tabs: tabs.map(([id, path]) => ({ id, path })),
})
const chatAndBoards = (...chats: [string, string][]) => ({
  v: 1,
  focus: 'ga',
  root: {
    split: 'row',
    sizes: [0.5, 0.5],
    children: [group('ga', chats[0][0], ...chats), group('gb', 'tc', ['tc', '/w/1/boards'])],
  },
})

const deskOf = (layout: unknown) => ({ id: 9, name: '', layout, version: 3, updated_at: '2026-01-01T00:00:00Z' })

function Harness() {
  const path = usePath()
  return <Desk me={me} workspace={me.workspaces[0]} path={path} failed={null} />
}

function Alone() {
  const open = useOpenInTab()
  return (
    <button type="button" onClick={() => open('/w/1/conversations/7')}>
      Open 7
    </button>
  )
}

const shown = () => screen.getAllByTestId('page').map((p) => p.dataset.page)
const tabsOf = (pane: number) => within(screen.getAllByRole('region')[pane]).getAllByRole('tab').length

async function mount(layout: unknown, at: string) {
  window.history.replaceState(null, '', at)
  fakeFetch({
    'GET /api/workspaces/1/desks/main': { body: deskOf(layout) },
    'PUT /api/workspaces/1/desks/main/layout': (call: { body: unknown }) => ({
      body: deskOf((call.body as { layout: unknown }).layout),
    }),
  })
  render(<Harness />)
  await waitFor(() => expect(screen.getAllByTestId('page').length).toBeGreaterThan(0))
  await act(async () => {})
}

beforeEach(() => {
  guards.by = {}
  beginSession(1)
  localStorage.clear()
  resetToasts()
})
afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
  vi.restoreAllMocks()
  setFocusedPlace(null)
})

test('opening in a tab adds a tab to the pane it was asked from, keeps the old tab and takes the address', async () => {
  await mount(chatAndBoards(['ta', '/w/1/conversations/5']), '/w/1/conversations/5')
  fireEvent.click(within(screen.getAllByRole('region')[0]).getByRole('button', { name: 'Open 7' }))
  await waitFor(() => expect(shown()).toEqual(['conversations:7', 'boards']))
  expect(tabsOf(0)).toBe(2)
  expect(tabsOf(1)).toBe(1)
  await waitFor(() => expect(window.location.pathname).toBe('/w/1/conversations/7'))
})

test('opening in a tab from a pane without the focus opens it in that pane', async () => {
  await mount(chatAndBoards(['ta', '/w/1/conversations/5']), '/w/1/conversations/5')
  fireEvent.click(within(screen.getAllByRole('region')[1]).getByRole('button', { name: 'Open 7' }))
  await waitFor(() => expect(shown()).toEqual(['conversations:5', 'conversations:7']))
  expect(tabsOf(0)).toBe(1)
  expect(tabsOf(1)).toBe(2)
})

test('a path already open in a tab of the pane activates that tab and adds none', async () => {
  await mount(chatAndBoards(['ta', '/w/1/conversations/5'], ['tb', '/w/1/conversations/7']), '/w/1/conversations/5')
  fireEvent.click(within(screen.getAllByRole('region')[0]).getByRole('button', { name: 'Open 7' }))
  await waitFor(() => expect(shown()).toEqual(['conversations:7', 'boards']))
  expect(tabsOf(0)).toBe(2)
})

test('opening in a tab asks the page it hides and waits for it', async () => {
  const ask = vi.fn()
  guards.by['conversations:5'] = ask
  await mount(chatAndBoards(['ta', '/w/1/conversations/5']), '/w/1/conversations/5')
  fireEvent.click(within(screen.getAllByRole('region')[0]).getByRole('button', { name: 'Open 7' }))
  await act(async () => {})
  expect(ask).toHaveBeenCalledTimes(1)
  expect(tabsOf(0)).toBe(1)
  act(() => (ask.mock.calls[0][0] as () => void)())
  await waitFor(() => expect(tabsOf(0)).toBe(2))
})

test('whoever asked for the tab is told only once the page it hides let it open', async () => {
  const ask = vi.fn()
  const opened = vi.fn()
  guards.by['conversations:5'] = ask
  await mount(chatAndBoards(['ta', '/w/1/conversations/5']), '/w/1/conversations/5')
  let taken: boolean | undefined
  act(() => {
    taken = openTabHandler()?.('/w/1/conversations/7', undefined, opened)
  })
  await act(async () => {})
  expect(taken).toBe(true)
  expect(ask).toHaveBeenCalledTimes(1)
  expect(opened).not.toHaveBeenCalled()
  expect(tabsOf(0)).toBe(1)
  act(() => (ask.mock.calls[0][0] as () => void)())
  await waitFor(() => expect(tabsOf(0)).toBe(2))
  expect(opened).toHaveBeenCalledTimes(1)
})

test('outside a desk opening in a tab navigates in place', async () => {
  window.history.replaceState(null, '', '/w/1/conversations/5')
  render(<Alone />)
  fireEvent.click(screen.getByRole('button', { name: 'Open 7' }))
  await waitFor(() => expect(window.location.pathname).toBe('/w/1/conversations/7'))
})
