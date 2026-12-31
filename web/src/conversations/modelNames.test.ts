import { expect, test } from 'vitest'
import { translatorFor } from '../i18n'
import en from '../i18n/locales/en'
import ptBR from '../i18n/locales/pt-BR'
import type { Catalog } from '../i18n/merge'
import { cliDefaultName, cliModelName, modelName, modelRefName, unavailableModel } from './modelNames'

const cli = { provider: 'cli-claude', name: 'Claude Code' }
const byDefault = { id: 'default', name: 'Claude Code (its default model)' }

test.each([
  ['en', en, 'Default model', 'Claude Code: default model', 'Default model (Claude Code, not available)'],
  ['pt-BR', ptBR, 'Modelo padrão', 'Claude Code: modelo padrão', 'Modelo padrão (Claude Code, indisponível)'],
])('in %s a coding agent’s default model has a name of the language', (locale, catalog, alone, whole, gone) => {
  const t = translatorFor(locale, catalog as unknown as Catalog)
  const ref = { provider: 'cli-claude', model_id: 'default' }
  expect(modelName(t, cli, byDefault)).toBe(alone)
  expect(modelRefName(t, ref)).toBe(alone)
  expect(cliModelName(t, cli, byDefault)).toBe(whole)
  expect(cliDefaultName(t, ref)).toBe(whole)
  expect(unavailableModel(t, ref)).toBe(gone)
})

test('every other model keeps the name it came with', () => {
  const t = translatorFor('pt-BR', ptBR as unknown as Catalog)
  expect(modelName(t, cli, { id: 'opus', name: 'opus' })).toBe('opus')
  expect(cliModelName(t, cli, { id: 'opus', name: 'opus' })).toBe('Claude Code: opus')
  expect(modelName(t, { provider: 'u2-home' }, { id: 'default', name: 'My default' })).toBe('My default')
  expect(cliDefaultName(t, { provider: 'u2-home', model_id: 'default' })).toBeUndefined()
  expect(modelRefName(t, { provider: 'cli-other', model_id: 'default' })).toBe('default')
})
