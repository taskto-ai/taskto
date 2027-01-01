// @vitest-environment jsdom

import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { createRoot } from 'react-dom/client'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'
import surface from '../../../internal/apps/testdata/expenses.surface.json'
import { App } from '../App'
import { api, type Me } from '../api'
import { setPreferences } from '../i18n'
import { RAIL, WIDE } from '../media'
import {
  type BeforeLeave,
  focusedPlaceId,
  navigate,
  type Place,
  PlaceContext,
  setFocusedPlace,
  useBeforeLeave,
} from '../router'
import { beginSession } from '../session'
import { fakeFetch } from '../test/fakes'
import { resetToasts, Toaster, toast } from '../ui/Toast'
import { Shell } from './Shell'
import '../i18n/locales/pt-BR'
import '../settings/SettingsPage'

const me = {
  user: { id: 1, email: 'owner@example.com', name: 'Owner' },
  workspaces: [
    { id: 1, name: 'Home', role: 'admin' },
    { id: 4, name: 'Team', role: 'member' },
  ],
}

const pages = {
  'GET /api/workspaces/1/conversations': { body: { conversations: [] } },
  'GET /api/workspaces/4/conversations': { body: { conversations: [] } },
  'GET /api/workspaces/1/backup': { body: { health: 'none' } },
  'GET /api/workspaces/1/updates': { body: { configured: false, running_version: 'dev', status: null } },
}

let sidebarTooltipsSeen = false
const hiddenByShellCss = (el: Element) =>
  !sidebarTooltipsSeen && el.closest('.ui-shell-nav, .ui-shell-account') !== null

beforeEach(() => {
  resetToasts()
  window.history.replaceState(null, '', '/')
  localStorage.clear()
  delete document.documentElement.dataset.theme
  sidebarTooltipsSeen = false
  HTMLElement.prototype.checkVisibility = function (this: HTMLElement) {
    return !hiddenByShellCss(this)
  }
})
afterEach(() => {
  delete (HTMLElement.prototype as Partial<HTMLElement>).checkVisibility
})
afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
})

const shellOf = (container: HTMLElement) => container.querySelector('.ui-shell') as HTMLElement

const waitForFirstConversation = () => screen.findByRole('heading', { name: 'Ask the agent' })

async function openAccount(): Promise<HTMLElement> {
  fireEvent.click(await screen.findByRole('button', { name: /^(Account|Conta): Owner owner@example\.com$/ }))
  return screen.getByRole('menu')
}

async function languageSelect(): Promise<HTMLSelectElement> {
  if (!window.location.pathname.endsWith('/settings/profile')) act(() => navigate('/w/1/settings/profile'))
  return (await screen.findByRole('combobox', { name: /^(Language|Idioma)$/ })) as HTMLSelectElement
}

async function pickInAccount(name: string | RegExp) {
  if (name === 'Dark' || name === 'Light' || name === 'System') {
    fireEvent.click(within(await openAccount()).getByRole('menuitemradio', { name }))
    return
  }
  const select = await languageSelect()
  const option = [...select.options].find((o) =>
    typeof name === 'string' ? o.textContent === name : name.test(o.textContent ?? ''),
  )
  if (!option) throw new Error(`Language option not found: ${name}`)
  fireEvent.change(select, { target: { value: option.value } })
}

async function openSwitcher(current = 'Home'): Promise<HTMLElement> {
  fireEvent.click(await screen.findByRole('button', { name: `Workspace: ${current}` }))
  return screen.getByRole('menu')
}

const checked = (menu: HTMLElement) =>
  within(menu)
    .getAllByRole('menuitemradio')
    .filter((r) => r.getAttribute('aria-checked') === 'true')
    .map((r) => r.textContent)

test.each([
  [
    'connection',
    () => {
      throw new TypeError('private browser error')
    },
    'Can’t reach the server',
  ],
  ['response', () => ({ status: 503, body: { error: 'private server error' } }), 'The server had a problem'],
])('startup distinguishes a %s failure and retries the read', async (_, failure, heading) => {
  let fail = true
  fakeFetch({
    'GET /api/setup': () => ({ body: { needed: !fail } }),
    'GET /api/me': () => failure(),
  })
  render(<App />)
  await screen.findByRole('heading', { name: heading })
  expect(screen.getByRole('alert').textContent).not.toContain('private')
  fail = false
  fireEvent.click(screen.getByRole('button', { name: 'Try again' }))
  await screen.findByRole('heading', { name: 'Set up this server' })
})

test('first run: the setup screen sends the token from the log and signs in', async () => {
  const calls = fakeFetch({
    'GET /api/setup': { body: { needed: true } },
    'POST /api/setup': (call) =>
      (call.body as { setup_token: string }).setup_token === 'tok-123'
        ? { status: 201, body: me }
        : { status: 403, body: { error: 'wrong setup token', code: 'setup_token' } },
    ...pages,
  })
  render(<App />)
  await screen.findByRole('heading', { name: 'Set up this server' })

  const fill = (label: string, value: string) => fireEvent.change(screen.getByLabelText(label), { target: { value } })
  fill('Setup token', 'wrong')
  fill('Your name', 'Owner')
  fill('Email', 'owner@example.com')
  fill('Password', 'correct horse battery')
  fireEvent.click(screen.getByRole('button', { name: 'Create account and workspace' }))
  expect(await screen.findByText(/That setup token is missing or incorrect/)).toBeTruthy()

  const create = screen.getByRole('button', { name: 'Create account and workspace' })
  await waitFor(() => expect(create.getAttribute('aria-busy')).toBeNull())
  fill('Setup token', '  tok-123\n')
  await waitFor(() => expect((screen.getByLabelText('Setup token') as HTMLInputElement).value).toContain('tok-123'))
  fireEvent.click(create)
  const posts = () => calls.filter((c) => c.path === '/api/setup' && c.method === 'POST')
  await waitFor(() => expect(posts()).toHaveLength(2))
  expect(posts()[1].body).toEqual({
    setup_token: 'tok-123',
    name: 'Owner',
    email: 'owner@example.com',
    password: 'correct horse battery',
    workspace_name: 'My workspace',
  })
  await screen.findByRole('navigation', { name: 'Sections' })
  await waitFor(() => expect(window.location.pathname).toBe('/w/1/conversations'))
})

test('logs in, keeps the URL it was opened at, and logs out', async () => {
  window.history.replaceState(null, '', '/w/4/boards')
  let session = false
  const calls = fakeFetch({
    'GET /api/setup': { body: { needed: false } },
    'GET /api/me': () => (session ? { body: me } : { status: 401, body: { error: 'not logged in' } }),
    'POST /api/login': (call) => {
      if ((call.body as { password: string }).password !== 'right password!') {
        return { status: 401, body: { error: 'wrong email or password', code: 'wrong_credentials' } }
      }
      session = true
      return { body: me }
    },
    'POST /api/logout': { status: 204 },
    'GET /api/workspaces/4/spaces': { body: { spaces: [] } },
  })
  render(<App />)
  await screen.findByRole('heading', { name: 'Sign in' })
  fireEvent.change(screen.getByLabelText('Email'), { target: { value: 'owner@example.com' } })
  fireEvent.change(screen.getByLabelText('Password'), { target: { value: 'nope' } })
  fireEvent.click(screen.getByRole('button', { name: 'Sign in' }))
  expect((await screen.findByRole('alert')).textContent).toBe('Wrong email or password.')
  expect(screen.getByRole('heading', { name: 'Sign in' })).toBeTruthy()

  fireEvent.change(screen.getByLabelText('Password'), { target: { value: 'right password!' } })
  fireEvent.click(screen.getByRole('button', { name: 'Sign in' }))
  await screen.findByRole('heading', { name: 'Boards' })
  expect(window.location.pathname).toBe('/w/4/boards')
  expect(screen.getByRole('button', { name: 'Workspace: Team' })).toBeTruthy()

  fireEvent.click(within(await openAccount()).getByRole('menuitem', { name: 'Sign out' }))
  await screen.findByRole('heading', { name: 'Sign in' })
  expect(calls.some((c) => c.method === 'POST' && c.path === '/api/logout')).toBe(true)
})

test('signing in sends the browser’s time zone once, to an account that has none', async () => {
  window.history.replaceState(null, '', '/w/1/settings/about')
  vi.spyOn(Intl.DateTimeFormat.prototype, 'resolvedOptions').mockReturnValue({
    timeZone: 'America/Sao_Paulo',
  } as Intl.ResolvedDateTimeFormatOptions)
  let zone = ''
  const calls = fakeFetch({
    'GET /api/setup': { body: { needed: false } },
    'GET /api/me': () => ({ body: { ...me, user: { ...me.user, time_zone: zone } } }),
    'PATCH /api/me': (call) => {
      zone = (call.body as { browser_time_zone: string }).browser_time_zone
      return { body: { ...me, user: { ...me.user, time_zone: zone } } }
    },
    ...pages,
  })
  const first = render(<App />)
  await screen.findByRole('navigation', { name: 'Sections' })
  const patches = () => calls.filter((c) => c.method === 'PATCH' && c.path === '/api/me').map((c) => c.body)
  expect(patches()).toEqual([{ browser_time_zone: 'America/Sao_Paulo' }])
  first.unmount()
  render(<App />)
  await screen.findByRole('navigation', { name: 'Sections' })
  expect(patches()).toHaveLength(1)
  vi.restoreAllMocks()
})

test('each person picks their language in the account menu; it is saved and followed on the next load', async () => {
  window.history.replaceState(null, '', '/w/1/settings/profile')
  const calls = fakeFetch({
    'GET /api/setup': { body: { needed: false } },
    'GET /api/me': { body: me },
    'PATCH /api/me': (call) => ({ body: { ...me, user: { ...me.user, ...(call.body as object) } } }),
    ...pages,
  })
  render(<App />)
  const language = await languageSelect()
  expect([...language.options].map((o) => o.textContent)).toEqual([
    'Automatic: English',
    'English',
    'Português (Brasil)',
  ])
  expect(language.value).toBe('')
  await pickInAccount('Português (Brasil)')
  const nav = await screen.findByRole('navigation', { name: 'Seções' })
  expect(
    within(nav)
      .getAllByRole('link')
      .map((a) => a.textContent),
  ).toEqual([
    'Início',
    'Conversas',
    'Quadros',
    'Apps',
    'Arquivos e documentos',
    'Notificações',
    'Configurações',
    'Admin do espaço de trabalho',
  ])
  expect(document.documentElement.lang).toBe('pt-BR')
  await waitFor(() => expect(calls.filter((c) => c.method === 'PATCH' && c.path === '/api/me')).toHaveLength(1))
  expect(calls.find((c) => c.method === 'PATCH')?.body).toEqual({ locale: 'pt-BR' })

  await pickInAccount(/^Automático/)
  await screen.findByRole('navigation', { name: 'Sections' })
  cleanup()

  localStorage.clear()
  fakeFetch({
    'GET /api/setup': { body: { needed: false } },
    'GET /api/me': { body: { ...me, user: { ...me.user, locale: 'pt-BR' } } },
    ...pages,
  })
  render(<App />)
  await screen.findByRole('navigation', { name: 'Seções' })
  await act(() => setPreferences({ user: null }))
})

test('a language picked for the agent that the app has no file for shows as picked; the app stays in English', async () => {
  window.history.replaceState(null, '', '/w/1/settings/profile')
  fakeFetch({
    'GET /api/setup': { body: { needed: false } },
    'GET /api/me': { body: { ...me, user: { ...me.user, locale: 'de' } } },
    ...pages,
  })
  render(<App />)
  expect((await languageSelect()).value).toBe('de')
  expect(screen.getByRole('navigation', { name: 'Sections' })).toBeTruthy()
  await act(() => setPreferences({ user: null }))
})

test('a refusal that goes back to a language loaded on demand is said once, all in that language', async () => {
  window.history.replaceState(null, '', '/w/1/settings/profile')
  fakeFetch({
    'GET /api/setup': { body: { needed: false } },
    'GET /api/me': { body: { ...me, user: { ...me.user, locale: 'pt-BR' } } },
    'PATCH /api/me': { status: 500, body: { error: 'internal error', code: 'internal' } },
    ...pages,
  })
  render(<App />)
  await screen.findByRole('navigation', { name: 'Seções' })
  await pickInAccount('English')
  const said = await screen.findByText(/^Não foi salvo: /)
  expect(said.textContent).toBe(
    'Não foi salvo: Algo deu errado no servidor. Se você estava salvando, confira se deu certo antes de tentar de novo. Se o problema continuar, avise quem cuida deste servidor.',
  )
  const toasts = () => screen.queryAllByText(/^(Não foi salvo|Not saved): /)
  expect(toasts()).toHaveLength(1)
  await screen.findByRole('navigation', { name: 'Seções' })

  await act(() => setPreferences({ user: null }))
  await screen.findByRole('navigation', { name: 'Sections' })
  await act(() => setPreferences({ user: 'pt-BR' }))
  await screen.findByRole('navigation', { name: 'Seções' })
  expect(toasts()).toHaveLength(1)
  await act(() => setPreferences({ user: null }))
})

test('a language the server refuses to save is undone and said, so the browser and the account agree', async () => {
  window.history.replaceState(null, '', '/w/1/settings/profile')
  fakeFetch({
    'GET /api/setup': { body: { needed: false } },
    'GET /api/me': { body: me },
    'PATCH /api/me': { status: 500, body: { error: 'internal error', code: 'internal' } },
    ...pages,
  })
  render(<App />)
  await pickInAccount('Português (Brasil)')
  expect(await screen.findByText(/^Not saved: /)).toBeTruthy()
  expect(screen.getByRole('navigation', { name: 'Sections' })).toBeTruthy()
  expect((await languageSelect()).value).toBe('')
  expect(localStorage.getItem('taskto.locale')).toBeNull()
})

