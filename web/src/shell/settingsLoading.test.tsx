// @vitest-environment jsdom

import { act, cleanup, render, screen, waitFor } from '@testing-library/react'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'
import type { Me } from '../api'
import { navigate } from '../router'
import { fakeFetch } from '../test/fakes'
import { Shell } from './Shell'

const gate = vi.hoisted(() => {
  const state = { loaded: 0, release: () => {}, wait: Promise.resolve() }
  state.wait = new Promise<void>((resolve) => {
    state.release = resolve
  })
  return state
})

vi.mock('../settings/SettingsPage', async () => {
  gate.loaded++
  await gate.wait
  return {
    SettingsPage: ({ area, tab }: { area: string; tab?: string }) => <p>{`settings page: ${area}/${tab ?? ''}`}</p>,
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

const pages = {
  'GET /api/workspaces/1/conversations': { body: { conversations: [] } },
  'GET /api/workspaces/1/backup': { body: { health: 'none' } },
  'GET /api/workspaces/1/updates': { body: { configured: false, running_version: 'dev', status: null } },
}

beforeEach(() => {
  window.history.replaceState(null, '', '/')
  localStorage.clear()
  fakeFetch(pages)
})
afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
})

test('the settings page is not loaded for a visit that never opens it, and is fetched on the first visit', async () => {
  window.history.replaceState(null, '', '/w/1/boards')
  render(<Shell me={me} onLogout={() => undefined} />)
  await screen.findByRole('heading', { level: 1 })
  act(() => navigate('/w/1/home'))
  await screen.findByRole('navigation', { name: 'Sections' })
  expect(gate.loaded).toBe(0)

  act(() => navigate('/w/1/settings/profile'))
  await waitFor(() => expect(gate.loaded).toBe(1))
})

test('while the settings page is on its way the page says it is loading, in the main area, and the shell stays usable', async () => {
  window.history.replaceState(null, '', '/w/1/admin/members')
  render(<Shell me={me} onLogout={() => undefined} />)
  const main = await screen.findByRole('main')
  await waitFor(() => expect(main.querySelector('[aria-busy="true"]')).not.toBeNull())
  expect(main.textContent).toContain('Loading')
  expect(screen.queryByText(/settings page:/)).toBeNull()
  expect(screen.getByRole('navigation', { name: 'Sections' })).toBeTruthy()

  gate.release()
  expect(await screen.findByText('settings page: admin/members')).toBeTruthy()
  expect(main.querySelector('[aria-busy="true"]')).toBeNull()
  expect(window.location.pathname).toBe('/w/1/admin/members')
})
