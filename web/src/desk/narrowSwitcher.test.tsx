// @vitest-environment jsdom

import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'
import type { Me } from '../api'
import { type BeforeLeave, setFocusedPlace } from '../router'
import { beginSession } from '../session'
import { Shell } from '../shell/Shell'
import { type Call, fakeFetch } from '../test/fakes'
import { resetToasts } from '../ui/Toast'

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
  has_password: true,
  password_login: true,
  is_operator: false,
}

const layoutOf = (path: string) => ({
  v: 1,
  focus: 'g',
  root: { group: 'g', active: 't', tabs: [{ id: 't', path: `/w/1/${path}` }] },
})

const deskOf = (id: number, name: string, layout: unknown, version = 1) => ({
  id,
  name,
  layout,
  version,
  updated_at: '2026-01-01T00:00:00Z',
})

const summaries = [
  { id: 4, name: '', updated_at: '' },
  { id: 7, name: 'Acme', updated_at: '' },
]

const routes = {
  'GET /api/workspaces/1/desks': { body: { desks: summaries } },
  'GET /api/workspaces/1/desks/main': { body: deskOf(4, '', layoutOf('conversations')) },
  'GET /api/workspaces/1/desks/7': { body: deskOf(7, 'Acme', layoutOf('apps'), 5) },
}

function stubNarrow() {
  vi.stubGlobal('matchMedia', (media: string) => ({
    matches: false,
    media,
    addEventListener: () => undefined,
    removeEventListener: () => undefined,
  }))
}

async function mount(extra: Record<string, unknown> = {}, stored?: string) {
  stubNarrow()
  window.history.replaceState(null, '', '/w/1/conversations')
  if (stored) localStorage.setItem('taskto:desk:1:1', stored)
  const calls = fakeFetch({ ...routes, ...extra } as Parameters<typeof fakeFetch>[0])
  render(<Shell me={me} onLogout={() => undefined} />)
  await screen.findByTestId('page')
  await act(async () => {})
  return calls
}

const pages = () => screen.getAllByTestId('page').map((p) => p.textContent)
const tabsButton = () => screen.getByRole('button', { name: /^Tabs, \d+ open$/ })
const accountButton = () => screen.getByRole('button', { name: /^Account/ })
const drawer = () => screen.getByRole('dialog', { name: 'Desktops' })
const noDrawer = () => screen.queryByRole('dialog', { name: /^(Desks|Tabs)$/ })

function openDesks() {
  fireEvent.click(accountButton())
  fireEvent.click(screen.getByRole('menuitem', { name: 'Desktops' }))
  return drawer()
}
const deskButton = () => within(drawer()).getByRole('button', { name: /^Desktop: / })
const calls = (all: Call[], method: string, path: string) => all.filter((c) => c.method === method && c.path === path)

function openMenu() {
  openDesks()
  fireEvent.click(deskButton())
}

function pick(name: string | RegExp, role: 'menuitem' | 'menuitemradio' = 'menuitem') {
  openMenu()
  fireEvent.click(screen.getByRole(role, { name }))
}

