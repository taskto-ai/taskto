import { readFileSync } from 'node:fs'
import { join } from 'node:path'
import { expect, test } from 'vitest'

const css = (file: string) => readFileSync(join(__dirname, '..', file), 'utf8')

function block(text: string, selector: string): string {
  const start = text.indexOf(`${selector} {`)
  expect(start, selector).toBeGreaterThanOrEqual(0)
  return text.slice(start, text.indexOf('}', start))
}

test('the desk drop zone is a translucent mix of theme roles with a solid edge, danger when refused, so the page shows through it', () => {
  const desk = css('desk/desk.css')
  const zone = block(desk, '.desk-drop-zone')
  const refused = block(desk, '.desk-drop-zone[data-refused]')
  expect(zone).toMatch(/background: color-mix\(in srgb, var\(--color-accent\) \d+%, transparent\)/)
  expect(zone).toMatch(/border: 0\.125rem solid var\(--color-accent-edge\)/)
  expect(refused).toMatch(/background: color-mix\(in srgb, var\(--color-danger\) \d+%, transparent\)/)
  expect(refused).toContain('border-color: var(--color-danger)')
  for (const rule of [zone, refused]) {
    expect(rule).not.toMatch(/-soft/)
    expect(rule).not.toMatch(/#[0-9a-f]{3,8}\b|rgba?\(/i)
  }
})

test('the insertion mark is a theme-role line, placed with logical properties, that stops moving under reduced motion', () => {
  const boards = css('boards/boards.css')
  const mark = block(boards, '.ui-board-card[data-landing]::after')
  expect(mark).toContain('background: var(--color-accent-edge)')
  expect(mark).toContain('block-size: var(--line-focus)')
  expect(mark).toContain('inset-inline: 0')
  expect(mark).toContain('animation: ui-board-landing var(--duration-fast) var(--ease-out)')
  expect(mark).not.toMatch(/\b(top|left|right|bottom|height|width)\s*:/)
  const reduced = boards.slice(boards.indexOf('@media (prefers-reduced-motion: reduce)'))
  expect(block(reduced, '.ui-board-card[data-landing]::after')).toContain('animation: none')
})
