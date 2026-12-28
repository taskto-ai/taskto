// @vitest-environment jsdom

import { readFileSync } from 'node:fs'
import { join } from 'node:path'
import { cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { afterEach, expect, test, vi } from 'vitest'
import { Composer } from '../conversations/Composer'
import { type Place, PlaceContext } from '../router'
import { beginSession, endSession } from '../session'
import { chooseAdd } from '../test/addMenu'
import { clickWhenEnabled } from '../test/enabled'
import { fakeFetch } from '../test/fakes'
import { fileInput } from '../test/ui'
import { claimDrafts, draftKey, forgetDrafts, readDraft } from '../uiState'
import { buildTree, type Folder } from './DocList'
import { KnowledgePage } from './KnowledgePage'

afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
  window.history.replaceState(null, '', '/')
})

const S = '/api/workspaces/1/spaces/3'
const V1 = 'a'.repeat(40)
const V2 = 'b'.repeat(40)
const space = (access: 'write' | 'read') => ({
  id: 3,
  workspace_id: 1,
  kind: 'shared',
  name: 'Team',
  archived_at: null,
  role: access === 'write' ? 'editor' : 'viewer',
  access,
})
const doc = (path: string, size = 7) => ({ path, version: V1, size, versioned: true })
const docs = [doc('notes/plan.md'), doc('notes/2026/q1.md'), doc('ideas.md'), doc('archive/old.md')]

function kb(access: 'write' | 'read', extra: Parameters<typeof fakeFetch>[0] = {}) {
  return fakeFetch({
    [`GET ${S}/recent-documents`]: { body: { docs: [] } },
    [`GET ${S}/document-pins`]: { body: { docs: [] } },
    'GET /api/workspaces/1/spaces': { body: { spaces: [space(access)] } },
    [`GET ${S}/docs`]: { body: { docs } },
    [`GET ${S}/docs/notes/plan.md`]: { body: { ...doc('notes/plan.md'), content: '# Plan\n\nThe draft.\n' } },
    [`GET ${S}/docs/ideas.md`]: { body: { ...doc('ideas.md'), content: '# Ideas\n' } },
    ...extra,
  })
}

const folder = (path: string) => {
  const name = [...document.querySelectorAll<HTMLElement>('[data-name-of]')].find(
    (el) => el.dataset.nameOf === `folder:${path}`,
  )
  const button = name?.closest('button')
  if (!button) throw new Error(`no folder ${path} in the tree`)
  return button
}
const heading = (article: HTMLElement) => within(article).getByRole('heading', { level: 1 })

test('the tree: folders from the paths, first and in order; a closed one says how many it holds', async () => {
  const tree = buildTree(docs)
  expect(tree.folders.map((f) => f.name)).toEqual(['archive', 'notes'])
  expect(tree.files.map((f) => f.path)).toEqual(['ideas.md'])
  expect(tree.folders[1].folders[0].path).toBe('notes/2026')
  expect(tree.folders[1].count).toBe(2)

  kb('read')
  render(<KnowledgePage workspace={1} />)
  const list = await screen.findByRole('list', { name: 'Documents' })
  const notes = within(list).getByRole('button', { name: /^notes/ })
  expect(notes.getAttribute('aria-expanded')).toBe('false')
  expect(notes.textContent).toContain('2 documents')
  expect(within(list).queryByRole('button', { name: /^plan\.md/ })).toBeNull()

  fireEvent.click(notes)
  expect(notes.getAttribute('aria-expanded')).toBe('true')
  expect(notes.textContent).not.toContain('2 documents')
  const inside = [...(notes.closest('li')?.querySelectorAll(':scope > ul > li') ?? [])].map(
    (li) => li.querySelector('button')?.textContent,
  )
  expect(inside[0]).toMatch(/^2026/)
  expect(inside[1]).toMatch(/^plan\.md/)

  fireEvent.click(within(list).getByRole('button', { name: /^plan\.md/ }))
  await screen.findByRole('article', { name: 'notes/plan.md' })
  expect(
    within(list)
      .getByRole('button', { name: /^plan\.md/ })
      .getAttribute('aria-current'),
  ).toBe('true')
  fireEvent.click(notes)
  expect(within(list).queryByRole('button', { name: /^plan\.md/ })).toBeNull()
})

test('the nested folder menu offers rename, move and delete together', async () => {
  kb('write')
  render(<KnowledgePage workspace={1} />)
  await screen.findByRole('list', { name: 'Documents' })
  fireEvent.click(folder('notes'))
  fireEvent.click(screen.getByRole('button', { name: 'Actions for 2026' }))
  const menu = within(screen.getByRole('menu'))
  expect(menu.getByRole('menuitem', { name: 'Rename folder' })).toBeTruthy()
  expect(menu.getByRole('menuitem', { name: 'Move folder' })).toBeTruthy()
  expect(menu.getByRole('menuitem', { name: 'Delete folder…' })).toBeTruthy()
})

test('a document opened by a link shows where it is in the tree', async () => {
  kb('read')
  render(<KnowledgePage workspace={1} open="3:notes/plan.md" />)
  const article = await screen.findByRole('article', { name: 'notes/plan.md' })
  await screen.findByRole('list', { name: 'Documents' })
  expect(folder('notes').getAttribute('aria-expanded')).toBe('true')
  expect(screen.getByRole('button', { name: /^plan\.md/ }).getAttribute('aria-current')).toBe('true')
  expect(heading(article).textContent).toBe('plan.md')
  const path = within(article).getByText('notes', { selector: '.kb-doc-crumb' })
  expect(path.closest('.ui-page-header-path')?.textContent).toContain('Team/notes')
  expect(within(article).getByText('7 B')).toBeTruthy()
  await within(article).findByRole('heading', { name: 'Plan' })
  expect(document.activeElement).toBe(document.body)
})

test('readers see the document outline and comments are only available in the current version', async () => {
  kb('read', {
    [`GET ${S}/docs/notes/plan.md`]: { body: { ...doc('notes/plan.md'), content: '# Plan\n\n## Steps' } },
  })
  render(<KnowledgePage workspace={1} open="3:notes/plan.md" />)
  const article = within(await screen.findByRole('article', { name: 'notes/plan.md' }))
  await article.findByRole('heading', { name: 'Plan', level: 2 })
  expect(article.getByRole('heading', { name: 'Steps', level: 3 })).toBeTruthy()
  expect(article.getByRole('button', { name: 'More actions' })).toBeTruthy()
  fireEvent.click(article.getByRole('button', { name: 'History' }))
  fireEvent.click(article.getByRole('button', { name: 'More actions' }))
  expect(article.queryByRole('menuitem', { name: 'Comments' })).toBeNull()
})

test('following a document link asks before discarding an unsent comment', async () => {
  kb('read', {
    [`GET ${S}/docs/notes/plan.md`]: { body: { ...doc('notes/plan.md'), content: '[Other document](../ideas.md)' } },
    [`GET ${S}/document-comments?path=notes%2Fplan.md`]: { body: { threads: [] } },
    [`GET ${S}/members`]: { body: { members: [] } },
  })
  render(<KnowledgePage workspace={1} open="3:notes/plan.md" />)
  fireEvent.click(await screen.findByRole('button', { name: 'More actions' }))
  fireEvent.click(screen.getByRole('menuitem', { name: 'Comments' }))
  fireEvent.change(await screen.findByRole('textbox', { name: 'New comment' }), { target: { value: 'My draft' } })
  fireEvent.click(screen.getByRole('link', { name: 'Other document' }))
  const confirm = await screen.findByRole('alertdialog', { name: 'Discard comment drafts?' })
  fireEvent.click(within(confirm).getByRole('button', { name: 'Keep writing' }))
  expect((screen.getByRole('textbox', { name: 'New comment' }) as HTMLTextAreaElement).value).toBe('My draft')
})

test('back from a document gives the keyboard to it in the tree', async () => {
  kb('read')
  render(<KnowledgePage workspace={1} />)
  fireEvent.click(await screen.findByRole('button', { name: /^ideas\.md/ }))
  const article = await screen.findByRole('article', { name: 'ideas.md' })
  const back = within(article).getByRole('button', { name: 'Back to the documents' })
  back.focus()
  fireEvent.click(back)
  expect(screen.queryByRole('article')).toBeNull()
  expect(document.activeElement).toBe(screen.getByRole('button', { name: /^ideas\.md/ }))
})

