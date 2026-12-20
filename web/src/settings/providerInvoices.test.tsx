// @vitest-environment jsdom

import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'
import type { Me, UsageEstimate, UsageInvoiceReport, UsageInvoiceRow, UsagePrices, Workspace } from '../api'
import { setPreferences } from '../i18n'
import { resetSession } from '../session'
import { fakeFetch } from '../test/fakes'
import { areasFor, tabsOf } from './areas'
import { choosableMonths, shiftMonth, windowEndingAt } from './invoiceMonths'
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
const pricesPath = '/api/workspaces/1/usage-prices'
const base = '/api/workspaces/1/usage-invoices'

beforeEach(() => {
  vi.useFakeTimers({ toFake: ['Date'], now: new Date('2026-12-19T10:00:00Z') })
})

afterEach(async () => {
  vi.useRealTimers()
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

const estimate: UsageEstimate = {
  currency: 'USD',
  from: '2026-10',
  to: '2026-12',
  estimated_cost: '0',
  priced_rows: 0,
  priced_turns: 0,
  default_rows: 0,
  unpriced_rows: 0,
  unpriced_turns: 0,
  priced: [],
  people: [],
  unpriced: [],
}

const claude: UsageInvoiceRow = {
  month: '2026-12',
  engine: 'claude',
  invoice: { amount: '412.5', currency: 'USD', updated_at: '2026-12-19T09:00:00.000Z' },
  estimated_cost: '398.123456',
  lower_bound: false,
  difference: '14.376544',
  currency_mismatch: false,
  priced_turns: 310,
  unpriced_turns: 0,
  default_priced_turns: 0,
  unknown_funding_turns: 0,
}
const codex: UsageInvoiceRow = {
  ...claude,
  engine: 'codex',
  invoice: null,
  estimated_cost: '20.5',
  difference: null,
  priced_turns: 12,
}

const report = (rows: UsageInvoiceRow[]): UsageInvoiceReport => ({
  currency: 'USD',
  from: '2026-07',
  to: '2026-12',
  rows,
})

function show(rows: UsageInvoiceRow[], routes: Parameters<typeof fakeFetch>[0] = {}, workspace: Workspace = admin) {
  const calls = fakeFetch({
    [`GET ${pricesPath}`]: { body: table },
    [`GET ${pricesPath}/estimate`]: { body: estimate },
    [`GET ${base}?from=2026-07&to=2026-12`]: { body: report(rows) },
    ...routes,
  })
  render(<SettingsPage me={me} workspace={workspace} area="admin" tab="prices" />)
  return calls
}

async function invoices() {
  return within(
    await screen.findByRole('table', { name: 'Provider invoices against the estimate, per month and engine' }),
  )
}

test('an admin sees the last six UTC months by engine with the invoice, the estimate and the exact difference', async () => {
  const calls = show([claude, codex])
  expect(await screen.findByRole('heading', { name: 'Provider invoices' })).toBeTruthy()
  const rows = await invoices()
  expect(await rows.findByText('$412.5')).toBeTruthy()
  expect(rows.getByText('$398.123456')).toBeTruthy()
  expect(rows.getByText('$14.376544 above the estimate')).toBeTruthy()
  expect(rows.getByText('No invoice')).toBeTruthy()
  expect(rows.getByText('Nothing to compare')).toBeTruthy()
  expect(rows.getAllByText('Dec 2026').length).toBe(2)
  expect(rows.getByRole('columnheader', { name: 'Month (UTC)' })).toBeTruthy()
  expect(rows.getByRole('columnheader', { name: 'Invoice (your entry)' })).toBeTruthy()
  expect(rows.getByRole('columnheader', { name: 'Estimate (token counts and your prices)' })).toBeTruthy()
  expect(calls.some((c) => c.path === `${base}?from=2026-07&to=2026-12`)).toBe(true)
})

test('a bill below the estimate and one equal to it are told in words', async () => {
  show([
    { ...claude, difference: '-3.5' },
    { ...codex, invoice: claude.invoice, difference: '0.000000' },
  ])
  const rows = await invoices()
  expect(await rows.findByText('$3.5 below the estimate')).toBeTruthy()
  expect(rows.getByText('Same as the estimate')).toBeTruthy()
})

test('picking an older last month asks for the six months ending there', async () => {
  const calls = show([claude], {
    [`GET ${base}?from=2026-02&to=2026-07`]: { body: { ...report([]), from: '2026-02', to: '2026-07' } },
  })
  await screen.findByRole('heading', { name: 'Provider invoices' })
  await (await invoices()).findByText('$412.5')
  fireEvent.change(screen.getByRole('combobox', { name: 'Last month shown' }), { target: { value: '2026-07' } })
  expect(await screen.findByText('No invoices and no usage the workspace pays for in these months.')).toBeTruthy()
  expect(calls.some((c) => c.path === `${base}?from=2026-02&to=2026-07`)).toBe(true)
})

test('an estimate with unpriced turns is a lower bound and says how many turns', async () => {
  show([{ ...claude, lower_bound: true, unpriced_turns: 3, difference: '10' }])
  const rows = await invoices()
  expect(await rows.findByText('At least $398.123456')).toBeTruthy()
  expect(rows.getByText('3 unpriced turns, so the estimate is a lower bound')).toBeTruthy()
})

test('turns of unknown funding are shown as not counted', async () => {
  show([{ ...claude, unknown_funding_turns: 1 }])
  expect(await (await invoices()).findByText('1 turn of unknown funding is not counted')).toBeTruthy()
})

test('an invoice in another currency says so and shows no difference', async () => {
  show([
    {
      ...claude,
      invoice: { amount: '380', currency: 'EUR', updated_at: '2026-12-19T09:00:00.000Z' },
      difference: null,
      currency_mismatch: true,
    },
  ])
  const rows = await invoices()
  expect(await rows.findByText('Invoice is in EUR: not compared')).toBeTruthy()
  expect(rows.getByText('€380')).toBeTruthy()
  expect(rows.queryByText(/above the estimate|below the estimate|Same as/)).toBeNull()
})

test('a workspace without a price table says so, links to the prices and asks for no report', async () => {
  const calls = show([], {
    [`GET ${pricesPath}`]: { body: { ...table, version: 0, currency: '', effective_from: '', created_at: '' } },
  })
  expect(await screen.findByText('Add model prices first')).toBeTruthy()
  const link = screen.getAllByRole('link', { name: 'Open Model prices' })[0]
  expect(link.getAttribute('href')).toContain('prices')
  expect(screen.queryByRole('button', { name: 'Add an invoice' })).toBeNull()
  expect(calls.some((c) => c.path.startsWith(base))).toBe(false)
})

test('an empty invoice is added from its row and the amount is sent as text', async () => {
  const calls = show([claude, codex], {
    [`PUT ${base}/2026-12/codex`]: { body: { ...codex, invoice: claude.invoice } },
  })
  fireEvent.click(await screen.findByRole('button', { name: 'Add invoice for codex, Dec 2026' }))
  const form = screen.getByRole('form', { name: 'Invoice for codex, Dec 2026' })
  fireEvent.change(within(form).getByLabelText(/Invoiced amount \(USD\)/), { target: { value: '25.25' } })
  fireEvent.click(within(form).getByRole('button', { name: 'Save invoice' }))
  await waitFor(() => expect(calls.some((c) => c.method === 'PUT')).toBe(true))
  const put = calls.find((c) => c.method === 'PUT')
  expect(put?.path).toBe(`${base}/2026-12/codex`)
  expect(put?.body).toEqual({ amount: '25.25' })
  expect(await screen.findByText('Invoice saved.')).toBeTruthy()
})

test('a recorded invoice is edited with its amount filled in', async () => {
  const calls = show([claude], { [`PUT ${base}/2026-12/claude`]: { body: claude } })
  fireEvent.click(await screen.findByRole('button', { name: 'Edit invoice for claude, Dec 2026' }))
  const amount = screen.getByLabelText(/Invoiced amount \(USD\)/) as HTMLInputElement
  expect(amount.value).toBe('412.5')
  fireEvent.change(amount, { target: { value: '420' } })
  fireEvent.click(screen.getByRole('button', { name: 'Save invoice' }))
  await waitFor(() => expect(calls.find((c) => c.method === 'PUT')?.body).toEqual({ amount: '420' }))
})

test('an invoice for a month and engine with no usage is added from the general button', async () => {
  const calls = show([], { [`PUT ${base}/2026-11/gemini%20cli`]: { body: claude } })
  fireEvent.click(await screen.findByRole('button', { name: 'Add an invoice' }))
  fireEvent.change(screen.getByRole('combobox', { name: /^Month/ }), { target: { value: '2026-11' } })
  fireEvent.change(screen.getByLabelText(/^Engine/), { target: { value: 'gemini cli' } })
  fireEvent.change(screen.getByLabelText(/Invoiced amount/), { target: { value: '5' } })
  fireEvent.click(screen.getByRole('button', { name: 'Save invoice' }))
  await waitFor(() => expect(calls.some((c) => c.method === 'PUT')).toBe(true))
  expect(calls.find((c) => c.method === 'PUT')?.path).toBe(`${base}/2026-11/gemini%20cli`)
})

test('removing an invoice asks first and then deletes it', async () => {
  const calls = show([claude], { [`DELETE ${base}/2026-12/claude`]: { status: 204, body: null } })
  fireEvent.click(await screen.findByRole('button', { name: 'Remove invoice for claude, Dec 2026' }))
  expect(calls.some((c) => c.method === 'DELETE')).toBe(false)
  fireEvent.click(await screen.findByRole('button', { name: 'Remove invoice' }))
  await waitFor(() => expect(calls.some((c) => c.method === 'DELETE')).toBe(true))
  expect(await screen.findByText('Invoice removed.')).toBeTruthy()
})

test('a row with no invoice offers no remove', async () => {
  show([codex])
  await screen.findByRole('button', { name: 'Add invoice for codex, Dec 2026' })
  expect(screen.queryByRole('button', { name: /Remove invoice for/ })).toBeNull()
})

test.each([
  ['usage_invoice_amount', 'An invoice is an amount from 0 to 1,000,000 with at most 6 decimals.'],
  ['usage_invoice_month', 'Choose a month that isn’t in the future or older than the usage that is kept.'],
  ['usage_invoice_limit', 'A workspace can keep at most 1,000 invoices. Remove one first.'],
])('a refused save shows the translated %s', async (code, text) => {
  show([claude], { [`PUT ${base}/2026-12/claude`]: { status: 400, body: { error: 'refused', code } } })
  fireEvent.click(await screen.findByRole('button', { name: 'Edit invoice for claude, Dec 2026' }))
  fireEvent.click(screen.getByRole('button', { name: 'Save invoice' }))
  expect(await screen.findByText(text)).toBeTruthy()
})

test('a save refused for lack of prices links to the price table', async () => {
  show([claude], {
    [`PUT ${base}/2026-12/claude`]: { status: 409, body: { error: 'refused', code: 'usage_invoice_no_prices' } },
  })
  fireEvent.click(await screen.findByRole('button', { name: 'Edit invoice for claude, Dec 2026' }))
  fireEvent.click(screen.getByRole('button', { name: 'Save invoice' }))
  expect(await screen.findByText(/Add the model prices first: an invoice is in the currency/)).toBeTruthy()
  expect(screen.getByText('Add model prices first')).toBeTruthy()
})

test('a refused removal shows the translated error', async () => {
  show([claude], {
    [`DELETE ${base}/2026-12/claude`]: { status: 404, body: { error: 'gone', code: 'usage_invoice_not_found' } },
  })
  fireEvent.click(await screen.findByRole('button', { name: 'Remove invoice for claude, Dec 2026' }))
  fireEvent.click(await screen.findByRole('button', { name: 'Remove invoice' }))
  expect(await screen.findByText('No invoice is recorded for that month and engine.')).toBeTruthy()
})

test('a refused list shows the translated range error', async () => {
  show([], {
    [`GET ${base}?from=2026-07&to=2026-12`]: { status: 400, body: { error: 'range', code: 'usage_invoice_range' } },
  })
  expect(await screen.findByText(/Choose months, with the first not after the last/)).toBeTruthy()
})

test('a member never lists the tab and the section makes no request for them', async () => {
  expect(areasFor(me, member)).toEqual(['settings'])
  expect(tabsOf('settings', me).map((x) => x.tab)).not.toContain('prices')
  const calls = fakeFetch({})
  render(<SettingsPage me={me} workspace={member} area="admin" tab="prices" />)
  await act(async () => {})
  expect(screen.queryByRole('heading', { name: 'Provider invoices' })).toBeNull()
  expect(calls.some((c) => c.path.startsWith(base) || c.path.startsWith(pricesPath))).toBe(false)
})

test('the month window never reaches before the oldest month a person can choose', () => {
  const now = new Date('2026-12-19T10:00:00Z')
  expect(choosableMonths(now)).toHaveLength(13)
  expect(choosableMonths(now)[12]).toBe('2025-12')
  expect(windowEndingAt('2026-12', now)).toEqual({ from: '2026-07', to: '2026-12' })
  expect(windowEndingAt('2025-12', now)).toEqual({ from: '2025-12', to: '2025-12' })
  expect(shiftMonth('2026-01', -1)).toBe('2025-12')
})
