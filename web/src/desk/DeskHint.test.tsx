// @vitest-environment jsdom

import { cleanup, fireEvent, render, screen } from '@testing-library/react'
import { afterEach, beforeEach, expect, it, vi } from 'vitest'
import { DeskHint } from './DeskHint'

beforeEach(() => localStorage.clear())
afterEach(cleanup)

const dismiss = () => screen.queryByRole('button', { name: 'Dismiss desk tip' })

it('remembers dismissal for the person on this device', () => {
  const view = render(<DeskHint user={1} beside onDismiss={() => undefined} />)
  fireEvent.click(dismiss() as HTMLElement)
  expect(dismiss()).toBeNull()
  view.unmount()
  render(<DeskHint user={1} beside onDismiss={() => undefined} />)
  expect(dismiss()).toBeNull()
})

it('still shows for another person on the same device after one dismissed it', () => {
  const view = render(<DeskHint user={1} beside onDismiss={() => undefined} />)
  fireEvent.click(dismiss() as HTMLElement)
  view.unmount()
  render(<DeskHint user={2} beside onDismiss={() => undefined} />)
  expect(dismiss()).not.toBeNull()
})

it('tells the caller to move the focus before the tip is removed', () => {
  const onDismiss = vi.fn(() => expect(dismiss()).not.toBeNull())
  render(<DeskHint user={1} beside onDismiss={onDismiss} />)
  fireEvent.click(dismiss() as HTMLElement)
  expect(onDismiss).toHaveBeenCalledTimes(1)
})

it('names the Shift-click shortcut only where a link can open beside the page', () => {
  const view = render(<DeskHint user={1} beside onDismiss={() => undefined} />)
  expect(screen.getByText(/Shift-click/)).toBeTruthy()
  view.unmount()
  render(<DeskHint user={1} beside={false} onDismiss={() => undefined} />)
  expect(screen.queryByText(/Shift-click/)).toBeNull()
  expect(screen.getByText(/Tabs list/)).toBeTruthy()
})
