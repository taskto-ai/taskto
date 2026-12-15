// @vitest-environment jsdom

import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { useState } from 'react'
import { afterEach, expect, test, vi } from 'vitest'
import type { AppAccess, AppDefinition } from '../api'
import { beforeLeaving, navigate } from '../router'
import { beginSession, resetSession } from '../session'
import { fakeFetch } from '../test/fakes'
import { AppRecords, readsRecords } from './AppRecords'

afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
})

const base = '/api/workspaces/1/spaces/2/apps/9'
const manager: AppAccess = {
  roles: ['data_manager'],
  restricted: true,
  view: true,
  design: false,
  publish: false,
  submit: true,
  manage_roles: false,
  read_records: 'all',
  modify_records: 'all',
}
const definition: AppDefinition = {
  collection: {
    fields: [
      { name: 'description', type: 'string', required: true },
      { name: 'amount', type: 'number' },
      { name: 'kind', type: 'choice', options: ['food', 'travel'] },
    ],
  },
  actions: { add: { kind: 'insert' }, edit: { kind: 'update' }, remove: { kind: 'delete' } },
}
const ana = { id: 1, name: 'Ana', agent: false }
const record = (id: number, revision: number, data: Record<string, unknown>, over: Record<string, unknown> = {}) => ({
  id,
  revision,
  data,
  created_at: '2026-11-01T10:00:00.000Z',
  created_by: ana,
  updated_at: '2026-11-02T10:00:00.000Z',
  updated_by: ana,
  deleted_at: null,
  deleted_by: null,
  ...over,
})
const page = (records: unknown[], over: Record<string, unknown> = {}) => ({
  records,
  next_cursor: null,
  total: records.length,
  aggregates: [],
  ...over,
})
const params = (path: string) => new URL(path, 'http://localhost').searchParams
const phone = () =>
  vi.stubGlobal('matchMedia', (media: string) => ({
    matches: true,
    media,
    addEventListener: () => {},
    removeEventListener: () => {},
  }))
type RecordsProps = Omit<Parameters<typeof AppRecords>[0], 'id' | 'open' | 'onClose'>

function Records(props: RecordsProps) {
  const [open, setOpen] = useState(false)
  return (
    <>
      {readsRecords(props.access) && (
        <button type="button" aria-expanded={open} aria-controls="records" onClick={() => setOpen((o) => !o)}>
          Records and changes
        </button>
      )}
      <AppRecords id="records" open={open} onClose={() => setOpen(false)} {...props} />
    </>
  )
}

const renderRecords = (over: Partial<RecordsProps> = {}) =>
  render(
    <Records
      base={base}
      appId={9}
      access={manager}
      writable
      definition={definition}
      release={3}
      onRestored={() => {}}
      {...over}
    />,
  )
const drawer = (id = 4) => screen.getByRole('region', { name: `Record ${id}` })
const field = (name: string) => within(drawer()).getByLabelText(new RegExp(`^${name}`))
const openExplorer = () => fireEvent.click(screen.getByRole('button', { name: 'Records and changes' }))

test('pages by cursor, with the total and the sums of every matching record, not of the page', async () => {
  const calls = fakeFetch({
    [`GET ${base}/records/query`]: (call) => {
      const q = params(call.path)
      const aggregates = [
        { kind: 'sum', field: 'amount', value: 1234.5, count: 40 },
        { kind: 'avg', field: 'amount', value: 30.86, count: 40 },
        { kind: 'min', field: 'amount', value: 1, count: 40 },
        { kind: 'max', field: 'amount', value: 99, count: 40 },
      ]
      return q.get('cursor') === 'c2'
        ? { body: page([record(1, 1, { description: 'Taxi', amount: 8 })], { total: 40, aggregates }) }
        : {
            body: page([record(4, 2, { description: 'Lunch', amount: 12.5 })], {
              total: 40,
              next_cursor: 'c2',
              aggregates,
            }),
          }
    },
  })
  renderRecords()
  openExplorer()
  await screen.findByText('Lunch')
  expect((await screen.findByRole('status')).textContent).toBe('Showing 1–1 of 40 matching records')
  const totals = screen.getByRole('region', { name: 'Totals' })
  expect(totals.textContent).toContain('Over all 40 matching records, not just this page.')
  expect(totals.textContent).toContain('1,234.5')
  expect(calls.at(-1)?.path).toContain('aggregate=sum%3Aamount')

  fireEvent.click(screen.getByRole('button', { name: 'Next page' }))
  await screen.findByText('Taxi')
  expect(params(calls.at(-1)?.path ?? '').get('cursor')).toBe('c2')
  expect(screen.getByRole('region', { name: 'Totals' }).textContent).toContain('1,234.5')
  expect((screen.getByRole('button', { name: 'Next page' }) as HTMLButtonElement).disabled).toBe(true)

  fireEvent.click(screen.getByRole('button', { name: 'Previous page' }))
  await screen.findByText('Lunch')
})

test('a filtered empty result offers a reset and a one-page result hides pagination', async () => {
  fakeFetch({
    [`GET ${base}/records/query`]: (call) => ({
      body: params(call.path).has('q') ? page([]) : page([record(4, 2, { description: 'Lunch' })]),
    }),
  })
  renderRecords()
  openExplorer()
  await screen.findByText('Lunch')
  expect(screen.queryByRole('button', { name: 'Next page' })).toBeNull()
  const search = screen.getByRole('searchbox')
  fireEvent.change(search, { target: { value: 'Train' } })
  fireEvent.click(screen.getByRole('button', { name: 'Search' }))
  await screen.findByRole('heading', { name: 'No record matches.' })
  fireEvent.click(screen.getByRole('button', { name: 'Clear search and filters' }))
  expect(document.activeElement).toBe(search)
  await screen.findByText('Lunch')
})

test('explains the missing filter value and accepts zero', async () => {
  fakeFetch({ [`GET ${base}/records/query`]: { body: page([]) } })
  renderRecords()
  openExplorer()
  const form = await screen.findByRole('form', { name: 'Filter the records' })
  const value = within(form).getByLabelText('Value')
  const add = within(form).getByRole('button', { name: 'Add filter' }) as HTMLButtonElement
  const hint = screen.getByText('Enter or select a value to add a filter.')
  expect(add.disabled).toBe(true)
  expect(value.getAttribute('aria-describedby')).toBe(hint.id)
  fireEvent.change(within(form).getByLabelText('Field'), { target: { value: 'amount' } })
  fireEvent.change(within(form).getByLabelText('Value'), { target: { value: '0' } })
  expect(add.disabled).toBe(false)
  expect(screen.queryByText('Enter or select a value to add a filter.')).toBeNull()
})

