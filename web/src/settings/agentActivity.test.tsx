// @vitest-environment jsdom

import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'
import type { AgentActivity, AgentActivityMine, AgentActivityNotice, Me, Workspace } from '../api'
import { setPreferences } from '../i18n'
import { fakeFetch } from '../test/fakes'
import { FirstUseNotice, NoticeDue } from './AgentActivityNotice'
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
  by_name: true,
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
  totals: {
    routines: { ...none, active: 2, paused: 1 },
    pending_approvals: 2,
    days: [
      day({
        turns: 7,
        input_tokens: 12500,
        output_tokens: 3400,
        tools: [
          { tool: 'read_doc', calls: 8 },
          { tool: 'write_doc', calls: 3 },
        ],
        denials: [
          { rule: 'model_not_allowed', count: 1 },
          { rule: 'tool_class_denied', count: 2 },
        ],
        approvals: [{ class: 'write', asked: 4, allowed: 2, denied: 1, expired: 1, unavailable: 4, busy: 7 }],
      }),
    ],
  },
}

const nothing = { routines: none, pending_approvals: 0, days: [] }

const off: AgentActivity = { ...report, by_name: false, members: [] }

beforeEach(() => {
  window.history.replaceState(null, '', '/')
  localStorage.clear()
})
afterEach(async () => {
  cleanup()
  vi.unstubAllGlobals()
  await act(() => setPreferences({ user: null }))
})

const open = () => render(<SettingsPage me={me} workspace={admin} area="admin" tab="agent-activity" />)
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
  expect(refused.getAllByText('A kind of tool was blocked').length).toBe(2)
  expect(refused.getAllByText('The model wasn’t on the list').length).toBe(2)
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
  expect(rows.map((r) => within(r).getByRole('rowheader').textContent)).toEqual(['Everyone', 'Ana'])
  for (const row of rows)
    expect(
      within(row)
        .getAllByRole('cell')
        .map((c) => c.textContent),
    ).toEqual(['Write', '4', '2', '1', '1', '4', '7'])
  fireEvent.click(screen.getByRole('button', { name: 'About Approvals' }))
  const about = within(screen.getByRole('region', { name: 'About Approvals' }))
  expect(about.getByText(/while nobody was there to answer/)).toBeTruthy()
  expect(about.getByText(/as many questions waiting as are allowed/)).toBeTruthy()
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
    route({
      ...report,
      members: [{ id: 1, name: 'Ana', routines: none, pending_approvals: 0, days: [day()] }],
      totals: { ...nothing, days: [day()] },
    }),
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
      totals: { ...nothing, days: [day({ turns: 1, tools })] },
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
  fakeFetch(
    route({
      ...report,
      members: [{ id: 1, name: 'Ana', routines: none, pending_approvals: 0, days: [] }],
      totals: nothing,
    }),
  )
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
  expect(screen.getAllByText('Um tipo de ferramenta estava bloqueado').length).toBe(2)
  const approvals = within(await screen.findByRole('table', { name: 'Aprovações' }))
  expect(approvals.getByRole('columnheader', { name: 'Recusadas: ninguém para perguntar' })).toBeTruthy()
  expect(approvals.getAllByText('Escrita').length).toBe(2)
  const files = within(await screen.findByRole('table', { name: 'Arquivos na nuvem' }))
  expect(files.getByRole('columnheader', { name: 'Arquivos lidos' })).toBeTruthy()
  expect(files.getByText('OneDrive e SharePoint')).toBeTruthy()
  expect(screen.getByRole('button', { name: 'Mostrar só os totais' })).toBeTruthy()
})

test('while the view by name is off, the page shows the workspace’s totals and names nobody', async () => {
  fakeFetch(route(off))
  open()
  const totals = within(await screen.findByRole('table', { name: 'Workspace totals' }))
  expect(totals.getByRole('rowheader', { name: 'Everyone' })).toBeTruthy()
  expect(screen.queryByRole('table', { name: 'Members' })).toBeNull()
  expect(screen.queryByText('Ana')).toBeNull()
  const approvals = within(screen.getByRole('table', { name: 'Approvals' }))
  expect(approvals.getByRole('rowheader').textContent).toBe('Everyone')
  expect(screen.getByText(/shows the workspace’s totals only/)).toBeTruthy()
  expect(screen.getByRole('button', { name: 'Show members by name' })).toBeTruthy()
})

