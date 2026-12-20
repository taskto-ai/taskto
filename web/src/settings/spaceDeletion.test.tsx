// @vitest-environment jsdom

import { cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { afterEach, expect, test, vi } from 'vitest'
import type { SpaceDeletion } from '../api'
import { endSession } from '../session'
import { fakeFetch } from '../test/fakes'
import { resetToasts } from '../ui/Toast'
import { SpacesTab } from './SpacesTab'

afterEach(() => {
  cleanup()
  endSession()
  resetToasts()
  window.localStorage.clear()
  vi.unstubAllGlobals()
})

const DELETION = '/api/workspaces/1/spaces/4/deletion'
const team = { id: 4, workspace_id: 1, kind: 'shared', name: 'Team', archived_at: null, access: 'none' }

const deletion = (extra: Partial<SpaceDeletion> = {}): SpaceDeletion => ({
  id: 9,
  space_id: 4,
  space_generation: 31,
  state: 'requested',
  was_archived: false,
  requested_at: '2026-12-20T09:00:00.000Z',
  requested_by: { id: 1, name: 'Ann' },
  purge_after: '2027-01-19T09:00:00.000Z',
  cancelled_at: null,
  cancelled_by: null,
  ...extra,
})

function server(current: SpaceDeletion | null, routes: Record<string, object> = {}) {
  return fakeFetch({
    'GET /api/workspaces/1/spaces?all=true': {
      body: { spaces: [current ? { ...team, archived_at: '2026-12-20T09:00:00.000Z' } : team] },
    },
    'GET /api/workspaces/1/space-access-requests': { body: { requests: [] } },
    'GET /api/workspaces/1/agent-policy': { body: { denied_spaces: [] } },
    'GET /api/workspaces/1/agent-policy/spaces': { body: { spaces: [{ id: 4, name: 'Team', generation: 31 }] } },
    'GET /api/workspaces/1/members': { body: { members: [] } },
    'GET /api/workspaces/1/spaces/4/members': { body: { members: [] } },
    'GET /api/workspaces/1/publications': { body: { publications: [] } },
    [`GET ${DELETION}`]: current
      ? { body: current }
      : { status: 404, body: { error: 'none', code: 'space_deletion_not_found' } },
    ...routes,
  })
}

async function manage() {
  render(<SpacesTab workspace={1} />)
  fireEvent.click(await screen.findByRole('button', { name: 'Manage Team' }))
  return screen.findByRole('dialog', { name: 'Team' })
}

async function openDelete() {
  const space = await manage()
  fireEvent.click(await within(space).findByRole('button', { name: 'Delete space…' }))
  return screen.findByRole('dialog', { name: 'Delete Team?' })
}

test('a space with no request offers Delete, and the button waits for the exact name and the password', async () => {
  const calls = server(null)
  const dialog = await openDelete()
  const confirm = within(dialog).getByRole('button', { name: 'Delete space' }) as HTMLButtonElement
  expect(confirm.disabled).toBe(true)

  fireEvent.change(within(dialog).getByLabelText(/Type the space’s name/), { target: { value: 'team' } })
  fireEvent.change(within(dialog).getByLabelText(/Your password/), { target: { value: 'secret' } })
  await waitFor(() => expect(calls.some((c) => c.path === '/api/workspaces/1/agent-policy/spaces')).toBe(true))
  expect(confirm.disabled).toBe(true)

  fireEvent.change(within(dialog).getByLabelText(/Type the space’s name/), { target: { value: 'Team' } })
  await waitFor(() => expect(confirm.disabled).toBe(false))
  fireEvent.change(within(dialog).getByLabelText(/Your password/), { target: { value: '' } })
  expect(confirm.disabled).toBe(true)
  expect(calls.filter((c) => c.method === 'POST')).toEqual([])
})

test('confirming sends the name, the space’s generation, the password and the code, then shows the request', async () => {
  let current: SpaceDeletion | null = null
  const calls = server(null, {
    [`GET ${DELETION}`]: () =>
      current ? { body: current } : { status: 404, body: { error: 'none', code: 'space_deletion_not_found' } },
    [`POST ${DELETION}`]: () => {
      current = deletion()
      return { status: 201, body: current }
    },
  })
  const dialog = await openDelete()
  fireEvent.change(within(dialog).getByLabelText(/Type the space’s name/), { target: { value: 'Team' } })
  fireEvent.change(within(dialog).getByLabelText(/Your password/), { target: { value: 'secret' } })
  fireEvent.change(within(dialog).getByLabelText(/Second-step code/), { target: { value: ' 123456 ' } })
  const confirm = within(dialog).getByRole('button', { name: 'Delete space' }) as HTMLButtonElement
  await waitFor(() => expect(confirm.disabled).toBe(false))
  fireEvent.click(confirm)

  await waitFor(() =>
    expect(calls.find((c) => c.method === 'POST')?.body).toEqual({
      name: 'Team',
      generation: 31,
      password: 'secret',
      code: '123456',
    }),
  )
  expect(await screen.findByText('Deletion requested')).toBeTruthy()
  expect(screen.queryByRole('dialog', { name: 'Delete Team?' })).toBeNull()
})

test('a refusal is shown translated and the dialog stays open with the password cleared', async () => {
  server(null, {
    [`POST ${DELETION}`]: { status: 409, body: { error: 'held', code: 'space_deletion_held' } },
  })
  const dialog = await openDelete()
  fireEvent.change(within(dialog).getByLabelText(/Type the space’s name/), { target: { value: 'Team' } })
  fireEvent.change(within(dialog).getByLabelText(/Your password/), { target: { value: 'secret' } })
  const confirm = within(dialog).getByRole('button', { name: 'Delete space' }) as HTMLButtonElement
  await waitFor(() => expect(confirm.disabled).toBe(false))
  fireEvent.click(confirm)
  expect(
    await within(dialog).findByText(
      'A legal hold covers this shared space, so it can’t be deleted while the hold is in force.',
    ),
  ).toBeTruthy()
  expect((within(dialog).getByLabelText(/Your password/) as HTMLInputElement).value).toBe('')
})

test('a wrong password is shown translated', async () => {
  server(null, {
    [`POST ${DELETION}`]: { status: 403, body: { error: 'nope', code: 'wrong_password' } },
  })
  const dialog = await openDelete()
  fireEvent.change(within(dialog).getByLabelText(/Type the space’s name/), { target: { value: 'Team' } })
  fireEvent.change(within(dialog).getByLabelText(/Your password/), { target: { value: 'secret' } })
  const confirm = within(dialog).getByRole('button', { name: 'Delete space' }) as HTMLButtonElement
  await waitFor(() => expect(confirm.disabled).toBe(false))
  fireEvent.click(confirm)
  expect(await within(dialog).findByText(/password/i, { selector: '.ui-notice *' })).toBeTruthy()
})

test('closing the dialog sends nothing', async () => {
  const calls = server(null)
  const dialog = await openDelete()
  fireEvent.click(within(dialog).getByRole('button', { name: 'Cancel' }))
  await waitFor(() => expect(screen.queryByRole('dialog', { name: 'Delete Team?' })).toBeNull())
  expect(calls.filter((c) => c.method !== 'GET')).toEqual([])
})

test('a pending request shows its purge date and Cancel, with no Delete or Unarchive', async () => {
  server(deletion())
  const space = await manage()
  expect(await within(space).findByText('Deletion requested')).toBeTruthy()
  expect(within(space).getByText(/Requested by Ann on/)).toBeTruthy()
  expect(within(space).getByText(/is deleted from .*2027/)).toBeTruthy()
  expect(within(space).getByRole('button', { name: 'Cancel deletion' })).toBeTruthy()
  expect(within(space).queryByRole('button', { name: 'Delete space…' })).toBeNull()
  expect(within(space).queryByRole('button', { name: 'Unarchive' })).toBeNull()
})

test('cancelling asks for the password again and sends it', async () => {
  let current: SpaceDeletion | null = deletion()
  const calls = server(deletion(), {
    [`GET ${DELETION}`]: () =>
      current ? { body: current } : { status: 404, body: { error: 'none', code: 'space_deletion_not_found' } },
    [`DELETE ${DELETION}`]: () => {
      const cancelled = deletion({ state: 'cancelled' })
      current = cancelled
      return { body: cancelled }
    },
  })
  const space = await manage()
  fireEvent.click(await within(space).findByRole('button', { name: 'Cancel deletion' }))
  const dialog = await screen.findByRole('dialog', { name: 'Cancel the deletion of Team?' })
  const go = within(dialog).getByRole('button', { name: 'Cancel deletion' }) as HTMLButtonElement
  expect(go.disabled).toBe(true)
  fireEvent.change(within(dialog).getByLabelText(/Your password/), { target: { value: 'secret' } })
  expect(go.disabled).toBe(false)
  fireEvent.click(go)
  await waitFor(() => expect(calls.find((c) => c.method === 'DELETE')?.body).toEqual({ password: 'secret', code: '' }))
  await waitFor(() => expect(screen.queryByRole('dialog', { name: 'Cancel the deletion of Team?' })).toBeNull())
  expect(
    await within(await screen.findByRole('dialog', { name: 'Team' })).findByRole('button', { name: 'Delete space…' }),
  ).toBeTruthy()
})

test('a refused cancel after the purge started is shown translated', async () => {
  server(deletion(), {
    [`DELETE ${DELETION}`]: { status: 409, body: { error: 'purging', code: 'space_deletion_purging' } },
  })
  const space = await manage()
  fireEvent.click(await within(space).findByRole('button', { name: 'Cancel deletion' }))
  const dialog = await screen.findByRole('dialog', { name: 'Cancel the deletion of Team?' })
  fireEvent.change(within(dialog).getByLabelText(/Your password/), { target: { value: 'secret' } })
  fireEvent.click(within(dialog).getByRole('button', { name: 'Cancel deletion' }))
  expect(
    await within(dialog).findByText('The purge of this shared space has started, so the deletion can’t be cancelled.'),
  ).toBeTruthy()
})

test('a purging request says it can’t be cancelled and offers neither Cancel nor Delete', async () => {
  server(deletion({ state: 'purging' }))
  const space = await manage()
  expect(await within(space).findByText('Deletion in progress')).toBeTruthy()
  expect(within(space).getByText(/can’t be cancelled/)).toBeTruthy()
  expect(within(space).queryByRole('button', { name: 'Cancel deletion' })).toBeNull()
  expect(within(space).queryByRole('button', { name: 'Delete space…' })).toBeNull()
})

test('a cancelled request offers Delete again', async () => {
  server(deletion({ state: 'cancelled' }))
  const space = await manage()
  expect(await within(space).findByRole('button', { name: 'Delete space…' })).toBeTruthy()
})
