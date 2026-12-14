// @vitest-environment jsdom

import { cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { afterEach, expect, test, vi } from 'vitest'
import expenses from '../../../internal/apps/templates/expense-tracker.json'
import type { AppDefinition } from '../api'
import { fakeFetch } from '../test/fakes'
import { AppExplorer } from './AppExplorer'

afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
})

const base = '/api/workspaces/1/spaces/2/apps/9'
const labelled = expenses.definition as unknown as AppDefinition
const unlabelled: AppDefinition = { ...labelled, components: undefined, screens: undefined }
const ana = { id: 1, name: 'Ana', agent: false }
const rec = {
  id: 4,
  revision: 1,
  data: { description: 'Lunch', amount: 12.5, spent_on: '2026-11-02', category: 'food' },
  created_at: '2026-11-01T10:00:00.000Z',
  created_by: ana,
  updated_at: '2026-11-02T10:00:00.000Z',
  updated_by: ana,
  deleted_at: null,
  deleted_by: null,
}
const params = (path: string) => new URL(path, 'http://localhost').searchParams
const phone = () =>
  vi.stubGlobal('matchMedia', (media: string) => ({
    matches: true,
    media,
    addEventListener: () => {},
    removeEventListener: () => {},
  }))

function explore(definition: AppDefinition) {
  const calls = fakeFetch({
    [`GET ${base}/records/query`]: { body: { records: [rec], next_cursor: null, total: 1, aggregates: [] } },
  })
  render(<AppExplorer base={base} appId={9} definition={definition} release={3} canChange onChanged={() => {}} />)
  return calls
}

const options = (select: HTMLElement) =>
  within(select)
    .getAllByRole('option')
    .map((o) => o.textContent)

test('the table headers, the filter fields and the totals name a field by the label its screen gives it', async () => {
  explore(labelled)
  await screen.findByText('Lunch')
  const headers = screen.getAllByRole('columnheader').map((h) => h.textContent ?? '')
  expect(headers.join('|')).toContain('What was it for?')
  expect(headers.join('|')).toContain('Date')
  expect(headers.join('|')).not.toContain('spent_on')
  expect(headers.join('|')).not.toContain('description')
  const form = screen.getByRole('form', { name: 'Filter the records' })
  expect(options(within(form).getByLabelText('Field'))).toContain('What was it for?')
  expect(options(within(form).getByLabelText('Field'))).not.toContain('description')
  expect(options(within(screen.getByRole('region', { name: 'Totals' })).getByRole('combobox'))).toContain('Amount')
})

test('a field no screen labels keeps its key in the headers, the filter fields and the sort list', async () => {
  phone()
  explore(unlabelled)
  await screen.findByText('Lunch')
  expect(options(screen.getByLabelText('Sort by'))).toContain('spent_on')
  const form = screen.getByRole('form', { name: 'Filter the records' })
  expect(options(within(form).getByLabelText('Field'))).toContain('description')
  cleanup()
  vi.unstubAllGlobals()
  explore(unlabelled)
  await screen.findByText('Lunch')
  expect(
    screen
      .getAllByRole('columnheader')
      .map((h) => h.textContent ?? '')
      .join('|'),
  ).toContain('spent_on')
})

test('on a phone the sort list and the card show labels, and the sort still asks for the key', async () => {
  phone()
  const calls = explore(labelled)
  await screen.findByText('Lunch')
  const sort = screen.getByLabelText('Sort by')
  expect(options(sort)).toContain('Date')
  expect(options(sort)).not.toContain('spent_on')
  expect(screen.getByText(/Date: /).closest('.ui-explorer-card-fields')?.textContent).toContain('Amount: ')
  fireEvent.change(sort, { target: { value: 'spent_on' } })
  await waitFor(() => expect(params(calls.at(-1)?.path ?? '').get('sort')).toBe('spent_on'))
})