test('turning the view by name on needs the admin to say the members were told', async () => {
  const calls = fakeFetch({
    ...route(off),
    'PUT /api/workspaces/1/agent-activity/settings': { body: { by_name: true } },
  })
  open()
  fireEvent.click(await screen.findByRole('button', { name: 'Show members by name' }))
  const dialog = within(await screen.findByRole('alertdialog'))
  const confirm = dialog.getByRole('button', { name: 'Turn on' }) as HTMLButtonElement
  expect(confirm.disabled).toBe(true)
  fireEvent.click(dialog.getByRole('checkbox', { name: /I have told this workspace’s members/ }))
  expect(confirm.disabled).toBe(false)
  fireEvent.click(confirm)
  await waitFor(() => expect(calls.filter((c) => c.method === 'POST').length).toBe(2))
  const put = calls.find((c) => c.method === 'PUT')
  expect(put?.path).toBe('/api/workspaces/1/agent-activity/settings')
  expect(put?.body).toEqual({ by_name: true, members_told: true })
})

test('turning the view by name off asks nothing more and reads the totals again', async () => {
  const calls = fakeFetch({
    ...route(),
    'PUT /api/workspaces/1/agent-activity/settings': { body: { by_name: false } },
  })
  open()
  fireEvent.click(await screen.findByRole('button', { name: 'Show totals only' }))
  await waitFor(() => expect(calls.filter((c) => c.method === 'POST').length).toBe(2))
  expect(calls.find((c) => c.method === 'PUT')?.body).toEqual({ by_name: false })
  expect(screen.queryByRole('alertdialog')).toBeNull()
})

test('with the view by name on, the totals still count people who are no longer members', async () => {
  fakeFetch(route({ ...report, members: [{ id: 1, name: 'Ana', routines: none, pending_approvals: 0, days: [] }] }))
  open()
  const totals = within(await screen.findByRole('table', { name: 'Workspace totals' }))
  expect(totals.getByRole('rowheader', { name: 'Everyone' })).toBeTruthy()
  const approvals = within(screen.getByRole('table', { name: 'Approvals' }))
  expect(approvals.getAllByRole('rowheader').map((c) => c.textContent)).toEqual(['Everyone'])
  expect(screen.queryByText('No agent asked for approval in this period.')).toBeNull()
  expect(within(screen.getByRole('table', { name: 'Tools used' })).getByText('read_doc')).toBeTruthy()
})

function deferred<T>() {
  let resolve!: (v: T) => void
  const promise = new Promise<T>((r) => {
    resolve = r
  })
  return { promise, resolve }
}

test('names disappear as soon as the view is turned off, before the totals are read again', async () => {
  const later = deferred<{ body: AgentActivity }>()
  let views = 0
  fakeFetch({
    'POST /api/workspaces/1/agent-activity/view': () => (++views === 1 ? { body: report } : later.promise),
    'PUT /api/workspaces/1/agent-activity/settings': { body: { by_name: false } },
  })
  open()
  await screen.findByRole('table', { name: 'Members' })
  fireEvent.click(screen.getByRole('button', { name: 'Show totals only' }))
  await screen.findByRole('button', { name: 'Show members by name' })
  expect(screen.queryByRole('table', { name: 'Members' })).toBeNull()
  expect(screen.queryByText('Ana')).toBeNull()
  later.resolve({ body: off })
  expect(await screen.findByRole('table', { name: 'Workspace totals' })).toBeTruthy()
  expect(screen.queryByText('Ana')).toBeNull()
})

