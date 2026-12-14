import { readFileSync } from 'node:fs'
import { resolve } from 'node:path'
import { expect, test } from 'vitest'

const css = readFileSync(resolve(__dirname, 'Conversations.css'), 'utf8')

function rule(selector: string): string {
  const start = css.split('\n').findIndex((line) => line.trim() === `${selector} {`)
  if (start < 0) return ''
  const rest = css.split('\n').slice(start + 1)
  const end = rest.findIndex((line) => line.trim() === '}')
  return rest.slice(0, end).join('\n')
}

test('the message box has the ink line and the hard lift', () => {
  const box = rule('.ui-chat-box')
  expect(box).toMatch(/border:\s*var\(--line-strong\) solid var\(--color-rule\)/)
  expect(box).toMatch(/box-shadow:\s*var\(--shadow-lift\)/)
})

test('the message box is no taller than with a thin line', () => {
  for (const match of css.matchAll(/\.ui-chat-box \{[^}]*?padding:\s*([^;]+);/g)) {
    expect(match[1]).toMatch(/var\(--line-strong\)/)
    expect(match[1]).toMatch(/var\(--line-thin\)/)
  }
})

test('the focus ring keeps clear of the lift', () => {
  expect(rule('.ui-chat-box:focus-within')).toMatch(
    /outline-offset:\s*calc\(var\(--line-focus-offset\) \+ var\(--lift-press\)\)/,
  )
})

test('a note and a disabled box are flat, so they differ from a message box', () => {
  expect(rule('.ui-chat-box[data-mode="note"]')).toMatch(/box-shadow:\s*none/)
  expect(rule('.ui-chat-box[data-disabled]')).toMatch(/box-shadow:\s*none/)
})

test('the message box adds no motion', () => {
  const box = rule('.ui-chat-box')
  expect(box).not.toMatch(/transition|animation|transform/)
})
