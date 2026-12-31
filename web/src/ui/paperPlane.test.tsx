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

function lastValue(css: string, selectors: string[], property: string) {
  const rules = [...css.matchAll(/([^{}]+)\{([^{}]*)\}/g)]
  const applied = rules.filter(([, list]) => list.split(',').some((selector) => selectors.includes(selector.trim())))
  const declarations = applied.flatMap(([, , body]) => body.split(';').map((line) => line.trim()))
  return declarations
    .findLast((line) => line.startsWith(`${property}:`))
    ?.slice(property.length + 1)
    .trim()
}

test('a landing plane flies once and stays', () => {
  const { container } = render(<PaperPlane landing />)
  expect(container.querySelector('svg')?.classList.contains('ui-plane-landing')).toBe(true)
  const css = readFileSync(resolve(__dirname, 'PaperPlane.css'), 'utf8')
  expect(lastValue(css, ['.ui-plane', '.ui-plane-landing'], 'animation')).toBe('none')
  expect(lastValue(css, ['.ui-plane-landing .ui-plane-body'], 'animation-iteration-count')).toBe('1')
  expect(lastValue(css, ['.ui-plane-landing .ui-plane-flown'], 'animation-iteration-count')).toBe('1')
})

test('the spinner stays still with reduced motion', () => {
  const css = readFileSync(resolve(__dirname, 'Spinner.css'), 'utf8')
  expect(css).toMatch(/prefers-reduced-motion: reduce\) \{\s*\.ui-spinner \{\s*animation: none;/)
})

test('first paint uses the same plane before React is available and respects reduced motion', () => {
  const source = readFileSync(resolve(__dirname, '../../index.html'), 'utf8')
  const boot = new DOMParser().parseFromString(source, 'text/html').querySelector('.boot')
  const paths = (root: Element | null) =>
    Array.from(root?.querySelectorAll('path') ?? [], (path) => path.getAttribute('d'))
  expect(boot?.querySelector('svg')?.getAttribute('aria-hidden')).toBe('true')
  expect(paths(boot)).toEqual(paths(render(<Spinner />).container))
  expect(source).toMatch(/prefers-reduced-motion: reduce\) \{\s*\.boot svg \{\s*animation: none;/)
})
