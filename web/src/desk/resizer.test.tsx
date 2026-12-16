// @vitest-environment jsdom

import { readFileSync } from 'node:fs'
import { join } from 'node:path'
import { cleanup, fireEvent, render, screen } from '@testing-library/react'
import { type ReactNode, useRef } from 'react'
import { afterEach, expect, test, vi } from 'vitest'
import { Resizer } from './Resizer'

afterEach(cleanup)

function Bar({
  axis = 'row',
  sizes = [0.5, 0.5],
  index = 0,
  direction,
  length = 1000,
  extent = 1,
  onResize,
}: {
  axis?: 'row' | 'column'
  sizes?: number[]
  index?: number
  direction?: 'rtl'
  length?: number
  extent?: number
  onResize: (sizes: number[]) => void
}): ReactNode {
  const box = useRef<HTMLDivElement>(null)
  return (
    <div
      ref={(el) => {
        box.current = el
        if (el) {
          el.getBoundingClientRect = () =>
            ({ width: length, height: length, left: 0, top: 0, right: length, bottom: length, x: 0, y: 0 }) as DOMRect
        }
      }}
      style={{ direction }}
    >
      <Resizer axis={axis} sizes={sizes} index={index} container={box} extent={extent} onResize={onResize} />
    </div>
  )
}

const bar = () => screen.getByRole('separator')
const press = (key: string) => fireEvent.keyDown(bar(), { key })

function pointer(type: string, init: { x?: number; y?: number; id?: number; button?: number }) {
  const event = new MouseEvent(type, {
    bubbles: true,
    cancelable: true,
    clientX: init.x ?? 0,
    clientY: init.y ?? 0,
    button: init.button ?? 0,
  })
  Object.defineProperty(event, 'pointerId', { value: init.id ?? 1 })
  fireEvent(bar(), event)
}

function capturing() {
  const set = vi.fn()
  const release = vi.fn()
  Object.assign(HTMLElement.prototype, { setPointerCapture: set, releasePointerCapture: release })
  return { set, release }
}

test('the bar is a named separator that says its direction and where it stands, in percent, with its limits', () => {
  render(<Bar sizes={[0.2, 0.3, 0.5]} index={1} onResize={vi.fn()} />)
  expect(bar().getAttribute('aria-label')).toBe('Resize panes')
  expect(bar().getAttribute('aria-orientation')).toBe('vertical')
  expect(bar().getAttribute('aria-valuenow')).toBe('30')
  expect(bar().getAttribute('aria-valuemin')).toBe('10')
  expect(bar().getAttribute('aria-valuemax')).toBe('70')
  expect(bar().getAttribute('tabindex')).toBe('0')
  cleanup()
  render(<Bar axis="column" onResize={vi.fn()} />)
  expect(bar().getAttribute('aria-orientation')).toBe('horizontal')
  expect(bar().getAttribute('aria-valuemin')).toBe('10')
  expect(bar().getAttribute('aria-valuemax')).toBe('90')
})

test('arrows move the first side by 5% in the direction they point, Home and End go to the limits of the pair', () => {
  const resized = vi.fn()
  render(<Bar sizes={[0.2, 0.3, 0.5]} index={1} onResize={resized} />)
  press('ArrowRight')
  press('ArrowLeft')
  press('Home')
  press('End')
  expect(resized.mock.calls.map((c) => c[0])).toEqual([
    [0.2, 0.35, 0.45],
    [0.2, 0.25, 0.55],
    [0.2, 0.1, 0.7],
    [0.2, 0.7, 0.1],
  ])
})

test('a column moves with the vertical arrows only, and a row ignores them', () => {
  const resized = vi.fn()
  render(<Bar axis="column" onResize={resized} />)
  press('ArrowDown')
  press('ArrowUp')
  press('ArrowRight')
  press('ArrowLeft')
  expect(resized.mock.calls.map((c) => c[0])).toEqual([
    [0.55, 0.45],
    [0.45, 0.55],
  ])
  cleanup()
  const row = vi.fn()
  render(<Bar onResize={row} />)
  press('ArrowDown')
  press('ArrowUp')
  press('PageDown')
  expect(row).not.toHaveBeenCalled()
})

