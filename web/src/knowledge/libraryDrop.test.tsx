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

test('files dropped on Files & Docs are uploaded to the space, and the list is read again', async () => {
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

function fileEntry(name: string) {
  return {
    name,
    isFile: true,
    isDirectory: false,
    file: vi.fn((accept: (file: File) => void) => accept(new File(['x'], name))),
  }
}

function folderEntry(name: string, ...batches: unknown[][]) {
  const readEntries = vi.fn((accept: (items: unknown[]) => void) => accept(batches.shift() ?? []))
  return { name, isDirectory: true, createReader: vi.fn(() => ({ readEntries })) }
}

function entries(...items: unknown[]) {
  return {
    dataTransfer: {
      types: ['Files'],
      items: items.map((item) => ({ kind: 'file', webkitGetAsEntry: vi.fn(() => item) })),
      files: [new File([], 'placeholder')],
    },
  }
}

test('a folder row receives every directory batch once and keeps numbered copies in their relative folder', async () => {
  const path = `${S}/docs/notes/Q%20%23/%C3%A9/a`
  const calls = library('write', {
    [`PUT ${path}.pdf`]: { status: 409, body: { code: 'doc_exists' } },
    [`PUT ${path}%20(2).pdf`]: { status: 201 },
    [`PUT ${S}/docs/notes/Q%20%23/b.txt`]: { status: 507, body: { code: 'quota_workspace' } },
    [`PUT ${S}/docs/notes/c.txt`]: { status: 201 },
  })
  render(<KnowledgePage workspace={1} />)
  const area = await frame()
  const target = screen.getByText('notes')
  const transfer = entries(
    folderEntry('Q #', [folderEntry('é', [fileEntry('a.pdf')])], [fileEntry('b.txt')]),
    fileEntry('c.txt'),
  )
  fireEvent.dragOver(target, transfer)
  expect(target.closest('.kb-tree-row')?.hasAttribute('data-dropping')).toBe(true)
  expect(area.hasAttribute('data-dropping')).toBe(false)
  fireEvent.drop(target, transfer)
  expect(await screen.findByText('Upload this folder to Team?')).toBeTruthy()
  expect(screen.getByText(/3 files will be visible/)).toBeTruthy()
  expect(calls.filter((c) => c.method === 'PUT')).toEqual([])
  fireEvent.click(screen.getByRole('button', { name: 'Upload files' }))
  for (const item of transfer.dataTransfer.items) expect(item.webkitGetAsEntry).toHaveBeenCalledTimes(1)
  await screen.findByText(/^Q #\/b.txt: /)
  await waitFor(() =>
    expect(calls.filter((c) => c.method === 'PUT').map((c) => c.path)).toEqual([
      `${path}.pdf`,
      `${path}%20(2).pdf`,
      `${S}/docs/notes/Q%20%23/b.txt`,
      `${S}/docs/notes/c.txt`,
    ]),
  )
  expect(calls.filter((c) => c.method === 'GET' && c.path.startsWith(`${S}/docs?`))).toHaveLength(2)
})

test('a drop prunes hidden, dependency and unsafe entries before reading and names skipped siblings', async () => {
  const calls = library('write', { [`PUT ${S}/docs/work/ok.txt`]: { status: 201 } })
  render(<KnowledgePage workspace={1} />)
  const blocked = ['.git', 'node_modules', 'NODE_MODULES', 'vendor', '..', 'a/b', 'a\\b', '.venv'].map((name) =>
    folderEntry(name, [fileEntry('child')]),
  )
  const secrets = [
    '.env',
    '.ENV.local',
    '.npmrc',
    'id_rsa',
    'id_ed25519',
    'cert.PEM',
    'server.key',
    'credentials.json',
    'service-account-test.json',
    'bad\nname',
    'C:',
    '',
  ].map(fileEntry)
  const unreadable = {
    name: 'lost',
    isDirectory: true,
    createReader: () => {
      throw new Error()
    },
  }
  fireEvent.drop(
    await frame(),
    entries(folderEntry('work', [...blocked, ...secrets, folderEntry('empty'), unreadable, fileEntry('ok.txt')])),
  )
  fireEvent.click(await screen.findByRole('button', { name: 'Upload files' }))
  await screen.findByText(/work\/NODE_MODULES/)
  expect(screen.getByText(/work\/\.ENV.local/)).toBeTruthy()
  expect(screen.getByText(/work\/lost/)).toBeTruthy()
  expect(screen.getByText(/work\/empty/)).toBeTruthy()
  for (const entry of blocked) expect(entry.createReader).not.toHaveBeenCalled()
  for (const entry of secrets) expect(entry.file).not.toHaveBeenCalled()
  expect(calls.filter((c) => c.method === 'PUT').map((c) => c.path)).toEqual([`${S}/docs/work/ok.txt`])
})

test('declining a folder in a team space writes nothing', async () => {
  const calls = library('write')
  render(<KnowledgePage workspace={1} />)
  fireEvent.drop(await frame(), entries(folderEntry('project', [fileEntry('plan.md')])))
  await screen.findByText('Upload this folder to Team?')
  fireEvent.click(screen.getByRole('button', { name: 'Cancel' }))
  await waitFor(() => expect(screen.queryByRole('alertdialog')).toBeNull())
  expect(calls.filter((c) => c.method === 'PUT')).toEqual([])
})

test('a too-wide directory stops the entire drop before the first write', async () => {
  const calls = library('write')
  render(<KnowledgePage workspace={1} />)
  const last = fileEntry('last')
  fireEvent.drop(await frame(), entries(folderEntry('wide', Array(999).fill(fileEntry('one')), [last])))
  await screen.findByText(/Nothing from this drop/)
  expect(last.file).not.toHaveBeenCalled()
  expect(calls.filter((c) => c.method === 'PUT')).toEqual([])
})

test('the file list fallback validates relative paths including depth and byte limits at the destination', async () => {
  const calls = library('write', { [`PUT ${S}/docs/notes/f/ok.txt`]: { status: 201 } })
  render(<KnowledgePage workspace={1} />)
  await frame()
  const names = [
    '../no',
    '/bad',
    'f//no',
    'f/.env',
    'node_modules/main.js',
    'f/wrong',
    `${'x/'.repeat(15)}deep`,
    `${(`${'é'.repeat(120)}/`).repeat(5)}long`,
    'f/ok.txt',
  ]
  const dropped = names.map((path) =>
    Object.defineProperty(
      new File(['x'], path === 'f/wrong' ? '.env' : (path.split('/').at(-1) ?? '')),
      'webkitRelativePath',
      { value: path },
    ),
  )
  fireEvent.drop(screen.getByText('notes'), { dataTransfer: { types: ['Files'], files: dropped } })
  fireEvent.click(await screen.findByRole('button', { name: 'Upload files' }))
  await screen.findByText(/too many folders/)
  expect(screen.getByText(/path is too long/)).toBeTruthy()
  expect(calls.filter((c) => c.method === 'PUT').map((c) => c.path)).toEqual([`${S}/docs/notes/f/ok.txt`])
})

test('cancel during a shared folder upload keeps the finished file, stops the queue and releases the drop target', async () => {
  const put = (file: string) => `${S}/docs/set/${file}.txt`
  const calls = library('write', {
    [`PUT ${put('one')}`]: { status: 201 },
    [`PUT ${put('two')}`]: () => new Promise(() => {}),
    [`PUT ${S}/docs/next.txt`]: { status: 201 },
  })
  render(<KnowledgePage workspace={1} />)
  const area = await frame()
  fireEvent.drop(
    area,
    entries(folderEntry('set', [fileEntry('one.txt'), fileEntry('two.txt'), fileEntry('three.txt')])),
  )
  fireEvent.click(await screen.findByRole('button', { name: 'Upload files' }))
  const writes = () => calls.filter((c) => c.method === 'PUT')
  await waitFor(() => expect(writes()).toHaveLength(2))
  expect(document.querySelector('.kb-drop-progress .ui-spinner')).toBeTruthy()
  fireEvent.click(screen.getByRole('button', { name: 'Cancel' }))
  expect(writes()[1].signal?.aborted).toBe(true)
  await waitFor(() => expect(screen.queryByText(/^Uploading/)).toBeNull())
  fireEvent.drop(area, files('next.txt'))
  await waitFor(() => expect(writes().map((c) => c.path)).toEqual([put('one'), put('two'), `${S}/docs/next.txt`]))
})

test('cancel aborts the current write and prevents queued files and conflict retries', async () => {
  const calls = library('write', { [`PUT ${S}/docs/a.txt`]: () => new Promise(() => {}) })
  render(<KnowledgePage workspace={1} />)
  fireEvent.drop(await frame(), files('a.txt', 'b.txt'))
  await waitFor(() => expect(calls.find((c) => c.method === 'PUT')).toBeDefined())
  fireEvent.click(screen.getByRole('button', { name: 'Cancel' }))
  expect(calls.find((c) => c.method === 'PUT')?.signal?.aborted).toBe(true)
  await waitFor(() => expect(screen.queryByText(/^Uploading/)).toBeNull())
  expect(calls.filter((c) => c.method === 'PUT')).toHaveLength(1)
})

test('read-only folder rows never traverse dropped directories', async () => {
  const calls = library('read')
  render(<KnowledgePage workspace={1} />)
  await frame()
  const dir = folderEntry('work', [fileEntry('file')])
  fireEvent.drop(screen.getByText('notes'), entries(dir))
  await screen.findByText(/only read this space/)
  expect(dir.createReader).not.toHaveBeenCalled()
  expect(calls.filter((c) => c.method === 'PUT')).toEqual([])
})

test('a saved folder opens its ancestors and never reads the folder as a document', async () => {
  const calls = library('read')
  render(<KnowledgePage workspace={1} open="folder:3:notes" />)
  await screen.findByText('plan.md')
  expect(calls.some((c) => c.path === `${S}/docs/notes`)).toBe(false)
})
