import type { CellValue } from './read'

const BUILTINS: Record<number, string> = {
  1: '0',
  2: '0.00',
  3: '#,##0',
  4: '#,##0.00',
  9: '0%',
  10: '0.00%',
  11: '0.00E+00',
  14: 'm/d/yyyy',
  15: 'd-mmm-yy',
  16: 'd-mmm',
  17: 'mmm-yy',
  18: 'h:mm AM/PM',
  19: 'h:mm:ss AM/PM',
  20: 'h:mm',
  21: 'h:mm:ss',
  22: 'm/d/yyyy h:mm',
  37: '#,##0 ;(#,##0)',
  38: '#,##0 ;[Red](#,##0)',
  39: '#,##0.00;(#,##0.00)',
  40: '#,##0.00;[Red](#,##0.00)',
  45: 'mm:ss',
  49: '@',
}

export const SERIAL_UNIX_EPOCH_1900 = 25569
export const SERIAL_UNIX_EPOCH_1904 = 24107

export function excelDate(serial: number, date1904: boolean): Date {
  const epoch = date1904 ? SERIAL_UNIX_EPOCH_1904 : SERIAL_UNIX_EPOCH_1900
  return new Date(Math.round((serial - epoch) * 86400000))
}

export function generalFormat(value: number): string {
  if (Number.isInteger(value) && Math.abs(value) <= 1e15) return String(value)
  return String(Number(value.toPrecision(10)))
}

function splitSections(code: string): string[] {
  const out: string[] = []
  let current = ''
  let quoted = false
  let bracketed = false
  for (const char of code) {
    if (char === '"') quoted = !quoted
    if (char === '[') bracketed = true
    if (char === ']') bracketed = false
    if (char === ';' && !quoted && !bracketed) {
      out.push(current)
      current = ''
      continue
    }
    current += char
  }
  out.push(current)
  return out
}

function stripLiterals(code: string): string {
  let out = ''
  let quoted = false
  let bracketed = false
  for (const char of code) {
    if (char === '"') {
      quoted = !quoted
      continue
    }
    if (char === '[') bracketed = true
    if (char === ']') {
      bracketed = false
      continue
    }
    if (quoted || bracketed) continue
    out += char
  }
  return out
}

