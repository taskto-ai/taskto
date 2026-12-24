// @vitest-environment jsdom

import { cleanup, fireEvent, render, screen } from '@testing-library/react'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import { DeskTip } from './DeskTip'

beforeEach(() => localStorage.clear())
afterEach(cleanup)

const dismiss = () => screen.queryByRole('button', { name: 'Dismiss desktop tip' })

it('remembers dismissal for the person in this browser', () => {
  const view = render(<DeskTip user={1} onDismiss={() => undefined} />)
  fireEvent.click(dismiss() as HTMLElement)
  expect(dismiss()).toBeNull()
  view.unmount()
  render(<DeskTip user={1} onDismiss={() => undefined} />)
  expect(dismiss()).toBeNull()
})

it('still shows for another person on the same device after one dismissed it', () => {
  const view = render(<DeskTip user={1} onDismiss={() => undefined} />)
  fireEvent.click(dismiss() as HTMLElement)
  view.unmount()
  render(<DeskTip user={2} onDismiss={() => undefined} />)
  expect(dismiss()).not.toBeNull()
})

it('tells the caller whether the focus was inside the tip before it is removed', () => {
  const onDismiss = vi.fn((hadFocus: boolean) => {
    expect(dismiss()).not.toBeNull()
    expect(hadFocus).toBe(true)
  })
  render(<DeskTip user={1} onDismiss={onDismiss} />)
  const button = dismiss() as HTMLElement
  button.focus()
  fireEvent.click(button)
  expect(onDismiss).toHaveBeenCalledTimes(1)
})

it('does not claim the focus when the tip is closed without it', () => {
  const onDismiss = vi.fn()
  render(<DeskTip user={1} onDismiss={onDismiss} />)
  fireEvent.click(dismiss() as HTMLElement)
  expect(onDismiss).toHaveBeenCalledWith(false)
})

it('is a polite status that does not take the focus when it appears', () => {
  render(<DeskTip user={1} onDismiss={() => undefined} />)
  expect(screen.getByRole('status')).toBeTruthy()
  expect(document.activeElement).toBe(document.body)
})

it('names the Shift-click shortcut only where a link can open beside the page', () => {
  const view = render(<DeskTip user={1} onDismiss={() => undefined} />)
  expect(screen.getByText(/Shift-click/)).toBeTruthy()
  view.unmount()
  render(<DeskTip user={1} narrow onDismiss={() => undefined} />)
  expect(screen.queryByText(/Shift-click/)).toBeNull()
  expect(screen.getByText(/Tabs list/)).toBeTruthy()
})
