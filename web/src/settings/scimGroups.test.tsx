// @vitest-environment jsdom

import { cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { afterEach, expect, test, vi } from 'vitest'
import { endSession } from '../session'
import { fakeFetch } from '../test/fakes'
import { ScimGroupsPanel } from './ScimGroups'

afterEach(() => {
  cleanup()
  endSession()
  window.localStorage.clear()
  vi.unstubAllGlobals()
})

const BASE = '/api/workspaces/1/scim/mappings'
const SPACES = '/api/workspaces/1/spaces?all=true'

const space = (id: number, name: string, extra: object = {}) => ({
  id,
  workspace_id: 1,
  kind: 'shared',
  name,
  archived_at: null,
  access: 'write',
  ...extra,
})

const spaces = {
  spaces: [space(7, 'Design'), space(8, 'Legal'), space(9, 'Old'), { ...space(10, 'Mine'), kind: 'private' }].map(
    (s) => (s.id === 9 ? { ...s, archived_at: '2026-01-01T00:00:00.000Z' } : s),
  ),
}

function server(groups: object[]) {
  const state = { groups }
  const calls = fakeFetch({
    [`GET ${BASE}`]: () => ({ body: { groups: state.groups } }),
    [`GET ${SPACES}`]: { body: spaces },
    [`PUT ${BASE}/1/role`]: { status: 204 },
    [`DELETE ${BASE}/1/role`]: { status: 204 },
    [`PUT ${BASE}/1/spaces/8`]: { status: 204 },
    [`PUT ${BASE}/1/spaces/7`]: { status: 204 },
    [`DELETE ${BASE}/1/spaces/7`]: { status: 204 },
  })
  return calls
}

const group = (extra: object = {}) => ({ id: 1, name: 'Engineering', members: 3, role: null, spaces: [], ...extra })

test('with no groups it says where they come from', async () => {
  server([])
  render(<ScimGroupsPanel workspace={1} />)
  expect(await screen.findByText('No groups yet')).toBeTruthy()
  expect(screen.getByText('When your identity provider sends its groups, they appear here.')).toBeTruthy()
})

test('a group shows its people, role and spaces, and offers only live shared spaces that are not mapped yet', async () => {
  server([group({ role: 'member', spaces: [{ space_id: 7, name: 'Design', role: 'editor', archived: false }] })])
  render(<ScimGroupsPanel workspace={1} />)
  expect(await screen.findByRole('heading', { name: 'Engineering' })).toBeTruthy()
  expect(screen.getByText('3 people')).toBeTruthy()
  expect((screen.getByLabelText('Workspace role for Engineering') as HTMLSelectElement).value).toBe('member')
  expect((screen.getByLabelText('Role in Design for Engineering') as HTMLSelectElement).value).toBe('editor')
  const choices = within(await screen.findByLabelText('Shared space for Engineering'))
    .getAllByRole('option')
    .map((o) => o.textContent)
  expect(choices).toEqual(['Add a shared space…', 'Legal'])
})

test('choosing admin asks first and then saves the role', async () => {
  const calls = server([group()])
  render(<ScimGroupsPanel workspace={1} />)
  fireEvent.change(await screen.findByLabelText('Workspace role for Engineering'), { target: { value: 'admin' } })
  expect(await screen.findByText('Make everyone in Engineering an admin?')).toBeTruthy()
  expect(calls.filter((c) => c.method === 'PUT')).toEqual([])
  fireEvent.click(screen.getByRole('button', { name: 'Make them admins' }))
  await waitFor(() => expect(calls.filter((c) => c.method === 'PUT').map((c) => c.body)).toEqual([{ role: 'admin' }]))
})

test('declining the admin question changes nothing', async () => {
  const calls = server([group()])
  render(<ScimGroupsPanel workspace={1} />)
  fireEvent.change(await screen.findByLabelText('Workspace role for Engineering'), { target: { value: 'admin' } })
  fireEvent.click(await screen.findByRole('button', { name: 'Cancel' }))
  await waitFor(() => expect(screen.queryByText('Make everyone in Engineering an admin?')).toBeNull())
  expect(calls.filter((c) => c.method !== 'GET')).toEqual([])
})

test('choosing no role removes the mapping', async () => {
  const calls = server([group({ role: 'member' })])
  render(<ScimGroupsPanel workspace={1} />)
  fireEvent.change(await screen.findByLabelText('Workspace role for Engineering'), { target: { value: '' } })
  await waitFor(() => expect(calls.some((c) => c.method === 'DELETE' && c.path === `${BASE}/1/role`)).toBe(true))
})

test('a space is added with a role, its role changed and removed', async () => {
  const calls = server([group({ spaces: [{ space_id: 7, name: 'Design', role: 'viewer', archived: false }] })])
  render(<ScimGroupsPanel workspace={1} />)
  fireEvent.change(await screen.findByLabelText('Shared space for Engineering'), { target: { value: '8' } })
  fireEvent.change(screen.getByLabelText('Role in the new space for Engineering'), { target: { value: 'editor' } })
  fireEvent.click(screen.getByRole('button', { name: 'Add the space to Engineering' }))
  await waitFor(() => expect(calls.some((c) => c.method === 'PUT' && c.path === `${BASE}/1/spaces/8`)).toBe(true))
  expect(calls.find((c) => c.path === `${BASE}/1/spaces/8`)?.body).toEqual({ role: 'editor' })

  fireEvent.change(screen.getByLabelText('Role in Design for Engineering'), { target: { value: 'editor' } })
  await waitFor(() => expect(calls.some((c) => c.method === 'PUT' && c.path === `${BASE}/1/spaces/7`)).toBe(true))
  fireEvent.click(screen.getByRole('button', { name: 'Stop giving Engineering access to Design' }))
  await waitFor(() => expect(calls.some((c) => c.method === 'DELETE' && c.path === `${BASE}/1/spaces/7`)).toBe(true))
})

test('a refused change shows the translated reason', async () => {
  fakeFetch({
    [`GET ${BASE}`]: { body: { groups: [group({ role: 'admin' })] } },
    [`GET ${SPACES}`]: { body: spaces },
    [`DELETE ${BASE}/1/role`]: { status: 409, body: { error: 'x', code: 'scim_last_admin' } },
  })
  render(<ScimGroupsPanel workspace={1} />)
  fireEvent.change(await screen.findByLabelText('Workspace role for Engineering'), { target: { value: '' } })
  expect(await screen.findByText(/no admin/i)).toBeTruthy()
})