test('in right-to-left the arrows of a row point the other way, and a column’s do not change', () => {
  const resized = vi.fn()
  render(<Bar direction="rtl" onResize={resized} />)
  press('ArrowLeft')
  press('ArrowRight')
  expect(resized.mock.calls.map((c) => c[0])).toEqual([
    [0.55, 0.45],
    [0.45, 0.55],
  ])
  cleanup()
  const column = vi.fn()
  render(<Bar axis="column" direction="rtl" onResize={column} />)
  press('ArrowDown')
  expect(column.mock.calls.map((c) => c[0])).toEqual([[0.55, 0.45]])
})

test('a bar at a limit sends no resize, and the keys that did nothing leave the event alone', () => {
  const resized = vi.fn()
  const { rerender } = render(<Bar sizes={[0.1, 0.9]} onResize={resized} />)
  expect(fireEvent.keyDown(bar(), { key: 'ArrowLeft' })).toBe(false)
  press('Home')
  rerender(<Bar sizes={[0.9, 0.1]} onResize={resized} />)
  press('ArrowRight')
  press('End')
  rerender(<Bar sizes={[0.4, 0.1, 0.5]} index={0} onResize={resized} />)
  press('End')
  press('ArrowRight')
  expect(resized).not.toHaveBeenCalled()
  expect(fireEvent.keyDown(bar(), { key: 'a' })).toBe(true)
})

test('a bar whose sizes are not numbers sends no resize', () => {
  const resized = vi.fn()
  render(<Bar sizes={[Number.NaN, 0.5]} onResize={resized} />)
  for (const key of ['ArrowLeft', 'ArrowRight', 'Home', 'End']) press(key)
  expect(resized).not.toHaveBeenCalled()
})

test('a drag to a position that is not a number sends no resize', () => {
  capturing()
  const resized = vi.fn()
  render(<Bar onResize={resized} />)
  pointer('pointerdown', { x: 500, id: 3 })
  const event = new MouseEvent('pointermove', { bubbles: true, cancelable: true })
  Object.defineProperty(event, 'pointerId', { value: 3 })
  Object.defineProperty(event, 'clientX', { value: Number.NaN })
  fireEvent(bar(), event)
  expect(resized).not.toHaveBeenCalled()
})

test('the arrow that would pass a limit stops at it', () => {
  const resized = vi.fn()
  render(<Bar sizes={[0.13, 0.87]} onResize={resized} />)
  press('ArrowLeft')
  expect(resized.mock.calls.map((c) => c[0])).toEqual([[0.1, 0.9]])
})

test('dragging captures the pointer, moves by the container’s length and stops at the limits', () => {
  const { set, release } = capturing()
  const resized = vi.fn()
  render(<Bar length={1000} onResize={resized} />)
  pointer('pointerdown', { x: 500, id: 7 })
  expect(set).toHaveBeenCalledWith(7)
  pointer('pointermove', { x: 600, id: 7 })
  pointer('pointermove', { x: 300, id: 7 })
  pointer('pointermove', { x: 2000, id: 7 })
  pointer('pointermove', { x: -2000, id: 7 })
  expect(resized.mock.calls.map((c) => c[0])).toEqual([
    [0.6, 0.4],
    [0.3, 0.7],
    [0.9, 0.1],
    [0.1, 0.9],
  ])
  pointer('pointerup', { x: 0, id: 7 })
  expect(release).toHaveBeenCalledWith(7)
  resized.mockClear()
  pointer('pointermove', { x: 700, id: 7 })
  expect(resized).not.toHaveBeenCalled()
})

test('a drag in a split that spans part of the container moves by that part of its length', () => {
  capturing()
  const resized = vi.fn()
  render(<Bar length={1000} extent={0.5} onResize={resized} />)
  pointer('pointerdown', { x: 500 })
  pointer('pointermove', { x: 600 })
  expect(resized.mock.calls.map((c) => c[0])).toEqual([[0.7, 0.3]])
})

test('a drag in a column follows the vertical position and the container’s height', () => {
  capturing()
  const resized = vi.fn()
  render(<Bar axis="column" length={400} onResize={resized} />)
  pointer('pointerdown', { x: 50, y: 100 })
  pointer('pointermove', { x: 999, y: 140 })
  expect(resized.mock.calls.map((c) => c[0])).toEqual([[0.6, 0.4]])
})

