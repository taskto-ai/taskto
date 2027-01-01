import { createContext, Fragment, type MouseEvent, type ReactNode, useContext, useMemo } from 'react'
import { byPlace } from './byPlace'
import { isWebUrl, LinkCard, RemoteImage, RemoteMediaContext } from './linkpreview/RemotePreview'
import { ownCopy } from './ownCopy'

function isShownInHref(char: string): boolean {
  const code = char.codePointAt(0) ?? 0
  return code > 0x20 && (code < 0x7f || code > 0x9f)
}

export function safeHref(raw: string): string | null {
  const href = raw.trim()
  const bare = Array.from(href).filter(isShownInHref).join('')
  if (bare === '') return null
  const scheme = /^([a-z][a-z0-9+.-]*):/i.exec(bare)
  if (scheme && !/^(https?|mailto)$/i.test(scheme[1])) return null
  try {
    if (!['http:', 'https:', 'mailto:'].includes(new URL(href, 'https://taskto.invalid/').protocol)) return null
  } catch {
    return null
  }
  return href
}

const external = (href: string) => /^(https?:)?[\\/]{2}/i.test(href) || /^mailto:/i.test(href)

const MAX_DEPTH = 16

export type CodeFence = { kind: 'code'; text: string; lang?: string; closed?: boolean }

export type Block =
  | { kind: 'heading'; level: number; text: string }
  | { kind: 'paragraph'; text: string }
  | CodeFence
  | { kind: 'quote'; blocks: Block[] }
  | { kind: 'list'; ordered: boolean; start: number; items: Block[][] }
  | { kind: 'rule' }
  | { kind: 'table'; align: Align[]; head: string[]; rows: string[][] }

type Align = 'left' | 'center' | 'right' | undefined

const REFERENCE = /^ {0,3}\[[^\][\n]+\]:[ \t]*/
const FENCE = /^ {0,3}(`{3,})([^`]*)$|^ {0,3}(~{3,})([^\n]*)$/
const HEADING = /^ {0,3}(#{1,6})(?:[ \t]+(.*))?$/
const RULE = /^ {0,3}([-*_])(?:[ \t]*\1){2,}[ \t]*$/
const QUOTE = /^ {0,3}> ?/
const ITEM = /^( *)([-*+]|\d{1,9}[.)])([ \t]+|$)/
const TABLE_RULE = /^[ \t]*(?:\|[ \t]*)?:?-+:?[ \t]*(\|[ \t]*:?-+:?[ \t]*)*(?:\|[ \t]*)?$/
const CODE_INDENT = /^(?: {4}| {0,3}\t)/
const SETEXT = /^ {0,3}(=+|-+)[ \t]*$/
const MAX_TABLE_ROWS = 1000
const MAX_TABLE_COLUMNS = 64

function splitRow(line: string): string[] {
  let row = line.trim()
  if (row.startsWith('|')) row = row.slice(1)
  if (row.endsWith('|') && !row.endsWith('\\|')) row = row.slice(0, -1)
  const cells: string[] = []
  let cell = ''
  for (let i = 0; i < row.length; i++) {
    if (row[i] === '\\' && row[i + 1] === '|') {
      cell += '|'
      i++
    } else if (row[i] === '|') {
      cells.push(cell.trim())
      cell = ''
    } else {
      cell += row[i]
    }
  }
  cells.push(cell.trim())
  return cells.slice(0, MAX_TABLE_COLUMNS)
}

const tableAt = (lines: string[], i: number) =>
  lines[i].includes('|') &&
  i + 1 < lines.length &&
  TABLE_RULE.test(lines[i + 1]) &&
  splitRow(lines[i + 1]).length === splitRow(lines[i]).length

function referenceLine(line: string): boolean {
  const prefix = REFERENCE.exec(line)?.[0]
  if (!prefix || prefix.length === line.length) return false
  const target = `[x](${line.slice(prefix.length)})`
  return parseLink(target, 0)?.end === target.length
}

function without(text: string, ending: string): string {
  let end = text.length
  while (end > 0 && ending.includes(text[end - 1])) end--
  return text.slice(0, end)
}

