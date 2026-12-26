// @vitest-environment jsdom

import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'
import type { ServerSetting, ServerSettingsImpact } from '../api'
import { setPreferences } from '../i18n'
import { beginSession, endSession } from '../session'
import { fakeFetch } from '../test/fakes'
import { readLocale } from '../test/locales'
import { ServerTab } from './ServerTab'
import { SETTING_GROUPS } from './serverSettings'

const get = 'GET /api/workspaces/1/server-settings'
const patch = 'PATCH /api/workspaces/1/server-settings'
const impact = 'POST /api/workspaces/1/server-settings/impact'

beforeEach(async () => {
  await setPreferences({ user: null, workspace: null })
})
afterEach(() => {
  cleanup()
  endSession()
  vi.unstubAllGlobals()
})

const setting = (over: Partial<ServerSetting> = {}): ServerSetting => ({
  name: 'storage_quota_user',
  group: 'retention',
  value: '10GiB',
  source: 'screen',
  secret: false,
  editable: true,
  restart_required: false,
  pending_restart: false,
  saved_ignored: false,
  guarded: false,
  ...over,
})

const preview = (over: Partial<ServerSettingsImpact> = {}): { body: ServerSettingsImpact } => ({
  body: { settings: [], over: [], receipts: [], removals: [], ...over },
})

const rowOf = (name: string) => {
  const row = screen.getByText(name, { selector: 'code' }).closest('li')
  if (!row) throw new Error(`no row for ${name}`)
  return row as HTMLElement
}
const edit = (name: string) => {
  const row = rowOf(name)
  fireEvent.click(within(row).getByRole('button', { name: /^Edit / }))
  return row
}
const typeInto = (row: HTMLElement, label: string, value: string) =>
  fireEvent.change(within(row).getByLabelText(label), { target: { value } })
const save = (row: HTMLElement) => fireEvent.click(within(row).getByRole('button', { name: 'Save' }))
const only = (calls: { method: string; body: unknown; path: string }[], method: string, suffix = '') =>
  calls.filter((c) => c.method === method && c.path.endsWith(suffix || 'server-settings')).map((c) => c.body)

const quotaOver = {
  setting: 'storage_quota_user',
  unit: 'private_spaces' as const,
  count: 4,
  of: 20,
}
const auditCut = { setting: 'audit_retention', unit: 'audit_events' as const, count: 1234 }
const auditReceipt = { setting: 'audit_retention', count: 1234, receipt: 'r-audit' }

test('a lowered quota shows how many personal spaces are over it, says nothing is removed, and saves only after Lower and save', async () => {
  const calls = fakeFetch({
    [get]: { body: { settings: [setting()] } },
    [impact]: preview({ over: [quotaOver] }),
    [patch]: { body: { settings: [setting({ value: '1GiB' })] } },
  })
  render(<ServerTab workspace={1} groups={SETTING_GROUPS} />)
  await screen.findByText('Storage quota per personal space')
  const row = edit('storage_quota_user')
  typeInto(row, 'Storage quota per personal space', '1GiB')
  save(row)
  const dialog = await screen.findByRole('alertdialog')
  expect(dialog.textContent).toContain('4 of 20 personal spaces are over the new quota.')
  expect(dialog.textContent).toContain('Nothing is removed.')
  expect(dialog.textContent).toContain('a write that adds to it is refused')
  expect(dialog.textContent).toContain(
    'People can still delete, but a deleted document’s older versions stay in history.',
  )
  expect(only(calls, 'PATCH')).toEqual([])
  expect(only(calls, 'POST', 'impact')).toEqual([
    { changes: [{ name: 'storage_quota_user', value: '1GiB', expected: '10GiB' }] },
  ])
  fireEvent.click(within(dialog).getByRole('button', { name: 'Lower and save' }))
  await screen.findByText('Saved. It is in use now.')
  expect(only(calls, 'PATCH')).toEqual([
    { changes: [{ name: 'storage_quota_user', value: '1GiB', expected: '10GiB' }] },
  ])
})

test('Cancel on the over-limit dialog sends no save and keeps the edit open', async () => {
  const calls = fakeFetch({
    [get]: { body: { settings: [setting()] } },
    [impact]: preview({ over: [quotaOver] }),
    [patch]: { body: { settings: [setting()] } },
  })
  render(<ServerTab workspace={1} groups={SETTING_GROUPS} />)
  await screen.findByText('Storage quota per personal space')
  const row = edit('storage_quota_user')
  typeInto(row, 'Storage quota per personal space', '1GiB')
  save(row)
  fireEvent.click(within(await screen.findByRole('alertdialog')).getByRole('button', { name: 'Cancel' }))
  await waitFor(() => expect(screen.queryByRole('alertdialog')).toBeNull())
  expect(only(calls, 'PATCH')).toEqual([])
  expect((within(row).getByLabelText('Storage quota per personal space') as HTMLInputElement).value).toBe('1GiB')
})

test('a raised limit is saved at once: the preview has nothing to show, so there is no dialog and no receipts', async () => {
  const calls = fakeFetch({
    [get]: { body: { settings: [setting()] } },
    [impact]: preview(),
    [patch]: { body: { settings: [setting({ value: '20GiB' })] } },
  })
  render(<ServerTab workspace={1} groups={SETTING_GROUPS} />)
  await screen.findByText('Storage quota per personal space')
  const row = edit('storage_quota_user')
  typeInto(row, 'Storage quota per personal space', '20GiB')
  save(row)
  await screen.findByText('Saved. It is in use now.')
  expect(screen.queryByRole('alertdialog')).toBeNull()
  expect(only(calls, 'PATCH')).toEqual([
    { changes: [{ name: 'storage_quota_user', value: '20GiB', expected: '10GiB' }] },
  ])
  expect(Object.keys(only(calls, 'PATCH')[0] as object)).toEqual(['changes'])
})

test('a lowered quota that puts nothing over still says so before it saves', async () => {
  fakeFetch({
    [get]: { body: { settings: [setting()] } },
    [impact]: preview({ over: [{ ...quotaOver, count: 0 }] }),
    [patch]: { body: { settings: [setting({ value: '9GiB' })] } },
  })
  render(<ServerTab workspace={1} groups={SETTING_GROUPS} />)
  await screen.findByText('Storage quota per personal space')
  const row = edit('storage_quota_user')
  typeInto(row, 'Storage quota per personal space', '9GiB')
  save(row)
  const dialog = await screen.findByRole('alertdialog')
  expect(dialog.textContent).toContain('0 of 20 personal spaces are over the new quota.')
})

