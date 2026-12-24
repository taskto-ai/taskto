// @vitest-environment jsdom

import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'
import type { Me } from '../api'
import { rememberLogin } from '../offline/pendingSignOut'
import { type BeforeLeave, setFocusedPlace, usePath } from '../router'
import { beginSession } from '../session'
import { DeskInSidebar as Desk, newTab } from '../test/deskSlot'
import { type Call, fakeFetch } from '../test/fakes'
import { resetToasts, Toaster } from '../ui/Toast'
import { SAVE_DELAY_MS } from './useDesk'

const guards = vi.hoisted(() => ({ ask: null as BeforeLeave | null }))

vi.mock('../shell/SectionPage', async () => {
  const { useBeforeLeave } = await import('../router')
  return {
    Loading: () => null,
    SectionPage: ({ route }: { route: { section: string } }) => {
      useBeforeLeave(guards.ask)
      return <div data-testid="page">{route.section}</div>
    },
  }
})

const me: Me = {
  user: { id: 1, email: 'owner@example.com', name: 'Owner' },
  workspaces: [{ id: 1, name: 'Home', role: 'admin' }],
  can_create_workspace: false,
  has_password: true,
  password_login: true,
  is_operator: false,
}

const layoutOf = (path: string) => ({
  v: 1,
  focus: 'g',
  root: { group: 'g', active: 't', tabs: [{ id: 't', path: `/w/1/${path}` }] },
})

const main = layoutOf('boards')
const acme = layoutOf('apps')

const deskOf = (id: number, name: string, layout: unknown, version = 1) => ({
  id,
  name,
  layout,
  version,
  updated_at: '2026-01-01T00:00:00Z',
})

const summaries = [
  { id: 4, name: '', updated_at: '' },
  { id: 7, name: 'Acme', updated_at: '' },
  { id: 8, name: 'Launch', updated_at: '' },
]

function Harness() {
  const path = usePath()
  return <Desk me={me} workspace={me.workspaces[0]} path={path} failed={null} />
}

const base = {
  'GET /api/workspaces/1/desks': { body: { desks: summaries } },
  'GET /api/workspaces/1/desks/main': { body: deskOf(4, '', main) },
  'GET /api/workspaces/1/desks/7': { body: deskOf(7, 'Acme', acme, 5) },
  'GET /api/workspaces/1/desks/8': { body: deskOf(8, 'Launch', layoutOf('settings')) },
}

const pages = () => screen.getAllByTestId('page').map((p) => p.textContent)
const named = (calls: Call[], method: string, path: string) =>
  calls.filter((c) => c.method === method && c.path === path)

async function mount(at: string, routes: Record<string, unknown> = {}, stored?: string) {
  window.history.replaceState(null, '', at)
  if (stored) localStorage.setItem('taskto:desk:1:1', stored)
  const calls = fakeFetch({ ...base, ...routes } as Parameters<typeof fakeFetch>[0])
  render(
    <>
      <Harness />
      <Toaster />
    </>,
  )
  await screen.findAllByTestId('page')
  await act(async () => {})
  return calls
}

const switcher = () =>
  document.querySelector<HTMLButtonElement>('.ui-shell-desk-slot button, .desk-bar button') as HTMLButtonElement

function pick(name: string | RegExp, role: 'menuitem' | 'menuitemradio' = 'menuitem') {
  fireEvent.click(switcher())
  fireEvent.click(screen.getByRole(role, { name }))
}

beforeEach(() => {
  guards.ask = null
  beginSession(1)
  localStorage.clear()
  resetToasts()
})
afterEach(() => {
  cleanup()
  vi.useRealTimers()
  vi.unstubAllGlobals()
  vi.restoreAllMocks()
  setFocusedPlace(null)
})

test('the switcher names the open desk and lists every desk with the open one checked', async () => {
  await mount('/w/1/boards')
  expect(switcher().textContent).toContain('Your main desktop')
  fireEvent.click(switcher())
  const items = screen.getAllByRole('menuitemradio')
  expect(items.map((i) => i.textContent)).toEqual(['Your main desktop', 'Acme', 'Launch'])
  expect(items.map((i) => i.getAttribute('aria-checked'))).toEqual(['true', 'false', 'false'])
  expect(screen.getByRole('menuitem', { name: 'Rename this desktop' }).getAttribute('aria-disabled')).toBe('true')
  expect(screen.getByRole('menuitem', { name: 'Delete this desktop' }).getAttribute('aria-disabled')).toBe('true')
})

test('the switcher has its row, named and not yet openable, before the layout arrives, and the same row opens after', async () => {
  let release: () => void = () => {}
  const held = new Promise<void>((resolve) => {
    release = resolve
  })
  window.history.replaceState(null, '', '/w/1/boards')
  fakeFetch({
    ...base,
    'GET /api/workspaces/1/desks/main': async () => {
      await held
      return { body: deskOf(4, '', main) }
    },
  } as Parameters<typeof fakeFetch>[0])
  render(<Harness />)
  const row = await waitFor(() => {
    const found = switcher()
    expect(found).toBeTruthy()
    return found
  })
  expect(screen.queryByTestId('page')).toBeNull()
  expect(row.textContent).toContain('Your main desktop')
  expect(row.disabled).toBe(true)
  await act(async () => release())
  await screen.findAllByTestId('page')
  expect(switcher().disabled).toBe(false)
  expect(document.querySelectorAll('.ui-shell-desk-slot button')).toHaveLength(1)
})

test('a remembered desk that is still loading shows a placeholder where its name will be', async () => {
  window.history.replaceState(null, '', '/w/1/apps')
  localStorage.setItem('taskto:desk:1:1', '7')
  fakeFetch({
    ...base,
    'GET /api/workspaces/1/desks/7': () => new Promise(() => {}),
  } as Parameters<typeof fakeFetch>[0])
  render(<Harness />)
  await waitFor(() => expect(switcher()).toBeTruthy())
  expect(switcher().disabled).toBe(true)
  expect(switcher().querySelector('.ui-skeleton')).not.toBeNull()
  expect(switcher().textContent).not.toContain('Your main desktop')
})

test('a desk that last showed its tab bar gets no placeholder in the sidebar while it loads', async () => {
  window.history.replaceState(null, '', '/w/1/boards')
  localStorage.setItem('taskto:desk-bar:1:1', '1')
  fakeFetch({
    ...base,
    'GET /api/workspaces/1/desks/main': () => new Promise(() => {}),
  } as Parameters<typeof fakeFetch>[0])
  render(<Harness />)
  await act(async () => {})
  expect(document.querySelectorAll('.ui-shell-desk-slot button')).toHaveLength(0)
})

