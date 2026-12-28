import { readFileSync } from 'node:fs'
import { join } from 'node:path'
import { expect, test } from 'vitest'

const css = readFileSync(join(import.meta.dirname, 'Conversations.css'), 'utf8')

const coarseRule = (selector: string) => {
  const at = css.indexOf(`@media (pointer: coarse) {\n    ${selector} {`)
  if (at < 0) return ''
  const open = css.indexOf('{', at + '@media (pointer: coarse) {'.length)
  return css.slice(open, css.indexOf('}', open))
}

test.each([
  '.ui-chat-step-summary',
  '.ui-chat-tool-output > summary',
  '.ui-chat-changes-title',
  '.ui-chat-fold-summary',
])('on a touch screen the disclosure %s is at least the touch size high', (selector) => {
  expect(coarseRule(selector)).toContain('min-block-size: var(--control-touch)')
})
