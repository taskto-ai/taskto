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
  await screen.findByText(/TaskTo vault.*Bob/)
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