function hardBreaks(text: string): string {
  const lines = text.split('\n')
  return lines.map((line, i) => (i < lines.length - 1 ? `${without(line, ' ')}  ` : line)).join('\n')
}

function headingText(written: string): string {
  const text = without(written, ' \t')
  const open = without(text, '#')
  return /[ \t]$/.test(open.slice(-1)) ? without(open, ' \t') : text
}

const blank = (line: string) => line.trim() === ''
const indentOf = (line: string) => line.length - line.replace(/^[ \t\r\v\f]+/, '').length
const startsBlock = (line: string) =>
  FENCE.test(line) || HEADING.test(line) || RULE.test(line) || QUOTE.test(line) || ITEM.test(line)

export type BlockReader = (line: number, paragraph: readonly string[]) => { block: Block | null; next: number } | null

export function parseBlocks(
  written: string,
  topLevel?: (text: string, lines: readonly string[]) => BlockReader,
): Block[] {
  const text = written.replace(/\r\n?/g, '\n')
  const lines = text.split('\n')
  return blocks(lines, 0, undefined, topLevel?.(text, lines))
}

function blocks(
  lines: string[],
  depth: number,
  lazyAt: ReadonlySet<number> = new Set(),
  special?: BlockReader,
  moreCode?: () => boolean,
): Block[] {
  if (depth > MAX_DEPTH) return [{ kind: 'code', text: lines.join('\n') }]
  const out: Block[] = []
  let i = 0
  while (i < lines.length) {
    const line = lines[i]
    if (blank(line)) {
      i++
      continue
    }
    const own = special?.(i, [])
    if (own) {
      if (own.block) out.push(own.block)
      i = own.next
      continue
    }
    if (referenceLine(line)) {
      i++
      continue
    }
    const fence = FENCE.exec(line)
    if (fence) {
      const run = fence[1] ?? fence[3]
      const info = (fence[2] ?? fence[4]).trim().split(/\s/)[0]
      const close = new RegExp(`^ {0,3}${run[0]}{${run.length},}[ \\t]*$`)
      const body: string[] = []
      i++
      while ((i < lines.length || moreCode?.()) && !close.test(lines[i])) body.push(lines[i++])
      const closed = i < lines.length
      i++
      const text = body.length === 1 ? ownCopy(body[0]) : body.join('\n')
      out.push({ kind: 'code', text, lang: info || undefined, closed })
      continue
    }
    const heading = HEADING.exec(line)
    if (heading) {
      out.push({ kind: 'heading', level: heading[1].length, text: headingText(heading[2] ?? '') })
      i++
      continue
    }
    if (RULE.test(line)) {
      out.push({ kind: 'rule' })
      i++
      continue
    }
    if (QUOTE.test(line)) {
      const body: string[] = []
      const lazyBody = new Set<number>()
      while (i < lines.length && !blank(lines[i]) && (QUOTE.test(lines[i]) || !startsBlock(lines[i]))) {
        if (QUOTE.test(lines[i])) body.push(lines[i].replace(QUOTE, ''))
        else {
          lazyBody.add(body.length)
          body.push(lines[i])
        }
        i++
      }
      out.push({ kind: 'quote', blocks: blocks(body, depth + 1, lazyBody) })
      continue
    }
    if (CODE_INDENT.test(line)) {
      const body: string[] = []
      while (i < lines.length && (blank(lines[i]) || CODE_INDENT.test(lines[i]))) {
        body.push(lines[i++].replace(CODE_INDENT, ''))
      }
      while (body.length && blank(body[body.length - 1])) body.pop()
      out.push({ kind: 'code', text: body.join('\n') })
      continue
    }
    const item = ITEM.exec(line)
    if (item) {
      const indent = item[1].length
      const ordered = /\d/.test(item[2])
      const items: Block[][] = []
      while (i < lines.length) {
        let next = i
        while (next < lines.length && blank(lines[next])) next++
        if (next > i && next < lines.length && ITEM.exec(lines[next])?.[1].length === indent) i = next
        const m = ITEM.exec(lines[i])
        if (!m || m[1].length !== indent || /\d/.test(m[2]) !== ordered) break
        const width = m[0].length
        const body = [lines[i].slice(width)]
        const lazyBody = new Set<number>()
        i++
        const takeLines = () => {
          for (; i < lines.length; i++) {
            const next = lines[i]
            if (blank(next)) {
              const after = lines[i + 1]
              if (after === undefined || blank(after) || indentOf(after) <= indent) return
              body.push('')
              continue
            }
            const nextIndent = indentOf(next)
            if (nextIndent > indent) body.push(next.slice(Math.min(nextIndent, width)))
            else if (startsBlock(next)) return
            else {
              lazyBody.add(body.length)
              body.push(next)
            }
          }
        }
        const takeCodeAfterGap = () => {
          if (i === lines.length && !moreCode?.()) return false
          let after = i
          while (after < lines.length && blank(lines[after])) after++
          if (after === i || after === lines.length || indentOf(lines[after]) <= indent) return false
          for (; i < after; i++) body.push('')
          takeLines()
          return true
        }
        takeLines()
        items.push(blocks(body, depth + 1, lazyBody, undefined, takeCodeAfterGap))
      }
      out.push({ kind: 'list', ordered, start: ordered ? Number.parseInt(item[2], 10) : 1, items })
      continue
    }
    if (tableAt(lines, i)) {
      const head = splitRow(line)
      const align = splitRow(lines[i + 1]).map((c): Align => {
        const left = c.startsWith(':')
        const right = c.endsWith(':')
        return left && right ? 'center' : right ? 'right' : left ? 'left' : undefined
      })
      const rows: string[][] = []
      i += 2
      while (i < lines.length && !blank(lines[i]) && lines[i].includes('|') && !startsBlock(lines[i])) {
        if (rows.length < MAX_TABLE_ROWS) rows.push(splitRow(lines[i]))
        i++
      }
      out.push({ kind: 'table', align, head, rows })
      continue
    }
    const para: string[] = []
    let level = 0
    while (i < lines.length && !blank(lines[i])) {
      const underline = para.length > 0 && !lazyAt.has(i) ? SETEXT.exec(lines[i]) : null
      if (underline) {
        level = underline[1][0] === '=' ? 1 : 2
        i++
        break
      }
      if (para.length > 0 && !CODE_INDENT.test(lines[i]) && (startsBlock(lines[i]) || tableAt(lines, i))) break
      if (para.length > 0 && special?.(i, para)) break
      para.push(lines[i++])
    }
    const text = para.map((l) => l.trim()).join('\n')
    out.push(level ? { kind: 'heading', level, text } : { kind: 'paragraph', text })
  }
  return out
}

