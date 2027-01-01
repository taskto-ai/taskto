// @vitest-environment jsdom

import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'
import type { Me } from '../api'
import { appPath } from '../apps/route'
import { t } from '../i18n'
import { WIDE } from '../media'
import { type BeforeLeave, navigate, setFocusedPlace, usePath, whenNoGuards } from '../router'
import { beginSession } from '../session'
import { SECTION_LABEL } from '../shell/nav'
import { Shell } from '../shell/Shell'
import { DeskInSidebar as Desk, newTab } from '../test/deskSlot'
import { type Call, fakeFetch } from '../test/fakes'
import { resetToasts, Toaster } from '../ui/Toast'
import { SAVE_DELAY_MS } from './useDesk'

const guards = vi.hoisted(() => ({
  ask: null as BeforeLeave | null,
  by: {} as Record<string, BeforeLeave>,
  dialog: false,
  privateTitle: false,
  reported: {} as Record<string, string>,
  refresh: new Set<() => void>(),
}))

vi.mock('../shell/SectionPage', async () => {
  const { useBeforeLeave, usePlaceTitle } = await import('../router')
  const { useEffect, useState } = await import('react')
  return {
    Loading: () => null,
    SectionPage: ({ route }: { route: { section: string; item?: string } }) => {
      const [, redraw] = useState(0)
      useEffect(() => {
        const again = () => redraw((n) => n + 1)
        guards.refresh.add(again)
        return () => {
          guards.refresh.delete(again)
        }
      }, [])
      useBeforeLeave(guards.by[route.section] ?? guards.ask)
      usePlaceTitle(
        guards.reported[route.section] ??
          (route.section === 'conversations' && guards.privateTitle ? 'Private excerpt' : null),
      )
      return (
        <div data-testid="page">
          {route.section}
          {route.item ? `:${route.item}` : ''}
          <input aria-label={`Draft of ${route.section}`} />
          {guards.dialog && route.section === 'boards' && (
            <dialog open>
              <button type="button">Keep editing</button>
            </dialog>
          )}
        </div>
      )
    },
  }
})

const me: Me = {
  user: { id: 1, email: 'owner@example.com', name: 'Owner' },
  workspaces: [
    { id: 1, name: 'Home', role: 'admin' },
    { id: 2, name: 'Team', role: 'member' },
  ],
  can_create_workspace: false,
  has_password: true,
  password_login: true,
  is_operator: false,
}

const two = {
  v: 1,
  focus: 'ga',
  root: {
    split: 'row',
    sizes: [0.5, 0.5],
    children: [
      {
        group: 'ga',
        active: 'ta',
        tabs: [
          { id: 'ta', path: '/w/1/conversations' },
          { id: 'tb', path: '/w/1/knowledge' },
        ],
      },
      { group: 'gb', active: 'tc', tabs: [{ id: 'tc', path: '/w/1/boards' }] },
    ],
  },
}

const other = { v: 1, focus: 'gz', root: { group: 'gz', active: 'tz', tabs: [{ id: 'tz', path: '/w/1/apps' }] } }

const deskOf = (layout: unknown, version = 3) => ({
  id: 9,
  name: '',
  layout,
  version,
  updated_at: '2026-01-01T00:00:00Z',
})

function Harness() {
  const path = usePath()
  return <Desk me={me} workspace={me.workspaces[0]} path={path} failed={null} />
}

function Landing() {
  const url = usePath()
  return <Desk me={me} workspace={me.workspaces[0]} path={url === '/' ? '/w/1/boards' : url} failed={null} />
}

const desks = (layout: unknown, version = 3) => ({
  'GET /api/workspaces/1/desks/main': { body: deskOf(layout, version) },
  'PUT /api/workspaces/1/desks/main/layout': (call: { body: unknown }) => {
    const sent = call.body as { version: number; layout: unknown }
    return { body: deskOf(sent.layout, sent.version + 1) }
  },
})

const pages = () => screen.getAllByTestId('page').map((p) => p.textContent)
const puts = (calls: Call[]) => calls.filter((c) => c.method === 'PUT')

async function mount(layout: unknown, at: string, routes: Record<string, unknown> = {}) {
  window.history.replaceState(null, '', at)
  const calls = fakeFetch({ ...desks(layout), ...routes } as Parameters<typeof fakeFetch>[0])
  render(<Harness />)
  await screen.findAllByTestId('page')
  await waitFor(() => expect(calls.some((c) => c.method === 'GET')).toBe(true))
  await act(async () => {})
  return calls
}

async function wait(ms: number) {
  await act(async () => {
    vi.advanceTimersByTime(ms)
  })
  await act(async () => {})
}

beforeEach(() => {
  guards.ask = null
  guards.by = {}
  guards.dialog = false
  guards.privateTitle = false
  guards.reported = {}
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

test.each(Object.entries(SECTION_LABEL))('browser title follows the %s section', async (section, label) => {
  const path = `/w/1/${section}`
  const layout = { v: 1, focus: 'g', root: { group: 'g', active: 'a', tabs: [{ id: 'a', path }] } }
  await mount(layout, path)
  await waitFor(() => expect(document.title).toBe(`${t(label)} – Home – taskto.ai`))
})

test('browser title names an app once its page reports the loaded name', async () => {
  const path = appPath(1, 2, 3)
  const layout = { v: 1, focus: 'g', root: { group: 'g', active: 'a', tabs: [{ id: 'a', path }] } }
  guards.reported = { apps: 'Expenses' }
  await mount(layout, path)
  await waitFor(() => expect(document.title).toBe('Expenses – Home – taskto.ai'))
  expect(document.title).not.toContain(t(SECTION_LABEL.apps))
})

test('browser title follows the focused pane', async () => {
  guards.privateTitle = true
  await mount(two, '/w/1/conversations')
  await waitFor(() => expect(document.title).toBe(`${t(SECTION_LABEL.conversations)} – Home – taskto.ai`))
  fireEvent.pointerDown(within(screen.getAllByRole('region')[1]).getByTestId('page'))
  await waitFor(() => expect(document.title).toBe(`${t(SECTION_LABEL.boards)} – Home – taskto.ai`))
  act(() => navigate('/w/1/apps'))
  await waitFor(() => expect(document.title).toBe(`${t(SECTION_LABEL.apps)} – Home – taskto.ai`))
})

test('a saved two-pane layout draws both panes, and only the active tab of each is mounted', async () => {
  await mount(two, '/w/1/conversations')
  expect(pages()).toEqual(['conversations', 'boards'])
  expect(screen.getAllByRole('tab')).toHaveLength(3)
  expect(screen.getAllByRole('tablist')).toHaveLength(2)
})

test('a sidebar link changes only the focused pane, and the layout is saved with it', async () => {
  const calls = await mount(two, '/w/1/conversations')
  vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] })
  act(() => navigate('/w/1/settings'))
  expect(pages()).toEqual(['settings', 'boards'])
  await wait(SAVE_DELAY_MS)
  const sent = puts(calls)
  expect(sent).toHaveLength(1)
  const layout = (sent[0].body as { layout: typeof two }).layout
  expect(layout.root.children[0]).toMatchObject({ tabs: [{ path: '/w/1/settings' }, { path: '/w/1/knowledge' }] })
  expect(layout.root.children[1]).toEqual(two.root.children[1])
})