beforeEach(() => {
  guards.ask = null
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

test('the Desks drawer begins with the desk switcher, which names the open desk', async () => {
  await mount()
  openDesks()
  expect(deskButton().textContent).toContain('Your main desktop')
  const body = drawer().querySelector('.ui-drawer-body') as HTMLElement
  expect(body.firstElementChild?.contains(deskButton())).toBe(true)
})

test('the drawer’s desk menu lists every desk with the open one checked', async () => {
  await mount()
  openMenu()
  const items = screen.getAllByRole('menuitemradio')
  expect(items.map((i) => i.textContent)).toEqual(['Your main desktop', 'Acme'])
  expect(items.map((i) => i.getAttribute('aria-checked'))).toEqual(['true', 'false'])
})

test('choosing another desk shuts the drawer and asks the page’s guard, and a refusal keeps the open desk', async () => {
  const ask = vi.fn<BeforeLeave>(() => undefined)
  guards.ask = ask
  const all = await mount()
  pick('Acme', 'menuitemradio')
  expect(ask).toHaveBeenCalledTimes(1)
  expect(noDrawer()).toBeNull()
  expect(screen.getByRole('region', { name: 'Conversations' }).hasAttribute('inert')).toBe(false)
  expect(calls(all, 'GET', '/api/workspaces/1/desks/7')).toHaveLength(0)
  expect(localStorage.getItem('taskto:desk:1:1')).toBeNull()
  expect(pages()).toEqual(['conversations'])
})

test('choosing another desk after the guard agrees opens it and remembers it on this device', async () => {
  guards.ask = vi.fn((go: () => void) => go())
  await mount()
  pick('Acme', 'menuitemradio')
  await waitFor(() => expect(pages()).toEqual(['apps']))
  expect(localStorage.getItem('taskto:desk:1:1')).toBe('7')
  expect(noDrawer()).toBeNull()
})

test('Escape shuts the open desk menu first and the drawer next, and the focus is not lost', async () => {
  await mount()
  const button = accountButton()
  button.focus()
  openDesks()
  fireEvent.click(deskButton())
  expect(screen.getByRole('menu', { name: 'Your desktops' })).toBeTruthy()
  fireEvent.keyDown(document.activeElement ?? document.body, { key: 'Escape' })
  expect(screen.queryByRole('menu', { name: 'Your desktops' })).toBeNull()
  expect(drawer()).toBeTruthy()
  expect(document.activeElement).toBe(deskButton())
  fireEvent.keyDown(document.activeElement ?? document.body, { key: 'Escape' })
  expect(noDrawer()).toBeNull()
  expect(document.activeElement).not.toBe(document.body)
  expect(document.activeElement).toBe(button)
})

test('saving the layout as a new desktop from the drawer asks for a name in a dialog that is not inert, posts the layout and opens the new desk', async () => {
  guards.ask = vi.fn((go: () => void) => go())
  const all = await mount({
    'POST /api/workspaces/1/desks': (call: Call) => ({
      status: 201,
      body: deskOf(9, (call.body as { name: string }).name, (call.body as { layout: unknown }).layout),
    }),
    'GET /api/workspaces/1/desks/9': { body: deskOf(9, 'Copy', layoutOf('conversations')) },
  })
  pick('Save this layout as a new desktop')
  const dialog = screen.getByRole('dialog', { name: 'Save as a new desktop' })
  expect(dialog.closest('[inert]')).toBeNull()
  expect(drawer()).toBeTruthy()
  fireEvent.change(within(dialog).getByLabelText('Desktop name'), { target: { value: 'Copy' } })
  fireEvent.click(within(dialog).getByRole('button', { name: 'Create' }))
  await waitFor(() => expect(localStorage.getItem('taskto:desk:1:1')).toBe('9'))
  const sent = calls(all, 'POST', '/api/workspaces/1/desks')
  expect(sent).toHaveLength(1)
  expect(sent[0].body).toEqual({ name: 'Copy', layout: layoutOf('conversations') })
  expect(noDrawer()).toBeNull()
})

test('saving the layout as a new desktop from the drawer creates nothing when the page’s guard refuses', async () => {
  const ask = vi.fn<BeforeLeave>(() => undefined)
  guards.ask = ask
  const all = await mount()
  pick('Save this layout as a new desktop')
  const dialog = screen.getByRole('dialog', { name: 'Save as a new desktop' })
  fireEvent.change(within(dialog).getByLabelText('Desktop name'), { target: { value: 'Copy' } })
  fireEvent.click(within(dialog).getByRole('button', { name: 'Create' }))
  await waitFor(() => expect(ask).toHaveBeenCalledTimes(1))
  await act(async () => {})
  expect(calls(all, 'POST', '/api/workspaces/1/desks')).toHaveLength(0)
  expect(localStorage.getItem('taskto:desk:1:1')).toBeNull()
  expect(pages()).toEqual(['conversations'])
})

test('cancelling the dialog keeps the drawer open and sends nothing', async () => {
  const all = await mount()
  pick('New empty desktop')
  const dialog = screen.getByRole('dialog', { name: 'New desktop' })
  fireEvent.click(within(dialog).getByRole('button', { name: 'Cancel' }))
  expect(screen.queryByRole('dialog', { name: 'New desktop' })).toBeNull()
  expect(drawer()).toBeTruthy()
  expect(all.filter((c) => c.method !== 'GET')).toEqual([])
})

test('deleting the open named desk from the drawer asks the guard, deletes it and opens the main desk', async () => {
  guards.ask = vi.fn((go: () => void) => go())
  const all = await mount({ 'DELETE /api/workspaces/1/desks/7': { status: 204 } }, '7')
  openDesks()
  await waitFor(() => expect(deskButton().textContent).toContain('Acme'))
  fireEvent.click(deskButton())
  fireEvent.click(screen.getByRole('menuitem', { name: 'Delete this desktop' }))
  const confirm = screen.getByRole('alertdialog')
  fireEvent.click(within(confirm).getByRole('button', { name: 'Delete this desktop' }))
  await waitFor(() => expect(calls(all, 'DELETE', '/api/workspaces/1/desks/7')).toHaveLength(1))
  await waitFor(() => expect(pages()).toEqual(['conversations']))
  expect(localStorage.getItem('taskto:desk:1:1')).toBeNull()
  expect(noDrawer()).toBeNull()
})

const twoTabs = {
  v: 1,
  focus: 'g',
  root: {
    group: 'g',
    active: 't',
    tabs: [
      { id: 't', path: '/w/1/conversations' },
      { id: 'u', path: '/w/1/apps' },
    ],
  },
}

test('the drawer has no tip banner while the desk has one tab, and no Tabs button is drawn', async () => {
  await mount()
  openDesks()
  expect(within(drawer()).queryByRole('button', { name: 'Dismiss desktop tip' })).toBeNull()
  expect(screen.queryByRole('button', { name: /^Tabs/ })).toBeNull()
  expect(within(drawer()).queryByRole('list')).toBeNull()
})

test('the desk menu ends with the desktop tip text, also while the desk has one tab', async () => {
  await mount()
  openMenu()
  expect(
    within(screen.getByRole('menu', { name: 'Your desktops' })).getByText(/Desktops are saved arrangements/),
  ).toBeTruthy()
})

test('with two tabs the account menu opens the same drawer, named Tabs, with the tab list under the desk switcher', async () => {
  await mount({ 'GET /api/workspaces/1/desks/main': { body: deskOf(4, '', twoTabs) } })
  fireEvent.click(accountButton())
  fireEvent.click(screen.getByRole('menuitem', { name: 'Desktops' }))
  const open = screen.getByRole('dialog', { name: 'Tabs' })
  expect(within(open).getByRole('button', { name: /^Desktop: / })).toBeTruthy()
  expect(within(open).getByRole('button', { name: 'Apps' })).toBeTruthy()
})

test('closing the second to last tab in the drawer removes the Tabs button, keeps the drawer as the desk list and keeps the focus inside it', async () => {
  await mount({ 'GET /api/workspaces/1/desks/main': { body: deskOf(4, '', twoTabs) } })
  fireEvent.click(tabsButton())
  fireEvent.click(within(screen.getByRole('dialog', { name: 'Tabs' })).getByRole('button', { name: 'Close Apps' }))
  await waitFor(() => expect(screen.queryByRole('button', { name: /^Tabs/ })).toBeNull())
  expect(drawer()).toBeTruthy()
  await waitFor(() => expect(document.activeElement).toBe(deskButton()))
  for (let press = 0; press < 2 && noDrawer(); press++) {
    fireEvent.keyDown(document.activeElement ?? document.body, { key: 'Escape' })
  }
  expect(noDrawer()).toBeNull()
  expect(document.activeElement).not.toBe(document.body)
})

test('the drawer’s tip does not offer Shift-click, and dismissing it keeps the focus inside the drawer', async () => {
  await mount({ 'GET /api/workspaces/1/desks/main': { body: deskOf(4, '', twoTabs) } })
  fireEvent.click(tabsButton())
  expect(within(screen.getByRole('dialog', { name: 'Tabs' })).queryByText(/Shift-click/)).toBeNull()
  const dismiss = within(screen.getByRole('dialog', { name: 'Tabs' })).getByRole('button', {
    name: 'Dismiss desktop tip',
  })
  dismiss.focus()
  fireEvent.click(dismiss)
  expect(localStorage.getItem('taskto:desk-hint:1')).toBe('1')
  expect(
    within(screen.getByRole('dialog', { name: 'Tabs' })).queryByRole('button', { name: 'Dismiss desktop tip' }),
  ).toBeNull()
  expect(screen.getByRole('dialog', { name: 'Tabs' }).contains(document.activeElement)).toBe(true)
  expect(document.activeElement).not.toBe(document.body)
})

test('opening the agent browser from a phone asks the page first and keeps the original tab', async () => {
  const ask = vi.fn<BeforeLeave>(() => undefined)
  guards.ask = ask
  await mount()
  pick('Open the agent’s browser')
  expect(noDrawer()).toBeNull()
  expect(ask).toHaveBeenCalledTimes(1)
  expect(window.location.pathname).toBe('/w/1/conversations')
  act(() => {
    ask.mock.calls[0][0]()
  })
  expect(window.location.pathname).toBe('/w/1/conversations/browser')
  expect(tabsButton().getAttribute('aria-label')).toMatch(/2 open/)
})
