// @vitest-environment jsdom

import { expect, test } from 'vitest'
import type { Cell, Merge, Sheet, Workbook } from './read'
import { columnLetters, renderSheet, type SheetLabels } from './render'

const labels: SheetLabels = {
  truncated: (rows, cols) => `first ${rows} rows ${cols} cols`,
  formulas: 'Values as last saved in Excel.',
}

function sheet(cells: Record<string, Cell>, merges: Merge[] = []): Sheet {
  const byRow = new Map<number, Cell[]>()
  for (const [ref, cell] of Object.entries(cells)) {
    const match = /^([A-Z]+)(\d+)$/.exec(ref)
    const col = match ? columnIndex(match[1]) : 0
    const r = match ? Number(match[2]) - 1 : 0
    const list = byRow.get(r) ?? []
    list.push({ ...cell, col })
    byRow.set(r, list)
  }
  const rows = [...byRow.entries()]
    .sort((a, b) => a[0] - b[0])
    .map(([r, list]) => ({ r, cells: list.sort((a, b) => a.col - b.col) }))
  return { name: 'Plan', rows, merges, widths: new Map(), cutRows: false, cutCols: false }
}

function columnIndex(letters: string): number {
  let col = 0
  for (const char of letters) col = col * 26 + (char.charCodeAt(0) - 64)
  return col - 1
}

const workbook: Workbook = { sheets: [], cutSheets: false, date1904: false, formats: new Map(), xfs: [] }

test('draws a header of column letters, a row-number column and formatted values', () => {
  const into = document.createElement('div')
  renderSheet(
    sheet({
      A1: { col: 0, fmt: 0, xf: -1, value: { kind: 'number', value: 7.5 } },
      B1: { col: 1, fmt: 0, xf: -1, value: { kind: 'text', text: 'Revenue' } },
    }),
    workbook,
    into,
    'en',
    labels,
  )
  const head = into.querySelectorAll('thead th')
  expect(head[0]?.getAttribute('scope')).toBeNull()
  expect(head[1]?.getAttribute('scope')).toBe('col')
  expect([...head].slice(1).map((th) => th.textContent)).toEqual(['A', 'B'])
  const body = into.querySelectorAll('tbody tr')
  const corner = body[0]?.querySelector('th')
  expect(corner?.getAttribute('scope')).toBe('row')
  expect(corner?.textContent).toBe('1')
  expect([...(body[0]?.querySelectorAll('td') ?? [])].map((td) => td.textContent)).toEqual(['7.5', 'Revenue'])
  expect(into.querySelector('.x-note')?.textContent).toBe('Values as last saved in Excel.')
})

test('a merge spans its cells and the covered cells are left out', () => {
  const into = document.createElement('div')
  renderSheet(
    sheet(
      {
        A1: { col: 0, fmt: 0, xf: -1, value: { kind: 'text', text: 'wide' } },
        B1: { col: 1, fmt: 0, xf: -1, value: { kind: 'number', value: 2 } },
        A2: { col: 0, fmt: 0, xf: -1, value: { kind: 'number', value: 3 } },
        B2: { col: 1, fmt: 0, xf: -1, value: { kind: 'number', value: 4 } },
      },
      [{ row: 0, col: 0, rows: 2, cols: 2 }],
    ),
    workbook,
    into,
    'en',
    labels,
  )
  const rows = into.querySelectorAll('tbody tr')
  expect(rows[0]?.querySelectorAll('td')).toHaveLength(1)
  const span = rows[0]?.querySelector('td')
  expect(span?.getAttribute('colspan')).toBe('2')
  expect(span?.getAttribute('rowspan')).toBe('2')
  expect(rows[1]?.querySelectorAll('td')).toHaveLength(0)
})

test('gaps stay as empty cells and column widths land on col elements only', () => {
  const into = document.createElement('div')
  const wide = {
    ...sheet({ C1: { col: 2, fmt: 0, xf: -1, value: { kind: 'number', value: 1 } } }),
    widths: new Map([[2, 12.5]]),
  }
  renderSheet(wide, workbook, into, 'en', labels)
  const cells = into.querySelectorAll('tbody td')
  expect(cells).toHaveLength(3)
  expect(cells[0]?.textContent).toBe('')
  const cols = into.querySelectorAll('colgroup col')
  expect(cols).toHaveLength(3)
  expect(cols[2]?.getAttribute('style')).toBe('width: 12.5ch;')
  expect(cols[0]?.getAttribute('style')).toBeNull()
})