test('switching asks every page’s leave guard first, and a refusal keeps the open desk', async () => {
  guards.ask = vi.fn()
  const calls = await mount('/w/1/boards')
  pick('Acme', 'menuitemradio')
  expect(guards.ask).toHaveBeenCalledTimes(1)
  expect(named(calls, 'GET', '/api/workspaces/1/desks/7')).toHaveLength(0)
  expect(localStorage.getItem('taskto:desk:1:1')).toBeNull()
  expect(pages()).toEqual(['boards'])
  expect(window.location.pathname).toBe('/w/1/boards')
})

test('switching after the guards agree opens the other desk at its focused tab and remembers it on this device', async () => {
  guards.ask = vi.fn((go: () => void) => go())
  const calls = await mount('/w/1/boards')
  pick('Acme', 'menuitemradio')
  await waitFor(() => expect(pages()).toEqual(['apps']))
  await waitFor(() => expect(window.location.pathname).toBe('/w/1/apps'))
  expect(localStorage.getItem('taskto:desk:1:1')).toBe('7')
  expect(switcher().textContent).toContain('Acme')
  expect(named(calls, 'GET', '/api/workspaces/1/desks/7')).toHaveLength(1)
})

test('the main desk is the one opened when nothing is remembered, and picking it clears the choice', async () => {
  await mount('/w/1/apps', {}, '7')
  await waitFor(() => expect(switcher().textContent).toContain('Acme'))
  pick('Your main desktop', 'menuitemradio')
  await waitFor(() => expect(switcher().textContent).toContain('Your main desktop'))
  expect(localStorage.getItem('taskto:desk:1:1')).toBeNull()
  await waitFor(() => expect(window.location.pathname).toBe('/w/1/boards'))
})

test('a remembered desk that no longer exists falls back to the main desk and forgets it', async () => {
  const calls = await mount(
    '/w/1/boards',
    { 'GET /api/workspaces/1/desks/7': { status: 404, body: { code: 'not_found' } } },
    '7',
  )
  await waitFor(() => expect(switcher().textContent).toContain('Your main desktop'))
  expect(named(calls, 'GET', '/api/workspaces/1/desks/main')).toHaveLength(1)
  expect(localStorage.getItem('taskto:desk:1:1')).toBeNull()
  expect(pages()).toEqual(['boards'])
})

test('a remembered value that is not a desk id opens the main desk', async () => {
  for (const stored of ['abc', '-3', '0', '7x', '1e3', '07', '9999999999999999999999']) {
    cleanup()
    const calls = await mount('/w/1/boards', {}, stored)
    expect(named(calls, 'GET', '/api/workspaces/1/desks/main')).toHaveLength(1)
    expect(calls.filter((c) => /\/desks\/(?!main$)/.test(c.path))).toHaveLength(0)
  }
})

test('a desk link opens that desk, remembers it and leaves the rest of the address alone', async () => {
  const calls = await mount('/w/1/apps?desk=7&x=1#top')
  expect(named(calls, 'GET', '/api/workspaces/1/desks/7')).toHaveLength(1)
  expect(switcher().textContent).toContain('Acme')
  expect(window.location.search).toBe('?x=1')
  expect(window.location.hash).toBe('#top')
  expect(localStorage.getItem('taskto:desk:1:1')).toBe('7')
})

test('a desk link to a desk that is not the person’s opens the main desk', async () => {
  const calls = await mount('/w/1/boards?desk=99', {
    'GET /api/workspaces/1/desks/99': { status: 404, body: { code: 'not_found' } },
  })
  await waitFor(() => expect(switcher().textContent).toContain('Your main desktop'))
  expect(await screen.findByText('That desktop isn’t available, so the main desktop is open.')).toBeTruthy()
  expect(named(calls, 'GET', '/api/workspaces/1/desks/99')).toHaveLength(1)
  expect(window.location.search).toBe('')
  expect(localStorage.getItem('taskto:desk:1:1')).toBeNull()
})

test('save as a new desktop sends a copy of the open layout, then opens the new desk', async () => {
  const calls = await mount('/w/1/boards', {
    'POST /api/workspaces/1/desks': (call: Call) => ({
      status: 201,
      body: deskOf(9, (call.body as { name: string }).name, (call.body as { layout: unknown }).layout),
    }),
    'GET /api/workspaces/1/desks/9': { body: deskOf(9, 'Copy', main) },
  })
  pick('Save this layout as a new desktop')
  const dialog = await screen.findByRole('dialog')
  fireEvent.change(within(dialog).getByRole('textbox'), { target: { value: '  Copy ' } })
  fireEvent.click(within(dialog).getByRole('button', { name: 'Create' }))
  await waitFor(() => expect(switcher().textContent).toContain('Copy'))
  const posted = named(calls, 'POST', '/api/workspaces/1/desks')
  expect(posted).toHaveLength(1)
  expect(posted[0].body).toEqual({ name: '  Copy ', layout: main })
  expect(localStorage.getItem('taskto:desk:1:1')).toBe('9')
})

test('a new empty desk sends no layout and opens as one pane at the current page', async () => {
  const calls = await mount('/w/1/boards', {
    'POST /api/workspaces/1/desks': {
      status: 201,
      body: deskOf(9, 'Fresh', { v: 1, focus: '', root: null }),
    },
    'GET /api/workspaces/1/desks/9': { body: deskOf(9, 'Fresh', { v: 1, focus: '', root: null }) },
  })
  pick('New empty desktop')
  const dialog = await screen.findByRole('dialog')
  fireEvent.change(within(dialog).getByRole('textbox'), { target: { value: 'Fresh' } })
  fireEvent.click(within(dialog).getByRole('button', { name: 'Create' }))
  await waitFor(() => expect(switcher().textContent).toContain('Fresh'))
  expect(named(calls, 'POST', '/api/workspaces/1/desks')[0].body).toEqual({ name: 'Fresh' })
  expect(pages()).toEqual(['boards'])
})

test('a refused name is said in the dialog and the dialog stays for another try', async () => {
  const calls = await mount('/w/1/boards', {
    'POST /api/workspaces/1/desks': { status: 409, body: { error: 'taken', code: 'desk_name_taken' } },
  })
  pick('New empty desktop')
  const dialog = await screen.findByRole('dialog')
  fireEvent.change(within(dialog).getByRole('textbox'), { target: { value: 'acme' } })
  fireEvent.click(within(dialog).getByRole('button', { name: 'Create' }))
  expect(await within(dialog).findByText('You already have a desktop with that name.')).toBeTruthy()
  expect(screen.getByRole('dialog')).toBeTruthy()
  expect(switcher().textContent).toContain('Your main desktop')
  expect(named(calls, 'POST', '/api/workspaces/1/desks')).toHaveLength(1)
})

