import { CLI_NOTICE_NAMES, type CliNotice, cliNotice } from './cliNotices'

export type CliAnswer = { allowed: boolean; reason?: string }

export type CliAsk = { product: string; answer?: CliAnswer }

export type CliStep = { line: number } & (
  | { kind: 'narration' | 'plain' | 'problem'; text: string }
  | { kind: 'notice'; text: string; said?: CliNotice }
  | { kind: 'answer'; answer: CliAnswer }
  | { kind: 'call'; text: string; ask?: CliAsk }
)

type CallStep = Extract<CliStep, { kind: 'call' }>

const TRANSCRIPT_LIMIT = 64 << 10
const INPUT_LIMIT = 300
const NAME_LIMIT = 200
const SHELLS = new Set(['bash', 'shell'])

const CALL = /^▸ (?=\S)/
const ASK = new RegExp(`^\\? (${CLI_NOTICE_NAMES}) asks to use (?=\\S)`)
const ANSWER = /^ {2}(?:(✓) allowed|✗ not allowed(?: \((.*)\))?)$/
const PROBLEM = /^ {2}✗ (?=\S)/
const NOTICE = new RegExp(
  `^(?:[·⟲] (?=\\S)|⚠ (?=(?:${CLI_NOTICE_NAMES}) needs you to sign in again[.:])|✓ (?=(?:${CLI_NOTICE_NAMES}) is signed in again: continuing\\.$))`,
)
const LONE_MARK = /^ *[▸?✓✗·⟲⚠] *$/
const FENCE = /^\s*(`{3,}|~{3,})(.*)$/

const isMark = (line: string) =>
  [CALL, ASK, ANSWER, PROBLEM, NOTICE, LONE_MARK].some((pattern) => pattern.test(line)) || /^ {2}✓ /.test(line)

function withoutTitle(text: string, separator: string): string {
  const half = (text.length - separator.length) / 2
  if (half > 0 && Number.isInteger(half) && text === text.slice(0, half) + separator + text.slice(0, half))
    return text.slice(0, half)
  const cut = text.indexOf(`…${separator}`)
  const input = text.slice(cut + 1 + separator.length)
  return cut > 0 && cut <= NAME_LIMIT && input.startsWith(text.slice(0, cut)) ? input : text
}

function unfinished(command: string): boolean {
  let quote = ''
  const waiting: string[] = []
  for (const line of command.split('\n')) {
    if (waiting.length > 0) {
      if (line.trim() === waiting[0]) waiting.shift()
      continue
    }
    for (let i = 0; i < line.length; i++) {
      const c = line[i]
      if (c === '\\' && quote !== "'") i++
      else if (quote) quote = c === quote ? '' : quote
      else if (c === '"' || c === '`' || (c === "'" && !/[\p{L}\p{N}]/u.test(line[i - 1] ?? ''))) quote = c
      else if (c === '<') {
        const heredoc = /^<<-?\s*(["']?)([A-Za-z_]\w*)\1/.exec(line.slice(i))
        if (heredoc) {
          waiting.push(heredoc[2])
          i += heredoc[0].length - 1
        }
      }
    }
  }
  return Boolean(quote) || waiting.length > 0 || /(?:\\|\||&&)\s*$/.test(command)
}

const reachesLimit = (text: string) => {
  const name = /^\S+/.exec(text)?.[0] ?? ''
  return (SHELLS.has(name.toLowerCase()) ? text.length - name.length - 1 : text.length) === INPUT_LIMIT
}

type Span = { text: string; end: number }

