import { expect, test } from 'vitest'
import en from './locales/en'

const walk = (visit: (value: string, path: string) => void) => {
  const go = (value: unknown, path: string) => {
    if (typeof value === 'string') visit(value, path)
    else if (value && typeof value === 'object') {
      for (const [key, child] of Object.entries(value)) go(child, path ? `${path}.${key}` : key)
    }
  }
  go(en, '')
}

test('Library labels use the current names', () => {
  const oldNames = /knowledge[ -]base|team spaces?|private spaces?/i
  walk((value, path) => {
    if (path !== 'palette.keywords.goKnowledge') expect(value, path).not.toMatch(oldNames)
  })
})

const uploadsPage = new Set([
  'files.mine.title',
  'files.mine.moveHere',
  'knowledge.emptyHelpPrivate',
  'knowledge.doc.backToFiles',
  'conversations.attach.fromFiles',
  'conversations.attach.unavailable',
  'conversations.attach.once',
  'conversations.attach.hint',
  'conversations.attach.ruleWhere',
  'conversations.attach.saved',
  'pwa.share.review',
  'settings.tokens.attach',
  'settings.tokens.scopeHint',
])

test('My files names the uploads page only', () => {
  const found: string[] = []
  walk((value, path) => {
    if (/my files/i.test(value)) found.push(path)
  })
  expect(found.filter((path) => !uploadsPage.has(path))).toEqual([])
  expect([...uploadsPage].filter((path) => !found.includes(path))).toEqual([])
})

test('a person’s private space is labelled Mine', () => {
  expect(en.knowledge.spaces.private).toBe('Mine')
  expect(en.knowledge.destination.private).toBe('Mine')
})
