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
    [`GET ${mine}/agent-private`]: { body: { paths: [] } },
    ...routes,
  })
  render(<FilesPage workspace={1} item="mine" />)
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
      <FilesPage workspace={1} item="mine" />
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
      <FilesPage workspace={1} item="folder:a # %" />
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
  expect(place.navigate).toHaveBeenLastCalledWith('/w/1/knowledge/4')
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
  fireEvent.click(screen.getByRole('button', { name: 'Upload' }))
  const dialog = screen.getByRole('dialog', { name: 'Upload' })
  fireEvent.change(within(dialog).getByLabelText('File'), {
    target: { files: [new File(['a'], 'a.txt'), new File(['b'], 'b.png', { type: 'image/png' })] },
  })
  await waitFor(() =>
    expect((within(dialog).getByRole('button', { name: 'Upload' }) as HTMLButtonElement).disabled).toBe(false),
  )
  fireEvent.click(within(dialog).getByRole('button', { name: 'Upload' }))
  await waitFor(() =>
    expect(calls.filter((c) => c.method === 'PUT').map((c) => c.path)).toEqual([
      `${mine}/docs/attachments/a.txt`,
      `${mine}/docs/attachments/a%20(2).txt`,
      `${mine}/docs/attachments/b.png`,
    ]),
  )
  await waitFor(() => expect(calls.filter((c) => c.path === `${mine}/docs?limit=1000`).length).toBe(3))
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
  await waitFor(() =>
    expect((screen.getByRole('button', { name: 'Create' }) as HTMLButtonElement).disabled).toBe(false),
  )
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
  render(<FilesPage workspace={1} item="mine" />)
  expect(await screen.findByText(/no private space/)).toBeTruthy()
  expect(calls.some((c) => c.path.includes('/docs'))).toBe(false)
})

test('a second upload keeps the first one’s failures, and both are listed', async () => {
  setUp({
    [`PUT ${mine}/docs/a.bin`]: { status: 507, body: { code: 'quota_user', error: 'full' } },
    [`PUT ${mine}/docs/b.bin`]: { status: 507, body: { code: 'quota_user', error: 'full' } },
  })
  await screen.findByText('notes.md')
  const area = screen.getByRole('region', { name: 'My files' })
  fireEvent.drop(area, { dataTransfer: { types: ['Files'], files: [new File(['a'], 'a.bin')] } })
  fireEvent.drop(area, { dataTransfer: { types: ['Files'], files: [new File(['b'], 'b.bin')] } })
  expect(await screen.findByText(/^a\.bin: /)).toBeTruthy()
  expect(await screen.findByText(/^b\.bin: /)).toBeTruthy()
})

