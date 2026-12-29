const NOTES = [
  ['<?', '?>'],
  ['<!--', '-->'],
  ['<![CDATA[', ']]>'],
  ['<!DOCTYPE', '>'],
] as const
const ROOT = '<svg'
const BEFORE_ROOT = NOTES.filter(([opening]) => opening !== '<![CDATA[')
const OPENINGS = [ROOT, ...BEFORE_ROOT.map(([opening]) => opening)]
const MAX_OPENING = 4000
const [NEWLINE, QUOTE, APOSTROPHE, SLASH, LESS_THAN, EQUALS, GREATER_THAN] = [10, 34, 39, 47, 60, 61, 62]
const INDENTED = /^(?: {4}| {0,3}\t)/
const STARTS_NAME = /[A-Za-z_]/
const WORDS = new Set(['text', 'tspan', 'textPath', 'title', 'desc', 'style', 'script', 'metadata', 'foreignObject'])

const isSpace = (code: number) => code === 32 || (code >= 9 && code <= 13)
const isQuote = (code: number) => code === QUOTE || code === APOSTROPHE
const endsName = (code: number) =>
  isSpace(code) || isQuote(code) || code === SLASH || (code >= LESS_THAN && code <= GREATER_THAN)

function skipSpace(text: string, from: number): number {
  let at = from
  while (at < text.length && isSpace(text.charCodeAt(at))) at++
  return at
}

export type Root = { at: number; root: 'svg' | 'other' | 'unknown' }

export function rootOf(text: string, from = 0, inMarkdown = false): Root {
  const limit = from + MAX_OPENING
  let before = from
  for (;;) {
    const at = skipSpace(text, before)
    const newline = text.lastIndexOf('\n', at - 1)
    const indented = newline >= before && INDENTED.test(text.slice(newline + 1, at))
    if (at > limit || (inMarkdown && indented)) return { at, root: 'other' }
    const after = at + ROOT.length
    if (text.startsWith(ROOT, at) && after < text.length) {
      const code = text.charCodeAt(after)
      return { at, root: isSpace(code) || code === GREATER_THAN || code === SLASH ? 'svg' : 'other' }
    }
    const note = BEFORE_ROOT.find(([opening]) => text.startsWith(opening, at))
    if (!note) {
      const rest = text.slice(at, at + MAX_OPENING)
      return { at, root: OPENINGS.some((opening) => opening.startsWith(rest)) ? 'unknown' : 'other' }
    }
    const end = text.slice(at, limit).indexOf(note[1], note[0].length)
    if (end < 0) return { at: Math.min(text.length, limit), root: text.length > limit ? 'other' : 'unknown' }
    before = at + end + note[1].length
  }
}

export type Opening = { end: number; state: 'whole' | 'cut' | 'wrong'; attributes: number; emptyLineAt: number }

export function openingOf(text: string, from: number): Opening {
  const limit = Math.min(text.length, from + MAX_OPENING)
  let attributes = 0
  let expects: 'name' | 'more name' | 'equals' | 'value' = 'name'
  let quote = 0
  let hasLess = false
  let lineEnd = -1
  let emptyLineAt = -1
  const cutAt = (end: number): Opening => ({ end, state: 'cut', attributes, emptyLineAt })
  const wrongAt = (end: number): Opening =>
    emptyLineAt < 0 ? { end, state: 'wrong', attributes, emptyLineAt } : cutAt(emptyLineAt)
  for (let at = from + ROOT.length; at < limit; at++) {
    const code = text.charCodeAt(at)
    if (code === NEWLINE) {
      if (lineEnd >= 0) {
        if (!quote || hasLess) return cutAt(emptyLineAt < 0 ? lineEnd : emptyLineAt)
        if (emptyLineAt < 0) emptyLineAt = lineEnd
      }
      lineEnd = at
    } else if (!isSpace(code)) lineEnd = -1
    if (quote) {
      if (code === quote) quote = 0
      else if (code === LESS_THAN) {
        if (emptyLineAt >= 0) return cutAt(emptyLineAt)
        hasLess = true
      }
    } else if (isSpace(code)) {
      if (expects === 'more name') expects = 'equals'
    } else if (expects === 'name') {
      if (code === GREATER_THAN) return { end: at + 1, state: 'whole', attributes, emptyLineAt }
      if (endsName(code)) return wrongAt(at)
      expects = 'more name'
    } else if (expects === 'value') {
      if (!isQuote(code)) return wrongAt(at)
      quote = code
      hasLess = false
      attributes++
      expects = 'name'
    } else if (code === EQUALS) expects = 'value'
    else if (expects === 'equals' || endsName(code)) return wrongAt(at)
  }
  return limit === text.length ? cutAt(limit) : wrongAt(limit)
}

