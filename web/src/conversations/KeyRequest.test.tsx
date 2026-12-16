// @vitest-environment jsdom
import { act, cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { afterEach, expect, test, vi } from 'vitest'
import { beginSession, endSession } from '../session'
import { fakeFetch } from '../test/fakes'
import { KeyRequest } from './KeyRequest'

afterEach(() => {
  cleanup()
  endSession()
  vi.unstubAllGlobals()
})
const base = '/api/workspaces/1/conversations/9'
const path = `${base}/key-request`
const probe = 'synthetic-card-probe'
async function show() {
  beginSession(4)
  const calls = fakeFetch({
    [`GET ${path}`]: {
      body: {
        id: 'unique',
        name: 'SERVICE',
        purpose: 'Service integration',
        where_to_get: 'https://example.org/settings',
      },
    },
    [`POST ${path}`]: { status: 204 },
  })
  render(<KeyRequest base={base} user={4} />)
  const field = (await screen.findByLabelText(/Key value/)) as HTMLInputElement
  expect(field.type).toBe('password')
  expect(document.querySelector('a')).toBeNull()
  fireEvent.change(field, { target: { value: probe } })
  return { field, calls }
}
test('only the private card endpoint receives a value and the field is cleared', async () => {
  const { field, calls } = await show()
  fireEvent.click(screen.getByText('Save privately'))
  expect(field.value).toBe('')
  await waitFor(() => expect(field.isConnected).toBe(false))
  expect(calls.map((c) => c.path)).toEqual([path, path])
  expect(calls[1]?.body).toEqual({ id: 'unique', value: probe })
  expect(calls[1]?.headers['x-taskto-expected-user']).toBe('4')
  for (const storage of [sessionStorage, localStorage]) expect(JSON.stringify(storage)).not.toContain(probe)
  expect(document.body.textContent).not.toContain(probe)
})
test('cancel sends no key', async () => {
  const { field, calls } = await show()
  fireEvent.click(screen.getByText('Cancel'))
  await waitFor(() => expect(field.isConnected).toBe(false))
  expect(calls[1]?.body).toEqual({ id: 'unique', cancel: true })
})
test('switching accounts dismisses a request without submitting', async () => {
  const { field, calls } = await show()
  act(() => beginSession(7))
  expect(field.isConnected).toBe(false)
  expect(calls.length).toBe(1)
})
