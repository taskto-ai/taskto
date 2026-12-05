import { readFileSync } from 'node:fs'
import { resolve } from 'node:path'
import { expect, test } from 'vitest'

const css = readFileSync(resolve(__dirname, 'Routines.css'), 'utf8')

const rules = [...css.matchAll(/([^{}@]+)\{([^{}]*)\}/g)].map((m) => ({
  selector: m[1].replace(/\/\*[\s\S]*?\*\//g, '').trim(),
  body: m[2],
}))

test('the routines’ wrapping choices have no reach beyond their rows, so a tap between two rows is never taken by the lower one', () => {
  const group = rules.find((r) => r.selector === '.ui-routine-segments' && /flex-wrap:\s*wrap/.test(r.body))
  expect(group?.body).toMatch(/--segment-reach:\s*0px/)
})
