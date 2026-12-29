// @vitest-environment jsdom

import { act, cleanup, render, screen } from '@testing-library/react'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'
import { ToolRuns } from './ToolLine'
import { PHRASE_MS, WorkingLine } from './WorkingLine'

beforeEach(() => {
  vi.useFakeTimers()
})

afterEach(() => {
  cleanup()
  vi.useRealTimers()
  vi.unstubAllGlobals()
})

const later = () => act(() => vi.advanceTimersByTime(PHRASE_MS))

test('the phrase changes while the agent works, and a screen reader keeps one plain sentence', () => {
  const { container } = render(<WorkingLine />)
  expect(container.querySelector('svg.ui-plane')?.getAttribute('aria-hidden')).toBe('true')
  expect(screen.getByText('The agent is working…').closest('[aria-hidden="true"]')).not.toBeNull()
  later()
  expect(screen.queryByText('The agent is working…')).toBeNull()
  expect(screen.getByText('Plotting a course…').closest('[aria-hidden="true"]')).not.toBeNull()
  expect(screen.getByText('The agent is working.').closest('[aria-hidden="true"]')).toBeNull()
})

test('with reduced motion the phrase stays', () => {
  vi.stubGlobal('matchMedia', (query: string) => ({ matches: query === '(prefers-reduced-motion: reduce)' }))
  render(<WorkingLine />)
  later()
  expect(screen.getByText('The agent is working…')).toBeTruthy()
})

test('only a running step shimmers', () => {
  const step = { id: 'a', key: 'a', name: 'search_docs' }
  const { container, rerender } = render(
    <ToolRuns tools={[{ ...step, running: true }]} workspace={1} apps={new Set()} />,
  )
  expect(container.querySelector('.ui-shimmer-text')).not.toBeNull()
  rerender(<ToolRuns tools={[step]} workspace={1} apps={new Set()} />)
  expect(container.querySelector('.ui-shimmer-text')).toBeNull()
})
