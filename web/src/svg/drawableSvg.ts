import { drawingCost } from './drawingCost'
import { holdStill, makeInert } from './inertSvg'

export const MAX_SVG_BYTES = 1000 * 1000
export const MAX_SVG_COST = 10_000
const MAX_WORK = 1_000_000
const MAX_ATTRIBUTES = 256
const TAG_WORK = 60
const ATTRIBUTE_WORK = 60
const RULE_WORK = 40
const CALL_WORK = 40
const [LESS_THAN, SLASH, EQUALS, OPEN_BRACE, OPEN_PAREN, GREATER_THAN] = [60, 47, 61, 123, 40, 62]
const MAX_SIDE = 8192
const MAX_PIXELS = 16_000_000
const UNSIZED_SIDE = 640
const SVG = 'http://www.w3.org/2000/svg'
const XLINK = 'http://www.w3.org/1999/xlink'
const PIXELS_PER_UNIT: Record<string, number> = {
  '': 1,
  px: 1,
  in: 96,
  cm: 96 / 2.54,
  mm: 96 / 25.4,
  pt: 96 / 72,
  pc: 16,
  em: 16,
  rem: 16,
  ex: 8,
}

const RELATIVE = new Set(['%', 'vw', 'vh', 'vmin', 'vmax'])

export type SvgSource = string | ArrayBuffer | Uint8Array<ArrayBuffer>

export interface DrawableSvg {
  src: string
  width: number
  height: number
}

export function drawableSvg(source: SvgSource, maxBytes = MAX_SVG_BYTES, still = false): DrawableSvg | null {
  try {
    const text = sourceText(source, Math.min(maxBytes, MAX_SVG_BYTES))
    const root = text === null ? null : parse(text)
    if (!root || !makeInert(root)) return null
    if (still) holdStill(root)
    const size = setSize(root)
    if (!size || drawingCost(root, MAX_SVG_COST) > MAX_SVG_COST) return null
    const markup = new XMLSerializer().serializeToString(root)
    return { src: `data:image/svg+xml;base64,${base64(new TextEncoder().encode(markup))}`, ...size }
  } catch {
    return null
  }
}

function sourceText(source: SvgSource, limit: number): string | null {
  if (typeof source !== 'string')
    return source.byteLength > limit ? null : new TextDecoder('utf-8', { fatal: true }).decode(source)
  if (source.length > limit || new TextEncoder().encode(source).length > limit) return null
  return source
}

function isTooMuchWork(text: string): boolean {
  let work = text.length
  let attributes = 0
  for (let at = 0; at < text.length && work <= MAX_WORK; at++) {
    const code = text.charCodeAt(at)
    if (code === LESS_THAN || code === GREATER_THAN) attributes = 0
    if (code === LESS_THAN && text.charCodeAt(at + 1) !== SLASH) work += TAG_WORK
    else if (code === EQUALS) {
      if (++attributes > MAX_ATTRIBUTES) return true
      work += ATTRIBUTE_WORK
    } else if (code === OPEN_BRACE) work += RULE_WORK
    else if (code === OPEN_PAREN) work += CALL_WORK
  }
  return work > MAX_WORK
}

function afterNotes(text: string, from: number): number {
  let at = from
  for (;;) {
    while (/\s/.test(text.charAt(at))) at++
    const closing = text.startsWith('<?', at) ? '?>' : text.startsWith('<!--', at) ? '-->' : '>'
    if (closing === '>' && !text.startsWith('<!DOCTYPE', at)) return at
    const end = text.indexOf(closing, at)
    if (end < 0) return -1
    at = end + closing.length
  }
}

function rootMarkup(text: string): string | null {
  const start = afterNotes(text, 0)
  if (start < 0) return null
  const closing = text.lastIndexOf('</svg>')
  if (closing < 0) return text.slice(start)
  const end = closing + '</svg>'.length
  return afterNotes(text, end) === text.length ? text.slice(start, end) : null
}

export function withNamespaces(markup: string): string {
  const tag = /^<svg(?=[\s/>])(?:[^>"']|"[^"]*"|'[^']*')*>/.exec(markup)?.[0]
  if (!tag) return markup
  let missing = ''
  if (!/\sxmlns\s*=/.test(tag)) missing += ` xmlns="${SVG}"`
  if (!/\sxmlns:xlink\s*=/.test(tag)) missing += ` xmlns:xlink="${XLINK}"`
  return `<svg${missing}${markup.slice('<svg'.length)}`
}

function parse(source: string): Element | null {
  const text = isTooMuchWork(source) ? null : rootMarkup(source.replace(/^\uFEFF/, ''))
  if (text === null) return null
  const doc = new DOMParser().parseFromString(withNamespaces(text), 'image/svg+xml')
  const root = doc.documentElement
  if (doc.getElementsByTagName('parsererror').length > 0) return null
  return root.localName === 'svg' && root.namespaceURI === SVG ? root : null
}

type Length = number | 'unsized' | null

function lengthOf(value: string | null): Length {
  const text = value?.trim()
  if (text === undefined || text === 'auto') return 'unsized'
  const length = /^\+?(\d+\.?\d*(?:e[+-]?\d+)?|\.\d+(?:e[+-]?\d+)?)([a-z%]*)$/i.exec(text)
  if (!length) return null
  const unit = length[2].toLowerCase()
  const amount = Number(length[1])
  if (!Number.isFinite(amount)) return null
  if (RELATIVE.has(unit)) return 'unsized'
  const pixels = PIXELS_PER_UNIT[unit]
  return pixels ? amount * pixels : null
}

function boxOf(value: string): number[] | null {
  const parts = value.trim().split(/\s*,\s*|\s+/)
  const numbers = parts.map((part) =>
    /^[+-]?(?:\d+\.?\d*|\.\d+)(?:e[+-]?\d+)?$/i.test(part) ? Number(part) : Number.NaN,
  )
  return numbers.length === 4 && numbers.every(Number.isFinite) && numbers[2] > 0 && numbers[3] > 0 ? numbers : null
}

export function setSize(root: Element): { width: number; height: number } | null {
  const viewBox = root.getAttribute('viewBox')
  const box = viewBox === null ? null : boxOf(viewBox)
  const across = lengthOf(root.getAttribute('width'))
  const down = lengthOf(root.getAttribute('height'))
  if ((viewBox !== null && !box) || across === null || down === null) return null
  let width = across === 'unsized' ? 300 : across
  let height = down === 'unsized' ? 150 : down
  if (box) {
    const ratio = box[2] / box[3]
    if (across === 'unsized' && down === 'unsized') {
      width = Math.max(1, Math.min(UNSIZED_SIDE, UNSIZED_SIDE * ratio))
      height = Math.max(1, Math.min(UNSIZED_SIDE, UNSIZED_SIDE / ratio))
    } else if (across === 'unsized') width = height * ratio
    else if (down === 'unsized') height = width / ratio
  } else root.setAttribute('viewBox', `0 0 ${width} ${height}`)
  if (!(width > 0 && height > 0 && width <= MAX_SIDE && height <= MAX_SIDE && width * height <= MAX_PIXELS)) return null
  root.setAttribute('width', String(width))
  root.setAttribute('height', String(height))
  return { width, height }
}

function base64(bytes: Uint8Array<ArrayBuffer>): string {
  if ('toBase64' in bytes && typeof bytes.toBase64 === 'function') return bytes.toBase64()
  const parts: string[] = []
  for (let at = 0; at < bytes.length; at += 0x8000) parts.push(String.fromCharCode(...bytes.subarray(at, at + 0x8000)))
  return btoa(parts.join(''))
}
