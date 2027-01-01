// @vitest-environment jsdom

import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { afterEach, beforeEach, expect, test } from 'vitest'
import type { Me } from '../api'
import { setBesideHandler } from '../desk/open'
import { documentItem, routePath } from '../router'
import { Shell } from '../shell/Shell'
import { type Call, fakeFetch } from '../test/fakes'
import { Dialog } from '../ui/Dialog'
import { writeState } from '../uiState'
import { Palette } from './Palette'

const me = {
  user: { id: 1, email: 'owner@example.com', name: 'Owner' },
  workspaces: [
    { id: 1, name: 'Home', role: 'admin' as const },
    { id: 4, name: 'Team', role: 'member' as const },
  ],
}

const workspace = me.workspaces[0]

const emptyPage = {
  places: { spaces: [], apps: [], boards: [] },
  docs: [],
  cards: [],
  records: [],
  conversations: [],
  incomplete: false,
}

const doc = (path: string, title: string) => ({
  space_id: 3,
  space_name: 'Ops',
  path,
  title,
  snippet: [{ text: 'match ' }, { text: title, match: true }],
  score: 1,
  match: 'text',
  version: '1',
  commit: 'abc',
})

const found = {
  ...emptyPage,
  places: {
    spaces: [],
    apps: [{ space_id: 3, space_name: 'Ops', app_id: 9, name: 'Expenses' }],
    boards: [],
  },
  docs: [doc('notes/a.md', 'Alpha'), doc('notes/b.md', 'Beta')],
}

function paletteCalls(calls: Call[]) {
  return calls.filter((c) => c.path.startsWith('/api/workspaces/1/search/palette'))
}

function renderPalette() {
  return render(
    <Palette me={me as Me} workspace={workspace} section="conversations" setTheme={() => {}} onClose={() => {}} />,
  )
}

beforeEach(() => {
  window.history.replaceState(null, '', '/w/1/conversations')
  localStorage.clear()
  document.documentElement.removeAttribute('dir')
  setBesideHandler(null)
})

afterEach(() => {
  cleanup()
  setBesideHandler(null)
  document.documentElement.removeAttribute('dir')
})

test('Ctrl+K and ⌘K open the palette, and not while a dialog is open', async () => {
  fakeFetch({
    'GET /api/workspaces/1/spaces': { body: { spaces: [] } },
    'GET /api/workspaces/1/desks/main': { status: 404, body: { error: 'missing' } },
    'GET /api/workspaces/1/conversations': { body: { conversations: [] } },
    'GET /api/workspaces/1/home': { body: { pins: [], widgets: [] } },
  })
  render(<Shell me={me as Me} onLogout={() => {}} />)
  await screen.findByRole('navigation', { name: 'Sections' })
  fireEvent.keyDown(document, { key: 'k', ctrlKey: true })
  expect(screen.getByRole('combobox', { name: 'Search' })).toBeTruthy()
  fireEvent.click(screen.getByRole('button', { name: 'Close' }))
  await waitFor(() => expect(screen.queryByRole('combobox', { name: 'Search' })).toBeNull())

  fireEvent.keyDown(document, { key: 'k', metaKey: true })
  expect(screen.getByRole('combobox', { name: 'Search' })).toBeTruthy()
  fireEvent.click(screen.getByRole('button', { name: 'Close' }))
  await waitFor(() => expect(screen.queryByRole('combobox', { name: 'Search' })).toBeNull())

  cleanup()
  render(
    <>
      <Shell me={me as Me} onLogout={() => {}} />
      <Dialog open title="Hold on" onClose={() => {}}>
        <p>Stay here</p>
      </Dialog>
    </>,
  )
  await screen.findByRole('dialog', { name: 'Hold on' })
  fireEvent.keyDown(document, { key: 'k', ctrlKey: true })
  expect(screen.queryByRole('combobox', { name: 'Search' })).toBeNull()

  const stop = (e: KeyboardEvent) => {
    if (e.key.toLowerCase() === 'k' && (e.ctrlKey || e.metaKey)) e.preventDefault()
  }
  document.addEventListener('keydown', stop, true)
  cleanup()
  render(<Shell me={me as Me} onLogout={() => {}} />)
  await screen.findByRole('navigation', { name: 'Sections' })
  fireEvent.keyDown(document, { key: 'K', ctrlKey: true })
  expect(screen.queryByRole('combobox', { name: 'Search' })).toBeNull()
  document.removeEventListener('keydown', stop, true)

  fireEvent.click(
    within(document.getElementById('ui-shell-sidebar') as HTMLElement).getByRole('button', { name: /Search/ }),
  )
  expect(screen.getByRole('combobox', { name: 'Search' })).toBeTruthy()
})

