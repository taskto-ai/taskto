// @vitest-environment jsdom

import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'
import type { Me } from '../api'
import { translatorFor } from '../i18n'
import { WIDE } from '../media'
import { EMAIL_CONFIRM_PATH } from '../notifications/api'
import { type BeforeLeave, navigate, setFocusedPlace } from '../router'
import { beginSession } from '../session'
import { Shell } from '../shell/Shell'
import { type Call, fakeFetch } from '../test/fakes'
import { ptBR } from '../test/locales'
import { resetToasts } from '../ui/Toast'
import { SAVE_DELAY_MS } from './useDesk'

const guards = vi.hoisted(() => ({ ask: null as BeforeLeave | null, mounts: {} as Record<string, number> }))

vi.mock('../shell/SectionPage', async () => {
  const { useBeforeLeave } = await import('../router')
  const { useEffect } = await import('react')
  return {
    Loading: () => null,
    SectionPage: ({ route }: { route: { section: string } }) => {
      useBeforeLeave(guards.ask)
      useEffect(() => {
        guards.mounts[route.section] = (guards.mounts[route.section] ?? 0) + 1
      }, [route.section])
      return (
        <div data-testid="page">
          {route.section}
          <input aria-label={`draft ${route.section}`} />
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
      if (q === WIDE) return state.wide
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
  return screen.getByRole('dialog', { name: 'Tabs' })
}

async function wait(ms: number) {
  await act(async () => {
    vi.advanceTimersByTime(ms)
  })
  await act(async () => {})
}

beforeEach(() => {
  guards.ask = null
  guards.mounts = {}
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

test('widening the screen with the Desks list open shuts it before the page’s guard asks', async () => {
  const resize = stubScreen()
  const ask = vi.fn<BeforeLeave>(() => undefined)
  guards.ask = ask
  await mount(alone)
  fireEvent.click(screen.getByRole('button', { name: /^Account/ }))
  fireEvent.click(screen.getByRole('menuitem', { name: 'Desktops' }))
  expect(screen.getByRole('dialog', { name: 'Desktops' })).toBeTruthy()
  resize({ wide: true })
  await waitFor(() => expect(ask).toHaveBeenCalledTimes(1))
  expect(screen.queryByRole('dialog', { name: 'Desktops' })).toBeNull()
  expect(document.body.querySelector('[inert]')).toBeNull()
})

test('the Desks list does not reopen when the desk comes back after a page that replaces it', async () => {
  stubScreen()
  await mount(alone)
  fireEvent.click(screen.getByRole('button', { name: /^Account/ }))
  fireEvent.click(screen.getByRole('menuitem', { name: 'Desktops' }))
  expect(screen.getByRole('dialog', { name: 'Desktops' })).toBeTruthy()
  act(() => navigate(EMAIL_CONFIRM_PATH))
  await waitFor(() => expect(screen.queryByTestId('page')).toBeNull())
  expect(screen.queryByRole('dialog', { name: 'Desktops' })).toBeNull()
  act(() => navigate('/w/1/conversations'))
  await screen.findByTestId('page')
  expect(screen.queryByRole('dialog', { name: 'Desktops' })).toBeNull()
})

test('the focus is not lost when the Tabs button goes away because another device left one tab', async () => {
  stubScreen()
  const calls = fakeFetch({
    'GET /api/workspaces/1/desks/main': { body: deskOf(two) },
    'PUT /api/workspaces/1/desks/main/layout': (call: { body: unknown }) =>
      (call.body as { version: number }).version === 3
        ? { status: 409, body: { error: 'changed', code: 'desk_changed', current: deskOf(alone, 7) } }
        : { body: deskOf(alone, 8) },
  } as Parameters<typeof fakeFetch>[0])
  window.history.replaceState(null, '', '/w/1/conversations')
  render(<Shell me={me} onLogout={() => undefined} />)
  await screen.findByTestId('page')
  await act(async () => {})
  tabsButton('Tabs, 3 open').focus()
  expect(document.activeElement).toBe(tabsButton())
  vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] })
  act(() => navigate('/w/1/apps'))
  await wait(SAVE_DELAY_MS)
  expect(puts(calls)).toHaveLength(1)
  expect(screen.queryByRole('button', { name: /^Tabs/ })).toBeNull()
  expect(document.activeElement).not.toBe(document.body)
  expect(document.activeElement).toBe(document.querySelector('.desk-pane'))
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
  expect(within(lists[0]).getAllByRole('button', { name: /^(Conversations|Files & Docs)$/ })).toHaveLength(2)
  expect(within(lists[1]).getAllByRole('button', { name: 'Boards' })).toHaveLength(1)
  const current = within(drawer)
    .getAllByRole('button', { name: /^(Conversations|Files & Docs|Boards)$/ })
    .filter((b) => b.getAttribute('aria-current') !== null)
  expect(current.map((b) => b.textContent)).toEqual(['Conversations'])
})

test('choosing a tab of another pane shows it and saves focus and active, leaving the splits and sizes as they were', async () => {
  stubScreen()
  const calls = await mount(two)
  vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] })
  fireEvent.click(within(openTabs()).getByRole('button', { name: 'Boards' }))
  expect(pages()).toEqual(['boards'])
  expect(screen.queryByRole('dialog', { name: 'Tabs' })).toBeNull()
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
  fireEvent.click(within(openTabs()).getByRole('button', { name: 'Files & Docs' }))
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
  expect(screen.queryByRole('dialog', { name: 'Tabs' })).toBeNull()
  expect(screen.getByRole('region', { name: 'Conversations' }).hasAttribute('inert')).toBe(false)
})