test('saving or cancelling an edit gives the keyboard back to Edit', async () => {
  kb('write', { [`PUT ${S}/docs/ideas.md`]: { body: { commit: 'c2', doc: { ...doc('ideas.md'), version: V2 } } } })
  render(<KnowledgePage workspace={1} />)
  fireEvent.click(await screen.findByRole('button', { name: /^ideas\.md/ }))
  const article = await screen.findByRole('article', { name: 'ideas.md' })
  for (const leave of ['Cancel', 'Save']) {
    fireEvent.click(await within(article).findByRole('button', { name: 'Edit' }))
    const text = within(article).getByLabelText('Text')
    expect(document.activeElement).toBe(text)
    fireEvent.click(within(article).getByRole('button', { name: leave }))
    await waitFor(() => expect(within(article).queryByLabelText('Text')).toBeNull())
    await waitFor(() => expect(document.activeElement).toBe(within(article).getByRole('button', { name: 'Edit' })))
  }
})

test('the pane header is the title, one New menu and the More menu, on one row', async () => {
  kb('write')
  render(<KnowledgePage workspace={1} />)
  await screen.findByRole('list', { name: 'Documents' })
  const head = document.querySelector('.kb-side-head') as HTMLElement
  expect(within(head).getAllByRole('button').length).toBe(2)
  expect(within(head).getByRole('heading', { level: 2 })).toBeTruthy()
  expect(within(head).queryByRole('button', { name: 'Upload' })).toBeNull()
  expect(within(head).queryByRole('button', { name: 'New whiteboard' })).toBeNull()
  const css = readFileSync(join(import.meta.dirname, 'knowledge.css'), 'utf8')
  const rule = css.slice(css.indexOf('.kb-side-head {'), css.indexOf('}', css.indexOf('.kb-side-head {')))
  expect(rule).toContain('flex-wrap: nowrap')
})

test('the New menu holds a document, a whiteboard and an upload, each starting its own form, by keyboard too', async () => {
  kb('write')
  render(<KnowledgePage workspace={1} />)
  await screen.findByRole('list', { name: 'Documents' })
  const open = () => screen.getByRole('button', { name: /^Create or upload in Team/ })
  fireEvent.click(open())
  expect(screen.getAllByRole('menuitem').map((m) => m.textContent)).toEqual([
    'New document',
    'New folder',
    'New whiteboard',
    'Upload',
  ])
  fireEvent.keyDown(screen.getByRole('menu', { name: /^Create or upload/ }), { key: 'Escape' })
  expect(document.activeElement).toBe(open())

  fireEvent.keyDown(open(), { key: 'ArrowDown' })
  await waitFor(() => expect(document.activeElement).toBe(screen.getByRole('menuitem', { name: 'New document' })))
  const list = screen.getByRole('menu', { name: /^Create or upload/ })
  fireEvent.keyDown(list, { key: 'ArrowDown' })
  expect(document.activeElement).toBe(screen.getByRole('menuitem', { name: 'New folder' }))
  fireEvent.keyDown(list, { key: 'ArrowDown' })
  expect(document.activeElement).toBe(screen.getByRole('menuitem', { name: 'New whiteboard' }))
  fireEvent.keyDown(list, { key: 'ArrowDown' })
  expect(document.activeElement).toBe(screen.getByRole('menuitem', { name: 'Upload' }))
  fireEvent.keyDown(list, { key: 'Home' })
  expect(document.activeElement).toBe(screen.getByRole('menuitem', { name: 'New document' }))
  fireEvent.click(document.activeElement as HTMLElement)
  expect(screen.getByRole('dialog', { name: 'New document' })).toBeTruthy()
  fireEvent.click(screen.getByRole('button', { name: 'Cancel' }))

  await chooseAdd('New whiteboard')
  expect(screen.getByRole('dialog', { name: 'New whiteboard' })).toBeTruthy()
  fireEvent.click(screen.getByRole('button', { name: 'Cancel' }))

  await chooseAdd('Upload')
  expect(screen.getByRole('dialog', { name: 'Upload a file' })).toBeTruthy()
})

test('a reader has no New menu, and the More menu still lists the deleted documents', async () => {
  kb('read')
  render(<KnowledgePage workspace={1} />)
  await screen.findByRole('list', { name: 'Documents' })
  expect(screen.queryByRole('button', { name: /^Create or upload/ })).toBeNull()
  fireEvent.click(screen.getByRole('button', { name: 'More actions for Team' }))
  expect(screen.getAllByRole('menuitem').map((m) => m.textContent)).toEqual(['Published', 'Deleted documents'])
})

test('the document title stands apart from navigation and Edit gives way to Save', async () => {
  kb('write')
  render(<KnowledgePage workspace={1} />)
  const primary = () => [...document.querySelectorAll('.ui-button-primary')].map((b) => b.textContent)
  await screen.findByRole('list', { name: 'Documents' })
  expect(primary()).toEqual(['Create or upload in Team:New'])

  fireEvent.click(screen.getByRole('button', { name: /^ideas\.md/ }))
  const article = await screen.findByRole('article', { name: 'ideas.md' })
  await within(article).findByRole('button', { name: 'Edit' })
  expect(primary()).toEqual(['Edit'])
  expect(heading(article).textContent).toBe('ideas.md')
  expect(screen.getByRole('heading', { name: 'Team', level: 2 }).dataset.size).toBe('title')
  const bar = heading(article).closest('header') as HTMLElement
  expect(
    within(bar)
      .getAllByRole('button')
      .map((b) => b.getAttribute('aria-label') ?? b.textContent),
  ).toEqual(['Back to the documents', 'Share', 'Markdown source', 'Edit', 'History', 'More actions'])
  fireEvent.click(within(bar).getByRole('button', { name: 'More actions' }))
  expect(
    within(bar)
      .getAllByRole('menuitem')
      .map((m) => m.textContent),
  ).toEqual(['Reload file', 'Open in a new browser tab', 'Download', 'Comments', 'Move', 'Pin to space', 'Delete'])
  fireEvent.keyDown(within(bar).getByRole('menu'), { key: 'Escape' })

  fireEvent.click(within(article).getByRole('button', { name: 'Edit' }))
  await waitFor(() => expect(primary()).toEqual(['Save']))
})

test('the list loads as the shape of a list, and the document as the shape of a document', async () => {
  let release: () => void = () => {}
  const held = new Promise<void>((resolve) => {
    release = resolve
  })
  kb('read', {
    [`GET ${S}/docs`]: async () => {
      await held
      return { body: { docs } }
    },
  })
  render(<KnowledgePage workspace={1} open="3:ideas.md" />)
  const status = () => screen.getAllByRole('status').find((el) => el.textContent === 'Loading…')
  await waitFor(() => expect(status()).toBeTruthy())
  expect(screen.getAllByText('Loading…')).toHaveLength(1)
  release()
  await screen.findByRole('list', { name: 'Documents' })
  await screen.findByRole('heading', { name: 'Ideas' })
  await waitFor(() => expect(screen.queryByText('Loading…')).toBeNull())
})

test('a list that fails says what failed, apart from the spaces, and tries again', async () => {
  let fail = true
  const calls = kb('read', {
    [`GET ${S}/docs`]: () => (fail ? { status: 500, body: { error: 'disk on fire' } } : { body: { docs } }),
  })
  render(<KnowledgePage workspace={1} />)
  const alert = await screen.findByRole('alert')
  expect(alert.textContent).toContain('The documents couldn’t be loaded.')
  expect(alert.textContent).toContain('Something unexpected happened (error 500)')
  expect(screen.queryByText('The spaces couldn’t be loaded.')).toBeNull()
  fail = false
  fireEvent.click(within(alert).getByRole('button', { name: 'Try again' }))
  await screen.findByRole('list', { name: 'Documents' })
  expect(calls.filter((c) => c.path.startsWith(`${S}/docs?`))).toHaveLength(2)
})

