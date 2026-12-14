// @vitest-environment jsdom

import { cleanup, render, screen } from '@testing-library/react'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'
import type { Me, Workspace } from '../api'
import { fakeFetch } from '../test/fakes'
import { SettingsPage } from './SettingsPage'

const me: Me = {
  user: { id: 1, email: 'owner@example.com', name: 'Owner' },
  workspaces: [{ id: 1, name: 'Home', role: 'admin' }],
  can_create_workspace: false,
  has_password: true,
  password_login: true,
  is_operator: false,
}
const admin: Workspace = { id: 1, name: 'Home', role: 'admin' }

beforeEach(() => {
  window.history.replaceState(null, '', '/')
})
afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
})

const page = (tab: string, area: 'settings' | 'admin' = 'settings') =>
  render(<SettingsPage me={me} workspace={admin} area={area} tab={tab} />)

test('the name field says who sees the name and what past edits keep', async () => {
  fakeFetch({})
  page('profile')
  const hint = await screen.findByText(/Other people see this name on cards, comments, conversations/)
  expect(hint.textContent).toMatch(/Past edits in a space’s history keep the name they were made with/)
  const heading = screen.getByRole('heading', { name: 'Your name' })
  expect(heading.closest('header')?.querySelector('.settings-section-help')).toBeNull()
})

test('the password page says what a change does beside the form, and keeps recovery in a closed disclosure', async () => {
  fakeFetch({})
  page('password')
  const consequence = await screen.findByText(/Changing your password signs you out everywhere else/)
  expect(consequence.closest('form')).not.toBeNull()
  const recovery = screen.getByText(/recovery requires access to the server host/)
  expect(recovery.closest('details')?.hasAttribute('open')).toBe(false)
})

test('the sessions page keeps its ordering and privacy notes under the list', async () => {
  fakeFetch({ 'GET /api/me/sessions': { body: { sessions: [] } } })
  page('sessions')
  const note = await screen.findByText(/listed first, then the others by when they were last used/)
  expect(note.textContent).toMatch(/recorded about once a minute/)
  expect(note.textContent).toMatch(/Location and address are not available here/)
})

test('the workspace export says what the zip holds beside the download', async () => {
  fakeFetch({})
  page('export', 'admin')
  const contents = await screen.findByText(/boards with their cards and comments, and apps with their records/)
  expect(contents.textContent).toMatch(/members with their names, emails and roles/)
  expect(screen.getByRole('button', { name: /Download the workspace/ })).toBeTruthy()
})

test('the workspace search page says what search by meaning sends and to whom', async () => {
  fakeFetch({})
  page('search', 'admin')
  const sends = await screen.findByText(/sends Markdown documents and searches to the selected service/)
  expect(sends.textContent).toMatch(/only for spaces that agree/)
})
