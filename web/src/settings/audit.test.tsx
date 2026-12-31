// @vitest-environment jsdom

import { readFileSync } from 'node:fs'
import { resolve } from 'node:path'
import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { afterEach, expect, test, vi } from 'vitest'
import type { AuditEntry, AuditPage, Me, Workspace } from '../api'
import { setPreferences } from '../i18n'
import en from '../i18n/locales/en'
import { fakeFetch } from '../test/fakes'
import { ptBR } from '../test/locales'
import { AUDIT_ACTIONS, AUDIT_DETAILS, AUDIT_TARGETS } from './AuditTab'
import { SettingsPage } from './SettingsPage'

const me: Me = {
  user: { id: 1, email: 'owner@example.com', name: 'Owner' },
  workspaces: [],
  can_create_workspace: false,
  has_password: true,
  password_login: true,
  is_operator: false,
}
const admin: Workspace = { id: 1, name: 'Home', role: 'admin' }
const member: Workspace = { id: 1, name: 'Home', role: 'member' }

afterEach(async () => {
  cleanup()
  vi.unstubAllGlobals()
  await act(() => setPreferences({ user: null }))
})

const members = {
  members: [
    { id: 1, email: 'owner@example.com', name: 'Owner', role: 'admin', joined_at: '2026-01-01T00:00:00.000Z' },
    { id: 2, email: 'bea@example.com', name: 'Bea', role: 'member', joined_at: '2026-01-01T00:00:00.000Z' },
  ],
}

function entry(over: Partial<AuditEntry>): AuditEntry {
  return {
    id: 1,
    at: '2026-03-05T14:30:00.000Z',
    action: 'space_created',
    actor_id: 1,
    actor_deleted: false,
    actor_kind: 'user',
    target_deleted: false,
    actor: { name: 'Owner', email: 'owner@example.com' },
    target_type: 'space',
    target_id: 7,
    target_user: null,
    target_name: 'Team',
    details: {},
    client_addr: '203.0.113.9',
    ...over,
  }
}

const first: AuditPage = {
  next: 'cursor-1',
  events: [
    entry({ id: 3 }),
    entry({
      id: 2,
      action: 'member_removed',
      target_type: 'user',
      target_id: 9,
      target_name: null,
      details: { role: 'member' },
    }),
  ],
}

const log = () => within(screen.getByRole('table', { name: 'Audit log' }))

test('admins read the log: actions translated, names, dates in their format, and a former member by number', async () => {
  fakeFetch({
    'GET /api/workspaces/1/members': { body: members },
    'GET /api/workspaces/1/audit?limit=50': { body: first },
  })
  render(<SettingsPage me={me} workspace={admin} tab="audit" />)
  await screen.findByRole('table', { name: 'Audit log' })
  expect(log().getByText('Team space made')).toBeTruthy()
  expect(log().getByText('Member removed')).toBeTruthy()
  expect(screen.getAllByText('By Owner').length).toBe(2)
  expect(screen.getByText('Team space: Team')).toBeTruthy()
  expect(screen.getByText('Member number 9')).toBeTruthy()
  expect(screen.getByText('Role')).toBeTruthy()
  expect(log().getByText('Member')).toBeTruthy()
  expect(screen.getAllByText('From 203.0.113.9').length).toBe(2)
  const time = screen.getAllByRole('time')[0]
  expect(time.getAttribute('datetime')).toBe('2026-03-05T14:30:00.000Z')
  expect(time.textContent).toMatch(/2026/)
  expect(screen.getByRole('button', { name: 'Show older events' })).toBeTruthy()
})