test('cancelling a name dialog sends nothing', async () => {
  const calls = await mount('/w/1/boards')
  pick('New empty desktop')
  const dialog = await screen.findByRole('dialog')
  fireEvent.change(within(dialog).getByRole('textbox'), { target: { value: 'Draft' } })
  fireEvent.click(within(dialog).getByRole('button', { name: 'Cancel' }))
  expect(screen.queryByRole('dialog')).toBeNull()
  expect(calls.filter((c) => c.method !== 'GET')).toHaveLength(0)
})

const renamedList = (name: string) => [summaries[0], { id: 7, name, updated_at: '' }, summaries[2]]

test('renaming the open desk sends its version and shows the new name', async () => {
  let listed = summaries
  const calls = await mount(
    '/w/1/apps',
    {
      'GET /api/workspaces/1/desks': () => ({ body: { desks: listed } }),
      'PATCH /api/workspaces/1/desks/7': (call: Call) => {
        const name = (call.body as { name: string }).name
        listed = renamedList(name)
        return { body: deskOf(7, name, acme, 5) }
      },
    },
    '7',
  )
  await waitFor(() => expect(switcher().textContent).toContain('Acme'))
  pick('Rename this desktop')
  const dialog = await screen.findByRole('dialog')
  const field = within(dialog).getByRole('textbox') as HTMLInputElement
  expect(field.value).toBe('Acme')
  fireEvent.change(field, { target: { value: 'Acme Inc' } })
  fireEvent.click(within(dialog).getByRole('button', { name: 'Save' }))
  await waitFor(() => expect(switcher().textContent).toContain('Acme Inc'))
  expect(named(calls, 'PATCH', '/api/workspaces/1/desks/7')[0].body).toEqual({ version: 5, name: 'Acme Inc' })
  expect(screen.queryByRole('dialog')).toBeNull()
})

test('a rename that finds a newer version asks once more with that version', async () => {
  let first = true
  let listed = summaries
  const calls = await mount(
    '/w/1/apps',
    {
      'GET /api/workspaces/1/desks': () => ({ body: { desks: listed } }),
      'PATCH /api/workspaces/1/desks/7': (call: Call) => {
        if (first) {
          first = false
          return { status: 409, body: { code: 'desk_changed', error: 'changed', current: deskOf(7, 'Acme', acme, 6) } }
        }
        const name = (call.body as { name: string }).name
        listed = renamedList(name)
        return { body: deskOf(7, name, acme, 6) }
      },
    },
    '7',
  )
  await waitFor(() => expect(switcher().textContent).toContain('Acme'))
  pick('Rename this desktop')
  const dialog = await screen.findByRole('dialog')
  fireEvent.change(within(dialog).getByRole('textbox'), { target: { value: 'Acme Inc' } })
  fireEvent.click(within(dialog).getByRole('button', { name: 'Save' }))
  await waitFor(() => expect(switcher().textContent).toContain('Acme Inc'))
  expect(
    named(calls, 'PATCH', '/api/workspaces/1/desks/7').map((c) => (c.body as { version: number }).version),
  ).toEqual([5, 6])
})

test('deleting the open desk asks first, deletes it and falls back to the main desk', async () => {
  const calls = await mount('/w/1/apps', { 'DELETE /api/workspaces/1/desks/7': { status: 204 } }, '7')
  await waitFor(() => expect(switcher().textContent).toContain('Acme'))
  pick('Delete this desktop')
  const dialog = await screen.findByRole('alertdialog')
  expect(within(dialog).getByText('Delete the desktop “Acme”?')).toBeTruthy()
  expect(named(calls, 'DELETE', '/api/workspaces/1/desks/7')).toHaveLength(0)
  fireEvent.click(within(dialog).getByRole('button', { name: 'Delete this desktop' }))
  await waitFor(() => expect(switcher().textContent).toContain('Your main desktop'))
  expect(named(calls, 'DELETE', '/api/workspaces/1/desks/7')).toHaveLength(1)
  expect(localStorage.getItem('taskto:desk:1:1')).toBeNull()
  await waitFor(() => expect(window.location.pathname).toBe('/w/1/boards'))
})

test('cancelling the delete question deletes nothing', async () => {
  const calls = await mount('/w/1/apps', { 'DELETE /api/workspaces/1/desks/7': { status: 204 } }, '7')
  await waitFor(() => expect(switcher().textContent).toContain('Acme'))
  pick('Delete this desktop')
  fireEvent.click(within(await screen.findByRole('alertdialog')).getByRole('button', { name: 'Cancel' }))
  expect(calls.filter((c) => c.method === 'DELETE')).toHaveLength(0)
  expect(switcher().textContent).toContain('Acme')
})

test('a delete the guards refuse keeps the desk', async () => {
  guards.ask = vi.fn()
  const calls = await mount('/w/1/apps', { 'DELETE /api/workspaces/1/desks/7': { status: 204 } }, '7')
  await waitFor(() => expect(switcher().textContent).toContain('Acme'))
  pick('Delete this desktop')
  fireEvent.click(within(await screen.findByRole('alertdialog')).getByRole('button', { name: 'Delete this desktop' }))
  await waitFor(() => expect(guards.ask).toHaveBeenCalled())
  expect(calls.filter((c) => c.method === 'DELETE')).toHaveLength(0)
  expect(switcher().textContent).toContain('Acme')
})

test('a failed delete says so and stays on the desk', async () => {
  await mount('/w/1/apps', { 'DELETE /api/workspaces/1/desks/7': { status: 500, body: { code: 'internal' } } }, '7')
  await waitFor(() => expect(switcher().textContent).toContain('Acme'))
  pick('Delete this desktop')
  fireEvent.click(within(await screen.findByRole('alertdialog')).getByRole('button', { name: 'Delete this desktop' }))
  expect(await screen.findByText(/Something went wrong on the server/)).toBeTruthy()
  expect(switcher().textContent).toContain('Acme')
})

