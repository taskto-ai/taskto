// @vitest-environment jsdom

import { readFileSync } from 'node:fs'
import { dirname, resolve } from 'node:path'
import { fileURLToPath } from 'node:url'
import { expect, test } from 'vitest'
import { THEME_COLOR } from './theme'

const page = new DOMParser().parseFromString(
  readFileSync(resolve(dirname(fileURLToPath(import.meta.url)), '../index.html'), 'utf8'),
  'text/html',
)

function inlineRules(): string {
  return [...page.head.querySelectorAll('style')].map((style) => style.textContent ?? '').join('\n')
}

test('the page paints the ground colour and a mark by itself, before the script or a stylesheet arrives', () => {
  const css = inlineRules()
  expect(css).toMatch(new RegExp(`html\\s*\\{\\s*background:\\s*${THEME_COLOR.light};`))
  expect(css).toMatch(
    new RegExp(`prefers-color-scheme:\\s*dark\\)\\s*\\{\\s*html\\s*\\{\\s*background:\\s*${THEME_COLOR.dark};`),
  )
  expect(page.querySelector('#root > .boot > svg')).not.toBeNull()
  expect(css).toMatch(/\.boot svg\s*\{[^}]*animation:\s*boot-spin\b/)
})

test('the mark stands still when the person asks for reduced motion', () => {
  const css = inlineRules()
  expect(css).toMatch(/prefers-reduced-motion:\s*reduce\)\s*\{\s*\.boot svg\s*\{\s*animation:\s*none;\s*\}\s*\}/)
})

test('the first paint has no text to translate and needs no file of its own', () => {
  const root = page.getElementById('root')
  expect(root).not.toBeNull()
  expect(root?.textContent?.trim()).toBe('')
  expect(inlineRules()).not.toMatch(/url\(|@import/)
})