test('pointing into the other pane moves the address to its page by replacing it', async () => {
  await mount(two, '/w/1/conversations')
  const replace = vi.spyOn(window.history, 'replaceState')
  const push = vi.spyOn(window.history, 'pushState')
  const other = screen.getAllByRole('region')[1]
  fireEvent.pointerDown(within(other).getByTestId('page'))
  await waitFor(() => expect(window.location.pathname).toBe('/w/1/boards'))
  expect(replace).toHaveBeenCalled()
  expect(push).not.toHaveBeenCalled()
  act(() => navigate('/w/1/apps'))
  expect(pages()).toEqual(['conversations', 'apps'])
})

test('an address that is already a tab activates that tab instead of opening a second one', async () => {
  await mount(two, '/w/1/knowledge')
  expect(pages()).toEqual(['knowledge', 'boards'])
  act(() => navigate('/w/1/boards'))
  expect(pages()).toEqual(['knowledge', 'boards'])
  expect(screen.getAllByRole('tab')).toHaveLength(3)
  expect(window.location.pathname).toBe('/w/1/boards')
})

test('arriving with no address of a page shows the saved desk as it was and changes nothing', async () => {
  window.history.replaceState(null, '', '/')
  const calls = fakeFetch(desks(two))
  render(<Landing />)
  await screen.findAllByTestId('page')
  await waitFor(() => expect(window.location.pathname).toBe('/w/1/conversations'))
  expect(pages()).toEqual(['conversations', 'boards'])
  vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] })
  await wait(SAVE_DELAY_MS * 2)
  expect(puts(calls)).toHaveLength(0)
})

test('a deep link goes to the focused tab', async () => {
  await mount(two, '/w/1/settings')
  expect(pages()).toEqual(['settings', 'boards'])
})

test('closing a tab with unsaved changes asks first and closes only when told to go', async () => {
  guards.ask = vi.fn()
  await mount(two, '/w/1/conversations')
  fireEvent.click(screen.getByRole('button', { name: 'Close Conversations' }))
  expect(guards.ask).toHaveBeenCalledTimes(1)
  expect(screen.getAllByRole('tab')).toHaveLength(3)
  act(() => (guards.ask as unknown as { mock: { calls: [() => void][] } }).mock.calls[0][0]())
  expect(screen.getAllByRole('tab')).toHaveLength(2)
  expect(pages()).toEqual(['knowledge', 'boards'])
})

test('replacing the active page and closing a pane each ask the page they would end, and nobody else', async () => {
  guards.ask = vi.fn()
  await mount(two, '/w/1/conversations')
  const asked = () => (guards.ask as unknown as { mock: { calls: unknown[] } }).mock.calls.length
  const step = (act: () => void, calls: number) => {
    const before = asked()
    act()
    expect(asked() - before).toBe(calls)
  }
  step(() => fireEvent.click(screen.getByRole('tab', { name: 'Files & Docs' })), 1)
  step(() => newTab(), 1)
  expect(pages()).toEqual(['conversations', 'boards'])
  expect(screen.getAllByRole('tab')).toHaveLength(3)
  step(() => fireEvent.click(screen.getByRole('tab', { name: 'Conversations' })), 0)
  const agree = guards.ask as unknown as { mockImplementation: (fn: (go: () => void) => void) => void }
  agree.mockImplementation((go) => go())
  step(() => fireEvent.click(screen.getByRole('button', { name: 'Close Boards' })), 1)
  expect(pages()).toEqual(['conversations'])
})

const drafts = () => screen.getAllByTestId('page').map((p) => p.querySelector('input') as HTMLInputElement)
const write = (at: number, text: string) => fireEvent.change(drafts()[at], { target: { value: text } })

test('splitting to the side or below keeps every page and its draft, and asks nobody', async () => {
  guards.ask = vi.fn()
  await mount(two, '/w/1/conversations')
  write(0, 'first')
  write(1, 'second')
  const before = drafts()
  fireEvent.click(screen.getAllByRole('button', { name: 'Split below' })[0])
  expect([drafts()[0], drafts()[2]]).toEqual(before)
  expect(drafts().map((d) => d.value)).toEqual(['first', '', 'second'])
  fireEvent.click(screen.getAllByRole('button', { name: 'Split to the side' })[2])
  expect([drafts()[0], drafts()[2]]).toEqual(before)
  expect(drafts().map((d) => d.value)).toEqual(['first', '', 'second', ''])
  expect(asked(guards.ask)).toHaveLength(0)
  const cells = [...document.querySelectorAll<HTMLElement>('.desk-cell')]
  expect(cells.map((c) => [c.style.gridColumn, c.style.gridRow])).toEqual([
    ['1 / 2', '1 / 2'],
    ['1 / 2', '2 / 3'],
    ['2 / 3', '1 / 3'],
    ['3 / 4', '1 / 3'],
  ])
  const grid = document.querySelector<HTMLElement>('.desk-grid')
  expect(grid?.style.gridTemplateColumns).toBe(
    'minmax(min-content, 5000fr) minmax(min-content, 2500fr) minmax(min-content, 2500fr)',
  )
  expect(grid?.style.gridTemplateRows).toBe('minmax(0px, 5000fr) minmax(0px, 5000fr)')
})

test('collapsing a split keeps the pages that stay, and asks only the page it closes', async () => {
  guards.by.boards = vi.fn((go: () => void) => go())
  guards.by.conversations = vi.fn()
  await mount(two, '/w/1/conversations')
  write(0, 'kept')
  const before = drafts()[0]
  fireEvent.click(screen.getByRole('button', { name: 'Close Boards' }))
  expect(asked(guards.by.boards)).toHaveLength(1)
  expect(asked(guards.by.conversations)).toHaveLength(0)
  expect(pages()).toEqual(['conversations'])
  expect(drafts()[0]).toBe(before)
  expect(drafts()[0].value).toBe('kept')
  expect(document.querySelector<HTMLElement>('.desk-cell')?.style.gridColumn).toBe('1 / 2')
})

test('a change made while a save is in flight is sent after it even if the desk went away', async () => {
  let release: () => void = () => undefined
  const held = new Promise<void>((resolve) => {
    release = resolve
  })
  let first = true
  const calls = await mount(two, '/w/1/conversations', {
    'PUT /api/workspaces/1/desks/main/layout': async (call: { body: unknown }) => {
      const sent = call.body as { version: number; layout: unknown }
      if (first) {
        first = false
        await held
      }
      return { body: deskOf(sent.layout, sent.version + 1) }
    },
  })
  vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] })
  fireEvent.click(screen.getByRole('tab', { name: 'Files & Docs' }))
  await wait(SAVE_DELAY_MS)
  expect(puts(calls)).toHaveLength(1)
  newTab()
  cleanup()
  expect(puts(calls)).toHaveLength(1)
  release()
  await wait(0)
  await wait(0)
  expect(puts(calls)).toHaveLength(2)
  expect((puts(calls)[1].body as { version: number }).version).toBe(4)
})

