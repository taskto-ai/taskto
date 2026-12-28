// @vitest-environment jsdom

import { act, cleanup, fireEvent, render, screen } from '@testing-library/react'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'
import { InfoTip } from './InfoTip'
import { modalClosed, modalOpened } from './layers'
import { CLOSE_DELAY_MS, OPEN_DELAY_MS, Tooltip } from './Tooltip'

beforeEach(() => {
  vi.useFakeTimers()
})
afterEach(() => {
  cleanup()
  document.body.innerHTML = ''
  vi.useRealTimers()
})

const mouse = { pointerType: 'mouse' }
const button = (name = 'About backups') => screen.getByRole('button', { name })
const panel = (name = 'About backups') =>
  document.getElementById(button(name).getAttribute('aria-controls') ?? '') as HTMLElement
const isOpen = (name = 'About backups') => {
  const open = panel(name).hasAttribute('data-open')
  expect(button(name).getAttribute('aria-expanded')).toBe(String(open))
  return open
}
const wait = (ms: number) => act(() => vi.advanceTimersByTime(ms))
const copy = () => panel().querySelector('button') as HTMLButtonElement
const hover = (el: Element) => {
  fireEvent.pointerEnter(el, mouse)
  wait(OPEN_DELAY_MS)
}
const leave = (el: Element) => {
  fireEvent.pointerLeave(el, mouse)
  wait(CLOSE_DELAY_MS)
}
const press = (el: HTMLElement, pointerType = 'mouse') => {
  fireEvent.pointerDown(el, { pointerType })
  act(() => el.focus())
  fireEvent.click(el, { detail: 1 })
}

const onCopy = vi.fn()
function setup() {
  onCopy.mockClear()
  return render(
    <>
      <InfoTip label="About backups">
        <p>Runs every night.</p>
        <button type="button" onClick={onCopy}>
          Copy the name
        </button>
      </InfoTip>
      <InfoTip label="About email">
        <p>Sends invites.</p>
      </InfoTip>
      <button type="button">Edit</button>
    </>,
  )
}

test('is a named disclosure, closed at first, with no tooltip repeating its name', () => {
  setup()
  expect(isOpen()).toBe(false)
  expect(panel().tagName).toBe('SECTION')
  expect(panel().getAttribute('aria-label')).toBe('About backups')
  hover(button())
  expect(document.querySelectorAll('[role="tooltip"][data-open]')).toHaveLength(0)
})

test('opens after the mouse rests on it, stays while the mouse is in the panel, and closes when it leaves', () => {
  setup()
  fireEvent.pointerEnter(button(), mouse)
  expect(isOpen()).toBe(false)
  wait(OPEN_DELAY_MS)
  expect(isOpen()).toBe(true)
  fireEvent.pointerLeave(button(), mouse)
  fireEvent.pointerEnter(panel(), mouse)
  wait(CLOSE_DELAY_MS * 3)
  expect(isOpen()).toBe(true)
  leave(panel())
  expect(isOpen()).toBe(false)
})

test('a click keeps what the hover opened, and the next click closes it', () => {
  setup()
  hover(button())
  press(button())
  expect(isOpen()).toBe(true)
  leave(button())
  expect(isOpen()).toBe(true)
  press(button())
  expect(isOpen()).toBe(false)
})

test('a click stays open in a browser that does not focus a clicked button', () => {
  setup()
  fireEvent.pointerEnter(button(), mouse)
  fireEvent.click(button(), { detail: 1 })
  expect(isOpen()).toBe(true)
  leave(button())
  wait(OPEN_DELAY_MS)
  expect(isOpen()).toBe(true)
})

test('Enter and Space toggle it, as a click with no pointer', () => {
  setup()
  act(() => button().focus())
  expect(isOpen()).toBe(false)
  fireEvent.click(button(), { detail: 0 })
  expect(isOpen()).toBe(true)
  fireEvent.click(button(), { detail: 0 })
  expect(isOpen()).toBe(false)
  expect(document.activeElement).toBe(button())
})

