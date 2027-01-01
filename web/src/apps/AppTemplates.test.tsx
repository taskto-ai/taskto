// @vitest-environment jsdom

import { readFileSync } from 'node:fs'
import { join } from 'node:path'
import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'
import surface from '../../../internal/apps/testdata/expenses.surface.json'
import { setPreferences } from '../i18n'
import { rememberLogin } from '../offline/pendingSignOut'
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
  fireEvent.click(await screen.findByRole('link', { name: 'Templates' }))
  await screen.findByRole('heading', { name: 'Start from a template', level: 1 })
  const ways = await screen.findAllByRole('button', { name: /^Use this template/ })
  expect(ways.map((b) => b.getAttribute('aria-label'))).toEqual([
    'Use this template: Equipment checkout',
    'Use this template: Expense tracker',
    'Use this template: Inspection',
    'Use this template: Invoicing',
  ])
  expect(ways.every((b) => !b.className.includes('ui-button-primary'))).toBe(true)
  expect(ways.map((b) => b.getAttribute('aria-label')?.startsWith(b.textContent ?? '\0'))).toEqual(Array(4).fill(true))
  const inspection = screen.getByRole('button', { name: 'Use this template: Inspection' }).closest('li') as HTMLElement
  expect(within(inspection).getByText(/Needs a board you can write to/)).toBeTruthy()
  expect(within(inspection).getByText('Can capture: location, signatures')).toBeTruthy()
  const expense = screen
    .getByRole('button', { name: 'Use this template: Expense tracker' })
    .closest('li') as HTMLElement
  expect(within(expense).getByText('Can capture: photos')).toBeTruthy()
  expect(within(expense).queryByText(/Needs a board/)).toBeNull()
  expect(await screen.findByText(/The app gallery is not configured/)).toBeTruthy()
})

test('installs into the personal space by default and opens the draft with its audience and publish', async () => {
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
  fireEvent.click(await screen.findByRole('button', { name: 'Use this template: Expense tracker' }))
  const form = await screen.findByRole('dialog', { name: 'Use this template: Expense tracker' })
  expect((within(form).getByLabelText('In my personal space') as HTMLInputElement).checked).toBe(true)
  expect(within(form).queryByLabelText('Board for the cards it makes')).toBeNull()
  expect((within(form).getByLabelText('Name') as HTMLInputElement).value).toBe('Expense tracker')
  fireEvent.click(within(form).getByRole('button', { name: 'Install as a draft' }))

  await waitFor(() => expect(window.location.pathname).toBe('/w/1/apps/installed-2-9'))
  expect(calls.find((c) => c.method === 'POST')?.body).toEqual({ name: 'Expense tracker', locale: 'en' })
  await screen.findByRole('heading', { name: 'Expense tracker', level: 1 })
  expect(screen.getByText(/This is a draft: nothing is live yet/)).toBeTruthy()
  expect(screen.queryByText(/Origin:/)).toBeNull()
  const panel = await screen.findByRole('region', { name: 'Publish' })
  expect(within(panel).getByText('Only you: it is in your personal space.')).toBeTruthy()
  fireEvent.click(within(panel).getByRole('button', { name: 'Publish' }))
  await within(panel).findByText(/Published as version 1/)
})

