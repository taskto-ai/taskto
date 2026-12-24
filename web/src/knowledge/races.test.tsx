// @vitest-environment jsdom

import { act, cleanup, fireEvent, render, renderHook, screen, waitFor, within } from '@testing-library/react'
import { afterEach, expect, test, vi } from 'vitest'
import { navigate } from '../router'
import { beginSession, endSession } from '../session'
import { chooseAdd } from '../test/addMenu'
import { clickWhenEnabled } from '../test/enabled'
import { type Call, fakeFetch } from '../test/fakes'
import { fileInput } from '../test/ui'
import { type Guard, useGuard } from './guard'
import { KnowledgePage } from './KnowledgePage'

afterEach(() => {
  cleanup()
  endSession()
  vi.unstubAllGlobals()
  window.history.pushState(null, '', '/')
})

const S = '/api/workspaces/1/spaces/3'
const S4 = '/api/workspaces/1/spaces/4'
const LIST = `${S}/docs?limit=1000`
const LIST4 = `${S4}/docs?limit=1000`
const V1 = 'a'.repeat(40)
const V2 = 'b'.repeat(40)
const space = (id: number, name: string) => ({
  id,
  workspace_id: 1,
  kind: 'shared',
  name,
  archived_at: null,
  role: 'editor',
  access: 'write',
})
const plan = { path: 'notes/plan.md', version: V1, size: 7, versioned: true }
const other = { path: 'notes/other.md', version: V2, size: 5, versioned: true }
const commit = (id: string, change: 'create' | 'update' | 'delete', extra: Record<string, unknown> = {}) => ({
  commit: id,
  author: { name: 'A', email: 'a@x' },
  time: '2026-01-02T00:00:00Z',
  message: id,
  change,
  ...extra,
})

function gate<T>() {
  let release!: (value: T) => void
  const answer = new Promise<T>((resolve) => {
    release = resolve
  })
  return { answer, release }
}

async function delivered(calls: Call[], method: string, path: string) {
  const call = calls.find((c) => c.method === method && c.path === path)
  expect(call, `${method} ${path} was never made`).toBeDefined()
  await act(async () => {
    await call?.read
    await new Promise<void>((resolve) => setTimeout(resolve, 0))
  })
}
const reads = (calls: Call[], path: string) => calls.filter((c) => c.method === 'GET' && c.path === path).length
const made = (calls: Call[], method: string, path?: string) =>
  calls.some((c) => c.method === method && (path === undefined || c.path === path))

function kb(extra: Parameters<typeof fakeFetch>[0] = {}) {
  return fakeFetch({
    [`GET ${S}/recent-documents`]: { body: { docs: [] } },
    [`GET ${S}/document-pins`]: { body: { docs: [] } },
    'GET /api/workspaces/1/spaces': { body: { spaces: [space(3, 'Team')] } },
    [`GET ${S}/agent-private`]: { body: { paths: [] } },
    [`GET ${S}/docs`]: { body: { docs: [plan, other] } },
    [`GET ${S}/docs/notes/plan.md`]: { body: { ...plan, content: '# Plan\n' } },
    [`GET ${S}/docs/notes/other.md`]: { body: { ...other, content: '# Other\n' } },
    ...extra,
  })
}

async function open(name = 'notes/plan.md') {
  const list = await screen.findByRole('list', { name: 'Documents' })
  const parts = name.split('/')
  for (let i = 1; i < parts.length; i++) {
    const folder = parts.slice(0, i).join('/')
    const row = [...list.querySelectorAll<HTMLElement>('[data-name-of]')].find(
      (el) => el.dataset.nameOf === `folder:${folder}`,
    )
    const button = row?.closest('button')
    if (!button) throw new Error(`no folder ${folder} in the tree`)
    if (button.getAttribute('aria-expanded') === 'false') fireEvent.click(button)
  }
  fireEvent.click(inList(name))
  return screen.findByRole('article', { name })
}
const inList = (path: string | RegExp) => {
  const item = [...screen.getByRole('list', { name: 'Documents' }).querySelectorAll<HTMLElement>('[data-path]')].find(
    (b) => (typeof path === 'string' ? b.dataset.path === path : path.test(b.dataset.path ?? '')),
  )
  if (!item) throw new Error(`no document ${path} in the tree`)
  return item
}

function fromMenu(doc: HTMLElement, name: string) {
  fireEvent.click(within(doc).getByRole('button', { name: 'More actions' }))
  fireEvent.click(within(doc).getByRole('menuitem', { name }))
}

async function confirmDelete(doc: HTMLElement) {
  await within(doc).findByRole('button', { name: 'More actions' })
  fromMenu(doc, 'Delete')
  await clickWhenEnabled(
    within(screen.getByRole('alertdialog', { name: 'Delete the document' })).getByRole('button', { name: 'Delete' }),
  )
}

async function move(doc: HTMLElement, to: string) {
  await within(doc).findByRole('button', { name: 'More actions' })
  fromMenu(doc, 'Move')
  const dialog = within(doc).getByRole('dialog', { name: 'Move the document' })
  fireEvent.change(within(dialog).getByLabelText('New name or path'), { target: { value: to } })
  await clickWhenEnabled(within(dialog).getByRole('button', { name: 'Move' }))
}

async function draft(doc: HTMLElement, text = 'Mine.') {
  fireEvent.click(await within(doc).findByRole('button', { name: 'Edit' }))
  fireEvent.change(await within(doc).findByLabelText('Text'), { target: { value: text } })
  return within(doc).getByLabelText('Text') as HTMLTextAreaElement
}
const asked = () => screen.queryByRole('alertdialog', { name: 'Discard your changes' })

async function restoreVersion(doc: HTMLElement) {
  fireEvent.click(await within(doc).findByRole('button', { name: 'Restore this version' }))
  const ask = screen.getByRole('alertdialog', { name: 'Restore this version?' })
  fireEvent.click(within(ask).getByRole('button', { name: 'Restore this version' }))
}

test('the fake ends an aborted request as a fetch does', async () => {
  fakeFetch({ 'GET /x': () => new Promise(() => {}) })
  const stop = new AbortController()
  const request = fetch('/x', { signal: stop.signal })
  stop.abort()
  await expect(request).rejects.toMatchObject({ name: 'AbortError' })
  await expect(fetch('/x', { signal: stop.signal })).rejects.toMatchObject({ name: 'AbortError' })
})

