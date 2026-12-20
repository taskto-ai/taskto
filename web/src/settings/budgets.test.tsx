// @vitest-environment jsdom

import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { afterEach, expect, test, vi } from 'vitest'
import type { BudgetMine, BudgetOverview, Me, UsagePrices, Workspace } from '../api'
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
const member: Workspace = { id: 1, name: 'Home', role: 'member' }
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
  default: '50',
  people: [
    {
      user_id: 7,
      name: 'Bob',
      cap: '20',
      unlimited: false,
      effective_cap: '20',
      spent: '12.3456',
      priced_turns: 41,
      unpriced_turns: 2,
      cap_source: 'person',
      cap_group: null,
    },
    {
      user_id: 8,
      name: 'Carla',
      cap: null,
      unlimited: false,
      effective_cap: '50',
      spent: '0.000001',
      priced_turns: 1,
      unpriced_turns: 0,
      cap_source: 'default',
      cap_group: null,
    },
    {
      user_id: 9,
      name: 'Dana',
      cap: null,
      unlimited: true,
      effective_cap: null,
      spent: '3',
      priced_turns: 4,
      unpriced_turns: 0,
      cap_source: 'unlimited',
      cap_group: null,
    },
  ],
  truncated: false,
}

function showAdmin(routes: Parameters<typeof fakeFetch>[0] = {}) {
  const calls = fakeFetch({
    [`GET ${base}`]: { body: overview },
    [`GET ${pricesPath}`]: { body: table },
    [`GET ${base}/groups`]: { body: { currency: 'USD', groups: [] } },
    ...routes,
  })
  render(<SettingsPage me={me} workspace={admin} area="admin" tab="budgets" />)
  return calls
}

const row = (name: string) => within(screen.getByRole('row', { name: new RegExp(name) }))

test('an admin sees each member’s spend against their limit, with unpriced turns flagged and amounts as given', async () => {
  showAdmin()
  const people = await screen.findByRole('table', { name: 'Spending and monthly limit per person' })
  expect(within(people).getByText('$12.3456')).toBeTruthy()
  expect(within(people).getByText('$20')).toBeTruthy()
  expect(within(people).getByText('$0.000001')).toBeTruthy()
  expect(within(people).getByText('$50 (default)')).toBeTruthy()
  expect(row('Dana').getAllByText('No limit').length).toBeGreaterThan(0)
  expect(row('Dana').queryByRole('progressbar')).toBeNull()
  expect(row('Bob').getByText('2 unpriced turns')).toBeTruthy()
  expect(row('Carla').queryByText(/unpriced turns/)).toBeNull()
  expect(screen.getByText(/Amounts are in USD/)).toBeTruthy()
  expect(screen.getByText(/Limits start over on/)).toBeTruthy()
  expect(screen.getByText(/counted in UTC calendar months/)).toBeTruthy()
})

test('a limit that is reached shows a full meter', async () => {
  showAdmin({
    [`GET ${base}`]: {
      body: { ...overview, people: [{ ...overview.people[0], spent: '20.5' }] },
    },
  })
  const meter = await screen.findByRole('progressbar', { name: 'Share of Bob’s limit used' })
  expect(meter.getAttribute('data-tone')).toBe('danger')
})

test('the workspace default is set and removed', async () => {
  const calls = showAdmin({
    [`PUT ${base}/default`]: { body: overview },
    [`DELETE ${base}/default`]: { body: { ...overview, default: null } },
  })
  const field = await screen.findByLabelText(/Monthly limit \(USD\)/)
  expect((field as HTMLInputElement).value).toBe('50')
  fireEvent.change(field, { target: { value: '75.5' } })
  fireEvent.click(screen.getByRole('button', { name: 'Save default limit' }))
  await waitFor(() => expect(calls.some((c) => c.method === 'PUT')).toBe(true))
  expect(calls.find((c) => c.method === 'PUT')?.body).toEqual({ amount: '75.5' })
  fireEvent.click(await screen.findByRole('button', { name: 'Remove default limit' }))
  await waitFor(() => expect(calls.some((c) => c.method === 'DELETE')).toBe(true))
  expect(calls.find((c) => c.method === 'DELETE')?.path).toBe(`${base}/default`)
})

