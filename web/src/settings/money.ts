import type { Format } from '../i18n'

export type Exponents = Record<string, number>

export function money(f: Format, exponents: Exponents, minor: number, currency: string): string {
  const digits = exponents[currency] ?? 2
  return f.number(minor / 10 ** digits, {
    style: 'currency',
    currency,
    minimumFractionDigits: digits,
    maximumFractionDigits: digits,
  })
}

const decimalText = /^(-?)(\d+)(?:\.(\d+))?$/
const maxFractionDigits = 21

export function decimalMoney(f: Format, amount: string, currency: string): string {
  const match = decimalText.exec(amount)
  if (!match || (match[3]?.length ?? 0) > maxFractionDigits) return `${amount} ${currency}`
  const [, sign, whole, fraction = ''] = match
  const digits = fraction.length
  const sample = new Intl.NumberFormat(f.locale, {
    style: 'currency',
    currency,
    minimumFractionDigits: digits,
    maximumFractionDigits: digits,
  }).formatToParts(sign ? -1234.5 : 1234.5)
  const wholeText = new Intl.NumberFormat(f.locale).format(BigInt(whole))
  const fractionText =
    digits === 0
      ? ''
      : new Intl.NumberFormat(f.locale, { useGrouping: false, minimumIntegerDigits: digits }).format(BigInt(fraction))
  let wrote = false
  return sample
    .map((part) => {
      if (part.type === 'integer' || part.type === 'group') {
        if (wrote) return ''
        wrote = true
        return wholeText
      }
      return part.type === 'fraction' ? fractionText : part.value
    })
    .join('')
}

export function amounts(f: Format, exponents: Exponents, minor: number, currencies: string[]): string {
  return f.list(currencies.map((c) => money(f, exponents, minor, c)))
}

function scaled(amount: string): bigint | null {
  const match = decimalText.exec(amount)
  if (!match || match[1] || (match[3]?.length ?? 0) > maxFractionDigits) return null
  return BigInt(match[2] + (match[3] ?? '').padEnd(maxFractionDigits, '0'))
}

export function reaches(spent: string, cap: string): boolean {
  const a = scaled(spent)
  const b = scaled(cap)
  return a !== null && b !== null && a >= b
}

export function share(spent: string, cap: string): number {
  const a = scaled(spent)
  const b = scaled(cap)
  if (a === null || b === null) return 0
  if (b === 0n) return 1
  return Number((a * 10000n) / b) / 10000
}
