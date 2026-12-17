import { expect, test } from 'vitest'
import { splitLeadingHeading } from './leadingHeading'

test('a setext opening heading is removed whole, and a later heading is kept', () => {
  expect(splitLeadingHeading('Plan\n====\n\nText.\n\n# Steps\n\nGo.')).toEqual({
    title: 'Plan',
    level: 1,
    rest: '\nText.\n\n# Steps\n\nGo.',
  })
})

test('a setext opening heading alone is the title', () => {
  expect(splitLeadingHeading('Plan\n---\n\nText.')).toEqual({ title: 'Plan', level: 2, rest: '\nText.' })
})

test('a setext heading of two lines is removed whole', () => {
  expect(splitLeadingHeading('Big\nplan\n===\nText.')).toEqual({ title: 'Big\nplan', level: 1, rest: 'Text.' })
})

test('an ATX opening heading is removed as before, with the blank lines above it', () => {
  expect(splitLeadingHeading('\n\n# Plan\n\nText.\n\n## Steps')).toEqual({
    title: 'Plan',
    level: 1,
    rest: '\n\n\nText.\n\n## Steps',
  })
})

test('a document that does not open with a heading has no title', () => {
  expect(splitLeadingHeading('Text.\n\n# Later')).toBeNull()
})