test('quick language picks are saved one at a time, and the account ends with the last one', async () => {
  window.history.replaceState(null, '', '/w/1/settings/profile')
  const held: (() => void)[] = []
  let inFlight = 0
  let most = 0
  const calls = fakeFetch({
    'GET /api/setup': { body: { needed: false } },
    'GET /api/me': { body: me },
    'PATCH /api/me': () => {
      most = Math.max(most, ++inFlight)
      return new Promise((done) =>
        held.push(() => {
          inFlight--
          done({ status: 200, body: {} })
        }),
      )
    },
    ...pages,
  })
  render(<App />)
  const patches = () => calls.filter((c) => c.method === 'PATCH').map((c) => c.body)

  await pickInAccount('Português (Brasil)')
  await waitFor(() => expect(patches()).toEqual([{ locale: 'pt-BR' }]))
  await screen.findByRole('navigation', { name: 'Seções' })
  await pickInAccount('English')
  await screen.findByRole('navigation', { name: 'Sections' })
  await pickInAccount(/^Automatic/)
  expect(patches()).toHaveLength(1)

  await act(async () => held.shift()?.())
  await waitFor(() => expect(patches()).toEqual([{ locale: 'pt-BR' }, { locale: '' }]))
  await act(async () => held.shift()?.())
  expect(most).toBe(1)
  expect((await languageSelect()).value).toBe('')
  expect(screen.queryByText(/^Not saved: /)).toBeNull()
})

test('the account’s value arriving again while a pick is saved doesn’t undo the pick', async () => {
  window.history.replaceState(null, '', '/w/1/settings/profile')
  const held: (() => void)[] = []
  const calls = fakeFetch({
    'PATCH /api/me': () => new Promise((done) => held.push(() => done({ status: 200, body: {} }))),
    ...pages,
  })
  const account = (locale: string): Me => ({ ...me, user: { ...me.user, locale } }) as Me
  const { rerender } = render(<Shell me={account('en')} onLogout={() => {}} />)
  const patches = () => calls.filter((c) => c.method === 'PATCH').map((c) => c.body)

  await pickInAccount('Português (Brasil)')
  await waitFor(() => expect(patches()).toEqual([{ locale: 'pt-BR' }]))
  rerender(<Shell me={account('')} onLogout={() => {}} />)
  await act(async () => held.shift()?.())
  await screen.findByRole('navigation', { name: 'Seções' })
  expect(patches()).toEqual([{ locale: 'pt-BR' }])
  expect((await languageSelect()).value).toBe('pt-BR')
  await act(() => setPreferences({ user: null }))
})

test('the sidebar and the workspace switcher change the page', async () => {
  window.history.replaceState(null, '', '/w/1/conversations')
  fakeFetch({
    'GET /api/setup': { body: { needed: false } },
    'GET /api/me': { body: me },
    ...pages,
    'GET /api/workspaces/1/spaces': {
      body: { spaces: [{ id: 2, workspace_id: 1, kind: 'private', name: 'Private', access: 'write' }] },
    },
    'GET /api/workspaces/1/spaces/2/docs': { body: { docs: [{ path: 'notes/plan.md', version: 'v', size: 7 }] } },
    'GET /api/workspaces/1/spaces/2/docs/notes/plan.md': {
      body: { path: 'notes/plan.md', version: 'v', size: 7, content: '# Plan\n' },
    },
  })
  render(<App />)
  const nav = await screen.findByRole('navigation', { name: 'Sections' })
  expect(within(nav).getByRole('link', { name: 'Conversations' }).getAttribute('aria-current')).toBe('page')

  expect(within(nav).queryByRole('link', { name: 'My files' })).toBeNull()
  fireEvent.click(within(nav).getByRole('link', { name: 'Files & Docs' }))
  expect(window.location.pathname).toBe('/w/1/knowledge')
  const places = await screen.findByRole('navigation', { name: 'My files and connected sources' })
  fireEvent.click(within(places).getByRole('link', { name: 'My files' }))
  expect(window.location.pathname).toBe('/w/1/files')
  expect(within(nav).getByRole('link', { name: 'Files & Docs' }).getAttribute('aria-current')).toBe('page')
  fireEvent.click(within(nav).getByRole('link', { name: 'Files & Docs' }))
  fireEvent.click(await screen.findByRole('button', { name: /^notes/ }))
  fireEvent.click(screen.getByRole('button', { name: /^plan\.md/ }))
  await screen.findByRole('heading', { name: 'Plan', level: 2 })
  expect(screen.getByRole('heading', { level: 1 }).textContent).toBe('plan.md')

  const menu = await openSwitcher('Home')
  expect(checked(menu)).toEqual(['Home'])
  fireEvent.click(within(menu).getByRole('menuitemradio', { name: 'Team' }))
  expect(window.location.pathname).toBe('/w/4/knowledge')
  expect(localStorage.getItem('taskto.workspace')).toBe('4')
  await screen.findByRole('button', { name: 'Workspace: Team' })

  window.history.back()
  await waitFor(() => expect(window.location.pathname).toBe('/w/1/knowledge/2%3Anotes%2Fplan.md'))
  await screen.findByRole('button', { name: 'Workspace: Home' })
  await screen.findByRole('heading', { name: 'Plan', level: 2 })
})

function Draft({ ask }: { ask: BeforeLeave }) {
  useBeforeLeave(ask)
  return null
}

test('a page that asks before it is left is asked when another workspace is picked', async () => {
  window.history.replaceState(null, '', '/w/1/conversations')
  fakeFetch({ 'GET /api/setup': { body: { needed: false } }, 'GET /api/me': { body: me }, ...pages })
  let leave: (() => void) | null = null
  const ask = vi.fn<BeforeLeave>((go) => {
    leave = go
  })
  render(
    <>
      <Shell me={me as unknown as Me} onLogout={() => {}} />
      <Draft ask={ask} />
    </>,
  )
  fireEvent.click(within(await openSwitcher('Home')).getByRole('menuitemradio', { name: 'Team' }))
  expect(ask).toHaveBeenCalledTimes(1)
  expect(window.location.pathname).toBe('/w/1/conversations')
  act(() => leave?.())
  expect(window.location.pathname).toBe('/w/4/conversations')
  await screen.findByRole('button', { name: 'Workspace: Team' })
})

const inPlace = (id: string): Place => ({ id, path: '/w/1/conversations', navigate: vi.fn(), setTitle: vi.fn() })

function PlacedDraft({ id, ask }: { id: string; ask: BeforeLeave }) {
  return (
    <PlaceContext.Provider value={inPlace(id)}>
      <Draft ask={ask} />
    </PlaceContext.Provider>
  )
}

test('picking another workspace asks every place, the focused one once, and waits for each', async () => {
  window.history.replaceState(null, '', '/w/1/conversations')
  fakeFetch({ 'GET /api/setup': { body: { needed: false } }, 'GET /api/me': { body: me }, ...pages })
  let leaveA: (() => void) | null = null
  const askA = vi.fn<BeforeLeave>((go) => {
    leaveA = go
  })
  const askB = vi.fn<BeforeLeave>((go) => go())
  render(
    <>
      <Shell me={me as unknown as Me} onLogout={() => {}} />
      <PlacedDraft id="a" ask={askA} />
      <PlacedDraft id="b" ask={askB} />
    </>,
  )
  setFocusedPlace('b')
  try {
    fireEvent.click(within(await openSwitcher('Home')).getByRole('menuitemradio', { name: 'Team' }))
    expect(askA).toHaveBeenCalledTimes(1)
    expect(askB).not.toHaveBeenCalled()
    expect(window.location.pathname).toBe('/w/1/conversations')
    act(() => leaveA?.())
    expect(askB).toHaveBeenCalledTimes(1)
    expect(window.location.pathname).toBe('/w/4/conversations')
    await screen.findByRole('button', { name: 'Workspace: Team' })
  } finally {
    setFocusedPlace(null)
  }
})

function madeWorkspace(id: number, name: string, base: { id: number; name: string; role: string }[] = me.workspaces) {
  let made = false
  const workspace = { id, name, role: 'admin' }
  const body = () => ({ workspace, user: me.user, workspaces: [...base, workspace], can_create_workspace: true })
  return {
    post: () => {
      made = true
      return { status: 201, body: body() }
    },
    read: () => ({
      body: { ...me, workspaces: made ? [...base, workspace] : base, can_create_workspace: true },
    }),
  }
}

test('a workspace made in the dialog is opened only once every place agrees to leave', async () => {
  window.history.replaceState(null, '', '/w/1/conversations')
  const side = madeWorkspace(9, 'Side project')
  fakeFetch({
    'GET /api/setup': { body: { needed: false } },
    'GET /api/me': side.read,
    'POST /api/workspaces': side.post,
    'GET /api/workspaces/9/conversations': { body: { conversations: [] } },
    ...pages,
  })
  let leaveA: (() => void) | null = null
  const askA = vi.fn<BeforeLeave>((go) => {
    leaveA = go
  })
  const askB = vi.fn<BeforeLeave>((go) => go())
  render(
    <>
      <App />
      <PlacedDraft id="a" ask={askA} />
      <PlacedDraft id="b" ask={askB} />
    </>,
  )
  await screen.findByRole('navigation', { name: 'Sections' })
  setFocusedPlace('b')
  try {
    fireEvent.click(within(await openSwitcher()).getByRole('menuitem', { name: 'New workspace' }))
    const dialog = await screen.findByRole('dialog', { name: 'New workspace' })
    fireEvent.change(within(dialog).getByLabelText(/^Name of the new workspace/), { target: { value: 'Side project' } })
    fireEvent.click(within(dialog).getByRole('button', { name: 'Create workspace' }))
    await waitFor(() => expect(askA).toHaveBeenCalledTimes(1))
    expect(askB).not.toHaveBeenCalled()
    expect(window.location.pathname).toBe('/w/1/conversations')
    act(() => leaveA?.())
    expect(askB).toHaveBeenCalledTimes(1)
    await waitFor(() => expect(window.location.pathname).toBe('/w/9/conversations'))
  } finally {
    setFocusedPlace(null)
  }
})

test('a drawer link whose move is refused (a draft kept) doesn’t take the focus from a later Escape', async () => {
  window.history.replaceState(null, '', '/w/1/conversations')
  const layout = {
    v: 1,
    focus: 'g',
    root: { group: 'g', active: 't', tabs: [{ id: 't', path: '/w/1/conversations' }] },
  }
  fakeFetch({
    'GET /api/setup': { body: { needed: false } },
    'GET /api/me': { body: me },
    'GET /api/workspaces/1/desks/main': {
      body: { id: 9, name: '', layout, version: 1, updated_at: '2026-01-01T00:00:00Z' },
    },
    ...pages,
  })
  const ask = vi.fn<BeforeLeave>(() => {})
  render(
    <>
      <Shell me={me as unknown as Me} onLogout={() => {}} />
      <PlacedDraft id="t" ask={ask} />
    </>,
  )
  const menuButton = await screen.findByRole('button', { name: 'Open the menu' })
  await waitFor(() => expect(focusedPlaceId()).toBe('t'))
  fireEvent.click(menuButton)
  fireEvent.click(
    screen.getByRole('navigation', { name: 'Sections' }).querySelector('a[href="/w/1/boards"]') as Element,
  )
  expect(ask).toHaveBeenCalledTimes(1)
  expect(window.location.pathname).toBe('/w/1/conversations')
  fireEvent.click(screen.getByRole('button', { name: 'Open the menu' }))
  fireEvent.keyDown(document.activeElement ?? document.body, { key: 'Escape' })
  await act(async () => {})
  expect(document.activeElement).toBe(screen.getByRole('button', { name: 'Open the menu' }))
})

test('the workspace switcher works by keyboard and gives the focus back', async () => {
  window.history.replaceState(null, '', '/w/1/conversations')
  fakeFetch({ 'GET /api/setup': { body: { needed: false } }, 'GET /api/me': { body: me }, ...pages })
  render(<App />)
  const button = await screen.findByRole('button', { name: 'Workspace: Home' })
  expect(button.getAttribute('aria-haspopup')).toBe('menu')
  fireEvent.keyDown(button, { key: 'ArrowDown' })
  const menu = screen.getByRole('menu')
  expect(document.activeElement).toBe(within(menu).getByRole('menuitemradio', { name: 'Home' }))
  fireEvent.keyDown(document.activeElement as HTMLElement, { key: 'Escape' })
  expect(screen.queryByRole('menuitemradio', { name: 'Home' })).toBeNull()
  expect(document.activeElement).toBe(button)
})

test('the inbox is in the sidebar, with its unread count in its name', async () => {
  window.history.replaceState(null, '', '/w/1/conversations')
  fakeFetch({
    'GET /api/setup': { body: { needed: false } },
    'GET /api/me': { body: me },
    'GET /api/workspaces/1/notifications/count': { body: { unread: 3 } },
    'GET /api/workspaces/1/notifications': { body: { notifications: [], unread: 3 } },
    ...pages,
  })
  render(<App />)
  const nav = await screen.findByRole('navigation', { name: 'Sections' })
  const inbox = await within(nav).findByRole('link', { name: 'Notifications, 3 unread in this workspace' })
  expect(inbox.getAttribute('href')).toBe('/w/1/notifications')
  expect(inbox.textContent).toBe('Notifications3')
  fireEvent.click(inbox)
  await waitFor(() => expect(inbox.getAttribute('aria-current')).toBe('page'))
})

test('a URL for a workspace the user is not in goes to the last one used', async () => {
  localStorage.setItem('taskto.workspace', '4')
  window.history.replaceState(null, '', '/w/99/apps')
  fakeFetch({
    'GET /api/setup': { body: { needed: false } },
    'GET /api/me': { body: me },
    ...pages,
    'GET /api/workspaces/4/spaces': { body: { spaces: [] } },
  })
  render(<App />)
  await waitFor(() => expect(window.location.pathname).toBe('/w/4/apps'))
  expect(await screen.findByText('You have no spaces in this workspace.')).toBeTruthy()
})

test('a session that ends goes back to the login', async () => {
  window.history.replaceState(null, '', '/w/1/conversations')
  fakeFetch({
    'GET /api/setup': { body: { needed: false } },
    'GET /api/me': { body: me },
    'GET /api/workspaces/1/conversations': { status: 401, body: { error: 'not logged in' } },
  })
  render(<App />)
  await screen.findByRole('heading', { name: 'Sign in' })
})