test('an empty space offers one direct creation action and keeps upload in the New menu', async () => {
  kb('write', { [`GET ${S}/docs`]: { body: { docs: [] } } })
  render(<KnowledgePage workspace={1} />)
  await screen.findByText('Nothing in Team yet.')
  expect(screen.getByRole('button', { name: /^New document$/ })).toBeTruthy()
  expect(screen.getByRole('button', { name: /^Create or upload in Team/ })).toBeTruthy()
  expect(screen.getByText('Nothing in Team yet.').closest('.ui-empty')?.querySelectorAll('button')).toHaveLength(1)
  await chooseAdd('Upload')
  expect(screen.getByRole('dialog', { name: 'Upload a file' })).toBeTruthy()
  fireEvent.click(screen.getByRole('button', { name: 'Cancel' }))
  expect(screen.queryByRole('dialog')).toBeNull()
})

test('a search result opens beside nothing: the document takes the keyboard, and back returns to the results', async () => {
  kb('read', {
    [`POST ${S}/search`]: {
      body: {
        results: [
          {
            space_id: 3,
            space_name: 'Team',
            path: 'ideas.md',
            title: 'Ideas',
            snippet: [{ text: 'some ' }, { text: 'ideas', match: true }],
            score: 1,
            match: 'text',
            version: V1,
            commit: 'c1',
          },
        ],
        mode: 'fulltext',
      },
    },
    [`GET ${S}/search/cards`]: { body: { results: [] } },
  })
  render(<KnowledgePage workspace={1} />)
  await screen.findByRole('list', { name: 'Documents' })
  fireEvent.change(screen.getByLabelText('Find files and folders, or search inside them'), {
    target: { value: 'ideas' },
  })
  fireEvent.click(screen.getByRole('button', { name: /^Search inside files for/ }))
  const results = await screen.findByRole('region', { name: 'Search results' })
  fireEvent.click(await within(results).findByRole('button', { name: 'Ideas' }))
  const article = await screen.findByRole('article', { name: 'ideas.md' })
  await waitFor(() => expect(document.activeElement).toBe(heading(article)))

  fireEvent.click(within(article).getByRole('button', { name: 'Back to the results' }))
  const again = await screen.findByRole('region', { name: 'Search results' })
  expect(document.activeElement).toBe(within(again).getByRole('heading', { level: 2 }))
})

test('a document is read in its own look, a column of numbers set to the end', async () => {
  kb('read', {
    [`GET ${S}/docs/ideas.md`]: {
      body: {
        ...doc('ideas.md'),
        content: '# Ideas\n\n| Plan | Seats |\n|---|---|\n| Solo | 1 |\n| Team | 1,000 |\n\n- [x] Done\n\n<b>raw</b>\n',
      },
    },
  })
  render(<KnowledgePage workspace={1} open="3:ideas.md" />)
  const article = await screen.findByRole('article', { name: 'ideas.md' })
  const title = await within(article).findByRole('heading', { name: 'Ideas' })
  expect(title.className).toBe('ui-prose-heading')
  const [plan, seats] = within(article).getAllByRole('columnheader')
  expect(plan.dataset.numeric).toBeUndefined()
  expect(seats.dataset.numeric).toBe('true')
  expect(within(article).getByRole('cell', { name: '1,000' }).dataset.numeric).toBe('true')
  expect((within(article).getByRole('checkbox', { name: 'Done' }) as HTMLInputElement).disabled).toBe(true)
  expect(within(article).getByText('<b>raw</b>')).toBeTruthy()
  expect(article.querySelector('b')).toBeNull()
})

function paths(folder: Folder): string[] {
  return [
    ...folder.files.map((d) => d.path),
    ...folder.folders.flatMap((f) => {
      const inside = paths(f)
      expect(inside.every((p) => p.startsWith(`${f.path}/`))).toBe(true)
      return inside
    }),
  ]
}

test('the tree holds every document once, under the folders its path names', () => {
  const deep = Array.from({ length: 16 }, (_, i) => `d${i}`).join('/')
  const all = [
    'a',
    'a/b.md',
    'a/b/c.md',
    'x/y/z/w.md',
    `${deep}/bottom.md`,
    'with space/a name.md',
    'dots/v1.2.3.tar.gz',
    '日本語/メモ.md',
    'العربية/ملاحظة.md',
    'top.md',
  ].map((p) => doc(p))
  const tree = buildTree(all)
  expect(paths(tree).sort()).toEqual(all.map((d) => d.path).sort())
  expect(tree.count).toBe(all.length)
  expect(tree.files.map((d) => d.path)).toContain('a')
  const a = tree.folders.find((f) => f.name === 'a') as Folder
  expect(a.files.map((d) => d.path)).toEqual(['a/b.md'])
  expect(a.folders.map((f) => f.path)).toEqual(['a/b'])
  expect(a.count).toBe(2)
  let at = tree
  for (let i = 0; i < 16; i++) at = at.folders.find((f) => f.name === `d${i}`) as Folder
  expect(at.files.map((d) => d.path)).toEqual([`${deep}/bottom.md`])
  expect(tree.folders.find((f) => f.name === 'x')?.count).toBe(1)
  expect(tree.folders.find((f) => f.name === 'd0')?.count).toBe(1)
})

test('numbers sort as numbers', () => {
  const tree = buildTree(['q10.md', 'q2.md', 'q1.md'].map((p) => doc(p)))
  expect(tree.files.map((d) => d.path)).toEqual(['q1.md', 'q2.md', 'q10.md'])
})

test('a name the column cuts shows in full in a tooltip, and only then', async () => {
  const long = 'a-folder-name-that-is-much-too-long-for-the-column-of-the-tree'
  kb('read', { [`GET ${S}/docs`]: { body: { docs: [doc(`${long}/plan.md`), doc('ideas.md')] } } })
  const sw = Object.getOwnPropertyDescriptor(HTMLElement.prototype, 'scrollWidth')
  const cw = Object.getOwnPropertyDescriptor(HTMLElement.prototype, 'clientWidth')
  Object.defineProperty(HTMLElement.prototype, 'scrollWidth', {
    configurable: true,
    get(this: HTMLElement) {
      return this.textContent?.length ?? 0
    },
  })
  Object.defineProperty(HTMLElement.prototype, 'clientWidth', {
    configurable: true,
    get() {
      return 30
    },
  })
  try {
    render(<KnowledgePage workspace={1} />)
    const list = await screen.findByRole('list', { name: 'Documents' })
    const tip = (name: RegExp) =>
      within(list).getByRole('button', { name }).closest('li')?.querySelector('[role="tooltip"]')?.textContent
    await waitFor(() => expect(tip(/^a-folder-name/)).toBe(long))
    expect(tip(/^ideas\.md/)).toBe('')
  } finally {
    if (sw) Object.defineProperty(HTMLElement.prototype, 'scrollWidth', sw)
    else Reflect.deleteProperty(HTMLElement.prototype, 'scrollWidth')
    if (cw) Object.defineProperty(HTMLElement.prototype, 'clientWidth', cw)
    else Reflect.deleteProperty(HTMLElement.prototype, 'clientWidth')
  }
})

test('a folder opened in one space is not open in the next', async () => {
  fakeFetch({
    'GET /api/workspaces/1/spaces': { body: { spaces: [space('read'), { ...space('read'), id: 4, name: 'Other' }] } },
    [`GET ${S}/docs`]: { body: { docs } },
    'GET /api/workspaces/1/spaces/4/docs': { body: { docs } },
  })
  render(<KnowledgePage workspace={1} />)
  await screen.findByRole('list', { name: 'Documents' })
  fireEvent.click(folder('notes'))
  expect(folder('notes').getAttribute('aria-expanded')).toBe('true')
  fireEvent.change(screen.getByLabelText('Space'), { target: { value: '4' } })
  await waitFor(() => expect(folder('notes').getAttribute('aria-expanded')).toBe('false'))
})

const ideasResult = {
  space_id: 3,
  space_name: 'Team',
  path: 'ideas.md',
  title: 'Ideas',
  snippet: [{ text: 'some ' }, { text: 'ideas', match: true }],
  score: 1,
  match: 'text',
  version: V1,
  commit: 'c1',
}
const searchRoutes = {
  [`POST ${S}/search`]: { body: { results: [ideasResult], mode: 'fulltext' } },
  [`GET ${S}/search/cards`]: { body: { results: [] } },
  [`GET ${S}/search/records`]: { body: { results: [] } },
}
function searchFor(q: string) {
  fireEvent.change(screen.getByLabelText('Find files and folders, or search inside them'), {
    target: { value: q },
  })
  fireEvent.click(screen.getByRole('button', { name: /^Search inside files for/ }))
}