test('a delete that finishes in another space leaves that space alone, and its reminder waits in its own', async () => {
  beginSession(12)
  const held = gate<{ body: unknown }>()
  const calls = fakeFetch({
    'GET /api/workspaces/1/spaces': { body: { spaces: [space(3, 'Team'), space(4, 'Other')] } },
    [`GET ${S}/docs`]: { body: { docs: [plan] } },
    [`GET ${S}/docs/notes/plan.md`]: { body: { ...plan, content: '# Plan\n' } },
    [`DELETE ${S}/docs/notes/plan.md`]: () => held.answer,
    [`GET ${S4}/docs`]: { body: { docs: [plan] } },
    [`GET ${S4}/docs/notes/plan.md`]: { body: { ...plan, content: 'The other one.' } },
    [`GET ${S4}/history/notes/plan.md`]: { body: { commits: [commit('x2', 'update', { version: V1 })] } },
  })
  render(<KnowledgePage workspace={1} />)
  const doc = await open()
  await confirmDelete(doc)
  await waitFor(() => expect(made(calls, 'DELETE')).toBe(true))

  fireEvent.change(await screen.findByLabelText('Space'), { target: { value: '4' } })
  const there = await open()
  await within(there).findByText('The other one.')
  held.release({ body: { commit: 'c3' } })
  await delivered(calls, 'DELETE', `${S}/docs/notes/plan.md`)

  expect(screen.queryByText(/Deleted notes\/plan\.md/)).toBeNull()
  expect(screen.queryByRole('button', { name: 'Restore' })).toBeNull()
  expect(screen.getByRole('article', { name: 'notes/plan.md' })).toBeTruthy()
  expect(made(calls, 'POST')).toBe(false)

  fireEvent.change(await screen.findByLabelText('Space'), { target: { value: '3' } })
  await screen.findByText(/Deleted notes\/plan\.md/)
  expect(screen.getByRole('button', { name: 'Restore' })).toBeTruthy()
})

test('a delete that finishes beside another open document of its space keeps that one open', async () => {
  const held = gate<{ body: unknown }>()
  const calls = kb({ [`DELETE ${S}/docs/notes/plan.md`]: () => held.answer })
  render(<KnowledgePage workspace={1} />)
  const doc = await open()
  await confirmDelete(doc)
  fireEvent.click(inList(/notes\/other\.md/))
  await screen.findByRole('article', { name: 'notes/other.md' })
  held.release({ body: { commit: 'c3' } })
  await screen.findByText(/Deleted notes\/plan\.md/)
  await delivered(calls, 'DELETE', `${S}/docs/notes/plan.md`)
  expect(screen.getByRole('article', { name: 'notes/other.md' })).toBeTruthy()
})

test('a restore that finishes after Edit was opened keeps the draft', async () => {
  const held = gate<{ body: unknown }>()
  const calls = kb({
    [`GET ${S}/history/notes/plan.md`]: {
      body: { commits: [commit('c2', 'update', { version: V1 }), commit('c1', 'create', { version: V2 })] },
    },
    [`POST ${S}/restore/notes/plan.md`]: () => held.answer,
  })
  render(<KnowledgePage workspace={1} />)
  const doc = await open()
  fireEvent.click(await within(doc).findByRole('button', { name: 'History' }))
  await restoreVersion(doc)
  await waitFor(() => expect(made(calls, 'POST')).toBe(true))

  fireEvent.click(within(doc).getByRole('button', { name: 'Document' }))
  fireEvent.click(within(doc).getByRole('button', { name: 'Edit' }))
  fireEvent.change(await within(doc).findByLabelText('Text'), { target: { value: 'My new draft.' } })
  held.release({ body: { commit: 'c3', doc: plan } })
  await delivered(calls, 'POST', `${S}/restore/notes/plan.md`)

  expect((within(doc).getByLabelText('Text') as HTMLTextAreaElement).value).toBe('My new draft.')
})

test('Cancel, Back and opening another document ask before a changed draft is thrown away', async () => {
  kb()
  render(<KnowledgePage workspace={1} />)
  const doc = await open()
  const text = await draft(doc)

  fireEvent.click(within(doc).getByRole('button', { name: 'Cancel' }))
  fireEvent.click(within(within(doc).getByRole('alertdialog')).getByRole('button', { name: 'Keep editing' }))
  expect(asked()).toBeNull()
  expect(text.value).toBe('Mine.')

  fireEvent.click(within(doc).getByRole('button', { name: 'Back to the documents' }))
  expect(asked()).toBeTruthy()
  fireEvent.click(within(doc).getByRole('button', { name: 'Keep editing' }))
  fireEvent.click(inList(/notes\/other\.md/))
  expect(asked()).toBeTruthy()
  expect(screen.getByRole('article', { name: 'notes/plan.md' })).toBeTruthy()
  expect(text.value).toBe('Mine.')

  fireEvent.click(within(doc).getByRole('button', { name: 'Discard my changes' }))
  await screen.findByRole('article', { name: 'notes/other.md' })
  expect(screen.queryByRole('article', { name: 'notes/plan.md' })).toBeNull()
})

test('a commit message alone is a change that is asked about', async () => {
  kb()
  render(<KnowledgePage workspace={1} />)
  const doc = await open()
  fireEvent.click(await within(doc).findByRole('button', { name: 'Edit' }))
  fireEvent.change(within(doc).getByLabelText('What changed (optional)'), { target: { value: 'Tidy' } })
  fireEvent.click(within(doc).getByRole('button', { name: 'Cancel' }))
  expect(asked()).toBeTruthy()
})

test('Cancel and Back go at once when the draft has not changed', async () => {
  kb()
  render(<KnowledgePage workspace={1} />)
  const doc = await open()
  fireEvent.click(await within(doc).findByRole('button', { name: 'Edit' }))
  const text = within(doc).getByLabelText('Text')
  fireEvent.change(text, { target: { value: 'x' } })
  fireEvent.change(text, { target: { value: '# Plan\n' } })
  fireEvent.click(within(doc).getByRole('button', { name: 'Cancel' }))
  expect(asked()).toBeNull()
  expect(within(doc).queryByLabelText('Text')).toBeNull()

  fireEvent.click(within(doc).getByRole('button', { name: 'Edit' }))
  fireEvent.click(within(doc).getByRole('button', { name: 'Back to the documents' }))
  expect(asked()).toBeNull()
  expect(screen.queryByRole('article')).toBeNull()
})

