// @vitest-environment jsdom
import { cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'
import type { OffboardingReport } from '../api'
import { setPreferences } from '../i18n'
import { fakeFetch } from '../test/fakes'
import { MembersTab } from './MembersTab'

const empty: OffboardingReport = {
  member: { id: 2, name: 'Bea', role: 'member', disabled: false },
  routines: [],
  app_schedules: [],
  access_tokens: { count: 0, assistants: 0 },
  cli_accounts: [],
  provider_accounts: 0,
  connections: [],
  conversations: { shared_by_them: 0, readers: 0, shared_with_them: 0 },
  computers: { granted: 0, paired: 0 },
  skills: 0,
  agent_profiles: 0,
  reminders: 0,
  memory_notes: 0,
}

const full: OffboardingReport = {
  ...empty,
  routines: [
    { id: 1, title: 'Weekly digest', paused: false },
    { id: 2, title: 'Inbox sweep', paused: true },
  ],
  app_schedules: [
    { space_id: 3, space_name: 'Team', app_id: 4, app_name: 'Stand-up', schedule: 'daily', paused: false },
    { space_id: 5, space_name: null, app_id: null, app_name: null, schedule: null, paused: false },
  ],
  access_tokens: { count: 1200, assistants: 1 },
  connections: [{ integration_id: 6, name: 'Company Drive', provider: 'google_drive' }],
  conversations: { shared_by_them: 2, readers: 3, shared_with_them: 0 },
  cli_accounts: [
    { cli: 'claude', count: 2 },
    { cli: 'codex', count: 1 },
  ],
  computers: { granted: 1, paired: 3 },
}

beforeEach(async () => {
  await setPreferences({ user: null, workspace: null })
})
afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
})

async function ask(label: string, report: OffboardingReport) {
  const calls = fakeFetch({
    'GET /api/workspaces/1/members': {
      body: {
        members: [
          { id: 1, name: 'Alex', email: 'alex@example.com', role: 'admin' },
          { id: 2, name: 'Bea', email: 'bea@example.com', role: 'member' },
        ],
      },
    },
    'GET /api/workspaces/1/invites': { body: { invites: [] } },
    'GET /api/login/methods': { body: { password: true } },
    'GET /api/workspaces/1/mail': { body: {} },
    'POST /api/workspaces/1/members/2/offboarding/view': { body: report },
    'POST /api/workspaces/1/members/2/disable': { body: {} },
    'DELETE /api/workspaces/1/members/2': { body: {} },
  })
  render(<MembersTab workspace={1} me={1} />)
  await screen.findByLabelText('Role of Bea')
  fireEvent.click(screen.getByRole('button', { name: /more.*Bea/i }))
  fireEvent.click(screen.getByRole('menuitem', { name: label }))
  return { calls, dialog: await screen.findByRole('alertdialog') }
}

test('removing a member first shows what of theirs stops, by name and count', async () => {
  const { calls, dialog } = await ask('Remove from workspace', full)
  const report = await within(dialog).findByRole('region', { name: 'What stops when they are removed' })
  expect(within(report).getByText('2 routines')).toBeTruthy()
  expect(within(report).getByText('Deleted with their runs. Nobody takes them over.')).toBeTruthy()
  expect(within(report).getByText('Weekly digest and Inbox sweep (paused)')).toBeTruthy()
  expect(
    within(report).getByText('Stand-up: daily, in Team and An app you can’t open, in their personal space'),
  ).toBeTruthy()
  expect(within(report).getByText('1,200 access tokens')).toBeTruthy()
  expect(within(report).getByText('Deleted, assistants’ tokens too (1).')).toBeTruthy()
  expect(within(report).getByText('Company Drive')).toBeTruthy()
  expect(within(report).getByText('The people they shared them with (3) can no longer open them.')).toBeTruthy()
  expect(within(report).queryByText(/shared with them/)).toBeNull()
  expect(within(report).getByText('1 paired computer')).toBeTruthy()
  expect(within(report).getByText('Claude Code: 2 and Codex: 1')).toBeTruthy()
  expect(calls.filter((c) => c.method === 'DELETE')).toHaveLength(0)
  fireEvent.click(within(dialog).getByRole('button', { name: 'Remove member' }))
  await waitFor(() => expect(calls.filter((c) => c.method === 'DELETE')).toHaveLength(1))
})

test('disabling a member says what waits instead of what is deleted', async () => {
  const { dialog } = await ask('Disable account', full)
  const report = await within(dialog).findByRole('region', { name: 'What changes while the account is off' })
  expect(within(report).getByText('Wait. One that was due runs once when the account is enabled again.')).toBeTruthy()
  expect(within(report).getByText('Refused in every workspace, and kept.')).toBeTruthy()
  expect(within(report).getByText('3 paired computers')).toBeTruthy()
  expect(within(report).queryByText(/Deleted/)).toBeNull()
})

test('a member with nothing that runs or is shared gets a plain sentence', async () => {
  const { dialog } = await ask('Disable account', empty)
  expect(
    await within(dialog).findByText('Nothing of theirs in this workspace runs on its own or is shared with others.'),
  ).toBeTruthy()
})
