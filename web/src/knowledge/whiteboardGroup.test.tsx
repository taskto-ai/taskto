// @vitest-environment jsdom

import { cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { afterEach, expect, test, vi } from 'vitest'
import { fakeFetch } from '../test/fakes'
import { encodePath } from './docs'
import { KnowledgePage } from './KnowledgePage'

afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
  window.history.replaceState(null, '', '/')
})

const S = '/api/workspaces/1/spaces/3'
const PLAN = 'planning/Launch planning.whiteboard.json'
const SKETCH = 'Sketch.whiteboard.json'
const version = 'a'.repeat(40)
const entry = (path: string) => ({ path, version, size: 673, versioned: true })

function library(access: 'write' | 'read', boards: string[], extra: Parameters<typeof fakeFetch>[0] = {}) {
  return fakeFetch({
    'GET /api/workspaces/1/spaces': {
      body: {
        spaces: [
          {
            id: 3,
            workspace_id: 1,
            kind: 'shared',
            name: 'Team',
            archived_at: null,
            role: access === 'write' ? 'editor' : 'viewer',
            access,
          },
        ],
      },
    },
    [`GET ${S}/docs`]: { body: { docs: [...boards.map(entry), entry('notes.md')] } },
    [`GET ${S}/recent-documents`]: { body: { docs: [] } },
    [`GET ${S}/document-pins`]: { body: { docs: [] } },
    [`GET ${S}/agent-private`]: { body: { paths: [] } },
    ...Object.fromEntries(
      boards.map((path) => [
        `GET ${S}/docs/${encodePath(path)}`,
        { body: { ...entry(path), content: '{"version":1,"shapes":[]}' } },
      ]),
    ),
    ...extra,
  })
}

const clickWhenEnabled = async (button: HTMLElement) => {
  await waitFor(() => expect((button as HTMLButtonElement).disabled).toBe(false))
  fireEvent.click(button)
}

const rowMenu = async (name: string, item: string) => {
  fireEvent.click(await screen.findByRole('button', { name: `Actions for ${name}` }))
  fireEvent.click(await screen.findByRole('menuitem', { name: item }))
}

test('every whiteboard of the space is in the group, sorted by name, with its count and folder', async () => {
  library('write', [PLAN, SKETCH])
  render(<KnowledgePage workspace={1} />)
  const group = await screen.findByRole('list', { name: 'Whiteboards in this space' })
  const rows = within(group).getAllByRole('button', { name: /^(Launch planning|Sketch)/ })
  expect(rows.map((r) => r.querySelector('.kb-tree-name')?.textContent)).toEqual(['Launch planning', 'Sketch'])
  const header = screen.getByRole('button', { name: /^Whiteboards/ })
  expect(header.getAttribute('aria-expanded')).toBe('true')
  expect(header.textContent).toContain('2 whiteboards')
  fireEvent.click(header)
  expect(screen.queryByRole('list', { name: 'Whiteboards in this space' })).toBeNull()
  expect(header.getAttribute('aria-expanded')).toBe('false')
})

test('a space with no whiteboard has no group', async () => {
  library('write', [])
  render(<KnowledgePage workspace={1} />)
  await screen.findByRole('list', { name: 'Documents' })
  expect(screen.queryByRole('list', { name: 'Whiteboards in this space' })).toBeNull()
  expect(screen.queryByRole('button', { name: /^Whiteboards/ })).toBeNull()
})

test('a space with only whiteboards lists them in the group and not in the tree', async () => {
  fakeFetch({
    'GET /api/workspaces/1/spaces': {
      body: {
        spaces: [
          { id: 3, workspace_id: 1, kind: 'shared', name: 'Team', archived_at: null, role: 'editor', access: 'write' },
        ],
      },
    },
    [`GET ${S}/docs`]: { body: { docs: [entry(PLAN)] } },
    [`GET ${S}/recent-documents`]: { body: { docs: [] } },
    [`GET ${S}/document-pins`]: { body: { docs: [] } },
  })
  render(<KnowledgePage workspace={1} />)
  await screen.findByRole('list', { name: 'Whiteboards in this space' })
  const tree = screen.getByRole('list', { name: 'Documents' })
  expect(within(tree).queryByRole('button', { name: /Launch planning/ })).toBeNull()
})

test('opening a row shows the whiteboard, and the row is the current one', async () => {
  library('write', [PLAN, SKETCH])
  render(<KnowledgePage workspace={1} />)
  const group = await screen.findByRole('list', { name: 'Whiteboards in this space' })
  fireEvent.click(within(group).getByRole('button', { name: /^Sketch/ }))
  const article = await screen.findByRole('article', { name: SKETCH })
  expect(within(article).getByRole('heading', { level: 1, name: 'Sketch' })).toBeTruthy()
  const row = screen
    .getByRole('list', { name: 'Whiteboards in this space' })
    .querySelector('[data-path="Sketch.whiteboard.json"]')
  await waitFor(() => expect(row?.getAttribute('aria-current')).toBe('true'))
})

test('a writer creates a whiteboard from the group header, in the same form as the New menu', async () => {
  library('write', [PLAN])
  render(<KnowledgePage workspace={1} />)
  await screen.findByRole('list', { name: 'Whiteboards in this space' })
  const section = screen.getByRole('region', { name: 'Whiteboards' })
  fireEvent.click(within(section).getByRole('button', { name: 'New whiteboard' }))
  expect(await screen.findByRole('dialog', { name: 'New whiteboard' })).toBeTruthy()
})

