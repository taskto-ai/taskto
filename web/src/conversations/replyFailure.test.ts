import { readFileSync } from 'node:fs'
import { resolve } from 'node:path'
import { expect, test } from 'vitest'
import { type ReplyFailure, redact, replyFailure } from './replyFailure'

type Fixtures = {
  classifications: { said: string; reason: '' | Exclude<ReplyFailure, 'other'> }[]
  redactions: { said: string; redacted: string }[]
}

const fixtures: Fixtures = JSON.parse(
  readFileSync(resolve(__dirname, '../../../internal/conversations/testdata/failure_reasons.json'), 'utf8'),
)

test('the shared fixtures are not empty', () => {
  expect(fixtures.classifications.length).toBeGreaterThan(0)
  expect(fixtures.redactions.length).toBeGreaterThan(0)
})

test.each(fixtures.classifications.map((c) => [c.said, c.reason || 'other'] as const))(
  '%j is read as %s, as the server reads it',
  (said, kind) => {
    expect(replyFailure(said)).toBe(kind)
  },
)

test.each(fixtures.redactions.map((c) => [c.said, c.redacted] as const))(
  '%j is redacted to %j, as the server redacts it',
  (said, redacted) => {
    expect(redact(said)).toBe(redacted)
  },
)
