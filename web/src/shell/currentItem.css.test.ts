import { readFileSync } from 'node:fs'
import { resolve } from 'node:path'
import { expect, test } from 'vitest'
import { PAGE_GROUNDS, TEXT_PAIRS } from '../ui/contrast'
import { contrast, parseColor, propsOf, resolve as resolveValue, rules } from '../ui/cssValues'

const read = (path: string) => readFileSync(resolve(__dirname, path), 'utf8')

const declarations = (css: string, selector: string) => {
  const rule = rules(css).find((r) => r.selector === selector)
  expect(rule, selector).toBeDefined()
  const body = css.slice(css.indexOf(`${selector} {`) + selector.length + 2)
  return body.slice(0, body.indexOf('}'))
}

const currentRules = [
  ['Shell.css', '.ui-shell-link[aria-current="page"]', 'shell-current', 'shell-highlight'],
  ['../settings/Settings.css', '.settings-nav-link[aria-current]', 'color-accent-soft', 'color-text'],
] as const

for (const [file, selector, ground, text] of currentRules) {
  test(`${selector} uses the selected colours without a hairline`, () => {
    const body = declarations(read(file), selector)
    expect(body).toContain(`background: var(--${ground})`)
    expect(body).toContain(`color: var(--${text})`)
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

test('the current settings item uses a tested pair on the page grounds', () => {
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
  expect(declarations(css, '.ui-shell-link:hover')).toMatch(/background:\s*var\(--shell-hover\)/)
  expect(declarations(css, '.ui-shell-link:focus-visible')).toMatch(/outline:.*var\(--shell-highlight\)/)
})

for (const scheme of ['light', 'dark'] as const) {
  test(`pine navigation keeps text, icons, counts and focus legible in ${scheme} mode`, () => {
    const theme = rules(read('../ui/themes/shell/pine.css'))
    const props = propsOf(theme, ':is(.ui-shell-sidebar, .ui-shell-bar)')
    const colour = (role: string) => parseColor(resolveValue(`var(--shell-${role})`, props, scheme))
    for (const ground of ['pine', 'hover', 'current']) {
      for (const text of ['text', 'muted', 'highlight']) {
        expect(contrast(colour(text), colour(ground)), `${text} on ${ground}`).toBeGreaterThanOrEqual(4.5)
      }
    }
    for (const ground of ['pine', 'hover']) {
      expect(contrast(colour('edge'), colour(ground)), `search edge on ${ground}`).toBeGreaterThanOrEqual(3)
    }
  })
}
