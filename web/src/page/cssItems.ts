import { cssTokens, isMark, isSpace, nameOf, type Token, trimmed } from './cssTokens'

export type Item = { head: Token[]; body: Item[] | null }
export type ReadCss = { items: Item[]; count: number }

const CLOSES: Record<string, string> = { '(': ')', '[': ']', '{': '}' }

export function readCss(css: string, maxItems: number, maxNesting: number): ReadCss | null {
  const items: Item[] = []
  const open = [items]
  const waits: string[] = []
  let head: Token[] = []
  let count = 0
  const add = (body: Item[] | null) => {
    const clean = trimmed(head)
    head = []
    if (!body && (clean.length === 0 || (clean.length === 1 && isSpace(clean[0])))) return
    open[open.length - 1].push({ head: clean, body })
    count++
  }
  for (const token of cssTokens(css).tokens) {
    const mark = token.kind === 'mark' ? token.value : ''
    if (token.kind === 'call') waits.push(')')
    else if (mark === '(' || mark === '[' || (mark === '{' && waits.length > 0)) waits.push(CLOSES[mark])
    else if (mark !== '' && mark === waits.at(-1)) waits.pop()
    else if (waits.length === 0 && mark === '{') {
      const body: Item[] = []
      add(body)
      if (open.push(body) > maxNesting) return null
      continue
    } else if (waits.length === 0 && (mark === ';' || mark === '}')) {
      add(null)
      if (mark === '}' && open.length > 1) open.pop()
      if (count > maxItems) return null
      continue
    }
    head.push(token)
  }
  add(null)
  return count > maxItems ? null : { items, count }
}

export type Declared = { name: string; value: Token[]; important: boolean }

export function declared(head: readonly Token[]): Declared | null {
  const colon = isSpace(head[1]) ? 2 : 1
  if (head[0]?.kind !== 'name' || !isMark(head[colon], ':')) return null
  const written = head[0].value
  const name = written.startsWith('--') ? written : written.toLowerCase()
  const value = trimmed(head.slice(colon + 1))
  const mark = isSpace(value.at(-2)) ? -3 : -2
  if (nameOf(value.at(-1)) !== 'important' || !isMark(value.at(mark), '!')) return { name, value, important: false }
  return { name, value: trimmed(value.slice(0, mark)), important: true }
}
