import { readFileSync } from 'node:fs'
import { resolve } from 'node:path'
import { expect, test } from 'vitest'

const css = readFileSync(resolve(__dirname, 'ScrollCue.css'), 'utf8')

test('a focused scroll box draws its whole focus ring: the edge fade steps aside', () => {
  const rule = css.match(/\.ui-scroll-cue\[data-more\]:focus-visible\s*\{([^}]*)\}/)
  expect(rule?.[1]).toMatch(/mask-image:\s*none/)
  const fades = [...css.matchAll(/\.ui-scroll-cue\[data-more="[a-z]+"\](:dir\(rtl\))?\s*\{/g)]
  expect(fades.length).toBeGreaterThan(0)
  const stepAside = css.indexOf(rule?.[0] ?? '\0')
  for (const fade of fades) expect(fade.index).toBeLessThan(stepAside)
})

test('the board and the table share the fade, and the board is the other scroll box that wears it', () => {
  const board = readFileSync(resolve(__dirname, '../boards/BoardView.tsx'), 'utf8')
  const table = readFileSync(resolve(__dirname, 'Table.tsx'), 'utf8')
  expect(board).toMatch(/className="ui-board-columns ui-scroll-cue"\s+data-more=\{more\}/)
  expect(table).toMatch(/ui-table-scroll ui-scroll-cue/)
})
