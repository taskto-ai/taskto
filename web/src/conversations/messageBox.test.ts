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

test('green is left to Send and the selected item: the box, its lift and its focus ring are neutral', () => {
  const tokens = readFileSync(resolve(__dirname, '../ui/tokens.css'), 'utf8')
  expect(tokens).toMatch(/--shadow-lift:\s*0 var\(--lift-press\) 0 var\(--color-rule\);/)
  const green = /--color-(accent|accent-edge|accent-soft|link|focus|node)\b/
  for (const selector of [
    '.ui-chat-box',
    '.ui-chat-box:focus-within',
    '.ui-chat-input-agent-name',
    '.ui-chat-toolbar-chip',
    '.ui-chat-mark',
  ]) {
    expect(rule(selector), selector).not.toBe('')
    expect(rule(selector), selector).not.toMatch(green)
  }
  expect(rule('.ui-chat-box:focus-within')).toMatch(/var\(--color-border-strong\)/)
})

test('the message box adds no motion', () => {
  const box = rule('.ui-chat-box')
  expect(box).not.toMatch(/transition|animation|transform/)
})
