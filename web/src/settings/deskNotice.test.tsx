// @vitest-environment jsdom

import { act, cleanup, render, screen, waitFor } from '@testing-library/react'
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
    }) => (
      <SettingsPage
        me={me}
        workspace={workspace}
        area={route.section as 'settings' | 'admin' | 'server'}
        tab={route.item}
      />
    ),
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
  has_password: true,
  password_login: true,
}

const deskOf = (layout: unknown) => ({
  id: 9,
  name: '',
  layout,
  version: 3,
  updated_at: '2026-01-01T00:00:00Z',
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
])('opening a page the viewer may not on %s', (_, wide) => {
  test.each([
    ['/w/1/admin/members', /Only workspace admins can open this page/],
    ['/w/1/server/status', /Only server operators can open this page/],
    ['/w/1/settings/members', /Only workspace admins can open this page/],
  ])('%s keeps its explanation after the desk remounts the page', async (at, message) => {
    stubScreen(wide)
    window.history.replaceState(null, '', at)
    fakeFetch({
      'GET /api/workspaces/1/desks/main': {
        body: deskOf({ v: 1, focus: 'ga', root: { group: 'ga', active: 'ta', tabs: [{ id: 'ta', path: at }] } }),
      },
      'PUT /api/workspaces/1/desks/main/layout': (call: { body: unknown }) => {
        const sent = call.body as { version: number; layout: unknown }
        return { body: { ...deskOf(sent.layout), version: sent.version + 1 } }
      },
    })
    render(<Harness />)
    await waitFor(() => expect(window.location.pathname).toBe('/w/1/settings/profile'))
    await act(async () => {})
    expect((await screen.findAllByText(message)).length).toBeGreaterThan(0)
    expect(screen.getAllByRole('heading', { name: 'Profile' }).length).toBeGreaterThan(0)
  })
})
