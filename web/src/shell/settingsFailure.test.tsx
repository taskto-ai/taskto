// @vitest-environment jsdom

import { act, cleanup, render, screen, waitFor } from '@testing-library/react'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'
import type { Me } from '../api'
import { navigate } from '../router'
import { fakeFetch } from '../test/fakes'
import { Shell } from './Shell'

vi.mock('../settings/SettingsPage', () => {
  throw new Error('Failed to fetch dynamically imported module')
})

const me: Me = {
  user: { id: 1, email: 'owner@example.com', name: 'Owner' },
  workspaces: [{ id: 1, name: 'Home', role: 'admin' }],
  can_create_workspace: false,
  has_password: true,
  password_login: true,
  is_operator: false,
}

const pages = {
  'GET /api/workspaces/1/conversations': { body: { conversations: [] } },
  'GET /api/workspaces/1/backup': { body: { health: 'none' } },
  'GET /api/workspaces/1/updates': { body: { configured: false, running_version: 'dev', status: null } },
}

beforeEach(() => {
  window.history.replaceState(null, '', '/')
  localStorage.clear()
  fakeFetch(pages)
  vi.spyOn(console, 'error').mockImplementation(() => {})
})
afterEach(() => {
  cleanup()
  vi.restoreAllMocks()
  vi.unstubAllGlobals()
})

test.each(['/w/1/settings/profile', '/w/1/admin/members', '/w/1/server/status'])(
  'when the settings chunk does not arrive, %s says the page failed with a Reload button and leaves the shell and other pages working',
  async (path) => {
    window.history.replaceState(null, '', path)
    render(<Shell me={me} onLogout={() => undefined} />)
    const main = await screen.findByRole('main')
    expect(await screen.findByText(/This page couldn.t be shown/)).toBeTruthy()
    expect(screen.getByRole('button', { name: 'Reload' })).toBeTruthy()
    expect(main.querySelector('[aria-busy="true"]')).toBeNull()
    expect(screen.getByRole('navigation', { name: 'Sections' })).toBeTruthy()

    act(() => navigate('/w/1/boards'))
    await waitFor(() => expect(window.location.pathname).toBe('/w/1/boards'))
    await waitFor(() => expect(screen.queryByText(/This page couldn.t be shown/)).toBeNull())
  },
)
