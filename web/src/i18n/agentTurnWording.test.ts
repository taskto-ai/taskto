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

const SERVER_ADMIN = 'settings.server.'
const IDIOM = new Set(['apps.agentConsent.limit'])
const TURN_NOUN =
  /\b(?:an?|the|this|that|its|their|last|current|next|each|every|agent|another|any|your|one|whose)\s+turns?\b|\bturns\s+(?:are|run|ended|timed|wait)\b/i

test('no English string outside Server admin calls an agent’s reply a turn', () => {
  const offenders = strings(en, '')
    .filter(([key, text]) => !key.startsWith(SERVER_ADMIN) && !IDIOM.has(key) && TURN_NOUN.test(text))
    .map(([key]) => key)
  expect(offenders).toEqual([])
})

test('no Portuguese string outside Server admin says turno or rodada', () => {
  const offenders = strings(ptBR, '')
    .filter(([key, text]) => !key.startsWith(SERVER_ADMIN) && /\b(?:turnos?|rodadas?)\b/i.test(text))
    .map(([key]) => key)
  expect(offenders).toEqual([])
})

test('the turn test catches the noun it is written for', () => {
  expect(TURN_NOUN.test('Agent turns are limited to 5 a day.')).toBe(true)
  expect(TURN_NOUN.test('After the last turn: 5 tokens.')).toBe(true)
  expect(TURN_NOUN.test('Turn it on, then turn back.')).toBe(false)
})

test('an app that is switched off is never called offline in a sentence about the app', () => {
  const keys = [
    'home.unavailable.offline',
    'home.pinState.offline',
    'errors.app_effect_app_offline',
    'errors.integration_event_app_offline',
    'offline.attention.archived',
    'apps.roles.publisherHelp',
  ]
  const lookup = (locale: unknown, key: string) =>
    key.split('.').reduce<unknown>((node, part) => (node as Record<string, unknown>)?.[part], locale) as string
  for (const [name, locale] of [
    ['en', en],
    ['pt-BR', ptBR],
  ] as const) {
    expect(keys.filter((key) => typeof lookup(locale, key) !== 'string')).toEqual([])
    const offenders = keys.filter((key) => /offline|fora do ar|no ar/i.test(lookup(locale, key)))
    expect({ name, offenders }).toEqual({ name, offenders: [] })
  }
})
