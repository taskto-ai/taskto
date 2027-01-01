import type { Key, T } from '../i18n'
import type { Calculation } from './calculations'

const WORDS: Record<string, Key> = {
  add: 'apps.calculation.add',
  subtract: 'apps.calculation.subtract',
  multiply: 'apps.calculation.multiply',
}

export function calculationText(calculation: Calculation, t: T, labelOf: (name: string) => string): string {
  const word = WORDS[calculation.op]
  const names = calculation.fields.map(labelOf)
  return t('apps.calculation.rule', {
    expression: word ? names.reduce((a, b) => t(word, { a, b })) : names.join(', '),
    count: calculation.decimals ?? 0,
  })
}
