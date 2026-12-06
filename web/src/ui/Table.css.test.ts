import { readFileSync } from 'node:fs'
import { resolve } from 'node:path'
import { expect, test } from 'vitest'

const css = readFileSync(resolve(__dirname, 'Table.css'), 'utf8')

test('a focused scroll box draws its whole focus ring: the edge fade steps aside', () => {
  const rule = css.match(/\.ui-table-scroll\[data-more\]:focus-visible\s*\{([^}]*)\}/)
  expect(rule?.[1]).toMatch(/mask-image:\s*none/)
  const fades = [...css.matchAll(/\.ui-table-scroll\[data-more="[a-z]+"\](:dir\(rtl\))?\s*\{/g)]
  expect(fades.length).toBeGreaterThan(0)
  const stepAside = css.indexOf(rule?.[0] ?? '\0')
  for (const fade of fades) expect(fade.index).toBeLessThan(stepAside)
})