test.each([
  ['storage_quota_workspace', 'workspaces', '2 of 3 workspaces are over the new quota.'],
  ['kb_max_repo_size', 'spaces', '2 of 3 spaces are over the new limit.'],
  ['kb_max_unversioned_size', 'spaces', '2 of 3 spaces are over the new limit.'],
] as const)('%s is previewed before it is saved', async (name, unit, words) => {
  const calls = fakeFetch({
    [get]: { body: { settings: [setting({ name, value: '10GiB' })] } },
    [impact]: preview({ over: [{ setting: name, unit, count: 2, of: 3 }] }),
    [patch]: { body: { settings: [setting({ name, value: '1GiB' })] } },
  })
  render(<ServerTab workspace={1} groups={SETTING_GROUPS} />)
  await screen.findByText(name, { selector: 'code' })
  const row = edit(name)
  fireEvent.change(within(row).getByRole('textbox'), { target: { value: '1GiB' } })
  save(row)
  const dialog = await screen.findByRole('alertdialog')
  expect(dialog.textContent).toContain(words)
  expect(only(calls, 'PATCH')).toEqual([])
})

test('a shorter retention shows what the next cleanup removes per kind and sends the preview’s receipts with the save', async () => {
  const calls = fakeFetch({
    [get]: { body: { settings: [setting({ name: 'audit_retention', value: '365' })] } },
    [impact]: preview({
      removals: [auditCut, { setting: 'account_deletion_days', unit: 'accounts', count: 0 }],
      receipts: [auditReceipt, { setting: 'account_deletion_days', count: 0, receipt: 'r-grace' }],
    }),
    [patch]: { body: { settings: [setting({ name: 'audit_retention', value: '30' })] } },
  })
  render(<ServerTab workspace={1} groups={SETTING_GROUPS} />)
  await screen.findByText('Audit log retention')
  const row = edit('audit_retention')
  typeInto(row, 'Audit log retention', '30')
  save(row)
  const dialog = await screen.findByRole('alertdialog')
  expect(dialog.textContent).toContain('Keep records for a shorter time?')
  expect(dialog.textContent).toContain('1,234 audit events would be removed. Audit log cleanup runs hourly.')
  expect(dialog.textContent).toContain('already older than the new limit when you save')
  expect(dialog.textContent).toContain('Accounts already waiting keep their erase date.')
  expect(dialog.textContent).toContain('can’t be brought back')
  expect(only(calls, 'PATCH')).toEqual([])
  fireEvent.click(within(dialog).getByRole('button', { name: 'Shorten and save' }))
  await screen.findByText('Saved. It is in use now.')
  expect(only(calls, 'PATCH')).toEqual([
    {
      changes: [{ name: 'audit_retention', value: '30', expected: '365' }],
      receipts: [auditReceipt, { setting: 'account_deletion_days', count: 0, receipt: 'r-grace' }],
    },
  ])
})

test('deleted app records are counted as up to, and Cancel on the retention dialog sends no save', async () => {
  const calls = fakeFetch({
    [get]: { body: { settings: [setting({ name: 'app_deleted_retention', value: 'off' })] } },
    [impact]: preview({
      removals: [{ setting: 'app_deleted_retention', unit: 'app_records', count: 1 }],
      receipts: [{ setting: 'app_deleted_retention', count: 1, receipt: 'r-app' }],
    }),
    [patch]: { body: { settings: [] } },
  })
  render(<ServerTab workspace={1} groups={SETTING_GROUPS} />)
  await screen.findByText('Deleted app records retention')
  const row = edit('app_deleted_retention')
  typeInto(row, 'Deleted app records retention', '7')
  save(row)
  const dialog = await screen.findByRole('alertdialog')
  expect(dialog.textContent).toContain(
    'Up to 1 deleted app record would be removed. Deleted app record cleanup runs every 10 minutes.',
  )
  fireEvent.click(within(dialog).getByRole('button', { name: 'Cancel' }))
  await waitFor(() => expect(screen.queryByRole('alertdialog')).toBeNull())
  expect(only(calls, 'PATCH')).toEqual([])
})

test('a retention that would remove nothing now is still confirmed, and its receipt is sent', async () => {
  const calls = fakeFetch({
    [get]: { body: { settings: [setting({ name: 'audit_retention', value: '365' })] } },
    [impact]: preview({
      removals: [{ ...auditCut, count: 0 }],
      receipts: [{ ...auditReceipt, count: 0 }],
    }),
    [patch]: { body: { settings: [setting({ name: 'audit_retention', value: '30' })] } },
  })
  render(<ServerTab workspace={1} groups={SETTING_GROUPS} />)
  await screen.findByText('Audit log retention')
  const row = edit('audit_retention')
  typeInto(row, 'Audit log retention', '30')
  save(row)
  const dialog = await screen.findByRole('alertdialog')
  expect(dialog.textContent).toContain('0 audit events would be removed.')
  fireEvent.click(within(dialog).getByRole('button', { name: 'Shorten and save' }))
  await screen.findByText('Saved. It is in use now.')
  expect(only(calls, 'PATCH')).toEqual([
    { changes: [{ name: 'audit_retention', value: '30', expected: '365' }], receipts: [{ ...auditReceipt, count: 0 }] },
  ])
})

test('a longer retention, or off, needs no dialog and carries no receipts', async () => {
  const calls = fakeFetch({
    [get]: { body: { settings: [setting({ name: 'audit_retention', value: '30' })] } },
    [impact]: preview(),
    [patch]: { body: { settings: [setting({ name: 'audit_retention', value: 'off' })] } },
  })
  render(<ServerTab workspace={1} groups={SETTING_GROUPS} />)
  await screen.findByText('Audit log retention')
  const row = edit('audit_retention')
  typeInto(row, 'Audit log retention', 'off')
  save(row)
  await screen.findByText('Saved. It is in use now.')
  expect(screen.queryByRole('alertdialog')).toBeNull()
  expect(only(calls, 'PATCH')).toEqual([{ changes: [{ name: 'audit_retention', value: 'off', expected: '30' }] }])
  expect(Object.keys(only(calls, 'PATCH')[0] as object)).toEqual(['changes'])
})

