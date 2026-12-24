// @vitest-environment jsdom

import { cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { afterEach, expect, test, vi } from 'vitest'
import { chooseAdd } from '../test/addMenu'
import { fakeFetch } from '../test/fakes'
import { KnowledgePage } from './KnowledgePage'

afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
  window.history.replaceState(null, '', '/')
})

const TEAM = '/api/workspaces/1/spaces/3'
const OTHER = '/api/workspaces/1/spaces/4'
const NO_MATCH = 'No file or folder has that name. Press Enter to search inside files.'
const version = 'a'.repeat(40)
const entry = (path: string) => ({ path, version, size: 7, versioned: true })
const shared = (id: number, name: string) => ({
  id,
  workspace_id: 1,
  kind: 'shared',
  name,
  archived_at: null,
  role: 'editor',
  access: 'write',
})
const hit = (space: number, path: string, title: string) => ({
  space_id: space,
  space_name: 'Any',
  path,
  title,
  snippet: [{ text: 'launch', match: true }],
  score: 1,
  match: 'text',
  version,
  commit: 'c1',
})
const none = { body: { results: [] } }
const found = { body: { results: [hit(3, 'ideas.md', 'Ideas'), hit(4, 'budget.md', 'Budget')], mode: 'fulltext' } }
const teamDocs = [
  'notes/plan.md',
  'notes/2026/q1.md',
  'ideas.md',
  'Café/Launch planning.whiteboard.json',
  'Sketch.whiteboard.json',
].map(entry)

function library(extra: Parameters<typeof fakeFetch>[0] = {}) {
  const content = (path: string) => ({ body: { ...entry(path), content: '# Text\n' } })
  return fakeFetch({
    'GET /api/workspaces/1/spaces': { body: { spaces: [shared(3, 'Team'), shared(4, 'Other')] } },
    ...Object.fromEntries(
      [TEAM, OTHER].flatMap((base) => [
        [`GET ${base}/recent-documents`, { body: { docs: [] } }],
        [`GET ${base}/document-pins`, { body: { docs: [] } }],
        [`GET ${base}/agent-private`, { body: { paths: [] } }],
        [`POST ${base}/search`, found],
        [`GET ${base}/search/cards`, none],
        [`GET ${base}/search/records`, none],
      ]),
    ),
    [`GET ${TEAM}/docs`]: { body: { docs: teamDocs } },
    [`GET ${OTHER}/docs`]: { body: { docs: [entry('budget.md'), entry('rota.md')] } },
    [`GET ${TEAM}/docs/ideas.md`]: content('ideas.md'),
    [`GET ${TEAM}/docs/fresh.md`]: content('fresh.md'),
    [`PUT ${TEAM}/docs/fresh.md`]: { status: 201, body: { commit: 'c2', doc: entry('fresh.md') } },
    [`GET ${OTHER}/docs/budget.md`]: content('budget.md'),
    ...extra,
  })
}

const box = () =>
  screen.getByRole('searchbox', { name: 'Find files and folders, or search inside them' }) as HTMLInputElement
const type = (value: string) => fireEvent.change(box(), { target: { value } })
const pressEnter = () => fireEvent.submit(box())
const row = (name: RegExp) => screen.queryByRole('button', { name })
const boards = () => screen.queryByRole('region', { name: 'Whiteboards' })
const results = () => screen.findByRole('region', { name: 'Search results' })

async function openLibrary(extra?: Parameters<typeof fakeFetch>[0]) {
  const calls = library(extra)
  render(<KnowledgePage workspace={1} />)
  await screen.findByRole('list', { name: 'Documents' })
  return calls
}

test('the sidebar has one search box', async () => {
  await openLibrary()
  expect(screen.getAllByRole('searchbox')).toEqual([box()])
})