const install = async () => {
  window.history.replaceState(null, '', '/w/1/apps/templates')
  fakeFetch(base)
  render(<Routed />)
  fireEvent.click(await screen.findByRole('button', { name: 'Use this template: Expense tracker' }))
  return screen.findByRole('dialog', { name: 'Use this template: Expense tracker' })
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
  fireEvent.click(await screen.findByRole('button', { name: 'Use this template: Expense tracker' }))
  const form = await screen.findByRole('dialog', { name: 'Use this template: Expense tracker' })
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
  await screen.findByText('Preview on sample data')
  const panel = await screen.findByRole('region', { name: 'Publish' })
  fireEvent.click(within(panel).getByRole('button', { name: 'Publish' }))
  await within(panel).findByText(/Published as version 1/)

  await screen.findByText('Live, version 1')
  expect(screen.queryByText('Preview on sample data')).toBeNull()
  expect(screen.getByText(/This is the live app, and it has no unpublished changes/)).toBeTruthy()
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
  await screen.findByText('Preview on sample data')
  expect(screen.queryByText(/This app is live/)).toBeNull()
  fireEvent.click(screen.getByRole('button', { name: 'Back to the live version' }))
  await screen.findByText('Live, version 1')
  expect(screen.queryByText(/This app is live/)).toBeNull()
  expect(screen.queryByText(/no unpublished changes/)).toBeNull()
  expect(screen.getByText(/You are still on the live version, and its buttons change real data/)).toBeTruthy()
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
  fireEvent.click(await screen.findByRole('button', { name: 'Use this template: Inspection' }))
  const form = await screen.findByRole('dialog', { name: 'Use this template: Inspection' })
  const install = within(form).getByRole('button', { name: 'Install as a draft' }) as HTMLButtonElement
  const board = (await within(form).findByLabelText('Board for the cards it makes')) as HTMLSelectElement
  await waitFor(() => expect(board.options.length).toBe(3))
  expect([...board.options].map((o) => o.textContent)).toEqual(['Choose a board…', 'Personal', 'Repairs in Team'])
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

test('a team space is chosen explicitly, and says which roles the install gives', async () => {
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
  fireEvent.click(await screen.findByRole('button', { name: 'Use this template: Equipment checkout' }))
  const form = await screen.findByRole('dialog', { name: 'Use this template: Equipment checkout' })
  expect((within(form).getByLabelText('In my personal space') as HTMLInputElement).checked).toBe(true)
  expect(within(form).getByText(/made for a team space/)).toBeTruthy()
  fireEvent.click(within(form).getByLabelText('In a team space'))
  fireEvent.change(within(form).getByLabelText('Team space'), { target: { value: '3' } })
  expect(
    within(form).getByText(
      'In a team space, you get these roles: Builder, Publisher, Data manager. Everyone else in the space gets: User.',
    ),
  ).toBeTruthy()
  await waitFor(() =>
    expect((within(form).getByRole('button', { name: 'Install as a draft' }) as HTMLButtonElement).disabled).toBe(
      false,
    ),
  )
  fireEvent.click(within(form).getByRole('button', { name: 'Install as a draft' }))
  await waitFor(() => expect(window.location.pathname).toBe('/w/1/apps/installed-3-5'))
  expect(calls.find((c) => c.method === 'POST')?.body).toEqual({ name: 'Equipment checkout', locale: 'en' })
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
  fireEvent.click(within(team).getByRole('menuitem', { name: 'Duplicate as draft' }))
  const form = await screen.findByRole('dialog', { name: 'Duplicate Expenses as a draft' })
  expect(within(form).getByText(/no records, photos, history or roles come with it/)).toBeTruthy()
  expect(
    within(form).getByText('Boards you can’t write to are cleared and chosen again before publishing.'),
  ).toBeTruthy()
  expect((within(form).getByLabelText('Name') as HTMLInputElement).value).toBe('Copy of Expenses')
  const to = within(form).getByLabelText('Put the copy in') as HTMLSelectElement
  expect([...to.options].map((o) => o.textContent)).toEqual(['Team', 'Personal'])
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

test('a template is installed in the language on screen, under the name the picker shows', async () => {
  await setPreferences({ user: 'pt-BR', workspace: null })
  const calls = fakeFetch({
    ...base,
    'GET /api/workspaces/1/spaces/2/apps?archived=true': { body: { apps: [] } },
    'POST /api/workspaces/1/spaces/2/app-templates/expense-tracker/install': () => new Promise(() => {}),
  })
  window.history.replaceState(null, '', '/w/1/apps/templates')
  render(<Routed />)
  fireEvent.click(await screen.findByRole('button', { name: 'Usar este modelo: Controle de despesas' }))
  const install = await screen.findByRole('button', { name: 'Instalar como rascunho' })
  await waitFor(() => expect((install as HTMLButtonElement).disabled).toBe(false))
  fireEvent.click(install)
  await waitFor(() =>
    expect(calls.find((c) => c.method === 'POST')?.body).toEqual({ name: 'Controle de despesas', locale: 'pt-BR' }),
  )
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
  fireEvent.click(await screen.findByRole('button', { name: 'Use this template: Expense tracker' }))
  const form = await screen.findByRole('dialog', { name: 'Use this template: Expense tracker' })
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
  fireEvent.click(within(team).getByRole('menuitem', { name: 'Duplicate as draft' }))
  const form = await screen.findByRole('dialog', { name: 'Duplicate Expenses as a draft' })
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
  fireEvent.click(within(team).getByRole('menuitem', { name: 'Duplicate as draft' }))
  const form = await screen.findByRole('dialog', { name: 'Duplicate Expenses as a draft' })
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
  fireEvent.click(await screen.findByRole('button', { name: 'Use this template: Expense tracker' }))
  const form = await screen.findByRole('dialog', { name: 'Use this template: Expense tracker' })
  fireEvent.click(within(form).getByRole('button', { name: 'Install as a draft' }))
  endSession()
  beginSession(1)
  await act(async () => answer())
  await waitFor(() =>
    expect(within(form).getByRole('button', { name: 'Install as a draft' }).getAttribute('aria-busy')).toBeNull(),
  )
  expect(window.location.pathname).toBe('/w/1/apps/templates')
})

test('a workspace member can vote once and withdraw without installing the app', async () => {
  window.history.replaceState(null, '', '/w/1/apps/templates')
  let voted = false
  const path = '/api/workspaces/1/app-gallery'
  const calls = fakeFetch({
    ...base,
    [`GET ${path}`]: () => ({
      body: {
        status: 'ok',
        apps: [
          { ...templates[1], id: 'tracker', name: 'Tracker', votes: voted ? 2 : 1, voted, vote_revision: 'listed' },
        ],
      },
    }),
    [`PUT ${path}/tracker/vote`]: () => {
      voted = !voted
      return { status: 204 }
    },
  })
  render(<Routed />)
  fireEvent.click(await screen.findByRole('button', { name: 'Vote for Tracker (1)' }))
  const remove = await screen.findByRole('button', { name: 'Remove vote for Tracker (2)' })
  expect(remove.getAttribute('aria-pressed')).toBe('true')
  fireEvent.click(remove)
  await screen.findByRole('button', { name: 'Vote for Tracker (1)' })
  expect(calls.filter((c) => c.method !== 'GET').map((c) => c.body)).toEqual([
    { voted: true, revision: 'listed' },
    { voted: false, revision: 'listed' },
  ])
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
    'POST /api/workspaces/1/spaces/2/app-gallery/gallery-expenses/install': (call) => {
      expect(call.body).toEqual({ name: 'Gallery expenses' })
      installed = true
      return { body: app({ origin: 'gallery:gallery-expenses@1' }) }
    },
    'GET /api/workspaces/1/spaces/2/apps/9': { body: app({ origin: 'gallery:gallery-expenses@1' }) },
  })
  render(<Routed />)
  fireEvent.click(await screen.findByRole('link', { name: 'Templates' }))
  fireEvent.click(await screen.findByRole('button', { name: 'Use this template: Gallery expenses' }))
  await waitFor(() =>
    expect((screen.getByRole('button', { name: 'Install as a draft' }) as HTMLButtonElement).disabled).toBe(false),
  )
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
  expect(await screen.findByRole('button', { name: 'Use this template: Expense tracker' })).toBeTruthy()
  expect(screen.getByRole('status').textContent).toContain('Loading')
  await act(async () => finishGallery())
  expect(screen.queryByRole('status')).toBeNull()
})

const namedInstall = async (label: string, extra: Record<string, unknown>, use = 'Use this template:') => {
  fakeFetch({ ...base, ...extra })
  window.history.replaceState(null, '', '/w/1/apps/templates')
  render(<Routed />)
  fireEvent.click(await screen.findByRole('button', { name: `${use} ${label}` }))
  return screen.findByRole('dialog', { name: `${use} ${label}` })
}

test('a name the target space already uses is said, while the install is still allowed', async () => {
  const calls = fakeFetch({
    ...base,
    'GET /api/workspaces/1/spaces/2/apps': { body: { apps: [app({ name: 'Expense tracker' })] } },
    'POST /api/workspaces/1/spaces/2/app-templates/expense-tracker/install': { status: 201, body: app({ id: 10 }) },
    'GET /api/workspaces/1/spaces/2/apps/10': { body: app({ id: 10 }) },
    'POST /api/workspaces/1/spaces/2/apps/10/preview': { body: { messages: surface, rows: [] } },
  })
  window.history.replaceState(null, '', '/w/1/apps/templates')
  render(<Routed />)
  fireEvent.click(await screen.findByRole('button', { name: 'Use this template: Expense tracker' }))
  const form = await screen.findByRole('dialog', { name: 'Use this template: Expense tracker' })
  const taken = await within(form).findByText(/already has an app named “Expense tracker”/)
  expect(taken.closest('[role="status"]')).not.toBeNull()
  const name = within(form).getByLabelText('Name')
  fireEvent.change(name, { target: { value: '  expense TRACKER ' } })
  expect(within(form).getByText(/already has an app named/)).toBeTruthy()
  fireEvent.change(name, { target: { value: 'Expense tracker 2' } })
  expect(within(form).queryByText(/already has an app named/)).toBeNull()
  fireEvent.change(name, { target: { value: 'Expense tracker' } })
  const install = within(form).getByRole('button', { name: 'Install as a draft' }) as HTMLButtonElement
  expect(install.disabled).toBe(false)
  fireEvent.click(install)
  await waitFor(() => expect(window.location.pathname).toBe('/w/1/apps/installed-2-10'))
  expect(calls.find((c) => c.method === 'POST')?.body).toEqual({ name: 'Expense tracker', locale: 'en' })
})

test('the name is checked against the space the app goes to, not another one', async () => {
  const calls = fakeFetch({
    ...base,
    'GET /api/workspaces/1/spaces/2/apps': { body: { apps: [app({ name: 'Equipment checkout' })] } },
    'GET /api/workspaces/1/spaces/3/apps': { body: { apps: [] } },
  })
  window.history.replaceState(null, '', '/w/1/apps/templates')
  render(<Routed />)
  fireEvent.click(await screen.findByRole('button', { name: 'Use this template: Equipment checkout' }))
  const form = await screen.findByRole('dialog', { name: 'Use this template: Equipment checkout' })
  await within(form).findByText(/already has an app named “Equipment checkout”/)
  fireEvent.click(within(form).getByLabelText('In a team space'))
  fireEvent.change(within(form).getByLabelText('Team space'), { target: { value: '3' } })
  await waitFor(() => expect(calls.some((c) => c.path.startsWith('/api/workspaces/1/spaces/3/apps?'))).toBe(true))
  await waitFor(() => expect(within(form).queryByText(/already has an app named/)).toBeNull())
  fireEvent.click(within(form).getByLabelText('In my personal space'))
  await within(form).findByText(/already has an app named “Equipment checkout”/)
})

test('a name used only in the team space is said once that space is chosen', async () => {
  const form = await namedInstall('Equipment checkout', {
    'GET /api/workspaces/1/spaces/2/apps': { body: { apps: [] } },
    'GET /api/workspaces/1/spaces/3/apps': {
      body: { apps: [app({ id: 12, space_id: 3, name: 'Equipment checkout' })] },
    },
  })
  expect(within(form).queryByText(/already has an app named/)).toBeNull()
  fireEvent.click(within(form).getByLabelText('In a team space'))
  fireEvent.change(within(form).getByLabelText('Team space'), { target: { value: '3' } })
  await within(form).findByText(/already has an app named “Equipment checkout”/)
})

test('an archived app of the same name is said too, as the apps page lists it', async () => {
  const calls = fakeFetch({
    ...base,
    'GET /api/workspaces/1/spaces/2/apps': (call) => ({
      body: { apps: call.path.includes('archived=true') ? [app({ archived_at: '2026-01-01T00:00:00Z' })] : [] },
    }),
  })
  window.history.replaceState(null, '', '/w/1/apps/templates')
  render(<Routed />)
  fireEvent.click(await screen.findByRole('button', { name: 'Use this template: Expense tracker' }))
  const form = await screen.findByRole('dialog', { name: 'Use this template: Expense tracker' })
  await within(form).findByText(/already has an app named “Expense tracker”/)
  expect(calls.some((c) => c.path === '/api/workspaces/1/spaces/2/apps?archived=true')).toBe(true)
})

test('while the space’s apps are being read, Install waits and says so, then says the name is taken', async () => {
  let release!: () => void
  const held = new Promise<void>((resolve) => {
    release = resolve
  })
  const calls = fakeFetch({
    ...base,
    'GET /api/workspaces/1/spaces/2/apps': async () => {
      await held
      return { body: { apps: [app({ name: 'Expense tracker' })] } }
    },
    'POST /api/workspaces/1/spaces/2/app-templates/expense-tracker/install': { status: 201, body: app({ id: 10 }) },
  })
  window.history.replaceState(null, '', '/w/1/apps/templates')
  render(<Routed />)
  fireEvent.click(await screen.findByRole('button', { name: 'Use this template: Expense tracker' }))
  const form = await screen.findByRole('dialog', { name: 'Use this template: Expense tracker' })
  const install = within(form).getByRole('button', { name: 'Install as a draft' }) as HTMLButtonElement
  expect(install.disabled).toBe(true)
  const why = within(form).getByText('Checking the apps this space already has.')
  expect(install.getAttribute('aria-describedby')).toBe(why.id)
  fireEvent.click(install)
  expect(calls.some((c) => c.method === 'POST')).toBe(false)
  await act(async () => release())
  await within(form).findByText(/already has an app named “Expense tracker”/)
  expect(install.disabled).toBe(false)
  expect(within(form).queryByText('Checking the apps this space already has.')).toBeNull()
})

test('a list that comes back after the login changed says nothing about the new login’s space', async () => {
  let release!: () => void
  const held = new Promise<void>((resolve) => {
    release = resolve
  })
  const calls = fakeFetch({
    ...base,
    'GET /api/workspaces/1/spaces/2/apps': async () => {
      await held
      return { body: { apps: [app({ name: 'Expense tracker' })] } }
    },
  })
  window.history.replaceState(null, '', '/w/1/apps/templates')
  render(<Routed />)
  fireEvent.click(await screen.findByRole('button', { name: 'Use this template: Expense tracker' }))
  const form = await screen.findByRole('dialog', { name: 'Use this template: Expense tracker' })
  await waitFor(() => expect(calls.some((c) => c.path.startsWith('/api/workspaces/1/spaces/2/apps'))).toBe(true))
  act(() => beginSession(1))
  await act(async () => release())
  await waitFor(() =>
    expect((within(form).getByRole('button', { name: 'Install as a draft' }) as HTMLButtonElement).disabled).toBe(
      false,
    ),
  )
  expect(within(form).queryByText(/already has an app named/)).toBeNull()
})

const heldList = (apps: unknown[] = [app({ name: 'Expense tracker' })]) => {
  let release!: () => void
  const held = new Promise<void>((resolve) => {
    release = resolve
  })
  const calls = fakeFetch({
    ...base,
    'GET /api/workspaces/1/spaces/2/apps': async () => {
      await held
      return { body: { apps } }
    },
  })
  return { calls, release }
}

const openExpenseTracker = async () => {
  window.history.replaceState(null, '', '/w/1/apps/templates')
  render(<Routed />)
  fireEvent.click(await screen.findByRole('button', { name: 'Use this template: Expense tracker' }))
  return screen.findByRole('dialog', { name: 'Use this template: Expense tracker' })
}

test('the list of the space’s apps is asked for as the account that opened the dialog', async () => {
  beginSession(7)
  const { calls, release } = heldList()
  await openExpenseTracker()
  await waitFor(() => expect(calls.some((c) => c.path.startsWith('/api/workspaces/1/spaces/2/apps'))).toBe(true))
  const asked = calls.find((c) => c.path.startsWith('/api/workspaces/1/spaces/2/apps'))
  expect(asked?.headers['x-taskto-expected-user']).toBe('7')
  await act(async () => release())
})

test('a list that comes back after another login of the same account says nothing', async () => {
  rememberLogin(1, 'first')
  const { calls, release } = heldList()
  const form = await openExpenseTracker()
  await waitFor(() => expect(calls.some((c) => c.path.startsWith('/api/workspaces/1/spaces/2/apps'))).toBe(true))
  rememberLogin(1, 'second', Date.now() + 10)
  await act(async () => release())
  await waitFor(() =>
    expect((within(form).getByRole('button', { name: 'Install as a draft' }) as HTMLButtonElement).disabled).toBe(
      false,
    ),
  )
  expect(within(form).queryByText(/already has an app named/)).toBeNull()
})

test('a list whose body could not be read says nothing and does not stop the install', async () => {
  fakeFetch({ ...base })
  const real = globalThis.fetch
  const asking = (input: RequestInfo | URL) => /\/spaces\/2\/apps\?/.test(String(input))
  vi.stubGlobal(
    'fetch',
    vi.fn(async (input: RequestInfo | URL, init?: RequestInit) =>
      asking(input)
        ? new Response(
            new ReadableStream({
              start(controller) {
                controller.error(new Error('connection lost'))
              },
            }),
            { status: 200 },
          )
        : real(input, init),
    ),
  )
  const form = await openExpenseTracker()
  await waitFor(() =>
    expect((within(form).getByRole('button', { name: 'Install as a draft' }) as HTMLButtonElement).disabled).toBe(
      false,
    ),
  )
  expect(within(form).queryByText(/already has an app named/)).toBeNull()
})

test('a space’s app list that could not be read says nothing and does not stop the install', async () => {
  const form = await namedInstall('Expense tracker', {
    'GET /api/workspaces/1/spaces/2/apps': { status: 500, body: { error: 'x', code: 'internal' } },
  })
  await waitFor(() =>
    expect((within(form).getByRole('button', { name: 'Install as a draft' }) as HTMLButtonElement).disabled).toBe(
      false,
    ),
  )
  expect(within(form).queryByText(/already has an app named/)).toBeNull()
})

test('an install that cannot go yet says why, next to the button, and stops when it can', async () => {
  const form = await namedInstall('Inspection', {
    'GET /api/workspaces/1/spaces/2/boards': boards(2, ['Personal']),
    'GET /api/workspaces/1/spaces/3/boards': boards(3, ['Repairs']),
  })
  const install = within(form).getByRole('button', { name: 'Install as a draft' }) as HTMLButtonElement
  expect(install.disabled).toBe(true)
  const why = within(form).getByText('Choose a board to install: this template makes its cards on it.')
  expect(install.getAttribute('aria-describedby')).toBe(why.id)
  const board = (await within(form).findByLabelText('Board for the cards it makes')) as HTMLSelectElement
  await waitFor(() => expect(board.options.length).toBe(3))
  fireEvent.change(board, { target: { value: '3:30' } })
  expect(install.disabled).toBe(false)
  expect(within(form).queryByText(/Choose a board to install/)).toBeNull()
  expect(install.getAttribute('aria-describedby')).toBeNull()
  fireEvent.change(within(form).getByLabelText('Name'), { target: { value: ' ' } })
  expect(install.disabled).toBe(true)
  expect(within(form).getByText('Give the app a name to install it.')).toBeTruthy()
})

test('a template that needs no board never asks for one', async () => {
  const form = await namedInstall('Expense tracker', {})
  expect(within(form).queryByText(/Choose a board to install/)).toBeNull()
  await waitFor(() =>
    expect((within(form).getByRole('button', { name: 'Install as a draft' }) as HTMLButtonElement).disabled).toBe(
      false,
    ),
  )
})

test('the install notices are in Portuguese too', async () => {
  await setPreferences({ user: 'pt-BR', workspace: null })
  const form = await namedInstall(
    'Inspeção',
    {
      'GET /api/workspaces/1/spaces/2/boards': boards(2, ['Personal']),
      'GET /api/workspaces/1/spaces/2/apps': { body: { apps: [app({ name: 'Inspeção' })] } },
    },
    'Usar este modelo:',
  )
  expect(within(form).getByText(/Escolha um quadro para instalar/)).toBeTruthy()
  await within(form).findByText(/já tem um app chamado “Inspeção”/)
})

test('with no team space at all, the install says plainly that the app goes in the personal space', async () => {
  const form = await namedInstall('Expense tracker', {
    'GET /api/workspaces/1/spaces': { body: { spaces: [privateSpace] } },
  })
  expect(within(form).getByText('It goes in your personal space.')).toBeTruthy()
  expect(within(form).queryByText(/You can’t change any team space/)).toBeNull()
})

test('with team spaces that are all read-only, the install says the person can’t change any', async () => {
  const form = await namedInstall('Expense tracker', {
    'GET /api/workspaces/1/spaces': { body: { spaces: [privateSpace, readOnly] } },
  })
  expect(
    within(form).getByText('You can’t change any team space, so the app can only go in your personal space.'),
  ).toBeTruthy()
  expect(within(form).queryByText('It goes in your personal space.')).toBeNull()
})

test('with no space to write to, the install says it needs one', async () => {
  const form = await namedInstall('Expense tracker', {
    'GET /api/workspaces/1/spaces': { body: { spaces: [readOnly] } },
  })
  expect((within(form).getByRole('button', { name: 'Install as a draft' }) as HTMLButtonElement).disabled).toBe(true)
  expect(within(form).getByText('Choose the space the app goes in to install it.')).toBeTruthy()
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

test('a builder on the live version with changes not yet published reads one stage note about it', async () => {
  const live = { ...needs, number: 1, published_at: 'x', published_by: null, live: true }
  fakeFetch({
    ...base,
    'GET /api/workspaces/1/spaces/2/apps/9': { body: app({ live, unpublished_changes: true }) },
    'POST /api/workspaces/1/spaces/2/apps/9/preview': { body: { messages: surface, rows: [] } },
    'GET /api/workspaces/1/spaces/2/apps/9/surface?release=1': { body: surface },
  })
  window.history.replaceState(null, '', '/w/1/apps/installed-2-9')
  const { container } = render(<Routed />)
  await screen.findByText('Preview on sample data')
  fireEvent.click(screen.getByRole('button', { name: 'Back to the live version' }))
  await screen.findByText('Live, version 1')
  const notes = container.querySelectorAll('[data-stage="live"] .apps-note')
  expect([...notes].map((n) => n.textContent)).toEqual([
    'A new draft is ready. You are still on the live version, and its buttons change real data; preview the draft when you are done here.',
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

test('submitting the generic copy sends only the confirmed preview revision', async () => {
  window.history.replaceState(null, '', '/w/1/apps/edit-2-9')
  const path = '/api/workspaces/1/spaces/2/apps/9'
  const calls = fakeFetch({
    ...base,
    [`GET ${path}`]: { body: app({ version: 1 }) },
    [`GET ${path}/gallery-submission-preview`]: {
      body: {
        draft_version: 1,
        revision: 'copy',
        template: 'generated template',
        package: { id: 'form-a', version: 1, entry: 'approved bytes', guide: 'guide', images: ['eA=='] },
      },
    },
    [`POST ${path}/gallery-submissions`]: { status: 204 },
  })
  render(<Routed />)
  fireEvent.click(await screen.findByRole('button', { name: 'Preview gallery submission' }))
  fireEvent.click(await screen.findByRole('button', { name: 'Template file' }))
  await screen.findByText('generated template')
  expect(screen.getByAltText('Generic form preview, page 1')).toBeTruthy()
  expect(calls.every((c) => c.method === 'GET')).toBe(true)
  fireEvent.click(screen.getByRole('button', { name: 'Confirm and submit for local review' }))
  await screen.findByText(/Waiting for another operator/)
  expect(calls.filter((c) => c.method === 'POST').map((c) => c.body)).toEqual([{ revision: 'copy', confirm: true }])
})

test('a reviewer needs the checklist and a message and can only download after approval', async () => {
  window.history.replaceState(null, '', '/w/1/apps/templates')
  const path = '/api/workspaces/1/gallery-reviews'
  let approved = false
  const calls = fakeFetch({
    ...base,
    [`GET ${path}`]: () => ({
      body: {
        reviews: [
          {
            id: 3,
            mine: false,
            state: approved ? 'approved' : 'pending',
            submission: {
              template: 'generic',
              package: { id: 'form-a', version: 1, entry: 'manifest', guide: 'guide', images: [] },
            },
          },
        ],
      },
    }),
    [`POST ${path}/3`]: () => {
      approved = true
      return { status: 204 }
    },
  })
  render(<Routed />)
  fireEvent.click(await screen.findByRole('button', { name: 'Gallery reviews' }))
  fireEvent.click(await screen.findByText(/Pending review/))
  expect(screen.queryByText('Download for offline signing')).toBeNull()
  const approve = screen.getByRole('button', { name: 'Approve for signing' }) as HTMLButtonElement
  expect(approve.disabled).toBe(true)
  fireEvent.change(screen.getByLabelText('Message to the author'), { target: { value: 'Looks good' } })
  expect(approve.disabled).toBe(true)
  fireEvent.click(screen.getByRole('checkbox'))
  fireEvent.click(approve)
  fireEvent.click(await screen.findByRole('button', { name: /Approved/ }))
  expect((await screen.findByText('Download for offline signing')).closest('a')?.getAttribute('href')).toBe(
    `${path}/3/package`,
  )
  expect(calls.find((c) => c.method === 'POST')?.body).toEqual({
    state: 'approved',
    checked: true,
    message: 'Looks good',
  })
})

test('a rejected vote keeps its error visible while the catalog reloads with a new revision', async () => {
  window.history.replaceState(null, '', '/w/1/apps/templates')
  let revision = 'old'
  const path = '/api/workspaces/1/app-gallery'
  fakeFetch({
    ...base,
    [`GET ${path}`]: () => ({
      body: {
        status: 'ok',
        apps: [{ ...templates[1], id: 'tracker', name: 'Tracker', votes: 1, voted: false, vote_revision: revision }],
      },
    }),
    [`PUT ${path}/tracker/vote`]: () => {
      revision = 'new'
      return { status: 404, body: { code: 'app_gallery_not_found', error: 'x' } }
    },
  })
  render(<Routed />)
  fireEvent.click(await screen.findByRole('button', { name: 'Vote for Tracker (1)' }))
  await screen.findByText('That gallery app doesn’t exist.')
  await waitFor(() =>
    expect(screen.getByRole('button', { name: 'Vote for Tracker (1)' })).toHaveProperty('disabled', false),
  )
  expect(screen.getByText('That gallery app doesn’t exist.')).toBeTruthy()
})
