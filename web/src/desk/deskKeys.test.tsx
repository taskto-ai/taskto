// @vitest-environment jsdom

import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'
import type { Me } from '../api'
import { type BeforeLeave, setFocusedPlace, usePath } from '../router'
import { beginSession } from '../session'
import { type Call, fakeFetch } from '../test/fakes'
import { resetToasts } from '../ui/Toast'
import { Desk } from './Desk'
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
  is_operator: false,
}

const tabs = (...paths: [string, string][]) => paths.map(([id, path]) => ({ id, path: `/w/1/${path}` }))

const two = {
  v: 1,
  focus: 'ga',
  root: {
    split: 'row',
    sizes: [0.5, 0.5],
    children: [
      { group: 'ga', active: 'ta', tabs: tabs(['ta', 'conversations'], ['tb', 'knowledge'], ['te', 'apps']) },
      { group: 'gb', active: 'tc', tabs: tabs(['tc', 'boards']) },
    ],
  },
}

const nested = {
  v: 1,
  focus: 'ga',
  root: {
    split: 'row',
    sizes: [0.4, 0.6],
    children: [
      { group: 'ga', active: 'ta', tabs: tabs(['ta', 'conversations']) },
      {
        split: 'column',
        sizes: [0.5, 0.5],
        children: [
          { group: 'gb', active: 'tc', tabs: tabs(['tc', 'boards']) },
          { group: 'gc', active: 'td', tabs: tabs(['td', 'settings']) },
        ],
      },
    ],
  },
}

const lone = { v: 1, focus: 'gz', root: { group: 'gz', active: 'tz', tabs: tabs(['tz', 'apps']) } }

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

async function mount(layout: unknown, at: string): Promise<Call[]> {
  window.history.replaceState(null, '', at)
  const calls = fakeFetch({
    'GET /api/workspaces/1/desks/main': { body: deskOf(layout) },
    'PUT /api/workspaces/1/desks/main/layout': (call: { body: unknown }) => {
      const sent = call.body as { version: number; layout: unknown }
      return { body: deskOf(sent.layout, sent.version + 1) }
    },
  } as Parameters<typeof fakeFetch>[0])
  render(<Harness />)
  await screen.findAllByRole('tab')
  await waitFor(() => expect(calls.some((c) => c.method === 'GET')).toBe(true))
  await act(async () => {})
  return calls
}

const pages = () => screen.getAllByTestId('page').map((p) => p.textContent)
const strip = (i = 0) => screen.getAllByRole('tablist')[i]
const tabsOf = (i = 0) => within(strip(i)).getAllByRole('tab')
const tabNamed = (name: string) => screen.getByRole('tab', { name })
const press = (el: HTMLElement, key: string) => fireEvent.keyDown(el, { key })

beforeEach(() => {
  guards.ask = null
  beginSession(1)
  localStorage.clear()
  resetToasts()
})
afterEach(() => {
  cleanup()
  document.body.style.direction = ''
  vi.useRealTimers()
  vi.restoreAllMocks()
  setFocusedPlace(null)
})

test('a pane’s tab list has one tab stop, the shown tab, and the same after another tab is shown', async () => {
  await mount(two, '/w/1/conversations')
  expect(tabsOf(0).map((t) => t.tabIndex)).toEqual([0, -1, -1])
  expect(tabsOf(1).map((t) => t.tabIndex)).toEqual([0])
  fireEvent.click(tabNamed('Knowledge base'))
  expect(tabsOf(0).map((t) => t.tabIndex)).toEqual([-1, 0, -1])
  const closes = within(strip(0)).getAllByRole('button', { name: /^Close/ })
  expect(closes.map((b) => b.tabIndex)).toEqual([-1, 0, -1])
})

test('the arrows move along the tabs, wrap, and show the tab they land on; Home and End go to the first and last', async () => {
  await mount(two, '/w/1/conversations')
  const [first, second, third] = tabsOf(0)
  first.focus()
  press(first, 'ArrowRight')
  expect(document.activeElement).toBe(second)
  expect(second.getAttribute('aria-selected')).toBe('true')
  expect(pages()).toEqual(['knowledge', 'boards'])
  press(second, 'End')
  expect(document.activeElement).toBe(third)
  expect(pages()).toEqual(['apps', 'boards'])
  press(third, 'ArrowRight')
  expect(document.activeElement).toBe(first)
  press(first, 'ArrowLeft')
  expect(document.activeElement).toBe(third)
  press(third, 'Home')
  expect(document.activeElement).toBe(first)
  expect(pages()).toEqual(['conversations', 'boards'])
})

