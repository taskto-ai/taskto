import { expect, it } from 'vitest'
import en from './locales/en'
import ptBR from './locales/pt-BR'

function strings(value: unknown, path = ''): [string, string][] {
  if (typeof value === 'string') return [[path, value]]
  if (value && typeof value === 'object') {
    return Object.entries(value).flatMap(([key, child]) => strings(child, path ? `${path}.${key}` : key))
  }
  return []
}

const repositoryFiles =
  /\b(?:docs|deploy)\/[\w./-]+|\binstall\.md\b|\bcli-workers\.md\b|\bcompose\.ya?ml\b|\brunbook\b/i
const internalWords =
  /\bhash\b|\bcensus\b|\bcenso\b|egress policy|embeddings endpoint|endpoint de embeddings|next request|\brequisi[cç](?:ão|ões)\b/i

it.each([
  ['en', en],
  ['pt-BR', ptBR],
])('%s strings name no repository file', (_, locale) => {
  const found = strings(locale)
    .filter(([, text]) => repositoryFiles.test(text))
    .map(([path]) => path)
  expect(found).toEqual([])
})

it.each([
  ['en', en],
  ['pt-BR', ptBR],
])('%s strings use no word only the code uses', (_, locale) => {
  const found = strings(locale)
    .filter(([, text]) => internalWords.test(text))
    .map(([path]) => path)
  expect(found).toEqual([])
})
