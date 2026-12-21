// @vitest-environment jsdom

import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { afterEach, expect, test, vi } from 'vitest'
import type { CapacityFigure, CapacityHost, CapacityReport, CapacityRestoreDrill, Me, Workspace } from '../api'
import { type Clock, ClockContext } from '../clock'
import { setPreferences } from '../i18n'
import { forgetLogin, rememberLogin } from '../offline/pendingSignOut'
import { beginSession, endSession, resetSession } from '../session'
import { fakeFetch } from '../test/fakes'
import { loadReport } from './capacityLoadFixtures'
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
const at = '2026-12-10T08:30:00Z'

afterEach(() => {
  cleanup()
  resetSession()
  forgetLogin(1, 'first')
  window.localStorage.clear()
  setPreferences({ user: null })
  vi.unstubAllGlobals()
})

const measured = (bytes: number): CapacityFigure => ({ state: 'measured', bytes, count: null, measured_at: at })
const unavailable: CapacityFigure = { state: 'unavailable', bytes: null, count: null, measured_at: null }
const notMeasured: CapacityFigure = { state: 'not_measured', bytes: null, count: null, measured_at: null }

const noDrill: CapacityRestoreDrill = {
  state: 'missing',
  collected_at: null,
  result: null,
  duration_ms: null,
  snapshot_age_seconds: null,
  bytes: null,
}

const noReport: CapacityHost = {
  report: { state: 'missing', collected_at: null },
  update_archives: notMeasured,
  unfinished_archives: notMeasured,
  archive_filesystem: { total: notMeasured, available: notMeasured, low_space: false },
  images: notMeasured,
  backup_host: notMeasured,
  restore_drill: noDrill,
}

function report(over: Partial<CapacityReport> = {}): CapacityReport {
  return {
    warning_percent: 10,
    filesystem: {
      total: measured(100e9),
      used: measured(60e9),
      free: measured(40e9),
      available: measured(30e9),
      low_space: false,
    },
    library: {
      scope: 'workspace',
      versioned: measured(2e6),
      unversioned: measured(5e6),
      photos: measured(1e6),
      total: measured(8e6),
    },
    host: noReport,
    ...over,
  }
}

const panel = (title: string) => {
  const section = screen.getByRole('heading', { name: title }).closest('section')
  if (!section) throw new Error(`no section ${title}`)
  return within(section)
}

function show(body: CapacityReport, clock: Clock = manualClock(Date.parse(collectedAt) + 60e3).clock) {
  const calls = fakeFetch({ [`GET ${path}`]: { body }, [`GET ${loadPath}`]: { body: loadReport() } })
  render(
    <ClockContext.Provider value={clock}>
      <SettingsPage me={me} workspace={admin} area="server" tab="capacity" />
    </ClockContext.Provider>,
  )
  return calls
}

test('the operator sees the data disk, the workspace storage and what is not measured yet', async () => {
  show(report())
  expect(await screen.findByRole('heading', { name: 'Data disk' })).toBeTruthy()
  const disk = panel('Data disk')
  expect(disk.getByText('Available to the server').nextElementSibling?.textContent).toMatch(/^30 GB/)
  expect(disk.getByText('Free').nextElementSibling?.textContent).toMatch(/^40 GB/)
  expect(disk.getByText('Used').nextElementSibling?.textContent).toMatch(/^60 GB/)
  expect(disk.getByText('Total').nextElementSibling?.textContent).toMatch(/^100 GB/)
  expect(disk.getByText(/^Measured /)).toBeTruthy()
  expect(screen.queryByText('Low disk space')).toBeNull()

  const library = panel('Storage in this workspace')
  expect(library.getByText('Files with history').nextElementSibling?.textContent).toBe('2 MB')
  expect(library.getByText('Files without history').nextElementSibling?.textContent).toBe('5 MB')
  expect(library.getByText('App photos').nextElementSibling?.textContent).toBe('1 MB')
  expect(library.getByText('Total').nextElementSibling?.textContent).toBe('8 MB')

  const host = panel('Updates, images and backups')
  for (const name of ['Update archives', 'Images', 'Backup host']) {
    expect(host.getByText(name).nextElementSibling?.textContent).toBe('Not measured yet')
  }
})

test('low available space shows the warning with the numbers and the threshold', async () => {
  const r = report()
  show({
    ...r,
    filesystem: { ...r.filesystem, available: measured(9e9), low_space: true },
  })
  const warning = await screen.findByText('Low disk space')
  const text = warning.closest('[role="status"]')?.textContent ?? ''
  expect(text).toContain('Only 9 GB (9%) of 100 GB is available to the server.')
  expect(text).toContain('10% or less')
  expect(text).toContain('doesn’t predict')
})

