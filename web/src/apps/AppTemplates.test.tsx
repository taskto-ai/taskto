// @vitest-environment jsdom

import { readFileSync } from 'node:fs'
import { join } from 'node:path'
import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'
import surface from '../../../internal/apps/testdata/expenses.surface.json'
import { setPreferences } from '../i18n'
import { parseRoute, usePath } from '../router'
import { beginSession, endSession } from '../session'
import { fakeFetch } from '../test/fakes'
import { AppsPage } from './AppsPage'

const privateSpace = { id: 2, workspace_id: 1, kind: 'private', name: 'Private', archived_at: null, access: 'write' }
const teamSpace = {
  id: 3,
  workspace_id: 1,
  kind: 'shared',
  name: 'Team',
  archived_at: null,
  role: 'editor',
  access: 'write',
}
const readOnly = {
  id: 4,
  workspace_id: 1,
  kind: 'shared',
  name: 'Reading room',
  archived_at: null,
  role: 'viewer',
  access: 'read',
}
const spaces = { spaces: [privateSpace, teamSpace, readOnly] }

const everything = {
  roles: ['builder', 'publisher', 'user', 'data_manager', 'reader'],
  restricted: false,
  view: true,
  design: true,
  publish: true,
  submit: true,
  manage_roles: true,
  read_records: 'all',
  modify_records: 'all',
}
const needs = { definition_version: 2, requires: ['component.Column', 'component.Text'] }
const draftDefinition = {
  ...needs,
  collection: { fields: [{ name: 'description', type: 'string' }] },
  actions: { add_expense: { kind: 'insert' } },
}
const app = (over: Record<string, unknown> = {}) => ({
  id: 9,
  space_id: 2,
  name: 'Expense tracker',
  archived_at: null,
  version: 1,
  rows: 0,
  access: everything,
  live: null,
  unpublished_changes: true,
  draft: draftDefinition,
  ...over,
})

const templates = [
  {
    id: 'equipment-checkout',
    version: 1,
    name: 'Equipment checkout',
    description: 'Scan an item’s tag.',
    recommended_space: 'shared',
    needs_board: false,
    captures: ['barcode'],
    roles: { installer: ['builder', 'publisher', 'data_manager'], members: ['user'] },
    widgets: ['Equipment'],
  },
  {
    id: 'expense-tracker',
    version: 1,
    name: 'Expense tracker',
    description: 'Record what you spend.',
    recommended_space: 'private',
    needs_board: false,
    captures: ['attachment'],
    roles: { installer: ['builder', 'publisher', 'user'], members: ['user'] },
    widgets: ['Expenses'],
  },
  {
    id: 'inspection',
    version: 1,
    name: 'Inspection',
    description: 'Walk a site.',
    recommended_space: 'shared',
    needs_board: true,
    captures: ['location', 'signature'],
    widgets: ['Inspections'],
  },
  {
    id: 'invoicing',
    version: 1,
    name: 'Invoicing',
    description: 'Keep your invoices.',
    recommended_space: 'private',
    needs_board: false,
    captures: [],
    widgets: ['Invoices'],
  },
]

const boards = (space: number, names: string[]) => ({
  body: {
    boards: names.map((name, i) => ({
      id: space * 10 + i,
      space_id: space,
      kind: i === 0 && space === 2 ? 'personal' : 'team',
      name,
      archived_at: null,
      version: 1,
    })),
  },
})

function Routed() {
  const route = parseRoute(usePath())
  return route ? <AppsPage workspace={route.workspace} open={route.item} /> : null
}

beforeEach(() => window.history.replaceState(null, '', '/w/1/apps'))
afterEach(async () => {
  cleanup()
  vi.unstubAllGlobals()
  await setPreferences({ user: 'en', workspace: null })
})

const base = {
  'GET /api/workspaces/1/spaces': { body: spaces },
  'GET /api/workspaces/1/app-templates': { body: { templates } },
  'GET /api/workspaces/1/app-gallery': { body: { apps: [], status: 'off', expires_at: null } },
}

