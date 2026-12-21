// @vitest-environment jsdom

import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { afterEach, expect, test, vi } from 'vitest'
import type { LegalHold, SpaceRetention as Window } from '../api'
import { setPreferences } from '../i18n'
import { endSession } from '../session'
import { fakeFetch } from '../test/fakes'
import { resetToasts } from '../ui/Toast'
import { longestDays, needsPreview, SpaceRetention } from './SpaceRetention'

afterEach(async () => {
  cleanup()
  endSession()
  resetToasts()
  window.localStorage.clear()
  await act(() => setPreferences({ user: null }))
  vi.unstubAllGlobals()
})

const URL = '/api/workspaces/1/spaces/4/retention'

const setting = (extra: Partial<Window> = {}): Window => ({
  space_id: 4,
  space_generation: 31,
  keep_days: null,
  server_keep_days: 90,
  effective_keep_days: 90,
  version: 0,
  updated_at: null,
  updated_by: null,
  ...extra,
})

const receipt = (count: number) => ({ keep_days: 30, receipt: { count, receipt: `mac-${count}` } })

const HOLDS = '/api/workspaces/1/legal-holds?state=in_force'
const SPACES = '/api/workspaces/1/agent-policy/spaces'

const hold = (extra: Partial<LegalHold> = {}): LegalHold => ({
  id: 7,
  kind: 'space',
  space_id: 4,
  space_generation: 31,
  from: null,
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
    [`GET ${SPACES}`]: { body: { spaces: [{ id: 4, name: 'Team', generation: 31 }] } },
    ...routes,
  })
}

const writes = (calls: ReturnType<typeof fakeFetch>) => calls.filter((c) => c.method === 'PUT')
const previews = (calls: ReturnType<typeof fakeFetch>) => calls.filter((c) => c.path === `${URL}/preview`)

async function open() {
  render(<SpaceRetention workspace={1} space={4} name="Team" />)
  fireEvent.click(await screen.findByRole('button', { name: 'Change the window…' }))
  return screen.findByRole('dialog', { name: 'Deleted records of Team' })
}

const choose = (dialog: HTMLElement, mode: 'server' | 'days') =>
  fireEvent.change(within(dialog).getByLabelText('This space keeps deleted records'), { target: { value: mode } })
const typeDays = (dialog: HTMLElement, days: string) =>
  fireEvent.change(within(dialog).getByLabelText(/^Days/), { target: { value: days } })
const typePassword = (dialog: HTMLElement) =>
  fireEvent.change(within(dialog).getByLabelText(/Your password/), { target: { value: 'secret' } })

test('it says what the server keeps, what the space has and what applies now', async () => {
  server(
    setting({
      keep_days: 30,
      effective_keep_days: 30,
      version: 2,
      updated_at: '2026-12-20T09:00:00.000Z',
      updated_by: { id: 1, name: 'Ann' },
    }),
  )
  render(<SpaceRetention workspace={1} space={4} name="Team" />)
  expect(await screen.findByText('90 days')).toBeTruthy()
  expect(screen.getAllByText('30 days')).toHaveLength(2)
  expect(screen.getByText(/^Set on .* by Ann\.$/)).toBeTruthy()
})

test('a window that follows a server that keeps for ever says so', async () => {
  server(setting({ server_keep_days: null, effective_keep_days: null }))
  render(<SpaceRetention workspace={1} space={4} name="Team" />)
  expect(await screen.findByText('For ever (the server’s setting is off)')).toBeTruthy()
  expect(screen.getByText('For ever')).toBeTruthy()
  expect(screen.getByText('Follows the server')).toBeTruthy()
})

test('a window cleared by the server’s shortening names no person', async () => {
  server(setting({ version: 3, updated_at: '2026-12-20T09:00:00.000Z', updated_by: null }))
  render(<SpaceRetention workspace={1} space={4} name="Team" />)
  expect(await screen.findByText(/^Cleared on .*\. The space follows the server\.$/)).toBeTruthy()
  expect(screen.queryByText(/Deleted user/)).toBeNull()
  expect(screen.queryByText(/ by /)).toBeNull()
})

