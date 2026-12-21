// @vitest-environment jsdom

import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'
import type { AgentActivity, Me, Workspace } from '../api'
import { setPreferences } from '../i18n'
import { fakeFetch } from '../test/fakes'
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

const none = { active: 0, paused: 0, paused_by_calls: 0, paused_by_failures: 0, paused_by_admin: 0 }

function day(over: Partial<AgentActivity['members'][number]['days'][number]> = {}) {
  return {
    day: '2026-12-17',
    turns: 0,
    input_tokens: null,
    output_tokens: null,
    cache_read_tokens: null,
    cache_write_tokens: null,
    engines: [],
    tools: [],
    denials: [],
    approvals: [],
    cloud_files: [],
    ...over,
  }
}

const report: AgentActivity = {
  from: '2026-11-19',
  to: '2026-12-18',
  denials_recorded: true,
  members: [
    {
      id: 1,
      name: 'Ana',
      routines: { ...none, active: 2, paused: 1 },
      pending_approvals: 2,
      days: [
        day({
          turns: 4,
          input_tokens: 12000,
          output_tokens: 3400,
          tools: [{ tool: 'read_doc', calls: 7 }],
          denials: [{ rule: 'tool_class_denied', count: 2 }],
          approvals: [{ class: 'write', asked: 3, allowed: 2, denied: 1, expired: 0, unavailable: 4, busy: 6 }],
          cloud_files: [{ source: 'google_drive', listed: 2, searched: 3, read: 4, sent: 1 }],
        }),
        day({
          day: '2026-12-18',
          turns: 1,
          input_tokens: 500,
          output_tokens: null,
          tools: [{ tool: 'read_doc', calls: 1 }],
          denials: [{ rule: 'model_not_allowed', count: 1 }],
          approvals: [{ class: 'write', asked: 1, allowed: 0, denied: 0, expired: 1, unavailable: 0, busy: 1 }],
          cloud_files: [
            { source: 'google_drive', listed: 0, searched: 1, read: 1, sent: 0 },
            { source: 'microsoft_files', listed: 1, searched: 0, read: 2, sent: 0 },
          ],
        }),
      ],
    },
    {
      id: 2,
      name: 'Bruno',
      routines: none,
      pending_approvals: 0,
      days: [day({ turns: 2, tools: [{ tool: 'write_doc', calls: 3 }] })],
    },
    { id: 3, name: 'Quiet', routines: none, pending_approvals: 0, days: [] },
  ],
  workspace: { days: [] },
}

beforeEach(() => {
  window.history.replaceState(null, '', '/')
  localStorage.clear()
})
afterEach(async () => {
  cleanup()
  vi.unstubAllGlobals()
  await act(() => setPreferences({ user: null }))
})

const open = () => render(<SettingsPage me={me} workspace={admin} tab="agent-activity" />)
const route = (body: AgentActivity = report) => ({ 'POST /api/workspaces/1/agent-activity/view': { body } })

test('an admin sees each member by name with their counts, and refusals by rule', async () => {
  const calls = fakeFetch(route())
  open()
  expect(await screen.findByRole('heading', { name: 'Agent activity', level: 1 })).toBeTruthy()
  const members = within(await screen.findByRole('table', { name: 'Members' }))
  const ana = within(members.getByRole('rowheader', { name: 'Ana' }).closest('tr') as HTMLElement)
  expect(ana.getAllByRole('cell').map((c) => c.textContent)).toEqual([
    '5',
    '12,500',
    '3,400',
    '8',
    '3',
    '2',
    '2 on, 1 paused',
  ])
  expect(members.getByRole('rowheader', { name: 'Bruno' })).toBeTruthy()
  expect(members.queryByRole('rowheader', { name: 'Quiet' })).toBeNull()
  const refused = within(screen.getByRole('table', { name: 'Refused calls' }))
  expect(refused.getByText('A kind of tool was blocked')).toBeTruthy()
  expect(refused.getByText('The model wasn’t on the list')).toBeTruthy()
  const tools = within(screen.getByRole('table', { name: 'Tools used' }))
  expect(tools.getByText('read_doc').closest('tr')?.textContent).toContain('8')
  expect(calls[0].method).toBe('POST')
  expect(calls[0].path).toBe('/api/workspaces/1/agent-activity/view')
  expect(calls[0].body).toEqual({ from: expect.stringMatching(/^\d{4}-\d{2}-\d{2}$/) })
})