test('the theme can be light, dark or the system one, in the account menu, and is remembered', async () => {
  fakeFetch({ 'GET /api/setup': { body: { needed: false } }, 'GET /api/me': { body: me }, ...pages })
  render(<App />)
  expect(checked(within(await openAccount()).getByRole('group', { name: 'Theme' }))).toEqual(['System'])
  fireEvent.keyDown(document.activeElement as HTMLElement, { key: 'Escape' })
  expect(document.documentElement.dataset.theme).toBeUndefined()

  await pickInAccount('Dark')
  expect(document.documentElement.dataset.theme).toBe('dark')
  expect(localStorage.getItem('taskto.theme')).toBe('dark')
  expect(checked(within(await openAccount()).getByRole('group', { name: 'Theme' }))).toEqual(['Dark'])
  fireEvent.keyDown(document.activeElement as HTMLElement, { key: 'Escape' })

  await pickInAccount('System')
  expect(document.documentElement.dataset.theme).toBeUndefined()
  expect(localStorage.getItem('taskto.theme')).toBeNull()
})

test('the theme picked in the app also sets the browser’s theme-color, and the system’s puts it back', async () => {
  const metas = document.createElement('template')
  metas.innerHTML = `
    <meta name="theme-color" content="#faf8ef" media="(prefers-color-scheme: light)" />
    <meta name="theme-color" content="#111110" media="(prefers-color-scheme: dark)" />`
  const added = [...metas.content.children]
  document.head.append(...added)
  const colors = () => [...document.querySelectorAll<HTMLMetaElement>('meta[name="theme-color"]')].map((m) => m.content)
  fakeFetch({ 'GET /api/setup': { body: { needed: false } }, 'GET /api/me': { body: me }, ...pages })
  render(<App />)

  await pickInAccount('Dark')
  expect(colors()).toEqual(['#111110', '#111110'])
  await pickInAccount('Light')
  expect(colors()).toEqual(['#faf8ef', '#faf8ef'])
  await pickInAccount('System')
  expect(colors()).toEqual(['#faf8ef', '#111110'])
  for (const m of added) m.remove()
})

test('a long workspace name is cut in the switcher and whole in its tooltip; the phone bar has the menu and the mark, not the section', async () => {
  const long = 'Operations and Field Services'
  fakeFetch({
    'GET /api/setup': { body: { needed: false } },
    'GET /api/me': { body: { ...me, workspaces: [{ id: 1, name: long, role: 'admin' }] } },
    ...pages,
  })
  render(<App />)
  const switcher = await screen.findByRole('button', { name: `Workspace: ${long}` })
  expect(switcher.querySelector('.ui-shell-switcher-name')?.textContent).toBe(long)
  const tip = document.getElementById(switcher.parentElement?.querySelector('[role="tooltip"]')?.id ?? '')
  expect(tip?.textContent).toBe(long)

  const bar = screen.getByRole('banner', { name: 'App bar' })
  expect(within(bar).getByRole('button', { name: 'Open the menu' })).toBeTruthy()
  expect(within(bar).getByRole('img', { name: 'taskto.ai' })).toBeTruthy()
  expect(within(bar).queryByText('Conversations')).toBeNull()
  expect(within(bar).queryByRole('heading')).toBeNull()
})

test('the menu button opens the sidebar as a drawer, and a link closes it', async () => {
  window.history.replaceState(null, '', '/w/1/conversations')
  fakeFetch({ 'GET /api/setup': { body: { needed: false } }, 'GET /api/me': { body: me }, ...pages })
  const { container } = render(<App />)
  const menu = await screen.findByRole('button', { name: 'Open the menu' })
  const shell = shellOf(container)
  expect(shell.dataset.drawer).toBe('closed')
  fireEvent.click(menu)
  expect(shell.dataset.drawer).toBe('open')
  expect(menu.getAttribute('aria-expanded')).toBe('true')
  expect(menu.getAttribute('aria-controls')).toBe(container.querySelector('.ui-shell-sidebar')?.id)
  fireEvent.click(within(screen.getByRole('navigation', { name: 'Sections' })).getByRole('link', { name: 'Apps' }))
  expect(shell.dataset.drawer).toBe('closed')
})

async function clickMenuAtFirstDraw(): Promise<string> {
  fakeFetch({ 'GET /api/setup': { body: { needed: false } }, 'GET /api/me': { body: me }, ...pages })
  const env = globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }
  const before = env.IS_REACT_ACT_ENVIRONMENT
  env.IS_REACT_ACT_ENVIRONMENT = false
  const host = document.body.appendChild(document.createElement('div'))
  const root = createRoot(host)
  try {
    root.render(<Shell me={me as unknown as Me} onLogout={() => {}} />)
    const menu = await new Promise<HTMLElement>((resolve) => {
      const seen = new MutationObserver(() => {
        const button = within(host).queryByRole('button', { name: 'Open the menu' })
        if (!button) return
        seen.disconnect()
        resolve(button)
      })
      seen.observe(host, { childList: true, subtree: true })
    })
    menu.click()
    await new Promise((resolve) => setTimeout(resolve, 50))
    return shellOf(host).dataset.drawer ?? ''
  } finally {
    root.unmount()
    host.remove()
    env.IS_REACT_ACT_ENVIRONMENT = before
  }
}

test('a click on the menu button as soon as the shell is drawn isn’t undone by the shell’s first effects', async () => {
  window.history.replaceState(null, '', '/w/1/conversations')
  expect(await clickMenuAtFirstDraw()).toBe('open')
})

test('nor is it when the shell rewrites the address to its canonical form: a trailing slash, no page, an unknown workspace', async () => {
  for (const [opened, canonical] of [
    ['/w/1/conversations/', '/w/1/conversations'],
    ['/', '/w/1/conversations'],
    ['/w/9/boards', '/w/1/boards'],
  ]) {
    window.history.replaceState(null, '', opened)
    expect(await clickMenuAtFirstDraw(), opened).toBe('open')
    expect(window.location.pathname).toBe(canonical)
  }
})

test('a change of page closes the drawer: a link, back and forward; a hash or a query does not', async () => {
  window.history.replaceState(null, '', '/w/1/conversations')
  fakeFetch({
    'GET /api/setup': { body: { needed: false } },
    'GET /api/me': { body: me },
    ...pages,
    'GET /api/workspaces/1/spaces': { body: { spaces: [] } },
  })
  const { container } = render(<App />)
  const menu = await screen.findByRole('button', { name: 'Open the menu' })
  const shell = shellOf(container)
  const go = (path: string) => act(() => navigate(path))
  const back = (delta: number) =>
    act(async () => {
      const traversed = new Promise<void>((resolve) =>
        window.addEventListener('popstate', () => resolve(), { once: true }),
      )
      window.history.go(delta)
      await traversed
    })

  await go('/w/1/boards')
  fireEvent.click(menu)
  expect(shell.dataset.drawer).toBe('open')
  await act(async () => {
    window.history.replaceState(null, '', '/w/1/boards?x=1#top')
    window.dispatchEvent(new PopStateEvent('popstate'))
  })
  expect(shell.dataset.drawer).toBe('open')
  await back(-1)
  expect(window.location.pathname).toBe('/w/1/conversations')
  expect(shell.dataset.drawer).toBe('closed')

  fireEvent.click(menu)
  expect(shell.dataset.drawer).toBe('open')
  await back(1)
  expect(window.location.pathname).toBe('/w/1/boards')
  expect(shell.dataset.drawer).toBe('closed')
})

test('the drawer takes focus, makes the page inert, and Escape closes it back to its button', async () => {
  window.history.replaceState(null, '', '/w/1/conversations')
  fakeFetch({ 'GET /api/setup': { body: { needed: false } }, 'GET /api/me': { body: me }, ...pages })
  const { container } = render(<App />)
  await waitFor(() => expect(screen.queryByText('Loading…')).toBeNull())
  await waitForFirstConversation()
  const menu = screen.getByRole('button', { name: 'Open the menu' })
  const main = container.querySelector('main') as HTMLElement
  expect(main.hasAttribute('inert')).toBe(false)

  fireEvent.click(menu)
  const nav = screen.getByRole('navigation', { name: 'Sections' })
  expect(document.activeElement).toBe(within(nav).getByRole('link', { name: 'Conversations' }))
  expect(main.hasAttribute('inert')).toBe(true)

  fireEvent.keyDown(document, { key: 'Escape' })
  expect(shellOf(container).dataset.drawer).toBe('closed')
  expect(document.activeElement).toBe(menu)
  expect(main.hasAttribute('inert')).toBe(false)
})

test('with the drawer open only the menu button and the drawer are reachable: the skip link, search and tabs slot are inert too', async () => {
  window.history.replaceState(null, '', '/w/1/conversations')
  fakeFetch({ 'GET /api/setup': { body: { needed: false } }, 'GET /api/me': { body: me }, ...pages })
  const { container } = render(<App />)
  await waitFor(() => expect(screen.queryByText('Loading…')).toBeNull())
  await waitForFirstConversation()
  const skip = screen.getByRole('button', { name: 'Skip to the content' })
  const bar = container.querySelector('.ui-shell-bar') as HTMLElement
  const search = bar.querySelector('.ui-shell-bar-search') as HTMLElement
  const trailing = bar.querySelector('.ui-shell-bar-trailing') as HTMLElement
  const menu = screen.getByRole('button', { name: 'Open the menu' })
  const sidebar = container.querySelector('.ui-shell-sidebar') as HTMLElement
  const outside = [skip, search, trailing, container.querySelector('main') as HTMLElement]
  for (const el of outside) expect(el.closest('[inert]')).toBeNull()

  fireEvent.click(menu)
  for (const el of outside) expect(el.closest('[inert]')).not.toBeNull()
  expect(menu.closest('[inert]')).toBeNull()
  expect(sidebar.closest('[inert]')).toBeNull()

  fireEvent.keyDown(document, { key: 'Escape' })
  for (const el of outside) expect(el.closest('[inert]')).toBeNull()
})

test('the search buttons name the shortcut of the platform in the shared keyboard hint class', async () => {
  window.history.replaceState(null, '', '/w/1/conversations')
  fakeFetch({ 'GET /api/setup': { body: { needed: false } }, 'GET /api/me': { body: me }, ...pages })
  vi.stubGlobal('navigator', { platform: 'iPhone', language: 'en' })
  const view = render(<App />)
  await waitForFirstConversation()
  const hints = [...view.container.querySelectorAll('.ui-shell-search-keys')]
  expect(hints.map((k) => k.textContent)).toEqual(['⌘K', '⌘K'])
  for (const hint of hints) expect(hint.classList.contains('ui-keyboard-hint')).toBe(true)
  for (const button of view.container.querySelectorAll('.ui-shell-search, .ui-shell-bar-search'))
    expect(button.textContent).toContain('Search')
})

test.each([
  ['Win32', 'Ctrl+K'],
  ['MacIntel', '⌘K'],
])('on %s keyboard focus on the sidebar search shows %s in its tooltip', async (platform, keys) => {
  window.history.replaceState(null, '', '/w/1/conversations')
  fakeFetch({ 'GET /api/setup': { body: { needed: false } }, 'GET /api/me': { body: me }, ...pages })
  vi.stubGlobal('navigator', { platform, language: 'en' })
  const { container } = render(<App />)
  await waitForFirstConversation()
  const search = container.querySelector('.ui-shell-search') as HTMLElement
  const tip = search.parentElement?.querySelector('[role="tooltip"]') as HTMLElement
  expect(tip.hasAttribute('data-open')).toBe(false)
  fireEvent.keyDown(document, { key: 'Tab' })
  act(() => search.focus())
  await waitFor(() => expect(tip.hasAttribute('data-open')).toBe(true))
  expect(tip.textContent).toBe(`Search${keys}`)
  expect(tip.querySelector('kbd')?.textContent).toBe(keys)
})

test('with a tooltip showing in the drawer, the first Escape closes only the tooltip, the next one the drawer', async () => {
  window.history.replaceState(null, '', '/w/1/conversations')
  fakeFetch({ 'GET /api/setup': { body: { needed: false } }, 'GET /api/me': { body: me }, ...pages })
  const { container } = render(<App />)
  await waitForFirstConversation()
  sidebarTooltipsSeen = true
  fireEvent.click(screen.getByRole('button', { name: 'Open the menu' }))
  const link = within(screen.getByRole('navigation', { name: 'Sections' })).getByRole('link', { name: 'Conversations' })
  fireEvent.focus(link)
  const tip = link.parentElement?.querySelector('[role="tooltip"]') as HTMLElement
  await waitFor(() => expect(tip.hasAttribute('data-open')).toBe(true))

  fireEvent.keyDown(link, { key: 'Escape' })
  expect(tip.hasAttribute('data-open')).toBe(false)
  expect(shellOf(container).dataset.drawer).toBe('open')

  fireEvent.keyDown(link, { key: 'Escape' })
  expect(shellOf(container).dataset.drawer).toBe('closed')
})

test('with the drawer and the account menu open, Escape closes the menu first and the next one the drawer', async () => {
  window.history.replaceState(null, '', '/w/1/conversations')
  fakeFetch({ 'GET /api/setup': { body: { needed: false } }, 'GET /api/me': { body: me }, ...pages })
  const { container } = render(<App />)
  await waitForFirstConversation()
  const button = screen.getByRole('button', { name: 'Open the menu' })
  const shell = shellOf(container)
  fireEvent.click(button)
  expect(shell.dataset.drawer).toBe('open')
  const account = screen.getByRole('button', { name: /^Account: Owner/ })
  await openAccount()

  fireEvent.keyDown(document.activeElement as HTMLElement, { key: 'Escape' })
  expect(screen.queryByRole('menu')).toBeNull()
  expect(document.activeElement).toBe(account)
  expect(shell.dataset.drawer).toBe('open')

  fireEvent.keyDown(document.activeElement as HTMLElement, { key: 'Escape' })
  expect(shell.dataset.drawer).toBe('closed')
  expect(document.activeElement).toBe(button)
})