test('details reuse only the resolved target and keep deleted users anonymous', async () => {
  fakeFetch({
    'GET /api/workspaces/1/members': { body: members },
    'GET /api/workspaces/1/audit?limit=50': {
      body: {
        next: '',
        events: [
          entry({
            id: 1,
            target_type: 'user',
            target_id: 2,
            target_name: null,
            target_user: { name: 'Bea', email: 'bea@example.com' },
            details: { role: 'member', user_id: 2, expires: false },
          }),
          entry({
            id: 2,
            target_type: 'user',
            target_id: 3,
            target_name: null,
            target_deleted: true,
            details: { user_id: 3 },
          }),
          entry({ id: 3, target_type: 'space', target_id: 7, details: { user_id: 2 } }),
          entry({
            id: 4,
            action: 'integration_connection_created',
            target_type: 'integration',
            target_id: 5,
            target_name: 'Stripe',
            details: { integration_id: 5 },
          }),
        ],
      },
    },
  })
  render(<SettingsPage me={me} workspace={admin} tab="audit" />)
  await screen.findByRole('table', { name: 'Audit log' })
  const rows = log().getAllByRole('row')
  expect(within(rows[1]).getByText('Bea')).toBeTruthy()
  expect(within(rows[1]).getByText('never')).toBeTruthy()
  expect(
    within(rows[1]).getAllByText('Member')[0].compareDocumentPosition(within(rows[1]).getByText('Role')) &
      Node.DOCUMENT_POSITION_FOLLOWING,
  ).toBeTruthy()
  const details = (row: HTMLElement) => {
    const list = row.querySelector('dl.settings-audit-details')
    if (!list) throw new Error('no details list')
    return within(list as HTMLElement)
  }
  expect(details(rows[2]).getByText('Deleted user')).toBeTruthy()
  expect(details(rows[3]).getByText('2')).toBeTruthy()
  expect(details(rows[4]).getByText('Stripe')).toBeTruthy()
  expect(details(rows[4]).getByText('Integration')).toBeTruthy()
})

test.each([
  ['en', 'The daily limit of a form', 'Audit log'],
  ['pt-BR', 'O limite diário de um formulário', 'Registro de auditoria'],
])(
  'a change to the daily limit of a form shows its field and number in words in %s, never the stored identifier',
  async (language, label, table) => {
    await act(() => setPreferences({ user: language }))
    fakeFetch({
      'GET /api/workspaces/1/members': { body: members },
      'GET /api/workspaces/1/audit?limit=50': {
        body: {
          next: '',
          events: [
            entry({
              action: 'workspace_updated',
              target_type: 'workspace',
              target_name: 'Home',
              details: { fields: ['public_form_daily_cap'], cap: 25 },
            }),
          ],
        },
      },
    })
    render(<SettingsPage me={me} workspace={admin} tab="audit" />)
    await screen.findByRole('table', { name: table })
    expect(within(screen.getByRole('table', { name: table })).getByText(label)).toBeTruthy()
    expect(within(screen.getByRole('table', { name: table })).getByText('25')).toBeTruthy()
    expect(screen.queryByText('public_form_daily_cap')).toBeNull()
  },
)

test('filters go to the server, and older events are asked for with the cursor', async () => {
  const calls = fakeFetch({
    'GET /api/workspaces/1/members': { body: members },
    'GET /api/workspaces/1/audit?limit=50': { body: first },
    'GET /api/workspaces/1/audit?limit=50&cursor=cursor-1': {
      body: {
        next: '',
        events: [entry({ id: 1, action: 'invite_created', target_type: 'invite', target_name: null })],
      },
    },
    'GET /api/workspaces/1/audit?limit=50&action=member_removed&actor=2&target_type=user': {
      body: { next: '', events: [] },
    },
  })
  render(<SettingsPage me={me} workspace={admin} tab="audit" />)
  fireEvent.click(await screen.findByRole('button', { name: 'Show older events' }))
  expect(await log().findByText('Invite created')).toBeTruthy()
  expect(log().getByText('Team space made')).toBeTruthy()
  expect(screen.queryByRole('button', { name: 'Show older events' })).toBeNull()

  await screen.findByRole('option', { name: 'Bea' })
  fireEvent.change(screen.getByLabelText('Action'), { target: { value: 'member_removed' } })
  fireEvent.change(screen.getByLabelText('Done by'), { target: { value: '2' } })
  fireEvent.change(screen.getByLabelText('About'), { target: { value: 'user' } })
  expect(await screen.findByText('No events match these filters.')).toBeTruthy()
  expect(calls.map((c) => c.path).at(-1)).toBe(
    '/api/workspaces/1/audit?limit=50&action=member_removed&actor=2&target_type=user',
  )
  fireEvent.click(screen.getByRole('button', { name: 'Clear filters' }))
  await screen.findByRole('table', { name: 'Audit log' })
  expect(log().getByText('Member removed')).toBeTruthy()
})