test('reordering sends the named desks in the new order', async () => {
  const calls = await mount('/w/1/boards', {
    'PUT /api/workspaces/1/desks/order': { body: { desks: [summaries[0], summaries[2], summaries[1]] } },
  })
  pick('Reorder desktops')
  const dialog = await screen.findByRole('dialog')
  expect(within(dialog).getByRole('button', { name: 'Move Acme up' }).hasAttribute('disabled')).toBe(true)
  fireEvent.click(within(dialog).getByRole('button', { name: 'Move Acme down' }))
  fireEvent.click(within(dialog).getByRole('button', { name: 'Save' }))
  await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
  expect(named(calls, 'PUT', '/api/workspaces/1/desks/order')[0].body).toEqual({ ids: [8, 7] })
})

test('a person who signs in as someone else while a desk is being made is not moved to it', async () => {
  let release: () => void = () => undefined
  const held = new Promise<void>((resolve) => {
    release = resolve
  })
  const calls = await mount('/w/1/boards', {
    'POST /api/workspaces/1/desks': async () => {
      await held
      return { status: 201, body: deskOf(9, 'Late', main) }
    },
    'GET /api/workspaces/1/desks/9': { body: deskOf(9, 'Late', main) },
  })
  pick('New empty desktop')
  const dialog = await screen.findByRole('dialog')
  fireEvent.change(within(dialog).getByRole('textbox'), { target: { value: 'Late' } })
  fireEvent.click(within(dialog).getByRole('button', { name: 'Create' }))
  await waitFor(() => expect(named(calls, 'POST', '/api/workspaces/1/desks')).toHaveLength(1))
  const lists = named(calls, 'GET', '/api/workspaces/1/desks').length
  beginSession(2)
  release()
  await act(async () => {})
  expect(named(calls, 'GET', '/api/workspaces/1/desks')).toHaveLength(lists)
  expect(named(calls, 'GET', '/api/workspaces/1/desks/9')).toHaveLength(0)
  expect(localStorage.getItem('taskto:desk:1:1')).toBeNull()
})

test('a person who signs in as someone else while a desk is being deleted is not moved', async () => {
  let release: () => void = () => undefined
  const held = new Promise<void>((resolve) => {
    release = resolve
  })
  const calls = await mount(
    '/w/1/apps',
    {
      'DELETE /api/workspaces/1/desks/7': async () => {
        await held
        return { status: 204 }
      },
    },
    '7',
  )
  await waitFor(() => expect(switcher().textContent).toContain('Acme'))
  pick('Delete this desktop')
  fireEvent.click(within(await screen.findByRole('alertdialog')).getByRole('button', { name: 'Delete this desktop' }))
  await waitFor(() => expect(named(calls, 'DELETE', '/api/workspaces/1/desks/7')).toHaveLength(1))
  beginSession(2)
  release()
  await act(async () => {})
  expect(named(calls, 'GET', '/api/workspaces/1/desks/main')).toHaveLength(0)
  expect(localStorage.getItem('taskto:desk:1:1')).toBe('7')
})

test('a delete held by a leave guard is not sent once the person signed in as someone else', async () => {
  guards.ask = vi.fn()
  const calls = await mount('/w/1/apps', { 'DELETE /api/workspaces/1/desks/7': { status: 204 } }, '7')
  await waitFor(() => expect(switcher().textContent).toContain('Acme'))
  pick('Delete this desktop')
  fireEvent.click(within(await screen.findByRole('alertdialog')).getByRole('button', { name: 'Delete this desktop' }))
  await waitFor(() => expect(guards.ask).toHaveBeenCalledTimes(1))
  const go = (guards.ask as ReturnType<typeof vi.fn>).mock.calls[0][0] as () => void
  beginSession(2)
  await act(async () => go())
  expect(named(calls, 'DELETE', '/api/workspaces/1/desks/7')).toHaveLength(0)
  expect(localStorage.getItem('taskto:desk:1:1')).toBe('7')
})

test('a rename that finds a newer version does not ask again once the person signed in as someone else', async () => {
  let release: () => void = () => undefined
  const held = new Promise<void>((resolve) => {
    release = resolve
  })
  const calls = await mount(
    '/w/1/apps',
    {
      'PATCH /api/workspaces/1/desks/7': async () => {
        await held
        return { status: 409, body: { code: 'desk_changed', error: 'changed', current: deskOf(7, 'Acme', acme, 6) } }
      },
    },
    '7',
  )
  await waitFor(() => expect(switcher().textContent).toContain('Acme'))
  pick('Rename this desktop')
  const dialog = await screen.findByRole('dialog')
  fireEvent.change(within(dialog).getByRole('textbox'), { target: { value: 'Acme Inc' } })
  fireEvent.click(within(dialog).getByRole('button', { name: 'Save' }))
  await waitFor(() => expect(named(calls, 'PATCH', '/api/workspaces/1/desks/7')).toHaveLength(1))
  beginSession(2)
  release()
  await act(async () => {})
  expect(named(calls, 'PATCH', '/api/workspaces/1/desks/7')).toHaveLength(1)
})

test('an open desk that another browser deleted asks the pages before the main desk replaces it, and a refusal keeps the page', async () => {
  let hold = false
  guards.ask = vi.fn((go: () => void) => {
    if (!hold) go()
  })
  await mount(
    '/w/1/apps',
    { 'PUT /api/workspaces/1/desks/7/layout': { status: 404, body: { code: 'not_found' } } },
    '7',
  )
  await waitFor(() => expect(switcher().textContent).toContain('Acme'))
  vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] })
  newTab()
  hold = true
  await act(async () => {
    vi.advanceTimersByTime(SAVE_DELAY_MS)
  })
  await act(async () => {})
  expect(guards.ask).toHaveBeenCalledTimes(2)
  expect(switcher().textContent).toContain('Acme')
  expect(localStorage.getItem('taskto:desk:1:1')).toBe('7')
  const go = (guards.ask as ReturnType<typeof vi.fn>).mock.calls[1][0] as () => void
  vi.useRealTimers()
  await act(async () => go())
  await waitFor(() => expect(switcher().textContent).toContain('Your main desktop'))
  expect(localStorage.getItem('taskto:desk:1:1')).toBeNull()
})

test('the fallback to the main desk that a guard held does not happen after the person signed in as someone else', async () => {
  let hold = false
  guards.ask = vi.fn((go: () => void) => {
    if (!hold) go()
  })
  await mount(
    '/w/1/apps',
    { 'PUT /api/workspaces/1/desks/7/layout': { status: 404, body: { code: 'not_found' } } },
    '7',
  )
  await waitFor(() => expect(switcher().textContent).toContain('Acme'))
  vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] })
  newTab()
  hold = true
  await act(async () => {
    vi.advanceTimersByTime(SAVE_DELAY_MS)
  })
  await act(async () => {})
  expect(guards.ask).toHaveBeenCalledTimes(2)
  const go = (guards.ask as ReturnType<typeof vi.fn>).mock.calls[1][0] as () => void
  vi.useRealTimers()
  beginSession(2)
  await act(async () => go())
  expect(localStorage.getItem('taskto:desk:1:1')).toBe('7')
})