test('with the drawer and the workspace switcher open, Escape closes the menu first and the next one the drawer', async () => {
  window.history.replaceState(null, '', '/w/1/conversations')
  fakeFetch({ 'GET /api/setup': { body: { needed: false } }, 'GET /api/me': { body: me }, ...pages })
  const { container } = render(<App />)
  await waitForFirstConversation()
  const button = screen.getByRole('button', { name: 'Open the menu' })
  const shell = shellOf(container)
  fireEvent.click(button)
  const switcher = screen.getByRole('button', { name: 'Workspace: Home' })
  fireEvent.keyDown(switcher, { key: 'Enter' })
  fireEvent.click(switcher)
  expect(screen.getByRole('menu')).toBeTruthy()

  fireEvent.keyDown(document.activeElement as HTMLElement, { key: 'Escape' })
  expect(screen.queryByRole('menu')).toBeNull()
  expect(document.activeElement).toBe(switcher)
  expect(shell.dataset.drawer).toBe('open')
  expect(switcher.closest('.ui-tooltip-anchor')?.querySelector('[role="tooltip"]')?.hasAttribute('data-open')).toBe(
    false,
  )

  fireEvent.keyDown(document.activeElement as HTMLElement, { key: 'Escape' })
  expect(shell.dataset.drawer).toBe('closed')
})

test('an Escape in the new workspace’s dialog, over the drawer, is the dialog’s: the drawer stays', async () => {
  window.history.replaceState(null, '', '/w/1/conversations')
  fakeFetch({
    'GET /api/setup': { body: { needed: false } },
    'GET /api/me': { body: { ...me, can_create_workspace: true } },
    ...pages,
  })
  const { container } = render(<App />)
  await waitForFirstConversation()
  fireEvent.click(screen.getByRole('button', { name: 'Open the menu' }))
  fireEvent.click(within(await openSwitcher()).getByRole('menuitem', { name: 'New workspace' }))
  const field = await screen.findByLabelText(/^Name of the new workspace/)
  expect(document.activeElement).toBe(field)
  fireEvent.keyDown(field, { key: 'Escape' })
  expect(shellOf(container).dataset.drawer).toBe('open')
})

test('a link of the drawer that a page stops (to ask first) still closes the drawer, so its question can be answered', async () => {
  window.history.replaceState(null, '', '/w/1/conversations')
  fakeFetch({ 'GET /api/setup': { body: { needed: false } }, 'GET /api/me': { body: me }, ...pages })
  const { container } = render(<App />)
  await waitForFirstConversation()
  fireEvent.click(screen.getByRole('button', { name: 'Open the menu' }))
  const stop = (e: MouseEvent) => {
    e.preventDefault()
    e.stopPropagation()
  }
  document.addEventListener('click', stop, true)
  try {
    fireEvent.click(within(screen.getByRole('navigation', { name: 'Sections' })).getByRole('link', { name: 'Boards' }))
    expect(window.location.pathname).toBe('/w/1/conversations')
    expect(shellOf(container).dataset.drawer).toBe('closed')
    expect((container.querySelector('main') as HTMLElement).hasAttribute('inert')).toBe(false)
  } finally {
    document.removeEventListener('click', stop, true)
  }
})

test('picking a page in the drawer moves focus to the page', async () => {
  window.history.replaceState(null, '', '/w/1/conversations')
  fakeFetch({ 'GET /api/setup': { body: { needed: false } }, 'GET /api/me': { body: me }, ...pages })
  const { container } = render(<App />)
  await waitFor(() => expect(screen.queryByText('Loading…')).toBeNull())
  await waitForFirstConversation()
  fireEvent.click(screen.getByRole('button', { name: 'Open the menu' }))
  const real = HTMLElement.prototype.focus
  const inertWhenFocused: boolean[] = []
  const focus = vi.spyOn(HTMLElement.prototype, 'focus').mockImplementation(function (this: HTMLElement, options) {
    if (this.tagName === 'MAIN') inertWhenFocused.push(this.hasAttribute('inert'))
    real.call(this, options)
  })
  fireEvent.click(within(screen.getByRole('navigation', { name: 'Sections' })).getByRole('link', { name: 'Boards' }))
  await waitFor(() => expect(document.activeElement).toBe(container.querySelector('main')))
  expect(inertWhenFocused).toEqual([false])
  focus.mockRestore()
})

test('the skip link is the first stop and moves focus to the page', async () => {
  window.history.replaceState(null, '', '/w/1/conversations')
  fakeFetch({ 'GET /api/setup': { body: { needed: false } }, 'GET /api/me': { body: me }, ...pages })
  const { container } = render(<App />)
  const skip = await screen.findByRole('button', { name: 'Skip to the content' })
  expect(shellOf(container).firstElementChild).toBe(skip)
  fireEvent.click(skip)
  expect(document.activeElement).toBe(container.querySelector('main'))
  expect(window.location.pathname).toBe('/w/1/conversations')
})

test('the account menu shows who is signed in and leads to the install guidance', async () => {
  window.history.replaceState(null, '', '/w/1/conversations')
  fakeFetch({ 'GET /api/setup': { body: { needed: false } }, 'GET /api/me': { body: me }, ...pages })
  render(<App />)
  const account = await screen.findByRole('button', { name: /^Account: Owner/ })
  expect(account.textContent).toContain('owner@example.com')
  fireEvent.click(within(await openAccount()).getByRole('menuitem', { name: 'How to install the app' }))
  await screen.findByRole('heading', { name: 'Install the app' })
  expect(window.location.pathname).toBe('/w/1/settings/install')
})

test('the account menu opens your profile', async () => {
  window.history.replaceState(null, '', '/w/1/conversations')
  fakeFetch({ 'GET /api/setup': { body: { needed: false } }, 'GET /api/me': { body: me }, ...pages })
  render(<App />)
  fireEvent.click(within(await openAccount()).getByRole('menuitem', { name: 'Your account' }))
  await screen.findByRole('heading', { name: 'Profile' })
  expect(window.location.pathname).toBe('/w/1/settings/profile')
})

test('the focus leaving the account menu by Tab closes it', async () => {
  window.history.replaceState(null, '', '/w/1/conversations')
  fakeFetch({ 'GET /api/setup': { body: { needed: false } }, 'GET /api/me': { body: me }, ...pages })
  render(<App />)
  await waitForFirstConversation()
  const account = screen.getByRole('button', { name: /^Account: Owner/ })
  const menu = await openAccount()
  fireEvent.keyDown(within(menu).getAllByRole('menuitemradio')[0], { key: 'Tab' })
  expect(screen.queryByRole('menu')).toBeNull()
  expect(account.getAttribute('aria-expanded')).toBe('false')
})

test('Escape closes the account menu and gives focus back to its button; a press outside closes it too', async () => {
  window.history.replaceState(null, '', '/w/1/conversations')
  fakeFetch({ 'GET /api/setup': { body: { needed: false } }, 'GET /api/me': { body: me }, ...pages })
  const { container } = render(<App />)
  await waitForFirstConversation()
  const account = screen.getByRole('button', { name: /^Account: Owner/ })
  const menu = await openAccount()
  expect(document.activeElement).toBe(within(menu).getByRole('menuitem', { name: 'Your account' }))
  fireEvent.keyDown(document.activeElement as HTMLElement, { key: 'Escape' })
  expect(screen.queryByRole('menu')).toBeNull()
  expect(document.activeElement).toBe(account)

  await openAccount()
  fireEvent.pointerDown(container.querySelector('main') as HTMLElement)
  expect(screen.queryByRole('menu')).toBeNull()
})

test('"New workspace" is offered only when the server lets the person, and switches to the one made', async () => {
  window.history.replaceState(null, '', '/w/1/conversations')
  const side = madeWorkspace(9, 'Side project')
  const calls = fakeFetch({
    'GET /api/setup': { body: { needed: false } },
    'GET /api/me': side.read,
    'POST /api/workspaces': side.post,
    'GET /api/workspaces/9/conversations': { body: { conversations: [] } },
    ...pages,
  })
  render(<App />)
  await screen.findByRole('navigation', { name: 'Sections' })

  fireEvent.click(within(await openSwitcher()).getByRole('menuitem', { name: 'New workspace' }))
  const dialog = await screen.findByRole('dialog', { name: 'New workspace' })
  fireEvent.change(within(dialog).getByLabelText(/^Name of the new workspace/), {
    target: { value: '  Side project ' },
  })
  fireEvent.click(within(dialog).getByRole('button', { name: 'Create workspace' }))

  await waitFor(() => expect(window.location.pathname).toBe('/w/9/conversations'))
  expect(calls.filter((c) => c.path === '/api/workspaces' && c.method === 'POST').map((c) => c.body)).toEqual([
    { name: 'Side project' },
  ])
  expect(calls.find((c) => c.path === '/api/workspaces' && c.method === 'POST')?.headers).toMatchObject({
    'x-taskto-expected-user': String(me.user.id),
  })
  expect(screen.queryByRole('dialog')).toBeNull()
  expect(checked(await openSwitcher('Side project'))).toEqual(['Side project'])
  expect(localStorage.getItem('taskto.workspace')).toBe('9')
})

test('"New workspace" says why a server refused, and is not offered to those it did not allow', async () => {
  window.history.replaceState(null, '', '/w/1/conversations')
  fakeFetch({
    'GET /api/setup': { body: { needed: false } },
    'GET /api/me': { body: { ...me, can_create_workspace: true } },
    'POST /api/workspaces': {
      status: 403,
      body: { error: 'no', code: 'workspace_creation_refused' },
    },
    ...pages,
  })
  render(<App />)
  await screen.findByRole('navigation', { name: 'Sections' })
  fireEvent.click(within(await openSwitcher()).getByRole('menuitem', { name: 'New workspace' }))
  fireEvent.change(screen.getByLabelText(/^Name of the new workspace/), { target: { value: 'X' } })
  fireEvent.click(screen.getByRole('button', { name: 'Create workspace' }))
  expect((await screen.findByRole('alert')).textContent).toBe(
    'This server doesn’t let you create a workspace. Ask the person who runs it.',
  )
  expect(window.location.pathname).toBe('/w/1/conversations')

  cleanup()
  fakeFetch({
    'GET /api/setup': { body: { needed: false } },
    'GET /api/me': { body: { ...me, can_create_workspace: false } },
    ...pages,
  })
  render(<App />)
  await screen.findByRole('navigation', { name: 'Sections' })
  expect(within(await openSwitcher()).queryByRole('menuitem', { name: 'New workspace' })).toBeNull()
})

test('a workspace made after Cancel is said, with a way to open it, and the page stays; a failure after Cancel is not kept', async () => {
  window.history.replaceState(null, '', '/w/1/conversations')
  const held: ((answer: { status: number; body: unknown }) => void)[] = []
  const late = madeWorkspace(9, 'Late')
  fakeFetch({
    'GET /api/setup': { body: { needed: false } },
    'GET /api/me': late.read,
    'POST /api/workspaces': () => new Promise((done) => held.push(done)),
    'GET /api/workspaces/9/conversations': { body: { conversations: [] } },
    ...pages,
  })
  render(<App />)
  await screen.findByRole('navigation', { name: 'Sections' })
  const create = async (name: string) => {
    fireEvent.click(within(await openSwitcher()).getByRole('menuitem', { name: 'New workspace' }))
    const dialog = await screen.findByRole('dialog', { name: 'New workspace' })
    fireEvent.change(within(dialog).getByLabelText(/^Name of the new workspace/), { target: { value: name } })
    fireEvent.click(within(dialog).getByRole('button', { name: 'Create workspace' }))
    await waitFor(() => expect(held).toHaveLength(1))
    fireEvent.click(within(dialog).getByRole('button', { name: 'Cancel' }))
    expect(screen.queryByRole('dialog')).toBeNull()
  }

  await create('Doomed')
  await act(async () => held.shift()?.({ status: 500, body: { error: 'internal error', code: 'internal' } }))
  fireEvent.click(within(await openSwitcher()).getByRole('menuitem', { name: 'New workspace' }))
  const again = await screen.findByRole('dialog', { name: 'New workspace' })
  expect(within(again).queryByRole('alert')).toBeNull()
  expect((within(again).getByLabelText(/^Name of the new workspace/) as HTMLInputElement).value).toBe('')
  fireEvent.click(within(again).getByRole('button', { name: 'Cancel' }))

  await create('Late')
  await act(async () => held.shift()?.(late.post()))
  expect(await screen.findByText('“Late” was created.')).toBeTruthy()
  expect(window.location.pathname).toBe('/w/1/conversations')
  const switcher = await openSwitcher()
  expect(within(switcher).getByRole('menuitemradio', { name: 'Late' })).toBeTruthy()
  fireEvent.keyDown(document.activeElement as HTMLElement, { key: 'Escape' })
  fireEvent.click(screen.getByRole('button', { name: 'Open it' }))
  await waitFor(() => expect(window.location.pathname).toBe('/w/9/conversations'))
})

test('a save that ends after Cancel and a new opening leaves the new opening alone', async () => {
  window.history.replaceState(null, '', '/w/1/conversations')
  const held: ((answer: { status: number; body: unknown }) => void)[] = []
  fakeFetch({
    'GET /api/setup': { body: { needed: false } },
    'GET /api/me': { body: { ...me, can_create_workspace: true } },
    'POST /api/workspaces': () => new Promise((done) => held.push(done)),
    ...pages,
  })
  render(<App />)
  await screen.findByRole('navigation', { name: 'Sections' })
  const openDialog = async () => {
    fireEvent.click(within(await openSwitcher()).getByRole('menuitem', { name: 'New workspace' }))
    return screen.findByRole('dialog', { name: 'New workspace' })
  }
  const first = await openDialog()
  fireEvent.change(within(first).getByLabelText(/^Name of the new workspace/), { target: { value: 'Late' } })
  fireEvent.click(within(first).getByRole('button', { name: 'Create workspace' }))
  await waitFor(() => expect(held).toHaveLength(1))
  fireEvent.click(within(first).getByRole('button', { name: 'Cancel' }))

  const second = await openDialog()
  expect((within(second).getByLabelText(/^Name of the new workspace/) as HTMLInputElement).value).toBe('')
  expect(within(second).getByRole('button', { name: 'Create workspace' }).getAttribute('aria-busy')).toBeNull()

  await act(async () =>
    held.shift()?.({
      status: 201,
      body: {
        workspace: { id: 9, name: 'Late', role: 'admin' },
        user: me.user,
        workspaces: [...me.workspaces, { id: 9, name: 'Late', role: 'admin' }],
        can_create_workspace: true,
        has_password: true,
        password_login: true,
      },
    }),
  )
  expect(await screen.findByText('“Late” was created.')).toBeTruthy()
  expect(screen.getByRole('dialog', { name: 'New workspace' })).toBeTruthy()
  expect(window.location.pathname).toBe('/w/1/conversations')
})