function commandAt(lines: string[], at: number, first: string, separator: string): Span {
  let spans: Span[] = [{ text: first, end: at + 1 }]
  for (let end = at + 1; end < lines.length && !isMark(lines[end]); end++) {
    const text = `${spans[spans.length - 1].text}\n${lines[end]}`
    if (text.length > 2 * INPUT_LIMIT + NAME_LIMIT) break
    spans.push({ text, end: end + 1 })
  }
  const titled = spans.findIndex((span) => withoutTitle(span.text, separator) !== span.text)
  if (titled >= 0) spans = spans.slice(titled).map(({ text, end }) => ({ text: withoutTitle(text, separator), end }))
  const [one] = spans
  if (/^(?:\S+\s+)?\{/.test(one.text)) return one
  const cut = one.text.length < INPUT_LIMIT ? spans.find((span) => reachesLimit(span.text)) : undefined
  if (cut) return cut
  const whole = spans.find((span) => span.text.length <= INPUT_LIMIT + NAME_LIMIT && !unfinished(span.text))
  return whole ?? one
}

function sameCommand(lines: string[], at: number, asked: string, call: string): Span | null {
  const { name, detail } = describeCall(call)
  if (!name || !asked.startsWith(`${name}: `)) return null
  const known = detail.replace(/\r\n?/g, '\n').slice(0, INPUT_LIMIT)
  let body = asked.slice(name.length + 2)
  let end = at + 1
  while (body.length < known.length && end < lines.length) body += `\n${lines[end++]}`
  if (body === known || (end === lines.length && known.startsWith(body))) return { text: call, end }
  if (!body.startsWith(known) || !inputWasCut(call)) return null
  let whole = body
  for (let to = end; whole.length < INPUT_LIMIT && to < lines.length && !isMark(lines[to]); ) {
    whole += `\n${lines[to++]}`
    if (whole.length === INPUT_LIMIT) return { text: `${name} ${whole}`, end: to }
  }
  return { text: `${name} ${body}`, end }
}

function outputAt(lines: string[], at: number, first: string): { text: string; end: number } {
  const output = first.indexOf(': ') + 2
  let text = first
  let end = at + 1
  while (end < lines.length && !isMark(lines[end]) && text.length - output < INPUT_LIMIT) {
    const next = `${text}\n${lines[end]}`
    if (next.length - output > INPUT_LIMIT) break
    text = next
    end++
  }
  return text.length - output === INPUT_LIMIT ? { text, end } : { text: first, end: at + 1 }
}

function closingFence(lines: string[], at: number, unclosed: Map<string, number>): number {
  const open = FENCE.exec(lines[at])
  if (!open || (open[1][0] === '`' && open[2].includes('`'))) return -1
  if (open[1].length >= (unclosed.get(open[1][0]) ?? Number.POSITIVE_INFINITY)) return -1
  for (let i = at + 1; i < lines.length; i++) {
    const close = FENCE.exec(lines[i])
    if (close && close[1][0] === open[1][0] && close[1].length >= open[1].length && !close[2].trim()) return i
  }
  unclosed.set(open[1][0], open[1].length)
  return -1
}

function cutOpening(lines: string[]): number {
  const mark = lines.findIndex(isMark)
  const opening = mark < 0 ? lines : lines.slice(0, mark)
  const fences = opening.flatMap((line, i) => (FENCE.test(line) ? [i] : []))
  const strayClose = fences.length % 2 === 1 && !FENCE.exec(opening[fences[0]])?.[2].trim()
  return strayClose ? fences[0] + 1 : 1
}

const sameCall = (a: string, b: string) => {
  const [one, other] = [describeCall(a), describeCall(b)]
  return one.name === other.name && one.detail === other.detail
}

export function cliSteps(output: string): CliStep[] {
  const lines = output.replace(/\r\n?/g, '\n').split('\n')
  const steps: CliStep[] = []
  let prose: string[] = []
  let proseAt = 0
  let openAsks: CallStep[] = []
  const unclosed = new Map<string, number>()
  const flush = () => {
    const text = prose.join('\n')
    if (text.trim())
      steps.push({ line: proseAt, kind: 'narration', text: text.replace(/^(?:[ \t]*\n)+/, '').trimEnd() })
    prose = []
  }
  const push = (step: CliStep) => {
    flush()
    steps.push(step)
  }
  const say = (from: number, to: number) => {
    if (prose.length === 0) proseAt = from
    prose.push(...lines.slice(from, to))
  }
  let at = 0
  if (output.length >= TRANSCRIPT_LIMIT) {
    at = cutOpening(lines)
    const text = lines.slice(0, at).join('\n')
    if (text.trim()) push({ line: 0, kind: 'plain', text })
  }
  while (at < lines.length) {
    const line = lines[at]
    const before = prose.length === 0 ? steps.at(-1) : undefined
    const call = CALL.exec(line)
    if (call) {
      const { text, end } = commandAt(lines, at, line.slice(call[0].length), ' ')
      const reportedAgain =
        before?.kind === 'call' && before.ask?.product === 'OpenCode' && before.ask.answer && before.text === text
      if (!reportedAgain) push({ line: at, kind: 'call', text })
      at = end
      continue
    }
    const ask = ASK.exec(line)
    if (ask) {
      const asked = line.slice(ask[0].length)
      const above = before?.kind === 'call' && !before.ask ? sameCommand(lines, at, asked, before.text) : null
      const { text: read, end } = above ?? commandAt(lines, at, asked, ': ')
      const text = above ? read : read.replace(/^(\S+): /, '$1 ')
      let step: CallStep
      if (above && before?.kind === 'call') {
        step = before
        step.text = text
        step.ask = { product: ask[1] }
      } else if (before?.kind === 'call' && !before.ask && sameCall(before.text, text)) {
        step = before
        step.ask = { product: ask[1] }
      } else {
        step = { line: at, kind: 'call', text, ask: { product: ask[1] } }
        push(step)
      }
      openAsks.push(step)
      at = end
      continue
    }
    const answer = ANSWER.exec(line)
    if (answer) {
      const given = { allowed: Boolean(answer[1]), ...(answer[2] ? { reason: answer[2] } : {}) }
      if (openAsks.length === 1 && before === openAsks[0] && openAsks[0].ask) {
        openAsks[0].ask.answer = given
      } else if (openAsks.length > 0) {
        push({ line: at, kind: 'answer', answer: given })
      } else {
        push({ line: at, kind: 'plain', text: line.trim() })
      }
      openAsks = openAsks.slice(1)
      at++
      continue
    }
    const problem = PROBLEM.exec(line)
    if (problem) {
      const { text, end } = outputAt(lines, at, line.slice(problem[0].length))
      push({ line: at, kind: 'problem', text })
      at = end
      let rest = at
      while (rest < lines.length && lines[rest].trim() && !isMark(lines[rest])) rest++
      if (rest > at && text.length < INPUT_LIMIT) {
        push({ line: at, kind: 'plain', text: lines.slice(at, rest).join('\n') })
        at = rest
      }
      continue
    }
    const notice = NOTICE.exec(line)
    if (notice) {
      if (line.startsWith('⟲')) openAsks = []
      const said = cliNotice(line)
      push({ line: at, kind: 'notice', text: line.slice(notice[0].length), ...(said && { said }) })
      at++
      continue
    }
    if (isMark(line)) {
      push({ line: at, kind: 'plain', text: line.trim() })
      at++
      continue
    }
    const end = Math.max(at, closingFence(lines, at, unclosed)) + 1
    say(at, end)
    at = end
  }
  flush()
  return steps
}

const DETAILS = ['command', 'file_path', 'path', 'pattern', 'query', 'url', 'tool_name', 'title']
const TASKTO = /^(?:mcp__taskto__|taskto(?:__|\.))(\w+)$/

export type CliCallView = { name: string; tasktoTool?: string; detail: string; partial: boolean }

function detailOf(input: string): { detail: string; partial: boolean } {
  try {
    const fields = JSON.parse(input) as Record<string, unknown>
    const key = DETAILS.find((k) => typeof fields[k] === 'string' && (fields[k] as string).trim())
    if (key) return { detail: fields[key] as string, partial: Object.keys(fields).length > 1 }
  } catch {
    const first = /^\{"(\w+)":("(?:[^"\\]|\\.)*)("?)/.exec(input)
    if (first && DETAILS.includes(first[1])) {
      try {
        return { detail: JSON.parse(`${first[2]}"`) as string, partial: true }
      } catch {}
    }
  }
  return { detail: input, partial: false }
}

function inputWasCut(call: string): boolean {
  const input = call.slice(call.search(/\s/) + 1)
  if (!input.startsWith('{')) return false
  try {
    JSON.parse(input)
    return false
  } catch {
    return true
  }
}

export function describeCall(text: string): CliCallView {
  const [, name, input] = /^(\S+)(?:\s+([\s\S]*))?$/.exec(text) ?? ['', text, '']
  const tasktoTool = TASKTO.exec(name)?.[1]
  const structured = input?.startsWith('{')
  const read = structured ? detailOf(input) : { detail: input ?? '', partial: false }
  if (tasktoTool) return { name, tasktoTool, ...read }
  if (input && (structured || SHELLS.has(name.toLowerCase()))) return { name, ...read }
  return { name: '', detail: text, partial: false }
}
