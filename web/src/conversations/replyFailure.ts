export type ReplyFailure = 'too_long' | 'limit' | 'sign_in' | 'unavailable' | 'other'

const RULES: [ReplyFailure, RegExp][] = [
  ['too_long', /context (length|window)|too (long|large)|maximum (context|prompt)|token limit|prompt is too/i],
  ['limit', /rate.?limit|too many requests|quota|usage limit|\b429\b|insufficient (funds|credit)|billing/i],
  ['sign_in', /unauthori[sz]ed|authenticat|invalid[^.]*(api )?key|sign.?in|log.?in|\b40[13]\b|token (has )?expired/i],
  ['unavailable', /overloaded|unavailable|time.?d? ?out|\b50[0234]\b|econn|enotfound|fetch failed|socket|network/i],
]

const CARRIED: readonly string[] = ['too_long', 'limit', 'sign_in', 'unavailable']

function carriedFailure(code: unknown): ReplyFailure | undefined {
  return CARRIED.includes(code as string) ? (code as ReplyFailure) : undefined
}

export function replyFailure(said: string | undefined, code?: unknown): ReplyFailure {
  const carried = carriedFailure(code)
  if (carried) return carried
  if (!said) return 'other'
  return RULES.find(([, pattern]) => pattern.test(said))?.[0] ?? 'other'
}