test('a tap toggles it, and a finger passing over does nothing', () => {
  setup()
  fireEvent.pointerEnter(button(), { pointerType: 'touch' })
  wait(OPEN_DELAY_MS * 2)
  expect(isOpen()).toBe(false)
  press(button(), 'touch')
  fireEvent.pointerLeave(button(), { pointerType: 'touch' })
  wait(CLOSE_DELAY_MS * 2)
  expect(isOpen()).toBe(true)
  press(button(), 'touch')
  expect(isOpen()).toBe(false)
})

test('Escape closes it, takes the key, and gives the focus in the panel back to the button', () => {
  setup()
  press(button())
  act(() => copy().focus())
  const key = new KeyboardEvent('keydown', { key: 'Escape', bubbles: true, cancelable: true })
  act(() => {
    copy().dispatchEvent(key)
  })
  expect(isOpen()).toBe(false)
  expect(key.defaultPrevented).toBe(true)
  expect(document.activeElement).toBe(button())
  const next = new KeyboardEvent('keydown', { key: 'Escape', bubbles: true, cancelable: true })
  button().dispatchEvent(next)
  expect(next.defaultPrevented).toBe(false)
})

test('Escape closes the tooltip opened over it first, and itself on the next press', () => {
  render(
    <>
      <InfoTip label="About backups">
        <p>Runs every night.</p>
      </InfoTip>
      <Tooltip content="Needs a restart">
        <button type="button">Mark</button>
      </Tooltip>
    </>,
  )
  const tooltips = () => document.querySelectorAll('[role="tooltip"][data-open]').length
  press(button())
  hover(screen.getByRole('button', { name: 'Mark' }))
  expect([isOpen(), tooltips()]).toEqual([true, 1])
  fireEvent.keyDown(button(), { key: 'Escape' })
  expect([isOpen(), tooltips()]).toEqual([true, 0])
  fireEvent.keyDown(button(), { key: 'Escape' })
  expect(isOpen()).toBe(false)
})

test('a press outside closes it, one inside does not', () => {
  setup()
  press(button())
  fireEvent.pointerDown(panel().querySelector('p') as Element, mouse)
  expect(isOpen()).toBe(true)
  fireEvent.pointerDown(document.body, mouse)
  expect(isOpen()).toBe(false)
})

test('the focus moves into the panel and it stays; the focus leaving closes it', () => {
  setup()
  act(() => button().focus())
  fireEvent.click(button(), { detail: 0 })
  act(() => copy().focus())
  expect(isOpen()).toBe(true)
  act(() => screen.getByRole('button', { name: 'Edit' }).focus())
  expect(isOpen()).toBe(false)
  expect(document.activeElement).toBe(screen.getByRole('button', { name: 'Edit' }))
})

test('a control in a panel the hover opened works, and the panel then stays', () => {
  setup()
  hover(button())
  fireEvent.pointerLeave(button(), mouse)
  fireEvent.pointerEnter(panel(), mouse)
  press(copy())
  expect(onCopy).toHaveBeenCalledTimes(1)
  leave(panel())
  expect(isOpen()).toBe(true)
})

test('one at a time: a hover leaves the one in use alone, a click replaces it', () => {
  setup()
  press(button())
  hover(button('About email'))
  expect(isOpen()).toBe(true)
  expect(isOpen('About email')).toBe(false)
  press(button('About email'))
  expect(isOpen()).toBe(false)
  expect(isOpen('About email')).toBe(true)
})

test('closes under a modal that opens, so the first Escape reaches the modal', () => {
  setup()
  press(button())
  const modal = document.body.appendChild(document.createElement('dialog'))
  act(() => modalOpened(modal))
  expect(isOpen()).toBe(false)
  hover(button())
  expect(isOpen()).toBe(false)
  act(() => modalClosed(modal))
})

test('one that goes away while open does not keep the next from opening on hover', () => {
  const { unmount } = setup()
  press(button())
  unmount()
  setup()
  hover(button('About email'))
  expect(isOpen('About email')).toBe(true)
})