test('sorts by a column and filters by a condition, asking the server', async () => {
  const calls = fakeFetch({
    [`GET ${base}/records/query`]: { body: page([record(4, 2, { description: 'Lunch', amount: 12.5 })]) },
  })
  renderRecords()
  openExplorer()
  await screen.findByText('Lunch')
  expect(params(calls.at(-1)?.path ?? '').get('sort')).toBe('_updated')
  expect(params(calls.at(-1)?.path ?? '').get('dir')).toBe('desc')

  fireEvent.click(screen.getByRole('button', { name: 'amount' }))
  await waitFor(() => expect(params(calls.at(-1)?.path ?? '').get('sort')).toBe('amount'))
  expect(params(calls.at(-1)?.path ?? '').get('dir')).toBe('asc')
  fireEvent.click(screen.getByRole('button', { name: 'amount' }))
  await waitFor(() => expect(params(calls.at(-1)?.path ?? '').get('dir')).toBe('desc'))

  const form = screen.getByRole('form', { name: 'Filter the records' })
  fireEvent.change(within(form).getByLabelText('Field'), { target: { value: 'amount' } })
  fireEvent.change(within(form).getByLabelText('Condition'), { target: { value: 'gt' } })
  fireEvent.change(within(form).getByLabelText('Value'), { target: { value: '10' } })
  fireEvent.click(within(form).getByRole('button', { name: 'Add filter' }))
  await waitFor(() => expect(params(calls.at(-1)?.path ?? '').getAll('filter')).toEqual(['amount:gt:10']))
  expect(screen.getByRole('list', { name: 'Filters in use' }).textContent).toContain('amount is more than 10')

  fireEvent.change(screen.getByRole('searchbox'), { target: { value: 'lunch' } })
  fireEvent.click(screen.getByRole('button', { name: 'Search' }))
  await waitFor(() => expect(params(calls.at(-1)?.path ?? '').get('q')).toBe('lunch'))

  fireEvent.click(screen.getByRole('button', { name: /Remove filter/ }))
  await waitFor(() => expect(params(calls.at(-1)?.path ?? '').getAll('filter')).toEqual([]))
})

test('restores a deleted record from the explorer with the revision it saw, and tells the screen', async () => {
  let deleted = [record(4, 3, { description: 'Lunch' }, { deleted_at: '2026-11-03T10:00:00.000Z', deleted_by: ana })]
  const restored = vi.fn()
  const calls = fakeFetch({
    [`GET ${base}/records/query`]: () => ({ body: page(deleted) }),
    [`GET ${base}/records/4/history`]: () => ({
      body: {
        record: deleted[0] ?? record(4, 4, { description: 'Lunch' }),
        history: [],
        truncated: false,
        restorable: !!deleted[0],
      },
    }),
    [`POST ${base}/records/4/restore`]: () => {
      deleted = []
      return { body: record(4, 4, { description: 'Lunch' }) }
    },
  })
  renderRecords({ onRestored: restored })
  openExplorer()
  fireEvent.click(await screen.findByRole('tab', { name: 'Deleted' }))
  expect(params(calls.find((c) => c.path.includes('state=deleted'))?.path ?? '').get('state')).toBe('deleted')
  fireEvent.click(await screen.findByRole('button', { name: 'Open record 4' }))
  fireEvent.click(await screen.findByRole('button', { name: 'Restore record 4' }))
  await waitFor(() => expect(restored).toHaveBeenCalledTimes(1))
  expect(calls.find((c) => c.method === 'POST')?.body).toEqual({ expected_revision: 3 })
  await screen.findByText('No deleted records.')
})

const photoId = 'a1'.repeat(16)
const receipts: AppDefinition = {
  collection: { fields: [{ name: 'receipt', type: 'attachment' }] },
  actions: { add: { kind: 'insert' }, edit: { kind: 'update' }, remove: { kind: 'delete' } },
}

test('a deleted record the person may not restore shows a note, never an image, and a live one still shows its photo', async () => {
  const gone = record(4, 3, { receipt: [photoId] }, { deleted_at: '2026-11-03T10:00:00.000Z', deleted_by: ana })
  const live = record(5, 1, { receipt: [photoId] })
  fakeFetch({
    [`GET ${base}/records/query`]: (call) => ({
      body: page(params(call.path).get('state') === 'deleted' ? [gone] : [live]),
    }),
    [`GET ${base}/records/4/history`]: { body: { record: gone, history: [], truncated: false, restorable: false } },
    [`GET ${base}/records/5/history`]: { body: { record: live, history: [], truncated: false } },
  })
  renderRecords({ definition: receipts })
  openExplorer()
  fireEvent.click(await screen.findByRole('tab', { name: 'Deleted' }))
  fireEvent.click(await screen.findByRole('button', { name: 'Open record 4' }))
  await within(await screen.findByRole('region', { name: 'Record 4' })).findByText(/file of a deleted record/)
  expect(within(drawer(4)).queryByRole('img')).toBeNull()
  fireEvent.click(screen.getByRole('button', { name: 'Close' }))
  fireEvent.click(await screen.findByRole('tab', { name: 'Records' }))
  fireEvent.click(await screen.findByRole('button', { name: 'Open record 5' }))
  const img = await within(await screen.findByRole('region', { name: 'Record 5' })).findByRole('img')
  expect(img.getAttribute('src')).toBe(`${base}/attachments/${photoId}/thumbnail`)
})

const signed: AppDefinition = {
  collection: { fields: [{ name: 'sign_off', type: 'signature' }] },
  actions: { add: { kind: 'insert' }, edit: { kind: 'update' }, remove: { kind: 'delete' } },
}

test('a deleted record’s signature, for someone who may not restore it, shows the note, never an image, and a live record’s signature still shows', async () => {
  const gone = record(4, 3, { sign_off: photoId }, { deleted_at: '2026-11-03T10:00:00.000Z', deleted_by: ana })
  const live = record(5, 1, { sign_off: photoId })
  fakeFetch({
    [`GET ${base}/records/query`]: (call) => ({
      body: page(params(call.path).get('state') === 'deleted' ? [gone] : [live]),
    }),
    [`GET ${base}/records/4/history`]: { body: { record: gone, history: [], truncated: false, restorable: false } },
    [`GET ${base}/records/5/history`]: { body: { record: live, history: [], truncated: false } },
  })
  renderRecords({ definition: signed })
  openExplorer()
  fireEvent.click(await screen.findByRole('tab', { name: 'Deleted' }))
  fireEvent.click(await screen.findByRole('button', { name: 'Open record 4' }))
  await within(await screen.findByRole('region', { name: 'Record 4' })).findByText(/file of a deleted record/)
  expect(within(drawer(4)).queryByRole('img')).toBeNull()
  fireEvent.click(screen.getByRole('button', { name: 'Close' }))
  fireEvent.click(await screen.findByRole('tab', { name: 'Records' }))
  fireEvent.click(await screen.findByRole('button', { name: 'Open record 5' }))
  const img = await within(await screen.findByRole('region', { name: 'Record 5' })).findByRole('img')
  expect(img.getAttribute('src')).toBe(`${base}/attachments/${photoId}/thumbnail`)
})

test('a record restored elsewhere, opened from a stale Deleted list, shows its photo again', async () => {
  const gone = record(4, 3, { receipt: [photoId] }, { deleted_at: '2026-11-03T10:00:00.000Z', deleted_by: ana })
  const restored = record(4, 4, { receipt: [photoId] })
  let current = gone
  fakeFetch({
    [`GET ${base}/records/query`]: () => ({ body: page([gone]) }),
    [`GET ${base}/records/4/history`]: () => ({ body: { record: current, history: [], truncated: false } }),
  })
  renderRecords({ definition: receipts })
  openExplorer()
  fireEvent.click(await screen.findByRole('tab', { name: 'Deleted' }))
  const open = await screen.findByRole('button', { name: 'Open record 4' })
  current = restored
  fireEvent.click(open)
  const img = await within(await screen.findByRole('region', { name: 'Record 4' })).findByRole('img')
  expect(img.getAttribute('src')).toBe(`${base}/attachments/${photoId}/thumbnail`)
})