test('an error from a save stays until the dialog is opened again', async () => {
  window.history.replaceState(null, '', '/w/1/conversations')
  fakeFetch({
    'GET /api/setup': { body: { needed: false } },
    'GET /api/me': { body: { ...me, can_create_workspace: true } },
    'POST /api/workspaces': { status: 403, body: { error: 'no', code: 'workspace_creation_refused' } },
    ...pages,
  })
  render(<App />)
  await screen.findByRole('navigation', { name: 'Sections' })
  fireEvent.click(within(await openSwitcher()).getByRole('menuitem', { name: 'New workspace' }))
  fireEvent.change(screen.getByLabelText(/^Name of the new workspace/), { target: { value: 'X' } })
  fireEvent.click(screen.getByRole('button', { name: 'Create workspace' }))
  await screen.findByRole('alert')
  fireEvent.click(screen.getByRole('button', { name: 'Cancel' }))
  fireEvent.click(within(await openSwitcher()).getByRole('menuitem', { name: 'New workspace' }))
  await screen.findByRole('dialog', { name: 'New workspace' })
  expect(screen.queryByRole('alert')).toBeNull()
})

test('a workspace made after the person logged out does not bring the shell back', async () => {
  window.history.replaceState(null, '', '/w/1/conversations')
  let release: () => void = () => {}
  const held = new Promise<void>((resolve) => {
    release = resolve
  })
  fakeFetch({
    'GET /api/setup': { body: { needed: false } },
    'GET /api/me': { body: { ...me, can_create_workspace: true } },
    'POST /api/workspaces': async () => {
      await held
      return {
        status: 201,
        body: { workspace: { id: 9, name: 'Late', role: 'admin' }, user: me.user, workspaces: me.workspaces },
      }
    },
    'POST /api/logout': { status: 204 },
    ...pages,
  })
  render(<App />)
  await screen.findByRole('navigation', { name: 'Sections' })
  fireEvent.click(within(await openSwitcher()).getByRole('menuitem', { name: 'New workspace' }))
  fireEvent.change(screen.getByLabelText(/^Name of the new workspace/), { target: { value: 'Late' } })
  fireEvent.click(screen.getByRole('button', { name: 'Create workspace' }))
  fireEvent.click(within(await openAccount()).getByRole('menuitem', { name: 'Sign out' }))
  await screen.findByRole('heading', { name: 'Sign in' })
  await act(async () => {
    release()
    await held
  })
  expect(screen.getByRole('heading', { name: 'Sign in' })).toBeTruthy()
  expect(screen.queryByRole('navigation', { name: 'Sections' })).toBeNull()
})

test('someone with no workspace is offered "New workspace" when the server lets them', async () => {
  window.history.replaceState(null, '', '/')
  const mine = madeWorkspace(9, 'Mine', [])
  const calls = fakeFetch({
    'GET /api/setup': { body: { needed: false } },
    'GET /api/me': mine.read,
    'POST /api/workspaces': mine.post,
    ...pages,
  })
  render(<App />)
  await screen.findByRole('heading', { level: 1, name: 'No workspace yet' })
  expect(screen.getByRole('button', { name: 'Sign out' })).toBeTruthy()
  fireEvent.click(screen.getByRole('button', { name: 'Create workspace' }))
  const dialog = screen.getByRole('dialog', { name: 'New workspace' })
  fireEvent.change(within(dialog).getByLabelText(/Name of the new workspace/), { target: { value: ' Mine ' } })
  fireEvent.click(within(dialog).getByRole('button', { name: 'Create workspace' }))
  await screen.findByRole('navigation', { name: 'Sections' })
  expect(calls.find((c) => c.method === 'POST' && c.path === '/api/workspaces')?.body).toEqual({ name: 'Mine' })
  expect(window.location.pathname).toBe('/w/9/conversations')

  cleanup()
  fakeFetch({
    'GET /api/setup': { body: { needed: false } },
    'GET /api/me': { body: { user: me.user, workspaces: [], can_create_workspace: false } },
  })
  render(<App />)
  await screen.findByText(/signed in as owner@example.com/)
  expect(screen.queryByRole('button', { name: 'New workspace' })).toBeNull()
})

const created = (id: number, name: string) => ({
  status: 201,
  body: {
    workspace: { id, name, role: 'admin' },
    user: me.user,
    workspaces: [...me.workspaces, { id, name, role: 'admin' }],
    can_create_workspace: true,
    has_password: true,
    password_login: true,
  },
})

function heldCreate(extra: Record<string, unknown> = {}) {
  const held: ((answer: { status: number; body: unknown }) => void)[] = []
  fakeFetch({
    'GET /api/setup': { body: { needed: false } },
    'GET /api/me': { body: { ...me, can_create_workspace: true } },
    'POST /api/workspaces': () => new Promise((done) => held.push(done)),
    'POST /api/logout': { status: 204 },
    'GET /api/workspaces/9/conversations': { body: { conversations: [] } },
    ...pages,
    ...extra,
  })
  return held
}

async function submitNewWorkspace(name: string): Promise<HTMLElement> {
  fireEvent.click(within(await openSwitcher()).getByRole('menuitem', { name: 'New workspace' }))
  const dialog = await screen.findByRole('dialog', { name: 'New workspace' })
  fireEvent.change(within(dialog).getByLabelText(/^Name of the new workspace/), { target: { value: name } })
  fireEvent.click(within(dialog).getByRole('button', { name: 'Create workspace' }))
  return dialog
}

test('a workspace made after Cancel and a logout is not said on the login screen, and the address stays', async () => {
  window.history.replaceState(null, '', '/w/1/conversations')
  const held = heldCreate()
  render(<App />)
  await screen.findByRole('navigation', { name: 'Sections' })
  const dialog = await submitNewWorkspace('Secret Project Alpha')
  await waitFor(() => expect(held).toHaveLength(1))
  fireEvent.click(within(dialog).getByRole('button', { name: 'Cancel' }))
  fireEvent.click(within(await openAccount()).getByRole('menuitem', { name: 'Sign out' }))
  await screen.findByRole('heading', { name: 'Sign in' })
  const address = window.location.pathname

  await act(async () => held.shift()?.(created(9, 'Secret Project Alpha')))
  expect(screen.queryByText(/Secret Project Alpha/)).toBeNull()
  expect(screen.queryByRole('button', { name: 'Open it' })).toBeNull()
  expect(window.location.pathname).toBe(address)
  expect(screen.getByRole('heading', { name: 'Sign in' })).toBeTruthy()
})

test('a workspace made after the session was lost with the dialog open neither opens it nor says it', async () => {
  window.history.replaceState(null, '', '/w/1/conversations')
  const held = heldCreate({ 'GET /api/expired': { status: 401, body: { error: 'not logged in' } } })
  render(<App />)
  await screen.findByRole('navigation', { name: 'Sections' })
  await submitNewWorkspace('Secret Project Alpha')
  await waitFor(() => expect(held).toHaveLength(1))
  await act(() => api('/api/expired').catch(() => {}))
  await screen.findByRole('heading', { name: 'Sign in' })

  await act(async () => held.shift()?.(created(9, 'Secret Project Alpha')))
  expect(window.location.pathname).toBe('/w/1/conversations')
  expect(screen.queryByText(/Secret Project Alpha/)).toBeNull()
  expect(screen.getByRole('heading', { name: 'Sign in' })).toBeTruthy()
})

test('Cancel then reopened at once: a first save that fails leaves the new opening clean', async () => {
  window.history.replaceState(null, '', '/w/1/conversations')
  const held = heldCreate()
  render(<App />)
  await screen.findByRole('navigation', { name: 'Sections' })
  const first = await submitNewWorkspace('First Try')
  await waitFor(() => expect(held).toHaveLength(1))
  fireEvent.click(within(first).getByRole('button', { name: 'Cancel' }))
  fireEvent.click(within(await openSwitcher()).getByRole('menuitem', { name: 'New workspace' }))
  const second = await screen.findByRole('dialog', { name: 'New workspace' })
  expect(within(second).getByRole('button', { name: 'Create workspace' }).getAttribute('aria-busy')).toBeNull()
  fireEvent.change(within(second).getByLabelText(/^Name of the new workspace/), { target: { value: 'Second' } })

  await act(async () => held.shift()?.({ status: 500, body: { error: 'internal error', code: 'internal' } }))
  expect(within(second).queryByRole('alert')).toBeNull()
  expect((within(second).getByLabelText(/^Name of the new workspace/) as HTMLInputElement).value).toBe('Second')
  expect(within(second).getByRole('button', { name: 'Create workspace' }).getAttribute('aria-busy')).toBeNull()
  expect(window.location.pathname).toBe('/w/1/conversations')
})

test('a toast of the session goes when the person logs out', async () => {
  window.history.replaceState(null, '', '/w/1/conversations')
  const held = heldCreate()
  render(<App />)
  await screen.findByRole('navigation', { name: 'Sections' })
  const dialog = await submitNewWorkspace('Late')
  await waitFor(() => expect(held).toHaveLength(1))
  fireEvent.click(within(dialog).getByRole('button', { name: 'Cancel' }))
  await act(async () => held.shift()?.(created(9, 'Late')))
  expect(await screen.findByText('“Late” was created.')).toBeTruthy()

  fireEvent.click(within(await openAccount()).getByRole('menuitem', { name: 'Sign out' }))
  await screen.findByRole('heading', { name: 'Sign in' })
  expect(screen.queryByText('“Late” was created.')).toBeNull()
})

test('a language save refused after logout writes nothing and says nothing, even into the next session', async () => {
  window.history.replaceState(null, '', '/w/1/settings/profile')
  const other = { ...me, user: { id: 2, email: 'second@example.com', name: 'Second', locale: 'pt-BR' } }
  let refuse: () => void = () => {}
  let session: Me | null = me as Me
  const calls = fakeFetch({
    'GET /api/setup': { body: { needed: false } },
    'GET /api/me': () => (session ? { body: session } : { status: 401, body: { error: 'not logged in' } }),
    'PATCH /api/me': () =>
      new Promise((done) => {
        refuse = () => done({ status: 500, body: { error: 'internal error', code: 'internal' } })
      }),
    'POST /api/logout': () => {
      session = null
      return { status: 204 }
    },
    'POST /api/login': () => {
      session = other as Me
      return { body: other }
    },
    ...pages,
  })
  render(<App />)
  await pickInAccount('Português (Brasil)')
  await waitFor(() => expect(calls.filter((c) => c.method === 'PATCH')).toHaveLength(1))
  fireEvent.click(within(await openAccount()).getByRole('menuitem', { name: 'Sair' }))
  await screen.findByRole('heading', { name: 'Entrar' })

  fireEvent.change(screen.getByLabelText('E-mail'), { target: { value: 'second@example.com' } })
  fireEvent.change(screen.getByLabelText('Senha'), { target: { value: 'their password' } })
  fireEvent.click(screen.getByRole('button', { name: 'Entrar' }))
  await screen.findByRole('navigation', { name: 'Seções' })
  const stored = localStorage.getItem('taskto.locale')

  await act(async () => refuse())
  expect(screen.queryByText(/^(Não foi salvo|Not saved): /)).toBeNull()
  expect(screen.getByRole('navigation', { name: 'Seções' })).toBeTruthy()
  expect(document.documentElement.lang).toBe('pt-BR')
  expect(localStorage.getItem('taskto.locale')).toBe(stored)
  expect(calls.filter((c) => c.method === 'PATCH')).toHaveLength(1)
  await act(() => setPreferences({ user: null }))
})

test('a language save refused on the login screen writes nothing and says nothing', async () => {
  window.history.replaceState(null, '', '/w/1/settings/profile')
  let refuse: () => void = () => {}
  fakeFetch({
    'GET /api/setup': { body: { needed: false } },
    'GET /api/me': { body: me },
    'PATCH /api/me': () =>
      new Promise((done) => {
        refuse = () => done({ status: 500, body: { error: 'internal error', code: 'internal' } })
      }),
    'POST /api/logout': { status: 204 },
    ...pages,
  })
  render(<App />)
  await pickInAccount('Português (Brasil)')
  await screen.findByRole('navigation', { name: 'Seções' })
  fireEvent.click(within(await openAccount()).getByRole('menuitem', { name: 'Sair' }))
  await screen.findByRole('heading', { name: 'Entrar' })
  const stored = localStorage.getItem('taskto.locale')
  const lang = document.documentElement.lang

  await act(async () => refuse())
  expect(screen.queryByText(/^(Não foi salvo|Not saved): /)).toBeNull()
  expect(localStorage.getItem('taskto.locale')).toBe(stored)
  expect(document.documentElement.lang).toBe(lang)
  await act(() => setPreferences({ user: null }))
})

test('a language picked while another is saved is still sent when the shell goes within the session', async () => {
  window.history.replaceState(null, '', '/w/1/settings/profile')
  const held: (() => void)[] = []
  const calls = fakeFetch({
    'PATCH /api/me': () => new Promise((done) => held.push(() => done({ status: 200, body: {} }))),
    ...pages,
  })
  const { unmount } = render(<Shell me={me as Me} onLogout={() => {}} />)
  const patches = () => calls.filter((c) => c.method === 'PATCH').map((c) => c.body)
  await pickInAccount('Português (Brasil)')
  await waitFor(() => expect(patches()).toEqual([{ locale: 'pt-BR' }]))
  await pickInAccount('English')
  unmount()
  await act(async () => held.shift()?.())
  await waitFor(() => expect(patches()).toEqual([{ locale: 'pt-BR' }, { locale: 'en' }]))
  await act(async () => held.shift()?.())
  await act(() => setPreferences({ user: null }))
})

