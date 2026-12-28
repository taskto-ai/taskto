// @vitest-environment jsdom
import { cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import type { ReactNode } from 'react'
import { afterEach, expect, test, vi } from 'vitest'
import { ComputersContext } from '../browser/computers'
import { ConversationView } from '../conversations/ConversationView'
import { KnowledgePage } from '../knowledge/KnowledgePage'
import { type Place, PlaceContext } from '../router'
import { fakeFetch, fakeStreams } from '../test/fakes'
import { fileInput } from '../test/ui'
import { FilesPage } from './FilesPage'
import { personalRoot } from './personalPaths'

afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
})

const ws = '/api/workspaces/1'
const mine = `${ws}/spaces/4`
const listing = `${mine}/docs?limit=1000&collection=personal`
const uploads = `${mine}/docs/${personalRoot}`
const spaces = {
  spaces: [
    { id: 2, kind: 'shared', name: 'Team', access: 'write', archived_at: null },
    { id: 4, kind: 'private', name: 'Ana', access: 'write', archived_at: null },
  ],
}
const doc = (path: string, size = 10) => ({ path, version: `v-${path}`, size, versioned: true })
const listed = [
  doc(`${personalRoot}/notes.md`),
  doc(`${personalRoot}/shot.png`, 2048),
  doc('attachments/2026-12-07/report.pdf'),
  doc('attachments/2026-12-07/screen.webp'),
]

function setUp(
  routes: Parameters<typeof fakeFetch>[0] = {},
  docs = listed,
  within: (files: ReactNode) => ReactNode = (files) => files,
) {
  const calls = fakeFetch({
    [`GET ${ws}/spaces`]: { body: spaces },
    [`GET ${ws}/spaces/2/integrations`]: { body: { integrations: [] } },
    [`GET ${ws}/spaces/4/integrations`]: { body: { integrations: [] } },
    [`GET ${listing}`]: { body: { docs } },
    [`GET ${mine}/agent-private`]: { body: { paths: [] } },
    ...routes,
  })
  render(within(<FilesPage workspace={1} item="mine" />))
  return calls
}

const rows = () =>
  within(screen.getByRole('list', { name: /My files|attachments/ }))
    .getAllByRole('listitem')
    .map((li) => li.querySelector('.ui-row-title')?.textContent)

