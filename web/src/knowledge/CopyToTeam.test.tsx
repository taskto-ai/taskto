// @vitest-environment jsdom
import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { afterEach, expect, test, vi } from 'vitest'
import { fakeFetch } from '../test/fakes'
import { CopyToTeam } from './CopyToTeam'

afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
})

const base = '/api/workspaces/1/spaces/2'
const doc = (path: string) => ({ path, version: 'v', size: 1, versioned: true })

test('copies into a selected folder after showing the audience, and recovers from a collision', async () => {
  let attempts = 0
  const calls = fakeFetch({
    'GET /api/workspaces/1/spaces': {
      body: {
        spaces: [
          { id: 2, kind: 'shared', name: 'Team', access: 'write', archived_at: null },
          { id: 3, kind: 'shared', name: 'Read only', access: 'read', archived_at: null },
        ],
      },
    },
    [`GET ${base}/docs?limit=1000`]: { body: { docs: [doc('plans/old.md')] } },
    [`GET ${base}/members`]: { body: { members: [{ id: 7, name: 'Ana', role: 'editor' }] } },
    [`POST ${base}/copy`]: () =>
      ++attempts === 1
        ? { status: 409, body: { code: 'doc_exists', error: 'exists' } }
        : { status: 201, body: { doc: doc('plans/new.md') } },
  })
  const copied = vi.fn()
  render(<CopyToTeam workspace={1} sourceSpace={4} path="private/note.md" onCopied={copied} onCancel={() => {}} />)
  fireEvent.change(await screen.findByLabelText('Team space'), { target: { value: '2' } })
  expect(await screen.findByText('Ana: Editor')).toBeTruthy()
  expect(screen.getByText(/original stays in your private space/)).toBeTruthy()
  expect(screen.queryByRole('option', { name: 'Read only' })).toBeNull()
  fireEvent.change(await screen.findByLabelText('Folder'), { target: { value: 'plans' } })
  fireEvent.click(screen.getByRole('button', { name: 'Copy to team space' }))
  expect(await screen.findByText('plans/note.md already exists. Choose another name or folder.')).toBeTruthy()
  fireEvent.change(screen.getByLabelText('File name'), { target: { value: 'new.md' } })
  fireEvent.click(screen.getByRole('button', { name: 'Copy to team space' }))
  await waitFor(() => expect(copied).toHaveBeenCalledWith(2, 'plans/new.md'))
  expect(calls.filter((c) => c.method === 'POST')).toHaveLength(2)
  expect(calls.filter((c) => c.method === 'POST')[1].body).toEqual({
    source_space: 4,
    source_path: 'private/note.md',
    destination_path: 'plans/new.md',
  })
})

test('shows a failed folder load and permits retry; member lookup failure does not hide the audience', async () => {
  let loads = 0
  fakeFetch({
    'GET /api/workspaces/1/spaces': {
      body: { spaces: [{ id: 2, kind: 'shared', name: 'Team', access: 'write', archived_at: null }] },
    },
    [`GET ${base}/docs?limit=1000`]: () =>
      ++loads === 1 ? { status: 403, body: { error: 'Forbidden' } } : { body: { docs: [] } },
    [`GET ${base}/members`]: { status: 403, body: { error: 'Forbidden' } },
    [`POST ${base}/copy`]: { status: 403, body: { error: 'Access lost' } },
  })
  render(<CopyToTeam workspace={1} sourceSpace={4} path="note.md" onCopied={() => {}} onCancel={() => {}} />)
  fireEvent.change(await screen.findByLabelText('Team space'), { target: { value: '2' } })
  expect(await screen.findByText('Forbidden')).toBeTruthy()
  expect(screen.getByText(/Members of this space can read/)).toBeTruthy()
  fireEvent.click(screen.getByRole('button', { name: 'Try again' }))
  await waitFor(() => expect((screen.getByLabelText('Folder') as HTMLSelectElement).disabled).toBe(false))
  fireEvent.click(screen.getByRole('button', { name: 'Copy to team space' }))
  expect(await screen.findByText('Access lost')).toBeTruthy()
})