test('closing a tab that is not shown needs no guard, keeps the switcher open and the saved split as it was', async () => {
  stubScreen()
  const ask = vi.fn<BeforeLeave>(() => undefined)
  guards.ask = ask
  const calls = await mount(two)
  vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] })
  const drawer = openTabs()
  fireEvent.click(within(drawer).getByRole('button', { name: 'Close Files & Docs' }))
  expect(ask).not.toHaveBeenCalled()
  expect(within(drawer).getAllByRole('heading', { level: 3 })).toHaveLength(2)
  expect(pages()).toEqual(['conversations'])
  await wait(SAVE_DELAY_MS)
  const saved = savedRoot(puts(calls)[0]) as { split: string; sizes: number[]; children: { tabs: unknown[] }[] }
  expect(saved.split).toBe('row')
  expect(saved.sizes).toEqual([0.7, 0.3])
  expect(saved.children.map((c) => c.tabs.length)).toEqual([1, 1])
})

test('the only tab of a pane has no close button while another pane exists, so the narrow desk never drops a pane or its sizes', async () => {
  stubScreen()
  const calls = await mount(two)
  vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] })
  const drawer = openTabs()
  expect(within(drawer).queryByRole('button', { name: 'Close Boards' })).toBeNull()
  expect(within(drawer).getByRole('button', { name: 'Close Files & Docs' })).toBeTruthy()
  fireEvent.click(within(drawer).getByRole('button', { name: 'Close Files & Docs' }))
  expect(within(drawer).queryByRole('button', { name: /^Close / })).toBeNull()
  await wait(SAVE_DELAY_MS)
  expect(puts(calls)).toHaveLength(1)
  expect((savedRoot(puts(calls)[0]) as { sizes: number[] }).sizes).toEqual([0.7, 0.3])
})

test('with one tab the desk has no Tabs button on a tablet, and no empty bar above the page', async () => {
  stubScreen()
  await mount(alone)
  expect(screen.queryByRole('button', { name: /^Tabs/ })).toBeNull()
  expect(document.querySelector('.desk-narrow-bar')).toBeNull()
})

test('with one tab the phone bar has no Tabs button either', async () => {
  stubScreen({ phone: true })
  await mount(alone)
  expect(screen.queryByRole('button', { name: /^Tabs/ })).toBeNull()
  expect(screen.getByRole('button', { name: 'Open the menu' })).toBeTruthy()
})

test('the desk’s only tab has no close button, and the Desks list shows no tab list', async () => {
  stubScreen()
  await mount(alone)
  fireEvent.click(screen.getByRole('button', { name: /^Account/ }))
  fireEvent.click(screen.getByRole('menuitem', { name: 'Desktops' }))
  const drawer = screen.getByRole('dialog', { name: 'Desktops' })
  expect(within(drawer).queryByRole('button', { name: /^Close .+/ })).toBeNull()
  expect(within(drawer).queryAllByRole('heading', { level: 3 })).toEqual([])
})

