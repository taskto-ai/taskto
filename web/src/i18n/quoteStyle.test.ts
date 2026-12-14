import { readdirSync, readFileSync } from 'node:fs'
import { join } from 'node:path'
import { expect, test } from 'vitest'
import en from './locales/en'
import ptBR from './locales/pt-BR'

function strings(value: unknown, path: string): [string, string][] {
  if (typeof value === 'string') return [[path, value]]
  if (value && typeof value === 'object') {
    return Object.entries(value).flatMap(([key, child]) => strings(child, path ? `${path}.${key}` : key))
  }
  return []
}

const STRAIGHT = /'|"|&quot;|&apos;|&#3[49];|[′″]/

const mailDir = join(import.meta.dirname, '..', '..', '..', 'internal', 'mail', 'locales')

test.each([
  ['en', en],
  ['pt-BR', ptBR],
])('no %s string has a straight apostrophe or a straight double quote', (_, locale) => {
  const offenders = strings(locale, '')
    .filter(([, text]) => STRAIGHT.test(text))
    .map(([key]) => key)
  expect(offenders).toEqual([])
})

test.each(readdirSync(mailDir).filter((name) => name.endsWith('.json')))(
  'no mail template string in %s has a straight apostrophe or a straight double quote',
  (name) => {
    const catalog: unknown = JSON.parse(readFileSync(join(mailDir, name), 'utf8'))
    const offenders = strings(catalog, '')
      .filter(([, text]) => STRAIGHT.test(text))
      .map(([key]) => key)
    expect(offenders).toEqual([])
  },
)

test('the rule catches what it is for', () => {
  expect(STRAIGHT.test("can't")).toBe(true)
  expect(STRAIGHT.test('say "hi"')).toBe(true)
  expect(STRAIGHT.test('can’t, “hi”')).toBe(false)
})