test('returning to a personal folder restores its contents', async () => {
  fakeFetch({
    [`GET ${ws}/spaces`]: { body: spaces },
    [`GET ${ws}/spaces/2/integrations`]: { body: { integrations: [] } },
    [`GET ${ws}/spaces/4/integrations`]: { body: { integrations: [] } },
    [`GET ${mine}/docs?limit=1000`]: { body: { docs: listed } },
  })
  render(<FilesPage workspace={1} item="folder:attachments" />)
  expect(await screen.findByRole('button', { name: '2026-12-07' })).toBeTruthy()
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

const mark = (path: string, folder = false) => ({ path, folder, created_at: '2026-12-07T10:00:00.000Z' })
const markReads = (calls: { method: string; path: string }[]) =>
  calls.filter((c) => c.method === 'GET' && c.path === `${mine}/agent-private`).length

test('a file is marked private from its menu, with its path, and the marks are read again', async () => {
  const calls = setUp({ [`POST ${mine}/agent-private`]: { status: 201, body: mark('notes.md') } })
  await screen.findByText('notes.md')
  expect(
    screen.getByText(
      'Agents can use files you can access. To hide a file from agents, choose Hide from agents in its menu. Hidden files have a lock.',
    ),
  ).toBeTruthy()
  fireEvent.click(screen.getByRole('button', { name: 'Actions for notes.md' }))
  fireEvent.click(await screen.findByRole('menuitem', { name: 'Hide from agents' }))
  await waitFor(() => expect(calls.find((c) => c.method === 'POST')?.body).toEqual({ path: 'notes.md', folder: false }))
  await waitFor(() => expect(markReads(calls)).toBe(2))
})

test('a folder is marked private from its own menu, as a folder', async () => {
  const calls = setUp({ [`POST ${mine}/agent-private`]: { status: 201, body: mark('attachments', true) } })
  await screen.findByText('notes.md')
  fireEvent.click(screen.getByRole('button', { name: 'Actions for attachments' }))
  fireEvent.click(await screen.findByRole('menuitem', { name: 'Hide from agents' }))
  await waitFor(() =>
    expect(calls.find((c) => c.method === 'POST')?.body).toEqual({ path: 'attachments', folder: true }),
  )
})

test('a private file offers Not private, which clears its mark by its path', async () => {
  const calls = setUp({
    [`GET ${mine}/agent-private`]: { body: { paths: [mark('notes.md')] } },
    [`DELETE ${mine}/agent-private/notes.md`]: { status: 204 },
  })
  await screen.findByText('notes.md')
  expect(screen.getAllByRole('img', { name: 'Hidden from agents' })).toHaveLength(1)
  fireEvent.click(screen.getByRole('button', { name: 'Actions for notes.md' }))
  fireEvent.click(await screen.findByRole('menuitem', { name: 'Show to agents again' }))
  await waitFor(() =>
    expect(calls.some((c) => c.method === 'DELETE' && c.path === `${mine}/agent-private/notes.md`)).toBe(true),
  )
  expect(calls.some((c) => c.method === 'POST')).toBe(false)
})

test('what is under a private folder shows the lock as inherited, and its menu cannot set a mark of its own', async () => {
  const calls = setUp({ [`GET ${mine}/agent-private`]: { body: { paths: [mark('attachments', true)] } } })
  await screen.findByText('notes.md')
  expect(screen.getAllByRole('img', { name: 'Hidden from agents' })).toHaveLength(1)
  expect(screen.queryByRole('img', { name: 'Hidden from agents through its folder' })).toBeNull()
  fireEvent.click(screen.getByRole('button', { name: 'attachments' }))
  fireEvent.click(await screen.findByRole('button', { name: '2026-12-07' }))
  await screen.findByText('report.pdf')
  expect(screen.getAllByRole('img', { name: 'Hidden from agents through its folder' })).toHaveLength(2)
  fireEvent.click(screen.getByRole('button', { name: 'Actions for report.pdf' }))
  const item = await screen.findByRole('menuitem', { name: 'Hidden from agents through its folder' })
  expect(item.getAttribute('aria-disabled')).toBe('true')
  fireEvent.click(item)
  expect(calls.some((c) => c.method === 'POST' || c.method === 'DELETE')).toBe(false)
})

test('a file with no mark has no lock', async () => {
  setUp({ [`GET ${mine}/agent-private`]: { body: { paths: [mark('other.md')] } } })
  await screen.findByText('notes.md')
  expect(screen.queryByRole('img', { name: /Hidden from agents/ })).toBeNull()
})

test('a refused mark shows the translated error', async () => {
  setUp({
    [`POST ${mine}/agent-private`]: {
      status: 409,
      body: { code: 'agent_private_limit', error: 'limit', params: { max: 500 } },
    },
  })
  await screen.findByText('notes.md')
  fireEvent.click(screen.getByRole('button', { name: 'Actions for notes.md' }))
  fireEvent.click(await screen.findByRole('menuitem', { name: 'Hide from agents' }))
  expect(await screen.findByText('A space can hide at most 500 files and folders from agents.')).toBeTruthy()
})

test('the marks are read again after a file is deleted', async () => {
  const calls = setUp({ [`DELETE ${mine}/docs/shot.png`]: { body: { commit: 'c' } } })
  await screen.findByText('shot.png')
  expect(markReads(calls)).toBe(1)
  fireEvent.click(screen.getByRole('button', { name: 'Actions for shot.png' }))
  fireEvent.click(await screen.findByRole('menuitem', { name: 'Delete' }))
  fireEvent.click(within(await screen.findByRole('alertdialog')).getByRole('button', { name: /delete/i }))
  await waitFor(() => expect(markReads(calls)).toBe(2))
})

test('a mark on a folder locks only what is under it, never a file whose name starts the same', async () => {
  setUp({ [`GET ${mine}/agent-private`]: { body: { paths: [mark('pay', true)] } } }, [
    doc('pay/salaries.md'),
    doc('payroll.md'),
  ])
  await screen.findByText('payroll.md')
  expect(screen.getAllByRole('img', { name: 'Hidden from agents' })).toHaveLength(1)
  expect(screen.queryByRole('img', { name: 'Hidden from agents through its folder' })).toBeNull()
  fireEvent.click(screen.getByRole('button', { name: 'Actions for payroll.md' }))
  const item = await screen.findByRole('menuitem', { name: 'Hide from agents' })
  expect(item.getAttribute('aria-disabled')).not.toBe('true')
})

test('a mark is cleared at its path encoded segment by segment', async () => {
  const calls = setUp(
    {
      [`GET ${mine}/agent-private`]: { body: { paths: [mark('report #1 é.pdf')] } },
      [`DELETE ${mine}/agent-private/report%20%231%20%C3%A9.pdf`]: { status: 204 },
    },
    [doc('report #1 é.pdf')],
  )
  await screen.findByText('report #1 é.pdf')
  fireEvent.click(screen.getByRole('button', { name: 'Actions for report #1 é.pdf' }))
  fireEvent.click(await screen.findByRole('menuitem', { name: 'Show to agents again' }))
  await waitFor(() =>
    expect(calls.find((c) => c.method === 'DELETE')?.path).toBe(`${mine}/agent-private/report%20%231%20%C3%A9.pdf`),
  )
})

test('marks that fail to load are said so, and Try again reads them again', async () => {
  let reads = 0
  setUp({
    [`GET ${mine}/agent-private`]: () => {
      reads += 1
      return reads === 1 ? { status: 500, body: { error: 'down' } } : { body: { paths: [mark('notes.md')] } }
    },
  })
  await screen.findByText('notes.md')
  fireEvent.click(await screen.findByRole('button', { name: 'Try again' }))
  expect(await screen.findByRole('img', { name: 'Hidden from agents' })).toBeTruthy()
  expect(reads).toBe(2)
})

test('the lock appears once a file is marked and goes once it is cleared', async () => {
  let marked = false
  setUp({
    [`GET ${mine}/agent-private`]: () => ({ body: { paths: marked ? [mark('notes.md')] : [] } }),
    [`POST ${mine}/agent-private`]: () => {
      marked = true
      return { status: 201, body: mark('notes.md') }
    },
    [`DELETE ${mine}/agent-private/notes.md`]: () => {
      marked = false
      return { status: 204 }
    },
  })
  await screen.findByText('notes.md')
  expect(screen.queryByRole('img', { name: 'Hidden from agents' })).toBeNull()
  fireEvent.click(screen.getByRole('button', { name: 'Actions for notes.md' }))
  fireEvent.click(await screen.findByRole('menuitem', { name: 'Hide from agents' }))
  expect(await screen.findByRole('img', { name: 'Hidden from agents' })).toBeTruthy()
  fireEvent.click(screen.getByRole('button', { name: 'Actions for notes.md' }))
  fireEvent.click(await screen.findByRole('menuitem', { name: 'Show to agents again' }))
  await waitFor(() => expect(screen.queryByRole('img', { name: 'Hidden from agents' })).toBeNull())
})

test('a private file offers copy to a team space, while whiteboards do not', async () => {
  setUp({}, [doc('notes.md'), doc('drawing.whiteboard.json')])
  await screen.findByText('notes.md')
  fireEvent.click(screen.getByRole('button', { name: 'Actions for notes.md' }))
  fireEvent.click(await screen.findByRole('menuitem', { name: 'Copy to team space' }))
  expect(await screen.findByRole('dialog', { name: 'Copy to team space' })).toBeTruthy()
  fireEvent.click(screen.getByRole('button', { name: 'Cancel' }))
  fireEvent.click(screen.getByRole('button', { name: 'Actions for drawing.whiteboard.json' }))
  expect(screen.queryByRole('menuitem', { name: 'Copy to team space' })).toBeNull()
})

test('multi-upload can select a team folder and labels its audience', async () => {
  const team = `${ws}/spaces/2`
  const calls = setUp({
    [`GET ${team}/docs?limit=1000`]: { body: { docs: [doc('plans/old.md')] } },
    [`PUT ${team}/docs/plans/a.txt`]: { status: 201, body: {} },
    [`PUT ${team}/docs/plans/b.txt`]: { status: 201, body: {} },
  })
  await screen.findByText('notes.md')
  fireEvent.click(screen.getByRole('button', { name: 'Upload' }))
  const dialog = screen.getByRole('dialog', { name: 'Upload' })
  expect(await within(dialog).findByText(/Only you can access/)).toBeTruthy()
  fireEvent.change(within(dialog).getByLabelText('Destination space'), { target: { value: '2' } })
  expect(await within(dialog).findByText(/Members of this team space/)).toBeTruthy()
  await within(dialog).findByRole('option', { name: 'plans' })
  fireEvent.change(within(dialog).getByLabelText('Folder'), { target: { value: 'plans' } })
  fireEvent.change(within(dialog).getByLabelText('File'), {
    target: { files: [new File(['a'], 'a.txt'), new File(['b'], 'b.txt')] },
  })
  await waitFor(() =>
    expect((within(dialog).getByRole('button', { name: 'Upload' }) as HTMLButtonElement).disabled).toBe(false),
  )
  fireEvent.click(within(dialog).getByRole('button', { name: 'Upload' }))
  await waitFor(() =>
    expect(calls.filter((c) => c.method === 'PUT').map((c) => c.path)).toEqual([
      `${team}/docs/plans/a.txt`,
      `${team}/docs/plans/b.txt`,
    ]),
  )
})