export function inline(text: string, onLink?: LinkHandler, depth = 0): ReactNode[] {
  if (depth > MAX_DEPTH) return [text]
  const out: ReactNode[] = []
  let plain = ''
  const flush = () => {
    if (plain) out.push(plain)
    plain = ''
  }
  const push = (node: ReactNode) => {
    flush()
    out.push(node)
  }
  let i = 0
  let atEnd = -1
  while (i < text.length) {
    const c = text[i]
    const rest = text.slice(i)
    if (c === '\\' && i + 1 < text.length && /[!-/:-@[-`{-~]/.test(text[i + 1])) {
      plain += text[i + 1]
      i += 2
      continue
    }
    if (c === '\\' && text[i + 1] === '\n') {
      push(<br key={out.length} />)
      i += 2
      continue
    }
    if (c === '`') {
      const run = /^`+/.exec(rest)?.[0] ?? '`'
      const end = exactBackticks(text, i + run.length, run.length)
      if (end > 0) {
        push(<InlineCode key={out.length}>{text.slice(i + run.length, end).replace(/\n/g, ' ')}</InlineCode>)
        i = end + run.length
        continue
      }
      plain += run
      i += run.length
      continue
    }
    if (c === '<') {
      const auto = /^<((?:https?:\/\/|mailto:)[^\s<>]+)>/i.exec(rest)
      if (auto) {
        push(<A key={out.length} href={auto[1]} onLink={onLink} label={auto[1]} />)
        i += auto[0].length
        continue
      }
    }
    if ((c === 'h' || c === 'H') && !/[\p{L}\p{N}_]/u.test(text[i - 1] ?? '')) {
      const url = bareUrl(text.slice(i, i + MAX_TARGET))
      if (url) {
        push(<A key={out.length} href={url} onLink={onLink} label={url} />)
        i += url.length
        continue
      }
    }
    if (c === '[' || (c === '!' && text[i + 1] === '[')) {
      const image = c === '!'
      const link = parseLink(text, image ? i + 1 : i)
      const who = !image && atEnd === i ? /^user:([0-9]{1,18})$/.exec(link?.href ?? '') : null
      if (link && who) {
        plain = plain.slice(0, -1)
        push(<Mention key={out.length} id={who[1].replace(/^0+(?=\d)/, '')} label={link.label} />)
        i = link.end
        continue
      }
      if (link) {
        const written = image ? link.label || link.href : link.label
        if (image) {
          push(<InlineImage key={out.length} href={link.href} alt={written} onLink={onLink} />)
          i = link.end
          continue
        }
        push(
          <A
            key={out.length}
            href={link.href}
            onLink={onLink}
            label={
              <MarkdownPicture.Provider value={null}>
                <RemoteMediaContext.Provider value={null}>
                  {inline(link.label, onLink, depth + 1)}
                </RemoteMediaContext.Provider>
              </MarkdownPicture.Provider>
            }
            showHref={written.trim() !== link.href}
          />,
        )
        i = link.end
        continue
      }
    }
    const delim = /^(\*\*|__|~~|\*|_)/.exec(rest)?.[0]
    if (delim) {
      const end = closing(text, i, delim)
      if (end > 0) {
        const inner = inline(text.slice(i + delim.length, end), onLink, depth + 1)
        const key = out.length
        push(
          delim === '~~' ? (
            <del key={key}>{inner}</del>
          ) : delim.length === 2 ? (
            <strong key={key}>{inner}</strong>
          ) : (
            <em key={key}>{inner}</em>
          ),
        )
        i = end + delim.length
        continue
      }
      plain += delim
      i += delim.length
      continue
    }
    if (c === ' ') {
      let end = i + 1
      while (text[end] === ' ') end++
      const breaks = end - i > 1 && text[end] === '\n'
      if (breaks) push(<br key={out.length} />)
      else plain += text.slice(i, end)
      i = breaks ? end + 1 : end
      continue
    }
    plain += c
    i++
    if (c === '@') atEnd = i
  }
  flush()
  return out
}

function exactBackticks(text: string, from: number, size: number): number {
  let i = from
  while (i < text.length) {
    if (text[i] !== '`') {
      i++
      continue
    }
    let end = i
    while (text[end] === '`') end++
    if (end - i === size) return i
    i = end
  }
  return -1
}

const MAX_EMPHASIS = 1000

function closing(text: string, from: number, delim: string): number {
  const word = (ch: string | undefined) => ch !== undefined && /[\p{L}\p{N}]/u.test(ch)
  const open = from + delim.length
  if (delim[0] === '_' && word(text[from - 1])) return -1
  if (open >= text.length || /\s/.test(text[open])) return -1
  let j = open
  const stop = Math.min(text.length, open + MAX_EMPHASIS)
  while (j < stop) {
    if (text[j] === '\\') {
      j += 2
      continue
    }
    if (text[j] === '`') {
      const run = /^`+/.exec(text.slice(j, stop))?.[0] ?? '`'
      const end = exactBackticks(text, j + run.length, run.length)
      j = end > 0 && end < stop ? end + run.length : j + run.length
      continue
    }
    if (text.startsWith(delim, j) && j > open && !/\s/.test(text[j - 1])) {
      const after = text[j + delim.length]
      const doubled = delim.length === 1 && (after === delim || text[j - 1] === delim)
      if (!doubled && !(delim[0] === '_' && word(after))) return j
    }
    j++
  }
  return -1
}

const MAX_LABEL = 999
const MAX_TARGET = 4096

function parseLink(text: string, at: number): { label: string; href: string; end: number } | null {
  let depth = 0
  let j = at
  const stop = Math.min(text.length, at + MAX_LABEL + 2)
  for (; j < stop; j++) {
    if (text[j] === '\\') j++
    else if (text[j] === '[') depth++
    else if (text[j] === ']' && --depth === 0) break
  }
  if (j >= stop || text[j + 1] !== '(') return null
  const target = text.slice(j + 1, j + 1 + MAX_TARGET)
  let i = 1
  while (i < target.length && /[ \t\n\r\f\v]/.test(target[i])) i++
  const angle = target[i] === '<'
  if (angle) i++
  const start = i
  depth = 0
  while (i < target.length) {
    const c = target[i]
    if (c === '\\' && /[!-/:-@[-`{-~]/.test(target[i + 1] ?? '')) {
      i += 2
      continue
    }
    if (angle) {
      if (c === '>') break
      if (c === '<' || c === '\n') return null
    } else if (c === '(') depth++
    else if (c === ')') {
      if (depth === 0) break
      depth--
    } else if (/[ \t\n\r\f\v]/.test(c)) break
    i++
  }
  if (depth !== 0 || (angle && target[i] !== '>')) return null
  const href = target.slice(start, i).replace(/\\([()])/g, '$1')
  if (angle) i++
  const tail = /^(?:[ \t\n\r\f\v]+(?:"[^"]*"|'[^']*'))?[ \t\n\r\f\v]*\)/.exec(target.slice(i))
  if (!tail) return null
  return { label: text.slice(at + 1, j), href, end: j + 1 + i + tail[0].length }
}

export type LinkHandler = (href: string) => (() => void) | null

export const MarkdownImages = createContext<ReadonlyMap<string, string>>(new Map())
export const MarkdownImageUrl = createContext<((href: string) => string | null) | null>(null)
export const MarkdownPicture = createContext<((href: string, alt: string, written: ReactNode) => ReactNode) | null>(
  null,
)

function InlineImage({ href, alt, onLink }: { href: string; alt: string; onLink?: LinkHandler }) {
  const images = useContext(MarkdownImages)
  const resolve = useContext(MarkdownImageUrl)
  const draw = useContext(MarkdownPicture)
  const remote = useContext(RemoteMediaContext)
  let name = href
  try {
    name = decodeURIComponent(href.split(/[?#]/)[0].replace(/^\.\//, ''))
  } catch {}
  const src = images.get(name) ?? resolve?.(href) ?? null
  if (src) return <img src={src} alt={alt} className="pub-image" />
  if (remote && isWebUrl(href)) return <RemoteImage url={href} alt={alt} />
  const written = <A href={href} onLink={onLink} label={alt} showHref={alt.trim() !== href} />
  return draw ? draw(href, alt, written) : written
}

function A({
  href,
  label,
  onLink,
  showHref = false,
}: {
  href: string
  label: ReactNode
  onLink?: LinkHandler
  showHref?: boolean
}) {
  const className = useContext(Prose) ? 'ui-prose-link' : undefined
  const links = useContext(Links)
  const safe = safeHref(href)
  if (safe === null) return <span>{label}</span>
  if (links === 'text') {
    return (
      <span>
        {label}
        {showHref ? ` (${safe})` : null}
      </span>
    )
  }
  if (external(safe)) {
    return (
      <a className={className} href={safe} target="_blank" rel="noopener noreferrer">
        {label}
      </a>
    )
  }
  const open = onLink?.(safe) ?? null
  if (!open) return <span>{label}</span>
  const click = (e: MouseEvent<HTMLAnchorElement>) => {
    if (e.button !== 0 || e.metaKey || e.ctrlKey || e.shiftKey || e.altKey) return
    e.preventDefault()
    open()
  }
  return (
    <a className={className} href={safe} onClick={click}>
      {label}
    </a>
  )
}

const ALERT = /^\[!(note|tip|important|warning|caution)\](?:[ \t]+|\n|$)/i

export type AlertKind = 'note' | 'tip' | 'important' | 'warning' | 'caution'

export function alertOf(quote: Block[]): { kind: AlertKind; blocks: Block[] } | null {
  const first = quote[0]
  const mark = first?.kind === 'paragraph' ? ALERT.exec(first.text) : null
  if (first?.kind !== 'paragraph' || !mark) return null
  const text = first.text.slice(mark[0].length).trimStart()
  const rest = quote.slice(1)
  return { kind: mark[1].toLowerCase() as AlertKind, blocks: text ? [{ kind: 'paragraph', text }, ...rest] : rest }
}

export interface Drawings {
  code: (fence: CodeFence) => ReactNode
  alert: (kind: AlertKind, children: ReactNode) => ReactNode
  table: (table: ReactNode) => ReactNode
  parse?: (text: string) => Block[]
}

type Look = { prose: boolean; drawings?: Drawings }

function render(list: Block[], onLink: LinkHandler | undefined, tight: boolean, look: Look): ReactNode[] {
  return byPlace(list).map(({ key, item }) => <Fragment key={key}>{block(item, onLink, tight, look)}</Fragment>)
}

const NUMBER = /^[-+−]?[$€£¥]?\s?\d[\d\s.,]*\s?(%|[$€£¥])?$/

export function numericColumns(b: { align: readonly unknown[]; head: readonly string[]; rows: string[][] }): boolean[] {
  return b.head.map((_, j) => {
    if (b.align[j]) return false
    const cells = b.rows.map((r) => (r[j] ?? '').trim()).filter(Boolean)
    return cells.length > 0 && cells.every((c) => NUMBER.test(c))
  })
}

function block(b: Block, onLink: LinkHandler | undefined, tight: boolean, look: Look): ReactNode {
  const { prose, drawings } = look
  const cls = (name: string) => (prose ? `ui-prose-${name}` : undefined)
  switch (b.kind) {
    case 'heading':
      return <Heading level={b.level}>{inline(b.text, onLink)}</Heading>
    case 'paragraph':
      return <Paragraph text={b.text} onLink={onLink} tight={tight} />
    case 'code':
      if (drawings) return drawings.code(b)
      return (
        <pre className={cls('pre')}>
          <code className={cls('code')} data-lang={b.lang}>
            {b.text}
          </code>
        </pre>
      )
    case 'quote': {
      const alert = drawings ? alertOf(b.blocks) : null
      if (drawings && alert) return drawings.alert(alert.kind, render(alert.blocks, onLink, false, look))
      return <blockquote className={cls('quote')}>{render(b.blocks, onLink, false, look)}</blockquote>
    }
    case 'rule':
      return <hr className={cls('rule')} />
    case 'table': {
      const numeric = prose ? numericColumns(b) : []
      const row = (cells: string[], Cell: 'th' | 'td') =>
        byPlace(b.head).map(({ key, place: j }) => (
          <Cell key={key} style={{ textAlign: b.align[j] }} data-numeric={numeric[j] || undefined}>
            {inline(cells[j] ?? '', onLink)}
          </Cell>
        ))
      const table = (
        <table>
          <thead>
            <tr>{row(b.head, 'th')}</tr>
          </thead>
          <tbody>
            {byPlace(b.rows).map(({ key, item: r }) => (
              <tr key={key}>{row(r, 'td')}</tr>
            ))}
          </tbody>
        </table>
      )
      return drawings ? drawings.table(table) : <div className={prose ? 'ui-prose-table' : 'tt-md-table'}>{table}</div>
    }
    case 'list': {
      const items = byPlace(b.items).map(({ key, item }) => {
        const tight = item.length === 1 && item[0].kind === 'paragraph'
        const task = taskItem(item)
        return task ? (
          <li key={key} className={prose ? 'ui-prose-task' : 'tt-task-item'}>
            <label className={cls('task-label')}>
              <input className={cls('check')} type="checkbox" checked={task.checked} disabled />
              <Paragraph text={task.text} onLink={onLink} tight />
            </label>
            {render(task.rest, onLink, tight, look)}
          </li>
        ) : (
          <li key={key}>{render(item, onLink, tight, look)}</li>
        )
      })
      return b.ordered ? (
        <ol className={cls('list')} start={b.start === 1 ? undefined : b.start}>
          {items}
        </ol>
      ) : (
        <ul className={cls('list')}>{items}</ul>
      )
    }
  }
}

const TASK = /^\[([ xX])\][ \t]+(?=\S)/

export function taskItem(item: Block[]): { checked: boolean; text: string; rest: Block[] } | null {
  const first = item[0]
  if (first?.kind !== 'paragraph') return null
  const m = TASK.exec(first.text)
  if (!m) return null
  return { checked: m[1] !== ' ', text: first.text.slice(m[0].length), rest: item.slice(1) }
}

export type MentionNames = { names: ReadonlyMap<string, string>; unknown: string }
const Mentions = createContext<MentionNames | null>(null)

export function Mention({ id, label }: { id: string; label: string }) {
  const known = useContext(Mentions)
  const name = known ? (known.names.get(id) ?? known.unknown) : label
  return <span className="tt-mention">{`@${name}`}</span>
}

const HeadingShift = createContext(0)
const HeadingFloor = createContext(1)
const LineBreaks = createContext(false)
const Prose = createContext(false)
const Links = createContext<'open' | 'text'>('open')

function InlineCode({ children }: { children: ReactNode }) {
  return <code className={useContext(Prose) ? 'ui-prose-code' : undefined}>{children}</code>
}

function bareUrl(text: string): string | null {
  const bare = /^https?:\/\/[^\s<>"'`]+/i.exec(text)
  if (!bare) return null
  let url = bare[0].replace(/[.,;:!?*_~]+$/, '')
  while (url.endsWith(')') && (url.match(/\(/g)?.length ?? 0) < (url.match(/\)/g)?.length ?? 0)) {
    url = url.slice(0, -1).replace(/[.,;:!?*_~]+$/, '')
  }
  return /^https?:\/\/[^/?#]/i.test(url) ? url : null
}

function soleBareUrl(text: string): string | null {
  const url = bareUrl(text)
  return url && /^[.,;:!?*_~)]*$/.test(text.slice(url.length)) ? url : null
}

function soleNamedUrl(text: string): string | null {
  const link = text.startsWith('[') ? parseLink(text, 0) : null
  return link && link.end === text.length && !link.label.includes('![') && !/\s/.test(link.href) ? link.href : null
}

export function soleLink(text: string): string | null {
  const t = text.trim()
  const url = /^<(https?:\/\/[^\s<>]+)>$/i.exec(t)?.[1] ?? soleNamedUrl(t) ?? soleBareUrl(t)
  return url && isWebUrl(url) && new URL(url).origin !== window.location.origin ? url : null
}

function Paragraph({ text, onLink, tight }: { text: string; onLink?: LinkHandler; tight: boolean }) {
  const shown = useContext(LineBreaks) ? hardBreaks(text) : text
  const className = useContext(Prose) ? 'ui-prose-p' : undefined
  const remote = useContext(RemoteMediaContext)
  const link = remote ? soleLink(text) : null
  const card = link ? <LinkCard url={link} /> : null
  return tight ? (
    <>
      <span>{inline(shown, onLink)}</span>
      {card}
    </>
  ) : (
    <>
      <p className={className}>{inline(shown, onLink)}</p>
      {card}
    </>
  )
}

function Heading({ level, children }: { level: number; children: ReactNode }) {
  const H = `h${Math.min(6, Math.max(useContext(HeadingFloor), level + useContext(HeadingShift)))}` as 'h1'
  return <H className={useContext(Prose) ? 'ui-prose-heading' : undefined}>{children}</H>
}

export function Markdown({
  text,
  onLink,
  headingShift = 0,
  headingFloor = 1,
  lineBreaks = false,
  mentions,
  look,
  links = 'open',
  drawings,
}: {
  text: string
  onLink?: LinkHandler
  headingShift?: number
  headingFloor?: number
  lineBreaks?: boolean
  mentions?: MentionNames
  look?: 'document'
  links?: 'open' | 'text'
  drawings?: Drawings
}) {
  const prose = look === 'document'
  const parse = drawings?.parse ?? parseBlocks
  const parsed = useMemo(() => parse(text), [parse, text])
  return (
    <HeadingShift.Provider value={headingShift}>
      <HeadingFloor.Provider value={headingFloor}>
        <LineBreaks.Provider value={lineBreaks}>
          <Mentions.Provider value={mentions ?? null}>
            <Prose.Provider value={prose}>
              <Links.Provider value={links}>
                <div className={prose ? 'ui-prose' : 'tt-markdown'}>
                  {render(parsed, onLink, false, { prose, drawings })}
                </div>
              </Links.Provider>
            </Prose.Provider>
          </Mentions.Provider>
        </LineBreaks.Provider>
      </HeadingFloor.Provider>
    </HeadingShift.Provider>
  )
}
