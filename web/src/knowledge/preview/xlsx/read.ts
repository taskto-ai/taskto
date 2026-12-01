import { ARCHIVE_LIMITS, type ArchiveLimits, ArchiveTooLarge, openArchive } from '../archive'

const MAIN = 'http://schemas.openxmlformats.org/spreadsheetml/2006/main'
const PACKAGE_RELS = 'http://schemas.openxmlformats.org/package/2006/relationships'
const OFFICE_RELS = 'http://schemas.openxmlformats.org/officeDocument/2006/relationships'
const THEME_NS = 'http://schemas.openxmlformats.org/drawingml/2006/main'

export const MAX_SHEETS = 50
export const MAX_ROWS = 5000
export const MAX_COLS = 200
export const MAX_MERGES = 10_000
export const MAX_XFS = 4096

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
  xf: number
  value: CellValue
}

export interface Row {
  r: number
  ht?: number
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
  xfs: string[]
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
  type: string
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
    out.push({ id, target: path, type: el.getAttribute('Type') ?? '' })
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
  const row = Number(match[2]) - 1
  if (row < 0) return null
  return { row, col: col - 1 }
}

function rowNumber(ref: string): number | null {
  if (!/^\d+$/.test(ref)) return null
  const row = Number(ref) - 1
  return row >= 0 ? row : null
}

function textOf(node: Element): string {
  let out = ''
  for (const child of node.childNodes) {
    if (child.nodeType === Node.TEXT_NODE) out += child.nodeValue ?? ''
  }
  return out
}

function joinedText(el: Element, name: string): string {
  let out = ''
  for (const node of el.getElementsByTagNameNS(MAIN, name)) out += textOf(node)
  return out
}

function firstText(el: Element, name: string): string {
  const node = el.getElementsByTagNameNS(MAIN, name)[0]
  return node ? textOf(node) : ''
}

async function sharedStrings(zip: Archive): Promise<string[]> {
  const file = zip.file('xl/sharedStrings.xml')
  if (!file || file.dir) return []
  const doc = xml(await file.async('string'))
  const out: string[] = []
  for (const si of doc.getElementsByTagNameNS(MAIN, 'si')) out.push(joinedText(si, 't'))
  return out
}

async function styleInfo(
  zip: Archive,
  theme: string[],
): Promise<{ formats: Map<number, string>; xfFmt: number[]; xfs: string[] }> {
  const formats = new Map<number, string>()
  const xfFmt: number[] = []
  const xfs: string[] = []
  const file = zip.file('xl/styles.xml')
  if (!file || file.dir) return { formats, xfFmt, xfs }
  const doc = xml(await file.async('string'))
  for (const numFmt of doc.getElementsByTagNameNS(MAIN, 'numFmt')) {
    const id = Number(numFmt.getAttribute('numFmtId'))
    const code = numFmt.getAttribute('formatCode')
    if (Number.isInteger(id) && id >= 0 && code !== null) formats.set(id, code)
  }
  const fonts: string[] = []
  for (const fontEl of doc.getElementsByTagNameNS(MAIN, 'font')) {
    if (fonts.length >= MAX_XFS) break
    fonts.push(fontCss(fontEl, theme))
  }
  const fills: string[] = []
  for (const fillEl of doc.getElementsByTagNameNS(MAIN, 'fill')) {
    if (fills.length >= MAX_XFS) break
    fills.push(fillCss(fillEl, theme))
  }
  const borders: string[] = []
  for (const borderEl of doc.getElementsByTagNameNS(MAIN, 'border')) {
    if (borders.length >= MAX_XFS) break
    borders.push(borderCss(borderEl, theme))
  }
  for (const cellXfs of doc.getElementsByTagNameNS(MAIN, 'cellXfs')) {
    for (const xf of cellXfs.getElementsByTagNameNS(MAIN, 'xf')) {
      if (xfs.length >= MAX_XFS) break
      const id = Number(xf.getAttribute('numFmtId'))
      xfFmt.push(Number.isInteger(id) && id >= 0 ? id : 0)
      xfs.push(xfCss(xf, fonts, fills, borders))
    }
  }
  return { formats, xfFmt, xfs }
}

