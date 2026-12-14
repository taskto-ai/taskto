// @vitest-environment jsdom

import { cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { afterEach, expect, test, vi } from 'vitest'
import type { AppSchedule } from '../api'
import { fakeFetch } from '../test/fakes'
import { AppSchedules } from './AppSchedules'

afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
})

const base = '/api/workspaces/1/spaces/2/apps/9'

const schedule = (over: Partial<AppSchedule> = {}): AppSchedule => ({
  name: 'daily_checkin',
  action: 'add_checkin',
  calendar: { days: ['mon', 'tue', 'wed', 'thu', 'fri'], at: '09:00', time_zone: 'Europe/Lisbon' },
  runner: { id: 3, name: 'Ana', agent: false },
  next_run_at: '2026-12-07T09:00:00.000Z',
  ...over,
})

const listed = (...schedules: AppSchedule[]) => ({ [`GET ${base}/schedules`]: { body: { schedules } } })

test('an app with no schedules shows nothing', async () => {
  const calls = fakeFetch(listed())
  const { container } = render(<AppSchedules base={base} canChange />)
  await waitFor(() => expect(calls).toHaveLength(1))
  expect(container.querySelector('.ui-schedules')).toBeNull()
})

test('says what runs, as whom, when next and when it last ran', async () => {
  fakeFetch(listed(schedule({ last_run_at: '2026-12-04T09:00:00.000Z' })))
  render(<AppSchedules base={base} canChange />)
  const row = (await screen.findByRole('listitem')).textContent ?? ''
  expect(row).toContain('Every weekday at 9:00 AM (Lisbon)')
  expect(row).toContain('Runs the “add_checkin” action')
  expect(row).toContain('Runs as Ana')
  expect(row).toContain('Next run:')
  expect(row).toContain('Last run:')
  expect(row).not.toContain('Paused')
})

test('writes its facts as separate items on one line, the paused state beside the title', async () => {
  fakeFetch(listed(schedule({ last_run_at: '2026-12-04T09:00:00.000Z', paused_at: '2026-12-05T10:00:00.000Z' })))
  render(<AppSchedules base={base} canChange />)
  const row = await screen.findByRole('listitem')
  const items = [...row.querySelectorAll('.ui-details-item')].map((x) => x.firstChild?.textContent ?? '')
  expect(items).toEqual([
    'Runs the “add_checkin” action',
    'Runs as Ana',
    expect.stringMatching(/^Next run: /),
    expect.stringMatching(/^Last run: /),
  ])
  expect(row.querySelectorAll('.ui-details')).toHaveLength(1)
  expect(within(row).getByText('Paused').closest('.ui-row-status')).toBeTruthy()
})

test('uses the live action label and falls back to an unlabelled action name for readers', async () => {
  fakeFetch(listed(schedule(), schedule({ name: 'other', action: 'unlabelled' })))
  render(
    <AppSchedules
      base={base}
      canChange={false}
      definition={{
        collection: { fields: [] },
        actions: { add_checkin: { kind: 'insert' }, unlabelled: { kind: 'insert' } },
        screens: [
          {
            name: 'main',
            components: [
              { id: 'button', component: 'Button', child: 'label', action: { event: { name: 'add_checkin' } } },
              { id: 'label', component: 'Text', text: 'Add a check-in' },
            ],
          },
        ],
      }}
    />,
  )
  const rows = await screen.findAllByRole('listitem')
  expect(rows[0].textContent).toContain('Runs the “Add a check-in” action')
  expect(rows[0].textContent).toContain('Next run:')
  expect(rows[1].textContent).toContain('Runs the “unlabelled” action')
  expect(screen.queryByRole('button')).toBeNull()
})

test('says when it has never run, and leaves out a runner the server did not name', async () => {
  fakeFetch(listed(schedule({ runner: undefined })))
  render(<AppSchedules base={base} canChange={false} />)
  const row = (await screen.findByRole('listitem')).textContent ?? ''
  expect(row).toContain('Hasn’t run yet')
  expect(row).not.toContain('Runs as')
})

test('a failed last run is told in words, and an unknown code still is', async () => {
  fakeFetch(listed(schedule({ last_error: 'access' }), schedule({ name: 'other', last_error: 'surprise' })))
  render(<AppSchedules base={base} canChange />)
  const alerts = await screen.findAllByRole('alert')
  expect(alerts[0].textContent).toContain('can no longer add records here')
  expect(alerts[1].textContent).toBe('The last run failed.')
})

test('only a person who may change the app sees the pause button', async () => {
  fakeFetch(listed(schedule()))
  const { unmount } = render(<AppSchedules base={base} canChange />)
  await screen.findByRole('button', { name: 'Pause the schedule: Every weekday at 9:00 AM (Lisbon)' })
  unmount()
  render(<AppSchedules base={base} canChange={false} />)
  await screen.findByRole('listitem')
  expect(screen.queryByRole('button')).toBeNull()
})

