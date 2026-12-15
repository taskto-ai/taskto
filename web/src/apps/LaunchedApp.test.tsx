// @vitest-environment jsdom

import { cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { afterEach, expect, test, vi } from 'vitest'
import surface from '../../../internal/apps/testdata/expenses.surface.json'
import { PlaceContext } from '../router'
import { fakeFetch } from '../test/fakes'
import { LaunchedApp } from './LaunchedApp'
import { forgetOperations } from './operations'

afterEach(() => {
  cleanup()
  forgetOperations()
  vi.unstubAllGlobals()
  vi.restoreAllMocks()
})

const base = '/api/workspaces/1/spaces/2/apps/1'
const openMenu = async () => fireEvent.click(await screen.findByRole('button', { name: 'More actions' }))
const choose = async (name: string, role = 'menuitem') => {
  await openMenu()
  fireEvent.click(await screen.findByRole(role, { name }))
}
const toggleRecords = () => choose('Records and changes', 'menuitemcheckbox')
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
const definition = { collection: { fields: [{ name: 'description', type: 'string' }] }, actions: {} }
const app = (over: Record<string, unknown> = {}) => ({
  id: 1,
  space_id: 2,
  name: 'Expenses',
  icon: '',
  archived_at: null,
  version: 1,
  rows: 1,
  access: everything,
  live: {
    number: 1,
    definition_version: 1,
    requires: ['component.Column', 'component.Text'],
    definition,
    published_at: '2026-11-18T10:00:00.000Z',
    published_by: { id: 1, name: 'Ann', agent: false },
    live: true,
  },
  unpublished_changes: false,
  draft: { definition_version: 1, requires: [] },
  ...over,
})

function serve(over: Record<string, unknown> = {}) {
  return fakeFetch({
    [`GET ${base}`]: { body: app(over) },
    [`GET ${base}/surface?release=1`]: { body: surface },
    [`GET ${base}/effects`]: { body: { effects: [], active: 0, failed: 0 } },
    [`GET ${base}/records/query`]: {
      body: { records: [], next_cursor: null, total: 0, aggregates: [] },
    },
  })
}

test("the app's name heads the page, with the way back, to its records and to editing it", async () => {
  serve()
  render(<LaunchedApp workspace={1} space={2} app={1} writable />)
  const heading = await screen.findByRole('heading', { level: 1, name: 'Expenses' })
  const header = heading.closest('header') as HTMLElement
  expect(within(header).getByRole('link', { name: 'All apps' }).getAttribute('href')).toBe('/w/1/apps')
  expect(within(header).getByRole('link', { name: 'Edit Expenses with AI' })).toBeTruthy()
  expect(within(header).getByRole('button', { name: 'More actions' })).toBeTruthy()
  expect(within(header).queryByRole('button', { name: 'Records and changes' })).toBeNull()
})

test("the app's loaded name is what its place reports as the title, with the generic name before", async () => {
  serve()
  const titles: (string | null)[] = []
  const place = {
    id: 'p',
    path: '/w/1/apps/2:1',
    navigate: () => {},
    setTitle: (title: string | null) => titles.push(title),
  }
  render(
    <PlaceContext.Provider value={place}>
      <LaunchedApp workspace={1} space={2} app={1} writable />
    </PlaceContext.Provider>,
  )
  await screen.findByRole('heading', { level: 1, name: 'Expenses' })
  await waitFor(() => expect(titles.filter((title) => title !== null).at(-1)).toBe('Expenses'))
})

test("the app's emoji stands before its name in the header, and does not become part of the name", async () => {
  serve({ icon: '🧾' })
  render(<LaunchedApp workspace={1} space={2} app={1} writable />)
  const heading = await screen.findByRole('heading', { level: 1, name: 'Expenses' })
  expect(within(heading).getByText('🧾').closest('[aria-hidden="true"]')).toBeTruthy()
})

test("nothing the frame draws is a primary button: the app's own is the page's one", async () => {
  serve()
  const { container } = render(<LaunchedApp workspace={1} space={2} app={1} writable />)
  await screen.findByText('Coffee')
  expect(container.querySelectorAll('.ui-button').length).toBeGreaterThan(0)
  expect(container.querySelectorAll('.ui-button-primary')).toHaveLength(0)
})

test('opening the records shows them under the app and takes the keyboard there; closing gives it back', async () => {
  serve()
  render(<LaunchedApp workspace={1} space={2} app={1} writable />)
  await openMenu()
  expect(
    (await screen.findByRole('menuitemcheckbox', { name: 'Records and changes' })).getAttribute('aria-checked'),
  ).toBe('false')
  fireEvent.keyDown(screen.getByRole('menu'), { key: 'Escape' })
  await toggleRecords()
  const panel = await screen.findByRole('region', { name: 'Records and changes' })
  await waitFor(() => expect(document.activeElement).toBe(within(panel).getByRole('heading', { level: 3 })))
  await within(panel).findByText('No records yet.')
  await openMenu()
  expect(screen.getByRole('menuitemcheckbox', { name: 'Records and changes' }).getAttribute('aria-checked')).toBe(
    'true',
  )
  fireEvent.keyDown(screen.getByRole('menu'), { key: 'Escape' })

  fireEvent.click(within(panel).getByRole('button', { name: 'Hide records and changes' }))
  expect(screen.queryByRole('region', { name: 'Records and changes' })).toBeNull()
  expect(document.activeElement).toBe(screen.getByRole('button', { name: 'More actions' }))
  await openMenu()
  expect(screen.getByRole('menuitemcheckbox', { name: 'Records and changes' }).getAttribute('aria-checked')).toBe(
    'false',
  )
})

test('a reader without records sees no way to them, and a viewer no way to edit', async () => {
  serve({ access: { ...everything, design: false, read_records: 'none' } })
  render(<LaunchedApp workspace={1} space={2} app={1} writable={false} />)
  await screen.findByRole('heading', { level: 1, name: 'Expenses' })
  expect(screen.queryByRole('link', { name: /with AI/ })).toBeNull()
  expect(screen.getByText(/You can view this app/)).toBeTruthy()
  await openMenu()
  expect(screen.queryByRole('menuitemcheckbox', { name: 'Records and changes' })).toBeNull()
  expect(screen.getAllByRole('menuitem').map((i) => i.textContent)).toEqual([
    'Open in a new window',
    'Open in a new tab',
  ])
})

test('an offline app says so, and its restore is the one primary action', async () => {
  serve({ archived_at: '2026-11-18T00:00:00.000Z' })
  render(<LaunchedApp workspace={1} space={2} app={1} writable />)
  const restore = await screen.findByRole('button', { name: 'Turn back on' })
  expect(restore.className).toContain('ui-button-primary')
  expect(screen.getByText(/This app is switched off/)).toBeTruthy()
  expect(screen.queryByRole('button', { name: 'More actions' })).toBeNull()
})

test('editing with the agent takes both a space to write in and the right to design the app', async () => {
  serve()
  const { unmount } = render(<LaunchedApp workspace={1} space={2} app={1} writable={false} />)
  await screen.findByRole('heading', { level: 1, name: 'Expenses' })
  expect(screen.queryByRole('link', { name: /with AI/ })).toBeNull()
  unmount()
  cleanup()

  serve({ access: { ...everything, design: false } })
  render(<LaunchedApp workspace={1} space={2} app={1} writable />)
  await screen.findByRole('heading', { level: 1, name: 'Expenses' })
  expect(screen.queryByRole('link', { name: /with AI/ })).toBeNull()
  await openMenu()
  expect(screen.getByRole('menuitemcheckbox', { name: 'Records and changes' })).toBeTruthy()
})

test('with no connection editing with the agent is disabled and says it needs one', async () => {
  vi.spyOn(navigator, 'onLine', 'get').mockReturnValue(false)
  serve()
  render(<LaunchedApp workspace={1} space={2} app={1} writable />)
  await screen.findByRole('heading', { level: 1, name: 'Expenses' })
  expect(screen.queryByRole('link', { name: /with AI/ })).toBeNull()
  const edit = screen.getByRole('button', { name: /with AI/ }) as HTMLButtonElement
  expect(edit.disabled).toBe(true)
  expect(edit.getAttribute('aria-describedby')).toBeTruthy()
  expect(document.getElementById(edit.getAttribute('aria-describedby') ?? '')?.textContent).toBe('Needs a connection')
})

test('only someone who may publish the app restores it; nobody sees an offline app or its offline use', async () => {
  const calls = serve({ archived_at: '2026-11-18T00:00:00.000Z', access: { ...everything, publish: false } })
  render(<LaunchedApp workspace={1} space={2} app={1} writable />)
  await screen.findByText(/This app is switched off/)
  expect(screen.queryByRole('button', { name: 'Turn back on' })).toBeNull()
  expect(screen.queryByRole('region', { name: 'Expenses' })).toBeNull()
  expect(screen.queryByRole('region', { name: 'Offline use' })).toBeNull()
  expect(calls.some((c) => c.path.includes('/surface'))).toBe(false)
})

test('a person who sees only their own records is told so under the name', async () => {
  serve({ access: { ...everything, read_records: 'own' } })
  render(<LaunchedApp workspace={1} space={2} app={1} writable />)
  await screen.findByRole('heading', { level: 1, name: 'Expenses' })
  expect(screen.getByText('You see only the records you added.')).toBeTruthy()
})

test('opening the records scrolls the page to the panel’s top, leaving the heading’s focus ring its room', async () => {
  serve()
  const { container } = render(
    <div data-testid="page" style={{ overflowY: 'auto' }}>
      <LaunchedApp workspace={1} space={2} app={1} writable />
    </div>,
  )
  const page = container.firstElementChild as HTMLElement
  Object.defineProperty(page, 'scrollHeight', { value: 2000 })
  Object.defineProperty(page, 'clientHeight', { value: 800 })
  await screen.findByRole('button', { name: 'More actions' })
  vi.spyOn(HTMLElement.prototype, 'getBoundingClientRect').mockImplementation(function (this: HTMLElement) {
    const top = this.classList.contains('ui-records') ? 700 : this.id.endsWith('-title') ? 716 : 0
    return { top, left: 0, right: 0, bottom: top, width: 0, height: 0, x: 0, y: top, toJSON: () => ({}) } as DOMRect
  })
  await toggleRecords()
  await screen.findByRole('region', { name: 'Records and changes' })
  await waitFor(() => expect(page.scrollTop).toBe(700))
})

test('closing the records with an unsaved change in a record asks first, from the header and from the panel', async () => {
  const lunch = {
    id: 4,
    revision: 2,
    data: { description: 'Lunch' },
    created_at: '2026-11-01T10:00:00.000Z',
    created_by: null,
    updated_at: '2026-11-02T10:00:00.000Z',
    updated_by: null,
    deleted_at: null,
    deleted_by: null,
  }
  const editable = app({
    live: { ...app().live, definition: { ...definition, actions: { edit: { kind: 'update' } } } },
  })
  fakeFetch({
    [`GET ${base}`]: { body: editable },
    [`GET ${base}/surface?release=1`]: { body: surface },
    [`GET ${base}/effects`]: { body: { effects: [], active: 0, failed: 0 } },
    [`GET ${base}/records/query`]: { body: { records: [lunch], next_cursor: null, total: 1, aggregates: [] } },
    [`GET ${base}/records/4/history`]: { body: { record: lunch, history: [], truncated: false } },
  })
  render(<LaunchedApp workspace={1} space={2} app={1} writable />)
  await toggleRecords()
  fireEvent.click(await screen.findByRole('button', { name: 'Open record 4' }))
  const drawer = await screen.findByRole('region', { name: 'Record 4' })
  const description = (await waitFor(() => within(drawer).getByLabelText(/^description/))) as HTMLInputElement
  fireEvent.change(description, { target: { value: 'Team lunch' } })
  const ask = () => screen.findByRole('alertdialog', { name: 'Discard your changes to this record?' })

  await toggleRecords()
  fireEvent.click(within(await ask()).getByRole('button', { name: 'Keep editing' }))
  await waitFor(() => expect(screen.queryByRole('alertdialog')).toBeNull())
  expect(screen.getByRole('region', { name: 'Records and changes' })).toBeTruthy()
  expect((within(drawer).getByLabelText(/^description/) as HTMLInputElement).value).toBe('Team lunch')

  const panel = screen.getByRole('region', { name: 'Records and changes' })
  fireEvent.click(within(panel).getByRole('button', { name: 'Hide records and changes' }))
  fireEvent.click(within(await ask()).getByRole('button', { name: 'Discard my changes' }))
  await waitFor(() => expect(screen.queryByRole('region', { name: 'Records and changes' })).toBeNull())
})

test('standalone, the app has no way back to the list and none to its builder, and fills the width', async () => {
  serve()
  const { container } = render(<LaunchedApp standalone workspace={1} space={2} app={1} writable />)
  const heading = await screen.findByRole('heading', { level: 1, name: 'Expenses' })
  const header = heading.closest('header') as HTMLElement
  expect(within(header).queryByRole('link', { name: 'All apps' })).toBeNull()
  expect(within(header).queryByRole('link', { name: /with AI/ })).toBeNull()
  expect(within(header).queryByRole('button', { name: 'Open in a new window' })).toBeNull()
  expect(within(header).queryByRole('link', { name: 'Open in a new tab' })).toBeNull()
  expect(within(header).getByRole('link', { name: 'Open in taskto.ai' }).getAttribute('href')).toBe('/w/1/apps/2-1')
  await openMenu()
  expect(screen.queryAllByRole('menuitem')).toHaveLength(0)
  expect(screen.getByRole('menuitemcheckbox', { name: 'Records and changes' })).toBeTruthy()
  expect(container.querySelector('.ui-page')?.hasAttribute('data-standalone')).toBe(true)
})

test('standalone, the browser tab is named for the app, and the title is put back when it goes', async () => {
  serve()
  document.title = 'before'
  const { unmount } = render(<LaunchedApp standalone workspace={1} space={2} app={1} writable screen="home" />)
  await waitFor(() => expect(document.title).toBe('Expenses – taskto.ai'))
  expect(screen.getByRole('link', { name: 'Open in taskto.ai' }).getAttribute('href')).toBe('/w/1/apps/2-1-home')
  unmount()
  expect(document.title).toBe('before')
})

test('in the shell the title is left alone', async () => {
  serve()
  document.title = 'before'
  render(<LaunchedApp workspace={1} space={2} app={1} writable />)
  await screen.findByRole('heading', { level: 1, name: 'Expenses' })
  expect(document.title).toBe('before')
})

test('the app opens in a window of its own, a popup named for the app, or in a new tab', async () => {
  serve()
  const popup = { closed: false, opener: {} as unknown, location: { href: '' }, focus: vi.fn() }
  const open = vi.fn(() => popup)
  vi.stubGlobal('open', open)
  render(<LaunchedApp workspace={1} space={2} app={1} writable screen="home" />)
  await choose('Open in a new window')
  expect(open).toHaveBeenCalledTimes(1)
  expect(open).toHaveBeenCalledWith('', 'taskto-app-2-1', 'popup,width=480,height=800')
  expect(popup.opener).toBeNull()
  expect(popup.location.href).toBe('/w/1/run/2-1-home')
  expect(popup.focus).toHaveBeenCalledTimes(1)
  popup.closed = true
  await choose('Open in a new tab')
  expect(open).toHaveBeenLastCalledWith('/w/1/run/2-1-home', '_blank', 'noopener,noreferrer')
})

test('an offline app has no window to open', async () => {
  serve({ archived_at: '2026-11-18T00:00:00.000Z' })
  render(<LaunchedApp workspace={1} space={2} app={1} writable />)
  await screen.findByText(/This app is switched off/)
  expect(screen.queryByRole('button', { name: 'More actions' })).toBeNull()
  expect(screen.queryByRole('button', { name: 'Open in a new window' })).toBeNull()
  expect(screen.queryByRole('link', { name: 'Open in a new tab' })).toBeNull()
})

test('standalone, an offline app or one that fails to load still has the way to taskto', async () => {
  serve({ archived_at: '2026-11-18T00:00:00.000Z' })
  const { unmount } = render(<LaunchedApp standalone workspace={1} space={2} app={1} writable />)
  await screen.findByText(/This app is switched off/)
  expect(screen.getByRole('link', { name: 'Open in taskto.ai' }).getAttribute('href')).toBe('/w/1/apps/2-1')
  expect(screen.queryByRole('button', { name: 'Records and changes' })).toBeNull()
  unmount()
  cleanup()

  fakeFetch({})
  render(<LaunchedApp standalone workspace={1} space={2} app={1} writable />)
  await screen.findByRole('alert')
  expect(screen.getByRole('link', { name: 'Open in taskto.ai' }).getAttribute('href')).toBe('/w/1/apps/2-1')
})

test('an applicable agent action is retried after granting consent', async () => {
  const live = app().live
  let granted = false
  const calls = fakeFetch({
    [`GET ${base}`]: {
      body: app({
        live: {
          ...live,
          requires: [...live.requires, 'effect.run_agent'],
          definition: { ...definition, actions: { add_expense: { kind: 'insert', effects: [{ kind: 'run_agent' }] } } },
        },
      }),
    },
    [`GET ${base}/agent-consent`]: { body: { granted: false } },
    'GET /api/workspaces/1/models': {
      body: {
        providers: [{ provider: 'user-1', name: 'Account', scope: 'user', models: [{ id: 'model', name: 'Model' }] }],
      },
    },
    [`PUT ${base}/agent-consent`]: () => {
      granted = true
      return { body: { granted, provider: 'user-1', model_id: 'model' } }
    },
    [`GET ${base}/surface?release=1`]: { body: surface },
    [`POST ${base}/actions`]: () =>
      granted ? { body: surface } : { status: 422, body: { error: 'Consent required', code: 'app_agent_no_consent' } },
    [`GET ${base}/effects`]: { body: { effects: [], active: 0, failed: 0 } },
  })
  render(<LaunchedApp workspace={1} space={2} app={1} writable />)
  fireEvent.click(await screen.findByRole('button', { name: 'Add' }))
  await screen.findByRole('option', { name: 'Model' })
  const actions = () => calls.filter((c) => c.method === 'POST' && c.path === `${base}/actions`)
  expect(actions()).toHaveLength(1)
  expect(actions()[0].body).toMatchObject({ require_agent_consent: true })
  expect(granted).toBe(false)
  fireEvent.click(screen.getByRole('button', { name: 'Allow' }))
  await waitFor(() => expect(actions()).toHaveLength(2))
})

test('a grant can be revoked after publishing a release without agent effects', async () => {
  const calls = fakeFetch({
    [`GET ${base}`]: { body: app() },
    [`GET ${base}/surface?release=1`]: { body: surface },
    [`GET ${base}/effects`]: { body: { effects: [], active: 0, failed: 0 } },
    [`GET ${base}/agent-consent`]: { body: { granted: true } },
    [`DELETE ${base}/agent-consent`]: { status: 204 },
  })
  render(<LaunchedApp workspace={1} space={2} app={1} writable />)
  await choose('Stop this app asking the agent for me')
  await screen.findByText('This app can no longer ask the agent for you.')
  expect(calls.some((c) => c.method === 'DELETE' && c.path === `${base}/agent-consent`)).toBe(true)
})

const phone = (on: boolean) =>
  vi.stubGlobal('matchMedia', (query: string) => ({
    matches: on && query === '(max-width: 48rem)',
    media: query,
    addEventListener: () => undefined,
    removeEventListener: () => undefined,
  }))

const consentRoutes = () =>
  fakeFetch({
    [`GET ${base}`]: { body: app() },
    [`GET ${base}/surface?release=1`]: { body: surface },
    [`GET ${base}/effects`]: { body: { effects: [], active: 0, failed: 0 } },
    [`GET ${base}/agent-consent`]: { body: { granted: true } },
    [`DELETE ${base}/agent-consent`]: { status: 204 },
    [`GET ${base}/records/query`]: { body: { records: [], next_cursor: null, total: 0, aggregates: [] } },
  })

test.each([
  ['wide', false],
  ['a phone', true],
])(
  'on %s the header has the one edit action and one menu, and each former button still works from it',
  async (_, small) => {
    phone(small)
    const calls = consentRoutes()
    const popup = { closed: false, opener: {} as unknown, location: { href: '' }, focus: vi.fn() }
    const open = vi.fn(() => popup)
    vi.stubGlobal('open', open)
    render(<LaunchedApp workspace={1} space={2} app={1} writable screen="home" />)
    const heading = await screen.findByRole('heading', { level: 1, name: 'Expenses' })
    const header = heading.closest('header') as HTMLElement
    const more = await within(header).findByRole('button', { name: 'More actions' })
    expect(within(header).queryByRole('button', { name: 'Open in a new window' })).toBeNull()
    expect(within(header).queryByRole('link', { name: 'Open in a new tab' })).toBeNull()
    expect(within(header).queryByRole('button', { name: 'Stop this app asking the agent for me' })).toBeNull()
    expect(within(header).queryByRole('button', { name: 'Records and changes' })).toBeNull()
    expect(within(header).getByRole('link', { name: 'Edit Expenses with AI' })).toBeTruthy()
    expect(header.querySelectorAll('.ui-page-header-actions a, .ui-page-header-actions button')).toHaveLength(2)

    fireEvent.click(more)
    expect(screen.getAllByRole('menuitem').map((i) => i.textContent)).toEqual([
      'Open in a new window',
      'Open in a new tab',
      'Stop this app asking the agent for me',
    ])
    expect(screen.getAllByRole('menuitemcheckbox').map((i) => i.textContent)).toEqual(['Records and changes'])
    fireEvent.click(screen.getByRole('menuitem', { name: 'Open in a new window' }))
    expect(open).toHaveBeenCalledWith('', 'taskto-app-2-1', 'popup,width=480,height=800')
    expect(popup.location.href).toBe('/w/1/run/2-1-home')
    popup.closed = true

    await choose('Open in a new tab')
    expect(open).toHaveBeenLastCalledWith('/w/1/run/2-1-home', '_blank', 'noopener,noreferrer')

    await toggleRecords()
    await screen.findByRole('region', { name: 'Records and changes' })

    await choose('Stop this app asking the agent for me')
    await screen.findByText('This app can no longer ask the agent for you.')
    expect(calls.some((c) => c.method === 'DELETE' && c.path === `${base}/agent-consent`)).toBe(true)
  },
)

test('in a short landscape window the header is the same one menu', async () => {
  vi.stubGlobal('matchMedia', (query: string) => ({
    matches: query === '(orientation: landscape) and (max-height: 30rem)',
    media: query,
    addEventListener: () => undefined,
    removeEventListener: () => undefined,
  }))
  serve()
  render(<LaunchedApp workspace={1} space={2} app={1} writable />)
  const heading = await screen.findByRole('heading', { level: 1, name: 'Expenses' })
  const header = heading.closest('header') as HTMLElement
  await within(header).findByRole('button', { name: 'More actions' })
  expect(within(header).queryByRole('button', { name: 'Open in a new window' })).toBeNull()
  expect(within(header).queryByRole('link', { name: 'Open in a new tab' })).toBeNull()
})

test('a long app name leaves the header one row of its name, the edit action and the menu', async () => {
  serve({ name: 'Quarterly travel and subscription expenses for the whole regional sales organisation' })
  render(<LaunchedApp workspace={1} space={2} app={1} writable />)
  const heading = await screen.findByRole('heading', { level: 1 })
  const header = heading.closest('header') as HTMLElement
  const actions = header.querySelector('.ui-page-header-actions') as HTMLElement
  expect(actions.querySelectorAll('a, button')).toHaveLength(2)
})

test('an offline app has no menu', async () => {
  phone(true)
  serve({ archived_at: '2026-11-18T00:00:00.000Z' })
  render(<LaunchedApp workspace={1} space={2} app={1} writable />)
  await screen.findByText(/This app is switched off/)
  expect(screen.queryByRole('button', { name: 'More actions' })).toBeNull()
})

const privateSpace = {
  id: 2,
  workspace_id: 1,
  kind: 'private' as const,
  name: 'Private',
  archived_at: null,
  role: 'owner' as const,
  access: 'write' as const,
}
const draftOnly = { live: null, unpublished_changes: true }
const draftNeeds = { definition_version: 1, requires: [] }

function serveDraft(over: Record<string, unknown> = {}) {
  return fakeFetch({
    [`GET ${base}`]: { body: app({ ...draftOnly, ...over }) },
    [`POST ${base}/preview`]: { body: { messages: surface, rows: [] } },
    [`GET ${base}/effects`]: { body: { effects: [], active: 0, failed: 0 } },
    [`GET ${base}/records/query`]: { body: { records: [], next_cursor: null, total: 0, aggregates: [] } },
  })
}

test('a draft that was never published, reopened from the list, offers its Publish panel', async () => {
  serveDraft({ draft: draftNeeds })
  render(<LaunchedApp workspace={1} space={2} app={1} writable spaceInfo={privateSpace} />)
  await screen.findByRole('heading', { level: 1, name: 'Expenses' })
  const panel = await screen.findByRole('region', { name: 'Publish' })
  expect(within(panel).getByRole('button', { name: 'Publish' })).toBeTruthy()
})

test('a live app with changes not yet published offers its Publish panel, and keeps it to say what was published', async () => {
  let published = false
  const live = app().live
  fakeFetch({
    [`GET ${base}`]: () => ({ body: app({ unpublished_changes: !published }) }),
    [`GET ${base}/surface?release=1`]: { body: surface },
    [`POST ${base}/preview`]: { body: { messages: surface, rows: [] } },
    [`POST ${base}/publish`]: () => {
      published = true
      return { body: app({ live, unpublished_changes: false }) }
    },
    [`GET ${base}/effects`]: { body: { effects: [], active: 0, failed: 0 } },
    [`GET ${base}/records/query`]: { body: { records: [], next_cursor: null, total: 0, aggregates: [] } },
  })
  render(<LaunchedApp workspace={1} space={2} app={1} writable spaceInfo={privateSpace} />)
  const panel = await screen.findByRole('region', { name: 'Publish' })
  fireEvent.click(within(panel).getByRole('button', { name: 'Publish' }))
  await within(panel).findByText(/Published as version 1/)
  expect(screen.getByRole('region', { name: 'Publish' })).toBeTruthy()
})

test('no Publish panel when there is nothing to publish, for a reader, offline, or in the app’s own window', async () => {
  serve()
  const { unmount } = render(<LaunchedApp workspace={1} space={2} app={1} writable spaceInfo={privateSpace} />)
  await screen.findByRole('heading', { level: 1, name: 'Expenses' })
  await screen.findByText('Live, version 1')
  expect(screen.queryByRole('region', { name: 'Publish' })).toBeNull()
  unmount()
  cleanup()

  serveDraft({ access: { ...everything, design: false, publish: false } })
  const reader = render(<LaunchedApp workspace={1} space={2} app={1} writable spaceInfo={privateSpace} />)
  await screen.findByRole('heading', { level: 1, name: 'Expenses' })
  expect(screen.queryByRole('region', { name: 'Publish' })).toBeNull()
  reader.unmount()
  cleanup()

  serveDraft({ archived_at: '2026-11-18T00:00:00.000Z' })
  const offline = render(<LaunchedApp workspace={1} space={2} app={1} writable spaceInfo={privateSpace} />)
  await screen.findByText(/This app is switched off/)
  expect(screen.queryByRole('region', { name: 'Publish' })).toBeNull()
  offline.unmount()
  cleanup()

  serveDraft()
  render(<LaunchedApp workspace={1} space={2} app={1} writable spaceInfo={privateSpace} standalone />)
  await screen.findByRole('heading', { level: 1, name: 'Expenses' })
  expect(screen.queryByRole('region', { name: 'Publish' })).toBeNull()
})
