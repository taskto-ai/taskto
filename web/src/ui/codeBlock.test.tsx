// @vitest-environment jsdom

import { readFileSync } from 'node:fs'
import { resolve } from 'node:path'
import { act, cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { afterEach, expect, test, vi } from 'vitest'
import { endSession } from '../session'
import { CodeBlock } from './CodeBlock'
import * as highlighter from './highlight'
import { SYNTAX_COLORS } from './syntax'
import { resetToasts, Toaster } from './Toast'

afterEach(() => {
  act(() => resetToasts())
  cleanup()
  vi.unstubAllGlobals()
  endSession()
})

const stillClock = () => vi.spyOn(performance, 'now').mockReturnValue(0)

const looks = () =>
  [...document.querySelectorAll('.ui-code-part')].map((el) => [el.getAttribute('data-look'), el.textContent])
const shown = () => document.querySelector('.ui-code-text')?.textContent

test('code shows plain at once, then in colour, with its language’s own name', async () => {
  const code = 'const a = 1\n\n// done\n'
  render(<CodeBlock code={code} lang="ts" />)
  expect(shown()).toBe(code)
  expect(looks()).toEqual([])
  await waitFor(() => expect(looks()).toContainEqual(['keyword', 'const']))
  expect(looks()).toContainEqual(['comment', '// done\n'])
  expect(shown()).toBe(code)
  expect(screen.getByRole('figure', { name: 'TypeScript code' })).toBeTruthy()
})

test('markup in code is text, never an element', async () => {
  const code = '<img src=x onerror="alert(1)"><script>alert(1)</script>'
  render(<CodeBlock code={code} lang="html" />)
  await waitFor(() => expect(looks().length).toBeGreaterThan(0))
  expect(document.querySelector('img, script')).toBeNull()
  expect(shown()).toBe(code)
})

test('an unknown language keeps its written name and stays plain, and no language says Code', async () => {
  const load = vi.spyOn(highlighter, 'loadLanguage')
  render(<CodeBlock code="const a = 1" lang="nobody-knows" />)
  await waitFor(() => expect(load).toHaveBeenCalled())
  await act(async () => {})
  expect(looks()).toEqual([])
  expect(screen.getByText('nobody-knows')).toBeTruthy()
  cleanup()
  render(<CodeBlock code="x" />)
  expect(screen.getByText('Code')).toBeTruthy()
  load.mockRestore()
})

test('code that is still arriving, or is very long, stays plain', async () => {
  await highlighter.loadLanguage('js')
  const { rerender } = render(<CodeBlock code="const a = 1" lang="js" settled={false} />)
  await act(async () => {})
  expect(looks()).toEqual([])
  rerender(<CodeBlock code="const a = 1" lang="js" />)
  await waitFor(() => expect(looks()).toContainEqual(['keyword', 'const']))
  const clock = stillClock()
  const comment = (length: number) => `/*${'words\n'.repeat(highlighter.MAX_CHARS).slice(0, length - 4)}*/`
  expect(highlighter.highlight(comment(highlighter.MAX_CHARS), 'js')).toHaveLength(1)
  expect(highlighter.highlight(comment(highlighter.MAX_CHARS + 1), 'js')).toBeNull()
  expect(highlighter.highlight('a'.repeat(highlighter.MAX_LINE), 'js')).not.toBeNull()
  expect(highlighter.highlight('a'.repeat(highlighter.MAX_LINE + 1), 'js')).toBeNull()
  clock.mockRestore()
})

test('dense code stays plain once it has too many parts, or takes too long to read', async () => {
  await highlighter.loadLanguage('json')
  const numbers = (n: number) => `[${Array(n).fill('1').join(',\n')}]`
  const still = stillClock()
  expect(highlighter.highlight(numbers(highlighter.MAX_PARTS / 2 - 1), 'json')).not.toBeNull()
  const dense = numbers(highlighter.MAX_PARTS)
  expect(dense.length).toBeLessThan(highlighter.MAX_CHARS)
  expect(highlighter.highlight(dense, 'json')).toBeNull()
  still.mockRestore()
  render(<CodeBlock code={dense} lang="json" />)
  await act(async () => {})
  expect(shown()).toBe(dense)
  expect(looks()).toEqual([])

  const long = `{\n${'  "a": "words",\n'.repeat(400)}}`
  let now = 0
  const clock = vi.spyOn(performance, 'now').mockImplementation(() => (now += highlighter.PARSE_MS))
  expect(highlighter.highlight(long, 'json')).toBeNull()
  expect(highlighter.highlight('{ "short": 1 }', 'json')).not.toBeNull()
  clock.mockRestore()
})

test('coloured code comes in as a new element, never in place of the plain text inside the old one', async () => {
  await highlighter.loadLanguage('js')
  const { rerender } = render(<CodeBlock code="let a = 1" lang="js" settled={false} />)
  await act(async () => {})
  const plain = document.querySelector('.ui-code-lines')
  rerender(<CodeBlock code="let a = 1" lang="js" />)
  await waitFor(() => expect(looks()).toContainEqual(['keyword', 'let']))
  expect(document.querySelectorAll('.ui-code-lines')).toHaveLength(1)
  expect(document.querySelector('.ui-code-lines')).not.toBe(plain)
  expect(plain?.isConnected).toBe(false)
})

test('code that settles under a selection turns to colour when the selection leaves it', async () => {
  await highlighter.loadLanguage('js')
  const block = (code: string, settled = false) => (
    <>
      <p>beside</p>
      <CodeBlock code={code} lang="js" settled={settled} />
    </>
  )
  const { rerender } = render(block('let held = 1\n'))
  await act(async () => {})
  const text = document.querySelector('.ui-code-lines')?.firstChild as Text
  const selection = document.getSelection() as Selection
  selection.setBaseAndExtent(text, 4, text, 8)
  const grown = 'let held = 1\nlet more = 2'
  for (const code of ['let held = 1\nlet', `${grown}\n`, `${grown}\n~`, grown]) {
    rerender(block(code))
    expect(shown()).toBe(code)
    expect(selection.toString()).toBe('held')
  }
  rerender(block(grown, true))
  expect(looks()).toEqual([])
  expect(shown()).toBe(grown)
  expect(selection.toString()).toBe('held')
  act(() => {
    selection.selectAllChildren(screen.getByText('beside'))
    document.dispatchEvent(new Event('selectionchange'))
  })
  expect(looks()).toContainEqual(['keyword', 'let'])
  expect(shown()).toBe(grown)
  selection.removeAllRanges()
})

test('the same code is read once, and forgotten when the session ends', async () => {
  await highlighter.loadLanguage('js')
  const first = highlighter.highlight('let kept = 1', 'js')
  expect(highlighter.highlight('let kept = 1', 'js')).toBe(first)
  const { beginSession } = await import('../session')
  beginSession(7)
  expect(highlighter.highlight('let kept = 1', 'js')).not.toBe(first)
})

test('Copy takes the code as it was written and says so, and a refusal is told', async () => {
  const writeText = vi.fn<(text: string) => Promise<void>>().mockResolvedValue(undefined)
  vi.stubGlobal('navigator', { ...navigator, clipboard: { writeText } })
  render(
    <>
      <CodeBlock code={'a\n  b'} />
      <Toaster />
    </>,
  )
  fireEvent.click(screen.getByRole('button', { name: 'Copy code' }))
  await screen.findByRole('button', { name: 'Copied' })
  expect(writeText).toHaveBeenCalledWith('a\n  b')
  cleanup()
  writeText.mockRejectedValue(new Error('refused'))
  render(
    <>
      <CodeBlock code="a" />
      <Toaster />
    </>,
  )
  fireEvent.click(screen.getByRole('button', { name: 'Copy code' }))
  expect(await screen.findByText(/Couldn’t copy the code/)).toBeTruthy()
})

test('each look has the colour the code editor gives it', () => {
  const css = readFileSync(resolve(__dirname, 'CodeBlock.css'), 'utf8')
  for (const [look, role] of Object.entries(SYNTAX_COLORS)) {
    const rule = [...css.matchAll(/([^{}]*)\{([^{}]*)\}/g)].find((r) => r[1].includes(`[data-look="${look}"]`))
    expect(rule?.[2], look).toContain(`color: var(${role});`)
  }
})