test('typing asks once after the debounce with the latest text and aborts the previous request', async () => {
  const calls = fakeFetch({
    'GET /api/workspaces/1/spaces': { body: { spaces: [] } },
    'GET /api/workspaces/1/search/palette': () => new Promise(() => {}),
  })
  renderPalette()
  const box = screen.getByRole('combobox', { name: 'Search' })
  fireEvent.change(box, { target: { value: 'a' } })
  await new Promise((resolve) => setTimeout(resolve, 200))
  expect(paletteCalls(calls)).toHaveLength(0)

  fireEvent.change(box, { target: { value: 'al' } })
  fireEvent.change(box, { target: { value: 'alpha' } })
  await waitFor(() => expect(paletteCalls(calls)).toHaveLength(1))
  expect(paletteCalls(calls)[0].path).toContain('q=alpha')

  fireEvent.change(box, { target: { value: 'beta' } })
  await waitFor(() => expect(paletteCalls(calls)[0].signal?.aborted).toBe(true))
  await waitFor(() => expect(paletteCalls(calls)).toHaveLength(2))
  expect(paletteCalls(calls)[1].path).toContain('q=beta')
})

test('a new query and workspace hide the previous results immediately', async () => {
  fakeFetch({
    'GET /api/workspaces/1/spaces': { body: { spaces: [] } },
    'GET /api/workspaces/4/spaces': { body: { spaces: [] } },
    'GET /api/workspaces/1/search/palette': { body: found },
    'GET /api/workspaces/4/search/palette': { body: emptyPage },
  })
  const view = renderPalette()
  const box = screen.getByRole('combobox', { name: 'Search' })
  fireEvent.change(box, { target: { value: 'alpha' } })
  await screen.findByRole('option', { name: /Alpha/ })
  fireEvent.change(box, { target: { value: 'beta' } })
  expect(screen.queryByRole('option', { name: /Alpha/ })).toBeNull()
  fireEvent.change(box, { target: { value: 'alpha' } })
  expect(screen.queryByRole('option', { name: /Alpha/ })).toBeNull()
  await screen.findByRole('option', { name: /Alpha/ })
  view.rerender(
    <Palette
      me={me as Me}
      workspace={me.workspaces[1]}
      section="conversations"
      setTheme={() => {}}
      onClose={() => {}}
    />,
  )
  expect(screen.queryByRole('option', { name: /Alpha/ })).toBeNull()
})

test('results are grouped, ArrowDown and Enter open the result, and Shift+Enter opens beside', async () => {
  fakeFetch({
    'GET /api/workspaces/1/spaces': { body: { spaces: [] } },
    'GET /api/workspaces/1/search/palette': { body: found },
  })
  const opened: string[] = []
  setBesideHandler((path) => opened.push(path))
  renderPalette()
  fireEvent.change(screen.getByRole('combobox', { name: 'Search' }), { target: { value: 'zzqq' } })
  const apps = await screen.findByRole('group', { name: 'Apps' })
  const documents = screen.getByRole('group', { name: 'Documents' })
  expect(within(apps).getByRole('option', { name: /Expenses/ })).toBeTruthy()
  expect(within(documents).getByRole('option', { name: /Alpha/ })).toBeTruthy()
  expect(within(documents).getByRole('option', { name: /Beta/ })).toBeTruthy()

  const box = screen.getByRole('combobox', { name: 'Search' })
  fireEvent.keyDown(box, { key: 'ArrowDown' })
  fireEvent.keyDown(box, { key: 'Enter' })
  expect(window.location.pathname).toBe(
    routePath({ workspace: 1, section: 'knowledge', item: documentItem(3, 'notes/a.md') }),
  )

  cleanup()
  window.history.replaceState(null, '', '/w/1/conversations')
  renderPalette()
  fireEvent.change(screen.getByRole('combobox', { name: 'Search' }), { target: { value: 'zzqq' } })
  const again = await screen.findByRole('combobox', { name: 'Search' })
  await screen.findByRole('option', { name: /Expenses/ })
  fireEvent.keyDown(again, { key: 'Enter', shiftKey: true })
  expect(opened).toEqual([routePath({ workspace: 1, section: 'apps', item: '3-9' })])
  expect(window.location.pathname).toBe('/w/1/conversations')
})

test('without a beside handler the hint omits Shift+Enter and it opens in place', async () => {
  fakeFetch({
    'GET /api/workspaces/1/spaces': { body: { spaces: [] } },
    'GET /api/workspaces/1/search/palette': { body: found },
  })
  renderPalette()
  expect(screen.getByText('↑↓ to move · Enter to open · Esc to close')).toBeTruthy()
  fireEvent.change(screen.getByRole('combobox', { name: 'Search' }), { target: { value: 'zzqq' } })
  await screen.findByRole('option', { name: /Expenses/ })
  fireEvent.keyDown(screen.getByRole('combobox', { name: 'Search' }), { key: 'Enter', shiftKey: true })
  expect(window.location.pathname).toBe(routePath({ workspace: 1, section: 'apps', item: '3-9' }))
})

