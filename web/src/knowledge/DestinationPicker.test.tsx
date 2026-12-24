// @vitest-environment jsdom
import { cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { afterEach, expect, test, vi } from 'vitest'
import { fakeFetch } from '../test/fakes'
import { fileInput } from '../test/ui'
import { EMPTY_WHITEBOARD, NewDoc } from './NewDoc'
import { Upload } from './Upload'

afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
})
const root = '/api/workspaces/1/spaces'
const doc = (path: string) => ({ path, version: 'v1', size: 1 })
function setup(extra: Parameters<typeof fakeFetch>[0]) {
  return fakeFetch({
    [`GET ${root}`]: {
      body: {
        spaces: [
          { id: 1, name: 'Personal', kind: 'private', access: 'write' },
          { id: 2, name: 'Team', kind: 'shared', access: 'write' },
          { id: 3, name: 'Read only', kind: 'shared', access: 'read' },
        ],
      },
    },
    [`GET ${root}/1/docs?limit=1000`]: { body: { docs: [doc('current/old.md')] } },
    [`GET ${root}/2/docs?limit=1000`]: { body: { docs: [doc('plans/old.md')] } },
    ...extra,
  })
}
async function chooseTeam() {
  expect(await screen.findByText(/Only you can access/)).toBeTruthy()
  expect(screen.queryByRole('option', { name: /Read only/ })).toBeNull()
  fireEvent.change(screen.getByLabelText('Destination space'), { target: { value: '2' } })
  expect(await screen.findByText(/Members of this team space/)).toBeTruthy()
  await screen.findByRole('option', { name: 'plans' })
  fireEvent.change(screen.getByLabelText('Folder'), { target: { value: 'plans' } })
}
test('new document writes to the chosen team folder and reports its exact destination', async () => {
  const calls = setup({ [`PUT ${root}/2/docs/plans/launch.md`]: { status: 201, body: {} } })
  const done = vi.fn()
  render(
    <NewDoc
      base={`${root}/1`}
      folder="current"
      destination={{ workspace: 1, space: 1 }}
      onCreated={done}
      onChanged={() => {}}
      onCancel={() => {}}
    />,
  )
  await screen.findByRole('option', { name: 'current' })
  expect((screen.getByLabelText('Folder') as HTMLSelectElement).value).toBe('current')
  await chooseTeam()
  fireEvent.change(screen.getByLabelText('Name'), { target: { value: 'launch' } })
  await waitFor(() =>
    expect((screen.getByRole('button', { name: 'Create' }) as HTMLButtonElement).disabled).toBe(false),
  )
  fireEvent.click(screen.getByRole('button', { name: 'Create' }))
  await waitFor(() => expect(done).toHaveBeenCalledWith('plans/launch.md', 2))
  expect(calls.find((c) => c.method === 'PUT')?.path).toBe(`${root}/2/docs/plans/launch.md`)
})
test('new whiteboard creates an empty board in the chosen folder and opens it', async () => {
  const calls = setup({ [`PUT ${root}/2/docs/plans/launch.whiteboard.json`]: { status: 201, body: {} } })
  const done = vi.fn()
  render(
    <NewDoc
      base={`${root}/1`}
      whiteboard
      destination={{ workspace: 1, space: 1 }}
      onCreated={done}
      onChanged={() => {}}
      onCancel={() => {}}
    />,
  )
  await chooseTeam()
  fireEvent.change(screen.getByLabelText('Name'), { target: { value: 'launch.whiteboard.json' } })
  fireEvent.click(screen.getByRole('button', { name: 'Create' }))
  await waitFor(() => expect(done).toHaveBeenCalledWith('plans/launch.whiteboard.json', 2))
  expect(calls.find((c) => c.method === 'PUT')?.body).toEqual({ content_base64: btoa(EMPTY_WHITEBOARD) })
})
test('upload conflict requires replace and uses the chosen destination version', async () => {
  let attempts = 0
  const calls = setup({
    [`PUT ${root}/2/docs/plans/photo.png`]: () =>
      ++attempts === 1 ? { status: 409, body: { code: 'doc_exists', error: 'exists' } } : { body: {} },
    [`GET ${root}/2/docs/plans/photo.png`]: { body: doc('plans/photo.png') },
    [`PUT ${root}/2/docs/plans/photo.png?base_version=v1`]: { body: {} },
  })
  const done = vi.fn()
  render(
    <Upload
      base={`${root}/1`}
      destination={{ workspace: 1, space: 1 }}
      onDone={done}
      onChanged={() => {}}
      onCancel={() => {}}
    />,
  )
  await chooseTeam()
  const dialog = screen.getByRole('dialog')
  fireEvent.change(fileInput(within(dialog).getByLabelText('File')), {
    target: { files: [new File(['x'], 'photo.png')] },
  })
  await waitFor(() =>
    expect((within(dialog).getByRole('button', { name: 'Upload' }) as HTMLButtonElement).disabled).toBe(false),
  )
  fireEvent.click(within(dialog).getByRole('button', { name: 'Upload' }))
  fireEvent.click(await within(dialog).findByRole('button', { name: 'Replace the existing file' }))
  await waitFor(() => expect(done).toHaveBeenCalledWith('plans/photo.png', 2))
  expect(calls.some((c) => c.path === `${root}/2/docs/plans/photo.png?base_version=v1`)).toBe(true)
})
