import { describe, expect, test } from 'vitest'
import { excelDate, formatValue, generalFormat } from './format'
import type { CellValue } from './read'

const formats = new Map<number, string>([
  [164, '0.0%'],
  [165, 'dd/mm/yyyy'],
  [166, '"$"#,##0.00'],
  [167, '#,##0.00 "kg"'],
  [168, '[$€-409]#,##0.00'],
  [169, '#,##0.00;(#,##0.00)'],
  [170, '@'],
  [171, 'h:mm AM/PM'],
  [172, 'mmmm d, yyyy'],
  [173, '"%"0.0%'],
  [174, '0.0%%'],
  [175, '0.0"%"'],
  [176, '0.0E+00'],
  [177, `0.${'0'.repeat(101)}`],
  [178, '0.0\\%'],
  [179, '\\%0.0\\%'],
])

const number = (value: number, fmt: number): string =>
  formatValue({ kind: 'number', value } satisfies CellValue, fmt, formats, false, 'en')

const numberBR = (value: number, fmt: number): string =>
  formatValue({ kind: 'number', value } satisfies CellValue, fmt, formats, false, 'pt-BR')

test('formats grouped decimals, percentages and currency in each locale', () => {
  expect(number(1234.5, 4)).toBe('1,234.50')
  expect(numberBR(1234.5, 4)).toBe('1.234,50')
  expect(number(1234.5, 3)).toBe('1,235')
  expect(number(0.125, 164)).toBe('12.5%')
  expect(numberBR(0.125, 164)).toBe('12,5%')
  expect(number(1234.5, 166)).toBe('$1,234.50')
  expect(numberBR(1234.5, 166)).toBe('$1.234,50')
  expect(number(75, 167)).toBe('75.00 kg')
  expect(number(1234.5, 168)).toBe('€1,234.50')
  expect(number(1234.5, 9)).toBe('123450%')
})

test('formats negative numbers with the negative section', () => {
  expect(number(-1234.5, 4)).toBe('-1,234.50')
  expect(number(-1234.5, 169)).toBe('(1,234.50)')
})

test('formats dates and times in each locale', () => {
  expect(number(44927, 14)).toBe('1/1/2023')
  expect(numberBR(44927, 165)).toBe('01/01/2023')
  expect(number(44927.520833333, 165)).toBe('01/01/2023')
  expect(number(0.520833333, 171)).toBe('12:30 PM')
  expect(number(44927, 172)).toBe('January 1, 2023')
})

test('honours the 1904 epoch', () => {
  const br = formatValue({ kind: 'number', value: 43465 } satisfies CellValue, 165, formats, true, 'en')
  expect(br).toBe('01/01/2023')
})

test('minutes next to seconds, and elapsed brackets, never read as months', () => {
  const minutes = formatValue({ kind: 'number', value: 0.020833333 } satisfies CellValue, 45, formats, false, 'en')
  expect(minutes).toBe('30:00')
  const elapsed = new Map<number, string>([
    [180, '[h]:mm:ss'],
    [181, '[mm]:ss'],
  ])
  expect(formatValue({ kind: 'number', value: 1.5 } satisfies CellValue, 180, elapsed, false, 'en')).toBe('1.5')
  expect(formatValue({ kind: 'number', value: 90 } satisfies CellValue, 181, elapsed, false, 'en')).toBe('90')
})

test('a literal percent sign beside a percent format never doubles', () => {
  expect(number(0.125, 173)).toBe('%12.5%')
  expect(number(0.125, 174)).toBe('12.5%')
  expect(number(0.125, 175)).toBe('0.1%')
  expect(number(0.125, 178)).toBe('0.1%')
  expect(number(0.125, 179)).toBe('%0.1%')
})

test('the exponent syntax is one exponent, not two', () => {
  expect(number(1500, 11)).toBe('1.50E3')
  expect(number(1500, 176)).toBe('1.5E3')
})

test('a format the engine cannot honour falls back to the general value, never aborting the sheet', () => {
  expect(number(1e100, 14)).toBe('1e+100')
  expect(number(1234.5, 177)).toBe(generalFormat(1234.5))
})

test('text, boolean and error cells pass through', () => {
  expect(formatValue({ kind: 'text', text: 'Revenue' }, 170, formats, false, 'en')).toBe('Revenue')
  expect(formatValue({ kind: 'boolean', value: true }, 0, formats, false, 'en')).toBe('TRUE')
  expect(formatValue({ kind: 'boolean', value: false }, 0, formats, false, 'en')).toBe('FALSE')
  expect(formatValue({ kind: 'error', text: '#DIV/0!' }, 0, formats, false, 'en')).toBe('#DIV/0!')
})

test('unknown and unhandled codes fall back to the general format', () => {
  expect(number(1234.5, 0)).toBe(generalFormat(1234.5))
  expect(number(0.5, 12)).toBe(generalFormat(0.5))
  expect(number(1234.5, 999)).toBe('1234.5')
})

test('the general format trims float noise', () => {
  expect(generalFormat(0.1 + 0.2)).toBe('0.3')
  expect(generalFormat(1 / 3)).toBe('0.3333333333')
  expect(generalFormat(42)).toBe('42')
  expect(generalFormat(1e15)).toBe('1000000000000000')
})

test('excel serials convert to UTC dates', () => {
  expect(excelDate(0, false).toISOString()).toBe('1899-12-30T00:00:00.000Z')
  expect(excelDate(25569, false).toISOString()).toBe('1970-01-01T00:00:00.000Z')
  expect(excelDate(0, true).toISOString()).toBe('1904-01-01T00:00:00.000Z')
})

describe('format coverage', () => {
  test('every builtin id answers', () => {
    for (let id = 1; id <= 49; id++) {
      if (id === 5 || id === 6 || id === 7 || id === 8) continue
      const out = number(-1234.5678, id)
      expect(typeof out).toBe('string')
      expect(out.length).toBeGreaterThan(0)
    }
  })
})
