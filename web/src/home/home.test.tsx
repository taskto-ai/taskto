// @vitest-environment jsdom

import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'
import type { AvailableApp, HomeItem, HomeView, Me } from '../api'
import { keepBuilderSession } from '../apps/builderSession'
import { setPreferences } from '../i18n'
import { beginSession, endSession } from '../session'
import { Shell } from '../shell/Shell'
import { fakeFetch } from '../test/fakes'
import { claimDrafts } from '../uiState'
import { HomeResume } from './HomeResume'
import { PinnedNav } from './PinnedNav'
import { homeChanged } from './store'

const me: Me = {
  user: { id: 1, email: 'ann@example.com', name: 'Ann' },
  workspaces: [{ id: 1, name: 'Home', role: 'admin' }],
  can_create_workspace: false,
  has_password: true,
  password_login: true,
  is_operator: false,
}

const CATALOG = 'https://taskto.ai/catalogs/apps/v1.json'
const spendSurface = [
  { version: 'v0.9', createSurface: { surfaceId: 'app-1', catalogId: CATALOG } },
  {
    version: 'v0.9',
    updateComponents: {
      surfaceId: 'app-1',
      components: [
        { id: 'root', component: 'Column', children: ['stat0'] },
        { id: 'stat0', component: 'Stat', label: 'Total spent', value: { path: '/total' } },
      ],
    },
  },
  { version: 'v0.9', updateDataModel: { surfaceId: 'app-1', path: '/', value: { total: '4.50' } } },
]
const release = {
  number: 3,
  definition_version: 2,
  requires: ['component.Column', 'component.Stat', 'slot.home_widgets.v1'],
}

const widgetItem = (over: Partial<HomeItem> = {}): HomeItem => ({
  id: 10,
  source: 'personal',
  kind: 'widget',
  space_id: 2,
  app_id: 1,
  app_name: 'Expenses',
  widget_id: 'spend',
  widget: {
    id: 'spend',
    title: 'Spending',
    kind: 'summaries',
    size: 'medium',
    summaries: [{ summary: 'total', label: 'Total spent' }],
  },
  state: 'ready',
  release,
  ...over,
})
const pinItem = (over: Partial<HomeItem> = {}): HomeItem => ({
  id: 11,
  source: 'personal',
  kind: 'pin',
  space_id: 2,
  app_id: 1,
  app_name: 'Expenses',
  label: 'Spend',
  state: 'ready',
  release,
  ...over,
})
const home = (over: Partial<HomeView> = {}): HomeView => ({
  built_ins: [],
  widgets: [],
  pins: [],
  hidden: [],
  limits: { widgets: 24, pins: 20 },
  ...over,
})
const offered: AvailableApp = {
  space_id: 2,
  space_name: 'Private',
  space_kind: 'private',
  app_id: 1,
  name: 'Expenses',
  icon: '',
  widgets: [{ id: 'spend', title: 'Spending', kind: 'summaries', size: 'medium' }],
  pin: { label: 'Spend' },
  can_set_defaults: false,
  defaults: [],
}

beforeEach(() => {
  window.history.replaceState(null, '', '/w/1/home')
  localStorage.clear()
})
afterEach(() => {
  cleanup()
  Reflect.deleteProperty(Element.prototype, 'scrollIntoView')
  vi.unstubAllGlobals()
})

test.each([false, true])('a fresh member sees a usable first step with shortcuts enabled: %s', async (shortcuts) => {
  const member: Me = { ...me, workspaces: [{ id: 1, name: 'Team', role: 'member' }] }
  fakeFetch({
    'GET /api/workspaces/1/models': { body: { providers: [] } },
    'GET /api/workspaces/1/home': { body: home({ built_ins: shortcuts ? ['boards'] : [] }) },
    'GET /api/workspaces/1/home/available': { body: { apps: [] } },
  })
  render(<Shell me={member} onLogout={() => {}} />)
  const welcome = await screen.findByText('Start with Files & Docs')
  expect(welcome.closest('.ui-home-card')).toBeTruthy()
  expect(await screen.findByText(/Ask a workspace admin to connect one/)).toBeTruthy()
  expect(screen.getByRole('link', { name: 'Open Files & Docs' }).getAttribute('href')).toBe('/w/1/knowledge')
  expect(screen.queryByText('Workspace admin')).toBeNull()
  fireEvent.click(screen.getByRole('button', { name: 'Got it' }))
  if (shortcuts) {
    const nav = screen.getByRole('navigation', { name: 'Workspace shortcuts' })
    expect(within(nav).getByRole('link', { name: 'Boards' })).toBeTruthy()
    expect(screen.queryByRole('button', { name: 'Add to Home' })).toBeNull()
  } else {
    expect(await screen.findByRole('button', { name: 'Add to Home' })).toBeTruthy()
  }
  expect(localStorage.getItem('taskto:welcome:v1:1:1')).toBe('dismissed')
})

test('a member who chose Resume work sees it instead of the first-visit prompts', async () => {
  const member: Me = { ...me, workspaces: [{ id: 1, name: 'Team', role: 'member' }] }
  fakeFetch({
    'GET /api/workspaces/1/models': { body: { providers: [] } },
    'GET /api/workspaces/1/home': { body: home({ built_ins: ['resume'] }) },
    'GET /api/workspaces/1/conversations': { body: { conversations: [] } },
  })
  render(<Shell me={member} onLogout={() => {}} />)
  const resume = within(await screen.findByRole('region', { name: 'Resume work' }))
  expect(await resume.findByText('No active conversations or app builds to resume.')).toBeTruthy()
  expect(screen.queryByText('Start with Files & Docs')).toBeNull()
  expect(screen.queryByRole('button', { name: 'Add to Home' })).toBeNull()
})