test('a search made while a document is open shows its results, and the document comes back', async () => {
  kb('read', searchRoutes)
  render(<KnowledgePage workspace={1} />)
  fireEvent.click(await screen.findByRole('button', { name: /^ideas\.md/ }))
  const article = await screen.findByRole('article', { name: 'ideas.md' })
  searchFor('ideas')
  const results = await screen.findByRole('region', { name: 'Search results' })
  await within(results).findByRole('button', { name: 'Ideas' })
  expect(screen.queryByRole('article')).toBeNull()
  expect(article.closest('[hidden]')).not.toBeNull()
  fireEvent.click(within(results).getByRole('button', { name: 'Close' }))
  expect(screen.getByRole('article', { name: 'ideas.md' })).toBe(article)
})

test('a search made while editing keeps the unsaved text, and Back to the results keeps it too', async () => {
  const calls = kb('write', searchRoutes)
  render(<KnowledgePage workspace={1} />)
  fireEvent.click(await screen.findByRole('button', { name: /^ideas\.md/ }))
  const article = await screen.findByRole('article', { name: 'ideas.md' })
  fireEvent.click(await within(article).findByRole('button', { name: 'Edit' }))
  fireEvent.change(within(article).getByLabelText('Text'), { target: { value: 'Unsaved words.' } })

  searchFor('ideas')
  const results = await screen.findByRole('region', { name: 'Search results' })
  await within(results).findByRole('button', { name: 'Ideas' })
  expect(screen.queryByRole('article')).toBeNull()
  fireEvent.click(within(results).getByRole('button', { name: 'Close' }))
  expect((within(article).getByLabelText('Text') as HTMLTextAreaElement).value).toBe('Unsaved words.')

  searchFor('ideas')
  const again = await screen.findByRole('region', { name: 'Search results' })
  fireEvent.click(await within(again).findByRole('button', { name: 'Ideas' }))
  expect(screen.getByRole('article', { name: 'ideas.md' })).toBe(article)
  expect((within(article).getByLabelText('Text') as HTMLTextAreaElement).value).toBe('Unsaved words.')
  fireEvent.click(within(article).getByRole('button', { name: 'Back to the results' }))
  expect(screen.queryByRole('article')).toBeNull()
  const third = await screen.findByRole('region', { name: 'Search results' })
  fireEvent.click(within(third).getByRole('button', { name: 'Close' }))
  expect((within(article).getByLabelText('Text') as HTMLTextAreaElement).value).toBe('Unsaved words.')
  expect(calls.filter((c) => c.method === 'PUT')).toHaveLength(0)
})

test('a delete from a search result is said beside the results, with the keyboard on its Restore', async () => {
  kb('write', { ...searchRoutes, [`DELETE ${S}/docs/ideas.md`]: { body: { commit: 'c3' } } })
  render(<KnowledgePage workspace={1} />)
  await screen.findByRole('list', { name: 'Documents' })
  searchFor('ideas')
  const results = await screen.findByRole('region', { name: 'Search results' })
  fireEvent.click(await within(results).findByRole('button', { name: 'Ideas' }))
  const article = await screen.findByRole('article', { name: 'ideas.md' })
  await within(article).findByRole('button', { name: 'Edit' })
  fireEvent.click(within(article).getByRole('button', { name: 'More actions' }))
  fireEvent.click(within(article).getByRole('menuitem', { name: 'Delete' }))
  await clickWhenEnabled(within(screen.getByRole('alertdialog')).getByRole('button', { name: 'Delete' }))
  const said = await screen.findByText(/Deleted ideas\.md/)
  expect(window.location.pathname).toBe('/w/1/knowledge/3')
  const pane = await screen.findByRole('region', { name: 'Search results' })
  expect(pane.closest('[hidden]')).toBeNull()
  expect(said.closest('.kb-side')).toBeNull()
  expect(said.closest('[hidden]')).toBeNull()
  expect(document.activeElement).toBe(screen.getByRole('button', { name: 'Restore' }))
})

test('cancelling the delete question deletes nothing', async () => {
  const calls = kb('write', { [`DELETE ${S}/docs/ideas.md`]: { body: { commit: 'c3' } } })
  render(<KnowledgePage workspace={1} />)
  fireEvent.click(await screen.findByRole('button', { name: /^ideas\.md/ }))
  const article = await screen.findByRole('article', { name: 'ideas.md' })
  await within(article).findByRole('button', { name: 'Edit' })
  fireEvent.click(within(article).getByRole('button', { name: 'More actions' }))
  fireEvent.click(within(article).getByRole('menuitem', { name: 'Delete' }))
  fireEvent.click(within(screen.getByRole('alertdialog')).getByRole('button', { name: 'Cancel' }))
  expect(screen.queryByRole('alertdialog')).toBeNull()
  expect(screen.getByRole('article', { name: 'ideas.md' })).toBe(article)
  expect(calls.filter((c) => c.method === 'DELETE')).toHaveLength(0)
})

const asked = () => screen.queryByRole('alertdialog', { name: 'Discard your changes' })

test('a search, its Close and Back to the results ask nothing while editing: the draft waits behind them', async () => {
  kb('write', searchRoutes)
  render(<KnowledgePage workspace={1} />)
  fireEvent.click(await screen.findByRole('button', { name: /^ideas\.md/ }))
  const article = await screen.findByRole('article', { name: 'ideas.md' })
  fireEvent.click(await within(article).findByRole('button', { name: 'Edit' }))
  fireEvent.change(within(article).getByLabelText('Text'), { target: { value: 'Unsaved words.' } })
  searchFor('ideas')
  const results = await screen.findByRole('region', { name: 'Search results' })
  expect(asked()).toBeNull()
  fireEvent.click(within(results).getByRole('button', { name: 'Close' }))
  expect(asked()).toBeNull()
  searchFor('ideas')
  fireEvent.click(
    await within(await screen.findByRole('region', { name: 'Search results' })).findByRole('button', { name: 'Ideas' }),
  )
  fireEvent.click(within(article).getByRole('button', { name: 'Back to the results' }))
  expect(asked()).toBeNull()
  expect((within(article).getByLabelText('Text') as HTMLTextAreaElement).value).toBe('Unsaved words.')
})

test('another result, opened while a draft waits behind the results, asks with the draft in front', async () => {
  kb('write', {
    ...searchRoutes,
    [`POST ${S}/search`]: {
      body: {
        results: [ideasResult, { ...ideasResult, path: 'notes/plan.md', title: 'Plan' }],
        mode: 'fulltext',
      },
    },
  })
  render(<KnowledgePage workspace={1} />)
  fireEvent.click(await screen.findByRole('button', { name: /^ideas\.md/ }))
  const article = await screen.findByRole('article', { name: 'ideas.md' })
  fireEvent.click(await within(article).findByRole('button', { name: 'Edit' }))
  const text = within(article).getByLabelText('Text') as HTMLTextAreaElement
  fireEvent.change(text, { target: { value: 'Unsaved words.' } })
  text.setSelectionRange(3, 7)
  searchFor('plan')
  const results = await screen.findByRole('region', { name: 'Search results' })
  fireEvent.click(await within(results).findByRole('button', { name: 'Plan' }))

  const question = asked() as HTMLElement
  expect(question).not.toBeNull()
  expect(article.closest('[hidden]')).toBeNull()
  expect(results.closest('[hidden]')).not.toBeNull()
  expect(document.activeElement).toBe(within(question).getByRole('button', { name: 'Keep editing' }))

  fireEvent.click(within(question).getByRole('button', { name: 'Keep editing' }))
  expect(asked()).toBeNull()
  expect(article.closest('[hidden]')).toBeNull()
  expect(document.activeElement).toBe(text)
  expect([text.selectionStart, text.selectionEnd]).toEqual([3, 7])

  searchFor('plan')
  fireEvent.click(
    await within(await screen.findByRole('region', { name: 'Search results' })).findByRole('button', { name: 'Plan' }),
  )
  fireEvent.click(within(asked() as HTMLElement).getByRole('button', { name: 'Discard my changes' }))
  await screen.findByRole('article', { name: 'notes/plan.md' })
})