test('several quick changes are saved once, 800 ms after the last, with the version read', async () => {
  const calls = await mount(two, '/w/1/conversations')
  vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] })
  fireEvent.click(screen.getByRole('tab', { name: 'Files & Docs' }))
  await wait(SAVE_DELAY_MS - 1)
  newTab()
  await wait(SAVE_DELAY_MS - 1)
  expect(puts(calls)).toHaveLength(0)
  await wait(1)
  expect(puts(calls)).toHaveLength(1)
  expect((puts(calls)[0].body as { version: number }).version).toBe(3)
  fireEvent.click(screen.getAllByRole('button', { name: 'New tab' })[1])
  await wait(SAVE_DELAY_MS)
  expect(puts(calls)).toHaveLength(2)
  expect((puts(calls)[1].body as { version: number }).version).toBe(4)
})

test('a save that fails says so, keeps the change, and the next change sends both', async () => {
  let refuse = true
  const calls = await mount(two, '/w/1/conversations', {
    'PUT /api/workspaces/1/desks/main/layout': (call: { body: unknown }) =>
      refuse
        ? { status: 500, body: { error: 'down' } }
        : { body: deskOf((call.body as { layout: unknown }).layout, 4) },
  })
  render(<Toaster />)
  vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] })
  fireEvent.click(screen.getByRole('tab', { name: 'Files & Docs' }))
  await wait(SAVE_DELAY_MS)
  expect(puts(calls)).toHaveLength(1)
  expect(screen.getAllByText('Your changes could not be saved. Try again.')).not.toHaveLength(0)
  await wait(SAVE_DELAY_MS * 3)
  expect(puts(calls)).toHaveLength(1)
  refuse = false
  newTab()
  await wait(SAVE_DELAY_MS)
  expect(puts(calls)).toHaveLength(2)
  const layout = (puts(calls)[1].body as { layout: typeof two }).layout
  expect(layout.root.children[0].tabs).toHaveLength(3)
  expect(layout.root.children[0].active).not.toBe('ta')
})

test('a save that fails while offline says nothing and is sent when the connection returns', async () => {
  let refuse = true
  const calls = await mount(two, '/w/1/conversations', {
    'PUT /api/workspaces/1/desks/main/layout': (call: { body: unknown }) =>
      refuse
        ? { status: 500, body: { error: 'down' } }
        : { body: deskOf((call.body as { layout: unknown }).layout, 4) },
  })
  render(<Toaster />)
  vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] })
  const online = vi.spyOn(window.navigator, 'onLine', 'get').mockReturnValue(false)
  fireEvent.click(screen.getByRole('tab', { name: 'Files & Docs' }))
  await wait(SAVE_DELAY_MS)
  expect(puts(calls)).toHaveLength(1)
  expect(screen.queryByText('Your changes could not be saved. Try again.')).toBeNull()
  refuse = false
  online.mockReturnValue(true)
  await act(async () => {
    window.dispatchEvent(new Event('online'))
  })
  await wait(SAVE_DELAY_MS)
  expect(puts(calls)).toHaveLength(2)
  online.mockRestore()
})

test('leaving the page sends a pending change at once, kept alive', async () => {
  const calls = await mount(two, '/w/1/conversations')
  fireEvent.click(screen.getByRole('tab', { name: 'Files & Docs' }))
  expect(puts(calls)).toHaveLength(0)
  act(() => {
    window.dispatchEvent(new Event('pagehide'))
  })
  await waitFor(() => expect(puts(calls)).toHaveLength(1))
  const init = vi.mocked(fetch).mock.calls.find(([, i]) => i?.method === 'PUT')?.[1]
  expect(init?.keepalive).toBe(true)
})

test('a conflict adopts the layout the server has and its version', async () => {
  const calls = await mount(two, '/w/1/conversations', {
    'PUT /api/workspaces/1/desks/main/layout': (call: { body: unknown }) =>
      (call.body as { version: number }).version === 3
        ? { status: 409, body: { error: 'changed', code: 'desk_changed', current: deskOf(other, 7) } }
        : { body: deskOf(other, 8) },
  })
  vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] })
  fireEvent.click(screen.getByRole('tab', { name: 'Files & Docs' }))
  await wait(SAVE_DELAY_MS)
  expect(pages()).toEqual(['apps'])
  expect(window.location.pathname).toBe('/w/1/apps')
  expect(puts(calls)).toHaveLength(1)
  newTab()
  await wait(SAVE_DELAY_MS)
  expect((puts(calls)[1].body as { version: number }).version).toBe(7)
})

test('nothing is sent once another session has begun', async () => {
  const calls = await mount(two, '/w/1/conversations')
  vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] })
  fireEvent.click(screen.getByRole('tab', { name: 'Files & Docs' }))
  act(() => beginSession(2))
  await wait(SAVE_DELAY_MS)
  act(() => {
    window.dispatchEvent(new Event('pagehide'))
  })
  expect(puts(calls)).toHaveLength(0)
})

test('a pending change is sent when the desk goes away in the same session, as on a switch of workspace', async () => {
  const calls = await mount(two, '/w/1/conversations')
  fireEvent.click(screen.getByRole('tab', { name: 'Files & Docs' }))
  expect(puts(calls)).toHaveLength(0)
  cleanup()
  await waitFor(() => expect(puts(calls)).toHaveLength(1))
})

test('a pending change is not sent after the desk is gone and the session ended', async () => {
  const calls = await mount(two, '/w/1/conversations')
  vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] })
  fireEvent.click(screen.getByRole('tab', { name: 'Files & Docs' }))
  act(() => beginSession(2))
  cleanup()
  await wait(SAVE_DELAY_MS * 2)
  expect(puts(calls)).toHaveLength(0)
})

test('a desk that could not be loaded shows the address as one pane and is never overwritten', async () => {
  window.history.replaceState(null, '', '/w/1/boards')
  const calls = fakeFetch({ 'GET /api/workspaces/1/desks/main': { status: 500, body: { error: 'down' } } })
  render(<Harness />)
  await screen.findAllByTestId('page')
  expect(pages()).toEqual(['boards'])
  vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] })
  newTab()
  await wait(SAVE_DELAY_MS * 2)
  act(() => {
    window.dispatchEvent(new Event('pagehide'))
  })
  expect(puts(calls)).toHaveLength(0)
})

test('a saved desk that names another workspace is not used', async () => {
  const foreign = {
    ...other,
    root: {
      group: 'gz',
      active: 'tz',
      tabs: [
        { id: 'tz', path: '/w/1/apps' },
        { id: 'ty', path: '/w/2/apps' },
      ],
    },
  }
  const calls = await mount(foreign, '/w/1/boards')
  expect(pages()).toEqual(['boards'])
  expect(screen.queryAllByRole('tab')).toHaveLength(0)
  expect(puts(calls)).toHaveLength(0)
})

test('a desk a released server saved with an escaped path that is not UTF-8 keeps every tab after the first change', async () => {
  const saved = {
    v: 1,
    focus: 'ga',
    root: {
      group: 'ga',
      active: 'tb',
      tabs: [
        { id: 'ta', path: '/w/1/apps/%ff' },
        { id: 'tb', path: '/w/1/boards' },
      ],
    },
  }
  const calls = await mount(saved, '/w/1/boards')
  expect(screen.getAllByRole('tab')).toHaveLength(2)
  vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] })
  newTab()
  await wait(SAVE_DELAY_MS)
  const sent = puts(calls)
  expect(sent).toHaveLength(1)
  const tabs = (sent[0].body as { layout: { root: { tabs: { path: string }[] } } }).layout.root.tabs
  expect(tabs.map((x) => x.path)).toEqual(expect.arrayContaining(['/w/1/apps/%ff', '/w/1/boards']))
  expect(tabs).toHaveLength(3)
})

