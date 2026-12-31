// @vitest-environment jsdom
import { cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { afterEach, expect, test, vi } from 'vitest'
import { fakeFetch } from '../test/fakes'
import { SharedKeys } from './SharedKeys'

afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
})
const path = '/api/workspaces/1/shared-keys'
const members = [
  { id: 4, name: 'Alice', email: 'alice@example.org' },
  { id: 9, name: 'Bob', email: 'bob@example.org' },
]
test('workspace keys disclose grants, and a grant edit never resends a key', async () => {
  const calls = fakeFetch({
    'GET /api/workspaces/1/members': { body: { members } },
    [`GET ${path}`]: {
      body: {
        keys: [
          { id: 1, version: 3, name: 'SYNC', source: 'local', connector: true, users: [9], value: 'private-canary' },
        ],
      },
    },
    [`PATCH ${path}/1`]: { status: 204 },
  })
  render(<SharedKeys workspace={1} user={4} />)
  await screen.findByText(/taskto\.ai vault.*Bob/)
  expect(document.body.textContent).not.toContain('private-canary')
  fireEvent.click(screen.getByText('Manage access'))
  const dialog = within(screen.getByRole('dialog'))
  expect(dialog.queryByLabelText(/Key value/)).toBeNull()
  fireEvent.click(dialog.getByLabelText(/Bob/))
  fireEvent.click(dialog.getByText('Save'))
  await waitFor(() => expect(calls.find((c) => c.method === 'PATCH')?.body).toEqual({ version: 3, users: [] }))
  expect(calls.every((c) => c.headers['x-taskto-expected-user'] === '4')).toBe(true)
})
test('registration binds a single header and action to explicit users and clears the value', async () => {
  const calls = fakeFetch({
    'GET /api/workspaces/1/members': { body: { members } },
    [`GET ${path}`]: { body: { keys: [] } },
    [`POST ${path}`]: { status: 204 },
  })
  render(<SharedKeys workspace={1} user={4} />)
  await screen.findByText(/No workspace keys/)
  fireEvent.click(screen.getByText('Add workspace key'))
  const dialog = within(screen.getByRole('dialog'))
  fireEvent.change(dialog.getByLabelText('Key name'), { target: { value: 'SYNC' } })
  const field = dialog.getByLabelText(/Key value/) as HTMLInputElement
  expect(field.type).toBe('password')
  fireEvent.change(field, { target: { value: 'synthetic-value' } })
  fireEvent.click(dialog.getByLabelText('Connect an MCP tool'))
  fireEvent.change(dialog.getByLabelText('MCP server URL'), { target: { value: 'https://example.org/mcp' } })
  fireEvent.change(dialog.getByLabelText('Remote tool name'), { target: { value: 'sync' } })
  fireEvent.click(dialog.getByLabelText(/Bob/))
  fireEvent.click(dialog.getByText('Save'))
  expect(field.value).toBe('')
  await waitFor(() =>
    expect(calls.find((c) => c.method === 'POST')?.body).toEqual({
      name: 'SYNC',
      source: 'local',
      value: 'synthetic-value',
      endpoint: 'https://example.org/mcp',
      tool: 'sync',
      header: 'bearer',
      users: [9],
    }),
  )
})

test('a failed 1Password check clears both fields and never falls back to sending the token as a local key', async () => {
  const calls = fakeFetch({
    'GET /api/workspaces/1/members': { body: { members } },
    [`GET ${path}`]: { body: { keys: [] } },
    [`POST ${path}`]: { status: 503, body: { code: 'vault_provider_unavailable', error: 'synthetic diagnostic' } },
  })
  render(<SharedKeys workspace={1} user={4} />)
  await screen.findByText(/No workspace keys/)
  fireEvent.click(screen.getByText('Add workspace key'))
  const dialog = within(screen.getByRole('dialog'))
  fireEvent.change(dialog.getByLabelText('Key name'), { target: { value: 'SYNC' } })
  const change = (label: RegExp, value: string) => {
    const input = dialog.getByLabelText(label) as HTMLInputElement
    fireEvent.change(input, { target: { value } })
    return input
  }
  change(/Key value/, 'discarded')
  change(/Key source/, 'onepassword')
  const ref = change(/field reference/, 'op://vault/item/field')
  const token = change(/service account token/, 'synthetic-account')
  expect(ref.type).toBe('password')
  expect(token.type).toBe('password')
  change(/MCP server URL/, 'https://example.org/mcp')
  change(/Remote tool name/, 'sync')
  fireEvent.click(dialog.getByText('Save'))
  await dialog.findByText(/Couldn’t read the 1Password field/)
  expect(ref.value).toBe('')
  expect(token.value).toBe('')
  expect(document.body.textContent).not.toContain('synthetic')
  expect(calls.filter((c) => c.method === 'POST').map((c) => c.body)).toEqual([
    {
      name: 'SYNC',
      source: 'onepassword',
      value: 'synthetic-account',
      reference: 'op://vault/item/field',
      endpoint: 'https://example.org/mcp',
      tool: 'sync',
      header: 'bearer',
      users: [],
    },
  ])
  change(/Key source/, 'local')
  expect((dialog.getByLabelText(/Key value/) as HTMLInputElement).value).toBe('')
})

test('answers require a separate warning and bind the admin decision to the key version', async () => {
  const calls = fakeFetch({
    'GET /api/workspaces/1/members': { body: { members } },
    [`GET ${path}`]: {
      body: {
        keys: [{ id: 2, version: 7, name: 'LOOKUP', source: 'local', connector: true, answers: false, users: [9] }],
      },
    },
    [`PUT ${path}/2/answers`]: { status: 204 },
  })
  render(<SharedKeys workspace={1} user={4} />)
  fireEvent.click(await screen.findByText('Allow answers'))
  const warning = await screen.findByText(/The answer goes to the agent/)
  expect(warning.textContent).toMatch(/key.*untrusted/)
  expect(calls.some((c) => c.method === 'PUT')).toBe(false)
  fireEvent.click(screen.getAllByText('Allow answers').at(-1) as HTMLElement)
  await waitFor(() =>
    expect(calls.find((c) => c.method === 'PUT')?.body).toEqual({ version: 7, enabled: true, accept_risk: true }),
  )
})
