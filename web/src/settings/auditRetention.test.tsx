// @vitest-environment jsdom

import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { afterEach, expect, test, vi } from 'vitest'
import type { LegalHold, AuditRetention as Window } from '../api'
import { setPreferences } from '../i18n'
import { endSession } from '../session'
import { fakeFetch } from '../test/fakes'
import { resetToasts } from '../ui/Toast'
import { AuditRetention, longestDays } from './AuditRetention'

afterEach(async () => {
  cleanup()
  endSession()
  resetToasts()
  window.localStorage.clear()
  await act(() => setPreferences({ user: null }))
  vi.unstubAllGlobals()
})

const URL = '/api/workspaces/1/audit-retention'
const HOLDS = '/api/workspaces/1/legal-holds?state=in_force'

const setting = (extra: Partial<Window> = {}): Window => ({
  keep_days: null,
  server_keep_days: 365,
  effective_keep_days: 365,
  version: 0,
  updated_at: null,
  updated_by: null,
  ...extra,
})

const receipt = (count: number) => ({ keep_days: 30, receipt: { count, receipt: `mac-${count}` } })

const hold = (extra: Partial<LegalHold> = {}): LegalHold => ({
  id: 7,
  kind: 'audit_range',
  space_id: null,
  space_generation: null,
  from: '2026-01-01T00:00:00.000Z',
  to: null,
  label: 'Case 12',
  placed_at: '2026-12-20T09:00:00.000Z',
  placed_by: { id: 1, name: 'Ann' },
  released_at: null,
  released_by: null,
  ...extra,
})

function server(reply: Window | (() => Window), routes: Record<string, object> = {}, holds: LegalHold[] = []) {
  return fakeFetch({
    [`GET ${URL}`]: () => ({ body: typeof reply === 'function' ? reply() : reply }),
    [`GET ${HOLDS}`]: { body: { holds } },
    ...routes,
  })
}

const writes = (calls: ReturnType<typeof fakeFetch>) => calls.filter((c) => c.method === 'PUT')
const previews = (calls: ReturnType<typeof fakeFetch>) => calls.filter((c) => c.path === `${URL}/preview`)

async function open() {
  render(<AuditRetention workspace={1} />)
  fireEvent.click(await screen.findByRole('button', { name: 'Change the window…' }))
  return screen.findByRole('dialog', { name: 'Audit log retention' })
}

const choose = (dialog: HTMLElement, mode: 'server' | 'days') =>
  fireEvent.change(within(dialog).getByLabelText('This workspace keeps audit events'), { target: { value: mode } })
const typeDays = (dialog: HTMLElement, days: string) =>
  fireEvent.change(within(dialog).getByLabelText(/^Days/), { target: { value: days } })
const typePassword = (dialog: HTMLElement) =>
  fireEvent.change(within(dialog).getByLabelText(/Your password/), { target: { value: 'secret' } })

test('it says what the server keeps, what the workspace has, what applies now and who set it', async () => {
  server(
    setting({
      keep_days: 30,
      effective_keep_days: 30,
      version: 2,
      updated_at: '2026-12-20T09:00:00.000Z',
      updated_by: { id: 1, name: 'Ann' },
    }),
  )
  render(<AuditRetention workspace={1} />)
  expect(await screen.findByText('365 days')).toBeTruthy()
  expect(screen.getAllByText('30 days')).toHaveLength(2)
  expect(screen.getByText(/^Set on .* by Ann\.$/)).toBeTruthy()
  expect(screen.getByText(/legal hold events are kept for as long as the server’s value says/)).toBeTruthy()
})

test('a window that follows a server that keeps for ever says so', async () => {
  server(setting({ server_keep_days: null, effective_keep_days: null }))
  render(<AuditRetention workspace={1} />)
  expect(await screen.findByText('For ever (the server’s setting is off)')).toBeTruthy()
  expect(screen.getByText('For ever')).toBeTruthy()
  expect(screen.getByText('Follows the server')).toBeTruthy()
})

