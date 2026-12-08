// @vitest-environment jsdom
import { cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { afterEach, expect, test, vi } from 'vitest'
import { KnowledgePage } from '../knowledge/KnowledgePage'
import { type Place, PlaceContext } from '../router'
import { fakeFetch } from '../test/fakes'
import { FilesPage } from './FilesPage'

afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
})

const ws = '/api/workspaces/1'
const mine = `${ws}/spaces/4`
const spaces = {
  spaces: [
    { id: 2, kind: 'shared', name: 'Team', access: 'write', archived_at: null },
    { id: 4, kind: 'private', name: 'Ana', access: 'write', archived_at: null },
  ],
}
const doc = (path: string, size = 10) => ({ path, version: `v-${path}`, size, versioned: true })
const listed = [
  doc('notes.md'),
  doc('shot.png', 2048),
  doc('attachments/2026-12-07/report.pdf'),
  doc('attachments/2026-12-07/screen.webp'),
]

function setUp(routes: Parameters<typeof fakeFetch>[0] = {}, docs = listed) {
  const calls = fakeFetch({
    [`GET ${ws}/spaces`]: { body: spaces },
    [`GET ${ws}/spaces/2/integrations`]: { body: { integrations: [] } },
    [`GET ${ws}/spaces/4/integrations`]: { body: { integrations: [] } },
    [`GET ${mine}/docs?limit=1000`]: { body: { docs } },
    ...routes,
  })
  render(<FilesPage workspace={1} />)
  return calls
}

const rows = () =>
  within(screen.getByRole('list', { name: /My files|attachments/ }))
    .getAllByRole('listitem')
    .map((li) => li.querySelector('.ui-row-title')?.textContent)

test('a document returns to the folder it was opened from in its own place', async () => {
  const special = 'a # %/report.pdf'
  fakeFetch({
    [`GET ${ws}/spaces`]: { body: spaces },
    [`GET ${ws}/spaces/2/integrations`]: { body: { integrations: [] } },
    [`GET ${ws}/spaces/4/integrations`]: { body: { integrations: [] } },
    [`GET ${mine}/docs?limit=1000`]: { body: { docs: [doc(special), doc('other.md')] } },
    [`GET ${mine}/docs/a%20%23%20%25/report.pdf`]: { body: { ...doc(special), content: '' } },
    [`GET ${mine}/docs/other.md`]: { body: { ...doc('other.md'), content: '# Other document' } },
  })
  const place: Place = { id: 'files-place', path: '/w/1/files', navigate: vi.fn(), setTitle: vi.fn() }
  const view = render(
    <PlaceContext.Provider value={place}>
      <FilesPage workspace={1} />
    </PlaceContext.Provider>,
  )
  fireEvent.click(await screen.findByRole('button', { name: 'a # %' }))
  fireEvent.click(await screen.findByRole('link', { name: 'report.pdf' }))
  expect(place.navigate).toHaveBeenCalledWith(`/w/1/knowledge/${encodeURIComponent(`4:${special}`)}`)
  view.rerender(
    <PlaceContext.Provider value={place}>
      <KnowledgePage workspace={1} open={`4:${special}`} />
    </PlaceContext.Provider>,
  )
  const article = await screen.findByRole('article', { name: special })
  fireEvent.click(within(article).getByRole('button', { name: 'Back to files' }))
  expect(place.navigate).toHaveBeenLastCalledWith(`/w/1/files/${encodeURIComponent('folder:a # %')}`)
  view.rerender(
    <PlaceContext.Provider value={place}>
      <FilesPage workspace={1} folder="a # %" />
    </PlaceContext.Provider>,
  )
  fireEvent.click(await screen.findByRole('link', { name: 'report.pdf' }))
  view.rerender(
    <PlaceContext.Provider value={place}>
      <KnowledgePage workspace={1} open={`4:${special}`} />
    </PlaceContext.Provider>,
  )
  await screen.findByRole('article', { name: special })
  view.rerender(
    <PlaceContext.Provider value={place}>
      <KnowledgePage workspace={1} open="4:other.md" />
    </PlaceContext.Provider>,
  )
  const other = await screen.findByRole('article', { name: 'other.md' })
  fireEvent.click(within(other).getByRole('button', { name: 'Back to the documents' }))
  expect(place.navigate).toHaveBeenLastCalledWith('/w/1/knowledge')
})