test('the space picker, a search result and a form that opens its document each ask first', async () => {
  const hit = {
    space_id: 3,
    space_name: 'Team',
    path: 'notes/other.md',
    title: 'Other note',
    snippet: [{ text: 'other' }],
    score: 0.5,
    match: 'both',
    version: V2,
    commit: 'c'.repeat(40),
  }
  const none = { body: { results: [] } }
  const calls = fakeFetch({
    'GET /api/workspaces/1/spaces': { body: { spaces: [space(3, 'Team'), space(4, 'Other')] } },
    [`GET ${S}/docs`]: { body: { docs: [plan, other] } },
    [`GET ${S}/docs/notes/plan.md`]: { body: { ...plan, content: '# Plan\n' } },
    [`GET ${S}/docs/notes/other.md`]: { body: { ...other, content: '# Other\n' } },
    [`GET ${S}/docs/fresh.md`]: { body: { path: 'fresh.md', version: V2, size: 9, content: '# fresh\n' } },
    [`PUT ${S}/docs/fresh.md`]: {
      status: 201,
      body: { commit: 'c1', doc: { path: 'fresh.md', version: V2, size: 9 } },
    },
    [`GET ${S4}/docs`]: { body: { docs: [] } },
    [`POST ${S}/search`]: { body: { results: [hit], mode: 'hybrid' } },
    [`GET ${S}/search/cards`]: none,
    [`GET ${S}/search/records`]: none,
    'GET /api/workspaces/1/search/conversations': none,
  })
  render(<KnowledgePage workspace={1} />)
  const doc = await open()
  const text = await draft(doc)

  fireEvent.change(screen.getByLabelText('Space'), { target: { value: '4' } })
  expect(asked()).toBeTruthy()
  expect(text.value).toBe('Mine.')
  fireEvent.click(within(doc).getByRole('button', { name: 'Keep editing' }))
  expect(screen.getByRole('article', { name: 'notes/plan.md' })).toBeTruthy()

  fireEvent.change(screen.getByLabelText('Find files and folders, or search inside them'), {
    target: { value: 'other' },
  })
  fireEvent.click(screen.getByRole('button', { name: /^Search inside files for/ }))
  fireEvent.click(await screen.findByRole('button', { name: /Other note/ }))
  expect(asked()).toBeTruthy()
  expect(screen.getByRole('article', { name: 'notes/plan.md' })).toBeTruthy()
  fireEvent.click(within(doc).getByRole('button', { name: 'Keep editing' }))

  await chooseAdd('New document')
  fireEvent.change(screen.getByLabelText('Name'), { target: { value: 'fresh' } })
  await waitFor(() =>
    expect((screen.getByRole('button', { name: 'Create' }) as HTMLButtonElement).disabled).toBe(false),
  )
  fireEvent.click(screen.getByRole('button', { name: 'Create' }))
  await within(doc).findByRole('alertdialog', { name: 'Discard your changes' })
  expect(reads(calls, LIST)).toBe(3)
  expect(screen.getByRole('article', { name: 'notes/plan.md' })).toBeTruthy()
  expect(text.value).toBe('Mine.')
  fireEvent.click(within(doc).getByRole('button', { name: 'Discard my changes' }))
  await screen.findByRole('article', { name: 'fresh.md' })
})

test('the question is in view, has the focus, and Keep editing (or Escape) gives it back to the text', async () => {
  const scrolled = vi.fn()
  Object.defineProperty(Element.prototype, 'scrollIntoView', { value: scrolled, configurable: true })
  try {
    kb()
    render(<KnowledgePage workspace={1} />)
    const doc = await open()
    const text = await draft(doc, 'Some words here.')
    text.setSelectionRange(5, 9)

    fireEvent.click(within(doc).getByRole('button', { name: 'Cancel' }))
    const question = within(doc).getByRole('alertdialog', { name: 'Discard your changes' })
    expect((question as HTMLDialogElement).open).toBe(true)
    expect(question.dataset.modal).toBe('')
    expect(document.activeElement).toBe(within(question).getByRole('button', { name: 'Keep editing' }))

    fireEvent.click(within(question).getByRole('button', { name: 'Keep editing' }))
    expect(asked()).toBeNull()
    expect(document.activeElement).toBe(text)
    expect([text.selectionStart, text.selectionEnd]).toEqual([5, 9])

    text.setSelectionRange(2, 2)
    fireEvent.click(inList(/notes\/other\.md/))
    expect(asked()).toBeTruthy()
    expect(document.activeElement).toBe(screen.getByRole('button', { name: 'Keep editing' }))
    fireEvent.keyDown(document, { key: 'Escape' })
    expect(asked()).toBeNull()
    expect(document.activeElement).toBe(text)
    expect([text.selectionStart, text.selectionEnd]).toEqual([2, 2])
    expect(screen.getByRole('article', { name: 'notes/plan.md' })).toBeTruthy()
  } finally {
    delete (Element.prototype as { scrollIntoView?: unknown }).scrollIntoView
  }
})

test('a save in flight is waited for, not asked about; one that fails then asks', async () => {
  const held = gate<{ status?: number; body: unknown }>()
  const calls = kb({ [`PUT ${S}/docs/notes/plan.md`]: () => held.answer })
  render(<KnowledgePage workspace={1} />)
  const doc = await open()
  await draft(doc)
  fireEvent.click(within(doc).getByRole('button', { name: 'Save' }))
  await waitFor(() => expect(made(calls, 'PUT')).toBe(true))

  fireEvent.click(inList(/notes\/other\.md/))
  expect(asked()).toBeNull()
  expect(screen.getByRole('article', { name: 'notes/plan.md' })).toBeTruthy()
  held.release({ body: { commit: 'c3', doc: { ...plan, version: V2 } } })
  await screen.findByRole('article', { name: 'notes/other.md' })
  expect(asked()).toBeNull()
})