test('a person gets their own limit, no limit, or the default back', async () => {
  const calls = showAdmin({
    [`PUT ${base}/people/8`]: { body: overview },
    [`DELETE ${base}/people/7`]: { body: overview },
  })
  fireEvent.click(await screen.findByRole('button', { name: 'Change limit for Carla' }))
  const form = await screen.findByRole('form', { name: 'Limit for Carla' })
  fireEvent.click(within(form).getByRole('radio', { name: 'Own limit' }))
  fireEvent.change(within(form).getByLabelText(/Monthly limit \(USD\)/), { target: { value: '12.50' } })
  fireEvent.click(within(form).getByRole('button', { name: 'Save' }))
  await waitFor(() => expect(calls.some((c) => c.method === 'PUT')).toBe(true))
  expect(calls.find((c) => c.method === 'PUT')?.body).toEqual({ amount: '12.50' })
  await waitFor(() => expect(screen.queryByRole('form', { name: 'Limit for Carla' })).toBeNull())

  fireEvent.click(screen.getByRole('button', { name: 'Change limit for Carla' }))
  const again = await screen.findByRole('form', { name: 'Limit for Carla' })
  fireEvent.click(within(again).getByRole('radio', { name: 'No limit' }))
  fireEvent.click(within(again).getByRole('button', { name: 'Save' }))
  await waitFor(() => expect(calls.filter((c) => c.method === 'PUT')).toHaveLength(2))
  expect(calls.filter((c) => c.method === 'PUT')[1]?.body).toEqual({ unlimited: true })

  fireEvent.click(screen.getByRole('button', { name: 'Change limit for Bob' }))
  const bob = await screen.findByRole('form', { name: 'Limit for Bob' })
  fireEvent.click(within(bob).getByRole('radio', { name: 'Default' }))
  fireEvent.click(within(bob).getByRole('button', { name: 'Save' }))
  await waitFor(() => expect(calls.some((c) => c.method === 'DELETE')).toBe(true))
  expect(calls.find((c) => c.method === 'DELETE')?.path).toBe(`${base}/people/7`)
})

test('a workspace without a price table says why limits can’t be saved and links to Prices', async () => {
  showAdmin({
    [`GET ${pricesPath}`]: { body: { ...table, version: 0, currency: '', effective_from: '', prices: [] } },
  })
  expect(await screen.findByText('Add model prices first')).toBeTruthy()
  const link = screen.getByRole('link', { name: 'Open Model prices' })
  expect(link.getAttribute('href')).toBe('/w/1/admin/prices')
})

test('a save refused for want of prices shows the message and the way to Prices', async () => {
  showAdmin({
    [`PUT ${base}/default`]: { status: 409, body: { error: 'prices', code: 'budget_no_prices' } },
  })
  fireEvent.click(await screen.findByRole('button', { name: 'Save default limit' }))
  expect(await screen.findByText(/Add the model prices first/)).toBeTruthy()
  expect(screen.getByRole('link', { name: 'Open Model prices' }).getAttribute('href')).toBe('/w/1/admin/prices')
})

test('a refused amount shows its translated error', async () => {
  showAdmin({
    [`PUT ${base}/people/8`]: { status: 400, body: { error: 'bad', code: 'budget_cap_invalid' } },
  })
  fireEvent.click(await screen.findByRole('button', { name: 'Change limit for Carla' }))
  const form = await screen.findByRole('form', { name: 'Limit for Carla' })
  fireEvent.click(within(form).getByRole('radio', { name: 'Own limit' }))
  fireEvent.change(within(form).getByLabelText(/Monthly limit \(USD\)/), { target: { value: '1000001' } })
  fireEvent.click(within(form).getByRole('button', { name: 'Save' }))
  expect(await screen.findByText(/A limit is an amount from 0 to 1000000/)).toBeTruthy()
})

test('a list cut short says so', async () => {
  showAdmin({ [`GET ${base}`]: { body: { ...overview, truncated: true } } })
  expect(await screen.findByText(/more members than can be listed here/)).toBeTruthy()
})