test('the Apps page starts from a template, listing each with what it needs', async () => {
  fakeFetch({ ...base, 'GET /api/workspaces/1/spaces/2/apps?archived=true': { body: { apps: [] } } })
  render(<Routed />)
  fireEvent.click(await screen.findByRole('link', { name: 'Start from a template' }))
  await screen.findByRole('heading', { name: 'Start from a template', level: 1 })
  const ways = await screen.findAllByRole('button', { name: /^Use the template/ })
  expect(ways.map((b) => b.getAttribute('aria-label'))).toEqual([
    'Use the template Equipment checkout',
    'Use the template Expense tracker',
    'Use the template Inspection',
    'Use the template Invoicing',
  ])
  expect(ways.every((b) => !b.className.includes('ui-button-primary'))).toBe(true)
  const inspection = screen.getByRole('button', { name: 'Use the template Inspection' }).closest('li') as HTMLElement
  expect(within(inspection).getByText(/Needs a board of yours/)).toBeTruthy()
  expect(within(inspection).getByText('Uses your phone for: your position, a signature pad.')).toBeTruthy()
  const expense = screen.getByRole('button', { name: 'Use the template Expense tracker' }).closest('li') as HTMLElement
  expect(within(expense).getByText('Uses your phone for: the camera.')).toBeTruthy()
  expect(within(expense).queryByText(/Needs a board/)).toBeNull()
})

test('installs into the private space by default and opens the draft with its audience and publish', async () => {
  let installed = false
  const calls = fakeFetch({
    ...base,
    'POST /api/workspaces/1/spaces/2/app-templates/expense-tracker/install': () => {
      installed = true
      return { status: 201, body: app({ origin: 'template:expense-tracker@2' }) }
    },
    'GET /api/workspaces/1/spaces/2/apps/9': () => ({
      body: installed ? app({ origin: 'template:expense-tracker@2' }) : app({ id: 0 }),
    }),
    'POST /api/workspaces/1/spaces/2/apps/9/preview': { body: { messages: surface, rows: [] } },
    'POST /api/workspaces/1/spaces/2/apps/9/publish': {
      body: app({
        live: { ...needs, number: 1, published_at: 'x', published_by: null, live: true },
        unpublished_changes: false,
      }),
    },
  })
  window.history.replaceState(null, '', '/w/1/apps/templates')
  render(<Routed />)
  fireEvent.click(await screen.findByRole('button', { name: 'Use the template Expense tracker' }))
  const form = await screen.findByRole('dialog', { name: 'Use the template Expense tracker' })
  expect((within(form).getByLabelText('In my private space') as HTMLInputElement).checked).toBe(true)
  expect(within(form).queryByLabelText('Board for the cards it makes')).toBeNull()
  expect((within(form).getByLabelText('Name') as HTMLInputElement).value).toBe('Expense tracker')
  fireEvent.click(within(form).getByRole('button', { name: 'Install as a draft' }))

  await waitFor(() => expect(window.location.pathname).toBe('/w/1/apps/installed-2-9'))
  expect(calls.find((c) => c.method === 'POST')?.body).toEqual({ name: 'Expense tracker' })
  await screen.findByRole('heading', { name: 'Expense tracker', level: 1 })
  expect(screen.getByText(/This is a draft: nothing is live yet/)).toBeTruthy()
  expect(screen.queryByText(/Origin:/)).toBeNull()
  const panel = await screen.findByRole('region', { name: 'Publish' })
  expect(within(panel).getByText('Only you: it is in your private space.')).toBeTruthy()
  fireEvent.click(within(panel).getByRole('button', { name: 'Publish' }))
  await within(panel).findByText(/Published as release 1/)
})

const install = async () => {
  window.history.replaceState(null, '', '/w/1/apps/templates')
  fakeFetch(base)
  render(<Routed />)
  fireEvent.click(await screen.findByRole('button', { name: 'Use the template Expense tracker' }))
  return screen.findByRole('dialog', { name: 'Use the template Expense tracker' })
}

const pointer = (coarse: boolean) =>
  vi.stubGlobal('matchMedia', (query: string) => ({
    matches: coarse && query === '(pointer: coarse)',
    media: query,
    addEventListener: () => undefined,
    removeEventListener: () => undefined,
  }))

