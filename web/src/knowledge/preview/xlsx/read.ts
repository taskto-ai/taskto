import { ARCHIVE_LIMITS, type ArchiveLimits, ArchiveTooLarge, openArchive } from '../archive'

const MAIN = 'http://schemas.openxmlformats.org/spreadsheetml/2006/main'
const PACKAGE_RELS = 'http://schemas.openxmlformats.org/package/2006/relationships'
const OFFICE_RELS = 'http://schemas.openxmlformats.org/officeDocument/2006/relationships'

export const MAX_SHEETS = 50
export const MAX_ROWS = 5000
export const MAX_COLS = 200
export const MAX_MERGES = 10_000

export class WorkbookUnreadable extends Error {
  constructor() {
    super('the workbook could not be read')
    this.name = 'WorkbookUnreadable'
  }
}

export type CellValue =
  | { kind: 'number'; value: number }
  | { kind: 'text'; text: string }
  | { kind: 'boolean'; value: boolean }
  | { kind: 'error'; text: string }

export interface Cell {
  col: number
  fmt: number
  value: CellValue
}

export interface Row {
  r: number
  cells: Cell[]
}

export interface Merge {
  row: number
  col: number
  rows: number
  cols: number
}

export interface Sheet {
  name: string
  rows: Row[]
  merges: Merge[]
  widths: Map<number, number>
  cutRows: boolean
  cutCols: boolean
}

export interface Workbook {
  sheets: Sheet[]
  cutSheets: boolean
  date1904: boolean
  formats: Map<number, string>
}

type Archive = Awaited<ReturnType<typeof openArchive>>

function xml(text: string): XMLDocument {
  const doc = new DOMParser().parseFromString(text, 'application/xml')
  if (doc.getElementsByTagName('parsererror').length > 0) throw new WorkbookUnreadable()
  return doc
}

function resolve(base: string, target: string): string | null {
  let decoded: string
  try {
    decoded = decodeURIComponent(target)
  } catch {
    return null
  }
  if (decoded.includes('\\') || decoded.includes(':')) return null
  const absolute = decoded.startsWith('/')
  const stack = absolute ? [] : base.split('/').slice(0, -1)
  for (const part of decoded.split('/')) {
    if (part === '' || part === '.') continue
    if (part === '..') {
      if (stack.length === 0) return null
      stack.pop()
      continue
    }
    stack.push(part)
  }
  return stack.length > 0 ? stack.join('/') : null
}

interface Rel {
  id: string
  target: string
}

function relationships(doc: XMLDocument, base: string): Rel[] {
  const out: Rel[] = []
  for (const el of doc.getElementsByTagNameNS(PACKAGE_RELS, 'Relationship')) {
    if (el.getAttribute('TargetMode') === 'External') continue
    const id = el.getAttribute('Id')
    const target = el.getAttribute('Target')
    if (!id || !target) continue
    const path = resolve(base, target)
    if (!path) continue
    out.push({ id, target: path })
  }
  return out
}

function officeId(el: Element): string | null {
  for (const attr of el.attributes) {
    if (attr.namespaceURI === OFFICE_RELS && attr.localName === 'id') return attr.value
  }
  return null
}

async function textPart(zip: Archive, path: string): Promise<string> {
  const file = zip.file(path)
  if (!file || file.dir) throw new WorkbookUnreadable()
  return file.async('string')
}

export function cellRef(ref: string): { row: number; col: number } | null {
  const match = /^([A-Za-z]+)(\d+)$/.exec(ref)
  if (!match) return null
  let col = 0
  for (const char of match[1].toUpperCase()) col = col * 26 + (char.charCodeAt(0) - 64)
  return { row: Number(match[2]) - 1, col: col - 1 }
}

function rowNumber(ref: string): number | null {
  return /^\d+$/.test(ref) ? Number(ref) - 1 : null
}

function joinedText(el: Element, name: string): string {
  let out = ''
  for (const node of el.getElementsByTagNameNS(MAIN, name)) {
    for (const child of node.childNodes) {
      if (child.nodeType === Node.TEXT_NODE) out += child.nodeValue ?? ''
    }
  }
  return out
}

