// @vitest-environment jsdom

import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { afterEach, expect, test, vi } from 'vitest'
import type { CapacityReport, CapacityRestoreDrill, LoadReport, Me, Workspace } from '../api'
import { type Clock, ClockContext } from '../clock'
import { setPreferences } from '../i18n'
import { resetSession } from '../session'
import { fakeFetch } from '../test/fakes'
import { backup, loadNow, loadReport, queue, route } from './capacityLoadFixtures'
import { SettingsPage } from './SettingsPage'

const me: Me = {
  user: { id: 1, email: 'owner@example.com', name: 'Owner' },
  workspaces: [],
  can_create_workspace: false,
  has_password: true,
  password_login: true,
  is_operator: true,
}
const admin: Workspace = { id: 1, name: 'Home', role: 'admin' }
const member: Workspace = { id: 1, name: 'Home', role: 'member' }
const path = '/api/workspaces/1/capacity'
const loadPath = `${path}/load`
const unavailable = { state: 'unavailable', bytes: null, count: null, measured_at: null } as const
const notMeasured = { state: 'not_measured', bytes: null, count: null, measured_at: null } as const

const disk: CapacityReport = {
  warning_percent: 10,
  filesystem: { total: unavailable, used: unavailable, free: unavailable, available: unavailable, low_space: false },
  library: {
    scope: 'workspace',
    versioned: unavailable,
    unversioned: unavailable,
    photos: unavailable,
    total: unavailable,
  },
  host: {
    report: { state: 'missing', collected_at: null },
    update_archives: notMeasured,
    unfinished_archives: notMeasured,
    archive_filesystem: { total: notMeasured, available: notMeasured, low_space: false },
    images: notMeasured,
    backup_host: notMeasured,
    restore_drill: {
      state: 'missing',
      collected_at: null,
      result: null,
      duration_ms: null,
      snapshot_age_seconds: null,
      bytes: null,
    },
  },
}

afterEach(() => {
  cleanup()
  resetSession()
  window.localStorage.clear()
  setPreferences({ user: null })
  vi.unstubAllGlobals()
})

function manualClock(start: number) {
  let now = start
  let timers: { due: number; run: () => void }[] = []
  const clock: Clock = {
    now: () => now,
    after: (ms, run) => {
      const timer = { due: now + ms, run }
      timers.push(timer)
      return () => {
        timers = timers.filter((x) => x !== timer)
      }
    },
  }
  const advance = (ms: number) => {
    now += ms
    const due = timers.filter((x) => x.due <= now)
    timers = timers.filter((x) => x.due > now)
    for (const x of due) x.run()
  }
  return { clock, advance }
}

function show(
  body: LoadReport,
  clock: Clock = manualClock(Date.parse(loadNow) + 1000).clock,
  drill: CapacityRestoreDrill = disk.host.restore_drill,
) {
  const calls = fakeFetch({
    [`GET ${path}`]: { body: { ...disk, host: { ...disk.host, restore_drill: drill } } },
    [`GET ${loadPath}`]: { body },
  })
  render(
    <ClockContext.Provider value={clock}>
      <SettingsPage me={me} workspace={admin} area="server" tab="capacity" />
    </ClockContext.Provider>,
  )
  return calls
}

const panel = (title: string) => {
  const section = screen.getByRole('heading', { name: title }).closest('section')
  if (!section) throw new Error(`no section ${title}`)
  return within(section)
}

const value = (p: ReturnType<typeof panel>, label: string) => p.getAllByText(label)[0].nextElementSibling?.textContent

test('the load panel shows counts, the rate, busy errors and the areas with their latency', async () => {
  show(loadReport({ classes: { informational: 0, success: 98, redirect: 0, client_error: 0, server_error: 2 } }))
  await screen.findByRole('heading', { name: 'Load' })
  const load = panel('Load')
  const facts = load.getAllByText('Requests')[0]
  expect(facts.nextElementSibling?.textContent).toBe('100')
  expect(value(load, 'Request rate')).toBe('0.08 per second')
  expect(value(load, 'In flight now')).toBe('3')
  expect(value(load, 'Database busy errors')).toBe('2')
  expect(value(load, 'Server errors')).toBe('2')
  expect(load.getByText(/^Counting since /)).toBeTruthy()
  const areas = load.getAllByRole('listitem')
  expect(areas.map((li) => li.querySelector('code')?.textContent)).toEqual(['me', 'tokens'])
  expect(within(areas[1]).getByText('Latency').nextElementSibling?.textContent).toBe('95% within 5ms')
  expect(within(areas[1]).getByText('Average').nextElementSibling?.textContent).toBe('8ms')
  expect(load.queryByText('Old')).toBeNull()
})

