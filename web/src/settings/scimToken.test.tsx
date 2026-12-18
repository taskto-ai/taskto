// @vitest-environment jsdom

import { cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { afterEach, expect, test, vi } from 'vitest'
import { endSession } from '../session'
import { fakeFetch } from '../test/fakes'
import { ScimTokenPanel } from './ScimToken'

afterEach(() => {
  cleanup()
  endSession()
  window.localStorage.clear()
  vi.unstubAllGlobals()
})

const TOKEN = '/api/workspaces/1/scim/token'
const VALUE = 'scim_aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa'

function server(initial: 'set' | 'not set') {
  const state = { token: initial }
  const calls = fakeFetch({
    [`GET ${TOKEN}`]: () => ({ body: { token: state.token } }),
    [`POST ${TOKEN}`]: () => {
      state.token = 'set'
      return { status: 201, body: { token: 'set', value: VALUE } }
    },
    [`DELETE ${TOKEN}`]: () => {
      state.token = 'not set'
      return { body: { token: 'not set' } }
    },
  })
  return calls
}

test('with no token the panel offers to create one and shows it once, with the address to give the provider', async () => {
  const calls = server('not set')
  render(<ScimTokenPanel workspace={1} />)
  fireEvent.click(await screen.findByRole('button', { name: 'Create token' }))
  const field = (await screen.findByLabelText('SCIM token')) as HTMLInputElement
  expect(field.value).toBe(VALUE)
  expect(calls.filter((c) => c.method === 'POST')).toHaveLength(1)
  expect((screen.getByLabelText('SCIM base URL') as HTMLInputElement).value).toBe(
    `${window.location.origin}/scim/v2/workspaces/1`,
  )

  fireEvent.click(screen.getByRole('button', { name: 'Done' }))
  await waitFor(() => expect(screen.queryByLabelText('SCIM token')).toBeNull())
  expect(await screen.findByRole('button', { name: 'Replace token' })).toBeTruthy()
  expect(document.body.textContent).not.toContain(VALUE)
})

test('replacing asks first, and a refusal sends nothing', async () => {
  const calls = server('set')
  render(<ScimTokenPanel workspace={1} />)
  fireEvent.click(await screen.findByRole('button', { name: 'Replace token' }))
  const dialog = await screen.findByRole('alertdialog')
  expect(
    within(dialog).getByText('The current token stops working at once. Your identity provider needs the new one.'),
  ).toBeTruthy()
  fireEvent.click(within(dialog).getByRole('button', { name: 'Cancel' }))
  await waitFor(() => expect(screen.queryByRole('alertdialog')).toBeNull())
  expect(calls.some((c) => c.method === 'POST')).toBe(false)

  fireEvent.click(screen.getByRole('button', { name: 'Replace token' }))
  fireEvent.click(within(await screen.findByRole('alertdialog')).getByRole('button', { name: 'Yes, replace it' }))
  expect(((await screen.findByLabelText('SCIM token')) as HTMLInputElement).value).toBe(VALUE)
  expect(calls.filter((c) => c.method === 'POST')).toHaveLength(1)
})

test('revoking asks first, forgets a token that was shown and reads the state back', async () => {
  const calls = server('set')
  render(<ScimTokenPanel workspace={1} />)
  fireEvent.click(await screen.findByRole('button', { name: 'Revoke token' }))
  fireEvent.click(within(await screen.findByRole('alertdialog')).getByRole('button', { name: 'Yes, revoke it' }))
  expect(await screen.findByRole('button', { name: 'Create token' })).toBeTruthy()
  expect(calls.filter((c) => c.method === 'DELETE')).toHaveLength(1)
  expect(screen.queryByRole('button', { name: 'Revoke token' })).toBeNull()
})

test('a refusal is shown in words and no token appears', async () => {
  fakeFetch({
    [`GET ${TOKEN}`]: { body: { token: 'not set' } },
    [`POST ${TOKEN}`]: { status: 403, body: { error: 'x', code: 'admin_only' } },
  })
  render(<ScimTokenPanel workspace={1} />)
  fireEvent.click(await screen.findByRole('button', { name: 'Create token' }))
  expect(await screen.findByText('Only a workspace admin can do this.')).toBeTruthy()
  expect(screen.queryByLabelText('SCIM token')).toBeNull()
})