const deletedAt = { deleted_at: '2026-11-03T10:00:00.000Z', deleted_by: ana }

test('a deleted record the person may restore shows its photo and the Restore button', async () => {
  const gone = record(4, 3, { receipt: [photoId] }, deletedAt)
  fakeFetch({
    [`GET ${base}/records/query`]: () => ({ body: page([gone]) }),
    [`GET ${base}/records/4/history`]: { body: { record: gone, history: [], truncated: false, restorable: true } },
  })
  renderRecords({ definition: receipts })
  openExplorer()
  fireEvent.click(await screen.findByRole('tab', { name: 'Deleted' }))
  fireEvent.click(await screen.findByRole('button', { name: 'Open record 4' }))
  const img = await within(await screen.findByRole('region', { name: 'Record 4' })).findByRole('img')
  expect(img.getAttribute('src')).toBe(`${base}/attachments/${photoId}/thumbnail`)
  expect(screen.getByRole('button', { name: 'Restore record 4' })).toBeTruthy()
  expect(screen.queryByText(/file of a deleted record/)).toBeNull()
})

test('a deleted record’s signature shows for someone who may restore it', async () => {
  const gone = record(4, 3, { sign_off: photoId }, deletedAt)
  fakeFetch({
    [`GET ${base}/records/query`]: () => ({ body: page([gone]) }),
    [`GET ${base}/records/4/history`]: { body: { record: gone, history: [], truncated: false, restorable: true } },
  })
  renderRecords({ definition: signed })
  openExplorer()
  fireEvent.click(await screen.findByRole('tab', { name: 'Deleted' }))
  fireEvent.click(await screen.findByRole('button', { name: 'Open record 4' }))
  const img = await within(await screen.findByRole('region', { name: 'Record 4' })).findByRole('img')
  expect(img.getAttribute('src')).toBe(`${base}/attachments/${photoId}/thumbnail`)
})

test('the server’s answer, not the app’s coarse right, decides the Restore button and the files', async () => {
  const gone = record(4, 3, { receipt: [photoId] }, deletedAt)
  const calls = fakeFetch({
    [`GET ${base}/records/query`]: () => ({ body: page([gone]) }),
    [`GET ${base}/records/4/history`]: { body: { record: gone, history: [], truncated: false, restorable: false } },
  })
  renderRecords({ definition: receipts })
  openExplorer()
  fireEvent.click(await screen.findByRole('tab', { name: 'Deleted' }))
  fireEvent.click(await screen.findByRole('button', { name: 'Open record 4' }))
  await within(await screen.findByRole('region', { name: 'Record 4' })).findByText(/file of a deleted record/)
  expect(screen.queryByRole('button', { name: 'Restore record 4' })).toBeNull()
  expect(within(drawer(4)).queryByRole('img')).toBeNull()
  expect(calls.some((c) => c.path.includes('/attachments/'))).toBe(false)
})

test('a person whose cached right is older than a grant still gets the Restore button from the server’s answer', async () => {
  const gone = record(4, 3, { receipt: [photoId] }, deletedAt)
  fakeFetch({
    [`GET ${base}/records/query`]: () => ({ body: page([gone]) }),
    [`GET ${base}/records/4/history`]: { body: { record: gone, history: [], truncated: false, restorable: true } },
  })
  renderRecords({ definition: receipts, access: { ...manager, modify_records: 'none' } })
  openExplorer()
  fireEvent.click(await screen.findByRole('tab', { name: 'Deleted' }))
  fireEvent.click(await screen.findByRole('button', { name: 'Open record 4' }))
  await within(await screen.findByRole('region', { name: 'Record 4' })).findByRole('img')
  expect(screen.getByRole('button', { name: 'Restore record 4' })).toBeTruthy()
})

test('a restorable answer held while another record is opened enables nothing in the new view', async () => {
  const first = record(4, 3, { receipt: [photoId] }, deletedAt)
  const second = record(5, 3, { receipt: [photoId] }, deletedAt)
  let release!: () => void
  const held = new Promise<void>((resolve) => {
    release = resolve
  })
  fakeFetch({
    [`GET ${base}/records/query`]: () => ({ body: page([first, second]) }),
    [`GET ${base}/records/4/history`]: async () => {
      await held
      return { body: { record: first, history: [], truncated: false, restorable: true } }
    },
    [`GET ${base}/records/5/history`]: { body: { record: second, history: [], truncated: false, restorable: false } },
  })
  renderRecords({ definition: receipts })
  openExplorer()
  fireEvent.click(await screen.findByRole('tab', { name: 'Deleted' }))
  fireEvent.click(await screen.findByRole('button', { name: 'Open record 4' }))
  fireEvent.click(await screen.findByRole('button', { name: 'Close' }))
  fireEvent.click(await screen.findByRole('button', { name: 'Open record 5' }))
  await within(await screen.findByRole('region', { name: 'Record 5' })).findByText(/file of a deleted record/)
  await act(async () => {
    release()
    await Promise.resolve()
  })
  expect(screen.queryByRole('button', { name: /Restore record/ })).toBeNull()
  expect(within(drawer(5)).queryByRole('img')).toBeNull()
})

test('a restore the server refuses is told, translated', async () => {
  fakeFetch({
    [`GET ${base}/records/query`]: {
      body: page([record(4, 3, { description: 'Lunch' }, { deleted_at: '2026-11-03T10:00:00.000Z', deleted_by: ana })]),
    },
    [`GET ${base}/records/4/history`]: {
      body: {
        record: record(4, 3, { description: 'Lunch' }, { deleted_at: '2026-11-03T10:00:00.000Z' }),
        history: [],
        truncated: false,
        restorable: true,
      },
    },
    [`POST ${base}/records/4/restore`]: {
      status: 409,
      body: { error: 'the record changed since you read it', code: 'app_record_conflict', params: { id: 4 } },
    },
  })
  const restored = vi.fn()
  renderRecords({ onRestored: restored })
  openExplorer()
  fireEvent.click(await screen.findByRole('tab', { name: 'Deleted' }))
  fireEvent.click(await screen.findByRole('button', { name: 'Open record 4' }))
  fireEvent.click(await screen.findByRole('button', { name: 'Restore record 4' }))
  expect((await screen.findByRole('alert')).textContent).toContain('Someone else changed this record')
  expect(restored).not.toHaveBeenCalled()
})

