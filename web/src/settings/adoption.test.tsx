// @vitest-environment jsdom

import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'
import type { AdoptionFigure, AdoptionFigures, AdoptionReport, Me, Workspace } from '../api'
import { type Clock, ClockContext, systemClock } from '../clock'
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

const shown = (value: number): AdoptionFigure => ({ status: 'shown', value })
const hidden: AdoptionFigure = { status: 'suppressed', value: null }
const unreported: AdoptionFigure = { status: 'unreported', value: null }

const made = (total: number, byAgent: number, byPerson: number) => ({
  total: shown(total),
  by_agent: shown(byAgent),
  by_person: shown(byPerson),
})

function usage(over: Partial<AdoptionFigures> = {}): AdoptionFigures {
  return {
    members: shown(40),
    agent_users: shown(25),
    turns: shown(1200),
    input_tokens: shown(3_400_000),
    output_tokens: unreported,
    ...over,
  }
}

const estimate = { basis: 'estimate' as const, minutes_per_turn: 5, turns: 1200, minutes: 6000, at_least: false }

const report: AdoptionReport = {
  from: '2026-11-22',
  to: '2026-12-21',
  min_group: 5,
  suppressed: false,
  workspace: {
    usage: usage({ estimate }),
    created: { apps: made(9, 6, 3), cards: made(120, 80, 40) },
    conversations: { total: shown(300), manual: shown(250), app: shown(30), routine: shown(20) },
  },
  groups: [
    {
      position: 0,
      status: 'shown',
      name: 'Sales',
      usage: usage({
        members: shown(12),
        agent_users: shown(8),
        turns: shown(400),
        estimate: { ...estimate, turns: 400, minutes: 2000 },
      }),
      created: { apps: made(2, 1, 1), cards: made(30, 20, 10) },
    },
    { position: 1, status: 'suppressed', name: null, usage: null, created: null },
  ],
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

const today = Date.parse('2026-12-21T23:30:00Z')
const fixedClock: Clock = { ...systemClock, now: () => today }
const open = () =>
  render(
    <ClockContext.Provider value={fixedClock}>
      <SettingsPage me={me} workspace={admin} tab="adoption" />
    </ClockContext.Provider>,
  )
const route = (body: AdoptionReport = report) => ({ 'POST /api/workspaces/1/adoption/report': { body } })

const savedSettings = { min_group_size: 5, minutes_per_turn: 5, version: 1 }

function fake(routes: Parameters<typeof fakeFetch>[0]) {
  const all = fakeFetch({ 'GET /api/workspaces/1/adoption/settings': { body: savedSettings }, ...routes })
  return new Proxy(all, {
    get: (target, key) =>
      Reflect.get(
        target.filter((c) => c.method === 'POST'),
        key,
      ),
  })
}

test('every workspace figure shows its definition under its number', async () => {
  const calls = fake(route())
  open()
  expect(await screen.findByRole('heading', { name: 'Adoption', level: 1 })).toBeTruthy()
  const figures = await screen.findByText('Members', { selector: 'dt' })
  const list = figures.closest('dl') as HTMLElement
  const entries = [...list.querySelectorAll('.adoption-figure')]
  expect(entries.length).toBe(15)
  for (const entry of entries) {
    expect(entry.querySelector('dt')?.textContent).toBeTruthy()
    expect(entry.querySelector('.adoption-value')?.textContent).toBeTruthy()
    expect((entry.querySelector('.adoption-definition')?.textContent ?? '').length).toBeGreaterThan(20)
  }
  const members = within(figures.closest('.adoption-figure') as HTMLElement)
  expect(members.getByText('40')).toBeTruthy()
  expect(members.getByText(/People with a current, enabled membership/)).toBeTruthy()
  const turns = within(screen.getByText('Replies', { selector: 'dt' }).closest('.adoption-figure') as HTMLElement)
  expect(turns.getByText('1,200')).toBeTruthy()
  expect(turns.getByText(/Not tasks finished, time measured/)).toBeTruthy()
  expect(calls.length).toBe(1)
  expect(calls[0].method).toBe('POST')
  expect(calls[0].path).toBe('/api/workspaces/1/adoption/report')
  expect(calls[0].body).toBeUndefined()
})

test('a token figure the engine did not report is said so and is not zero', async () => {
  fake(route())
  open()
  const output = within(
    (await screen.findByText('Output tokens', { selector: 'dt' })).closest('.adoption-figure') as HTMLElement,
  )
  expect(output.getByText('Not reported')).toBeTruthy()
  expect(output.queryByText('0')).toBeNull()
})

test('a suppressed figure and a suppressed group read fewer than the workspace’s minimum and never a number or zero', async () => {
  fake(
    route({
      ...report,
      workspace: {
        ...(report.workspace as NonNullable<AdoptionReport['workspace']>),
        usage: usage({ agent_users: hidden, turns: hidden }),
        created: { apps: { total: hidden, by_agent: hidden, by_person: hidden }, cards: made(120, 80, 40) },
      },
    }),
  )
  open()
  const agentUsers = within(
    (await screen.findByText('Agent users', { selector: 'dt' })).closest('.adoption-figure') as HTMLElement,
  )
  expect(agentUsers.getByText('Fewer than 5')).toBeTruthy()
  expect(agentUsers.queryByText('0')).toBeNull()
  const apps = within(screen.getByText('Apps made', { selector: 'dt' }).closest('.adoption-figure') as HTMLElement)
  expect(apps.getByText('Fewer than 5')).toBeTruthy()
  const table = within(screen.getByRole('table', { name: 'Directory groups' }))
  const row = table.getByRole('rowheader', { name: 'A group with fewer than 5 people' }).closest('tr') as HTMLElement
  expect(
    within(row)
      .getAllByRole('cell')
      .map((c) => c.textContent),
  ).toEqual(['Fewer than 5', 'Fewer than 5', 'Fewer than 5', 'Fewer than 5', 'Fewer than 5', 'Fewer than 5'])
  expect(within(row).queryByText('0')).toBeNull()
  const sales = within(table.getByRole('rowheader', { name: 'Sales' }).closest('tr') as HTMLElement)
  expect(sales.getAllByRole('cell').map((c) => c.textContent)).toEqual([
    '12',
    '8',
    '400',
    '2',
    '30',
    'About 2,000 minutes',
  ])
})

test('the estimate is labelled as not measured with the minutes per reply it used', async () => {
  fake(route())
  open()
  expect(await screen.findByText('About 6,000 minutes')).toBeTruthy()
  expect(screen.getAllByText('Estimate, not measured').length).toBeGreaterThan(0)
  expect(screen.getByText(/1,200 replies at 5 minutes each/)).toBeTruthy()
  expect(screen.getByRole('columnheader', { name: 'Time saved (estimate, not measured)' })).toBeTruthy()
})

test('an estimate that stopped at the largest number reads at least', async () => {
  const w = report.workspace as NonNullable<AdoptionReport['workspace']>
  fake(route({ ...report, workspace: { ...w, usage: usage({ estimate: { ...estimate, at_least: true } }) } }))
  open()
  expect(await screen.findByText('At least 6,000 minutes')).toBeTruthy()
})

test('with no minutes per reply set there is no estimate label and the page says how to set it', async () => {
  const w = report.workspace as NonNullable<AdoptionReport['workspace']>
  fake(
    route({
      ...report,
      workspace: { ...w, usage: usage() },
      groups: [{ ...report.groups[0], usage: usage({ members: shown(12) }) }],
    }),
  )
  open()
  expect(await screen.findByText(/no minutes per reply are set/)).toBeTruthy()
  expect(screen.queryByText('Estimate, not measured')).toBeNull()
  expect(screen.queryByText(/minutes each/)).toBeNull()
  expect(screen.queryByRole('columnheader', { name: /Time saved/ })).toBeNull()
})

test('a workspace with no directory groups says groups come from the directory and links to Members', async () => {
  fake(route({ ...report, groups: [] }))
  open()
  expect(await screen.findByText('No directory groups')).toBeTruthy()
  expect(screen.getByText(/Groups come from your directory/)).toBeTruthy()
  const link = screen.getByRole('link', { name: 'See the groups on the Members page' })
  expect(link.getAttribute('href')).toBe('/w/1/admin/members')
  expect(screen.queryByRole('table', { name: 'Directory groups' })).toBeNull()
  expect(screen.queryByRole('button', { name: /create|add|new/i })).toBeNull()
})

test('a workspace under the minimum shows no figure and says so', async () => {
  fake(route({ ...report, suppressed: true, workspace: null, groups: [] }))
  open()
  expect(await screen.findByText('Too few people to report')).toBeTruthy()
  expect(screen.getByText(/fewer than 5 members/)).toBeTruthy()
  expect(screen.queryByText('Members', { selector: 'dt' })).toBeNull()
  expect(screen.queryByText('0')).toBeNull()
  expect(screen.getByText(/never shows names, conversations, prompts or replies/)).toBeTruthy()
})

test('the page prints only the typed fields, so a seeded name in an unexpected field never appears', async () => {
  const seeded = {
    ...report,
    owner_name: 'Seeded Person',
    workspace: {
      ...(report.workspace as NonNullable<AdoptionReport['workspace']>),
      people: [{ name: 'Seeded Person', email: 'seeded@example.com' }],
    },
    groups: [{ ...report.groups[1], members: ['Seeded Person'], user_id: 77, title: 'Seeded title' }],
  }
  fake(route(seeded as AdoptionReport))
  open()
  await screen.findByText('Members', { selector: 'dt' })
  expect(document.body.textContent).not.toContain('Seeded')
  expect(document.body.textContent).not.toContain('seeded@example.com')
  expect(document.body.textContent).not.toContain('77')
  expect(screen.queryByRole('columnheader', { name: /person|name|email/i })).toBe(null)
})

test('the page says what it never shows', async () => {
  fake(route())
  open()
  expect(await screen.findByText(/never shows names, conversations, prompts or replies/)).toBeTruthy()
})

test('the 30-day choice sends no body and the 90-day choice asks from today minus 89 UTC days; a refresh asks once more and nothing else does', async () => {
  const calls = fake(route())
  open()
  await screen.findByText('Members', { selector: 'dt' })
  expect(calls.length).toBe(1)
  expect(calls[0].body).toBeUndefined()
  fireEvent.change(screen.getByRole('combobox', { name: 'Period' }), { target: { value: '90' } })
  await waitFor(() => expect(calls.length).toBe(2))
  expect(calls[1].body).toEqual({ from: '2026-09-23' })
  await screen.findByText('Members', { selector: 'dt' })
  fireEvent.click(screen.getByRole('button', { name: 'Refresh' }))
  await waitFor(() => expect(calls.length).toBe(3))
  expect(calls[2].body).toEqual({ from: '2026-09-23' })
  fireEvent(window, new Event('focus'))
  fireEvent(document, new Event('visibilitychange'))
  await act(() => new Promise((resolve) => setTimeout(resolve, 20)))
  expect(calls.length).toBe(3)
})

test('Refresh is disabled while the report loads, so a double click makes one request', async () => {
  let release!: () => void
  const gate = new Promise<void>((resolve) => {
    release = resolve
  })
  const calls = fake({
    'POST /api/workspaces/1/adoption/report': async () => {
      await gate
      return { body: report }
    },
  })
  open()
  const refresh = screen.getByRole('button', { name: 'Refresh' }) as HTMLButtonElement
  expect(refresh.disabled).toBe(true)
  fireEvent.click(refresh)
  fireEvent.click(refresh)
  release()
  await screen.findByText('Members', { selector: 'dt' })
  expect(calls.length).toBe(1)
  const again = screen.getByRole('button', { name: 'Refresh' })
  fireEvent.click(again)
  fireEvent.click(again)
  await waitFor(() => expect(calls.length).toBe(2))
  await screen.findByText('Members', { selector: 'dt' })
  expect(calls.length).toBe(2)
})

test('a 30-day reply that arrives after the 90-day choice is never shown', async () => {
  let late!: (answer: { body: AdoptionReport }) => void
  const slow = new Promise<{ body: AdoptionReport }>((resolve) => {
    late = resolve
  })
  const named = (name: string): AdoptionReport => ({
    ...report,
    groups: [{ ...report.groups[0], name }],
  })
  fake({
    'POST /api/workspaces/1/adoption/report': (call) =>
      call.body === undefined ? slow : { body: named('NinetyDayTeam') },
  })
  open()
  fireEvent.change(screen.getByRole('combobox', { name: 'Period' }), { target: { value: '90' } })
  expect(await screen.findByText('NinetyDayTeam')).toBeTruthy()
  await act(async () => {
    late({ body: named('ThirtyDayTeam') })
    await new Promise((resolve) => setTimeout(resolve, 20))
  })
  expect(screen.getByText('NinetyDayTeam')).toBeTruthy()
  expect(screen.queryByText('ThirtyDayTeam')).toBeNull()
})

test('the report region is busy while it loads and not after', async () => {
  fake(route())
  open()
  expect(document.querySelector('[aria-busy="true"]')).not.toBeNull()
  await screen.findByText('Members', { selector: 'dt' })
  await waitFor(() => expect(document.querySelector('[aria-busy="true"]')).toBeNull())
  expect(document.querySelector('[aria-busy="false"]')).not.toBeNull()
})

test('a hostile reply cannot make a suppressed group show a name, a figure or an estimate, nor a group with hidden replies show its estimate', async () => {
  const w = report.workspace as NonNullable<AdoptionReport['workspace']>
  const leaky = {
    position: 2,
    status: 'suppressed' as const,
    name: 'Leaky Team',
    usage: usage({
      members: shown(31337),
      turns: shown(77777),
      estimate: { ...estimate, turns: 77777, minutes: 88888 },
    }),
    created: { apps: made(31337, 1, 1), cards: made(31337, 1, 1) },
  }
  const turnless = {
    position: 1,
    status: 'shown' as const,
    name: 'Turnless',
    usage: usage({ turns: hidden, estimate: { ...estimate, turns: 4444, minutes: 44444 } }),
    created: { apps: made(2, 1, 1), cards: made(30, 20, 10) },
  }
  fake(route({ ...report, workspace: w, groups: [report.groups[0], turnless, leaky] }))
  open()
  const table = within(await screen.findByRole('table', { name: 'Directory groups' }))
  const row = (name: string | RegExp) => within(table.getByRole('rowheader', { name }).closest('tr') as HTMLElement)
  const fewer = Array(6).fill('Fewer than 5')
  expect(
    row('A group with fewer than 5 people')
      .getAllByRole('cell')
      .map((c) => c.textContent),
  ).toEqual(fewer)
  expect(
    row('Turnless')
      .getAllByRole('cell')
      .map((c) => c.textContent)
      .at(-1),
  ).toBe('Fewer than 5')
  const text = document.body.textContent ?? ''
  for (const leak of ['Leaky', '31,337', '77,777', '88,888', '44,444']) expect(text).not.toContain(leak)
})

test('a workspace whose replies are hidden has no time saved section even when the reply carries an estimate', async () => {
  const w = report.workspace as NonNullable<AdoptionReport['workspace']>
  fake(route({ ...report, workspace: { ...w, usage: usage({ turns: hidden, estimate }) } }))
  open()
  await screen.findByText('Members', { selector: 'dt' })
  expect(screen.queryByText('Time saved')).toBeNull()
  expect(screen.queryByText('Estimate, not measured')).toBeNull()
  expect(screen.queryByText(/About 6,000 minutes/)).toBeNull()
})

test('a shown group with no name is called an unnamed group, not a small one', async () => {
  fake(route({ ...report, groups: [{ ...report.groups[0], name: null }] }))
  open()
  const table = within(await screen.findByRole('table', { name: 'Directory groups' }))
  expect(table.getByRole('rowheader', { name: 'Unnamed group' })).toBeTruthy()
  expect(table.queryByText('A group with fewer than 5 people')).toBeNull()
})

test.each([
  ['admin_only', 'Only a workspace admin can do this.', 403, {}],
  ['token_refused', 'Access tokens can’t be used here: this needs a browser sign-in.', 403, {}],
  [
    'adoption_range',
    'Choose days with the first not after the last, covering at most 92 days and none older than the last 400.',
    400,
    { max: 92, retention: 400 },
  ],
])('the refusal %s is shown in words and no figure is drawn', async (code, text, status, params) => {
  fake({ 'POST /api/workspaces/1/adoption/report': { status, body: { error: 'x', code, params } } })
  open()
  expect(await screen.findByText(text)).toBeTruthy()
  expect(screen.queryByText('Members', { selector: 'dt' })).toBeNull()
})

test('a failed read is shown as a message', async () => {
  fake({ 'POST /api/workspaces/1/adoption/report': { status: 500, body: { error: 'x', code: 'internal' } } })
  open()
  await waitFor(() => expect(document.querySelectorAll('.ui-notice').length).toBeGreaterThan(0))
  expect(screen.queryByText('Members', { selector: 'dt' })).toBeNull()
})

test('the screen is in Portuguese for a Portuguese reader', async () => {
  fake(route())
  await act(() => setPreferences({ user: 'pt-BR' }))
  open()
  expect(await screen.findByRole('heading', { name: 'Adoção', level: 1 })).toBeTruthy()
  expect((await screen.findAllByText('Menos de 5')).length).toBeGreaterThan(0)
  expect(screen.getAllByText('Estimativa, não medido').length).toBeGreaterThan(0)
  expect(screen.getByText('Cerca de 6.000 minutos')).toBeTruthy()
})

test('a member is sent away from the adoption page and nothing about it is requested', async () => {
  const calls = fakeFetch(route())
  window.history.replaceState(null, '', '/w/1/admin/adoption')
  render(<SettingsPage me={me} workspace={member} tab="adoption" />)
  await waitFor(() => expect(window.location.pathname).toBe('/w/1/settings/profile'))
  expect(screen.queryByRole('link', { name: 'Adoption' })).toBeNull()
  expect(calls.filter((c) => c.path.includes('adoption'))).toEqual([])
})

function stubDownload() {
  const create = vi.fn(() => 'blob:adoption-test')
  const revoke = vi.fn()
  vi.stubGlobal(
    'URL',
    class extends URL {
      static createObjectURL = create
      static revokeObjectURL = revoke
    },
  )
  const names: string[] = []
  const click = vi.spyOn(HTMLAnchorElement.prototype, 'click').mockImplementation(function (this: HTMLAnchorElement) {
    names.push(this.download)
  })
  return { create, names, click }
}

const exportRoute = (disposition: string) => ({
  'POST /api/workspaces/1/adoption/report/export': { body: report, headers: { 'Content-Disposition': disposition } },
})

test('Download CSV asks for the shown period and saves the file under the server’s name', async () => {
  const download = stubDownload()
  const calls = fake({
    ...route(),
    ...exportRoute('attachment; filename=adoption-report-2026-11-22_2026-12-21.csv'),
  })
  open()
  await screen.findByText('Members', { selector: 'dt' })
  fireEvent.click(screen.getByRole('button', { name: 'Download CSV' }))
  await waitFor(() => expect(download.names).toEqual(['adoption-report-2026-11-22_2026-12-21.csv']))
  expect(calls.map((c) => c.path)).toEqual([
    '/api/workspaces/1/adoption/report',
    '/api/workspaces/1/adoption/report/export',
  ])
  expect(calls[1].body).toEqual({ format: 'csv' })
  expect(download.create).toHaveBeenCalledTimes(1)
  expect(screen.getByText(/Each download is recorded in the audit log/)).toBeTruthy()
})

test('Download JSON after the 90-day choice asks for the same days the page shows', async () => {
  const download = stubDownload()
  const calls = fake({ ...route(), ...exportRoute('attachment; filename=adoption-report-2026-09-23_2026-12-21.json') })
  open()
  await screen.findByText('Members', { selector: 'dt' })
  fireEvent.change(screen.getByRole('combobox', { name: 'Period' }), { target: { value: '90' } })
  await waitFor(() => expect(calls.length).toBe(2))
  await screen.findByText('Members', { selector: 'dt' })
  fireEvent.click(screen.getByRole('button', { name: 'Download JSON' }))
  await waitFor(() => expect(download.names).toEqual(['adoption-report-2026-09-23_2026-12-21.json']))
  expect(calls[2].path).toBe('/api/workspaces/1/adoption/report/export')
  expect(calls[2].body).toEqual({ from: '2026-09-23', format: 'json' })
})

test('a refused download says why and saves nothing', async () => {
  const download = stubDownload()
  fake({
    ...route(),
    'POST /api/workspaces/1/adoption/report/export': {
      status: 403,
      body: { error: 'only a workspace admin can do this', code: 'admin_only' },
    },
  })
  open()
  await screen.findByText('Members', { selector: 'dt' })
  fireEvent.click(screen.getByRole('button', { name: 'Download CSV' }))
  expect(await screen.findByText('Only a workspace admin can do this.')).toBeTruthy()
  expect(download.create).not.toHaveBeenCalled()
  expect(download.names).toEqual([])
})
