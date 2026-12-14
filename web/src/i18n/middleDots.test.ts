import { readdirSync, readFileSync } from 'node:fs'
import { join } from 'node:path'
import { expect, test } from 'vitest'
import en from './locales/en'
import ptBR from './locales/pt-BR'

const KEY_LISTS = ['palette.hint', 'palette.hintInPlace']

function strings(value: unknown, path: string): [string, string][] {
  if (typeof value === 'string') return [[path, value]]
  if (value && typeof value === 'object') {
    return Object.entries(value).flatMap(([key, child]) => strings(child, path ? `${path}.${key}` : key))
  }
  return []
}

function sources(dir: string): string[] {
  return readdirSync(dir, { withFileTypes: true }).flatMap((entry) => {
    const path = join(dir, entry.name)
    if (entry.isDirectory()) return entry.name === 'locales' || entry.name === 'test' ? [] : sources(path)
    return /\.(ts|tsx)$/.test(entry.name) && !/\.test\.tsx?$/.test(entry.name) ? [path] : []
  })
}

test.each([
  ['en', en],
  ['pt-BR', ptBR],
])('no %s string carries a middle dot, except the palette’s key lists', (_, locale) => {
  const offenders = strings(locale, '')
    .filter(([key, text]) => text.includes('·') && !KEY_LISTS.includes(key))
    .map(([key]) => key)
  expect(offenders).toEqual([])
})

test('no component joins or draws a middle dot', () => {
  const offenders = sources(join(import.meta.dirname, '..')).filter((file) => readFileSync(file, 'utf8').includes('·'))
  expect(offenders.map((file) => file.slice(join(import.meta.dirname, '..').length + 1))).toEqual([])
})
