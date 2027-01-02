// @vitest-environment jsdom

import { cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'
import expenses from '../../../internal/apps/templates/expense-tracker.json'
import type { AppDefinition } from '../api'
import { beginSession, resetSession } from '../session'
import { fakeFetch } from '../test/fakes'
import { AppExplorer } from './AppExplorer'

beforeEach(() => {
  beginSession(1)
})

afterEach(() => {
  cleanup()
  resetSession()
  vi.unstubAllGlobals()
})

const base = '/api/workspaces/1/spaces/2/apps/9'
const labelled = expenses.definition as unknown as AppDefinition
const withUpdate: AppDefinition = {
  ...labelled,
  actions: { ...labelled.actions, edit_expense: { kind: 'update' } },
}
const ana = { id: 1, name: 'Ana', agent: false }
const bo = { id: 2, name: 'Bo', agent: false }
const data = { description: 'Lunch', amount: 12.5, spent_on: '2026-11-02', category: 'food' }
const record = (id: number, revision: number, over: Record<string, unknown> = {}) => ({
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
const drawer = () => screen.getByRole('region', { name: 'Record 4' })

function open(
  definition: AppDefinition,
  over: {
    canChange?: boolean
    modifyOwn?: boolean
    rec?: ReturnType<typeof record>
    historyRec?: ReturnType<typeof record>
    history?: unknown[]
    truncated?: boolean
  } = {},
) {
  const rec = over.rec ?? record(4, 2)
  const calls = fakeFetch({
    [`GET ${base}/records/query`]: { body: { records: [rec], next_cursor: null, total: 1, aggregates: [] } },
    [`GET ${base}/records/4/history`]: {
      body: { record: over.historyRec ?? rec, history: over.history ?? [], truncated: over.truncated ?? false },
    },
    [`POST ${base}/actions`]: { body: [] },
  })
  render(
    <AppExplorer
      base={base}
      appId={9}
      definition={definition}
      release={3}
      canChange={over.canChange ?? true}
      modifyOwn={over.modifyOwn}
      onChanged={() => {}}
    />,
  )
  return calls
}

const openDrawer = async () => {
  fireEvent.click(await screen.findByRole('button', { name: 'Open record 4' }))
  await within(await screen.findByRole('region', { name: 'Record 4' })).findByRole('form')
}

test('the drawer names a read-only field by the label its screen gives it, never its key', async () => {
  open(labelled)
  await openDrawer()
  const text = drawer().textContent ?? ''
  expect(text).toContain('What was it for?')
  expect(text).toContain('Date')
  expect(text).not.toContain('description')
  expect(text).not.toContain('spent_on')
})

test('the drawer names an editable field by its label', async () => {
  open(withUpdate)
  await openDrawer()
  expect(within(drawer()).getByLabelText(/^What was it for\?/)).toBeTruthy()
  expect(within(drawer()).getByLabelText(/^Date/)).toBeTruthy()
  expect(within(drawer()).queryByLabelText(/^spent_on/)).toBeNull()
})

test('the history names each field by its label', async () => {
  open(labelled, {
    history: [
      {
        revision: 2,
        operation: 'update',
        at: '2026-11-02T10:00:00.000Z',
        by: ana,
        data: { description: 'Lunch', amount: 12.5, spent_on: '2026-11-02' },
      },
    ],
  })
  await openDrawer()
  const line = within(within(drawer()).getByRole('list', { name: 'Changes to record 4' })).getByRole('listitem')
  expect(line.textContent).toContain('What was it for?: Lunch')
  expect(line.textContent).toContain('Amount: 12.5')
  expect(line.textContent).not.toContain('description')
  expect(line.textContent).not.toContain('spent_on')
})

test.each([true, false])('history truncation notice reflects the response (%s)', async (truncated) => {
  open(labelled, {
    truncated,
    history: [{ revision: 2, operation: 'update', at: '2026-11-02T10:00:00.000Z', by: ana, data }],
  })
  await openDrawer()
  await within(drawer()).findByRole('list', { name: 'Changes to record 4' })
  const notice = within(drawer()).queryByText('Only the 1 latest versions are shown.')
  expect(notice !== null).toBe(truncated)
})

test('the conflict list names a field by its label', async () => {
  const rec = record(4, 2)
  const calls = fakeFetch({
    [`GET ${base}/records/query`]: { body: { records: [rec], next_cursor: null, total: 1, aggregates: [] } },
    [`GET ${base}/records/4/history`]: { body: { record: rec, history: [], truncated: false } },
    [`POST ${base}/actions`]: {
      status: 409,
      body: {
        error: 'the record changed since you read it',
        code: 'app_record_conflict',
        params: { id: 4 },
        current: { id: 4, _revision: 3, ...data, description: 'Business lunch' },
      },
    },
  })
  render(<AppExplorer base={base} appId={9} definition={withUpdate} release={3} canChange onChanged={() => {}} />)
  await openDrawer()
  fireEvent.change(within(drawer()).getByLabelText(/^What was it for\?/), { target: { value: 'Team lunch' } })
  fireEvent.click(within(drawer()).getByRole('button', { name: 'Save changes' }))
  const conflict = await within(drawer()).findByRole('region', {
    name: 'Someone else changed this record since you opened it',
  })
  const clash = conflict.querySelector('.ui-conflict-field dt')
  expect(clash?.textContent).toBe('What was it for?')
  expect(calls.filter((c) => c.method === 'POST')).toHaveLength(1)
})

test('an app with a delete action and no update action offers Delete, and asks before it sends', async () => {
  const calls = open(labelled)
  await openDrawer()
  expect(within(drawer()).queryByRole('button', { name: 'Save changes' })).toBeNull()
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
  await waitFor(() => expect(calls.some((c) => c.method === 'POST')).toBe(true))
  const sent = calls.find((c) => c.method === 'POST')?.body as {
    name: string
    context: unknown
    expectedRevision: number
  }
  expect(sent.name).toBe('delete_expense')
  expect(sent.context).toEqual({ id: 4 })
  expect(sent.expectedRevision).toBe(2)
})

test('a person who may not change records is offered no Delete, with or without an update action', async () => {
  open(labelled, { canChange: false })
  await openDrawer()
  expect(within(drawer()).queryByRole('button', { name: 'Delete' })).toBeNull()
  cleanup()
  open(withUpdate, { canChange: false })
  await openDrawer()
  expect(within(drawer()).queryByRole('button', { name: 'Delete' })).toBeNull()
})

test('an app with no delete action offers no Delete', async () => {
  const { delete_expense: _gone, ...actions } = labelled.actions as Record<string, unknown>
  open({ ...labelled, actions } as unknown as AppDefinition)
  await openDrawer()
  expect(within(drawer()).queryByRole('button', { name: 'Delete' })).toBeNull()
})

test('a person who may change only their own records is offered Delete and Save on theirs and neither on another’s', async () => {
  open(withUpdate, { modifyOwn: true, rec: record(4, 2, { created_by: bo }) })
  await openDrawer()
  expect(within(drawer()).queryByRole('button', { name: 'Delete' })).toBeNull()
  expect(within(drawer()).queryByRole('button', { name: 'Save changes' })).toBeNull()
  cleanup()

  open(withUpdate, { modifyOwn: true })
  await openDrawer()
  expect(within(drawer()).getByRole('button', { name: 'Delete' })).toBeTruthy()
  expect(within(drawer()).getByRole('button', { name: 'Save changes' })).toBeTruthy()
})

test('a record whose author is gone cannot be deleted by a person who may change only their own', async () => {
  open(labelled, { modifyOwn: true, rec: record(4, 2, { created_by: null }) })
  await openDrawer()
  expect(within(drawer()).queryByRole('button', { name: 'Delete' })).toBeNull()
})

test('a deleted record is offered no Delete, with or without an update action', async () => {
  const gone = record(4, 3, { deleted_at: '2026-11-03T10:00:00.000Z', deleted_by: ana })
  for (const definition of [labelled, withUpdate]) {
    open(definition, { rec: gone })
    fireEvent.click(await screen.findByRole('tab', { name: 'Deleted' }))
    await openDrawer()
    expect(within(drawer()).queryByRole('button', { name: 'Delete' })).toBeNull()
    cleanup()
  }
})

test('a record that turns out deleted while its live row is open is offered no Delete', async () => {
  const gone = record(4, 3, { deleted_at: '2026-11-03T10:00:00.000Z', deleted_by: ana })
  open(withUpdate, { rec: record(4, 2), historyRec: gone })
  await openDrawer()
  expect(within(drawer()).queryByRole('button', { name: 'Delete' })).toBeNull()
  expect(within(drawer()).queryByRole('button', { name: 'Save changes' })).toBeNull()
})

test('a row listed as deleted is offered no Delete even when its history reads live', async () => {
  const gone = record(4, 3, { deleted_at: '2026-11-03T10:00:00.000Z', deleted_by: ana })
  open(withUpdate, { rec: gone, historyRec: record(4, 3) })
  fireEvent.click(await screen.findByRole('tab', { name: 'Deleted' }))
  await openDrawer()
  expect(within(drawer()).queryByRole('button', { name: 'Delete' })).toBeNull()
  expect(within(drawer()).queryByRole('button', { name: 'Save changes' })).toBeNull()
})

test('a field no screen labels is named by its key in the drawer, the conflict list and the history', async () => {
  const bare: AppDefinition = {
    collection: {
      fields: [
        { name: 'note', type: 'string' },
        { name: 'qty', type: 'number' },
      ],
    },
    actions: { edit: { kind: 'update' } },
  } as unknown as AppDefinition
  const rec = record(4, 2, {}) as ReturnType<typeof record>
  rec.data = { note: 'a', qty: 1 } as unknown as typeof data
  fakeFetch({
    [`GET ${base}/records/query`]: { body: { records: [rec], next_cursor: null, total: 1, aggregates: [] } },
    [`GET ${base}/records/4/history`]: {
      body: {
        record: rec,
        history: [{ revision: 2, operation: 'update', at: '2026-11-02T10:00:00.000Z', by: ana, data: { note: 'a' } }],
        truncated: false,
      },
    },
    [`POST ${base}/actions`]: {
      status: 409,
      body: {
        error: 'the record changed since you read it',
        code: 'app_record_conflict',
        params: { id: 4 },
        current: { id: 4, _revision: 3, note: 'b', qty: 1 },
      },
    },
  })
  render(<AppExplorer base={base} appId={9} definition={bare} release={3} canChange onChanged={() => {}} />)
  await openDrawer()
  expect(within(drawer()).getByLabelText(/^note/)).toBeTruthy()
  expect(within(drawer()).getByLabelText(/^qty/)).toBeTruthy()
  const line = within(within(drawer()).getByRole('list', { name: 'Changes to record 4' })).getByRole('listitem')
  expect(line.textContent).toContain('note: a')
  fireEvent.change(within(drawer()).getByLabelText(/^note/), { target: { value: 'c' } })
  fireEvent.click(within(drawer()).getByRole('button', { name: 'Save changes' }))
  const conflict = await within(drawer()).findByRole('region', {
    name: 'Someone else changed this record since you opened it',
  })
  expect(conflict.querySelector('.ui-conflict-field dt')?.textContent).toBe('note')
})

test('a delete that meets a newer revision in a delete-only app reloads the record and offers Delete again', async () => {
  const rec = record(4, 2)
  let revision = 2
  let posts = 0
  const calls = fakeFetch({
    [`GET ${base}/records/query`]: { body: { records: [rec], next_cursor: null, total: 1, aggregates: [] } },
    [`GET ${base}/records/4/history`]: () => ({
      body: { record: record(4, revision), history: [], truncated: false },
    }),
    [`POST ${base}/actions`]: () => {
      posts += 1
      if (posts > 1) return { body: [] }
      revision = 4
      return {
        status: 409,
        body: {
          error: 'the record changed since you read it',
          code: 'app_record_conflict',
          params: { id: 4 },
          current: { id: 4, _revision: 4, ...data },
        },
      }
    },
  })
  render(<AppExplorer base={base} appId={9} definition={labelled} release={3} canChange onChanged={() => {}} />)
  await openDrawer()
  const confirmDelete = async () => {
    fireEvent.click(within(drawer()).getByRole('button', { name: 'Delete' }))
    fireEvent.click(
      within(await screen.findByRole('alertdialog', { name: 'Delete record 4?' })).getByRole('button', {
        name: 'Yes, delete this record',
      }),
    )
  }
  await confirmDelete()
  await waitFor(() => expect(posts).toBe(1))
  await waitFor(() => expect(within(drawer()).getByText(/Revision 4/)).toBeTruthy())
  expect(within(drawer()).queryByRole('button', { name: /^Save my changes/ })).toBeNull()
  expect(
    within(drawer()).queryByRole('region', { name: 'Someone else changed this record since you opened it' }),
  ).toBeNull()
  await confirmDelete()
  await waitFor(() => expect(posts).toBe(2))
  const sent = calls
    .filter((c) => c.method === 'POST')
    .map((c) => (c.body as { expectedRevision: number }).expectedRevision)
  expect(sent).toEqual([2, 4])
})

test('a delete that meets a newer revision while an edit is unsaved keeps the conflict choices and sends nothing over the other person’s change', async () => {
  const rec = record(4, 2)
  const calls = fakeFetch({
    [`GET ${base}/records/query`]: { body: { records: [rec], next_cursor: null, total: 1, aggregates: [] } },
    [`GET ${base}/records/4/history`]: { body: { record: rec, history: [], truncated: false } },
    [`POST ${base}/actions`]: {
      status: 409,
      body: {
        error: 'the record changed since you read it',
        code: 'app_record_conflict',
        params: { id: 4 },
        current: { id: 4, _revision: 3, ...data, description: 'Business lunch' },
      },
    },
  })
  render(<AppExplorer base={base} appId={9} definition={withUpdate} release={3} canChange onChanged={() => {}} />)
  await openDrawer()
  fireEvent.change(within(drawer()).getByLabelText(/^What was it for\?/), { target: { value: 'Team lunch' } })
  fireEvent.click(within(drawer()).getByRole('button', { name: 'Delete' }))
  fireEvent.click(
    within(await screen.findByRole('alertdialog', { name: 'Delete record 4?' })).getByRole('button', {
      name: 'Yes, delete this record',
    }),
  )
  const conflict = await within(drawer()).findByRole('region', {
    name: 'Someone else changed this record since you opened it',
  })
  expect(conflict.querySelector('.ui-conflict-field dt')?.textContent).toBe('What was it for?')
  expect(within(drawer()).queryByRole('button', { name: 'Save changes' })).toBeNull()
  expect(calls.filter((c) => c.method === 'POST')).toHaveLength(1)
})

test('an edit typed while a delete is on its way still meets the conflict choices when the delete is refused', async () => {
  const rec = record(4, 2)
  let refuse: () => void = () => {}
  const held = new Promise<void>((resolve) => {
    refuse = resolve
  })
  const calls = fakeFetch({
    [`GET ${base}/records/query`]: { body: { records: [rec], next_cursor: null, total: 1, aggregates: [] } },
    [`GET ${base}/records/4/history`]: { body: { record: rec, history: [], truncated: false } },
    [`POST ${base}/actions`]: async () => {
      await held
      return {
        status: 409,
        body: {
          error: 'the record changed since you read it',
          code: 'app_record_conflict',
          params: { id: 4 },
          current: { id: 4, _revision: 3, ...data, description: 'Business lunch' },
        },
      }
    },
  })
  render(<AppExplorer base={base} appId={9} definition={withUpdate} release={3} canChange onChanged={() => {}} />)
  await openDrawer()
  fireEvent.click(within(drawer()).getByRole('button', { name: 'Delete' }))
  fireEvent.click(
    within(await screen.findByRole('alertdialog', { name: 'Delete record 4?' })).getByRole('button', {
      name: 'Yes, delete this record',
    }),
  )
  await waitFor(() => expect(calls.filter((c) => c.method === 'POST')).toHaveLength(1))
  fireEvent.change(within(drawer()).getByLabelText(/^What was it for\?/), { target: { value: 'Team lunch' } })
  refuse()
  const conflict = await within(drawer()).findByRole('region', {
    name: 'Someone else changed this record since you opened it',
  })
  expect(conflict.querySelector('.ui-conflict-field dt')?.textContent).toBe('What was it for?')
  expect(within(drawer()).queryByRole('button', { name: 'Save changes' })).toBeNull()
  fireEvent.submit(within(drawer()).getByRole('form'))
  expect(calls.filter((c) => c.method === 'POST')).toHaveLength(1)
})

test('the drawer shows a calculated field for reading only, with the result of what is being typed', async () => {
  const number = (name: string) => ({ name, type: 'number' as const })
  const rec = record(4, 2, { data: { quantity: 2, price: 5, total: 10 } })
  const calls = open(
    {
      collection: {
        fields: [
          number('quantity'),
          number('price'),
          { ...number('total'), calculation: { op: 'multiply', fields: ['quantity', 'price'], decimals: 2 } },
        ],
      },
      actions: { edit: { kind: 'update' } },
    },
    { rec },
  )
  await openDrawer()
  expect(within(drawer()).queryByLabelText(/^total/)).toBeNull()
  expect(within(drawer()).getByText('Calculated. It can’t be typed.')).toBeTruthy()
  expect(within(drawer()).getByText('10')).toBeTruthy()
  fireEvent.change(within(drawer()).getByLabelText(/^price/), { target: { value: '7' } })
  expect(within(drawer()).getByText('14')).toBeTruthy()
  fireEvent.click(within(drawer()).getByRole('button', { name: 'Save changes' }))
  await waitFor(() => expect(calls.some((c) => c.method === 'POST' && c.path.endsWith('/actions'))).toBe(true))
  const sent = calls.find((c) => c.method === 'POST' && c.path.endsWith('/actions'))
  expect(sent?.body).toMatchObject({ context: { id: 4, price: '7' } })
  expect(JSON.stringify(sent?.body)).not.toContain('total')
})