test('an older page that was still on its way when the log was refreshed is dropped', async () => {
  let release: (() => void) | undefined
  const held = new Promise<void>((resolve) => {
    release = resolve
  })
  fakeFetch({
    'GET /api/workspaces/1/members': { body: members },
    'GET /api/workspaces/1/audit?limit=50': { body: first },
    'GET /api/workspaces/1/audit?limit=50&cursor=cursor-1': async () => {
      await held
      return { body: { next: '', events: [entry({ id: 1, action: 'invite_created', target_type: 'invite' })] } }
    },
  })
  render(<SettingsPage me={me} workspace={admin} tab="audit" />)
  fireEvent.click(await screen.findByRole('button', { name: 'Show older events' }))
  fireEvent.click(screen.getByRole('button', { name: 'Refresh' }))
  await act(async () => {
    release?.()
    await held
  })
  await screen.findByRole('table', { name: 'Audit log' })
  expect(log().queryByText('Invite created')).toBeNull()
  expect(screen.getByRole('button', { name: 'Show older events' })).toBeTruthy()
})

test('a date range is sent as the whole days, from the start of the first to the end of the last', async () => {
  const calls = fakeFetch({
    'GET /api/workspaces/1/members': { body: members },
    'GET /api/workspaces/1/audit?limit=50': { body: { events: [], next: '' } },
  })
  render(<SettingsPage me={me} workspace={admin} tab="audit" />)
  expect(await screen.findByText('Nothing has been recorded yet.')).toBeTruthy()
  fireEvent.change(screen.getByLabelText('From'), { target: { value: '2026-03-01' } })
  fireEvent.change(screen.getByLabelText('Until'), { target: { value: '2026-03-02' } })
  await waitFor(() => expect(calls.at(-1)?.path).toContain('&to='))
  const last = new URL(calls.at(-1)?.path ?? '', 'http://localhost').searchParams
  expect(last.get('from')).toBe(new Date(2026, 2, 1).toISOString())
  expect(last.get('to')).toBe(new Date(2026, 2, 3).toISOString())
})

test('a day in the years 0 to 99 stays in that year, not in the 1900s', async () => {
  const calls = fakeFetch({
    'GET /api/workspaces/1/members': { body: members },
    'GET /api/workspaces/1/audit?limit=50': { body: { events: [], next: '' } },
  })
  render(<SettingsPage me={me} workspace={admin} tab="audit" />)
  expect(await screen.findByText('Nothing has been recorded yet.')).toBeTruthy()
  fireEvent.change(screen.getByLabelText('From'), { target: { value: '0050-03-01' } })
  await waitFor(() => expect(calls.at(-1)?.path).toContain('&from='))
  const last = new URL(calls.at(-1)?.path ?? '', 'http://localhost').searchParams
  const from = new Date(last.get('from') ?? '')
  expect([from.getFullYear(), from.getMonth(), from.getDate()]).toEqual([50, 2, 1])
})

test('a directory sync shows as the identity provider, not as a person', async () => {
  fakeFetch({
    'GET /api/workspaces/1/members': { body: members },
    'GET /api/workspaces/1/audit?limit=50': {
      body: {
        next: '',
        events: [
          entry({
            action: 'scim_user_removed',
            actor_id: null,
            actor: null,
            actor_kind: 'provisioning',
            target_type: 'user',
            target_id: 2,
            target_user: { name: 'Bea', email: 'bea@example.com' },
            target_name: null,
            details: { account_disabled: true, logins_ended: 1, manual_spaces_removed: 2 },
          }),
        ],
      },
    },
  })
  render(<SettingsPage me={me} workspace={admin} tab="audit" />)
  expect(await screen.findByText('Person removed from the workspace by the directory')).toBeTruthy()
  expect(await screen.findByText('By the identity provider’s provisioning')).toBeTruthy()
  expect(screen.queryByText('Not by a signed-in member')).toBeNull()
})