test('in a short landscape window the records are cards, not a table with squeezed columns', async () => {
  vi.stubGlobal('matchMedia', (media: string) => ({
    matches: media === '(orientation: landscape) and (max-height: 30rem)',
    media,
    addEventListener: () => {},
    removeEventListener: () => {},
  }))
  explore(labelled)
  await screen.findByText('Lunch')
  expect(screen.queryByRole('table')).toBeNull()
  expect(screen.getByText(/Date: /).closest('.ui-explorer-card-fields')?.textContent).toContain('Amount: ')
})

test('a filter shows its field by label and still sends the key', async () => {
  const calls = explore(labelled)
  await screen.findByText('Lunch')
  const form = screen.getByRole('form', { name: 'Filter the records' })
  fireEvent.change(within(form).getByLabelText('Field'), { target: { value: 'amount' } })
  fireEvent.change(within(form).getByLabelText('Condition'), { target: { value: 'gt' } })
  fireEvent.change(within(form).getByLabelText('Value'), { target: { value: '10' } })
  fireEvent.click(within(form).getByRole('button', { name: 'Add filter' }))
  await waitFor(() => expect(params(calls.at(-1)?.path ?? '').getAll('filter')).toEqual(['amount:gt:10']))
  expect(screen.getByRole('list', { name: 'Filters in use' }).textContent).toContain('Amount is more than 10')
})

const withTables = (...tables: Record<string, unknown>[]): AppDefinition => ({
  ...unlabelled,
  components: tables.map((t, i) => ({ id: `t${i}`, component: 'Table', ...t })),
})

test('a field an app table labels in its columns is shown by that label', async () => {
  const columns = [
    { field: 'spent_on', label: 'Day' },
    { field: 'description', label: 'Note' },
  ]
  explore(withTables({ items: { path: '/items' }, columns }))
  await screen.findByText('Lunch')
  const headers = screen
    .getAllByRole('columnheader')
    .map((h) => h.textContent ?? '')
    .join('|')
  expect(headers).toContain('Day')
  expect(headers).toContain('Note')
  expect(headers).not.toContain('spent_on')
  const form = screen.getByRole('form', { name: 'Filter the records' })
  expect(options(within(form).getByLabelText('Field'))).toContain('Day')
})

test('a table over a data source gives no record field its label', async () => {
  explore(withTables({ items: { path: '/_sources/storage/list' }, columns: [{ field: 'spent_on', label: 'Day' }] }))
  await screen.findByText('Lunch')
  const headers = screen
    .getAllByRole('columnheader')
    .map((h) => h.textContent ?? '')
    .join('|')
  expect(headers).toContain('spent_on')
  expect(headers).not.toContain('Day')
})

test('an input that labels a field wins over a table column that labels it', async () => {
  const input = { id: 'in', component: 'TextField', label: 'Date', value: { path: '/draft/spent_on' } }
  const send = {
    id: 'go',
    component: 'Button',
    action: { event: { name: 'add', context: { spent_on: { path: '/draft/spent_on' } } } },
  }
  const table = {
    id: 't',
    component: 'Table',
    items: { path: '/items' },
    columns: [{ field: 'spent_on', label: 'Day' }],
  }
  explore({ ...unlabelled, components: [table, input, send] })
  await screen.findByText('Lunch')
  const headers = screen
    .getAllByRole('columnheader')
    .map((h) => h.textContent ?? '')
    .join('|')
  expect(headers).toContain('Date')
  expect(headers).not.toContain('Day')
})

test('an input that edits a record keeps its label over a table column that labels the same field', async () => {
  const input = { id: 'in', component: 'TextField', label: 'Reply', value: { path: '/record/spent_on' } }
  const table = {
    id: 't',
    component: 'Table',
    items: { path: '/items' },
    columns: [{ field: 'spent_on', label: 'Day' }],
  }
  explore({ ...unlabelled, components: [table, input] })
  await screen.findByText('Lunch')
  const headers = screen
    .getAllByRole('columnheader')
    .map((h) => h.textContent ?? '')
    .join('|')
  expect(headers).toContain('Reply')
  expect(headers).not.toContain('Day')
})
