import { readFileSync } from 'node:fs'
import { join } from 'node:path'
import { expect, test } from 'vitest'

const css = readFileSync(join(__dirname, 'AuthLayout.css'), 'utf8').replace(/\/\*[\s\S]*?\*\//g, '')

test('on a touch screen the Show button keeps the 44px target; only what it draws keeps inside the field', () => {
  const coarse = css.slice(css.indexOf('@media (pointer: coarse)'))
  const block = coarse.slice(0, coarse.indexOf('\n  }\n') + 4)
  const button = block.match(/\.ui-auth-password > \.ui-button \{([^}]+)\}/)?.[1]
  expect(button).toBeDefined()
  expect(button).not.toMatch(/block-size|height/)
  expect(button).toMatch(/background-clip:\s*content-box/)
  expect(block).toMatch(/outline-offset:\s*calc\(var\(--space-1\) \* -1\)/)
})