test('a group whose slowest requests passed the last bound says over the bound', async () => {
  const slow = route('GET /api/workspaces/{workspace}/audit', 10, {
    latency_millis: [
      { up_to_millis: 5, count: 0 },
      { up_to_millis: 10000, count: 1 },
      { up_to_millis: null, count: 9 },
    ],
  })
  show(loadReport({ routes: [slow], requests: 10 }))
  await screen.findByRole('heading', { name: 'Load' })
  expect(value(panel('Load'), 'Latency')).toBe('95% over 10,000ms')
})

test('a server with no requests yet says so', async () => {
  show(loadReport({ routes: [], requests: 0 }))
  await screen.findByRole('heading', { name: 'Load' })
  expect(panel('Load').getByText('No requests yet.')).toBeTruthy()
})

test('queues show depth and the oldest wait per queue and per busy job kind, and hide idle kinds', async () => {
  show(loadReport())
  await screen.findByRole('heading', { name: 'Queues' })
  const queues = panel('Queues')
  const events = queues.getByText('Integration events').closest('li') as HTMLElement
  expect(within(events).getByText('Waiting').nextElementSibling?.textContent).toBe('7')
  expect(within(events).getByText('Overdue').nextElementSibling?.textContent).toBe('2')
  expect(within(events).getByText('Oldest wait').nextElementSibling?.textContent).toBe('10m 0s')
  const job = queues.getByText('card.due-reminder').closest('li') as HTMLElement
  expect(within(job).getByText('Waiting').nextElementSibling?.textContent).toBe('12')
  expect(within(job).getByText('Oldest wait').nextElementSibling?.textContent).toBe('1m 30s')
  expect(queues.queryByText('idle.kind')).toBeNull()
})

test('a queue with nothing overdue says none overdue instead of a zero wait', async () => {
  show(loadReport())
  await screen.findByRole('heading', { name: 'Queues' })
  const queues = panel('Queues')
  for (const name of ['Effects of app actions', 'Integration messages']) {
    const li = queues.getByText(name).closest('li') as HTMLElement
    expect(within(li).getByText('Oldest wait').nextElementSibling?.textContent).toBe('None overdue')
  }
  const job = queues.getByText('card.due-reminder').closest('li') as HTMLElement
  expect(within(job).getByText('Oldest wait').nextElementSibling?.textContent).not.toBe('None overdue')
  expect(queues.queryByText('0s')).toBeNull()
})

test('a queue read up to its limit says at least for what was capped, and not for what was counted whole', async () => {
  const report = loadReport()
  const queues = report.gauges.queues
  if (!queues) throw new Error('fixture has queues')
  show({
    ...report,
    gauges: {
      ...report.gauges,
      queues: {
        ...queues,
        app_effects: queue({ pending: 10001, running: 3, overdue: 9000, oldest_due_seconds: 70, truncated: true }),
      },
    },
  })
  await screen.findByRole('heading', { name: 'Queues' })
  const queuesPanel = panel('Queues')
  const effects = queuesPanel.getByText('Effects of app actions').closest('li') as HTMLElement
  expect(within(effects).getByText('Waiting').nextElementSibling?.textContent).toBe('at least 10,001')
  expect(within(effects).getByText('Running').nextElementSibling?.textContent).toBe('3')
  expect(within(effects).getByText('Overdue').nextElementSibling?.textContent).toBe('at least 9,000')
  expect(within(effects).getByText('Oldest wait').nextElementSibling?.textContent).toBe('1m 10s')
  expect(queuesPanel.getByText(/lower bounds/)).toBeTruthy()
})

test('job kinds read up to their limit say at least too', async () => {
  const report = loadReport()
  const queues = report.gauges.queues
  if (!queues) throw new Error('fixture has queues')
  show({ ...report, gauges: { ...report.gauges, queues: { ...queues, jobs_truncated: true } } })
  await screen.findByRole('heading', { name: 'Queues' })
  const job = panel('Queues').getByText('card.due-reminder').closest('li') as HTMLElement
  expect(within(job).getByText('Waiting').nextElementSibling?.textContent).toBe('at least 12')
  expect(within(job).getByText('Running').nextElementSibling?.textContent).toBe('1')
  expect(within(job).getByText('Overdue').nextElementSibling?.textContent).toBe('at least 4')
})

test('queues that could not be read are not shown as empty', async () => {
  const report = loadReport()
  show({ ...report, gauges: { ...report.gauges, queues: null } })
  await screen.findByRole('heading', { name: 'Queues' })
  const queues = panel('Queues')
  expect(queues.getByText(/couldn’t read its queues/)).toBeTruthy()
  expect(queues.queryByText('Waiting')).toBeNull()
  expect(queues.queryByText('0')).toBeNull()
})