test('a window cleared by the server’s shortening names no person', async () => {
  server(setting({ version: 3, updated_at: '2026-12-20T09:00:00.000Z', updated_by: null }))
  render(<AuditRetention workspace={1} />)
  expect(await screen.findByText(/^Cleared on .*\. The workspace follows the server\.$/)).toBeTruthy()
  expect(screen.queryByText(/Deleted user/)).toBeNull()
})

test('a window set by an account that was deleted says so', async () => {
  server(setting({ keep_days: 30, effective_keep_days: 30, version: 1, updated_at: '2026-12-20T09:00:00.000Z' }))
  render(<AuditRetention workspace={1} />)
  expect(await screen.findByText(/^Set on .* by Deleted user\.$/)).toBeTruthy()
})

test('a window that is not shorter than the server’s now is called unused', async () => {
  server(setting({ keep_days: 90, server_keep_days: 60, effective_keep_days: 60, version: 1 }))
  render(<AuditRetention workspace={1} />)
  expect(await screen.findByText(/isn’t used/)).toBeTruthy()
})

test('a failed read shows the error and offers no change', async () => {
  fakeFetch({ [`GET ${URL}`]: { status: 500, body: { error: 'down' } } })
  render(<AuditRetention workspace={1} />)
  expect(await screen.findByRole('alert')).toBeTruthy()
  expect(screen.queryByRole('button', { name: 'Change the window…' })).toBeNull()
})

test('shortening previews first, then sends the receipt, the version and the password', async () => {
  const calls = server(setting({ version: 4 }), {
    [`POST ${URL}/preview`]: { body: receipt(12) },
    [`PUT ${URL}`]: { body: setting({ keep_days: 30, effective_keep_days: 30, version: 5 }) },
  })
  const dialog = await open()
  expect((within(dialog).getByRole('button', { name: 'Preview what it removes' }) as HTMLButtonElement).disabled).toBe(
    true,
  )
  typeDays(dialog, '30')
  expect(within(dialog).queryByLabelText(/Your password/)).toBeNull()
  expect(within(dialog).queryByRole('button', { name: 'Shorten and save' })).toBeNull()
  fireEvent.click(within(dialog).getByRole('button', { name: 'Preview what it removes' }))

  expect(await within(dialog).findByText(/^12 audit events of this workspace/)).toBeTruthy()
  expect(previews(calls)[0]?.body).toEqual({ keep_days: 30 })
  expect(writes(calls)).toHaveLength(0)
  const confirm = within(dialog).getByRole('button', { name: 'Shorten and save' }) as HTMLButtonElement
  expect(confirm.disabled).toBe(true)
  typePassword(dialog)
  await waitFor(() => expect(confirm.disabled).toBe(false))
  fireEvent.click(confirm)

  await waitFor(() => expect(writes(calls)).toHaveLength(1))
  expect(writes(calls)[0]?.body).toEqual({
    keep_days: 30,
    version: 4,
    receipt: { count: 12, receipt: 'mac-12' },
    password: 'secret',
    code: '',
  })
  await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
  expect(await screen.findByText('Window saved')).toBeTruthy()
})

test('a count of nothing is said as nothing, and it still needs the preview', async () => {
  const calls = server(setting(), { [`POST ${URL}/preview`]: { body: receipt(0) } })
  const dialog = await open()
  typeDays(dialog, '30')
  fireEvent.click(within(dialog).getByRole('button', { name: 'Preview what it removes' }))
  expect(await within(dialog).findByText(/Nothing would be removed/)).toBeTruthy()
  expect(previews(calls)).toHaveLength(1)
})

