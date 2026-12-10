export type FailureReason = 'too_long' | 'limit' | 'sign_in' | 'unavailable'

const WORD_RULES: [FailureReason, RegExp][] = [
  ['too_long', /context (length|window)|too (long|large)|maximum (context|prompt)|token limit|prompt is too/i],
  ['limit', /rate.?limit|too many requests|quota|usage limit|insufficient (funds|credit)|billing/i],
  ['sign_in', /unauthori[sz]ed|authenticat|invalid[^.]*(api )?key|sign.?in|log.?in|token (has )?expired/i],
  ['unavailable', /overloaded|unavailable|time.?d? ?out|econn|enotfound|fetch failed|socket|network/i],
]

const STATUS_REASONS = new Map<number, FailureReason>([
  [401, 'sign_in'],
  [403, 'sign_in'],
  [402, 'limit'],
  [429, 'limit'],
  [413, 'too_long'],
  [408, 'unavailable'],
  [500, 'unavailable'],
  [502, 'unavailable'],
  [503, 'unavailable'],
  [504, 'unavailable'],
])

const LEADING_STATUS = /^\s*(?:[^\n(:]{0,40}\()?([1-5]\d\d)\)?(?::|\s|$)/i
const LABELED_STATUS =
  /(?<![\w.-])(?:http[_\s-]?status|status[_\s-]?code|status|http|code)\s*[:=]?\s*([1-5]\d\d)(?!\w)/i

const ADDRESS_PATTERNS = [
  /\b[a-z][a-z0-9+.-]*:\/\/[^\s"'<>]+/gi,
  /(?<![\w.-])[a-z0-9_-]+(?:\.[a-z0-9_-]+)*:\d{1,5}(?![\w])/gi,
  /(?<![\w.-])(?:[a-z0-9_-]+\.)+[a-z]{2,}(?:\/[^\s"'<>]*)?(?![\w-])/gi,
  /(?<![\w.:-])\/[^\s"'<>]+/g,
]

function withoutAddresses(text: string): string {
  return ADDRESS_PATTERNS.reduce((rest, pattern) => rest.replace(pattern, ' '), text)
}

function statusOfText(text: string): number | undefined {
  const found = LEADING_STATUS.exec(text) ?? LABELED_STATUS.exec(text)
  return found?.[1] ? Number(found[1]) : undefined
}

export function failureReason(text: string, status?: number): FailureReason | undefined {
  const known = status ?? statusOfText(text)
  const byStatus = known === undefined ? undefined : STATUS_REASONS.get(known)
  if (byStatus) return byStatus
  const words = withoutAddresses(text)
  return WORD_RULES.find(([, pattern]) => pattern.test(words))?.[0]
}
