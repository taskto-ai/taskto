// @vitest-environment jsdom

import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { afterEach, expect, test } from 'vitest'
import { setPreferences } from '../i18n'
import { AppView } from './AppView'
import { APPS_CATALOG_ID } from './catalog'
import type { ActionPayload } from './transport'

afterEach(async () => {
  cleanup()
  await setPreferences({ user: null })
})

const SURFACE = 'app-1'
const multiply = { op: 'multiply', fields: ['quantity', 'price'], decimals: 2 }
const message = (path: string, value: unknown) => ({
  version: 'v0.9',
  updateDataModel: { surfaceId: SURFACE, path, value },
})
const field = (source: string, name: string, label: string) => ({
  id: name,
  component: 'TextField',
  variant: 'number',
  label,
  value: { path: `/${source}/${name}` },
})

function surface(source: string, values: Record<string, unknown>): unknown[] {
  const bound = Object.fromEntries(['quantity', 'price', 'total'].map((name) => [name, { path: `/${source}/${name}` }]))
  return [
    { version: 'v0.9', createSurface: { surfaceId: SURFACE, catalogId: APPS_CATALOG_ID } },
    {
      version: 'v0.9',
      updateComponents: {
        surfaceId: SURFACE,
        components: [
          { id: 'root', component: 'Column', children: ['quantity', 'price', 'total', 'save'] },
          field(source, 'quantity', 'Quantity'),
          field(source, 'price', 'Price'),
          field(source, 'total', 'Total'),
          { id: 'save', component: 'Button', child: 'save-label', action: { event: { name: 'save', context: bound } } },
          { id: 'save-label', component: 'Text', text: 'Save' },
        ],
      },
    },
    message('/', {
      draft: {},
      [source]: values,
      items: [],
      _fields: { total: { calculation: multiply, editable: false, required: false } },
    }),
  ]
}

const input = (label: string) => {
  const found = screen.getByText(label).closest('div, a2ui-basic-textfield')?.querySelector('input')
  return found ?? (screen.getByLabelText(label) as HTMLInputElement)
}
const total = () => screen.getByLabelText<HTMLInputElement>('Total')
const type = (label: string, value: string) => fireEvent.input(input(label), { target: { value } })

function show(source: string, values: Record<string, unknown>, sent: ActionPayload[] = []) {
  render(
    <AppView
      surfaceId={SURFACE}
      label="Orders"
      transport={{
        load: async () => surface(source, values),
        act: async (action) => {
          sent.push(action)
          return [message('/draft', {})]
        },
      }}
    />,
  )
}

test('a calculated field can’t be typed in and follows what it reads', async () => {
  const sent: ActionPayload[] = []
  show('draft', {}, sent)
  await waitFor(() => expect(total().readOnly).toBe(true))
  expect(total().value).toBe('')
  expect(screen.getByText('Calculated. It can’t be typed.').id).toBe(total().getAttribute('aria-describedby'))

  type('Quantity', '3')
  expect(total().value).toBe('')
  type('Price', '1.335')
  await waitFor(() => expect(total().value).toBe('4.01'))
  type('Quantity', '0')
  await waitFor(() => expect(total().value).toBe('0.00'))
  type('Price', '')
  await waitFor(() => expect(total().value).toBe(''))

  type('Price', '5')
  type('Quantity', '2')
  await waitFor(() => expect(total().value).toBe('10.00'))
  fireEvent.click(screen.getByRole('button', { name: 'Save' }))
  await waitFor(() => expect(total().value).toBe(''))
  expect(sent[0].context).toMatchObject({ total: 10 })
})

test('an open record shows the new result as it is edited, in the person’s number format', async () => {
  await setPreferences({ user: 'pt-BR' })
  show('record', { id: 4, quantity: 2, price: 1000, total: 2000 })
  await waitFor(() => expect(total().value).toBe('2.000,00'))
  type('Price', '1.5')
  await waitFor(() => expect(total().value).toBe('3,00'))
  expect(screen.getByText('Calculado. Não dá para digitar.')).toBeTruthy()
})

test('a result too large for a record is left empty, for the server to refuse', async () => {
  show('draft', { quantity: 1e300, price: 1e300 })
  await waitFor(() => expect(total().readOnly).toBe(true))
  expect(total().value).toBe('')
})
