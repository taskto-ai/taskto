// @vitest-environment jsdom

import { fireEvent, render, screen } from '@testing-library/react'
import { beforeEach, expect, it } from 'vitest'
import { DeskHint } from './DeskHint'

beforeEach(() => localStorage.clear())

it('remembers dismissal for the person on this device', () => {
  const view = render(<DeskHint user={1} />)
  fireEvent.click(screen.getByRole('button', { name: 'Dismiss desk tip' }))
  expect(screen.queryByRole('button', { name: 'Dismiss desk tip' })).toBeNull()
  view.unmount()
  render(<DeskHint user={1} />)
  expect(screen.queryByRole('button', { name: 'Dismiss desk tip' })).toBeNull()
})