test('the install dialog puts the cursor in the name where there is a keyboard', async () => {
  pointer(false)
  const form = await install()
  expect(document.activeElement).toBe(within(form).getByLabelText('Name'))
})

test('on a touch screen the install dialog leaves the name alone, so the keyboard stays down', async () => {
  pointer(true)
  const form = await install()
  expect(document.activeElement).toBe(form)
  expect(document.activeElement).not.toBe(within(form).getByLabelText('Name'))
})

test('on a touch screen the busy install dialog, reopened by the browser, never gives the name the focus', async () => {
  pointer(true)
  fakeFetch({
    ...base,
    'POST /api/workspaces/1/spaces/2/app-templates/expense-tracker/install': () => new Promise(() => {}),
  })
  window.history.replaceState(null, '', '/w/1/apps/templates')
  render(<Routed />)
  fireEvent.click(await screen.findByRole('button', { name: 'Use the template Expense tracker' }))
  const form = await screen.findByRole('dialog', { name: 'Use the template Expense tracker' })
  fireEvent.click(within(form).getByRole('button', { name: 'Install as a draft' }))
  await within(form).findByRole('button', { name: 'Cancel' })
  const taken: string[] = []
  const watch = (e: FocusEvent) => taken.push((e.target as HTMLElement).tagName)
  document.addEventListener('focusin', watch, true)
  try {
    await act(async () => {
      ;(form as HTMLDialogElement).close()
      await new Promise((r) => setTimeout(r))
    })
    expect((form as HTMLDialogElement).open).toBe(true)
    expect(document.activeElement).toBe(form)
    expect(taken).not.toContain('INPUT')
    expect(form.querySelector('[inert]')).toBeNull()
  } finally {
    document.removeEventListener('focusin', watch, true)
  }
})

test('the name of an app is not offered for autofill', async () => {
  pointer(false)
  const form = await install()
  expect(within(form).getByLabelText('Name').getAttribute('autocomplete')).toBe('off')
})

test('once published, the install page shows the live app and no longer offers to publish', async () => {
  let published = false
  const live = { ...needs, number: 1, published_at: 'x', published_by: null, live: true }
  const calls = fakeFetch({
    ...base,
    'GET /api/workspaces/1/spaces/2/apps/9': () => ({
      body: published ? app({ live, unpublished_changes: false }) : app(),
    }),
    'POST /api/workspaces/1/spaces/2/apps/9/preview': { body: { messages: surface, rows: [] } },
    'GET /api/workspaces/1/spaces/2/apps/9/surface?release=1': { body: surface },
    'POST /api/workspaces/1/spaces/2/apps/9/publish': () => {
      published = true
      return { body: app({ live, unpublished_changes: false }) }
    },
  })
  window.history.replaceState(null, '', '/w/1/apps/installed-2-9')
  render(<Routed />)
  await screen.findByText('Preview · sample data')
  const panel = await screen.findByRole('region', { name: 'Publish' })
  fireEvent.click(within(panel).getByRole('button', { name: 'Publish' }))
  await within(panel).findByText(/Published as release 1/)

  await screen.findByText('Live · release 1')
  expect(screen.queryByText('Preview · sample data')).toBeNull()
  expect(screen.getByText(/Nothing is unpublished: the draft is the live release/)).toBeTruthy()
  expect(screen.queryByText(/This app is live/)).toBeNull()
  expect(screen.queryByRole('button', { name: 'Preview the draft' })).toBeNull()
  expect(within(panel).queryByRole('button', { name: /ublish/ })).toBeNull()
  await waitFor(() =>
    expect(calls.some((c) => c.path === '/api/workspaces/1/spaces/2/apps/9/surface?release=1')).toBe(true),
  )
  expect(screen.getByRole('link', { name: 'Open Expense tracker in Apps' }).getAttribute('href')).toBe('/w/1/apps/2-9')
})