test('shows a change the server made on its own as an integration, not as a person', async () => {
  const system = (over: Record<string, unknown> = {}) => ({
    id: 0,
    name: '',
    agent: false,
    system: { kind: 'integration', id: 7, ...over },
  })
  fakeFetch({
    [`GET ${base}/records/query`]: {
      body: page([
        record(4, 4, { description: 'Lunch' }, { updated_by: system({ provider: 'Stripe', name: 'payments' }) }),
      ]),
    },
    [`GET ${base}/records/4/history`]: {
      body: {
        record: record(
          4,
          4,
          { description: 'Lunch' },
          { updated_by: system({ provider: 'Stripe', name: 'payments' }) },
        ),
        history: [
          { revision: 4, operation: 'update', data: {}, at: '2026-11-04T10:00:00.000Z', by: system({ removed: true }) },
          {
            revision: 3,
            operation: 'update',
            data: {},
            at: '2026-11-03T10:00:00.000Z',
            by: system({ name: 'payments' }),
          },
          {
            revision: 2,
            operation: 'update',
            data: {},
            at: '2026-11-02T10:00:00.000Z',
            by: system({ provider: 'Stripe', name: 'payments' }),
            action: 'payment.succeeded',
          },
          { revision: 1, operation: 'insert', data: {}, at: '2026-11-01T10:00:00.000Z', by: system() },
        ],
        truncated: false,
      },
    },
  })
  renderRecords()
  openExplorer()
  fireEvent.click(await screen.findByRole('button', { name: 'Open record 4' }))
  const versions = within(await screen.findByRole('list', { name: 'Changes to record 4' })).getAllByRole('listitem')
  expect(versions.map((v) => v.textContent)).toEqual([
    expect.stringContaining('an integration that was removed'),
    expect.stringContaining('payments (integration)'),
    expect.stringContaining('Stripe: payments'),
    expect.stringContaining('an integration'),
  ])
  for (const v of versions) expect(v.textContent).not.toContain('a removed account')
})

test('shows a record a message created as received by the integration', async () => {
  const system = {
    id: 0,
    name: '',
    agent: false,
    system: { kind: 'integration', id: 7, provider: 'Mailbox', name: 'inbox' },
  }
  fakeFetch({
    [`GET ${base}/records/query`]: {
      body: page([
        record(
          4,
          1,
          { description: 'Hello' },
          { created_by: system, updated_by: system, created_at: '2026-11-01T10:00:00.000Z' },
        ),
      ]),
    },
    [`GET ${base}/records/4/history`]: {
      body: {
        record: record(4, 1, { description: 'Hello' }, { created_by: system, updated_by: system }),
        history: [{ revision: 1, operation: 'insert', data: {}, at: '2026-11-01T10:00:00.000Z', by: system }],
        truncated: false,
      },
    },
  })
  renderRecords()
  openExplorer()
  fireEvent.click(await screen.findByRole('button', { name: 'Open record 4' }))
  expect((await screen.findByText(/Received/)).textContent).toContain('Mailbox: inbox')
})

test('shows the history of a record, and offers no restore or edit without the right to change records', async () => {
  fakeFetch({
    [`GET ${base}/records/query`]: { body: page([record(4, 2, { description: 'Lunch', amount: 12.5 })]) },
    [`GET ${base}/records/4/history`]: {
      body: {
        record: record(4, 2, { description: 'Lunch', amount: 12.5 }),
        history: [
          {
            revision: 2,
            operation: 'update',
            data: { description: 'Lunch', amount: 12.5 },
            at: '2026-11-02T10:00:00.000Z',
            by: ana,
            action: 'edit',
          },
          {
            revision: 1,
            operation: 'insert',
            data: { description: 'Lunch', amount: 10 },
            at: '2026-11-01T10:00:00.000Z',
            by: { id: 2, name: 'Rui', agent: true },
            synthetic: true,
          },
        ],
        truncated: false,
      },
    },
  })
  const reader: AppAccess = { ...manager, roles: ['reader'], submit: false, modify_records: 'none' }
  const { unmount } = renderRecords({ access: reader })
  openExplorer()
  fireEvent.click(await screen.findByRole('button', { name: 'Open record 4' }))
  const versions = within(await screen.findByRole('list', { name: 'Changes to record 4' })).getAllByRole('listitem')
  expect(versions).toHaveLength(2)
  expect(versions[0].textContent).toContain('Changed')
  expect(versions[1].textContent).toContain('Rui (through the agent)')
  expect(versions[1].textContent).toContain('amount: 10')
  expect(versions[1].textContent).toContain('Made before history was kept')
  expect(within(drawer()).queryByRole('textbox')).toBeNull()
  expect(within(drawer()).queryByRole('button', { name: /Save|Delete|Restore/ })).toBeNull()
  unmount()

  const builder: AppAccess = { ...manager, roles: ['builder'], read_records: 'none', modify_records: 'none' }
  renderRecords({ access: builder })
  await waitFor(() => expect(screen.queryByRole('button', { name: 'Records and changes' })).toBeNull())
})

test('on a phone: cards, an editor that sends the revision it saw, and a conflict that keeps what was typed', async () => {
  phone()
  let revision = 2
  let current: Record<string, unknown> = { description: 'Lunch', amount: 12.5, kind: 'food' }
  const calls = fakeFetch({
    [`GET ${base}/records/query`]: () => ({ body: page([record(4, revision, current)]) }),
    [`GET ${base}/records/4/history`]: () => ({
      body: { record: record(4, revision, current), history: [], truncated: false },
    }),
    [`POST ${base}/actions`]: (call) => {
      const sent = call.body as { expectedRevision: number; context: Record<string, unknown> }
      if (sent.expectedRevision !== revision) {
        return {
          status: 409,
          body: {
            error: 'the record changed since you read it',
            code: 'app_record_conflict',
            params: { id: 4 },
            current: { id: 4, _revision: revision, ...current },
          },
        }
      }
      const { id: _id, ...changes } = sent.context
      current = { ...current, ...changes }
      revision += 1
      return { body: [] }
    },
  })
  renderRecords()
  openExplorer()
  expect(await screen.findByText('Lunch')).toBeTruthy()
  expect(screen.queryByRole('table')).toBeNull()
  fireEvent.click(screen.getByRole('button', { name: 'Open record 4' }))

  const description = (await waitFor(() => field('description'))) as HTMLInputElement
  fireEvent.change(description, { target: { value: 'Team lunch' } })
  revision = 3
  current = { description: 'Business lunch', amount: 20, kind: 'travel' }
  fireEvent.click(screen.getByRole('button', { name: 'Save changes' }))

  const conflict = await screen.findByRole('region', { name: 'Someone else changed this record since you opened it' })
  expect(calls.filter((c) => c.method === 'POST')).toHaveLength(1)
  const first = calls.find((c) => c.method === 'POST')
  expect((first?.body as { expectedRevision: number } | undefined)?.expectedRevision).toBe(2)
  expect((field('description') as HTMLInputElement).value).toBe('Team lunch')
  expect(conflict.textContent).toContain('Team lunch')
  expect(conflict.textContent).toContain('Business lunch')
  expect((field('amount') as HTMLInputElement).value).toBe('20')
  expect((field('kind') as HTMLSelectElement).value).toBe('travel')
  expect(screen.getByRole('alert').textContent).toContain('Someone else changed this record')

  fireEvent.click(screen.getByRole('button', { name: 'Save my changes over the current version' }))
  await waitFor(() => expect(within(drawer()).getByRole('status').textContent).toBe('Saved.'))
  const second = calls.filter((c) => c.method === 'POST')[1]?.body as {
    expectedRevision: number
    context: Record<string, unknown>
    name: string
    release: number
  }
  expect(second.expectedRevision).toBe(3)
  expect(second.context).toEqual({ id: 4, description: 'Team lunch' })
  expect(second.name).toBe('edit')
  expect(second.release).toBe(3)
  expect(current).toEqual({ description: 'Team lunch', amount: 20, kind: 'travel' })
})

