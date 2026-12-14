// @vitest-environment jsdom

import { cleanup, render, screen, within } from '@testing-library/react'
import { afterEach, expect, test, vi } from 'vitest'
import dailyReport from '../../../internal/apps/templates/daily-report.json'
import equipment from '../../../internal/apps/templates/equipment-checkout.json'
import expense from '../../../internal/apps/templates/expense-tracker.json'
import inspection from '../../../internal/apps/templates/inspection.json'
import sales from '../../../internal/apps/templates/sales-pipeline.json'
import { AppView } from './AppView'
import { DEFINITION_VERSION } from './catalog'

afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
})

const base = '/api/workspaces/1/spaces/2/apps/9'
const receipt = 'a'.repeat(32)
const signature = 'b'.repeat(32)

type Template = { definition: { screens: { name: string; components: unknown[] }[] } }

function messages(template: Template, screenName: string, record: Record<string, unknown>) {
  const found = template.definition.screens.find((s) => s.name === screenName)
  if (!found) throw new Error(`no screen ${screenName}`)
  const first = (found.components[0] as { id: string }).id
  return [
    { version: 'v0.9', createSurface: { surfaceId: 'app-9', catalogId: 'https://taskto.ai/catalogs/apps/v1.json' } },
    {
      version: 'v0.9',
      updateComponents: {
        surfaceId: 'app-9',
        components: [{ id: 'root', component: 'Column', children: [first] }, ...found.components],
      },
    },
    {
      version: 'v0.9',
      updateDataModel: {
        surfaceId: 'app-9',
        path: '/',
        value: { items: [], draft: {}, screen: screenName, record } as Record<string, unknown>,
      },
    },
  ]
}

function detail(template: Template, record: Record<string, unknown>) {
  render(
    <AppView
      surfaceId="app-9"
      label="App"
      release={{
        definition_version: DEFINITION_VERSION,
        requires: ['component.Screens', 'component.Show', 'component.Photos', 'component.Stat'],
      }}
      transport={{
        load: async () => messages(template, 'detail', record),
        act: async () => [],
        files: { base, uploads: true },
      }}
    />,
  )
}

const stat = (label: string) => screen.getByText(label).closest('dl')?.querySelector('dd')?.textContent

test('the expense detail shows the category by its label and the receipt as a thumbnail', async () => {
  detail(expense, {
    id: 4,
    _revision: 1,
    description: 'Lunch',
    amount: 12.5,
    spent_on: '2026-11-02',
    category: 'food',
    _labels: { category: 'Food' },
    receipt: [receipt],
  })
  await screen.findByText('Lunch')
  expect(stat('Category')).toBe('Food')
  const photos = screen.getByRole('figure', { name: 'Receipt' })
  const img = within(photos).getByRole('img')
  expect(img.getAttribute('src')).toBe(`${base}/attachments/${receipt}/thumbnail`)
})

test('the expense detail and list show an amount with two decimals, as the month’s total does', async () => {
  detail(expense, {
    id: 4,
    _revision: 1,
    description: 'Lunch',
    amount: 42.5,
    spent_on: '2026-11-02',
    category: 'food',
    _labels: { category: 'Food' },
    receipt: [],
  })
  await screen.findByText('Lunch')
  expect(stat('Amount')).toBe('42.50')
  cleanup()
  const input = messages(expense, 'list', {})
  const model = input[2].updateDataModel
  if (!model) throw new Error('no data model')
  const data = input.map((message, index) =>
    index === 2
      ? {
          ...message,
          updateDataModel: {
            ...model,
            value: { ...model.value, items: [{ id: 4, description: 'Lunch', amount: 42.5, spent_on: '2026-11-02' }] },
          },
        }
      : message,
  )
  render(<AppView surfaceId="app-9" label="Expenses" transport={{ load: async () => data, act: async () => [] }} />)
  await screen.findByText('Lunch')
  expect(screen.getByText('42.50')).toBeTruthy()
  expect(screen.queryByText('42.5')).toBeNull()
})

test('the inspection detail shows the result by its label and the signature as a thumbnail', async () => {
  detail(inspection, {
    id: 4,
    _revision: 1,
    site: 'Dock 2',
    result: 'fail',
    _labels: { result: 'Fail' },
    signed: signature,
  })
  await screen.findByText('Dock 2')
  expect(stat('Result')).toBe('Fail')
  const img = within(screen.getByRole('figure', { name: 'Signature' })).getByRole('img')
  expect(img.getAttribute('src')).toBe(`${base}/attachments/${signature}/thumbnail`)
})

