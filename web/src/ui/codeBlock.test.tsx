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
  expect(highlighter.highlight('1 '.repeat(highlighter.MAX_HIGHLIGHTED), 'js')).toBeNull()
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