test('clearing a saved retention is previewed too, and sends the receipts of the preview', async () => {
  const calls = fakeFetch({
    [get]: { body: { settings: [setting({ name: 'audit_retention', value: 'off' })] } },
    [impact]: preview({ removals: [auditCut], receipts: [auditReceipt] }),
    [patch]: { body: { settings: [setting({ name: 'audit_retention', value: '90', source: 'default' })] } },
  })
  render(<ServerTab workspace={1} groups={SETTING_GROUPS} />)
  await screen.findByText('Audit log retention')
  const row = edit('audit_retention')
  fireEvent.click(within(row).getByRole('button', { name: 'Use the default' }))
  fireEvent.click(
    await within(await screen.findByRole('alertdialog')).findByRole('button', { name: 'Shorten and save' }),
  )
  await screen.findByText('Saved. It is in use now.')
  expect(only(calls, 'POST', 'impact')).toEqual([
    { changes: [{ name: 'audit_retention', value: null, expected: 'off' }] },
  ])
  expect(only(calls, 'PATCH')).toEqual([
    { changes: [{ name: 'audit_retention', value: null, expected: 'off' }], receipts: [auditReceipt] },
  ])
})

test('a stale receipt is shown, previewed again, and asked again with the new numbers before anything is saved', async () => {
  let previews = 0
  let saves = 0
  const calls = fakeFetch({
    [get]: { body: { settings: [setting({ name: 'audit_retention', value: '365' })] } },
    [impact]: () => {
      previews += 1
      const count = previews === 1 ? 1234 : 2000
      return preview({
        removals: [{ ...auditCut, count }],
        receipts: [{ ...auditReceipt, count, receipt: `r-${previews}` }],
      })
    },
    [patch]: () => {
      saves += 1
      return saves === 1
        ? {
            status: 409,
            body: {
              error: 'x',
              code: 'server_setting_confirmation_required',
              params: { setting: 'audit_retention', count: 2000 },
            },
          }
        : { body: { settings: [setting({ name: 'audit_retention', value: '30' })] } }
    },
  })
  render(<ServerTab workspace={1} groups={SETTING_GROUPS} />)
  await screen.findByText('Audit log retention')
  const row = edit('audit_retention')
  typeInto(row, 'Audit log retention', '30')
  save(row)
  fireEvent.click(within(await screen.findByRole('alertdialog')).getByRole('button', { name: 'Shorten and save' }))
  await waitFor(() => expect(previews).toBe(2))
  const again = await screen.findByRole('alertdialog')
  await waitFor(() => expect(again.textContent).toContain('2,000 audit events would be removed.'))
  expect(again.textContent).toContain('What would be removed changed since you looked.')
  expect(only(calls, 'PATCH')).toHaveLength(1)
  fireEvent.click(within(again).getByRole('button', { name: 'Shorten and save' }))
  await screen.findByText('Saved. It is in use now.')
  expect(only(calls, 'PATCH')).toEqual([
    {
      changes: [{ name: 'audit_retention', value: '30', expected: '365' }],
      receipts: [{ ...auditReceipt, count: 1234, receipt: 'r-1' }],
    },
    {
      changes: [{ name: 'audit_retention', value: '30', expected: '365' }],
      receipts: [{ ...auditReceipt, count: 2000, receipt: 'r-2' }],
    },
  ])
})

test('after a stale receipt, Cancel leaves the refusal in words and sends nothing more', async () => {
  let previews = 0
  const calls = fakeFetch({
    [get]: { body: { settings: [setting({ name: 'audit_retention', value: '365' })] } },
    [impact]: () => {
      previews += 1
      return preview({ removals: [auditCut], receipts: [auditReceipt] })
    },
    [patch]: {
      status: 409,
      body: {
        error: 'RAW',
        code: 'server_setting_confirmation_required',
        params: { setting: 'audit_retention', count: 5 },
      },
    },
  })
  render(<ServerTab workspace={1} groups={SETTING_GROUPS} />)
  await screen.findByText('Audit log retention')
  const row = edit('audit_retention')
  typeInto(row, 'Audit log retention', '30')
  save(row)
  fireEvent.click(within(await screen.findByRole('alertdialog')).getByRole('button', { name: 'Shorten and save' }))
  await waitFor(() => expect(previews).toBe(2))
  fireEvent.click(within(await screen.findByRole('alertdialog')).getByRole('button', { name: 'Cancel' }))
  await waitFor(() => expect(screen.queryByRole('alertdialog')).toBeNull())
  expect(only(calls, 'PATCH')).toHaveLength(1)
  expect(row.textContent).toContain('What would be removed has changed or the preview is out of date')
  expect(row.textContent).not.toContain('RAW')
})

test('a refused preview is shown at the setting in words, ends the spinner and can be tried again', async () => {
  let tries = 0
  const calls = fakeFetch({
    [get]: { body: { settings: [setting()] } },
    [impact]: () => {
      tries += 1
      return tries === 1
        ? { status: 503, body: { error: 'RAW', code: 'quota_unavailable' } }
        : preview({ over: [quotaOver] })
    },
    [patch]: { body: { settings: [setting({ value: '1GiB' })] } },
  })
  render(<ServerTab workspace={1} groups={SETTING_GROUPS} />)
  await screen.findByText('Storage quota per personal space')
  const row = edit('storage_quota_user')
  typeInto(row, 'Storage quota per personal space', '1GiB')
  save(row)
  await waitFor(() => expect(row.querySelector('.ui-field-error')).not.toBeNull())
  expect(row.querySelector('.ui-field-error')?.textContent).toMatch(/couldn’t be measured/)
  expect(row.textContent).not.toContain('RAW')
  expect(only(calls, 'PATCH')).toEqual([])
  const button = within(row).getByRole('button', { name: 'Save' }) as HTMLButtonElement
  await waitFor(() => expect(button.disabled).toBe(false))
  save(row)
  await screen.findByRole('alertdialog')
  expect(tries).toBe(2)
})