test('Discard is not offered while a save lands anyway: a save that fails asks then', async () => {
  const held = gate<{ status?: number; body: unknown }>()
  const calls = kb({ [`PUT ${S}/docs/notes/plan.md`]: () => held.answer })
  render(<KnowledgePage workspace={1} />)
  const doc = await open()
  const text = await draft(doc)
  fireEvent.click(within(doc).getByRole('button', { name: 'Save' }))
  await waitFor(() => expect(made(calls, 'PUT')).toBe(true))
  fireEvent.click(inList(/notes\/other\.md/))
  held.release({ status: 409, body: { error: 'conflict' } })

  await within(doc).findByRole('alertdialog', { name: 'Discard your changes' })
  expect(text.value).toBe('Mine.')
  expect(screen.getByRole('article', { name: 'notes/plan.md' })).toBeTruthy()
})

test('a question asked after the person saves is dropped, and what they were doing goes on after the save', async () => {
  const held = gate<{ status?: number; body: unknown }>()
  const calls = kb({ [`PUT ${S}/docs/notes/plan.md`]: () => held.answer })
  render(<KnowledgePage workspace={1} />)
  const doc = await open()
  await draft(doc)
  fireEvent.click(inList(/notes\/other\.md/))
  expect(asked()).toBeTruthy()
  fireEvent.click(within(doc).getByRole('button', { name: 'Save' }))
  await waitFor(() => expect(made(calls, 'PUT')).toBe(true))
  expect(asked()).toBeNull()
  held.release({ body: { commit: 'c3', doc: { ...plan, version: V2 } } })
  await screen.findByRole('article', { name: 'notes/other.md' })
})

test('leaving the page asks through the browser, and a link of the app asks in the page', async () => {
  kb()
  render(
    <>
      <a href="/w/1/boards">Boards</a>
      <KnowledgePage workspace={1} />
    </>,
  )
  const doc = await open()
  const unload = () => {
    const e = new Event('beforeunload', { cancelable: true })
    window.dispatchEvent(e)
    return e.defaultPrevented
  }
  fireEvent.click(await within(doc).findByRole('button', { name: 'Edit' }))
  expect(unload()).toBe(false)
  fireEvent.change(within(doc).getByLabelText('Text'), { target: { value: 'Mine.' } })
  expect(unload()).toBe(true)

  fireEvent.click(screen.getByRole('link', { name: 'Boards' }))
  expect(asked()).toBeTruthy()
  expect(window.location.pathname).toBe('/w/1/knowledge/3%3Anotes%2Fplan.md')
  fireEvent.click(within(doc).getByRole('button', { name: 'Discard my changes' }))
  expect(window.location.pathname).toBe('/w/1/boards')
})

test('a delete that lands while the document is being edited says why it asks', async () => {
  const held = gate<{ body: unknown }>()
  const calls = kb({ [`DELETE ${S}/docs/notes/plan.md`]: () => held.answer })
  render(<KnowledgePage workspace={1} />)
  const doc = await open()
  await confirmDelete(doc)
  fireEvent.click(within(doc).getByRole('button', { name: 'Cancel' }))
  const text = await draft(doc)
  held.release({ body: { commit: 'c3' } })
  const question = await within(doc).findByRole('alertdialog', { name: 'Discard your changes' })
  await delivered(calls, 'DELETE', `${S}/docs/notes/plan.md`)
  expect(question.textContent).toContain('This document was deleted.')
  expect(text.value).toBe('Mine.')
})

test('a move that lands after Edit was opened asks, saying the document was moved', async () => {
  const held = gate<{ body: unknown }>()
  const calls = kb({
    [`PATCH ${S}/docs/notes/plan.md`]: () => held.answer,
    [`GET ${S}/docs/archive/plan.md`]: { body: { ...plan, path: 'archive/plan.md', content: 'moved' } },
  })
  render(<KnowledgePage workspace={1} />)
  const doc = await open()
  await move(doc, 'archive/plan.md')
  await waitFor(() => expect(made(calls, 'PATCH')).toBe(true))
  fireEvent.click(
    within(within(doc).getByRole('dialog', { name: 'Move the document' })).getByRole('button', { name: 'Cancel' }),
  )
  const text = await draft(doc)
  held.release({ body: { commit: 'c2', doc: { ...plan, path: 'archive/plan.md' } } })

  const question = await within(doc).findByRole('alertdialog', { name: 'Discard your changes' })
  expect(question.textContent).toContain('This document was moved.')
  expect(text.value).toBe('Mine.')
  expect(screen.queryByRole('article', { name: 'archive/plan.md' })).toBeNull()
  fireEvent.click(within(doc).getByRole('button', { name: 'Discard my changes' }))
  await screen.findByRole('article', { name: 'archive/plan.md' })
})

test('a move that lands after the person went to another document opens nothing', async () => {
  const held = gate<{ body: unknown }>()
  const calls = kb({ [`PATCH ${S}/docs/notes/plan.md`]: () => held.answer })
  render(<KnowledgePage workspace={1} />)
  const doc = await open()
  await move(doc, 'archive/plan.md')
  await waitFor(() => expect(made(calls, 'PATCH')).toBe(true))
  fireEvent.click(
    within(within(doc).getByRole('dialog', { name: 'Move the document' })).getByRole('button', { name: 'Cancel' }),
  )
  fireEvent.click(inList(/notes\/other\.md/))
  await screen.findByRole('article', { name: 'notes/other.md' })
  held.release({ body: { commit: 'c2', doc: { ...plan, path: 'archive/plan.md' } } })
  await delivered(calls, 'PATCH', `${S}/docs/notes/plan.md`)
  expect(screen.getByRole('article', { name: 'notes/other.md' })).toBeTruthy()
  expect(reads(calls, LIST)).toBe(2)
})

async function startUpload(calls: Call[]) {
  await chooseAdd('Upload')
  const form = screen.getByRole('dialog', { name: 'Upload a file' })
  fireEvent.change(fileInput(within(form).getByLabelText('File')), {
    target: { files: [new File([new Uint8Array([1, 2, 3])], 'logo.png')] },
  })
  await waitFor(() =>
    expect((within(form).getByRole('button', { name: 'Upload' }) as HTMLButtonElement).disabled).toBe(false),
  )
  fireEvent.click(within(form).getByRole('button', { name: 'Upload' }))
  await waitFor(() => expect(made(calls, 'PUT')).toBe(true))
  return { form, put: calls.find((c) => c.method === 'PUT') as Call }
}
const uploaded = { status: 201, body: { commit: 'c1', doc: { path: 'logo.png', version: V2, size: 3 } } }

