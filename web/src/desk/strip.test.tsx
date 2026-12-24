// @vitest-environment jsdom

import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'
import type { Me } from '../api'
import { setFocusedPlace, usePath } from '../router'
import { beginSession } from '../session'
import { DeskInSidebar as Desk } from '../test/deskSlot'
import { type Call, fakeFetch } from '../test/fakes'
import { resetToasts } from '../ui/Toast'
import { openTabHandler } from './open'

vi.mock('../shell/SectionPage', () => ({
  Loading: () => null,
  SectionPage: ({ route }: { route: { section: string } }) => <div data-testid="page">{route.section}</div>,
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

const one = { v: 1, focus: 'ga', root: group('ga', 'ta', tab('ta', 'boards')) }
const twoTabs = {
  v: 1,
  focus: 'ga',
  root: group('ga', 'ta', tab('ta', 'boards'), tab('tb', 'knowledge')),
}
const split = {
  v: 1,
  focus: 'ga',
  root: {
    split: 'row',
    sizes: [0.5, 0.5],
    children: [group('ga', 'ta', tab('ta', 'boards')), group('gb', 'tc', tab('tc', 'knowledge'))],
  },
}

const deskOf = (id: number, name: string, layout: unknown, version = 1) => ({
  id,
  name,
  layout,
  version,
  updated_at: '2026-01-01T00:00:00Z',
})

function Harness() {
  const path = usePath()
  return (
    <>
      <input aria-label="Outside the desk" />
      <Desk me={me} workspace={me.workspaces[0]} path={path} failed={null} />
    </>
  )
}

async function mount(layout: unknown, routes: Record<string, unknown> = {}): Promise<Call[]> {
  window.history.replaceState(null, '', '/w/1/boards')
  const calls = fakeFetch({
    'GET /api/workspaces/1/desks': {
      body: {
        desks: [
          { id: 4, name: '', updated_at: '' },
          { id: 7, name: 'Acme', updated_at: '' },
        ],
      },
    },
    'GET /api/workspaces/1/desks/main': { body: deskOf(4, '', layout) },
    'GET /api/workspaces/1/desks/7': { body: deskOf(7, 'Acme', one, 5) },
    'PUT /api/workspaces/1/desks/main/layout': (call: { body: unknown }) => {
      const sent = call.body as { version: number; layout: unknown }
      return { body: deskOf(4, '', sent.layout, sent.version + 1) }
    },
    ...routes,
  } as Parameters<typeof fakeFetch>[0])
  render(<Harness />)
  await screen.findAllByTestId('page')
  await act(async () => {})
  return calls
}

const slot = () => screen.getByTestId('desk-slot')
const slotButton = () => slot().querySelector('button') as HTMLButtonElement
const bar = () => document.querySelector('.desk-bar')

beforeEach(() => {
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

test('one pane with one tab has no desk row and no tab strip, and the page starts the pane', async () => {
  await mount(one)
  expect(bar()).toBeNull()
  expect(screen.queryByRole('tablist')).toBeNull()
  expect(screen.queryAllByRole('tab')).toHaveLength(0)
  expect(screen.queryByRole('button', { name: 'New tab' })).toBeNull()
  const pane = screen.getByRole('region', { name: 'Boards' })
  expect(pane.firstElementChild?.className).toBe('desk-panel')
  expect(pane.querySelector('[role="tabpanel"]')).toBeNull()
})

test('two tabs in one pane show the desk row and the strip', async () => {
  await mount(twoTabs)
  expect(bar()).not.toBeNull()
  expect(screen.getAllByRole('tab')).toHaveLength(2)
  expect(slot().childElementCount).toBe(0)
  expect(within(bar() as HTMLElement).getByRole('button', { name: /^Desk/ })).toBeTruthy()
})

test('a split shows the desk row and a strip in each pane', async () => {
  await mount(split)
  expect(bar()).not.toBeNull()
  expect(screen.getAllByRole('tablist')).toHaveLength(2)
  expect(slot().childElementCount).toBe(0)
})

test('with one tab the desk menu is in the sidebar slot and has the tab actions and the hint', async () => {
  await mount(one)
  expect(slot().childElementCount).toBeGreaterThan(0)
  fireEvent.click(slotButton())
  expect(screen.getByRole('menuitem', { name: 'New tab' })).toBeTruthy()
  expect(screen.getByRole('menuitem', { name: 'Split to the side' })).toBeTruthy()
  expect(screen.getByRole('menuitem', { name: 'Split below' })).toBeTruthy()
  expect(screen.getByText(/Shift-click a link to open it beside/)).toBeTruthy()
})

test('a named desk can be reached and switched to while it has one tab', async () => {
  const calls = await mount(one)
  fireEvent.click(slotButton())
  fireEvent.click(screen.getByRole('menuitemradio', { name: 'Acme' }))
  await waitFor(() =>
    expect(calls.some((c) => c.method === 'GET' && c.path === '/api/workspaces/1/desks/7')).toBe(true),
  )
  await waitFor(() => expect(localStorage.getItem('taskto:desk:1:1')).toBe('7'))
  await screen.findAllByTestId('page')
  expect(bar()).toBeNull()
  expect(within(slot()).getByRole('button', { name: /^Desk/ }).textContent).toContain('Acme')
})

test('creating, renaming and deleting a desk stay in the menu while it has one tab', async () => {
  await mount(one)
  fireEvent.click(slotButton())
  fireEvent.click(screen.getByRole('menuitemradio', { name: 'Acme' }))
  await waitFor(() => expect(within(slot()).getByRole('button', { name: /^Desk/ }).textContent).toContain('Acme'))
  fireEvent.click(slotButton())
  expect(screen.getByRole('menuitem', { name: 'New empty desktop' }).hasAttribute('disabled')).toBe(false)
  expect(screen.getByRole('menuitem', { name: 'Save this layout as a new desktop' }).hasAttribute('disabled')).toBe(
    false,
  )
  expect(screen.getByRole('menuitem', { name: 'Rename this desktop' }).hasAttribute('disabled')).toBe(false)
  expect(screen.getByRole('menuitem', { name: 'Delete this desktop' }).hasAttribute('disabled')).toBe(false)
  fireEvent.click(screen.getByRole('menuitem', { name: 'Rename this desktop' }))
  expect(await screen.findByRole('dialog', { name: 'Rename Acme' })).toBeTruthy()
})

test('the menu’s New tab shows the strip, and the menu’s split shows one in each pane', async () => {
  await mount(one)
  fireEvent.click(slotButton())
  fireEvent.click(screen.getByRole('menuitem', { name: 'New tab' }))
  await waitFor(() => expect(screen.getAllByRole('tab')).toHaveLength(2))
  expect(bar()).not.toBeNull()
  expect(slot().childElementCount).toBe(0)
  await waitFor(() => expect(document.activeElement).toBe(screen.getByRole('tab', { selected: true })))
})

const tip = () => screen.queryByRole('button', { name: 'Dismiss desktop tip' })

test('there is no desktop tip with one tab, on a desk that already has two tabs, or on a split', async () => {
  await mount(one)
  expect(tip()).toBeNull()
  cleanup()
  await mount(twoTabs)
  expect(tip()).toBeNull()
  expect(document.querySelector('.desk-hint')).toBeNull()
  cleanup()
  await mount(split)
  expect(tip()).toBeNull()
})

test('the desktop tip appears with the second tab, takes no focus, and closes with the keyboard', async () => {
  await mount(one)
  expect(tip()).toBeNull()
  fireEvent.click(slotButton())
  fireEvent.click(screen.getByRole('menuitem', { name: 'New tab' }))
  await waitFor(() => expect(tip()).not.toBeNull())
  expect(document.querySelector('.desk-hint')?.getAttribute('role')).toBe('status')
  expect(document.querySelector('.desk-hint')?.textContent).toMatch(/follows you across devices/)
  await waitFor(() => expect(document.activeElement).toBe(screen.getByRole('tab', { selected: true })))
  const close = tip() as HTMLButtonElement
  close.focus()
  fireEvent.keyDown(close, { key: 'Enter' })
  fireEvent.click(close)
  expect(tip()).toBeNull()
  await waitFor(() => expect(document.activeElement).toBe(screen.getByRole('tab', { selected: true })))
  expect(localStorage.getItem('taskto:desk-hint:1')).toBe('1')
})

test('the desktop tip appears with the first split', async () => {
  await mount(one)
  fireEvent.click(slotButton())
  fireEvent.click(screen.getByRole('menuitem', { name: 'Split to the side' }))
  await waitFor(() => expect(tip()).not.toBeNull())
  await waitFor(() => expect(document.activeElement?.getAttribute('role')).toBe('tab'))
})

test('the first split of a desk that loaded with two tabs shows the tip', async () => {
  await mount(twoTabs)
  expect(tip()).toBeNull()
  fireEvent.click(screen.getByRole('button', { name: 'Split to the side' }))
  await waitFor(() => expect(tip()).not.toBeNull())
  expect(document.activeElement).not.toBe(tip())
})

test('opening a page in a second tab from a link shows the tip without moving the focus', async () => {
  await mount(one)
  const outside = screen.getByLabelText('Outside the desk')
  outside.focus()
  act(() => {
    openTabHandler()?.('/w/1/conversations', undefined)
  })
  await waitFor(() => expect(tip()).not.toBeNull())
  expect(document.activeElement).toBe(outside)
})

test('a closed tip does not come back with the next second tab', async () => {
  localStorage.setItem('taskto:desk-hint:1', '1')
  await mount(one)
  act(() => {
    openTabHandler()?.('/w/1/conversations', undefined)
  })
  await waitFor(() => expect(screen.getAllByRole('tab')).toHaveLength(2))
  expect(tip()).toBeNull()
})

test('the desk menu explains desks at any time, with one tab and with two', async () => {
  await mount(one)
  fireEvent.click(slotButton())
  expect(screen.getAllByText(/Desktops are saved arrangements/).length).toBeGreaterThan(0)
  cleanup()
  await mount(twoTabs)
  fireEvent.click(within(bar() as HTMLElement).getByRole('button', { name: /^Desk/ }))
  expect(screen.getAllByText(/Desktops are saved arrangements/).length).toBeGreaterThan(0)
})

test('a dialog opened from the sidebar menu stays open and keeps its text when the strip appears', async () => {
  await mount(one)
  fireEvent.click(slotButton())
  fireEvent.click(screen.getByRole('menuitem', { name: 'Save this layout as a new desktop' }))
  const field = (await screen.findByRole('textbox', { name: 'Desktop name' })) as HTMLInputElement
  fireEvent.change(field, { target: { value: 'Typed name' } })
  act(() => {
    openTabHandler()?.('/w/1/conversations', undefined)
  })
  await waitFor(() => expect(screen.getAllByRole('tab')).toHaveLength(2))
  expect((screen.getByRole('textbox', { name: 'Desktop name' }) as HTMLInputElement).value).toBe('Typed name')
})

test('the menu’s split opens a second pane and shows the strips', async () => {
  await mount(one)
  fireEvent.click(slotButton())
  fireEvent.click(screen.getByRole('menuitem', { name: 'Split to the side' }))
  await waitFor(() => expect(screen.getAllByRole('tablist')).toHaveLength(2))
  expect(bar()).not.toBeNull()
  await waitFor(() => expect(document.activeElement?.getAttribute('role')).toBe('tab'))
})

test('opening a second tab shows the strip without moving the keyboard focus', async () => {
  await mount(one)
  const outside = screen.getByLabelText('Outside the desk')
  outside.focus()
  act(() => {
    openTabHandler()?.('/w/1/conversations', undefined)
  })
  await waitFor(() => expect(screen.getAllByRole('tab')).toHaveLength(2))
  expect(document.activeElement).toBe(outside)
})

test('closing back to one tab hides the strip again and focuses the pane', async () => {
  await mount(twoTabs)
  fireEvent.click(screen.getByRole('button', { name: 'Close Files & Docs' }))
  await waitFor(() => expect(screen.queryAllByRole('tab')).toHaveLength(0))
  expect(bar()).toBeNull()
  expect(slot().childElementCount).toBeGreaterThan(0)
  await waitFor(() => expect(document.activeElement).toBe(document.querySelector('.desk-pane[data-focused="true"]')))
})

function paneAction(index: number, action: string) {
  fireEvent.click(screen.getAllByRole('button', { name: 'Pane actions and tabs' })[index])
  fireEvent.click(screen.getByRole('menuitem', { name: action }))
}

test('maximizing and collapsing leave the same pages mounted and keep the complete split in the layout', async () => {
  const calls = await mount(split)
  const library = screen.getByText('knowledge')
  paneAction(0, 'Maximize pane')
  expect(screen.getAllByRole('tab')).toHaveLength(1)
  expect(library.closest('[hidden]')).toBeTruthy()
  expect(localStorage.getItem('taskto:desk:1:1:view:0')).toBe('maximize:ga')
  paneAction(0, 'Restore panes')
  expect(screen.getByText('knowledge')).toBe(library)
  paneAction(1, 'Collapse pane')
  expect(library.closest('[hidden]')).toBeTruthy()
  expect(screen.getAllByRole('tab')).toHaveLength(1)
  fireEvent.click(screen.getByRole('button', { name: 'Expand Files & Docs' }))
  expect(screen.getByText('knowledge')).toBe(library)
  expect(screen.getAllByRole('tab')).toHaveLength(2)
  expect(localStorage.getItem('taskto:desk:1:1:view:0')).toBeNull()
  fireEvent(window, new Event('pagehide'))
  const body = calls.find((c) => c.method === 'PUT')?.body
  expect(body).toEqual({ version: 1, layout: { ...split, focus: 'gb' } })
})

test('a collapsed view returns only on the same device, user, workspace and desk', async () => {
  localStorage.setItem('taskto:desk:2:1:view:0', 'collapse:gb')
  localStorage.setItem('taskto:desk:1:2:view:0', 'collapse:gb')
  localStorage.setItem('taskto:desk:1:1:view:7', 'collapse:gb')
  await mount(split)
  expect(screen.getAllByRole('tab')).toHaveLength(2)
  paneAction(1, 'Collapse pane')
  cleanup()
  await mount(split)
  expect(screen.getByRole('button', { name: 'Expand Files & Docs' })).toBeTruthy()
})

test('the pane menu lists every tab and can open the browser as a route-only tab', async () => {
  const calls = await mount(twoTabs)
  fireEvent.click(screen.getByRole('button', { name: 'Pane actions and tabs' }))
  fireEvent.click(screen.getByRole('menuitemradio', { name: 'Files & Docs' }))
  expect(screen.getByRole('tab', { name: 'Files & Docs' }).getAttribute('aria-selected')).toBe('true')
  paneAction(0, 'Open the agent’s browser')
  await screen.findByRole('tab', { name: 'The agent’s browser' })
  expect(location.pathname).toBe('/w/1/conversations/browser')
  fireEvent(window, new Event('pagehide'))
  expect(JSON.stringify(calls.find((c) => c.method === 'PUT')?.body)).toContain('/w/1/conversations/browser')
})

test.each([
  ['Close pane', 'knowledge'],
  ['Close other panes', 'boards'],
])('%s leaves the chosen page and removes the divider', async (action, remaining) => {
  await mount(split)
  paneAction(0, action)
  await waitFor(() => expect(screen.getAllByTestId('page').map((el) => el.textContent)).toEqual([remaining]))
  expect(screen.queryByRole('separator')).toBeNull()
})

test('the desk shortcut skips text controls and cycles in server order', async () => {
  await mount(one)
  const down = { key: 'PageDown', altKey: true, shiftKey: true }
  expect(fireEvent.keyDown(screen.getByLabelText('Outside the desk'), down)).toBe(true)
  expect(localStorage.getItem('taskto:desk:1:1')).toBeNull()
  fireEvent.keyDown(document, down)
  await waitFor(() => expect(slotButton().textContent).toContain('Acme'))
  await act(async () => {})
  fireEvent.keyDown(document, { ...down, key: 'PageUp' })
  await waitFor(() => expect(slotButton().textContent).toContain('Your main desktop'))
})
