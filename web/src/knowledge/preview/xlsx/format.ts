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
  45: 'mm:ss',
  49: '@',
  37: '#,##0 ;(#,##0)',
  38: '#,##0 ;[Red](#,##0)',
  39: '#,##0.00;(#,##0.00)',
  40: '#,##0.00;[Red](#,##0.00)',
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

function scanFormat(code: string, dropMasked: boolean): string[] {
  const sections: string[] = ['']
  let quoted = false
  let bracketed = false
  for (const char of code) {
    if (char === '"') quoted = !quoted
    if (char === '[') bracketed = true
    if (char === ']') bracketed = false
    const masked = quoted || bracketed || char === ']'
    if (char === ';' && !masked) {
      sections.push('')
      continue
    }
    if (dropMasked && masked) continue
    sections[sections.length - 1] += char
  }
  return sections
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

function cutBarePercent(text: string): { text: string; bare: boolean } {
  let out = ''
  let quoted = false
  let escaped = false
  let bare = false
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
    if (char === '%' && !quoted) bare = true
    else out += char
  }
  return { text: out, bare }
}

function numericPlan(section: string): NumericPlan | null {
  let body = section.replace(/\[\$([^\]-]*)(?:-[^\]]*)?\]/g, (_all, symbol: string) => symbol)
  body = body.replace(/\[[^\]]*\]/g, '')
  const skeleton = skeletonOf(body)
  if (!skeleton) return null
  const { min, max } = decimalsOf(skeleton.digits)
  const raw = body.slice(0, skeleton.start) + body.slice(skeleton.end)
  const cut = cutBarePercent(raw)
  const text = cut.bare ? cut.text : raw
  return {
    percent: cut.bare,
    grouping: skeleton.digits.includes(','),
    scientific: /[Ee][+-]?[0#]/.test(body),
    min,
    max,
    prefix: text.slice(0, skeleton.start).replace(/"/g, '').replace(/[_*]/g, ''),
    suffix: text.slice(skeleton.start).replace(/"/g, '').replace(/[_*]/g, ''),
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
  const tokens = /(yyyy|yy|mmmm|mmm|mm|m|dd|d|hh|h|ss|s|AM\/PM|A\/P)/gi
  const found = [...code.matchAll(tokens)]
  for (let i = 0; i < found.length; i++) {
    const raw = found[i][0]
    const token = raw.toLowerCase()
    const next = found[i + 1]?.[0].toLowerCase() ?? ''
    const prev = i > 0 ? found[i - 1][0].toLowerCase() : ''
    if (token === 'yyyy') options.year = 'numeric'
    else if (token === 'yy') options.year = '2-digit'
    else if (token === 'mmmm') options.month = 'long'
    else if (token === 'mmm') options.month = 'short'
    else if (token === 'mm' || token === 'm') {
      const minute = /[hs]/.test(prev) || next.startsWith('s')
      options[minute ? 'minute' : 'month'] = token === 'mm' ? '2-digit' : 'numeric'
    } else if (token === 'dd' || token === 'd') {
      options.day = token === 'dd' ? '2-digit' : 'numeric'
    } else if (token === 'hh' || token === 'h') {
      options.hour = token === 'hh' ? '2-digit' : 'numeric'
    } else if (token === 'ss' || token === 's') {
      options.second = token === 'ss' ? '2-digit' : 'numeric'
    } else if (raw === 'AM/PM' || raw === 'A/P') options.hour12 = true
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
  const sections = scanFormat(code, false)
  let section = sections[0]
  let amount = value
  if (value === 0 && sections.length > 2) section = sections[2]
  if (value < 0 && sections.length > 1) {
    section = sections[1]
    amount = Math.abs(value)
  }
  const tokens = scanFormat(section, true)[0]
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