function firstText(el: Element, name: string): string {
  const node = el.getElementsByTagNameNS(MAIN, name)[0]
  if (!node) return ''
  let out = ''
  for (const child of node.childNodes) {
    if (child.nodeType === Node.TEXT_NODE) out += child.nodeValue ?? ''
  }
  return out
}

async function sharedStrings(zip: Archive): Promise<string[]> {
  const file = zip.file('xl/sharedStrings.xml')
  if (!file || file.dir) return []
  const doc = xml(await file.async('string'))
  const out: string[] = []
  for (const si of doc.getElementsByTagNameNS(MAIN, 'si')) out.push(joinedText(si, 't'))
  return out
}

async function styleFormats(zip: Archive): Promise<{ formats: Map<number, string>; xfFmt: number[] }> {
  const formats = new Map<number, string>()
  const xfFmt: number[] = []
  const file = zip.file('xl/styles.xml')
  if (!file || file.dir) return { formats, xfFmt }
  const doc = xml(await file.async('string'))
  for (const numFmt of doc.getElementsByTagNameNS(MAIN, 'numFmt')) {
    const id = Number(numFmt.getAttribute('numFmtId'))
    const code = numFmt.getAttribute('formatCode')
    if (Number.isInteger(id) && id >= 0 && code !== null) formats.set(id, code)
  }
  for (const cellXfs of doc.getElementsByTagNameNS(MAIN, 'cellXfs')) {
    for (const xf of cellXfs.getElementsByTagNameNS(MAIN, 'xf')) {
      const id = Number(xf.getAttribute('numFmtId'))
      xfFmt.push(Number.isInteger(id) && id >= 0 ? id : 0)
    }
  }
  return { formats, xfFmt }
}

function cellOf(el: Element, shared: string[], xfFmt: number[]): { fmt: number; value: CellValue } | null {
  const type = el.getAttribute('t') ?? 'n'
  const style = Number(el.getAttribute('s') ?? '0')
  const fmt = Number.isInteger(style) && style >= 0 && style < xfFmt.length ? xfFmt[style] : 0
  if (type === 'inlineStr') {
    const text = joinedText(el, 't')
    if (!text) return null
    return { fmt, value: { kind: 'text', text } }
  }
  const raw = firstText(el, 'v')
  if (type === 'b') {
    if (raw !== '1' && raw !== '0') return null
    return { fmt, value: { kind: 'boolean', value: raw === '1' } }
  }
  if (type === 'e') {
    if (!raw) return null
    return { fmt, value: { kind: 'error', text: raw } }
  }
  if (type === 'str') {
    if (!raw) return null
    return { fmt, value: { kind: 'text', text: raw } }
  }
  if (type === 's') {
    const index = Number(raw)
    const text = Number.isInteger(index) && index >= 0 && index < shared.length ? shared[index] : ''
    if (!text) return null
    return { fmt, value: { kind: 'text', text } }
  }
  if (raw === '') return null
  const value = Number(raw)
  if (!Number.isFinite(value)) return null
  return { fmt, value: { kind: 'number', value } }
}