test('the equipment detail shows the status by its label', async () => {
  detail(equipment, {
    id: 4,
    _revision: 1,
    equipment: 'TAG-1',
    borrower: 'Ana',
    checked_out_on: '2026-11-02',
    status: 'out',
    _labels: { status: 'Checked out' },
  })
  await screen.findByText('TAG-1')
  expect(stat('Status')).toBe('Checked out')
})

test('a stat that is not a summed amount is shown as it is', async () => {
  detail(equipment, {
    id: 4,
    _revision: 1,
    equipment: 'TAG-1',
    borrower: '20240001',
    checked_out_on: '2026-11-02',
    status: 'out',
    _labels: { status: 'Checked out' },
  })
  await screen.findByText('TAG-1')
  expect(stat('Taken by')).toBe('20240001')
})

test.each([
  ['expense', expense, 'New expense'],
  ['equipment', equipment, 'Check out an item'],
  ['inspection', inspection, 'New inspection'],
] as const)('the %s list starts with its content and draws its start button’s icon', async (_, template, start) => {
  const { container } = render(
    <AppView
      surfaceId="app-9"
      label="App"
      transport={{ load: async () => messages(template, 'list', {}), act: async () => [] }}
    />,
  )
  const button = await screen.findByRole('button', { name: start })
  expect(button.querySelector('svg.ui-app-icon path')?.getAttribute('d')).toMatch(/^M/)
  const icons = container.querySelectorAll('svg.ui-app-icon')
  expect(icons).toHaveLength(1)
  for (const svg of icons) expect(svg.getAttribute('aria-hidden')).toBe('true')
  expect(screen.queryByRole('heading', { level: 2 })).toBeNull()
})

test('Daily report shows only the rows supplied for today', async () => {
  const input = messages(dailyReport, 'today', {})
  const model = input[2].updateDataModel
  if (!model) throw new Error('no data model')
  const today = { id: 1, author: 'Today’s author', day: '2026-11-30', done: 'Current work' }
  const earlier = { id: 2, author: 'Yesterday’s author', day: '2026-11-29', done: 'Past work' }
  const data = input.map((message, index) =>
    index === 2
      ? {
          ...message,
          updateDataModel: {
            ...model,
            value: {
              ...model.value,
              items: [today, earlier],
              _items_today: [today],
              reports_today: '1',
            },
          },
        }
      : message,
  )
  render(<AppView surfaceId="app-9" label="Daily report" transport={{ load: async () => data, act: async () => [] }} />)
  expect(await screen.findByText('Today’s author')).toBeTruthy()
  expect(screen.queryByText('Yesterday’s author')).toBeNull()
})

test('the sales pipeline renders its stages and chart', async () => {
  const data = messages(sales, 'pipeline', {})
  const model = data[2].updateDataModel
  if (!model) throw new Error('no data model')
  model.value = {
    items: [{ id: 1, _revision: 1, title: 'Example deal', client: 'Acme', stage: 'lead', value: 100 }],
    draft: {},
    screen: 'pipeline',
    record: {},
    _fields: {
      stage: {
        required: true,
        editable: false,
        options: [
          { value: 'lead', label: 'Lead' },
          { value: 'proposal', label: 'Proposal sent' },
          { value: 'negotiation', label: 'Negotiation' },
          { value: 'won', label: 'Won' },
          { value: 'lost', label: 'Lost' },
        ],
      },
    },
    open_value: '55300.00',
    won_this_month: '7500.00',
    value_by_stage: { x: [{ key: 'lead', label: 'Lead' }], series: [{ key: 'value', label: 'Value', values: [100] }] },
  }
  render(<AppView surfaceId="app-9" label="Sales" transport={{ load: async () => data, act: async () => [] }} />)
  expect(await screen.findByRole('heading', { name: 'Example deal' })).toBeTruthy()
  const lists = screen.getAllByRole('list').map((list) => list.getAttribute('aria-label'))
  expect(lists).toEqual(['Lead 1', 'Proposal sent 0', 'Negotiation 0', 'Won 0', 'Lost 0'])
  expect(screen.getByText('Value by stage (all currencies)')).toBeTruthy()
  expect(stat('Open value (all currencies)')).toBe('55,300.00')
  expect(stat('Won this month (all currencies)')).toBe('7,500.00')
  expect(screen.queryByRole('heading', { name: 'Sales pipeline' })).toBeNull()
  const row = screen.getByRole('button', { name: 'New deal' }).closest('a2ui-basic-row')
  expect(row).toBeTruthy()
  expect(row?.contains(screen.getByRole('button', { name: 'Table' }))).toBe(true)
  expect(row?.contains(screen.getByRole('button', { name: 'Calendar' }))).toBe(true)
})