test('a period changed while turning the view off still ends with no names, whatever read answers first', async () => {
  const saved = deferred<{ body: { by_name: boolean } }>()
  let views = 0
  const calls = fakeFetch({
    'POST /api/workspaces/1/agent-activity/view': () => (++views <= 2 ? { body: report } : { body: off }),
    'PUT /api/workspaces/1/agent-activity/settings': () => saved.promise,
  })
  open()
  await screen.findByRole('table', { name: 'Members' })
  fireEvent.click(screen.getByRole('button', { name: 'Show totals only' }))
  fireEvent.change(screen.getByRole('combobox', { name: 'Period' }), { target: { value: '7' } })
  await waitFor(() => expect(views).toBe(2))
  await screen.findByRole('table', { name: 'Members' })
  saved.resolve({ body: { by_name: false } })
  await screen.findByRole('button', { name: 'Show members by name' })
  expect(screen.queryByText('Ana')).toBeNull()
  await waitFor(() => expect(views).toBe(3))
  expect(await screen.findByRole('table', { name: 'Workspace totals' })).toBeTruthy()
  expect(screen.queryByText('Ana')).toBeNull()
  expect(calls.filter((c) => c.method === 'PUT').map((c) => c.body)).toEqual([{ by_name: false }])
})

const notice: AgentActivityNotice = { by_name: false, retention_days: 400, version: 1, due: true }
const mine: AgentActivityMine = {
  from: report.from,
  to: report.to,
  denials_recorded: true,
  by_name: true,
  member: report.members[0],
}
const own = {
  'GET /api/workspaces/1/agent-activity/me': { body: mine },
  'GET /api/workspaces/1/agent-activity/notice': { body: notice },
}

test('a member who opens the admins’ activity gets their own page, and only their own counts are requested', async () => {
  const calls = fakeFetch({ ...route(), ...own })
  window.history.replaceState(null, '', '/w/1/admin/agent-activity')
  render(<SettingsPage me={me} workspace={member} area="admin" tab="agent-activity" />)
  await waitFor(() => expect(window.location.pathname).toBe('/w/1/settings/agent-activity'))
  expect(await screen.findByRole('heading', { name: 'Your agent activity', level: 1 })).toBeTruthy()
  const asked = calls.filter((c) => c.path.includes('agent-')).map((c) => `${c.method} ${c.path.split('?')[0]}`)
  expect([...new Set(asked)].sort()).toEqual(Object.keys(own).sort())
})

test('a member’s own page shows their counts, tools, refusals, approvals and cloud files', async () => {
  const calls = fakeFetch(own)
  render(<SettingsPage me={me} workspace={member} area="settings" tab="agent-activity" />)
  const counts = within(await screen.findByRole('table', { name: 'Your counts' }))
  expect(counts.getAllByRole('rowheader').map((c) => c.textContent)).toEqual(['Ana'])
  expect(counts.getAllByRole('cell').map((c) => c.textContent)).toEqual([
    '5',
    '12,500',
    '3,400',
    '8',
    '3',
    '2',
    '2 on, 1 paused',
  ])
  for (const name of ['Refused calls', 'Approvals', 'Cloud files', 'Tools used'])
    expect(screen.getByRole('table', { name })).toBeTruthy()
  expect(within(screen.getByRole('table', { name: 'Tools used' })).getByText('read_doc')).toBeTruthy()
  expect(screen.queryByText('Everyone')).toBeNull()
  const read = calls.find((c) => c.path.includes('/me'))
  expect(read?.path).toMatch(/\?from=\d{4}-\d{2}-\d{2}$/)
})

test.each([
  [false, /The view by name is off in this workspace/],
  [true, /The view by name is on in this workspace/],
])(
  'the first-use notice says the view by name is %s, the 400 days and the record of each opening',
  async (on, text) => {
    fakeFetch({ 'GET /api/workspaces/1/agent-activity/notice': { body: { ...notice, by_name: on } } })
    render(<FirstUseNotice workspace={1} />)
    fireEvent.click(await screen.findByRole('button', { name: 'Details' }))
    expect(await screen.findByText(text)).toBeTruthy()
    expect(screen.getByText(/kept for 400 days/).textContent).toContain('audit log records it')
    expect(screen.getByRole('link', { name: 'See your own counts' }).getAttribute('href')).toBe(
      '/w/1/settings/agent-activity',
    )
  },
)

