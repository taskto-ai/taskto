import { rasterType } from '../knowledge/preview/raster'
import { drawingCost } from './drawingCost'

export const MAX_SVG_BYTES = 5 * 1000 * 1000
export const MAX_SVG_COST = 20_000
const MAX_SIDE = 8192
const MAX_PIXELS = 16_000_000
const UNSIZED_SIDE = 640
const SVG = 'http://www.w3.org/2000/svg'
const XLINK = 'http://www.w3.org/1999/xlink'
const INACTIVE = new Set(['script', 'iframe', 'object', 'embed'])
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

export type SvgSource = string | ArrayBuffer | Uint8Array<ArrayBuffer>

export interface DrawableSvg {
  src: string
  width: number
  height: number
}

export function drawableSvg(source: SvgSource): DrawableSvg | null {
  try {
    const text = sourceText(source)
    const root = text === null ? null : parse(text)
    if (!root || !makeInert(root)) return null
    const size = setSize(root)
    if (!size || drawingCost(root, MAX_SVG_COST) > MAX_SVG_COST) return null
    const markup = new XMLSerializer().serializeToString(root)
    return { src: `data:image/svg+xml;base64,${base64(new TextEncoder().encode(markup))}`, ...size }
  } catch {
    return null
  }
}

function sourceText(source: SvgSource): string | null {
  if (typeof source !== 'string')
    return source.byteLength > MAX_SVG_BYTES ? null : new TextDecoder('utf-8', { fatal: true }).decode(source)
  if (source.length > MAX_SVG_BYTES || new TextEncoder().encode(source).length > MAX_SVG_BYTES) return null
  return source
}

function rootStart(text: string): number {
  let at = 0
  for (;;) {
    while (/\s/.test(text.charAt(at))) at++
    const closing = text.startsWith('<?', at) ? '?>' : text.startsWith('<!--', at) ? '-->' : '>'
    if (closing === '>' && !text.startsWith('<!DOCTYPE', at)) return text.charAt(at) === '<' ? at : -1
    const end = text.indexOf(closing, at)
    if (end < 0 || (closing === '>' && text.slice(at, end).includes('['))) return -1
    at = end + closing.length
  }
}

function parse(source: string): Element | null {
  const text = source.replace(/^\uFEFF/, '').trimStart()
  const start = rootStart(text)
  if (start < 0) return null
  const tag = /^<svg(?=[\s/>])(?:[^>"']|"[^"]*"|'[^']*')*>/.exec(text.slice(start))?.[0]
  let missing = ''
  if (tag && !/\sxmlns\s*=/.test(tag)) missing += ` xmlns="${SVG}"`
  if (tag && !/\sxmlns:xlink\s*=/.test(tag)) missing += ` xmlns:xlink="${XLINK}"`
  const name = start + '<svg'.length
  const complete = tag ? text.slice(0, name) + missing + text.slice(name) : text
  const doc = new DOMParser().parseFromString(complete, 'image/svg+xml')
  const root = doc.documentElement
  if (doc.getElementsByTagName('parsererror').length > 0) return null
  return root.localName === 'svg' && root.namespaceURI === SVG ? root : null
}

function makeInert(root: Element): boolean {
  for (const element of [root, ...root.querySelectorAll('*')]) {
    if (INACTIVE.has(element.localName.toLowerCase())) {
      element.remove()
      continue
    }
    if (element.localName === 'style' && namesPicture(element.textContent ?? '')) return false
    for (const attribute of [...element.attributes]) {
      const name = attribute.localName.toLowerCase()
      const address = attribute.value.replace(/[\t\n\r]/g, '').trim()
      if (name === 'href' || name === 'src') {
        if (address.startsWith('#')) continue
        if (!namesPicture(address)) element.removeAttributeNode(attribute)
        else if (!safePicture(address)) return false
      } else if (name.startsWith('on')) element.removeAttributeNode(attribute)
      else if (namesPicture(address)) return false
    }
  }
  return true
}

const namesPicture = (value: string) => /data:\s*image/i.test(value)

function safePicture(address: string): boolean {
  const data = /^data:image\/(?:png|jpe?g);base64,/i.exec(address)
  if (!data) return false
  const bytes = Uint8Array.from(atob(address.slice(data[0].length)), (c) => c.charCodeAt(0))
  return rasterType(bytes.buffer) !== null
}

function pixels(value: string | null): number | null {
  const length = /^\s*\+?(\d+\.?\d*(?:e[+-]?\d+)?|\.\d+(?:e[+-]?\d+)?)\s*([a-z]*)\s*$/i.exec(value ?? '')
  const unit = length && PIXELS_PER_UNIT[length[2].toLowerCase()]
  return length && unit ? Number(length[1]) * unit : null
}

function setSize(root: Element): { width: number; height: number } | null {
  const box = root.getAttribute('viewBox')
  const [, , across, down] = (box ?? '')
    .trim()
    .split(/[\s,]+/)
    .map(Number)
  if (box !== null && !(across > 0 && down > 0 && Number.isFinite(across / down))) return null
  let width = pixels(root.getAttribute('width'))
  let height = pixels(root.getAttribute('height'))
  if (box === null) {
    width ??= 300
    height ??= 150
    root.setAttribute('viewBox', `0 0 ${width} ${height}`)
  } else if (width === null && height === null) {
    const scale = UNSIZED_SIDE / Math.max(across, down)
    width = Math.max(1, across * scale)
    height = Math.max(1, down * scale)
  } else {
    width ??= ((height ?? 0) * across) / down
    height ??= (width * down) / across
  }
  if (!(width > 0 && height > 0 && width <= MAX_SIDE && height <= MAX_SIDE && width * height <= MAX_PIXELS)) return null
  root.setAttribute('width', String(width))
  root.setAttribute('height', String(height))
  return { width, height }
}

function base64(bytes: Uint8Array): string {
  const parts: string[] = []
  for (let at = 0; at < bytes.length; at += 0x8000) parts.push(String.fromCharCode(...bytes.subarray(at, at + 0x8000)))
  return btoa(parts.join(''))
}
