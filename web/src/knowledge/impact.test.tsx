// @vitest-environment jsdom
import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { afterEach, expect, test, vi } from 'vitest'
import type { Doc } from '../api'
import { beginSession, resetSession } from '../session'
import { fakeFetch } from '../test/fakes'
import { ConfirmDelete } from './Delete'
import { Move } from './Move'

const base = '/api/workspaces/1/spaces/3'
const doc: Doc = { path: 'plan.md', version: 'v1', size: 4, versioned: true }
const publication = {
  kind: 'document',
  subject: 'plan.md',
  title: 'Customer plan',
  created_by: 7,
  ended: false,
}

afterEach(() => {
  cleanup()
  resetSession()
  vi.unstubAllGlobals()
})

function renderDelete() {
  const onDeleted = vi.fn()
  render(
    <ConfirmDelete
      url={`${base}/docs/plan.md`}
      impactBase={base}
      doc={doc}
      onDeleted={onDeleted}
      onReload={() => {}}
      onCancel={() => {}}
    />,
  )
  return onDeleted
}

const deleteButton = () => screen.getByRole('button', { name: 'Delete' }) as HTMLButtonElement

function deferred<T>() {
  let resolve!: (value: T) => void
  const promise = new Promise<T>((r) => {
    resolve = r
  })
  return { promise, resolve }
}

test('the publisher sees their link and a visible pin before deleting', async () => {
  beginSession(7)
  fakeFetch({
    [`GET ${base}/publications`]: { body: { publications: [publication] } },
    [`GET ${base}/document-pins`]: { body: { docs: [{ path: 'plan.md' }] } },
  })
  renderDelete()
  expect(await screen.findByText(/Customer plan.*stop working permanently/)).toBeTruthy()
  expect(await screen.findByText(/withdraw this link and publish it again/)).toBeTruthy()
  expect(await screen.findByText(/pin for “plan.md” will be removed/)).toBeTruthy()
  expect(screen.getByText(/Links and cards pointing/)).toBeTruthy()
  expect(deleteButton().disabled).toBe(false)
})

test('delete cannot be confirmed until the impact checks have answered', async () => {
  beginSession(7)
  const slow = deferred<{ body: unknown }>()
  const calls = fakeFetch({
    [`GET ${base}/publications`]: () => slow.promise,
    [`GET ${base}/document-pins`]: { body: { docs: [] } },
    [`DELETE ${base}/docs/plan.md`]: { body: { commit: 'c' } },
  })
  const onDeleted = renderDelete()
  expect(screen.getByText('Checking what this affects…')).toBeTruthy()
  expect(deleteButton().disabled).toBe(true)
  fireEvent.click(deleteButton())
  expect(calls.some((c) => c.method === 'DELETE')).toBe(false)
  slow.resolve({ body: { publications: [publication] } })
  expect(await screen.findByText(/Customer plan.*stop working permanently/)).toBeTruthy()
  expect(screen.queryByText('Checking what this affects…')).toBeNull()
  expect(deleteButton().disabled).toBe(false)
  fireEvent.click(deleteButton())
  await waitFor(() => expect(onDeleted).toHaveBeenCalledOnce())
})

test('a failed impact check says so and still lets the person delete', async () => {
  beginSession(7)
  fakeFetch({
    [`GET ${base}/publications`]: { status: 500, body: { error: 'broken' } },
    [`GET ${base}/document-pins`]: { body: { docs: [] } },
    [`DELETE ${base}/docs/plan.md`]: { body: { commit: 'c' } },
  })
  const onDeleted = renderDelete()
  expect(await screen.findByText(/Could not check what this affects/)).toBeTruthy()
  expect(deleteButton().disabled).toBe(false)
  fireEvent.click(deleteButton())
  await waitFor(() => expect(onDeleted).toHaveBeenCalledOnce())
})

test('a link that is already broken is not named', async () => {
  beginSession(7)
  const calls = fakeFetch({
    [`GET ${base}/publications`]: { body: { publications: [{ ...publication, ended: true }] } },
    [`GET ${base}/document-pins`]: { body: { docs: [] } },
  })
  renderDelete()
  await Promise.all(calls.map((c) => c.read))
  await screen.findByText(/Links and cards pointing/)
  await waitFor(() => expect(screen.queryByText('Checking what this affects…')).toBeNull())
  expect(screen.queryByText(/Customer plan/)).toBeNull()
})

test('another writer sees only general guidance when no pin is visible', async () => {
  beginSession(8)
  const calls = fakeFetch({
    [`GET ${base}/publications`]: { body: { publications: [publication] } },
    [`GET ${base}/document-pins`]: { body: { docs: [] } },
  })
  renderDelete()
  expect(await screen.findByText(/Links and cards pointing/)).toBeTruthy()
  await Promise.all(calls.map((c) => c.read))
  await waitFor(() => expect(screen.queryByText('Checking what this affects…')).toBeNull())
  expect(screen.queryByText(/Customer plan/)).toBeNull()
  expect(screen.queryByText(/pin for/)).toBeNull()
})

test('move cannot be submitted until the impact checks have answered', async () => {
  beginSession(7)
  const slow = deferred<{ body: unknown }>()
  const calls = fakeFetch({
    [`GET ${base}/publications`]: () => slow.promise,
    [`GET ${base}/document-pins`]: { body: { docs: [{ path: 'plan.md' }] } },
    [`PATCH ${base}/docs/plan.md`]: { body: { commit: 'c' } },
  })
  const onMoved = vi.fn()
  render(<Move documentImpact base={base} doc={doc} onMoved={onMoved} onReload={() => {}} onCancel={() => {}} />)
  fireEvent.change(screen.getByRole('textbox'), { target: { value: 'archive/plan.md' } })
  const submit = () => screen.getByRole('button', { name: 'Move' }) as HTMLButtonElement
  expect(screen.getByText('Checking what this affects…')).toBeTruthy()
  expect(submit().disabled).toBe(true)
  fireEvent.submit(screen.getByRole('textbox').closest('form') as HTMLFormElement)
  expect(calls.some((c) => c.method === 'PATCH')).toBe(false)
  slow.resolve({ body: { publications: [publication] } })
  expect(await screen.findByText(/Customer plan.*stop working permanently/)).toBeTruthy()
  expect(submit().disabled).toBe(false)
  fireEvent.click(submit())
  await waitFor(() => expect(onMoved).toHaveBeenCalledWith('archive/plan.md'))
})
