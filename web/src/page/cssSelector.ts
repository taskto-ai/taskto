import { isMark, isSpace, nameOf, openingBy, partsOf, type Token, trimmed, writtenName, writtenText } from './cssTokens'

export type Kind = 'tag' | 'class' | 'id'

export interface PageShape {
  elements: number
  depth: number
  siblings: number
  letters: number
  lines: () => number
  count: (kind: Kind, name: string) => number
  within: (kind: Kind, name: string) => number
}

export interface Selector {
  text: string
  source: string
  weight: number
  candidates: number
  reach: number
}

export const TEXT_ATTRIBUTE = /^(?:class|id|for|name|title|lang|role|alt|aria-[a-z]+|data-[a-z\d-]+)$/
const MAX_TOKENS = 1000
const MAX_TEXT = 1000
const MAX_COMPOUNDS = 10
const MAX_INSIDE = 4
const COUNTING = 4
const PSEUDO = new Set(
  `root before after first-child last-child only-child empty hover active focus
  focus-visible focus-within link any-link visited first-letter first-line marker selection open checked`.split(/\s+/),
)
const OF_TYPE = new Set(['first-of-type', 'last-of-type', 'only-of-type'])
const LISTS = new Set(['not', 'is', 'where'])
const COUNTS = new Set(['nth-child', 'nth-last-child', 'nth-of-type', 'nth-last-of-type'])
const DRAWN = new Set(['input', 'select', 'textarea', 'form', 'dialog'])
const FORMULA = /^(?:even|odd|[+-]?\d{1,6}|[+-]?\d{0,6}n(?:[+-]\d{1,6})?)$/i
const LANGUAGE = /^[a-z\d-]{1,20}$/i

type Part = { text: string; source: string; weight: number; candidates: number; reach: number; length: number }

const ANY = { candidates: Infinity, reach: Infinity }

function attribute(tokens: readonly Token[]): Part | null {
  const inside = trimmed(tokens.slice(1)).filter((token) => !isSpace(token))
  const name = inside[0]
  if (name?.kind !== 'name') return null
  const written = writtenName(name.value)
  const part = (text: string, source = text, weight = 2) => ({ text, source, weight, ...ANY, length: 0 })
  if (inside.length === 1)
    return written.toLowerCase() === 'checked' ? part('[data-checked]', '[checked]') : part(`[${written}]`)
  const isExact = isMark(inside[1], '=')
  if (!isExact && !(isMark(inside[1], '~|^$*') && isMark(inside[2], '='))) return null
  const [value, flag, more] = inside.slice(isExact ? 2 : 3)
  if (value?.kind !== 'text' && value?.kind !== 'name') return null
  if (more || (flag && !/^[is]$/.test(nameOf(flag)))) return null
  if (!isExact && !TEXT_ATTRIBUTE.test(written.toLowerCase())) return null
  const mark = !isExact && inside[1].kind === 'mark' ? inside[1].value : ''
  const text = `[${written}${mark}=${writtenText(value.value)}${flag ? ` ${nameOf(flag)}` : ''}]`
  return part(text, text, isExact ? 2 : 2 + value.value.length)
}

function formula(tokens: readonly Token[]): string | null {
  let text = ''
  for (const token of tokens) {
    if (token.kind === 'number') text += token.written + token.unit
    else if (token.kind === 'name' || isMark(token, '+-')) text += 'value' in token ? token.value : ''
    else if (!isSpace(token)) return null
  }
  return FORMULA.test(text) ? text : null
}

class SelectorReader {
  private at = 0
  private readonly tokens: readonly Token[]
  private readonly page: PageShape
  private readonly inside: number

  constructor(tokens: readonly Token[], page: PageShape, inside: number) {
    this.tokens = tokens
    this.page = page
    this.inside = inside
  }

  private enclosed(): Token[] | null {
    let open = 0
    for (let end = this.at; end < this.tokens.length; end++) {
      open = openingBy(this.tokens[end], open)
      if (open > 0) continue
      const found = this.tokens.slice(this.at, end)
      this.at = end + 1
      return found
    }
    return null
  }

