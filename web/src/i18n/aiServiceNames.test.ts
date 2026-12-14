import { expect, test } from 'vitest'
import en from './locales/en'
import ptBR from './locales/pt-BR'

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

test('AI services are not called provider accounts', () => {
  const found: string[] = []
  const visit = (value: unknown, path: string) => {
    if (typeof value === 'string') {
      if (/provider accounts?|contas? de provedor/i.test(value)) found.push(path)
    } else if (value && typeof value === 'object') {
      for (const [key, child] of Object.entries(value)) visit(child, path ? `${path}.${key}` : key)
    }
  }
  visit(en, '')
  visit(ptBR, '')
  expect(found).toEqual([])
})

test('the AI services page and the search settings say AI service', () => {
  expect(en.settings.providers.add).toBe('Add an AI service')
  expect(en.settings.providers.ownTitle).toBe('Your own AI services')
  expect(en.settings.providers.none).toBe('No AI services yet.')
  expect(en.settings.search.account).toBe('AI service')
  expect(en.settings.search.provider).toBe('AI service')
  const pt = ptBR as unknown as { settings: Record<string, Record<string, string>> }
  expect(pt.settings.providers.add).toBe('Adicionar um serviço de IA')
  expect(pt.settings.search.account).toBe('Serviço de IA')
  expect(pt.settings.search.provider).toBe('Serviço de IA')
  expect(en.settings.providers.newAccount).toBe('New AI service')
})

test('the palette still finds the AI services page by the old words', () => {
  const keywords = en.palette.keywords
  expect(keywords.providers).toContain('model providers')
  expect(keywords.settingsProviders).toContain('model providers')
})
