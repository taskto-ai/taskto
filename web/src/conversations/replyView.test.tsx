// @vitest-environment jsdom

import { readFileSync } from 'node:fs'
import { act, cleanup, fireEvent, render, screen, within } from '@testing-library/react'
import { afterEach, describe, expect, test, vi } from 'vitest'
import { setPreferences, useFormat, useT } from '../i18n'
import { ReplyMarkdown } from './ReplyMarkdown'
import { ROWS_AT_FIRST, shown } from './ReplyView'
import { readReplyView, VIEW_LIMITS, type ViewCell } from './readReplyView'

type Case = { name: string; body: string; kind: string | null }
const cases: Case[] = JSON.parse(readFileSync('../internal/speech/testdata/views.json', 'utf8'))
type Said = { shown: string; spoken: string }
const values: { value: ViewCell; en: Said; pt: Said }[] = JSON.parse(
  readFileSync('../internal/speech/testdata/viewValues.json', 'utf8'),
)
const F = '```'
const fenced = (view: unknown) => `${F}taskto-view\n${typeof view === 'string' ? view : JSON.stringify(view)}\n${F}`

const sales = {
  type: 'chart',
  title: 'Sales',
  variant: 'bar',
  unit: '€',
  x: ['2026-01', 'true', 'other'],
  series: [
    { name: 'Store', values: [1234.5, null, 3] },
    { name: 'Online', values: [1, 2, 3] },
  ],
}
const spending = (x: string[], variant = 'bar') => ({
  type: 'chart',
  title: 'Spending',
  variant,
  unit: '$',
  x,
  series: [{ name: 'This month', values: x.map((_, i) => 100 + i) }],
})
const SIX = ['Rent', 'Groceries', 'Transport', 'Utilities', 'Dining', 'Other']
const TWELVE_EN = [...SIX, 'Health insurance', 'Clothing', 'Entertainment', 'Education', 'Subscriptions', 'Travel']
const TWELVE_PT = [
  'Aluguel',
  'Supermercado',
  'Transporte',
  'Água e energia',
  'Restaurantes',
  'Outros',
  'Plano de saúde',
  'Vestuário',
  'Entretenimento',
  'Educação',
  'Assinaturas',
  'Viagens',
]
const axisTexts = () => [...document.querySelectorAll('svg .ui-chart-tick')].map((el) => el.textContent)

function Shown({ value }: { value: ViewCell }) {
  return <output>{shown(value, useT(), useFormat())}</output>
}

const stock = (rows: number) => ({
  type: 'table',
  title: 'Stock',
  columns: ['Item', 'Left', 'Since'],
  rows: Array.from({ length: rows }, (_, i) => [`Item ${i + 1}`, i % 2 ? null : 1000 + i, '2026-09-01']),
})

afterEach(async () => {
  cleanup()
  vi.unstubAllGlobals()
  await act(() => setPreferences({ user: null }))
})

describe('the format', () => {
  test.each(cases)('$name', ({ body, kind }) => {
    expect(readReplyView(body)?.type ?? null).toBe(kind)
  })

  test('counts its size in bytes', () => {
    const body = JSON.stringify(sales)
    const room = VIEW_LIMITS.bytes - new TextEncoder().encode(body).length
    expect(readReplyView(body + ' '.repeat(room))).not.toBeNull()
    expect(readReplyView(body + ' '.repeat(room + 1))).toBeNull()
  })
})