test('chats show turns, streams and refused streams against their caps', async () => {
  show(loadReport())
  await screen.findByRole('heading', { name: 'Chats' })
  const chats = panel('Chats')
  expect(value(chats, 'Replies running')).toBe('2')
  expect(value(chats, 'Replies queued')).toBe('1')
  expect(value(chats, 'Coding agent replies running')).toBe('1 of 8')
  expect(value(chats, 'Most replies by one person')).toBe('1 of 3')
  expect(value(chats, 'Agent browsers running')).toBe('1 of 4')
  expect(value(chats, 'Live streams open')).toBe('9')
  expect(value(chats, 'Streams refused')).toBe('6')
  expect(value(chats, 'Streams allowed per person')).toBe('16')
})

test('a gauge the server could not read says not available and never zero', async () => {
  const report = loadReport()
  show({ ...report, gauges: { ...report.gauges, turns: null, cli_turns: null, browsers: null, streams: null } })
  await screen.findByRole('heading', { name: 'Chats' })
  const chats = panel('Chats')
  for (const label of [
    'Replies running',
    'Replies queued',
    'Coding agent replies running',
    'Coding agent replies waiting',
    'Agent browsers running',
    'Live streams open',
    'Streams refused',
  ]) {
    expect(value(chats, label)).toBe('Not available')
  }
})

test('recovery shows the last backup, its duration and size, the loss window and the next attempt', async () => {
  show(loadReport())
  await screen.findByRole('heading', { name: 'Recovery' })
  const recovery = panel('Recovery')
  expect(value(recovery, 'Backup status')).toBe('Up to date')
  expect(value(recovery, 'Last successful backup')).toMatch(/\(6h 0m ago\)$/)
  expect(value(recovery, 'Last backup took')).toBe('1m 30s')
  expect(value(recovery, 'Size of the last backup')).toBe('5 MB')
  expect(value(recovery, 'Added by the last backup')).toBe('1 MB')
  expect(value(recovery, 'Worst-case loss window')).toBe('25h 1m')
  expect(value(recovery, 'Next attempt')).toMatch(/\(in 19h 0m\)$/)
})

const passedDrill: CapacityRestoreDrill = {
  state: 'current',
  collected_at: '2026-12-20T03:00:00Z',
  result: 'passed',
  duration_ms: 125000,
  snapshot_age_seconds: 3600,
  bytes: 5000000,
}

test('recovery says no drill was recorded when the host has no drill report', async () => {
  show(loadReport())
  await screen.findByRole('heading', { name: 'Recovery' })
  expect(value(panel('Recovery'), 'Last restore drill')).toBe('No drill recorded')
})

test('recovery shows the last drill with its time, total duration and result', async () => {
  show(loadReport(), undefined, passedDrill)
  await screen.findByRole('heading', { name: 'Recovery' })
  const drill = value(panel('Recovery'), 'Last restore drill')
  expect(drill).toMatch(/^Passed /)
  expect(drill).toMatch(/, took 2m 5s$/)
})

test('a failed drill is shown as its failure and an old one is marked old', async () => {
  show(loadReport(), undefined, { ...passedDrill, state: 'stale', result: 'verify_failed' })
  await screen.findByRole('heading', { name: 'Recovery' })
  const drill = value(panel('Recovery'), 'Last restore drill')
  expect(drill).toMatch(/^Check failed /)
  expect(drill).toMatch(/Old$/)
})

test('an unusable drill report is said to be unusable and never shown as a result', async () => {
  show(loadReport(), undefined, {
    state: 'invalid',
    collected_at: null,
    result: null,
    duration_ms: null,
    snapshot_age_seconds: null,
    bytes: null,
  })
  await screen.findByRole('heading', { name: 'Recovery' })
  expect(value(panel('Recovery'), 'Last restore drill')).toBe('The drill report can’t be used')
})

test('a backup that is late says by how much, and unknown figures are not zero', async () => {
  const report = loadReport()
  show({
    ...report,
    gauges: {
      ...report.gauges,
      backup: backup({
        health: 'late',
        due_in_seconds: -3600,
        last_duration_seconds: null,
        last_bytes: null,
        last_added_bytes: null,
      }),
    },
  })
  await screen.findByRole('heading', { name: 'Recovery' })
  const recovery = panel('Recovery')
  expect(value(recovery, 'Backup status')).toBe('Late')
  expect(value(recovery, 'Next attempt')).toBe('Late by 1h 0m')
  for (const label of ['Last backup took', 'Size of the last backup', 'Added by the last backup']) {
    expect(value(recovery, label)).toBe('Not available')
  }
})

