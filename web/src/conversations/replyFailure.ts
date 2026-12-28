const COMPUTER_FAILURES = [
  'computer_model_offline',
  'computer_model_paused',
  'computer_model_unsafe',
  'computer_model_off',
  'computer_model_busy',
  'computer_model_refused',
  'computer_model_missing',
  'computer_model_unsupported',
  'computer_model_program',
  'computer_model_key',
  'computer_model_slow',
  'computer_model_too_large',
  'computer_model_cut',
  'computer_model_failed',
] as const

export type ReplyFailure =
  | 'too_long'
  | 'limit'
  | 'sign_in'
  | 'unavailable'
  | 'other'
  | (typeof COMPUTER_FAILURES)[number]

const WORDS: [ReplyFailure, RegExp][] = [
  ['too_long', /context (length|window)|too (long|large)|maximum (context|prompt)|token limit|prompt is too/i],
  ['limit', /rate.?limit|too many requests|quota|usage limit|insufficient (funds|credit)|billing/i],
  ['sign_in', /unauthori[sz]ed|authenticat|invalid[^.]*(api )?key|sign.?in|log.?in|token (has )?expired/i],
  ['unavailable', /overloaded|unavailable|time.?d? ?out|econn|enotfound|fetch failed|socket|network/i],
]

const STATUS_CODES: Record<string, ReplyFailure> = {
  '401': 'sign_in',
  '403': 'sign_in',
  '402': 'limit',
  '429': 'limit',
  '413': 'too_long',
  '408': 'unavailable',
  '500': 'unavailable',
  '502': 'unavailable',
  '503': 'unavailable',
  '504': 'unavailable',
}

const STATUS_LABELS = new Set(['status', 'code', 'http', 'http_status', 'http-status', 'status_code', 'status-code'])

const WS = String.raw`\t\n\r\f `
const RUN_CHAR = String.raw`(?:[^${WS}"'<>]|'[^${WS}"'<>,;:.)\]}])`

const LEADING_STATUS = new RegExp(String.raw`^[${WS}]*(?:[^\n(:]{0,40}\()?([1-5]\d\d)\)?(?::|[${WS}]|$)`, 'i')
const LABELED_STATUS = new RegExp(
  String.raw`(?:^|[^\w.-])(?:http[_${WS}-]?status|status[_${WS}-]?code|status|http|code)[${WS}]*[:=]?[${WS}]*([1-5]\d\d)(?:$|[^\w])`,
  'i',
)
const MEASURED = new RegExp(
  String.raw`^[${WS}]*(?:bytes?|bits?|[kmgt]i?b|ms|milliseconds?|seconds?|secs?|minutes?|hours?|items?|rows?|lines?|chars?|characters?|files?|records?)\b`,
  'i',
)
const ABSOLUTE_PATH = new RegExp(String.raw`(^|[^\w.:-])\/${RUN_CHAR}+`, 'g')

const URL_ADDRESS = new RegExp(String.raw`\b[a-z][a-z0-9+.-]*:\/\/${RUN_CHAR}+`, 'gi')
const RELATIVE_URL = new RegExp(String.raw`(^|[^\w:/.-])\/\/[^${WS}"'<>/]${RUN_CHAR}*`, 'g')
const BRACKETED_ADDRESS = /\[[0-9a-f:.]*:[0-9a-f:.]*(?:%[\w.~-]+)?\](?::\d{1,5})?/gi
const IPV4_ADDRESS = /(^|[^\w.])((?:\d{1,3}\.){3}\d{1,3}(?::\d{1,5})?)(\w*)/gi
const IPV6_ADDRESS = /(^|[^\w:.])([0-9a-f:.]*:[0-9a-f:.]*(?:%[\w.~-]+)?)([\w:]*)/gi
const HOST_PORT = /(^|[^\w.-])([a-z0-9_-]+(?:\.[a-z0-9_-]+)*:\d{1,5})(\w*)/gi
const DOTTED_HOST = /(^|[^\w.-])((?:[a-z0-9_-]+\.)+[a-z]{2,})([\w-]*)/gi
const LOCALHOST_NAME = /(^|[^\w.-])(localhost)([\w-]*)/gi
const LOOKUP_HOST = new RegExp(
  String.raw`\b((?:ENOTFOUND|EAI_[A-Z]+)[${WS}]+)([a-z0-9_-]+(?:\.[a-z0-9_-]+)*\.?)([\w-]*)`,
  'gi',
)
const LOOKUP_NAME = new RegExp(
  String.raw`\b(lookup[${WS}]+)([a-z0-9_-]+(?:\.[a-z0-9_-]+)*\.?)([${WS}]+on[${WS}]|:[${WS}]*(?:no such host|server misbehaving|temporary failure|name or service|i\/o timeout))`,
  'gi',
)
const NETWORK_LEAD = new RegExp(
  String.raw`\b(?:dial|tcp[46]?|udp[46]?|connect(?:ing|ed)?|to|at|on|from|via|host|econn\w+|proxy|endpoint|server|address)[${WS}]+$`,
  'i',
)
const PORT_FOLLOW = new RegExp(String.raw`^:(?:[${WS}]|$)`)