test('changing the days after a preview drops it, and a new preview is needed', async () => {
  const calls = server(setting(), { [`POST ${URL}/preview`]: { body: receipt(3) } })
  const dialog = await open()
  typeDays(dialog, '30')
  fireEvent.click(within(dialog).getByRole('button', { name: 'Preview what it removes' }))
  await within(dialog).findByText(/^3 audit events/)
  typeDays(dialog, '40')
  expect(within(dialog).queryByText(/^3 audit events/)).toBeNull()
  expect(within(dialog).queryByRole('button', { name: 'Shorten and save' })).toBeNull()
  expect(within(dialog).getByRole('button', { name: 'Preview what it removes' })).toBeTruthy()
  expect(writes(calls)).toHaveLength(0)
})

test('days under the floor, not shorter than the server’s or not whole numbers can’t be previewed', async () => {
  const calls = server(setting({ server_keep_days: 90, effective_keep_days: 90 }))
  const dialog = await open()
  const preview = within(dialog).getByRole('button', { name: 'Preview what it removes' }) as HTMLButtonElement
  for (const bad of ['', '0', '1', '29', '90', '91', '35.5', '-40', 'abc', '36501']) {
    typeDays(dialog, bad)
    expect(preview.disabled).toBe(true)
  }
  typeDays(dialog, '29')
  expect(within(dialog).getByText(/A workspace keeps its audit events for at least 30 days/)).toBeTruthy()
  for (const same of ['90', '120', '36500']) {
    typeDays(dialog, same)
    expect(within(dialog).getByText(/can only keep its audit events for less time than the server does/)).toBeTruthy()
  }
  for (const bad of ['35.5', 'abc', '-40', '36501']) {
    typeDays(dialog, bad)
    expect(within(dialog).getByText('Give the days as a whole number from 30 to 36500.')).toBeTruthy()
  }
  typeDays(dialog, '30')
  expect(preview.disabled).toBe(false)
  typeDays(dialog, '89')
  expect(preview.disabled).toBe(false)
  expect(previews(calls)).toHaveLength(0)
})

test('enter in the days field previews when a preview is needed and does nothing while the days are not valid', async () => {
  const calls = server(setting(), { [`POST ${URL}/preview`]: { body: receipt(6) } })
  const dialog = await open()
  const field = within(dialog).getByLabelText(/^Days/)
  typeDays(dialog, '9')
  fireEvent.keyDown(field, { key: 'Enter' })
  expect(previews(calls)).toHaveLength(0)
  typeDays(dialog, '30')
  fireEvent.keyDown(field, { key: 'Enter' })
  expect(await within(dialog).findByText(/^6 audit events/)).toBeTruthy()
  expect(previews(calls)).toHaveLength(1)
  expect(previews(calls)[0]?.body).toEqual({ keep_days: 30 })
  fireEvent.keyDown(field, { key: 'Enter' })
  expect(previews(calls)).toHaveLength(1)
  expect(writes(calls)).toHaveLength(0)
})

test('days changed after a preview drop the password, and enter in the days field sends no write', async () => {
  const calls = server(setting({ version: 1 }), {
    [`POST ${URL}/preview`]: { body: receipt(6) },
    [`PUT ${URL}`]: { body: setting({ keep_days: 31, effective_keep_days: 31, version: 2 }) },
  })
  const dialog = await open()
  typeDays(dialog, '30')
  fireEvent.click(within(dialog).getByRole('button', { name: 'Preview what it removes' }))
  await within(dialog).findByText(/^6 audit events/)
  typePassword(dialog)
  typeDays(dialog, '31')
  expect(within(dialog).queryByLabelText(/Your password/)).toBeNull()
  const form = dialog.querySelector('form') as HTMLFormElement
  fireEvent.submit(form)
  fireEvent.keyDown(within(dialog).getByLabelText(/^Days/), { key: 'Enter' })
  await within(dialog).findByText(/^6 audit events/)
  expect(previews(calls).map((c) => c.body)).toEqual([{ keep_days: 30 }, { keep_days: 31 }])
  expect(writes(calls)).toHaveLength(0)
  expect((within(dialog).getByLabelText(/Your password/) as HTMLInputElement).value).toBe('')
  expect((within(dialog).getByRole('button', { name: 'Shorten and save' }) as HTMLButtonElement).disabled).toBe(true)
})