test('a reader sees and opens the whiteboards but cannot create, move or delete one', async () => {
  library('read', [PLAN])
  render(<KnowledgePage workspace={1} />)
  const group = await screen.findByRole('list', { name: 'Whiteboards in this space' })
  const section = screen.getByRole('region', { name: 'Whiteboards' })
  expect(within(section).queryByRole('button', { name: 'New whiteboard' })).toBeNull()
  fireEvent.click(within(section).getByRole('button', { name: 'Actions for Launch planning' }))
  expect(await screen.findByRole('menuitem', { name: 'Hide from agents' })).toBeTruthy()
  expect(screen.queryByRole('menuitem', { name: 'Move' })).toBeNull()
  expect(screen.queryByRole('menuitem', { name: 'Delete' })).toBeNull()
  fireEvent.keyDown(document.activeElement ?? document.body, { key: 'Escape' })
  expect(screen.queryByRole('button', { name: /^New/ })).toBeNull()
  fireEvent.click(within(group).getByRole('button', { name: /^Launch planning/ }))
  expect(await screen.findByRole('article', { name: PLAN })).toBeTruthy()
})

test('a writer moves a whiteboard from its row, starting from the real path, and it opens at the new path', async () => {
  const moved = 'planning/Roadmap.whiteboard.json'
  const calls = library('write', [PLAN], {
    [`PATCH ${S}/docs/${encodePath(PLAN)}`]: { body: { commit: 'c2', doc: entry(moved) } },
    [`GET ${S}/docs/${encodePath(moved)}`]: { body: { ...entry(moved), content: '{"version":1,"shapes":[]}' } },
  })
  render(<KnowledgePage workspace={1} />)
  await screen.findByRole('list', { name: 'Whiteboards in this space' })
  await rowMenu('Launch planning', 'Move')
  const dialog = await screen.findByRole('dialog', { name: 'Move the document' })
  const field = within(dialog).getByLabelText('New name or path') as HTMLInputElement
  expect(field.value).toBe(PLAN)
  fireEvent.change(field, { target: { value: moved } })
  await clickWhenEnabled(within(dialog).getByRole('button', { name: 'Move' }))
  expect(calls.find((c) => c.method === 'PATCH')?.body).toEqual({ to: moved, base_version: version })
  await waitFor(() => expect(screen.queryByRole('dialog', { name: 'Move the document' })).toBeNull())
})

test('a writer deletes a whiteboard from its row and is told it can be restored', async () => {
  const calls = library('write', [PLAN], {
    [`DELETE ${S}/docs/${encodePath(PLAN)}`]: { body: { commit: 'c3' } },
  })
  render(<KnowledgePage workspace={1} />)
  await screen.findByRole('list', { name: 'Whiteboards in this space' })
  await rowMenu('Launch planning', 'Delete')
  const dialog = await screen.findByRole('alertdialog', { name: 'Delete the document' })
  await clickWhenEnabled(within(dialog).getByRole('button', { name: 'Delete' }))
  await screen.findByText(/Deleted planning\/Launch planning\.whiteboard\.json/)
  expect(calls.find((c) => c.method === 'DELETE')?.body).toEqual({ base_version: version })
})

test('a folder that holds only whiteboards stays in the tree with its folder actions', async () => {
  library('write', [PLAN])
  render(<KnowledgePage workspace={1} />)
  const tree = await screen.findByRole('list', { name: 'Documents' })
  const folder = within(tree).getByRole('button', { name: /^planning/ })
  expect(folder.textContent).toContain('0 documents')
  fireEvent.click(await screen.findByRole('button', { name: 'Actions for planning' }))
  expect(await screen.findByRole('menuitem', { name: 'Rename folder' })).toBeTruthy()
})

test('moving the open whiteboard from its row opens it at the new path', async () => {
  const moved = 'planning/Roadmap.whiteboard.json'
  library('write', [PLAN], {
    [`PATCH ${S}/docs/${encodePath(PLAN)}`]: { body: { commit: 'c2', doc: entry(moved) } },
    [`GET ${S}/docs/${encodePath(moved)}`]: { body: { ...entry(moved), content: '{"version":1,"shapes":[]}' } },
  })
  render(<KnowledgePage workspace={1} open={`3:${PLAN}`} />)
  await screen.findByRole('article', { name: PLAN })
  await rowMenu('Launch planning', 'Move')
  const dialog = await screen.findByRole('dialog', { name: 'Move the document' })
  fireEvent.change(within(dialog).getByLabelText('New name or path'), { target: { value: moved } })
  await clickWhenEnabled(within(dialog).getByRole('button', { name: 'Move' }))
  expect(await screen.findByRole('article', { name: moved })).toBeTruthy()
})

test('a whiteboard hidden from agents shows its lock and offers to show it again from its row', async () => {
  const calls = library('write', [PLAN], {
    [`GET ${S}/agent-private`]: {
      body: { paths: [{ path: PLAN, folder: false, created_at: '2026-12-07T10:00:00.000Z' }] },
    },
    [`DELETE ${S}/agent-private/${encodePath(PLAN)}`]: { status: 204 },
  })
  render(<KnowledgePage workspace={1} />)
  const group = await screen.findByRole('list', { name: 'Whiteboards in this space' })
  await waitFor(() => expect(within(group).getByRole('img', { name: 'Hidden from agents' })).toBeTruthy())
  await rowMenu('Launch planning', 'Show to agents again')
  await waitFor(() =>
    expect(calls.some((c) => c.method === 'DELETE' && c.path === `${S}/agent-private/${encodePath(PLAN)}`)).toBe(true),
  )
})