test("members don't see the audit log, and don't ask for it", async () => {
  const calls = fakeFetch({})
  render(<SettingsPage me={me} workspace={member} tab="audit" />)
  expect(screen.queryByRole('link', { name: 'Audit log' })).toBeNull()
  expect(screen.queryByRole('heading', { name: 'Audit log' })).toBeNull()
  expect(calls.filter((c) => c.path.includes('/audit'))).toEqual([])
})

test('the tab and the events are in the admin language', async () => {
  fakeFetch({
    'GET /api/workspaces/1/members': { body: members },
    'GET /api/workspaces/1/audit?limit=50': { body: first },
  })
  await act(() => setPreferences({ user: 'pt-BR' }))
  render(<SettingsPage me={me} workspace={admin} tab="audit" />)
  await screen.findByRole('table', { name: 'Registro de auditoria' })
  expect(
    within(screen.getByRole('table', { name: 'Registro de auditoria' })).getByText('Espaço de equipe criado'),
  ).toBeTruthy()
  expect(screen.getByText('Espaço de equipe: Team')).toBeTruthy()
  expect(
    within(screen.getByRole('navigation', { name: 'Admin do espaço de trabalho' })).getByText('Auditoria'),
  ).toBeTruthy()
  await act(() => setPreferences({ user: null }))
})

function goNames(file: string, pattern: RegExp): string[] {
  const src = readFileSync(resolve(__dirname, '../../../internal/audit', file), 'utf8')
  return [...src.matchAll(pattern)].map((m) => m[1])
}

test("every action, target type and detail of the server's log has a label in both languages", () => {
  const actions = goNames('actions.go', /^\t\w+\s+= "([a-z_]+)"$/gm)
  const targets = actions.splice(actions.indexOf('user'))
  expect(actions).toEqual(expect.arrayContaining([...AUDIT_ACTIONS]))
  expect([...AUDIT_TARGETS].sort()).toEqual([...targets].sort())

  const schema = readFileSync(resolve(__dirname, '../../../internal/audit/schema.go'), 'utf8')
  const details = new Set([...schema.matchAll(/"([a-z_]+)":\s/g)].map((m) => m[1]))
  for (const d of details) expect(AUDIT_DETAILS as readonly string[], `detail ${d}`).toContain(d)

  for (const [tag, catalog] of [
    ['en', en],
    ['pt-BR', ptBR],
  ] as const) {
    const audit = catalog.settings.audit as unknown as Record<string, Record<string, string>>
    for (const a of actions) expect(audit.actions[a], `${tag}: action ${a}`).toBeTruthy()
    for (const x of targets) expect(audit.targets[x], `${tag}: target ${x}`).toBeTruthy()
    for (const d of AUDIT_DETAILS) expect(audit.details[d], `${tag}: detail ${d}`).toBeTruthy()
  }
})

test('the action filter contains the actions written to a workspace log', () => {
  const personalOnly = [
    'login_succeeded',
    'login_failed',
    'logout',
    'session_revoked',
    'other_sessions_revoked',
    'agent_browser_login_ended',
    'password_changed',
    'password_change_failed',
    'password_reset_requested',
    'password_reset_used',
    'sso_login_succeeded',
    'sso_login_failed',
    'sso_identity_linked',
    'desktop_sign_in_approved',
    'desktop_sign_in_used',
    'cli_account_sign_in_started',
    'cli_account_connected',
    'cli_account_disconnected',
    'cli_account_location_changed',
    'cli_account_order_changed',
    'node_pairing_created',
    'node_paired',
    'node_removed',
    'node_model_on',
    'node_model_off',
    'node_terminal_changed',
    'node_terminal_opened',
    'node_terminal_ended',
    'browser_location_changed',
    'browser_route_changed',
    'local_terminal_opened',
    'local_terminal_ended',
    'two_factor_enabled',
    'two_factor_disabled',
    'two_factor_recovery_codes_replaced',
  ]
  const actions = goNames('actions.go', /^\t\w+\s+= "([a-z_]+)"$/gm)
  actions.splice(actions.indexOf('user'))
  expect([...AUDIT_ACTIONS].sort()).toEqual(actions.filter((a) => !personalOnly.includes(a)).sort())
  expect(AUDIT_ACTIONS).toEqual(expect.arrayContaining(['password_reset_created', 'server_update_requested']))
})

