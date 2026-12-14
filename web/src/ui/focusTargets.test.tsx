// @vitest-environment jsdom

import { readFileSync } from 'node:fs'
import { join } from 'node:path'
import { cleanup, fireEvent, render, screen } from '@testing-library/react'
import { createRef } from 'react'
import { afterEach, expect, test, vi } from 'vitest'
import { Heading } from './Heading'
import { PageHeader } from './PageHeader'
import { Row, Rows } from './Rows'

afterEach(() => {
  cleanup()
  vi.restoreAllMocks()
})

test('a header given a title ref lets a script, not Tab, move the keyboard to its title', () => {
  const ref = createRef<HTMLHeadingElement>()
  const { rerender } = render(<PageHeader title="Home" titleRef={ref} />)
  const h1 = screen.getByRole('heading', { level: 1, name: 'Home' })
  expect(ref.current).toBe(h1)
  ref.current?.focus()
  expect(document.activeElement).toBe(h1)
  expect(h1.tabIndex).toBe(-1)
  rerender(<PageHeader title="Home" />)
  expect(screen.getByRole('heading', { level: 1 }).hasAttribute('tabindex')).toBe(false)
})

test('a Heading takes a ref, so a script can move the keyboard to it', () => {
  const ref = createRef<HTMLHeadingElement>()
  render(
    <Heading level={2} ref={ref} tabIndex={-1}>
      Set up your workspace
    </Heading>,
  )
  const h2 = screen.getByRole('heading', { level: 2, name: 'Set up your workspace' })
  expect(ref.current).toBe(h2)
  ref.current?.focus()
  expect(document.activeElement).toBe(h2)
})

test('a link row’s onOpen runs however the link is followed: in this tab, or a new one with Ctrl or Cmd', () => {
  window.history.replaceState(null, '', '/w/1/notifications')
  const opened = vi.fn()
  render(
    <Rows>
      <Row title="A card was assigned to you" href="/w/1/boards/3" onOpen={opened} />
    </Rows>,
  )
  const link = screen.getByRole('link', { name: 'A card was assigned to you' })
  fireEvent.click(link, { ctrlKey: true })
  expect(opened).toHaveBeenCalledTimes(1)
  expect(window.location.pathname).toBe('/w/1/notifications')
  fireEvent.click(link, { metaKey: true })
  expect(opened).toHaveBeenCalledTimes(2)
  fireEvent.click(link)
  expect(opened).toHaveBeenCalledTimes(3)
  expect(window.location.pathname).toBe('/w/1/boards/3')
})

test('rows whose order means something are an ordered list; others are not', () => {
  const { rerender } = render(
    <Rows label="Steps" ordered>
      <Row title="Invite your team" />
    </Rows>,
  )
  expect(screen.getByRole('list', { name: 'Steps' }).tagName).toBe('OL')
  rerender(
    <Rows label="Steps">
      <Row title="Invite your team" />
    </Rows>,
  )
  expect(screen.getByRole('list', { name: 'Steps' }).tagName).toBe('UL')
})

test('a heading the app focuses on its own draws no ring of the browser’s, and nothing else loses its ring', () => {
  const css = readFileSync(join(import.meta.dirname, 'Heading.css'), 'utf8')
  const rule = css.match(/\.ui-heading\[tabindex="-1"\]\s*\{([^}]*)\}/)
  expect(rule?.[1].trim()).toBe('outline: none;')
  const base = readFileSync(join(import.meta.dirname, 'base.css'), 'utf8')
  expect(base).toMatch(/:focus-visible:not\(:where\(\[class\^="ui-"\], \[class\*=" ui-"\]\)\)\s*\{[^}]*outline:/)
})
