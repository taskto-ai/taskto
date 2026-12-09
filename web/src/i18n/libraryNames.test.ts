import { expect, test } from 'vitest'
import en from './locales/en.json'

test('Library labels use the current names', () => {
  const oldNames = /knowledge[ -]base|team spaces?|private spaces?/i
  const visit = (value: unknown, path: string) => {
    if (typeof value === 'string') {
      if (path !== 'palette.keywords.goKnowledge') expect(value, path).not.toMatch(oldNames)
    } else if (value && typeof value === 'object') {
      for (const [key, child] of Object.entries(value)) visit(child, path ? `${path}.${key}` : key)
    }
  }
  visit(en, '')
})