test('in right-to-left the arrows go the other way', async () => {
  document.body.style.direction = 'rtl'
  await mount(two, '/w/1/conversations')
  const [first, second, third] = tabsOf(0)
  first.focus()
  press(first, 'ArrowLeft')
  expect(document.activeElement).toBe(second)
  press(second, 'ArrowRight')
  expect(document.activeElement).toBe(first)
  press(first, 'ArrowRight')
  expect(document.activeElement).toBe(third)
})

test('keys on a close button or a tab’s neighbours do not move the tabs, and other keys are left alone', async () => {
  await mount(two, '/w/1/conversations')
  const close = within(strip(0)).getAllByRole('button', { name: /^Close/ })[0]
  close.focus()
  expect(fireEvent.keyDown(close, { key: 'ArrowRight' })).toBe(true)
  expect(document.activeElement).toBe(close)
  expect(pages()).toEqual(['conversations', 'boards'])
  const [first] = tabsOf(0)
  first.focus()
  expect(fireEvent.keyDown(first, { key: 'a' })).toBe(true)
  expect(fireEvent.keyDown(first, { key: 'ArrowRight' })).toBe(false)
})

test('an arrow in one pane’s tabs never shows a tab in the other pane', async () => {
  await mount(two, '/w/1/conversations')
  const only = tabsOf(1)[0]
  only.focus()
  press(only, 'ArrowRight')
  press(only, 'End')
  expect(document.activeElement).toBe(only)
  expect(pages()).toEqual(['conversations', 'boards'])
})

test('with several panes the focused one is marked, the mark follows the focus, and no other pane carries it', async () => {
  await mount(two, '/w/1/conversations')
  const panes = () => screen.getAllByRole('region')
  expect(panes().map((p) => p.getAttribute('aria-current'))).toEqual(['true', null])
  expect(panes().map((p) => p.hasAttribute('data-multi'))).toEqual([true, true])
  fireEvent.pointerDown(within(panes()[1]).getByTestId('page'))
  await waitFor(() => expect(panes().map((p) => p.getAttribute('aria-current'))).toEqual([null, 'true']))
  expect(panes().map((p) => p.getAttribute('data-focused'))).toEqual(['false', 'true'])
})

test('a lone pane has no mark', async () => {
  await mount(lone, '/w/1/apps')
  const pane = screen.getByRole('region')
  expect(pane.getAttribute('aria-current')).toBeNull()
  expect(pane.hasAttribute('data-multi')).toBe(false)
})

test('a split has a bar between its panes, none for a lone pane, and a nested split has its own', async () => {
  await mount(lone, '/w/1/apps')
  expect(screen.queryAllByRole('separator')).toHaveLength(0)
  cleanup()
  await mount(two, '/w/1/conversations')
  expect(screen.getAllByRole('separator').map((s) => s.getAttribute('aria-orientation'))).toEqual(['vertical'])
  cleanup()
  await mount(nested, '/w/1/conversations')
  expect(screen.getAllByRole('separator').map((s) => s.getAttribute('aria-orientation'))).toEqual([
    'vertical',
    'horizontal',
  ])
})

const tracksOf = (template: string | undefined) => [...(template ?? '').matchAll(/(\d+)fr/g)].map((m) => Number(m[1]))
const grid = () => document.querySelector<HTMLElement>('.desk-grid') as HTMLElement
const columns = () => tracksOf(grid().style.gridTemplateColumns)
const rows = () => tracksOf(grid().style.gridTemplateRows)

test('a bar changes the sizes of its own split only, draws them at once and saves them once', async () => {
  const calls = await mount(nested, '/w/1/conversations')
  vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] })
  const [outer, inner] = screen.getAllByRole('separator')
  fireEvent.keyDown(inner, { key: 'ArrowDown' })
  fireEvent.keyDown(inner, { key: 'ArrowDown' })
  expect(inner.getAttribute('aria-valuenow')).toBe('60')
  expect(outer.getAttribute('aria-valuenow')).toBe('40')
  expect(columns()).toEqual([4000, 6000])
  expect(rows()).toEqual([6000, 4000])
  await act(async () => {
    vi.advanceTimersByTime(SAVE_DELAY_MS)
  })
  await act(async () => {})
  const sent = calls.filter((c) => c.method === 'PUT')
  expect(sent).toHaveLength(1)
  const root = (sent[0].body as { layout: typeof nested }).layout.root
  expect(root.sizes).toEqual([0.4, 0.6])
  expect((root.children[1] as { sizes: number[] }).sizes).toEqual([0.6, 0.4])
})

