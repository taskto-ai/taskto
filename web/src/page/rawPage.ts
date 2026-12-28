const OPENING = / {0,3}(?:<!doctype html>[ \t\n]*)?<html(?:[ \t\n][^<>]*)?>[ \t\n]*(?=<)/iy
const OPENING_SO_FAR =
  / {0,3}(?:<!doctype html>[ \t\n]*(?:<(?:h(?:tm?)?)?)?|(?:<!doctype html>[ \t\n]*)?<html(?:[ \t\n][^<>]*)?(?:>[ \t\n]*)?)$/iy
const STOP = /<\/html>|<html|\n {0,3}(?:```|~~~)/gi
const REST_OF_LINE = /[ \t]*(?:\n|$)/y
const STARTS = /^ {0,3}<(?:!doctype html>|html)/i
const EMPTY = /^[ \t]*$/

export type RawPage = { end: number; closed: boolean }

function matchesAt(pattern: RegExp, text: string, at: number): boolean {
  pattern.lastIndex = at
  return pattern.test(text)
}

export function rawPageAt(text: string, from: number, streaming: boolean): RawPage | null {
  const unfinished = streaming ? { end: text.length, closed: false } : null
  if (!matchesAt(OPENING, text, from)) return matchesAt(OPENING_SO_FAR, text, from) ? unfinished : null
  STOP.lastIndex = OPENING.lastIndex
  const stop = STOP.exec(text)
  if (!stop) return unfinished
  const end = stop.index + stop[0].length
  if (stop[0].toLowerCase() !== '</html>' || !matchesAt(REST_OF_LINE, text, end)) return null
  return { end, closed: !streaming || text.includes('\n', end) }
}

export function mayStartPage(lines: readonly string[], at: number): boolean {
  return STARTS.test(lines[at]) && (at === 0 || EMPTY.test(lines[at - 1]))
}
