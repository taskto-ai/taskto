// @vitest-environment jsdom

import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'
import type { Me, Workspace } from '../api'
import { Shell } from '../shell/Shell'
import { fakeFetch } from '../test/fakes'
import { resetToasts, Toaster } from '../ui/Toast'
import { TwoFactorRequirementPanel } from './TwoFactorRequirement'

const PUT = 'PUT /api/workspaces/1/two-factor-requirement'
const home: Workspace = { id: 1, name: 'Home', role: 'admin', require_two_factor: false }
const LABEL = 'Require two-factor sign-in for members who sign in with a password'

beforeEach(() => {
  window.history.replaceState(null, '', '/')
  resetToasts()
})
afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
})

test('the switch shows what the server holds and sends the choice', async () => {
  const calls = fakeFetch({
    [PUT]: (call) => ({ body: { ...home, require_two_factor: (call.body as { required: boolean }).required } }),
  })
  render(
    <>
      <TwoFactorRequirementPanel workspace={home} />
      <Toaster />
    </>,
  )
  const toggle = screen.getByRole('switch', { name: LABEL }) as HTMLInputElement
  expect(toggle.checked).toBe(false)
  fireEvent.click(toggle)
  await waitFor(() => expect(toggle.checked).toBe(true))
  expect(calls.find((c) => c.method === 'PUT')?.body).toEqual({ required: true })
  expect(await screen.findByText('Two-factor sign-in is now required.')).toBeTruthy()
})

test('an admin who has not turned on their own two-factor is told why, and the switch stays off', async () => {
  fakeFetch({ [PUT]: { status: 409, body: { error: 'x', code: 'two_factor_requirement_self' } } })
  render(<TwoFactorRequirementPanel workspace={home} />)
  const toggle = screen.getByRole('switch', { name: LABEL }) as HTMLInputElement
  fireEvent.click(toggle)
  expect(
    await screen.findByText(
      'Turn on your own two-factor sign-in first, or the requirement would lock you out of this workspace.',
    ),
  ).toBeTruthy()
  expect(toggle.checked).toBe(false)
})

const gated: Me = {
  user: { id: 2, email: 'member@example.com', name: 'Member' },
  workspaces: [
    { id: 1, name: 'Home', role: 'member', require_two_factor: true, two_factor_enrolment_required: true },
    { id: 2, name: 'Side', role: 'member', require_two_factor: false, two_factor_enrolment_required: false },
  ],
  can_create_workspace: false,
  has_password: true,
  password_login: true,
  is_operator: false,
}

test('a gated member sees the enrolment page, the workspaces they can still open, and sign out', async () => {
  fakeFetch({ 'GET /api/me/two-factor': { body: { enabled: false, recovery_codes_left: 0 } } })
  const out = vi.fn()
  render(<Shell me={gated} onLogout={out} />)
  expect(await screen.findByRole('heading', { name: 'Turn on two-factor sign-in' })).toBeTruthy()
  expect(screen.getByText(/Home requires two-factor sign-in for members who sign in with a password/)).toBeTruthy()
  expect(await screen.findByLabelText('Your password')).toBeTruthy()
  expect(screen.getByRole('link', { name: 'Side' })).toBeTruthy()
  expect(screen.queryByRole('link', { name: 'Home' })).toBeNull()
  fireEvent.click(screen.getByRole('button', { name: 'Sign out' }))
  expect(out).toHaveBeenCalledTimes(1)
})
