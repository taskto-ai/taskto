// @vitest-environment jsdom

import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { afterEach, expect, test, vi } from 'vitest'
import type { BudgetGroupCaps, BudgetOverview, Me, UsagePrices, Workspace } from '../api'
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
const base = '/api/workspaces/1/budgets'
const pricesPath = '/api/workspaces/1/usage-prices'

afterEach(async () => {
  cleanup()
  resetSession()
  window.localStorage.clear()
  await act(() => setPreferences({ user: null }))
  vi.unstubAllGlobals()
})

const table: UsagePrices = {
  version: 2,
  currency: 'USD',
  effective_from: '2026-12-01',
  created_at: '2026-12-01T08:00:00.000Z',
  prices: [],
  history: [],
  defaults: { currency: 'USD', checked: '2026-12-18', prices: [] },
}
const overview: BudgetOverview = {
  currency: 'USD',
  month: '2026-12',
  resets: '2027-01-01',
  default: null,
  people: [],
  truncated: false,
}
const groups: BudgetGroupCaps = {
  currency: 'USD',
  groups: [
    { id: 3, name: 'Sales', members: 12, cap: '20' },
    { id: 4, name: 'Support', members: 1234, cap: null },
  ],
}

function show(routes: Parameters<typeof fakeFetch>[0] = {}) {
  const calls = fakeFetch({
    [`GET ${base}`]: { body: overview },
    [`GET ${pricesPath}`]: { body: table },
    [`GET ${base}/groups`]: { body: groups },
    ...routes,
  })
  render(<SettingsPage me={me} workspace={admin} area="admin" tab="budgets" />)
  return calls
}

const groupRow = (name: string) => within(screen.getByRole('row', { name: new RegExp(name) }))

test('an admin sees each group with its people and its limit', async () => {
  show()
  await screen.findByRole('table', { name: 'Monthly limit per group' })
  expect(groupRow('Sales').getByText('12')).toBeTruthy()
  expect(groupRow('Sales').getByText('$20')).toBeTruthy()
  expect(groupRow('Support').getByText('1,234')).toBeTruthy()
  expect(groupRow('Support').getByText('None')).toBeTruthy()
  expect(screen.queryByRole('radio', { name: 'No limit' })).toBeNull()
})

test('a group’s limit is set, changed and removed, and the people’s table reloads', async () => {
  const calls = show({
    [`PUT ${base}/groups/4`]: { body: groups },
    [`PUT ${base}/groups/3`]: { body: groups },
    [`DELETE ${base}/groups/3`]: { body: groups },
  })
  fireEvent.click(await screen.findByRole('button', { name: 'Change limit for Support' }))
  const form = await screen.findByRole('form', { name: 'Limit for Support' })
  expect(within(form).queryByRole('button', { name: 'Remove group limit' })).toBeNull()
  fireEvent.change(within(form).getByLabelText(/Monthly limit \(USD\)/), { target: { value: '12.50' } })
  fireEvent.click(within(form).getByRole('button', { name: 'Save' }))
  await waitFor(() => expect(calls.some((c) => c.method === 'PUT' && c.path === `${base}/groups/4`)).toBe(true))
  expect(calls.find((c) => c.method === 'PUT')?.body).toEqual({ amount: '12.50' })
  await waitFor(() => expect(screen.queryByRole('form', { name: 'Limit for Support' })).toBeNull())
  await waitFor(() => expect(calls.filter((c) => c.method === 'GET' && c.path === base).length).toBeGreaterThan(1))

  fireEvent.click(screen.getByRole('button', { name: 'Change limit for Sales' }))
  const sales = await screen.findByRole('form', { name: 'Limit for Sales' })
  expect((within(sales).getByLabelText(/Monthly limit \(USD\)/) as HTMLInputElement).value).toBe('20')
  fireEvent.change(within(sales).getByLabelText(/Monthly limit \(USD\)/), { target: { value: '30' } })
  fireEvent.click(within(sales).getByRole('button', { name: 'Save' }))
  await waitFor(() => expect(calls.filter((c) => c.method === 'PUT')).toHaveLength(2))
  expect(calls.filter((c) => c.method === 'PUT')[1]?.body).toEqual({ amount: '30' })

  fireEvent.click(await screen.findByRole('button', { name: 'Change limit for Sales' }))
  const again = await screen.findByRole('form', { name: 'Limit for Sales' })
  fireEvent.click(within(again).getByRole('button', { name: 'Remove group limit' }))
  await waitFor(() => expect(calls.some((c) => c.method === 'DELETE')).toBe(true))
  expect(calls.find((c) => c.method === 'DELETE')?.path).toBe(`${base}/groups/3`)
})