test('dropping an edit after a conflict goes back to the current record', async () => {
  phone()
  let revision = 2
  const calls = fakeFetch({
    [`GET ${base}/records/query`]: () => ({
      body: page([record(4, revision, { description: revision === 2 ? 'Lunch' : 'Dinner' })]),
    }),
    [`GET ${base}/records/4/history`]: () => ({
      body: {
        record: record(4, revision, { description: revision === 2 ? 'Lunch' : 'Dinner' }),
        history: [],
        truncated: false,
      },
    }),
    [`POST ${base}/actions`]: () => ({
      status: 409,
      body: {
        error: 'x',
        code: 'app_record_conflict',
        params: { id: 4 },
        current: { id: 4, _revision: 3, description: 'Dinner' },
      },
    }),
  })
  renderRecords()
  openExplorer()
  fireEvent.click(await screen.findByRole('button', { name: 'Open record 4' }))
  fireEvent.change(await waitFor(() => field('description')), { target: { value: 'Brunch' } })
  revision = 3
  fireEvent.click(screen.getByRole('button', { name: 'Save changes' }))
  await screen.findByRole('region', { name: 'Someone else changed this record since you opened it' })
  expect((field('description') as HTMLInputElement).value).toBe('Brunch')
  fireEvent.click(screen.getByRole('button', { name: 'Drop my changes and use the current record' }))
  await waitFor(() => expect((field('description') as HTMLInputElement).value).toBe('Dinner'))
  expect(screen.queryByRole('region', { name: 'Someone else changed this record since you opened it' })).toBeNull()
  expect(calls.filter((c) => c.method === 'POST')).toHaveLength(1)
})

const captured: AppDefinition = {
  collection: {
    fields: [
      { name: 'amount', type: 'number' },
      { name: 'code', type: 'barcode' },
      { name: 'place', type: 'location' },
      { name: 'signed', type: 'signature' },
      { name: 'photos', type: 'attachment' },
    ],
  },
  actions: { add: { kind: 'insert' }, edit: { kind: 'update' } },
}

test('only the fields the server can put in order are offered to sort by', async () => {
  fakeFetch({ [`GET ${base}/records/query`]: { body: page([record(4, 2, { amount: 12.5 })]) } })
  renderRecords({ definition: captured })
  openExplorer()
  await screen.findByText('12.5')
  for (const sortable of ['amount', 'code']) expect(screen.getByRole('button', { name: sortable })).toBeTruthy()
  for (const evidence of ['place', 'signed', 'photos']) {
    expect(screen.queryByRole('button', { name: evidence })).toBeNull()
    expect(screen.getByRole('columnheader', { name: evidence })).toBeTruthy()
  }
})

test('on a phone the sort menu leaves out what the server refuses to sort by', async () => {
  phone()
  fakeFetch({ [`GET ${base}/records/query`]: { body: page([record(4, 2, { amount: 12.5 })]) } })
  renderRecords({ definition: captured })
  openExplorer()
  const menu = (await screen.findByLabelText('Sort by')) as HTMLSelectElement
  expect([...menu.options].map((o) => o.value)).toEqual(['_updated', 'amount', 'code'])
})

test('the filter offers only the fields the server can filter by, each with its own conditions', async () => {
  fakeFetch({ [`GET ${base}/records/query`]: { body: page([record(4, 2, { amount: 12.5 })]) } })
  renderRecords({ definition: captured })
  openExplorer()
  await screen.findByText('12.5')
  const form = screen.getByRole('form', { name: 'Filter the records' })
  const field = within(form).getByLabelText('Field') as HTMLSelectElement
  expect([...field.options].map((o) => o.value)).toEqual(['amount', 'code'])
  const conditions = () =>
    [...(within(form).getByLabelText('Condition') as HTMLSelectElement).options].map((o) => o.value)
  expect(conditions()).toEqual(['eq', 'ne', 'lt', 'lte', 'gt', 'gte'])
  fireEvent.change(field, { target: { value: 'code' } })
  expect(conditions()).toEqual(['eq', 'ne', 'contains'])
})

const labelled: AppDefinition = {
  collection: {
    fields: [
      { name: 'description', type: 'string' },
      { name: 'kind', type: 'choice', options: ['food', 'travel'], option_labels: { food: 'Food', travel: 'Travel' } },
    ],
  },
  actions: { add: { kind: 'insert' }, edit: { kind: 'update' } },
}

test('a choice reads by its label in the table, the filter and the record, and is stored and asked for as it is', async () => {
  const calls = fakeFetch({
    [`GET ${base}/records/query`]: { body: page([record(4, 2, { description: 'Lunch', kind: 'food' })]) },
    [`GET ${base}/records/4/history`]: {
      body: {
        record: record(4, 2, { description: 'Lunch', kind: 'food' }),
        history: [
          {
            revision: 1,
            operation: 'insert',
            data: { description: 'Lunch', kind: 'travel' },
            at: '2026-11-01T10:00:00.000Z',
            by: ana,
          },
        ],
        truncated: false,
      },
    },
  })
  renderRecords({ definition: labelled })
  openExplorer()
  const row = (await screen.findByText('Lunch')).closest('tr') as HTMLElement
  expect(within(row).getByText('Food')).toBeTruthy()
  expect(within(row).queryByText('food')).toBeNull()

  const form = screen.getByRole('form', { name: 'Filter the records' })
  fireEvent.change(within(form).getByLabelText('Field'), { target: { value: 'kind' } })
  const value = within(form).getByLabelText('Value') as HTMLSelectElement
  expect([...value.options].map((o) => o.textContent)).toEqual(['Value', 'Food', 'Travel'])
  fireEvent.change(value, { target: { value: 'food' } })
  fireEvent.click(within(form).getByRole('button', { name: 'Add filter' }))
  await waitFor(() => expect(params(calls.at(-1)?.path ?? '').getAll('filter')).toEqual(['kind:eq:food']))
  expect(screen.getByRole('list', { name: 'Filters in use' }).textContent).toContain('kind is Food')

  fireEvent.click(await screen.findByRole('button', { name: 'Open record 4' }))
  const picker = (await waitFor(() => field('kind'))) as HTMLSelectElement
  expect([...picker.options].map((o) => o.textContent)).toEqual(['Not set', 'Food', 'Travel'])
  expect(picker.value).toBe('food')
  const versions = within(await screen.findByRole('list', { name: 'Changes to record 4' })).getAllByRole('listitem')
  expect(versions[0].textContent).toContain('kind: Travel')
})

test('a stored option with no label, or that the app no longer lists, reads as it is stored', async () => {
  fakeFetch({ [`GET ${base}/records/query`]: { body: page([record(4, 2, { description: 'Walk', kind: 'gone' })]) } })
  renderRecords({
    definition: {
      ...labelled,
      collection: {
        fields: [
          labelled.collection.fields[0],
          { name: 'kind', type: 'choice', options: ['food', 'travel'], option_labels: { food: 'Food' } },
        ],
      },
    },
  })
  openExplorer()
  const row = (await screen.findByText('Walk')).closest('tr') as HTMLElement
  expect(within(row).getByText('gone')).toBeTruthy()
})