test('before a first backup there is no last success and no loss window, only not available', async () => {
  const report = loadReport()
  show({
    ...report,
    gauges: {
      ...report.gauges,
      backup: backup({
        health: 'none',
        interval_seconds: null,
        retry_window_seconds: null,
        last_success_age_seconds: null,
        due_in_seconds: null,
        last_duration_seconds: null,
        last_bytes: null,
        last_added_bytes: null,
        worst_case_loss_seconds: null,
      }),
    },
  })
  await screen.findByRole('heading', { name: 'Recovery' })
  const recovery = panel('Recovery')
  expect(recovery.getByText(/No backup schedule has reported yet/)).toBeTruthy()
  for (const label of ['Last successful backup', 'Worst-case loss window', 'Next attempt']) {
    expect(value(recovery, label)).toBe('Not available')
  }
})

test('a loss window worked out without the last backup’s duration says at least', async () => {
  const report = loadReport()
  show({
    ...report,
    gauges: { ...report.gauges, backup: backup({ last_duration_seconds: null, worst_case_loss_seconds: 3600 }) },
  })
  await screen.findByRole('heading', { name: 'Recovery' })
  const recovery = panel('Recovery')
  expect(value(recovery, 'Worst-case loss window')).toBe('at least 1h 0m')
  expect(value(recovery, 'Last backup took')).toBe('Not available')
})

test('a loss window with a known duration is shown whole', async () => {
  show(loadReport())
  await screen.findByRole('heading', { name: 'Recovery' })
  expect(value(panel('Recovery'), 'Worst-case loss window')).not.toMatch(/at least/)
})

test.each([
  ['failing', 'Failing'],
  ['incomplete', 'Without the removals log'],
  ['pending', 'Waiting for the first backup'],
  ['none', 'No schedule'],
  ['something-new', 'Not available'],
])('the backup status %s is shown as %s', async (health, text) => {
  const report = loadReport()
  show({ ...report, gauges: { ...report.gauges, backup: backup({ health }) } })
  await screen.findByRole('heading', { name: 'Recovery' })
  expect(value(panel('Recovery'), 'Backup status')).toBe(text)
})

test('a server counted for under a second has no request rate yet, and it is not zero', async () => {
  show(loadReport({ since: loadNow }))
  await screen.findByRole('heading', { name: 'Load' })
  expect(value(panel('Load'), 'Request rate')).toBe('Not available')
})

test('a backup status that could not be read shows no figure', async () => {
  const report = loadReport()
  show({ ...report, gauges: { ...report.gauges, backup: null } })
  await screen.findByRole('heading', { name: 'Recovery' })
  const recovery = panel('Recovery')
  expect(recovery.getByText(/couldn’t read the backup status/)).toBeTruthy()
  expect(recovery.queryByText('Worst-case loss window')).toBeNull()
})

test('an answer is marked old five minutes after the page got it, on every panel, and refresh asks again', async () => {
  const { clock, advance } = manualClock(Date.parse(loadNow) + 5 * 60e3)
  const calls = show(loadReport(), clock)
  await screen.findByRole('heading', { name: 'Load' })
  act(() => advance(5 * 60e3))
  expect(screen.queryByText('These figures are old')).toBeNull()
  expect(screen.queryAllByText('Old')).toHaveLength(0)

  act(() => advance(1))
  expect(await screen.findByText('These figures are old')).toBeTruthy()
  expect(value(panel('Chats'), 'Replies running')).toBe('2, Old')
  expect(value(panel('Recovery'), 'Last backup took')).toMatch(/Old$/)
  const events = panel('Queues').getByText('Integration events').closest('li') as HTMLElement
  expect(within(events).getByText('Waiting').nextElementSibling?.textContent).toBe('7, Old')
  expect(value(panel('Load'), 'Requests')).toBe('100, Old')
  expect(calls.filter((c) => c.path === loadPath)).toHaveLength(1)

  const refresh = screen.getByRole('button', { name: 'Refresh' })
  await waitFor(() => expect((refresh as HTMLButtonElement).disabled).toBe(false))
  fireEvent.click(refresh)
  await waitFor(() => expect(calls.filter((c) => c.path === loadPath)).toHaveLength(2))
  expect(calls.filter((c) => c.path === path)).toHaveLength(2)
  await waitFor(() => expect(screen.queryByText('These figures are old')).toBeNull())
  expect(screen.queryAllByText('Old')).toHaveLength(0)
})

