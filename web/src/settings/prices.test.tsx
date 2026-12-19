// @vitest-environment jsdom

import { cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'
import type { Me, UsageEstimate, UsagePrices, Workspace } from '../api'
import { setPreferences } from '../i18n'
import { resetSession } from '../session'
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
const path = '/api/workspaces/1/usage-prices'

const zone = process.env.TZ

beforeEach(() => {
  process.env.TZ = 'America/Los_Angeles'
})

afterEach(() => {
  if (zone === undefined) delete process.env.TZ
  else process.env.TZ = zone
  cleanup()
  resetSession()
  window.localStorage.clear()
  setPreferences({ user: null })
  vi.unstubAllGlobals()
})

const table: UsagePrices = {
  version: 2,
  currency: 'USD',
  effective_from: '2026-12-01',
  created_at: '2026-12-01T08:00:00.000Z',
  prices: [{ engine: 'openai', model: 'gpt-x', input: '0.075', output: '0.3', cache_read: null, cache_write: null }],
  history: [],
  defaults: { currency: 'USD', checked: '2026-12-18', prices: [] },
}

const estimate: UsageEstimate = {
  currency: 'USD',
  from: '2026-10',
  to: '2026-12',
  estimated_cost: '75.000000525',
  priced_rows: 1,
  priced_turns: 3,
  default_rows: 0,
  unpriced_rows: 2,
  unpriced_turns: 5,
  priced: [
    { engine: 'openai', model: 'gpt-x', price_source: 'workspace', rows: 1, turns: 3, estimated_cost: '75.000000525' },
  ],
  people: [
    {
      user_id: 7,
      name: 'Bob',
      member: true,
      month: '2026-12',
      estimated_cost: '75.000000525',
      priced_rows: 1,
      priced_turns: 3,
      unpriced_rows: 2,
      unpriced_turns: 5,
    },
  ],
  unpriced: [{ engine: 'openai', model: null, reason: 'unknown_model', rows: 2, turns: 5 }],
}

function show(routes: Parameters<typeof fakeFetch>[0] = {}) {
  const calls = fakeFetch({
    [`GET ${path}`]: { body: table },
    [`GET ${path}/estimate`]: { body: estimate },
    ...routes,
  })
  render(<SettingsPage me={me} workspace={admin} area="admin" tab="prices" />)
  return calls
}

test('an admin sees the prices and an estimate that says it is not a bill, with what could not be priced', async () => {
  show()
  expect(await screen.findByDisplayValue('gpt-x')).toBeTruthy()
  expect(screen.getByDisplayValue('0.075')).toBeTruthy()
  expect(screen.getByText(/Version 2, in effect from/)).toBeTruthy()
  expect(await screen.findByText(/Not provider billing/)).toBeTruthy()
  const people = within(screen.getByRole('table', { name: 'Estimated cost per person and month' }))
  expect(people.getByText('Bob')).toBeTruthy()
  expect(people.getByText('$75.000000525')).toBeTruthy()
  const unpriced = within(screen.getByRole('table', { name: 'Usage without a price' }))
  expect(unpriced.getByText('No model recorded')).toBeTruthy()
  expect(unpriced.getByText('The model wasn’t recorded')).toBeTruthy()
})

test('saving sends the version it read and leaves empty prices out', async () => {
  const calls = show({ [`PUT ${path}`]: { body: { ...table, version: 3 } } })
  await screen.findByDisplayValue('gpt-x')
  fireEvent.change(screen.getByDisplayValue('0.3'), { target: { value: '0.4' } })
  fireEvent.click(screen.getByRole('button', { name: 'Save as a new version' }))
  await waitFor(() => expect(calls.some((c) => c.method === 'PUT')).toBe(true))
  const put = calls.find((c) => c.method === 'PUT')
  expect(put?.body).toEqual({
    version: 2,
    currency: 'USD',
    effective_from: '',
    prices: [{ engine: 'openai', model: 'gpt-x', input: '0.075', output: '0.4', cache_read: null, cache_write: null }],
  })
})

test('a price saved by someone else is told and the latest can be loaded', async () => {
  show({ [`PUT ${path}`]: { status: 409, body: { error: 'changed', code: 'usage_prices_changed' } } })
  await screen.findByDisplayValue('gpt-x')
  fireEvent.click(screen.getByRole('button', { name: 'Save as a new version' }))
  expect(await screen.findByText(/Someone saved the prices since you opened them/)).toBeTruthy()
  expect(screen.getByRole('button', { name: 'Load the latest prices' })).toBeTruthy()
})

test('a workspace without prices says so and shows no cost', async () => {
  show({
    [`GET ${path}`]: { body: { ...table, version: 0, currency: '', effective_from: '', created_at: '', prices: [] } },
    [`GET ${path}/estimate`]: {
      body: {
        ...estimate,
        currency: '',
        estimated_cost: '0',
        people: [],
        unpriced: [],
        priced_rows: 0,
        unpriced_rows: 0,
        unpriced_turns: 0,
      },
    },
  })
  expect(await screen.findByText('No prices yet. Add the models you want estimated costs for.')).toBeTruthy()
  expect(await screen.findByText('No usage was recorded in these months.')).toBeTruthy()
})

test('the effective day and the report month show as written, west of UTC', async () => {
  show()
  expect(await screen.findByText(/Version 2, in effect from Dec 1, 2026\./)).toBeTruthy()
  const people = within(await screen.findByRole('table', { name: 'Estimated cost per person and month' }))
  expect(people.getByText('Dec 2026')).toBeTruthy()
  expect(people.queryByText('2026-12')).toBeNull()
})

test('the day field says days are UTC and holds the earliest day a new version may take effect', async () => {
  const today = new Date().toISOString().slice(0, 10)
  show()
  const date = (await screen.findByLabelText('Takes effect on')) as HTMLInputElement
  expect(date.min).toBe(today)
  expect(
    screen.getByText(/Days are in UTC\. A new version can’t take effect before .+: today, or the current/),
  ).toBeTruthy()
  cleanup()
  show({ [`GET ${path}`]: { body: { ...table, effective_from: '2999-01-02' } } })
  const later = (await screen.findByLabelText('Takes effect on')) as HTMLInputElement
  expect(later.min).toBe('2999-01-02')
  expect(screen.getByText(/can’t take effect before Jan 2, 2999:/)).toBeTruthy()
  cleanup()
  show({ [`GET ${path}`]: { body: { ...table, version: 0, currency: '', effective_from: '', prices: [] } } })
  const first = (await screen.findByLabelText('Takes effect on')) as HTMLInputElement
  expect(first.min).toBe('')
  expect(screen.getByText(/The first version may start on an earlier day/)).toBeTruthy()
})

test('usage that nothing could be priced for is not available, never a zero cost', async () => {
  show({
    [`GET ${path}/estimate`]: {
      body: {
        ...estimate,
        currency: 'USD',
        estimated_cost: '0',
        priced_rows: 0,
        priced_turns: 0,
        people: [{ ...estimate.people[0], estimated_cost: '0', priced_rows: 0, priced_turns: 0 }],
      },
    },
  })
  const people = within(await screen.findByRole('table', { name: 'Estimated cost per person and month' }))
  expect(people.getAllByText('Not available').length).toBe(1)
  expect(screen.getByText('Estimated total: Not available')).toBeTruthy()
  expect(screen.queryByText(/\$0/)).toBeNull()
})

test('usage with no person is its own Workspace row', async () => {
  show({
    [`GET ${path}/estimate`]: {
      body: { ...estimate, people: [{ ...estimate.people[0], user_id: null, name: '', member: false }] },
    },
  })
  const people = within(await screen.findByRole('table', { name: 'Estimated cost per person and month' }))
  expect(people.getByText('Workspace')).toBeTruthy()
  expect(people.queryByText('Former member')).toBeNull()
})

const defaults = {
  currency: 'USD',
  checked: '2026-12-18',
  prices: [
    { engine: 'claude', model: 'claude-opus-5-5', input: '4', output: '20', cache_read: '0.2', cache_write: '5' },
  ],
}

const noVersion = { ...table, version: 0, currency: '', effective_from: '', created_at: '', prices: [], defaults }

test('defaults are shown marked with the day they were checked, and saving them is an ordinary first version', async () => {
  const calls = show({
    [`GET ${path}`]: { body: noVersion },
    [`PUT ${path}`]: { body: { ...table, version: 1, defaults } },
  })
  expect(await screen.findByText('Default, checked Dec 18, 2026, review before relying on it')).toBeTruthy()
  expect(screen.getByDisplayValue('claude-opus-5-5')).toBeTruthy()
  expect(screen.queryByText('No prices yet. Add the models you want estimated costs for.')).toBeNull()
  fireEvent.click(screen.getByRole('button', { name: 'Save these defaults as the first version' }))
  await waitFor(() => expect(calls.some((c) => c.method === 'PUT')).toBe(true))
  expect(calls.find((c) => c.method === 'PUT')?.body).toEqual({
    version: 0,
    currency: 'USD',
    effective_from: '',
    prices: defaults.prices,
  })
})

test('the defaults can be edited or cleared before saving', async () => {
  const calls = show({
    [`GET ${path}`]: { body: noVersion },
    [`PUT ${path}`]: { body: { ...table, version: 1, defaults } },
  })
  await screen.findByDisplayValue('claude-opus-5-5')
  fireEvent.change(screen.getByDisplayValue('20'), { target: { value: '21' } })
  fireEvent.click(screen.getByRole('button', { name: 'Remove this model' }))
  fireEvent.click(screen.getByRole('button', { name: 'Save these defaults as the first version' }))
  await waitFor(() => expect(calls.some((c) => c.method === 'PUT')).toBe(true))
  expect(calls.find((c) => c.method === 'PUT')?.body).toMatchObject({ prices: [] })
})

test('once a version is saved the defaults are not offered again', async () => {
  show({ [`GET ${path}`]: { body: { ...table, defaults } } })
  await screen.findByDisplayValue('gpt-x')
  expect(screen.queryByText(/Default, checked/)).toBeNull()
  expect(screen.queryByDisplayValue('claude-opus-5-5')).toBeNull()
})

test('an estimate that used default prices says so and names the source of each priced model', async () => {
  show({
    [`GET ${path}`]: { body: noVersion },
    [`GET ${path}/estimate`]: {
      body: {
        ...estimate,
        default_rows: 2,
        priced: [
          {
            engine: 'claude',
            model: 'claude-opus-5-5',
            price_source: 'default',
            rows: 2,
            turns: 3,
            estimated_cost: '24',
          },
          { engine: 'openai', model: 'gpt-x', price_source: 'workspace', rows: 1, turns: 1, estimated_cost: '1' },
        ],
      },
    },
  })
  expect(
    await screen.findByText(
      '2 rows are priced with default prices, checked Dec 18, 2026. Defaults cover only the days before your first saved version in Prices above.',
    ),
  ).toBeTruthy()
  const priced = within(await screen.findByRole('table', { name: 'Priced usage by model' }))
  expect(priced.getByText('Default')).toBeTruthy()
  expect(priced.getByText('Your price')).toBeTruthy()
})
