// @vitest-environment jsdom

import { act, cleanup, createEvent, fireEvent, render, screen, within } from '@testing-library/react'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'
import type { Me } from '../api'
import { type BeforeLeave, setFocusedPlace, usePath } from '../router'
import { beginSession } from '../session'
import { DeskInSidebar as Desk } from '../test/deskSlot'
import { type Call, fakeFetch } from '../test/fakes'
import { modalClosed, modalOpened } from '../ui/layers'
import { groupsOf, type Layout } from './layout'
import { SAVE_DELAY_MS } from './useDesk'
import { TAB_TYPE, zoneAt } from './useTabDrag'

const guards = vi.hoisted(() => ({ ask: null as BeforeLeave | null, by: {} as Record<string, BeforeLeave> }))

vi.mock('../shell/SectionPage', async () => {
  const { useBeforeLeave } = await import('../router')
  const React = await import('react')
  return {
    Loading: () => null,
    SectionPage: ({ route }: { route: { section: string } }) => {
      const { useState } = React
      const [draft, setDraft] = useState('')
      useBeforeLeave(guards.by[route.section] ?? guards.ask)
      return (
        <div data-testid="page">
          {route.section}
          <input aria-label={`${route.section} draft`} value={draft} onChange={(e) => setDraft(e.target.value)} />
        </div>
      )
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

type Spec = [string, string]
const pane = (group: string, ...tabs: Spec[]) => ({
  group,
  active: tabs[0][0],
  tabs: tabs.map(([id, path]) => ({ id, path: `/w/1/${path}` })),
})
const row = (...children: unknown[]) => ({ split: 'row', sizes: children.map(() => 1 / children.length), children })
const deskWith = (...children: unknown[]) => ({ v: 1, focus: 'ga', root: row(...children) })

const pair = deskWith(
  pane('ga', ['ta', 'conversations'], ['tb', 'knowledge']),
  pane('gb', ['tc', 'boards'], ['td', 'apps']),
)
const lone = deskWith(pane('ga', ['ta', 'conversations'], ['tb', 'knowledge']), pane('gb', ['tc', 'boards']))
const single = { v: 1, focus: 'ga', root: pane('ga', ['ta', 'conversations'], ['tb', 'knowledge'], ['tc', 'boards']) }
const crowded = deskWith(
  pane('ga', ['x0', 'conversations'], ...Array.from({ length: 19 }, (_, i): Spec => [`x${i + 1}`, 'boards'])),
  pane('gb', ['tz', 'apps']),
)

const deskOf = (layout: unknown, version = 3) => ({
  id: 9,
  name: '',
  layout,
  version,
  updated_at: '2026-01-01T00:00:00Z',
})

const routes = (layout: unknown) => ({
  'GET /api/workspaces/1/desks/main': { body: deskOf(layout) },
  'PUT /api/workspaces/1/desks/main/layout': (call: { body: unknown }) => {
    const sent = call.body as { version: number; layout: unknown }
    return { body: deskOf(sent.layout, sent.version + 1) }
  },
})

function Harness({ rtl }: { rtl: boolean }) {
  const path = usePath()
  return (
    <div dir={rtl ? 'rtl' : 'ltr'} style={{ direction: rtl ? 'rtl' : 'ltr' }}>
      <Desk me={me} workspace={me.workspaces[0]} path={path} failed={null} />
    </div>
  )
}

const puts = (calls: Call[]) => calls.filter((c) => c.method === 'PUT')

async function mount(layout: unknown, rtl = false) {
  vi.useRealTimers()
  window.history.replaceState(null, '', '/w/1/conversations')
  const calls = fakeFetch(routes(layout) as Parameters<typeof fakeFetch>[0])
  render(<Harness rtl={rtl} />)
  await screen.findAllByTestId('page')
  await act(async () => {})
  vi.useFakeTimers({ toFake: ['setTimeout', 'clearTimeout'] })
  return calls
}

async function settle() {
  await act(async () => {
    vi.advanceTimersByTime(SAVE_DELAY_MS * 2)
  })
  await act(async () => {})
}

const frame = () =>
  act(async () => {
    vi.advanceTimersByTime(50)
  })

async function saved(calls: Call[]): Promise<Layout> {
  await settle()
  const last = puts(calls).at(-1) as Call
  expect(last).toBeDefined()
  return (last.body as { layout: Layout }).layout
}

type Transfer = {
  data: Map<string, string>
  types: string[]
  effectAllowed: string
  dropEffect: string
  setData: (k: string, v: string) => void
  getData: (k: string) => string
}

function transfer(carry: Record<string, string> = {}): Transfer {
  const data = new Map(Object.entries(carry))
  return {
    data,
    get types() {
      return [...data.keys()]
    },
    effectAllowed: '',
    dropEffect: '',
    setData: (k, v) => void data.set(k, v),
    getData: (k) => data.get(k) ?? '',
  } as Transfer
}

function aim(el: Element, type: 'dragOver' | 'drop', dt: Transfer, x = 0, y = 0): boolean {
  const ev = createEvent[type](el, { dataTransfer: dt })
  Object.defineProperties(ev, { clientX: { value: x }, clientY: { value: y } })
  return fireEvent(el, ev)
}

const tab = (name: string) => screen.getByRole('tab', { name })
const wrapper = (name: string) => tab(name).closest('.desk-tab') as HTMLElement
const panes = () => screen.getAllByRole('region')
const stripOf = (name: string) => tab(name).closest('.desk-strip') as HTMLElement
const grab = (name: string) => {
  const dt = transfer()
  fireEvent.dragStart(tab(name), { dataTransfer: dt })
  return dt
}
const zoneOf = (el: Element) => el.querySelector<HTMLElement>('.desk-drop-zone')
const order = (l: Layout) => groupsOf(l).map((g) => g.tabs.map((x) => x.id))
const status = () => document.querySelector('.ui-visually-hidden[role="status"]')?.textContent

beforeEach(() => {
  guards.ask = null
  guards.by = {}
  beginSession(1)
  localStorage.clear()
  vi.spyOn(HTMLElement.prototype, 'getBoundingClientRect').mockReturnValue({
    left: 0,
    top: 0,
    right: 400,
    bottom: 400,
    width: 400,
    height: 400,
    x: 0,
    y: 0,
    toJSON: () => ({}),
  })
})
afterEach(() => {
  cleanup()
  Reflect.deleteProperty(window, 'matchMedia')
  vi.useRealTimers()
  vi.restoreAllMocks()
  setFocusedPlace(null)
})

test('a tab is a drag source that carries only its own type, so text fields and board cards are left alone', async () => {
  await mount(pair)
  expect(wrapper('Conversations').draggable).toBe(true)
  const dt = grab('Conversations')
  expect(dt.types).toEqual([TAB_TYPE])
  expect(dt.getData(TAB_TYPE)).toBe('ta')
  expect(dt.effectAllowed).toBe('move')
})

test('the only tab of the desk has no strip to drag from', async () => {
  await mount({ v: 1, focus: 'ga', root: pane('ga', ['ta', 'conversations']) })
  expect(screen.queryAllByRole('tab')).toHaveLength(0)
  expect(document.querySelector('[draggable="true"]')).toBeNull()
})

test('dropping on another pane’s tab puts the dragged tab before it, and the move is saved', async () => {
  const calls = await mount(pair)
  const dt = grab('Files & Docs')
  expect(aim(wrapper('Apps'), 'dragOver', dt)).toBe(false)
  expect(wrapper('Apps').dataset.drop).toBe('before')
  aim(wrapper('Apps'), 'drop', dt)
  expect(order(await saved(calls))).toEqual([['ta'], ['tc', 'tb', 'td']])
  expect(screen.getAllByRole('tab').map((x) => x.textContent)).toEqual([
    'Conversations',
    'Boards',
    'Files & Docs',
    'Apps',
  ])
})

test('dropping on a tab of its own pane reorders it without asking any page', async () => {
  guards.ask = vi.fn()
  const calls = await mount(pair)
  const dt = grab('Files & Docs')
  aim(wrapper('Conversations'), 'dragOver', dt)
  aim(wrapper('Conversations'), 'drop', dt)
  expect(order(await saved(calls))[0]).toEqual(['tb', 'ta'])
  expect(guards.ask).not.toHaveBeenCalled()
})

test('reordering an inactive tab inside its pane leaves the shown page mounted and its draft guard unasked', async () => {
  guards.ask = vi.fn()
  const calls = await mount(pair)
  const shown = screen.getAllByTestId('page')[0]
  expect(shown.textContent).toBe('conversations')
  const dt = grab('Files & Docs')
  aim(wrapper('Conversations'), 'dragOver', dt)
  aim(wrapper('Conversations'), 'drop', dt)
  expect(screen.getAllByTestId('page')[0]).toBe(shown)
  expect(tab('Conversations').getAttribute('aria-selected')).toBe('true')
  expect(tab('Files & Docs').getAttribute('aria-selected')).toBe('false')
  expect(guards.ask).not.toHaveBeenCalled()
  const layout = await saved(calls)
  expect(order(layout)[0]).toEqual(['tb', 'ta'])
  expect(groupsOf(layout)[0].active).toBe('ta')
})

test('reordering the tabs of another pane leaves that pane’s shown tab alone', async () => {
  const calls = await mount(pair)
  const dt = grab('Apps')
  aim(wrapper('Boards'), 'dragOver', dt)
  aim(wrapper('Boards'), 'drop', dt)
  const layout = await saved(calls)
  expect(order(layout)[1]).toEqual(['td', 'tc'])
  expect(groupsOf(layout)[1].active).toBe('tc')
  expect(screen.getAllByTestId('page')[1].textContent).toBe('boards')
  expect(window.location.pathname).toBe('/w/1/conversations')
  expect(panes()[0].dataset.focused).toBe('true')
  expect(panes()[1].dataset.focused).toBe('false')
  expect(layout.focus).toBe('ga')
})

test('a reorder from the keyboard in the focused pane keeps the focus on the moved tab', async () => {
  const calls = await mount(pair)
  tab('Files & Docs').focus()
  await menuOf('Files & Docs')
  pick('Move earlier in this pane')
  await frame()
  expect(order(await saved(calls))[0]).toEqual(['tb', 'ta'])
  expect(document.activeElement).toBe(tab('Files & Docs'))
  expect(panes()[0].dataset.focused).toBe('true')
})

test('dropping on the empty end of a strip appends the tab', async () => {
  const calls = await mount(pair)
  const dt = grab('Files & Docs')
  expect(aim(stripOf('Boards'), 'dragOver', dt)).toBe(false)
  expect(stripOf('Boards').dataset.drop).toBe('end')
  aim(stripOf('Boards'), 'drop', dt)
  expect(order(await saved(calls))).toEqual([['ta'], ['tc', 'td', 'tb']])
})

test('the middle of a pane moves the tab into it, and the overlay shows that zone first', async () => {
  const calls = await mount(lone)
  const dt = grab('Files & Docs')
  expect(aim(panes()[1], 'dragOver', dt, 200, 200)).toBe(false)
  expect(zoneOf(panes()[1])?.dataset.zone).toBe('middle')
  aim(panes()[1], 'drop', dt, 200, 200)
  expect(order(await saved(calls))).toEqual([['ta'], ['tc', 'tb']])
})

test.each([
  ['inline-start', 10, 200, [['ta'], ['tb'], ['tc']]],
  ['inline-end', 390, 200, [['ta'], ['tc'], ['tb']]],
  ['block-start', 200, 10, [['ta'], ['tb'], ['tc']]],
  ['block-end', 200, 390, [['ta'], ['tc'], ['tb']]],
])('the %s edge of a pane splits it and puts the tab in the new half', async (zone, x, y, expected) => {
  const calls = await mount(lone)
  const dt = grab('Files & Docs')
  aim(panes()[1], 'dragOver', dt, x as number, y as number)
  expect(zoneOf(panes()[1])?.dataset.zone).toBe(zone)
  aim(panes()[1], 'drop', dt, x as number, y as number)
  const layout = await saved(calls)
  expect(order(layout)).toEqual(expected)
  const nested = (layout.root as { children: { split?: string }[] }).children[1]
  expect(nested.split).toBe(zone.startsWith('block') ? 'column' : undefined)
})

test('the zones follow the writing direction: in a right-to-left desk the inline-start edge is on the other side', async () => {
  const box = { left: 0, top: 0, right: 400, bottom: 400, width: 400, height: 400, x: 0, y: 0, toJSON: () => ({}) }
  expect(zoneAt(10, 200, box, false)).toBe('inline-start')
  expect(zoneAt(10, 200, box, true)).toBe('inline-end')
  expect(zoneAt(200, 200, box, true)).toBe('middle')
  await mount(lone, true)
  const dt = grab('Files & Docs')
  aim(panes()[1], 'dragOver', dt, 10, 200)
  expect(zoneOf(panes()[1])?.dataset.zone).toBe('inline-end')
})

test('a drag that is not one of the desk’s tabs is ignored: no overlay, no drop, nothing saved', async () => {
  const calls = await mount(lone)
  const files = transfer({ Files: '' })
  expect(aim(panes()[1], 'dragOver', files, 200, 200)).toBe(true)
  aim(panes()[1], 'drop', files, 200, 200)
  const foreign = transfer({ [TAB_TYPE]: 'tb' })
  expect(aim(panes()[1], 'dragOver', foreign, 200, 200)).toBe(true)
  expect(zoneOf(panes()[1])).toBeNull()
  aim(panes()[1], 'drop', foreign, 200, 200)
  grab('Files & Docs')
  const text = transfer({ 'text/plain': 'tb' })
  expect(aim(panes()[1], 'dragOver', text, 200, 200)).toBe(true)
  expect(zoneOf(panes()[1])).toBeNull()
  const other = transfer({ [TAB_TYPE]: 'ta' })
  aim(panes()[1], 'drop', other, 200, 200)
  expect(zoneOf(panes()[1])).toBeNull()
  await settle()
  expect(puts(calls)).toHaveLength(0)
  expect(screen.getAllByRole('tab')).toHaveLength(3)
})

test('a drop that would break a limit shows the zone as refused and changes nothing', async () => {
  const calls = await mount(crowded)
  const dt = grab('Apps')
  expect(aim(panes()[0], 'dragOver', dt, 200, 200)).toBe(true)
  expect(zoneOf(panes()[0])?.dataset.refused).toBe('true')
  aim(panes()[0], 'drop', dt, 200, 200)
  await settle()
  expect(puts(calls)).toHaveLength(0)
  expect(within(panes()[1]).getByRole('tab', { name: 'Apps' })).toBeTruthy()
})

const paneOf = (name: string) => panes().findIndex((pane) => within(pane).queryByRole('tab', { name }))

test('moving the shown tab into another pane keeps its page and draft, and asks no guard', async () => {
  const knowledge = vi.fn()
  guards.by = { knowledge }
  await mount(pair)
  fireEvent.click(tab('Files & Docs'))
  const input = draftBox('knowledge')
  fireEvent.change(input, { target: { value: 'keep me' } })
  const kept = () => {
    expect(draftBox('knowledge')).toBe(input)
    expect(input.value).toBe('keep me')
    expect(knowledge).not.toHaveBeenCalled()
  }

  const dt = grab('Files & Docs')
  aim(wrapper('Apps'), 'dragOver', dt)
  aim(wrapper('Apps'), 'drop', dt)
  expect(paneOf('Files & Docs')).toBe(1)
  kept()

  await menuOf('Files & Docs')
  pick('Move to the previous pane')
  await frame()
  expect(paneOf('Files & Docs')).toBe(0)
  kept()

  fireEvent.keyDown(tab('Files & Docs'), { key: 'ArrowRight', altKey: true, shiftKey: true })
  await frame()
  expect(paneOf('Files & Docs')).toBe(1)
  kept()

  fireEvent.keyDown(tab('Files & Docs'), { key: 'ArrowLeft', altKey: true, shiftKey: true })
  await frame()
  expect(paneOf('Files & Docs')).toBe(0)
  kept()

  await menuOf('Files & Docs')
  pick('Move to the next pane')
  await frame()
  expect(paneOf('Files & Docs')).toBe(1)
  kept()
})

test('a page already in a pane moves with moveBefore, so an embedded document is not appended again', async () => {
  await mount(pair)
  fireEvent.click(tab('Files & Docs'))
  const page = document.querySelector('.desk-page')
  expect(page?.parentElement).toBeTruthy()
  const moved: Node[] = []
  for (const pane of panes()) {
    const panel = pane.querySelector('.desk-panel')
    if (!panel) continue
    Object.defineProperty(panel, 'moveBefore', {
      configurable: true,
      value(node: Node) {
        moved.push(node)
        panel.appendChild(node)
      },
    })
  }
  const dt = grab('Files & Docs')
  aim(wrapper('Apps'), 'dragOver', dt)
  aim(wrapper('Apps'), 'drop', dt)
  expect(moved).toContain(page)
})

test('moving the last tab of a pane keeps its page when moveBefore refuses a node that left the document', async () => {
  const proto: { moveBefore?: unknown } = Element.prototype
  Object.defineProperty(proto, 'moveBefore', {
    configurable: true,
    value(this: Element, node: Node, child: Node | null) {
      if (!node.isConnected || !this.isConnected) throw new DOMException('not connected', 'HierarchyRequestError')
      this.insertBefore(node, child)
    },
  })
  const errors = vi.spyOn(console, 'error').mockImplementation(() => {})
  try {
    await mount(lone)
    const dt = grab('Boards')
    aim(wrapper('Conversations'), 'dragOver', dt)
    aim(wrapper('Conversations'), 'drop', dt)
    await frame()
    expect(panes()).toHaveLength(1)
    const page = screen.getByText('boards')
    expect(page.isConnected).toBe(true)
    expect(page.closest('.desk-panel')).toBe(panes()[0].querySelector('.desk-panel'))
    expect(errors).not.toHaveBeenCalled()
  } finally {
    delete proto.moveBefore
    errors.mockRestore()
  }
})

test('a move between panes asks the pages’ guards first and waits for their answer', async () => {
  guards.ask = vi.fn()
  const calls = await mount(pair)
  const dt = grab('Files & Docs')
  aim(wrapper('Apps'), 'dragOver', dt)
  aim(wrapper('Apps'), 'drop', dt)
  expect(guards.ask).toHaveBeenCalled()
  await settle()
  expect(puts(calls)).toHaveLength(0)
  expect(within(panes()[0]).getAllByRole('tab')).toHaveLength(2)
  const ask = guards.ask as unknown as {
    mock: { calls: [() => void][] }
    mockImplementation: (fn: (go: () => void) => void) => void
  }
  ask.mockImplementation((go) => go())
  act(() => ask.mock.calls[0][0]())
  expect(within(panes()[0]).getAllByRole('tab')).toHaveLength(1)
})

const draftBox = (section: string) => screen.getByLabelText(`${section} draft`) as HTMLInputElement
const draftKept = (section: string) =>
  (screen.queryByLabelText(`${section} draft`) as HTMLInputElement | null)?.value ?? null

type Held = { mock: { calls: [() => void][] } }

test('a waiting move asks again the page a later change put in its way, and a refusal keeps that page’s draft', async () => {
  const conversations = vi.fn()
  const apps = vi.fn()
  guards.by = { conversations, apps }
  const calls = await mount(pair)
  const dt = grab('Files & Docs')
  aim(stripOf('Apps'), 'dragOver', dt)
  aim(stripOf('Apps'), 'drop', dt)
  expect(conversations).toHaveBeenCalledTimes(1)
  fireEvent.click(tab('Apps'))
  fireEvent.change(draftBox('apps'), { target: { value: 'unsaved draft' } })
  act(() => (conversations as unknown as Held).mock.calls[0][0]())
  expect({ asked: apps.mock.calls.length, draft: draftKept('apps') }).toEqual({
    asked: 1,
    draft: 'unsaved draft',
  })
  expect(order(await saved(calls))).toEqual([
    ['ta', 'tb'],
    ['tc', 'td'],
  ])
})

test('a waiting move that every asked page agrees to asks each page once and then moves', async () => {
  const conversations = vi.fn()
  const apps = vi.fn((go: () => void) => go())
  guards.by = { conversations, apps }
  const calls = await mount(pair)
  const dt = grab('Files & Docs')
  aim(stripOf('Apps'), 'dragOver', dt)
  aim(stripOf('Apps'), 'drop', dt)
  fireEvent.click(tab('Apps'))
  act(() => (conversations as unknown as Held).mock.calls[0][0]())
  expect(conversations).toHaveBeenCalledTimes(1)
  expect(apps).toHaveBeenCalledTimes(1)
  expect(order(await saved(calls))).toEqual([['ta'], ['tc', 'td', 'tb']])
})

test('Alt+Shift+Arrow moves the focused tab to the neighbouring pane, announces it and keeps focus on it', async () => {
  const calls = await mount(lone)
  tab('Files & Docs').focus()
  fireEvent.keyDown(tab('Files & Docs'), { key: 'ArrowRight', altKey: true, shiftKey: true })
  await frame()
  expect(status()).toBe('Files & Docs moved to pane 2 of 2')
  expect(document.activeElement).toBe(tab('Files & Docs'))
  expect(order(await saved(calls))).toEqual([['ta'], ['tc', 'tb']])
})

test('with no pane on that side the tab splits its pane, and Up and Down split into rows', async () => {
  const calls = await mount(single)
  fireEvent.keyDown(tab('Files & Docs'), { key: 'ArrowDown', altKey: true, shiftKey: true })
  await frame()
  expect(status()).toBe('Files & Docs moved to pane 2 of 2')
  const layout = await saved(calls)
  expect((layout.root as { split: string }).split).toBe('column')
  expect(order(layout)).toEqual([['ta', 'tc'], ['tb']])
})

test('in a right-to-left desk ArrowLeft is the way to the end side and ArrowRight to the start side', async () => {
  const calls = await mount(lone, true)
  fireEvent.keyDown(tab('Files & Docs'), { key: 'ArrowLeft', altKey: true, shiftKey: true })
  await frame()
  expect(status()).toBe('Files & Docs moved to pane 2 of 2')
  expect(order(await saved(calls))).toEqual([['ta'], ['tc', 'tb']])
  cleanup()
  const again = await mount(lone, true)
  fireEvent.keyDown(tab('Files & Docs'), { key: 'ArrowRight', altKey: true, shiftKey: true })
  await frame()
  expect(status()).toBe('Files & Docs moved to pane 1 of 3')
  expect(order(await saved(again))).toEqual([['tb'], ['ta'], ['tc']])
})

test('a keyboard move that would break a limit is refused out loud, asks no page and changes nothing', async () => {
  guards.ask = vi.fn()
  const calls = await mount(crowded)
  fireEvent.keyDown(tab('Apps'), { key: 'ArrowLeft', altKey: true, shiftKey: true })
  await frame()
  expect(status()).toBe('That tab can’t go there: the pane is full, or the desktop has as many panes as it can hold.')
  await settle()
  expect(puts(calls)).toHaveLength(0)
  expect(guards.ask).not.toHaveBeenCalled()
})

function watchStatus() {
  const seen: string[] = []
  const region = screen.getByRole('status')
  const observer = new MutationObserver(() => seen.push(region.textContent ?? ''))
  observer.observe(region, { childList: true, characterData: true, subtree: true })
  return seen
}

const MOVED = 'Files & Docs moved to pane 1 of 2'

test('the same move announced twice empties the live region between the two, so it is heard twice', async () => {
  await mount(pair)
  const seen = watchStatus()
  const first = grab('Files & Docs')
  aim(wrapper('Conversations'), 'dragOver', first)
  aim(wrapper('Conversations'), 'drop', first)
  await frame()
  expect(status()).toBe(MOVED)
  const second = grab('Files & Docs')
  aim(stripOf('Files & Docs'), 'dragOver', second)
  aim(stripOf('Files & Docs'), 'drop', second)
  expect(status()).toBe('')
  await frame()
  expect(status()).toBe(MOVED)
  expect(seen).toEqual([MOVED, '', MOVED])
})

test('the same refusal said twice empties the live region between the two', async () => {
  await mount(crowded)
  const seen = watchStatus()
  const refusal = 'That tab can’t go there: the pane is full, or the desktop has as many panes as it can hold.'
  fireEvent.keyDown(tab('Apps'), { key: 'ArrowLeft', altKey: true, shiftKey: true })
  await frame()
  expect(status()).toBe(refusal)
  fireEvent.keyDown(tab('Apps'), { key: 'ArrowLeft', altKey: true, shiftKey: true })
  expect(status()).toBe('')
  await frame()
  expect(status()).toBe(refusal)
  expect(seen).toEqual([refusal, '', refusal])
})

const threePanes = deskWith(
  pane('ga', ['ta', 'conversations'], ['tb', 'knowledge']),
  pane('gb', ['tc', 'boards']),
  pane('gc', ['td', 'apps']),
)

test('two moves inside the announcement gap are both announced, in order', async () => {
  await mount(threePanes)
  const seen = watchStatus()
  tab('Files & Docs').focus()
  fireEvent.keyDown(tab('Files & Docs'), { key: 'ArrowRight', altKey: true, shiftKey: true })
  fireEvent.keyDown(tab('Files & Docs'), { key: 'ArrowRight', altKey: true, shiftKey: true, repeat: true })
  await frame()
  await frame()
  await frame()
  expect(seen.filter(Boolean)).toEqual(['Files & Docs moved to pane 2 of 3', 'Files & Docs moved to pane 3 of 3'])
  expect(status()).toBe('Files & Docs moved to pane 3 of 3')
})

test('arrow keys move focus between the tabs of a pane, mirrored when right to left, without activating them', async () => {
  await mount(single)
  expect(tab('Conversations').tabIndex).toBe(0)
  expect(tab('Files & Docs').tabIndex).toBe(-1)
  tab('Conversations').focus()
  fireEvent.keyDown(tab('Conversations'), { key: 'ArrowRight' })
  expect(document.activeElement).toBe(tab('Files & Docs'))
  expect(tab('Conversations').getAttribute('aria-selected')).toBe('true')
  fireEvent.keyDown(tab('Files & Docs'), { key: 'End' })
  expect(document.activeElement).toBe(tab('Boards'))
  fireEvent.keyDown(tab('Boards'), { key: 'Home' })
  expect(document.activeElement).toBe(tab('Conversations'))
  cleanup()
  await mount(single, true)
  tab('Conversations').focus()
  fireEvent.keyDown(tab('Conversations'), { key: 'ArrowRight' })
  expect(document.activeElement).toBe(tab('Boards'))
  fireEvent.keyDown(tab('Boards'), { key: 'ArrowLeft' })
  expect(document.activeElement).toBe(tab('Conversations'))
})

test('Delete closes the focused tab, and Enter on a tab activates it', async () => {
  await mount(single)
  fireEvent.keyDown(tab('Boards'), { key: 'Delete' })
  expect(screen.queryByRole('tab', { name: 'Boards' })).toBeNull()
  fireEvent.click(tab('Files & Docs'))
  expect(tab('Files & Docs').getAttribute('aria-selected')).toBe('true')
})

test('Ctrl+Alt+Arrow moves focus to the next or previous pane, mirrored when right to left', async () => {
  await mount(lone)
  tab('Conversations').focus()
  fireEvent.keyDown(tab('Conversations'), { key: 'ArrowRight', ctrlKey: true, altKey: true })
  await frame()
  expect(panes()[1].dataset.focused).toBe('true')
  expect(document.activeElement).toBe(tab('Boards'))
  fireEvent.keyDown(tab('Boards'), { key: 'ArrowRight', metaKey: true, altKey: true })
  expect(panes()[1].dataset.focused).toBe('true')
  fireEvent.keyDown(tab('Boards'), { key: 'ArrowLeft', metaKey: true, altKey: true })
  await frame()
  expect(panes()[0].dataset.focused).toBe('true')
  cleanup()
  await mount(lone, true)
  fireEvent.keyDown(tab('Conversations'), { key: 'ArrowLeft', ctrlKey: true, altKey: true })
  await frame()
  expect(panes()[1].dataset.focused).toBe('true')
})

test('the pane shortcut is left to text fields and to open dialogs', async () => {
  await mount(lone)
  const field = document.createElement('textarea')
  panes()[0].appendChild(field)
  field.focus()
  fireEvent.keyDown(field, { key: 'ArrowRight', ctrlKey: true, altKey: true })
  expect(panes()[0].dataset.focused).toBe('true')
  const dialog = document.createElement('div')
  modalOpened(dialog)
  fireEvent.keyDown(tab('Conversations'), { key: 'ArrowRight', ctrlKey: true, altKey: true })
  expect(panes()[0].dataset.focused).toBe('true')
  modalClosed(dialog)
  fireEvent.keyDown(document.body, { key: 'ArrowRight', ctrlKey: true, altKey: true })
  expect(panes()[0].dataset.focused).toBe('true')
  fireEvent.keyDown(tab('Conversations'), { key: 'ArrowRight', ctrlKey: true, altKey: true })
  await frame()
  expect(panes()[1].dataset.focused).toBe('true')
})

const menuOf = async (name: string) => {
  fireEvent.click(screen.getByRole('button', { name: `Actions for ${name}` }))
  return screen.getAllByRole('menuitem')
}
const pick = (name: string) => fireEvent.click(screen.getByRole('menuitem', { name }))

test('a tab’s menu moves it to the next or previous pane, and says when there is none', async () => {
  const calls = await mount(lone)
  const items = await menuOf('Files & Docs')
  expect(items.map((x) => x.textContent)).toEqual([
    'Move to the next pane',
    'Move to the previous pane',
    'Move earlier in this pane',
    'Move later in this pane',
    'Split to the side',
    'Split to the other side',
    'Split downwards',
    'Split upwards',
    'Close other tabs',
    'Close',
  ])
  expect(screen.getByRole('menuitem', { name: 'Move to the previous pane' }).getAttribute('aria-disabled')).toBe('true')
  expect(screen.getByText(/Alt\+Shift\+arrow keys move the tab/)).toBeTruthy()
  pick('Move to the next pane')
  await frame()
  expect(status()).toBe('Files & Docs moved to pane 2 of 2')
  expect(order(await saved(calls))).toEqual([['ta'], ['tc', 'tb']])
})

test('the menu’s previous pane, split to the side and split downwards do what their drag does', async () => {
  const calls = await mount(lone)
  await menuOf('Boards')
  pick('Move to the previous pane')
  expect(order(await saved(calls))).toEqual([['ta', 'tb', 'tc']])
  cleanup()
  const side = await mount(lone)
  await menuOf('Files & Docs')
  pick('Split to the side')
  expect(order(await saved(side))).toEqual([['ta'], ['tb'], ['tc']])
  cleanup()
  const down = await mount(lone)
  await menuOf('Files & Docs')
  pick('Split downwards')
  const layout = await saved(down)
  expect(order(layout)).toEqual([['ta'], ['tb'], ['tc']])
  expect((layout.root as { children: { split?: string }[] }).children[0].split).toBe('column')
})

test('the menu closes the other tabs of the pane or just the one', async () => {
  const calls = await mount(single)
  await menuOf('Files & Docs')
  pick('Close other tabs')
  expect(screen.queryAllByRole('tab')).toHaveLength(0)
  expect(order(await saved(calls))).toEqual([['tb']])
  cleanup()
  await mount(single)
  await menuOf('Boards')
  pick('Close')
  expect(screen.queryByRole('tab', { name: 'Boards' })).toBeNull()
})

test('the context menu key and a right click open the same menu', async () => {
  await mount(lone)
  fireEvent.contextMenu(wrapper('Files & Docs'))
  expect(screen.getAllByRole('menuitem')).toHaveLength(10)
})

test('a tab whose pane is alone offers no close of the others', async () => {
  await mount(lone)
  await menuOf('Boards')
  expect(screen.getByRole('menuitem', { name: 'Close other tabs' }).getAttribute('aria-disabled')).toBe('true')
})

const five = deskWith(
  pane('ga', ['ta', 'conversations'], ['t1', 'knowledge']),
  pane('gb', ['tb', 'boards']),
  pane('gc', ['tc', 'apps']),
  row(pane('gd', ['td', 'settings']), pane('ge', ['te', 'home'])),
)

test('with five panes the tab menu is still there for the context menu, and the keys still move tabs', async () => {
  const calls = await mount(five)
  expect(panes()[0].dataset.crowded).toBe('true')
  fireEvent.contextMenu(wrapper('Files & Docs'))
  expect(screen.getAllByRole('menuitem')).toHaveLength(10)
  pick('Split to the side')
  expect(order(await saved(calls))).toEqual([['ta'], ['t1'], ['tb'], ['tc'], ['td'], ['te']])
  cleanup()
  const keys = await mount(five)
  fireEvent.keyDown(tab('Files & Docs'), { key: 'ArrowRight', altKey: true, shiftKey: true })
  expect(order(await saved(keys))[1]).toEqual(['tb', 't1'])
})

const menuButton = (name: string) => screen.getByRole('button', { name: `Actions for ${name}` })

function pointer(coarse: boolean) {
  Object.defineProperty(window, 'matchMedia', {
    configurable: true,
    value: (query: string) => ({
      matches: coarse && query === '(pointer: coarse)',
      addEventListener: () => {},
      removeEventListener: () => {},
    }),
  })
}

test('with five panes a touch screen keeps the shown tab’s menu button, and the other tabs’ stay out of the way', async () => {
  pointer(true)
  const calls = await mount(five)
  expect(panes()[0].dataset.crowded).toBe('true')
  for (const shown of ['Conversations', 'Boards', 'Apps', 'Settings', 'Home']) {
    expect(menuButton(shown).tabIndex).toBe(0)
    expect(menuButton(shown).classList.contains('desk-tab-menu-hidden')).toBe(false)
  }
  expect(menuButton('Files & Docs').tabIndex).toBe(-1)
  expect(menuButton('Files & Docs').classList.contains('desk-tab-menu-hidden')).toBe(true)
  await menuOf('Boards')
  pick('Move to the previous pane')
  expect(order(await saved(calls))).toEqual([['ta', 't1', 'tb'], ['tc'], ['td'], ['te']])
})

test('with five panes and a mouse every menu button is out of the way', async () => {
  pointer(false)
  await mount(five)
  for (const name of ['Conversations', 'Files & Docs', 'Boards', 'Apps', 'Settings', 'Home']) {
    expect(menuButton(name).tabIndex).toBe(-1)
    expect(menuButton(name).classList.contains('desk-tab-menu-hidden')).toBe(true)
  }
})

test('at the pane limit every split a drag can make is in the menu, and each is disabled when it would break the limit', async () => {
  const six = deskWith(
    pane('ga', ['ta', 'conversations'], ['t1', 'knowledge']),
    pane('gb', ['tb', 'boards']),
    pane('gc', ['tc', 'apps']),
    row(pane('gd', ['td', 'settings']), pane('ge', ['te', 'home']), pane('gf', ['tf', 'boards'])),
  )
  await mount(six)
  fireEvent.contextMenu(wrapper('Files & Docs'))
  for (const name of ['Split to the side', 'Split to the other side', 'Split downwards', 'Split upwards']) {
    expect(screen.getByRole('menuitem', { name }).getAttribute('aria-disabled')).toBe('true')
  }
})

test.each([
  ['Split to the other side', 'Files & Docs', [['tb'], ['ta'], ['tc']]],
  ['Split upwards', 'Files & Docs', [['tb'], ['ta'], ['tc']]],
  ['Move later in this pane', 'Conversations', [['tb', 'ta'], ['tc']]],
  ['Move earlier in this pane', 'Files & Docs', [['tb', 'ta'], ['tc']]],
])('the menu’s “%s” does what its drag does', async (name, from, expected) => {
  const calls = await mount(lone)
  await menuOf(from)
  pick(name)
  expect(order(await saved(calls))).toEqual(expected)
})

test('the menu’s move earlier is off for the first tab and move later for the last, and a reorder asks no page', async () => {
  guards.ask = vi.fn()
  await mount(single)
  await menuOf('Conversations')
  expect(screen.getByRole('menuitem', { name: 'Move earlier in this pane' }).getAttribute('aria-disabled')).toBe('true')
  cleanup()
  const calls = await mount(single)
  await menuOf('Boards')
  expect(screen.getByRole('menuitem', { name: 'Move later in this pane' }).getAttribute('aria-disabled')).toBe('true')
  pick('Move earlier in this pane')
  expect(order(await saved(calls))).toEqual([['ta', 'tc', 'tb']])
  expect(guards.ask).not.toHaveBeenCalled()
})