test('a live app with changes not yet published is described by one note about what is live', async () => {
  const live = { ...needs, number: 1, published_at: 'x', published_by: null, live: true }
  fakeFetch({
    ...base,
    'GET /api/workspaces/1/spaces/2/apps/9': { body: app({ live, unpublished_changes: true }) },
    'POST /api/workspaces/1/spaces/2/apps/9/preview': { body: { messages: surface, rows: [] } },
    'GET /api/workspaces/1/spaces/2/apps/9/surface?release=1': { body: surface },
  })
  window.history.replaceState(null, '', '/w/1/apps/installed-2-9')
  render(<Routed />)
  await screen.findByText('Preview · sample data')
  expect(screen.queryByText(/This app is live/)).toBeNull()
  fireEvent.click(screen.getByRole('button', { name: 'Back to the live release' }))
  await screen.findByText('Live · release 1')
  expect(screen.queryByText(/This app is live/)).toBeNull()
  expect(screen.queryByText(/Nothing is unpublished/)).toBeNull()
  expect(screen.getByText(/You are still on the live release, and its buttons change real data/)).toBeTruthy()
})

test('a template that makes cards needs a board the person may write: only those are offered', async () => {
  let refuse = true
  const calls = fakeFetch({
    ...base,
    'GET /api/workspaces/1/spaces/2/boards': boards(2, ['Personal']),
    'GET /api/workspaces/1/spaces/3/boards': boards(3, ['Repairs']),
    'GET /api/workspaces/1/spaces/4/boards': boards(4, ['Secret plans']),
    'POST /api/workspaces/1/spaces/2/app-templates/inspection/install': (call) => {
      if (refuse) {
        refuse = false
        return { status: 400, body: { code: 'app_effect_target', error: 'x', params: { space_id: 3 } } }
      }
      expect((call.body as { board: unknown }).board).toEqual({ space_id: 3, board_id: 30 })
      return { status: 201, body: app({ id: 12, name: 'Inspection' }) }
    },
    'GET /api/workspaces/1/spaces/2/apps/12': { body: app({ id: 12, name: 'Inspection' }) },
    'POST /api/workspaces/1/spaces/2/apps/12/preview': { body: { messages: surface, rows: [] } },
  })
  window.history.replaceState(null, '', '/w/1/apps/templates')
  render(<Routed />)
  fireEvent.click(await screen.findByRole('button', { name: 'Use the template Inspection' }))
  const form = await screen.findByRole('dialog', { name: 'Use the template Inspection' })
  const install = within(form).getByRole('button', { name: 'Install as a draft' }) as HTMLButtonElement
  const board = (await within(form).findByLabelText('Board for the cards it makes')) as HTMLSelectElement
  await waitFor(() => expect(board.options.length).toBe(3))
  expect([...board.options].map((o) => o.textContent)).toEqual([
    'Choose a board…',
    'Personal · Private',
    'Repairs · Team',
  ])
  expect(calls.some((c) => c.path.includes('/spaces/4/boards'))).toBe(false)
  expect(install.disabled).toBe(true)
  fireEvent.change(board, { target: { value: '3:30' } })
  expect(install.disabled).toBe(false)
  fireEvent.click(install)
  await within(form).findByText(/targets a space or board you can’t write to/)
  expect(window.location.pathname).toBe('/w/1/apps/templates')
  fireEvent.click(install)
  await waitFor(() => expect(window.location.pathname).toBe('/w/1/apps/installed-2-12'))
})