const INDEXED_PALETTE =
  '00000000,FFFFFFFF,FFFF0000,FF00FF00,FF0000FF,FFFFFF00,FFFF00FF,FF00FFFF,FF000000,FFFFFFFF,FFFF0000,FF00FF00,FF0000FF,FFFFFF00,FFFF00FF,FF00FFFF,FF800000,FF008000,FF000080,FF808000,FF800080,FF008080,FFC0C0C0,FF808080,FF9999FF,FF993366,FFFFFFCC,FFCCFFFF,FF660066,FFFF8080,FF0066CC,FFCCCCFF,FF000080,FFFF00FF,FFFFFF00,FF00FFFF,FF800080,FF800000,FF008080,FF0000FF,FF00CCFF,FFCCFFFF,FFCCFFCC,FFFFFF99,FF99CCFF,FFFF99CC,FFCC99FF,FFFFCC99,FF3366FF,FF33CCCC,FF99CC00,FFFFCC00,FFFF9900,FFFF6600,FF666699,FF969696,FF003366,FF339966,FF003300,FF333300,FF993300,FF993366,FF333399,FF333333,FF000000,FFFFFFFF'.split(
    ',',
  )

const DEFAULT_THEME = [
  'FFFFFF',
  '000000',
  'E7E6E6',
  '44546A',
  '4472C4',
  'ED7D31',
  'A5A5A5',
  'FFC000',
  '5B9BD5',
  '70AD47',
  '0563C1',
  '954F72',
]

const THEME_TAGS = [
  'dk1',
  'lt1',
  'dk2',
  'lt2',
  'accent1',
  'accent2',
  'accent3',
  'accent4',
  'accent5',
  'accent6',
  'hlink',
  'folHlink',
]

function channel(value: number): string {
  return Math.min(255, Math.max(0, Math.round(value * 255)))
    .toString(16)
    .padStart(2, '0')
    .toUpperCase()
}

function tinted(hex: string, tint: number): string {
  const rgb = [0, 2, 4].map((at) => parseInt(hex.slice(at, at + 2), 16) / 255)
  const max = Math.max(...rgb)
  const min = Math.min(...rgb)
  const l = (max + min) / 2
  const lum = tint < 0 ? l * (1 + tint) : l * (1 - tint) + tint
  if (max === min) return channel(lum).repeat(3)
  const s = l > 0.5 ? (max - min) / (2 - max - min) : (max - min) / (max + min)
  let h: number
  if (max === rgb[0]) h = (rgb[1] - rgb[2]) / (max - min) + (rgb[1] < rgb[2] ? 6 : 0)
  else if (max === rgb[1]) h = (rgb[2] - rgb[0]) / (max - min) + 2
  else h = (rgb[0] - rgb[1]) / (max - min) + 4
  const c = (1 - Math.abs(2 * lum - 1)) * s
  const x = c * (1 - Math.abs((h % 2) - 1))
  const m = lum - c / 2
  const scaled =
    h < 1 ? [c, x, 0] : h < 2 ? [x, c, 0] : h < 3 ? [0, c, x] : h < 4 ? [0, x, c] : h < 5 ? [x, 0, c] : [c, 0, x]
  return scaled.map((value) => channel(value + m)).join('')
}

function attrNumber(el: Element, name: string): number {
  const raw = el.getAttribute(name)
  return raw === null ? Number.NaN : Number(raw)
}

function colorValue(el: Element | undefined, theme: string[]): string | null {
  if (!el) return null
  let base: string | null = null
  const rgb = el.getAttribute('rgb')
  if (rgb !== null && /^[0-9A-Fa-f]{8}$/.test(rgb)) base = rgb.slice(2)
  if (base === null) {
    const indexed = attrNumber(el, 'indexed')
    const legacy = Number.isInteger(indexed) && indexed >= 0 ? INDEXED_PALETTE[indexed] : undefined
    if (legacy !== undefined) base = legacy.slice(2)
  }
  if (base === null) {
    const themeAt = attrNumber(el, 'theme')
    if (Number.isInteger(themeAt) && themeAt >= 0 && themeAt < theme.length) base = theme[themeAt]
  }
  if (base === null) return null
  const tint = attrNumber(el, 'tint')
  return `#${Number.isFinite(tint) && tint !== 0 && tint > -1 && tint < 1 ? tinted(base, tint) : base}`
}

