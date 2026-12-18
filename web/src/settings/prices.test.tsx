// @vitest-environment jsdom

import { cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { afterEach, expect, test, vi } from 'vitest'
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

afterEach(() => {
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
}

const estimate: UsageEstimate = {
  currency: 'USD',
  from: '2026-10',
  to: '2026-12',
  estimated_cost: '75.000000525',
  priced_turns: 3,
  unpriced_rows: 2,
  unpriced_turns: 5,
  people: [
    {
      user_id: 7,
      name: 'Bob',
      member: true,
      month: '2026-12',
      estimated_cost: '75.000000525',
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
        unpriced_rows: 0,
        unpriced_turns: 0,
      },
    },
  })
  expect(
    await screen.findByText('No prices yet. None are built in: add the models you want estimated costs for.'),
  ).toBeTruthy()
  expect(await screen.findByText('No usage was recorded in these months.')).toBeTruthy()
})