test('a rename that finds a newer version does not ask again once another login of the same account began', async () => {
  rememberLogin(1, 'first', 1000)
  let release: () => void = () => undefined
  const held = new Promise<void>((resolve) => {
    release = resolve
  })
  const calls = await mount(
    '/w/1/apps',
    {
      'PATCH /api/workspaces/1/desks/7': async () => {
        await held
        return { status: 409, body: { code: 'desk_changed', error: 'changed', current: deskOf(7, 'Acme', acme, 6) } }
      },
    },
    '7',
  )
  await waitFor(() => expect(switcher().textContent).toContain('Acme'))
  pick('Rename this desktop')
  const dialog = await screen.findByRole('dialog')
  fireEvent.change(within(dialog).getByRole('textbox'), { target: { value: 'Acme Inc' } })
  fireEvent.click(within(dialog).getByRole('button', { name: 'Save' }))
  await waitFor(() => expect(named(calls, 'PATCH', '/api/workspaces/1/desks/7')).toHaveLength(1))
  rememberLogin(1, 'second', 2000)
  release()
  await act(async () => {})
  expect(named(calls, 'PATCH', '/api/workspaces/1/desks/7')).toHaveLength(1)
  expect(switcher().textContent).toContain('Acme')
})

test('a delete whose reply lands after the page got a draft asks the pages again, and a refusal keeps the page', async () => {
  let release: () => void = () => undefined
  const held = new Promise<void>((resolve) => {
    release = resolve
  })
  let agree = true
  guards.ask = vi.fn((go: () => void) => {
    if (agree) go()
  })
  const calls = await mount(
    '/w/1/apps',
    {
      'DELETE /api/workspaces/1/desks/7': async () => {
        await held
        return { status: 204 }
      },
    },
    '7',
  )
  await waitFor(() => expect(switcher().textContent).toContain('Acme'))
  pick('Delete this desktop')
  fireEvent.click(within(await screen.findByRole('alertdialog')).getByRole('button', { name: 'Delete this desktop' }))
  await waitFor(() => expect(named(calls, 'DELETE', '/api/workspaces/1/desks/7')).toHaveLength(1))
  expect(guards.ask).toHaveBeenCalledTimes(1)
  agree = false
  release()
  await waitFor(() => expect(guards.ask).toHaveBeenCalledTimes(2))
  expect(switcher().textContent).toContain('Acme')
  expect(pages()).toEqual(['apps'])
  expect(localStorage.getItem('taskto:desk:1:1')).toBe('7')
  const go = (guards.ask as ReturnType<typeof vi.fn>).mock.calls[1][0] as () => void
  await act(async () => go())
  await waitFor(() => expect(switcher().textContent).toContain('Your main desktop'))
  expect(localStorage.getItem('taskto:desk:1:1')).toBeNull()
})

test.each([
  ['New empty desktop', { name: 'Fresh' }],
  ['Save this layout as a new desktop', { name: 'Fresh', layout: main }],
])('%s asks the pages first, creates nothing when they refuse and creates it once they agree', async (item, sent) => {
  guards.ask = vi.fn()
  const calls = await mount('/w/1/boards', {
    'POST /api/workspaces/1/desks': { status: 201, body: deskOf(9, 'Fresh', main) },
    'GET /api/workspaces/1/desks/9': { body: deskOf(9, 'Fresh', main) },
  })
  pick(item)
  const dialog = await screen.findByRole('dialog')
  fireEvent.change(within(dialog).getByRole('textbox'), { target: { value: 'Fresh' } })
  fireEvent.click(within(dialog).getByRole('button', { name: 'Create' }))
  await waitFor(() => expect(guards.ask).toHaveBeenCalledTimes(1))
  await act(async () => {})
  expect(named(calls, 'POST', '/api/workspaces/1/desks')).toHaveLength(0)
  expect(switcher().textContent).toContain('Your main desktop')
  expect(screen.getByRole('dialog')).toBeTruthy()
  expect(within(dialog).getByRole('button', { name: 'Create' }).hasAttribute('disabled')).toBe(false)
  const go = (guards.ask as ReturnType<typeof vi.fn>).mock.calls[0][0] as () => void
  await act(async () => go())
  await waitFor(() => expect(switcher().textContent).toContain('Fresh'))
  const posted = named(calls, 'POST', '/api/workspaces/1/desks')
  expect(posted).toHaveLength(1)
  expect(posted[0].body).toEqual(sent)
})

test('after another browser renamed the open desk, the switcher and the Rename dialog use the new name', async () => {
  let listed = summaries
  await mount('/w/1/apps', { 'GET /api/workspaces/1/desks': () => ({ body: { desks: listed } }) }, '7')
  await waitFor(() => expect(switcher().textContent).toContain('Acme'))
  listed = [summaries[0], { id: 7, name: 'Acme Inc', updated_at: '' }, summaries[2]]
  fireEvent.pointerDown(switcher())
  await waitFor(() => expect(switcher().textContent).toContain('Acme Inc'))
  expect(pages()).toEqual(['apps'])
  pick('Rename this desktop')
  const dialog = await screen.findByRole('dialog', { name: 'Rename Acme Inc' })
  expect((within(dialog).getByRole('textbox') as HTMLInputElement).value).toBe('Acme Inc')
})

test.each(['New empty desktop', 'Save this layout as a new desktop'])(
  'cancelling %s while the pages are still deciding creates nothing when they agree later',
  async (item) => {
    guards.ask = vi.fn()
    const calls = await mount('/w/1/boards', {
      'POST /api/workspaces/1/desks': { status: 201, body: deskOf(9, 'Fresh', main) },
    })
    pick(item)
    const dialog = await screen.findByRole('dialog')
    fireEvent.change(within(dialog).getByRole('textbox'), { target: { value: 'Fresh' } })
    fireEvent.click(within(dialog).getByRole('button', { name: 'Create' }))
    await waitFor(() => expect(guards.ask).toHaveBeenCalledTimes(1))
    fireEvent.click(within(dialog).getByRole('button', { name: 'Cancel' }))
    await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
    const go = (guards.ask as ReturnType<typeof vi.fn>).mock.calls[0][0] as () => void
    await act(async () => go())
    expect(named(calls, 'POST', '/api/workspaces/1/desks')).toHaveLength(0)
    expect(switcher().textContent).toContain('Your main desktop')
  },
)

