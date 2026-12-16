// @vitest-environment jsdom

import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'
import type { Me } from '../api'
import { type BeforeLeave, Link, setFocusedPlace, usePath } from '../router'
import { beginSession } from '../session'
import { DeskInSidebar as Desk } from '../test/deskSlot'
import { fakeFetch } from '../test/fakes'
import { resetToasts } from '../ui/Toast'
import { OpenBesideButton } from './OpenBesideButton'

const guards = vi.hoisted(() => ({ by: {} as Record<string, BeforeLeave> }))

vi.mock('../shell/SectionPage', async () => {
  const { useBeforeLeave: guard } = await import('../router')
  const { Message: Chat } = await import('../conversations/Message')
  const { OpenBesideButton: Button } = await import('./OpenBesideButton')
  return {
    Loading: () => null,
    SectionPage: ({ route }: { route: { section: string; item?: string } }) => {
      guard(guards.by[route.section] ?? null)
      return (
        <div data-testid="page" data-page={`${route.section}${route.item ? `:${route.item}` : ''}`}>
          {route.section === 'conversations' && (
            <Chat
              message={{
                key: 'm',
                role: 'assistant',
                text: [
                  '[the doc](/w/1/knowledge/3:a.md)',
                  '[the apps page](/w/1/apps)',
                  '[other workspace](/w/2/knowledge/3:a.md)',
                  '[outside](https://evil.example/w/1/knowledge/3:a.md)',
                  '[protocol relative](//evil.example/w/1/knowledge/3:a.md)',
                  '[not a page](/w/1/nowhere/1)',
                ].join('\n\n'),
                tools: [{ id: 't', key: 't', name: 'save_app', app: { space: 4, app: 5 } }],
              }}
              workspace={1}
              apps={new Set()}
              changes={[
                { kind: 'doc', space: 3, path: 'plan.md', change: 'edited' },
                { kind: 'doc', space: 3, path: 'removed.md', change: 'deleted' },
              ]}
              files={{
                changes: [{ space: 3, path: 'draft.md', outcome: 'saved' }],
                skipped: [],
                leftOut: [],
                unavailable: [],
                more: 0,
              }}
            />
          )}
          {route.section === 'boards' && <Button />}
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

const group = (g: string, active: string, ...tabs: [string, string][]) => ({
  group: g,
  active,
  tabs: tabs.map(([id, path]) => ({ id, path })),
})
const chatOnly = {
  v: 1,
  focus: 'ga',
  root: group('ga', 'ta', ['ta', '/w/1/conversations']),
}
const chatAndBoards = {
  v: 1,
  focus: 'ga',
  root: {
    split: 'row',
    sizes: [0.5, 0.5],
    children: [
      group('ga', 'ta', ['ta', '/w/1/conversations']),
      group('gb', 'tc', ['tc', '/w/1/boards'], ['td', '/w/1/apps']),
    ],
  },
}

const deskOf = (layout: unknown) => ({ id: 9, name: '', layout, version: 3, updated_at: '2026-01-01T00:00:00Z' })

function Harness({ narrow = false }: { narrow?: boolean }) {
  const path = usePath()
  return (
    <>
      <nav aria-label="sidebar">
        <Link href="/w/1/settings">Settings</Link>
      </nav>
      <Desk me={me} workspace={me.workspaces[0]} path={path} failed={null} narrow={narrow} />
    </>
  )
}

const shown = () => screen.getAllByTestId('page').map((p) => p.dataset.page)
const tabs = () => screen.getAllByRole('tab').length
const asked = (fn: unknown) => (fn as { mock: { calls: [() => void][] } }).mock.calls

async function mount(layout: unknown, at: string, narrow = false) {
  window.history.replaceState(null, '', at)
  fakeFetch({
    'GET /api/workspaces/1/desks/main': { body: deskOf(layout) },
    'PUT /api/workspaces/1/desks/main/layout': (call: { body: unknown }) => ({
      body: deskOf((call.body as { layout: unknown }).layout),
    }),
  })
  render(<Harness narrow={narrow} />)
  await waitFor(() => expect(screen.getAllByTestId('page').length).toBeGreaterThan(0))
  await act(async () => {})
}

beforeEach(() => {
  guards.by = {}
  beginSession(1)
  localStorage.clear()
  resetToasts()
})
afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
  vi.restoreAllMocks()
  setFocusedPlace(null)
})

test('Shift+click on a sidebar link opens the page in a new pane, and that pane takes the focus and the address', async () => {
  await mount(chatOnly, '/w/1/conversations')
  const click = fireEvent.click(within(screen.getByRole('navigation')).getByText('Settings'), { shiftKey: true })
  expect(click).toBe(false)
  await waitFor(() => expect(shown()).toEqual(['conversations', 'settings']))
  await waitFor(() => expect(window.location.pathname).toBe('/w/1/settings'))
  expect(screen.getAllByRole('region')[1].getAttribute('data-focused')).toBe('true')
})

test('a link in a pane opens beside, and the pane that held it keeps the focus and the address', async () => {
  await mount(chatAndBoards, '/w/1/conversations')
  fireEvent.click(screen.getByRole('link', { name: 'the doc' }))
  await waitFor(() => expect(shown()).toEqual(['conversations', 'knowledge:3:a.md']))
  expect(tabs()).toBe(4)
  const [first, second] = screen.getAllByRole('region')
  expect(first.getAttribute('data-focused')).toBe('true')
  expect(window.location.pathname).toBe('/w/1/conversations')
  expect(within(first).getAllByRole('tab')).toHaveLength(1)
  expect(within(second).getAllByRole('tab')).toHaveLength(3)
})

test('a link that is already a tab of another pane activates it and adds no tab', async () => {
  await mount(chatAndBoards, '/w/1/conversations')
  fireEvent.click(screen.getByRole('link', { name: 'the apps page' }))
  await waitFor(() => expect(shown()).toEqual(['conversations', 'apps']))
  expect(tabs()).toBe(3)
  expect(screen.getAllByRole('region')[0].getAttribute('data-focused')).toBe('true')
})

test('only a path of this workspace on this origin is a link in the chat', async () => {
  await mount(chatOnly, '/w/1/conversations')
  expect(screen.getByRole('link', { name: 'the doc' })).toBeTruthy()
  expect(screen.queryByRole('link', { name: 'other workspace' })).toBeNull()
  expect(screen.queryByRole('link', { name: 'not a page' })).toBeNull()
  const outside = screen.getByRole('link', { name: 'outside' })
  expect(outside.getAttribute('target')).toBe('_blank')
  expect(screen.getByRole('link', { name: 'protocol relative' }).getAttribute('target')).toBe('_blank')
  expect(shown()).toEqual(['conversations'])
})

test('the chat’s open-app link opens the app beside by a plain click, and the chat stays', async () => {
  await mount(chatOnly, '/w/1/conversations')
  fireEvent.click(screen.getByRole('link', { name: 'Open the app' }))
  await waitFor(() => expect(shown()).toHaveLength(2))
  expect(window.location.pathname).toBe('/w/1/conversations')
  expect(shown()[0]).toBe('conversations')
})

test('opening beside asks the guard of the page it replaces and does nothing until it agrees', async () => {
  guards.by.boards = vi.fn()
  await mount(chatAndBoards, '/w/1/conversations')
  fireEvent.click(screen.getByRole('link', { name: 'the doc' }))
  await act(async () => {})
  expect(asked(guards.by.boards)).toHaveLength(1)
  expect(shown()).toEqual(['conversations', 'boards'])
  expect(tabs()).toBe(3)
  act(() => asked(guards.by.boards)[0][0]())
  await waitFor(() => expect(shown()).toEqual(['conversations', 'knowledge:3:a.md']))
  expect(tabs()).toBe(4)
})

test('opening beside never asks the page that stays', async () => {
  guards.by.conversations = vi.fn()
  await mount(chatAndBoards, '/w/1/conversations')
  fireEvent.click(screen.getByRole('link', { name: 'the doc' }))
  await act(async () => {})
  expect(asked(guards.by.conversations)).toHaveLength(0)
})

test('opening beside a last pane asks every page, since a split remounts them', async () => {
  guards.by.conversations = vi.fn()
  await mount(chatOnly, '/w/1/conversations')
  fireEvent.click(screen.getByRole('link', { name: 'the doc' }))
  await act(async () => {})
  expect(asked(guards.by.conversations)).toHaveLength(1)
  expect(shown()).toEqual(['conversations'])
})

test('on a narrow screen Shift+click is left to the browser and links navigate in place', async () => {
  await mount(chatOnly, '/w/1/conversations', true)
  const click = fireEvent.click(within(screen.getByRole('navigation')).getByText('Settings'), { shiftKey: true })
  expect(click).toBe(true)
  expect(shown()).toEqual(['conversations'])
  expect(screen.queryByRole('button', { name: 'Open beside' })).toBeNull()
  fireEvent.click(screen.getByRole('link', { name: 'the doc' }))
  await waitFor(() => expect(shown()).toEqual(['knowledge:3:a.md']))
})

test('Ctrl, Cmd and Alt with Shift stay with the browser', async () => {
  await mount(chatOnly, '/w/1/conversations')
  for (const mod of [{ ctrlKey: true }, { metaKey: true }, { altKey: true }]) {
    const click = fireEvent.click(within(screen.getByRole('navigation')).getByText('Settings'), {
      shiftKey: true,
      ...mod,
    })
    expect(click).toBe(true)
  }
  expect(shown()).toEqual(['conversations'])
})

test('the actions on a change and a saved file open the target beside the conversation', async () => {
  await mount(chatOnly, '/w/1/conversations')
  expect(screen.queryByRole('button', { name: 'Open removed.md beside' })).toBeNull()
  fireEvent.click(screen.getByRole('button', { name: 'Open plan.md beside' }))
  await waitFor(() => expect(shown()).toEqual(['conversations', 'knowledge:3:plan.md']))
  fireEvent.click(screen.getByText('1 change saved to your files'))
  fireEvent.click(screen.getByRole('button', { name: 'Open draft.md beside' }))
  await waitFor(() => expect(shown()).toEqual(['conversations', 'knowledge:3:draft.md']))
  expect(window.location.pathname).toBe('/w/1/conversations')
})

test('the Open beside button opens its own page in the next pane', async () => {
  await mount(chatAndBoards, '/w/1/boards')
  fireEvent.click(screen.getByRole('button', { name: 'Open beside' }))
  await waitFor(() => expect(tabs()).toBe(4))
  expect(window.location.pathname).toBe('/w/1/boards')
})

test('closing the desk takes the opener away, so a Shift+click is the browser’s again', async () => {
  await mount(chatOnly, '/w/1/conversations')
  cleanup()
  render(<Link href="/w/1/settings">Alone</Link>)
  expect(fireEvent.click(screen.getByText('Alone'), { shiftKey: true })).toBe(true)
})

test('the Open beside button is not drawn outside a desk', async () => {
  window.history.replaceState(null, '', '/w/1/home')
  render(<OpenBesideButton />)
  expect(screen.queryByRole('button')).toBeNull()
})