test('approvals are counted by member and kind of tool, and the unavailable ones are said in plain words', async () => {
  fakeFetch(route())
  open()
  const table = within(await screen.findByRole('table', { name: 'Approvals' }))
  expect(table.getByRole('columnheader', { name: 'Refused: nobody to ask' })).toBeTruthy()
  expect(table.getByRole('columnheader', { name: 'Refused: too many waiting' })).toBeTruthy()
  const rows = table.getAllByRole('row').slice(1)
  expect(rows.length).toBe(1)
  expect(
    within(rows[0])
      .getAllByRole('cell')
      .map((c) => c.textContent),
  ).toEqual(['Write', '4', '2', '1', '1', '4', '7'])
  expect(within(rows[0]).getByRole('rowheader').textContent).toBe('Ana')
  expect(screen.getByText(/while nobody was there to answer/)).toBeTruthy()
})

test('cloud file use is counted by member and source, with the sources’ names and no file', async () => {
  fakeFetch(route())
  open()
  const table = within(await screen.findByRole('table', { name: 'Cloud files' }))
  expect(table.getByRole('columnheader', { name: 'Files read' })).toBeTruthy()
  expect(table.getByRole('columnheader', { name: 'Sent to a chat' })).toBeTruthy()
  const rows = table.getAllByRole('row').slice(1)
  expect(
    rows.map((r) =>
      within(r)
        .getAllByRole('cell')
        .map((c) => c.textContent),
    ),
  ).toEqual([
    ['Google Drive', '2', '4', '5', '1'],
    ['OneDrive and SharePoint', '1', '0', '2', '0'],
  ])
  expect(rows.map((r) => within(r).getByRole('rowheader').textContent)).toEqual(['Ana', 'Ana'])
})

test('a period with no cloud file use says so', async () => {
  fakeFetch(
    route({ ...report, members: [{ id: 1, name: 'Ana', routines: none, pending_approvals: 0, days: [day()] }] }),
  )
  open()
  expect(await screen.findByText('Nobody used a cloud file source in this period.')).toBeTruthy()
  expect(screen.queryByRole('table', { name: 'Cloud files' })).toBeNull()
})

test('a period with no approvals says so', async () => {
  fakeFetch(
    route({ ...report, members: [{ id: 1, name: 'Ana', routines: none, pending_approvals: 0, days: [day()] }] }),
  )
  open()
  expect(await screen.findByText('No agent asked for approval in this period.')).toBeTruthy()
  expect(screen.queryByRole('table', { name: 'Approvals' })).toBeNull()
})

test('the routines of a member are counted with the reader’s number format', async () => {
  fakeFetch(
    route({
      ...report,
      members: [
        { id: 1, name: 'Ana', routines: { ...none, active: 1200, paused: 3400 }, pending_approvals: 0, days: [] },
      ],
    }),
  )
  open()
  const members = within(await screen.findByRole('table', { name: 'Members' }))
  expect(members.getByText('1,200 on, 3,400 paused')).toBeTruthy()
})

test('tools used the same number of times are ordered by the reader’s language, not by code points', async () => {
  const tools = ['zeta', 'Árvore', 'beta'].map((tool) => ({ tool, calls: 1 }))
  fakeFetch(
    route({
      ...report,
      members: [{ id: 1, name: 'Ana', routines: none, pending_approvals: 0, days: [day({ turns: 1, tools })] }],
    }),
  )
  open()
  const table = within(await screen.findByRole('table', { name: 'Tools used' }))
  const names = table.getAllByRole('rowheader').map((cell) => cell.textContent)
  expect(names).toEqual(['Árvore', 'beta', 'zeta'])
})

test('a number the server did not measure is said so and never shown as zero', async () => {
  fakeFetch(route())
  open()
  const members = within(await screen.findByRole('table', { name: 'Members' }))
  const bruno = members.getByRole('rowheader', { name: 'Bruno' }).closest('tr') as HTMLElement
  expect(within(bruno).getAllByText('Not measured').length).toBe(2)
})

test('a server that records no refusals says so instead of showing none', async () => {
  fakeFetch(route({ ...report, denials_recorded: false }))
  open()
  expect(await screen.findByText('This server doesn’t record refused calls, so none are shown.')).toBeTruthy()
  expect(screen.queryByRole('table', { name: 'Refused calls' })).toBeNull()
  expect(screen.queryByText('Nothing was refused in this period.')).toBeNull()
})