test('typing finds a whiteboard by folder and name, not by its suffix, and hides the group when none match', async () => {
  await openLibrary()
  type('planning cafe')
  expect(within(boards() as HTMLElement).getByText('Launch planning')).toBeTruthy()
  expect(screen.queryByText('Sketch')).toBeNull()
  expect(screen.queryByRole('list', { name: 'Documents' })).toBeNull()
  expect(screen.queryByText(NO_MATCH)).toBeNull()
  type('plan.md')
  expect(boards()).toBeNull()
  expect(row(/^plan\.md/)).toBeTruthy()
  type('whiteboard.json')
  expect(boards()).toBeNull()
  expect(screen.getByText(NO_MATCH)).toBeTruthy()
})

test('a match opens the collapsed whiteboards, and clearing the box collapses them again', async () => {
  await openLibrary()
  const header = () => within(boards() as HTMLElement).getByRole('button', { name: /^Whiteboards/ })
  fireEvent.click(header())
  expect(header().getAttribute('aria-expanded')).toBe('false')
  type('sketch')
  expect(header().getAttribute('aria-expanded')).toBe('true')
  fireEvent.click(header())
  expect(header().getAttribute('aria-expanded')).toBe('false')
  type('sketc')
  type('sketch')
  expect(header().getAttribute('aria-expanded')).toBe('true')
  type('')
  expect(header().getAttribute('aria-expanded')).toBe('false')
})

test('a folder closed while filtering opens again with the next text, and clearing restores the folders', async () => {
  await openLibrary()
  type('plan')
  fireEvent.click(row(/^notes/) as HTMLElement)
  expect(row(/^plan\.md/)).toBeNull()
  type('pla')
  type('plan')
  expect(row(/^plan\.md/)).toBeTruthy()
  type('')
  expect(row(/^notes/)?.getAttribute('aria-expanded')).toBe('false')
  expect(row(/^plan\.md/)).toBeNull()
})

test.each([
  ['Enter', pressEnter],
  ['the row under the box', () => fireEvent.click(row(/^Search inside files for “sketch”/) as HTMLElement)],
])('typing asks the server nothing; %s searches once and brings the full list back', async (_, submit) => {
  const calls = await openLibrary()
  const searches = () => calls.filter((c) => c.path.endsWith('/search'))
  type('sket')
  type('sketch')
  expect(screen.queryByRole('list', { name: 'Documents' })).toBeNull()
  expect(calls.filter((c) => c.path.includes('/search'))).toEqual([])
  submit()
  await results()
  expect(searches().map((c) => c.body)).toEqual([{ q: 'sketch' }])
  expect(box().value).toBe('sketch')
  expect(row(/^notes/)).toBeTruthy()
  expect(row(/^ideas\.md/)).toBeTruthy()
})

test('closing the results empties the box and keeps the choice of where to search', async () => {
  await openLibrary({
    'POST /api/workspaces/1/search': found,
    'GET /api/workspaces/1/search/cards': none,
    'GET /api/workspaces/1/search/records': none,
    'GET /api/workspaces/1/search/conversations': none,
  })
  type('launch')
  fireEvent.click(screen.getByRole('checkbox', { name: 'Search all spaces' }))
  pressEnter()
  fireEvent.click(within(await results()).getByRole('button', { name: 'Close' }))
  expect(box().value).toBe('')
  expect((screen.getByRole('checkbox', { name: 'Search all spaces' }) as HTMLInputElement).checked).toBe(true)
})

test('closing the results keeps a name typed since, and the list it narrows', async () => {
  await openLibrary()
  type('launch')
  pressEnter()
  const pane = await results()
  type('ideas')
  fireEvent.click(within(pane).getByRole('button', { name: 'Close' }))
  expect(box().value).toBe('ideas')
  expect(row(/^ideas\.md/)).toBeTruthy()
  expect(row(/^notes/)).toBeNull()
})

test('opening a row of the list while results are shown empties the box', async () => {
  await openLibrary()
  type('launch')
  pressEnter()
  await results()
  fireEvent.click(row(/^ideas\.md/) as HTMLElement)
  await screen.findByRole('article', { name: 'ideas.md' })
  expect(box().value).toBe('')
})

test('opening a row of the narrowed list keeps the text and the list', async () => {
  await openLibrary()
  type('ideas')
  fireEvent.click(row(/^ideas\.md/) as HTMLElement)
  await screen.findByRole('article', { name: 'ideas.md' })
  expect(box().value).toBe('ideas')
  expect(row(/^notes/)).toBeNull()
})