async function readSheet(zip: Archive, path: string, name: string, shared: string[], xfFmt: number[]): Promise<Sheet> {
  const doc = xml(await textPart(zip, path))
  if (doc.documentElement.namespaceURI !== MAIN || doc.documentElement.localName !== 'worksheet') {
    throw new WorkbookUnreadable()
  }
  const rows: Row[] = []
  const merges: Merge[] = []
  const widths = new Map<number, number>()
  let cutRows = false
  let cutCols = false
  const sheetData = doc.getElementsByTagNameNS(MAIN, 'sheetData')[0]
  if (sheetData) {
    let lastRow = -1
    for (const rowEl of sheetData.getElementsByTagNameNS(MAIN, 'row')) {
      const ref = rowEl.getAttribute('r')
      const r = ref !== null ? rowNumber(ref) : null
      const row = r !== null ? r : lastRow + 1
      lastRow = row
      if (row >= MAX_ROWS) {
        cutRows = true
        break
      }
      const cells: Cell[] = []
      let lastCol = -1
      for (const cellEl of rowEl.getElementsByTagNameNS(MAIN, 'c')) {
        const cellRefAttr = cellEl.getAttribute('r')
        const cellAt = cellRefAttr !== null ? cellRef(cellRefAttr) : null
        const col = cellAt !== null ? cellAt.col : lastCol + 1
        lastCol = col
        if (col >= MAX_COLS) {
          cutCols = true
          continue
        }
        const cell = cellOf(cellEl, shared, xfFmt)
        if (cell) cells.push({ col, fmt: cell.fmt, value: cell.value })
      }
      if (cells.length > 0) rows.push({ r: row, cells })
    }
  }
  for (const mergeEl of doc.getElementsByTagNameNS(MAIN, 'mergeCell')) {
    if (merges.length >= MAX_MERGES) break
    const ref = mergeEl.getAttribute('ref') ?? ''
    const parts = ref.split(':')
    const start = cellRef(parts[0])
    const end = parts.length > 1 ? cellRef(parts[1]) : start
    if (!start || !end) continue
    if (start.row >= MAX_ROWS || start.col >= MAX_COLS) continue
    if (end.row < start.row || end.col < start.col) continue
    const endRow = Math.min(end.row, MAX_ROWS - 1)
    const endCol = Math.min(end.col, MAX_COLS - 1)
    merges.push({
      row: start.row,
      col: start.col,
      rows: endRow - start.row + 1,
      cols: endCol - start.col + 1,
    })
  }
  for (const colEl of doc.getElementsByTagNameNS(MAIN, 'col')) {
    const min = Number(colEl.getAttribute('min'))
    const max = Number(colEl.getAttribute('max'))
    const width = Number(colEl.getAttribute('width'))
    if (!Number.isInteger(min) || !Number.isInteger(max) || !Number.isFinite(width) || width <= 0) continue
    if (min < 1) continue
    for (let col = min - 1; col <= Math.min(max - 1, MAX_COLS - 1); col++) widths.set(col, width)
  }
  return { name, rows, merges, widths, cutRows, cutCols }
}

export async function readWorkbook(bytes: ArrayBuffer, limits: ArchiveLimits = ARCHIVE_LIMITS): Promise<Workbook> {
  let zip: Archive
  try {
    zip = await openArchive(bytes, limits)
  } catch (error) {
    if (error instanceof ArchiveTooLarge) throw error
    throw new WorkbookUnreadable()
  }
  const workbook = xml(await textPart(zip, 'xl/workbook.xml'))
  const rels = xml(await textPart(zip, 'xl/_rels/workbook.xml.rels'))
  if (workbook.documentElement.namespaceURI !== MAIN || workbook.documentElement.localName !== 'workbook') {
    throw new WorkbookUnreadable()
  }
  let date1904 = false
  const workbookPr = workbook.getElementsByTagNameNS(MAIN, 'workbookPr')[0]
  if (workbookPr) {
    const flag = workbookPr.getAttribute('date1904')
    date1904 = flag === '1' || flag === 'true'
  }
  const { formats, xfFmt } = await styleFormats(zip)
  const shared = await sharedStrings(zip)
  const byId = new Map(relationships(rels, 'xl/workbook.xml').map((rel) => [rel.id, rel]))
  const sheets: Sheet[] = []
  let cutSheets = false
  for (const sheetEl of workbook.getElementsByTagNameNS(MAIN, 'sheet')) {
    const state = sheetEl.getAttribute('state')
    if (state === 'hidden' || state === 'veryHidden') continue
    if (sheets.length >= MAX_SHEETS) {
      cutSheets = true
      break
    }
    const rel = byId.get(officeId(sheetEl) ?? '')
    if (!rel) continue
    const name = sheetEl.getAttribute('name') ?? ''
    sheets.push(await readSheet(zip, rel.target, name, shared, xfFmt))
  }
  if (sheets.length === 0) throw new WorkbookUnreadable()
  return { sheets, cutSheets, date1904, formats }
}