type Token = {
  from: number
  closing: string | null
  quote: number
  hasLess: boolean
  lineEnd: number
  emptyLineAt: number
}

function tokenAt(text: string, from: number): Token | 'words' | 'unknown' {
  const token = { from, closing: null, quote: 0, hasLess: false, lineEnd: -1, emptyLineAt: -1 }
  const note = NOTES.find(([opening]) => text.startsWith(opening, from))
  if (note) return { ...token, closing: note[1] }
  const start = text.slice(from, from + '<![CDATA['.length)
  if (start === '</' || NOTES.some(([opening]) => opening.startsWith(start))) return 'unknown'
  return STARTS_NAME.test(start[start[1] === '/' ? 2 : 1]) ? token : 'words'
}

export type Tag = { name: string; step: 1 | 0 | -1 }

function readToken(text: string, token: Token, from: number): { at: number; end: 'whole' | 'cut' | 'blank' } {
  if (token.closing) {
    const end = text.indexOf(token.closing, Math.max(from, token.from + 2))
    if (end >= 0) return { at: end + token.closing.length, end: 'whole' }
    return { at: Math.max(from, text.length - token.closing.length + 1), end: 'cut' }
  }
  for (let at = Math.max(from, token.from + 1); at < text.length; at++) {
    const code = text.charCodeAt(at)
    if (code === NEWLINE) {
      if (token.lineEnd >= 0) {
        if (token.emptyLineAt < 0) token.emptyLineAt = token.lineEnd
        if (!token.quote || token.hasLess) return { at: token.emptyLineAt, end: 'blank' }
      }
      token.lineEnd = at
    } else if (!isSpace(code)) token.lineEnd = -1
    if (token.quote) {
      if (code === token.quote) token.quote = 0
      else if (code === LESS_THAN) {
        if (token.emptyLineAt >= 0) return { at: token.emptyLineAt, end: 'blank' }
        token.hasLess = true
      }
    } else if (isQuote(code)) {
      token.quote = code
      token.hasLess = false
    } else if (code === LESS_THAN) return { at, end: 'whole' }
    else if (code === GREATER_THAN) return { at: at + 1, end: 'whole' }
  }
  return { at: text.length, end: 'cut' }
}

function tagOf(text: string, token: Token, end: number): Tag | null {
  if (token.closing || text.charCodeAt(end - 1) !== GREATER_THAN) return null
  const closes = text.charCodeAt(token.from + 1) === SLASH
  const start = token.from + (closes ? 2 : 1)
  let at = start
  while (!endsName(text.charCodeAt(at))) at++
  return { name: text.slice(start, at), step: closes ? -1 : text.charCodeAt(end - 2) === SLASH ? 0 : 1 }
}

export function tagAt(text: string, from: number): { tag: Tag | null; end: number } | null {
  const token = tokenAt(text, from)
  if (token === 'unknown') return null
  if (token === 'words') return { tag: null, end: from + 1 }
  const { at, end } = readToken(text, token, from)
  return end === 'whole' ? { tag: tagOf(text, token, at), end: at } : null
}

export type Found = {
  state: 'closed' | 'open' | 'unknown' | 'text'
  end: number
  unfinished: boolean
  readFurther: boolean
}

export interface SvgScan {
  read: (text: string) => Found
  cutAt: (text: string) => number
  charactersRead: () => number
}

