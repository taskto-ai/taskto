import { readdirSync, readFileSync } from 'node:fs'
import { join, resolve } from 'node:path'
import { expect, test } from 'vitest'

const css = readFileSync(resolve(__dirname, 'Settings.css'), 'utf8')

const rules = [...css.matchAll(/([^{}@]+)\{([^{}]*)\}/g)].map((m) => ({
  selector: m[1].replace(/\/\*[\s\S]*?\*\//g, '').trim(),
  body: m[2],
}))

test('every grid in the settings says its columns, so none grows wider than its place', () => {
  const grids = rules.filter((r) => /display:\s*grid/.test(r.body))
  expect(grids.length).toBeGreaterThan(10)
  const unsized = grids.filter((r) => !/grid-template-columns:/.test(r.body)).map((r) => r.selector)
  expect(unsized).toEqual([])
})

test('the sections, panels and forms that hold a table or a long row may shrink below it', () => {
  for (const name of ['.settings-section', '.settings-panel-body', '.settings-form']) {
    const rule = rules.find((r) => r.selector === name)
    expect(rule?.body).toMatch(/grid-template-columns:\s*minmax\(0,\s*1fr\)/)
  }
})

test('the section picker on a narrow screen has a line under it, room before it and a background, so the page that scrolls under it is not cut at its edge', () => {
  const shown = rules.find((r) => r.selector === '.settings-picker' && /display:\s*block/.test(r.body))
  expect(shown?.body).toMatch(/padding:\s*var\(--space-2\) var\(--space-4\) var\(--space-3\)/)
  expect(shown?.body).toMatch(/border-block-end:\s*var\(--line-thin\) solid var\(--color-border\)/)
  expect(shown?.body).toMatch(/background:\s*var\(--color-bg\)/)
})

test('on a touch screen the links in the settings text are as tall as a finger', () => {
  const links = rules.find((r) => r.selector === '.settings-page a:not([class])')
  expect(links?.body).toMatch(/min-block-size:\s*var\(--control-touch\)/)
})

test('the menu folds into the picker while the page would get less than 640px beside the menu and the rail', () => {
  expect(css).toMatch(/@container settings \(max-width: 54\.5rem\) or \(max-height: 20rem\) \{\s*\.settings-frame/)
  const menu = 232
  const page = 640
  expect(54.5 * 16).toBe(menu + page)
})

test('where the page has room the audit log keeps a date and time on one line', () => {
  expect(css).toMatch(
    /@container settings-content \(min-width: 36rem\) \{\s*\.settings-audit-when > time \{\s*white-space: nowrap;/,
  )
})

test('a panel with text or a form in it is plain or padded, so nothing touches its edge', () => {
  const src = resolve(__dirname, '..')
  const panels = readdirSync(src, { recursive: true, encoding: 'utf8' })
    .filter((file) => file.endsWith('.tsx') && !file.endsWith('.test.tsx'))
    .flatMap((file) =>
      [...readFileSync(join(src, file), 'utf8').matchAll(/<Panel\s[^>]*settings-panel-body[^>]*>/g)].map((m) => ({
        file,
        tag: m[0],
      })),
    )
  expect(panels.length).toBeGreaterThan(10)
  expect(panels.filter(({ tag }) => !/\s(plain|padded)\s/.test(tag))).toEqual([])
})

test('a button placed straight in a page, a section, a panel or a form keeps its own width', () => {
  const rule = rules.find((r) => /^:is\(.*\.settings-section.*\) > \.ui-button$/.test(r.selector))
  expect(rule?.selector).toContain('.settings-page > .ui-page-inner')
  expect(rule?.selector).toContain('.settings-panel-body')
  expect(rule?.selector).toContain('.settings-form')
  expect(rule?.body).toMatch(/place-self:\s*start/)
})

test('a button beside a field that has a hint or an error lines up with the input, not with the text under it', () => {
  const row = rules.filter((r) => r.selector.includes('.settings-form-row:has(> .ui-field > :is('))
  expect(row.map((r) => r.selector).every((s) => s.includes('.ui-field-hint, .ui-field-live:not(:empty)'))).toBe(true)
  expect(row.find((r) => !r.selector.endsWith('> .ui-button'))?.body).toMatch(/align-items:\s*start/)
  expect(row.find((r) => r.selector.endsWith('> .ui-button'))?.body).toMatch(/margin-block-start:/)
})

test('a field before a panel in a small section keeps the room between two parts', () => {
  const rule = rules.find((r) => r.selector === '.settings-section[data-level="3"] > .ui-field:not(:last-child)')
  expect(rule?.body).toMatch(/margin-block-end:\s*var\(--space-2\)/)
})

test('on a phone a page says what it is for before its buttons, and a table of people gives its room to their names', () => {
  const phone = css.slice(css.indexOf('@container settings-content (max-width: 30rem)'))
  expect(phone).toMatch(/\.ui-page-header-actions \{\s*order: 1;/)
  expect(phone).toMatch(/\.settings-person > \.ui-avatar \{\s*display: none;/)
})
