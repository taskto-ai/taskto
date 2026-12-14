// @vitest-environment jsdom

import { act, cleanup, fireEvent, render, screen } from '@testing-library/react'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'
import type { Me } from '../api'
import { navigate, usePath, usePlaceSide } from '../router'
import { beginSession } from '../session'
import { DeskInSidebar as Desk } from '../test/deskSlot'
import { type Call, fakeFetch } from '../test/fakes'
import { resetToasts } from '../ui/Toast'
import { SAVE_DELAY_MS } from './useDesk'

vi.mock('../shell/SectionPage', () => ({
  Loading: () => null,
  SectionPage: ({ route }: { route: { section: string } }) => {
    const { side, setSide } = usePlaceSide()
    return (
      <div data-testid="page">
        <span>{`${route.section}:${side ? `${side.collapsed}/${side.width}` : 'none'}`}</span>
        <button type="button" onClick={() => setSide({ collapsed: true, width: 410 })}>
          {`fold ${route.section}`}
        </button>
      </div>
    )
  },
}))

const me: Me = {
  user: { id: 1, email: 'owner@example.com', name: 'Owner' },
  workspaces: [{ id: 1, name: 'Home', role: 'admin' }],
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
      { group: 'ga', active: 'ta', tabs: [{ id: 'ta', path: '/w/1/conversations' }] },
      { group: 'gb', active: 'tc', tabs: [{ id: 'tc', path: '/w/1/conversations/3' }] },
    ],
  },
}

const deskOf = (layout: unknown, version = 3) => ({
  id: 9,
  name: '',
  layout,
  version,
  updated_at: '2026-01-01T00:00:00Z',
})

function Harness() {
  return <Desk me={me} workspace={me.workspaces[0]} path={usePath()} failed={null} />
}

const puts = (calls: Call[]) => calls.filter((c) => c.method === 'PUT')

beforeEach(() => {
  beginSession(1)
  localStorage.clear()
  resetToasts()
})
afterEach(() => {
  cleanup()
  vi.useRealTimers()
  vi.unstubAllGlobals()
})

test('a page asks its tab for its side list and the desk saves it with that tab alone, and it survives a navigation', async () => {
  window.history.replaceState(null, '', '/w/1/conversations')
  const calls = fakeFetch({
    'GET /api/workspaces/1/desks/main': { body: deskOf(two) },
    'PUT /api/workspaces/1/desks/main/layout': (call: { body: unknown }) => {
      const sent = call.body as { version: number; layout: unknown }
      return { body: deskOf(sent.layout, sent.version + 1) }
    },
  } as Parameters<typeof fakeFetch>[0])
  render(<Harness />)
  await screen.findAllByTestId('page')
  await act(async () => {})
  vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] })
  fireEvent.click(screen.getAllByRole('button', { name: 'fold conversations' })[0])
  expect(screen.getAllByTestId('page').map((p) => p.firstChild?.textContent)).toEqual([
    'conversations:true/410',
    'conversations:none',
  ])
  await act(async () => {
    vi.advanceTimersByTime(SAVE_DELAY_MS)
  })
  await act(async () => {})
  const sent = puts(calls)
  expect(sent).toHaveLength(1)
  const tabs = (sent[0].body as { layout: { root: { children: { tabs: unknown[] }[] } } }).layout.root.children.map(
    (g) => g.tabs,
  )
  expect(tabs[0]).toEqual([{ id: 'ta', path: '/w/1/conversations', side: { collapsed: true, width: 410 } }])
  expect(tabs[1]).toEqual([{ id: 'tc', path: '/w/1/conversations/3' }])
  act(() => navigate('/w/1/conversations/8'))
  await act(async () => {})
  expect(screen.getAllByTestId('page')[0].firstChild?.textContent).toBe('conversations:true/410')
})