const REDACTED = '[redacted]'

function rewrite(text: string, pattern: RegExp, replace: (core: string) => string): string {
  return text.replace(pattern, (match: string, lead: string, core: string, tail: string) =>
    tail ? match : lead + replace(core),
  )
}

function isIPv6(address: string): boolean {
  const percent = address.indexOf('%')
  const bare = percent < 0 ? address : address.slice(0, percent)
  if (percent >= 0 && percent === address.length - 1) return false
  try {
    return new URL(`http://[${bare}]/`).hostname.startsWith('[')
  } catch {
    return false
  }
}

function redactIPv6(core: string): string {
  const address = core.replace(/\.+$/, '')
  return isIPv6(address) ? REDACTED + core.slice(address.length) : core
}

function keepsLabel(text: string, from: number, to: number): boolean {
  const core = text.slice(from, to)
  const name = core.slice(0, core.lastIndexOf(':')).toLowerCase()
  return STATUS_LABELS.has(name) && !NETWORK_LEAD.test(text.slice(0, from)) && !PORT_FOLLOW.test(text.slice(to))
}

function redactsHostPort(core: string): boolean {
  return /[_a-z-]/i.test(core.slice(0, core.lastIndexOf(':')))
}

function redactHostPorts(text: string): string {
  let out = ''
  let last = 0
  for (const found of text.matchAll(HOST_PORT)) {
    if (found[3]) continue
    const from = found.index + found[1].length
    const to = from + found[2].length
    const keep = keepsLabel(text, from, to) || !redactsHostPort(found[2])
    out += text.slice(last, from) + (keep ? found[2] : REDACTED)
    last = to
  }
  return out + text.slice(last)
}

export function redact(raw: string): string {
  let text = raw.replace(URL_ADDRESS, REDACTED)
  text = text.replace(RELATIVE_URL, `$1${REDACTED}`)
  text = text.replace(BRACKETED_ADDRESS, REDACTED)
  text = rewrite(text, IPV4_ADDRESS, () => REDACTED)
  text = rewrite(text, IPV6_ADDRESS, redactIPv6)
  text = redactHostPorts(text)
  text = rewrite(text, DOTTED_HOST, () => REDACTED)
  text = rewrite(text, LOCALHOST_NAME, () => REDACTED)
  text = text.replace(LOOKUP_NAME, `$1${REDACTED}$3`)
  return text.replace(LOOKUP_HOST, (match: string, lead: string, _name: string, tail: string) =>
    tail ? match : lead + REDACTED,
  )
}

function classifiable(raw: string): string {
  return redact(raw).replace(ABSOLUTE_PATH, '$1 ')
}

function decides(status: string): boolean {
  return status.startsWith('4') || status.startsWith('5')
}

function statusOf(text: string): string {
  const leading = LEADING_STATUS.exec(text)
  if (leading && !MEASURED.test(text.slice(leading.index + leading[0].length)) && decides(leading[1])) {
    return leading[1]
  }
  let rest = text
  for (;;) {
    const found = LABELED_STATUS.exec(rest)
    if (!found) return ''
    if (decides(found[1])) return found[1]
    rest = rest.slice(found.index + found[0].lastIndexOf(found[1]) + found[1].length)
  }
}

const CARRIED: readonly string[] = ['too_long', 'limit', 'sign_in', 'unavailable', ...COMPUTER_FAILURES]

function carriedFailure(code: unknown): ReplyFailure | undefined {
  return CARRIED.includes(code as string) ? (code as ReplyFailure) : undefined
}

export function replyFailure(said: string | undefined, code?: unknown): ReplyFailure {
  const carried = carriedFailure(code)
  if (carried) return carried
  if (!said) return 'other'
  const onComputer = carriedFailure(/\bcomputer_model_[a-z_]+/.exec(said)?.[0])
  if (onComputer) return onComputer
  const text = classifiable(said)
  return STATUS_CODES[statusOf(text)] ?? WORDS.find(([, pattern]) => pattern.test(text))?.[0] ?? 'other'
}