test('a person pins an app and places a widget, and both show: the widget on Home, the pin in the menu', async () => {
  let view = home()
  let next = 10
  const calls = fakeFetch({
    'GET /api/workspaces/1/home': () => ({ body: view }),
    'GET /api/workspaces/1/home/available': { body: { apps: [offered] } },
    'POST /api/workspaces/1/home/items': (call) => {
      const body = call.body as { kind: 'widget' | 'pin'; widget?: string }
      const item = body.kind === 'widget' ? widgetItem({ id: next++ }) : pinItem({ id: next++ })
      view =
        body.kind === 'widget' ? { ...view, widgets: [...view.widgets, item] } : { ...view, pins: [...view.pins, item] }
      return { status: 201, body: item }
    },
    'DELETE /api/workspaces/1/home/items/11': () => {
      view = { ...view, pins: [] }
      return { status: 204 }
    },
    'GET /api/workspaces/1/spaces/2/apps/1/surface?widget=spend': { body: spendSurface },
  })
  render(<Shell me={me} onLogout={() => {}} />)
  await screen.findByRole('heading', { name: /^Good (morning|afternoon|evening), Ann$/, level: 1 })
  await screen.findByRole('button', { name: 'Add to Home' })
  const nav = screen.getByRole('navigation', { name: 'Sections' })
  expect(
    within(nav)
      .getAllByRole('link')
      .map((a) => a.textContent),
  ).toEqual(['Home', 'Conversations', 'Boards', 'Apps', 'Files & Docs', 'Notifications', 'Settings', 'Workspace admin'])
  expect(within(nav).queryByText('Pinned apps')).toBeNull()

  fireEvent.click(screen.getByRole('button', { name: 'Customize' }))
  fireEvent.click(await screen.findByRole('button', { name: 'Add Spending to Home' }))
  const widget = await screen.findByRole('article', { name: 'Spending' })
  await within(widget).findByText('4.50')
  expect(within(widget).getByText('Total spent')).toBeTruthy()
  expect(within(widget).getByRole('link', { name: 'Open Expenses' }).getAttribute('href')).toBe('/w/1/apps/2-1')
  expect(calls.find((c) => c.method === 'POST')?.body).toEqual({
    kind: 'widget',
    space_id: 2,
    app_id: 1,
    widget: 'spend',
  })

  fireEvent.click(await screen.findByRole('button', { name: 'Pin Spend' }))
  const pinned = await screen.findByRole('region', { name: 'Pinned apps' })
  expect(screen.queryByRole('heading', { name: 'Your apps' })).toBeNull()
  const link = within(pinned).getByRole('link', { name: 'Spend' })
  expect(link.getAttribute('href')).toBe('/w/1/apps/2-1')
  expect(nav.compareDocumentPosition(pinned) & Node.DOCUMENT_POSITION_CONTAINED_BY).toBeTruthy()
  const links = within(nav).getAllByRole('link')
  expect(links.indexOf(link)).toBe(links.findIndex((a) => a.getAttribute('href') === '/w/1/notifications') + 1)
  expect(links.slice(-2).map((a) => a.getAttribute('href'))).toEqual(['/w/1/settings', '/w/1/admin'])
  expect(calls.filter((c) => c.method === 'POST').at(-1)?.body).toEqual({ kind: 'pin', space_id: 2, app_id: 1 })

  fireEvent.click(await screen.findByRole('button', { name: 'Unpin Spend' }))
  await waitFor(() => expect(screen.queryByRole('region', { name: 'Pinned apps' })).toBeNull())
  expect(screen.getByRole('article', { name: 'Spending' })).toBeTruthy()
})

test('a pinned app shows its emoji, and its initials without one', async () => {
  window.history.replaceState(null, '', '/w/1/conversations')
  fakeFetch({
    'GET /api/workspaces/1/home': {
      body: home({
        pins: [
          pinItem({ app_icon: '🧾' }),
          pinItem({ id: 12, app_id: 2, app_name: 'Tools', label: 'Tools', screen: undefined }),
        ],
      }),
    },
  })
  render(<PinnedNav workspace={1} path="/w/1/conversations" />)
  const pinned = await screen.findByRole('region', { name: 'Pinned apps' })
  const spend = within(pinned).getByRole('link', { name: 'Spend' })
  expect(within(spend).getByText('🧾')).toBeTruthy()
  expect(within(spend).queryByText('SP')).toBeNull()
  expect(within(within(pinned).getByRole('link', { name: 'Tools' })).getByText('TO')).toBeTruthy()
})

test('a pin opens its app on the screen it names', async () => {
  window.history.replaceState(null, '', '/w/1/conversations')
  fakeFetch({
    'GET /api/workspaces/1/home': { body: home({ pins: [pinItem({ screen: 'new' })] }) },
    'GET /api/workspaces/1/conversations': { body: { conversations: [] } },
  })
  render(<Shell me={me} onLogout={() => {}} />)
  const link = await screen.findByRole('link', { name: 'Spend' })
  expect(link.getAttribute('href')).toBe('/w/1/apps/2-1-new')
})

test('an app that is offline, unpublished or no longer offers the widget says so, with no data; one that needs a newer client asks for an update', async () => {
  const calls = fakeFetch({
    'GET /api/workspaces/1/home': {
      body: home({
        widgets: [
          widgetItem({ id: 20, state: 'unavailable', reason: 'offline', widget: undefined, release: undefined }),
          widgetItem({ id: 21, state: 'unavailable', reason: 'unpublished', widget: undefined, release: undefined }),
          widgetItem({ id: 22, state: 'unavailable', reason: 'removed', widget: undefined, release: undefined }),
          widgetItem({ id: 23, release: { number: 4, definition_version: 9, requires: ['component.Hologram'] } }),
        ],
        pins: [pinItem({ state: 'unavailable', reason: 'offline', label: undefined, release: undefined })],
      }),
    },
  })
  render(<Shell me={me} onLogout={() => {}} />)
  await screen.findByText('Expenses is switched off, so this widget is unavailable.')
  expect(screen.getByText('Expenses isn’t published yet, so this widget is unavailable.')).toBeTruthy()
  expect(screen.getByText('Expenses no longer offers this widget.')).toBeTruthy()
  expect(await screen.findByText(/definition_version\.9, component\.Hologram/)).toBeTruthy()
  expect(calls.some((c) => c.path.includes('/surface'))).toBe(false)
  expect(screen.queryByRole('region', { name: 'Pinned apps' })).toBeNull()
})

test('a space’s default can be hidden, and shown again', async () => {
  let view = home({ widgets: [widgetItem({ id: undefined, default_id: 5, source: 'default' })] })
  const calls = fakeFetch({
    'GET /api/workspaces/1/home': () => ({ body: view }),
    'GET /api/workspaces/1/home/available': { body: { apps: [] } },
    'GET /api/workspaces/1/spaces/2/apps/1/surface?widget=spend': { body: spendSurface },
    'PUT /api/workspaces/1/home/hidden/5': () => {
      view = home({ hidden: view.widgets })
      return { status: 204 }
    },
    'DELETE /api/workspaces/1/home/hidden/5': () => {
      view = home({ widgets: view.hidden })
      return { status: 204 }
    },
  })
  render(<Shell me={me} onLogout={() => {}} />)
  await screen.findByRole('article', { name: 'Spending' })
  expect(screen.getByText('From Expenses, set for the space')).toBeTruthy()
  fireEvent.click(screen.getByRole('button', { name: 'Customize' }))
  expect(screen.queryByRole('button', { name: 'Remove Spending' })).toBeNull()
  fireEvent.click(await screen.findByRole('button', { name: 'Hide Spending' }))
  await screen.findByRole('button', { name: 'Show Spending again' })
  expect(screen.queryByRole('article', { name: 'Spending' })).toBeNull()
  fireEvent.click(screen.getByRole('button', { name: 'Show Spending again' }))
  await screen.findByRole('article', { name: 'Spending' })
  expect(calls.filter((c) => c.method !== 'GET').map((c) => `${c.method} ${c.path}`)).toEqual([
    'PUT /api/workspaces/1/home/hidden/5',
    'DELETE /api/workspaces/1/home/hidden/5',
  ])
})