test('a period with nothing refused and nothing run says so', async () => {
  fakeFetch(route({ ...report, members: [{ id: 1, name: 'Ana', routines: none, pending_approvals: 0, days: [] }] }))
  open()
  expect(await screen.findByText('No agent activity in this period.')).toBeTruthy()
  expect(screen.getByText('Nothing was refused in this period.')).toBeTruthy()
  expect(screen.getByText('No tool ran in this period.')).toBeTruthy()
})

test('another period asks the server again with another start day', async () => {
  const calls = fakeFetch(route())
  open()
  await screen.findByRole('table', { name: 'Members' })
  fireEvent.change(screen.getByRole('combobox', { name: 'Period' }), { target: { value: '7' } })
  await waitFor(() => expect(calls.length).toBe(2))
  expect(calls[1].body).not.toEqual(calls[0].body)
  expect(calls[1].body).toEqual({ from: expect.stringMatching(/^\d{4}-\d{2}-\d{2}$/) })
})

test('a failed read is shown as a message', async () => {
  fakeFetch({ 'POST /api/workspaces/1/agent-activity/view': { status: 500, body: { error: 'x', code: 'internal' } } })
  open()
  await waitFor(() =>
    expect(screen.getAllByRole('alert').length + document.querySelectorAll('.ui-notice').length).toBeGreaterThan(0),
  )
  expect(screen.queryByRole('table', { name: 'Members' })).toBeNull()
})

test('the screen is in Portuguese for a Portuguese reader', async () => {
  fakeFetch(route())
  await act(() => setPreferences({ user: 'pt-BR' }))
  open()
  expect(await screen.findByRole('heading', { name: 'Atividade do agente', level: 1 })).toBeTruthy()
  expect(await screen.findByRole('table', { name: 'Membros' })).toBeTruthy()
  expect(screen.getByText('Um tipo de ferramenta estava bloqueado')).toBeTruthy()
  const approvals = within(await screen.findByRole('table', { name: 'Aprovações' }))
  expect(approvals.getByRole('columnheader', { name: 'Recusadas: ninguém para perguntar' })).toBeTruthy()
  expect(approvals.getByText('Escrita')).toBeTruthy()
  const files = within(await screen.findByRole('table', { name: 'Arquivos na nuvem' }))
  expect(files.getByRole('columnheader', { name: 'Arquivos lidos' })).toBeTruthy()
  expect(files.getByText('OneDrive e SharePoint')).toBeTruthy()
})

test('a member is sent away from the activity and nothing about it is requested', async () => {
  const calls = fakeFetch(route())
  window.history.replaceState(null, '', '/w/1/admin/agent-activity')
  render(<SettingsPage me={me} workspace={member} tab="agent-activity" />)
  await waitFor(() => expect(window.location.pathname).toBe('/w/1/settings/profile'))
  expect(screen.queryByRole('link', { name: 'Agent activity' })).toBeNull()
  expect(calls.filter((c) => c.path.includes('agent-'))).toEqual([])
})

const providers = {
  'GET /api/workspaces/1/providers': { body: { providers: [] } },
  'GET /api/me/providers': { body: { providers: [] } },
}

test('a member is told in their own AI settings what the admins see of their agents', async () => {
  fakeFetch(providers)
  window.history.replaceState(null, '', '/w/1/settings/providers')
  render(<SettingsPage me={me} workspace={member} tab="providers" />)
  expect(await screen.findByText('What your workspace’s admins see')).toBeTruthy()
  const text = screen.getByText(/Admins of this workspace see, for each day/).textContent ?? ''
  expect(text).toContain('replies your agents gave')
  expect(text).toContain('tokens')
  expect(text).toContain('tools')
  expect(text).toContain('refused')
  expect(text).toContain('read or sent files from each cloud file source')
  expect(text).toContain('never which files')
  expect(text).toContain('never see your conversations, prompts or replies')
})

test('the notice is in Portuguese for a Portuguese member', async () => {
  fakeFetch(providers)
  await act(() => setPreferences({ user: 'pt-BR' }))
  window.history.replaceState(null, '', '/w/1/settings/providers')
  render(<SettingsPage me={me} workspace={member} tab="providers" />)
  expect(await screen.findByText('O que as pessoas administradoras do seu espaço de trabalho veem')).toBeTruthy()
})

test('the workspace’s own AI services page for an admin does not carry the member notice', async () => {
  fakeFetch(providers)
  window.history.replaceState(null, '', '/w/1/admin/providers')
  render(<SettingsPage me={me} workspace={admin} area="admin" tab="providers" />)
  await screen.findByRole('heading', { level: 1 })
  expect(screen.queryByText('What your workspace’s admins see')).toBeNull()
})
