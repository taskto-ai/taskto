// @vitest-environment jsdom

import { readFileSync } from 'node:fs'
import { resolve } from 'node:path'
import { cleanup, fireEvent, render, screen, within } from '@testing-library/react'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'
import type { FoundAction, FoundGroup, FoundSignIn, Me, Workspace } from '../api'
import { setPreferences } from '../i18n'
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

let lastID = 1000
const action = (over: Partial<FoundAction>): FoundAction => ({
  id: lastID--,
  at: '2026-12-30T10:00:00.000Z',
  action: 'invite_created',
  workspace_id: 1,
  workspace_left: false,
  personal: false,
  name: null,
  conversation: null,
  allow_all: null,
  ...over,
})
const group = (a: FoundAction): FoundGroup => ({ action: a.action, count: 1, actions: [a] })
const found = (over: Partial<FoundSignIn>): FoundSignIn => ({
  id: 5,
  browser: 'Chrome',
  os: 'Linux',
  started_at: '2026-12-30T09:00:00.000Z',
  ended_at: '2026-12-30T11:00:00.000Z',
  desktop_logins_ended: 1,
  access_ended: 2,
  groups: [],
  ...over,
})

function show(signIns: FoundSignIn[], more = false, routes: Parameters<typeof fakeFetch>[0] = {}) {
  fakeFetch({
    ...routes,
    'GET /api/me/sessions': { body: { sessions: [] } },
    'GET /api/me/found-sign-ins': { body: { sign_ins: signIns, more } },
  })
  render(<SettingsPage me={me} workspace={studio} tab="sessions" />)
}

beforeEach(() => {
  window.history.replaceState(null, '', '/')
  localStorage.clear()
})
afterEach(async () => {
  cleanup()
  await setPreferences({ user: null })
  vi.unstubAllGlobals()
})