test('a hidden widget is shown again on Home and a hidden sidebar link in the sidebar, each under a name that says so', async () => {
  let view = home({
    hidden: [
      widgetItem({ id: undefined, default_id: 5, source: 'default' }),
      pinItem({ id: undefined, default_id: 6, source: 'default', label: 'Spend link' }),
    ],
  })
  const calls = fakeFetch({
    'GET /api/workspaces/1/home': () => ({ body: view }),
    'GET /api/workspaces/1/home/available': { body: { apps: [] } },
    'GET /api/workspaces/1/spaces/2/apps/1/surface?widget=spend': { body: spendSurface },
    'DELETE /api/workspaces/1/home/hidden/6': () => {
      view = home({
        hidden: view.hidden.filter((h) => h.default_id !== 6),
        pins: [pinItem({ id: undefined, default_id: 6 })],
      })
      return { status: 204 }
    },
  })
  render(<Shell me={me} onLogout={() => {}} />)
  fireEvent.click(await screen.findByRole('button', { name: 'Customize' }))
  const onHome = within(
    (await screen.findByRole('heading', { name: 'Hidden from Home', level: 2 })).closest('section') as HTMLElement,
  )
  expect(onHome.getByText('Spending')).toBeTruthy()
  expect(onHome.queryByText('Spend link')).toBeNull()
  const inSidebar = within(
    screen.getByRole('heading', { name: 'Hidden from the sidebar', level: 2 }).closest('section') as HTMLElement,
  )
  expect(inSidebar.getByText('Spend link')).toBeTruthy()
  expect(inSidebar.queryByText('Spending')).toBeNull()
  fireEvent.click(inSidebar.getByRole('button', { name: 'Show Spend link again' }))
  await waitFor(() => expect(screen.queryByRole('heading', { name: 'Hidden from the sidebar' })).toBeNull())
  expect(screen.getByRole('heading', { name: 'Hidden from Home', level: 2 })).toBeTruthy()
  expect(calls.filter((c) => c.method === 'DELETE').map((c) => c.path)).toEqual(['/api/workspaces/1/home/hidden/6'])
})

test('those who may publish an app set its widgets and pin as defaults of its space, and take them back', async () => {
  let defaults: AvailableApp['defaults'] = []
  const calls = fakeFetch({
    'GET /api/workspaces/1/home': { body: home() },
    'GET /api/workspaces/1/home/available': () => ({
      body: {
        apps: [{ ...offered, space_id: 3, space_name: 'Team', space_kind: 'shared', can_set_defaults: true, defaults }],
      },
    }),
    'POST /api/workspaces/1/spaces/3/home/defaults': () => {
      defaults = [{ id: 9, kind: 'widget', widget: 'spend' }]
      return { status: 201, body: widgetItem({ id: undefined, default_id: 9, source: 'default', space_id: 3 }) }
    },
    'DELETE /api/workspaces/1/spaces/3/home/defaults/9': () => {
      defaults = []
      return { status: 204 }
    },
  })
  render(<Shell me={me} onLogout={() => {}} />)
  fireEvent.click(await screen.findByRole('button', { name: 'Customize' }))
  const more = () => screen.findByRole('button', { name: 'More actions for the Spending widget' })
  fireEvent.click(await more())
  fireEvent.click(await screen.findByRole('menuitem', { name: 'Set Spending as the space’s default' }))
  await screen.findByText('Space default')
  fireEvent.click(await more())
  fireEvent.click(await screen.findByRole('menuitem', { name: 'Stop Spending being the space’s default' }))
  await waitFor(() => expect(screen.queryByText('Space default')).toBeNull())
  fireEvent.click(await more())
  await screen.findByRole('menuitem', { name: 'Set Spending as the space’s default' })
  expect(calls.filter((c) => c.method !== 'GET').map((c) => [c.method, c.path, c.body])).toEqual([
    ['POST', '/api/workspaces/1/spaces/3/home/defaults', { kind: 'widget', app_id: 1, widget: 'spend' }],
    ['DELETE', '/api/workspaces/1/spaces/3/home/defaults/9', undefined],
  ])
  expect(screen.getByText(/You can set defaults for apps you may publish/)).toBeTruthy()
})

test('a failing request for Home leaves the menu and the page standing, with the error', async () => {
  fakeFetch({ 'GET /api/workspaces/1/home': { status: 500, body: { error: 'boom' } } })
  render(<Shell me={me} onLogout={() => {}} />)
  expect((await screen.findByRole('alert')).textContent).toContain('Something unexpected happened (error 500)')
  expect(
    within(screen.getByRole('navigation', { name: 'Sections' })).getByRole('link', { name: 'Settings' }),
  ).toBeTruthy()
})

test('the pins follow a change made elsewhere', async () => {
  let view = home()
  fakeFetch({ 'GET /api/workspaces/1/home': () => ({ body: view }) })
  render(<PinnedNav workspace={1} path="/w/1/home" />)
  await waitFor(() => expect(screen.queryByRole('region')).toBeNull())
  view = home({ pins: [pinItem()] })
  act(() => homeChanged())
  await screen.findByRole('link', { name: 'Spend' })
})