test('the shell draws the desk on a wide screen and the single page below it', async () => {
  const query = (wide: boolean) =>
    vi.stubGlobal('matchMedia', (q: string) => ({
      matches: q === WIDE ? wide : false,
      media: q,
      addEventListener: () => undefined,
      removeEventListener: () => undefined,
    }))
  window.history.replaceState(null, '', '/w/1/boards')
  fakeFetch(desks(two))
  query(false)
  const narrow = render(<Shell me={me} onLogout={() => undefined} />)
  await screen.findByTestId('page')
  expect(screen.queryByRole('tablist')).toBeNull()
  narrow.unmount()
  query(true)
  render(<Shell me={me} onLogout={() => undefined} />)
  await screen.findAllByRole('tablist')
})

const crossed = {
  v: 1,
  focus: 'ga',
  root: {
    split: 'row',
    sizes: [0.5, 0.5],
    children: [
      { group: 'ga', active: 'ta', tabs: [{ id: 'ta', path: '/w/1/conversations' }] },
      {
        group: 'gb',
        active: 'tc',
        tabs: [
          { id: 'tc', path: '/w/1/boards' },
          { id: 'td', path: '/w/1/knowledge' },
        ],
      },
    ],
  },
}

const asked = (fn: unknown) => (fn as { mock: { calls: [() => void][] } }).mock.calls

test('no page is drawn before the saved desk is known, so there is no draft for it to replace', async () => {
  let release: () => void = () => undefined
  const held = new Promise<void>((resolve) => {
    release = resolve
  })
  window.history.replaceState(null, '', '/w/1/conversations')
  fakeFetch({
    'GET /api/workspaces/1/desks/main': async () => {
      await held
      return { body: deskOf(crossed) }
    },
  })
  render(<Harness />)
  await act(async () => {})
  expect(screen.queryAllByTestId('page')).toHaveLength(0)
  release()
  await screen.findAllByTestId('page')
  expect(pages()).toEqual(['conversations', 'boards'])
})

test('a saved address in another pane’s hidden tab asks that pane’s page before it is replaced, and keeps the address on the shown tab meanwhile', async () => {
  guards.by.boards = vi.fn()
  await mount(crossed, '/w/1/conversations')
  act(() => navigate('/w/1/knowledge'))
  expect(asked(guards.by.boards)).toHaveLength(1)
  expect(pages()).toEqual(['conversations', 'boards'])
  expect(window.location.pathname).toBe('/w/1/conversations')
  act(() => asked(guards.by.boards)[0][0]())
  expect(pages()).toEqual(['conversations', 'knowledge'])
  expect(window.location.pathname).toBe('/w/1/knowledge')
})

test('an address that only moves focus to the other pane’s shown tab asks nobody', async () => {
  guards.by.boards = vi.fn()
  await mount(crossed, '/w/1/conversations')
  act(() => navigate('/w/1/boards'))
  expect(asked(guards.by.boards)).toHaveLength(0)
  expect(pages()).toEqual(['conversations', 'boards'])
})

test('a conflict asks the pages before it adopts the server’s layout, and does not save over it meanwhile', async () => {
  guards.by.conversations = vi.fn()
  const panes = () => Array.from(document.querySelectorAll<HTMLElement>('.desk-pane'))
  const calls = await mount(two, '/w/1/conversations', {
    'PUT /api/workspaces/1/desks/main/layout': (call: { body: unknown }) =>
      (call.body as { version: number }).version === 3
        ? { status: 409, body: { error: 'changed', code: 'desk_changed', current: deskOf(other, 7) } }
        : { body: deskOf(other, 8) },
  })
  vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] })
  fireEvent.pointerDown(within(panes()[1]).getByTestId('page'))
  await wait(SAVE_DELAY_MS)
  expect(puts(calls)).toHaveLength(1)
  expect(asked(guards.by.conversations)).toHaveLength(1)
  expect(pages()).toEqual(['conversations', 'boards'])
  await wait(SAVE_DELAY_MS * 3)
  expect(puts(calls)).toHaveLength(1)
  act(() => asked(guards.by.conversations)[0][0]())
  expect(pages()).toEqual(['apps'])
  newTab()
  await wait(SAVE_DELAY_MS)
  expect((puts(calls)[1].body as { version: number }).version).toBe(7)
})

test('a conflict with an empty layout adopts it, shows one pane and does not save over it', async () => {
  const empty = { v: 1, focus: '', root: null }
  const calls = await mount(two, '/w/1/conversations', {
    'PUT /api/workspaces/1/desks/main/layout': (call: { body: unknown }) =>
      (call.body as { version: number }).version === 3
        ? { status: 409, body: { error: 'changed', code: 'desk_changed', current: deskOf(empty, 7) } }
        : { body: deskOf((call.body as { layout: unknown }).layout, 8) },
  })
  vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] })
  fireEvent.click(screen.getByRole('tab', { name: 'Files & Docs' }))
  await wait(SAVE_DELAY_MS)
  await wait(SAVE_DELAY_MS * 3)
  expect(puts(calls)).toHaveLength(1)
  expect(screen.queryAllByRole('tab')).toHaveLength(0)
  expect(pages()).toEqual(['knowledge'])
  newTab()
  await wait(SAVE_DELAY_MS)
  expect((puts(calls)[1].body as { version: number }).version).toBe(7)
})

test('a document whose address is longer than the server keeps is shown, and saved as its section', async () => {
  const long = `/w/1/knowledge/${encodeURIComponent('字'.repeat(60))}`
  const calls = await mount(two, long)
  expect(pages()[0]).toContain('knowledge:')
  vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] })
  newTab()
  await wait(SAVE_DELAY_MS)
  const sent = puts(calls)[0].body as { layout: typeof two }
  const stored = JSON.stringify(sent.layout).match(/"path":"([^"]*)"/g) ?? []
  expect(stored.length).toBeGreaterThan(0)
  for (const entry of stored) expect(new TextEncoder().encode(entry).length - 9).toBeLessThanOrEqual(512)
  expect(sent.layout.root.children[0].tabs[0].path).toBe('/w/1/knowledge')
})

test('closing a tab leaves the focus on the tab that is shown next, or on the focused pane’s when a pane goes', async () => {
  await mount(two, '/w/1/conversations')
  const close = screen.getByRole('button', { name: 'Close Conversations' })
  close.focus()
  fireEvent.click(close)
  await waitFor(() => expect(document.activeElement).toBe(screen.getByRole('tab', { name: 'Files & Docs' })))
  const boards = screen.getByRole('button', { name: 'Close Boards' })
  boards.focus()
  fireEvent.click(boards)
  await waitFor(() => expect(document.activeElement).toBe(document.querySelector('.desk-pane[data-focused="true"]')))
})

