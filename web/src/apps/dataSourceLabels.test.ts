import { readFileSync } from 'node:fs'
import { fileURLToPath } from 'node:url'
import { expect, test } from 'vitest'
import { readLocale } from '../test/locales'

const json = (path: string) => JSON.parse(readFileSync(fileURLToPath(new URL(path, import.meta.url)), 'utf8'))

const kinds: Record<string, string[]> = json('../../../internal/datasource/testdata/kinds.json')
const locales = { en: readLocale('en'), 'pt-BR': readLocale('pt-BR') }

const label = (locale: unknown, ...path: string[]): unknown =>
  path.reduce<unknown>(
    (at, key) => (typeof at === 'object' && at !== null ? (at as Record<string, unknown>)[key] : undefined),
    locale,
  )

test('the server lists at least one kind, so the labels below are checked against something', () => {
  expect(Object.keys(kinds).length).toBeGreaterThan(0)
})

for (const [name, locale] of Object.entries(locales)) {
  test(`every data source kind and output the server lists has a ${name} label`, () => {
    for (const [kind, outputs] of Object.entries(kinds)) {
      const base = ['apps', 'dataSources', 'kinds', kind]
      expect(label(locale, ...base, 'name'), `${kind} in ${name}`).toEqual(expect.any(String))
      for (const output of outputs)
        expect(label(locale, ...base, 'outputs', output), `${kind}.${output} in ${name}`).toEqual(expect.any(String))
    }
  })

  test(`the scopes the server gives a data source have a ${name} sentence`, () => {
    for (const scope of ['viewer', 'operator'])
      expect(label(locale, 'apps', 'dataSources', 'scope', scope), `${scope} in ${name}`).toEqual(expect.any(String))
  })
}