test('in customize mode a widget of one’s own has named move and remove buttons; a move sends the new order, and neither end can be passed', async () => {
  const view = home({
    widgets: [
      widgetItem({ id: 10, widget_id: 'a', widget: { id: 'a', title: 'First', kind: 'shortcut' } }),
      widgetItem({ id: 11, widget_id: 'b', widget: { id: 'b', title: 'Second', kind: 'shortcut' } }),
    ],
  })
  const calls = fakeFetch({
    'GET /api/workspaces/1/home': { body: view },
    'GET /api/workspaces/1/home/available': { body: { apps: [] } },
    'PUT /api/workspaces/1/home/order': { status: 204 },
  })
  render(<Shell me={me} onLogout={() => {}} />)
  await screen.findByRole('article', { name: 'First' })
  expect(screen.queryByRole('button', { name: 'Move First later' })).toBeNull()
  fireEvent.click(screen.getByRole('button', { name: 'Customize' }))
  const first = screen.getByRole('article', { name: 'First' })
  expect((within(first).getByRole('button', { name: 'Move First earlier' }) as HTMLButtonElement).disabled).toBe(true)
  const second = screen.getByRole('article', { name: 'Second' })
  expect((within(second).getByRole('button', { name: 'Move Second later' }) as HTMLButtonElement).disabled).toBe(true)
  const later = within(first).getByRole('button', { name: 'Move First later' })
  later.focus()
  fireEvent.click(later)
  await waitFor(() => expect(calls.some((c) => c.method === 'PUT')).toBe(true))
  expect(calls.find((c) => c.method === 'PUT')?.body).toEqual({ kind: 'widget', ids: [11, 10] })
  expect(within(first).getByRole('button', { name: 'Remove First' })).toBeTruthy()
})

test('an empty Home opens customization with built-in options even when no apps are available', async () => {
  fakeFetch({
    'GET /api/workspaces/1/home': { body: home() },
    'GET /api/workspaces/1/home/available': { body: { apps: [offered] } },
  })
  const { unmount } = render(<Shell me={me} onLogout={() => {}} />)
  await screen.findByRole('button', { name: 'Add to Home' })
  fireEvent.click(await screen.findByRole('button', { name: /^Add to Home$/ }))
  expect(await screen.findByRole('button', { name: 'Add Spending to Home' })).toBeTruthy()
  expect(document.activeElement).toBe(screen.getByRole('heading', { name: 'Add to Home' }))
  expect(screen.getByRole('button', { name: 'Done' }).getAttribute('aria-expanded')).toBe('true')
  unmount()

  fakeFetch({
    'GET /api/workspaces/1/home': { body: home() },
    'GET /api/workspaces/1/home/available': { body: { apps: [] } },
  })
  render(<Shell me={me} onLogout={() => {}} />)
  fireEvent.click(await screen.findByRole('button', { name: /^Add to Home$/ }))
  expect(await screen.findByRole('button', { name: 'Add Recent conversations to Home' })).toBeTruthy()
  expect(screen.getByRole('button', { name: 'Add Boards to Home' })).toBeTruthy()
  expect(screen.getByRole('button', { name: 'Add Files & Docs to Home' })).toBeTruthy()
})

test('while Home loads it shows the shape of widgets, and says it is loading', async () => {
  let answer: (() => void) | undefined
  fakeFetch({
    'GET /api/workspaces/1/home': async () => {
      await new Promise<void>((resolve) => (answer = resolve))
      return { body: home() }
    },
    'GET /api/workspaces/1/home/available': { body: { apps: [] } },
  })
  const { container } = render(<Shell me={me} onLogout={() => {}} />)
  await screen.findByRole('heading', { name: /^Good (morning|afternoon|evening), Ann$/, level: 1 })
  await waitFor(() => expect(answer).toBeDefined())
  expect(container.querySelector('[aria-busy="true"]')).toBeTruthy()
  expect(screen.getByText('Loading…')).toBeTruthy()
  answer?.()
  await screen.findByRole('button', { name: 'Add to Home' })
  expect(container.querySelector('[aria-busy="true"]')).toBeNull()
})

test('an app’s offer says what is on Home already: Added, with a way to take it off', async () => {
  fakeFetch({
    'GET /api/workspaces/1/home': { body: home({ widgets: [widgetItem()], pins: [pinItem()] }) },
    'GET /api/workspaces/1/home/available': { body: { apps: [offered] } },
    'GET /api/workspaces/1/spaces/2/apps/1/surface?widget=spend': { body: spendSurface },
  })
  render(<Shell me={me} onLogout={() => {}} />)
  fireEvent.click(await screen.findByRole('button', { name: 'Customize' }))
  const group = await screen.findByRole('list', { name: 'Expenses' })
  const rows = within(group).getAllByRole('listitem')
  expect(within(rows[0]).getByText('Added')).toBeTruthy()
  const take = within(rows[0]).getByRole('button', { name: 'Remove Spending' })
  expect(take.textContent).toBe('Remove')
  expect(within(rows[1]).getByText('Pinned')).toBeTruthy()
  expect(within(rows[1]).getByRole('button', { name: 'Unpin Spend' }).textContent).toBe('Unpin')
})

function movable() {
  let order = [10, 11]
  const make = (id: number, title: string) =>
    widgetItem({ id, widget_id: `w${id}`, widget: { id: `w${id}`, title, kind: 'shortcut' } })
  const byId: Record<number, HomeItem> = { 10: make(10, 'First'), 11: make(11, 'Second') }
  const held: (() => void)[] = []
  let hold = false
  const calls = fakeFetch({
    'GET /api/workspaces/1/home': async () => {
      if (hold) await new Promise<void>((resolve) => held.push(resolve))
      return { body: home({ widgets: order.map((id) => byId[id]) }) }
    },
    'GET /api/workspaces/1/home/available': { body: { apps: [] } },
    'PUT /api/workspaces/1/home/order': (call) => {
      order = (call.body as { ids: number[] }).ids
      return { status: 204 }
    },
    'DELETE /api/workspaces/1/home/items/10': () => {
      order = order.filter((id) => id !== 10)
      return { status: 204 }
    },
  })
  return {
    calls,
    holdNext: () => {
      hold = true
    },
    release: () => {
      hold = false
      for (const go of held.splice(0)) go()
    },
  }
}

test('a move keeps Home shown while it reloads, keeps the keyboard on the button, and says where the widget went', async () => {
  const server = movable()
  render(<Shell me={me} onLogout={() => {}} />)
  await screen.findByRole('article', { name: 'First' })
  fireEvent.click(screen.getByRole('button', { name: 'Customize' }))
  const later = screen.getByRole('button', { name: 'Move First later' })
  later.focus()
  server.holdNext()
  fireEvent.click(later)
  const said = await screen.findByText('First moved to position 2 of 2')
  expect(said.closest('[role="status"]')).toBeTruthy()
  expect(screen.getByRole('article', { name: 'First' })).toBeTruthy()
  expect(screen.getByRole('heading', { name: 'Add from your apps' })).toBeTruthy()
  expect(screen.queryByText('Loading…')).toBeNull()
  server.release()
  await waitFor(() => expect(document.activeElement).toBe(screen.getByRole('button', { name: 'Move First earlier' })))
  expect(screen.getAllByRole('article').map((a) => a.querySelector('h2')?.textContent)).toEqual(['Second', 'First'])
})

