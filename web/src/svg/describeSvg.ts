import { setSize, withNamespaces } from './drawableSvg'
import { openingOf, rootOf, tagAt } from './svgText'

const MAX_LABEL = 100
const TITLE_WITHIN = 4000
const UNSHOWN = /[\p{Cc}\u200e\u200f\u202a-\u202e\u2066-\u2069]+/gu

export interface SvgDescription {
  label: string | null
  size: { width: number; height: number } | null
}

export function describeSvg(source: string): SvgDescription {
  const { at, root } = rootOf(source)
  const opening = root === 'svg' ? openingOf(source, at) : null
  if (opening?.state !== 'whole') return { label: null, size: null }
  const tag = read(withNamespaces(`${source.slice(at, opening.end - 1)}/>`))
  return {
    label: plain(titleIn(source, opening.end)) ?? plain(tag?.getAttribute('aria-label')),
    size: tag && setSize(tag),
  }
}

function read(markup: string): Element | null {
  const doc = new DOMParser().parseFromString(markup, 'image/svg+xml')
  return doc.getElementsByTagName('parsererror').length > 0 ? null : doc.documentElement
}

function plain(text: string | null | undefined): string | null {
  const words = text?.replace(/\s+/g, ' ').replace(UNSHOWN, '').trim()
  if (!words) return null
  const letters = Array.from(words)
  return letters.length > MAX_LABEL
    ? `${letters
        .slice(0, MAX_LABEL - 1)
        .join('')
        .trimEnd()}…`
    : words
}

function titleIn(source: string, from: number): string | null {
  const text = source.slice(from, from + TITLE_WITHIN)
  let depth = 0
  for (let at = text.indexOf('<'); at >= 0; at = text.indexOf('<', at)) {
    const found = tagAt(text, at)
    if (!found) return null
    at = found.end
    if (!found.tag) continue
    const { name, step } = found.tag
    if (step > 0 && depth === 0 && name === 'title') return textOf(text, at)
    depth += step
    if (depth < 0) return null
  }
  return null
}

function textOf(text: string, from: number): string | null {
  const end = text.indexOf('</title', from)
  return end < 0 ? null : (read(`<title>${text.slice(from, end)}</title>`)?.textContent ?? null)
}