test('a workspace made while the shell is gone reads and publishes nothing, and opens nothing', async () => {
  window.history.replaceState(null, '', '/w/1/conversations')
  const held: ((answer: { status: number; body: unknown }) => void)[] = []
  const calls = fakeFetch({
    'POST /api/workspaces': () => new Promise((done) => held.push(done)),
    ...pages,
  })
  const onMe = vi.fn()
  const { unmount } = render(<Shell me={{ ...me, can_create_workspace: true } as Me} onLogout={() => {}} onMe={onMe} />)
  const dialog = await submitNewWorkspace('Late')
  await waitFor(() => expect(held).toHaveLength(1))
  fireEvent.click(within(dialog).getByRole('button', { name: 'Cancel' }))
  unmount()
  await act(async () => held.shift()?.(created(9, 'Late')))
  expect(onMe).not.toHaveBeenCalled()
  expect(calls.filter((c) => c.method === 'GET' && c.path === '/api/me')).toHaveLength(0)
  expect(window.location.pathname).toBe('/w/1/conversations')
})

const second = { ...me, user: { id: 2, email: 'second@example.com', name: 'Second' } }

function twoPeople(extra: Record<string, Parameters<typeof fakeFetch>[0][string]> = {}) {
  let who: unknown = { ...me, can_create_workspace: true, has_password: true, password_login: true, session: 'login-1' }
  const calls = fakeFetch({
    'GET /api/setup': { body: { needed: false } },
    'GET /api/me': () => (who ? { body: who } : { status: 401, body: { error: 'not logged in' } }),
    'POST /api/logout': () => {
      who = null
      return { status: 204 }
    },
    'POST /api/login': () => {
      who = second
      return { body: second }
    },
    'POST /api/workspaces': () => new Promise(() => {}),
    ...pages,
    ...extra,
  })
  return { calls, signedOut: () => (who = null) }
}

async function signInSecond() {
  await screen.findByRole('heading', { name: 'Sign in' })
  fireEvent.change(screen.getByLabelText('Email'), { target: { value: 'second@example.com' } })
  fireEvent.change(screen.getByLabelText('Password'), { target: { value: 'their password' } })
  fireEvent.click(screen.getByRole('button', { name: 'Sign in' }))
  await screen.findByRole('button', { name: /^Account: Second/ })
}

async function firstPersonsToast() {
  render(
    <>
      <Toaster />
      <App />
    </>,
  )
  await screen.findByRole('navigation', { name: 'Sections' })
  act(() => {
    toast({
      message: 'Plans of the first person',
      action: { label: 'Open it', onClick: () => navigate('/w/1/boards') },
    })
  })
  expect(await screen.findByText('Plans of the first person')).toBeTruthy()
}

for (const ending of ['logs out', 'loses the session', 'is replaced from another tab'] as const) {
  test(`when the first person ${ending}, their toast goes and the next person never sees it`, async () => {
    window.history.replaceState(null, '', '/w/1/conversations')
    const people = twoPeople({ 'GET /api/expired': { status: 401, body: { error: 'not logged in' } } })
    await firstPersonsToast()
    if (ending === 'logs out') {
      fireEvent.click(within(await openAccount()).getByRole('menuitem', { name: 'Sign out' }))
      await screen.findByRole('heading', { name: 'Sign in' })
    } else if (ending === 'loses the session') {
      people.signedOut()
      await act(() => api('/api/expired').catch(() => {}))
    } else {
      act(() => {
        localStorage.setItem('taskto:offline-last', JSON.stringify({ id: 2, name: 'Second' }))
        window.dispatchEvent(
          new StorageEvent('storage', {
            key: 'taskto:offline-last',
            newValue: localStorage.getItem('taskto:offline-last'),
          }),
        )
      })
      expect(await screen.findByText('The account changed')).toBeTruthy()
    }
    expect(screen.queryByText('Plans of the first person')).toBeNull()
    if (ending === 'is replaced from another tab') return
    await signInSecond()
    expect(screen.queryByText('Plans of the first person')).toBeNull()
  })
}

test('once signing out is certain the shell and the toast’s button are gone, while signing out still waits', async () => {
  window.history.replaceState(null, '', '/w/1/conversations')
  let finish: (() => void) | null = null
  twoPeople({
    'POST /api/logout': () =>
      new Promise((done) => {
        finish = () => done({ status: 204 })
      }),
  })
  await firstPersonsToast()
  fireEvent.click(within(await openAccount()).getByRole('menuitem', { name: 'Sign out' }))
  expect(await screen.findByText('Signing out…')).toBeTruthy()
  expect(screen.queryByRole('navigation', { name: 'Sections' })).toBeNull()
  expect(screen.queryByRole('button', { name: 'Open it' })).toBeNull()
  await waitFor(() => expect(finish).not.toBeNull())
  await act(async () => finish?.())
  await screen.findByRole('heading', { name: 'Sign in' })
  expect(window.location.pathname).toBe('/w/1/conversations')
})

test('a slow request of the first person answered 401 after the next signed in doesn’t sign the next out', async () => {
  window.history.replaceState(null, '', '/w/1/conversations')
  let answer: () => void = () => {}
  const people = twoPeople({
    'POST /api/workspaces/1/conversations': () =>
      new Promise((done) => {
        answer = () => done({ status: 401, body: { error: 'not logged in' } })
      }),
  })
  render(<App />)
  fireEvent.click(await screen.findByRole('button', { name: 'New' }))
  await waitFor(() =>
    expect(people.calls.some((c) => c.method === 'POST' && c.path.endsWith('/conversations'))).toBe(true),
  )
  fireEvent.click(within(await openAccount()).getByRole('menuitem', { name: 'Sign out' }))
  await signInSecond()
  await act(async () => answer())
  await new Promise((r) => setTimeout(r, 20))
  expect(screen.getByRole('button', { name: /^Account: Second/ })).toBeTruthy()
  expect(screen.queryByRole('heading', { name: 'Sign in' })).toBeNull()
})

test('a language save the server answers 401 (the session gone) writes nothing more and says nothing', async () => {
  window.history.replaceState(null, '', '/w/1/settings/profile')
  let refuse: () => void = () => {}
  twoPeople({
    'PATCH /api/me': () =>
      new Promise((done) => {
        refuse = () => done({ status: 401, body: { error: 'not logged in' } })
      }),
  })
  render(<App />)
  await pickInAccount('Português (Brasil)')
  await screen.findByRole('navigation', { name: 'Seções' })
  const stored = localStorage.getItem('taskto.locale')
  await act(async () => refuse())
  await screen.findByRole('heading', { name: 'Entrar' })
  await new Promise((r) => setTimeout(r, 50))
  expect(localStorage.getItem('taskto.locale')).toBe(stored)
  expect(document.documentElement.lang).toBe('pt-BR')
  expect(screen.queryByText(/^(Não foi salvo|Not saved): /)).toBeNull()
  await act(() => setPreferences({ user: null }))
})

test('a log out the server refuses as another account’s shows that the account changed, never a stuck shell', async () => {
  window.history.replaceState(null, '', '/w/1/conversations')
  twoPeople({
    'POST /api/logout': { status: 409, body: { error: 'another account', code: 'session_account_changed' } },
  })
  render(<App />)
  fireEvent.click(within(await openAccount()).getByRole('menuitem', { name: 'Sign out' }))
  expect(await screen.findByText('The account changed')).toBeTruthy()
  expect(screen.queryByRole('navigation', { name: 'Sections' })).toBeNull()
})

test('a workspace made while the shell went within the session, with the dialog still open, opens nothing', async () => {
  window.history.replaceState(null, '', '/w/1/conversations')
  const held: ((answer: { status: number; body: unknown }) => void)[] = []
  fakeFetch({ 'POST /api/workspaces': () => new Promise((done) => held.push(done)), ...pages })
  beginSession(1)
  const { unmount } = render(
    <Shell me={{ ...me, can_create_workspace: true } as Me} onLogout={() => {}} onMe={() => {}} />,
  )
  await submitNewWorkspace('Late')
  await waitFor(() => expect(held).toHaveLength(1))
  unmount()
  await act(async () => held.shift()?.(created(9, 'Late')))
  expect(window.location.pathname).toBe('/w/1/conversations')
})

test('a language pick names the account it is for, so it can’t change another person’s if the browser’s session changed', async () => {
  window.history.replaceState(null, '', '/w/1/settings/profile')
  const people = twoPeople({ 'PATCH /api/me': { body: me } })
  render(<App />)
  await pickInAccount('Português (Brasil)')
  await waitFor(() => expect(people.calls.some((c) => c.method === 'PATCH')).toBe(true))
  expect(people.calls.find((c) => c.method === 'PATCH')?.headers).toMatchObject({ 'x-taskto-expected-user': '1' })
  await act(() => setPreferences({ user: null }))
})

test('a menu drawn again while a pick is saved shows that pick and joins its queue, not a second one', async () => {
  window.history.replaceState(null, '', '/w/1/settings/profile')
  const held: (() => void)[] = []
  const calls = fakeFetch({
    'PATCH /api/me': () => new Promise((done) => held.push(() => done({ status: 200, body: {} }))),
    ...pages,
  })
  beginSession(1)
  const first = render(<Shell me={me as Me} onLogout={() => {}} />)
  const patches = () => calls.filter((c) => c.method === 'PATCH').map((c) => c.body)
  await pickInAccount('Português (Brasil)')
  await waitFor(() => expect(patches()).toEqual([{ locale: 'pt-BR' }]))
  first.unmount()
  render(<Shell me={me as Me} onLogout={() => {}} />)
  expect((await languageSelect()).value).toBe('pt-BR')
  await pickInAccount('English')
  await screen.findByRole('navigation', { name: 'Sections' })
  expect(patches()).toEqual([{ locale: 'pt-BR' }])
  await act(async () => held.shift()?.())
  await waitFor(() => expect(patches()).toEqual([{ locale: 'pt-BR' }, { locale: 'en' }]))
  await act(async () => held.shift()?.())
  await act(() => setPreferences({ user: null }))
})

test('a menu drawn again with the account’s older value keeps the save the queue knows was accepted', async () => {
  window.history.replaceState(null, '', '/w/1/settings/profile')
  const answers: ((ok: boolean) => void)[] = []
  const calls = fakeFetch({
    'PATCH /api/me': () =>
      new Promise((done) =>
        answers.push((ok) =>
          done(ok ? { status: 200, body: {} } : { status: 500, body: { error: 'internal error', code: 'internal' } }),
        ),
      ),
    ...pages,
  })
  beginSession(1)
  const first = render(<Shell me={me as Me} onLogout={() => {}} />)
  const patches = () => calls.filter((c) => c.method === 'PATCH').map((c) => c.body)
  await pickInAccount('Português (Brasil)')
  await waitFor(() => expect(patches()).toEqual([{ locale: 'pt-BR' }]))
  await act(async () => answers.shift()?.(true))
  await pickInAccount('English')
  await waitFor(() => expect(patches()).toHaveLength(2))
  await pickInAccount(/^Automatic/)
  first.unmount()
  render(<Shell me={me as Me} onLogout={() => {}} />)
  await act(async () => answers.shift()?.(false))
  await waitFor(() => expect(patches()).toEqual([{ locale: 'pt-BR' }, { locale: 'en' }, { locale: '' }]))
  await act(async () => answers.shift()?.(true))
  await act(() => setPreferences({ user: null }))
})

test('a 401 while the logout is on its way never opens the login screen before the sign-out is done', async () => {
  window.history.replaceState(null, '', '/w/1/conversations')
  let finish: (() => void) | null = null
  twoPeople({
    'POST /api/logout': () =>
      new Promise((done) => {
        finish = () => done({ status: 204 })
      }),
    'GET /api/expired': { status: 401, body: { error: 'not logged in' } },
  })
  render(<App />)
  fireEvent.click(within(await openAccount()).getByRole('menuitem', { name: 'Sign out' }))
  await waitFor(() => expect(finish).not.toBeNull())
  await act(() => api('/api/expired').catch(() => {}))
  await new Promise((r) => setTimeout(r, 20))
  expect(screen.queryByRole('heading', { name: 'Sign in' })).toBeNull()
  expect(screen.getByText('Signing out…')).toBeTruthy()
  await act(async () => finish?.())
  await screen.findByRole('heading', { name: 'Sign in' })
})

for (const failure of ['no answer', 'a server error'] as const) {
  test(`a logout that gets ${failure} leaves the person signed in, with Try again and Back`, async () => {
    window.history.replaceState(null, '', '/w/1/conversations')
    let fail = true
    const people = twoPeople({
      'POST /api/logout': () => {
        if (!fail) return { status: 204 }
        if (failure === 'no answer') throw new TypeError('Failed to fetch')
        return { status: 500, body: { error: 'internal error', code: 'internal' } }
      },
    })
    render(<App />)
    fireEvent.click(within(await openAccount()).getByRole('menuitem', { name: 'Sign out' }))
    expect(await screen.findByRole('heading', { name: 'Couldn’t sign out' })).toBeTruthy()
    expect(screen.queryByRole('heading', { name: 'Sign in' })).toBeNull()
    fireEvent.click(screen.getByRole('button', { name: 'Back to the app' }))
    await screen.findByRole('navigation', { name: 'Sections' })
    fireEvent.click(within(await openAccount()).getByRole('menuitem', { name: 'Sign out' }))
    await screen.findByRole('heading', { name: 'Couldn’t sign out' })
    fail = false
    fireEvent.click(screen.getByRole('button', { name: 'Try again' }))
    await screen.findByRole('heading', { name: 'Sign in' })
    expect(people.calls.filter((c) => c.path === '/api/logout')).toHaveLength(3)
  })
}

test('a sign-out whose tail answers after a newer session began here touches nothing of it', async () => {
  window.history.replaceState(null, '', '/w/1/conversations')
  let finish: (() => void) | null = null
  twoPeople({
    'POST /api/logout': () =>
      new Promise((done) => {
        finish = () => done({ status: 204 })
      }),
  })
  render(<App />)
  fireEvent.click(within(await openAccount()).getByRole('menuitem', { name: 'Sign out' }))
  await waitFor(() => expect(finish).not.toBeNull())
  act(() => beginSession(2))
  localStorage.setItem('taskto:drafts-of', '2')
  await act(async () => finish?.())
  await new Promise((r) => setTimeout(r, 20))
  expect(screen.queryByRole('heading', { name: 'Sign in' })).toBeNull()
  expect(localStorage.getItem('taskto:drafts-of')).toBe('2')
})