test('a move that leaves the widget able to go the same way keeps the keyboard on the same button', async () => {
  let order = [10, 11, 12]
  const byId: Record<number, HomeItem> = Object.fromEntries(
    ['First', 'Second', 'Third'].map((title, n) => [
      10 + n,
      widgetItem({ id: 10 + n, widget_id: `w${n}`, widget: { id: `w${n}`, title, kind: 'shortcut' } }),
    ]),
  )
  fakeFetch({
    'GET /api/workspaces/1/home': () => ({ body: home({ widgets: order.map((id) => byId[id]) }) }),
    'GET /api/workspaces/1/home/available': { body: { apps: [] } },
    'PUT /api/workspaces/1/home/order': (call) => {
      order = (call.body as { ids: number[] }).ids
      return { status: 204 }
    },
  })
  render(<Shell me={me} onLogout={() => {}} />)
  await screen.findByRole('article', { name: 'First' })
  fireEvent.click(screen.getByRole('button', { name: 'Customize' }))
  fireEvent.click(screen.getByRole('button', { name: 'Move First later' }))
  await screen.findByText('First moved to position 2 of 3')
  await waitFor(() => expect(document.activeElement).toBe(screen.getByRole('button', { name: 'Move First later' })))
})

test('removing a widget puts the keyboard on the next one’s remove button, and says so', async () => {
  movable()
  render(<Shell me={me} onLogout={() => {}} />)
  await screen.findByRole('article', { name: 'First' })
  fireEvent.click(screen.getByRole('button', { name: 'Customize' }))
  fireEvent.click(screen.getByRole('button', { name: 'Remove First' }))
  await screen.findByText('First removed from Home')
  await waitFor(() => expect(screen.queryByRole('article', { name: 'First' })).toBeNull())
  expect(document.activeElement).toBe(screen.getByRole('button', { name: 'Remove Second' }))
})

test('someone who may not set a space’s defaults is not offered them', async () => {
  fakeFetch({
    'GET /api/workspaces/1/home': { body: home() },
    'GET /api/workspaces/1/home/available': {
      body: { apps: [{ ...offered, space_id: 3, space_name: 'Team', space_kind: 'shared', can_set_defaults: false }] },
    },
  })
  render(<Shell me={me} onLogout={() => {}} />)
  fireEvent.click(await screen.findByRole('button', { name: 'Customize' }))
  await screen.findByRole('button', { name: 'Add Spending to Home' })
  expect(screen.queryByRole('button', { name: /^More actions for/ })).toBeNull()
  expect(screen.queryByText(/You can set defaults for apps you may publish/)).toBeNull()
})

test('a widget and a pin of the same name have “more” menus named apart', async () => {
  fakeFetch({
    'GET /api/workspaces/1/home': { body: home() },
    'GET /api/workspaces/1/home/available': {
      body: {
        apps: [
          {
            ...offered,
            space_id: 3,
            space_kind: 'shared',
            space_name: 'Team',
            can_set_defaults: true,
            widgets: [{ id: 'eq', title: 'Equipment', kind: 'summaries' }],
            pin: { label: 'Equipment' },
          },
        ],
      },
    },
  })
  render(<Shell me={me} onLogout={() => {}} />)
  fireEvent.click(await screen.findByRole('button', { name: 'Customize' }))
  expect(await screen.findByRole('button', { name: 'More actions for the Equipment widget' })).toBeTruthy()
  expect(screen.getByRole('button', { name: 'More actions for the Equipment pin' })).toBeTruthy()
})

test('a reload started before a move finishes doesn’t settle the keyboard; the reload after it does', async () => {
  let order = [10, 11]
  const byId: Record<number, HomeItem> = Object.fromEntries(
    ['First', 'Second'].map((title, n) => [
      10 + n,
      widgetItem({ id: 10 + n, widget_id: `w${n}`, widget: { id: `w${n}`, title, kind: 'shortcut' } }),
    ]),
  )
  const held: (() => void)[] = []
  let hold = false
  let finishMove: (() => void) | undefined
  fakeFetch({
    'GET /api/workspaces/1/home': async () => {
      const snapshot = home({ widgets: order.map((id) => byId[id]) })
      if (hold) await new Promise<void>((resolve) => held.push(resolve))
      return { body: snapshot }
    },
    'GET /api/workspaces/1/home/available': { body: { apps: [] } },
    'PUT /api/workspaces/1/home/order': async (call) => {
      await new Promise<void>((resolve) => (finishMove = resolve))
      order = (call.body as { ids: number[] }).ids
      return { status: 204 }
    },
  })
  render(<Shell me={me} onLogout={() => {}} />)
  await screen.findByRole('article', { name: 'First' })
  fireEvent.click(screen.getByRole('button', { name: 'Customize' }))
  const later = screen.getByRole('button', { name: 'Move First later' })
  later.focus()
  fireEvent.click(later)
  await waitFor(() => expect(finishMove).toBeDefined())
  hold = true
  act(() => homeChanged())
  await waitFor(() => expect(held.length).toBeGreaterThan(0))
  act(() => {
    for (const go of held.splice(0)) go()
  })
  await screen.findByRole('article', { name: 'First' })
  expect(document.activeElement).toBe(later)
  hold = false
  act(() => finishMove?.())
  await screen.findByText('First moved to position 2 of 2')
  await waitFor(() => expect(document.activeElement).toBe(screen.getByRole('button', { name: 'Move First earlier' })))
})

test('a Home change answered after its session ended tells nothing to whatever shows Home next', async () => {
  let answer: () => void = () => {}
  let deleted = false
  const calls = fakeFetch({
    'GET /api/workspaces/1/home': () => ({
      body: home({
        widgets: deleted ? [] : [widgetItem({ id: 10, widget: { id: 'w0', title: 'First', kind: 'shortcut' } })],
      }),
    }),
    'GET /api/workspaces/1/home/available': { body: { apps: [] } },
    'DELETE /api/workspaces/1/home/items/10': () =>
      new Promise((done) => {
        answer = () => {
          deleted = true
          done({ status: 204 })
        }
      }),
  })
  beginSession(1)
  render(<Shell me={me} onLogout={() => {}} />)
  await screen.findByRole('article', { name: 'First' })
  fireEvent.click(screen.getByRole('button', { name: 'Customize' }))
  fireEvent.click(screen.getByRole('button', { name: 'Remove First' }))
  await waitFor(() => expect(calls.some((c) => c.method === 'DELETE')).toBe(true))
  endSession()
  beginSession(2)
  const loads = () => calls.filter((c) => c.method === 'GET' && c.path === '/api/workspaces/1/home').length
  const before = loads()
  await act(async () => answer())
  await new Promise((r) => setTimeout(r, 20))
  expect(loads()).toBe(before)
})

