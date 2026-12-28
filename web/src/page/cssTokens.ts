export type Token =
  | { kind: 'space' | 'bad' }
  | { kind: 'text' | 'name' | 'call' | 'at' | 'hash' | 'url' | 'mark'; value: string }
  | { kind: 'number'; value: number; written: string; unit: string }

const SPACE: Token = { kind: 'space' }
const BAD: Token = { kind: 'bad' }
const NEW_LINE = /^[\n\r\f]$/
const BLANK = /^[\t\n\r\f ]$/
const DIGIT = /^\d$/
const HEX = /^[\da-f]$/i
const NAME_START = /^[a-z_\u0080-\uffff]$/i
const NAME_PART = /^[\w\u0080-\uffff-]$/
const UNPRINTED = /^\p{Cc}$/u
const MAX_ESCAPE = 6

class Reader {
  steps = 0
  private at = 0
  private readonly css: string

  constructor(css: string) {
    this.css = css.replace(/\0/g, '\ufffd')
  }

  private peek(ahead = 0): string {
    this.steps++
    return this.css.charAt(this.at + ahead)
  }

  private take(): string {
    const char = this.peek()
    this.at++
    return char
  }

  private escapes(ahead = 0): boolean {
    const next = this.peek(ahead + 1)
    return this.peek(ahead) === '\\' && next !== '' && !NEW_LINE.test(next)
  }

  private startsName(): boolean {
    const first = this.peek()
    if (first !== '-') return NAME_START.test(first) || this.escapes()
    const second = this.peek(1)
    return second === '-' || NAME_START.test(second) || this.escapes(1)
  }

  private startsNumber(): boolean {
    const ahead = /^[+-]$/.test(this.peek()) ? 1 : 0
    return DIGIT.test(this.peek(ahead)) || (this.peek(ahead) === '.' && DIGIT.test(this.peek(ahead + 1)))
  }

  private escaped(): string {
    this.take()
    if (!HEX.test(this.peek())) {
      const char = this.take()
      return /^[\ud800-\udbff]$/.test(char) ? char + this.take() : char
    }
    let digits = ''
    while (digits.length < MAX_ESCAPE && HEX.test(this.peek())) digits += this.take()
    if (this.peek() === '\r' && this.peek(1) === '\n') this.take()
    if (BLANK.test(this.peek())) this.take()
    const code = Number.parseInt(digits, 16)
    const isLetter = code > 0 && code <= 0x10ffff && (code < 0xd800 || code > 0xdfff)
    return isLetter ? String.fromCodePoint(code) : '\ufffd'
  }

  private name(): string {
    let name = ''
    for (;;) {
      if (NAME_PART.test(this.peek())) name += this.take()
      else if (this.escapes()) name += this.escaped()
      else return name
    }
  }

  private digits(): string {
    let digits = ''
    while (DIGIT.test(this.peek())) digits += this.take()
    return digits
  }

  private number(): Token {
    let written = /^[+-]$/.test(this.peek()) ? this.take() : ''
    written += this.digits()
    if (this.peek() === '.' && DIGIT.test(this.peek(1))) written += this.take() + this.digits()
    const signed = /^[+-]$/.test(this.peek(1)) ? 1 : 0
    if (/^e$/i.test(this.peek()) && DIGIT.test(this.peek(1 + signed))) {
      written += this.take() + (signed ? this.take() : '')
      written = String(Number(written + this.digits()))
    }
    const unit = this.peek() === '%' ? this.take() : this.startsName() ? this.name() : ''
    return { kind: 'number', value: Number(written), written, unit }
  }

  private text(): Token {
    const quote = this.take()
    let value = ''
    for (;;) {
      const char = this.peek()
      if (char === '' || NEW_LINE.test(char)) return BAD
      if (char === quote) {
        this.take()
        return { kind: 'text', value }
      }
      if (this.escapes()) value += this.escaped()
      else if (char === '\\') {
        this.take()
        if (this.take() === '\r' && this.peek() === '\n') this.take()
      } else value += this.take()
    }
  }