test('nothing from the file can reach a style attribute or become markup', () => {
  const into = document.createElement('div')
  const hostile = sheet({
    A1: { col: 0, fmt: 0, xf: -1, value: { kind: 'text', text: '<img src=x onerror=alert(1)>' } },
    B1: { col: 1, fmt: 0, xf: -1, value: { kind: 'error', text: '#REF!"><script>' } },
  })
  hostile.name = '<script>alert(1)</script>'
  renderSheet(hostile, { ...workbook, sheets: [hostile] }, into, 'en', labels)
  expect(into.querySelectorAll('script, img').length).toBe(0)
  expect(into.querySelectorAll('iframe, object, embed').length).toBe(0)
  expect(into.textContent).toContain('<img src=x onerror=alert(1)>')
  for (const el of into.querySelectorAll('[style]')) {
    expect(el.getAttribute('style')).not.toMatch(/url\(/i)
  }
})

test('a cut sheet says what is shown', () => {
  const into = document.createElement('div')
  const cut: Sheet = {
    ...sheet({ A1: { col: 0, fmt: 0, xf: -1, value: { kind: 'number', value: 1 } } }),
    cutRows: true,
    cutCols: true,
  }
  renderSheet(cut, workbook, into, 'en', labels)
  expect(into.querySelector('.x-cut')?.textContent).toBe('first 1 rows 1 cols')
})

test('a merge across a missing row spans only the rows drawn, so later rows stay in place', () => {
  const into = document.createElement('div')
  renderSheet(
    sheet(
      {
        A1: { col: 0, fmt: 0, xf: -1, value: { kind: 'text', text: 'head' } },
        A3: { col: 0, fmt: 0, xf: -1, value: { kind: 'number', value: 5 } },
        B3: { col: 1, fmt: 0, xf: -1, value: { kind: 'number', value: 6 } },
      },
      [{ row: 0, col: 0, rows: 2, cols: 2 }],
    ),
    workbook,
    into,
    'en',
    labels,
  )
  const rows = into.querySelectorAll('tbody tr')
  const first = rows[0]?.querySelector('td')
  expect(first?.getAttribute('rowspan')).toBeNull()
  expect(first?.getAttribute('colspan')).toBe('2')
  expect([...(rows[1]?.querySelectorAll('td') ?? [])].map((td) => td.textContent)).toEqual(['5', '6'])
})

test('a merge whose anchor row was left out hides nothing, so the next row keeps its columns', () => {
  const into = document.createElement('div')
  renderSheet(
    sheet({ B2: { col: 1, fmt: 0, xf: -1, value: { kind: 'number', value: 9 } } }, [
      { row: 0, col: 0, rows: 2, cols: 1 },
    ]),
    workbook,
    into,
    'en',
    labels,
  )
  const rows = into.querySelectorAll('tbody tr')
  expect([...(rows[0]?.querySelectorAll('td') ?? [])].map((td) => td.textContent)).toEqual(['', '9'])
})

test('merges past the coverage budget render as ordinary cells instead of half-merged tables', () => {
  const into = document.createElement('div')
  renderSheet(
    sheet(
      {
        A1: { col: 0, fmt: 0, xf: -1, value: { kind: 'number', value: 1 } },
        A501: { col: 0, fmt: 0, xf: -1, value: { kind: 'number', value: 2 } },
        B501: { col: 1, fmt: 0, xf: -1, value: { kind: 'number', value: 3 } },
      },
      [
        { row: 0, col: 0, rows: 500, cols: 200 },
        { row: 500, col: 0, rows: 500, cols: 200 },
      ],
    ),
    workbook,
    into,
    'en',
    labels,
  )
  const rows = into.querySelectorAll('tbody tr')
  const first = rows[0]?.querySelector('td')
  expect(first?.getAttribute('colspan')).toBe('200')
  expect(first?.getAttribute('rowspan')).toBeNull()
  const lastRow = [...(rows[1]?.querySelectorAll('td') ?? [])].map((td) => td.textContent)
  expect(lastRow.slice(0, 2)).toEqual(['2', '3'])
  expect(rows[1]?.querySelector('td')?.getAttribute('colspan')).toBeNull()
})

test('ten thousand repeated merges cost one coverage pass, not one per merge', () => {
  const into = document.createElement('div')
  renderSheet(
    sheet(
      { A1: { col: 0, fmt: 0, xf: -1, value: { kind: 'number', value: 1 } } },
      Array.from({ length: 10_000 }, () => ({ row: 0, col: 0, rows: 500, cols: 200 })),
    ),
    workbook,
    into,
    'en',
    labels,
  )
  const span = into.querySelector('tbody td')
  expect(span?.getAttribute('colspan')).toBe('200')
})

test('column letters run past Z', () => {
  expect(columnLetters(0)).toBe('A')
  expect(columnLetters(25)).toBe('Z')
  expect(columnLetters(26)).toBe('AA')
  expect(columnLetters(701)).toBe('ZZ')
  expect(columnLetters(702)).toBe('AAA')
})

test('a row with a saved height carries it and a styled cell carries its xf class', () => {
  const into = document.createElement('div')
  const styled: Sheet = {
    name: 'Plan',
    rows: [{ r: 0, ht: 24, cells: [{ col: 0, fmt: 0, xf: 1, value: { kind: 'text', text: 'Total' } }] }],
    merges: [],
    widths: new Map(),
    cutRows: false,
    cutCols: false,
  }
  renderSheet(styled, { ...workbook, xfs: ['', 'font-weight:700'] }, into, 'en', labels)
  const row = into.querySelector('tbody tr')
  expect(row?.getAttribute('style')).toBe('height: 24pt;')
  expect(row?.querySelector('td')?.className).toBe('x-xf1')
  const style = into.querySelector('style')
  expect(style?.textContent).toContain('.x-xf1{font-weight:700}')
  expect(style?.textContent).not.toContain('.x-xf0{')
})

test('an xf with no css leaves no rule and no class', () => {
  const into = document.createElement('div')
  renderSheet(
    sheet({ A1: { col: 0, fmt: 0, xf: 0, value: { kind: 'number', value: 1 } } }),
    { ...workbook, xfs: [''] },
    into,
    'en',
    labels,
  )
  expect(into.querySelector('style')?.textContent).not.toContain('.x-xf0{')
  expect(into.querySelector('tbody td')?.className).toBe('')
})