test('a window set by an account that was deleted says so', async () => {
  server(setting({ keep_days: 30, effective_keep_days: 30, version: 1, updated_at: '2026-12-20T09:00:00.000Z' }))
  render(<SpaceRetention workspace={1} space={4} name="Team" />)
  expect(await screen.findByText(/^Set on .* by Deleted user\.$/)).toBeTruthy()
})

test('a window that is not shorter than the server’s now is called unused', async () => {
  server(
    setting({
      keep_days: 90,
      server_keep_days: 60,
      effective_keep_days: 60,
      version: 1,
      updated_at: '2026-12-20T09:00:00.000Z',
      updated_by: { id: 1, name: 'Ann' },
    }),
  )
  render(<SpaceRetention workspace={1} space={4} name="Team" />)
  expect(await screen.findByText(/isn’t used/)).toBeTruthy()
})

test('a failed read shows the error and offers no change', async () => {
  fakeFetch({ [`GET ${URL}`]: { status: 500, body: { error: 'down' } } })
  render(<SpaceRetention workspace={1} space={4} name="Team" />)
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

  expect(await within(dialog).findByText(/^12 deleted records of this space/)).toBeTruthy()
  expect(previews(calls)[0]?.body).toEqual({ space_generation: 31, keep_days: 30 })
  expect(writes(calls)).toHaveLength(0)
  const confirm = within(dialog).getByRole('button', { name: 'Shorten and save' }) as HTMLButtonElement
  expect(confirm.disabled).toBe(true)
  typePassword(dialog)
  await waitFor(() => expect(confirm.disabled).toBe(false))
  fireEvent.click(confirm)

  await waitFor(() => expect(writes(calls)).toHaveLength(1))
  expect(writes(calls)[0]?.body).toEqual({
    space_generation: 31,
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
  await within(dialog).findByText(/^3 deleted records/)
  typeDays(dialog, '20')
  expect(within(dialog).queryByText(/^3 deleted records/)).toBeNull()
  expect(within(dialog).queryByRole('button', { name: 'Shorten and save' })).toBeNull()
  expect(within(dialog).getByRole('button', { name: 'Preview what it removes' })).toBeTruthy()
  expect(writes(calls)).toHaveLength(0)
})

test('days that are not shorter than the server’s, or not a whole number, can’t be previewed', async () => {
  const calls = server(setting())
  const dialog = await open()
  const preview = within(dialog).getByRole('button', { name: 'Preview what it removes' }) as HTMLButtonElement
  for (const bad of ['', '0', '90', '91', '3.5', '-4', 'abc', '36501']) {
    typeDays(dialog, bad)
    expect(preview.disabled).toBe(true)
  }
  typeDays(dialog, '89')
  expect(preview.disabled).toBe(false)
  expect(previews(calls)).toHaveLength(0)
})

test('with the server keeping for ever any finite number up to the limit can be chosen', async () => {
  server(setting({ server_keep_days: null, effective_keep_days: null }))
  const dialog = await open()
  expect(within(dialog).getByText('A whole number from 1 to 36,500.')).toBeTruthy()
  const preview = within(dialog).getByRole('button', { name: 'Preview what it removes' }) as HTMLButtonElement
  typeDays(dialog, '36500')
  expect(preview.disabled).toBe(false)
  typeDays(dialog, '36501')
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
  expect(writes(calls)[0]?.body).toEqual({
    space_generation: 31,
    keep_days: 60,
    version: 2,
    password: 'secret',
    code: '',
  })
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
  expect(writes(calls)[0]?.body).toEqual({
    space_generation: 31,
    keep_days: null,
    version: 2,
    password: 'secret',
    code: '',
  })
})

test('with no window of its own there is nothing to clear', async () => {
  server(setting())
  const dialog = await open()
  choose(dialog, 'server')
  expect((within(dialog).getByRole('button', { name: 'Save' }) as HTMLButtonElement).disabled).toBe(true)
})

test('a server value that leaves no room offers only to follow the server', async () => {
  server(setting({ server_keep_days: 1, effective_keep_days: 1 }))
  const dialog = await open()
  expect(within(dialog).getByText(/leaves no shorter window/)).toBeTruthy()
  expect(within(dialog).queryByRole('option', { name: 'For a shorter time' })).toBeNull()
})

test('a count that grew is shown again and nothing is saved until it is confirmed again', async () => {
  let previewed = 0
  const calls = server(setting({ version: 1 }), {
    [`POST ${URL}/preview`]: () => ({ body: receipt(previewed++ === 0 ? 12 : 19) }),
    [`PUT ${URL}`]: {
      status: 409,
      body: { error: 'x', code: 'space_retention_confirmation_required', params: { count: 19 } },
    },
  })
  const dialog = await open()
  typeDays(dialog, '30')
  fireEvent.click(within(dialog).getByRole('button', { name: 'Preview what it removes' }))
  await within(dialog).findByText(/^12 deleted records/)
  typePassword(dialog)
  const confirm = within(dialog).getByRole('button', { name: 'Shorten and save' }) as HTMLButtonElement
  await waitFor(() => expect(confirm.disabled).toBe(false))
  fireEvent.click(confirm)

  expect(await within(dialog).findByText(/^19 deleted records/)).toBeTruthy()
  expect(within(dialog).getByText(/The number changed since you last looked/)).toBeTruthy()
  expect(within(dialog).getByText(/needs the preview first/)).toBeTruthy()
  expect(previews(calls)).toHaveLength(2)
  expect(writes(calls)).toHaveLength(1)
  expect((within(dialog).getByLabelText(/Your password/) as HTMLInputElement).value).toBe('')
})

test('a window changed elsewhere is read again, and the old preview is dropped', async () => {
  let reads = 0
  const calls = server(
    () => (reads++ === 0 ? setting({ version: 1 }) : setting({ keep_days: 20, effective_keep_days: 20, version: 2 })),
    {
      [`POST ${URL}/preview`]: { body: receipt(5) },
      [`PUT ${URL}`]: { status: 409, body: { error: 'x', code: 'space_retention_changed', params: { version: 2 } } },
    },
  )
  const dialog = await open()
  typeDays(dialog, '10')
  fireEvent.click(within(dialog).getByRole('button', { name: 'Preview what it removes' }))
  await within(dialog).findByText(/^5 deleted records/)
  typePassword(dialog)
  const confirm = within(dialog).getByRole('button', { name: 'Shorten and save' }) as HTMLButtonElement
  await waitFor(() => expect(confirm.disabled).toBe(false))
  fireEvent.click(confirm)

  expect(await within(dialog).findByText(/was changed somewhere else/)).toBeTruthy()
  await waitFor(() => expect(calls.filter((c) => c.method === 'GET' && c.path === URL)).toHaveLength(2))
  await waitFor(() => expect(within(dialog).getAllByText('20 days').length).toBeGreaterThan(0))
  expect(within(dialog).queryByText(/^5 deleted records/)).toBeNull()
  expect(within(dialog).getByRole('button', { name: 'Preview what it removes' })).toBeTruthy()
})

test('a space under a legal hold says under what applies now that everything is kept for now', async () => {
  server(setting(), {}, [hold(), hold({ id: 11, space_id: 5, space_generation: 2 })])
  render(<SpaceRetention workspace={1} space={4} name="Team" />)
  expect(await screen.findByText(/A legal hold keeps every deleted record of this space for now/)).toBeTruthy()
  cleanup()

  server(setting(), {}, [hold({ space_generation: 30 }), hold({ id: 12, space_id: 9 })])
  render(<SpaceRetention workspace={1} space={4} name="Team" />)
  await screen.findByText('Applies now')
  await waitFor(() => expect(fetch).toHaveBeenCalledTimes(3))
  await act(async () => {})
  expect(screen.queryByText(/A legal hold keeps every deleted record/)).toBeNull()
})

test('the preview says a hold is in force only when one is', async () => {
  server(setting(), { [`POST ${URL}/preview`]: { body: receipt(2) } }, [hold()])
  let dialog = await open()
  typeDays(dialog, '30')
  fireEvent.click(within(dialog).getByRole('button', { name: 'Preview what it removes' }))
  await within(dialog).findByText(/^2 deleted records/)
  expect(within(dialog).getByText(/A legal hold is in force on this space, so none of them is removed/)).toBeTruthy()
  cleanup()

  server(setting(), { [`POST ${URL}/preview`]: { body: receipt(2) } })
  dialog = await open()
  typeDays(dialog, '30')
  fireEvent.click(within(dialog).getByRole('button', { name: 'Preview what it removes' }))
  await within(dialog).findByText(/^2 deleted records/)
  expect(within(dialog).getByText(/If a legal hold is placed on the space/)).toBeTruthy()
  expect(within(dialog).queryByText(/is in force on this space/)).toBeNull()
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
  await within(dialog).findByText(/^2 deleted records/)
  expect(within(dialog).getByText(/could not be read yet/)).toBeTruthy()
  expect(within(dialog).queryByText(/If a legal hold is placed on the space/)).toBeNull()
  expect(within(dialog).queryByText(/so none of them is removed/)).toBeNull()
  release({ body: { holds: [] } })
  await waitFor(() => expect(within(dialog).getByText(/If a legal hold is placed on the space/)).toBeTruthy())
  expect(within(dialog).queryByText(/could not be read yet/)).toBeNull()
  cleanup()

  server(setting(), {
    [`POST ${URL}/preview`]: { body: receipt(2) },
    [`GET ${HOLDS}`]: { status: 500, body: { error: 'down' } },
  })
  dialog = await open()
  typeDays(dialog, '30')
  fireEvent.click(within(dialog).getByRole('button', { name: 'Preview what it removes' }))
  await within(dialog).findByText(/^2 deleted records/)
  await act(async () => {})
  expect(within(dialog).getByText(/could not be read yet/)).toBeTruthy()
  expect(within(dialog).queryByText(/If a legal hold is placed on the space/)).toBeNull()
})

test('the preview names no hold as absent when the spaces list failed to load', async () => {
  server(setting(), {
    [`POST ${URL}/preview`]: { body: receipt(2) },
    [`GET ${SPACES}`]: { status: 500, body: { error: 'down' } },
  })
  const dialog = await open()
  typeDays(dialog, '30')
  fireEvent.click(within(dialog).getByRole('button', { name: 'Preview what it removes' }))
  await within(dialog).findByText(/^2 deleted records/)
  await act(async () => {})
  expect(within(dialog).getByText(/could not be read yet/)).toBeTruthy()
  expect(within(dialog).queryByText(/If a legal hold is placed on the space/)).toBeNull()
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

test('a space that was replaced under its number closes the dialog with that error and reads nothing again', async () => {
  const calls = server(setting({ version: 1 }), {
    [`POST ${URL}/preview`]: { body: receipt(5) },
    [`PUT ${URL}`]: { status: 409, body: { error: 'x', code: 'space_retention_space_changed' } },
  })
  const dialog = await open()
  typeDays(dialog, '10')
  fireEvent.click(within(dialog).getByRole('button', { name: 'Preview what it removes' }))
  await within(dialog).findByText(/^5 deleted records/)
  typePassword(dialog)
  const confirm = within(dialog).getByRole('button', { name: 'Shorten and save' }) as HTMLButtonElement
  await waitFor(() => expect(confirm.disabled).toBe(false))
  fireEvent.click(confirm)

  await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
  expect(await screen.findByText(/This isn’t the shared space you meant/)).toBeTruthy()
  expect(calls.filter((c) => c.method === 'GET' && c.path === URL)).toHaveLength(1)
})

test('the helpers: the longest window is one day under the server’s, and only a shortening needs a preview', () => {
  expect(longestDays(90)).toBe(89)
  expect(longestDays(1)).toBe(0)
  expect(longestDays(null)).toBe(36500)
  expect(longestDays(99999)).toBe(36500)
  expect(needsPreview(null, 36500)).toBe(true)
  expect(needsPreview(30, 20)).toBe(true)
  expect(needsPreview(30, 30)).toBe(false)
  expect(needsPreview(30, 60)).toBe(false)
})
