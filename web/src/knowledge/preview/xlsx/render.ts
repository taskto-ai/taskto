import { formatValue } from './format'
import { type Cell, MAX_COLS, type Merge, type Sheet, type Workbook } from './read'

export interface SheetLabels {
  truncated: (rows: number, cols: number) => string
  formulas: string
}

export function columnLetters(col: number): string {
  let name = ''
  let rest = col + 1
  while (rest > 0) {
    rest -= 1
    name = String.fromCharCode(65 + (rest % 26)) + name
    rest = Math.floor(rest / 26)
  }
  return name
}

function element(doc: Document, tag: string, text?: string): HTMLElement {
  const node = doc.createElement(tag)
  if (text !== undefined) node.textContent = text
  return node
}

const FRAME_STYLE = [
  'body{margin:0;padding:0.75rem;font:14px/1.45 system-ui,sans-serif}',
  'table{border-collapse:collapse}',
  'th,td{border:1px solid #cfd6dd;padding:0.1rem 0.4rem;text-align:start;font-weight:400;white-space:pre-wrap;word-break:break-word}',
  'thead th{background:#eef1f4;font-weight:600;text-align:center;white-space:nowrap}',
  'tbody th{background:#eef1f4;font-weight:600;text-align:center;white-space:nowrap}',
  '.x-note{color:#57606a;margin:0 0 0.5rem;font:italic 13px/1.4 system-ui,sans-serif}',
  '.x-cut{color:#57606a;margin:0.5rem 0 0;font:13px/1.4 system-ui,sans-serif}',
].join('')

function spanKey(row: number, col: number): string {
  return `${row}:${col}`
}

const COVER_BUDGET = 100_000

function coveredCells(merges: Merge[], drawn: Set<number>): { covered: Set<string>; spans: Map<string, Merge> } {
  const covered = new Set<string>()
  const spans = new Map<string, Merge>()
  let budget = COVER_BUDGET
  for (const merge of merges) {
    const origin = spanKey(merge.row, merge.col)
    if (!drawn.has(merge.row) || covered.has(origin)) continue
    const size = merge.rows * merge.cols - 1
    if (size > budget) continue
    budget -= size
    spans.set(origin, merge)
    for (let row = merge.row; row < merge.row + merge.rows; row++) {
      for (let col = merge.col; col < merge.col + merge.cols; col++) {
        if (row === merge.row && col === merge.col) continue
        covered.add(spanKey(row, col))
      }
    }
  }
  return { covered, spans }
}

function rowsDrawnWithin(order: number[], start: number, end: number): number {
  let count = 0
  for (const r of order) {
    if (r >= end) break
    if (r >= start) count++
  }
  return count
}

function styleSheet(workbook: Workbook): string {
  const rules = workbook.xfs.map((css, at) => (css ? `.x-xf${at}{${css}}` : ''))
  return `${FRAME_STYLE}${rules.join('')}`
}

function colLimit(sheet: Sheet): number {
  let max = -1
  for (const row of sheet.rows) {
    for (const cell of row.cells) max = Math.max(max, cell.col)
  }
  for (const merge of sheet.merges) max = Math.max(max, merge.col + merge.cols - 1)
  for (const col of sheet.widths.keys()) max = Math.max(max, col)
  return Math.min(max, MAX_COLS - 1)
}

function cellMap(cells: Cell[]): Map<number, Cell> {
  return new Map(cells.map((cell) => [cell.col, cell]))
}

export function renderSheet(
  sheet: Sheet,
  workbook: Workbook,
  into: HTMLElement,
  locale: string,
  labels: SheetLabels,
): void {
  const doc = into.ownerDocument
  const style = element(doc, 'style')
  style.textContent = styleSheet(workbook)
  into.append(style)
  if (labels.formulas) {
    const note = element(doc, 'p', labels.formulas)
    note.className = 'x-note'
    into.append(note)
  }
  const table = doc.createElement('table')
  const lastCol = colLimit(sheet)
  if (lastCol >= 0) {
    const colgroup = doc.createElement('colgroup')
    for (let col = 0; col <= lastCol; col++) {
      const colEl = doc.createElement('col')
      const chars = sheet.widths.get(col)
      if (chars !== undefined) colEl.style.width = `${chars}ch`
      colgroup.append(colEl)
    }
    table.append(colgroup)
  }
  const head = doc.createElement('thead')
  const headRow = doc.createElement('tr')
  headRow.append(element(doc, 'th'))
  for (let col = 0; col <= lastCol; col++) {
    const th = element(doc, 'th', columnLetters(col))
    th.setAttribute('scope', 'col')
    headRow.append(th)
  }
  head.append(headRow)
  table.append(head)
  const body = doc.createElement('tbody')
  const drawn = new Set(sheet.rows.map((row) => row.r))
  const { covered, spans } = coveredCells(sheet.merges, drawn)
  const rowOrder = sheet.rows.map((row) => row.r).sort((a, b) => a - b)
  for (const row of sheet.rows) {
    const tr = doc.createElement('tr')
    if (row.ht !== undefined) tr.style.height = `${row.ht}pt`
    const th = element(doc, 'th', String(row.r + 1))
    th.setAttribute('scope', 'row')
    tr.append(th)
    const cells = cellMap(row.cells)
    for (let col = 0; col <= lastCol; col++) {
      if (covered.has(spanKey(row.r, col))) continue
      const td = doc.createElement('td')
      const cell = cells.get(col)
      if (cell) {
        td.textContent = formatValue(cell.value, cell.fmt, workbook.formats, workbook.date1904, locale)
        if (cell.xf >= 0 && workbook.xfs[cell.xf]) td.className = `x-xf${cell.xf}`
      }
      const span = spans.get(spanKey(row.r, col))
      if (span) {
        if (span.cols > 1) td.colSpan = span.cols
        const rows = rowsDrawnWithin(rowOrder, span.row, span.row + span.rows)
        if (rows > 1) td.rowSpan = rows
      }
      tr.append(td)
    }
    body.append(tr)
  }
  table.append(body)
  into.append(table)
  if (sheet.cutRows || sheet.cutCols) {
    const cut = element(doc, 'p', labels.truncated(sheet.rows.length, lastCol + 1))
    cut.className = 'x-cut'
    into.append(cut)
  }
}
