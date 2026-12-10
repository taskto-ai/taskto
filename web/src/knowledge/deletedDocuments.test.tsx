// @vitest-environment jsdom

import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { afterEach, expect, test, vi } from 'vitest'
import type { KnowledgeDeletedDocument } from '../api.gen'
import { beginSession, endSession } from '../session'
import { clickWhenEnabled } from '../test/enabled'
import { fakeFetch } from '../test/fakes'
import { DeletedDocuments } from './DeletedDocuments'
import { KnowledgePage } from './KnowledgePage'

afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
  window.history.replaceState(null, '', '/')
})

const S = '/api/workspaces/1/spaces/3'
const LIST = `${S}/deleted-documents?limit=50`
const person = { name: 'Bea', email: 'bea@example.test' }
const entry = (path: string, over: Partial<KnowledgeDeletedDocument> = {}): KnowledgeDeletedDocument => ({
  path,
  commit: `c-${path}`,
  deleted_at: '2026-12-01T10:00:00Z',
  author: person,
  restorable: true,
  ...over,
})

function open(props: Partial<Parameters<typeof DeletedDocuments>[0]> = {}) {
  const handlers = { onChanged: vi.fn(), onRestored: vi.fn(), onOpen: vi.fn(), onClose: vi.fn() }
  render(<DeletedDocuments base={S} canWrite {...handlers} {...props} />)
  return handlers
}

test('lists what was deleted, newest first, with who deleted it', async () => {
  fakeFetch({
    [`GET ${LIST}`]: {
      body: { documents: [entry('notes/plan.md'), entry('old.md', { author: { ...person, name: 'Cy' } })] },
    },
  })
  open()
  const list = await screen.findByRole('list', { name: 'Deleted documents' })
  const rows = within(list).getAllByRole('listitem')
  expect(rows.map((row) => row.textContent)).toEqual([
    expect.stringContaining('notes/plan.md'),
    expect.stringContaining('old.md'),
  ])
  expect(rows[0].textContent).toContain('by Bea')
  expect(rows[1].textContent).toContain('by Cy')
})

test('Restore sends the commit from the list and refuses a path taken since, then offers to open it', async () => {
  const calls = fakeFetch({
    [`GET ${LIST}`]: { body: { documents: [entry('notes/plan.md')] } },
    [`POST ${S}/restore/notes/plan.md`]: { body: { commit: 'r1' } },
  })
  const handlers = open()
  const row = (await screen.findByText('notes/plan.md')).closest('li') as HTMLElement
  fireEvent.click(within(row).getByRole('button', { name: 'Restore' }))
  await within(row).findByText('Restored')
  expect(calls.filter((c) => c.method === 'POST').map((c) => c.body)).toEqual([
    { commit: 'c-notes/plan.md', if_absent: true },
  ])
  expect(handlers.onChanged).toHaveBeenCalledOnce()
  expect(handlers.onRestored).toHaveBeenCalledWith('notes/plan.md')
  expect(within(row).queryByRole('button', { name: 'Restore' })).toBeNull()
  fireEvent.click(within(row).getByRole('button', { name: 'Open' }))
  expect(handlers.onOpen).toHaveBeenCalledWith('notes/plan.md')
})

test('a path taken since the list was read says so, keeps the row and offers no second try', async () => {
  fakeFetch({
    [`GET ${LIST}`]: { body: { documents: [entry('a.md'), entry('b.md')] } },
    [`POST ${S}/restore/a.md`]: {
      status: 409,
      body: { code: 'doc_path_taken', error: 'taken', params: { path: 'a.md' } },
    },
  })
  const handlers = open()
  const row = (await screen.findByText('a.md')).closest('li') as HTMLElement
  fireEvent.click(within(row).getByRole('button', { name: 'Restore' }))
  await within(row).findByText(/a\.md is in use now/)
  expect(within(row).queryByRole('button', { name: 'Restore' })).toBeNull()
  expect(within(row).getByText("Can't be restored")).toBeTruthy()
  const other = screen.getByText('b.md').closest('li') as HTMLElement
  expect(within(other).getByRole('button', { name: 'Restore' })).toBeTruthy()
  expect(handlers.onChanged).not.toHaveBeenCalled()
})