test('a request of this account that the server refuses as another’s ends the page’s session', async () => {
  window.history.replaceState(null, '', '/w/1/conversations')
  twoPeople({ 'POST /api/x': { status: 409, body: { error: 'another account', code: 'session_account_changed' } } })
  render(<App />)
  await screen.findByRole('navigation', { name: 'Sections' })
  await act(() => api('/api/x', { method: 'POST', body: {} }).catch(() => {}))
  expect(await screen.findByText('The account changed')).toBeTruthy()
  expect(screen.queryByRole('navigation', { name: 'Sections' })).toBeNull()
})

test('Sign out over a draft asks the page first, once: kept, nobody is signed out; discarded, the sign-out goes', async () => {
  window.history.replaceState(null, '', '/w/4/boards')
  const calls = fakeFetch({
    'GET /api/setup': { body: { needed: false } },
    'GET /api/me': { body: me },
    'POST /api/logout': { status: 204 },
    'GET /api/workspaces/4/spaces': { body: { spaces: [] } },
  })
  let leave: (() => void) | null = null
  const ask = vi.fn<BeforeLeave>((go) => {
    leave = go
  })
  render(
    <>
      <App />
      <Draft ask={ask} />
    </>,
  )
  await screen.findByRole('heading', { name: 'Boards' })
  fireEvent.click(within(await openAccount()).getByRole('menuitem', { name: 'Sign out' }))
  expect(ask).toHaveBeenCalledTimes(1)
  await act(async () => {})
  expect(calls.some((c) => c.path === '/api/logout')).toBe(false)
  expect(screen.getByRole('heading', { name: 'Boards' })).toBeTruthy()

  fireEvent.click(within(await openAccount()).getByRole('menuitem', { name: 'Sign out' }))
  expect(ask).toHaveBeenCalledTimes(2)
  act(() => leave?.())
  await screen.findByRole('heading', { name: 'Sign in' })
  expect(calls.filter((c) => c.path === '/api/logout')).toHaveLength(1)
  expect(ask).toHaveBeenCalledTimes(2)
})

const runApp = {
  id: 7,
  space_id: 3,
  name: 'Expenses',
  archived_at: null,
  version: 1,
  rows: 0,
  access: {
    roles: ['user'],
    restricted: false,
    view: true,
    design: false,
    publish: false,
    submit: true,
    manage_roles: false,
    read_records: 'all',
    modify_records: 'all',
  },
  live: {
    number: 1,
    definition_version: 1,
    requires: ['component.Column', 'component.Text'],
    definition: { collection: { fields: [{ name: 'description', type: 'string' }] }, actions: {} },
    published_at: '2026-11-18T10:00:00.000Z',
    published_by: { id: 1, name: 'Ann', agent: false },
    live: true,
  },
  unpublished_changes: false,
  draft: { definition_version: 1, requires: [] },
}
const appBase = '/api/workspaces/1/spaces/3/apps/7'
const runRoutes = {
  'GET /api/setup': { body: { needed: false } },
  'GET /api/me': { body: me },
  ...pages,
  'GET /api/workspaces/1/spaces': {
    body: { spaces: [{ id: 3, name: 'Personal', kind: 'private', access: 'write', archived_at: null }] },
  },
  [`GET ${appBase}`]: { body: runApp },
  [`GET ${appBase}/surface?release=1`]: { body: surface },
  [`GET ${appBase}/effects`]: { body: { effects: [], active: 0, failed: 0 } },
  [`GET ${appBase}/records/query`]: { body: { records: [], next_cursor: null, total: 0, aggregates: [] } },
}

test('an app opened by its run address is the whole page: no sidebar, its name in the tab, the address kept', async () => {
  window.history.replaceState(null, '', '/w/1/run/3-7')
  document.title = 'before'
  const calls = fakeFetch(runRoutes)
  render(<App />)
  await screen.findByRole('heading', { level: 1, name: 'Expenses' })
  expect(screen.queryByRole('navigation', { name: 'Sections' })).toBeNull()
  expect(screen.queryByRole('link', { name: 'All apps' })).toBeNull()
  expect(screen.getByRole('main')).toBeTruthy()
  expect(screen.getByRole('button', { name: 'Skip to the content' })).toBeTruthy()
  await waitFor(() => expect(document.title).toBe('Expenses – taskto.ai'))
  expect(window.location.pathname).toBe('/w/1/run/3-7')
  expect(calls.some((c) => c.path.startsWith('/api/workspaces/1/conversations'))).toBe(false)
})

test('the run address keeps the screen, and its link goes to the app inside the shell', async () => {
  window.history.replaceState(null, '', '/w/1/run/3-7-home')
  fakeFetch(runRoutes)
  render(<App />)
  const link = await screen.findByRole('link', { name: 'Open in taskto.ai' })
  expect(link.getAttribute('href')).toBe('/w/1/apps/3-7-home')
})

test('a run address in a workspace the person is not in is not found, and is not sent elsewhere', async () => {
  window.history.replaceState(null, '', '/w/99/run/3-7')
  const calls = fakeFetch(runRoutes)
  render(<App />)
  await screen.findByText('This app wasn’t found')
  expect(screen.queryByRole('navigation', { name: 'Sections' })).toBeNull()
  await act(async () => {})
  expect(window.location.pathname).toBe('/w/99/run/3-7')
  expect(calls.some((c) => c.path.includes('/spaces'))).toBe(false)
  expect(screen.getByRole('link', { name: 'Home' }).getAttribute('href')).toBe('/')
})

test('a run address for a space the person can not see is not found, and asks for no data of the app', async () => {
  window.history.replaceState(null, '', '/w/1/run/8-7')
  const calls = fakeFetch(runRoutes)
  render(<App />)
  await screen.findByText('This app wasn’t found')
  expect(screen.getByRole('link', { name: 'All apps' }).getAttribute('href')).toBe('/w/1/apps')
  await act(async () => {})
  expect(window.location.pathname).toBe('/w/1/run/8-7')
  expect(calls.filter((c) => c.path.includes('/apps/'))).toEqual([])
  expect(screen.queryByRole('heading', { level: 1, name: 'Expenses' })).toBeNull()
})

test('a run address that is not an app is the shell’s own: it goes to the conversations', async () => {
  window.history.replaceState(null, '', '/w/1/run/x')
  fakeFetch(runRoutes)
  render(<App />)
  await screen.findByRole('navigation', { name: 'Sections' })
  await waitFor(() => expect(window.location.pathname).toBe('/w/1/conversations'))
})

test('opened signed out, a run address asks for the login and then shows the app', async () => {
  window.history.replaceState(null, '', '/w/1/run/3-7')
  let session = false
  fakeFetch({
    ...runRoutes,
    'GET /api/me': () => (session ? { body: me } : { status: 401, body: { error: 'not logged in' } }),
    'POST /api/login': () => {
      session = true
      return { body: me }
    },
  })
  render(<App />)
  await screen.findByRole('heading', { name: 'Sign in' })
  fireEvent.change(screen.getByLabelText('Email'), { target: { value: 'owner@example.com' } })
  fireEvent.change(screen.getByLabelText('Password'), { target: { value: 'right password!' } })
  fireEvent.click(screen.getByRole('button', { name: 'Sign in' }))
  await screen.findByRole('heading', { level: 1, name: 'Expenses' })
  expect(window.location.pathname).toBe('/w/1/run/3-7')
  expect(screen.queryByRole('navigation', { name: 'Sections' })).toBeNull()
})

test('an open app is gone, with its name, its form and its title, when the server says the person lost the space', async () => {
  window.history.replaceState(null, '', '/w/1/run/3-7')
  document.title = 'before'
  let kept = true
  const calls = fakeFetch({
    ...runRoutes,
    'GET /api/workspaces/1/spaces': () => ({
      body: { spaces: kept ? [{ id: 3, name: 'Personal', kind: 'private', access: 'write', archived_at: null }] : [] },
    }),
    [`POST ${appBase}/actions`]: () => ({ status: 404, body: { error: 'Space not found', code: 'space_not_found' } }),
  })
  render(<App />)
  await screen.findByRole('heading', { level: 1, name: 'Expenses' })
  await waitFor(() => expect(document.title).toBe('Expenses – taskto.ai'))
  const spaceReads = () => calls.filter((c) => c.path === '/api/workspaces/1/spaces').length
  expect(spaceReads()).toBe(1)

  kept = false
  await act(async () => {
    await api(`${appBase}/actions`, { method: 'POST', body: {} }).catch(() => undefined)
  })
  await screen.findByText('This app wasn’t found')
  expect(screen.queryByRole('heading', { level: 1, name: 'Expenses' })).toBeNull()
  expect(screen.queryByRole('region', { name: 'Expenses' })).toBeNull()
  expect(document.title).toBe('before')
  expect(window.location.pathname).toBe('/w/1/run/3-7')
})

test('a denial that arrives while an earlier check for access is still out wins over that check’s reply', async () => {
  window.history.replaceState(null, '', '/w/1/run/3-7')
  document.title = 'before'
  let kept = true
  let release: () => void = () => {}
  let holdNext = false
  const calls = fakeFetch({
    ...runRoutes,
    'GET /api/workspaces/1/spaces': async () => {
      const authorized = { spaces: [{ id: 3, name: 'Personal', kind: 'private', access: 'write', archived_at: null }] }
      if (holdNext) {
        holdNext = false
        await new Promise<void>((resolve) => {
          release = resolve
        })
        return { body: authorized }
      }
      return { body: kept ? authorized : { spaces: [] } }
    },
    [`POST ${appBase}/actions`]: () => ({ status: 404, body: { error: 'Space not found', code: 'space_not_found' } }),
  })
  render(<App />)
  await screen.findByRole('heading', { level: 1, name: 'Expenses' })
  await waitFor(() => expect(document.title).toBe('Expenses – taskto.ai'))
  const spaceReads = () => calls.filter((c) => c.path === '/api/workspaces/1/spaces').length

  holdNext = true
  await act(async () => {
    window.dispatchEvent(new Event('focus'))
  })
  await waitFor(() => expect(spaceReads()).toBe(2))

  kept = false
  await act(async () => {
    await api(`${appBase}/actions`, { method: 'POST', body: {} }).catch(() => undefined)
  })
  await act(async () => {
    release()
  })
  await screen.findByText('This app wasn’t found')
  expect(screen.queryByRole('heading', { level: 1, name: 'Expenses' })).toBeNull()
  expect(document.title).toBe('before')
  await act(async () => {})
  await act(async () => {})
  expect(spaceReads()).toBe(3)
})

test('an open app that is back in the foreground asks again, and is gone when the space is', async () => {
  window.history.replaceState(null, '', '/w/1/run/3-7')
  let kept = true
  const calls = fakeFetch({
    ...runRoutes,
    'GET /api/workspaces/1/spaces': () => ({
      body: { spaces: kept ? [{ id: 3, name: 'Personal', kind: 'private', access: 'write', archived_at: null }] : [] },
    }),
  })
  render(<App />)
  await screen.findByRole('heading', { level: 1, name: 'Expenses' })
  const spaceReads = () => calls.filter((c) => c.path === '/api/workspaces/1/spaces').length
  expect(spaceReads()).toBe(1)

  await act(async () => {
    window.dispatchEvent(new Event('focus'))
  })
  await waitFor(() => expect(spaceReads()).toBe(2))
  expect(screen.getByRole('heading', { level: 1, name: 'Expenses' })).toBeTruthy()

  kept = false
  await act(async () => {
    window.dispatchEvent(new Event('focus'))
  })
  await screen.findByText('This app wasn’t found')
  expect(screen.queryByRole('heading', { level: 1, name: 'Expenses' })).toBeNull()
})

test('an open app stays when the check for access fails for a reason that is not the loss of it', async () => {
  window.history.replaceState(null, '', '/w/1/run/3-7')
  let down = false
  fakeFetch({
    ...runRoutes,
    'GET /api/workspaces/1/spaces': () =>
      down
        ? { status: 500, body: { error: 'broken' } }
        : { body: { spaces: [{ id: 3, name: 'Personal', kind: 'private', access: 'write', archived_at: null }] } },
  })
  render(<App />)
  await screen.findByRole('heading', { level: 1, name: 'Expenses' })
  down = true
  await act(async () => {
    window.dispatchEvent(new Event('focus'))
  })
  await act(async () => {})
  expect(screen.getByRole('heading', { level: 1, name: 'Expenses' })).toBeTruthy()
  expect(screen.queryByText('This app wasn’t found')).toBeNull()
})

test('a denial for another space does not close an open app, even when the check that follows fails', async () => {
  window.history.replaceState(null, '', '/w/1/run/3-7')
  let down = false
  const calls = fakeFetch({
    ...runRoutes,
    'GET /api/workspaces/1/spaces': () =>
      down
        ? { status: 500, body: { error: 'broken' } }
        : { body: { spaces: [{ id: 3, name: 'Personal', kind: 'private', access: 'write', archived_at: null }] } },
    'GET /api/workspaces/1/spaces/9/apps/5': () => ({
      status: 404,
      body: { error: 'Space not found', code: 'space_not_found' },
    }),
  })
  render(<App />)
  await screen.findByRole('heading', { level: 1, name: 'Expenses' })
  const spaceReads = () => calls.filter((c) => c.path === '/api/workspaces/1/spaces').length

  down = true
  await act(async () => {
    await api('/api/workspaces/1/spaces/9/apps/5').catch(() => undefined)
  })
  await act(async () => {})
  await act(async () => {})
  expect(screen.getByRole('heading', { level: 1, name: 'Expenses' })).toBeTruthy()
  expect(screen.queryByText('This app wasn’t found')).toBeNull()
  expect(spaceReads()).toBe(1)
})

