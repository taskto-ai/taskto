// @vitest-environment jsdom

import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { afterEach, expect, test, vi } from 'vitest'
import { chooseAdd } from '../test/addMenu'
import { fakeFetch } from '../test/fakes'
import { useDropUpload } from './dropUpload'
import { KnowledgePage } from './KnowledgePage'

afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
  window.history.replaceState(null, '', '/')
})

const S = '/api/workspaces/1/spaces/3'
const V = 'a'.repeat(40)
const space = (access: 'write' | 'read', archived = false) => ({
  id: 3,
  workspace_id: 1,
  kind: 'shared',
  name: 'Team',
  archived_at: archived ? '2026-12-01T00:00:00Z' : null,
  role: access === 'write' ? 'editor' : 'viewer',
  access,
})
const doc = (path: string) => ({ path, version: V, size: 7, versioned: true })

function library(access: 'write' | 'read', extra: Parameters<typeof fakeFetch>[0] = {}, archived = false) {
  return fakeFetch({
    [`GET ${S}/recent-documents`]: { body: { docs: [] } },
    [`GET ${S}/document-pins`]: { body: { docs: [] } },
    'GET /api/workspaces/1/spaces': { body: { spaces: [space(access, archived)] } },
    [`GET ${S}/docs`]: { body: { docs: [doc('ideas.md'), doc('notes/plan.md')] } },
    [`GET ${S}/docs/notes/plan.md`]: { body: { ...doc('notes/plan.md'), content: '# Plan\n' } },
    ...extra,
  })
}

const files = (...names: string[]) => ({
  dataTransfer: { types: ['Files'], files: names.map((name) => new File(['x'], name)) },
})

async function frame() {
  await screen.findByRole('list', { name: 'Documents' })
  const area = document.querySelector<HTMLElement>('.kb')
  if (!area) throw new Error('no library')
  return area
}

test('files dropped on the Library are uploaded to the space, and the list is read again', async () => {
  const calls = library('write', {
    [`PUT ${S}/docs/a.pdf`]: { status: 201, body: {} },
    [`PUT ${S}/docs/b.png`]: { status: 201, body: {} },
  })
  render(<KnowledgePage workspace={1} />)
  const area = await frame()
  fireEvent.dragOver(area, { dataTransfer: { types: ['Files'] } })
  expect(area.hasAttribute('data-dropping')).toBe(true)
  fireEvent.drop(area, files('a.pdf', 'b.png'))
  expect(area.hasAttribute('data-dropping')).toBe(false)
  await waitFor(() =>
    expect(
      calls
        .filter((c) => c.method === 'PUT')
        .map((c) => c.path)
        .sort(),
    ).toEqual([`${S}/docs/a.pdf`, `${S}/docs/b.png`]),
  )
  await waitFor(() => expect(calls.filter((c) => c.method === 'GET' && c.path.startsWith(`${S}/docs?`)).length).toBe(2))
})

test('a drop lands in the folder of the document in view and keeps a taken name by numbering', async () => {
  const calls = library('write', {
    [`PUT ${S}/docs/notes/a.pdf`]: { status: 409, body: { code: 'doc_exists' } },
    [`PUT ${S}/docs/notes/a%20(2).pdf`]: { status: 201, body: {} },
  })
  window.history.replaceState(null, '', '/')
  render(<KnowledgePage workspace={1} open="3:notes/plan.md" />)
  const area = await frame()
  await screen.findByRole('heading', { level: 1, name: 'plan.md' })
  fireEvent.drop(area, files('a.pdf'))
  await waitFor(() =>
    expect(calls.some((c) => c.method === 'PUT' && c.path === `${S}/docs/notes/a%20(2).pdf`)).toBe(true),
  )
})

test('a refused file is named, like in the upload form', async () => {
  library('write', { [`PUT ${S}/docs/big.bin`]: { status: 507, body: { code: 'quota_workspace', error: 'full' } } })
  render(<KnowledgePage workspace={1} />)
  const area = await frame()
  fireEvent.drop(area, files('big.bin'))
  expect(await screen.findByText(/^big\.bin: /)).toBeTruthy()
})

test('a space the person can only read shows no cue and refuses the drop without sending anything', async () => {
  const calls = library('read')
  render(<KnowledgePage workspace={1} />)
  const area = await frame()
  fireEvent.dragOver(area, { dataTransfer: { types: ['Files'] } })
  expect(area.hasAttribute('data-dropping')).toBe(false)
  fireEvent.drop(area, files('a.pdf'))
  expect(await screen.findByText(/only read this space/)).toBeTruthy()
  expect(calls.filter((c) => c.method === 'PUT')).toEqual([])
})

test('an archived space refuses the drop too', async () => {
  const calls = library('write', {}, true)
  render(<KnowledgePage workspace={1} />)
  const area = await frame()
  fireEvent.drop(area, files('a.pdf'))
  expect(await screen.findByText(/only read this space/)).toBeTruthy()
  expect(calls.filter((c) => c.method === 'PUT')).toEqual([])
})

test('something dragged that is not a file is left alone', async () => {
  const calls = library('write')
  render(<KnowledgePage workspace={1} />)
  const area = await frame()
  fireEvent.dragOver(area, { dataTransfer: { types: ['text/plain'] } })
  expect(area.hasAttribute('data-dropping')).toBe(false)
  fireEvent.drop(area, { dataTransfer: { types: ['text/plain'], files: [] } })
  expect(calls.filter((c) => c.method === 'PUT')).toEqual([])
})

test('a file dropped on an open dialog is not uploaded behind it', async () => {
  const calls = library('write')
  render(<KnowledgePage workspace={1} />)
  await frame()
  await chooseAdd('New document')
  const dialog = await screen.findByRole('dialog')
  fireEvent.drop(dialog, files('a.pdf'))
  expect(calls.filter((c) => c.method === 'PUT')).toEqual([])
})

test('the cue goes when the drag leaves the page', async () => {
  library('write')
  render(<KnowledgePage workspace={1} />)
  const area = await frame()
  fireEvent.dragOver(area, { dataTransfer: { types: ['Files'] } })
  expect(area.hasAttribute('data-dropping')).toBe(true)
  fireEvent.dragLeave(area)
  expect(area.hasAttribute('data-dropping')).toBe(false)
})

function Harness({ base }: { base: string }) {
  const drop = useDropUpload({ base, folder: '', mode: 'refuse', onChanged: () => {} })
  return (
    <div {...drop.dropProps} data-testid="area">
      {drop.status}
    </div>
  )
}

test('a refusal belongs to the space it happened in', async () => {
  const view = render(<Harness base={S} />)
  fireEvent.drop(screen.getByTestId('area'), files('a.pdf'))
  expect(await screen.findByText(/only read this space/)).toBeTruthy()
  view.rerender(<Harness base="/api/workspaces/1/spaces/4" />)
  await waitFor(() => expect(screen.queryByText(/only read this space/)).toBeNull())
})