test('restoring one deletion of a path marks its older deletions as taken', async () => {
  fakeFetch({
    [`GET ${LIST}`]: {
      body: {
        documents: [entry('a.md', { commit: 'new' }), entry('a.md', { commit: 'old' }), entry('b.md')],
      },
    },
    [`POST ${S}/restore/a.md`]: { body: { commit: 'r1' } },
  })
  open()
  await screen.findByText('b.md')
  const rows = screen.getAllByRole('listitem')
  fireEvent.click(within(rows[0]).getByRole('button', { name: 'Restore' }))
  await within(rows[0]).findByText('Restored')
  expect(within(rows[1]).queryByRole('button', { name: 'Restore' })).toBeNull()
  expect(within(rows[1]).getByText(/is in use now/)).toBeTruthy()
  expect(within(rows[2]).getByRole('button', { name: 'Restore' })).toBeTruthy()
})

test('a failed restore says why and can be tried again without reloading', async () => {
  let attempt = 0
  fakeFetch({
    [`GET ${LIST}`]: { body: { documents: [entry('a.md')] } },
    [`POST ${S}/restore/a.md`]: () =>
      ++attempt === 1 ? { status: 503, body: { error: 'down' } } : { body: { commit: 'r1' } },
  })
  open()
  const row = (await screen.findByText('a.md')).closest('li') as HTMLElement
  fireEvent.click(within(row).getByRole('button', { name: 'Restore' }))
  await within(row).findByRole('alert')
  await clickWhenEnabled(within(row).getByRole('button', { name: 'Restore' }))
  await within(row).findByText('Restored')
  expect(within(row).queryByRole('alert')).toBeNull()
})

test('a document that cannot be restored explains it and has no Restore button', async () => {
  fakeFetch({ [`GET ${LIST}`]: { body: { documents: [entry('gone.md', { restorable: false })] } } })
  open()
  const row = (await screen.findByText('gone.md')).closest('li') as HTMLElement
  expect(within(row).getByText("Can't be restored")).toBeTruthy()
  expect(within(row).getByText(/removed from the history/)).toBeTruthy()
  expect(within(row).queryByRole('button', { name: 'Restore' })).toBeNull()
})

test('someone who cannot write sees the list but no Restore button', async () => {
  fakeFetch({ [`GET ${LIST}`]: { body: { documents: [entry('a.md')] } } })
  open({ canWrite: false })
  await screen.findByText('a.md')
  expect(screen.getByText(/only people who can edit this space can restore/)).toBeTruthy()
  expect(screen.queryByRole('button', { name: 'Restore' })).toBeNull()
})

test('an empty list says what will appear here', async () => {
  fakeFetch({ [`GET ${LIST}`]: { body: { documents: null } } })
  open()
  expect(await screen.findByText('No deleted documents')).toBeTruthy()
  expect(screen.queryByRole('button', { name: 'Look further back' })).toBeNull()
})

test('further back sends the server cursor and adds to the list', async () => {
  const calls = fakeFetch({
    [`GET ${LIST}`]: { body: { documents: [entry('a.md')], next: 'cursor one' } },
    [`GET ${S}/deleted-documents?limit=50&cursor=cursor+one`]: { body: { documents: [entry('b.md')] } },
  })
  open()
  await screen.findByText('a.md')
  fireEvent.click(screen.getByRole('button', { name: 'Look further back' }))
  await screen.findByText('b.md')
  expect(screen.getByText('a.md')).toBeTruthy()
  expect(screen.queryByRole('button', { name: 'Look further back' })).toBeNull()
  expect(calls.map((c) => c.path)).toEqual([
    `${S}/deleted-documents?limit=50`,
    `${S}/deleted-documents?limit=50&cursor=cursor+one`,
  ])
})