test('closing the upload dialog leaves the upload going; only its Cancel stops it', async () => {
  let release: (v: unknown) => void = () => {}
  const held = new Promise((resolve) => {
    release = resolve
  })
  const calls = kb('write', {
    [`PUT ${S}/docs/logo.png`]: () =>
      held.then(() => ({ status: 201, body: { commit: 'c1', doc: { path: 'logo.png', version: V2, size: 3 } } })),
  })
  render(<KnowledgePage workspace={1} />)
  await chooseAdd('Upload')
  const dialog = screen.getByRole('dialog', { name: 'Upload a file' })
  fireEvent.change(fileInput(within(dialog).getByLabelText('File')), {
    target: { files: [new File([new Uint8Array([1, 2, 3])], 'logo.png')] },
  })
  await waitFor(() =>
    expect((within(dialog).getByRole('button', { name: 'Upload' }) as HTMLButtonElement).disabled).toBe(false),
  )
  fireEvent.click(within(dialog).getByRole('button', { name: 'Upload' }))
  await waitFor(() => expect(calls.some((c) => c.method === 'PUT')).toBe(true))
  fireEvent.click(within(dialog).getByRole('button', { name: 'Close' }))
  expect(screen.queryByRole('dialog')).toBeNull()
  expect(calls.find((c) => c.method === 'PUT')?.signal?.aborted).toBe(false)
  release(undefined)
  await waitFor(() => expect(calls.filter((c) => c.path === `${S}/docs?limit=1000`)).toHaveLength(3))
  expect(screen.queryByRole('article')).toBeNull()
})

test('Back to the results finds every page of them that was loaded, without asking again', async () => {
  const calls = kb('read', {
    ...searchRoutes,
    [`POST ${S}/search`]: (call) =>
      (call.body as { offset?: number }).offset === 1
        ? { body: { results: [{ ...ideasResult, path: 'notes/plan.md', title: 'Plan' }], mode: 'fulltext' } }
        : { body: { results: [ideasResult], mode: 'fulltext', next_offset: 1 } },
  })
  render(<KnowledgePage workspace={1} />)
  await screen.findByRole('list', { name: 'Documents' })
  searchFor('ideas')
  const results = await screen.findByRole('region', { name: 'Search results' })
  fireEvent.click(await within(results).findByRole('button', { name: 'More results' }))
  await within(results).findByRole('button', { name: 'Plan' })
  fireEvent.click(within(results).getByRole('button', { name: 'Ideas' }))
  const article = await screen.findByRole('article', { name: 'ideas.md' })
  fireEvent.click(within(article).getByRole('button', { name: 'Back to the results' }))
  const again = await screen.findByRole('region', { name: 'Search results' })
  expect(within(again).getByRole('button', { name: 'Plan' })).toBeTruthy()
  expect(calls.filter((c) => c.method === 'POST' && c.path === `${S}/search`)).toHaveLength(2)
})

test('a restore from the notice is the same one whichever pane comes in front while it runs', async () => {
  let release: (v: unknown) => void = () => {}
  const held = new Promise((resolve) => {
    release = resolve
  })
  kb('write', {
    ...searchRoutes,
    [`DELETE ${S}/docs/ideas.md`]: { body: { commit: 'c3' } },
    [`GET ${S}/history/ideas.md`]: {
      body: {
        commits: [
          { commit: 'c3', change: 'delete' },
          { commit: 'c2', change: 'update', version: V1 },
        ],
      },
    },
    [`POST ${S}/restore/ideas.md`]: () => held.then(() => ({ body: { commit: 'c4', doc: doc('ideas.md') } })),
  })
  render(<KnowledgePage workspace={1} />)
  fireEvent.click(await screen.findByRole('button', { name: /^ideas\.md/ }))
  const article = await screen.findByRole('article', { name: 'ideas.md' })
  await within(article).findByRole('button', { name: 'More actions' })
  fireEvent.click(within(article).getByRole('button', { name: 'More actions' }))
  fireEvent.click(within(article).getByRole('menuitem', { name: 'Delete' }))
  await clickWhenEnabled(within(screen.getByRole('alertdialog')).getByRole('button', { name: 'Delete' }))
  const restore = await screen.findByRole('button', { name: /Restore/ })
  fireEvent.click(restore)
  await waitFor(() => expect(restore.getAttribute('aria-busy')).toBe('true'))
  searchFor('ideas')
  await screen.findByRole('region', { name: 'Search results' })
  expect(screen.getByRole('button', { name: /Restore/ })).toBe(restore)
  expect(restore.getAttribute('aria-busy')).toBe('true')
  release(undefined)
})

test('a document opened from a result is shown in the tree, even in a folder that was closed', async () => {
  kb('read', {
    ...searchRoutes,
    [`POST ${S}/search`]: {
      body: { results: [{ ...ideasResult, path: 'notes/plan.md', title: 'Plan' }], mode: 'fulltext' },
    },
  })
  render(<KnowledgePage workspace={1} open="3:notes/plan.md" />)
  await screen.findByRole('article', { name: 'notes/plan.md' })
  await screen.findByRole('list', { name: 'Documents' })
  fireEvent.click(folder('notes'))
  expect(folder('notes').getAttribute('aria-expanded')).toBe('false')
  searchFor('plan')
  const results = await screen.findByRole('region', { name: 'Search results' })
  fireEvent.click(await within(results).findByRole('button', { name: 'Plan' }))
  await waitFor(() => expect(folder('notes').getAttribute('aria-expanded')).toBe('true'))
})

test('Back to the results gives the keyboard to the result that opened the document', async () => {
  kb('read', {
    ...searchRoutes,
    [`POST ${S}/search`]: {
      body: { results: [{ ...ideasResult, path: 'notes/plan.md', title: 'Plan' }, ideasResult], mode: 'fulltext' },
    },
  })
  render(<KnowledgePage workspace={1} />)
  await screen.findByRole('list', { name: 'Documents' })
  searchFor('ideas')
  const results = await screen.findByRole('region', { name: 'Search results' })
  const second = await within(results).findByRole('button', { name: 'Ideas' })
  second.focus()
  fireEvent.click(second)
  const article = await screen.findByRole('article', { name: 'ideas.md' })
  fireEvent.click(within(article).getByRole('button', { name: 'Back to the results' }))
  await screen.findByRole('region', { name: 'Search results' })
  expect(document.activeElement).toBe(second)
})

test('Try again on a document that failed keeps the keyboard in the document', async () => {
  let fail = true
  kb('read', {
    [`GET ${S}/docs/ideas.md`]: () =>
      fail ? { status: 500, body: { error: 'disk on fire' } } : { body: { ...doc('ideas.md'), content: '# Ideas\n' } },
  })
  render(<KnowledgePage workspace={1} />)
  fireEvent.click(await screen.findByRole('button', { name: /^ideas\.md/ }))
  const article = await screen.findByRole('article', { name: 'ideas.md' })
  const again = await within(article).findByRole('button', { name: 'Try again' })
  again.focus()
  fail = false
  fireEvent.click(again)
  expect(document.activeElement).toBe(heading(article))
  await within(article).findByRole('heading', { name: 'Ideas' })
  expect(document.activeElement).toBe(heading(article))
})

test('Try again on a history that failed keeps the keyboard in the history', async () => {
  let fail = true
  kb('read', {
    [`GET ${S}/history/ideas.md`]: () =>
      fail ? { status: 500, body: { error: 'disk on fire' } } : { body: { commits: [] } },
  })
  render(<KnowledgePage workspace={1} />)
  fireEvent.click(await screen.findByRole('button', { name: /^ideas\.md/ }))
  const article = await screen.findByRole('article', { name: 'ideas.md' })
  fireEvent.click(await within(article).findByRole('button', { name: 'History' }))
  const history = within(article).getByRole('region', { name: 'History' })
  const again = await within(history).findByRole('button', { name: 'Try again' })
  again.focus()
  fail = false
  fireEvent.click(again)
  expect(document.activeElement).toBe(history)
  await waitFor(() => expect(within(history).queryByRole('button', { name: 'Try again' })).toBeNull())
  expect(document.activeElement).toBe(history)
})

