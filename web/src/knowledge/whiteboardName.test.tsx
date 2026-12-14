// @vitest-environment jsdom

import { cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { afterEach, expect, test, vi } from 'vitest'
import { fakeFetch } from '../test/fakes'
import { docIcon, docLabel, docName, documentTitle, encodePath } from './docs'
import { KnowledgePage } from './KnowledgePage'

afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
  window.history.replaceState(null, '', '/')
})

const S = '/api/workspaces/1/spaces/3'
const BOARD = 'planning/Launch planning.whiteboard.json'
const WHITEBOARD_ICON = 'M5 4h14v11h-8l-6 5v-5H5z'
const version = 'a'.repeat(40)
const entry = (path: string) => ({ path, version, size: 673, versioned: true })

function library(extra: Parameters<typeof fakeFetch>[0] = {}) {
  return fakeFetch({
    'GET /api/workspaces/1/spaces': {
      body: {
        spaces: [
          { id: 3, workspace_id: 1, kind: 'shared', name: 'Team', archived_at: null, role: 'editor', access: 'write' },
        ],
      },
    },
    [`GET ${S}/docs`]: { body: { docs: [entry(BOARD), entry('notes.md')] } },
    [`GET ${S}/recent-documents`]: {
      body: { docs: [{ path: BOARD, time: '2026-12-01T10:00:00Z' }] },
    },
    [`GET ${S}/document-pins`]: { body: { docs: [{ path: BOARD }] } },
    [`GET ${S}/docs/${encodePath(BOARD)}`]: {
      body: { ...entry(BOARD), content: '{"version":1,"shapes":[]}' },
    },
    ...extra,
  })
}

test('the helpers: a whiteboard loses its suffix and gets its own icon, a Markdown file keeps both', () => {
  expect(docName(BOARD)).toBe('Launch planning')
  expect(docLabel(BOARD)).toBe('planning/Launch planning')
  expect(docIcon(BOARD)).toBe('sticky')
  expect(docName('notes/plan.md')).toBe('plan.md')
  expect(docLabel('notes/plan.md')).toBe('notes/plan.md')
  expect(docIcon('notes/plan.md')).toBe('file')
  expect(docName('.whiteboard.json')).toBe('.whiteboard.json')
  expect(documentTitle({ path: BOARD, title: 'Launch planning.whiteboard' })).toBe('Launch planning')
  expect(documentTitle({ path: 'a.md', title: 'Plan' })).toBe('Plan')
  expect(documentTitle({ path: 'a.md', title: '' })).toBe('a.md')
})

test('a whiteboard is in the Whiteboards group by its name with its icon, and not in the file tree', async () => {
  library()
  render(<KnowledgePage workspace={1} />)
  const group = await screen.findByRole('list', { name: 'Whiteboards in this space' })
  const row = within(group).getByRole('button', { name: /^Launch planning/ })
  expect(row.querySelector('.kb-tree-name')?.textContent).toBe('Launch planning')
  expect(row.querySelector('.kb-board-folder')?.textContent).toBe('planning')
  expect(row.textContent).not.toContain('.whiteboard')
  expect(row.querySelectorAll('.ui-icon path')[0].getAttribute('d')).toBe(WHITEBOARD_ICON)
  const tree = await screen.findByRole('list', { name: 'Documents' })
  expect(within(tree).queryByRole('button', { name: /Launch planning/ })).toBeNull()
  expect(within(tree).queryByRole('button', { name: /^planning/ })).toBeNull()
  expect(within(tree).getByRole('button', { name: /^notes\.md/ })).toBeTruthy()
})

test('the header names a whiteboard without its suffix while the article keeps the real path, and Move starts from it', async () => {
  library()
  render(<KnowledgePage workspace={1} open={`3:${BOARD}`} />)
  const article = await screen.findByRole('article', { name: BOARD })
  const name = article.querySelector('.kb-doc-name')
  expect(name?.textContent).toBe('Launch planning')
  await within(article).findByRole('button', { name: 'More actions' })
  fireEvent.click(within(article).getByRole('button', { name: 'More actions' }))
  fireEvent.click(await screen.findByRole('menuitem', { name: 'Move' }))
  const dialog = await screen.findByRole('dialog', { name: 'Move the document' })
  expect((within(dialog).getByRole('textbox') as HTMLInputElement).value).toBe(BOARD)
})

test('the space page lists a pinned and a recent whiteboard by name, with the whiteboard icon', async () => {
  library()
  render(<KnowledgePage workspace={1} />)
  await waitFor(() => expect(document.querySelectorAll('.kb-recent-path').length).toBe(2))
  const labels = [...document.querySelectorAll('.kb-recent-path')].map((el) => el.textContent)
  expect(labels).toEqual(['planning/Launch planning', 'planning/Launch planning'])
  const items = [...document.querySelectorAll('.kb-recent-item')]
  for (const item of items) {
    expect(item.querySelector('.ui-icon path')?.getAttribute('d')).toBe(WHITEBOARD_ICON)
  }
})
