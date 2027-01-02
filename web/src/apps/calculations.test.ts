import { expect, test } from 'vitest'
import shared from '../../../internal/apps/testdata/calculations.json'
import { calculate, calculatedFields, withCalculated } from './calculations'

type Case = { name: string; row: Record<string, unknown>; want?: Record<string, number>; want_error?: string }

const fields = calculatedFields(shared.fields)

for (const c of shared.cases as Case[]) {
  test(`calculation: ${c.name}`, () => {
    const { values, refusals } = calculate(fields, c.row)
    if (c.want_error) expect(refusals[0]?.field).toBe(c.want_error)
    else {
      expect(refusals).toEqual([])
      expect(Object.fromEntries(values)).toEqual(c.want)
    }
  })
}

test('the order of the fields changes nothing, as the data model sorts them by name', () => {
  const row = { quantity: 3, price: 4.5, discount: 1.25 }
  expect(Object.fromEntries(calculate([...fields].reverse(), row).values)).toEqual(
    Object.fromEntries(calculate(fields, row).values),
  )
})

test('a form’s text counts as the number the server reads, and anything else as nothing', () => {
  const total = (quantity: unknown) => calculate(fields, { quantity, price: '2' }).values.get('subtotal')
  expect(total(' 1.5 ')).toBe(3)
  for (const nothing of ['', ' ', 'two', '1,5', null, undefined, true, ['2'], Number.NaN]) {
    expect(total(nothing)).toBeUndefined()
  }
})

test('fields that read each other have no value and never loop', () => {
  const calculation = (reads: string[]) => ({ op: 'add', fields: reads, decimals: 0 })
  const loop = [
    { name: 'a', calculation: calculation(['b', 'n']) },
    { name: 'b', calculation: calculation(['a', 'n']) },
  ]
  expect(calculate(loop, { n: 1 }).values.size).toBe(0)
})

test('a row keeps everything else and loses a calculated value that was sent', () => {
  expect(withCalculated(shared.fields, { id: 7, quantity: 2, subtotal: 99 })).toEqual({ id: 7, quantity: 2, square: 4 })
})