test('a disk that could not be measured shows no figure, no warning and no healthy claim', async () => {
  const r = report()
  show({
    ...r,
    filesystem: { total: unavailable, used: unavailable, free: unavailable, available: unavailable, low_space: false },
  })
  expect(await screen.findByText(/couldn’t measure its data disk/)).toBeTruthy()
  const disk = panel('Data disk')
  expect(disk.queryByText('Available to the server')).toBeNull()
  expect(disk.queryByRole('progressbar')).toBeNull()
  expect(screen.queryByText('Low disk space')).toBeNull()
  expect(screen.queryByText(/healthy/i)?.textContent ?? '').toContain('doesn’t mean the disk is healthy')
})

test('without the available figure the other figures stay and the warning cannot be checked', async () => {
  const r = report()
  show({ ...r, filesystem: { ...r.filesystem, available: unavailable } })
  expect(await screen.findByText(/can’t be checked/)).toBeTruthy()
  const disk = panel('Data disk')
  expect(disk.getByText('Available to the server').nextElementSibling?.textContent).toBe('Not available')
  expect(disk.getByText('Total').nextElementSibling?.textContent).toMatch(/^100 GB/)
  expect(screen.queryByText('Low disk space')).toBeNull()
})

test('a category of the workspace that failed says not available, never zero', async () => {
  const r = report()
  show({ ...r, library: { ...r.library, versioned: unavailable, unversioned: unavailable, total: unavailable } })
  await screen.findByRole('heading', { name: 'Storage in this workspace' })
  const library = panel('Storage in this workspace')
  for (const name of ['Files with history', 'Files without history', 'Total']) {
    expect(library.getByText(name).nextElementSibling?.textContent).toBe('Not available')
  }
  expect(library.getByText('App photos').nextElementSibling?.textContent).toBe('1 MB')
})

test('refresh asks again and shows the new figures, and an error replaces them', async () => {
  let n = 0
  const calls = fakeFetch({
    [`GET ${loadPath}`]: { body: loadReport() },
    [`GET ${path}`]: () => {
      n += 1
      if (n === 3) return { status: 500, body: { error: 'the server failed', code: 'internal' } }
      const r = report()
      return { body: { ...r, filesystem: { ...r.filesystem, available: measured(n === 1 ? 30e9 : 20e9) } } }
    },
  })
  render(<SettingsPage me={me} workspace={admin} area="server" tab="capacity" />)
  await screen.findByText('30 GB', { exact: false })
  const refresh = screen.getByRole('button', { name: 'Refresh' })
  await waitFor(() => expect((refresh as HTMLButtonElement).disabled).toBe(false))
  fireEvent.click(refresh)
  await waitFor(() =>
    expect(panel('Data disk').getByText('Available to the server').nextElementSibling?.textContent).toMatch(/^20 GB/),
  )
  await waitFor(() => expect((refresh as HTMLButtonElement).disabled).toBe(false))
  fireEvent.click(refresh)
  expect(await screen.findByRole('alert')).toBeTruthy()
  expect(screen.queryByRole('heading', { name: 'Data disk' })).toBeNull()
  expect(calls.filter((c) => c.path === path)).toHaveLength(3)
})

test('members and admins who don’t run the server neither see the page nor ask for it', async () => {
  const calls = fakeFetch({})
  render(<SettingsPage me={me} workspace={member} area="server" tab="capacity" />)
  await screen.findByRole('heading', { name: 'Profile', level: 1 })
  cleanup()
  render(<SettingsPage me={{ ...me, is_operator: false }} workspace={admin} area="server" tab="capacity" />)
  await screen.findByRole('heading', { name: 'Profile', level: 1 })
  expect(screen.queryByRole('link', { name: 'Capacity' })).toBeNull()
  expect(calls.filter((c) => c.path === path)).toEqual([])
})

test('refresh is off while a measurement is on its way, so it asks once', async () => {
  let release: () => void = () => {}
  const held = new Promise<void>((resolve) => {
    release = resolve
  })
  let n = 0
  const calls = fakeFetch({
    [`GET ${loadPath}`]: { body: loadReport() },
    [`GET ${path}`]: async () => {
      n += 1
      if (n === 2) await held
      return { body: report() }
    },
  })
  render(<SettingsPage me={me} workspace={admin} area="server" tab="capacity" />)
  const refresh = (await screen.findByRole('button', { name: 'Refresh' })) as HTMLButtonElement
  await waitFor(() => expect(refresh.disabled).toBe(false))
  fireEvent.click(refresh)
  await waitFor(() => expect(refresh.disabled).toBe(true))
  fireEvent.click(refresh)
  expect(calls.filter((c) => c.path === path)).toHaveLength(2)
  release()
  await waitFor(() => expect(refresh.disabled).toBe(false))
  expect(calls.filter((c) => c.path === path)).toHaveLength(2)
})

