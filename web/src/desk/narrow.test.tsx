// @vitest-environment jsdom

import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'
import type { Me } from '../api'
import { type BeforeLeave, setFocusedPlace } from '../router'
import { beginSession } from '../session'
import { Shell } from '../shell/Shell'
import { type Call, fakeFetch } from '../test/fakes'
import { resetToasts } from '../ui/Toast'
import { SAVE_DELAY_MS } from './useDesk'

const guards = vi.hoisted(() => ({ ask: null as BeforeLeave | null }))

vi.mock('../shell/SectionPage', async () => {
  const { useBeforeLeave } = await import('../router')
  return {
    Loading: () => null,
    SectionPage: ({ route }: { route: { section: string } }) => {
      useBeforeLeave(guards.ask)
      return <div data-testid="page">{route.section}</div>
    },
  }
})

const me: Me = {
  user: { id: 1, email: 'owner@example.com', name: 'Owner' },
  workspaces: [{ id: 1, name: 'Home', role: 'admin' }],
  can_create_workspace: false,
  is_operator: false,
}

const root = {
  split: 'row',
  sizes: [0.7, 0.3],
  children: [
    {
      group: 'ga',
      active: 'ta',
      tabs: [
        { id: 'ta', path: '/w/1/conversations' },
        { id: 'tb', path: '/w/1/knowledge' },
      ],
    },
    { group: 'gb', active: 'tc', tabs: [{ id: 'tc', path: '/w/1/boards' }] },
  ],
}

const two = { v: 1, focus: 'ga', root }

const alone = { v: 1, focus: 'ga', root: { group: 'ga', active: 'ta', tabs: [{ id: 'ta', path: '/w/1/boards' }] } }

const deskOf = (layout: unknown, version = 3) => ({
  id: 9,
  name: '',
  layout,
  version,
  updated_at: '2026-01-01T00:00:00Z',
})

const desks = (layout: unknown) => ({
  'GET /api/workspaces/1/desks/main': { body: deskOf(layout) },
  'PUT /api/workspaces/1/desks/main/layout': (call: { body: unknown }) => {
    const sent = call.body as { version: number; layout: unknown }
    return { body: deskOf(sent.layout, sent.version + 1) }
  },
})

type Screen = { wide: boolean; phone: boolean }

function stubScreen(initial: Partial<Screen> = {}) {
  const state: Screen = { wide: false, phone: false, ...initial }
  const listeners = new Set<() => void>()
  vi.stubGlobal('matchMedia', (q: string) => ({
    get matches() {
      if (q.includes('56.2501rem')) return state.wide
      if (q === '(max-width: 48rem)') return state.phone
      return false
    },
    media: q,
    addEventListener: (_: string, f: () => void) => listeners.add(f),
    removeEventListener: (_: string, f: () => void) => listeners.delete(f),
  }))
  return (next: Partial<Screen>) =>
    act(() => {
      Object.assign(state, next)
      for (const f of listeners) f()
    })
}

const pages = () => screen.getAllByTestId('page').map((p) => p.textContent)
const puts = (calls: Call[]) => calls.filter((c) => c.method === 'PUT')
const savedRoot = (call: Call) => (call.body as { layout: { root: unknown } }).layout.root

async function mount(layout: unknown) {
  window.history.replaceState(null, '', '/w/1/conversations')
  const calls = fakeFetch(desks(layout) as Parameters<typeof fakeFetch>[0])
  render(<Shell me={me} onLogout={() => undefined} />)
  await screen.findByTestId('page')
  await act(async () => {})
  return calls
}

const tabsButton = (name: string | RegExp = /^Tabs, \d+ open$/) => screen.getByRole('button', { name })

function openTabs() {
  fireEvent.click(tabsButton())
  return screen.getByRole('region', { name: 'Tabs' })
}

async function wait(ms: number) {
  await act(async () => {
    vi.advanceTimersByTime(ms)
  })
  await act(async () => {})
}