test('a member never sees the admin screen and never asks for the members’ spend', async () => {
  const mine: BudgetMine = {
    currency: 'USD',
    month: '2026-12',
    resets: '2027-01-01',
    cap: '20',
    spent: '12.3456',
    remaining: '7.6544',
    priced_turns: 3,
    unpriced_turns: 1,
    cap_source: 'person',
  }
  const calls = fakeFetch({ [`GET ${base}/me`]: { body: mine } })
  render(<SettingsPage me={me} workspace={member} area="admin" tab="budgets" />)
  expect(await screen.findByText('$12.3456')).toBeTruthy()
  expect(screen.getByText('$7.6544')).toBeTruthy()
  expect(screen.getByText('1 unpriced turn')).toBeTruthy()
  expect(screen.queryByRole('table')).toBeNull()
  expect(screen.queryByRole('button', { name: 'Save default limit' })).toBeNull()
  expect(calls.some((c) => c.path === base)).toBe(false)
  expect(calls.some((c) => c.path === pricesPath)).toBe(false)
})

test('a member sees their own limit, spend and the day it resets', async () => {
  const calls = fakeFetch({
    [`GET ${base}/me`]: {
      body: {
        currency: 'USD',
        month: '2026-12',
        resets: '2027-01-01',
        cap: '10',
        spent: '10',
        remaining: '0',
        priced_turns: 3,
        unpriced_turns: 0,
        cap_source: 'person',
      } satisfies BudgetMine,
    },
  })
  render(<SettingsPage me={me} workspace={member} area="settings" tab="budgets" />)
  expect(await screen.findByText(/You’ve reached your limit/)).toBeTruthy()
  expect(screen.getByText(/Limits start over on/)).toBeTruthy()
  expect(calls.some((c) => c.path === base)).toBe(false)
})

test('a member with no limit is told so', async () => {
  fakeFetch({
    [`GET ${base}/me`]: {
      body: {
        currency: 'USD',
        month: '2026-12',
        resets: '2027-01-01',
        cap: null,
        spent: '1.5',
        remaining: null,
        priced_turns: 3,
        unpriced_turns: 0,
        cap_source: 'none',
      } satisfies BudgetMine,
    },
  })
  render(<SettingsPage me={me} workspace={member} area="settings" tab="budgets" />)
  expect(await screen.findByText('You have no monthly limit.')).toBeTruthy()
  expect(screen.getByText('$1.5')).toBeTruthy()
})

test('the screen is translated into Brazilian Portuguese', async () => {
  await act(() => setPreferences({ user: 'pt-BR' }))
  showAdmin()
  expect(await screen.findByRole('table', { name: 'Gasto e limite mensal por pessoa' })).toBeTruthy()
  expect(screen.getByRole('button', { name: 'Salvar limite padrão' })).toBeTruthy()
})

test('each person’s limit says where it comes from, with the group’s name for an admin', async () => {
  showAdmin({
    [`GET ${base}`]: {
      body: {
        ...overview,
        people: [
          overview.people[0],
          overview.people[1],
          overview.people[2],
          {
            ...overview.people[1],
            user_id: 10,
            name: 'Eli',
            effective_cap: '15',
            cap_source: 'group',
            cap_group: { id: 3, name: 'Sales' },
          },
          {
            ...overview.people[1],
            user_id: 11,
            name: 'Fay',
            effective_cap: null,
            cap_source: 'none',
          },
        ],
      } satisfies BudgetOverview,
    },
  })
  await screen.findByRole('table', { name: 'Spending and monthly limit per person' })
  expect(row('Bob').getByText('Their own limit')).toBeTruthy()
  expect(row('Carla').getByText('Workspace default')).toBeTruthy()
  expect(row('Dana').getAllByText('No limit').length).toBeGreaterThanOrEqual(2)
  expect(row('Eli').getByText('Group Sales')).toBeTruthy()
  expect(row('Eli').getByText('$15')).toBeTruthy()
  expect(row('Fay').getByText('None', { selector: 'td:nth-child(3)' })).toBeTruthy()
})

test('a member is told whose limit it is, and a group is never named', async () => {
  fakeFetch({
    [`GET ${base}/me`]: {
      body: {
        currency: 'USD',
        month: '2026-12',
        resets: '2027-01-01',
        cap: '15',
        spent: '1',
        remaining: '14',
        priced_turns: 1,
        unpriced_turns: 0,
        cap_source: 'group',
      } satisfies BudgetMine,
    },
  })
  render(<SettingsPage me={me} workspace={member} area="settings" tab="budgets" />)
  expect(await screen.findByText('A group you are in')).toBeTruthy()
  expect(screen.queryByText(/Sales/)).toBeNull()
})