test('a record opens in a drawer beside the list; deleting it asks first, and a cancel sends nothing', async () => {
  const calls = fakeFetch({
    [`GET ${base}/records/query`]: { body: page([record(4, 2, { description: 'Lunch', amount: 12.5 })]) },
    [`GET ${base}/records/4/history`]: {
      body: { record: record(4, 2, { description: 'Lunch', amount: 12.5 }), history: [], truncated: false },
    },
    [`POST ${base}/actions`]: { body: [] },
  })
  const changed = vi.fn()
  renderRecords({ onRestored: changed })
  openExplorer()
  fireEvent.click(await screen.findByRole('button', { name: 'Open record 4' }))
  await waitFor(() => field('description'))
  expect(screen.getByRole('table')).toBeTruthy()

  fireEvent.click(within(drawer()).getByRole('button', { name: 'Delete' }))
  const ask = await screen.findByRole('alertdialog', { name: 'Delete record 4?' })
  fireEvent.click(within(ask).getByRole('button', { name: 'Cancel' }))
  await waitFor(() => expect(screen.queryByRole('alertdialog')).toBeNull())
  expect(calls.some((c) => c.method === 'POST')).toBe(false)

  fireEvent.click(within(drawer()).getByRole('button', { name: 'Delete' }))
  fireEvent.click(
    within(await screen.findByRole('alertdialog', { name: 'Delete record 4?' })).getByRole('button', {
      name: 'Yes, delete this record',
    }),
  )
  await waitFor(() => expect(changed).toHaveBeenCalledTimes(1))
  const sent = calls.find((c) => c.method === 'POST')?.body as {
    name: string
    context: unknown
    expectedRevision: number
  }
  expect(sent.name).toBe('remove')
  expect(sent.context).toEqual({ id: 4 })
  expect(sent.expectedRevision).toBe(2)
  await waitFor(() => expect(screen.queryByRole('region', { name: 'Record 4' })).toBeNull())
  await waitFor(() => expect(document.activeElement?.textContent).toMatch(/matching records/))
})

async function editing(over: { conflict?: boolean } = {}) {
  let revision = 2
  const current = { description: 'Lunch', amount: 12.5, kind: 'food' }
  const calls = fakeFetch({
    [`GET ${base}/records/query`]: {
      body: page([record(4, revision, current), record(5, 1, { description: 'Taxi', amount: 8 })]),
    },
    [`GET ${base}/records/4/history`]: () => ({
      body: { record: record(4, revision, current), history: [], truncated: false },
    }),
    [`GET ${base}/records/5/history`]: {
      body: { record: record(5, 1, { description: 'Taxi', amount: 8 }), history: [], truncated: false },
    },
    [`POST ${base}/actions`]: () => {
      revision += 1
      return {
        status: 409,
        body: {
          error: 'the record changed since you read it',
          code: 'app_record_conflict',
          params: { id: 4 },
          current: { id: 4, _revision: revision, ...current, description: 'Business lunch' },
        },
      }
    },
  })
  renderRecords()
  openExplorer()
  fireEvent.click(await screen.findByRole('button', { name: 'Open record 4' }))
  const description = (await waitFor(() => field('description'))) as HTMLInputElement
  fireEvent.change(description, { target: { value: 'Team lunch' } })
  if (over.conflict) {
    fireEvent.click(within(drawer()).getByRole('button', { name: 'Save changes' }))
    await within(drawer()).findByRole('region', { name: 'Someone else changed this record since you opened it' })
  }
  return { calls, description }
}

const leaving = () => screen.findByRole('alertdialog', { name: 'Discard your changes to this record?' })
const pressEscape = (el: Element) => fireEvent.keyDown(el, { key: 'Escape' })

test('with a change not saved, Escape asks first; keeping is the default and keeps the text', async () => {
  await editing()
  const close = within(drawer()).getByRole('button', { name: 'Close' })
  close.focus()
  pressEscape(close)
  const ask = await leaving()
  expect(document.activeElement).toBe(within(ask).getByRole('button', { name: 'Keep editing' }))
  fireEvent.click(within(ask).getByRole('button', { name: 'Keep editing' }))
  await waitFor(() => expect(screen.queryByRole('alertdialog')).toBeNull())
  expect((field('description') as HTMLInputElement).value).toBe('Team lunch')

  pressEscape(close)
  fireEvent.click(within(await leaving()).getByRole('button', { name: 'Discard my changes' }))
  await waitFor(() => expect(screen.queryByRole('region', { name: 'Record 4' })).toBeNull())
})

test('Escape in a field is the field’s (a text, a choice, the list’s search): it never closes the drawer', async () => {
  const { description } = await editing()
  for (const el of [description, field('kind'), screen.getByRole('searchbox')]) {
    pressEscape(el)
    await new Promise((r) => setTimeout(r, 0))
    expect(screen.queryByRole('alertdialog')).toBeNull()
    expect(drawer()).toBeTruthy()
  }
  expect((field('description') as HTMLInputElement).value).toBe('Team lunch')
})

test('closing the drawer with its button, with a change not saved, asks first', async () => {
  await editing()
  fireEvent.click(within(drawer()).getByRole('button', { name: 'Close' }))
  fireEvent.click(within(await leaving()).getByRole('button', { name: 'Keep editing' }))
  await waitFor(() => expect(screen.queryByRole('alertdialog')).toBeNull())
  expect((field('description') as HTMLInputElement).value).toBe('Team lunch')
})

test('sorting the list with a change not saved asks first, and asks the server nothing until discarded', async () => {
  const { calls } = await editing()
  const before = calls.filter((c) => c.path.includes('/records/query')).length
  fireEvent.click(screen.getByRole('button', { name: 'amount' }))
  fireEvent.click(within(await leaving()).getByRole('button', { name: 'Keep editing' }))
  await waitFor(() => expect(screen.queryByRole('alertdialog')).toBeNull())
  expect(calls.filter((c) => c.path.includes('/records/query')).length).toBe(before)
  expect(drawer()).toBeTruthy()

  fireEvent.click(screen.getByRole('button', { name: 'amount' }))
  fireEvent.click(within(await leaving()).getByRole('button', { name: 'Discard my changes' }))
  await waitFor(() => expect(calls.filter((c) => c.path.includes('/records/query')).length).toBe(before + 1))
  expect(screen.queryByRole('region', { name: 'Record 4' })).toBeNull()
})

test('opening another record with a change not saved asks first', async () => {
  await editing()
  fireEvent.click(screen.getByRole('button', { name: 'Open record 5' }))
  fireEvent.click(within(await leaving()).getByRole('button', { name: 'Keep editing' }))
  await waitFor(() => expect(screen.queryByRole('alertdialog')).toBeNull())
  expect((field('description') as HTMLInputElement).value).toBe('Team lunch')
  expect(screen.queryByRole('region', { name: 'Record 5' })).toBeNull()
})

