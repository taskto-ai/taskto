import { readFileSync } from 'node:fs'
import { join } from 'node:path'
import { expect, test } from 'vitest'

const css = readFileSync(join(import.meta.dirname, 'Conversations.css'), 'utf8')

const coarseRule = (selector: string) => {
  const escaped = selector.replace(/[.>[\]]/g, '\\$&')
  const match = css.match(new RegExp(`@media \\(pointer: coarse\\) \\{\\s*${escaped} \\{([^}]*)\\}`))
  return match?.[1] ?? ''
}

test.each(['.ui-chat-tool-output > summary', '.ui-chat-changes-title', '.ui-chat-fold-summary'])(
  'on a touch screen the disclosure %s is at least the touch size high',
  (selector) => {
    expect(coarseRule(selector)).toMatch(/min-block-size: var\(--control-touch\)/)
  },
)
