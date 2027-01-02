import { numberFromText, trimSpace } from '../offline/text'

export type Calculation = { op: string; fields: string[]; decimals: number | null }
export type Calculated = { name: string; calculation: Calculation }
export type Refusal = { field: string; code: 'app_field_too_large' | 'app_field_too_small'; limit: number }
export type Results = { values: Map<string, number>; refusals: Refusal[] }

type Exact = { digits: bigint; scale: number }

const MAX_DIGITS = BigInt(Number.MAX_SAFE_INTEGER)
const ZERO = BigInt(0)
const TWO = BigInt(2)
const tens = (n: number) => BigInt(`1${'0'.repeat(n)}`)
const size = (n: bigint) => (n < ZERO ? -n : n)

export function calculatedFields(fields: readonly { name: string; calculation?: Calculation }[]): Calculated[] {
  return fields.flatMap(({ name, calculation }) => (calculation ? [{ name, calculation }] : []))
}

function numberOf(raw: unknown): number | undefined {
  const text = typeof raw === 'string' ? trimSpace(raw) : raw
  const n = typeof text === 'string' && text !== '' ? numberFromText(text) : text
  return typeof n === 'number' && Number.isFinite(n) ? n : undefined
}

function exactly(n: number): Exact {
  const [written, exponent = '0'] = String(n).split('e')
  const [whole, fraction = ''] = written.split('.')
  return { digits: BigInt(whole + fraction), scale: fraction.length - Number(exponent) }
}

function scaled({ digits, scale }: Exact, to: number): bigint {
  return digits * tens(to - scale)
}

function combine(op: string, a: Exact, b: Exact): Exact {
  if (op === 'multiply') return { digits: a.digits * b.digits, scale: a.scale + b.scale }
  const scale = Math.max(a.scale, b.scale)
  const [x, y] = [scaled(a, scale), scaled(b, scale)]
  return { digits: op === 'subtract' ? x - y : x + y, scale }
}

function rounded(exact: Exact, decimals: number): bigint {
  if (exact.scale <= decimals) return scaled(exact, decimals)
  const unit = tens(exact.scale - decimals)
  const whole = (size(exact.digits) * TWO + unit) / (unit * TWO)
  return exact.digits < ZERO ? -whole : whole
}

export function calculate(fields: readonly Calculated[], row: Readonly<Record<string, unknown>>): Results {
  const byName = new Map(fields.map((f) => [f.name, f.calculation]))
  const values = new Map<string, number>()
  const refusals: Refusal[] = []
  const visited = new Set<string>()
  const valueIn = (name: string): number | undefined => {
    const calculation = byName.get(name)
    if (!calculation) return Object.hasOwn(row, name) ? numberOf(row[name]) : undefined
    if (!visited.has(name)) {
      visited.add(name)
      work(name, calculation)
    }
    return values.get(name)
  }
  const work = (name: string, { op, fields: reads, decimals }: Calculation) => {
    const operands: Exact[] = []
    for (const read of reads) {
      const n = valueIn(read)
      if (n === undefined) return
      operands.push(exactly(n))
    }
    const places = decimals ?? 0
    const digits = rounded(
      operands.reduce((a, b) => combine(op, a, b)),
      places,
    )
    if (size(digits) > MAX_DIGITS) {
      const limit = Number(`${MAX_DIGITS}e-${places}`)
      refusals.push(
        digits < ZERO
          ? { field: name, code: 'app_field_too_small', limit: -limit }
          : { field: name, code: 'app_field_too_large', limit },
      )
      return
    }
    values.set(name, digits === ZERO ? 0 : Number(`${digits}e-${places}`))
  }
  for (const f of fields) valueIn(f.name)
  return { values, refusals }
}

export function withCalculated(
  fields: readonly { name: string; calculation?: Calculation }[],
  row: Readonly<Record<string, unknown>>,
): Record<string, unknown> {
  const calculated = calculatedFields(fields)
  const out = { ...row }
  for (const f of calculated) delete out[f.name]
  for (const [name, value] of calculate(calculated, row).values) out[name] = value
  return out
}