test('opening the open document while a save is in flight drops another opening waiting for the save', async () => {
  let release: (v: unknown) => void = () => {}
  const held = new Promise((resolve) => {
    release = resolve
  })
  kb('write', {
    ...searchRoutes,
    [`POST ${S}/search`]: {
      body: { results: [{ ...ideasResult, path: 'notes/plan.md', title: 'Plan' }], mode: 'fulltext' },
    },
    [`PUT ${S}/docs/ideas.md`]: () =>
      held.then(() => ({ body: { commit: 'c2', doc: { ...doc('ideas.md'), version: V2 } } })),
  })
  render(<KnowledgePage workspace={1} />)
  fireEvent.click(await screen.findByRole('button', { name: /^ideas\.md/ }))
  const article = await screen.findByRole('article', { name: 'ideas.md' })
  fireEvent.click(await within(article).findByRole('button', { name: 'Edit' }))
  fireEvent.change(within(article).getByLabelText('Text'), { target: { value: 'New words.' } })
  fireEvent.click(within(article).getByRole('button', { name: 'Save' }))
  searchFor('plan')
  const results = await screen.findByRole('region', { name: 'Search results' })
  fireEvent.click(await within(results).findByRole('button', { name: 'Plan' }))
  fireEvent.click(screen.getByRole('button', { name: /^ideas\.md/ }))
  release(undefined)
  await waitFor(() => expect(within(article).queryByLabelText('Text')).toBeNull())
  await new Promise((resolve) => setTimeout(resolve, 20))
  expect(screen.getByRole('article', { name: 'ideas.md' })).toBe(article)
  expect(screen.queryByRole('article', { name: 'notes/plan.md' })).toBeNull()
})

test('the knowledge base reports its title to its place, and withdraws it with the page', async () => {
  kb('write')
  const titles: (string | null)[] = []
  const at: Place = { id: 'a', path: '/w/1/knowledge', navigate: vi.fn(), setTitle: (title) => titles.push(title) }
  const view = render(
    <PlaceContext.Provider value={at}>
      <KnowledgePage workspace={1} />
    </PlaceContext.Provider>,
  )
  await screen.findByRole('button', { name: /^ideas\.md/ })
  expect(titles.at(-1)).toBe('Team')
  view.unmount()
  expect(titles.at(-1)).toBeNull()
})

test('a dirty editor in one place intercepts its own links, and leaves another place’s clicks alone', async () => {
  kb('write')
  const place = (id: string): Place => ({ id, path: '/w/1/knowledge', navigate: vi.fn(), setTitle: vi.fn() })
  const a = place('a')
  const b = place('b')
  const seen: boolean[] = []
  render(
    <>
      <PlaceContext.Provider value={a}>
        <div data-place="a">
          <a href="/w/1/apps" onClick={(e) => e.preventDefault()}>
            Apps
          </a>
          <KnowledgePage workspace={1} />
        </div>
      </PlaceContext.Provider>
      <PlaceContext.Provider value={b}>
        <div data-place="b">
          <a
            href="/w/1/boards"
            onClick={(e) => {
              seen.push(e.defaultPrevented)
              e.preventDefault()
            }}
          >
            Boards
          </a>
        </div>
      </PlaceContext.Provider>
    </>,
  )
  fireEvent.click(await screen.findByRole('button', { name: /^ideas\.md/ }))
  const article = await screen.findByRole('article', { name: 'ideas.md' })
  fireEvent.click(await within(article).findByRole('button', { name: 'Edit' }))
  fireEvent.change(within(article).getByLabelText('Text'), { target: { value: 'Unsaved words.' } })

  fireEvent.click(screen.getByRole('link', { name: 'Boards' }))
  expect(seen).toEqual([false])
  expect(asked()).toBeNull()
  expect(a.navigate).toHaveBeenCalledWith('/w/1/knowledge/3%3Aideas.md', { replace: true })

  fireEvent.click(screen.getByRole('link', { name: 'Apps' }))
  expect(asked()).toBeTruthy()
  fireEvent.click(within(article).getByRole('button', { name: 'Discard my changes' }))
  expect(a.navigate).toHaveBeenCalledWith('/w/1/apps')
  expect(b.navigate).not.toHaveBeenCalled()
  expect(window.location.pathname).toBe('/')
})

test('a link to the page of its own place is not intercepted, whatever the browser’s address is', async () => {
  kb('write')
  const at: Place = { id: 'a', path: '/w/1/knowledge', navigate: vi.fn(), setTitle: vi.fn() }
  const seen: boolean[] = []
  render(
    <PlaceContext.Provider value={at}>
      <div data-place="a">
        <a
          href="/w/1/knowledge"
          onClick={(e) => {
            seen.push(e.defaultPrevented)
            e.preventDefault()
          }}
        >
          Knowledge page
        </a>
        <KnowledgePage workspace={1} />
      </div>
    </PlaceContext.Provider>,
  )
  fireEvent.click(await screen.findByRole('button', { name: /^ideas\.md/ }))
  const article = await screen.findByRole('article', { name: 'ideas.md' })
  fireEvent.click(await within(article).findByRole('button', { name: 'Edit' }))
  fireEvent.change(within(article).getByLabelText('Text'), { target: { value: 'Unsaved words.' } })

  fireEvent.click(screen.getByRole('link', { name: 'Knowledge page' }))
  expect(seen).toEqual([false])
  expect(asked()).toBeNull()
  expect(at.navigate).toHaveBeenCalledWith('/w/1/knowledge/3%3Aideas.md', { replace: true })
})

test('an inaccessible addressed space never opens a same-path private document', async () => {
  const calls = fakeFetch({
    'GET /api/workspaces/1/spaces': { body: { spaces: [{ ...space('write'), id: 4, kind: 'private' }] } },
    'POST /api/workspaces/1/space-access-requests': { status: 204 },
    'GET /api/workspaces/1/spaces/4/docs': { body: { docs: [doc('ideas.md')] } },
    'GET /api/workspaces/1/spaces/4/docs/ideas.md': { body: { ...doc('ideas.md'), content: 'Private content' } },
  })
  const at: Place = { id: 'a', path: '/w/1/knowledge/3%3Aideas.md', navigate: vi.fn(), setTitle: vi.fn() }
  render(
    <PlaceContext.Provider value={at}>
      <KnowledgePage workspace={1} open="3:ideas.md" />
    </PlaceContext.Provider>,
  )
  await screen.findByText('This document is unavailable.')
  fireEvent.click(screen.getByRole('button', { name: 'Request access' }))
  await screen.findByText('Request sent. A workspace admin can review it, within the request limit.')
  expect(calls.find((c) => c.path === '/api/workspaces/1/space-access-requests')?.body).toEqual({ space_id: 3 })
  expect(screen.queryByText('Private content')).toBeNull()
  expect(calls.some((c) => c.path.includes('/spaces/4/docs'))).toBe(false)
  fireEvent.click(screen.getByRole('button', { name: 'Go to documents' }))
  expect(at.navigate).toHaveBeenCalledWith('/w/1/knowledge')
})

test('a changed document route replaces the open document and a list route closes it', async () => {
  kb('read')
  const view = render(<KnowledgePage workspace={1} open="3:ideas.md" />)
  await screen.findByRole('article', { name: 'ideas.md' })
  view.rerender(<KnowledgePage workspace={1} open="3:notes/plan.md" />)
  await screen.findByRole('article', { name: 'notes/plan.md' })
  expect(screen.queryByRole('article', { name: 'ideas.md' })).toBeNull()
  view.rerender(<KnowledgePage workspace={1} />)
  await waitFor(() => expect(screen.queryByRole('article')).toBeNull())
})

test('Publish to a link is offered to a writer of a Markdown document, and opens the dialog for that document', async () => {
  kb('write', { [`GET ${S}/publications`]: { body: { enabled: true, publications: [] } } })
  render(<KnowledgePage workspace={1} />)
  fireEvent.click(await screen.findByRole('button', { name: /^ideas\.md/ }))
  const article = await screen.findByRole('article', { name: 'ideas.md' })
  await within(article).findByRole('button', { name: 'Edit' })
  fireEvent.click(within(article).getByRole('button', { name: 'Share' }))
  const share = screen.getByRole('dialog', { name: 'Share' })
  expect(within(share).queryByRole('button', { name: 'Copy to team space' })).toBeNull()
  fireEvent.click(within(share).getByRole('button', { name: 'Publish to a link' }))
  const dialog = await screen.findByRole('dialog', { name: 'Publish to a link' })
  expect(((await within(dialog).findByLabelText('Title of the page')) as HTMLInputElement).value).toBe('ideas')
})