test('Save pressed twice with the preview held sends one preview and one save', async () => {
  let answer: (v: { body: unknown }) => void = () => {}
  const calls = fakeFetch({
    [get]: { body: { settings: [setting()] } },
    [impact]: () =>
      new Promise((done) => {
        answer = done
      }),
    [patch]: { body: { settings: [setting({ value: '20GiB' })] } },
  })
  render(<ServerTab workspace={1} groups={SETTING_GROUPS} />)
  await screen.findByText('Storage quota per personal space')
  const row = edit('storage_quota_user')
  typeInto(row, 'Storage quota per personal space', '20GiB')
  const form = row.querySelector('form') as HTMLFormElement
  act(() => {
    fireEvent.submit(form)
    fireEvent.submit(form)
  })
  await act(async () => answer(preview()))
  await screen.findByText('Saved. It is in use now.')
  expect(only(calls, 'POST', 'impact')).toHaveLength(1)
  expect(only(calls, 'PATCH')).toHaveLength(1)
})

test('Save pressed again while the dialog is open starts nothing', async () => {
  const calls = fakeFetch({
    [get]: { body: { settings: [setting()] } },
    [impact]: preview({ over: [quotaOver] }),
    [patch]: { body: { settings: [setting()] } },
  })
  render(<ServerTab workspace={1} groups={SETTING_GROUPS} />)
  await screen.findByText('Storage quota per personal space')
  const row = edit('storage_quota_user')
  typeInto(row, 'Storage quota per personal space', '1GiB')
  const form = row.querySelector('form') as HTMLFormElement
  save(row)
  await screen.findByRole('alertdialog')
  act(() => {
    fireEvent.submit(form)
  })
  expect(only(calls, 'POST', 'impact')).toHaveLength(1)
})

test('a preview answered after the session ended shows no dialog and sends no save', async () => {
  let answer: (v: { body: unknown }) => void = () => {}
  const calls = fakeFetch({
    [get]: { body: { settings: [setting()] } },
    [impact]: () =>
      new Promise((done) => {
        answer = done
      }),
    [patch]: { body: { settings: [] } },
  })
  beginSession(1)
  render(<ServerTab workspace={1} groups={SETTING_GROUPS} />)
  await screen.findByText('Storage quota per personal space')
  const row = edit('storage_quota_user')
  typeInto(row, 'Storage quota per personal space', '1GiB')
  save(row)
  endSession()
  await act(async () => answer(preview({ over: [quotaOver] })))
  await new Promise((r) => setTimeout(r, 20))
  expect(screen.queryByRole('alertdialog')).toBeNull()
  expect(only(calls, 'PATCH')).toEqual([])
})

test('a refused preview that arrives after the session ended is not shown', async () => {
  let answer: (v: { status: number; body: unknown }) => void = () => {}
  fakeFetch({
    [get]: { body: { settings: [setting()] } },
    [impact]: () =>
      new Promise((done) => {
        answer = done
      }),
  })
  beginSession(1)
  render(<ServerTab workspace={1} groups={SETTING_GROUPS} />)
  await screen.findByText('Storage quota per personal space')
  const row = edit('storage_quota_user')
  typeInto(row, 'Storage quota per personal space', '1GiB')
  save(row)
  endSession()
  await act(async () => answer({ status: 503, body: { error: 'x', code: 'quota_unavailable' } }))
  await new Promise((r) => setTimeout(r, 20))
  expect(document.body.textContent).not.toMatch(/couldn’t be measured/)
})

test('confirming after the session ended sends no save', async () => {
  const calls = fakeFetch({
    [get]: { body: { settings: [setting({ name: 'audit_retention', value: '365' })] } },
    [impact]: preview({ removals: [auditCut], receipts: [auditReceipt] }),
    [patch]: { body: { settings: [] } },
  })
  beginSession(1)
  render(<ServerTab workspace={1} groups={SETTING_GROUPS} />)
  await screen.findByText('Audit log retention')
  const row = edit('audit_retention')
  typeInto(row, 'Audit log retention', '30')
  save(row)
  const dialog = await screen.findByRole('alertdialog')
  endSession()
  fireEvent.click(within(dialog).getByRole('button', { name: 'Shorten and save' }))
  await new Promise((r) => setTimeout(r, 20))
  expect(only(calls, 'PATCH')).toEqual([])
})

test('leaving the screen while the preview is held shows no dialog and sends no save', async () => {
  let answer: (v: { body: unknown }) => void = () => {}
  const calls = fakeFetch({
    [get]: { body: { settings: [setting()] } },
    [impact]: () =>
      new Promise((done) => {
        answer = done
      }),
    [patch]: { body: { settings: [] } },
  })
  const view = render(<ServerTab workspace={1} groups={SETTING_GROUPS} />)
  await screen.findByText('Storage quota per personal space')
  const row = edit('storage_quota_user')
  typeInto(row, 'Storage quota per personal space', '1GiB')
  save(row)
  view.unmount()
  await act(async () => answer(preview({ over: [quotaOver] })))
  expect(screen.queryByRole('alertdialog')).toBeNull()
  expect(only(calls, 'PATCH')).toEqual([])
})

test('switching workspace while the preview is held leaves the other workspace’s rows free to edit', async () => {
  let answer: (v: { body: unknown }) => void = () => {}
  const calls = fakeFetch({
    [get]: { body: { settings: [setting()] } },
    'GET /api/workspaces/2/server-settings': { body: { settings: [setting()] } },
    [impact]: () =>
      new Promise((done) => {
        answer = done
      }),
    [patch]: { body: { settings: [] } },
  })
  const view = render(<ServerTab workspace={1} groups={SETTING_GROUPS} />)
  await screen.findByText('Storage quota per personal space')
  const row = edit('storage_quota_user')
  typeInto(row, 'Storage quota per personal space', '1GiB')
  save(row)
  view.rerender(<ServerTab workspace={2} groups={SETTING_GROUPS} />)
  await waitFor(() => expect(calls.some((c) => c.path === '/api/workspaces/2/server-settings')).toBe(true))
  await screen.findByText('Storage quota per personal space')
  await act(async () => answer(preview({ over: [quotaOver] })))
  expect(screen.queryByRole('alertdialog')).toBeNull()
  const button = within(rowOf('storage_quota_user')).getByRole('button', { name: /^Edit / }) as HTMLButtonElement
  expect(button.disabled).toBe(false)
  expect(only(calls, 'PATCH')).toEqual([])
})