test('in right-to-left a drag of a row goes the other way', () => {
  capturing()
  const resized = vi.fn()
  render(<Bar direction="rtl" onResize={resized} />)
  pointer('pointerdown', { x: 500 })
  pointer('pointermove', { x: 600 })
  expect(resized.mock.calls.map((c) => c[0])).toEqual([[0.4, 0.6]])
})

test('only the primary button starts a drag, and only the pointer that started it moves it', () => {
  capturing()
  const resized = vi.fn()
  render(<Bar onResize={resized} />)
  pointer('pointerdown', { x: 500, button: 2 })
  pointer('pointermove', { x: 600 })
  expect(resized).not.toHaveBeenCalled()
  pointer('pointerdown', { x: 500, id: 3 })
  pointer('pointermove', { x: 600, id: 4 })
  pointer('pointerup', { x: 600, id: 4 })
  pointer('pointermove', { x: 600, id: 3 })
  expect(resized.mock.calls.map((c) => c[0])).toEqual([[0.6, 0.4]])
})

test('a drag that cannot measure its container does not start', () => {
  const { set } = capturing()
  const resized = vi.fn()
  render(<Bar length={0} onResize={resized} />)
  pointer('pointerdown', { x: 500 })
  pointer('pointermove', { x: 600 })
  expect(set).not.toHaveBeenCalled()
  expect(resized).not.toHaveBeenCalled()
})

test('a bar lets the page scroll along it and never takes every touch', () => {
  const css = readFileSync(join(import.meta.dirname, 'desk.css'), 'utf8').replace(/\/\*[\s\S]*?\*\//g, '')
  const rules = [...css.matchAll(/(\.desk-resizer[^{]*)\{([^}]*)\}/g)].map((m) => ({
    selector: m[1].trim(),
    body: m[2],
  }))
  const touch = rules.filter((r) => /touch-action/.test(r.body))
  expect(touch.map((r) => [r.selector, /touch-action:\s*([\w-]+)/.exec(r.body)?.[1]])).toEqual([
    ['.desk-resizer[data-axis="row"]', 'pan-y'],
    ['.desk-resizer[data-axis="column"]', 'pan-x'],
  ])
})

test('a drag keeps the other bars’ changes made while it runs, and moves only its own pair', () => {
  capturing()
  const resized = vi.fn()
  const { rerender } = render(<Bar sizes={[0.25, 0.25, 0.25, 0.25]} onResize={resized} />)
  pointer('pointerdown', { x: 500 })
  rerender(<Bar sizes={[0.25, 0.25, 0.3, 0.2]} onResize={resized} />)
  pointer('pointermove', { x: 550 })
  expect(resized.mock.calls.map((c) => c[0])).toEqual([[0.3, 0.2, 0.3, 0.2]])
})

test('a drag whose split loses a pane follows the sizes after that close, not the origin it captured before', () => {
  capturing()
  const resized = vi.fn()
  const { rerender } = render(<Bar length={1000} sizes={[0.25, 0.25, 0.5]} index={1} onResize={resized} />)
  pointer('pointerdown', { x: 750 })
  pointer('pointermove', { x: 800 })
  expect(resized.mock.calls.map((c) => c[0])).toEqual([[0.25, 0.3, 0.45]])
  rerender(<Bar length={1000} sizes={[0.4, 0.6]} index={0} onResize={resized} />)
  pointer('pointermove', { x: 810 })
  pointer('pointermove', { x: 910 })
  expect(resized.mock.calls.map((c) => c[0])).toEqual([
    [0.25, 0.3, 0.45],
    [0.5, 0.5],
  ])
})

test('double click and Enter balance the pair without changing the third pane', () => {
  const resize = vi.fn()
  render(<Bar sizes={[0.4, 0.2, 0.4]} index={1} onResize={resize} />)
  fireEvent.doubleClick(bar())
  press('Enter')
  expect(resize.mock.calls).toEqual([[[0.4, 0.3, 0.3]], [[0.4, 0.3, 0.3]]])
})
