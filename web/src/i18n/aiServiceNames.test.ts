import { expect, test } from 'vitest'
import en from './locales/en'

test('AI services are not called model providers outside the search keywords', () => {
  const allow = new Set(['palette.keywords.providers', 'palette.keywords.settingsProviders'])
  const found: string[] = []
  const visit = (value: unknown, path: string) => {
    if (typeof value === 'string') {
      if (/model[ -]providers?/i.test(value) && !allow.has(path)) found.push(path)
    } else if (value && typeof value === 'object') {
      for (const [key, child] of Object.entries(value)) visit(child, path ? `${path}.${key}` : key)
    }
  }
  visit(en, '')
  expect(found).toEqual([])
})

test('the palette still finds the AI services page by the old words', () => {
  const keywords = en.palette.keywords
  expect(keywords.providers).toContain('model providers')
  expect(keywords.settingsProviders).toContain('model providers')
})
