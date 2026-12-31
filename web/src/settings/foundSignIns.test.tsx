// @vitest-environment jsdom

import { readFileSync } from 'node:fs'
import { resolve } from 'node:path'
import { cleanup, render, screen, within } from '@testing-library/react'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'
import type { FoundAction, FoundSignIn, Me, Workspace } from '../api'
import { SECTIONS } from '../router'
import { fakeFetch } from '../test/fakes'
import { TABS } from './areas'
import { ENDED_WITH_IT, undoPlace } from './foundSignIns'
import { SettingsPage } from './SettingsPage'

const home: Workspace = { id: 1, name: 'Home', role: 'admin' }
const studio: Workspace = { id: 2, name: 'Studio', role: 'member' }
const me: Me = {
  user: { id: 1, email: 'owner@example.com', name: 'Owner' },
  workspaces: [home, studio],
  can_create_workspace: false,
  has_password: true,
  password_login: true,
  is_operator: false,
}

const action = (over: Partial<FoundAction>): FoundAction => ({
  at: '2026-12-30T10:00:00.000Z',
  action: 'invite_created',
  workspace_id: 1,
  workspace_left: false,
  name: null,
  conversation: null,
  ...over,
})
const found = (over: Partial<FoundSignIn>): FoundSignIn => ({
  id: 5,
  browser: 'Chrome',
  os: 'Linux',
  started_at: '2026-12-30T09:00:00.000Z',
  ended_at: '2026-12-30T11:00:00.000Z',
  desktop_logins_ended: 1,
  access_ended: 2,
  actions: [],
  more: false,
  ...over,
})

function show(signIns: FoundSignIn[]) {
  fakeFetch({
    'GET /api/me/sessions': { body: { sessions: [] } },
    'GET /api/me/found-sign-ins': { body: { sign_ins: signIns } },
  })
  render(<SettingsPage me={me} workspace={studio} tab="sessions" />)
}

beforeEach(() => {
  window.history.replaceState(null, '', '/')
  localStorage.clear()
})
afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
})

test('a found sign-in lists what it did, each with where to undo it', async () => {
  show([
    found({
      actions: [
        action({}),
        action({ action: 'invite_created', workspace_id: 2 }),
        action({ action: 'password_changed', workspace_id: null }),
        action({ action: 'conversation_shared', workspace_id: 2, conversation: 9, name: 'Plan' }),
        action({ action: 'access_token_created' }),
        action({ action: 'space_created', workspace_id: null, workspace_left: true }),
        action({ action: 'data_export_started' }),
        action({ action: 'something_new' }),
      ],
    }),
  ])
  const list = await screen.findByRole('list', { name: /^What the sign-in ended/ })
  const rows = within(list).getAllByRole('listitem')
  const link = (i: number) => within(rows[i]).queryByRole('link')?.getAttribute('href') ?? null
  expect(link(0)).toBe('/w/1/admin/members')
  expect(link(1)).toBeNull()
  expect(rows[1].textContent).toContain('Ask an admin')
  expect(link(2)).toBe('/w/2/settings/password')
  expect(link(3)).toBe('/w/2/conversations/9')
  expect(rows[3].textContent).toContain('Plan')
  expect(rows[4].textContent).toContain('Ended with the sign-in')
  expect(rows[5].textContent).toContain('no longer in')
  expect(rows[6].textContent).toContain('Cannot be undone')
  expect(rows[7].textContent).toContain('something_new')
  expect(screen.getByText(/What this cannot show/)).toBeTruthy()
  expect(screen.getByText(/access tokens and connected assistants: 2/)).toBeTruthy()
})

test('a report with no action does not claim nothing was done, and a person with no report sees none', async () => {
  show([found({ more: true })])
  expect(await screen.findByText(/That does not mean nothing was done/)).toBeTruthy()
  expect(screen.getByText(/more actions than are shown/)).toBeTruthy()
  cleanup()
  show([])
  await screen.findByText('No other sessions.')
  expect(screen.queryByText(/What this cannot show/)).toBeNull()
})

const NOT_UNDONE = [
  'setup_completed',
  'login_failed',
  'logout',
  'session_revoked',
  'other_sessions_revoked',
  'agent_browser_login_ended',
  'sso_login_failed',
  'sso_identity_linked',
  'workspace_created',
  'account_purged',
  'audit_exported',
  'document_versions_removed',
  'record_field_erased',
  'all_data_export_started',
  'data_export_started',
  'workspace_export_started',
  'server_update_requested',
  'server_restart_requested',
  'gallery_reviewed',
  'gallery_skill_submitted',
  'local_terminal_opened',
  'local_terminal_ended',
  'adoption_report_viewed',
  'adoption_report_exported',
  'workspace_purged',
  'agent_activity_viewed',
  'offboarding_report_viewed',
  'agent_tool_approval_answered',
  'removals_replayed',
  'restore_without_removals_log',
  'admin_granted_by_host',
]

test('every action of the audit log has a place to undo it, ended with the sign-in, or is known to have none', () => {
  const src = readFileSync(resolve(__dirname, '../../../internal/audit/actions.go'), 'utf8')
  const names = [...src.matchAll(/^\t\w+\s+= "([a-z_]+)"$/gm)].map((m) => m[1])
  const actions = names.slice(0, names.indexOf('user'))
  const missing = actions.filter(
    (a) => !undoPlace(a, true) && !undoPlace(a, false) && !ENDED_WITH_IT.includes(a) && !NOT_UNDONE.includes(a),
  )
  expect(missing).toEqual([])
  expect(NOT_UNDONE.filter((a) => undoPlace(a, true) || undoPlace(a, false))).toEqual([])
  for (const a of actions) {
    for (const place of [undoPlace(a, true), undoPlace(a, false)]) {
      if (!place) continue
      expect(SECTIONS).toContain(place.section)
      if (place.item && place.item !== 'routines')
        expect(
          TABS.some((x) => x.area === place.section && x.tab === place.item),
          `${a}: ${place.section}/${place.item}`,
        ).toBe(true)
    }
  }
})
