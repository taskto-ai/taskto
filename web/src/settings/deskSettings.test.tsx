// @vitest-environment jsdom

import { act, cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { afterEach, beforeEach, describe, expect, test, vi } from 'vitest'
import type { Me } from '../api'
import { Desk } from '../desk/Desk'
import { WIDE } from '../media'
import { setFocusedPlace, usePath } from '../router'
import { beginSession } from '../session'
import { fakeFetch } from '../test/fakes'
import { resetToasts } from '../ui/Toast'

vi.mock('../shell/SectionPage', async () => {
  const { SettingsPage } = await import('./SettingsPage')
  return {
    Loading: () => null,
    SectionPage: ({
      route,
      me,
      workspace,
    }: {
      route: { section: string; item?: string }
      me: Me
      workspace: { id: number; name: string; role: 'admin' | 'member' }
    }) => (route.section === 'settings' ? <SettingsPage me={me} workspace={workspace} tab={route.item} /> : null),
  }
})

const member = { id: 1, name: 'Home', role: 'member' as const }
const me: Me = {
  user: { id: 1, email: 'owner@example.com', name: 'Owner' },
  workspaces: [member],
  can_create_workspace: false,
  has_password: true,
  password_login: true,
  is_operator: false,
}

const deskOf = (layout: unknown, version = 3) => ({
  id: 9,
  name: '',
  layout,
  version,
  updated_at: '2026-01-01T00:00:00Z',
})

const saved = (tabs: { id: string; path: string }[], active: string) => ({
  v: 1,
  focus: 'ga',
  root: { group: 'ga', active, tabs },
})

function Harness() {
  const path = usePath()
  return <Desk me={me} workspace={member} path={path} failed={null} />
}

function stubScreen(wide: boolean) {
  vi.stubGlobal('matchMedia', (q: string) => ({
    matches: q === WIDE ? wide : false,
    media: q,
    addEventListener: () => {},
    removeEventListener: () => {},
  }))
}

async function mount(layout: unknown, at: string) {
  window.history.replaceState(null, '', at)
  fakeFetch({
    'GET /api/workspaces/1/desks/main': { body: deskOf(layout) },
    'PUT /api/workspaces/1/desks/main/layout': (call: { body: unknown }) => {
      const sent = call.body as { version: number; layout: unknown }
      return { body: deskOf(sent.layout, sent.version + 1) }
    },
  })
  render(<Harness />)
  await screen.findAllByRole('navigation', { name: 'Settings' })
  await act(async () => {})
}

const current = () => document.querySelector('.settings-nav-link[aria-current="page"]')?.textContent ?? null

beforeEach(() => {
  beginSession(1)
  localStorage.clear()
  resetToasts()
})
afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
  setFocusedPlace(null)
})

describe.each([
  ['a wide screen', true],
  ['a narrow screen', false],
])('a saved desk whose settings tab the viewer no longer has, on %s', (_, wide) => {
  test('a link to a tab the viewer has is left where it is', async () => {
    stubScreen(wide)
    await mount(saved([{ id: 'ta', path: '/w/1/settings/members' }], 'ta'), '/w/1/settings/sessions')
    await act(async () => {})
    expect(window.location.pathname).toBe('/w/1/settings/sessions')
    expect(current()).toBe('Sessions')
  })

  test('the bare settings address is left where it is', async () => {
    stubScreen(wide)
    await mount(saved([{ id: 'ta', path: '/w/1/settings/members' }], 'ta'), '/w/1/settings')
    await act(async () => {})
    expect(window.location.pathname).toBe('/w/1/settings')
  })

  test('the saved tab itself is replaced by the first tab the viewer has', async () => {
    stubScreen(wide)
    await mount(saved([{ id: 'ta', path: '/w/1/settings/members' }], 'ta'), '/w/1/settings/members')
    await waitFor(() => expect(window.location.pathname).toBe('/w/1/settings/profile'))
  })
})

test('selecting the saved tab the viewer no longer has again leaves the first tab in the address', async () => {
  stubScreen(true)
  await mount(
    saved(
      [
        { id: 'ta', path: '/w/1/settings/members' },
        { id: 'tb', path: '/w/1/settings/providers' },
      ],
      'ta',
    ),
    '/w/1/settings/members',
  )
  await waitFor(() => expect(window.location.pathname).toBe('/w/1/settings/profile'))
  fireEvent.click(screen.getAllByRole('tab')[0])
  await act(async () => {})
  await waitFor(() => expect(window.location.pathname).toBe('/w/1/settings/profile'))
  expect(current()).toBe('Profile')
})