test('the account menu has no Desks entry on a wide screen, where the desk menu is in the sidebar', async () => {
  stubScreen({ wide: true })
  await mount(alone)
  fireEvent.click(screen.getByRole('button', { name: /^Account/ }))
  expect(screen.getByRole('menuitem', { name: 'Your account' })).toBeTruthy()
  expect(screen.queryByRole('menuitem', { name: 'Desktops' })).toBeNull()
})

test('on a phone the Desks entry shuts the menu drawer and opens the desk list, and Escape leaves the focus in the page', async () => {
  stubScreen({ phone: true })
  await mount(alone)
  fireEvent.click(screen.getByRole('button', { name: 'Open the menu' }))
  fireEvent.click(screen.getByRole('button', { name: /^Account/ }))
  fireEvent.click(screen.getByRole('menuitem', { name: 'Desktops' }))
  expect(screen.getByRole('dialog', { name: 'Desktops' })).toBeTruthy()
  expect(screen.getByRole('button', { name: 'Open the menu' })).toBeTruthy()
  fireEvent.keyDown(document.activeElement ?? document.body, { key: 'Escape' })
  expect(screen.queryByRole('dialog', { name: 'Desktops' })).toBeNull()
  expect(document.activeElement).not.toBe(document.body)
})

test('the Tabs button appears when a second tab arrives from another device, and the focus stays where it was', async () => {
  stubScreen()
  const calls = fakeFetch({
    'GET /api/workspaces/1/desks/main': { body: deskOf(alone) },
    'PUT /api/workspaces/1/desks/main/layout': (call: { body: unknown }) =>
      (call.body as { version: number }).version === 3
        ? { status: 409, body: { error: 'changed', code: 'desk_changed', current: deskOf(two, 7) } }
        : { body: deskOf(two, 8) },
  } as Parameters<typeof fakeFetch>[0])
  window.history.replaceState(null, '', '/w/1/boards')
  render(<Shell me={me} onLogout={() => undefined} />)
  await screen.findByTestId('page')
  await act(async () => {})
  expect(screen.queryByRole('button', { name: /^Tabs/ })).toBeNull()
  const field = document.createElement('input')
  document.body.append(field)
  field.focus()
  vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] })
  act(() => navigate('/w/1/apps'))
  await wait(SAVE_DELAY_MS)
  expect(puts(calls)).toHaveLength(1)
  expect(tabsButton('Tabs, 3 open')).toBeTruthy()
  expect(document.activeElement).toBe(field)
  field.remove()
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
  expect(screen.queryByRole('dialog', { name: 'Tabs' })).toBeNull()
  expect(page().hasAttribute('inert')).toBe(false)
  expect(document.activeElement).toBe(button)
})

test('choosing a tab gives the focus to the Tabs button, even where a click does not focus it', async () => {
  stubScreen()
  await mount(two)
  fireEvent.click(within(openTabs()).getByRole('button', { name: 'Boards' }))
  expect(document.activeElement).toBe(tabsButton())
})

test('the switcher is a modal dialog: the opener says so and the rest of the app, the bar included, is inert while it is open', async () => {
  stubScreen({ phone: true })
  await mount(two)
  const button = await waitFor(() => tabsButton())
  const bar = screen.getByRole('banner', { name: 'App bar' })
  expect(button.getAttribute('aria-haspopup')).toBe('dialog')
  expect(bar.closest('[inert]')).toBeNull()
  button.focus()
  fireEvent.click(button)
  const drawer = screen.getByRole('dialog', { name: 'Tabs' })
  expect(drawer.getAttribute('aria-modal')).toBe('true')
  expect(drawer.closest('[inert]')).toBeNull()
  expect(bar.closest('[inert]')).not.toBeNull()
  expect(button.closest('[inert]')).not.toBeNull()
  fireEvent.keyDown(document.activeElement ?? document.body, { key: 'Escape' })
  expect(screen.queryByRole('dialog', { name: 'Tabs' })).toBeNull()
  expect(bar.closest('[inert]')).toBeNull()
  expect(document.activeElement).toBe(button)
})