test('sharing a private whiteboard offers the document link without a copy action', async () => {
  const path = 'canvas.whiteboard.json'
  kb('write', {
    'GET /api/workspaces/1/spaces': { body: { spaces: [{ ...space('write'), kind: 'private' }] } },
    [`GET ${S}/docs/${path}`]: { body: { ...doc(path), content: '{"version":1,"shapes":[]}' } },
  })
  render(<KnowledgePage workspace={1} open={`3:${path}`} />)
  const article = await screen.findByRole('article', { name: path })
  fireEvent.click(await within(article).findByRole('button', { name: 'Share' }))
  const share = screen.getByRole('dialog', { name: 'Share' })
  expect(within(share).getByRole('button', { name: 'Copy document link' })).toBeTruthy()
  expect(within(share).queryByRole('button', { name: 'Copy to team space' })).toBeNull()
})

test('a private document opens the copy dialog and the publish dialog from the rows of its Share dialog', async () => {
  kb('write', {
    'GET /api/workspaces/1/spaces': {
      body: {
        spaces: [
          { ...space('write'), kind: 'private' },
          { ...space('write'), id: 9, name: 'Team' },
        ],
      },
    },
    [`GET ${S}/publications`]: { body: { enabled: true, publications: [] } },
  })
  render(<KnowledgePage workspace={1} open="3:ideas.md" />)
  const article = await screen.findByRole('article', { name: 'ideas.md' })
  fireEvent.click(await within(article).findByRole('button', { name: 'Share' }))
  const share = screen.getByRole('dialog', { name: 'Share' })
  fireEvent.click(within(share).getByRole('button', { name: /Copy to team space/ }))
  expect(await screen.findByRole('dialog', { name: 'Copy to team space' })).toBeTruthy()
})

test('a private document opens the publish dialog from its row in the Share dialog', async () => {
  kb('write', {
    'GET /api/workspaces/1/spaces': { body: { spaces: [{ ...space('write'), kind: 'private' }] } },
    [`GET ${S}/publications`]: { body: { enabled: true, publications: [] } },
  })
  render(<KnowledgePage workspace={1} open="3:ideas.md" />)
  const article = await screen.findByRole('article', { name: 'ideas.md' })
  fireEvent.click(await within(article).findByRole('button', { name: 'Share' }))
  fireEvent.click(
    within(screen.getByRole('dialog', { name: 'Share' })).getByRole('button', { name: /Publish to a link/ }),
  )
  expect(await screen.findByRole('dialog', { name: 'Publish to a link' })).toBeTruthy()
})

test('a reader has no Publish, and neither does a file that is not Markdown', async () => {
  kb('read')
  const { unmount } = render(<KnowledgePage workspace={1} />)
  fireEvent.click(await screen.findByRole('button', { name: /^ideas\.md/ }))
  const article = await screen.findByRole('article', { name: 'ideas.md' })
  await within(article).findByRole('button', { name: 'History' })
  fireEvent.click(within(article).getByRole('button', { name: 'More actions' }))
  expect(
    within(article)
      .getAllByRole('menuitem')
      .map((item) => item.textContent),
  ).toEqual(['Reload file', 'Open in a new browser tab', 'Download', 'Comments'])
  unmount()
  kb('write', {
    [`GET ${S}/docs`]: { body: { docs: [doc('todo.txt')] } },
    [`GET ${S}/docs/todo.txt`]: { body: { ...doc('todo.txt'), content: 'plain' } },
  })
  render(<KnowledgePage workspace={1} />)
  fireEvent.click(await screen.findByRole('button', { name: /^todo\.txt/ }))
  const text = await screen.findByRole('article', { name: 'todo.txt' })
  await within(text).findByRole('button', { name: 'History' })
  fireEvent.click(within(text).getByRole('button', { name: 'More actions' }))
  expect(
    within(text)
      .getAllByRole('menuitem')
      .map((m) => m.textContent),
  ).toEqual(['Reload file', 'Open in a new browser tab', 'Download', 'Move', 'Pin to space', 'Delete'])
})

test('the local filter matches all words across folders and names in any order, then restores open folders', async () => {
  const calls = kb('read', {
    [`GET ${S}/docs`]: {
      body: { docs: [...docs, doc('Café/Résumé final.pdf'), doc('Café/early.pdf'), doc('Other/Resume final.pdf')] },
    },
  })
  render(<KnowledgePage workspace={1} />)
  const filter = await screen.findByRole('searchbox', { name: 'Find files and folders, or search inside them' })
  await screen.findByRole('list', { name: 'Documents' })
  fireEvent.click(folder('notes'))
  fireEvent.change(filter, { target: { value: '  FINAL   resume  café ' } })
  expect(screen.getByText('Résumé final.pdf')).toBeTruthy()
  expect(screen.queryByText('early.pdf')).toBeNull()
  expect(screen.queryByText('Other')).toBeNull()
  fireEvent.click(folder('Café'))
  expect(screen.queryByText('Résumé final.pdf')).toBeNull()
  fireEvent.change(filter, { target: { value: 'missing' } })
  expect(screen.getByText('No file or folder has that name. Press Enter to search inside files.')).toBeTruthy()
  fireEvent.change(filter, { target: { value: '' } })
  expect(folder('Café').getAttribute('aria-expanded')).toBe('false')
  expect(folder('notes').getAttribute('aria-expanded')).toBe('true')
  expect(calls.filter((c) => c.path.includes('/search'))).toEqual([])
})

test.each(['New document', 'Upload'])('the folder menu opens %s in the selected nested folder', async (label) => {
  kb('write')
  render(<KnowledgePage workspace={1} />)
  await screen.findByRole('list', { name: 'Documents' })
  fireEvent.click(folder('notes'))
  fireEvent.click(screen.getByRole('button', { name: 'Actions for 2026' }))
  fireEvent.click(screen.getByRole('menuitem', { name: label }))
  const dialog = await screen.findByRole('dialog')
  await waitFor(() => expect((within(dialog).getByLabelText('Folder') as HTMLSelectElement).value).toBe('notes/2026'))
})

test('a file row offers the original path and an internal link to readers without write actions', async () => {
  const calls = kb('read')
  const writeText = vi.fn().mockResolvedValue(undefined)
  Object.defineProperty(navigator, 'clipboard', { configurable: true, value: { writeText } })
  try {
    render(<KnowledgePage workspace={1} />)
    await screen.findByRole('list', { name: 'Documents' })
    fireEvent.click(folder('notes'))
    const actions = screen.getByRole('button', { name: 'Actions for plan.md' })
    fireEvent.contextMenu(screen.getByText('plan.md'))
    expect(screen.queryByRole('menuitem', { name: /Publish|Rename|Delete/ })).toBeNull()
    fireEvent.click(screen.getByRole('menuitem', { name: 'Copy path' }))
    expect(writeText).toHaveBeenCalledWith('notes/plan.md')
    fireEvent.click(actions)
    fireEvent.click(screen.getByRole('menuitem', { name: 'Copy document link' }))
    expect(writeText).toHaveBeenCalledWith(expect.stringContaining('3%3Anotes%2Fplan.md'))
    expect(calls.every((call) => call.method === 'GET')).toBe(true)
  } finally {
    Reflect.deleteProperty(navigator, 'clipboard')
  }
})

test('a reader can toggle Markdown source without editing or fetching the document again', async () => {
  const calls = kb('read')
  render(<KnowledgePage workspace={1} open="3:notes/plan.md" />)
  const article = await screen.findByRole('article', { name: 'notes/plan.md' })
  const toggle = await within(article).findByRole('button', { name: 'Markdown source' })
  fireEvent.click(toggle)
  expect(toggle.getAttribute('aria-pressed')).toBe('true')
  expect(article.querySelector('pre')?.textContent).toBe('# Plan\n\nThe draft.\n')
  fireEvent.click(toggle)
  expect(within(article).getByRole('heading', { name: 'Plan' })).toBeTruthy()
  expect(calls.filter((c) => c.path.endsWith('/docs/notes/plan.md'))).toHaveLength(1)
})

