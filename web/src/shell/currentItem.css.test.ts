import { readFileSync } from 'node:fs'
import { resolve } from 'node:path'
import { expect, test } from 'vitest'
import { PAGE_GROUNDS, TEXT_PAIRS } from '../ui/contrast'
import { rules } from '../ui/cssValues'

const read = (path: string) => readFileSync(resolve(__dirname, path), 'utf8')

const declarations = (css: string, selector: string) => {
  const rule = rules(css).find((r) => r.selector === selector)
  expect(rule, selector).toBeDefined()
  const body = css.slice(css.indexOf(`${selector} {`) + selector.length + 2)
  return body.slice(0, body.indexOf('}'))
}

const currentRules = [
  ['Shell.css', '.ui-shell-link[aria-current="page"]'],
  ['../settings/Settings.css', '.settings-nav-link[aria-current="page"]'],
] as const

for (const [file, selector] of currentRules) {
  test(`${selector} is the soft mint, with no hairline`, () => {
    const body = declarations(read(file), selector)
    expect(body).toMatch(/background:\s*var\(--color-accent-soft\)/)
    expect(body).toMatch(/color:\s*var\(--color-text\)/)
    expect(body).not.toMatch(/box-shadow|border/)
  })

  test(`${selector} does not change the label's weight, so its width stays`, () => {
    expect(declarations(read(file), selector)).not.toMatch(/font/)
  })
}

test('a sidebar label wraps instead of being cut beside its badge', () => {
  const body = declarations(read('Shell.css'), '.ui-shell-link-label')
  expect(body).not.toMatch(/text-overflow|white-space:\s*nowrap/)
  expect(body).toMatch(/overflow-wrap:\s*anywhere/)
  expect(body).toMatch(/min-inline-size:\s*0/)
})

test('the text of the current item is a tested pair on the sidebar and the page grounds', () => {
  const grounds = TEXT_PAIRS.filter((set) => set.fg.includes('text')).flatMap((set) => set.on)
  expect(grounds).toEqual(
    expect.arrayContaining([
      ['accent-soft', 'bg'],
      ['accent-soft', 'bg-sunken'],
    ]),
  )
  expect(PAGE_GROUNDS).toEqual(expect.arrayContaining([['accent-soft', 'bg-sunken']]))
})

test('hover and focus of a link stay apart from the current one', () => {
  const css = read('Shell.css')
  expect(declarations(css, '.ui-shell-link:hover')).toMatch(/background:\s*var\(--color-hover\)/)
  expect(declarations(css, '.ui-shell-link:focus-visible')).toMatch(/outline:/)
})