test('a delete whose reply came from another login of the same account asks the pages nothing', async () => {
  rememberLogin(1, 'first', 1000)
  let release: () => void = () => undefined
  const held = new Promise<void>((resolve) => {
    release = resolve
  })
  guards.ask = vi.fn((go: () => void) => go())
  const calls = await mount(
    '/w/1/apps',
    {
      'DELETE /api/workspaces/1/desks/7': async () => {
        await held
        return { status: 204 }
      },
    },
    '7',
  )
  await waitFor(() => expect(switcher().textContent).toContain('Acme'))
  pick('Delete this desktop')
  fireEvent.click(within(await screen.findByRole('alertdialog')).getByRole('button', { name: 'Delete this desktop' }))
  await waitFor(() => expect(named(calls, 'DELETE', '/api/workspaces/1/desks/7')).toHaveLength(1))
  expect(guards.ask).toHaveBeenCalledTimes(1)
  rememberLogin(1, 'second', 2000)
  release()
  await act(async () => {})
  expect(guards.ask).toHaveBeenCalledTimes(1)
  expect(switcher().textContent).toContain('Acme')
  expect(localStorage.getItem('taskto:desk:1:1')).toBe('7')
})

test('a desk list that another login of the same account asked for does not rename the open desk', async () => {
  rememberLogin(1, 'first', 1000)
  let release: () => void = () => undefined
  const held = new Promise<void>((resolve) => {
    release = resolve
  })
  let hold = false
  let listed = summaries
  await mount(
    '/w/1/apps',
    {
      'GET /api/workspaces/1/desks': async () => {
        const reply = { body: { desks: listed } }
        if (hold) await held
        return reply
      },
    },
    '7',
  )
  await waitFor(() => expect(switcher().textContent).toContain('Acme'))
  hold = true
  listed = [summaries[0], { id: 7, name: 'Old response name', updated_at: '' }, summaries[2]]
  fireEvent.pointerDown(switcher())
  await act(async () => {})
  rememberLogin(1, 'second', 2000)
  release()
  await act(async () => {})
  expect(switcher().textContent).toContain('Acme')
  expect(switcher().textContent).not.toContain('Old response name')
})

test('a rename that succeeded for another login of the same account does not rename the open desk', async () => {
  rememberLogin(1, 'first', 1000)
  let release: () => void = () => undefined
  const held = new Promise<void>((resolve) => {
    release = resolve
  })
  const calls = await mount(
    '/w/1/apps',
    {
      'PATCH /api/workspaces/1/desks/7': async () => {
        await held
        return { body: deskOf(7, 'Old login rename reply', acme, 6) }
      },
    },
    '7',
  )
  await waitFor(() => expect(switcher().textContent).toContain('Acme'))
  pick('Rename this desktop')
  const dialog = await screen.findByRole('dialog')
  fireEvent.change(within(dialog).getByRole('textbox'), { target: { value: 'Old login rename reply' } })
  fireEvent.click(within(dialog).getByRole('button', { name: 'Save' }))
  await waitFor(() => expect(named(calls, 'PATCH', '/api/workspaces/1/desks/7')).toHaveLength(1))
  const listed = named(calls, 'GET', '/api/workspaces/1/desks').length
  rememberLogin(1, 'second', 2000)
  release()
  await act(async () => {})
  await act(async () => {})
  expect(named(calls, 'GET', '/api/workspaces/1/desks')).toHaveLength(listed)
  expect(switcher().textContent).toContain('Acme')
  expect(switcher().textContent).not.toContain('Old login rename reply')
})

const gate = () => {
  let release: () => void = () => undefined
  const held = new Promise<void>((resolve) => {
    release = resolve
  })
  return { held, release: () => release() }
}

test('a desk list refresh queued under one login does not start under the next login of the same account', async () => {
  rememberLogin(1, 'first', 1000)
  const { held, release } = gate()
  let hold = false
  const calls = await mount(
    '/w/1/apps',
    {
      'GET /api/workspaces/1/desks': async () => {
        const reply = {
          body: { desks: [summaries[0], { id: 7, name: 'New login name', updated_at: '' }, summaries[2]] },
        }
        if (!hold) return { body: { desks: summaries } }
        hold = false
        await held
        return reply
      },
    },
    '7',
  )
  await waitFor(() => expect(switcher().textContent).toContain('Acme'))
  const listed = named(calls, 'GET', '/api/workspaces/1/desks').length
  hold = true
  fireEvent.pointerDown(switcher())
  fireEvent.pointerDown(switcher())
  await waitFor(() => expect(named(calls, 'GET', '/api/workspaces/1/desks')).toHaveLength(listed + 1))
  rememberLogin(1, 'second', 2000)
  release()
  await act(async () => {})
  await act(async () => {})
  expect(named(calls, 'GET', '/api/workspaces/1/desks')).toHaveLength(listed + 1)
  expect(switcher().textContent).toContain('Acme')
})

test('a layout reply that another login of the same account outlived mounts no tabs, and the desk loads again', async () => {
  rememberLogin(1, 'first', 1000)
  const { held, release } = gate()
  let asked = 0
  window.history.replaceState(null, '', '/w/1/apps')
  localStorage.setItem('taskto:desk:1:1', '7')
  const calls = fakeFetch({
    ...base,
    'GET /api/workspaces/1/desks/7': async () => {
      asked += 1
      if (asked > 1) return { body: deskOf(7, 'Acme', acme, 6) }
      await held
      return {
        body: deskOf(7, 'Acme', {
          v: 1,
          focus: 'g',
          root: {
            group: 'g',
            active: 't',
            tabs: [
              { id: 't', path: '/w/1/boards' },
              { id: 'u', path: '/w/1/settings' },
            ],
          },
        }),
      }
    },
  } as Parameters<typeof fakeFetch>[0])
  render(<Harness />)
  await waitFor(() => expect(named(calls, 'GET', '/api/workspaces/1/desks/7')).toHaveLength(1))
  rememberLogin(1, 'second', 2000)
  release()
  await waitFor(() => expect(named(calls, 'GET', '/api/workspaces/1/desks/7')).toHaveLength(2))
  await act(async () => {})
  expect(screen.queryAllByRole('tab')).toHaveLength(0)
  expect(pages()).toEqual(['apps'])
})