function skeletonOf(code: string): { digits: string; start: number; end: number } | null {
  const match = /[#0][#0,]*\.?[0#]*(?:[Ee][+-]?[0#]+)?/.exec(code)
  if (!match) return null
  return { digits: match[0], start: match.index, end: match.index + match[0].length }
}

function decimalsOf(digits: string): { min: number; max: number } {
  const mantissa = digits.split(/[Ee]/)[0]
  const dot = mantissa.indexOf('.')
  if (dot === -1) return { min: 0, max: 0 }
  const frac = mantissa.slice(dot + 1)
  const zeros = frac.split('0').length - 1
  const hashes = frac.split('#').length - 1
  return { min: zeros, max: zeros + hashes }
}

interface NumericPlan {
  percent: boolean
  grouping: boolean
  scientific: boolean
  min: number
  max: number
  prefix: string
  suffix: string
}

function barePercent(text: string): boolean {
  let quoted = false
  let escaped = false
  for (const char of text) {
    if (escaped) {
      escaped = false
      continue
    }
    if (char === '\\') {
      escaped = true
      continue
    }
    if (char === '"') quoted = !quoted
    if (char === '%' && !quoted) return true
  }
  return false
}

function dropBarePercent(text: string): string {
  let out = ''
  let quoted = false
  let escaped = false
  for (const char of text) {
    if (escaped) {
      escaped = false
      out += char
      continue
    }
    if (char === '\\') {
      escaped = true
      continue
    }
    if (char === '"') quoted = !quoted
    if (char !== '%' || quoted) out += char
  }
  return out
}

function numericPlan(section: string): NumericPlan | null {
  let body = section.replace(/\[\$([^\]-]*)(?:-[^\]]*)?\]/g, (_all, symbol: string) => symbol)
  body = body.replace(/\[[^\]]*\]/g, '')
  const skeleton = skeletonOf(body)
  if (!skeleton) return null
  const { min, max } = decimalsOf(skeleton.digits)
  const percent = barePercent(body)
  const raw = body.slice(0, skeleton.start) + body.slice(skeleton.end)
  let prefix = raw.slice(0, skeleton.start)
  let suffix = raw.slice(skeleton.start)
  if (percent) {
    prefix = dropBarePercent(prefix)
    suffix = dropBarePercent(suffix)
  }
  prefix = prefix.replace(/"/g, '').replace(/[_*]/g, '')
  suffix = suffix.replace(/"/g, '').replace(/[_*]/g, '')
  return {
    percent,
    grouping: skeleton.digits.includes(','),
    scientific: /[Ee][+-]?[0#]/.test(body),
    min,
    max,
    prefix,
    suffix,
  }
}

function formatNumeric(value: number, plan: NumericPlan, locale: string): string {
  const formatted = new Intl.NumberFormat(locale, {
    style: plan.percent ? 'percent' : 'decimal',
    useGrouping: plan.grouping,
    notation: plan.scientific ? 'scientific' : 'standard',
    minimumFractionDigits: plan.min,
    maximumFractionDigits: plan.max,
  }).format(value)
  return `${plan.prefix}${formatted}${plan.suffix}`
}

function dateOptions(code: string): Intl.DateTimeFormatOptions {
  const options: Intl.DateTimeFormatOptions = { timeZone: 'UTC' }
  let afterHour = false
  const tokens = /(yyyy|yy|mmmm|mmm|mm|m|dd|d|hh|h|ss|s|AM\/PM|A\/P)/gi
  const found = [...code.matchAll(tokens)]
  for (let i = 0; i < found.length; i++) {
    const raw = found[i][0]
    const next = found[i + 1]?.[0].toLowerCase() ?? ''
    const token = raw.toLowerCase()
    if (token === 'yyyy') options.year = 'numeric'
    else if (token === 'yy') options.year = '2-digit'
    else if (token === 'mmmm') {
      options.month = 'long'
      afterHour = false
    } else if (token === 'mmm') {
      options.month = 'short'
      afterHour = false
    } else if (token === 'mm') {
      if (afterHour || next.startsWith('s')) options.minute = '2-digit'
      else options.month = '2-digit'
    } else if (token === 'm') {
      if (afterHour || next.startsWith('s')) options.minute = 'numeric'
      else options.month = 'numeric'
    } else if (token === 'dd') {
      options.day = '2-digit'
      afterHour = false
    } else if (token === 'd') {
      options.day = 'numeric'
      afterHour = false
    } else if (token === 'hh') {
      options.hour = '2-digit'
      afterHour = true
    } else if (token === 'h') {
      options.hour = 'numeric'
      afterHour = true
    } else if (token === 'ss') options.second = '2-digit'
    else if (token === 's') options.second = 'numeric'
    else if (raw === 'AM/PM' || raw === 'A/P') options.hour12 = true
  }
  if (options.hour !== undefined && options.hour12 === undefined) options.hour12 = false
  return options
}

function isDateCode(tokens: string): boolean {
  if (/[#0]/.test(tokens)) return false
  return /[dmyhs]/i.test(tokens)
}

function formatNumber(value: number, code: string, date1904: boolean, locale: string): string {
  if (/^general$/i.test(code.trim())) return generalFormat(value)
  if (/\[[hms]+\]/i.test(code)) return generalFormat(value)
  const sections = splitSections(code)
  let section = sections[0]
  let amount = value
  if (value === 0 && sections.length > 2) section = sections[2]
  if (value < 0 && sections.length > 1) {
    section = sections[1]
    amount = Math.abs(value)
  }
  const tokens = stripLiterals(section)
  if (isDateCode(tokens)) {
    return new Intl.DateTimeFormat(locale, dateOptions(tokens)).format(excelDate(value, date1904))
  }
  const plan = numericPlan(section)
  if (!plan) return generalFormat(value)
  return formatNumeric(amount, plan, locale)
}

export function formatValue(
  value: CellValue,
  fmt: number,
  formats: Map<number, string>,
  date1904: boolean,
  locale: string,
): string {
  if (value.kind === 'boolean') return value.value ? 'TRUE' : 'FALSE'
  if (value.kind === 'error') return value.text
  if (value.kind === 'text') return value.text
  const code = formats.get(fmt) ?? BUILTINS[fmt]
  if (code === undefined) return generalFormat(value.value)
  try {
    return formatNumber(value.value, code, date1904, locale)
  } catch {
    return generalFormat(value.value)
  }
}