function stubWidth(initial: number) {
  const listeners = new Set<() => void>()
  let width = initial
  const px = (rem: string) => Math.floor(Number.parseFloat(rem) * 16 * 64) / 64
  const holds = (q: string) => {
    const m = /^\((max-width: |min-width: |width > )([\d.]+)rem\)$/.exec(q)
    if (!m) return false
    const limit = px(m[2])
    return m[1] === 'max-width: ' ? width <= limit : m[1] === 'min-width: ' ? width >= limit : width > limit
  }
  vi.stubGlobal('matchMedia', (q: string) => ({
    get matches() {
      return holds(q)
    },
    media: q,
    addEventListener: (_: string, f: () => void) => listeners.add(f),
    removeEventListener: (_: string, f: () => void) => listeners.delete(f),
  }))
  return (next: number) =>
    act(() => {
      width = next
      for (const f of listeners) f()
    })
}

test('at exactly 56.25rem the desk is the narrow one, and one pixel wider it is the wide one', async () => {
  const resize = stubWidth(900)
  await mount(two)
  expect(screen.queryByRole('tablist')).toBeNull()
  expect(tabsButton('Tabs, 3 open')).toBeTruthy()
  resize(901)
  await waitFor(() => expect(screen.getAllByRole('tablist')).toHaveLength(2))
  resize(900)
  await waitFor(() => expect(screen.queryByRole('tablist')).toBeNull())
  expect(tabsButton('Tabs, 3 open')).toBeTruthy()
})

test('the Tabs button’s name has a singular form in Portuguese', () => {
  const pt = translatorFor('pt-BR', ptBR)
  expect(pt('desk.tabsButton', { count: 1 })).toBe('Abas, 1 aberta')
  expect(pt('desk.tabsButton', { count: 3 })).toBe('Abas, 3 abertas')
})

test('widening the screen with the switcher open shuts it before the page’s guard asks, so the question can be answered', async () => {
  const resize = stubScreen()
  const ask = vi.fn<BeforeLeave>(() => undefined)
  guards.ask = ask
  await mount(two)
  const button = tabsButton()
  button.focus()
  fireEvent.click(button)
  expect(screen.getByRole('dialog', { name: 'Tabs' })).toBeTruthy()
  resize({ wide: true })
  await waitFor(() => expect(ask).toHaveBeenCalledTimes(1))
  expect(screen.queryByRole('dialog', { name: 'Tabs' })).toBeNull()
  expect(screen.getByRole('region', { name: 'Conversations' }).closest('[inert]')).toBeNull()
  expect(document.body.querySelector('[inert]')).toBeNull()
  expect(screen.queryByRole('tablist')).toBeNull()
  act(() => ask.mock.calls[0][0]())
  await waitFor(() => expect(screen.getAllByRole('tablist')).toHaveLength(2))
})

test('crossing the breakpoint keeps the desk, and a wide screen finds the panes and sizes it had', async () => {
  const resize = stubScreen()
  const calls = await mount(two)
  fireEvent.click(within(openTabs()).getByRole('button', { name: 'Boards' }))
  resize({ wide: true })
  await waitFor(() => expect(screen.getAllByRole('tablist')).toHaveLength(2))
  expect(pages()).toEqual(['conversations', 'boards'])
  const cells = document.querySelectorAll<HTMLElement>('.desk-cell')
  expect([...cells].map((c) => c.style.gridColumn)).toEqual(['1 / 2', '2 / 3'])
  expect(document.querySelector<HTMLElement>('.desk-grid')?.style.gridTemplateColumns).toBe(
    'minmax(min-content, 7000fr) minmax(min-content, 3000fr)',
  )
  expect(calls.filter((c) => c.method === 'GET' && c.path.endsWith('/desks/main'))).toHaveLength(1)
  expect(screen.getByRole('tab', { name: 'Boards', selected: true })).toBeTruthy()
})

test('crossing the breakpoint both ways keeps the focused page mounted with what was typed in it', async () => {
  const resize = stubScreen()
  await mount(two)
  const draft = () => screen.getByRole('textbox', { name: 'draft conversations' }) as HTMLInputElement
  fireEvent.change(draft(), { target: { value: 'half a sentence' } })
  const input = draft()
  const crossings = [{ wide: true }, { wide: false }, { wide: true }, { wide: false }]
  for (const next of crossings) {
    resize(next)
    await act(async () => {})
    expect(draft()).toBe(input)
    expect(draft().value).toBe('half a sentence')
    expect(input.isConnected).toBe(true)
    expect(guards.mounts.conversations).toBe(1)
  }
})
