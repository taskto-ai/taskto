// @vitest-environment jsdom

import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { afterEach, expect, test, vi } from 'vitest'
import { fakeFetch } from '../test/fakes'
import { ConfirmFolderDelete } from './Delete'

afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
})

test('a changed folder must be previewed and confirmed again', async () => {
  const url = '/api/workspaces/1/spaces/2/folder-deletion/notes'
  let version = 'first'
  let attempt = 0
  const calls = fakeFetch({
    [`GET ${url}`]: () => ({ body: { version, count: version === 'first' ? 2 : 3, unversioned: 1 } }),
    [`POST ${url}`]: () =>
      ++attempt === 1 ? { status: 409, body: { code: 'doc_changed', error: 'changed' } } : { body: { commit: 'done' } },
  })
  const done = vi.fn()
  render(<ConfirmFolderDelete base="/api/workspaces/1/spaces/2" path="notes" onDeleted={done} onCancel={() => {}} />)
  expect(await screen.findByText(/2 files/)).toBeTruthy()
  expect(screen.getByText(/unversioned files/)).toBeTruthy()
  fireEvent.click(screen.getByRole('button', { name: 'Delete folder' }))
  await screen.findByRole('alert')
  expect((screen.getByRole('button', { name: 'Delete folder' }) as HTMLButtonElement).disabled).toBe(true)
  version = 'second'
  fireEvent.click(screen.getByRole('button', { name: 'Reload' }))
  await screen.findByText(/3 files/)
  fireEvent.click(screen.getByRole('button', { name: 'Delete folder' }))
  await waitFor(() => expect(done).toHaveBeenCalledOnce())
  expect(calls.filter((c) => c.method === 'POST').map((c) => c.body)).toEqual([
    { version: 'first' },
    { version: 'second' },
  ])
})