test('Customize Home shows an app’s icon beside its pin and in its list of what can be added', async () => {
  fakeFetch({
    'GET /api/workspaces/1/home': { body: home({ pins: [pinItem({ app_icon: '🧾' })] }) },
    'GET /api/workspaces/1/home/available': { body: { apps: [{ ...offered, icon: '🧾' }] } },
    'GET /api/workspaces/1/conversations': { body: { conversations: [] } },
  })
  render(<Shell me={me} onLogout={() => {}} />)
  fireEvent.click(await screen.findByRole('button', { name: 'Customize' }))
  const pins = await screen.findByRole('heading', { name: 'Pinned to the sidebar', level: 2 })
  const pinSection = pins.closest('section') as HTMLElement
  expect(within(pinSection).getByText('🧾')).toBeTruthy()
  const add = (await screen.findByRole('heading', { name: 'Add from your apps', level: 2 })).closest(
    'section',
  ) as HTMLElement
  expect(within(add).getByText('🧾')).toBeTruthy()
  expect(within(add).queryByText('EX')).toBeNull()
})

test('the only line above the message box is the date', async () => {
  fakeFetch({
    'GET /api/workspaces/1/home': { body: home({ widgets: [widgetItem()] }) },
    'GET /api/workspaces/1/home/available': { body: { apps: [] } },
    'GET /api/workspaces/1/spaces/2/apps/1/surface?widget=spend': { body: spendSurface },
  })
  render(<Shell me={me} onLogout={() => {}} />)
  await screen.findByRole('list', { name: 'Widgets' })
  expect(screen.getByRole('button', { name: 'Customize' })).toBeTruthy()
  expect(document.querySelector('.ui-page-header-help')?.children).toHaveLength(1)
  expect(document.querySelector('.ui-page-header-help > time')).toBeTruthy()
  expect(screen.getAllByRole('heading', { level: 1 })).toHaveLength(1)
  expect(screen.queryByText(/Your overview/)).toBeNull()
})

test('Customize says what it changes, names what each row is, and scrolls to its panel with focus inside it', async () => {
  const scroll = vi.fn()
  Object.defineProperty(Element.prototype, 'scrollIntoView', { configurable: true, value: scroll })
  fakeFetch({
    'GET /api/workspaces/1/home': { body: home({ widgets: [widgetItem()] }) },
    'GET /api/workspaces/1/home/available': {
      body: {
        apps: [
          {
            ...offered,
            widgets: [
              ...offered.widgets,
              { id: 'board', title: 'Board view', kind: 'screen', size: 'large' },
              { id: 'jump', title: 'Jump to expenses', kind: 'shortcut', size: 'small' },
            ],
          },
        ],
      },
    },
    'GET /api/workspaces/1/spaces/2/apps/1/surface?widget=spend': { body: spendSurface },
  })
  render(<Shell me={me} onLogout={() => {}} />)
  fireEvent.click(await screen.findByRole('button', { name: 'Customize' }))
  const add = await screen.findByRole('heading', { name: 'Add from your apps', level: 2 })
  const group = within(add.closest('section') as HTMLElement)
  expect(await group.findByText('Numbers')).toBeTruthy()
  expect(group.getByText('Screen')).toBeTruthy()
  expect(group.getByText('Shortcut')).toBeTruthy()
  expect(group.getByText('Sidebar link')).toBeTruthy()
  for (const raw of ['numbers', 'summaries', 'screen', 'shortcut', 'pin']) expect(group.queryByText(raw)).toBeNull()
  expect(screen.getByText(/Choose what shows on Home and which apps appear in the sidebar/)).toBeTruthy()
  expect(screen.getByRole('heading', { name: 'Pinned to the sidebar', level: 2 })).toBeTruthy()
  expect(screen.getByText('These apps appear in the sidebar under Pinned apps.')).toBeTruthy()
  await waitFor(() => expect(document.activeElement).toBe(screen.getByRole('heading', { name: 'Add to Home' })))
  const panel = scroll.mock.contexts[0] as HTMLElement
  expect(panel.className).toContain('ui-home-customize')
  expect(scroll).toHaveBeenCalledWith({ block: 'start' })
})

const readyModels = {
  providers: [{ provider: 'script', name: 'Script', scope: 'instance', models: [{ id: 'x', name: 'X' }] }],
}

test('a starter fills and focuses an editable draft without creating a conversation', async () => {
  const calls = fakeFetch({
    'GET /api/workspaces/1/home': { body: home() },
    'GET /api/workspaces/1/models': { body: readyModels },
  })
  render(<Shell me={me} onLogout={() => {}} />)
  const starters = within(await screen.findByRole('region', { name: 'Try a starting point' }))
  const box = screen.getByLabelText('Message') as HTMLTextAreaElement
  expect(screen.getByRole('heading', { name: 'What’s next?' })).toBeTruthy()
  for (const [name, prompt] of [
    ['Plan a project', 'goal, team and deadline'],
    ['Build an app', 'equipment checkout'],
    ['Draft a document', 'team handbook'],
  ]) {
    fireEvent.click(starters.getByRole('button', { name }))
    await waitFor(() => expect(document.activeElement).toBe(box))
    expect(box.value).toContain(prompt)
    fireEvent.change(box, { target: { value: 'My own draft' } })
    expect(box.value).toBe('My own draft')
  }
  expect(calls.some((c) => c.method === 'POST')).toBe(false)
})

test('only ready pins fill a Home without widgets, in order and on the pinned screens', async () => {
  const calls = fakeFetch({
    'GET /api/workspaces/1/models': { body: readyModels },
    'GET /api/workspaces/1/home': {
      body: home({
        pins: [
          pinItem({ screen: 'new' }),
          pinItem({ id: 12, state: 'unavailable', reason: 'offline', label: 'Offline' }),
          pinItem({ source: 'default', id: undefined, default_id: 3, app_id: 5, label: '', app_name: 'Travel' }),
        ],
      }),
    },
  })
  render(<Shell me={me} onLogout={() => {}} />)
  const pins = within(await screen.findByRole('region', { name: 'Your apps' }))
  expect(pins.getAllByRole('link').map((a) => [a.textContent?.trim(), a.getAttribute('href')])).toEqual([
    ['All apps', '/w/1/apps'],
    ['Spend', '/w/1/apps/2-1-new'],
    ['Travel', '/w/1/apps/2-5'],
  ])
  expect(await screen.findByRole('heading', { name: 'Start with a task' })).toBeTruthy()
  expect(screen.queryByRole('button', { name: 'Add to Home' })).toBeNull()
  expect(calls.filter((c) => c.path.endsWith('/conversations/recent'))).toHaveLength(1)
  expect(calls.some((c) => c.path.endsWith('/conversations'))).toBe(false)
})