test('Cancel stops an upload, reads the list again, and nothing opens', async () => {
  const held = gate<typeof uploaded>()
  const calls = kb({
    [`PUT ${S}/docs/logo.png`]: () => held.answer,
    [`GET ${S}/docs/logo.png`]: { body: { path: 'logo.png', version: V2, size: 3, content_base64: 'AQID' } },
  })
  render(<KnowledgePage workspace={1} />)
  const { form, put } = await startUpload(calls)
  expect(reads(calls, LIST)).toBe(2)

  fireEvent.click(within(form).getByRole('button', { name: 'Cancel' }))
  expect(put.signal?.aborted).toBe(true)
  await waitFor(() => expect(reads(calls, LIST)).toBe(3))
  expect(screen.queryByRole('article')).toBeNull()
  expect(screen.queryByRole('alert')).toBeNull()
})

test('an upload goes on when its form goes away: it finishes, the list is read again, and nothing opens', async () => {
  const held = gate<typeof uploaded>()
  const calls = kb({
    [`PUT ${S}/docs/logo.png`]: () => held.answer,
    [`GET ${S}/docs/logo.png`]: { body: { path: 'logo.png', version: V2, size: 3, content_base64: 'AQID' } },
  })
  render(<KnowledgePage workspace={1} />)
  const { put } = await startUpload(calls)

  await open('notes/other.md')
  expect(screen.queryByRole('form', { name: 'Upload a file' })).toBeNull()
  expect(put.signal?.aborted).toBe(false)
  held.release(uploaded)
  await delivered(calls, 'PUT', `${S}/docs/logo.png`)
  expect(reads(calls, LIST)).toBe(3)
  expect(screen.getByRole('article', { name: 'notes/other.md' })).toBeTruthy()
  expect(screen.queryByRole('article', { name: 'logo.png' })).toBeNull()
})

test('an upload goes on when the person opens New, or goes to another space', async () => {
  const held = gate<typeof uploaded>()
  const calls = fakeFetch({
    'GET /api/workspaces/1/spaces': { body: { spaces: [space(3, 'Team'), space(4, 'Other')] } },
    [`GET ${S}/docs`]: { body: { docs: [plan] } },
    [`GET ${S4}/docs`]: { body: { docs: [] } },
    [`PUT ${S}/docs/logo.png`]: () => held.answer,
  })
  render(<KnowledgePage workspace={1} />)
  const { put } = await startUpload(calls)
  await chooseAdd('New document')
  expect(screen.queryByRole('form', { name: 'Upload a file' })).toBeNull()
  expect(put.signal?.aborted).toBe(false)

  fireEvent.change(screen.getByLabelText('Space'), { target: { value: '4' } })
  await waitFor(() => expect(reads(calls, LIST4)).toBe(1))
  held.release(uploaded)
  await delivered(calls, 'PUT', `${S}/docs/logo.png`)
  expect(reads(calls, LIST4)).toBe(1)
  expect(screen.queryByRole('article')).toBeNull()
})

test('removing old versions while an older page loads shows no error, and Older works on the new list', async () => {
  const held = gate<{ body: unknown }>()
  let removed = false
  const entry = (id: string) => commit(id, 'update', { version: V1 })
  kb({
    [`GET ${S}/history/notes/plan.md`]: () =>
      removed ? { body: { commits: [entry('n3')], next: 'n3' } } : { body: { commits: [entry('c3')], next: 'c3' } },
    [`GET ${S}/history/notes/plan.md?before=c3`]: () => held.answer,
    [`GET ${S}/history/notes/plan.md?before=n3`]: { body: { commits: [entry('n2')] } },
    [`DELETE ${S}/history/notes/plan.md`]: () => {
      removed = true
      return { body: { commit: 'n4', doc: plan, removed: 1 } }
    },
  })
  render(<KnowledgePage workspace={1} admin />)
  const doc = await open()
  fireEvent.click(await within(doc).findByRole('button', { name: 'History' }))
  fireEvent.click(await within(doc).findByRole('button', { name: 'Older' }))
  fireEvent.click(within(doc).getByRole('button', { name: 'Remove old versions from history…' }))
  fireEvent.click(within(doc).getByRole('button', { name: 'Remove old versions' }))
  await within(doc).findByText('n3')

  expect(within(doc).queryByRole('alert')).toBeNull()
  fireEvent.click(await within(doc).findByRole('button', { name: 'Older' }))
  await within(doc).findByText('n2')
  expect(within(doc).queryByRole('alert')).toBeNull()
  expect(within(doc).queryByText('c3')).toBeNull()
})

test('the history is not offered for viewing while it loads again after a removal', async () => {
  const held = gate<{ body: unknown }>()
  let removed = false
  const entry = (id: string) => commit(id, 'update', { version: V2 })
  kb({
    [`GET ${S}/history/notes/plan.md`]: () =>
      removed ? held.answer : { body: { commits: [commit('c3', 'update', { version: V1 }), entry('c2')] } },
    [`DELETE ${S}/history/notes/plan.md`]: () => {
      removed = true
      return { body: { commit: 'n4', doc: plan, removed: 1 } }
    },
  })
  render(<KnowledgePage workspace={1} admin />)
  const doc = await open()
  fireEvent.click(await within(doc).findByRole('button', { name: 'History' }))
  await within(doc).findAllByRole('button', { name: 'View' })
  fireEvent.click(within(doc).getByRole('button', { name: 'Remove old versions from history…' }))
  fireEvent.click(within(doc).getByRole('button', { name: 'Remove old versions' }))
  await within(doc).findByText('Removed 1 old version from the history.')

  await waitFor(() => expect(within(doc).queryByRole('button', { name: 'View' })).toBeNull())
  held.release({ body: { commits: [commit('n3', 'update', { version: V1 })] } })
  await within(doc).findByText('n3')
  expect(within(doc).getAllByRole('button', { name: 'View' })).toHaveLength(1)
})