test('opening a result ends a name typed since the search', async () => {
  await openLibrary()
  type('launch')
  pressEnter()
  const pane = await results()
  type('sketch')
  expect(row(/^ideas\.md/)).toBeNull()
  fireEvent.click(await within(pane).findByRole('button', { name: 'Ideas' }))
  await screen.findByRole('article', { name: 'ideas.md' })
  expect(box().value).toBe('')
  expect(row(/^ideas\.md/)).toBeTruthy()
  expect(row(/^notes/)).toBeTruthy()
})

test('opening a result of another space leaves its whole list', async () => {
  await openLibrary()
  type('launch')
  pressEnter()
  const pane = await results()
  type('sketch')
  fireEvent.click(await within(pane).findByRole('button', { name: 'Budget' }))
  await screen.findByRole('article', { name: 'budget.md' })
  expect(box().value).toBe('')
  await waitFor(() => expect(row(/^rota\.md/)).toBeTruthy())
})

test('changing space empties the box and lists the whole of the new space', async () => {
  await openLibrary()
  type('sketch')
  fireEvent.change(screen.getByLabelText('Space'), { target: { value: '4' } })
  await waitFor(() => expect(row(/^rota\.md/)).toBeTruthy())
  expect(box().value).toBe('')
  expect(screen.queryByText(NO_MATCH)).toBeNull()
  fireEvent.change(screen.getByLabelText('Space'), { target: { value: '3' } })
  await waitFor(() => expect(row(/^ideas\.md/)).toBeTruthy())
  expect(boards()).toBeTruthy()
})

test('a new document is shown in the whole list', async () => {
  await openLibrary()
  type('sketch')
  await chooseAdd('New document')
  fireEvent.change(screen.getByLabelText('Name'), { target: { value: 'fresh' } })
  const create = screen.getByRole('button', { name: 'Create' }) as HTMLButtonElement
  await waitFor(() => expect(create.disabled).toBe(false))
  fireEvent.click(create)
  await screen.findByRole('article', { name: 'fresh.md' })
  expect(box().value).toBe('')
  expect(row(/^ideas\.md/)).toBeTruthy()
})

test('a link to a folder shows it in the whole list', async () => {
  library()
  const { rerender } = render(<KnowledgePage workspace={1} open="3" />)
  await screen.findByRole('list', { name: 'Documents' })
  type('sketch')
  rerender(<KnowledgePage workspace={1} open="folder:3:notes" />)
  await waitFor(() => expect(row(/^plan\.md/)).toBeTruthy())
  expect(box().value).toBe('')
})

test('the box keeps the keyboard while the list narrows, empties and comes back', async () => {
  await openLibrary()
  const field = box()
  field.focus()
  for (const text of ['s', 'sketch', 'nothing like it', '']) {
    type(text)
    expect(document.activeElement).toBe(field)
  }
  type('sketch')
  pressEnter()
  await results()
  expect(box()).toBe(field)
  expect(document.activeElement).toBe(field)
})

test('no match is said once, only when neither a whiteboard nor a file matches', async () => {
  await openLibrary()
  type('sketch')
  expect(screen.queryByText(NO_MATCH)).toBeNull()
  type('ideas')
  expect(screen.queryByText(NO_MATCH)).toBeNull()
  type('nothing like it')
  expect(screen.getAllByText(NO_MATCH)).toHaveLength(1)
  expect(screen.getAllByRole('status').filter((el) => el.textContent)).toEqual([screen.getByText(NO_MATCH)])
  type('   ')
  expect(screen.queryByText(NO_MATCH)).toBeNull()
})

test('an empty space says it is empty, not that nothing matches', async () => {
  library({ [`GET ${TEAM}/docs`]: { body: { docs: [] } } })
  render(<KnowledgePage workspace={1} />)
  await screen.findByText(/^Nothing in Team yet/)
  type('sketch')
  expect(screen.queryByText(NO_MATCH)).toBeNull()
})