test('a chosen recent list stays beside the pins and replaces the examples', async () => {
  fakeFetch({
    'GET /api/workspaces/1/home': { body: home({ built_ins: ['conversations'], pins: [pinItem()] }) },
    'GET /api/workspaces/1/models': { body: readyModels },
    'GET /api/workspaces/1/conversations/recent': {
      body: { conversations: [{ id: 15, title: 'Week in review', updated_at: '2026-12-14T19:00:00Z' }] },
    },
  })
  render(<Shell me={me} onLogout={() => {}} />)
  const chats = within(await screen.findByRole('region', { name: 'Recent conversations' }))
  expect((await chats.findByRole('link', { name: 'Week in review' })).getAttribute('href')).toBe(
    '/w/1/conversations/15',
  )
  expect(screen.getByRole('heading', { name: 'Your apps' })).toBeTruthy()
  expect(screen.queryByRole('button', { name: 'Plan a project' })).toBeNull()
})

test('without a ready model an admin can connect one or go straight to Files & Docs', async () => {
  fakeFetch({
    'GET /api/workspaces/1/home': { body: home() },
    'GET /api/workspaces/1/models': { body: { providers: [] } },
  })
  render(<Shell me={me} onLogout={() => {}} />)
  expect((await screen.findByRole('link', { name: 'Connect an AI service' })).getAttribute('href')).toBe(
    '/w/1/admin/providers',
  )
  expect(screen.getByRole('link', { name: 'Open Files & Docs' }).getAttribute('href')).toBe('/w/1/knowledge')
  expect(screen.queryByRole('button', { name: 'Plan a project' })).toBeNull()
})

test('removing Resume while the list loads stops follow-up builder requests', async () => {
  claimDrafts(1)
  const at = '2026-12-10T12:00:00Z'
  keepBuilderSession(1, 37, { space: 2, app: 1, conversationCreatedAt: at, appCreatedAt: at })
  let finish!: () => void
  const pending = new Promise<void>((resolve) => {
    finish = resolve
  })
  const calls = fakeFetch({
    'GET /api/workspaces/1/conversations': async () => {
      await pending
      return { body: { conversations: [{ id: 37, workspace_id: 1, role: 'owner', created_at: at }] } }
    },
  })
  const view = render(<HomeResume workspace={1} pins={[]} />)
  expect(calls).toHaveLength(1)
  view.unmount()
  await act(async () => {
    finish()
    await calls[0].read
  })
  expect(calls).toHaveLength(1)
})

test('approved highlights open as inert text, dismiss by version and come back for a later release', async () => {
  const member: Me = { ...me, workspaces: [{ id: 1, name: 'Team', role: 'member' }] }
  const highlights = `A better Library. ${'More details. '.repeat(20)}<img src="https://example.invalid/tracking">`
  const remote = '![A board](https://example.invalid/board.png)'
  let notes = [{ version: 'v1.0.0', highlights: { en: `${highlights}\n\n${remote}` } }]
  const calls = fakeFetch({
    'GET /api/workspaces/1/home': { body: home() },
    'GET /api/workspaces/1/releases': () => ({ body: { notes } }),
    'POST /api/workspaces/1/releases/v1.0.0/dismiss': () => {
      notes = []
      return { status: 204 }
    },
  })
  render(<Shell me={member} onLogout={() => {}} />)
  await screen.findByText('What’s new in v1.0.0')
  expect(screen.queryByText(highlights)).toBeNull()
  const read = screen.getByRole('button', { name: 'See what changed' })
  fireEvent.click(read)
  const dialog = await screen.findByRole('dialog', { name: 'What’s new in v1.0.0' })
  expect(dialog.querySelector('.ui-release-text')?.textContent).toContain(highlights)
  expect(within(dialog).getByRole('link', { name: /A board/ })).toBeTruthy()
  expect(dialog.querySelector('img')).toBeNull()
  fireEvent.click(within(dialog).getByRole('button', { name: 'Close' }))
  const actions = read.closest('.ui-checklist-actions') as HTMLElement
  fireEvent.click(within(actions).getByRole('button', { name: 'Got it' }))
  await waitFor(() => expect(screen.queryByText('What’s new in v1.0.0')).toBeNull())
  notes = [{ version: 'v1.0.1', highlights: { en: 'Next release' } }]
  fireEvent.focus(window)
  expect(await screen.findByText('Next release')).toBeTruthy()
  const requests = calls.filter((c) => c.path.includes('/releases'))
  expect(requests.some((c) => c.method === 'POST')).toBe(true)
  for (const request of requests) expect(request.headers['x-taskto-expected-user']).toBe('1')
  expect(calls.some((call) => call.path.endsWith('/updates'))).toBe(false)
})

test('the release card previews bold text and lists without Markdown marks, cut after they are gone', async () => {
  const member: Me = { ...me, workspaces: [{ id: 1, name: 'Team', role: 'member' }] }
  const filler = 'word '.repeat(37).trim()
  const highlights = `${filler}\n\n- **Hand over the busywork** - Ask in your own words.\n- **Boards** for everyone's tasks, and more besides.`
  fakeFetch({
    'GET /api/workspaces/1/home': { body: home() },
    'GET /api/workspaces/1/releases': { body: { notes: [{ version: 'v1.0.0', highlights: { en: highlights } }] } },
  })
  render(<Shell me={member} onLogout={() => {}} />)
  const plain = `${filler} Hand over the busywork - Ask in your own words. Boards for everyone's tasks, and more besides.`
  expect((await screen.findByText(/Hand over the busywork/)).textContent).toBe(`${plain.slice(0, 240)}…`)
})

test('the release dialog formats bold text, lists and links, below its own title', async () => {
  const member: Me = { ...me, workspaces: [{ id: 1, name: 'Team', role: 'member' }] }
  const en =
    '# Highlights\n\n**Hand over the busywork**\n- Ask in your own words.\n- See [the guide](https://example.com/guide).'
  fakeFetch({
    'GET /api/workspaces/1/home': { body: home() },
    'GET /api/workspaces/1/releases': { body: { notes: [{ version: 'v1.0.0', highlights: { en } }] } },
  })
  render(<Shell me={member} onLogout={() => {}} />)
  fireEvent.click(await screen.findByRole('button', { name: 'See what changed' }))
  const dialog = within(await screen.findByRole('dialog', { name: 'What’s new in v1.0.0' }))
  expect(dialog.getByRole('heading', { name: 'Highlights', level: 3 })).toBeTruthy()
  expect(dialog.getByText('Hand over the busywork').tagName).toBe('STRONG')
  expect(dialog.getAllByRole('listitem').map((item) => item.textContent)).toEqual([
    'Ask in your own words.',
    'See the guide.',
  ])
  expect(dialog.getByRole('link', { name: 'the guide' }).getAttribute('href')).toBe('https://example.com/guide')
})