test('a page can be empty while the search goes on', async () => {
  fakeFetch({ [`GET ${LIST}`]: { body: { documents: [], next: 'more' } } })
  open()
  await screen.findByRole('button', { name: 'Look further back' })
  expect(screen.queryByText('No deleted documents')).toBeNull()
})

test('a refused cursor starts the list again from the top', async () => {
  let first = 0
  const calls = fakeFetch({
    [`GET ${LIST}`]: () => ({ body: { documents: [entry(++first === 1 ? 'a.md' : 'z.md')], next: 'stale' } }),
    [`GET ${S}/deleted-documents?limit=50&cursor=stale`]: {
      status: 400,
      body: { code: 'invalid_request', error: 'expired cursor' },
    },
  })
  open()
  await screen.findByText('a.md')
  fireEvent.click(screen.getByRole('button', { name: 'Look further back' }))
  const start = await screen.findByRole('button', { name: 'Start again' })
  fireEvent.click(start)
  await screen.findByText('z.md')
  expect(screen.queryByText('a.md')).toBeNull()
  expect(calls.filter((c) => !c.path.includes('cursor'))).toHaveLength(2)
})

test('a failed list can be tried again', async () => {
  let attempt = 0
  fakeFetch({
    [`GET ${LIST}`]: () =>
      ++attempt === 1 ? { status: 503, body: { error: 'down' } } : { body: { documents: [entry('a.md')] } },
  })
  open()
  const retry = await screen.findByRole('button', { name: 'Try again' })
  fireEvent.click(retry)
  await screen.findByText('a.md')
  expect(screen.queryByRole('button', { name: 'Try again' })).toBeNull()
})

test('a list that arrives after the session changed shows nothing of the old one', async () => {
  beginSession(7)
  let release!: () => void
  const held = new Promise<void>((resolve) => {
    release = resolve
  })
  fakeFetch({
    [`GET ${LIST}`]: async () => {
      await held
      return { body: { documents: [entry('private.md')] } }
    },
  })
  open()
  act(() => {
    endSession()
    beginSession(8)
  })
  await act(async () => {
    release()
    await held
  })
  expect(screen.queryByText('private.md')).toBeNull()
})

test('a restore that finishes after the session changed tells nobody', async () => {
  beginSession(7)
  let release!: () => void
  const held = new Promise<void>((resolve) => {
    release = resolve
  })
  fakeFetch({
    [`GET ${LIST}`]: { body: { documents: [entry('a.md')] } },
    [`POST ${S}/restore/a.md`]: async () => {
      await held
      return { body: { commit: 'r1' } }
    },
  })
  const handlers = open()
  const row = (await screen.findByText('a.md')).closest('li') as HTMLElement
  fireEvent.click(within(row).getByRole('button', { name: 'Restore' }))
  act(() => {
    endSession()
    beginSession(8)
  })
  await act(async () => {
    release()
    await held
  })
  expect(handlers.onChanged).not.toHaveBeenCalled()
  expect(handlers.onRestored).not.toHaveBeenCalled()
  expect(within(row).queryByText('Restored')).toBeNull()
})

test('a restore that finishes after the dialog closed tells nobody', async () => {
  let release!: () => void
  const held = new Promise<void>((resolve) => {
    release = resolve
  })
  fakeFetch({
    [`GET ${LIST}`]: { body: { documents: [entry('a.md')] } },
    [`POST ${S}/restore/a.md`]: async () => {
      await held
      return { body: { commit: 'r1' } }
    },
  })
  const handlers = open()
  const row = (await screen.findByText('a.md')).closest('li') as HTMLElement
  fireEvent.click(within(row).getByRole('button', { name: 'Restore' }))
  cleanup()
  await act(async () => {
    release()
    await held
  })
  expect(handlers.onChanged).not.toHaveBeenCalled()
})