const withAvailable = (gb: number) => {
  const r = report()
  return { ...r, filesystem: { ...r.filesystem, available: measured(gb * 1e9) } }
}

const changes: Record<string, () => void> = {
  'the person signs out': () => endSession(),
  'another account signs in from another tab': () => {
    endSession()
    beginSession(2)
    rememberLogin(2, 'other', Date.now() + 1000)
  },
  'a newer login of the same account starts': () => rememberLogin(1, 'newer', Date.now() + 1000),
}

for (const [what, change] of Object.entries(changes)) {
  test(`a held answer is dropped when ${what}, and the next login’s own refresh still works`, async () => {
    beginSession(1)
    rememberLogin(1, 'first')
    let release: () => void = () => {}
    const held = new Promise<void>((resolve) => {
      release = resolve
    })
    let n = 0
    fakeFetch({
      [`GET ${loadPath}`]: { body: loadReport() },
      [`GET ${path}`]: async () => {
        n += 1
        if (n === 1) {
          await held
          return { body: withAvailable(11) }
        }
        return { body: withAvailable(22) }
      },
    })
    render(<SettingsPage me={me} workspace={admin} area="server" tab="capacity" />)
    const refresh = (await screen.findByRole('button', { name: 'Refresh' })) as HTMLButtonElement
    await waitFor(() => expect(n).toBe(1))
    change()
    release()
    await waitFor(() => expect(refresh.disabled).toBe(false))
    expect(screen.queryByRole('heading', { name: 'Data disk' })).toBeNull()
    expect(screen.queryByText(/11 GB/)).toBeNull()
    expect(screen.queryByRole('alert')).toBeNull()

    fireEvent.click(refresh)
    await screen.findByRole('heading', { name: 'Data disk' })
    expect(panel('Data disk').getByText('Available to the server').nextElementSibling?.textContent).toMatch(/^22 GB/)
    expect(n).toBe(2)
  })
}

const collectedAt = '2026-12-10T08:20:00Z'
const hostFigure = (
  bytes: number,
  count: number | null,
  state: CapacityFigure['state'] = 'measured',
): CapacityFigure => ({
  state,
  bytes,
  count,
  measured_at: collectedAt,
})

function hostWith(
  state: CapacityHost['report']['state'],
  figureState: CapacityFigure['state'],
  low = false,
): CapacityHost {
  return {
    report: { state, collected_at: collectedAt },
    update_archives: hostFigure(3000, 3, figureState),
    unfinished_archives: hostFigure(0, 0, figureState),
    archive_filesystem: {
      total: hostFigure(1000e9, null, figureState),
      available: hostFigure(low ? 80e9 : 500e9, null, figureState),
      low_space: low,
    },
    images: hostFigure(4186e6, null, figureState),
    backup_host: notMeasured,
    restore_drill: noDrill,
  }
}

test('a current host report shows archives as logical size and count, images as one figure and the report time', async () => {
  show(report({ host: hostWith('current', 'measured') }))
  await screen.findByRole('heading', { name: 'Updates, images and backups' })
  const host = panel('Updates, images and backups')
  expect(host.getByText('Update archives').nextElementSibling?.textContent).toBe('3 archives, 3 kB')
  expect(host.getByText('Images').nextElementSibling?.textContent).toBe('4.2 GB')
  expect(host.getByText('Backup host').nextElementSibling?.textContent).toBe('Not measured yet')
  expect(host.queryByText('Unfinished archives')).toBeNull()
  expect(host.getByText(/^Host report from /)).toBeTruthy()
  expect(host.getByText(/isn’t the disk they take, and it isn’t what removing them would free/)).toBeTruthy()
  expect(host.getByText(/isn’t taskto.ai’s own images/)).toBeTruthy()
  expect(screen.queryByText('Low space for update archives')).toBeNull()
  const disk = panel('Disk of the update archives')
  expect(disk.getByText('Total').nextElementSibling?.textContent).toBe('1,000 GB')
  expect(disk.getByText('Available').nextElementSibling?.textContent).toBe('500 GB')
})