test("my files are the private space's, in folders, with thumbnails for images, and no other space is listed", async () => {
  const calls = setUp()
  await screen.findByText('notes.md')
  expect(rows()).toEqual(['attachments', 'notes.md', 'shot.png'])
  expect(screen.getByText('2 items')).toBeTruthy()
  const thumb = document.querySelector('.files-thumb') as HTMLImageElement
  expect(thumb.getAttribute('src')).toBe(`${mine}/docs/shot.png?raw=true`)
  expect(screen.getByRole('link', { name: 'notes.md' }).getAttribute('href')).toBe(
    `/w/1/knowledge/${encodeURIComponent('4:notes.md')}`,
  )
  expect(calls.some((c) => c.path.startsWith(`${ws}/spaces/2/docs`))).toBe(false)

  fireEvent.click(screen.getByRole('button', { name: 'attachments' }))
  fireEvent.click(await screen.findByRole('button', { name: '2026-12-07' }))
  await screen.findByText('report.pdf')
  expect(document.querySelectorAll('.files-thumb')).toHaveLength(1)
  fireEvent.click(within(screen.getByRole('navigation', { name: 'Folders' })).getByRole('button', { name: 'My files' }))
  await screen.findByText('notes.md')
})

test('uploads go into the folder that is open, and a taken name gets a number instead of replacing', async () => {
  const puts: string[] = []
  const calls = setUp({
    [`PUT ${mine}/docs/attachments/a.txt`]: () => {
      puts.push('a.txt')
      return { status: 409, body: { code: 'doc_exists', error: 'exists' } }
    },
    [`PUT ${mine}/docs/attachments/a%20(2).txt`]: { status: 201, body: {} },
    [`PUT ${mine}/docs/attachments/b.png`]: { status: 201, body: {} },
  })
  await screen.findByText('notes.md')
  fireEvent.click(screen.getByRole('button', { name: 'attachments' }))
  await screen.findByRole('button', { name: '2026-12-07' })
  const input = document.querySelector('input[type="file"]') as HTMLInputElement
  fireEvent.change(input, {
    target: { files: [new File(['a'], 'a.txt'), new File(['b'], 'b.png', { type: 'image/png' })] },
  })
  await waitFor(() =>
    expect(calls.filter((c) => c.method === 'PUT').map((c) => c.path)).toEqual([
      `${mine}/docs/attachments/a.txt`,
      `${mine}/docs/attachments/a%20(2).txt`,
      `${mine}/docs/attachments/b.png`,
    ]),
  )
  await waitFor(() => expect(calls.filter((c) => c.path === `${mine}/docs?limit=1000`).length).toBe(2))
  expect(screen.queryByText("Some files weren't uploaded")).toBeNull()
})

test('a file dropped on the page is uploaded, and a refused one is named in the error', async () => {
  setUp({ [`PUT ${mine}/docs/big.bin`]: { status: 507, body: { code: 'quota_user', error: 'full' } } })
  await screen.findByText('notes.md')
  const area = screen.getByRole('region', { name: 'My files' })
  fireEvent.drop(area, { dataTransfer: { types: ['Files'], files: [new File(['x'], 'big.bin')] } })
  expect(await screen.findByText(/^big\.bin: /)).toBeTruthy()
})

test('a new folder is opened before anything is in it, and a new document is created inside it', async () => {
  const calls = setUp({ [`PUT ${mine}/docs/plans/todo.md`]: { status: 201, body: {} } })
  await screen.findByText('notes.md')
  fireEvent.click(screen.getByRole('button', { name: 'New folder' }))
  fireEvent.change(screen.getByLabelText('Folder name'), { target: { value: 'plans' } })
  fireEvent.click(screen.getByRole('button', { name: 'Create' }))
  expect(await screen.findByText('Nothing here yet')).toBeTruthy()
  expect(
    within(screen.getByRole('navigation', { name: 'Folders' })).getByRole('button', { name: 'plans' }),
  ).toBeTruthy()

  fireEvent.click(screen.getByRole('button', { name: 'New document' }))
  fireEvent.change(screen.getByRole('textbox', { name: /name/i }), { target: { value: 'todo' } })
  fireEvent.submit(screen.getByRole('form', { name: /new document/i }))
  await waitFor(() =>
    expect(calls.some((c) => c.method === 'PUT' && c.path === `${mine}/docs/plans/todo.md`)).toBe(true),
  )
})