test('leaving the page while a save is in flight sends the newer layout at once, kept alive, at the confirmed version', async () => {
  let release: () => void = () => undefined
  const held = new Promise<void>((resolve) => {
    release = resolve
  })
  let first = true
  const calls = await mount(two, '/w/1/conversations', {
    'PUT /api/workspaces/1/desks/main/layout': async (call: { body: unknown }) => {
      const sent = call.body as { version: number; layout: unknown }
      if (first) {
        first = false
        await held
      }
      return { body: deskOf(sent.layout, sent.version + 1) }
    },
  })
  vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] })
  fireEvent.click(screen.getByRole('tab', { name: 'Files & Docs' }))
  await wait(SAVE_DELAY_MS)
  expect(puts(calls)).toHaveLength(1)
  newTab()
  act(() => {
    window.dispatchEvent(new Event('pagehide'))
  })
  await wait(0)
  expect(puts(calls)).toHaveLength(2)
  const inits = vi.mocked(fetch).mock.calls.filter(([, i]) => i?.method === 'PUT')
  expect(inits[1][1]?.keepalive).toBe(true)
  expect((puts(calls)[1].body as { version: number }).version).toBe(3)
  release()
  await wait(0)
})

function stubWidth() {
  const listeners = new Set<() => void>()
  const state = { wide: true }
  vi.stubGlobal('matchMedia', (q: string) => ({
    get matches() {
      return q === WIDE ? state.wide : false
    },
    media: q,
    addEventListener: (_: string, f: () => void) => listeners.add(f),
    removeEventListener: (_: string, f: () => void) => listeners.delete(f),
  }))
  return (wide: boolean) =>
    act(() => {
      state.wide = wide
      for (const f of listeners) f()
    })
}

test('crossing the breakpoint asks the pages first and keeps the desk while a page holds unsaved work', async () => {
  const resize = stubWidth()
  guards.ask = vi.fn()
  window.history.replaceState(null, '', '/w/1/conversations')
  fakeFetch(desks(two))
  render(<Shell me={me} onLogout={() => undefined} />)
  await screen.findAllByRole('tablist')
  resize(false)
  expect(asked(guards.ask).length).toBeGreaterThan(0)
  expect(screen.getAllByRole('tablist').length).toBe(2)
  expect(pages()).toEqual(['conversations', 'boards'])
  act(() => {
    for (const [go] of asked(guards.ask)) go()
  })
  expect(screen.queryByRole('tablist')).toBeNull()
  expect(pages()).toEqual(['conversations'])
})

test('crossing the breakpoint with nothing unsaved changes at once', async () => {
  const resize = stubWidth()
  window.history.replaceState(null, '', '/w/1/conversations')
  fakeFetch(desks(two))
  render(<Shell me={me} onLogout={() => undefined} />)
  await screen.findAllByRole('tablist')
  resize(false)
  expect(screen.queryByRole('tablist')).toBeNull()
})

test('a switch of workspace while a save is in flight sends the last change once, to the workspace it was made in, and nothing to the new one', async () => {
  stubWidth()
  let release: () => void = () => undefined
  const held = new Promise<void>((resolve) => {
    release = resolve
  })
  let first = true
  window.history.replaceState(null, '', '/w/1/conversations')
  const calls = fakeFetch({
    ...desks(two),
    'PUT /api/workspaces/1/desks/main/layout': async (call: { body: unknown }) => {
      const sent = call.body as { version: number; layout: unknown }
      if (first) {
        first = false
        await held
      }
      return { body: deskOf(sent.layout, sent.version + 1) }
    },
    'GET /api/workspaces/2/desks/main': { body: deskOf({ v: 1, focus: '', root: null }, 1) },
  })
  render(<Shell me={me} onLogout={() => undefined} />)
  await screen.findAllByRole('tablist')
  vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] })
  fireEvent.click(screen.getByRole('tab', { name: 'Files & Docs' }))
  await wait(SAVE_DELAY_MS)
  expect(puts(calls)).toHaveLength(1)
  newTab()
  act(() => navigate('/w/2/home'))
  release()
  await wait(0)
  await wait(SAVE_DELAY_MS * 2)
  expect(puts(calls).map((c) => c.path)).toEqual(Array(2).fill('/api/workspaces/1/desks/main/layout'))
  expect((puts(calls)[1].body as { version: number }).version).toBe(4)
})

function gate() {
  let open: () => void = () => undefined
  const wait = new Promise<void>((resolve) => {
    open = resolve
  })
  return { wait, open }
}

function server(layout: unknown, version = 3) {
  const state = { layout, version, arrives: null as Promise<void> | null, replies: null as Promise<void> | null }
  const put = async (call: { body: unknown }) => {
    const sent = call.body as { version: number; layout: unknown }
    const arrives = state.arrives
    const replies = state.replies
    state.arrives = null
    state.replies = null
    await arrives
    let reply: { status?: number; body: unknown }
    if (sent.version !== state.version) {
      reply = {
        status: 409,
        body: { error: 'changed', code: 'desk_changed', current: deskOf(state.layout, state.version) },
      }
    } else {
      state.layout = sent.layout
      state.version += 1
      reply = { body: deskOf(state.layout, state.version) }
    }
    await replies
    return reply
  }
  return {
    state,
    routes: {
      'GET /api/workspaces/1/desks/main': { body: deskOf(layout, version) },
      'PUT /api/workspaces/1/desks/main/layout': put,
    },
  }
}

const tabsOfFirstPane = (layout: unknown) => (layout as typeof two).root.children[0].tabs.length

test('a change queued behind a held-back conflict is not saved over the winner while the pages are asked', async () => {
  guards.by.conversations = vi.fn()
  const reply = gate()
  const remote = server(two)
  const calls = await mount(two, '/w/1/conversations', remote.routes)
  remote.state.layout = other
  remote.state.version = 7
  remote.state.replies = reply.wait
  const panes = () => Array.from(document.querySelectorAll<HTMLElement>('.desk-pane'))
  vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] })
  fireEvent.pointerDown(within(panes()[1]).getByTestId('page'))
  await wait(SAVE_DELAY_MS)
  expect(puts(calls)).toHaveLength(1)
  fireEvent.pointerDown(within(panes()[0]).getByTestId('page'))
  reply.open()
  await wait(0)
  expect(asked(guards.by.conversations)).toHaveLength(1)
  await wait(SAVE_DELAY_MS * 3)
  expect(puts(calls)).toHaveLength(1)
  expect(remote.state.version).toBe(7)
  expect(remote.state.layout).toEqual(other)
})

test('a keepalive save that reaches the server before the one in flight keeps the newest layout there', async () => {
  const late = gate()
  const remote = server(two)
  const calls = await mount(two, '/w/1/conversations', remote.routes)
  remote.state.arrives = late.wait
  vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] })
  fireEvent.click(screen.getByRole('tab', { name: 'Files & Docs' }))
  await wait(SAVE_DELAY_MS)
  expect(puts(calls)).toHaveLength(1)
  newTab()
  act(() => {
    window.dispatchEvent(new Event('pagehide'))
  })
  await wait(0)
  expect(puts(calls)).toHaveLength(2)
  late.open()
  await wait(0)
  await wait(SAVE_DELAY_MS * 2)
  expect(remote.state.version).toBe(4)
  expect(tabsOfFirstPane(remote.state.layout)).toBe(3)
  expect(screen.getAllByRole('tab')).toHaveLength(4)
})