test.each([
  [false, 'Admins see daily counts of what everyone’s agents did together, and your spending by name.'],
  [true, 'Admins see daily counts of what your agents did, and your spending, by name.'],
])(
  'the first-use notice is one summary that says what is seen by name (%s), with the rest behind Details',
  async (on, seen) => {
    fakeFetch({ 'GET /api/workspaces/1/agent-activity/notice': { body: { ...notice, by_name: on } } })
    render(<FirstUseNotice workspace={1} />)
    const details = await screen.findByRole('button', { name: 'Details' })
    await waitFor(() =>
      expect(screen.getByRole('status').textContent).toBe(
        `${seen} They never see your conversations, prompts or replies.`,
      ),
    )
    expect(details.getAttribute('aria-expanded')).toBe('false')
    expect(screen.queryByText(/The view by name/)).toBeNull()
    fireEvent.click(details)
    expect(details.getAttribute('aria-expanded')).toBe('true')
    const more = document.getElementById(details.getAttribute('aria-controls') ?? '') as HTMLElement
    for (const sentence of [
      /refused calls, approvals and uses of cloud files/,
      /The view by name is/,
      /Your spending and its limit are always shown to admins by name/,
      /kept for 400 days/,
    ])
      expect(within(more).getByText(sentence)).toBeTruthy()
    expect(screen.getAllByText(/never see your conversations/)).toHaveLength(1)
    fireEvent.click(details)
    expect(screen.queryByText(/The view by name/)).toBeNull()
  },
)

test('confirming the notice sends the version that was shown and hides it', async () => {
  const calls = fakeFetch({
    'GET /api/workspaces/1/agent-activity/notice': { body: { ...notice, version: 3 } },
    'POST /api/workspaces/1/agent-activity/notice': { body: { ...notice, version: 3, due: false } },
  })
  render(<FirstUseNotice workspace={1} />)
  fireEvent.click(await screen.findByRole('button', { name: 'Got it' }))
  await waitFor(() => expect(screen.queryByText('What your workspace’s admins see')).toBeNull())
  expect(calls.find((c) => c.method === 'POST')?.body).toEqual({ version: 3 })
})

test('confirming the notice in one pane hides it in the others', async () => {
  let current = notice
  fakeFetch({
    'GET /api/workspaces/1/agent-activity/notice': () => ({ body: current }),
    'POST /api/workspaces/1/agent-activity/notice': () => {
      current = { ...notice, due: false }
      return { body: current }
    },
  })
  render(
    <>
      <FirstUseNotice workspace={1} />
      <FirstUseNotice workspace={1} />
    </>,
  )
  const confirm = await screen.findAllByRole('button', { name: 'Got it' })
  expect(confirm.length).toBe(2)
  await waitFor(() => expect((confirm[0] as HTMLButtonElement).disabled).toBe(false))
  fireEvent.click(confirm[0])
  await waitFor(() => expect(screen.queryAllByRole('button', { name: 'Got it' })).toEqual([]))
})

test('a switch turned on while the notice is open is shown before it can be confirmed', async () => {
  let current = notice
  fakeFetch({
    'GET /api/workspaces/1/agent-activity/notice': () => ({ body: current }),
    'POST /api/workspaces/1/agent-activity/notice': () => ({ body: current }),
  })
  render(<FirstUseNotice workspace={1} />)
  const confirm = await screen.findByRole('button', { name: 'Got it' })
  current = { ...notice, by_name: true, version: 2 }
  await waitFor(() => expect((confirm as HTMLButtonElement).disabled).toBe(false))
  expect(screen.getByRole('status').textContent).toContain('everyone’s agents did together')
  fireEvent.click(confirm)
  expect(await screen.findByText(/what your agents did, and your spending, by name/)).toBeTruthy()
  expect(screen.getByRole('button', { name: 'Got it' })).toBeTruthy()
})