test.each([404, 409])(
  'when older history fails with a %i, Reload loads the history again, not the document',
  async (status) => {
    let failing = true
    const calls = kb({
      [`GET ${S}/history/notes/plan.md`]: { body: { commits: [commit('c3', 'update', { version: V1 })], next: 'c3' } },
      [`GET ${S}/history/notes/plan.md?before=c3`]: () =>
        failing ? { status, body: { error: 'gone' } } : { body: { commits: [] } },
    })
    render(<KnowledgePage workspace={1} />)
    const doc = await open()
    fireEvent.click(await within(doc).findByRole('button', { name: 'History' }))
    fireEvent.click(await within(doc).findByRole('button', { name: 'Older' }))
    const alert = await within(doc).findByRole('alert')
    expect(reads(calls, `${S}/history/notes/plan.md`)).toBe(1)

    failing = false
    fireEvent.click(within(alert).getByRole('button', { name: 'Reload' }))
    await waitFor(() => expect(reads(calls, `${S}/history/notes/plan.md`)).toBe(2))
    expect(reads(calls, `${S}/docs/notes/plan.md`)).toBe(1)
    expect(within(doc).queryByRole('alert')).toBeNull()
  },
)

test('an older page that fails some other way has no Reload to offer', async () => {
  kb({
    [`GET ${S}/history/notes/plan.md`]: { body: { commits: [commit('c3', 'update', { version: V1 })], next: 'c3' } },
    [`GET ${S}/history/notes/plan.md?before=c3`]: { status: 500, body: { error: 'disk on fire' } },
  })
  render(<KnowledgePage workspace={1} />)
  const doc = await open()
  fireEvent.click(await within(doc).findByRole('button', { name: 'History' }))
  fireEvent.click(await within(doc).findByRole('button', { name: 'Older' }))
  const alert = await within(doc).findByRole('alert')
  expect(alert.textContent).toContain('Something unexpected happened (error 500)')
  expect(within(alert).queryByRole('button', { name: 'Reload' })).toBeNull()
})

test('after a restore conflict, Reload loads the document and its history', async () => {
  const calls = kb({
    [`GET ${S}/history/notes/plan.md`]: {
      body: { commits: [commit('c2', 'update', { version: V1 }), commit('c1', 'create', { version: V2 })] },
    },
    [`POST ${S}/restore/notes/plan.md`]: { status: 409, body: { error: 'conflict' } },
  })
  render(<KnowledgePage workspace={1} />)
  const doc = await open()
  fireEvent.click(await within(doc).findByRole('button', { name: 'History' }))
  await restoreVersion(doc)
  const alert = await within(doc).findByRole('alert')
  fireEvent.click(within(alert).getByRole('button', { name: 'Reload' }))
  await waitFor(() => expect(reads(calls, `${S}/history/notes/plan.md`)).toBe(2))
  await waitFor(() => expect(reads(calls, `${S}/docs/notes/plan.md`)).toBe(2))
})

async function deletedNotice(extra: Parameters<typeof fakeFetch>[0]) {
  const calls = kb({ [`DELETE ${S}/docs/notes/plan.md`]: { body: { commit: 'c30' } }, ...extra })
  render(<KnowledgePage workspace={1} />)
  await confirmDelete(await open())
  return { calls, restore: await screen.findByRole('button', { name: 'Restore' }) }
}

test('restoring a deleted document finds the version however far back it is', async () => {
  const kept = (id: string) => commit(id, 'update', { version: V1 })
  const removed = (id: string) => commit(id, 'update', { version: V2, versioned: false })
  const { calls, restore } = await deletedNotice({
    [`GET ${S}/history/notes/plan.md`]: {
      body: {
        commits: [commit('c30', 'delete'), ...Array.from({ length: 12 }, (_, i) => removed(`r${i}`))],
        next: 'r11',
      },
    },
    [`GET ${S}/history/notes/plan.md?before=r11`]: { body: { commits: [removed('r12'), kept('c1')] } },
    [`POST ${S}/restore/notes/plan.md`]: { body: { commit: 'c31', doc: plan } },
  })
  fireEvent.click(restore)
  await screen.findByRole('article', { name: 'notes/plan.md' })
  expect(calls.find((c) => c.method === 'POST')?.body).toEqual({ commit: 'c1', deleted_at: 'c30' })
})

test('restoring a deleted document says so when no version of it is left, and sends nothing', async () => {
  const { calls, restore } = await deletedNotice({
    [`GET ${S}/history/notes/plan.md`]: {
      body: { commits: [commit('c30', 'delete'), commit('r1', 'update', { version: V2, versioned: false })] },
    },
  })
  fireEvent.click(restore)
  await screen.findByText('No earlier version of notes/plan.md was found.')
  expect(made(calls, 'POST')).toBe(false)
  expect(reads(calls, `${S}/history/notes/plan.md`)).toBe(1)
})

test('a restore that finishes after the notice was left reads the list again and opens nothing', async () => {
  const held = gate<{ body: unknown }>()
  const { calls, restore } = await deletedNotice({
    [`GET ${S}/history/notes/plan.md`]: {
      body: { commits: [commit('c30', 'delete'), commit('c2', 'update', { version: V1 })] },
    },
    [`POST ${S}/restore/notes/plan.md`]: () => held.answer,
  })
  fireEvent.click(restore)
  await waitFor(() => expect(made(calls, 'POST')).toBe(true))
  expect(reads(calls, LIST)).toBe(2)

  fireEvent.click(inList(/notes\/other\.md/))
  await screen.findByRole('article', { name: 'notes/other.md' })
  held.release({ body: { commit: 'c31', doc: plan } })
  await delivered(calls, 'POST', `${S}/restore/notes/plan.md`)
  expect(screen.getByRole('article', { name: 'notes/other.md' })).toBeTruthy()
  expect(screen.queryByRole('article', { name: 'notes/plan.md' })).toBeNull()
  expect(reads(calls, LIST)).toBe(3)
})