  private address(): Token {
    let value = ''
    let isGood = true
    let hasEnded = false
    for (;;) {
      const char = this.peek()
      if (char === '' || char === ')') {
        this.take()
        return isGood ? { kind: 'url', value } : BAD
      }
      if (BLANK.test(char)) {
        hasEnded = value !== ''
        this.take()
        continue
      }
      if (hasEnded || UNPRINTED.test(char) || /^["'(]$/.test(char)) isGood = false
      if (this.escapes()) value += this.escaped()
      else {
        if (char === '\\') isGood = false
        value += this.take()
      }
    }
  }

  private named(): Token {
    const value = this.name()
    if (this.peek() !== '(') return { kind: 'name', value }
    this.take()
    if (value.toLowerCase() !== 'url') return { kind: 'call', value }
    let hasSpace = false
    while (BLANK.test(this.peek())) {
      hasSpace = true
      this.take()
    }
    return /^["']$/.test(this.peek()) || (this.peek() === '' && hasSpace) ? { kind: 'call', value } : this.address()
  }

  private skipComment() {
    this.at += 2
    while (this.peek() !== '' && !(this.peek() === '*' && this.peek(1) === '/')) this.take()
    this.at += 2
  }

  next(): Token | null {
    while (this.peek() === '/' && this.peek(1) === '*') this.skipComment()
    const char = this.peek()
    if (char === '') return null
    if (BLANK.test(char)) {
      while (BLANK.test(this.peek())) this.take()
      return SPACE
    }
    if (char === '"' || char === "'") return this.text()
    if (this.startsNumber()) return this.number()
    for (const mark of ['<!--', '-->'])
      if (char === mark[0] && Array.from(mark).every((one, ahead) => this.peek(ahead) === one)) {
        this.at += mark.length
        return SPACE
      }
    if (this.startsName()) return this.named()
    this.take()
    if (char === '#' && (NAME_PART.test(this.peek()) || this.escapes())) return { kind: 'hash', value: this.name() }
    if (char === '@' && this.startsName()) return { kind: 'at', value: this.name() }
    return { kind: 'mark', value: char }
  }
}

export function cssTokens(css: string): { tokens: Token[]; steps: number } {
  const reader = new Reader(css)
  const tokens: Token[] = []
  for (let token = reader.next(); token; token = reader.next())
    if (token !== SPACE || tokens.at(-1) !== SPACE) tokens.push(token)
  return { tokens, steps: reader.steps }
}

export const isMark = (token: Token | undefined, marks: string): boolean =>
  token?.kind === 'mark' && marks.includes(token.value)

export const isSpace = (token: Token | undefined): boolean => token?.kind === 'space'

export const nameOf = (token: Token | undefined): string => (token?.kind === 'name' ? token.value.toLowerCase() : '')

export function trimmed(tokens: readonly Token[]): Token[] {
  const start = isSpace(tokens[0]) ? 1 : 0
  return tokens.slice(start, tokens.length > start && isSpace(tokens.at(-1)) ? -1 : undefined)
}

export function openingBy(token: Token, open: number): number {
  if (token.kind === 'call' || isMark(token, '([')) return open + 1
  return isMark(token, ')]') ? open - 1 : open
}

export function partsOf(tokens: readonly Token[]): Token[][] {
  const parts: Token[][] = [[]]
  let open = 0
  for (const token of tokens) {
    open = openingBy(token, open)
    if (open === 0 && isMark(token, ',')) parts.push([])
    else parts[parts.length - 1].push(token)
  }
  return parts.map(trimmed)
}

const asCode = (char: string) => `\\${(char.codePointAt(0) ?? 0).toString(16)} `

export function writtenText(value: string): string {
  return `"${value.replace(/["\\<>*\p{Cc}]/gu, asCode)}"`
}

export function writtenName(name: string): string {
  const start = /^-?\d|^-$/.exec(name)?.[0].length ?? 0
  return Array.from(name, (char, at) => (at === start - 1 || !/^[\w-]$/.test(char) ? asCode(char) : char)).join('')
}

export function writtenToken(token: Token): string {
  switch (token.kind) {
    case 'space':
      return ' '
    case 'bad':
    case 'url':
      return ''
    case 'text':
      return writtenText(token.value)
    case 'name':
      return writtenName(token.value)
    case 'call':
      return `${writtenName(token.value)}(`
    case 'at':
      return `@${writtenName(token.value)}`
    case 'hash':
      return `#${/^[\w-]+$/.test(token.value) ? token.value : writtenName(token.value)}`
    case 'number':
      return token.written + (token.unit === '%' ? '%' : writtenName(token.unit))
    case 'mark':
      return token.value
  }
}

const touches = (before: Token | undefined, after: Token): boolean =>
  !before || before.kind === 'call' || isSpace(before) || isMark(before, '([,:.') || isMark(after, ')],:.')

export function writtenTokens(tokens: readonly Token[]): string {
  let css = ''
  let before: Token | undefined
  for (const token of trimmed(tokens)) {
    css += (isSpace(token) || touches(before, token) ? '' : ' ') + writtenToken(token)
    before = token
  }
  return css
}