test('a shared space is chosen explicitly, and says which roles the install gives', async () => {
  const calls = fakeFetch({
    ...base,
    'POST /api/workspaces/1/spaces/3/app-templates/equipment-checkout/install': {
      status: 201,
      body: app({ id: 5, space_id: 3 }),
    },
    'GET /api/workspaces/1/spaces/3/apps/5': {
      body: app({
        id: 5,
        space_id: 3,
        access: { ...everything, restricted: true, roles: ['builder', 'publisher', 'data_manager'] },
      }),
    },
    'GET /api/workspaces/1/spaces/3/apps/5/roles': {
      body: {
        grants: [
          { user_id: 7, roles: ['builder', 'publisher', 'data_manager'] },
          { user_id: null, roles: ['user'] },
        ],
      },
    },
    'GET /api/workspaces/1/spaces/3/members': {
      body: { members: [{ id: 7, email: 'ann@example.com', name: 'Ann', role: 'editor', added_at: 'x' }] },
    },
    'POST /api/workspaces/1/spaces/3/apps/5/preview': { body: { messages: surface, rows: [] } },
  })
  window.history.replaceState(null, '', '/w/1/apps/templates')
  render(<Routed />)
  fireEvent.click(await screen.findByRole('button', { name: 'Use the template Equipment checkout' }))
  const form = await screen.findByRole('dialog', { name: 'Use the template Equipment checkout' })
  expect((within(form).getByLabelText('In my private space') as HTMLInputElement).checked).toBe(true)
  expect(within(form).getByText(/made for a team in a shared space/)).toBeTruthy()
  fireEvent.click(within(form).getByLabelText('In a shared space'))
  fireEvent.change(within(form).getByLabelText('Shared space'), { target: { value: '3' } })
  expect(
    within(form).getByText(
      'In a shared space, you get these roles: Builder, Publisher, Data manager. Everyone else in the space gets: User.',
    ),
  ).toBeTruthy()
  fireEvent.click(within(form).getByRole('button', { name: 'Install as a draft' }))
  await waitFor(() => expect(window.location.pathname).toBe('/w/1/apps/installed-3-5'))
  expect(calls.find((c) => c.method === 'POST')?.body).toEqual({ name: 'Equipment checkout' })
  const panel = await screen.findByRole('region', { name: 'Publish' })
  await within(panel).findByText('Ann: Builder, Publisher, Data manager')
  expect(within(panel).getByText('Everyone else: User')).toBeTruthy()
})

test('a draft with no board chosen asks for one and can’t be published until it has one', async () => {
  let needsBoard = true
  const calls = fakeFetch({
    ...base,
    'GET /api/workspaces/1/spaces/2/boards': boards(2, ['Personal']),
    'GET /api/workspaces/1/spaces/3/boards': boards(3, ['Repairs']),
    'GET /api/workspaces/1/spaces/4/boards': boards(4, ['Secret plans']),
    'GET /api/workspaces/1/spaces/2/apps/9': () => ({
      body: app({ needs_board: needsBoard, version: needsBoard ? 1 : 2 }),
    }),
    'POST /api/workspaces/1/spaces/2/apps/9/preview': { body: { messages: surface, rows: [] } },
    'POST /api/workspaces/1/spaces/2/apps/9/effect-board': () => {
      needsBoard = false
      return { body: app({ version: 2 }) }
    },
  })
  window.history.replaceState(null, '', '/w/1/apps/installed-2-9')
  render(<Routed />)
  const chooser = await screen.findByRole('form', { name: 'Board for the cards it makes' })
  expect(within(chooser).getByText(/none is chosen yet/)).toBeTruthy()
  const panel = await screen.findByRole('region', { name: 'Publish' })
  expect(within(panel).getByText(/can’t be published until then/)).toBeTruthy()
  expect(within(panel).queryByRole('button', { name: /ublish/ })).toBeNull()
  const select = (await within(chooser).findByLabelText('Board for the cards it makes')) as HTMLSelectElement
  await waitFor(() => expect(select.options.length).toBe(3))
  const use = within(chooser).getByRole('button', { name: 'Use this board' }) as HTMLButtonElement
  expect(use.disabled).toBe(true)
  fireEvent.change(select, { target: { value: '3:30' } })
  fireEvent.click(use)
  await waitFor(() => expect(screen.queryByRole('form', { name: 'Board for the cards it makes' })).toBeNull())
  expect(calls.find((c) => c.path.endsWith('/effect-board'))?.body).toEqual({ version: 1, space_id: 3, board_id: 30 })
  await within(await screen.findByRole('region', { name: 'Publish' })).findByRole('button', { name: 'Publish' })
})