test('a found sign-in lists what it did, each with where to undo it', async () => {
  show([
    found({
      groups: [
        { action: 'invite_created', count: 2, actions: [action({}), action({ workspace_id: 2 })] },
        group(action({ action: 'password_changed', workspace_id: null })),
        group(action({ action: 'conversation_shared', workspace_id: 2, conversation: 9, name: 'Plan' })),
        group(action({ action: 'access_token_created' })),
        group(action({ action: 'space_created', workspace_id: null, workspace_left: true })),
        group(action({ action: 'data_export_started' })),
        group(action({ action: 'something_new' })),
        group(action({ action: 'skill_created', workspace_id: 2, personal: true, name: 'Notes' })),
        group(action({ action: 'agent_profile_updated', workspace_id: 2, personal: true })),
        group(action({ action: 'memory_note_changed', workspace_id: 2 })),
        group(action({ action: 'chat_defaults_changed', workspace_id: 2 })),
        group(action({ action: 'folder_skill_allowed', workspace_id: 2 })),
        group(action({ action: 'cli_account_order_changed', workspace_id: null })),
        group(action({ action: 'skill_removed', workspace_id: 1 })),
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
  expect(within(rows[3]).getByRole('link').textContent).toBe('Open the chat')
  expect(rows[4].textContent).toContain('Ended with the sign-in')
  expect(rows[5].textContent).toContain('no longer in')
  expect(rows[6].textContent).toContain('Cannot be undone')
  expect(rows[7].textContent).toContain('something_new')
  expect(link(8)).toBe('/w/2/settings/skills')
  expect(link(9)).toBe('/w/2/settings/agent-profiles')
  expect(link(10)).toBe('/w/2/settings/memory')
  expect(link(11)).toBe('/w/2/settings/chat-defaults')
  expect(link(12)).toBe('/w/2/settings/skills')
  expect(link(13)).toBe('/w/2/settings/cli-accounts')
  expect(link(14)).toBe('/w/1/admin/skills')
  expect(screen.getByText(/What this cannot show/)).toBeTruthy()
  expect(screen.getByText(/access tokens and connected assistants: 2/)).toBeTruthy()
})

test.each([
  ['en', 'Open the chat', '“Allow everything” turned on', '“Allow everything” turned off', 'can’t be opened now'],
  ['pt-BR', 'Abrir a conversa', '“Permitir tudo” ativado', '“Permitir tudo” desativado', 'não pode ser aberta agora'],
] as const)(
  'a changed chat permission says on or off and opens that chat (%s)',
  async (language, open, on, off, gone) => {
    await setPreferences({ user: language })
    const changed = { action: 'conversation_permissions_changed', workspace_id: 2 }
    const actions = [
      action({ ...changed, conversation: 9, name: 'Plan', allow_all: true }),
      action({ ...changed, conversation: 10, name: '', allow_all: false }),
      action({ ...changed, allow_all: true }),
    ]
    show([found({ groups: [{ action: changed.action, count: 3, actions }] })])
    const links = await screen.findAllByRole('link', { name: open })
    expect(links.map((a) => a.getAttribute('href'))).toEqual(['/w/2/conversations/9', '/w/2/conversations/10'])
    const rows = screen.getAllByRole('listitem').filter((row) => /“.+”/.test(row.textContent ?? ''))
    expect(rows).toHaveLength(3)
    for (const [i, state] of [on, off, on].entries()) expect(rows[i].textContent).toContain(state)
    expect(rows[0].textContent).toContain('Plan')
    expect(rows[2].textContent).toContain(gone)
    expect(within(rows[2]).queryByRole('link')).toBeNull()
  },
)

test('a chat moved to Trash leads to the conversations, where Trash is', async () => {
  const actions = ['conversation_trashed', 'conversation_shared'].map((a) =>
    group(action({ action: a, workspace_id: 2 })),
  )
  show([found({ groups: actions })])
  const links = await screen.findAllByRole('link', { name: 'Open Conversations' })
  expect(links.map((a) => a.getAttribute('href'))).toEqual(['/w/2/conversations', '/w/2/conversations'])
  expect(screen.queryByRole('link', { name: 'Open the chat' })).toBeNull()
})

test('a report with no action does not claim nothing was done, and a person with no report sees none', async () => {
  show([found({})])
  expect(await screen.findByText(/That does not mean nothing was done/)).toBeTruthy()
  cleanup()
  show([])
  await screen.findByText('No other sessions.')
  expect(screen.queryByText(/What this cannot show/)).toBeNull()
})

test('the rest of a kind and older reports are read on demand, and a failure leaves what is shown', async () => {
  const newest = action({ id: 90, action: 'access_token_scope_changed', name: 'held' })
  const older = '/api/me/found-sign-ins/5/actions?action=access_token_scope_changed&before='
  show([found({ groups: [{ action: newest.action, count: 3, actions: [newest] }, group(action({ id: 7 }))] })], true, {
    [`GET ${older}90`]: { body: { actions: [{ ...newest, id: 80, name: 'second' }], more: true } },
    [`GET ${older}80`]: { status: 500, body: { error: 'x', code: 'internal' } },
    'GET /api/me/found-sign-ins?before=5': {
      body: { sign_ins: [found({ id: 4, ended_at: '2026-12-01T11:00:00.000Z' })], more: false },
    },
  })
  expect(await screen.findByText(/1 of 3 shown/)).toBeTruthy()
  expect(screen.getByText('Invite created')).toBeTruthy()
  fireEvent.click(screen.getByRole('button', { name: /^Show more/ }))
  expect(await screen.findByText(/2 of 3 shown/)).toBeTruthy()
  expect(screen.getByText(/second/)).toBeTruthy()
  fireEvent.click(screen.getByRole('button', { name: /^Show more/ }))
  await vi.waitFor(() => expect(screen.getByRole('button', { name: /^Show more/ })).toHaveProperty('disabled', false))
  expect(screen.getByText(/2 of 3 shown/)).toBeTruthy()
  expect(screen.getAllByRole('heading', { name: /^Sign-in found/ })).toHaveLength(1)
  fireEvent.click(screen.getByRole('button', { name: 'Show older reports' }))
  await vi.waitFor(() => expect(screen.getAllByRole('heading', { name: /^Sign-in found/ })).toHaveLength(2))
  expect(screen.queryByRole('button', { name: 'Show older reports' })).toBeNull()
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
  'cli_worker_turns_gone',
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
  'routines_paused_by_restore',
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