beforeEach(() => {
  guards.ask = null
  beginSession(1)
  localStorage.clear()
  resetToasts()
})
afterEach(() => {
  cleanup()
  vi.useRealTimers()
  vi.unstubAllGlobals()
  vi.restoreAllMocks()
  setFocusedPlace(null)
})

test('on a narrow screen only the focused pane’s active page is drawn, with no tab strip', async () => {
  stubScreen()
  await mount(two)
  expect(pages()).toEqual(['conversations'])
  expect(screen.queryByRole('tablist')).toBeNull()
  expect(tabsButton('Tabs, 3 open')).toBeTruthy()
})

test('on a tablet the Tabs button sits in a bar at the top of the main area, not in the phone bar', async () => {
  stubScreen()
  await mount(two)
  const main = screen.getByRole('main')
  expect(within(main).getByRole('button', { name: 'Tabs, 3 open' })).toBeTruthy()
  expect(within(screen.getByRole('banner', { name: 'App bar' })).queryByRole('button', { name: /^Tabs/ })).toBeNull()
})

test('on a phone the Tabs button is in the phone bar beside the menu button, and the menu still opens', async () => {
  stubScreen({ phone: true })
  await mount(two)
  const bar = screen.getByRole('banner', { name: 'App bar' })
  await waitFor(() => expect(within(bar).getByRole('button', { name: 'Tabs, 3 open' })).toBeTruthy())
  expect(within(screen.getByRole('main')).queryByRole('button', { name: /^Tabs/ })).toBeNull()
  fireEvent.click(within(bar).getByRole('button', { name: 'Open the menu' }))
  expect(screen.getByRole('main').hasAttribute('inert')).toBe(true)
  expect(within(bar).getByRole('button', { name: 'Close the menu' })).toBeTruthy()
})

test('the switcher lists every tab of every pane, grouped by pane, with the current one marked', async () => {
  stubScreen()
  await mount(two)
  const drawer = openTabs()
  expect(
    within(drawer)
      .getAllByRole('heading', { level: 3 })
      .map((h) => h.textContent),
  ).toEqual(['Pane 1', 'Pane 2'])
  const lists = within(drawer).getAllByRole('list')
  expect(within(lists[0]).getAllByRole('button', { name: /^(Conversations|Knowledge base)$/ })).toHaveLength(2)
  expect(within(lists[1]).getAllByRole('button', { name: 'Boards' })).toHaveLength(1)
  const current = within(drawer)
    .getAllByRole('button', { name: /^(Conversations|Knowledge base|Boards)$/ })
    .filter((b) => b.getAttribute('aria-current') !== null)
  expect(current.map((b) => b.textContent)).toEqual(['Conversations'])
})

test('choosing a tab of another pane shows it and saves focus and active, leaving the splits and sizes as they were', async () => {
  stubScreen()
  const calls = await mount(two)
  vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] })
  fireEvent.click(within(openTabs()).getByRole('button', { name: 'Boards' }))
  expect(pages()).toEqual(['boards'])
  expect(screen.queryByRole('region', { name: 'Tabs' })).toBeNull()
  await wait(SAVE_DELAY_MS)
  expect(puts(calls)).toHaveLength(1)
  const sent = puts(calls)[0].body as { layout: { focus: string } }
  expect(sent.layout.focus).toBe('gb')
  expect(savedRoot(puts(calls)[0])).toEqual(root)
})

test('choosing another tab of the same pane saves that tab as active and keeps the layout’s shape', async () => {
  stubScreen()
  const calls = await mount(two)
  vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] })
  fireEvent.click(within(openTabs()).getByRole('button', { name: 'Knowledge base' }))
  expect(pages()).toEqual(['knowledge'])
  await wait(SAVE_DELAY_MS)
  const saved = savedRoot(puts(calls)[0]) as { split: string; sizes: number[]; children: { active?: string }[] }
  expect(saved.split).toBe('row')
  expect(saved.sizes).toEqual([0.7, 0.3])
  expect(saved.children[0].active).toBe('tb')
})