test('the refusal of an older save is not taken for another writer while the keepalive save that won is still unanswered', async () => {
  const guard = vi.fn((go: () => void) => go())
  guards.ask = guard
  const late = gate()
  const answer = gate()
  const remote = server(two)
  const calls = await mount(two, '/w/1/conversations', remote.routes)
  remote.state.arrives = late.wait
  vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] })
  fireEvent.pointerDown(within(document.querySelector<HTMLElement>('.desk-pane') as HTMLElement).getByTestId('page'))
  fireEvent.click(screen.getByRole('tab', { name: 'Files & Docs' }))
  await wait(SAVE_DELAY_MS)
  expect(puts(calls)).toHaveLength(1)
  remote.state.replies = answer.wait
  newTab()
  act(() => {
    window.dispatchEvent(new Event('pagehide'))
  })
  await wait(0)
  expect(puts(calls)).toHaveLength(2)
  expect(remote.state.version).toBe(4)
  const before = asked(guard).length
  late.open()
  await wait(0)
  await wait(0)
  expect(asked(guard)).toHaveLength(before)
  answer.open()
  await wait(0)
  await wait(SAVE_DELAY_MS * 2)
  expect(asked(guard)).toHaveLength(before)
  expect(tabsOfFirstPane(remote.state.layout)).toBe(3)
  expect(screen.getAllByRole('tab')).toHaveLength(4)
})

async function overtakenSave() {
  const guard = vi.fn((go: () => void) => go())
  guards.ask = guard
  const arrives = gate()
  const olderReply = gate()
  const newerReply = gate()
  const remote = server(two)
  const calls = await mount(two, '/w/1/conversations', remote.routes)
  vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] })
  remote.state.arrives = arrives.wait
  remote.state.replies = olderReply.wait
  fireEvent.pointerDown(within(document.querySelectorAll<HTMLElement>('.desk-pane')[1]).getByTestId('page'))
  await wait(SAVE_DELAY_MS)
  expect(puts(calls)).toHaveLength(1)
  remote.state.replies = newerReply.wait
  newTab()
  act(() => {
    window.dispatchEvent(new Event('pagehide'))
  })
  await wait(0)
  expect(puts(calls).map((c) => (c.body as { version: number }).version)).toEqual([3, 3])
  expect(remote.state.version).toBe(4)
  const open = async (which: 'older' | 'newer') => {
    if (which === 'older') {
      arrives.open()
      olderReply.open()
    } else {
      newerReply.open()
    }
    await wait(0)
    await wait(0)
  }
  return { guard, remote, calls, open }
}

const replyOrders = [
  ['the refusal first', ['older', 'newer']],
  ['the refusal last', ['newer', 'older']],
] as const

test.each(replyOrders)(
  'a save overtaken by this window’s own newer one asks nothing and saves nothing again, %s',
  async (_, order) => {
    const { guard, remote, calls, open } = await overtakenSave()
    const before = asked(guard).length
    for (const which of order) await open(which)
    await wait(SAVE_DELAY_MS * 3)
    expect(asked(guard)).toHaveLength(before)
    expect(puts(calls)).toHaveLength(2)
    expect(remote.state.version).toBe(4)
    expect(screen.getAllByRole('tab')).toHaveLength(4)
  },
)

test.each(replyOrders)('a change made after the newer save is saved once both are answered, %s', async (_, order) => {
  const { guard, remote, calls, open } = await overtakenSave()
  newTab()
  const before = asked(guard).length
  for (const which of order) await open(which)
  await wait(SAVE_DELAY_MS * 3)
  expect(asked(guard)).toHaveLength(before)
  expect(puts(calls).map((c) => (c.body as { version: number }).version)).toEqual([3, 3, 4])
  expect(remote.state.version).toBe(5)
  expect(JSON.stringify(remote.state.layout).split('"path"')).toHaveLength(6)
})

test.each(replyOrders)(
  'another window’s change after the newer save is asked about and not saved over, %s',
  async (_, order) => {
    const { guard, remote, calls, open } = await overtakenSave()
    const before = asked(guard).length
    guard.mockImplementation(() => undefined)
    remote.state.layout = other
    remote.state.version = 5
    for (const which of order) await open(which)
    await wait(SAVE_DELAY_MS * 3)
    expect(asked(guard).length).toBeGreaterThan(before)
    expect(puts(calls)).toHaveLength(2)
    expect(remote.state.layout).toEqual(other)
    guards.ask = null
    act(() => {
      for (const again of guards.refresh) again()
    })
    await wait(0)
    expect(pages()).toEqual(['apps'])
  },
)

test('a refusal by a desk whose version went back is adopted once and the next change is saved on it', async () => {
  const remote = server(two)
  const calls = await mount(two, '/w/1/conversations', remote.routes)
  remote.state.layout = other
  remote.state.version = 1
  vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] })
  fireEvent.click(screen.getByRole('tab', { name: 'Files & Docs' }))
  await wait(SAVE_DELAY_MS)
  await wait(SAVE_DELAY_MS * 3)
  expect(puts(calls)).toHaveLength(1)
  expect(pages()).toEqual(['apps'])
  newTab()
  await wait(SAVE_DELAY_MS)
  expect((puts(calls)[1].body as { version: number }).version).toBe(1)
  expect(remote.state.version).toBe(2)
})

test('a pagehide save does not overwrite a concurrent writer whose version it guessed', async () => {
  const late = gate()
  const remote = server(two)
  const calls = await mount(two, '/w/1/conversations', remote.routes)
  remote.state.arrives = late.wait
  vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] })
  fireEvent.click(screen.getByRole('tab', { name: 'Files & Docs' }))
  await wait(SAVE_DELAY_MS)
  expect(puts(calls)).toHaveLength(1)
  remote.state.layout = other
  remote.state.version = 4
  newTab()
  act(() => {
    window.dispatchEvent(new Event('pagehide'))
  })
  await wait(0)
  expect(puts(calls).map((c) => (c.body as { version: number }).version)).toEqual([3, 3])
  expect(remote.state.version).toBe(4)
  expect(remote.state.layout).toEqual(other)
  late.open()
  await wait(0)
  expect(remote.state.version).toBe(4)
  expect(remote.state.layout).toEqual(other)
})

test('an older save’s reply that arrives after a newer one does not move the version back', async () => {
  const reply = gate()
  const remote = server(two)
  const calls = await mount(two, '/w/1/conversations', remote.routes)
  remote.state.replies = reply.wait
  vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] })
  fireEvent.click(screen.getByRole('tab', { name: 'Files & Docs' }))
  await wait(SAVE_DELAY_MS)
  remote.state.version = 5
  newTab()
  act(() => {
    window.dispatchEvent(new Event('pagehide'))
  })
  await wait(0)
  expect(remote.state.version).toBe(5)
  reply.open()
  await wait(0)
  newTab()
  await wait(SAVE_DELAY_MS)
  expect(puts(calls)).toHaveLength(3)
  expect((puts(calls)[2].body as { version: number }).version).toBe(5)
  expect(remote.state.version).toBe(6)
  expect(tabsOfFirstPane(remote.state.layout)).toBe(4)
})