test('a file opens in My Files and its old wiki link redirects to the same file', async () => {
  const special = `${personalRoot}/a # %/report.pdf`
  fakeFetch({
    [`GET ${ws}/spaces`]: { body: spaces },
    [`GET ${ws}/spaces/2/integrations`]: { body: { integrations: [] } },
    [`GET ${ws}/spaces/4/integrations`]: { body: { integrations: [] } },
    [`GET ${listing}`]: { body: { docs: [doc(special)] } },
    [`GET ${uploads}/a%20%23%20%25/report.pdf`]: { body: doc(special) },
    [`GET ${mine}/docs`]: { body: { docs: [] } },
  })
  const place: Place = { id: 'files-place', path: '/w/1/files', navigate: vi.fn(), setTitle: vi.fn() }
  const view = render(
    <PlaceContext.Provider value={place}>
      <FilesPage workspace={1} />
    </PlaceContext.Provider>,
  )
  fireEvent.click(await screen.findByRole('button', { name: 'a # %' }))
  fireEvent.click(await screen.findByRole('link', { name: 'report.pdf' }))
  const path = `/w/1/files/${encodeURIComponent(`4:${special}`)}`
  expect(place.navigate).toHaveBeenCalledWith(path)
  view.rerender(
    <PlaceContext.Provider value={place}>
      <KnowledgePage workspace={1} open={`4:${special}`} />
    </PlaceContext.Provider>,
  )
  await waitFor(() => expect(place.navigate).toHaveBeenLastCalledWith(path, { replace: true }))
  view.rerender(
    <PlaceContext.Provider value={place}>
      <FilesPage workspace={1} item={`4:${special}`} />
    </PlaceContext.Provider>,
  )
  const article = await screen.findByRole('article', { name: special })
  fireEvent.click(within(article).getByRole('button', { name: 'Back to My files' }))
  expect(place.navigate).toHaveBeenLastCalledWith(`/w/1/files/${encodeURIComponent(`folder:${personalRoot}/a # %`)}`)
})

test('My Files lists personal uploads and dated chat uploads, with thumbnails', async () => {
  const calls = setUp()
  await screen.findByText('notes.md')
  expect(rows()).toEqual(['Chat uploads', 'notes.md', 'shot.png'])
  const thumb = document.querySelector('.files-thumb') as HTMLImageElement
  expect(thumb.getAttribute('src')).toBe(`${uploads}/shot.png?raw=true`)
  expect(screen.getByRole('link', { name: 'notes.md' }).getAttribute('href')).toBe(
    `/w/1/files/${encodeURIComponent(`4:${personalRoot}/notes.md`)}`,
  )
  expect(calls.some((c) => c.path.startsWith(`${ws}/spaces/2/docs`))).toBe(false)

  fireEvent.click(screen.getByRole('button', { name: 'Chat uploads' }))
  fireEvent.click(await screen.findByRole('button', { name: '2026-12-07' }))
  await screen.findByText('report.pdf')
  expect(document.querySelectorAll('.files-thumb')).toHaveLength(1)
  fireEvent.click(within(screen.getByRole('navigation', { name: 'Folders' })).getByRole('button', { name: 'My files' }))
  await screen.findByText('notes.md')
})

test('folder moves stay in the personal collection and preserve dated chat groups', async () => {
  const calls = setUp({ [`PATCH ${uploads}/work/drafts`]: { body: { commit: 'moved' } } }, [
    ...listed,
    doc(`${personalRoot}/work/drafts/plan.md`),
  ])
  fireEvent.click(await screen.findByRole('button', { name: 'Actions for Chat uploads' }))
  expect(screen.queryByRole('menuitem', { name: 'Move folder' })).toBeNull()
  fireEvent.keyDown(screen.getByRole('menu'), { key: 'Escape' })
  fireEvent.click(screen.getByRole('button', { name: 'Chat uploads' }))
  fireEvent.click(screen.getByRole('button', { name: 'Actions for 2026-12-07' }))
  expect(screen.queryByRole('menuitem', { name: 'Rename folder' })).toBeNull()
  fireEvent.keyDown(screen.getByRole('menu'), { key: 'Escape' })
  fireEvent.click(within(screen.getByRole('navigation', { name: 'Folders' })).getByRole('button', { name: 'My files' }))
  fireEvent.click(screen.getByRole('button', { name: 'work' }))
  fireEvent.click(screen.getByRole('button', { name: 'Actions for drafts' }))
  fireEvent.click(screen.getByRole('menuitem', { name: 'Move folder' }))
  const select = screen.getByLabelText('Folder')
  expect(within(select).queryByRole('option', { name: /2026-12-07/ })).toBeNull()
  fireEvent.change(select, { target: { value: personalRoot } })
  fireEvent.click(within(screen.getByRole('dialog')).getByRole('button', { name: 'Move folder' }))
  await waitFor(() =>
    expect(calls.find((call) => call.method === 'PATCH')?.body).toEqual({ to: `${personalRoot}/drafts` }),
  )
})

test('Chat uploads is visible when its only entry is a file directly under attachments', async () => {
  setUp({}, [doc('attachments/2026-12-07')])
  fireEvent.click(await screen.findByRole('button', { name: 'Chat uploads' }))
  expect(await screen.findByRole('link', { name: '2026-12-07' })).toBeTruthy()
})

test('uploads go into the folder that is open, and a taken name gets a number instead of replacing', async () => {
  const puts: string[] = []
  const calls = setUp({
    [`PUT ${uploads}/a.txt`]: () => {
      puts.push('a.txt')
      return { status: 409, body: { code: 'doc_exists', error: 'exists' } }
    },
    [`PUT ${uploads}/a%20(2).txt`]: { status: 201, body: {} },
    [`PUT ${uploads}/b.png`]: { status: 201, body: {} },
  })
  await screen.findByText('notes.md')
  fireEvent.click(screen.getByRole('button', { name: 'Upload' }))
  const dialog = screen.getByRole('dialog', { name: 'Upload' })
  fireEvent.change(fileInput(within(dialog).getByLabelText('File')), {
    target: { files: [new File(['a'], 'a.txt'), new File(['b'], 'b.png', { type: 'image/png' })] },
  })
  await waitFor(() =>
    expect((within(dialog).getByRole('button', { name: 'Upload' }) as HTMLButtonElement).disabled).toBe(false),
  )
  fireEvent.click(within(dialog).getByRole('button', { name: 'Upload' }))
  await waitFor(() =>
    expect(calls.filter((c) => c.method === 'PUT').map((c) => c.path)).toEqual([
      `${uploads}/a.txt`,
      `${uploads}/a%20(2).txt`,
      `${uploads}/b.png`,
    ]),
  )
  await waitFor(() => expect(calls.filter((c) => c.path === listing).length).toBe(2))
  expect(screen.queryByText("Some files weren't uploaded")).toBeNull()
})

test('a file dropped on the page is uploaded, and a refused one is named in the error', async () => {
  setUp({ [`PUT ${uploads}/big.bin`]: { status: 507, body: { code: 'quota_user', error: 'full' } } })
  await screen.findByText('notes.md')
  const area = screen.getByRole('region', { name: 'My files' })
  fireEvent.drop(area, { dataTransfer: { types: ['Files'], files: [new File(['x'], 'big.bin')] } })
  expect(await screen.findByText(/^big\.bin: /)).toBeTruthy()
})

test('a new folder is opened before anything is in it, and a new document is created inside it', async () => {
  const path = `${personalRoot}/plans/todo.md`
  const calls = fakeFetch({
    [`GET ${ws}/spaces`]: { body: spaces },
    [`GET ${listing}`]: { body: { docs: listed } },
    [`GET ${mine}/agent-private`]: { body: { paths: [] } },
    [`PUT ${uploads}/plans/todo.md`]: { status: 201, body: {} },
    [`GET ${uploads}/plans/todo.md`]: { body: doc(path) },
  })
  const place: Place = { id: 'files-place', path: '/w/1/files', navigate: vi.fn(), setTitle: vi.fn() }
  const screenAt = (item?: string) => (
    <PlaceContext.Provider value={place}>
      <FilesPage workspace={1} item={item} />
    </PlaceContext.Provider>
  )
  const view = render(screenAt())
  await screen.findByText('notes.md')
  fireEvent.click(screen.getByRole('button', { name: 'New folder' }))
  fireEvent.change(screen.getByLabelText('Folder name'), { target: { value: 'plans' } })
  fireEvent.click(screen.getByRole('button', { name: 'Create' }))
  expect(await screen.findByText('No files here yet')).toBeTruthy()
  expect(
    within(screen.getByRole('navigation', { name: 'Folders' })).getByRole('button', { name: 'plans' }),
  ).toBeTruthy()

  fireEvent.click(screen.getByRole('button', { name: 'New document' }))
  fireEvent.change(screen.getByRole('textbox', { name: /name/i }), { target: { value: 'todo' } })
  await waitFor(() =>
    expect((screen.getByRole('button', { name: 'Create' }) as HTMLButtonElement).disabled).toBe(false),
  )
  fireEvent.submit(screen.getByRole('form', { name: /new document/i }))
  await waitFor(() => expect(calls.some((c) => c.method === 'PUT' && c.path === `${uploads}/plans/todo.md`)).toBe(true))
  await waitFor(() => expect(place.navigate).toHaveBeenLastCalledWith(`/w/1/files/${encodeURIComponent(`4:${path}`)}`))
  view.rerender(screenAt(`4:${path}`))
  fireEvent.click(await screen.findByRole('button', { name: 'Back to My files' }))
  view.rerender(screenAt(`folder:${personalRoot}/plans`))
  await screen.findByText('No files here yet')
  expect(screen.queryByRole('dialog', { name: 'New document' })).toBeNull()
})

test.each([true, false])('personal file history uses the workspace admin role (%s)', async (admin) => {
  const path = `${personalRoot}/notes.md`
  const entries = ['latest', 'original'].map((commit, index) => ({
    commit,
    author: { name: 'Ana', email: 'ana@example.test' },
    time: '2026-12-07T10:00:00.000Z',
    message: commit,
    change: 'update',
    version: String(index + 1).repeat(40),
    versioned: true,
  }))
  fakeFetch({
    [`GET ${ws}/spaces`]: { body: spaces },
    [`GET ${listing}`]: { body: { docs: listed } },
    [`GET ${mine}/agent-private`]: { body: { paths: [] } },
    [`GET ${uploads}/notes.md`]: { body: doc(path) },
    [`GET ${mine}/history/${path}`]: { body: { commits: entries } },
  })
  render(<FilesPage workspace={1} item={`4:${path}`} role={admin ? 'admin' : 'member'} />)
  fireEvent.click(await screen.findByRole('button', { name: 'History' }))
  await screen.findAllByRole('button', { name: 'View' })
  expect(Boolean(screen.queryByRole('button', { name: 'Remove old versions from history…' }))).toBe(admin)
})

test('a file is deleted from its menu with the version that was listed', async () => {
  const calls = setUp({ [`DELETE ${uploads}/shot.png`]: { body: { commit: 'c' } } })
  await screen.findByText('shot.png')
  fireEvent.click(screen.getByRole('button', { name: 'Actions for shot.png' }))
  fireEvent.click(await screen.findByRole('menuitem', { name: 'Delete' }))
  const dialog = await screen.findByRole('alertdialog')
  fireEvent.click(within(dialog).getByRole('button', { name: /delete/i }))
  await waitFor(() =>
    expect(calls.find((c) => c.method === 'DELETE')?.body).toEqual({ base_version: `v-${personalRoot}/shot.png` }),
  )
})

test('without a personal space there is nowhere to keep files, and nothing is listed', async () => {
  const calls = fakeFetch({
    [`GET ${ws}/spaces`]: { body: { spaces: [spaces.spaces[0]] } },
    [`GET ${ws}/spaces/2/integrations`]: { body: { integrations: [] } },
  })
  render(<FilesPage workspace={1} item="mine" />)
  expect(await screen.findByText(/no personal space/)).toBeTruthy()
  expect(calls.some((c) => c.path.includes('/docs'))).toBe(false)
})

test('a second upload keeps the first one’s failures, and both are listed', async () => {
  setUp({
    [`PUT ${uploads}/a.bin`]: { status: 507, body: { code: 'quota_user', error: 'full' } },
    [`PUT ${uploads}/b.bin`]: { status: 507, body: { code: 'quota_user', error: 'full' } },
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
    [`GET ${listing}`]: { body: { docs: listed } },
  })
  render(<FilesPage workspace={1} item="folder:attachments" />)
  expect(await screen.findByRole('button', { name: '2026-12-07' })).toBeTruthy()
})

const mark = (path: string, folder = false) => ({ path, folder, created_at: '2026-12-07T10:00:00.000Z' })
const markReads = (calls: { method: string; path: string }[]) =>
  calls.filter((c) => c.method === 'GET' && c.path === `${mine}/agent-private`).length

test('a file is marked private from its menu, with its path, and the marks are read again', async () => {
  const calls = setUp({ [`POST ${mine}/agent-private`]: { status: 201, body: mark(`${personalRoot}/notes.md`) } })
  await screen.findByText('notes.md')
  expect(
    screen.getByText('Attach a file to give that conversation access. Locked files can’t be attached.'),
  ).toBeTruthy()
  fireEvent.click(screen.getByRole('button', { name: 'Actions for notes.md' }))
  fireEvent.click(await screen.findByRole('menuitem', { name: 'Hide from agents' }))
  await waitFor(() =>
    expect(calls.find((c) => c.method === 'POST')?.body).toEqual({ path: `${personalRoot}/notes.md`, folder: false }),
  )
  await waitFor(() => expect(markReads(calls)).toBe(2))
})

test('a folder is marked private from its own menu, as a folder', async () => {
  const calls = setUp({ [`POST ${mine}/agent-private`]: { status: 201, body: mark('attachments/2026-12-07', true) } })
  await screen.findByText('notes.md')
  fireEvent.click(screen.getByRole('button', { name: 'Chat uploads' }))
  fireEvent.click(await screen.findByRole('button', { name: 'Actions for 2026-12-07' }))
  fireEvent.click(await screen.findByRole('menuitem', { name: 'Hide from agents' }))
  await waitFor(() =>
    expect(calls.find((c) => c.method === 'POST')?.body).toEqual({ path: 'attachments/2026-12-07', folder: true }),
  )
})

test('Show to agents again clears the file’s mark by its path', async () => {
  const calls = setUp({
    [`GET ${mine}/agent-private`]: { body: { paths: [mark(`${personalRoot}/notes.md`)] } },
    [`DELETE ${mine}/agent-private/${personalRoot}/notes.md`]: { status: 204 },
  })
  await screen.findByText('notes.md')
  expect(screen.getAllByRole('img', { name: 'Hidden from agents' })).toHaveLength(1)
  fireEvent.click(screen.getByRole('button', { name: 'Actions for notes.md' }))
  fireEvent.click(await screen.findByRole('menuitem', { name: 'Show to agents again' }))
  await waitFor(() =>
    expect(
      calls.some((c) => c.method === 'DELETE' && c.path === `${mine}/agent-private/${personalRoot}/notes.md`),
    ).toBe(true),
  )
  expect(calls.some((c) => c.method === 'POST')).toBe(false)
})

test('what is under a private folder shows the lock as inherited, and its menu cannot set a mark of its own', async () => {
  const calls = setUp({ [`GET ${mine}/agent-private`]: { body: { paths: [mark('attachments/2026-12-07', true)] } } })
  await screen.findByText('notes.md')
  expect(screen.queryByRole('img', { name: 'Hidden from agents through its folder' })).toBeNull()
  fireEvent.click(screen.getByRole('button', { name: 'Chat uploads' }))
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
  setUp({ [`GET ${mine}/agent-private`]: { body: { paths: [mark(`${personalRoot}/other.md`)] } } })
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
  const calls = setUp({ [`DELETE ${uploads}/shot.png`]: { body: { commit: 'c' } } })
  await screen.findByText('shot.png')
  expect(markReads(calls)).toBe(1)
  fireEvent.click(screen.getByRole('button', { name: 'Actions for shot.png' }))
  fireEvent.click(await screen.findByRole('menuitem', { name: 'Delete' }))
  fireEvent.click(within(await screen.findByRole('alertdialog')).getByRole('button', { name: /delete/i }))
  await waitFor(() => expect(markReads(calls)).toBe(2))
})

test('a mark on a folder locks only what is under it, never a file whose name starts the same', async () => {
  setUp({ [`GET ${mine}/agent-private`]: { body: { paths: [mark(`${personalRoot}/pay`, true)] } } }, [
    doc(`${personalRoot}/pay/salaries.md`),
    doc(`${personalRoot}/payroll.md`),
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
      [`GET ${mine}/agent-private`]: { body: { paths: [mark(`${personalRoot}/report #1 é.pdf`)] } },
      [`DELETE ${mine}/agent-private/${personalRoot}/report%20%231%20%C3%A9.pdf`]: { status: 204 },
    },
    [doc(`${personalRoot}/report #1 é.pdf`)],
  )
  await screen.findByText('report #1 é.pdf')
  fireEvent.click(screen.getByRole('button', { name: 'Actions for report #1 é.pdf' }))
  fireEvent.click(await screen.findByRole('menuitem', { name: 'Show to agents again' }))
  await waitFor(() =>
    expect(calls.find((c) => c.method === 'DELETE')?.path).toBe(
      `${mine}/agent-private/${personalRoot}/report%20%231%20%C3%A9.pdf`,
    ),
  )
})

test('marks that fail to load are said so, and Try again reads them again', async () => {
  let reads = 0
  setUp({
    [`GET ${mine}/agent-private`]: () => {
      reads += 1
      return reads === 1
        ? { status: 500, body: { error: 'down' } }
        : { body: { paths: [mark(`${personalRoot}/notes.md`)] } }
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
    [`GET ${mine}/agent-private`]: () => ({ body: { paths: marked ? [mark(`${personalRoot}/notes.md`)] : [] } }),
    [`POST ${mine}/agent-private`]: () => {
      marked = true
      return { status: 201, body: mark(`${personalRoot}/notes.md`) }
    },
    [`DELETE ${mine}/agent-private/${personalRoot}/notes.md`]: () => {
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
  setUp({}, [doc(`${personalRoot}/notes.md`), doc(`${personalRoot}/drawing.whiteboard.json`)])
  await screen.findByText('notes.md')
  fireEvent.click(screen.getByRole('button', { name: 'Actions for notes.md' }))
  fireEvent.click(await screen.findByRole('menuitem', { name: 'Copy to team space' }))
  expect(await screen.findByRole('dialog', { name: 'Copy to team space' })).toBeTruthy()
  fireEvent.click(screen.getByRole('button', { name: 'Cancel' }))
  fireEvent.click(screen.getByRole('button', { name: 'Actions for drawing.whiteboard.json' }))
  expect(screen.queryByRole('menuitem', { name: 'Copy to team space' })).toBeNull()
})

test('My Files keeps uploads personal even when writable team spaces exist', async () => {
  const calls = setUp({ [`PUT ${uploads}/a.txt`]: { status: 201, body: {} } })
  await screen.findByText('notes.md')
  fireEvent.click(screen.getByRole('button', { name: 'Upload' }))
  const dialog = screen.getByRole('dialog', { name: 'Upload' })
  expect(within(dialog).queryByLabelText('Destination space')).toBeNull()
  fireEvent.change(fileInput(within(dialog).getByLabelText('File')), {
    target: { files: [new File(['a'], 'a.txt')] },
  })
  fireEvent.click(within(dialog).getByRole('button', { name: 'Upload' }))
  await waitFor(() => expect(calls.filter((c) => c.method === 'PUT').map((c) => c.path)).toEqual([`${uploads}/a.txt`]))
})

test('a drop on a My files folder lands below that personal folder exactly once', async () => {
  const path = `${uploads}/work/plans/team.txt`
  const calls = setUp({ [`PUT ${path}`]: { status: 201 } }, [doc(`${personalRoot}/work/hello.txt`)])
  const file = Object.defineProperty(new File(['x'], 'team.txt'), 'webkitRelativePath', { value: 'plans/team.txt' })
  fireEvent.drop(await screen.findByRole('button', { name: 'work' }), {
    dataTransfer: { types: ['Files'], files: [file] },
  })
  await waitFor(() => expect(calls.filter((c) => c.method === 'PUT').map((c) => c.path)).toEqual([path]))
})

test.each([
  ['the app that knows the link', 'WebKit taskto-desktop/1.4.0 taskto-folders/1', true, true],
  ['an app from before the link', 'WebKit taskto-desktop/1.4.0', true, false],
  ['a browser', 'WebKit', true, false],
  ['a browser with a mark of its own', 'WebKit taskto-folders/1', true, false],
  ['a server with no paired computers', 'WebKit taskto-desktop/1.4.0 taskto-folders/1', false, false],
])('the way to share a folder from this computer: %s', async (_, agent, computers, offered) => {
  vi.stubGlobal('navigator', { ...navigator, userAgent: agent, language: 'en', languages: ['en'] })
  setUp({}, listed, (files) => <ComputersContext value={computers}>{files}</ComputersContext>)
  await screen.findByText('notes.md')
  const link = screen.queryByRole('link', { name: 'Share a folder from this computer' })
  expect(link?.getAttribute('href') ?? null).toBe(offered ? 'taskto://folders' : null)
})

test('a conversation started about a file attaches it with the listed version, so the agent can read it', async () => {
  const conv = `${ws}/conversations/31`
  const calls = setUp({
    [`POST ${ws}/conversations`]: { status: 201, body: { id: 31, workspace_id: 1, role: 'owner' } },
    [`GET ${conv}`]: {
      body: {
        id: 31,
        workspace_id: 1,
        role: 'owner',
        title: 'Notes',
        archived_at: null,
        owner: { id: 1, name: 'Ana' },
      },
    },
    [`GET ${conv}/members`]: { body: { members: [] } },
    [`POST ${conv}/messages`]: { status: 202, body: { submission_id: 1 } },
  })
  await screen.findByText('notes.md')
  fireEvent.click(screen.getByRole('button', { name: 'Actions for notes.md' }))
  fireEvent.click(await screen.findByRole('menuitem', { name: 'Start a conversation about this file' }))
  fireEvent.click(screen.getByRole('button', { name: 'New conversation' }))
  await waitFor(() => expect(location.pathname).toBe('/w/1/conversations/31'))
  cleanup()
  render(<ConversationView workspace={1} id={31} backHref="/" onChanged={() => {}} streams={fakeStreams().factory} />)

  await screen.findByText('notes.md')
  const box = screen.getByLabelText('Message') as HTMLTextAreaElement
  expect(box.value).toBe('')
  fireEvent.change(box, { target: { value: 'summarize' } })
  fireEvent.click(await screen.findByRole('button', { name: 'Send' }))
  await waitFor(() => expect(calls.filter((c) => c.method === 'POST' && c.path.endsWith('/messages'))).toHaveLength(1))
  expect(calls.find((c) => c.path.endsWith('/messages'))?.body).toMatchObject({
    attachments: [{ space: 4, path: `${personalRoot}/notes.md`, version: `v-${personalRoot}/notes.md` }],
  })
})