async function themeColors(zip: Archive, rels: Rel[]): Promise<string[]> {
  const rel = rels.find((r) => r.type === `${OFFICE_RELS}/theme`)
  if (!rel) return [...DEFAULT_THEME]
  let doc: XMLDocument
  try {
    doc = xml(await textPart(zip, rel.target))
  } catch {
    return [...DEFAULT_THEME]
  }
  const schemeEl = doc.getElementsByTagNameNS(THEME_NS, 'clrScheme')[0]
  if (!schemeEl) return [...DEFAULT_THEME]
  const scheme: string[] = []
  for (const tag of THEME_TAGS) {
    const holder = schemeEl.getElementsByTagNameNS(THEME_NS, tag)[0]
    const srgb = holder?.getElementsByTagNameNS(THEME_NS, 'srgbClr')[0]?.getAttribute('val')
    const sys = holder?.getElementsByTagNameNS(THEME_NS, 'sysClr')[0]?.getAttribute('lastClr')
    scheme.push(
      /^[0-9A-Fa-f]{6}$/.test(srgb ?? '')
        ? (srgb as string)
        : /^[0-9A-Fa-f]{6}$/.test(sys ?? '')
          ? (sys as string)
          : '000000',
    )
  }
  return [scheme[1], scheme[0], scheme[3], scheme[2], ...scheme.slice(4)]
}

function flagOn(el: Element, name: string): boolean {
  const child = el.getElementsByTagNameNS(MAIN, name)[0]
  const val = child?.getAttribute('val')
  return child !== undefined && val !== '0' && val !== 'false'
}

function underlineOn(el: Element): boolean {
  const child = el.getElementsByTagNameNS(MAIN, 'u')[0]
  const val = child?.getAttribute('val')
  return child !== undefined && val !== '0' && val !== 'false' && val !== 'none'
}

function fontCss(fontEl: Element, theme: string[]): string {
  const css: string[] = []
  if (flagOn(fontEl, 'b')) css.push('font-weight:700')
  if (flagOn(fontEl, 'i')) css.push('font-style:italic')
  if (underlineOn(fontEl)) css.push('text-decoration:underline')
  const sz = Number(fontEl.getElementsByTagNameNS(MAIN, 'sz')[0]?.getAttribute('val'))
  if (sz > 0 && sz <= 400) css.push(`font-size:${sz}pt`)
  const color = colorValue(fontEl.getElementsByTagNameNS(MAIN, 'color')[0], theme)
  if (color) css.push(`color:${color}`)
  return css.join(';')
}

function fillCss(fillEl: Element, theme: string[]): string {
  const pattern = fillEl.getElementsByTagNameNS(MAIN, 'patternFill')[0]
  if (pattern?.getAttribute('patternType') !== 'solid') return ''
  const color = colorValue(pattern.getElementsByTagNameNS(MAIN, 'fgColor')[0], theme)
  return color ? `background:${color}` : ''
}

function borderSide(sideEl: Element | undefined, theme: string[]): string {
  if (!sideEl) return ''
  const style = sideEl.getAttribute('style')
  if (!style || style === 'none') return ''
  const width = { thin: '1px', medium: '2px', thick: '3px', double: '3px' }[style] ?? '1px'
  const kind = { dotted: 'dotted', dashed: 'dashed', double: 'double' }[style] ?? 'solid'
  const color = colorValue(sideEl.getElementsByTagNameNS(MAIN, 'color')[0], theme)
  return `${width} ${kind} ${color ?? '#000000'}`
}

function borderCss(borderEl: Element, theme: string[]): string {
  const css: string[] = []
  for (const side of ['top', 'right', 'bottom', 'left']) {
    const line = borderSide(borderEl.getElementsByTagNameNS(MAIN, side)[0], theme)
    if (line) css.push(`border-${side}:${line}`)
  }
  return css.join(';')
}

