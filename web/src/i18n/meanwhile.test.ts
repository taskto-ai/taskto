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

test('no English string says meanwhile', () => {
  const offenders = strings(en, '')
    .filter(([, text]) => /meanwhile/i.test(text))
    .map(([key]) => key)
  expect(offenders).toEqual([])
})

test('no Portuguese string says nesse meio tempo, meio-tempo or enquanto isso', () => {
  const offenders = strings(ptBR, '')
    .filter(([, text]) => /meio[ -]tempo|enquanto isso/i.test(text))
    .map(([key]) => key)
  expect(offenders).toEqual([])
})

const NEXT_STEP = [
  'bad_request',
  'content_type',
  'invalid_json',
  'payload_too_large',
  'not_found',
  'conversation_not_found',
  'member_not_found',
  'space_not_found',
  'workspace_not_found',
  'token_not_found',
  'skill_not_found',
  'routine_not_found',
  'integration_not_found',
  'invite_not_found',
  'shared_account_not_found',
  'provider_not_found',
  'app_integration_approval_not_found',
]

test.each([
  ['en', en],
  ['pt-BR', ptBR],
])('the %s messages that name what is missing or refused give a next step', (_, locale) => {
  const errors = locale.errors as Record<string, string>
  const offenders = NEXT_STEP.filter((code) => !errors[code] || errors[code].trim().split(/[.:]\s/).length < 2)
  expect(offenders).toEqual([])
})