test('with a conflict on screen, Escape asks first: neither version is lost without a choice', async () => {
  await editing({ conflict: true })
  pressEscape(drawer())
  fireEvent.click(within(await leaving()).getByRole('button', { name: 'Keep editing' }))
  await waitFor(() => expect(screen.queryByRole('alertdialog')).toBeNull())
  expect(
    within(drawer()).getByRole('region', { name: 'Someone else changed this record since you opened it' }),
  ).toBeTruthy()
  expect((field('description') as HTMLInputElement).value).toBe('Team lunch')
})

test('with nothing changed, Escape closes the drawer at once', async () => {
  fakeFetch({
    [`GET ${base}/records/query`]: { body: page([record(4, 2, { description: 'Lunch' })]) },
    [`GET ${base}/records/4/history`]: {
      body: { record: record(4, 2, { description: 'Lunch' }), history: [], truncated: false },
    },
  })
  renderRecords()
  openExplorer()
  fireEvent.click(await screen.findByRole('button', { name: 'Open record 4' }))
  await waitFor(() => field('description'))
  pressEscape(drawer())
  await waitFor(() => expect(screen.queryByRole('region', { name: 'Record 4' })).toBeNull())
  expect(screen.queryByRole('alertdialog')).toBeNull()
})

test('the record’s form leaves required fields to the server: the browser never blocks a save', async () => {
  await editing()
  const description = field('description') as HTMLInputElement
  expect(description.required).toBe(false)
  expect(description.getAttribute('aria-required')).toBe('true')
  expect(within(drawer()).getByText('description').closest('.ui-field')?.textContent).toContain('*')
  expect(field('amount').getAttribute('aria-required')).toBeNull()
})

test('a delete that finishes after another record was opened closes nothing, and what was typed there stays', async () => {
  let finish: (a: { body: unknown }) => void = () => {}
  fakeFetch({
    [`GET ${base}/records/query`]: {
      body: page([record(4, 2, { description: 'Lunch' }), record(5, 1, { description: 'Taxi' })]),
    },
    [`GET ${base}/records/4/history`]: {
      body: { record: record(4, 2, { description: 'Lunch' }), history: [], truncated: false },
    },
    [`GET ${base}/records/5/history`]: {
      body: { record: record(5, 1, { description: 'Taxi' }), history: [], truncated: false },
    },
    [`POST ${base}/actions`]: () =>
      new Promise((resolve) => {
        finish = resolve
      }),
  })
  renderRecords()
  openExplorer()
  fireEvent.click(await screen.findByRole('button', { name: 'Open record 4' }))
  await waitFor(() => field('description'))
  fireEvent.click(within(drawer(4)).getByRole('button', { name: 'Delete' }))
  fireEvent.click(
    within(await screen.findByRole('alertdialog', { name: 'Delete record 4?' })).getByRole('button', {
      name: 'Yes, delete this record',
    }),
  )
  fireEvent.click(screen.getByRole('button', { name: 'Open record 5' }))
  const taxi = (await waitFor(() => within(drawer(5)).getByLabelText(/^description/))) as HTMLInputElement
  fireEvent.change(taxi, { target: { value: 'Taxi to the station' } })
  await act(async () => finish({ body: [] }))
  await new Promise((r) => setTimeout(r, 0))
  expect(screen.getByRole('region', { name: 'Record 5' })).toBeTruthy()
  expect((within(drawer(5)).getByLabelText(/^description/) as HTMLInputElement).value).toBe('Taxi to the station')
})

test('on a phone, choosing a sort with a change not saved applies the sort chosen once discarded', async () => {
  phone()
  const { calls } = await editing()
  fireEvent.change(screen.getByLabelText('Sort by'), { target: { value: 'amount' } })
  fireEvent.click(within(await leaving()).getByRole('button', { name: 'Discard my changes' }))
  await waitFor(() =>
    expect(calls.some((c) => c.path.includes('/records/query') && params(c.path).get('sort') === 'amount')).toBe(true),
  )
})

test('a filter not added after all (the person kept a record’s changes) keeps its typed value', async () => {
  await editing()
  const form = screen.getByRole('form', { name: 'Filter the records' })
  fireEvent.change(within(form).getByLabelText('Value'), { target: { value: 'Taxi' } })
  fireEvent.click(within(form).getByRole('button', { name: 'Add filter' }))
  fireEvent.click(within(await leaving()).getByRole('button', { name: 'Keep editing' }))
  await waitFor(() => expect(screen.queryByRole('alertdialog')).toBeNull())
  expect((within(form).getByLabelText('Value') as HTMLInputElement).value).toBe('Taxi')
  expect(screen.queryByRole('list', { name: 'Filters in use' })).toBeNull()

  fireEvent.click(within(form).getByRole('button', { name: 'Add filter' }))
  fireEvent.click(within(await leaving()).getByRole('button', { name: 'Discard my changes' }))
  await screen.findByRole('list', { name: 'Filters in use' })
  expect((within(form).getByLabelText('Value') as HTMLInputElement).value).toBe('')
})

test('a delete that finishes after the same record was opened again closes nothing of the new opening', async () => {
  let finish: (a: { body: unknown }) => void = () => {}
  fakeFetch({
    [`GET ${base}/records/query`]: {
      body: page([record(4, 2, { description: 'Lunch' }), record(5, 1, { description: 'Taxi' })]),
    },
    [`GET ${base}/records/4/history`]: {
      body: { record: record(4, 2, { description: 'Lunch' }), history: [], truncated: false },
    },
    [`GET ${base}/records/5/history`]: {
      body: { record: record(5, 1, { description: 'Taxi' }), history: [], truncated: false },
    },
    [`POST ${base}/actions`]: () =>
      new Promise((resolve) => {
        finish = resolve
      }),
  })
  renderRecords()
  openExplorer()
  fireEvent.click(await screen.findByRole('button', { name: 'Open record 4' }))
  await waitFor(() => field('description'))
  fireEvent.click(within(drawer(4)).getByRole('button', { name: 'Delete' }))
  fireEvent.click(
    within(await screen.findByRole('alertdialog', { name: 'Delete record 4?' })).getByRole('button', {
      name: 'Yes, delete this record',
    }),
  )
  fireEvent.click(screen.getByRole('button', { name: 'Open record 5' }))
  await waitFor(() => within(drawer(5)).getByLabelText(/^description/))
  fireEvent.click(screen.getByRole('button', { name: 'Open record 4' }))
  const again = (await waitFor(() => within(drawer(4)).getByLabelText(/^description/))) as HTMLInputElement
  fireEvent.change(again, { target: { value: 'Lunch with the team' } })
  await act(async () => finish({ body: [] }))
  await new Promise((r) => setTimeout(r, 0))
  expect(screen.getByRole('region', { name: 'Record 4' })).toBeTruthy()
  expect((within(drawer(4)).getByLabelText(/^description/) as HTMLInputElement).value).toBe('Lunch with the team')
})

test('another section (the switcher, the router) asks first over a record not saved, and goes on when it is discarded', async () => {
  await editing()
  const from = window.location.pathname
  act(() => navigate('/w/1/settings'))
  const ask = await leaving()
  expect(window.location.pathname).toBe(from)
  fireEvent.click(within(ask).getByRole('button', { name: 'Discard my changes' }))
  await waitFor(() => expect(window.location.pathname).toBe('/w/1/settings'))
})