test('a server clock years apart from the browser’s does not make a fresh answer old', async () => {
  const { clock } = manualClock(Date.parse(loadNow) + 3 * 365 * 86400e3)
  show(loadReport(), clock)
  await screen.findByRole('heading', { name: 'Load' })
  expect(screen.queryByText('These figures are old')).toBeNull()
  expect(screen.queryAllByText('Old')).toHaveLength(0)
  expect(value(panel('Chats'), 'Replies running')).toBe('2')
})

test('a server clock far ahead of the browser’s does not keep an answer fresh either', async () => {
  const { clock, advance } = manualClock(Date.parse(loadNow) - 3 * 365 * 86400e3)
  show(loadReport(), clock)
  await screen.findByRole('heading', { name: 'Load' })
  act(() => advance(5 * 60e3 + 1))
  expect(await screen.findByText('These figures are old')).toBeTruthy()
})

const refusedLabels: [string, string, RegExp][] = [
  ['csrf', 'Blocked by the request check', /cross-site request guard refused/],
  ['account', 'Signed in as another account', /isn’t the account the page expects/],
  ['gateway', 'Published pages', /gateway answered itself/],
  ['unmatched', 'No route', /no route claimed/],
]

test.each(refusedLabels)(
  'the %s label is shown apart as “%s”, with its explanation, and not as an area',
  async (label, name, text) => {
    show(loadReport({ routes: [route('GET /api/me', 60), route(label, 4)] }))
    await screen.findByRole('heading', { name: 'Load' })
    const load = panel('Load')
    expect(load.getByRole('heading', { name: 'Refused before the API' })).toBeTruthy()
    const row = load.getByText(name).closest('li') as HTMLElement
    expect(within(row).getByText('Requests').nextElementSibling?.textContent).toBe('4')
    expect(within(row).getByText(text)).toBeTruthy()
    expect(load.queryByText(label)).toBeNull()
    expect(load.getAllByRole('listitem').filter((li) => li.querySelector('code')?.textContent === label)).toEqual([])
  },
)

test('refused labels are not cut with the busiest areas and an area of the same name is not merged with them', async () => {
  const areas = Array.from({ length: 9 }, (_, i) => route(`GET /api/workspaces/{workspace}/area${i}`, 100 - i))
  show(
    loadReport({
      routes: [...areas, route('GET /api/workspaces/{workspace}/csrf', 150), route('csrf', 1), route('mystery', 2)],
      requests: 1000,
    }),
  )
  await screen.findByRole('heading', { name: 'Load' })
  const load = panel('Load')
  expect(load.getByText('More areas not shown: 2.')).toBeTruthy()
  const refused = load.getByText('Blocked by the request check').closest('li') as HTMLElement
  expect(within(refused).getByText('Requests').nextElementSibling?.textContent).toBe('1')
  const unknown = load.getByText('mystery').closest('li') as HTMLElement
  expect(within(unknown).getByText('Requests').nextElementSibling?.textContent).toBe('2')
  const named = load.getAllByRole('listitem').map((li) => li.querySelector('code')?.textContent)
  expect(named).not.toContain('area8')
  expect(named).toContain('csrf')
})

test('with nothing refused there is no refused list', async () => {
  show(loadReport())
  await screen.findByRole('heading', { name: 'Load' })
  expect(screen.queryByRole('heading', { name: 'Refused before the API' })).toBeNull()
})

test('a failed load keeps the disk figures and shows the error without any load figure', async () => {
  fakeFetch({
    [`GET ${path}`]: { body: disk },
    [`GET ${loadPath}`]: { status: 500, body: { error: 'the server failed', code: 'internal' } },
  })
  render(<SettingsPage me={me} workspace={admin} area="server" tab="capacity" />)
  expect(await screen.findByRole('alert')).toBeTruthy()
  expect(screen.getByRole('heading', { name: 'Data disk' })).toBeTruthy()
  expect(screen.queryByRole('heading', { name: 'Load' })).toBeNull()
  expect(screen.queryByRole('heading', { name: 'Recovery' })).toBeNull()
})

test('only the operator asks for the load figures', async () => {
  const calls = fakeFetch({})
  render(<SettingsPage me={me} workspace={member} area="server" tab="capacity" />)
  await screen.findByRole('heading', { name: 'Profile', level: 1 })
  cleanup()
  render(<SettingsPage me={{ ...me, is_operator: false }} workspace={admin} area="server" tab="capacity" />)
  await screen.findByRole('heading', { name: 'Profile', level: 1 })
  expect(screen.queryByRole('link', { name: 'Capacity' })).toBeNull()
  expect(calls.filter((c) => c.path === loadPath)).toEqual([])
})