test('duplicating an app copies the definition into a space the person picks, private by default', async () => {
  const source = app({
    id: 1,
    name: 'Expenses',
    live: { ...needs, number: 1, published_at: 'x', published_by: null, live: true },
    unpublished_changes: false,
  })
  const calls = fakeFetch({
    ...base,
    'GET /api/workspaces/1/spaces/2/apps?archived=true': { body: { apps: [] } },
    'GET /api/workspaces/1/spaces/3/apps?archived=true': { body: { apps: [{ ...source, space_id: 3 }] } },
    'GET /api/workspaces/1/spaces/4/apps?archived=true': { body: { apps: [] } },
    'POST /api/workspaces/1/spaces/3/apps/1/duplicate': {
      status: 201,
      body: app({ id: 20, space_id: 2, name: 'Copy of Expenses' }),
    },
    'GET /api/workspaces/1/spaces/2/apps/20': { body: app({ id: 20, name: 'Copy of Expenses', needs_board: true }) },
    'POST /api/workspaces/1/spaces/2/apps/20/preview': { body: { messages: surface, rows: [] } },
  })
  render(<Routed />)
  const team = await screen.findByRole('region', { name: 'Team' })
  fireEvent.click(await within(team).findByRole('button', { name: 'More actions for Expenses' }))
  fireEvent.click(within(team).getByRole('menuitem', { name: 'Duplicate as template' }))
  const form = await screen.findByRole('dialog', { name: 'Duplicate Expenses' })
  expect(within(form).getByText(/no records, photos, history or roles come with it/)).toBeTruthy()
  expect((within(form).getByLabelText('Name') as HTMLInputElement).value).toBe('Copy of Expenses')
  const to = within(form).getByLabelText('Put the copy in') as HTMLSelectElement
  expect([...to.options].map((o) => o.textContent)).toEqual(['Team', 'Private'])
  expect(to.value).toBe('2')
  fireEvent.click(within(form).getByRole('button', { name: 'Make the copy' }))
  await waitFor(() => expect(window.location.pathname).toBe('/w/1/apps/installed-2-20'))
  expect(calls.find((c) => c.path.endsWith('/duplicate'))?.body).toEqual({ name: 'Copy of Expenses', space_id: 2 })
  await screen.findByRole('form', { name: 'Board for the cards it makes' })
})

test('the templates are in Portuguese too', async () => {
  await setPreferences({ user: 'pt-BR', workspace: null })
  fakeFetch({ ...base, 'GET /api/workspaces/1/spaces/2/apps?archived=true': { body: { apps: [] } } })
  window.history.replaceState(null, '', '/w/1/apps/templates')
  render(<Routed />)
  expect(await screen.findByText('Controle de despesas')).toBeTruthy()
  expect(screen.getByText('Retirada de equipamentos')).toBeTruthy()
  expect(screen.getByText('Inspeção')).toBeTruthy()
  expect(screen.getByText('Faturamento')).toBeTruthy()
})