test('leaving the screen while the preview is held sends no save even when the preview has nothing to ask', async () => {
  let answer: (v: { body: unknown }) => void = () => {}
  const calls = fakeFetch({
    [get]: { body: { settings: [setting()] } },
    [impact]: () =>
      new Promise((done) => {
        answer = done
      }),
    [patch]: { body: { settings: [] } },
  })
  const view = render(<ServerTab workspace={1} groups={SETTING_GROUPS} />)
  await screen.findByText('Storage quota per personal space')
  const row = edit('storage_quota_user')
  typeInto(row, 'Storage quota per personal space', '20GiB')
  save(row)
  view.unmount()
  await act(async () => answer(preview()))
  await new Promise((r) => setTimeout(r, 20))
  expect(only(calls, 'PATCH')).toEqual([])
})

test('a setting that has no preview is saved without asking', async () => {
  const calls = fakeFetch({
    [get]: { body: { settings: [setting({ name: 'push_contact', value: '' })] } },
    [patch]: { body: { settings: [setting({ name: 'push_contact', value: 'mailto:a@example.org' })] } },
  })
  render(<ServerTab workspace={1} groups={SETTING_GROUPS} />)
  await screen.findByText('Push contact')
  const row = edit('push_contact')
  typeInto(row, 'Push contact', 'mailto:a@example.org')
  save(row)
  await screen.findByText('Saved. It is in use now.')
  expect(only(calls, 'POST', 'impact')).toEqual([])
})

test('the large-file size says it can only be raised, and the refusal of a lower one is in words', async () => {
  const calls = fakeFetch({
    [get]: { body: { settings: [setting({ name: 'kb_large_file_size', value: '10MiB' })] } },
    [patch]: {
      status: 400,
      body: {
        error: 'RAW',
        code: 'server_setting_invalid',
        params: { setting: 'kb_large_file_size', reason: 'would_shorten_history' },
      },
    },
  })
  render(<ServerTab workspace={1} groups={SETTING_GROUPS} />)
  await screen.findByText('Size where files are kept without version history')
  const row = edit('kb_large_file_size')
  expect(row.textContent).toContain('It can only be raised here')
  typeInto(row, 'Size where files are kept without version history', '1MiB')
  save(row)
  await waitFor(() => expect(row.querySelector('.ui-field-error')).not.toBeNull())
  expect(row.querySelector('.ui-field-error')?.textContent).toMatch(/only the host can do/)
  expect(row.textContent).not.toContain('RAW')
  expect(only(calls, 'POST', 'impact')).toEqual([])
})

test('the large-file size is saved at once when it is raised, with no dialog', async () => {
  const calls = fakeFetch({
    [get]: { body: { settings: [setting({ name: 'kb_large_file_size', value: '10MiB' })] } },
    [patch]: { body: { settings: [setting({ name: 'kb_large_file_size', value: '20MiB' })] } },
  })
  render(<ServerTab workspace={1} groups={SETTING_GROUPS} />)
  await screen.findByText('Size where files are kept without version history')
  const row = edit('kb_large_file_size')
  typeInto(row, 'Size where files are kept without version history', '20MiB')
  save(row)
  await screen.findByText('Saved. It is in use now.')
  expect(screen.queryByRole('alertdialog')).toBeNull()
  expect(only(calls, 'PATCH')).toEqual([
    { changes: [{ name: 'kb_large_file_size', value: '20MiB', expected: '10MiB' }] },
  ])
})

test('the search vector cache says it takes effect after a restart before it is saved, and after', async () => {
  fakeFetch({
    [get]: { body: { settings: [setting({ name: 'search_vector_cache', value: '256MiB', restart_required: true })] } },
    [patch]: {
      body: {
        settings: [
          setting({
            name: 'search_vector_cache',
            value: '512MiB',
            restart_required: true,
            pending_restart: true,
          }),
        ],
      },
    },
  })
  render(<ServerTab workspace={1} groups={SETTING_GROUPS} />)
  await screen.findByText('Search vector cache')
  const row = edit('search_vector_cache')
  expect(row.querySelector('.ui-field-hint')?.textContent).toContain('Takes effect after the server restarts')
  typeInto(row, 'Search vector cache', '512MiB')
  save(row)
  await screen.findByText('Saved. It takes effect after the server restarts.')
})

test('the deletion grace says it applies to deletions asked for after the save', async () => {
  fakeFetch({ [get]: { body: { settings: [setting({ name: 'account_deletion_days', value: '14' })] } } })
  render(<ServerTab workspace={1} groups={SETTING_GROUPS} />)
  await screen.findByText('Days a deleted account is kept')
  const row = edit('account_deletion_days')
  expect(row.textContent).toContain('accounts already waiting keep their date')
})

test('the grace preview says accounts that already wait keep their date', async () => {
  const calls = fakeFetch({
    [get]: { body: { settings: [setting({ name: 'account_deletion_days', value: '14' })] } },
    [impact]: preview({
      removals: [{ setting: 'account_deletion_days', unit: 'accounts', count: 0 }],
      receipts: [{ setting: 'account_deletion_days', count: 0, receipt: 'r-grace' }],
    }),
    [patch]: { body: { settings: [setting({ name: 'account_deletion_days', value: '7' })] } },
  })
  render(<ServerTab workspace={1} groups={SETTING_GROUPS} />)
  await screen.findByText('Days a deleted account is kept')
  const row = edit('account_deletion_days')
  typeInto(row, 'Days a deleted account is kept', '7')
  save(row)
  const dialog = await screen.findByRole('alertdialog')
  expect(within(dialog).getByText('Erase deleted accounts sooner?')).toBeTruthy()
  expect(dialog.textContent).toContain('The new period applies to accounts deleted from now on.')
  expect(dialog.textContent).not.toContain('cleanup')
  expect(dialog.textContent).not.toContain('can’t be brought back')
  fireEvent.click(within(dialog).getByRole('button', { name: 'Shorten and save' }))
  await screen.findByText('Saved. It is in use now.')
  expect(only(calls, 'PATCH')).toEqual([
    {
      changes: [{ name: 'account_deletion_days', value: '7', expected: '14' }],
      receipts: [{ setting: 'account_deletion_days', count: 0, receipt: 'r-grace' }],
    },
  ])
})