test('a confirmed notice is not shown, and comes back when the switch changed while the page was away', async () => {
  let current = { ...notice, due: false }
  const calls = fakeFetch({ 'GET /api/workspaces/1/agent-activity/notice': () => ({ body: current }) })
  render(<FirstUseNotice workspace={1} />)
  await waitFor(() => expect(calls.length).toBe(1))
  expect(screen.queryByText('What your workspace’s admins see')).toBeNull()
  current = { ...notice, by_name: true, version: 2 }
  fireEvent(document, new Event('visibilitychange'))
  expect(await screen.findByText(/what your agents did, and your spending, by name/)).toBeTruthy()
})

test('a notice the account says is due has its place before it is read, and nothing to confirm yet', async () => {
  let answer = () => {}
  const read = new Promise<{ body: unknown }>((resolve) => {
    answer = () => resolve({ body: notice })
  })
  fakeFetch({
    'GET /api/workspaces/4/agent-activity/notice': () => read,
    'POST /api/workspaces/4/agent-activity/notice': { body: { ...notice, due: false } },
  })
  const page = (
    <NoticeDue value={true}>
      <FirstUseNotice workspace={4} />
    </NoticeDue>
  )
  const { unmount } = render(page)
  const confirm = screen.getByRole<HTMLButtonElement>('button', { name: 'Got it' })
  expect(confirm.disabled).toBe(true)
  expect(screen.getByText(/Admins see daily counts/).getAttribute('aria-hidden')).toBe('true')
  answer()
  await waitFor(() => expect(confirm.disabled).toBe(false))
  expect(screen.getByText(/Admins see daily counts/).getAttribute('aria-hidden')).toBeNull()
  fireEvent.click(confirm)
  await waitFor(() => expect(screen.queryByText('What your workspace’s admins see')).toBeNull())
  unmount()
  render(page)
  expect(screen.queryByText('What your workspace’s admins see')).toBeNull()
})

const providers = {
  'GET /api/workspaces/1/providers': { body: { providers: [] } },
  'GET /api/me/providers': { body: { providers: [] } },
}

test('a member is told in their own AI settings what the admins see of their agents', async () => {
  fakeFetch({ ...providers, ...own })
  window.history.replaceState(null, '', '/w/1/settings/providers')
  render(<SettingsPage me={me} workspace={member} tab="providers" />)
  expect(await screen.findByText('What your workspace’s admins see')).toBeTruthy()
  expect(await screen.findByText(/The view by name is off in this workspace/)).toBeTruthy()
  const text = screen.getByText(/The agent activity view counts, for each day/).textContent ?? ''
  expect(text).toContain('replies your agents gave')
  expect(text).toContain('tokens')
  expect(text).toContain('called each tool')
  expect(text).toContain('refused')
  expect(text).toContain('read or sent files from each cloud file source')
  expect(text).toContain('never which files')
  expect(text).toContain('never see your conversations, prompts or replies')
})

test('a notice whose switch can’t be read says so and never guesses', async () => {
  fakeFetch(providers)
  render(<SettingsPage me={me} workspace={member} tab="providers" />)
  expect(await screen.findByText(/Whether the view by name is on couldn’t be read/)).toBeTruthy()
  expect(screen.queryByText(/The view by name is (on|off)/)).toBeNull()
})

test('the notice is in Portuguese for a Portuguese member', async () => {
  fakeFetch({ ...providers, ...own })
  await act(() => setPreferences({ user: 'pt-BR' }))
  window.history.replaceState(null, '', '/w/1/settings/providers')
  render(<SettingsPage me={me} workspace={member} tab="providers" />)
  expect(await screen.findByText('O que as pessoas administradoras do seu espaço de trabalho veem')).toBeTruthy()
  expect(await screen.findByText(/A visão por nome está desativada/)).toBeTruthy()
  expect(screen.getByText(/guardadas por 400 dias/)).toBeTruthy()
})

test('the workspace’s own AI services page for an admin does not carry the member notice', async () => {
  fakeFetch(providers)
  window.history.replaceState(null, '', '/w/1/admin/providers')
  render(<SettingsPage me={me} workspace={admin} area="admin" tab="providers" />)
  await screen.findByRole('heading', { level: 1 })
  expect(screen.queryByText('What your workspace’s admins see')).toBeNull()
})
