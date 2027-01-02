import { expect, test } from 'vitest'
import { ApiError } from '../api'
import { contextFor, problemsOf } from './choices'
import { applyUpdate, itemsOf, parseInsert, parseUpdate, viewOf } from './local'
import type { Download, OutboxItem } from './store'

const definition = {
  definition_version: 6,
  requires: ['field.calculation'],
  collection: {
    fields: [
      { name: 'item', type: 'string' },
      { name: 'quantity', type: 'number', required: true },
      { name: 'price', type: 'number' },
      {
        name: 'total',
        type: 'number',
        calculation: { op: 'multiply', fields: ['quantity', 'price'], decimals: 2 },
      },
      { name: 'approval', type: 'string', required_when: { field: 'total', op: 'gt', value: 100 } },
    ],
  },
  actions: { add: { kind: 'insert' }, edit: { kind: 'update' } },
  summaries: { sum: { kind: 'sum', field: 'total' } },
} as unknown as Download['definition']

const copy = (items: unknown[]) =>
  ({
    definition,
    operations: {},
    messages: [{ version: 'v0.9', updateDataModel: { surfaceId: 'app-1', path: '/', value: { items, draft: {} } } }],
  }) as unknown as Download

const queued = (name: string, context: Record<string, unknown>, record: object, kind: 'insert' | 'update') =>
  ({
    seq: 1,
    kind,
    state: 'queued',
    operation: `op-${kind}`,
    record,
    action: { name, context },
  }) as unknown as OutboxItem

const codeOf = (go: () => unknown) => {
  try {
    go()
  } catch (e) {
    return e instanceof ApiError ? [e.code, e.params] : e
  }
}

test('a record added offline gets its result here, whatever the screen sent for it', () => {
  expect(parseInsert(definition, { quantity: '3', price: '1.335', total: '999' })).toEqual({
    quantity: 3,
    price: 1.335,
    total: 4.01,
  })
  expect(parseInsert(definition, { quantity: 3, total: 999 })).toEqual({ quantity: 3 })
})

test('an edit made offline shows the new result before the server answers, in the row and in the totals', () => {
  const d = copy([{ id: 1, _revision: 1, quantity: 2, price: 5, total: 10 }])
  const edit = queued('edit', { id: 1, price: 6, total: 10 }, { id: 1, revision: 1 }, 'update')
  expect(itemsOf(d, [edit])[0]).toMatchObject({ price: 6, total: 12, _pending: 'update' })
  const [view] = viewOf(d, [edit]) as { updateDataModel: { value: { sum: string } } }[]
  expect(view.updateDataModel.value.sum).toBe('12.00')
  const emptied = queued('edit', { id: 1, price: '' }, { id: 1, revision: 1 }, 'update')
  expect(itemsOf(d, [emptied])[0]).not.toHaveProperty('total')
})

test('an edit of the calculated field alone changes nothing', () => {
  expect(parseUpdate(definition, { id: 1, total: 5 })).toEqual({})
})

test('a rule reads the result, and a result too large is refused as the server refuses it', () => {
  expect(codeOf(() => applyUpdate(definition, { quantity: 2, price: 5 }, { price: 60 }))).toEqual([
    'app_field_required_when',
    { field: 'approval' },
  ])
  expect(codeOf(() => parseInsert(definition, { quantity: 1e300, price: 1e300 }))).toEqual([
    'app_field_too_large',
    { field: 'total', max: 90071992547409.91 },
  ])
})

test('repairing a change never asks about the calculated field nor sends it', () => {
  expect(problemsOf(definition, 'insert', { quantity: 2, price: 5, total: 'what the old app had' })).toEqual([])
  expect(problemsOf(definition, 'insert', { quantity: 30, price: 5 }).map((p) => p.field)).toEqual(['approval'])
  expect(contextFor('insert', definition, { quantity: '2', price: '5', total: '9' }, {}, {}, 0)).toEqual({
    quantity: '2',
    price: '5',
  })
  expect(
    contextFor('update', definition, { quantity: '2', price: '6', total: '9' }, { quantity: 2, price: 5 }, {}, 1),
  ).toEqual({ id: 1, price: '6' })
})