test('with the server keeping for ever any number from the floor to the limit can be chosen', async () => {
  server(setting({ server_keep_days: null, effective_keep_days: null }))
  const dialog = await open()
  expect(within(dialog).getByText('A whole number from 30 to 36,500.')).toBeTruthy()
  const preview = within(dialog).getByRole('button', { name: 'Preview what it removes' }) as HTMLButtonElement
  typeDays(dialog, '30')
  expect(preview.disabled).toBe(false)
  typeDays(dialog, '36500')
  expect(preview.disabled).toBe(false)
  typeDays(dialog, '36501')
  expect(preview.disabled).toBe(true)
  typeDays(dialog, '29')
  expect(preview.disabled).toBe(true)
})

test('a longer window that is still shorter than the server’s needs no preview', async () => {
  const calls = server(setting({ keep_days: 30, effective_keep_days: 30, version: 2 }), {
    [`PUT ${URL}`]: { body: setting({ keep_days: 60, effective_keep_days: 60, version: 3 }) },
  })
  const dialog = await open()
  typeDays(dialog, '60')
  expect(within(dialog).queryByRole('button', { name: 'Preview what it removes' })).toBeNull()
  typePassword(dialog)
  const save = within(dialog).getByRole('button', { name: 'Save' }) as HTMLButtonElement
  await waitFor(() => expect(save.disabled).toBe(false))
  fireEvent.click(save)
  await waitFor(() => expect(writes(calls)).toHaveLength(1))
  expect(writes(calls)[0]?.body).toEqual({ keep_days: 60, version: 2, password: 'secret', code: '' })
  expect(previews(calls)).toHaveLength(0)
})

test('following the server again sends null and no receipt', async () => {
  const calls = server(setting({ keep_days: 30, effective_keep_days: 30, version: 2 }), {
    [`PUT ${URL}`]: { body: setting({ version: 3 }) },
  })
  const dialog = await open()
  choose(dialog, 'server')
  expect(within(dialog).getByText(/Nothing is deleted by this/)).toBeTruthy()
  typePassword(dialog)
  const save = within(dialog).getByRole('button', { name: 'Save' }) as HTMLButtonElement
  await waitFor(() => expect(save.disabled).toBe(false))
  fireEvent.click(save)
  await waitFor(() => expect(writes(calls)).toHaveLength(1))
  expect(writes(calls)[0]?.body).toEqual({ keep_days: null, version: 2, password: 'secret', code: '' })
})

test('with no window of its own there is nothing to clear', async () => {
  server(setting())
  const dialog = await open()
  choose(dialog, 'server')
  expect((within(dialog).getByRole('button', { name: 'Save' }) as HTMLButtonElement).disabled).toBe(true)
})

test('a server value that leaves no room for the floor offers only to follow the server', async () => {
  server(setting({ server_keep_days: 30, effective_keep_days: 30 }))
  const dialog = await open()
  expect(
    within(dialog).getByText('The server’s value leaves no shorter window of at least 30 days to choose.'),
  ).toBeTruthy()
  expect(within(dialog).queryByRole('option', { name: 'For a shorter time' })).toBeNull()
})