test('with a beside handler the hint mentions Shift+Enter', () => {
  fakeFetch({ 'GET /api/workspaces/1/spaces': { body: { spaces: [] } } })
  setBesideHandler(() => {})
  renderPalette()
  expect(screen.getByText(/Shift\+Enter to open beside/)).toBeTruthy()
})

test('New conversation posts and navigates', async () => {
  const calls = fakeFetch({
    'GET /api/workspaces/1/spaces': { body: { spaces: [] } },
    'POST /api/workspaces/1/conversations': { status: 201, body: { id: 42, title: '' } },
  })
  renderPalette()
  fireEvent.change(screen.getByRole('combobox', { name: 'Search' }), { target: { value: 'New conversation' } })
  const option = await screen.findByRole('option', { name: 'New conversation' })
  fireEvent.click(option)
  await waitFor(() => expect(window.location.pathname).toBe('/w/1/conversations/42'))
  const post = calls.find((c) => c.method === 'POST' && c.path === '/api/workspaces/1/conversations')
  expect(post?.body).toEqual({ defaults: 'all' })
})

test('repeated selection posts once and a dismissed create cannot navigate', async () => {
  let finish = () => {}
  const pending = new Promise<{ status: number; body: { id: number } }>((resolve) => {
    finish = () => resolve({ status: 201, body: { id: 42 } })
  })
  const calls = fakeFetch({
    'GET /api/workspaces/1/spaces': { body: { spaces: [] } },
    'POST /api/workspaces/1/conversations': () => pending,
  })
  renderPalette()
  fireEvent.change(screen.getByRole('combobox', { name: 'Search' }), { target: { value: 'New conversation' } })
  const option = await screen.findByRole('option', { name: 'New conversation' })
  fireEvent.click(option)
  fireEvent.click(option)
  expect(calls.filter((call) => call.method === 'POST')).toHaveLength(1)
  fireEvent.click(screen.getByRole('button', { name: 'Close' }))
  await act(async () => finish())
  expect(window.location.pathname).toBe('/w/1/conversations')
})

test('the selected theme persists when the palette closes', async () => {
  fakeFetch({
    'GET /api/workspaces/1/spaces': { body: { spaces: [] } },
    'GET /api/workspaces/1/desks/main': { status: 404, body: { error: 'missing' } },
    'GET /api/workspaces/1/conversations': { body: { conversations: [] } },
  })
  render(<Shell me={me as Me} onLogout={() => {}} />)
  await screen.findByRole('navigation', { name: 'Sections' })
  fireEvent.keyDown(document, { key: 'k', ctrlKey: true })
  fireEvent.change(screen.getByRole('combobox', { name: 'Search' }), { target: { value: 'Dark theme' } })
  fireEvent.click(await screen.findByRole('option', { name: 'Dark theme' }))
  await waitFor(() => expect(screen.queryByRole('combobox', { name: 'Search' })).toBeNull())
  expect(document.documentElement.dataset.theme).toBe('dark')
  expect(localStorage.getItem('taskto.theme')).toBe('dark')
})

test('an empty query shows recent items', async () => {
  fakeFetch({ 'GET /api/workspaces/1/spaces': { body: { spaces: [] } } })
  writeState(
    'taskto:palette:1:1',
    JSON.stringify([
      {
        id: 'doc:1:a',
        group: 'documents',
        title: 'Yesterday note',
        detail: 'Private',
        path: '/w/1/knowledge/yesterday',
      },
    ]),
  )
  renderPalette()
  const recent = screen.getByRole('group', { name: 'Recent' })
  fireEvent.click(within(recent).getByRole('option', { name: /Yesterday note/ }))
  expect(window.location.pathname).toBe('/w/1/knowledge/yesterday')
})

test('an error code shows its translated message', async () => {
  fakeFetch({
    'GET /api/workspaces/1/spaces': { body: { spaces: [] } },
    'GET /api/workspaces/1/search/palette': { status: 400, body: { error: 'missing', code: 'not_found' } },
  })
  renderPalette()
  fireEvent.change(screen.getByRole('combobox', { name: 'Search' }), { target: { value: 'zz' } })
  expect((await screen.findByRole('alert')).textContent).toBe(
    'That isn’t there any more: it may have been removed, or you may not have access to it. Go back and choose again.',
  )
})

