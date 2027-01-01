// @vitest-environment jsdom

import { readFileSync } from 'node:fs'
import { join } from 'node:path'
import { cleanup, fireEvent, render, screen } from '@testing-library/react'
import { afterEach, expect, test, vi } from 'vitest'
import { Button } from './Button'
import { Disclosure } from './Disclosure'

afterEach(cleanup)

const css = readFileSync(join(import.meta.dirname, 'Disclosure.css'), 'utf8')

const button = () => screen.getByRole('button', { name: /^Read a file/ })

test('the whole line is one button that says whether it is open and what it opens', () => {
  render(
    <Disclosure summary="Read a file" icon={<svg />} end="failed">
      <p>The text</p>
    </Disclosure>,
  )
  expect(button().tagName).toBe('BUTTON')
  expect(button().getAttribute('type')).toBe('button')
  expect(button().getAttribute('aria-expanded')).toBe('false')
  expect(button().hasAttribute('aria-controls')).toBe(false)
  expect(button().textContent).toBe('Read a filefailed')
  expect(screen.queryByText('The text')).toBeNull()
  fireEvent.click(screen.getByText('failed'))
  expect(button().getAttribute('aria-expanded')).toBe('true')
  const body = document.getElementById(button().getAttribute('aria-controls') ?? '')
  expect(body?.contains(screen.getByText('The text'))).toBe(true)
  fireEvent.click(button())
  expect(screen.queryByText('The text')).toBeNull()
})

test('opening and closing keeps the focus on the line', () => {
  render(<Disclosure summary="Read a file">text</Disclosure>)
  const line = button()
  line.focus()
  fireEvent.click(line)
  expect(document.activeElement).toBe(line)
  fireEvent.click(line)
  expect(document.activeElement).toBe(line)
})

test('an action beside the line is not inside its button and does not open it', () => {
  const act = vi.fn()
  render(
    <Disclosure
      summary="Read a file"
      action={
        <Button size="sm" onClick={act}>
          Open
        </Button>
      }
    >
      text
    </Disclosure>,
  )
  const link = screen.getByRole('button', { name: 'Open' })
  expect(button().contains(link)).toBe(false)
  fireEvent.click(link)
  expect(act).toHaveBeenCalledTimes(1)
  expect(button().getAttribute('aria-expanded')).toBe('false')
})

test('one that opens by itself follows its reason until a person chooses', () => {
  const view = (opens: boolean) => (
    <Disclosure summary="Read a file" opensByItself={opens}>
      text
    </Disclosure>
  )
  const { rerender } = render(view(true))
  expect(button().getAttribute('aria-expanded')).toBe('true')
  rerender(view(false))
  expect(button().getAttribute('aria-expanded')).toBe('false')
  fireEvent.click(button())
  rerender(view(true))
  rerender(view(false))
  expect(button().getAttribute('aria-expanded')).toBe('true')
})

const block = (around: string, selector: string) => {
  const from = css.indexOf(around)
  expect(from).toBeGreaterThan(-1)
  const at = css.indexOf(selector, from)
  return css.slice(css.indexOf('{', at), css.indexOf('}', at))
}

test('on a touch screen the line is at least the touch size high', () => {
  expect(block('@media (pointer: coarse)', '.ui-disclosure-button')).toContain('min-block-size: var(--control-touch)')
})

test('with reduced motion nothing moves, and the layout knows no left or right', () => {
  expect(block('@media (prefers-reduced-motion: reduce)', '.ui-disclosure-chevron')).toContain('transition: none')
  expect(css).not.toMatch(/\b(left|right)\b/)
})

test('the focus is drawn on the line', () => {
  expect(block('.ui-disclosure-button:focus-visible::before', '.ui-disclosure-button')).toContain('var(--color-focus)')
})

test('the shape of a pointed or focused line is painted outside its box, so it never widens what holds it', () => {
  expect(css).not.toMatch(/margin-inline[^;]*-1/)
  expect(block('.ui-disclosure-button::before', '.ui-disclosure-button')).toContain('box-shadow')
})