async function back() {
  await act(async () => {
    const done = new Promise((r) => window.addEventListener('popstate', () => setTimeout(r, 0), { once: true }))
    window.history.back()
    await done
  })
  await act(() => new Promise((r) => setTimeout(r, 20)))
}

test('a move to another address of the same app: keeping stays with the draft; discarding closes the drawer and goes', async () => {
  window.history.replaceState(null, '', '/w/1/apps/1-1-new')
  await editing()
  const length = window.history.length
  act(() => navigate('/w/1/apps/1-1'))
  fireEvent.click(within(await leaving()).getByRole('button', { name: 'Keep editing' }))
  await waitFor(() => expect(screen.queryByRole('alertdialog')).toBeNull())
  expect(window.location.pathname).toBe('/w/1/apps/1-1-new')
  expect(window.history.length).toBe(length)
  expect((field('description') as HTMLInputElement).value).toBe('Team lunch')
  act(() => navigate('/w/1/apps/1-1'))
  fireEvent.click(within(await leaving()).getByRole('button', { name: 'Discard my changes' }))
  await waitFor(() => expect(window.location.pathname).toBe('/w/1/apps/1-1'))
  await waitFor(() => expect(screen.queryByRole('region', { name: 'Record 4' })).toBeNull())
  act(() => navigate('/w/1/apps/1-1-new'))
  expect(window.location.pathname).toBe('/w/1/apps/1-1-new')
  fireEvent.click(screen.getByRole('button', { name: 'Open record 4' }))
  fireEvent.change(await waitFor(() => field('description')), { target: { value: 'Again' } })
  fireEvent.click(within(drawer()).getByRole('button', { name: 'Close' }))
  expect(await leaving()).toBeTruthy()
})

test('Back to another address of the same app asks: keeping undoes it, discarding closes the drawer and goes back', async () => {
  act(() => navigate('/w/1/apps/1-1'))
  act(() => navigate('/w/1/apps/1-1-new'))
  await editing()
  const length = window.history.length
  await back()
  fireEvent.click(within(await leaving()).getByRole('button', { name: 'Keep editing' }))
  await waitFor(() => expect(screen.queryByRole('alertdialog')).toBeNull())
  expect(window.location.pathname).toBe('/w/1/apps/1-1-new')
  expect(window.history.length).toBe(length)
  expect((field('description') as HTMLInputElement).value).toBe('Team lunch')
  await back()
  fireEvent.click(within(await leaving()).getByRole('button', { name: 'Discard my changes' }))
  await waitFor(() => expect(window.location.pathname).toBe('/w/1/apps/1-1'))
  await waitFor(() => expect(screen.queryByRole('region', { name: 'Record 4' })).toBeNull())
})

test('a field typed and put back by hand is not a change: nothing is asked', async () => {
  const { description } = await editing()
  fireEvent.change(description, { target: { value: 'Lunch' } })
  const unload = new Event('beforeunload', { cancelable: true })
  window.dispatchEvent(unload)
  expect(unload.defaultPrevented).toBe(false)
  const from = window.location.pathname
  act(() => navigate(`${from}/x`))
  expect(window.location.pathname).toBe(`${from}/x`)
  fireEvent.click(within(drawer()).getByRole('button', { name: 'Close' }))
  await waitFor(() => expect(screen.queryByRole('region', { name: 'Record 4' })).toBeNull())
  expect(screen.queryByRole('alertdialog')).toBeNull()
})

test('closing or reloading the tab over a record not saved gets the browser’s question, until the drawer goes', async () => {
  await editing()
  const before = new Event('beforeunload', { cancelable: true })
  window.dispatchEvent(before)
  expect(before.defaultPrevented).toBe(true)
  fireEvent.click(within(drawer()).getByRole('button', { name: 'Close' }))
  fireEvent.click(within(await leaving()).getByRole('button', { name: 'Discard my changes' }))
  await waitFor(() => expect(screen.queryByRole('region', { name: 'Record 4' })).toBeNull())
  const after = new Event('beforeunload', { cancelable: true })
  window.dispatchEvent(after)
  expect(after.defaultPrevented).toBe(false)
})

test('the browser’s question goes in the same commit as the drawer, before anything else can run', async () => {
  await editing()
  const asked = new Promise<boolean>((resolve) => {
    const watch = new MutationObserver(() => {
      if (screen.queryByRole('region', { name: 'Record 4' })) return
      watch.disconnect()
      const unload = new Event('beforeunload', { cancelable: true })
      window.dispatchEvent(unload)
      resolve(unload.defaultPrevented)
    })
    watch.observe(document.body, { childList: true, subtree: true })
  })
  fireEvent.click(within(drawer()).getByRole('button', { name: 'Close' }))
  fireEvent.click(within(await leaving()).getByRole('button', { name: 'Discard my changes' }))
  expect(await asked).toBe(false)
})

test('a sign-out’s question about a record not saved only asks: the drawer keeps the change until the sign-out is certain', async () => {
  await editing()
  let mayGo = false
  act(() =>
    beforeLeaving(() => {
      mayGo = true
    }),
  )
  fireEvent.click(within(await leaving()).getByRole('button', { name: 'Discard my changes' }))
  await waitFor(() => expect(mayGo).toBe(true))
  expect(screen.getByRole('region', { name: 'Record 4' })).toBeTruthy()
  expect((field('description') as HTMLInputElement).value).toBe('Team lunch')
})

test('a person who reads every record but may change only their own is offered Save and Delete on their own record only', async () => {
  beginSession(1)
  try {
    const bo = { id: 2, name: 'Bo', agent: false }
    const mine = record(4, 2, { description: 'Lunch', amount: 12.5 })
    const theirs = record(5, 1, { description: 'Taxi', amount: 8 }, { created_by: bo })
    fakeFetch({
      [`GET ${base}/records/query`]: { body: page([mine, theirs]) },
      [`GET ${base}/records/4/history`]: { body: { record: mine, history: [], truncated: false } },
      [`GET ${base}/records/5/history`]: { body: { record: theirs, history: [], truncated: false } },
    })
    renderRecords({ access: { ...manager, roles: ['user', 'reader'], read_records: 'all', modify_records: 'own' } })
    openExplorer()
    fireEvent.click(await screen.findByRole('button', { name: 'Open record 5' }))
    await within(await screen.findByRole('region', { name: 'Record 5' })).findByRole('form')
    expect(within(drawer(5)).queryByRole('button', { name: 'Delete' })).toBeNull()
    expect(within(drawer(5)).queryByRole('button', { name: 'Save changes' })).toBeNull()
    cleanup()

    fakeFetch({
      [`GET ${base}/records/query`]: { body: page([mine, theirs]) },
      [`GET ${base}/records/4/history`]: { body: { record: mine, history: [], truncated: false } },
    })
    renderRecords({ access: { ...manager, roles: ['user', 'reader'], read_records: 'all', modify_records: 'own' } })
    openExplorer()
    fireEvent.click(await screen.findByRole('button', { name: 'Open record 4' }))
    await within(await screen.findByRole('region', { name: 'Record 4' })).findByRole('form')
    expect(within(drawer()).getByRole('button', { name: 'Delete' })).toBeTruthy()
    expect(within(drawer()).getByRole('button', { name: 'Save changes' })).toBeTruthy()
  } finally {
    resetSession()
  }
})
