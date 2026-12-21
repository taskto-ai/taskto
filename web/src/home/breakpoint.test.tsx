// @vitest-environment jsdom

import { act, cleanup, render, screen, within } from '@testing-library/react'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'
import type { HomeItem, HomeView, Me } from '../api'
import { WIDE } from '../media'
import { Shell } from '../shell/Shell'
import { fakeFetch } from '../test/fakes'

const me: Me = {
  user: { id: 1, email: 'ann@example.com', name: 'Ann' },
  workspaces: [{ id: 1, name: 'Home', role: 'admin' }],
  can_create_workspace: false,
  has_password: true,
  password_login: true,
  is_operator: false,
}

const CATALOG = 'https://taskto.ai/catalogs/apps/v1.json'
const surface = [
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

const widget: HomeItem = {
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
  release: {
    number: 3,
    definition_version: 2,
    requires: ['component.Column', 'component.Stat', 'slot.home_widgets.v1'],
  },
}

const view: HomeView = {
  built_ins: [],
  widgets: [widget],
  pins: [],
  hidden: [],
  limits: { widgets: 24, pins: 20 },
}

function stubWide(initial: boolean) {
  let wide = initial
  const listeners = new Set<() => void>()
  vi.stubGlobal('matchMedia', (q: string) => ({
    get matches() {
      return q === WIDE ? wide : false
    },
    media: q,
    addEventListener: (_: string, f: () => void) => listeners.add(f),
    removeEventListener: (_: string, f: () => void) => listeners.delete(f),
  }))
  return (next: boolean) =>
    act(async () => {
      wide = next
      for (const f of listeners) f()
    })
}

beforeEach(() => {
  window.history.replaceState(null, '', '/w/1/home')
  localStorage.clear()
})
afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
})

test('a Home widget is the same drawn widget after the screen crosses the breakpoint both ways', async () => {
  const cross = stubWide(true)
  fakeFetch({
    'GET /api/workspaces/1/home': { body: view },
    'GET /api/workspaces/1/home/available': { body: { apps: [] } },
    'GET /api/workspaces/1/spaces/2/apps/1/surface?widget=spend': { body: surface },
  })
  render(<Shell me={me} onLogout={() => {}} />)
  const drawn = await screen.findByRole('article', { name: 'Spending' })
  await within(drawn).findByText('4.50')
  const column = drawn.querySelector('a2ui-basic-column')
  expect(column).not.toBeNull()

  for (const wide of [false, true, false, true]) {
    await cross(wide)
    await act(async () => {})
    const now = screen.getByRole('article', { name: 'Spending' })
    expect(now).toBe(drawn)
    expect(now.isConnected).toBe(true)
    expect(now.querySelector('a2ui-basic-column')).toBe(column)
    expect(within(now).getByText('4.50')).toBeTruthy()
    expect(within(now).getByText('Total spent')).toBeTruthy()
  }
})