test('the preview names no hold as absent while the holds are not known, and not when they failed to load', async () => {
  let release: (v: { body: object }) => void = () => {}
  const gate = new Promise<{ body: object }>((resolve) => {
    release = resolve
  })
  server(setting(), { [`POST ${URL}/preview`]: { body: receipt(2) }, [`GET ${HOLDS}`]: () => gate })
  let dialog = await open()
  typeDays(dialog, '30')
  fireEvent.click(within(dialog).getByRole('button', { name: 'Preview what it removes' }))
  await within(dialog).findByText(/^2 audit events/)
  expect(within(dialog).getByText(/could not be read yet/)).toBeTruthy()
  expect(within(dialog).queryByText(/If a hold is placed on a range/)).toBeNull()
  release({ body: { holds: [] } })
  await waitFor(() => expect(within(dialog).getByText(/If a hold is placed on a range/)).toBeTruthy())
  cleanup()

  server(setting(), {
    [`POST ${URL}/preview`]: { body: receipt(2) },
    [`GET ${HOLDS}`]: { status: 500, body: { error: 'down' } },
  })
  dialog = await open()
  typeDays(dialog, '30')
  fireEvent.click(within(dialog).getByRole('button', { name: 'Preview what it removes' }))
  await within(dialog).findByText(/^2 audit events/)
  await act(async () => {})
  expect(within(dialog).getByText(/could not be read yet/)).toBeTruthy()
  expect(within(dialog).queryByText(/If a hold is placed on a range/)).toBeNull()
})

test('a count that grew is shown again and nothing is saved until it is confirmed again', async () => {
  let previewed = 0
  const calls = server(setting({ version: 1 }), {
    [`POST ${URL}/preview`]: () => ({ body: receipt(previewed++ === 0 ? 12 : 19) }),
    [`PUT ${URL}`]: {
      status: 409,
      body: { error: 'x', code: 'audit_retention_confirmation_required', params: { count: 19 } },
    },
  })
  const dialog = await open()
  typeDays(dialog, '30')
  fireEvent.click(within(dialog).getByRole('button', { name: 'Preview what it removes' }))
  await within(dialog).findByText(/^12 audit events/)
  typePassword(dialog)
  const confirm = within(dialog).getByRole('button', { name: 'Shorten and save' }) as HTMLButtonElement
  await waitFor(() => expect(confirm.disabled).toBe(false))
  fireEvent.click(confirm)

  expect(await within(dialog).findByText(/^19 audit events/)).toBeTruthy()
  expect(within(dialog).getByText(/The number changed since you last looked/)).toBeTruthy()
  expect(within(dialog).getByText(/needs the preview first/)).toBeTruthy()
  expect(previews(calls)).toHaveLength(2)
  expect(writes(calls)).toHaveLength(1)
  expect((within(dialog).getByLabelText(/Your password/) as HTMLInputElement).value).toBe('')
})

test('a window changed elsewhere is read again, and the old preview is dropped', async () => {
  let reads = 0
  const calls = server(
    () => (reads++ === 0 ? setting({ version: 1 }) : setting({ keep_days: 40, effective_keep_days: 40, version: 2 })),
    {
      [`POST ${URL}/preview`]: { body: receipt(5) },
      [`PUT ${URL}`]: { status: 409, body: { error: 'x', code: 'audit_retention_changed', params: { version: 2 } } },
    },
  )
  const dialog = await open()
  typeDays(dialog, '30')
  fireEvent.click(within(dialog).getByRole('button', { name: 'Preview what it removes' }))
  await within(dialog).findByText(/^5 audit events/)
  typePassword(dialog)
  const confirm = within(dialog).getByRole('button', { name: 'Shorten and save' }) as HTMLButtonElement
  await waitFor(() => expect(confirm.disabled).toBe(false))
  fireEvent.click(confirm)

  expect(await within(dialog).findByText(/was changed somewhere else/)).toBeTruthy()
  await waitFor(() => expect(calls.filter((c) => c.method === 'GET' && c.path === URL)).toHaveLength(2))
  await waitFor(() => expect(within(dialog).getAllByText('40 days').length).toBeGreaterThan(0))
  expect(within(dialog).queryByText(/^5 audit events/)).toBeNull()
  expect(within(dialog).getByRole('button', { name: 'Preview what it removes' })).toBeTruthy()
})

