// @vitest-environment jsdom

import { act, cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'
import { setPreferences } from '../i18n'
import { fakeFetch } from '../test/fakes'
import { useReauth } from './useReauth'

const status = 'GET /api/me/two-factor'
const code = /^Second-step code/

beforeEach(async () => {
  await setPreferences({ user: null, workspace: null })
})
afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
})

function Form({ open = true, onTake }: { open?: boolean; onTake?: (taken: unknown) => void }) {
  const reauth = useReauth()
  return (
    <>
      {open && reauth.fields}
      <button type="button" onClick={() => onTake?.(reauth.take())}>
        Send
      </button>
    </>
  )
}

test('an account without two-factor sign-in is asked for the password only', async () => {
  const calls = fakeFetch({ [status]: { body: { enabled: false, recovery_codes_left: 0 } } })
  render(<Form />)
  await waitFor(() => expect(calls).toHaveLength(1))
  await act(async () => {
    await calls[0].read
  })
  expect(screen.getByLabelText(/^Your password/)).toBeTruthy()
  expect(screen.queryByLabelText(code)).toBeNull()
})

test('an account with two-factor sign-in is asked for a code, which is sent trimmed', async () => {
  fakeFetch({ [status]: { body: { enabled: true, recovery_codes_left: 8 } } })
  const onTake = vi.fn()
  render(<Form onTake={onTake} />)
  const input = (await screen.findByLabelText(code)) as HTMLInputElement
  expect(input.required).toBe(true)
  expect(screen.queryByText(/Leave it empty/)).toBeNull()
  fireEvent.change(screen.getByLabelText(/^Your password/), { target: { value: 'pass-one' } })
  fireEvent.change(input, { target: { value: ' 123456 ' } })
  fireEvent.click(screen.getByRole('button', { name: 'Send' }))
  expect(onTake).toHaveBeenCalledWith({ password: 'pass-one', code: '123456' })
})

test('when the state cannot be read the code can still be typed, and is not required', async () => {
  fakeFetch({ [status]: { status: 500, body: { error: 'x', code: 'internal' } } })
  render(<Form />)
  const input = (await screen.findByLabelText(code)) as HTMLInputElement
  expect(input.required).toBe(false)
  expect(screen.getByText(/Leave it empty/)).toBeTruthy()
})

test('the state is read each time the fields open, and never before', async () => {
  let enabled = false
  const calls = fakeFetch({ [status]: () => ({ body: { enabled, recovery_codes_left: 0 } }) })
  const view = render(<Form open={false} />)
  expect(calls).toHaveLength(0)
  view.rerender(<Form />)
  await waitFor(() => expect(calls).toHaveLength(1))
  view.rerender(<Form open={false} />)
  enabled = true
  view.rerender(<Form />)
  expect(await screen.findByLabelText(code)).toBeTruthy()
  expect(calls).toHaveLength(2)
})
