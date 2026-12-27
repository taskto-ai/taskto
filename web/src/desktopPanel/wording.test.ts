import { expect, test } from 'vitest'
import { type Catalog, mergeCatalogs } from '../i18n/merge'
import { readLocale } from '../test/locales'
import en from './locales/en'
import ptBR from './locales/pt-BR'
import { CODES } from './parts'

function strings(value: Catalog | string, path = ''): [string, string][] {
  if (typeof value === 'string') return [[path, value]]
  return Object.entries(value).flatMap(([key, child]) => strings(child, path ? `${path}.${key}` : key))
}

const offenders = (catalog: Catalog, pattern: RegExp) =>
  strings(catalog)
    .filter(([, text]) => pattern.test(text))
    .map(([key]) => key)

const web = { en: readLocale('en'), 'pt-BR': readLocale('pt-BR') }

test.each([
  ['en', en],
  ['pt-BR', ptBR],
] as const)('the panel’s %s strings follow the web app’s wording', (tag, catalog) => {
  expect(offenders(catalog, /['"·]/)).toEqual([])
  expect(offenders(catalog, /\blog ?in\b|\blog ?out\b|\bCLIs?\b|\bhash\b|Taskto/)).toEqual([])
  const { settings, shell } = web[tag]
  const pages = strings(catalog).flatMap(([, text]) => [...text.matchAll(/(\S+) → ([^.,:]+)/g)])
  expect(pages.length).toBeGreaterThan(0)
  for (const [, section, page] of pages) {
    expect(section).toBe(shell.sections.settings)
    expect(
      [settings.tabs.computers, settings.tabs.cliAccounts, settings.tabs.tokens].some((name) => page.startsWith(name)),
      page,
    ).toBe(true)
  }
})

test('the panel’s Portuguese keeps the words the web app chose', () => {
  expect(offenders(ptBR, /aplicativ|(?<!-)\bemails?\b|\bpap(?:el|éis)\b|pesquis|visualiz|\bligad|\bdeslig/i)).toEqual(
    [],
  )
})

test.each([en, ptBR])('every error with a message is one the panel recognises', (catalog) => {
  const errors = strings(catalog).flatMap(([key]) => key.match(/^panel\.errors\.(.+)$/)?.[1] ?? [])
  expect(errors.sort()).toEqual([...CODES, 'unknown'].sort())
})

test('the panel’s messages are not in the web app’s catalog', () => {
  expect(Object.keys(mergeCatalogs([en]))).toEqual(['panel'])
  for (const catalog of Object.values(web)) expect(catalog).not.toHaveProperty('panel')
})
