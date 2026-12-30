// @vitest-environment jsdom

import { readFileSync } from 'node:fs'
import { resolve } from 'node:path'
import { cleanup, render } from '@testing-library/react'
import { afterEach, expect, test } from 'vitest'
import { PaperPlane } from './PaperPlane'
import { Spinner } from './Spinner'

afterEach(cleanup)

test.each([
  ['the spinner', <Spinner key="spinner" size="sm" />],
  ['the flight', <PaperPlane key="flight" />],
  ['the landing', <PaperPlane key="landing" landing />],
])('%s says nothing to a screen reader and takes no focus', (_, plane) => {
  const { container } = render(plane)
  const drawing = container.querySelector('svg')
  expect(drawing?.getAttribute('aria-hidden')).toBe('true')
  expect(drawing?.getAttribute('focusable')).toBe('false')
})

test('a landing plane flies once and stays', () => {
  const css = readFileSync(resolve(__dirname, 'PaperPlane.css'), 'utf8')
  const rule = css.match(/\.ui-plane-landing \.ui-plane-flown \{([^}]*)\}/)?.[1] ?? ''
  expect(rule).toContain('animation-iteration-count: 1;')
})

test('the spinner stays still with reduced motion', () => {
  const css = readFileSync(resolve(__dirname, 'Spinner.css'), 'utf8')
  expect(css).toMatch(/prefers-reduced-motion: reduce\) \{\s*\.ui-spinner \{\s*animation: none;/)
})