export function svgScan(from: number): SvgScan {
  let known: Found | null = null
  let opened = false
  let hasAttributes = false
  let token: Token | null = null
  let at = from
  let written = from
  let closedAt = -1
  let depth = 1
  let words = 0
  let wordsFrom = 0
  let draws = false
  let emptyLineAt = -1
  let charactersRead = 0

  const ends = (state: Found['state'], end: number): Found => {
    known = { state, end, unfinished: false, readFurther: end === emptyLineAt }
    return known
  }
  const unfinished = (text: string, isDrawing: boolean): Found => ({
    state: isDrawing ? 'open' : 'unknown',
    end: text.length,
    unfinished: true,
    readFurther: false,
  })

  const open = (text: string): Found | null => {
    const root = rootOf(text, from, true)
    charactersRead += root.at - from
    if (root.root === 'unknown') return unfinished(text, false)
    if (root.root === 'other') return ends('text', Math.max(root.at, from + 1))
    written = root.at
    const opening = openingOf(text, root.at)
    charactersRead += opening.end - root.at
    hasAttributes = opening.attributes > 0
    if (opening.state === 'wrong') return ends('text', opening.end)
    if (opening.state === 'cut')
      return opening.end < text.length
        ? ends(hasAttributes ? 'open' : 'text', opening.end)
        : unfinished(text, hasAttributes)
    opened = true
    emptyLineAt = opening.emptyLineAt
    at = opening.end
    written = at
    return null
  }

  const afterClosing = (text: string): Found => {
    while (text[at] === ' ' || text[at] === '\t') at++
    if (!draws || (at < text.length && text[at] !== '\n')) return ends('text', at)
    const closed = { state: 'closed', end: closedAt, unfinished: false, readFurther: false } as const
    if (at < text.length) known = closed
    return closed
  }

  const count = ({ name, step }: Tag) => {
    if (step >= 0) draws = true
    if (WORDS.has(name)) {
      if (words === 0) wordsFrom = at
      words = Math.max(0, words + step)
    }
    if (name === 'svg') depth += step
    if (depth === 0) closedAt = at
  }

  const step = (text: string): Found | null => {
    if (closedAt >= 0) return afterClosing(text)
    if (!token) {
      const next = words > 0 ? text.indexOf('<', at) : skipSpace(text, at)
      at = next < 0 ? text.length : next
      if (at === text.length) return unfinished(text, draws || hasAttributes)
      const begun = text[at] === '<' ? tokenAt(text, at) : 'words'
      if (begun === 'unknown') return unfinished(text, draws || hasAttributes)
      if (begun === 'words') {
        if (words > 0) {
          at++
          return null
        }
        if (emptyLineAt >= 0) return ends('open', emptyLineAt)
        const isDrawing = draws && text.slice(written, at).includes('\n')
        return ends(isDrawing ? 'open' : 'text', isDrawing ? written : at)
      }
      token = begun
    }
    const read = readToken(text, token, at)
    at = read.at
    const isDrawing = draws || hasAttributes || !token.closing
    if (read.end === 'cut') return unfinished(text, isDrawing)
    if (emptyLineAt < 0) emptyLineAt = token.emptyLineAt
    if (read.end === 'blank') return ends('open', emptyLineAt)
    const tag = tagOf(text, token, at)
    token = null
    written = at
    if (tag) count(tag)
    return null
  }

  return {
    read: (text) => {
      if (known) return known
      const early = opened ? null : open(text)
      if (early) return early
      const began = at
      let found = step(text)
      while (!found) found = step(text)
      charactersRead += Math.max(0, at - began)
      return found
    },
    cutAt: (text) => {
      if (emptyLineAt >= 0) return emptyLineAt
      let lineEnd = -1
      for (let i = words > 0 ? wordsFrom : written; i < text.length; i++) {
        const code = text.charCodeAt(i)
        if (code === NEWLINE) {
          if (lineEnd >= 0) return lineEnd
          lineEnd = i
        } else if (!isSpace(code)) lineEnd = -1
      }
      return text.length
    },
    charactersRead: () => charactersRead,
  }
}