test('unfinished archives are shown when there are some', async () => {
  const h = hostWith('current', 'measured')
  show(report({ host: { ...h, unfinished_archives: hostFigure(70, 1) } }))
  await screen.findByRole('heading', { name: 'Updates, images and backups' })
  expect(panel('Updates, images and backups').getByText('Unfinished archives').nextElementSibling?.textContent).toBe(
    '1 archive, 70 B',
  )
})

test('the archive disk’s own warning comes from its own total and available', async () => {
  show(report({ host: hostWith('current', 'measured', true) }))
  const warning = await screen.findByText('Low space for update archives')
  const text = warning.closest('[role="status"]')?.textContent ?? ''
  expect(text).toContain('Only 80 GB (8%) of 1,000 GB is available on the disk of the update archives.')
  expect(text).toContain('10% or less')
  expect(screen.queryByText('Low disk space')).toBeNull()
})

test('a stale host report says so with its time, marks every figure old and raises no warning', async () => {
  show(report({ host: hostWith('stale', 'stale') }))
  expect(await screen.findByText('The host report is old')).toBeTruthy()
  const host = panel('Updates, images and backups')
  expect(host.getByText(/more than an hour ago/)).toBeTruthy()
  expect(host.getByText('Update archives').nextElementSibling?.textContent).toMatch(/^3 archives, 3 kBOld, from /)
  expect(host.getByText('Images').nextElementSibling?.textContent).toMatch(/^4\.2 GBOld, from /)
  expect(host.queryByText(/^Host report from /)).toBeNull()
  expect(screen.queryByText('Low space for update archives')).toBeNull()
})

test('a host report that is invalid or unreadable shows no figure and says which', async () => {
  const none = (state: CapacityHost['report']['state']): CapacityHost => ({
    ...noReport,
    report: { state, collected_at: null },
    update_archives: unavailable,
    unfinished_archives: unavailable,
    archive_filesystem: { total: unavailable, available: unavailable, low_space: false },
    images: unavailable,
  })
  show(report({ host: none('invalid') }))
  expect(await screen.findByText(/The host report can’t be used/)).toBeTruthy()
  let host = panel('Updates, images and backups')
  for (const name of ['Update archives', 'Images']) {
    expect(host.getByText(name).nextElementSibling?.textContent).toBe('Not available')
  }
  expect(screen.queryByText(/^Host report from /)).toBeNull()
  cleanup()
  show(report({ host: none('unavailable') }))
  expect(await screen.findByText(/couldn’t read the host report/)).toBeTruthy()
  host = panel('Updates, images and backups')
  expect(host.getByText('Images').nextElementSibling?.textContent).toBe('Not available')
})

test('no host report says the figures are not measured and how to get them', async () => {
  show(report())
  expect(await screen.findByText(/There is no host report yet/)).toBeTruthy()
  expect(screen.getByRole('link', { name: 'install guide' }).getAttribute('href')).toMatch(
    /\/docs\/install\.md#capacity-report$/,
  )
  expect(screen.queryByRole('heading', { name: 'Disk of the update archives' })).toBeNull()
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

test('an open page marks the host report old and drops its warning once an hour has passed', async () => {
  const collected = Date.parse(collectedAt)
  const { clock, advance } = manualClock(collected + 3600e3 - 1000)
  show(report({ host: hostWith('current', 'measured', true) }), clock)
  expect(await screen.findByText('Low space for update archives')).toBeTruthy()
  const host = panel('Updates, images and backups')
  expect(host.getByText(/^Host report from /)).toBeTruthy()
  expect(host.queryByText('The host report is old')).toBeNull()

  act(() => advance(1000))
  expect(screen.getByText('Low space for update archives')).toBeTruthy()

  act(() => advance(1))
  expect(await screen.findByText('The host report is old')).toBeTruthy()
  expect(screen.queryByText('Low space for update archives')).toBeNull()
  expect(host.queryByText(/^Host report from /)).toBeNull()
  expect(host.getByText('Update archives').nextElementSibling?.textContent).toMatch(/^3 archives, 3 kBOld, from /)
  expect(host.getByText('Images').nextElementSibling?.textContent).toMatch(/^4\.2 GBOld, from /)
  expect(panel('Disk of the update archives').getByText('Available').nextElementSibling?.textContent).toMatch(
    /^80 GBOld, from /,
  )
})

test('a report that is already over an hour old when the answer arrives is shown old at once', async () => {
  const { clock } = manualClock(Date.parse(collectedAt) + 2 * 3600e3)
  show(report({ host: hostWith('current', 'measured', true) }), clock)
  expect(await screen.findByText('The host report is old')).toBeTruthy()
  expect(screen.queryByText('Low space for update archives')).toBeNull()
})