const space = {
  id: 3,
  workspace_id: 1,
  kind: 'shared',
  name: 'Team',
  archived_at: null,
  role: 'editor',
  access: 'write',
}
const V1 = 'a'.repeat(40)

function page(extra: Parameters<typeof fakeFetch>[0] = {}) {
  return fakeFetch({
    [`GET ${S}/recent-documents`]: { body: { docs: [] } },
    [`GET ${S}/document-pins`]: { body: { docs: [] } },
    'GET /api/workspaces/1/spaces': { body: { spaces: [space] } },
    [`GET ${S}/docs`]: { body: { docs: [{ path: 'ideas.md', version: V1, size: 7, versioned: true }] } },
    [`GET ${S}/docs/ideas.md`]: {
      body: { path: 'ideas.md', version: V1, size: 7, versioned: true, content: '# Ideas\n' },
    },
    [`GET ${LIST}`]: { body: { documents: [entry('old.md')] } },
    ...extra,
  })
}

test('the space menu opens the list of deleted documents', async () => {
  page()
  render(<KnowledgePage workspace={1} />)
  fireEvent.click(await screen.findByRole('button', { name: 'More actions for Team' }))
  fireEvent.click(screen.getByRole('menuitem', { name: 'Deleted documents' }))
  const dialog = await screen.findByRole('dialog', { name: 'Deleted documents' })
  expect(await within(dialog).findByText('old.md')).toBeTruthy()
  fireEvent.click(within(dialog).getAllByRole('button', { name: 'Close' })[0])
  expect(screen.queryByRole('dialog', { name: 'Deleted documents' })).toBeNull()
})

test('the delete question links to the list, and nothing is deleted by following it', async () => {
  const calls = page({ [`DELETE ${S}/docs/ideas.md`]: { body: { commit: 'c3' } } })
  render(<KnowledgePage workspace={1} />)
  fireEvent.click(await screen.findByRole('button', { name: /^ideas\.md/ }))
  const article = await screen.findByRole('article', { name: 'ideas.md' })
  await within(article).findByRole('button', { name: 'Edit' })
  fireEvent.click(within(article).getByRole('button', { name: 'More actions' }))
  fireEvent.click(within(article).getByRole('menuitem', { name: 'Delete' }))
  fireEvent.click(within(screen.getByRole('alertdialog')).getByRole('button', { name: 'See deleted documents' }))
  expect(screen.queryByRole('alertdialog')).toBeNull()
  await screen.findByRole('dialog', { name: 'Deleted documents' })
  expect(calls.filter((c) => c.method === 'DELETE')).toHaveLength(0)
})

test('after a delete the notice links to the list, and a restore from it clears the notice', async () => {
  page({
    [`DELETE ${S}/docs/ideas.md`]: { body: { commit: 'c3' } },
    [`GET ${LIST}`]: { body: { documents: [entry('ideas.md', { commit: 'c2' })] } },
    [`POST ${S}/restore/ideas.md`]: { body: { commit: 'r1' } },
  })
  render(<KnowledgePage workspace={1} />)
  fireEvent.click(await screen.findByRole('button', { name: /^ideas\.md/ }))
  const article = await screen.findByRole('article', { name: 'ideas.md' })
  await within(article).findByRole('button', { name: 'Edit' })
  fireEvent.click(within(article).getByRole('button', { name: 'More actions' }))
  fireEvent.click(within(article).getByRole('menuitem', { name: 'Delete' }))
  await clickWhenEnabled(within(screen.getByRole('alertdialog')).getByRole('button', { name: 'Delete' }))
  await screen.findByText(/Deleted ideas\.md/)
  fireEvent.click(screen.getByRole('button', { name: 'See deleted documents' }))
  const dialog = await screen.findByRole('dialog', { name: 'Deleted documents' })
  fireEvent.click(await within(dialog).findByRole('button', { name: 'Restore' }))
  await within(dialog).findByText('Restored')
  await waitFor(() => expect(screen.queryByText(/Deleted ideas\.md/)).toBeNull())
})
