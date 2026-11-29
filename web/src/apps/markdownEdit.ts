export interface Edit {
  text: string
  start: number
  end: number
}

const LETTER_OR_DIGIT = /[\p{L}\p{N}]/u

const wrapped = (text: string, marker: string) =>
  text.length >= marker.length * 2 &&
  text.startsWith(marker) &&
  text.endsWith(marker) &&
  (marker.length > 1 || (text[1] !== marker && text[text.length - 2] !== marker))

const touchesWord = (text: string, from: number, to: number) =>
  LETTER_OR_DIGIT.test(text[from - 1] ?? '') || LETTER_OR_DIGIT.test(text[to] ?? '')

function wrapLines(text: string, from: number, to: number, marker: string, inword: string): Edit {
  const lines = text.slice(from, to).split('\n')
  const bodies = lines.map((line) => line.trim())
  const markers = [...new Set([marker, inword])]
  const marked = (body: string) => markers.find((m) => wrapped(body, m))
  const off = bodies.every((body) => body === '' || marked(body))
  const on = touchesWord(text, from, to) ? inword : marker
  const body = lines
    .map((line, i) => {
      const inner = bodies[i]
      if (inner === '') return line
      const at = line.indexOf(inner)
      const current = marked(inner)
      const next = off
        ? inner.slice(current?.length, inner.length - (current?.length ?? 0))
        : current
          ? inner
          : on + inner + on
      return line.slice(0, at) + next + line.slice(at + inner.length)
    })
    .join('\n')
  return { text: text.slice(0, from) + body + text.slice(to), start: from, end: from + body.length }
}

export function wrap(
  text: string,
  start: number,
  end: number,
  marker: string,
  placeholder: string,
  inword = marker,
): Edit {
  const raw = text.slice(start, end)
  const from = start + (raw.length - raw.trimStart().length)
  const to = raw.trim() === '' ? from : end - (raw.length - raw.trimEnd().length)
  const selected = text.slice(from, to)
  if (selected.includes('\n')) return wrapLines(text, from, to, marker, inword)
  for (const m of new Set([marker, inword])) {
    const size = m.length
    const around =
      from >= size &&
      text.slice(from - size, from) === m &&
      text.slice(to, to + size) === m &&
      (size > 1 || (text[from - 2] !== m && text[to + 1] !== m))
    if (around) {
      return {
        text: text.slice(0, from - size) + selected + text.slice(to + size),
        start: from - size,
        end: to - size,
      }
    }
    if (wrapped(selected, m)) {
      const inner = selected.slice(size, selected.length - size)
      return { text: text.slice(0, from) + inner + text.slice(to), start: from, end: from + inner.length }
    }
  }
  const m = touchesWord(text, from, to) ? inword : marker
  const body = selected === '' ? placeholder : selected
  return {
    text: text.slice(0, from) + m + body + m + text.slice(to),
    start: from + m.length,
    end: from + m.length + body.length,
  }
}

export const normalizeBreaks = (text: string) => text.replace(/\r\n?/g, '\n')

export function splice(before: string, after: string) {
  const most = Math.min(before.length, after.length)
  let head = 0
  while (head < most && before[head] === after[head]) head++
  let tail = 0
  while (tail < most - head && before[before.length - 1 - tail] === after[after.length - 1 - tail]) tail++
  return { at: head, removed: before.length - head - tail, insert: after.slice(head, after.length - tail) }
}

export interface Range {
  start: number
  end: number
}

export interface ToolbarEdit {
  before: string
  after: string
}

const separatorStarts = (stored: string) => {
  const starts: number[] = []
  for (let i = 0; i < stored.length; i++) {
    starts.push(i)
    if (stored[i] === '\r' && stored[i + 1] === '\n') i++
  }
  starts.push(stored.length)
  return starts
}

const fitted = (was: string, next: string, range: Range | null) => {
  if (!range || range.start > range.end || range.end > was.length) return null
  const tail = was.length - range.end
  const stop = next.length - tail
  if (stop < range.start) return null
  if (!next.startsWith(was.slice(0, range.start)) || !next.endsWith(was.slice(range.end))) return null
  return { at: range.start, removed: range.end - range.start, insert: next.slice(range.start, stop) }
}

export function replaceRange(stored: string, next: string, range: Range | null): string {
  if (!stored.includes('\r')) return next
  const was = normalizeBreaks(stored)
  const { at, removed, insert } = fitted(was, next, range) ?? splice(was, next)
  const starts = separatorStarts(stored)
  return stored.slice(0, starts[at]) + insert + stored.slice(starts[at + removed])
}

export function withBreaks(stored: string, text: string): string {
  const separators = stored.match(/\r\n?|\n/g) ?? []
  if ((text.match(/\n/g)?.length ?? 0) !== separators.length) return text
  let used = 0
  return text.replace(/\n/g, () => separators[used++])
}

export function replayHistory(stored: string, next: string, edits: readonly ToolbarEdit[], undo: boolean) {
  for (let i = edits.length - 1; i >= 0; i--) {
    const from = undo ? edits[i].after : edits[i].before
    const to = undo ? edits[i].before : edits[i].after
    if (stored === from && normalizeBreaks(to) === next) return to
  }
  return null
}

export const HEADING_PREFIX = '### '
export const LIST_PREFIX = '- '
export const CHECKLIST_PREFIX = '- [ ] '

const HEADING_FAMILY = /^#{1,6} /
const LIST_FAMILY = /^- (\[[ xX]\] )?/

export function prefixLines(text: string, start: number, end: number, prefix: string): Edit {
  const family = prefix === HEADING_PREFIX ? HEADING_FAMILY : LIST_FAMILY
  const from = start === 0 ? 0 : text.lastIndexOf('\n', start - 1) + 1
  const stop = text.indexOf('\n', end > start && text[end - 1] === '\n' ? end - 1 : end)
  const to = stop === -1 ? text.length : stop
  const lines = text.slice(from, to).split('\n')
  const filled = lines.filter((line) => line.trim() !== '')
  const targets = filled.length === 0 ? lines : filled
  const marker = (line: string) => family.exec(line)?.[0] ?? ''
  const allHave = targets.every((line) => marker(line).replace(/\[[xX]\]/, '[ ]') === prefix)
  const steps = lines.map((line) => {
    if (line.trim() === '' && filled.length > 0) return { line, removed: 0, added: 0 }
    const removed = marker(line).length
    return { line: (allHave ? '' : prefix) + line.slice(removed), removed, added: allHave ? 0 : prefix.length }
  })
  const body = steps.map((step) => step.line).join('\n')
  const place = (pos: number) => {
    if (pos < from) return pos
    if (pos > to) return pos + body.length - (to - from)
    let before = 0
    let after = 0
    for (const step of steps) {
      const length = step.line.length - step.added + step.removed
      if (pos <= from + before + length) {
        return from + after + step.added + Math.max(0, pos - from - before - step.removed)
      }
      before += length + 1
      after += step.line.length + 1
    }
    return to
  }
  return { text: text.slice(0, from) + body + text.slice(to), start: place(start), end: place(end) }
}

export function link(text: string, start: number, end: number, label: string, address: string): Edit {
  const selected = text.slice(start, end)
  const body = selected === '' ? label : selected
  const head = `[${body}](`
  const base = start + head.length
  return {
    text: `${text.slice(0, start)}${head}${address})${text.slice(end)}`,
    start: selected === '' ? start + 1 : base,
    end: selected === '' ? start + 1 + body.length : base + address.length,
  }
}