test('the apps screens lay out with logical properties, in the screens layer', () => {
  const css = readFileSync(join(process.cwd(), 'src/apps/Apps.css'), 'utf8')
  const code = css.replace(/\/\*[\s\S]*?\*\//g, '')
  expect(code.trim().startsWith('@layer screens {')).toBe(true)
  expect(code.match(/@layer/g)).toHaveLength(1)
  expect(code).toMatch(/\.apps-stack,[^{]*\{\s*grid-template-columns: minmax\(0, 1fr\);/)
  expect(code).not.toMatch(
    /(margin|padding)-(left|right)|\b(left|right):|text-align: (left|right)|border-(left|right)|\bwidth:|max-width:|\bheight:/,
  )
})

test('an install that answers after the page went opens nothing', async () => {
  let answer: () => void = () => {}
  fakeFetch({
    ...base,
    'POST /api/workspaces/1/spaces/2/app-templates/expense-tracker/install': () =>
      new Promise((done) => {
        answer = () => done({ status: 201, body: app() })
      }),
  })
  window.history.replaceState(null, '', '/w/1/apps/templates')
  const { unmount } = render(<Routed />)
  fireEvent.click(await screen.findByRole('button', { name: 'Use the template Expense tracker' }))
  const form = await screen.findByRole('dialog', { name: 'Use the template Expense tracker' })
  fireEvent.click(within(form).getByRole('button', { name: 'Install as a draft' }))
  unmount()
  await act(async () => answer())
  expect(window.location.pathname).toBe('/w/1/apps/templates')
})

test('a copy that answers after its session ended opens nothing', async () => {
  const source = app({ id: 1, name: 'Expenses' })
  let answer: () => void = () => {}
  fakeFetch({
    ...base,
    'GET /api/workspaces/1/spaces/2/apps?archived=true': { body: { apps: [] } },
    'GET /api/workspaces/1/spaces/3/apps?archived=true': { body: { apps: [{ ...source, space_id: 3 }] } },
    'GET /api/workspaces/1/spaces/4/apps?archived=true': { body: { apps: [] } },
    'POST /api/workspaces/1/spaces/3/apps/1/duplicate': () =>
      new Promise((done) => {
        answer = () => done({ status: 201, body: app({ id: 20, space_id: 2, name: 'Copy of Expenses' }) })
      }),
  })
  beginSession(1)
  render(<Routed />)
  const team = await screen.findByRole('region', { name: 'Team' })
  fireEvent.click(await within(team).findByRole('button', { name: 'More actions for Expenses' }))
  fireEvent.click(within(team).getByRole('menuitem', { name: 'Duplicate as template' }))
  const form = await screen.findByRole('dialog', { name: 'Duplicate Expenses' })
  fireEvent.click(within(form).getByRole('button', { name: 'Make the copy' }))
  endSession()
  await act(async () => answer())
  expect(window.location.pathname).toBe('/w/1/apps')
})

test('a copy that answers after the page went opens nothing', async () => {
  const source = app({ id: 1, name: 'Expenses' })
  let answer: () => void = () => {}
  fakeFetch({
    ...base,
    'GET /api/workspaces/1/spaces/2/apps?archived=true': { body: { apps: [] } },
    'GET /api/workspaces/1/spaces/3/apps?archived=true': { body: { apps: [{ ...source, space_id: 3 }] } },
    'GET /api/workspaces/1/spaces/4/apps?archived=true': { body: { apps: [] } },
    'POST /api/workspaces/1/spaces/3/apps/1/duplicate': () =>
      new Promise((done) => {
        answer = () => done({ status: 201, body: app({ id: 20, space_id: 2, name: 'Copy of Expenses' }) })
      }),
  })
  const { unmount } = render(<Routed />)
  const team = await screen.findByRole('region', { name: 'Team' })
  fireEvent.click(await within(team).findByRole('button', { name: 'More actions for Expenses' }))
  fireEvent.click(within(team).getByRole('menuitem', { name: 'Duplicate as template' }))
  const form = await screen.findByRole('dialog', { name: 'Duplicate Expenses' })
  fireEvent.click(within(form).getByRole('button', { name: 'Make the copy' }))
  unmount()
  await act(async () => answer())
  expect(window.location.pathname).toBe('/w/1/apps')
})

test('an install whose session changed while it waited leaves its button ready, and opens nothing', async () => {
  let answer: () => void = () => {}
  fakeFetch({
    ...base,
    'POST /api/workspaces/1/spaces/2/app-templates/expense-tracker/install': () =>
      new Promise((done) => {
        answer = () => done({ status: 201, body: app() })
      }),
  })
  window.history.replaceState(null, '', '/w/1/apps/templates')
  beginSession(1)
  render(<Routed />)
  fireEvent.click(await screen.findByRole('button', { name: 'Use the template Expense tracker' }))
  const form = await screen.findByRole('dialog', { name: 'Use the template Expense tracker' })
  fireEvent.click(within(form).getByRole('button', { name: 'Install as a draft' }))
  endSession()
  beginSession(1)
  await act(async () => answer())
  await waitFor(() =>
    expect(within(form).getByRole('button', { name: 'Install as a draft' }).getAttribute('aria-busy')).toBeNull(),
  )
  expect(window.location.pathname).toBe('/w/1/apps/templates')
})

test('a gallery app installs as a draft and opens the builder', async () => {
  const galleryApp = { ...templates[1], id: 'gallery-expenses', name: 'Gallery expenses' }
  let installed = false
  fakeFetch({
    ...base,
    'GET /api/workspaces/1/app-gallery': {
      body: { apps: [galleryApp], status: 'ok', expires_at: '2099-01-01T00:00:00Z' },
    },
    'GET /api/workspaces/1/spaces/2/apps?archived=true': { body: { apps: [] } },
    'POST /api/workspaces/1/spaces/2/app-gallery/gallery-expenses/install': () => {
      installed = true
      return { body: app({ origin: 'gallery:gallery-expenses@1' }) }
    },
    'GET /api/workspaces/1/spaces/2/apps/9': { body: app({ origin: 'gallery:gallery-expenses@1' }) },
  })
  render(<Routed />)
  fireEvent.click(await screen.findByRole('link', { name: 'Start from a template' }))
  fireEvent.click(await screen.findByRole('button', { name: 'Use the template Gallery expenses' }))
  fireEvent.click(screen.getByRole('button', { name: 'Install as a draft' }))
  await waitFor(() => expect(installed).toBe(true))
  expect(await screen.findByRole('button', { name: 'Adapt to my business' })).toBeTruthy()
})

test('loaded templates stay available while the gallery is loading', async () => {
  let finishGallery = () => {}
  fakeFetch({
    ...base,
    'GET /api/workspaces/1/app-gallery': () =>
      new Promise((done) => {
        finishGallery = () => done({ body: { apps: [], status: 'off', expires_at: null } })
      }),
  })
  window.history.replaceState(null, '', '/w/1/apps/templates')
  render(<Routed />)
  expect(await screen.findByRole('button', { name: 'Use the template Expense tracker' })).toBeTruthy()
  expect(screen.getByRole('status').textContent).toContain('Loading')
  await act(async () => finishGallery())
  expect(screen.queryByRole('status')).toBeNull()
})

test('a person who can only use a live app is told once that it is live', async () => {
  const live = { ...needs, number: 1, published_at: 'x', published_by: null, live: true }
  const reader = { ...everything, roles: ['user'], design: false, publish: false, manage_roles: false }
  fakeFetch({
    ...base,
    'GET /api/workspaces/1/spaces/2/apps/9': { body: app({ live, unpublished_changes: false, access: reader }) },
  })
  window.history.replaceState(null, '', '/w/1/apps/installed-2-9')
  render(<Routed />)
  await screen.findByText(/You can’t review this app’s draft/)
  expect(screen.getAllByText(/This app is live/)).toHaveLength(1)
})

test('a builder on the live release with changes not yet published reads one stage note about it', async () => {
  const live = { ...needs, number: 1, published_at: 'x', published_by: null, live: true }
  fakeFetch({
    ...base,
    'GET /api/workspaces/1/spaces/2/apps/9': { body: app({ live, unpublished_changes: true }) },
    'POST /api/workspaces/1/spaces/2/apps/9/preview': { body: { messages: surface, rows: [] } },
    'GET /api/workspaces/1/spaces/2/apps/9/surface?release=1': { body: surface },
  })
  window.history.replaceState(null, '', '/w/1/apps/installed-2-9')
  const { container } = render(<Routed />)
  await screen.findByText('Preview · sample data')
  fireEvent.click(screen.getByRole('button', { name: 'Back to the live release' }))
  await screen.findByText('Live · release 1')
  const notes = container.querySelectorAll('[data-stage="live"] .apps-note')
  expect([...notes].map((n) => n.textContent)).toEqual([
    'A new draft is ready. You are still on the live release, and its buttons change real data; preview the draft when you are done here.',
  ])
})

test('a person who can only use an app that was taken offline is not told to open it', async () => {
  const live = { ...needs, number: 1, published_at: 'x', published_by: null, live: true }
  const reader = { ...everything, roles: ['user'], design: false, publish: false, manage_roles: false }
  fakeFetch({
    ...base,
    'GET /api/workspaces/1/spaces/2/apps/9': {
      body: app({ live, unpublished_changes: false, access: reader, archived_at: '2026-12-01T10:00:00Z' }),
    },
  })
  window.history.replaceState(null, '', '/w/1/apps/installed-2-9')
  render(<Routed />)
  await screen.findByText(/You can’t review this app’s draft/)
  expect(screen.queryByText(/This app is live/)).toBeNull()
})