test('choosing a tab asks the shown page first, and changes nothing while the page keeps its draft', async () => {
  stubScreen()
  const ask = vi.fn<BeforeLeave>(() => undefined)
  guards.ask = ask
  await mount(two)
  fireEvent.click(within(openTabs()).getByRole('button', { name: 'Boards' }))
  expect(ask).toHaveBeenCalledTimes(1)
  expect(pages()).toEqual(['conversations'])
  act(() => ask.mock.calls[0][0]())
  expect(pages()).toEqual(['boards'])
})

test('closing a tab asks its leave guard first, then removes it from the list', async () => {
  stubScreen()
  const ask = vi.fn<BeforeLeave>(() => undefined)
  guards.ask = ask
  await mount(two)
  const drawer = openTabs()
  fireEvent.click(within(drawer).getByRole('button', { name: 'Close Conversations' }))
  expect(ask).toHaveBeenCalledTimes(1)
  expect(pages()).toEqual(['conversations'])
  act(() => ask.mock.calls[0][0]())
  expect(pages()).toEqual(['knowledge'])
  expect(tabsButton('Tabs, 2 open')).toBeTruthy()
})

test('the switcher is shut and the page usable while a guard asks, so its question can be answered', async () => {
  stubScreen()
  guards.ask = vi.fn<BeforeLeave>(() => undefined)
  await mount(two)
  fireEvent.click(within(openTabs()).getByRole('button', { name: 'Close Conversations' }))
  expect(screen.queryByRole('region', { name: 'Tabs' })).toBeNull()
  expect(screen.getByRole('region', { name: 'Conversations' }).hasAttribute('inert')).toBe(false)
})

test('closing a tab that is not shown needs no guard and keeps the switcher open', async () => {
  stubScreen()
  const ask = vi.fn<BeforeLeave>(() => undefined)
  guards.ask = ask
  await mount(two)
  const drawer = openTabs()
  fireEvent.click(within(drawer).getByRole('button', { name: 'Close Boards' }))
  expect(ask).not.toHaveBeenCalled()
  expect(within(drawer).getAllByRole('heading', { level: 3 })).toHaveLength(1)
  expect(pages()).toEqual(['conversations'])
})

test('the desk’s only tab has no close button', async () => {
  stubScreen()
  await mount(alone)
  expect(within(openTabs()).queryByRole('button', { name: /^Close .+/ })).toBeNull()
})

test('the page is inert while the switcher is open, and Escape gives the focus back to the Tabs button', async () => {
  stubScreen()
  await mount(two)
  const page = () => screen.getByRole('region', { name: 'Conversations' })
  expect(page().hasAttribute('inert')).toBe(false)
  const button = tabsButton()
  button.focus()
  fireEvent.click(button)
  expect(page().hasAttribute('inert')).toBe(true)
  fireEvent.keyDown(document.activeElement ?? document.body, { key: 'Escape' })
  expect(screen.queryByRole('region', { name: 'Tabs' })).toBeNull()
  expect(page().hasAttribute('inert')).toBe(false)
  expect(document.activeElement).toBe(button)
})

test('choosing a tab gives the focus to the Tabs button, even where a click does not focus it', async () => {
  stubScreen()
  await mount(two)
  fireEvent.click(within(openTabs()).getByRole('button', { name: 'Boards' }))
  expect(document.activeElement).toBe(tabsButton())
})

test('crossing the breakpoint keeps the desk, and a wide screen finds the panes and sizes it had', async () => {
  const resize = stubScreen()
  const calls = await mount(two)
  fireEvent.click(within(openTabs()).getByRole('button', { name: 'Boards' }))
  resize({ wide: true })
  await waitFor(() => expect(screen.getAllByRole('tablist')).toHaveLength(2))
  expect(pages()).toEqual(['conversations', 'boards'])
  const cells = document.querySelectorAll<HTMLElement>('.desk-cell')
  expect([...cells].map((c) => c.style.flexGrow)).toEqual(['0.7', '0.3'])
  expect(calls.filter((c) => c.method === 'GET' && c.path.endsWith('/desks/main'))).toHaveLength(1)
  expect(screen.getByRole('tab', { name: 'Boards', selected: true })).toBeTruthy()
})
