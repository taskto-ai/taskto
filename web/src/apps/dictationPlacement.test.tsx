// @vitest-environment jsdom

import { readFileSync } from 'node:fs'
import { join } from 'node:path'
import { cleanup, render, screen, waitFor } from '@testing-library/react'
import { afterEach, expect, test, vi } from 'vitest'
import { forgetSharedDictationStatus } from '../conversations/Dictation'
import { fakeFetch } from '../test/fakes'
import { FieldDictation } from './FieldDictation'
import { MarkdownField } from './MarkdownInput'
import { TextDictation } from './TextDictation'

afterEach(() => {
  Object.defineProperty(window.navigator, 'onLine', { configurable: true, value: true })
  cleanup()
  vi.unstubAllGlobals()
  forgetSharedDictationStatus()
})

const css = readFileSync(join(__dirname, 'capture.css'), 'utf8').replace(/,\s+/g, ', ')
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

test('a field whose input goes while the page stays leaves no grid or slot behind', async () => {
  fakeFetch({ 'GET /api/workspaces/1/dictation': { body: { engine: 'local', max_seconds: 600 } } })
  const root = textField()
  const host = root.querySelector('a2ui-basic-textfield') as HTMLElement
  render(<TextDictation root={root} workspace={1} />)
  await screen.findByRole('button', { name: 'Dictate into Notes' })
  host.querySelector('input')?.remove()
  await waitFor(() => expect(root.querySelector('.ui-dictate-slot')).toBeNull())
  expect(host.classList.contains('ui-dictate-host')).toBe(false)
  root.remove()
})

test('a field that turns into a text area keeps its grid and gets its microphone again', async () => {
  fakeFetch({ 'GET /api/workspaces/1/dictation': { body: { engine: 'local', max_seconds: 600 } } })
  const root = textField()
  const host = root.querySelector('a2ui-basic-textfield') as HTMLElement
  render(<TextDictation root={root} workspace={1} />)
  await screen.findByRole('button', { name: 'Dictate into Notes' })
  const area = document.createElement('textarea')
  area.id = 'n'
  host.querySelector('input')?.replaceWith(area)
  await waitFor(() => expect(host.querySelectorAll('.ui-dictate-slot').length).toBe(1))
  await screen.findByRole('button', { name: 'Dictate into Notes' })
  expect(host.classList.contains('ui-dictate-host')).toBe(true)
  root.remove()
})

const rule = (selector: string): string => {
  const at = css.indexOf(`${selector} {`)
  return at >= 0 ? css.slice(at, css.indexOf('}', at)) : ''
}

test('the stylesheet puts the microphone on the label’s row and each long note on a row of its own', () => {
  const controls = rule('.ui-dictate-host .ui-dictate-controls')
  expect(controls).toMatch(/grid-row: 1/)
  expect(controls).toMatch(/grid-column: 2/)
  const long = rule('.ui-dictate-host .ui-dictate-long')
  expect(long).toMatch(/grid-column: 1 \/ -1/)
  expect(long).toMatch(/grid-row: 3/)
  const failure = rule('.ui-dictate-host .ui-dictate-error')
  expect(failure).toMatch(/grid-column: 1 \/ -1/)
  expect(failure).not.toMatch(/grid-row/)
  expect(rule('.ui-dictate-host > .ui-dictate-slot, .ui-dictate-host .ui-dictate')).toMatch(/display: contents/)
})

test('a label too long for its column wraps instead of running under the microphone', () => {
  expect(rule('.ui-dictate-host > :first-child')).toMatch(/overflow-wrap: anywhere/)
})

test('a text field’s host is a grid even against the library’s own flex column', () => {
  const library = readFileSync(join(__dirname, '..', 'ui', 'a2ui.css'), 'utf8')
  const at = library.indexOf('.ui-app a2ui-basic-textfield.ui-dictate-host {')
  expect(at).toBeGreaterThanOrEqual(0)
  expect(library.slice(at, library.indexOf('}', at))).toMatch(/display: grid/)
})

test('offline, the reason is a long note beside the microphone, not inside its row', async () => {
  Object.defineProperty(window.navigator, 'onLine', { configurable: true, value: false })
  fakeFetch({})
  render(<FieldDictation workspace={1} field="Notes" onText={() => {}} />)
  const note = screen.getByRole('status')
  expect(note.className).toContain('ui-dictate-long')
  const controls = screen.getByRole('button', { name: 'Dictate into Notes' }).closest('.ui-dictate-controls')
  expect(controls).not.toBeNull()
  expect(controls?.contains(note)).toBe(false)
})

test('online with dictation unavailable, the reason is a long note too', async () => {
  fakeFetch({
    'GET /api/workspaces/1/dictation': { body: { engine: '', reason: 'Dictation is off for this workspace.' } },
  })
  render(<FieldDictation workspace={1} field="Notes" onText={() => {}} />)
  const note = await screen.findByRole('status')
  expect(note.textContent).toMatch(/Dictation is off for this workspace/)
  expect(note.className).toContain('ui-dictate-long')
})
