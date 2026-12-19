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
  const state = { token: initial, id: initial === 'set' ? 'aaaaaaaaaaaaaaaa' : '', made: 0 }
  const calls = fakeFetch({
    [`GET ${TOKEN}`]: () => ({ body: { token: state.token, id: state.id } }),
    [`POST ${TOKEN}`]: (call) => {
      if ((call.body as { current?: string }).current !== state.id) {
        return { status: 409, body: { error: 'x', code: 'scim_token_changed' } }
      }
      state.made += 1
      state.token = 'set'
      state.id = `bbbbbbbbbbbbbbb${state.made}`
      return { status: 201, body: { token: 'set', value: VALUE } }
    },
    [`DELETE ${TOKEN}`]: (call) => {
      if ((call.body as { current?: string }).current !== state.id) {
        return { status: 409, body: { error: 'x', code: 'scim_token_changed' } }
      }
      state.token = 'not set'
      state.id = ''
      return { body: { token: 'not set', id: '' } }
    },
  })
  return calls
}

const posts = (calls: { method: string; body: unknown }[]) => calls.filter((c) => c.method === 'POST')

test('with no token the panel offers to create one and shows it once, with the address to give the provider', async () => {
  const calls = server('not set')
  render(<ScimTokenPanel workspace={1} />)
  fireEvent.click(await screen.findByRole('button', { name: 'Create token' }))
  const field = (await screen.findByLabelText('SCIM token')) as HTMLInputElement
  expect(field.value).toBe(VALUE)
  expect(posts(calls).map((c) => c.body)).toEqual([{ current: '' }])
  expect((screen.getByLabelText('SCIM base URL') as HTMLInputElement).value).toBe(
    `${window.location.origin}/scim/v2/workspaces/1`,
  )

  fireEvent.click(screen.getByRole('button', { name: 'Done' }))
  await waitFor(() => expect(screen.queryByLabelText('SCIM token')).toBeNull())
  expect(await screen.findByRole('button', { name: 'Replace token' })).toBeTruthy()
  expect(document.body.textContent).not.toContain(VALUE)
})

test('replacing asks first, a refusal sends nothing, and the change names the token that was seen', async () => {
  const calls = server('set')
  render(<ScimTokenPanel workspace={1} />)
  fireEvent.click(await screen.findByRole('button', { name: 'Replace token' }))
  const dialog = await screen.findByRole('alertdialog')
  expect(
    within(dialog).getByText('The current token stops working at once. Your identity provider needs the new one.'),
  ).toBeTruthy()
  fireEvent.click(within(dialog).getByRole('button', { name: 'Cancel' }))
  await waitFor(() => expect(screen.queryByRole('alertdialog')).toBeNull())
  expect(posts(calls)).toHaveLength(0)

  fireEvent.click(screen.getByRole('button', { name: 'Replace token' }))
  fireEvent.click(within(await screen.findByRole('alertdialog')).getByRole('button', { name: 'Yes, replace it' }))
  expect(((await screen.findByLabelText('SCIM token')) as HTMLInputElement).value).toBe(VALUE)
  expect(posts(calls).map((c) => c.body)).toEqual([{ current: 'aaaaaaaaaaaaaaaa' }])
})

test('revoking asks first, forgets a token that was shown and reads the state back', async () => {
  const calls = server('set')
  render(<ScimTokenPanel workspace={1} />)
  fireEvent.click(await screen.findByRole('button', { name: 'Replace token' }))
  fireEvent.click(within(await screen.findByRole('alertdialog')).getByRole('button', { name: 'Yes, replace it' }))
  expect(((await screen.findByLabelText('SCIM token')) as HTMLInputElement).value).toBe(VALUE)

  fireEvent.click(await screen.findByRole('button', { name: 'Revoke token' }))
  fireEvent.click(within(await screen.findByRole('alertdialog')).getByRole('button', { name: 'Yes, revoke it' }))
  expect(await screen.findByRole('button', { name: 'Create token' })).toBeTruthy()
  expect(calls.filter((c) => c.method === 'DELETE').map((c) => c.body)).toEqual([{ current: 'bbbbbbbbbbbbbbb1' }])
  expect(screen.queryByLabelText('SCIM token')).toBeNull()
  expect(document.body.textContent).not.toContain(VALUE)
  expect(screen.queryByRole('button', { name: 'Revoke token' })).toBeNull()
})

test('a token another admin changed is not replaced: the refusal is shown and the state is read again', async () => {
  let reads = 0
  const calls = fakeFetch({
    [`GET ${TOKEN}`]: () => {
      reads += 1
      return { body: reads === 1 ? { token: 'not set', id: '' } : { token: 'set', id: 'cccccccccccccccc' } }
    },
    [`POST ${TOKEN}`]: { status: 409, body: { error: 'x', code: 'scim_token_changed' } },
  })
  render(<ScimTokenPanel workspace={1} />)
  fireEvent.click(await screen.findByRole('button', { name: 'Create token' }))
  expect(await screen.findByText(/The SCIM token changed since this page was loaded/)).toBeTruthy()
  expect(screen.queryByLabelText('SCIM token')).toBeNull()
  expect(await screen.findByRole('button', { name: 'Replace token' })).toBeTruthy()
  expect(calls.filter((c) => c.method === 'GET')).toHaveLength(2)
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