test('a restore whose history is still being searched is sent all the same when the notice goes', async () => {
  const held = gate<{ body: unknown }>()
  const { calls, restore } = await deletedNotice({
    [`GET ${S}/history/notes/plan.md`]: () => held.answer,
    [`POST ${S}/restore/notes/plan.md`]: { body: { commit: 'c31', doc: plan } },
  })
  fireEvent.click(restore)
  await waitFor(() => expect(made(calls, 'GET', `${S}/history/notes/plan.md`)).toBe(true))
  fireEvent.click(inList(/notes\/other\.md/))
  await screen.findByRole('article', { name: 'notes/other.md' })

  held.release({ body: { commits: [commit('c30', 'delete'), commit('c2', 'update', { version: V1 })] } })
  await waitFor(() => expect(made(calls, 'POST')).toBe(true))
  expect(calls.find((c) => c.method === 'POST')?.body).toEqual({ commit: 'c2', deleted_at: 'c30' })
  await delivered(calls, 'POST', `${S}/restore/notes/plan.md`)
  expect(screen.getByRole('article', { name: 'notes/other.md' })).toBeTruthy()
  expect(reads(calls, LIST)).toBe(3)
})

test('what waits for a save goes on after it lands, and is dropped when the editor goes away instead', () => {
  const guard = () => {
    const h = renderHook(() => useGuard())
    return { call: (f: (g: Guard) => void) => act(() => f(h.result.current)), h }
  }

  const landed = guard()
  const go = vi.fn()
  landed.call((g) => g.report('a', true, true))
  landed.call((g) => g.ask(go))
  expect(go).not.toHaveBeenCalled()
  landed.call((g) => g.saved('a'))
  expect(go).toHaveBeenCalledOnce()

  const gone = guard()
  const stale = vi.fn()
  gone.call((g) => g.report('a', true, true))
  gone.call((g) => g.ask(stale))
  gone.call((g) => g.dispose('a'))
  expect(stale).not.toHaveBeenCalled()
  expect(gone.h.result.current.asking).toBeNull()

  const failed = guard()
  const later = vi.fn()
  failed.call((g) => g.report('a', true, true))
  failed.call((g) => g.ask(later))
  failed.call((g) => g.report('a', true, false))
  expect(failed.h.result.current.asking).toBe('leave')
  expect(later).not.toHaveBeenCalled()

  const clean = guard()
  const now = vi.fn()
  clean.call((g) => g.report('a', false, true))
  clean.call((g) => g.ask(now))
  clean.call((g) => g.report('a', false, false))
  expect(now).toHaveBeenCalledOnce()
})

test('a save that lands late from an editor that is gone does not release what another editor waits for', () => {
  const h = renderHook(() => useGuard())
  const call = (f: (g: Guard) => void) => act(() => f(h.result.current))
  const go = vi.fn()
  call((g) => g.report('first', true, true))
  call((g) => g.dispose('first'))
  call((g) => g.report('second', true, true))
  call((g) => g.ask(go))
  call((g) => g.saved('first'))
  call((g) => g.dispose('first'))
  expect(go).not.toHaveBeenCalled()
  call((g) => g.saved('second'))
  expect(go).toHaveBeenCalledOnce()
})

test('another section or workspace (the switcher, the router) asks first over a draft, and goes on when it is discarded', async () => {
  kb()
  window.history.replaceState(null, '', '/w/1/knowledge')
  render(<KnowledgePage workspace={1} />)
  const doc = await open()
  act(() => navigate('/w/1/knowledge/x'))
  expect(window.location.pathname).toBe('/w/1/knowledge/x')
  fireEvent.click(await within(doc).findByRole('button', { name: 'Edit' }))
  fireEvent.change(within(doc).getByLabelText('Text'), { target: { value: 'Mine.' } })
  act(() => navigate('/w/2/boards'))
  expect(asked()).toBeTruthy()
  expect(window.location.pathname).toBe('/w/1/knowledge/x')
  fireEvent.click(within(doc).getByRole('button', { name: 'Discard my changes' }))
  await waitFor(() => expect(window.location.pathname).toBe('/w/2/boards'))
  expect(asked()).toBeNull()
})

async function back() {
  await act(async () => {
    const done = new Promise((r) => window.addEventListener('popstate', () => setTimeout(r, 0), { once: true }))
    window.history.back()
    await done
  })
  await act(() => new Promise((r) => setTimeout(r, 20)))
}

test('keeping a draft over another section stays: the address, the draft and the history as they were', async () => {
  kb()
  window.history.replaceState(null, '', '/w/1/knowledge')
  render(<KnowledgePage workspace={1} />)
  const doc = await open()
  fireEvent.click(await within(doc).findByRole('button', { name: 'Edit' }))
  fireEvent.change(within(doc).getByLabelText('Text'), { target: { value: 'Mine.' } })
  const from = window.location.pathname
  const length = window.history.length
  act(() => navigate('/w/2/boards'))
  fireEvent.click(within(doc).getByRole('button', { name: 'Keep editing' }))
  await act(() => new Promise((r) => setTimeout(r, 20)))
  expect(asked()).toBeNull()
  expect(window.location.pathname).toBe(from)
  expect(window.history.length).toBe(length)
  expect((within(doc).getByLabelText('Text') as HTMLTextAreaElement).value).toBe('Mine.')
})

test('Back over a draft asks: keeping undoes it, discarding goes back', async () => {
  kb()
  act(() => navigate('/w/1/home'))
  act(() => navigate('/w/1/knowledge'))
  render(<KnowledgePage workspace={1} />)
  const doc = await open()
  fireEvent.click(await within(doc).findByRole('button', { name: 'Edit' }))
  fireEvent.change(within(doc).getByLabelText('Text'), { target: { value: 'Mine.' } })
  const from = window.location.pathname
  await back()
  expect(asked()).toBeTruthy()
  fireEvent.click(within(doc).getByRole('button', { name: 'Keep editing' }))
  await act(() => new Promise((r) => setTimeout(r, 20)))
  expect(window.location.pathname).toBe(from)
  expect((within(doc).getByLabelText('Text') as HTMLTextAreaElement).value).toBe('Mine.')
  await back()
  fireEvent.click(within(doc).getByRole('button', { name: 'Discard my changes' }))
  await waitFor(() => expect(window.location.pathname).not.toBe(from))
})

