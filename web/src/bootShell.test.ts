import { readFileSync } from 'node:fs'
import { expect, test } from 'vitest'
import { THEME_COLOR } from './theme'

const html = readFileSync(new URL('../index.html', import.meta.url), 'utf8')
const head = html.slice(0, html.indexOf('</head>'))
const body = html.slice(html.indexOf('<body'))

function inlineRules(): string {
  return [...head.matchAll(/<style>([\s\S]*?)<\/style>/g)].map((m) => m[1]).join('\n')
}

test('the page paints the ground colour and a mark by itself, before the script or a stylesheet arrives', () => {
  const css = inlineRules()
  expect(css).toMatch(new RegExp(`html\\s*\\{\\s*background:\\s*${THEME_COLOR.light};`))
  expect(css).toMatch(
    new RegExp(`prefers-color-scheme:\\s*dark\\)\\s*\\{\\s*html\\s*\\{\\s*background:\\s*${THEME_COLOR.dark};`),
  )
  const root = /<div id="root">([\s\S]*?)<\/div>\s*<script/.exec(body)
  expect(root?.[1]).toContain('class="boot"')
})

test('the first paint has no text to translate and needs no file of its own', () => {
  const root = /<div id="root">([\s\S]*?)<\/div>\s*<script/.exec(body)
  const text = (root?.[1] ?? '').replace(/<[^>]*>/g, '').trim()
  expect(text).toBe('')
  expect(inlineRules()).not.toMatch(/url\(|@import/)
})