test('vertical arrows stay vertical when the page is right to left', async () => {
  document.documentElement.setAttribute('dir', 'rtl')
  fakeFetch({
    'GET /api/workspaces/1/spaces': { body: { spaces: [] } },
    'GET /api/workspaces/1/search/palette': {
      body: { ...emptyPage, docs: [doc('notes/a.md', 'Alpha'), doc('notes/b.md', 'Beta')] },
    },
  })
  renderPalette()
  fireEvent.change(screen.getByRole('combobox', { name: 'Search' }), { target: { value: 'zzqq' } })
  const box = await screen.findByRole('combobox', { name: 'Search' })
  await screen.findByRole('option', { name: /Alpha/ })
  const first = box.getAttribute('aria-activedescendant')
  fireEvent.keyDown(box, { key: 'ArrowLeft' })
  fireEvent.keyDown(box, { key: 'ArrowRight' })
  expect(box.getAttribute('aria-activedescendant')).toBe(first)
  fireEvent.keyDown(box, { key: 'ArrowDown' })
  expect(box.getAttribute('aria-activedescendant')).not.toBe(first)
  expect(document.getElementById(box.getAttribute('aria-activedescendant') ?? '')?.textContent).toContain('Beta')
})

test('a personal space matches its translated label', async () => {
  fakeFetch({
    'GET /api/workspaces/1/spaces': {
      body: {
        spaces: [
          {
            id: 2,
            workspace_id: 1,
            kind: 'private',
            name: 'Owner',
            archived_at: null,
            created_at: '2026-01-01T00:00:00Z',
            offline_downloads: true,
            access: 'write',
          },
        ],
      },
    },
    'GET /api/workspaces/1/search/palette': { body: emptyPage },
  })
  renderPalette()
  fireEvent.change(screen.getByRole('combobox', { name: 'Search' }), { target: { value: 'personal' } })
  const spaces = await screen.findByRole('group', { name: 'Spaces' })
  expect(within(spaces).getByRole('option', { name: 'Personal' })).toBeTruthy()
})

test('two documents with the same title are told apart by their path', async () => {
  fakeFetch({
    'GET /api/workspaces/1/spaces': { body: { spaces: [] } },
    'GET /api/workspaces/1/search/palette': {
      body: {
        ...emptyPage,
        docs: [doc('notes/launch-a.md', 'Launch plan'), doc('archive/launch-b.md', 'Launch plan')],
      },
    },
  })
  renderPalette()
  fireEvent.change(screen.getByRole('combobox', { name: 'Search' }), { target: { value: 'launch' } })
  const options = await screen.findAllByRole('option', { name: /Launch plan/ })
  expect(options).toHaveLength(2)
  expect(options[0].textContent).toContain('notes/launch-a.md in Ops')
  expect(options[1].textContent).toContain('archive/launch-b.md in Ops')
})

test('a document that has no title is not named twice', async () => {
  fakeFetch({
    'GET /api/workspaces/1/spaces': { body: { spaces: [] } },
    'GET /api/workspaces/1/search/palette': {
      body: { ...emptyPage, docs: [doc('notes/plain.md', '')] },
    },
  })
  renderPalette()
  fireEvent.change(screen.getByRole('combobox', { name: 'Search' }), { target: { value: 'plain' } })
  const option = await screen.findByRole('option', { name: /notes\/plain\.md/ })
  expect(option.querySelector('.palette-option-title')?.textContent).toBe('notes/plain.md')
  expect(option.querySelector('.palette-option-detail')?.textContent).toBe('Ops')
})

test('the palette has no band above its search field: its close button sits in the field', async () => {
  fakeFetch({ 'GET /api/workspaces/1/spaces': { body: { spaces: [] } } })
  renderPalette()
  const dialog = document.querySelector('dialog')
  expect(dialog?.getAttribute('data-bare')).toBe('')
})

test('a whiteboard is named without its suffix, with the whiteboard icon, and its real path stays in the detail', async () => {
  fakeFetch({
    'GET /api/workspaces/1/spaces': { body: { spaces: [] } },
    'GET /api/workspaces/1/search/palette': {
      body: {
        ...emptyPage,
        docs: [
          doc('planning/Launch planning.whiteboard.json', 'Launch planning.whiteboard'),
          doc('notes/launch.md', 'Launch notes'),
        ],
      },
    },
  })
  renderPalette()
  fireEvent.change(screen.getByRole('combobox', { name: 'Search' }), { target: { value: 'launch' } })
  const board = await screen.findByRole('option', { name: /Launch planning/ })
  expect(board.querySelector('.palette-option-title')?.textContent).toBe('Launch planning')
  expect(board.querySelector('.palette-option-detail')?.textContent).toBe(
    'planning/Launch planning.whiteboard.json in Ops',
  )
  const notes = await screen.findByRole('option', { name: /Launch notes/ })
  const icon = (el: HTMLElement) => el.querySelector('.ui-icon path')?.getAttribute('d')
  expect(icon(board)).toBe('M3 4h18v12H3zM12 16v2M8 21l4-3 4 3M7 12c1.5-5 3-5 4-2s2.5 2 6-2')
  expect(icon(notes)).not.toBe(icon(board))
})