function xfCss(el: Element, fonts: string[], fills: string[], borders: string[]): string {
  const css: string[] = []
  const font = fonts[Number(el.getAttribute('fontId'))]
  if (font) css.push(font)
  const fill = fills[Number(el.getAttribute('fillId'))]
  if (fill) css.push(fill)
  const border = borders[Number(el.getAttribute('borderId'))]
  if (border) css.push(border)
  const align = el.getElementsByTagNameNS(MAIN, 'alignment')[0]
  if (align) {
    const h = align.getAttribute('horizontal') ?? ''
    if (h === 'left' || h === 'center' || h === 'right' || h === 'justify') css.push(`text-align:${h}`)
    const v = align.getAttribute('vertical') ?? ''
    if (v === 'top' || v === 'bottom') css.push(`vertical-align:${v}`)
    else if (v === 'center') css.push('vertical-align:middle')
  }
  return css.join(';')
}

function cellValue(el: Element, type: string, shared: string[]): CellValue | null {
  if (type === 'inlineStr') {
    const text = joinedText(el, 't')
    return text ? { kind: 'text', text } : null
  }
  const raw = firstText(el, 'v')
  if (type === 'b') return raw === '1' || raw === '0' ? { kind: 'boolean', value: raw === '1' } : null
  if (type === 'e') return raw ? { kind: 'error', text: raw } : null
  if (type === 'str') return raw ? { kind: 'text', text: raw } : null
  if (type === 's') {
    const index = Number(raw)
    const text = Number.isInteger(index) && index >= 0 && index < shared.length ? shared[index] : ''
    return text ? { kind: 'text', text } : null
  }
  if (raw === '') return null
  const value = Number(raw)
  return Number.isFinite(value) ? { kind: 'number', value } : null
}

function cellOf(el: Element, shared: string[], xfFmt: number[]): { fmt: number; xf: number; value: CellValue } | null {
  const type = el.getAttribute('t') ?? 'n'
  const styled = el.getAttribute('s')
  const style = Number(styled ?? '0')
  const xf = Number.isInteger(style) && style >= 0 && style < xfFmt.length ? style : -1
  const fmt = xf >= 0 ? xfFmt[xf] : 0
  const value = cellValue(el, type, shared)
  if (value === null) {
    if (styled === null || xf < 0) return null
    return { fmt, xf, value: { kind: 'text', text: '' } }
  }
  return { fmt, xf, value }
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
        if (cell) cells.push({ col, fmt: cell.fmt, xf: cell.xf, value: cell.value })
      }
      const ht = Number(rowEl.getAttribute('ht'))
      const height = Number.isFinite(ht) && ht > 0 && ht <= 409.5 ? ht : undefined
      if (cells.length > 0 || height !== undefined) rows.push({ r: row, ht: height, cells })
    }
  }
  for (const mergeEl of doc.getElementsByTagNameNS(MAIN, 'mergeCell')) {
    if (merges.length >= MAX_MERGES) break
    const parts = (mergeEl.getAttribute('ref') ?? '').split(':')
    const start = cellRef(parts[0])
    const end = parts.length > 1 ? cellRef(parts[1]) : start
    if (!start || !end || start.row >= MAX_ROWS || start.col >= MAX_COLS) continue
    if (end.row < start.row || end.col < start.col) continue
    merges.push({
      row: start.row,
      col: start.col,
      rows: Math.min(end.row, MAX_ROWS - 1) - start.row + 1,
      cols: Math.min(end.col, MAX_COLS - 1) - start.col + 1,
    })
  }
  for (const colEl of doc.getElementsByTagNameNS(MAIN, 'col')) {
    const min = Number(colEl.getAttribute('min'))
    const max = Number(colEl.getAttribute('max'))
    const width = Number(colEl.getAttribute('width'))
    if (!Number.isInteger(min) || min < 1 || !Number.isInteger(max) || !Number.isFinite(width) || width <= 0) continue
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
  const wbRels = relationships(rels, 'xl/workbook.xml')
  const theme = await themeColors(zip, wbRels)
  const { formats, xfFmt, xfs } = await styleInfo(zip, theme)
  const shared = await sharedStrings(zip)
  const byId = new Map(wbRels.map((rel) => [rel.id, rel]))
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
  return { sheets, cutSheets, date1904, formats, xfs }
}