test('a workspace with no groups says they come from the directory and links to the Members page', async () => {
  show({ [`GET ${base}/groups`]: { body: { currency: 'USD', groups: [] } } })
  expect(await screen.findByText('No groups yet')).toBeTruthy()
  expect(screen.getByText(/come from your directory/)).toBeTruthy()
  expect(screen.getByRole('link', { name: 'See the groups on the Members page' }).getAttribute('href')).toBe(
    '/w/1/admin/members',
  )
  expect(screen.queryByRole('button', { name: /Add group|New group|Create/ })).toBeNull()
})

test('a refused amount shows its translated error', async () => {
  show({ [`PUT ${base}/groups/4`]: { status: 400, body: { error: 'bad', code: 'budget_cap_invalid' } } })
  fireEvent.click(await screen.findByRole('button', { name: 'Change limit for Support' }))
  const form = await screen.findByRole('form', { name: 'Limit for Support' })
  fireEvent.change(within(form).getByLabelText(/Monthly limit \(USD\)/), { target: { value: '1000001' } })
  fireEvent.click(within(form).getByRole('button', { name: 'Save' }))
  expect(await screen.findByText(/A limit is an amount from 0 to 1000000/)).toBeTruthy()
})

test('a save refused for want of prices shows the way to Prices', async () => {
  show({ [`PUT ${base}/groups/4`]: { status: 409, body: { error: 'prices', code: 'budget_no_prices' } } })
  fireEvent.click(await screen.findByRole('button', { name: 'Change limit for Support' }))
  const form = await screen.findByRole('form', { name: 'Limit for Support' })
  fireEvent.change(within(form).getByLabelText(/Monthly limit \(USD\)/), { target: { value: '5' } })
  fireEvent.click(within(form).getByRole('button', { name: 'Save' }))
  expect(await screen.findByText(/Add the model prices first/)).toBeTruthy()
  expect(screen.getByRole('link', { name: 'Open Model prices' }).getAttribute('href')).toBe('/w/1/admin/prices')
})

test('a refusal for a group that is not an admin’s to change shows its message', async () => {
  show({ [`PUT ${base}/groups/4`]: { status: 403, body: { error: 'no', code: 'admin_only' } } })
  fireEvent.click(await screen.findByRole('button', { name: 'Change limit for Support' }))
  const form = await screen.findByRole('form', { name: 'Limit for Support' })
  fireEvent.change(within(form).getByLabelText(/Monthly limit \(USD\)/), { target: { value: '5' } })
  fireEvent.click(within(form).getByRole('button', { name: 'Save' }))
  expect(await screen.findByText('Only a workspace admin can do this.')).toBeTruthy()
})

test('a group deleted meanwhile reloads the list instead of leaving a stale row', async () => {
  let loads = 0
  const calls = show({
    [`GET ${base}/groups`]: () => {
      loads += 1
      return { body: loads === 1 ? groups : { currency: 'USD', groups: [groups.groups[0]] } }
    },
    [`PUT ${base}/groups/4`]: { status: 404, body: { error: 'x', code: 'scim_group_not_found' } },
  })
  fireEvent.click(await screen.findByRole('button', { name: 'Change limit for Support' }))
  const form = await screen.findByRole('form', { name: 'Limit for Support' })
  fireEvent.change(within(form).getByLabelText(/Monthly limit \(USD\)/), { target: { value: '5' } })
  fireEvent.click(within(form).getByRole('button', { name: 'Save' }))
  expect(await screen.findByText('This group doesn’t exist in this workspace.')).toBeTruthy()
  await waitFor(() => expect(screen.queryByRole('button', { name: 'Change limit for Support' })).toBeNull())
  expect(screen.getByRole('button', { name: 'Change limit for Sales' })).toBeTruthy()
  expect(calls.filter((c) => c.method === 'GET' && c.path === `${base}/groups`)).toHaveLength(2)
})