test('an open app that was denied is gone even when the check that follows fails, and comes back when a later check confirms access', async () => {
  window.history.replaceState(null, '', '/w/1/run/3-7')
  let down = false
  const calls = fakeFetch({
    ...runRoutes,
    'GET /api/workspaces/1/spaces': () =>
      down
        ? { status: 500, body: { error: 'broken' } }
        : { body: { spaces: [{ id: 3, name: 'Personal', kind: 'private', access: 'write', archived_at: null }] } },
    [`POST ${appBase}/actions`]: () => ({ status: 404, body: { error: 'Space not found', code: 'space_not_found' } }),
  })
  render(<App />)
  await screen.findByRole('heading', { level: 1, name: 'Expenses' })
  const spaceReads = () => calls.filter((c) => c.path === '/api/workspaces/1/spaces').length

  down = true
  await act(async () => {
    await api(`${appBase}/actions`, { method: 'POST', body: {} }).catch(() => undefined)
  })
  await waitFor(() => expect(spaceReads()).toBe(2))
  await act(async () => {})
  expect(screen.queryByRole('heading', { level: 1, name: 'Expenses' })).toBeNull()
  expect(screen.queryByRole('region', { name: 'Expenses' })).toBeNull()

  down = false
  await act(async () => {
    window.dispatchEvent(new Event('focus'))
  })
  await screen.findByRole('heading', { level: 1, name: 'Expenses' })
})

test('losing the whole workspace while an app is open ends in the not found page, and asks once, not again and again', async () => {
  window.history.replaceState(null, '', '/w/1/run/3-7')
  let kept = true
  const calls = fakeFetch({
    ...runRoutes,
    'GET /api/workspaces/1/spaces': () =>
      kept
        ? { body: { spaces: [{ id: 3, name: 'Personal', kind: 'private', access: 'write', archived_at: null }] } }
        : { status: 404, body: { error: 'Workspace not found', code: 'workspace_not_found' } },
  })
  render(<App />)
  await screen.findByRole('heading', { level: 1, name: 'Expenses' })
  kept = false
  await act(async () => {
    window.dispatchEvent(new Event('focus'))
  })
  await screen.findByText('This app wasn’t found')
  await act(async () => {})
  await act(async () => {})
  expect(calls.filter((c) => c.path === '/api/workspaces/1/spaces')).toHaveLength(2)
})

test('an open app asks again when its tab becomes visible, and not while the tab is hidden', async () => {
  window.history.replaceState(null, '', '/w/1/run/3-7')
  const calls = fakeFetch({
    ...runRoutes,
    'GET /api/workspaces/1/spaces': {
      body: { spaces: [{ id: 3, name: 'Personal', kind: 'private', access: 'write', archived_at: null }] },
    },
  })
  const visibility = vi.spyOn(document, 'visibilityState', 'get')
  try {
    render(<App />)
    await screen.findByRole('heading', { level: 1, name: 'Expenses' })
    const spaceReads = () => calls.filter((c) => c.path === '/api/workspaces/1/spaces').length
    expect(spaceReads()).toBe(1)

    visibility.mockReturnValue('hidden')
    await act(async () => {
      window.dispatchEvent(new Event('focus'))
      document.dispatchEvent(new Event('visibilitychange'))
    })
    expect(spaceReads()).toBe(1)

    visibility.mockReturnValue('visible')
    await act(async () => {
      document.dispatchEvent(new Event('visibilitychange'))
    })
    await waitFor(() => expect(spaceReads()).toBe(2))
  } finally {
    visibility.mockRestore()
  }
})

test('an app on its own is in the workspace’s language', async () => {
  window.history.replaceState(null, '', '/w/1/run/3-7')
  const inPortuguese = { ...me, workspaces: [{ ...me.workspaces[0], locale: 'pt-BR' }, me.workspaces[1]] }
  fakeFetch({ ...runRoutes, 'GET /api/me': { body: inPortuguese } })
  const languages = vi.spyOn(navigator, 'languages', 'get').mockReturnValue(['xx'])
  try {
    render(<App />)
    await screen.findByRole('link', { name: 'Abrir no taskto.ai' })
  } finally {
    languages.mockRestore()
    await setPreferences({ workspace: null })
  }
})

test('an app on its own in a space the person can only read says it is view only, and one they write to does not', async () => {
  window.history.replaceState(null, '', '/w/1/run/3-7')
  const space = (access: string) => ({
    'GET /api/workspaces/1/spaces': {
      body: { spaces: [{ id: 3, name: 'Personal', kind: 'shared', access, archived_at: null }] },
    },
  })
  fakeFetch({ ...runRoutes, ...space('read') })
  render(<App />)
  await screen.findByText(/You can view this app; only the space’s editors change it\./)
  cleanup()
  fakeFetch({ ...runRoutes, ...space('write') })
  render(<App />)
  await screen.findByRole('heading', { level: 1, name: 'Expenses' })
  expect(screen.queryByText(/You can view this app/)).toBeNull()
})

test('going from one app’s address to another’s starts the second app afresh', async () => {
  window.history.replaceState(null, '', '/w/1/run/3-7')
  const other = '/api/workspaces/1/spaces/3/apps/8'
  const again = Object.fromEntries(
    Object.entries(runRoutes)
      .filter(([key]) => key.includes(appBase))
      .map(([key, value]) => [
        key.replace(appBase, other),
        key.endsWith(appBase) ? { body: { ...runApp, id: 8, name: 'Hours' } } : value,
      ]),
  )
  fakeFetch({ ...runRoutes, ...again })
  render(<App />)
  fireEvent.click(await screen.findByRole('button', { name: 'More actions' }))
  fireEvent.click(screen.getByRole('menuitemcheckbox', { name: 'Records and changes' }))
  await screen.findByRole('region', { name: 'Records and changes' })
  act(() => navigate('/w/1/run/3-8'))
  await screen.findByRole('heading', { level: 1, name: 'Hours' })
  expect(screen.queryByRole('region', { name: 'Records and changes' })).toBeNull()
  fireEvent.click(await screen.findByRole('button', { name: 'More actions' }))
  expect(screen.getByRole('menuitemcheckbox', { name: 'Records and changes' }).getAttribute('aria-checked')).toBe(
    'false',
  )
})

test('in the rail range the menu button at the top of the rail opens the sidebar as a drawer, and a link, Escape or going wide closes it', async () => {
  const listeners = new Set<() => void>()
  const state = { rail: true, wide: false }
  vi.stubGlobal('matchMedia', (q: string) => ({
    get matches() {
      return q === RAIL ? state.rail : q === WIDE ? state.wide : false
    },
    media: q,
    addEventListener: (_: string, f: () => void) => listeners.add(f),
    removeEventListener: (_: string, f: () => void) => listeners.delete(f),
  }))
  window.history.replaceState(null, '', '/w/1/conversations')
  fakeFetch({ 'GET /api/setup': { body: { needed: false } }, 'GET /api/me': { body: me }, ...pages })
  render(<App />)
  const shell = () => document.querySelector('.ui-shell') as HTMLElement
  const sidebar = () => document.querySelector('.ui-shell-sidebar') as HTMLElement
  await screen.findByRole('navigation', { name: 'Sections' })
  const railButton = (name: string) => within(sidebar()).queryByRole('button', { name })
  expect(railButton('Open the menu')).not.toBeNull()
  expect(shell().dataset.drawer).toBe('closed')
  fireEvent.click(railButton('Open the menu') as HTMLElement)
  expect(shell().dataset.drawer).toBe('open')
  expect(railButton('Close the menu')?.getAttribute('aria-expanded')).toBe('true')
  fireEvent.click(sidebar().querySelector('a[href="/w/1/boards"]') as Element)
  await waitFor(() => expect(shell().dataset.drawer).toBe('closed'))
  fireEvent.click(railButton('Open the menu') as HTMLElement)
  fireEvent.keyDown(document.activeElement ?? document.body, { key: 'Escape' })
  await act(async () => {})
  expect(shell().dataset.drawer).toBe('closed')
  expect(document.activeElement).toBe(railButton('Open the menu'))
  fireEvent.click(railButton('Open the menu') as HTMLElement)
  await act(async () => {
    state.rail = false
    state.wide = true
    for (const f of listeners) f()
  })
  expect(shell().dataset.drawer).toBe('closed')
  expect(railButton('Open the menu')).toBeNull()
})

test('a suspended workspace is marked in the switcher and shown as suspended, with no call to it', async () => {
  window.history.replaceState(null, '', '/w/4/conversations')
  const calls = fakeFetch({
    'GET /api/setup': { body: { needed: false } },
    'GET /api/me': {
      body: {
        ...me,
        workspaces: [
          { id: 1, name: 'Home', role: 'admin' },
          { id: 4, name: 'Team', role: 'member', suspended: true },
        ],
      },
    },
    ...pages,
  })
  render(<App />)
  expect(await screen.findByRole('heading', { name: 'Team is suspended' })).toBeTruthy()
  expect(screen.getByText(/Its deletion was requested/)).toBeTruthy()
  expect(calls.filter((c) => c.path.startsWith('/api/workspaces/4'))).toEqual([])
  const menu = await openSwitcher('Team')
  expect(within(within(menu).getByRole('menuitemradio', { name: /^Team/ })).getByText('Suspended')).toBeTruthy()
  expect(within(within(menu).getByRole('menuitemradio', { name: /^Home/ })).queryByText('Suspended')).toBeNull()
  fireEvent.click(within(menu).getByRole('menuitemradio', { name: /^Home/ }))
  expect(window.location.pathname).toBe('/w/1/conversations')
  await waitForFirstConversation()
  expect(screen.queryByRole('heading', { name: /is suspended/ })).toBeNull()
})

const suspendedHome = {
  ...me,
  workspaces: [
    { id: 1, name: 'Home', role: 'admin', suspended: true },
    { id: 4, name: 'Team', role: 'member' },
  ],
}

test.each(['/', '/new', '/share'])(
  '%s opens the first workspace that is not suspended, never the remembered one',
  async (path) => {
    window.history.replaceState(null, '', path)
    localStorage.setItem('taskto.workspace', '1')
    const calls = fakeFetch({
      'GET /api/setup': { body: { needed: false } },
      'GET /api/me': { body: suspendedHome },
      ...pages,
    })
    render(<App />)
    await waitFor(() => expect(calls.some((c) => c.path.startsWith('/api/workspaces/4'))).toBe(true))
    expect(screen.queryByRole('heading', { name: /is suspended/ })).toBeNull()
    expect(calls.filter((c) => c.path.startsWith('/api/workspaces/1'))).toEqual([])
  },
)

test('a suspended workspace is never remembered, so the next visit opens another one', async () => {
  window.history.replaceState(null, '', '/w/1/conversations')
  fakeFetch({
    'GET /api/setup': { body: { needed: false } },
    'GET /api/me': { body: suspendedHome },
    ...pages,
  })
  render(<App />)
  expect(await screen.findByRole('heading', { name: 'Home is suspended' })).toBeTruthy()
  expect(localStorage.getItem('taskto.workspace')).not.toBe('1')
  act(() => navigate('/w/4/conversations'))
  await waitFor(() => expect(localStorage.getItem('taskto.workspace')).toBe('4'))
})

test('when every workspace is suspended the first is shown as suspended', async () => {
  window.history.replaceState(null, '', '/')
  fakeFetch({
    'GET /api/setup': { body: { needed: false } },
    'GET /api/me': {
      body: { ...me, workspaces: [{ id: 4, name: 'Team', role: 'member', suspended: true }] },
    },
    ...pages,
  })
  render(<App />)
  expect(await screen.findByRole('heading', { name: 'Team is suspended' })).toBeTruthy()
})

test('a suspended workspace has no search, no links into it and no palette, and sends no call to it', async () => {
  window.history.replaceState(null, '', '/w/1/conversations')
  const calls = fakeFetch({
    'GET /api/setup': { body: { needed: false } },
    'GET /api/me': { body: { ...suspendedHome, is_operator: false } },
    ...pages,
  })
  render(<App />)
  expect(await screen.findByRole('heading', { name: 'Home is suspended' })).toBeTruthy()
  expect(screen.queryByRole('button', { name: /Search/ })).toBeNull()
  for (const name of [
    'Conversations',
    'Files & Docs',
    'Boards',
    'Apps',
    'Notifications',
    'Home',
    'Workspace admin',
    'Server admin',
  ]) {
    expect(screen.queryByRole('link', { name: new RegExp(`^${name}`) })).toBeNull()
  }
  fireEvent.keyDown(document, { key: 'k', ctrlKey: true })
  await act(async () => {})
  expect(screen.queryByRole('combobox', { name: 'Search' })).toBeNull()
  expect(calls.filter((c) => c.path.startsWith('/api/workspaces/1'))).toEqual([])
  fireEvent.click(await screen.findByRole('button', { name: /^(Account|Conta): Owner owner@example\.com$/ }))
  const menu = screen.getByRole('menu')
  expect(within(menu).getByRole('menuitem', { name: 'Your account' })).toBeTruthy()
  fireEvent.click(within(menu).getByRole('menuitem', { name: 'Your account' }))
  expect(window.location.pathname).toBe('/w/4/settings/profile')
})

test('an operator who is an admin of the suspended workspace reaches Server admin through another workspace', async () => {
  window.history.replaceState(null, '', '/w/2/conversations')
  const calls = fakeFetch({
    'GET /api/setup': { body: { needed: false } },
    'GET /api/me': {
      body: {
        ...me,
        is_operator: true,
        workspaces: [
          { id: 1, name: 'Home', role: 'admin' },
          { id: 2, name: 'Finance', role: 'admin', suspended: true },
        ],
      },
    },
    ...pages,
    'GET /api/workspaces/1/status': { body: {} },
  })
  render(<App />)
  expect(await screen.findByRole('heading', { name: 'Finance is suspended' })).toBeTruthy()
  expect(screen.queryByRole('link', { name: /^Workspace admin/ })).toBeNull()
  expect(screen.queryByRole('link', { name: /^Settings/ })).toBeNull()
  const server = screen.getByRole('link', { name: /^Server admin/ })
  expect(server.getAttribute('href')).toBe('/w/1/server')
  fireEvent.click(server)
  expect(window.location.pathname).toMatch(/^\/w\/1\/server/)
  await waitFor(() => expect(screen.queryByRole('heading', { name: /is suspended/ })).toBeNull())
  expect(calls.filter((c) => c.path.startsWith('/api/workspaces/2'))).toEqual([])
})