test('a refused password keeps the dialog and saves nothing', async () => {
  const calls = server(setting({ version: 1 }), {
    [`POST ${URL}/preview`]: { body: receipt(2) },
    [`PUT ${URL}`]: { status: 403, body: { error: 'x', code: 'wrong_password' } },
  })
  const dialog = await open()
  typeDays(dialog, '30')
  fireEvent.click(within(dialog).getByRole('button', { name: 'Preview what it removes' }))
  await within(dialog).findByText(/^2 audit events/)
  typePassword(dialog)
  const confirm = within(dialog).getByRole('button', { name: 'Shorten and save' }) as HTMLButtonElement
  await waitFor(() => expect(confirm.disabled).toBe(false))
  fireEvent.click(confirm)
  expect(await within(dialog).findByRole('alert')).toBeTruthy()
  expect(screen.getByRole('dialog')).toBeTruthy()
  expect(screen.queryByText('Window saved')).toBeNull()
  expect(calls.filter((c) => c.method === 'GET' && c.path === URL)).toHaveLength(1)
})

test('a hold on a range of the audit log is said to win, and only a hold of that kind', async () => {
  server(setting(), {}, [hold()])
  render(<AuditRetention workspace={1} />)
  expect(await screen.findByText(/A legal hold on a range of the audit log keeps the events it covers/)).toBeTruthy()
  expect(screen.getByText(/Holds win\./)).toBeTruthy()
  cleanup()

  server(setting(), {}, [hold({ kind: 'space', space_id: 4, space_generation: 3, from: null })])
  render(<AuditRetention workspace={1} />)
  await screen.findByText('Applies now')
  await waitFor(() => expect(fetch).toHaveBeenCalledTimes(2))
  await act(async () => {})
  expect(screen.queryByText(/A legal hold on a range/)).toBeNull()
})

test('the preview says a hold is in force only when one is', async () => {
  server(setting(), { [`POST ${URL}/preview`]: { body: receipt(2) } }, [hold()])
  let dialog = await open()
  typeDays(dialog, '30')
  fireEvent.click(within(dialog).getByRole('button', { name: 'Preview what it removes' }))
  await within(dialog).findByText(/^2 audit events/)
  expect(
    within(dialog).getByText(/is in force, so the events it covers are not removed until it is released/),
  ).toBeTruthy()
  cleanup()

  server(setting(), { [`POST ${URL}/preview`]: { body: receipt(2) } })
  dialog = await open()
  typeDays(dialog, '30')
  fireEvent.click(within(dialog).getByRole('button', { name: 'Preview what it removes' }))
  await within(dialog).findByText(/^2 audit events/)
  expect(within(dialog).getByText(/leaves out events that follow the server’s value only/)).toBeTruthy()
  expect(within(dialog).queryByText(/is in force, so/)).toBeNull()
})

test('the preview’s result is announced from a region that stays mounted, and focus moves to it', async () => {
  server(setting(), { [`POST ${URL}/preview`]: { body: receipt(4) } })
  const dialog = await open()
  const before = [...dialog.querySelectorAll('[aria-live="polite"]')]
  expect(within(dialog).queryByRole('region', { name: 'What this change would remove' })).toBeNull()
  typeDays(dialog, '30')
  const button = within(dialog).getByRole('button', { name: 'Preview what it removes' })
  button.focus()
  fireEvent.click(button)
  const result = await within(dialog).findByRole('region', { name: 'What this change would remove' })
  const live = result.closest('[aria-live="polite"]')
  expect(live).not.toBeNull()
  expect(before).toContain(live)
  await waitFor(() => expect(document.activeElement).toBe(result))
})

test('the longest window is one day under the server’s, up to the limit', () => {
  expect(longestDays(365)).toBe(364)
  expect(longestDays(30)).toBe(29)
  expect(longestDays(null)).toBe(36500)
  expect(longestDays(99999)).toBe(36500)
})