test.each([
  ['storage_quota_workspace', 'a pinned quota'],
  ['audit_retention', 'a pinned retention'],
  ['kb_max_repo_size', 'a pinned limit'],
])('%s pinned on the host (%s) has no Edit button and never asks the preview', async (name) => {
  const calls = fakeFetch({
    [get]: { body: { settings: [setting({ name, source: 'host', editable: false })] } },
  })
  render(<ServerTab workspace={1} groups={SETTING_GROUPS} />)
  await screen.findByText(name, { selector: 'code' })
  expect(within(rowOf(name)).queryByRole('button', { name: /^Edit / })).toBeNull()
  expect(only(calls, 'POST', 'impact')).toEqual([])
})

const messages = (tag: string) =>
  readLocale(tag) as {
    settings: {
      server: {
        impact: {
          accounts: string
          over: Record<string, string>
          removed: Record<string, string>
          cleanup: Record<string, string>
        }
      }
    }
  }

test.each(['en', 'pt-BR'])('every unit the preview names has its words in %s', (tag) => {
  const { accounts, over, removed, cleanup } = messages(tag).settings.server.impact
  expect(typeof accounts).toBe('string')
  for (const unit of ['workspaces', 'private_spaces', 'spaces']) expect(typeof over[unit], unit).toBe('string')
  for (const unit of ['audit_events', 'app_records']) {
    expect(typeof removed[`${unit}_one`], unit).toBe('string')
    expect(typeof removed[`${unit}_other`], unit).toBe('string')
    expect(typeof cleanup[unit], unit).toBe('string')
  }
})

const loginMarker = (session: string) =>
  window.localStorage.setItem('taskto:login', JSON.stringify({ user: 1, session, at: 1 }))

test('a field cannot change while its preview is pending: the save sends what the preview was for', async () => {
  let answer: (v: { body: unknown }) => void = () => {}
  const calls = fakeFetch({
    [get]: { body: { settings: [setting({ name: 'audit_retention', value: '365' })] } },
    [impact]: () =>
      new Promise((done) => {
        answer = done
      }),
    [patch]: { body: { settings: [setting({ name: 'audit_retention', value: '30' })] } },
  })
  render(<ServerTab workspace={1} groups={SETTING_GROUPS} />)
  await screen.findByText('Audit log retention')
  const row = edit('audit_retention')
  typeInto(row, 'Audit log retention', '30')
  save(row)
  typeInto(row, 'Audit log retention', '7')
  expect((within(row).getByLabelText('Audit log retention') as HTMLInputElement).value).toBe('30')
  await act(async () => answer(preview({ removals: [auditCut], receipts: [auditReceipt] })))
  fireEvent.click(within(await screen.findByRole('alertdialog')).getByRole('button', { name: 'Shorten and save' }))
  await screen.findByText('Saved. It is in use now.')
  expect(only(calls, 'PATCH')).toEqual([
    { changes: [{ name: 'audit_retention', value: '30', expected: '365' }], receipts: [auditReceipt] },
  ])
})

test('a stale receipt whose new preview has nothing to remove is not saved without a second confirmation', async () => {
  let previews = 0
  let saves = 0
  const calls = fakeFetch({
    [get]: { body: { settings: [setting({ name: 'audit_retention', value: '365' })] } },
    [impact]: () => {
      previews += 1
      return previews === 1 ? preview({ removals: [auditCut], receipts: [auditReceipt] }) : preview()
    },
    [patch]: () => {
      saves += 1
      return saves === 1
        ? {
            status: 409,
            body: {
              error: 'x',
              code: 'server_setting_confirmation_required',
              params: { setting: 'audit_retention', count: 5 },
            },
          }
        : { body: { settings: [setting({ name: 'audit_retention', value: '30' })] } }
    },
  })
  render(<ServerTab workspace={1} groups={SETTING_GROUPS} />)
  await screen.findByText('Audit log retention')
  const row = edit('audit_retention')
  typeInto(row, 'Audit log retention', '30')
  save(row)
  fireEvent.click(within(await screen.findByRole('alertdialog')).getByRole('button', { name: 'Shorten and save' }))
  await waitFor(() => expect(previews).toBe(2))
  await new Promise((r) => setTimeout(r, 20))
  expect(screen.queryByRole('alertdialog')).toBeNull()
  expect(only(calls, 'PATCH')).toHaveLength(1)
  expect(row.textContent).toContain('What would be removed has changed or the preview is out of date')
})

test('a previewed raise is not saved when the setting moved elsewhere while the preview was held', async () => {
  let answer: (v: { body: unknown }) => void = () => {}
  let reads = 0
  const calls = fakeFetch({
    [get]: () => {
      reads += 1
      return { body: { settings: [setting({ value: reads === 1 ? '10GiB' : '30GiB' })] } }
    },
    [impact]: () =>
      new Promise((done) => {
        answer = done
      }),
    [patch]: { body: { settings: [setting({ value: '20GiB' })] } },
  })
  render(<ServerTab workspace={1} groups={SETTING_GROUPS} />)
  await screen.findByText('Storage quota per personal space')
  const row = edit('storage_quota_user')
  typeInto(row, 'Storage quota per personal space', '20GiB')
  save(row)
  await act(async () => answer(preview()))
  await waitFor(() => expect(row.textContent).toContain('was changed somewhere else and is now 30GiB'))
  expect(only(calls, 'PATCH')).toEqual([])
  save(row)
  await waitFor(() => expect(only(calls, 'POST', 'impact')).toHaveLength(2))
  await act(async () => answer(preview()))
  await screen.findByText('Saved. It is in use now.')
  expect(only(calls, 'PATCH')).toEqual([
    { changes: [{ name: 'storage_quota_user', value: '20GiB', expected: '30GiB' }] },
  ])
})