test('citing a file appends to an open owner draft without sending or leaking to another conversation', async () => {
  claimDrafts(1)
  const row = { id: 7, workspace_id: 1, role: 'owner', title: 'Launch' }
  const calls = kb('read', {
    'GET /api/workspaces/1/conversations': {
      body: {
        conversations: [
          row,
          { ...row, id: 8, title: 'Elsewhere', workspace_id: 2 },
          { ...row, id: 9, title: 'Guest', role: 'viewer' },
        ],
      },
    },
    [`GET ${S}/agent-private`]: { body: { paths: [] } },
  })
  render(
    <>
      <KnowledgePage workspace={1} />
      <Composer workspace={1} base="/api/workspaces/1/conversations/7" onSent={() => {}} />
    </>,
  )
  const area = document.querySelector('textarea') as HTMLTextAreaElement
  fireEvent.change(area, { target: { value: 'Existing' } })
  fireEvent.click(await screen.findByRole('button', { name: 'Actions for ideas.md' }))
  fireEvent.click(screen.getByRole('menuitem', { name: 'Cite in a conversation' }))
  const dialog = within(await screen.findByRole('dialog'))
  const launch = await dialog.findByRole('button', { name: 'Launch' })
  expect(dialog.queryByText('Guest')).toBeNull()
  expect(dialog.queryByText('Elsewhere')).toBeNull()
  fireEvent.click(launch)
  await waitFor(() => expect(area.value).toBe('Existing \u2003ideas.md '))
  expect(readDraft(draftKey('message', '/api/workspaces/1/conversations/7'))).toBe(
    'Existing [ideas.md](/w/1/knowledge/3%3Aideas.md) ',
  )
  expect(location.pathname).toBe('/w/1/conversations/7')
  expect(calls.every((c) => c.method === 'GET')).toBe(true)
  forgetDrafts()
})

test('a folder starts an empty conversation with a draft reference, without reading file contents', async () => {
  const calls = kb('write', {
    'POST /api/workspaces/1/conversations': { status: 201, body: { id: 31, workspace_id: 1, role: 'owner' } },
    [`GET ${S}/agent-private`]: { body: { paths: [] } },
  })
  const view = render(<KnowledgePage workspace={1} />)
  fireEvent.click(await screen.findByRole('button', { name: 'Actions for notes' }))
  fireEvent.click(screen.getByRole('menuitem', { name: 'Start a conversation about this folder' }))
  fireEvent.click(screen.getByRole('button', { name: 'New conversation' }))
  await waitFor(() => expect(location.pathname).toBe('/w/1/conversations/31'))
  view.rerender(<Composer workspace={1} base="/api/workspaces/1/conversations/31" onSent={() => {}} />)
  await waitFor(() => expect(document.querySelector('textarea')?.value).toBe('Folder "notes" in space 3 '))
  expect(calls.filter((c) => c.method === 'POST').map((c) => c.body)).toEqual([{ defaults: 'all' }])
  expect(calls.some((c) => c.path.includes('/docs/'))).toBe(false)
})

test('a folder of a private space is referenced by a link the server can recognise as personal', async () => {
  kb('write', {
    'GET /api/workspaces/1/spaces': { body: { spaces: [{ ...space('write'), kind: 'private' }] } },
    'POST /api/workspaces/1/conversations': { status: 201, body: { id: 31, workspace_id: 1, role: 'owner' } },
    [`GET ${S}/agent-private`]: { body: { paths: [] } },
  })
  const view = render(<KnowledgePage workspace={1} />)
  fireEvent.click(await screen.findByRole('button', { name: 'Actions for notes' }))
  fireEvent.click(screen.getByRole('menuitem', { name: 'Start a conversation about this folder' }))
  fireEvent.click(screen.getByRole('button', { name: 'New conversation' }))
  await waitFor(() => expect(location.pathname).toBe('/w/1/conversations/31'))
  view.rerender(<Composer workspace={1} base="/api/workspaces/1/conversations/31" onSent={() => {}} />)
  await waitFor(() =>
    expect(document.querySelector('textarea')?.value).toBe('[Folder "notes" in space 3](/w/1/knowledge/3) '),
  )
})

test('a replacement login cannot receive a pending citation', async () => {
  beginSession(1)
  try {
    const calls = kb('write', {
      'POST /api/workspaces/1/conversations': { status: 201, body: { id: 31, workspace_id: 1, role: 'owner' } },
      [`GET ${S}/agent-private`]: { body: { paths: [] } },
    })
    const view = render(<KnowledgePage workspace={1} />)
    fireEvent.click(await screen.findByRole('button', { name: 'Actions for ideas.md' }))
    fireEvent.click(screen.getByRole('menuitem', { name: 'Start a conversation about this file' }))
    fireEvent.click(screen.getByRole('button', { name: 'New conversation' }))
    await waitFor(() => expect(location.pathname).toBe('/w/1/conversations/31'))
    beginSession(2)
    view.rerender(<Composer workspace={1} base="/api/workspaces/1/conversations/31" onSent={() => {}} />)
    expect(document.querySelector('textarea')?.value).toBe('')
    expect(calls.filter((c) => c.method === 'POST')).toHaveLength(1)
  } finally {
    endSession()
  }
})

test('a new subfolder requires a safe name and creates just the first document without replacing one', async () => {
  const calls = kb('write', { [`PUT ${S}/docs/notes/June/plan.md`]: { status: 409, body: { code: 'doc_exists' } } })
  render(<KnowledgePage workspace={1} />)
  fireEvent.click(await screen.findByRole('button', { name: 'Actions for notes' }))
  fireEvent.click(screen.getByRole('menuitem', { name: 'New folder' }))
  const dialog = within(await screen.findByRole('dialog', { name: 'New folder' }))
  const enter = (name: string, value: string) =>
    fireEvent.change(dialog.getByRole('textbox', { name }), { target: { value } })
  enter('Name', 'plan')
  enter('Folder name', '../June')
  const create = dialog.getByRole('button', { name: 'Create' })
  expect(create.hasAttribute('disabled')).toBe(true)
  enter('Folder name', 'June')
  await clickWhenEnabled(create)
  await dialog.findByText(/already exists/)
  expect(calls.filter((c) => c.method === 'PUT').map((c) => c.body)).toEqual([{ content: '# plan\n' }])
})

test.each(['ctrlKey', 'metaKey'])(
  'the %s save shortcut submits only the focused editor with its base version',
  async (key) => {
    const calls = kb('write', { [`PUT ${S}/docs/ideas.md`]: { body: {} } })
    render(<KnowledgePage workspace={1} open="3:ideas.md" />)
    fireEvent.click(await screen.findByRole('button', { name: 'Edit' }))
    const area = document.querySelector('.kb-editor textarea') as HTMLTextAreaElement
    fireEvent.change(area, { target: { value: 'Revised' } })
    fireEvent.keyDown(area, { key: 's', [key]: true, repeat: true })
    expect(calls.filter((c) => c.method === 'PUT')).toHaveLength(0)
    fireEvent.keyDown(area, { key: 's', [key]: true })
    await waitFor(() =>
      expect(calls.filter((c) => c.method === 'PUT').map((c) => c.body)).toEqual([
        { content: 'Revised', base_version: V1 },
      ]),
    )
  },
)

test('a personal file cannot be cited into a conversation the owner already shared', async () => {
  const calls = kb('write', {
    'GET /api/workspaces/1/spaces': { body: { spaces: [{ ...space('write'), kind: 'private' }] } },
    [`GET ${S}/agent-private`]: { body: { paths: [] } },
    'GET /api/workspaces/1/conversations': {
      body: { conversations: [{ id: 7, workspace_id: 1, role: 'owner', title: 'Launch' }] },
    },
    'GET /api/workspaces/1/conversations/7/members': { body: { members: [{ role: 'viewer' }] } },
  })
  render(<KnowledgePage workspace={1} />)
  fireEvent.click(await screen.findByRole('button', { name: 'Actions for ideas.md' }))
  fireEvent.click(screen.getByRole('menuitem', { name: 'Cite in a conversation' }))
  const dialog = within(await screen.findByRole('dialog'))
  fireEvent.click(await dialog.findByRole('button', { name: 'Launch' }))
  expect(await dialog.findByText(/Choose a private conversation/)).toBeTruthy()
  expect(location.pathname).not.toBe('/w/1/conversations/7')
  expect(calls.every((c) => c.method === 'GET')).toBe(true)
})