test('a layout save the server applied whose reply came after another login of the same account sends nothing again, opens no prompt and keeps the tabs added since', async () => {
  rememberLogin(1, 'first', 1000)
  const { held, release } = gate()
  const server = { version: 5, layout: acme as unknown }
  let first = true
  guards.ask = vi.fn((go: () => void) => go())
  const calls = await mount(
    '/w/1/apps',
    {
      'PUT /api/workspaces/1/desks/7/layout': async (call: { body: unknown }) => {
        const sent = call.body as { version: number; layout: unknown }
        if (sent.version !== server.version) {
          return {
            status: 409,
            body: { error: 'changed', code: 'desk_changed', current: deskOf(7, 'Acme', server.layout, server.version) },
          }
        }
        server.version += 1
        server.layout = sent.layout
        const reply = { body: deskOf(7, 'Acme', server.layout, server.version) }
        if (!first) return reply
        first = false
        await held
        return reply
      },
    },
    '7',
  )
  await waitFor(() => expect(switcher().textContent).toContain('Acme'))
  vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] })
  newTab()
  await act(async () => {
    vi.advanceTimersByTime(SAVE_DELAY_MS)
  })
  expect(named(calls, 'PUT', '/api/workspaces/1/desks/7/layout')).toHaveLength(1)
  newTab()
  expect(screen.getAllByRole('tab')).toHaveLength(3)
  const asked = (guards.ask as ReturnType<typeof vi.fn>).mock.calls.length
  rememberLogin(1, 'second', 2000)
  release()
  await act(async () => {})
  await act(async () => {
    vi.advanceTimersByTime(SAVE_DELAY_MS)
  })
  await act(async () => {})
  await act(async () => {
    vi.advanceTimersByTime(SAVE_DELAY_MS)
  })
  await act(async () => {})
  const puts = named(calls, 'PUT', '/api/workspaces/1/desks/7/layout')
  expect(puts.map((c) => (c.body as { version: number }).version)).toEqual([5, 6])
  expect(guards.ask).toHaveBeenCalledTimes(asked)
  expect(screen.getAllByRole('tab')).toHaveLength(3)
  expect(server.version).toBe(7)
})

test('a layout save that failed late for another login of the same account does not write an acknowledged layout again', async () => {
  rememberLogin(1, 'first', 1000)
  const { held, release } = gate()
  let sent = 0
  const calls = await mount(
    '/w/1/apps',
    {
      'PUT /api/workspaces/1/desks/7/layout': async () => {
        sent += 1
        if (sent > 1) return { body: deskOf(7, 'Acme', acme, 6) }
        await held
        throw new TypeError('Failed to fetch')
      },
    },
    '7',
  )
  await waitFor(() => expect(switcher().textContent).toContain('Acme'))
  vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] })
  newTab()
  await act(async () => {
    vi.advanceTimersByTime(SAVE_DELAY_MS)
  })
  expect(named(calls, 'PUT', '/api/workspaces/1/desks/7/layout')).toHaveLength(1)
  rememberLogin(1, 'second', 2000)
  newTab()
  await act(async () => {
    window.dispatchEvent(new Event('pagehide'))
  })
  await act(async () => {})
  expect(named(calls, 'PUT', '/api/workspaces/1/desks/7/layout')).toHaveLength(2)
  release()
  await act(async () => {})
  await act(async () => {
    vi.advanceTimersByTime(SAVE_DELAY_MS * 2)
  })
  await act(async () => {})
  await act(async () => {
    window.dispatchEvent(new Event('pagehide'))
  })
  await act(async () => {})
  expect(named(calls, 'PUT', '/api/workspaces/1/desks/7/layout')).toHaveLength(2)
  expect(screen.getAllByRole('tab')).toHaveLength(3)
})

test('a desk renamed here back to the name it was loaded with shows that name before the next list arrives', async () => {
  const { held, release } = gate()
  let listed = summaries
  let hold = false
  await mount(
    '/w/1/apps',
    {
      'GET /api/workspaces/1/desks': async () => {
        const reply = { body: { desks: listed } }
        if (hold) await held
        return reply
      },
      'PATCH /api/workspaces/1/desks/7': { body: deskOf(7, 'Acme', acme, 6) },
    },
    '7',
  )
  await waitFor(() => expect(switcher().textContent).toContain('Acme'))
  listed = [summaries[0], { id: 7, name: 'Remote desk', updated_at: '' }, summaries[2]]
  fireEvent.pointerDown(switcher())
  await waitFor(() => expect(switcher().textContent).toContain('Remote desk'))
  hold = true
  pick('Rename this desktop')
  const dialog = await screen.findByRole('dialog')
  fireEvent.change(within(dialog).getByRole('textbox'), { target: { value: 'Acme' } })
  fireEvent.click(within(dialog).getByRole('button', { name: 'Save' }))
  await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
  expect(switcher().textContent).toContain('Acme')
  release()
  await act(async () => {})
})

test('a desk renamed here and renamed back to its earlier listed name by another browser shows that name', async () => {
  const listed = [summaries[0], { id: 7, name: 'Remote desk', updated_at: '' }, summaries[2]]
  let release: () => void = () => undefined
  const held = new Promise<void>((resolve) => {
    release = resolve
  })
  const calls = await mount(
    '/w/1/apps',
    {
      'GET /api/workspaces/1/desks': () => ({ body: { desks: listed } }),
      'PATCH /api/workspaces/1/desks/7': async () => {
        await held
        return { body: deskOf(7, 'Temporary local name', acme, 6) }
      },
    },
    '7',
  )
  await waitFor(() => expect(switcher().textContent).toContain('Remote desk'))
  pick('Rename this desktop')
  const dialog = await screen.findByRole('dialog')
  fireEvent.change(within(dialog).getByRole('textbox'), { target: { value: 'Temporary local name' } })
  fireEvent.click(within(dialog).getByRole('button', { name: 'Save' }))
  await waitFor(() => expect(named(calls, 'PATCH', '/api/workspaces/1/desks/7')).toHaveLength(1))
  release()
  await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
  const after = () => calls.slice(calls.findIndex((c) => c.method === 'PATCH')).filter((c) => c.method === 'GET')
  await waitFor(() => expect(after().length).toBeGreaterThan(0))
  await after()[0].read
  await act(async () => {})
  expect(switcher().textContent).toContain('Remote desk')
})

