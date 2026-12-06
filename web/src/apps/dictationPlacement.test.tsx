// @vitest-environment jsdom

import { readFileSync } from 'node:fs'
import { join } from 'node:path'
import { cleanup, render, screen } from '@testing-library/react'
import { afterEach, expect, test, vi } from 'vitest'
import { forgetSharedDictationStatus } from '../conversations/Dictation'
import { fakeFetch } from '../test/fakes'
import { FieldDictation } from './FieldDictation'
import { MarkdownField } from './MarkdownInput'
import { TextDictation } from './TextDictation'

afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
  forgetSharedDictationStatus()
})

const css = readFileSync(join(__dirname, 'capture.css'), 'utf8')
const declared = (selector: string, value: RegExp) => {
  const at = css.indexOf(`${selector} {`)
  return at >= 0 && value.test(css.slice(at, css.indexOf('}', at)))
}

function textField(): HTMLElement {
  const root = document.createElement('div')
  root.innerHTML = '<a2ui-basic-textfield><label for="n">Notes</label><input id="n" type="text"></a2ui-basic-textfield>'
  document.body.appendChild(root)
  return root
}

test('a text field’s microphone is put in the field’s own grid, as a child of the field', async () => {
  fakeFetch({ 'GET /api/workspaces/1/dictation': { body: { engine: 'local', max_seconds: 600 } } })
  const root = textField()
  render(<TextDictation root={root} workspace={1} />)
  const mic = await screen.findByRole('button', { name: 'Dictate into Notes' })
  const host = root.querySelector('a2ui-basic-textfield') as HTMLElement
  expect(host.classList.contains('ui-dictate-host')).toBe(true)
  expect(mic.closest('.ui-dictate-slot')?.parentElement).toBe(host)
  root.remove()
})

test('a MarkdownInput’s microphone is put in the editor’s own grid too', async () => {
  fakeFetch({ 'GET /api/workspaces/1/dictation': { body: { engine: 'local', max_seconds: 600 } } })
  const root = document.createElement('div')
  document.body.appendChild(root)
  render(<MarkdownField label="Notes" value="" onChange={() => {}} />, { container: root })
  render(<TextDictation root={root} workspace={1} />)
  await screen.findByRole('button', { name: 'Dictate into Notes' })
  const host = root.querySelector('.ui-app-markdown-input') as HTMLElement
  expect(host.classList.contains('ui-dictate-host')).toBe(true)
  root.remove()
})

test('a field that is gone, or a page that stops dictating, leaves no grid behind', async () => {
  fakeFetch({ 'GET /api/workspaces/1/dictation': { body: { engine: 'local', max_seconds: 600 } } })
  const root = textField()
  const host = root.querySelector('a2ui-basic-textfield') as HTMLElement
  const { unmount } = render(<TextDictation root={root} workspace={1} />)
  await screen.findByRole('button', { name: 'Dictate into Notes' })
  expect(host.classList.contains('ui-dictate-host')).toBe(true)
  unmount()
  expect(host.classList.contains('ui-dictate-host')).toBe(false)
  expect(root.querySelector('.ui-dictate-slot')).toBeNull()
  root.remove()
})

test('the stylesheet puts the slot on the label’s row, and a long note on a row of its own', () => {
  expect(declared('.ui-dictate-host > .ui-dictate-slot', /grid-row: 1/)).toBe(true)
  expect(declared('.ui-dictate-host > .ui-dictate-slot', /grid-column: 2/)).toBe(true)
  expect(
    declared('.ui-dictate-host > .ui-dictate-slot:has(.ui-dictate-error, .ui-dictate-long)', /grid-column: 1 \/ -1/),
  ).toBe(true)
})

test('a text field’s host is a grid even against the library’s own flex column', () => {
  const library = readFileSync(join(__dirname, '..', 'ui', 'a2ui.css'), 'utf8')
  const at = library.indexOf('.ui-app a2ui-basic-textfield.ui-dictate-host {')
  expect(at).toBeGreaterThanOrEqual(0)
  expect(library.slice(at, library.indexOf('}', at))).toMatch(/display: grid/)
})

test('the reasons it cannot dictate are the long notes that take a row of their own', async () => {
  Object.defineProperty(window.navigator, 'onLine', { configurable: true, value: false })
  fakeFetch({})
  render(<FieldDictation workspace={1} field="Notes" onText={() => {}} />)
  expect(screen.getByRole('status').className).toContain('ui-dictate-long')
  Object.defineProperty(window.navigator, 'onLine', { configurable: true, value: true })
})