test.each([
  ['audit_retention', undefined],
  ['app_deleted_retention', undefined],
  ['account_deletion_days', 'numeric'],
])('%s asks for the keyboard that can type its values', async (name, mode) => {
  fakeFetch({ [get]: { body: { settings: [setting({ name, value: '14' })] } } })
  render(<ServerTab workspace={1} groups={SETTING_GROUPS} />)
  await screen.findByText(name, { selector: 'code' })
  const row = edit(name)
  const field = row.querySelector('input') as HTMLInputElement
  expect(field.getAttribute('inputmode') ?? undefined).toBe(mode)
})

test('a login replaced in another tab while the preview is held shows no dialog and sends no save', async () => {
  let answer: (v: { body: unknown }) => void = () => {}
  loginMarker('a')
  const calls = fakeFetch({
    [get]: { body: { settings: [setting()] } },
    [impact]: () =>
      new Promise((done) => {
        answer = done
      }),
    [patch]: { body: { settings: [] } },
  })
  beginSession(1)
  render(<ServerTab workspace={1} groups={SETTING_GROUPS} />)
  await screen.findByText('Storage quota per personal space')
  const row = edit('storage_quota_user')
  typeInto(row, 'Storage quota per personal space', '1GiB')
  save(row)
  loginMarker('b')
  await act(async () => answer(preview({ over: [quotaOver] })))
  await new Promise((r) => setTimeout(r, 20))
  expect(screen.queryByRole('alertdialog')).toBeNull()
  expect(only(calls, 'PATCH')).toEqual([])
})

test('a login replaced in another tab while the dialog is open sends no save on confirm', async () => {
  loginMarker('a')
  const calls = fakeFetch({
    [get]: { body: { settings: [setting({ name: 'audit_retention', value: '365' })] } },
    [impact]: preview({ removals: [auditCut], receipts: [auditReceipt] }),
    [patch]: { body: { settings: [] } },
  })
  beginSession(1)
  render(<ServerTab workspace={1} groups={SETTING_GROUPS} />)
  await screen.findByText('Audit log retention')
  const row = edit('audit_retention')
  typeInto(row, 'Audit log retention', '30')
  save(row)
  const dialog = await screen.findByRole('alertdialog')
  loginMarker('b')
  fireEvent.click(within(dialog).getByRole('button', { name: 'Shorten and save' }))
  await new Promise((r) => setTimeout(r, 20))
  expect(only(calls, 'PATCH')).toEqual([])
})

test('a login replaced in another tab while a refused preview is held shows nothing', async () => {
  let answer: (v: { status: number; body: unknown }) => void = () => {}
  loginMarker('a')
  fakeFetch({
    [get]: { body: { settings: [setting()] } },
    [impact]: () =>
      new Promise((done) => {
        answer = done
      }),
  })
  beginSession(1)
  render(<ServerTab workspace={1} groups={SETTING_GROUPS} />)
  await screen.findByText('Storage quota per personal space')
  const row = edit('storage_quota_user')
  typeInto(row, 'Storage quota per personal space', '1GiB')
  save(row)
  loginMarker('b')
  await act(async () => answer({ status: 503, body: { error: 'x', code: 'quota_unavailable' } }))
  await new Promise((r) => setTimeout(r, 20))
  expect(document.body.textContent).not.toMatch(/couldn’t be measured/)
})

const raiseHeld = () => {
  let answer: (v: { body: unknown }) => void = () => {}
  const wait = () =>
    new Promise<{ body: unknown }>((done) => {
      answer = done
    })
  return { wait, release: () => answer(preview()) }
}

test('the field is read-only while the save runs', async () => {
  const held = raiseHeld()
  fakeFetch({
    [get]: { body: { settings: [setting()] } },
    [impact]: held.wait,
    [patch]: { body: { settings: [] } },
  })
  render(<ServerTab workspace={1} groups={SETTING_GROUPS} />)
  await screen.findByText('Storage quota per personal space')
  const row = edit('storage_quota_user')
  typeInto(row, 'Storage quota per personal space', '20GiB')
  save(row)
  await waitFor(() =>
    expect((within(row).getByLabelText('Storage quota per personal space') as HTMLInputElement).readOnly).toBe(true),
  )
  await act(async () => held.release())
})

test('a login of the same account that another tab made before its marker was written sends no save', async () => {
  const held = raiseHeld()
  loginMarker('a')
  const calls = fakeFetch({
    [get]: { body: { settings: [setting()] } },
    'GET /api/me': { body: { session: 'b' } },
    [impact]: held.wait,
    [patch]: { body: { settings: [] } },
  })
  beginSession(1)
  render(<ServerTab workspace={1} groups={SETTING_GROUPS} />)
  await screen.findByText('Storage quota per personal space')
  const row = edit('storage_quota_user')
  typeInto(row, 'Storage quota per personal space', '20GiB')
  save(row)
  await act(async () => held.release())
  await new Promise((r) => setTimeout(r, 20))
  expect(only(calls, 'PATCH')).toEqual([])
  expect(row.textContent).not.toContain('somewhere else')
})

test.each([
  ['a changed value', () => ({ body: { settings: [setting({ value: '30GiB' })] } }), '30GiB'],
  ['a failed read', () => ({ status: 500, body: { error: 'x', code: 'internal' } }), 'server'],
  ['an unchanged value', () => ({ body: { settings: [setting()] } }), ''],
])(
  'a login replaced while the settings are read again (%s) shows nothing and sends no save',
  async (_, reply, word) => {
    let reads = 0
    let answer: (v: { status?: number; body?: unknown }) => void = () => {}
    loginMarker('a')
    const calls = fakeFetch({
      [get]: () => {
        reads += 1
        return reads === 1
          ? { body: { settings: [setting()] } }
          : new Promise((done) => {
              answer = done
            })
      },
      'GET /api/me': { body: { session: 'a' } },
      [impact]: preview(),
      [patch]: { body: { settings: [] } },
    })
    beginSession(1)
    render(<ServerTab workspace={1} groups={SETTING_GROUPS} />)
    await screen.findByText('Storage quota per personal space')
    const row = edit('storage_quota_user')
    typeInto(row, 'Storage quota per personal space', '20GiB')
    save(row)
    await waitFor(() => expect(reads).toBe(2))
    loginMarker('b')
    await act(async () => answer(reply()))
    await new Promise((r) => setTimeout(r, 20))
    expect(only(calls, 'PATCH')).toEqual([])
    if (word) expect(row.textContent).not.toContain(word)
  },
)

