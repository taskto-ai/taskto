// @vitest-environment jsdom

import { cleanup, fireEvent, render, screen } from '@testing-library/react'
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

test('the sessions page has no footnote, shows last use in the row and leaves the password rule to Security', async () => {
  fakeFetch({
    'GET /api/me/sessions': {
      body: {
        sessions: [
          {
            id: 's1',
            browser: 'Firefox',
            os: 'macOS',
            created_at: '2026-11-20T10:00:00.000Z',
            last_seen_at: '2026-11-24T09:30:00.000Z',
            expires_at: '2026-12-20T10:00:00.000Z',
            current: true,
          },
        ],
      },
    },
  })
  page('sessions')
  expect(await screen.findByText(/last used/)).toBeTruthy()
  expect(screen.queryByText(/once a minute/)).toBeNull()
  expect(screen.queryByText(/Location and address are not available/)).toBeNull()
  expect(screen.queryByText(/Changing your password signs out/)).toBeNull()
  cleanup()
  page('password')
  expect(await screen.findByText(/Changing your password signs you out everywhere else/)).toBeTruthy()
})

test('the data page says what is not included in a closed disclosure and the rate note only after a failed download', async () => {
  fakeFetch({
    'POST /api/workspaces/1/export': { status: 429, body: { error: 'x', code: 'export_rate_limited' } },
  })
  page('data')
  const never = await screen.findByText(/Content that stays in a shared space is never in it/)
  const disclosure = never.closest('details')
  expect(disclosure?.querySelector('summary')?.textContent).toBe('What is not included')
  expect(disclosure?.hasAttribute('open')).toBe(false)
  expect(disclosure?.textContent).toMatch(/teammates' too/)
  expect(screen.queryByText(/If the download fails, wait a little/)).toBeNull()
  expect(screen.queryByText(/made as it is sent/)).toBeNull()
  fireEvent.click(screen.getByRole('button', { name: 'Download my data' }))
  await screen.findByRole('alert')
  expect(screen.getAllByText(/If the download fails, wait a little/)).toHaveLength(1)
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