  private simple(isFirst: boolean): Part | null {
    const token = this.tokens[this.at]
    const next = this.tokens[this.at + 1]
    const part = (text: string, kind: Kind, name: string, source = text) => ({
      text,
      source,
      weight: 1,
      candidates: this.page.count(kind, name),
      reach: this.page.within(kind, name),
      length: 0,
    })
    if (token.kind === 'name' || isMark(token, '*')) {
      if (!isFirst) return null
      this.at++
      if (token.kind !== 'name') return { text: '*', source: '*', weight: 1, ...ANY, length: 0 }
      const tag = writtenName(token.value)
      const isDrawn = DRAWN.has(token.value.toLowerCase())
      const drawn = isDrawn ? `x-${token.value.toLowerCase()}` : token.value
      return part(isDrawn ? drawn : tag, 'tag', drawn.toLowerCase(), tag)
    }
    if (token.kind === 'hash') {
      this.at++
      return part(`#${writtenName(token.value)}`, 'id', token.value)
    }
    if (isMark(token, '.') && next?.kind === 'name') {
      this.at += 2
      return part(`.${writtenName(next.value)}`, 'class', next.value)
    }
    if (isMark(token, '[')) {
      const inside = this.enclosed()
      return inside && attribute(inside)
    }
    return isMark(token, ':') ? this.pseudo() : null
  }

  private pseudo(): Part | null {
    const isElement = isMark(this.tokens[++this.at], ':')
    if (isElement) this.at++
    const token = this.tokens[this.at]
    const mark = isElement ? '::' : ':'
    const part = (text: string, weight = 1, source = text) => ({
      text,
      source,
      weight,
      ...ANY,
      length: 0,
    })
    if (token?.kind === 'name') {
      const name = token.value.toLowerCase()
      this.at++
      if (!isElement && OF_TYPE.has(name)) return part(mark + name, this.page.siblings)
      if (!PSEUDO.has(name)) return null
      if (name === 'checked') return part('[data-checked]', 1, '[checked]')
      return part(mark + name, 1, name === 'before' || name === 'after' ? '' : mark + name)
    }
    if (token?.kind !== 'call' || isElement) return null
    const name = token.value.toLowerCase()
    const inside = this.enclosed()?.slice(1)
    if (!inside) return null
    if (COUNTS.has(name)) {
      const text = formula(inside)
      return text ? part(`:${name}(${text})`, name.endsWith('of-type') ? this.page.siblings : COUNTING) : null
    }
    if (name === 'lang' || name === 'dir') {
      const [value, more] = trimmed(inside)
      return !more && LANGUAGE.test(nameOf(value)) ? part(`:${name}(${nameOf(value)})`, COUNTING) : null
    }
    if (!LISTS.has(name) || this.inside >= MAX_INSIDE) return null
    const list = partsOf(inside).map((one) => new SelectorReader(one, this.page, this.inside + 1).read())
    if (!list.every((one) => one !== null)) return null
    return {
      text: `:${name}(${list.map(({ text }) => text).join(',')})`,
      source: `:${name}(${list.map(({ source }) => source || '*').join(',')})`,
      weight: list.reduce((sum, { weight }) => sum + weight, 1),
      ...ANY,
      length: list.reduce((sum, { length }) => sum + length, 0),
    }
  }

  private combinator(): string | null {
    const hadSpace = isSpace(this.tokens[this.at])
    if (hadSpace) this.at++
    const token = this.tokens[this.at]
    if (!token || !isMark(token, '>+~')) return hadSpace ? ' ' : null
    this.at++
    if (isSpace(this.tokens[this.at])) this.at++
    return token.kind === 'mark' ? token.value : null
  }

  private compound(): Part | null {
    const { elements } = this.page
    const all: Part = { text: '', source: '', weight: 0, candidates: elements, reach: elements, length: 1 }
    while (this.at < this.tokens.length && !isSpace(this.tokens[this.at]) && !isMark(this.tokens[this.at], '>+~')) {
      const part = this.simple(all.text === '')
      if (!part) return null
      all.text += part.text
      all.source += part.source
      all.weight += part.weight
      all.length += part.length
      all.candidates = Math.min(all.candidates, part.candidates)
      all.reach = Math.min(all.reach, part.reach)
    }
    return all.text === '' ? null : all
  }

  read(): Part | null {
    if (this.tokens.length > MAX_TOKENS) return null
    const all: Part = { text: '', source: '', weight: 0, candidates: 0, reach: 0, length: 0 }
    let far = 0
    let walk = 1
    for (;;) {
      const part = this.compound()
      if (!part) return null
      all.text += part.text
      all.source += part.source || '*'
      all.weight += part.weight
      all.length += part.length
      all.candidates = part.candidates
      all.reach = part.reach
      if (all.length > MAX_COMPOUNDS || all.text.length > MAX_TEXT) return null
      if (this.at >= this.tokens.length) break
      const combinator = this.combinator()
      if (!combinator || this.at >= this.tokens.length) return null
      const written = combinator === ' ' ? ' ' : ` ${combinator} `
      all.text += written
      all.source += written
      if (combinator === ' ') far++
      if (combinator === '~') walk *= this.page.siblings
    }
    all.weight *= (1 + far * this.page.depth) * walk
    return all
  }
}

export function readSelector(tokens: readonly Token[], page: PageShape): Selector | null {
  return new SelectorReader(tokens, page, 0).read()
}