test('a discard leaves the draft the editor’s until it is gone: the move it lets go is not asked again, a later one is', () => {
  const h = renderHook(() => useGuard())
  const call = (f: (g: Guard) => void) => act(() => f(h.result.current))
  call((g) => g.report('a', true, false))
  const inner = vi.fn()
  call((g) => g.ask(() => h.result.current.ask(inner)))
  expect(h.result.current.asking).toBe('leave')
  call((g) => g.discard())
  expect(inner).toHaveBeenCalledOnce()
  const unload = new Event('beforeunload', { cancelable: true })
  window.dispatchEvent(unload)
  expect(unload.defaultPrevented).toBe(true)
  const later = vi.fn()
  call((g) => g.ask(later))
  expect(later).not.toHaveBeenCalled()
  expect(h.result.current.asking).toBe('leave')
  call((g) => g.dispose('a'))
  const after = vi.fn()
  call((g) => g.ask(after))
  expect(after).toHaveBeenCalledOnce()
})

test('a returned reminder refuses a reused path or changed deletion history', async () => {
  beginSession(12)
  const calls = kb({
    [`DELETE ${S}/docs/notes/plan.md`]: { body: { commit: 'c3' } },
    [`GET ${S}/history/notes/plan.md`]: {
      body: { commits: [commit('new', 'create', { version: V2 }), commit('c3', 'delete')] },
    },
  })
  render(<KnowledgePage workspace={1} />)
  await confirmDelete(await open())
  await screen.findByText(/Deleted notes\/plan\.md/)
  cleanup()
  render(<KnowledgePage workspace={1} />)
  fireEvent.click(await screen.findByRole('button', { name: 'Restore' }))
  await screen.findByText(/history of notes\/plan\.md has changed/)
  expect(made(calls, 'POST')).toBe(false)
})

test('a reminder is scoped to the account and space, and a viewer cannot restore', async () => {
  beginSession(12)
  let access = 'write'
  const calls = kb({
    'GET /api/workspaces/1/spaces': () => ({ body: { spaces: [{ ...space(3, 'Team'), access }, space(4, 'Other')] } }),
    [`GET ${S4}/docs`]: { body: { docs: [] } },
    [`DELETE ${S}/docs/notes/plan.md`]: { body: { commit: 'c3' } },
  })
  render(<KnowledgePage workspace={1} />)
  await confirmDelete(await open())
  await screen.findByText(/Deleted notes\/plan\.md/)
  fireEvent.change(screen.getByLabelText('Space'), { target: { value: '4' } })
  await waitFor(() => expect(screen.queryByText(/Deleted notes\/plan\.md/)).toBeNull())
  fireEvent.change(screen.getByLabelText('Space'), { target: { value: '3' } })
  await screen.findByRole('button', { name: 'Restore' })
  cleanup()
  access = 'read'
  render(<KnowledgePage workspace={1} />)
  await screen.findByText(/Deleted notes\/plan\.md/)
  expect(screen.queryByRole('button', { name: 'Restore' })).toBeNull()
  cleanup()
  beginSession(13)
  render(<KnowledgePage workspace={1} />)
  await screen.findByRole('list', { name: 'Documents' })
  expect(screen.queryByText(/Deleted notes\/plan\.md/)).toBeNull()
  expect(made(calls, 'POST')).toBe(false)
})

test('a restore refused after access is removed never opens the document', async () => {
  beginSession(12)
  const calls = kb({
    [`DELETE ${S}/docs/notes/plan.md`]: { body: { commit: 'c3' } },
    [`GET ${S}/history/notes/plan.md`]: { status: 403, body: { error: 'Forbidden' } },
  })
  render(<KnowledgePage workspace={1} />)
  await confirmDelete(await open())
  await screen.findByText(/Deleted notes\/plan\.md/)
  cleanup()
  render(<KnowledgePage workspace={1} />)
  fireEvent.click(await screen.findByRole('button', { name: 'Restore' }))
  await screen.findByText(/Something unexpected happened \(error 403\)/)
  expect(made(calls, 'POST')).toBe(false)
  expect(screen.queryByRole('article', { name: 'notes/plan.md' })).toBeNull()
})

test('a reminder from another workspace is never shown', async () => {
  beginSession(12)
  kb({
    [`DELETE ${S}/docs/notes/plan.md`]: { body: { commit: 'c3' } },
    'GET /api/workspaces/2/spaces': { body: { spaces: [] } },
  })
  const view = render(<KnowledgePage workspace={1} />)
  await confirmDelete(await open())
  await screen.findByText(/Deleted notes\/plan\.md/)
  view.unmount()
  render(<KnowledgePage workspace={2} />)
  await screen.findByText('You have no spaces in this workspace.')
  expect(screen.queryByText(/Deleted notes\/plan\.md/)).toBeNull()
})

test('a workspace admin who leaves and returns can still remove the history of a deleted document', async () => {
  beginSession(12)
  kb({ [`DELETE ${S}/docs/notes/plan.md`]: { body: { commit: 'c3' } } })
  render(<KnowledgePage workspace={1} admin />)
  await confirmDelete(await open())
  await screen.findByRole('button', { name: 'Remove its history…' })
  cleanup()
  render(<KnowledgePage workspace={1} admin />)
  expect(await screen.findByRole('button', { name: 'Remove its history…' })).toBeTruthy()
  cleanup()
  render(<KnowledgePage workspace={1} />)
  await screen.findByRole('button', { name: 'Restore' })
  expect(screen.queryByRole('button', { name: 'Remove its history…' })).toBeNull()
})

test('a restore that finishes after the page is gone does not leave its reminder behind', async () => {
  beginSession(12)
  const held = gate<{ body: unknown }>()
  const calls = kb({
    [`DELETE ${S}/docs/notes/plan.md`]: { body: { commit: 'c3' } },
    [`GET ${S}/history/notes/plan.md`]: {
      body: { commits: [commit('c3', 'delete'), commit('c2', 'update', { version: V1 })] },
    },
    [`POST ${S}/restore/notes/plan.md`]: () => held.answer,
  })
  const view = render(<KnowledgePage workspace={1} />)
  await confirmDelete(await open())
  fireEvent.click(await screen.findByRole('button', { name: 'Restore' }))
  await waitFor(() => expect(made(calls, 'POST')).toBe(true))
  view.unmount()
  held.release({ body: { commit: 'c4' } })
  await delivered(calls, 'POST', `${S}/restore/notes/plan.md`)
  render(<KnowledgePage workspace={1} />)
  await screen.findByRole('list', { name: 'Documents' })
  expect(screen.queryByText(/Deleted notes\/plan\.md/)).toBeNull()
})
