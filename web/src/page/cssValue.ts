import { isMark, isSpace, nameOf, type Token, writtenToken, writtenTokens } from './cssTokens'

const MAX_VALUE = 1200
const MAX_NUMBER = 100_000
const MAX_REPEAT = 199
const MAX_LEVELS = 64
const FROM_ATTRIBUTE = 100

const FUNCTIONS = new Set(
  `rgb rgba hsl hsla hwb lab lch oklab oklch color color-mix light-dark var calc min max clamp
  linear-gradient radial-gradient conic-gradient repeating-linear-gradient repeating-radial-gradient
  repeating-conic-gradient translate translatex translatey translatez translate3d scale scalex scaley
  rotate rotatex rotatey rotatez rotate3d skew skewx skewy matrix perspective cubic-bezier steps repeat minmax
  fit-content env round abs linear counter counters attr circle ellipse inset polygon`.split(/\s+/),
)
const UNIT = /^(?:%|(?!e$)[a-z]{1,5})?$/i
const HEX = /^[\da-f]{3,8}$/i
const PLAIN_MARKS = '(),[]/*+-'

export const isKnownCall = (token: Token): boolean => token.kind === 'call' && FUNCTIONS.has(token.value.toLowerCase())

export const isPlainNumber = (token: Token): boolean =>
  token.kind === 'number' && Math.abs(token.value) <= MAX_NUMBER && UNIT.test(token.unit)

function isBalanced(tokens: readonly Token[]): boolean {
  const waits: string[] = []
  for (const token of tokens) {
    if (token.kind === 'call' || isMark(token, '(')) waits.push(')')
    else if (isMark(token, '[')) waits.push(']')
    else if (isMark(token, ')]') && waits.pop() !== writtenToken(token)) return false
  }
  return waits.length === 0
}

function repeats(tokens: readonly Token[], call: number): number | null {
  const first = tokens[call + (isSpace(tokens[call + 1]) ? 2 : 1)]
  if (/^auto-fi(?:ll|t)$/.test(nameOf(first))) return 1
  if (first?.kind !== 'number' || first.unit !== '' || !Number.isInteger(first.value)) return null
  return first.value >= 1 && first.value <= MAX_REPEAT ? first.value : null
}

export function writtenValue(tokens: readonly Token[], isAllowed?: (token: Token) => boolean): string | null {
  if (tokens.length === 0 || tokens.every(isSpace) || tokens.length > MAX_VALUE || !isBalanced(tokens)) return null
  const isPlain = (token: Token, at: number) => {
    if (isAllowed?.(token) || isSpace(token) || token.kind === 'text' || token.kind === 'name') return true
    if (token.kind === 'number') return isPlainNumber(token)
    if (token.kind === 'hash') return HEX.test(token.value)
    if (!isKnownCall(token)) return isMark(token, PLAIN_MARKS)
    return token.kind !== 'call' || token.value.toLowerCase() !== 'repeat' || repeats(tokens, at) !== null
  }
  if (!tokens.every(isPlain)) return null
  const css = writtenTokens(tokens)
  return css.length > MAX_VALUE ? null : css
}

export function sharedNames(tokens: readonly Token[]): string[] {
  return tokens.flatMap((token, at) => {
    if (token.kind !== 'call' || token.value.toLowerCase() !== 'var') return []
    const name = tokens[at + (isSpace(tokens[at + 1]) ? 2 : 1)]
    return name?.kind === 'name' ? [name.value] : []
  })
}

export function grownSize(tokens: readonly Token[], sizeOf: (name: string) => number): number {
  const times = [1]
  let size = 0
  for (const [at, token] of tokens.entries()) {
    const now = times[times.length - 1]
    size += writtenToken(token).length * now
    if (token.kind === 'call') {
      const name = token.value.toLowerCase()
      if (name === 'var') for (const shared of sharedNames(tokens.slice(at, at + 3))) size += sizeOf(shared) * now
      if (name === 'attr') size += FROM_ATTRIBUTE * now
      times.push(now * (name === 'counters' ? MAX_LEVELS : name === 'repeat' ? (repeats(tokens, at) ?? 1) : 1))
    } else if (isMark(token, '([')) times.push(now)
    else if (isMark(token, ')]') && times.length > 1) times.pop()
  }
  return size
}