test('a paused schedule says so, has no next run and offers to resume', async () => {
  fakeFetch(listed(schedule({ paused_at: '2026-12-05T10:00:00.000Z', next_run_at: undefined })))
  render(<AppSchedules base={base} canChange />)
  const row = await screen.findByRole('listitem')
  expect(row.textContent).toContain('Paused')
  expect(row.textContent).not.toContain('Next run:')
  expect(within(row).getByRole('button', { name: /Resume the schedule/ })).toBeTruthy()
})

test('pausing sends one request with an empty body and shows the schedule paused', async () => {
  let paused = false
  const calls = fakeFetch({
    [`GET ${base}/schedules`]: () => ({
      body: { schedules: [schedule(paused ? { paused_at: '2026-12-05T10:00:00.000Z', next_run_at: undefined } : {})] },
    }),
    [`POST ${base}/schedules/daily_checkin/pause`]: () => {
      paused = true
      return { body: schedule({ paused_at: '2026-12-05T10:00:00.000Z' }) }
    },
  })
  render(<AppSchedules base={base} canChange />)
  fireEvent.click(await screen.findByRole('button', { name: /Pause the schedule/ }))
  await screen.findByText('Paused')
  const posts = calls.filter((c) => c.method === 'POST')
  expect(posts).toHaveLength(1)
  expect(posts[0].body).toEqual({})
})

test('a second press while the first request is out sends nothing', async () => {
  let release: () => void = () => {}
  const held = new Promise<void>((resolve) => {
    release = resolve
  })
  const calls = fakeFetch({
    ...listed(schedule()),
    [`POST ${base}/schedules/daily_checkin/pause`]: async () => {
      await held
      return { body: schedule({ paused_at: '2026-12-05T10:00:00.000Z' }) }
    },
  })
  render(<AppSchedules base={base} canChange />)
  const button = await screen.findByRole('button', { name: /Pause the schedule/ })
  fireEvent.click(button)
  await waitFor(() => expect((button as HTMLButtonElement).disabled).toBe(true))
  fireEvent.click(button)
  release()
  await waitFor(() => expect(calls.filter((c) => c.method === 'GET').length).toBeGreaterThan(1))
  expect(calls.filter((c) => c.method === 'POST')).toHaveLength(1)
})

test('resuming asks first, says it will run as the person, and sends nothing on cancel', async () => {
  const calls = fakeFetch({
    ...listed(schedule({ paused_at: '2026-12-05T10:00:00.000Z', next_run_at: undefined })),
    [`POST ${base}/schedules/daily_checkin/resume`]: { body: schedule() },
  })
  render(<AppSchedules base={base} canChange />)
  fireEvent.click(await screen.findByRole('button', { name: /Resume the schedule/ }))
  const dialog = await screen.findByRole('alertdialog')
  expect(dialog.textContent).toContain('From now on it runs as you')
  fireEvent.click(within(dialog).getByRole('button', { name: 'Cancel' }))
  await waitFor(() => expect(screen.queryByRole('alertdialog')).toBeNull())
  expect(calls.filter((c) => c.method === 'POST')).toHaveLength(0)

  fireEvent.click(screen.getByRole('button', { name: /Resume the schedule/ }))
  fireEvent.click(within(await screen.findByRole('alertdialog')).getByRole('button', { name: 'Resume' }))
  await waitFor(() => expect(calls.filter((c) => c.method === 'POST')).toHaveLength(1))
})

test('a refusal is told, translated, and the button works again', async () => {
  fakeFetch({
    ...listed(schedule()),
    [`POST ${base}/schedules/daily_checkin/pause`]: {
      status: 404,
      body: { error: 'x', code: 'app_schedule_not_found' },
    },
  })
  render(<AppSchedules base={base} canChange />)
  const button = await screen.findByRole('button', { name: /Pause the schedule/ })
  fireEvent.click(button)
  await screen.findByText('That schedule isn’t in the live version of the app.')
  await waitFor(() => expect((button as HTMLButtonElement).disabled).toBe(false))
})

test('a reply that comes after the person opened another app lands nowhere', async () => {
  let fail: () => void = () => {}
  const held = new Promise<void>((resolve) => {
    fail = resolve
  })
  const other = '/api/workspaces/1/spaces/2/apps/10'
  fakeFetch({
    ...listed(schedule()),
    [`GET ${other}/schedules`]: { body: { schedules: [schedule({ name: 'weekly', action: 'add_note' })] } },
    [`POST ${base}/schedules/daily_checkin/pause`]: async () => {
      await held
      return { status: 404, body: { error: 'x', code: 'app_schedule_not_found' } }
    },
  })
  const { rerender } = render(<AppSchedules base={base} canChange />)
  fireEvent.click(await screen.findByRole('button', { name: /Pause the schedule/ }))
  rerender(<AppSchedules base={other} canChange />)
  await screen.findByText('Runs the “add_note” action')
  fail()
  await new Promise((resolve) => setTimeout(resolve, 20))
  expect(screen.queryByText('That schedule isn’t in the live version of the app.')).toBeNull()
  expect((screen.getByRole('button', { name: /Pause the schedule/ }) as HTMLButtonElement).disabled).toBe(false)
})