test('a conflict that arrives after the workspace changed asks nobody in the new one', async () => {
  stubWidth()
  const reply = gate()
  const remote = server(two)
  window.history.replaceState(null, '', '/w/1/conversations')
  fakeFetch({
    ...remote.routes,
    'GET /api/workspaces/2/desks/main': { body: deskOf({ v: 1, focus: '', root: null }, 1) },
  } as Parameters<typeof fakeFetch>[0])
  render(<Shell me={me} onLogout={() => undefined} />)
  await screen.findAllByRole('tablist')
  remote.state.layout = other
  remote.state.version = 7
  remote.state.replies = reply.wait
  guards.by.home = vi.fn()
  vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] })
  fireEvent.click(screen.getByRole('tab', { name: 'Files & Docs' }))
  await wait(SAVE_DELAY_MS)
  act(() => navigate('/w/2/home'))
  await wait(0)
  expect(pages()).toEqual(['home'])
  reply.open()
  await wait(0)
  await wait(SAVE_DELAY_MS * 2)
  expect(asked(guards.by.home)).toHaveLength(0)
  expect(pages()).toEqual(['home'])
})

const traversed = () =>
  new Promise<void>((resolve) => window.addEventListener('popstate', () => setTimeout(resolve, 0), { once: true }))

async function back() {
  await act(async () => {
    const done = traversed()
    window.history.back()
    await done
    await new Promise((resolve) => setTimeout(resolve, 20))
  })
}

test('Back to an address in another pane whose page refuses leaves the address, the focus and the history entry as they were', async () => {
  let agree = true
  guards.by.boards = vi.fn((go: () => void) => agree && go())
  await mount(crossed, '/w/1/conversations')
  act(() => navigate('/w/1/knowledge'))
  act(() => navigate('/w/1/boards'))
  fireEvent.pointerDown(screen.getAllByTestId('page')[0])
  await waitFor(() => expect(window.location.pathname).toBe('/w/1/conversations'))
  const here = window.history.state
  agree = false
  vi.mocked(guards.by.boards).mockClear()
  const replace = vi.spyOn(window.history, 'replaceState')
  await back()
  expect(asked(guards.by.boards)).toHaveLength(1)
  expect(window.location.pathname).toBe('/w/1/conversations')
  expect(window.history.state).toEqual(here)
  expect(replace).not.toHaveBeenCalled()
  expect(pages()).toEqual(['conversations', 'boards'])
  expect(document.querySelector('.desk-pane[data-focused="true"] [data-testid="page"]')?.textContent).toBe(
    'conversations',
  )
  await back()
  expect(asked(guards.by.boards)).toHaveLength(2)
  expect(window.location.pathname).toBe('/w/1/conversations')
})

test('focus that lands in a dialog inside another pane does not move the focus of the desk or its address', async () => {
  guards.dialog = true
  await mount(two, '/w/1/conversations')
  const replace = vi.spyOn(window.history, 'replaceState')
  const keep = screen.getByRole('button', { name: 'Keep editing', hidden: true })
  fireEvent.focusIn(keep)
  fireEvent.pointerDown(keep)
  await act(async () => {})
  expect(document.querySelector('.desk-pane[data-focused="true"] [data-testid="page"]')?.textContent).toBe(
    'conversations',
  )
  expect(window.location.pathname).toBe('/w/1/conversations')
  expect(replace).not.toHaveBeenCalled()
})

async function conflicted() {
  guards.by.conversations = vi.fn()
  const reply = gate()
  const remote = server(two)
  const calls = await mount(two, '/w/1/conversations', remote.routes)
  remote.state.layout = other
  remote.state.version = 7
  remote.state.replies = reply.wait
  vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] })
  fireEvent.pointerDown(within(document.querySelectorAll<HTMLElement>('.desk-pane')[1]).getByTestId('page'))
  await wait(SAVE_DELAY_MS)
  expect(puts(calls)).toHaveLength(1)
  return { reply }
}

test('a conflict that arrives after another session began asks nobody', async () => {
  const { reply } = await conflicted()
  act(() => beginSession(2))
  reply.open()
  await wait(0)
  expect(asked(guards.by.conversations)).toHaveLength(0)
})

test('the server’s layout is not adopted when the session ended while the pages were asked', async () => {
  const { reply } = await conflicted()
  reply.open()
  await wait(0)
  expect(asked(guards.by.conversations)).toHaveLength(1)
  act(() => beginSession(2))
  act(() => asked(guards.by.conversations)[0][0]())
  expect(pages()).toEqual(['conversations', 'boards'])
})

test('a save that fails after another session began says nothing and keeps nothing for it', async () => {
  const reply = gate()
  const calls = await mount(two, '/w/1/conversations', {
    'PUT /api/workspaces/1/desks/main/layout': async () => {
      await reply.wait
      return { status: 500, body: { error: 'down' } }
    },
  })
  render(<Toaster />)
  vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] })
  fireEvent.click(screen.getByRole('tab', { name: 'Files & Docs' }))
  await wait(SAVE_DELAY_MS)
  expect(puts(calls)).toHaveLength(1)
  act(() => beginSession(2))
  reply.open()
  await wait(0)
  expect(screen.queryByText('Your changes could not be saved. Try again.')).toBeNull()
})

const clean = () =>
  act(async () => {
    for (const again of guards.refresh) again()
  })

test('a breakpoint change the pages refused is made once they hold nothing unsaved, without asking again', async () => {
  const resize = stubWidth()
  const refuse = vi.fn()
  guards.ask = refuse
  window.history.replaceState(null, '', '/w/1/conversations')
  fakeFetch(desks(two))
  render(<Shell me={me} onLogout={() => undefined} />)
  await screen.findAllByRole('tablist')
  resize(false)
  const times = asked(refuse).length
  expect(times).toBeGreaterThan(0)
  expect(screen.getAllByRole('tablist')).toHaveLength(2)
  guards.ask = null
  await clean()
  expect(screen.queryByRole('tablist')).toBeNull()
  expect(pages()).toEqual(['conversations'])
  expect(asked(refuse)).toHaveLength(times)
})

test('work waiting for the guards runs once the last one is gone, never before, and not after it was dropped', async () => {
  guards.by.conversations = vi.fn()
  guards.by.boards = vi.fn()
  await mount(two, '/w/1/conversations')
  const waiting = vi.fn()
  const dropped = vi.fn()
  whenNoGuards(waiting)
  whenNoGuards(dropped)()
  guards.by.boards = undefined as never
  await clean()
  expect(waiting).not.toHaveBeenCalled()
  guards.by.conversations = undefined as never
  await clean()
  expect(waiting).toHaveBeenCalledTimes(1)
  expect(dropped).not.toHaveBeenCalled()
  const now = vi.fn()
  whenNoGuards(now)
  expect(now).toHaveBeenCalledTimes(1)
})