test('a bar at its limit saves nothing', async () => {
  const calls = await mount({ ...two, root: { ...two.root, sizes: [0.9, 0.1] } }, '/w/1/conversations')
  vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] })
  fireEvent.keyDown(screen.getByRole('separator'), { key: 'ArrowRight' })
  fireEvent.keyDown(screen.getByRole('separator'), { key: 'End' })
  await act(async () => {
    vi.advanceTimersByTime(SAVE_DELAY_MS * 2)
  })
  expect(calls.filter((c) => c.method === 'PUT')).toHaveLength(0)
})

const three = {
  v: 1,
  focus: 'ga',
  root: {
    split: 'row',
    sizes: [0.2, 0.3, 0.5],
    children: [
      { group: 'ga', active: 'ta', tabs: tabs(['ta', 'conversations']) },
      { group: 'gb', active: 'tb', tabs: tabs(['tb', 'boards']) },
      { group: 'gc', active: 'tc', tabs: tabs(['tc', 'apps']) },
    ],
  },
}

test('each bar of a split of three moves the border between its own two panes and no other', async () => {
  await mount(three, '/w/1/conversations')
  const [first, second] = screen.getAllByRole('separator')
  expect([first, second].map((s) => s.getAttribute('aria-valuenow'))).toEqual(['20', '30'])
  fireEvent.keyDown(second, { key: 'ArrowRight' })
  expect(columns()).toEqual([2000, 3500, 4500])
  fireEvent.keyDown(first, { key: 'ArrowRight' })
  expect(columns()).toEqual([2500, 3000, 4500])
})

test('a bar measures the grid its split spans: in right-to-left its arrows and its drag go the other way', async () => {
  document.body.style.direction = 'rtl'
  await mount(two, '/w/1/conversations')
  grid().getBoundingClientRect = () => ({ width: 1000, height: 500 }) as DOMRect
  const bar = screen.getByRole('separator')
  fireEvent.keyDown(bar, { key: 'ArrowLeft' })
  expect(columns()).toEqual([5500, 4500])
  Object.assign(HTMLElement.prototype, { setPointerCapture: () => undefined, releasePointerCapture: () => undefined })
  const at = (type: string, x: number) => {
    const event = new MouseEvent(type, { bubbles: true, cancelable: true, clientX: x, button: 0 })
    Object.defineProperty(event, 'pointerId', { value: 1 })
    fireEvent(bar, event)
  }
  at('pointerdown', 500)
  at('pointermove', 600)
  expect(columns()).toEqual([4500, 5500])
  at('pointerup', 600)
})

test('an arrow whose page refuses to leave keeps the focus on the shown tab, and takes it to the other tab once told to go', async () => {
  guards.ask = vi.fn()
  await mount(two, '/w/1/conversations')
  const [first, second] = tabsOf(0)
  first.focus()
  press(first, 'ArrowRight')
  expect(guards.ask).toHaveBeenCalledTimes(1)
  expect(document.activeElement).toBe(first)
  expect(pages()).toEqual(['conversations', 'boards'])
  press(first, 'ArrowRight')
  expect(document.activeElement).toBe(first)
  const asked = (guards.ask as unknown as { mock: { calls: [() => void][] } }).mock.calls
  act(() => asked[asked.length - 1][0]())
  expect(pages()).toEqual(['knowledge', 'boards'])
  expect(document.activeElement).toBe(second)
})

test('an unrelated key pressed while an arrow waits for its guard does not drop the focus request', async () => {
  guards.ask = vi.fn()
  await mount(two, '/w/1/conversations')
  const [first, second] = tabsOf(0)
  first.focus()
  press(first, 'ArrowRight')
  press(first, 'Escape')
  const asked = (guards.ask as unknown as { mock: { calls: [() => void][] } }).mock.calls
  act(() => asked[0][0]())
  expect(second.getAttribute('aria-selected')).toBe('true')
  await waitFor(() => expect(document.activeElement).toBe(second))
})

test('an arrow whose guard never agrees leaves the focus on the shown tab', async () => {
  guards.ask = vi.fn()
  await mount(two, '/w/1/conversations')
  const [first, second] = tabsOf(0)
  first.focus()
  press(first, 'ArrowRight')
  expect(second.getAttribute('aria-selected')).toBe('false')
  expect(document.activeElement).toBe(first)
})