test('the release card shows no empty preview when the notes have no words', async () => {
  const member: Me = { ...me, workspaces: [{ id: 1, name: 'Team', role: 'member' }] }
  fakeFetch({
    'GET /api/workspaces/1/home': { body: home() },
    'GET /api/workspaces/1/releases': { body: { notes: [{ version: 'v1.0.0', highlights: { en: '---' } }] } },
  })
  const { container } = render(<Shell me={member} onLogout={() => {}} />)
  await screen.findByRole('button', { name: 'See what changed' })
  expect(container.querySelector('p[dir="auto"]:empty')).toBeNull()
})

test('only an operator gets the Home update link and Server admin dot for a fresh update, including main commits', async () => {
  let stale = false
  const calls = fakeFetch({
    'GET /api/workspaces/1/home': { body: home() },
    'GET /api/workspaces/1/releases': { body: { notes: [] } },
    'GET /api/workspaces/1/updates': () => ({
      body: { running_version: 'a'.repeat(40), stale, status: { available: { version: 'b'.repeat(40) } } },
    }),
  })
  const { rerender } = render(<Shell me={me} onLogout={() => {}} />)
  await screen.findByRole('button', { name: 'Customize' })
  expect(calls.some((call) => call.path.endsWith('/updates'))).toBe(false)
  rerender(<Shell me={{ ...me, is_operator: true }} onLogout={() => {}} />)
  const link = await screen.findByRole('link', { name: 'Updates and backups' })
  expect(link.getAttribute('href')).toBe('/w/1/server/status')
  expect(screen.getByTitle('An update is available')).toBeTruthy()
  expect(screen.queryByRole('button', { name: 'See what changed' })).toBeNull()
  stale = true
  fireEvent.focus(window)
  await waitFor(() => expect(screen.queryByTitle('An update is available')).toBeNull())
  expect(screen.queryByRole('link', { name: 'Updates and backups' })).toBeNull()
})

test('the release card shows the highlights in the person’s language and falls back to English', async () => {
  const member: Me = { ...me, workspaces: [{ id: 1, name: 'Team', role: 'member' }] }
  let notes: { version: string; highlights: Record<string, string> }[] = [
    { version: 'v1.0.0', highlights: { en: 'English words', 'pt-BR': 'Palavras em português' } },
  ]
  fakeFetch({
    'GET /api/workspaces/1/home': { body: home() },
    'GET /api/workspaces/1/releases': () => ({ body: { notes } }),
  })
  await act(() => setPreferences({ user: 'pt-BR' }))
  try {
    const { unmount } = render(<Shell me={member} onLogout={() => {}} />)
    expect(await screen.findByText('Palavras em português')).toBeTruthy()
    expect(screen.queryByText('English words')).toBeNull()
    notes = [{ version: 'v1.0.1', highlights: { en: 'Only English words' } }]
    fireEvent.focus(window)
    expect(await screen.findByText('Only English words')).toBeTruthy()
    unmount()
    await act(() => setPreferences({ user: 'en' }))
    notes = [{ version: 'v1.0.0', highlights: { en: 'English words', 'pt-BR': 'Palavras em português' } }]
    render(<Shell me={member} onLogout={() => {}} />)
    expect(await screen.findByText('English words')).toBeTruthy()
  } finally {
    await act(() => setPreferences({ user: null }))
  }
})

test('opening Updates and backups reads the update status once, and Refresh once more', async () => {
  const operator: Me = { ...me, is_operator: true, workspaces: [{ id: 1, name: 'Team', role: 'admin' }] }
  const calls = fakeFetch({
    'GET /api/workspaces/1/releases': { body: { notes: [] } },
    'GET /api/workspaces/1/backup': { body: { health: 'ok' } },
    'GET /api/workspaces/1/updates': { body: { configured: true, running_version: 'a'.repeat(40), stale: false } },
  })
  window.history.replaceState(null, '', '/w/1/server/status')
  render(<Shell me={operator} onLogout={() => {}} />)
  await screen.findByRole('button', { name: 'Refresh' })
  await waitFor(() => expect(calls.filter((c) => c.path.endsWith('/updates'))).toHaveLength(1))
  fireEvent.click(screen.getByRole('button', { name: 'Refresh' }))
  await waitFor(() => expect(calls.filter((c) => c.path.endsWith('/updates'))).toHaveLength(2))
})

const chat = { id: 15, title: 'Week in review', updated_at: '2026-12-14T19:00:00Z' }

test('a Home nobody has arranged offers the last chat and lists the recent ones, until something is placed', async () => {
  let view = home()
  fakeFetch({
    'GET /api/workspaces/1/home': () => ({ body: view }),
    'GET /api/workspaces/1/models': { body: readyModels },
    'GET /api/workspaces/1/conversations/recent': { body: { conversations: [chat] } },
  })
  render(<Shell me={me} onLogout={() => {}} />)
  const link = await screen.findByRole('link', { name: 'Continue “Week in review”' })
  expect(link.getAttribute('href')).toBe('/w/1/conversations/15')
  expect(await screen.findByRole('region', { name: 'Recent conversations' })).toBeTruthy()
  expect(screen.queryByRole('region', { name: 'Try a starting point' })).toBeNull()
  view = home({ built_ins: ['boards'] })
  act(() => homeChanged())
  await waitFor(() => expect(screen.queryByRole('region', { name: 'Recent conversations' })).toBeNull())
  expect(screen.getByRole('link', { name: 'Continue “Week in review”' })).toBeTruthy()
})

test('recent chats that can’t be read leave Home standing, with no error for a list nobody asked for', async () => {
  fakeFetch({
    'GET /api/workspaces/1/home': { body: home() },
    'GET /api/workspaces/1/models': { body: readyModels },
    'GET /api/workspaces/1/conversations/recent': { status: 500, body: { error: 'boom' } },
  })
  render(<Shell me={me} onLogout={() => {}} />)
  expect(await screen.findByRole('region', { name: 'Try a starting point' })).toBeTruthy()
  expect(screen.queryByRole('alert')).toBeNull()
  expect(screen.queryByRole('link', { name: /^Continue/ })).toBeNull()
})