test('a file is deleted from its menu with the version that was listed', async () => {
  const calls = setUp({ [`DELETE ${mine}/docs/shot.png`]: { body: { commit: 'c' } } })
  await screen.findByText('shot.png')
  fireEvent.click(screen.getByRole('button', { name: 'Actions for shot.png' }))
  fireEvent.click(await screen.findByRole('menuitem', { name: 'Delete' }))
  const dialog = await screen.findByRole('alertdialog')
  fireEvent.click(within(dialog).getByRole('button', { name: /delete/i }))
  await waitFor(() => expect(calls.find((c) => c.method === 'DELETE')?.body).toEqual({ base_version: 'v-shot.png' }))
})

test('without a private space there is nowhere to keep files, and nothing is listed', async () => {
  const calls = fakeFetch({
    [`GET ${ws}/spaces`]: { body: { spaces: [spaces.spaces[0]] } },
    [`GET ${ws}/spaces/2/integrations`]: { body: { integrations: [] } },
  })
  render(<FilesPage workspace={1} />)
  expect(await screen.findByText(/no private space/)).toBeTruthy()
  expect(calls.some((c) => c.path.includes('/docs'))).toBe(false)
})

test('a second upload keeps the first one’s failures, and both are listed', async () => {
  setUp({
    [`PUT ${mine}/docs/a.bin`]: { status: 507, body: { code: 'quota_user', error: 'full' } },
    [`PUT ${mine}/docs/b.bin`]: { status: 507, body: { code: 'quota_user', error: 'full' } },
  })
  await screen.findByText('notes.md')
  const input = document.querySelector('input[type="file"]') as HTMLInputElement
  fireEvent.change(input, { target: { files: [new File(['a'], 'a.bin')] } })
  fireEvent.change(input, { target: { files: [new File(['b'], 'b.bin')] } })
  expect(await screen.findByText(/^a\.bin: /)).toBeTruthy()
  expect(await screen.findByText(/^b\.bin: /)).toBeTruthy()
})

test('each source tab owns its panel, and going back to My files keeps the open folder', async () => {
  fakeFetch({
    [`GET ${ws}/spaces`]: { body: spaces },
    [`GET ${ws}/spaces/2/integrations`]: {
      body: { integrations: [{ id: 7, display_name: 'Drive', kind: 'files', status: 'active' }] },
    },
    [`GET ${ws}/spaces/4/integrations`]: { body: { integrations: [] } },
    [`GET ${mine}/docs?limit=1000`]: { body: { docs: listed } },
    [`GET ${ws}/files/7/items?folder=root`]: { body: { items: [], next: '' } },
  })
  render(<FilesPage workspace={1} />)
  await screen.findByText('notes.md')
  fireEvent.click(screen.getByRole('button', { name: 'attachments' }))
  await screen.findByRole('button', { name: '2026-12-07' })
  const panelOf = (name: string) =>
    document.getElementById(screen.getByRole('tab', { name }).getAttribute('aria-controls') ?? '')
  expect(panelOf('My files')?.contains(screen.getByRole('button', { name: '2026-12-07' }))).toBe(true)
  fireEvent.click(screen.getByRole('tab', { name: 'Drive' }))
  await screen.findByText('No files found')
  expect(panelOf('Drive')?.contains(screen.getByText('No files found'))).toBe(true)
  fireEvent.click(screen.getByRole('tab', { name: 'My files' }))
  expect(screen.getByRole('button', { name: '2026-12-07' })).toBeTruthy()
})

test('sharing a private file copies its canonical document link without granting access', async () => {
  const writeText = vi.fn().mockResolvedValue(undefined)
  vi.stubGlobal('navigator', { ...navigator, clipboard: { writeText } })
  const calls = setUp()
  await screen.findByText('shot.png')
  fireEvent.click(screen.getByRole('button', { name: 'Actions for shot.png' }))
  fireEvent.click(await screen.findByRole('menuitem', { name: 'Share' }))
  const dialog = screen.getByRole('dialog', { name: 'Share' })
  expect(within(dialog).getByText(/Only you can open this link/)).toBeTruthy()
  expect(within(dialog).queryByText('Published snapshot')).toBeNull()
  fireEvent.click(within(dialog).getByRole('button', { name: 'Copy document link' }))
  await waitFor(() =>
    expect(writeText).toHaveBeenCalledWith(
      `${window.location.origin}/w/1/knowledge/${encodeURIComponent('4:shot.png')}`,
    ),
  )
  expect(calls.some((c) => c.path === `${mine}/members`)).toBe(false)
})
