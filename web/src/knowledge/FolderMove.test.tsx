// @vitest-environment jsdom
import { cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { afterEach, expect, test, vi } from 'vitest'
import { fakeFetch } from '../test/fakes'
import { FolderMove } from './FolderMove'

const base = '/api/workspaces/1/spaces/1'
const docs = [
  { path: 'draft/a.md', version: 'v1', size: 1, versioned: true },
  { path: 'other/b.md', version: 'v2', size: 1, versioned: true },
]
afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
})
function setup(mode: 'rename' | 'move', failure = false) {
  const calls = fakeFetch({
    [`GET ${base}/document-pins`]: { body: { docs: [{ path: 'draft/a.md' }] } },
    [`GET ${base}/publications`]: {
      body: { publications: [{ id: 1, kind: 'document', subject: 'draft/a.md', title: 'Public draft' }] },
    },
    [`PATCH ${base}/docs/draft`]: failure
      ? { status: 409, body: { code: 'doc_exists', error: 'exists', params: { path: 'other' } } }
      : { body: { commit: 'abc' } },
  })
  const moved = vi.fn()
  render(
    <FolderMove
      base={base}
      path="draft"
      docs={docs}
      mode={mode}
      onMoved={moved}
      onReload={() => {}}
      onCancel={() => {}}
    />,
  )
  return { calls, moved }
}
test('renames a folder and warns about known published links and pins', async () => {
  const { calls, moved } = setup('rename')
  expect(await screen.findByText('Public draft')).toBeTruthy()
  expect(screen.getByText('draft/a.md')).toBeTruthy()
  expect(screen.getByText(/Other links or pins may also be affected/)).toBeTruthy()
  fireEvent.change(screen.getByLabelText('Folder name'), { target: { value: 'final' } })
  fireEvent.click(within(screen.getByRole('dialog')).getByRole('button', { name: 'Rename folder' }))
  await waitFor(() => expect(moved).toHaveBeenCalledWith('final'))
  expect(calls.find((c) => c.method === 'PATCH')?.body).toEqual({ to: 'final' })
})
test('moves a folder into another folder in the same space', async () => {
  const { calls, moved } = setup('move')
  expect(screen.queryByRole('option', { name: 'draft' })).toBeNull()
  fireEvent.change(screen.getByLabelText('Folder'), { target: { value: 'other' } })
  fireEvent.click(within(screen.getByRole('dialog')).getByRole('button', { name: 'Move folder' }))
  await waitFor(() => expect(moved).toHaveBeenCalledWith('other/draft'))
  expect(calls.find((c) => c.method === 'PATCH')?.body).toEqual({ to: 'other/draft' })
})
test('keeps the dialog open when the destination is occupied', async () => {
  const { moved } = setup('rename', true)
  fireEvent.change(screen.getByLabelText('Folder name'), { target: { value: 'other' } })
  fireEvent.click(within(screen.getByRole('dialog')).getByRole('button', { name: 'Rename folder' }))
  await screen.findByRole('alert')
  expect(moved).not.toHaveBeenCalled()
})