test('a desk list asked for before this browser renamed the desk does not undo the rename, and the list is asked for again', async () => {
  const gates: Promise<void>[] = []
  const opens: (() => void)[] = []
  const gate = () => {
    gates.push(
      new Promise<void>((resolve) => {
        opens.push(resolve)
      }),
    )
  }
  let listed = summaries
  const calls = await mount(
    '/w/1/apps',
    {
      'GET /api/workspaces/1/desks': async () => {
        const reply = { body: { desks: listed } }
        await gates.shift()
        return reply
      },
      'PATCH /api/workspaces/1/desks/7': () => {
        listed = [summaries[0], { id: 7, name: 'Acme Inc', updated_at: '' }, summaries[2]]
        return { body: deskOf(7, 'Acme Inc', acme, 6) }
      },
    },
    '7',
  )
  await waitFor(() => expect(switcher().textContent).toContain('Acme'))
  gate()
  gate()
  fireEvent.pointerDown(switcher())
  await act(async () => {})
  pick('Rename this desktop')
  const dialog = await screen.findByRole('dialog')
  fireEvent.change(within(dialog).getByRole('textbox'), { target: { value: 'Acme Inc' } })
  fireEvent.click(within(dialog).getByRole('button', { name: 'Save' }))
  await waitFor(() => expect(switcher().textContent).toContain('Acme Inc'))
  const before = named(calls, 'GET', '/api/workspaces/1/desks').length
  opens[0]()
  await waitFor(() => expect(named(calls, 'GET', '/api/workspaces/1/desks')).toHaveLength(before + 1))
  await act(async () => {})
  expect(switcher().textContent).toContain('Acme Inc')
  opens[1]()
  await act(async () => {})
  fireEvent.click(switcher())
  expect(screen.getAllByRole('menuitemradio').map((i) => i.textContent)).toEqual([
    'Your main desktop',
    'Acme Inc',
    'Launch',
  ])
})

test('a layout save whose reply arrives after another session began is dropped: nothing is sent again, asked or said, and its version is not kept', async () => {
  guards.ask = vi.fn((go: () => void) => go())
  const { held, release } = gate()
  const calls = await mount(
    '/w/1/apps',
    {
      'PUT /api/workspaces/1/desks/7/layout': async () => {
        await held
        return { body: deskOf(7, 'Acme', acme, 9) }
      },
      'PATCH /api/workspaces/1/desks/7': (call: Call) => ({
        body: deskOf(7, (call.body as { name: string }).name, acme, 10),
      }),
    },
    '7',
  )
  await waitFor(() => expect(switcher().textContent).toContain('Acme'))
  vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] })
  newTab()
  await act(async () => {
    vi.advanceTimersByTime(SAVE_DELAY_MS)
  })
  expect(named(calls, 'PUT', '/api/workspaces/1/desks/7/layout')).toHaveLength(1)
  newTab()
  act(() => beginSession(2))
  const asked = (guards.ask as ReturnType<typeof vi.fn>).mock.calls.length
  release()
  await act(async () => {})
  await act(async () => {
    vi.advanceTimersByTime(SAVE_DELAY_MS * 2)
  })
  await act(async () => {
    window.dispatchEvent(new Event('pagehide'))
  })
  await act(async () => {})
  expect(named(calls, 'PUT', '/api/workspaces/1/desks/7/layout')).toHaveLength(1)
  expect(guards.ask).toHaveBeenCalledTimes(asked)
  expect(screen.queryByText('Your changes could not be saved. Try again.')).toBeNull()
  vi.useRealTimers()
  pick('Rename this desktop')
  const dialog = await screen.findByRole('dialog')
  fireEvent.change(within(dialog).getByRole('textbox'), { target: { value: 'Acme Inc' } })
  fireEvent.click(within(dialog).getByRole('button', { name: 'Save' }))
  await waitFor(() => expect(named(calls, 'PATCH', '/api/workspaces/1/desks/7')).toHaveLength(1))
  expect(named(calls, 'PATCH', '/api/workspaces/1/desks/7')[0].body).toEqual({ version: 5, name: 'Acme Inc' })
})

test('a named desk keeps opened conversations and apps and reopens a saved folder', async () => {
  const path = '/api/workspaces/1/desks/7/items'
  const calls = await mount(
    '/w/1/conversations/21',
    {
      [`GET ${path}`]: {
        body: { color: 'blue', items: [{ id: 5, target: { space: 3, folder: 'plans/June' }, title: 'Team' }] },
      },
      [`POST ${path}`]: { status: 204 },
    },
    '7',
  )
  const edits = () => named(calls, 'POST', path).map((c) => c.body)
  await waitFor(() => expect(edits()).toContainEqual({ add: { conversation: 21 } }))
  pick('Desktop contents and color')
  const color = await screen.findByRole('combobox', { name: 'Desktop color' })
  expect((color as HTMLSelectElement).value).toBe('blue')
  fireEvent.change(color, { target: { value: 'green' } })
  await waitFor(() => expect(edits()).toContainEqual({ color: 'green' }))
  fireEvent.click(screen.getByRole('button', { name: 'plans/June' }))
  await waitFor(() => expect(location.pathname).toBe('/w/1/knowledge/folder%3A3%3Aplans%2FJune'))
  window.history.pushState(null, '', '/w/1/apps/3-7')
  fireEvent.popState(window)
  await waitFor(() => expect(edits()).toContainEqual({ add: { space: 3, app: 7 } }))
})

test('opening a tab on a full named desk does not interrupt navigation', async () => {
  const path = '/api/workspaces/1/desks/7/items'
  const calls = await mount(
    '/w/1/conversations/21',
    { [`POST ${path}`]: { status: 409, body: { code: 'desk_full', params: { max: 200 } } } },
    '7',
  )
  await waitFor(() => expect(named(calls, 'POST', path)).toHaveLength(1))
  await act(async () => {})
  expect(screen.queryByText(/This desk already has/)).toBeNull()
})

test('reloading a named desk does not add back a link removed while its tab was open', async () => {
  const path = '/api/workspaces/1/desks/7/items'
  const calls = await mount(
    '/w/1/apps/3-7',
    {
      'GET /api/workspaces/1/desks/7': { body: deskOf(7, 'Acme', layoutOf('apps/3-7'), 5) },
      [`GET ${path}`]: { body: { color: '', items: [] } },
      [`POST ${path}`]: { status: 204 },
    },
    '7',
  )
  await act(async () => {})
  expect(named(calls, 'POST', path)).toHaveLength(0)
  window.history.pushState(null, '', '/w/1/apps/3-8')
  fireEvent.popState(window)
  await waitFor(() => expect(named(calls, 'POST', path).map((c) => c.body)).toEqual([{ add: { space: 3, app: 8 } }]))
})