test('a login made while the settings reply is held is seen by the session read that follows it', async () => {
  let cookie = 'a'
  let reads = 0
  let answer: (v: { status?: number; body?: unknown }) => void = () => {}
  loginMarker('a')
  const calls = fakeFetch({
    [get]: () => {
      reads += 1
      return reads === 1
        ? { body: { settings: [setting()] } }
        : new Promise((done) => {
            answer = done
          })
    },
    'GET /api/me': () => ({ body: { session: cookie } }),
    [impact]: preview(),
    [patch]: { body: { settings: [] } },
  })
  beginSession(1)
  render(<ServerTab workspace={1} groups={SETTING_GROUPS} />)
  await screen.findByText('Storage quota per personal space')
  const row = edit('storage_quota_user')
  typeInto(row, 'Storage quota per personal space', '20GiB')
  save(row)
  await waitFor(() => expect(reads).toBe(2))
  cookie = 'b'
  await act(async () => answer({ body: { settings: [setting()] } }))
  await new Promise((r) => setTimeout(r, 20))
  expect(only(calls, 'PATCH')).toEqual([])
})

test('a refusal of the settings read under a new login is not shown in the old editor', async () => {
  let reads = 0
  loginMarker('a')
  const calls = fakeFetch({
    [get]: () => {
      reads += 1
      return reads === 1
        ? { body: { settings: [setting()] } }
        : { status: 403, body: { error: 'x', code: 'operator_only' } }
    },
    'GET /api/me': { body: { session: 'b' } },
    [impact]: preview(),
    [patch]: { body: { settings: [] } },
  })
  beginSession(1)
  render(<ServerTab workspace={1} groups={SETTING_GROUPS} />)
  await screen.findByText('Storage quota per personal space')
  const row = edit('storage_quota_user')
  typeInto(row, 'Storage quota per personal space', '20GiB')
  save(row)
  await waitFor(() => expect(reads).toBe(2))
  await new Promise((r) => setTimeout(r, 20))
  expect(only(calls, 'PATCH')).toEqual([])
  expect(row.textContent).not.toContain('Only the people who run this server')
})

test('a shorter session lifetime says how many sessions would end and sends the preview’s receipt with the save', async () => {
  const calls = fakeFetch({
    [get]: { body: { settings: [setting({ name: 'session_lifetime', group: 'signin', value: '43200' })] } },
    [impact]: preview({
      removals: [{ setting: 'session_lifetime', unit: 'sessions', count: 3 }],
      receipts: [{ setting: 'session_lifetime', count: 3, receipt: 'r-life' }],
    }),
    [patch]: { body: { settings: [setting({ name: 'session_lifetime', group: 'signin', value: '120' })] } },
  })
  render(<ServerTab workspace={1} groups={SETTING_GROUPS} />)
  await screen.findByText('Session lifetime (minutes)')
  const row = edit('session_lifetime')
  typeInto(row, 'Session lifetime (minutes)', '120')
  save(row)
  const dialog = await screen.findByRole('alertdialog')
  expect(dialog.textContent).toContain('Sign people out sooner?')
  expect(dialog.textContent).toContain('3 sessions would end. People using them are asked to sign in again.')
  expect(dialog.textContent).toContain('Access tokens are not affected.')
  expect(dialog.textContent).not.toContain('can’t be brought back')
  expect(only(calls, 'PATCH')).toEqual([])
  fireEvent.click(within(dialog).getByRole('button', { name: 'Shorten and save' }))
  await screen.findByText('Saved. It is in use now.')
  expect(only(calls, 'PATCH')).toEqual([
    {
      changes: [{ name: 'session_lifetime', value: '120', expected: '43200' }],
      receipts: [{ setting: 'session_lifetime', count: 3, receipt: 'r-life' }],
    },
  ])
})

test('the session settings show their values as days, hours or minutes, and off', async () => {
  fakeFetch({
    [get]: {
      body: {
        settings: [
          setting({ name: 'session_lifetime', group: 'signin', value: '43200' }),
          setting({ name: 'session_idle_timeout', group: 'signin', value: 'off' }),
        ],
      },
    },
  })
  render(<ServerTab workspace={1} groups={SETTING_GROUPS} />)
  await screen.findByText('Session lifetime (minutes)')
  expect(rowOf('session_lifetime').textContent).toContain('30 days')
  expect(rowOf('session_idle_timeout').textContent).toContain('Off')
})

test('a lower access token cap says how many tokens would end and sends the preview’s receipt with the save', async () => {
  const calls = fakeFetch({
    [get]: { body: { settings: [setting({ name: 'access_token_max_days', group: 'signin', value: 'off' })] } },
    [impact]: preview({
      removals: [{ setting: 'access_token_max_days', unit: 'access_tokens', count: 2 }],
      receipts: [{ setting: 'access_token_max_days', count: 2, receipt: 'r-cap' }],
    }),
    [patch]: { body: { settings: [setting({ name: 'access_token_max_days', group: 'signin', value: '90' })] } },
  })
  render(<ServerTab workspace={1} groups={SETTING_GROUPS} />)
  await screen.findByText('Longest access token lifetime (days)')
  expect(rowOf('access_token_max_days').textContent).toContain('Off')
  const row = edit('access_token_max_days')
  typeInto(row, 'Longest access token lifetime (days)', '90')
  save(row)
  const dialog = await screen.findByRole('alertdialog')
  expect(dialog.textContent).toContain('End older access tokens?')
  expect(dialog.textContent).toContain('2 access tokens would end. Agents and scripts using them are refused.')
  expect(dialog.textContent).toContain('Sign-in sessions are not affected.')
  expect(dialog.textContent).not.toContain('can’t be brought back')
  expect(only(calls, 'PATCH')).toEqual([])
  fireEvent.click(within(dialog).getByRole('button', { name: 'Shorten and save' }))
  await screen.findByText('Saved. It is in use now.')
  expect(only(calls, 'PATCH')).toEqual([
    {
      changes: [{ name: 'access_token_max_days', value: '90', expected: 'off' }],
      receipts: [{ setting: 'access_token_max_days', count: 2, receipt: 'r-cap' }],
    },
  ])
})