describe('in a reply', () => {
  test.each(cases.filter((c) => c.kind === null))('$name shows as its code, whole', ({ body }) => {
    const { container } = render(<ReplyMarkdown text={`Here:\n\n${fenced(body)}\n\nDone.`} />)
    expect(container.querySelector('pre')?.textContent).toBe(body)
    expect(screen.queryByRole('radiogroup')).toBeNull()
    expect(screen.getByText('Done.')).toBeTruthy()
  })

  test('a chart has its name, its legend and every number in a table for screen readers', () => {
    render(<ReplyMarkdown text={fenced(sales)} />)
    const figure = screen.getByRole('figure', { name: 'Chart: Sales' })
    expect(within(figure).getByRole('img', { name: 'Sales' }).querySelectorAll('.ui-chart-mark')).toHaveLength(5)
    const table = within(figure).getByRole('table', { name: 'Data of Sales' })
    expect([...table.querySelectorAll('th, td')].map((c) => c.textContent)).toEqual([
      'Group',
      'Store',
      'Online',
      'Jan 2026',
      '1,234.5 €',
      '1 €',
      'true',
      '-',
      '2 €',
      'other',
      '3 €',
      '3 €',
    ])
  })

  test('numbers and dates are written as the person reads them', async () => {
    await act(() => setPreferences({ user: 'pt-BR' }))
    const stats = {
      type: 'stats',
      title: 'Hoje',
      items: [
        { label: 'Receita', value: 1234.5, unit: '€' },
        { label: 'Desde', value: '2026-09-01' },
      ],
    }
    render(<ReplyMarkdown text={fenced(stats)} />)
    const figure = screen.getByRole('figure', { name: 'Números: Hoje' })
    expect(
      within(figure)
        .getAllByRole('definition')
        .map((d) => d.textContent),
    ).toEqual(['1.234,5 €', '1 de set. de 2026'])
  })

  test.each(values)('$value is shown as speech says it', async ({ value, en, pt }) => {
    render(<Shown value={value} />)
    expect(screen.getByRole('status').textContent).toBe(en.shown)
    await act(() => setPreferences({ user: 'pt-BR' }))
    expect(screen.getByRole('status').textContent).toBe(pt.shown)
  })

  test.each([
    ['six', SIX],
    ['twelve', TWELVE_EN],
    ['twelve in Portuguese', TWELVE_PT],
  ])('every name of %s categories is on the axis, whole', (_, names) => {
    for (const variant of ['bar', 'line']) {
      const view = render(<ReplyMarkdown text={fenced(spending(names, variant))} />)
      expect(axisTexts().slice(-names.length)).toEqual(names)
      view.unmount()
    }
  })

  test('with too many names for the axis a few show, and the data has them all', () => {
    const many = Array.from({ length: 40 }, (_, i) => `Category ${i + 1}`)
    render(<ReplyMarkdown text={fenced(spending(many))} />)
    expect(axisTexts().filter((name) => name?.startsWith('Category')).length).toBeLessThan(4)
    fireEvent.click(screen.getByRole('button', { name: 'Show data' }))
    fireEvent.click(screen.getByRole('button', { name: 'Show all 40 rows' }))
    expect(screen.getAllByRole('rowheader').map((c) => c.textContent)).toEqual(many)
  })

  test('the data opens under the chart as one table, and closes', () => {
    render(<ReplyMarkdown text={fenced(sales)} />)
    const button = screen.getByRole('button', { name: 'Show data' })
    expect(button.getAttribute('aria-expanded')).toBe('false')
    fireEvent.click(button)
    expect(button.getAttribute('aria-expanded')).toBe('true')
    const table = screen.getByRole('table', { name: 'Data of Sales' })
    expect(
      within(table)
        .getAllByRole('columnheader')
        .map((c) => c.textContent),
    ).toEqual(['Group', 'Store (€)', 'Online (€)'])
    expect(within(table).getAllByRole('row')[2].textContent).toBe('true-2')
    fireEvent.click(screen.getByRole('button', { name: 'Hide data' }))
    expect(screen.getAllByRole('table')).toHaveLength(1)
  })

  test('the name of a single series shows', () => {
    render(<ReplyMarkdown text={fenced(spending(SIX))} />)
    expect(screen.getAllByRole('listitem').map((li) => li.textContent)).toEqual(['This month'])
  })

  test('a zero is drawn, a missing value is not, and the chart says so', () => {
    const chart = { ...spending(['a', 'b', 'c']), series: [{ name: 'Sold', values: [5, 0, null] }] }
    const { container, rerender } = render(<ReplyMarkdown text={fenced(chart)} />)
    const heights = [...container.querySelectorAll('.ui-chart-mark')].map((r) => Number(r.getAttribute('height')))
    expect(heights).toHaveLength(2)
    expect(heights[1]).toBeGreaterThan(0)
    expect(screen.getByText(/^A gap means there is no value/)).toBeTruthy()
    rerender(<ReplyMarkdown text={fenced(spending(SIX))} />)
    expect(screen.queryByText(/^A gap means/)).toBeNull()
  })

  test('a value near zero stands taller than a zero, on its own side of the line', () => {
    const chart = { ...spending(['a', 'b', 'c', 'd']), series: [{ name: 'Sold', values: [0, 1, -1, 100000] }] }
    const { container } = render(<ReplyMarkdown text={fenced(chart)} />)
    const line = Number(container.querySelector('.ui-chart-axis')?.getAttribute('y1'))
    const bars = [...container.querySelectorAll('.ui-chart-mark')].map((r) => {
      const top = Number(r.getAttribute('y'))
      return { top, bottom: top + Number(r.getAttribute('height')) }
    })
    const [zero, over, under] = bars
    expect(over.bottom - over.top).toBeGreaterThan(zero.bottom - zero.top)
    expect(over.bottom).toBeCloseTo(line, 1)
    expect(under.top).toBeCloseTo(line, 1)
    expect(under.bottom - under.top).toBeGreaterThan(zero.bottom - zero.top)
  })

  test('in a stack a zero is no layer, unless nothing else is there', () => {
    const series = [
      { name: 'In', values: [5, 0, null] },
      { name: 'Out', values: [0, 0, 2] },
    ]
    const { container } = render(
      <ReplyMarkdown text={fenced({ ...spending(['a', 'b', 'c']), stacked: true, series })} />,
    )
    const heights = [...container.querySelectorAll('.ui-chart-mark')].map((r) => Number(r.getAttribute('height')) > 0)
    expect(heights).toEqual([true, true, false, true, true])
    expect(screen.getByText(/^Some values are missing/)).toBeTruthy()
  })

  test('each text keeps its own direction beside the others', () => {
    const items = [{ label: 'الطلبات', value: 12, unit: 'ريال' }]
    const { container } = render(<ReplyMarkdown text={fenced({ type: 'stats', title: 'مبيعات', items })} />)
    expect([...container.querySelectorAll('.ui-reply-view-body bdi')].map((el) => el.textContent)).toEqual([
      'مبيعات',
      'الطلبات',
      '12',
      'ريال',
    ])
    cleanup()
    render(<ReplyMarkdown text={fenced({ type: 'table', title: 'T', columns: ['פריט'], rows: [['תה 12']] })} />)
    expect([...document.querySelectorAll('table bdi')].map((el) => el.textContent)).toEqual(['פריט', 'תה 12'])
    cleanup()
    render(<ReplyMarkdown text={fenced({ ...spending(SIX), title: 'מכירות' })} />)
    expect([...document.querySelectorAll('.ui-chart bdi')].map((el) => el.textContent)).toEqual([
      'מכירות',
      'This month',
    ])
  })

  test('a long table shows its first rows, and all of them when asked', () => {
    render(<ReplyMarkdown text={fenced(stock(200))} />)
    const table = screen.getByRole('table', { name: 'Stock' })
    expect(within(table).getAllByRole('row')).toHaveLength(ROWS_AT_FIRST + 1)
    expect(within(table).getByRole('rowheader', { name: 'Item 1' })).toBeTruthy()
    expect(
      within(table)
        .getAllByRole('cell')
        .slice(0, 2)
        .map((c) => c.textContent),
    ).toEqual(['1,000', 'Sep 1, 2026'])
    fireEvent.click(screen.getByRole('button', { name: 'Show all 200 rows' }))
    expect(within(table).getAllByRole('row')).toHaveLength(201)
    fireEvent.click(screen.getByRole('button', { name: 'Show fewer rows' }))
    expect(within(table).getAllByRole('row')).toHaveLength(ROWS_AT_FIRST + 1)
  })

  test('the code and the copy are what the agent wrote', async () => {
    const writeText = vi.fn(async () => {})
    vi.stubGlobal('navigator', { ...navigator, clipboard: { writeText } })
    const written = JSON.stringify(sales, null, 2)
    const { container } = render(<ReplyMarkdown text={fenced(written)} />)
    fireEvent.click(screen.getByRole('radio', { name: 'Code' }))
    expect(container.querySelector('pre')?.textContent).toBe(written)
    await act(async () => fireEvent.click(screen.getByRole('button', { name: 'Copy code' })))
    expect(writeText).toHaveBeenCalledWith(written)
  })

  test('while it is written no markup shows, and the focus on its copy stays when it is drawn', () => {
    const whole = fenced(sales)
    const { container, rerender } = render(<ReplyMarkdown text="" streaming />)
    for (let end = 1; end < whole.length - F.length; end += 7) {
      rerender(<ReplyMarkdown text={whole.slice(0, end)} streaming />)
      expect(container.querySelector('pre')).toBeNull()
    }
    const copy = screen.getByRole('button', { name: 'Copy code' })
    copy.focus()
    rerender(<ReplyMarkdown text={whole} streaming />)
    expect(screen.getByRole('figure', { name: 'Chart: Sales' })).toBeTruthy()
    expect(document.activeElement).toBe(copy)
  })

  test('one that never closes, or is past the limit while written, is its code', () => {
    const cut = fenced(sales).slice(0, -F.length - 5)
    const { container, rerender } = render(<ReplyMarkdown text={cut} />)
    expect(container.querySelector('pre')?.textContent).toBe(cut.slice(cut.indexOf('\n') + 1))
    const long = `{"type":"${'a'.repeat(VIEW_LIMITS.bytes)}`
    rerender(<ReplyMarkdown text={`${F}taskto-view\n${long}`} streaming />)
    expect(container.querySelector('pre')?.textContent).toBe(long)
  })

  test('a whole view with no closing fence is its code', () => {
    const { container } = render(<ReplyMarkdown text={fenced(sales).slice(0, -F.length)} />)
    expect(container.querySelector('pre')?.textContent?.trim()).toBe(JSON.stringify(sales))
  })

  test.each([
    ['json', `${F}json\n${JSON.stringify(sales)}\n${F}`],
    ['raw', JSON.stringify(sales)],
    ['inline', `\`${JSON.stringify(sales)}\``],
  ])('%s data is not taken for a view', (_, text) => {
    render(<ReplyMarkdown text={text} />)
    expect(document.querySelector('.ui-reply-view')).toBeNull()
  })
})
