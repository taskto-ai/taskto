import { type Block, type BlockReader, parseBlocks } from '../markdown'
import { ownCopy } from '../ownCopy'
import { mayStartPage, rawPageAt } from '../page/rawPage'
import { mayLeaveSpanOpen } from './openSpan'
import { type SvgScan, svgScan } from './svgText'

const MAY_START = /^ {0,3}</
const MAX_CUT = 8

type Candidate = { scan: SvgScan; inSpan?: boolean }

function opensSpan(candidate: Candidate, before: readonly string[]): boolean {
  candidate.inSpan ??= mayLeaveSpanOpen(before.join('\n'))
  return candidate.inSpan
}

export interface ReplyParser {
  parse: (text: string, streaming: boolean) => Block[]
  charactersRead: () => number
}

export function replyParser(): ReplyParser {
  const candidates = new Map<number, Candidate>()
  let known = ''
  let starts = [0]
  let charactersRead = 0
  let last: { written: string; streaming: boolean; unfinished: boolean; blocks: Block[] } | null = null

  const candidateAt = (from: number): Candidate => {
    const candidate = candidates.get(from) ?? { scan: svgScan(from) }
    candidates.set(from, candidate)
    return candidate
  }

  const parse = (written: string, streaming: boolean): Block[] => {
    if (last?.written === written && (last.streaming === streaming || !last.unfinished)) return last.blocks
    let unfinished = false

    const reader = (text: string, lines: readonly string[]): BlockReader => {
      if (!text.startsWith(known)) {
        candidates.clear()
        starts = [0]
      }
      known = text
      let textBefore = 0
      let cut = 0
      let asked: { at: number; answer: ReturnType<BlockReader> } | null = null

      const startOf = (line: number): number => {
        for (let at = starts.length; at <= line; at++) starts[at] = starts[at - 1] + lines[at - 1].length + 1
        return starts[line]
      }

      const read = (at: number, before: readonly string[]): ReturnType<BlockReader> => {
        const from = startOf(at)
        const candidate = candidateAt(from)
        const readBefore = candidate.scan.charactersRead()
        const found = candidate.scan.read(text)
        charactersRead += candidate.scan.charactersRead() - readBefore
        const isCut = found.unfinished && !streaming
        unfinished ||= found.unfinished
        if ((isCut || found.readFurther) && ++cut > MAX_CUT) {
          textBefore = lines.length
          return null
        }
        const end = isCut ? candidate.scan.cutAt(text) : found.end
        let next = end < text.length ? at + 1 : lines.length
        while (next < lines.length && startOf(next) < end) next++
        const isText = found.state === 'text' || (found.state === 'unknown' && isCut)
        const inSpan = !isText && before.length > 0 && opensSpan(candidate, before)
        if (isText || inSpan) {
          if (inSpan) while (next < lines.length && lines[next].trim() !== '') next++
          textBefore = next
          return null
        }
        if (found.state === 'unknown') return { block: null, next }
        return { block: { kind: 'code', text: ownCopy(text, from, end), lang: 'svg', closed: !found.unfinished }, next }
      }

      const readPage = (at: number): ReturnType<BlockReader> => {
        const from = startOf(at)
        const page = rawPageAt(text, from, streaming)
        if (!page) return null
        unfinished ||= !page.closed
        let next = at + 1
        while (next < lines.length && startOf(next) < page.end) next++
        return { block: { kind: 'code', text: ownCopy(text, from, page.end), lang: 'html', closed: page.closed }, next }
      }

      return (at, before) => {
        const page = before.length === 0 && mayStartPage(lines, at) ? readPage(at) : null
        if (page) return page
        if (at < textBefore || !MAY_START.test(lines[at])) return null
        if (asked?.at !== at) asked = { at, answer: read(at, before) }
        return asked.answer
      }
    }

    const blocks = parseBlocks(written, reader)
    last = { written, streaming, unfinished, blocks }
    return blocks
  }

  return { parse, charactersRead: () => charactersRead }
}