test("every kind of a data source in the server's log has a label in both languages", () => {
  const schema = readFileSync(resolve(__dirname, '../../../internal/audit/schema.go'), 'utf8')
  const kinds = [...(schema.match(/dataSourceKinds\s*=\s*oneOf\(([^)]*)\)/)?.[1] ?? '').matchAll(/"([a-z_]+)"/g)].map(
    (m) => m[1],
  )
  expect(kinds.length).toBeGreaterThan(0)
  for (const [tag, catalog] of [
    ['en', en],
    ['pt-BR', ptBR],
  ] as const) {
    const values = catalog.settings.audit.values as Record<string, string>
    for (const k of kinds) expect(values[k], `${tag}: value ${k}`).toBeTruthy()
  }
})

test('a data source approval shows the kind in the admin language, never the stored code', async () => {
  fakeFetch({
    'GET /api/workspaces/1/members': { body: members },
    'GET /api/workspaces/1/audit?limit=50': {
      body: {
        next: '',
        events: [
          entry({
            id: 7,
            action: 'app_data_source_approved',
            target_type: 'app_data_source_approval',
            target_id: 3,
            target_name: null,
            target_user: null,
            details: { kind: 'storage_usage', app_id: 4 },
          }),
        ],
      },
    },
  })
  await act(() => setPreferences({ user: 'pt-BR' }))
  render(<SettingsPage me={me} workspace={admin} tab="audit" />)
  await screen.findByRole('table', { name: 'Registro de auditoria' })
  expect(screen.getByText('Uso do armazenamento')).toBeTruthy()
  expect(screen.queryByText('storage_usage')).toBeNull()
  await act(() => setPreferences({ user: null }))
})

test('an event of a deleted account says so, and its target is not a stray number', async () => {
  fakeFetch({
    'GET /api/workspaces/1/members': { body: members },
    'GET /api/workspaces/1/audit?limit=50': {
      body: {
        next: '',
        events: [
          entry({ id: 5, action: 'space_created', actor: null, actor_id: null, actor_deleted: true }),
          entry({
            id: 4,
            action: 'account_purged',
            actor: null,
            actor_id: null,
            target_type: 'user',
            target_id: 9,
            target_name: null,
            target_user: null,
            target_deleted: true,
            details: { private_spaces: 1, conversations: 3 },
          }),
        ],
      },
    },
  })
  render(<SettingsPage me={me} workspace={admin} tab="audit" />)
  await screen.findByRole('table', { name: 'Audit log' })
  expect(screen.getByText('By Deleted user')).toBeTruthy()
  expect(log().getByText('Account purged')).toBeTruthy()
  expect(screen.getByText('Member: Deleted user')).toBeTruthy()
  expect(screen.queryByText(/number 9/)).toBeNull()
  expect(screen.getByText('Personal spaces deleted')).toBeTruthy()
})

test('an operator who was never a member of the workspace is labeled a server operator in both languages', async () => {
  const body: AuditPage = {
    next: '',
    events: [
      entry({
        id: 1,
        action: 'organization_workspace_added',
        actor_id: 77,
        actor: null,
        target_type: 'organization',
        target_id: 1,
        target_name: 'Acme',
      }),
      entry({ id: 2, action: 'space_created', actor_id: 78, actor: null }),
    ],
  }
  fakeFetch({
    'GET /api/workspaces/1/members': { body: members },
    'GET /api/workspaces/1/audit?limit=50': { body },
  })
  render(<SettingsPage me={me} workspace={admin} tab="audit" />)
  await screen.findByRole('table', { name: 'Audit log' })
  expect(screen.getByText('By a server operator (number 77)')).toBeTruthy()
  expect(screen.getByText('By a former member (number 78)')).toBeTruthy()
  expect(ptBR.settings.audit.byOperator).toBe('Por um operador do servidor (número {id})')
  expect(en.settings.audit.byOperator).toBe('By a server operator (number {id})')
})
