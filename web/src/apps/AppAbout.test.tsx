// @vitest-environment jsdom

import { cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { afterEach, expect, test, vi } from 'vitest'
import surface from '../../../internal/apps/testdata/expenses.surface.json'
import type { AppEffect, AppSchedule } from '../api'
import { fakeFetch } from '../test/fakes'
import { LaunchedApp } from './LaunchedApp'
import { forgetOperations } from './operations'

afterEach(() => {
  cleanup()
  forgetOperations()
  vi.unstubAllGlobals()
  vi.restoreAllMocks()
})

const base = '/api/workspaces/1/spaces/2/apps/1'
const everything = {
  roles: ['builder', 'publisher', 'user', 'data_manager', 'reader'],
  restricted: false,
  view: true,
  design: true,
  publish: true,
  submit: true,
  manage_roles: true,
  read_records: 'all',
  modify_records: 'all',
}
const definition = { collection: { fields: [{ name: 'description', type: 'string' }] }, actions: {} }
const app = {
  id: 1,
  space_id: 2,
  name: 'Expenses',
  icon: '',
  archived_at: null,
  version: 1,
  rows: 1,
  access: everything,
  live: {
    number: 1,
    definition_version: 1,
    requires: ['component.Column', 'component.Text'],
    definition,
    published_at: '2026-11-18T10:00:00.000Z',
    published_by: { id: 1, name: 'Ann', agent: false },
    live: true,
  },
  unpublished_changes: false,
  draft: { definition_version: 1, requires: [] },
}

const effect = (over: Partial<AppEffect> = {}): AppEffect => ({
  id: 2,
  operation: 'op-0000001',
  position: 0,
  kind: 'create_card',
  action: 'submit_inspection',
  record: 14,
  record_revision: 1,
  status: 'failed',
  attempts: 5,
  next_attempt_at: null,
  error: { code: 'app_effect_target_access' },
  detail: { title: 'Fix East gate', column: 'todo' },
  done_at: null,
  can_retry: true,
  ...over,
})

const schedule = (over: Partial<AppSchedule> = {}): AppSchedule => ({
  name: 'daily_checkin',
  action: 'add_checkin',
  calendar: { days: ['mon', 'tue', 'wed', 'thu', 'fri'], at: '09:00', time_zone: 'Europe/Lisbon' },
  runner: { id: 3, name: 'Ana', agent: false },
  next_run_at: '2026-12-07T09:00:00.000Z',
  ...over,
})

function serve(over: { effects?: AppEffect[]; schedules?: AppSchedule[] } = {}) {
  const effects = over.effects ?? []
  return fakeFetch({
    [`GET ${base}`]: { body: app },
    [`GET ${base}/surface?release=1`]: { body: surface },
    [`GET ${base}/effects`]: {
      body: { effects, active: 0, failed: effects.filter((e) => e.status === 'failed').length },
    },
    [`GET ${base}/schedules`]: { body: { schedules: over.schedules ?? [] } },
    [`GET ${base}/records/query`]: { body: { records: [], next_cursor: null, total: 0, aggregates: [] } },
  })
}

const areaButton = async () => screen.findByRole('button', { name: 'About this app' })
const attention = () => screen.queryByText('Needs attention')

test('the four sections are folded into one closed area when nothing in them needs attention', async () => {
  serve({ schedules: [schedule({ last_run_at: '2026-12-04T09:00:00.000Z' })] })
  render(<LaunchedApp workspace={1} space={2} app={1} writable />)
  const button = await areaButton()
  await waitFor(() => expect(document.querySelector('.ui-schedules')).not.toBeNull())
  expect(button.getAttribute('aria-expanded')).toBe('false')
  expect(attention()).toBeNull()
  expect(screen.queryByRole('region', { name: 'Offline use' })).toBeNull()
  expect(screen.queryByRole('heading', { name: 'Runs on its own' })).toBeNull()
  expect(screen.getByRole('heading', { level: 2, name: 'About this app' })).toBeTruthy()

  fireEvent.click(button)
  expect(button.getAttribute('aria-expanded')).toBe('true')
  expect(screen.getByRole('heading', { level: 3, name: 'Runs on its own' })).toBeTruthy()
  expect(screen.getByRole('region', { name: 'Offline use' })).toBeTruthy()
  expect(screen.getByRole('heading', { level: 3, name: 'Records and changes' })).toBeTruthy()
  fireEvent.click(button)
  expect(button.getAttribute('aria-expanded')).toBe('false')
  expect(screen.queryByRole('region', { name: 'Offline use' })).toBeNull()
})

test('a failed follow-up step opens the area by itself and says so without opening it', async () => {
  serve({ effects: [effect()] })
  render(<LaunchedApp workspace={1} space={2} app={1} writable />)
  const button = await areaButton()
  await waitFor(() => expect(button.getAttribute('aria-expanded')).toBe('true'))
  const status = screen.getAllByRole('status').find((s) => s.textContent?.includes('Needs attention'))
  expect(status?.textContent).toContain('Follow-up steps')
  expect(screen.getByRole('button', { name: 'Follow-up steps' })).toBeTruthy()

  fireEvent.click(button)
  expect(button.getAttribute('aria-expanded')).toBe('false')
  expect(attention()).toBeTruthy()
  expect(screen.queryByRole('button', { name: 'Follow-up steps' })).toBeNull()
})

test('a schedule whose last run failed counts as needing attention', async () => {
  serve({ schedules: [schedule({ last_run_at: '2026-12-04T09:00:00.000Z', last_error: 'access' })] })
  render(<LaunchedApp workspace={1} space={2} app={1} writable />)
  const button = await areaButton()
  await waitFor(() => expect(button.getAttribute('aria-expanded')).toBe('true'))
  const status = screen.getAllByRole('status').find((s) => s.textContent?.includes('Needs attention'))
  expect(status?.textContent).toContain('Runs on its own')
  expect(screen.getByRole('alert').textContent).toMatch(/The last run didn’t happen/)
})

test('follow-up steps, schedules and records have a control a keyboard reaches from the area', async () => {
  serve({ effects: [effect()], schedules: [schedule()] })
  render(<LaunchedApp workspace={1} space={2} app={1} writable />)
  const button = await areaButton()
  await screen.findByRole('button', { name: 'Follow-up steps' })
  expect(button.getAttribute('aria-expanded')).toBe('true')
  const area = button.closest('.ui-about') as HTMLElement
  const controls = [
    screen.getByRole('button', { name: 'Follow-up steps' }),
    screen.getByRole('button', { name: /^Pause the schedule/ }),
    screen.getByRole('button', { name: 'Show records and changes' }),
  ]
  const order = [...area.querySelectorAll<HTMLElement>('button:not(:disabled)')]
  let last = order.indexOf(button)
  for (const control of controls) {
    expect(area.contains(control)).toBe(true)
    expect(control.tabIndex).toBeGreaterThanOrEqual(0)
    control.focus()
    expect(document.activeElement).toBe(control)
    const at = order.indexOf(control)
    expect(at).toBeGreaterThan(last)
    last = at
  }
  const headings = within(area)
    .getAllByRole('heading', { level: 3 })
    .map((h) => h.textContent)
  expect(headings).toEqual(expect.arrayContaining(['Runs on its own', 'Records and changes', 'Offline use']))
})

test('the header menu still opens the records, inside the area, even when the area was closed', async () => {
  serve()
  render(<LaunchedApp workspace={1} space={2} app={1} writable />)
  const button = await areaButton()
  expect(button.getAttribute('aria-expanded')).toBe('false')
  fireEvent.click(screen.getByRole('button', { name: 'More actions' }))
  fireEvent.click(await screen.findByRole('menuitemcheckbox', { name: 'Records and changes' }))
  const panel = await screen.findByRole('region', { name: 'Records and changes' })
  expect(button.getAttribute('aria-expanded')).toBe('true')
  expect((button.closest('.ui-about') as HTMLElement).contains(panel)).toBe(true)
  expect(screen.queryByRole('button', { name: 'Show records and changes' })).toBeNull()
  await waitFor(() => expect(document.activeElement).toBe(within(panel).getByRole('heading', { level: 3 })))
})

test('the area’s own button opens the records, and closing the area closes them', async () => {
  serve()
  render(<LaunchedApp workspace={1} space={2} app={1} writable />)
  const button = await areaButton()
  fireEvent.click(button)
  fireEvent.click(screen.getByRole('button', { name: 'Show records and changes' }))
  await screen.findByRole('region', { name: 'Records and changes' })
  fireEvent.click(button)
  await waitFor(() => expect(screen.queryByRole('region', { name: 'Records and changes' })).toBeNull())
  expect(button.getAttribute('aria-expanded')).toBe('false')
})

test('a person who cannot read records has no records section', async () => {
  fakeFetch({
    [`GET ${base}`]: { body: { ...app, access: { ...everything, read_records: 'none' } } },
    [`GET ${base}/surface?release=1`]: { body: surface },
    [`GET ${base}/effects`]: { body: { effects: [], active: 0, failed: 0 } },
    [`GET ${base}/schedules`]: { body: { schedules: [] } },
  })
  render(<LaunchedApp workspace={1} space={2} app={1} writable />)
  fireEvent.click(await areaButton())
  expect(screen.queryByRole('heading', { name: 'Records and changes' })).toBeNull()
  expect(screen.getByRole('region', { name: 'Offline use' })).toBeTruthy()
})