test('work waiting for the guards does not run while a page that mounts in the same commit takes a guard of its own', async () => {
  guards.by.conversations = vi.fn((go: () => void) => go())
  guards.by.knowledge = vi.fn()
  await mount(two, '/w/1/conversations')
  const waiting = vi.fn()
  whenNoGuards(waiting)
  fireEvent.click(screen.getByRole('tab', { name: 'Files & Docs' }))
  await clean()
  expect(pages()).toEqual(['knowledge', 'boards'])
  expect(waiting).not.toHaveBeenCalled()
  guards.by.knowledge = undefined as never
  await clean()
  expect(waiting).toHaveBeenCalledTimes(1)
})

test('a conflict the pages refused adopts the server’s layout once they hold nothing unsaved, without asking again', async () => {
  guards.by.conversations = vi.fn()
  const panes = () => Array.from(document.querySelectorAll<HTMLElement>('.desk-pane'))
  const refuse = guards.by.conversations
  const calls = await mount(two, '/w/1/conversations', {
    'PUT /api/workspaces/1/desks/main/layout': (call: { body: unknown }) =>
      (call.body as { version: number }).version === 3
        ? { status: 409, body: { error: 'changed', code: 'desk_changed', current: deskOf(other, 7) } }
        : { body: deskOf(other, 8) },
  })
  vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] })
  fireEvent.pointerDown(within(panes()[1]).getByTestId('page'))
  await wait(SAVE_DELAY_MS)
  expect(asked(refuse)).toHaveLength(1)
  expect(pages()).toEqual(['conversations', 'boards'])
  guards.by.conversations = undefined as never
  await clean()
  expect(pages()).toEqual(['apps'])
  expect(asked(refuse)).toHaveLength(1)
  newTab()
  await wait(SAVE_DELAY_MS)
  expect((puts(calls)[1].body as { version: number }).version).toBe(7)
})

function dragging() {
  Object.assign(HTMLElement.prototype, { setPointerCapture: vi.fn(), releasePointerCapture: vi.fn() })
  vi.spyOn(HTMLElement.prototype, 'getBoundingClientRect').mockReturnValue({
    width: 1000,
    height: 1000,
    left: 0,
    top: 0,
    right: 1000,
    bottom: 1000,
    x: 0,
    y: 0,
  } as DOMRect)
  return (type: 'pointerdown' | 'pointermove' | 'pointerup', x: number) => {
    const event = new MouseEvent(type, { bubbles: true, cancelable: true, clientX: x, button: 0 })
    Object.defineProperty(event, 'pointerId', { value: 1 })
    fireEvent(screen.getByRole('separator'), event)
  }
}

const shown = () => Number(screen.getByRole('separator').getAttribute('aria-valuenow'))

const rival = {
  v: 1,
  focus: 'gx',
  root: {
    split: 'row',
    sizes: [0.3, 0.7],
    children: [
      { group: 'gx', active: 'tx', tabs: [{ id: 'tx', path: '/w/1/apps' }] },
      { group: 'gy', active: 'ty', tabs: [{ id: 'ty', path: '/w/1/boards' }] },
    ],
  },
}

const resized = { ...two, root: { ...two.root, sizes: [0.3, 0.7] } }

async function settle() {
  for (let i = 0; i < 10; i++) {
    await act(async () => {
      await new Promise((resolve) => setImmediate(resolve))
    })
  }
}

async function dragThenConflict(winner: unknown) {
  const remote = server(two)
  const calls = await mount(two, '/w/1/conversations', remote.routes)
  const pointer = dragging()
  remote.state.layout = winner
  remote.state.version = 7
  vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] })
  pointer('pointerdown', 500)
  pointer('pointermove', 550)
  await wait(SAVE_DELAY_MS)
  await settle()
  expect(shown()).toBe(30)
  expect(puts(calls)).toHaveLength(1)
  pointer('pointermove', 600)
  await wait(SAVE_DELAY_MS * 3)
  return { calls, remote }
}

test('a drag in progress when another browser’s different pair is adopted changes and saves nothing', async () => {
  const { calls, remote } = await dragThenConflict(rival)
  expect(shown()).toBe(30)
  expect(puts(calls)).toHaveLength(1)
  expect(remote.state.layout).toEqual(rival)
})

test('a keyboard resize that meets a conflict keeps focus on the same divider', async () => {
  await mount(two, '/w/1/conversations', {
    'PUT /api/workspaces/1/desks/main/layout': () => ({
      status: 409,
      body: { error: 'changed', code: 'desk_changed', current: deskOf(resized, 7) },
    }),
  })
  vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] })
  const bar = screen.getByRole('separator')
  bar.focus()
  fireEvent.keyDown(bar, { key: 'ArrowRight' })
  await wait(SAVE_DELAY_MS)
  await settle()
  expect(document.activeElement).toBe(screen.getByRole('separator'))
  expect(shown()).toBe(30)
})

test('a drag in progress when another browser’s layout of the same panes is adopted changes and saves nothing', async () => {
  const { calls, remote } = await dragThenConflict(resized)
  expect(shown()).toBe(30)
  expect(puts(calls)).toHaveLength(1)
  expect(remote.state.layout).toEqual(resized)
})

test('a bar that now stands between other panes is a new bar, and the drag that began on the old one does not move it', async () => {
  const three = {
    v: 1,
    focus: 'ga',
    root: {
      split: 'row',
      sizes: [0.25, 0.25, 0.5],
      children: [
        { group: 'ga', active: 'ta', tabs: [{ id: 'ta', path: '/w/1/conversations' }] },
        { group: 'gb', active: 'tb', tabs: [{ id: 'tb', path: '/w/1/knowledge' }] },
        { group: 'gc', active: 'tc', tabs: [{ id: 'tc', path: '/w/1/boards' }] },
      ],
    },
  }
  await mount(three, '/w/1/conversations')
  dragging()
  const bars = () => screen.getAllByRole('separator')
  const at = (n: number, type: 'pointerdown' | 'pointermove', x: number) => {
    const event = new MouseEvent(type, { bubbles: true, cancelable: true, clientX: x, button: 0 })
    Object.defineProperty(event, 'pointerId', { value: 1 })
    fireEvent(bars()[n], event)
  }
  vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] })
  at(0, 'pointerdown', 500)
  at(0, 'pointermove', 550)
  fireEvent.click(screen.getByRole('button', { name: 'Close Conversations' }))
  expect(bars()).toHaveLength(1)
  const before = bars()[0].getAttribute('aria-valuenow')
  at(0, 'pointermove', 650)
  expect(bars()[0].getAttribute('aria-valuenow')).toBe(before)
})

test('closing other panes asks only the pages that would close and keeps all tabs of the chosen pane', async () => {
  const keep = vi.fn()
  const close = vi.fn()
  guards.by = { conversations: keep, boards: close }
  await mount(two, '/w/1/conversations')
  fireEvent.click(screen.getAllByRole('button', { name: 'Pane actions and tabs' })[0])
  fireEvent.click(screen.getByRole('menuitem', { name: 'Close other panes' }))
  expect(keep).not.toHaveBeenCalled()
  expect(close).toHaveBeenCalledTimes(1)
  expect(pages()).toEqual(['conversations', 'boards'])
  act(() => close.mock.calls[0][0]())
  expect(pages()).toEqual(['conversations'])
  expect(screen.getAllByRole('tab')).toHaveLength(2)
})
