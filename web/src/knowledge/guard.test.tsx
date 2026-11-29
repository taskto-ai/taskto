// @vitest-environment jsdom

import { cleanup, fireEvent, render, screen } from '@testing-library/react'
import { type MouseEvent, useEffect } from 'react'
import { afterEach, expect, test, vi } from 'vitest'
import { type Place, PlaceContext, setFocusedPlace } from '../router'
import { useGuard } from './guard'

function Editor({ id }: { id: string }) {
  const guard = useGuard()
  useEffect(() => {
    guard.report('editor', true, false)
  }, [guard])
  return (
    <div data-place={id}>
      <a href={`/w/1/knowledge/${id}`}>inside</a>
      {guard.asking && <p>asking</p>}
    </div>
  )
}

function mount(id: string, reached: (e: MouseEvent<HTMLAnchorElement>) => void) {
  const place: Place = { id, path: '/w/1/knowledge', navigate: vi.fn(), setTitle: vi.fn() }
  render(
    <>
      <PlaceContext.Provider value={place}>
        <Editor id={id} />
      </PlaceContext.Provider>
      <a href="/w/1/settings" onClick={reached}>
        sidebar
      </a>
    </>,
  )
}

afterEach(() => {
  cleanup()
  setFocusedPlace(null)
})

test('a link outside every pane is answered by the focused pane’s guard only, not by another pane’s unsaved work', () => {
  const reached = vi.fn((e: MouseEvent) => e.preventDefault())
  mount('left', reached)
  setFocusedPlace('right')
  fireEvent.click(screen.getByText('sidebar'))
  expect(reached).toHaveBeenCalledTimes(1)
  expect(screen.queryByText('asking')).toBeNull()
})

test('a link outside every pane asks the focused pane when that pane has unsaved work', () => {
  const reached = vi.fn((e: MouseEvent) => e.preventDefault())
  mount('left', reached)
  setFocusedPlace('left')
  fireEvent.click(screen.getByText('sidebar'))
  expect(reached).not.toHaveBeenCalled()
  expect(screen.getByText('asking')).toBeTruthy()
})

test('a link inside a pane is asked by that pane even when another pane is focused', () => {
  const reached = vi.fn()
  mount('left', reached)
  setFocusedPlace('right')
  fireEvent.click(screen.getByText('inside'))
  expect(screen.getByText('asking')).toBeTruthy()
})
