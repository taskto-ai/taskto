// @vitest-environment jsdom

import { act, cleanup, fireEvent, render, renderHook, screen, waitFor, within } from '@testing-library/react'
import { useEffect, useState } from 'react'
import { afterEach, beforeAll, beforeEach, expect, test, vi } from 'vitest'
import afterAdd from '../../../internal/apps/testdata/expenses.after-add.json'
import surface from '../../../internal/apps/testdata/expenses.surface.json'
import { SESSION_LOST } from '../api'
import { confirmDelete } from '../apps/confirmDelete.testing'
import { setTabHandler } from '../desk/open'
import { navigate, type Place, PlaceContext, parseRoute, usePath } from '../router'
import { beginSession, endSession } from '../session'
import { isNonPresencePost } from '../test/chatRequests'
import { type Call, fakeFetch, fakeStreams } from '../test/fakes'
import { modelKey, modelPicker, type PickerModel } from '../test/modelPicker'
import { wholeText } from '../test/text'
import { claimDrafts } from '../uiState'
import { ConversationsPage } from './ConversationsPage'
import stream from './testdata/stream.json'
import { RETRY_MAX_MS, RETRY_MS, useConversationStream } from './useConversationStream'

const conversation = (id: number, title: string) => ({
  id,
  workspace_id: 1,
  title,
  archived_at: null,
  created_at: '2026-11-18T10:00:00.000Z',
  updated_at: '2026-11-18T10:00:00.000Z',
  role: 'owner',
  owner: { id: 1, name: 'Ana' },
})

beforeAll(async () => {
  await import('../apps/AppPreview')
}, 60_000)

beforeEach(() => window.history.replaceState(null, '', '/w/1/conversations'))
afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
  vi.useRealTimers()
})

function Page({ streams }: { streams: ReturnType<typeof fakeStreams>['factory'] }) {
  const route = parseRoute(usePath())
  return <ConversationsPage workspace={1} open={route?.item} streams={streams} />
}

const said = () =>
  screen
    .getAllByRole('status')
    .map((region) => region.textContent)
    .filter(Boolean)

test('the list reports its title to its place, and the archived list its own', async () => {
  fakeFetch({ 'GET /api/workspaces/1/conversations': { body: { conversations: [] } } })
  const titles: (string | null)[] = []
  const at: Place = {
    id: 'a',
    path: '/w/1/conversations',
    navigate: vi.fn(),
    setTitle: (title) => titles.push(title),
  }
  const { factory } = fakeStreams()
  const view = render(
    <PlaceContext.Provider value={at}>
      <Page streams={factory} />
    </PlaceContext.Provider>,
  )
  await screen.findByRole('heading', { level: 1, name: 'Conversations' })
  expect(titles.at(-1)).toBe('Conversations')
  fireEvent.click(screen.getByRole('radio', { name: 'Archived' }))
  await screen.findByRole('heading', { level: 2, name: 'Archived' })
  expect(titles.at(-1)).toBe('Archived')
  view.unmount()
  expect(titles.at(-1)).toBeNull()
})

test('an open conversation gives its place its own title, an untitled one its date, and a rename the new one', async () => {
  window.history.replaceState(null, '', '/w/1/conversations/7')
  let current = conversation(7, 'Trip to Lisbon')
  fakeFetch({
    'GET /api/workspaces/1/conversations': { body: { conversations: [conversation(7, 'Trip to Lisbon')] } },
    'GET /api/workspaces/1/conversations/7': () => ({ body: current }),
    'GET /api/workspaces/1/conversations/8': { body: conversation(8, '') },
  })
  const titles: (string | null)[] = []
  const at: Place = {
    id: 'a',
    path: '/w/1/conversations/7',
    navigate: vi.fn(),
    setTitle: (title) => titles.push(title),
  }
  const { factory } = fakeStreams()
  render(
    <PlaceContext.Provider value={at}>
      <Page streams={factory} />
    </PlaceContext.Provider>,
  )
  await waitFor(() => expect(titles.at(-1)).toBe('Trip to Lisbon'))
  act(() => navigate('/w/1/conversations/8'))
  await waitFor(() => expect(titles.at(-1)).toMatch(/^Conversation of /))
  current = conversation(7, 'Lisbon, May')
  act(() => navigate('/w/1/conversations/7'))
  await waitFor(() => expect(titles.at(-1)).toBe('Lisbon, May'))
  act(() => navigate('/w/1/conversations'))
  await waitFor(() => expect(titles.at(-1)).toBe('Conversations'))
  current = { ...current, id: 0 }
  act(() => navigate('/w/1/conversations/7'))
  await act(async () => {})
  expect(titles.at(-1)).toBe('Conversations')
})

test('lists conversations, creates one and opens it', async () => {
  const calls = fakeFetch({
    'GET /api/workspaces/1/conversations': { body: { conversations: [conversation(3, 'Plans')] } },
    'POST /api/workspaces/1/conversations': { status: 201, body: conversation(7, '') },
    'GET /api/workspaces/1/conversations/7': { body: conversation(7, '') },
  })
  const { sources, factory } = fakeStreams()
  render(<Page streams={factory} />)

  expect(await screen.findByRole('link', { name: /Plans/ })).toBeTruthy()
  fireEvent.click(screen.getByRole('button', { name: 'New' }))

  await waitFor(() => expect(window.location.pathname).toBe('/w/1/conversations/7'))
  expect(calls.find((c) => c.method === 'POST')?.body).toEqual({ defaults: 'all' })
  await waitFor(() => expect(sources.at(-1)?.url).toBe('/api/workspaces/1/conversations/7/events'))
})

test('New three times and a first message leave one conversation', async () => {
  beginSession(1)
  let created = false
  const calls = fakeFetch({
    'GET /api/workspaces/1/conversations': () => ({ body: { conversations: created ? [conversation(7, '')] : [] } }),
    'POST /api/workspaces/1/conversations': () => {
      created = true
      return { status: 201, body: conversation(7, '') }
    },
    'GET /api/workspaces/1/conversations/7': { body: conversation(7, '') },
    'POST /api/workspaces/1/conversations/7/messages': { status: 202, body: { submission_id: 12 } },
  })
  const { factory } = fakeStreams()
  render(<Page streams={factory} />)
  fireEvent.click(await screen.findByRole('button', { name: 'New' }))
  await waitFor(() => expect(window.location.pathname).toBe('/w/1/conversations/7'))
  const box = await screen.findByLabelText('Message')
  fireEvent.click(await screen.findByRole('button', { name: 'New' }))
  fireEvent.click(await screen.findByRole('button', { name: 'New' }))
  await screen.findByRole('button', { name: 'New' })
  fireEvent.change(box, { target: { value: 'Hello' } })
  fireEvent.keyDown(box, { key: 'Enter' })
  await waitFor(() => expect(calls.some((c) => c.path.endsWith('/7/messages') && c.method === 'POST')).toBe(true))
  await waitFor(() => expect(screen.getAllByRole('listitem')).toHaveLength(1))
  expect(calls.filter((c) => c.method === 'POST' && c.path === '/api/workspaces/1/conversations')).toHaveLength(1)
  endSession()
})

test('New creates a fresh conversation when the untouched one was deleted elsewhere', async () => {
  beginSession(1)
  try {
    let next = 7
    let deleted = false
    const calls = fakeFetch({
      'GET /api/workspaces/1/conversations': { body: { conversations: [] } },
      'POST /api/workspaces/1/conversations': () => ({ status: 201, body: conversation(next++, '') }),
      'GET /api/workspaces/1/conversations/7': () =>
        deleted ? { status: 404, body: { code: 'conversation_not_found' } } : { body: conversation(7, '') },
      'GET /api/workspaces/1/conversations/8': { body: conversation(8, '') },
    })
    render(<Page streams={fakeStreams().factory} />)
    fireEvent.click(await screen.findByRole('button', { name: 'New' }))
    await screen.findByLabelText('Message')
    deleted = true
    fireEvent.click(screen.getByRole('button', { name: 'New' }))
    await waitFor(() => expect(window.location.pathname).toBe('/w/1/conversations/8'))
    expect(calls.filter((c) => c.method === 'POST' && c.path === '/api/workspaces/1/conversations')).toHaveLength(2)
  } finally {
    endSession()
  }
})

test('typing in a new conversation makes the next New a separate conversation', async () => {
  beginSession(1)
  claimDrafts(1)
  let next = 7
  const calls = fakeFetch({
    'GET /api/workspaces/1/conversations': { body: { conversations: [] } },
    'POST /api/workspaces/1/conversations': () => ({ status: 201, body: conversation(next++, '') }),
    'GET /api/workspaces/1/conversations/7': { body: conversation(7, '') },
    'GET /api/workspaces/1/conversations/8': { body: conversation(8, '') },
  })
  render(<Page streams={fakeStreams().factory} />)
  fireEvent.click(await screen.findByRole('button', { name: 'New' }))
  await waitFor(() => expect(window.location.pathname).toBe('/w/1/conversations/7'))
  fireEvent.change(await screen.findByLabelText('Message'), { target: { value: 'Keep this draft' } })
  fireEvent.click(screen.getByRole('button', { name: 'New' }))
  await waitFor(() => expect(window.location.pathname).toBe('/w/1/conversations/8'))
  expect(calls.filter((c) => c.method === 'POST' && c.path === '/api/workspaces/1/conversations')).toHaveLength(2)
  act(() => navigate('/w/1/conversations/7'))
  expect(((await screen.findByLabelText('Message')) as HTMLTextAreaElement).value).toBe('Keep this draft')
  endSession()
})

test('an attached file stays with its conversation when New is chosen', async () => {
  beginSession(1)
  claimDrafts(1)
  let next = 7
  fakeFetch({
    'GET /api/workspaces/1/conversations': { body: { conversations: [] } },
    'POST /api/workspaces/1/conversations': () => ({ status: 201, body: conversation(next++, '') }),
    'GET /api/workspaces/1/conversations/7': { body: conversation(7, '') },
    'GET /api/workspaces/1/conversations/8': { body: conversation(8, '') },
    'GET /api/workspaces/1/conversations/7/members': { body: { members: [] } },
    'GET /api/workspaces/1/spaces': {
      body: { spaces: [{ id: 3, kind: 'private', access: 'write', archived_at: null }] },
    },
  })
  const fetchOther = globalThis.fetch
  vi.stubGlobal('fetch', (input: RequestInfo | URL, init?: RequestInit) =>
    init?.method === 'PUT' ? Promise.resolve(new Response('{}', { status: 201 })) : fetchOther(input, init),
  )
  const { container } = render(<Page streams={fakeStreams().factory} />)
  fireEvent.click(await screen.findByRole('button', { name: 'New' }))
  await waitFor(() =>
    expect(screen.getByRole('button', { name: /^Attach files/ }).getAttribute('aria-disabled')).toBeNull(),
  )
  const input = container.querySelector('input[type="file"]') as HTMLInputElement
  fireEvent.change(input, { target: { files: [new File(['report'], 'report.pdf', { type: 'application/pdf' })] } })
  await screen.findByText('report.pdf')
  await waitFor(() =>
    expect(localStorage.getItem('taskto:attachments:1:/api/workspaces/1/conversations/7')).toContain('report.pdf'),
  )
  fireEvent.click(screen.getByRole('button', { name: 'New' }))
  await waitFor(() => expect(window.location.pathname).toBe('/w/1/conversations/8'))
  act(() => navigate('/w/1/conversations/7'))
  await screen.findByText('report.pdf')
  endSession()
})

function Tabs({ streams, opened }: { streams: ReturnType<typeof fakeStreams>['factory']; opened: string[] }) {
  const [tabs, setTabs] = useState([{ id: 'ta', item: '3' }])
  useEffect(() => {
    setTabHandler((path) => {
      opened.push(path)
      setTabs((all) => [...all, { id: 'tb', item: path.split('/').at(-1) ?? '' }])
      return true
    })
    return () => setTabHandler(null)
  }, [opened])
  return (
    <>
      {tabs.map((tab) => (
        <div key={tab.id} data-testid={tab.id}>
          <PlaceContext.Provider
            value={{
              id: tab.id,
              pane: 'ga',
              desk: 1,
              path: `/w/1/conversations/${tab.item}`,
              navigate: vi.fn(),
              setTitle: vi.fn(),
            }}
          >
            <ConversationsPage workspace={1} open={tab.item} streams={streams} />
          </PlaceContext.Provider>
        </div>
      ))}
    </>
  )
}

test('a copied desk keeps tab IDs but not the untouched conversation of the original desk', async () => {
  beginSession(1)
  try {
    let next = 7
    const calls = fakeFetch({
      'GET /api/workspaces/1/conversations': { body: { conversations: [] } },
      'POST /api/workspaces/1/conversations': () => ({ status: 201, body: conversation(next++, '') }),
      'GET /api/workspaces/1/conversations/7': { body: conversation(7, '') },
      'GET /api/workspaces/1/conversations/8': { body: conversation(8, '') },
    })
    const streams = fakeStreams().factory
    const at = (desk: number): Place => ({
      id: 'ta',
      pane: 'ga',
      desk,
      path: '/w/1/conversations',
      navigate: vi.fn(),
      setTitle: vi.fn(),
    })
    const original = at(1)
    const first = render(
      <PlaceContext.Provider value={original}>
        <ConversationsPage workspace={1} streams={streams} />
      </PlaceContext.Provider>,
    )
    fireEvent.click(await screen.findByRole('button', { name: 'New' }))
    await waitFor(() => expect(original.navigate).toHaveBeenCalledWith('/w/1/conversations/7'))
    first.unmount()
    const copy = at(2)
    render(
      <PlaceContext.Provider value={copy}>
        <ConversationsPage workspace={1} streams={streams} />
      </PlaceContext.Provider>,
    )
    fireEvent.click(await screen.findByRole('button', { name: 'New' }))
    await waitFor(() => expect(copy.navigate).toHaveBeenCalledWith('/w/1/conversations/8'))
    expect(calls.filter((c) => c.method === 'POST' && c.path === '/api/workspaces/1/conversations')).toHaveLength(2)
  } finally {
    endSession()
  }
})

test('New still creates a conversation when the untouched one is typed into while it is being checked', async () => {
  beginSession(1)
  claimDrafts(1)
  try {
    let next = 7
    let hold: (() => void) | null = null
    let held = false
    const calls = fakeFetch({
      'GET /api/workspaces/1/conversations': { body: { conversations: [] } },
      'POST /api/workspaces/1/conversations': () => ({ status: 201, body: conversation(next++, '') }),
      'GET /api/workspaces/1/conversations/7': () =>
        held
          ? new Promise((done) => {
              hold = () => done({ body: conversation(7, '') })
            })
          : { body: conversation(7, '') },
      'GET /api/workspaces/1/conversations/8': { body: conversation(8, '') },
    })
    render(<Page streams={fakeStreams().factory} />)
    fireEvent.click(await screen.findByRole('button', { name: 'New' }))
    await waitFor(() => expect(window.location.pathname).toBe('/w/1/conversations/7'))
    const box = await screen.findByLabelText('Message')
    held = true
    fireEvent.click(screen.getByRole('button', { name: 'New' }))
    await waitFor(() => expect(hold).not.toBeNull())
    fireEvent.change(box, { target: { value: 'Typed meanwhile' } })
    held = false
    await act(async () => {
      hold?.()
    })
    await waitFor(() => expect(window.location.pathname).toBe('/w/1/conversations/8'))
    expect(calls.filter((c) => c.method === 'POST' && c.path === '/api/workspaces/1/conversations')).toHaveLength(2)
  } finally {
    endSession()
  }
})

test('New with a conversation open, then New in the tab it opened, leaves one new conversation', async () => {
  beginSession(1)
  try {
    const calls = fakeFetch({
      'GET /api/workspaces/1/conversations': { body: { conversations: [conversation(3, 'Old')] } },
      'POST /api/workspaces/1/conversations': { status: 201, body: conversation(7, '') },
      'GET /api/workspaces/1/conversations/3': { body: conversation(3, 'Old') },
      'GET /api/workspaces/1/conversations/7': { body: conversation(7, '') },
    })
    const streams = fakeStreams().factory
    const opened: string[] = []
    render(<Tabs streams={streams} opened={opened} />)
    const create = (id: string) => async () =>
      fireEvent.click(await within(screen.getByTestId(id)).findByRole('button', { name: 'New' }))
    await create('ta')()
    await waitFor(() => expect(opened).toEqual(['/w/1/conversations/7']))
    await within(screen.getByTestId('tb')).findByLabelText('Message')
    await create('tb')()
    await waitFor(() =>
      expect(calls.filter((c) => c.path === '/api/workspaces/1/conversations/7').length).toBeGreaterThan(1),
    )
    expect(opened).toEqual(['/w/1/conversations/7'])
    expect(calls.filter((c) => c.method === 'POST' && c.path === '/api/workspaces/1/conversations')).toHaveLength(1)
  } finally {
    endSession()
  }
})

test('overlapping New requests stay separate across tabs and panes', async () => {
  beginSession(1)
  const replies: (() => void)[] = []
  const calls = fakeFetch({
    'GET /api/workspaces/1/conversations': { body: { conversations: [] } },
    'POST /api/workspaces/1/conversations': () =>
      new Promise((done) => {
        const id = replies.length + 1
        replies.push(() => done({ status: 201, body: conversation(id, '') }))
      }),
  })
  const place = (id: string, pane: string): Place => ({
    id,
    pane,
    path: '/w/1/conversations',
    navigate: vi.fn(),
    setTitle: vi.fn(),
  })
  const streams = fakeStreams().factory
  render(
    <>
      <PlaceContext.Provider value={place('a', 'one')}>
        <ConversationsPage workspace={1} streams={streams} />
      </PlaceContext.Provider>
      <PlaceContext.Provider value={place('b', 'one')}>
        <ConversationsPage workspace={1} streams={streams} />
      </PlaceContext.Provider>
      <PlaceContext.Provider value={place('c', 'two')}>
        <ConversationsPage workspace={1} streams={streams} />
      </PlaceContext.Provider>
    </>,
  )
  const buttons = await screen.findAllByRole('button', { name: 'New' })
  buttons.forEach((button) => {
    fireEvent.click(button)
  })
  expect(calls.filter((c) => c.method === 'POST')).toHaveLength(3)
  await act(async () => {
    replies.forEach((reply) => {
      reply()
    })
  })
  endSession()
})

test('marks conversations started by an app', async () => {
  const started = { ...conversation(3, 'Report'), origin: { kind: 'app' as const, space_id: 1, app_id: 2 } }
  fakeFetch({ 'GET /api/workspaces/1/conversations': { body: { conversations: [started] } } })
  const { factory } = fakeStreams()
  render(<Page streams={factory} />)
  const row = await within(screen.getByRole('region', { name: 'Conversations' })).findByRole('listitem')
  expect(within(row).getByText('App')).toBeTruthy()
})

test('marks only the conversations the server started, by what started them', async () => {
  const routine = { ...conversation(4, 'Weekly'), origin: { kind: 'routine' as const, routine_id: 9 } }
  fakeFetch({
    'GET /api/workspaces/1/conversations': { body: { conversations: [routine, conversation(5, 'Mine')] } },
  })
  const { factory } = fakeStreams()
  render(<Page streams={factory} />)
  const rows = await within(screen.getByRole('region', { name: 'Conversations' })).findAllByRole('listitem')
  expect(rows).toHaveLength(2)
  const weekly = within(screen.getByRole('list', { name: 'Routine runs' }))
  const personal = within(screen.getByRole('list', { name: 'Yours' }))
  expect(weekly.getByText('Weekly')).toBeTruthy()
  expect(weekly.getByText('Routine')).toBeTruthy()
  expect(weekly.queryByText('App')).toBeNull()
  expect(personal.getByText('Mine')).toBeTruthy()
  expect(personal.queryByText('Routine')).toBeNull()
  expect(personal.queryByText('App')).toBeNull()
})

test('a conversation made after the page went (the session ended) is not opened', async () => {
  let answer: () => void = () => {}
  fakeFetch({
    'GET /api/workspaces/1/conversations': { body: { conversations: [] } },
    'POST /api/workspaces/1/conversations': () =>
      new Promise((done) => {
        answer = () => done({ status: 201, body: conversation(7, '') })
      }),
  })
  const { factory } = fakeStreams()
  const { unmount } = render(<Page streams={factory} />)
  fireEvent.click(await screen.findByRole('button', { name: 'New' }))
  unmount()
  window.history.replaceState(null, '', '/')
  await act(async () => answer())
  expect(window.location.pathname).toBe('/')
})

test('a conversation made after the session ended, the page still showing, is not opened', async () => {
  let answer: () => void = () => {}
  fakeFetch({
    'GET /api/workspaces/1/conversations': { body: { conversations: [] } },
    'POST /api/workspaces/1/conversations': () =>
      new Promise((done) => {
        answer = () => done({ status: 201, body: conversation(7, '') })
      }),
  })
  const { factory } = fakeStreams()
  beginSession(1)
  render(<Page streams={factory} />)
  fireEvent.click(await screen.findByRole('button', { name: 'New' }))
  endSession()
  await act(async () => answer())
  expect(window.location.pathname).toBe('/w/1/conversations')
})

test.each(['owner', 'participant'])('a focused chat reports presence only for its owner (%s)', async (role) => {
  window.history.replaceState(null, '', '/w/1/conversations/7')
  const chat = { ...conversation(7, 'Hello'), role }
  const calls = fakeFetch({
    'GET /api/workspaces/1/conversations': { body: { conversations: [chat] } },
    'GET /api/workspaces/1/conversations/7': { body: chat },
    'POST /api/workspaces/1/conversations/7/foreground': { status: 204 },
  })
  const focus = vi.spyOn(document, 'hasFocus').mockReturnValue(true)
  try {
    render(<Page streams={fakeStreams().factory} />)
    await screen.findByRole('heading', { name: 'Hello' })
    fireEvent.focus(window)
    const reports = () => calls.filter((c) => c.method === 'POST' && c.path.endsWith('/foreground'))
    if (role === 'owner') {
      await waitFor(() => expect(reports()[0]?.body).toMatchObject({ visible: true, tab: expect.any(String), seq: 1 }))
    } else {
      expect(reports()).toEqual([])
    }
  } finally {
    focus.mockRestore()
  }
})

test('shows the stream as it comes, and sends a message', async () => {
  window.history.replaceState(null, '', '/w/1/conversations/7')
  const calls = fakeFetch({
    'GET /api/workspaces/1/conversations': { body: { conversations: [conversation(7, 'Hello')] } },
    'GET /api/workspaces/1/conversations/7': { body: conversation(7, 'Hello') },
    'POST /api/workspaces/1/conversations/7/messages': { status: 202, body: { submission_id: 12 } },
  })
  const { sources, factory } = fakeStreams()
  render(<Page streams={factory} />)
  await waitFor(() => expect(sources).toHaveLength(1))
  const es = sources[0]

  act(() => es.open())
  expect(screen.queryByText('Live')).toBeNull()
  act(() => {
    for (const event of stream.slice(0, 6)) es.send(event)
  })
  expect(screen.getByText('Hello there, agent')).toBeTruthy()
  expect(screen.getByText('echo: Hello')).toBeTruthy()
  act(() => es.send(stream[6]))
  expect(screen.getByText('echo: Hello there, agent')).toBeTruthy()
  expect(screen.queryByText('The agent is working…')).toBeNull()

  const box = screen.getByLabelText('Message')
  fireEvent.change(box, { target: { value: '  What next?  ' } })
  fireEvent.keyDown(box, { key: 'Enter' })
  await waitFor(() => expect((box as HTMLTextAreaElement).value).toBe(''))
  const sent = calls.find(isNonPresencePost)
  expect(sent?.path).toBe('/api/workspaces/1/conversations/7/messages')
  expect(sent?.body).toMatchObject({ content: 'What next?' })
  expect(typeof (sent?.body as { request_id?: unknown } | undefined)?.request_id).toBe('string')
})

test('text typed while a message is sending stays', async () => {
  window.history.replaceState(null, '', '/w/1/conversations/7')
  fakeFetch({
    'GET /api/workspaces/1/conversations': { body: { conversations: [conversation(7, 'Hello')] } },
    'GET /api/workspaces/1/conversations/7': { body: conversation(7, 'Hello') },
    'POST /api/workspaces/1/conversations/7/messages': { status: 202, body: { submission_id: 12 } },
  })
  const answered = globalThis.fetch
  let release = () => {}
  const held = new Promise<void>((resolve) => {
    release = resolve
  })
  let posted = () => {}
  const done = new Promise<void>((resolve) => {
    posted = resolve
  })
  vi.stubGlobal('fetch', async (input: RequestInfo | URL, init?: RequestInit) => {
    if (init?.method !== 'POST') return answered(input, init)
    await held
    const res = await answered(input, init)
    posted()
    return res
  })
  render(<Page streams={fakeStreams().factory} />)
  const box = (await screen.findByLabelText('Message')) as HTMLTextAreaElement
  fireEvent.change(box, { target: { value: 'First' } })
  fireEvent.keyDown(box, { key: 'Enter' })
  fireEvent.change(box, { target: { value: 'Second, typed meanwhile' } })
  await act(async () => {
    release()
    await done
  })
  await act(async () => {})
  expect(box.value).toBe('Second, typed meanwhile')
})

test('an archived conversation cannot be sent to', async () => {
  window.history.replaceState(null, '', '/w/1/conversations/7')
  fakeFetch({
    'GET /api/workspaces/1/conversations': { body: { conversations: [] } },
    'GET /api/workspaces/1/conversations/7': {
      body: { ...conversation(7, 'Old'), archived_at: '2026-11-18T11:00:00.000Z' },
    },
  })
  render(<Page streams={fakeStreams().factory} />)
  expect(
    await screen.findByText(
      'This conversation is archived: it is out of the main list and nothing can be added. Unarchive it to write in it again.',
    ),
  ).toBeTruthy()
  expect((screen.getByLabelText('Message') as HTMLTextAreaElement).disabled).toBe(true)
})

test('the empty conversation list explains how to start a conversation', async () => {
  window.history.replaceState(null, '', '/w/1/conversations')
  fakeFetch({
    'GET /api/workspaces/1/conversations': { body: { conversations: [] } },
    'GET /api/workspaces/1/models': { body: { providers: [], default: null } },
  })
  render(<Page streams={fakeStreams().factory} />)
  expect(await screen.findByRole('heading', { name: 'Ask the agent' })).toBeTruthy()
  expect(screen.queryByText('No conversations yet.')).toBeNull()
  expect(await screen.findByText(/Ask a workspace admin to connect one/)).toBeTruthy()
  expect(screen.queryByRole('button', { name: 'New conversation' })).toBeNull()
  expect(screen.getAllByRole('button', { name: 'New' })).toHaveLength(1)
  expect(screen.getByLabelText('Message')).toBeTruthy()
  expect(screen.queryByRole('link', { name: 'Build an app' })).toBeNull()
})

const settle = () => act(async () => {})

test('the stream starts again after a refusal or ops that do not fit', async () => {
  vi.useFakeTimers()
  const { sources, factory } = fakeStreams()
  const { result, unmount } = renderHook(() => useConversationStream('/events', factory, async () => false))

  act(() => sources[0].send({ type: 'ops', ops: [['s', ['x'], 1]] }))
  expect(result.current.view).toBeNull()

  act(() => sources[0].send({ type: 'value', value: { entries: [] } }))
  expect(result.current.view).toEqual({ entries: [] })

  act(() => sources[0].send({ type: 'ops', ops: [['s', ['entries', 5, 'text'], 'x']] }))
  expect(sources[0].closed).toBe(true)
  expect(result.current.status).toBe('reconnecting')
  act(() => vi.advanceTimersByTime(RETRY_MS))
  expect(sources).toHaveLength(2)

  act(() => sources[1].fail(false))
  act(() => vi.advanceTimersByTime(RETRY_MS))
  expect(sources).toHaveLength(2)
  act(() => sources[1].fail(true))
  await settle()
  act(() => vi.advanceTimersByTime(RETRY_MS))
  expect(sources).toHaveLength(3)

  unmount()
  expect(sources[2].closed).toBe(true)
})

test('refusals in a row wait longer each time, and a gone conversation stops it', async () => {
  vi.useFakeTimers()
  const { sources, factory } = fakeStreams()
  let gone = false
  const probed: string[] = []
  const probe = async (url: string) => {
    probed.push(url)
    return gone
  }
  const { result } = renderHook(() => useConversationStream('/api/workspaces/1/conversations/7/events', factory, probe))

  let wait = RETRY_MS
  for (let i = 0; i < 6; i++) {
    act(() => sources[i].fail(true))
    await settle()
    act(() => vi.advanceTimersByTime(wait - 1))
    expect(sources).toHaveLength(i + 1)
    act(() => vi.advanceTimersByTime(1))
    expect(sources).toHaveLength(i + 2)
    wait = Math.min(wait * 2, RETRY_MAX_MS)
  }
  expect(probed[0]).toBe('/api/workspaces/1/conversations/7')

  act(() => sources[6].send({ type: 'value', value: { entries: [] } }))
  act(() => sources[6].fail(true))
  await settle()
  act(() => vi.advanceTimersByTime(RETRY_MS))
  expect(sources).toHaveLength(8)

  gone = true
  act(() => sources[7].fail(true))
  await settle()
  expect(result.current.status).toBe('gone')
  act(() => vi.advanceTimersByTime(RETRY_MAX_MS * 2))
  expect(sources).toHaveLength(8)
})

test('an expired session stops the stream and goes back to login', async () => {
  vi.useFakeTimers()
  fakeFetch({ 'GET /api/workspaces/1/conversations/7': { status: 401, body: { error: 'log in' } } })
  const lost = vi.fn()
  window.addEventListener(SESSION_LOST, lost)
  const { sources, factory } = fakeStreams()
  const { result } = renderHook(() => useConversationStream('/api/workspaces/1/conversations/7/events', factory))
  act(() => sources[0].fail(true))
  await settle()
  expect(result.current.status).toBe('gone')
  expect(lost).toHaveBeenCalled()
  act(() => vi.advanceTimersByTime(RETRY_MAX_MS * 2))
  expect(sources).toHaveLength(1)
  window.removeEventListener(SESSION_LOST, lost)
})

test('the transcript follows new text only while the reader is at the bottom', async () => {
  window.history.replaceState(null, '', '/w/1/conversations/7')
  fakeFetch({
    'GET /api/workspaces/1/conversations': { body: { conversations: [conversation(7, 'Hello')] } },
    'GET /api/workspaces/1/conversations/7': { body: conversation(7, 'Hello') },
  })
  const { sources, factory } = fakeStreams()
  render(<Page streams={factory} />)
  await waitFor(() => expect(sources).toHaveLength(1))
  const el = screen.getByLabelText('Conversation').querySelector('.ui-chat-transcript') as HTMLDivElement
  Object.defineProperty(el, 'scrollHeight', { configurable: true, get: () => 1000 })
  Object.defineProperty(el, 'clientHeight', { configurable: true, get: () => 200 })
  act(() => {
    for (const event of stream.slice(0, 5)) sources[0].send(event)
  })
  expect(el.scrollTop).toBe(1000)

  el.scrollTop = 100
  fireEvent.scroll(el)
  act(() => sources[0].send(stream[5]))
  expect(el.scrollTop).toBe(100)

  el.scrollTop = 800
  fireEvent.scroll(el)
  act(() => sources[0].send(stream[6]))
  expect(el.scrollTop).toBe(1000)
})

test('ops that keep not fitting are backed off too, even after fresh views', () => {
  vi.useFakeTimers()
  const { sources, factory } = fakeStreams()
  renderHook(() => useConversationStream('/events', factory, async () => false))
  let wait = RETRY_MS
  for (let i = 0; i < 6; i++) {
    act(() => sources[i].send({ type: 'value', value: { entries: [] } }))
    act(() => sources[i].send({ type: 'ops', ops: [['s', ['entries', 5, 'text'], 'x']] }))
    act(() => vi.advanceTimersByTime(wait - 1))
    expect(sources).toHaveLength(i + 1)
    act(() => vi.advanceTimersByTime(1))
    expect(sources).toHaveLength(i + 2)
    wait = Math.min(wait * 2, RETRY_MAX_MS)
  }
})

test('a refused connection is handled once, however many errors it fires', async () => {
  vi.useFakeTimers()
  const { sources, factory } = fakeStreams()
  const probe = vi.fn(async () => false)
  renderHook(() => useConversationStream('/events', factory, probe))
  act(() => {
    sources[0].fail(true)
    sources[0].fail(true)
  })
  await settle()
  expect(probe).toHaveBeenCalledTimes(1)
  act(() => vi.advanceTimersByTime(RETRY_MS))
  expect(sources).toHaveLength(2)
})

test('screen readers hear the agent start and reply, not each streamed word', async () => {
  window.history.replaceState(null, '', '/w/1/conversations/7')
  fakeFetch({
    'GET /api/workspaces/1/conversations': { body: { conversations: [conversation(7, 'Hello')] } },
    'GET /api/workspaces/1/conversations/7': { body: conversation(7, 'Hello') },
  })
  const { sources, factory } = fakeStreams()
  render(<Page streams={factory} />)
  await waitFor(() => expect(sources).toHaveLength(1))
  const transcript = screen.getByLabelText('Conversation').querySelector('.ui-chat-transcript') as HTMLElement
  expect(transcript.getAttribute('aria-live')).toBeNull()
  act(() => {
    for (const event of stream) sources[0].send(event)
  })
  expect(said()).toEqual(['The agent replied.'])
})

const entry = (id: number, role: 'user' | 'assistant', text: string) => ({
  id,
  kind: role === 'user' ? 'pi.user' : 'pi.assistant',
  model: [{ role, content: role === 'user' ? text : [{ type: 'text', text }] }],
})
const viewOf = (entries: ReturnType<typeof entry>[], extra: Record<string, unknown> = {}) => ({
  type: 'value',
  value: { entries, docs: { 'pi.live': {} }, ...extra },
})

async function openWith(routes: Parameters<typeof fakeFetch>[0], view = viewOf([])) {
  window.history.replaceState(null, '', '/w/1/conversations/7')
  const calls = fakeFetch({
    'GET /api/workspaces/1/conversations': { body: { conversations: [conversation(7, 'Hello')] } },
    'GET /api/workspaces/1/conversations/7': { body: conversation(7, 'Hello') },
    ...routes,
  })
  const { sources, factory } = fakeStreams()
  render(<Page streams={factory} />)
  await waitFor(() => expect(sources).toHaveLength(1))
  act(() => {
    sources[0].open()
    sources[0].send(view)
  })
  return { calls, es: sources[0] }
}

test('the agent’s replies are Markdown, without HTML or unsafe links; the user’s text is as typed', async () => {
  await openWith(
    {},
    viewOf([
      entry(1, 'user', 'Make **this** <b>bold</b>'),
      entry(
        2,
        'assistant',
        'Done: **bold**, [docs](https://example.com) <img src=x onerror="alert(1)"> [run](javascript:alert(1)) <script>alert(1)</script>',
      ),
    ]),
  )
  const [mine, reply] = screen.getAllByRole('article')
  expect(mine.querySelector('strong, b')).toBeNull()
  expect(mine.textContent).toContain('Make **this** <b>bold</b>')
  expect(reply.querySelector('strong')?.textContent).toBe('bold')
  expect(reply.querySelector('img, script, [onerror]')).toBeNull()
  expect(reply.textContent).toContain('<img src=x onerror="alert(1)">')
  const links = [...reply.querySelectorAll('a')]
  expect(links.map((a) => [a.textContent, a.getAttribute('href'), a.getAttribute('rel')])).toEqual([
    ['docs', 'https://example.com', 'noopener noreferrer'],
  ])
  expect(reply.textContent).toContain('run')
})

test('renames and archives the conversation', async () => {
  let current = conversation(7, 'Hello')
  const { calls } = await openWith({
    'GET /api/workspaces/1/conversations/7': () => ({ body: current }),
    'PATCH /api/workspaces/1/conversations/7': (call) => {
      const body = call.body as { title?: string; archived?: boolean }
      current = {
        ...current,
        ...(body.title !== undefined ? { title: body.title } : {}),
        ...(body.archived !== undefined ? { archived_at: body.archived ? '2026-11-18T11:00:00.000Z' : null } : {}),
      } as typeof current
      return { body: current }
    },
  })
  const pane = screen.getByLabelText('Conversation')
  fireEvent.click(await screen.findByRole('button', { name: 'Hello' }))
  const field = screen.getByLabelText('Title') as HTMLInputElement
  expect(field.value).toBe('Hello')
  fireEvent.change(field, { target: { value: 'Launch plan' } })
  fireEvent.click(screen.getByRole('button', { name: 'Save' }))
  await waitFor(() => expect(pane.querySelector('h2')?.textContent).toBe('Launch plan'))
  expect(calls.filter((c) => c.method === 'PATCH').map((c) => c.body)).toEqual([{ title: 'Launch plan' }])

  const titleButton = () => screen.getByRole('button', { name: 'Launch plan' })
  fireEvent.click(titleButton())
  fireEvent.keyDown(screen.getByLabelText('Title'), { key: 'Escape' })
  expect(screen.queryByLabelText('Title')).toBeNull()
  await waitFor(() => expect(document.activeElement).toBe(titleButton()))
  fireEvent.click(titleButton())
  fireEvent.click(screen.getByRole('button', { name: 'Cancel' }))
  expect(screen.queryByLabelText('Title')).toBeNull()
  await waitFor(() => expect(document.activeElement).toBe(titleButton()))
  expect(calls.filter((c) => c.method === 'PATCH')).toHaveLength(1)

  const menu = async (name: string) => {
    fireEvent.click(within(pane).getByRole('button', { name: 'More actions' }))
    fireEvent.click(await screen.findByRole('menuitem', { name }))
  }
  await menu('Archive')
  expect(
    await screen.findByText(
      'This conversation is archived: it is out of the main list and nothing can be added. Unarchive it to write in it again.',
    ),
  ).toBeTruthy()
  expect((screen.getByLabelText('Message') as HTMLTextAreaElement).disabled).toBe(true)
  await menu('Unarchive')
  await waitFor(() => expect((screen.getByLabelText('Message') as HTMLTextAreaElement).disabled).toBe(false))
  expect(calls.filter((c) => c.method === 'PATCH').map((c) => c.body)).toEqual([
    { title: 'Launch plan' },
    { archived: true },
    { archived: false },
  ])
})

test('the list shows the archived conversations on request', async () => {
  const calls = fakeFetch({
    'GET /api/workspaces/1/conversations': { body: { conversations: [conversation(3, 'Plans')] } },
    'GET /api/workspaces/1/conversations?archived=true': { body: { conversations: [conversation(4, 'Old plans')] } },
  })
  render(<Page streams={fakeStreams().factory} />)
  expect(await screen.findByRole('link', { name: /Plans/ })).toBeTruthy()
  const toggle = screen.getByRole('radio', { name: 'Archived' }) as HTMLInputElement
  expect(toggle.checked).toBe(false)
  fireEvent.click(toggle)
  expect(await screen.findByRole('link', { name: /Old plans/ })).toBeTruthy()
  expect(toggle.checked).toBe(true)
  expect(screen.getByRole('heading', { level: 2, name: 'Archived' })).toBeTruthy()
  expect(calls.at(-1)?.path).toBe('/api/workspaces/1/conversations?archived=true')
})

test('shared and archived filters can be used together and independently', async () => {
  const calls = fakeFetch({
    'GET /api/workspaces/1/conversations': { body: { conversations: [] } },
    'GET /api/workspaces/1/conversations?shared=true': { body: { conversations: [] } },
    'GET /api/workspaces/1/conversations?archived=true&shared=true': { body: { conversations: [] } },
    'GET /api/workspaces/1/conversations?archived=true': { body: { conversations: [] } },
  })
  render(<Page streams={fakeStreams().factory} />)
  const shared = screen.getByRole('radio', { name: 'Shared with me' }) as HTMLInputElement
  const archived = screen.getByRole('radio', { name: 'Archived' }) as HTMLInputElement
  expect(screen.queryByRole('button', { name: 'Shared archive' })).toBeNull()
  expect(screen.queryByRole('heading', { level: 2, name: /Shared|Archived/ })).toBeNull()
  fireEvent.click(shared)
  await waitFor(() => expect(calls.at(-1)?.path).toBe('/api/workspaces/1/conversations?shared=true'))
  const alsoArchived = screen.getByRole('button', { name: 'Shared archive' })
  expect(alsoArchived.getAttribute('aria-pressed')).toBe('false')
  fireEvent.click(alsoArchived)
  expect((await screen.findByRole('heading', { level: 2 })).textContent).toBe('Shared with me, archived')
  await waitFor(() => expect(calls.at(-1)?.path).toBe('/api/workspaces/1/conversations?archived=true&shared=true'))
  expect(shared.checked).toBe(true)
  expect(alsoArchived.getAttribute('aria-pressed')).toBe('true')
  fireEvent.click(alsoArchived)
  await waitFor(() => expect(calls.at(-1)?.path).toBe('/api/workspaces/1/conversations?shared=true'))
  fireEvent.click(archived)
  await waitFor(() => expect(calls.at(-1)?.path).toBe('/api/workspaces/1/conversations?archived=true'))
  expect(archived.checked).toBe(true)
  expect(shared.checked).toBe(false)
  expect(screen.queryByRole('button', { name: 'Shared archive' })).toBeNull()
  fireEvent.click(screen.getByRole('radio', { name: 'Mine' }))
  await waitFor(() => expect(calls.at(-1)?.path).toBe('/api/workspaces/1/conversations'))
  expect(screen.queryByRole('heading', { level: 2, name: /Shared|Archived/ })).toBeNull()
})

test('the model is chosen among the providers the user may use', async () => {
  const { calls } = await openWith({
    'GET /api/workspaces/1/models': {
      body: {
        providers: [
          { provider: 'script', name: 'Scripted', scope: 'instance', models: [{ id: 'script-1', name: 'Scripted' }] },
          { provider: 'u2-home', name: 'My Ollama', scope: 'user', models: [{ id: 'llama', name: 'Llama' }] },
        ],
      },
    },
    'GET /api/workspaces/1/conversations/7/model': { body: { provider: 'script', model_id: 'script-1' } },
    'PUT /api/workspaces/1/conversations/7/model': (call) => ({ body: call.body }),
  })
  const picker = await modelPicker(PICKER)
  expect(picker.value).toBe(modelKey('script', 'script-1'))
  fireEvent.click(picker.chip)
  const list = document.getElementById(picker.chip.getAttribute('aria-controls') ?? '') as HTMLElement
  expect(
    within(list)
      .getAllByRole('menuitemradio')
      .map((o) => o.textContent),
  ).toEqual(['Scripted', 'Llama'])
  fireEvent.keyDown(list, { key: 'Escape' })
  await picker.choose(modelKey('u2-home', 'llama'))
  await waitFor(() => expect(calls.some((c) => c.method === 'PUT')).toBe(true))
  expect(calls.find((c) => c.method === 'PUT')?.body).toEqual({ provider: 'u2-home', model_id: 'llama' })
  await waitFor(() => expect(picker.value).toBe(modelKey('u2-home', 'llama')))
  expect(picker.disabled).toBe(false)
})

test('a model the user may no longer use shows as such, and a refused choice goes back', async () => {
  await openWith({
    'GET /api/workspaces/1/models': {
      body: {
        providers: [
          { provider: 'script', name: 'Scripted', scope: 'instance', models: [{ id: 'script-1', name: 'Scripted' }] },
        ],
      },
    },
    'GET /api/workspaces/1/conversations/7/model': { body: { provider: 'gone', model_id: 'old' } },
    'PUT /api/workspaces/1/conversations/7/model': {
      status: 400,
      body: { error: 'unknown model', code: 'model_unknown' },
    },
  })
  const picker = await modelPicker(PICKER)
  expect(picker.value).toBe('old (gone, not available)')
  await picker.choose(modelKey('script', 'script-1'))
  expect(await screen.findByText('That model isn’t available to you.')).toBeTruthy()
  expect(picker.value).toBe('old (gone, not available)')
})

test('while the agent works, a message steers it and Stop stops it', async () => {
  const { calls, es } = await openWith(
    {
      'POST /api/workspaces/1/conversations/7/messages': { status: 202, body: { submission_id: 12 } },
      'POST /api/workspaces/1/conversations/7/stop': { status: 204 },
    },
    viewOf([entry(1, 'user', 'Write a long essay')], { docs: { 'pi.live': { run: { taskId: 3 } } } }),
  )
  const box = screen.getByLabelText('Message')
  fireEvent.change(box, { target: { value: 'Shorter, please' } })
  fireEvent.keyDown(box, { key: 'Enter' })
  await waitFor(() => expect(calls.some((c) => c.path.endsWith('/messages'))).toBe(true))
  expect(calls.find((c) => c.path.endsWith('/messages'))?.body).toMatchObject({
    content: 'Shorter, please',
    when_busy: 'steer',
  })

  fireEvent.click(screen.getByRole('button', { name: 'Stop' }))
  await waitFor(() => expect(calls.some((c) => c.method === 'POST' && c.path.endsWith('/stop'))).toBe(true))

  act(() => es.send(viewOf([entry(1, 'user', 'Write a long essay')])))
  expect(screen.queryByRole('button', { name: 'Stop' })).toBeNull()
  fireEvent.change(box, { target: { value: 'Next' } })
  fireEvent.click(screen.getByRole('button', { name: 'Send' }))
  await waitFor(() => expect(calls.filter((c) => c.path.endsWith('/messages'))).toHaveLength(2))
  expect(calls.filter((c) => c.path.endsWith('/messages'))[1].body).not.toHaveProperty('when_busy')
})

test('while the agent works the box keeps its shape: Send is one menu with both ways to send, each explained', async () => {
  const { calls } = await openWith(
    { 'POST /api/workspaces/1/conversations/7/messages': { status: 202, body: { submission_id: 13 } } },
    viewOf([entry(1, 'user', 'Write a long essay')], { docs: { 'pi.live': { run: { taskId: 3 } } } }),
  )
  const box = screen.getByLabelText('Message')
  expect(document.querySelector('.ui-chat-composer-hint')?.textContent ?? '').not.toMatch(/Send now/)
  expect(screen.queryByRole('button', { name: 'Send when done' })).toBeNull()
  const described = (box.getAttribute('aria-describedby') ?? '').split(' ').map((id) => document.getElementById(id))
  expect(described.map((el) => el?.textContent).join(' ')).toContain('Send when done waits for it to finish')

  fireEvent.change(box, { target: { value: 'After you finish' } })
  fireEvent.click(screen.getByRole('button', { name: 'Send' }))
  const items = await screen.findAllByRole('menuitem')
  expect(items.map((item) => item.textContent)).toEqual([
    'Send nowThe agent takes it in at its next step',
    'Send when doneWaits until the agent has finished its reply',
  ])
  fireEvent.click(items[1])
  await waitFor(() => expect(calls.some((c) => c.path.endsWith('/messages'))).toBe(true))
  expect(calls.find((c) => c.path.endsWith('/messages'))?.body).toMatchObject({
    content: 'After you finish',
    when_busy: 'follow_up',
  })
})

test('earlier messages go in above what the reader is looking at, which stays where it is', async () => {
  await openWith(
    {
      'GET /api/workspaces/1/conversations/7/entries?before=8': {
        body: { entries: [entry(5, 'user', 'Older question'), entry(6, 'assistant', 'Older answer')] },
      },
    },
    viewOf([entry(8, 'user', 'Newer question'), entry(9, 'assistant', 'Newer answer')], { before: 7 }),
  )
  const el = screen.getByLabelText('Conversation').querySelector('.ui-chat-transcript') as HTMLDivElement
  let height = 1000
  Object.defineProperty(el, 'scrollHeight', { configurable: true, get: () => height })
  Object.defineProperty(el, 'clientHeight', { configurable: true, get: () => 200 })
  el.scrollTop = 150
  fireEvent.scroll(el)
  fireEvent.click(screen.getByRole('button', { name: 'Load earlier messages' }))
  height = 1600
  await screen.findByText('Older question')
  expect(el.scrollTop).toBe(750)
})

test('earlier messages load from before the stream, and stay as the stream moves on', async () => {
  const { calls, es } = await openWith(
    {
      'GET /api/workspaces/1/conversations/7/entries?before=8': {
        body: { entries: [entry(5, 'user', 'Older question'), entry(6, 'assistant', 'Older answer')], before: 3 },
      },
      'GET /api/workspaces/1/conversations/7/entries?before=5': {
        body: { entries: [entry(2, 'user', 'The first question')] },
      },
    },
    viewOf([entry(8, 'user', 'Newer question'), entry(9, 'assistant', 'Newer answer')], { before: 7 }),
  )
  const texts = () => screen.getAllByRole('article').map((a) => a.textContent?.replace(/^(You|Agent):/, ''))
  expect(texts()).toEqual(['Newer question', 'Newer answer'])

  fireEvent.click(screen.getByRole('button', { name: 'Load earlier messages' }))
  await waitFor(() => expect(texts()).toEqual(['Older question', 'Older answer', 'Newer question', 'Newer answer']))

  act(() => es.send(viewOf([entry(9, 'assistant', 'Newer answer'), entry(10, 'user', 'Newest')], { before: 8 })))
  expect(texts()).toEqual(['Older question', 'Older answer', 'Newer question', 'Newer answer', 'Newest'])

  fireEvent.click(screen.getByRole('button', { name: 'Load earlier messages' }))
  await waitFor(() => expect(texts()[0]).toBe('The first question'))
  expect(screen.queryByRole('button', { name: 'Load earlier messages' })).toBeNull()
  expect(calls.filter((c) => c.path.includes('/entries?before=')).map((c) => c.path)).toEqual([
    '/api/workspaces/1/conversations/7/entries?before=8',
    '/api/workspaces/1/conversations/7/entries?before=5',
  ])
})

test('a page that fails to load says so, and can be tried again', async () => {
  await openWith(
    {
      'GET /api/workspaces/1/conversations/7/entries?before=8': {
        status: 503,
        body: { error: 'the agent runtime is off' },
      },
    },
    viewOf([entry(8, 'user', 'Newer question')], { before: 7 }),
  )
  fireEvent.click(screen.getByRole('button', { name: 'Load earlier messages' }))
  expect((await screen.findByRole('alert')).textContent).toContain('the service is unavailable')
  expect((screen.getByRole('button', { name: 'Load earlier messages' }) as HTMLButtonElement).disabled).toBe(false)
})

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
const savedApp = (over: Record<string, unknown> = {}) => ({
  id: 1,
  space_id: 2,
  name: 'Expenses',
  archived_at: null,
  version: 1,
  rows: 1,
  access: everything,
  live: {
    number: 1,
    definition_version: 1,
    requires: ['component.Text'],
    published_at: '2026-11-18T10:00:00.000Z',
    published_by: null,
    live: true,
  },
  unpublished_changes: false,
  draft: { definition_version: 1, requires: ['component.Text'] },
  ...over,
})

function toolEntries(id: number, name: string, result: { text: string; isError?: boolean }, args: unknown = {}) {
  return [
    {
      id,
      kind: 'pi.assistant',
      model: [{ role: 'assistant', content: [{ type: 'toolCall', id: `c${id}`, name, arguments: args }] }],
    },
    {
      id: id + 1,
      kind: 'pi.tool',
      model: [
        {
          role: 'toolResult',
          toolCallId: `c${id}`,
          toolName: name,
          content: [{ type: 'text', text: result.text }],
          isError: result.isError ?? false,
        },
      ],
    },
  ]
}

async function showEntries(entries: unknown[], routes: Record<string, Parameters<typeof fakeFetch>[0][string]>) {
  window.history.replaceState(null, '', '/w/1/conversations/7')
  const calls = fakeFetch({
    'GET /api/workspaces/1/conversations': { body: { conversations: [conversation(7, 'Apps')] } },
    'GET /api/workspaces/1/conversations/7': { body: conversation(7, 'Apps') },
    ...routes,
  })
  const { sources, factory } = fakeStreams()
  render(<Page streams={factory} />)
  await waitFor(() => expect(sources).toHaveLength(1))
  act(() => {
    sources[0].open()
    sources[0].send({ type: 'value', value: { entries } })
  })
  return calls
}

const appCalls = (calls: Call[]) => calls.filter((c) => c.path.includes('/apps'))

test('a saved app’s screen shows in the conversation, as the server has it', async () => {
  const args = {
    space_id: 2,
    name: 'Expenses',
    definition: { components: [{ id: 'root', component: 'Text', text: 'From the arguments' }] },
  }
  const calls = await showEntries(toolEntries(1, 'create_app', { text: JSON.stringify(savedApp()) }, args), {
    'GET /api/workspaces/1/spaces/2/apps/1': { body: savedApp() },
    'GET /api/workspaces/1/spaces/2/apps/1/surface?release=1': { body: surface },
  })

  await screen.findByText('Expense tracker')
  const app = screen.getByRole('region', { name: 'Expenses' })
  await within(app).findByText('Expense tracker')
  await within(app).findByText('Coffee')
  await screen.findByText('Live, version 1')
  expect(screen.getByText(wholeText('Create an app'))).toBeTruthy()
  expect(screen.queryByText('From the arguments')).toBeNull()
  expect(appCalls(calls).map((c) => c.path)).toEqual([
    '/api/workspaces/1/spaces/2/apps/1',
    '/api/workspaces/1/spaces/2/apps/1/surface?release=1',
  ])
})

test('a live embed stays labelled Live and its buttons still act on the app’s real rows', async () => {
  const calls = await showEntries(toolEntries(1, 'update_app', { text: JSON.stringify(savedApp({ version: 2 })) }), {
    'GET /api/workspaces/1/spaces/2/apps/1': { body: savedApp({ version: 2 }) },
    'GET /api/workspaces/1/spaces/2/apps/1/surface?release=1': { body: surface },
    'POST /api/workspaces/1/spaces/2/apps/1/actions': { body: afterAdd },
  })
  await screen.findByText('Live, version 1')
  await screen.findByText('Coffee')
  fireEvent.click(await screen.findByRole('button', { name: 'Delete' }))
  expect(appCalls(calls).some((c) => c.method === 'POST')).toBe(false)
  await confirmDelete()
  await waitFor(() => expect(appCalls(calls).some((c) => c.method === 'POST')).toBe(true))
  const posted = appCalls(calls).filter((c) => c.method === 'POST')
  expect(posted.map((c) => c.path)).toEqual(['/api/workspaces/1/spaces/2/apps/1/actions'])
  expect(posted[0].body).toMatchObject({ name: 'delete_expense', release: 1 })
})

test('the open link opens the app on the Apps page', async () => {
  await showEntries(toolEntries(1, 'update_app', { text: JSON.stringify(savedApp({ version: 2 })) }), {
    'GET /api/workspaces/1/spaces/2/apps/1': { body: savedApp({ version: 2 }) },
    'GET /api/workspaces/1/spaces/2/apps/1/surface?release=1': { body: surface },
  })
  const open = await screen.findByRole('link', { name: 'Open Expenses in Apps' })
  expect(open.getAttribute('href')).toBe('/w/1/apps/2-1')
  fireEvent.click(open)
  await waitFor(() => expect(window.location.pathname).toBe('/w/1/apps/2-1'))
})

test('the agent changed the app: the conversation shows the live release, and the draft only on request', async () => {
  const calls = await showEntries(toolEntries(1, 'update_app', { text: JSON.stringify(savedApp({ version: 2 })) }), {
    'GET /api/workspaces/1/spaces/2/apps/1': { body: savedApp({ version: 2, unpublished_changes: true }) },
    'GET /api/workspaces/1/spaces/2/apps/1/surface?release=1': { body: surface },
    'POST /api/workspaces/1/spaces/2/apps/1/preview': { body: { messages: surface, rows: [] } },
  })
  await screen.findByText('Live, version 1')
  await screen.findByText(/It has changes that aren’t published yet/)
  expect(appCalls(calls).some((c) => c.path.endsWith('/preview'))).toBe(false)
  fireEvent.click(await screen.findByRole('button', { name: 'Preview the draft' }))
  await screen.findByText('Preview on sample data')
  await waitFor(() => expect(appCalls(calls).some((c) => c.path.endsWith('/preview'))).toBe(true))
})

test('a new app the agent made is a draft preview for its builders and a note for the rest', async () => {
  const fresh = { live: null, unpublished_changes: true }
  await showEntries(toolEntries(1, 'create_app', { text: JSON.stringify(savedApp(fresh)) }), {
    'GET /api/workspaces/1/spaces/2/apps/1': { body: savedApp(fresh) },
    'POST /api/workspaces/1/spaces/2/apps/1/preview': { body: { messages: surface, rows: [] } },
  })
  await screen.findByText('Preview on sample data')
  await screen.findByText('Coffee')
  cleanup()

  const user = { ...everything, design: false, publish: false, manage_roles: false }
  await showEntries(toolEntries(1, 'create_app', { text: JSON.stringify(savedApp(fresh)) }), {
    'GET /api/workspaces/1/spaces/2/apps/1': { body: savedApp({ ...fresh, access: user, draft: undefined }) },
  })
  await screen.findByText(/This app isn’t published yet/)
})

test('a refused or failed app tool call shows no app', async () => {
  const calls = await showEntries(
    [
      ...toolEntries(1, 'create_app', { text: 'error: the definition has no root component', isError: true }),
      ...toolEntries(3, 'update_app', {
        text: 'the server is unreachable right now: try again shortly',
        isError: true,
      }),
      ...toolEntries(5, 'create_app', { text: JSON.stringify(savedApp()), isError: true }),
    ],
    {},
  )
  await screen.findByText(wholeText('Edit an app'))
  expect(screen.getAllByText(wholeText('Create an app'))).toHaveLength(2)
  expect(screen.queryByRole('link', { name: /Open/ })).toBeNull()
  expect(screen.queryByText('Loading…')).toBeNull()
  expect(appCalls(calls)).toEqual([])
})

test('an app the user cannot read, or that was taken offline, is a note', async () => {
  const calls = await showEntries(
    [
      ...toolEntries(1, 'create_app', { text: JSON.stringify(savedApp({ id: 1, space_id: 2 })) }),
      ...toolEntries(3, 'create_app', { text: JSON.stringify(savedApp({ id: 5, space_id: 2, name: 'Old' })) }),
    ],
    {
      'GET /api/workspaces/1/spaces/2/apps/1': { status: 404, body: { error: 'not found' } },
      'GET /api/workspaces/1/spaces/2/apps/5': {
        body: savedApp({ id: 5, name: 'Old', archived_at: '2026-11-18T12:00:00.000Z' }),
      },
    },
  )
  expect(await screen.findByText(/This app isn’t available/)).toBeTruthy()
  expect(await screen.findByText('Old is switched off on the server.')).toBeTruthy()
  expect(await screen.findByRole('link', { name: 'Open Old in Apps' })).toBeTruthy()
  expect(appCalls(calls).filter((c) => c.path.includes('/surface'))).toEqual([])
  expect(screen.queryByRole('link', { name: 'Open the app in Apps' })).toBeNull()
})

test('each app shows once, at its latest save, and older apps only link', async () => {
  const entries = [1, 2, 3, 4].flatMap((id) =>
    toolEntries(id * 10, 'create_app', { text: JSON.stringify(savedApp({ id, name: `App ${id}` })) }),
  )
  entries.push(
    ...toolEntries(50, 'update_app', { text: JSON.stringify(savedApp({ id: 4, name: 'App 4', version: 2 })) }),
  )
  const routes: Record<string, { body: unknown }> = {}
  for (const id of [1, 2, 3, 4]) {
    routes[`GET /api/workspaces/1/spaces/2/apps/${id}`] = { body: savedApp({ id, name: `App ${id}` }) }
    routes[`GET /api/workspaces/1/spaces/2/apps/${id}/surface?release=1`] = { body: [] }
  }
  const calls = await showEntries(entries, routes)

  await screen.findByRole('link', { name: 'Open App 2 in Apps' })
  await screen.findByRole('link', { name: 'Open App 3 in Apps' })
  await screen.findByRole('link', { name: 'Open App 4 in Apps' })
  expect(screen.getAllByRole('link', { name: 'Open the app' }).map((a) => a.getAttribute('href'))).toEqual([
    '/w/1/apps/2-1',
    '/w/1/apps/2-4',
  ])
  expect(
    appCalls(calls)
      .filter((c) => !c.path.includes('/surface'))
      .map((c) => c.path)
      .sort(),
  ).toEqual([
    '/api/workspaces/1/spaces/2/apps/2',
    '/api/workspaces/1/spaces/2/apps/3',
    '/api/workspaces/1/spaces/2/apps/4',
  ])
})

const PICKER: PickerModel[] = [
  { key: modelKey('script', 'script-1'), group: 'Scripted', item: 'Scripted', shown: 'Scripted' },
  { key: modelKey('script', 'script-2'), group: 'Scripted', item: 'Scripted two', shown: 'Scripted two' },
  { key: modelKey('cli-codex', 'default'), group: 'Codex', item: 'Default model', shown: 'Codex: default model' },
  { key: modelKey('u2-home', 'llama'), group: 'My Ollama', item: 'Llama', shown: 'Llama' },
]

const agentCatalog = {
  'GET /api/workspaces/1/models': {
    body: {
      providers: [
        { provider: 'script', name: 'Scripted', scope: 'instance', models: [{ id: 'script-1', name: 'Scripted' }] },
        { provider: 'cli-codex', name: 'Codex', scope: 'cli', models: [{ id: 'default', name: 'Default' }] },
      ],
    },
  },
  'GET /api/workspaces/1/conversations/7/model': { body: { provider: 'script', model_id: 'script-1' } },
  'GET /api/me/cli-accounts': { body: { enabled: true, mode: 'local', accounts: [] } },
}

test('"@" at the start offers the agents, a choice inserts its token, and a send that switched updates the picker', async () => {
  let switched = false
  const { calls } = await openWith({
    ...agentCatalog,
    'GET /api/workspaces/1/conversations/7/model': () => ({
      body: switched ? { provider: 'cli-codex', model_id: 'default' } : { provider: 'script', model_id: 'script-1' },
    }),
    'POST /api/workspaces/1/conversations/7/messages': () => {
      switched = true
      return { status: 202, body: { submission_id: 12, model: { provider: 'script', model_id: 'script-1' } } }
    },
  })
  const box = (await screen.findByLabelText('Message')) as HTMLTextAreaElement
  const select = await modelPicker(PICKER)
  await waitFor(() => expect(select.value).toBe(modelKey('script', 'script-1')))

  fireEvent.change(box, { target: { value: 'ask @' } })
  expect(screen.queryByRole('option', { name: /Codex|Scripted/ })).toBeNull()
  fireEvent.change(box, { target: { value: 'mail a@' } })
  expect(screen.queryByRole('listbox')).toBeNull()
  fireEvent.change(box, { target: { value: '@' } })
  const menu = screen.getByRole('listbox', { name: 'Mention a person, an agent, a document or a conversation' })
  expect(
    within(menu)
      .getAllByRole('option')
      .map((o) => o.textContent),
  ).toEqual(['Codex: default model', 'Scripted', 'Ana'])

  fireEvent.keyDown(box, { key: 'Escape' })
  expect(screen.queryByRole('listbox')).toBeNull()
  fireEvent.change(box, { target: { value: '@cod' } })
  expect(
    within(screen.getByRole('listbox'))
      .getAllByRole('option')
      .map((o) => o.textContent),
  ).toEqual(['Codex: default model'])
  fireEvent.change(box, { target: { value: '@nobody' } })
  expect(screen.queryByRole('listbox')).toBeNull()

  fireEvent.change(box, { target: { value: '@' } })
  fireEvent.keyDown(box, { key: 'ArrowDown' })
  fireEvent.keyDown(box, { key: 'ArrowUp' })
  fireEvent.keyDown(box, { key: 'Enter' })
  expect(box.value).toBe('')
  expect(screen.getByText('@Codex')).toBeTruthy()
  expect(screen.queryByRole('listbox')).toBeNull()
  expect(calls.some(isNonPresencePost)).toBe(false)

  fireEvent.change(box, { target: { value: 'review this' } })
  fireEvent.keyDown(box, { key: 'Enter' })
  await waitFor(() => expect(box.value).toBe(''))
  expect(calls.find(isNonPresencePost)?.body).toMatchObject({
    content: '@[Codex](agent:cli-codex/default) review this',
  })
  await waitFor(() => expect(select.value).toBe(modelKey('cli-codex', 'default')))
})

test('a menu choice by pointer inserts the token too', async () => {
  await openWith({ ...agentCatalog })
  const box = (await screen.findByLabelText('Message')) as HTMLTextAreaElement
  fireEvent.change(box, { target: { value: '@' } })
  fireEvent.click(within(screen.getByRole('listbox')).getByRole('option', { name: 'Scripted' }))
  expect(box.value).toBe('')
  expect(screen.getByText('@Scripted')).toBeTruthy()
  fireEvent.click(screen.getByRole('button', { name: 'Don’t send to Scripted' }))
  expect(screen.queryByText('@Scripted')).toBeNull()
})

test('a leading agent token shows as a chip in the sent message, and a later one stays as typed', async () => {
  await openWith(
    {},
    viewOf([
      entry(1, 'user', '@[Codex](agent:cli-codex/default) review this'),
      entry(2, 'assistant', 'Looking.'),
      entry(3, 'user', 'ask @[Codex](agent:cli-codex/default) again'),
    ]),
  )
  const chip = await screen.findByText('@Codex')
  expect(chip.getAttribute('title')).toBe('This conversation was handed to Codex')
  expect(chip.parentElement?.textContent).toBe('@Codex review this')
  expect(screen.getByText('ask @[Codex](agent:cli-codex/default) again')).toBeTruthy()
})

test('when the model cannot be read back after a switching send, the picker keeps its last model', async () => {
  const answers = [
    { body: { provider: 'script', model_id: 'script-1' } },
    { body: { provider: 'cli-codex', model_id: 'default' } },
    { status: 500, body: { error: 'down' } },
    { body: { provider: 'script', model_id: 'script-1' } },
  ]
  let read = 0
  await openWith({
    ...agentCatalog,
    'GET /api/workspaces/1/conversations/7/model': () => answers[Math.min(read++, answers.length - 1)],
    'POST /api/workspaces/1/conversations/7/messages': {
      status: 202,
      body: { submission_id: 12, model: { provider: 'cli-codex', model_id: 'default' } },
    },
  })
  const box = (await screen.findByLabelText('Message')) as HTMLTextAreaElement
  const select = await modelPicker(PICKER)
  await waitFor(() => expect(select.value).toBe(modelKey('script', 'script-1')))

  fireEvent.change(box, { target: { value: '@[Codex](agent:cli-codex/default) one' } })
  fireEvent.keyDown(box, { key: 'Enter' })
  await waitFor(() => expect(select.value).toBe(modelKey('cli-codex', 'default')))

  fireEvent.change(box, { target: { value: '@[Codex](agent:cli-codex/default) two' } })
  fireEvent.keyDown(box, { key: 'Enter' })
  await waitFor(() => expect(read).toBe(3))
  expect(select.value).toBe(modelKey('cli-codex', 'default'))
})

test('a send with no agent token does not read the model back', async () => {
  const { calls } = await openWith({
    ...agentCatalog,
    'POST /api/workspaces/1/conversations/7/messages': { status: 202, body: { submission_id: 12 } },
  })
  const box = (await screen.findByLabelText('Message')) as HTMLTextAreaElement
  const select = await modelPicker(PICKER)
  await waitFor(() => expect(select.value).toBe(modelKey('script', 'script-1')))
  const reads = () => calls.filter((c) => c.method === 'GET' && c.path.endsWith('/conversations/7/model')).length
  const before = reads()

  fireEvent.change(box, { target: { value: 'no mention here' } })
  fireEvent.keyDown(box, { key: 'Enter' })
  await waitFor(() => expect(box.value).toBe(''))
  await act(async () => {})
  expect(reads()).toBe(before)
})

test('a model read back for a conversation left meanwhile does not reach the next one', async () => {
  let release: () => void = () => {}
  const held = new Promise<void>((resolve) => {
    release = resolve
  })
  let reads = 0
  await openWith({
    ...agentCatalog,
    'GET /api/workspaces/1/conversations/7/model': async () => {
      reads++
      if (reads > 1) await held
      return {
        body: reads > 1 ? { provider: 'cli-codex', model_id: 'default' } : { provider: 'script', model_id: 'script-1' },
      }
    },
    'GET /api/workspaces/1/conversations/8': { body: conversation(8, 'Other') },
    'GET /api/workspaces/1/conversations/8/model': { body: { provider: 'script', model_id: 'script-1' } },
    'POST /api/workspaces/1/conversations/7/messages': {
      status: 202,
      body: { submission_id: 12, model: { provider: 'cli-codex', model_id: 'default' } },
    },
  })
  const box = (await screen.findByLabelText('Message')) as HTMLTextAreaElement
  const select = await modelPicker(PICKER)
  await waitFor(() => expect(select.value).toBe(modelKey('script', 'script-1')))

  fireEvent.change(box, { target: { value: '@[Codex](agent:cli-codex/default) one' } })
  fireEvent.keyDown(box, { key: 'Enter' })
  await waitFor(() => expect(reads).toBe(2))

  act(() => navigate('/w/1/conversations/8'))
  await waitFor(() => expect(window.location.pathname).toBe('/w/1/conversations/8'))
  await act(async () => {
    release()
    await held
  })
  const next = await modelPicker(PICKER)
  await waitFor(() => expect(next.value).toBe(modelKey('script', 'script-1')))
})

const threeModels = {
  ...agentCatalog,
  'GET /api/workspaces/1/models': {
    body: {
      providers: [
        {
          provider: 'script',
          name: 'Scripted',
          scope: 'instance',
          models: [
            { id: 'script-1', name: 'Scripted' },
            { id: 'script-2', name: 'Scripted two' },
          ],
        },
        { provider: 'cli-codex', name: 'Codex', scope: 'cli', models: [{ id: 'default', name: 'Default' }] },
      ],
    },
  },
  'PUT /api/workspaces/1/conversations/7/model': (call: Call) => ({ body: call.body }),
}

test('a send reply that arrives after the person picked another model leaves the picker on their choice', async () => {
  let release: () => void = () => {}
  const held = new Promise<void>((resolve) => {
    release = resolve
  })
  let replied = false
  const { calls } = await openWith({
    ...threeModels,
    'GET /api/workspaces/1/conversations/7/model': () => ({
      body: replied ? { provider: 'cli-codex', model_id: 'default' } : { provider: 'script', model_id: 'script-1' },
    }),
    'POST /api/workspaces/1/conversations/7/messages': async () => {
      await held
      replied = true
      return { status: 202, body: { submission_id: 12, model: { provider: 'cli-codex', model_id: 'default' } } }
    },
  })
  const box = (await screen.findByLabelText('Message')) as HTMLTextAreaElement
  const select = await modelPicker(PICKER)
  await waitFor(() => expect(select.value).toBe(modelKey('script', 'script-1')))

  fireEvent.change(box, { target: { value: '@[Codex](agent:cli-codex/default) one' } })
  fireEvent.keyDown(box, { key: 'Enter' })
  await waitFor(() => expect(calls.some(isNonPresencePost)).toBe(true))
  await select.choose(modelKey('script', 'script-2'))
  await waitFor(() => expect(select.value).toBe(modelKey('script', 'script-2')))
  const reads = () => calls.filter((c) => c.method === 'GET' && c.path.endsWith('/conversations/7/model')).length
  const before = reads()

  await act(async () => {
    release()
    await held
  })
  await waitFor(() => expect(box.value).toBe(''))
  await act(async () => {})
  expect(reads()).toBe(before)
  expect(select.value).toBe(modelKey('script', 'script-2'))
})

test('a failed model read back does not replace a model chosen while it was in flight', async () => {
  let release: () => void = () => {}
  const held = new Promise<void>((resolve) => {
    release = resolve
  })
  let read = 0
  await openWith({
    ...threeModels,
    'GET /api/workspaces/1/conversations/7/model': async () => {
      read++
      if (read === 2) {
        await held
        return { status: 500, body: { error: 'down' } }
      }
      return { body: { provider: 'script', model_id: 'script-1' } }
    },
    'POST /api/workspaces/1/conversations/7/messages': {
      status: 202,
      body: { submission_id: 12, model: { provider: 'cli-codex', model_id: 'default' } },
    },
  })
  const box = (await screen.findByLabelText('Message')) as HTMLTextAreaElement
  const select = await modelPicker(PICKER)
  await waitFor(() => expect(select.value).toBe(modelKey('script', 'script-1')))

  fireEvent.change(box, { target: { value: '@[Codex](agent:cli-codex/default) one' } })
  fireEvent.keyDown(box, { key: 'Enter' })
  await waitFor(() => expect(read).toBe(2))
  await select.choose(modelKey('script', 'script-2'))
  await waitFor(() => expect(select.value).toBe(modelKey('script', 'script-2')))

  await act(async () => {
    release()
    await held
  })
  await act(async () => {})
  expect(select.value).toBe(modelKey('script', 'script-2'))
  expect(read).toBe(2)
})

test('private excerpts label owner rows, while a viewer and a named conversation keep their titles', async () => {
  const mine = { ...conversation(7, ''), excerpt: 'Plan a quiet launch' }
  const named = { ...conversation(8, 'Release'), excerpt: 'must not replace name' }
  const viewer = { ...conversation(9, ''), role: 'viewer', excerpt: 'must not be shown', owner: { id: 2, name: 'Bea' } }
  fakeFetch({ 'GET /api/workspaces/1/conversations': { body: { conversations: [mine, named, viewer] } } })
  render(<Page streams={fakeStreams().factory} />)
  await screen.findByRole('link', { name: 'Plan a quiet launch' })
  expect(screen.getByRole('link', { name: 'Release' })).toBeTruthy()
  expect(screen.queryByText('must not be shown')).toBeNull()
  expect(screen.queryByText('must not replace name')).toBeNull()
  expect(screen.getByRole('button', { name: 'More actions for Plan a quiet launch' })).toBeTruthy()
  expect(screen.getByRole('button', { name: 'More actions for Release' })).toBeTruthy()
  expect(screen.queryByRole('button', { name: /must not be shown/ })).toBeNull()
  expect(screen.queryByRole('button', { name: /^Rename/ })).toBeNull()
  fireEvent.click(screen.getByRole('button', { name: 'More actions for Plan a quiet launch' }))
  expect(await screen.findByRole('menuitem', { name: 'Rename Plan a quiet launch' })).toBeTruthy()
})

function placed() {
  const titles: (string | null)[] = []
  const at: Place = {
    id: 'a',
    path: '/w/1/conversations/7',
    navigate: vi.fn(),
    setTitle: (v) => titles.push(v),
  }
  return { titles, at }
}

test('a pane without the list still names its tab from the open conversation, and the title heading shows it', async () => {
  window.history.replaceState(null, '', '/w/1/conversations/7')
  const calls = fakeFetch({
    'GET /api/workspaces/1/conversations/7': { body: { ...conversation(7, ''), excerpt: 'Plan a quiet launch' } },
  })
  const { titles, at } = placed()
  const route = parseRoute(window.location.pathname)
  render(
    <PlaceContext.Provider value={at}>
      <ConversationsPage
        workspace={1}
        open={route?.item}
        streams={fakeStreams().factory}
        deskNavigation={{ showList: false, openIds: [7], changes: new EventTarget() }}
      />
    </PlaceContext.Provider>,
  )
  await waitFor(() => expect(titles.at(-1)).toBe('Plan a quiet launch'))
  expect(calls.some((c) => c.path === '/api/workspaces/1/conversations')).toBe(false)
  expect(await screen.findByRole('button', { name: 'Plan a quiet launch' })).toBeTruthy()
})

test('a list that leaves out the open conversation does not change its tab title, and a slow detail never shows the dated title first', async () => {
  window.history.replaceState(null, '', '/w/1/conversations/7')
  let release!: () => void
  const held = new Promise<void>((resolve) => {
    release = resolve
  })
  fakeFetch({
    'GET /api/workspaces/1/conversations': {
      body: { conversations: [{ ...conversation(8, ''), excerpt: 'Another' }] },
    },
    'GET /api/workspaces/1/conversations/7': async () => {
      await held
      return { body: { ...conversation(7, ''), excerpt: 'Plan a quiet launch' } }
    },
  })
  const { titles, at } = placed()
  render(
    <PlaceContext.Provider value={at}>
      <Page streams={fakeStreams().factory} />
    </PlaceContext.Provider>,
  )
  await screen.findByRole('link', { name: 'Another' })
  expect(titles.filter((v) => v?.startsWith('Untitled'))).toEqual([])
  await act(async () => release())
  await waitFor(() => expect(titles.at(-1)).toBe('Plan a quiet launch'))
  expect(titles.filter((v) => v?.startsWith('Untitled'))).toEqual([])
})

test('the head has no Rename button: the title edits in place and gets focus back after cancel and save', async () => {
  let current = conversation(7, 'Hello')
  await openWith({
    'GET /api/workspaces/1/conversations/7': () => ({ body: current }),
    'PATCH /api/workspaces/1/conversations/7': (call) => {
      current = { ...current, title: (call.body as { title: string }).title }
      return { body: current }
    },
  })
  const pane = screen.getByLabelText('Conversation')
  await within(pane).findByRole('heading', { name: 'Hello' })
  expect(within(pane).queryByRole('button', { name: 'Rename' })).toBeNull()
  const action = () => within(pane).getByRole('button', { name: 'Hello' })
  fireEvent.click(action())
  fireEvent.click(screen.getByRole('button', { name: 'Cancel' }))
  await waitFor(() => expect(document.activeElement).toBe(action()))
  fireEvent.click(action())
  fireEvent.change(screen.getByLabelText('Title'), { target: { value: 'Launch plan' } })
  fireEvent.click(screen.getByRole('button', { name: 'Save' }))
  await waitFor(() => expect(pane.querySelector('h2')?.textContent).toBe('Launch plan'))
  await waitFor(() => expect(document.activeElement).toBe(within(pane).getByRole('button', { name: 'Launch plan' })))
})

test('the row Rename saves an explicit title', async () => {
  let current = { ...conversation(7, ''), excerpt: 'First question' }
  const calls = fakeFetch({
    'GET /api/workspaces/1/conversations': () => ({ body: { conversations: [current] } }),
    'PATCH /api/workspaces/1/conversations/7': () => {
      current = { ...current, title: 'A name' }
      return { body: current }
    },
  })
  render(<Page streams={fakeStreams().factory} />)
  const more = await screen.findByRole('button', { name: 'More actions for First question' })
  more.focus()
  fireEvent.keyDown(more, { key: 'ArrowDown' })
  const item = await screen.findByRole('menuitem', { name: 'Rename First question' })
  await waitFor(() => expect(document.activeElement).toBe(item))
  fireEvent.click(item)
  fireEvent.change(screen.getByLabelText('Title'), { target: { value: 'A name' } })
  fireEvent.click(screen.getByRole('button', { name: 'Save' }))
  await screen.findByRole('link', { name: 'A name' })
  expect(calls.filter((c) => c.method === 'PATCH').map((c) => c.body)).toEqual([{ title: 'A name' }])
})

test('the row Rename leaves the old name when the field is emptied or cancelled, and sends nothing', async () => {
  const calls = fakeFetch({
    'GET /api/workspaces/1/conversations': { body: { conversations: [conversation(7, 'Plans')] } },
  })
  render(<Page streams={fakeStreams().factory} />)
  const rename = async () => {
    fireEvent.click(await screen.findByRole('button', { name: 'More actions for Plans' }))
    fireEvent.click(await screen.findByRole('menuitem', { name: 'Rename Plans' }))
    return screen.findByLabelText('Title')
  }
  fireEvent.change(await rename(), { target: { value: '   ' } })
  fireEvent.click(screen.getByRole('button', { name: 'Save' }))
  await waitFor(() => expect(screen.queryByLabelText('Title')).toBeNull())
  expect(screen.getByRole('link', { name: 'Plans' })).toBeTruthy()
  fireEvent.change(await rename(), { target: { value: 'Something else' } })
  fireEvent.keyDown(screen.getByLabelText('Title'), { key: 'Escape' })
  await waitFor(() => expect(screen.queryByLabelText('Title')).toBeNull())
  expect(screen.getByRole('link', { name: 'Plans' })).toBeTruthy()
  expect(calls.filter((c) => c.method === 'PATCH')).toHaveLength(0)
})

test('a row of a shared conversation has no menu and so no Rename', async () => {
  const viewer = { ...conversation(9, 'Theirs'), role: 'viewer', owner: { id: 2, name: 'Bea' } }
  fakeFetch({ 'GET /api/workspaces/1/conversations': { body: { conversations: [viewer] } } })
  render(<Page streams={fakeStreams().factory} />)
  const row = (await screen.findByRole('link', { name: 'Theirs' })).closest('li') as HTMLElement
  expect(within(row).queryByRole('button')).toBeNull()
  expect(screen.queryByRole('menuitem', { name: /Rename/ })).toBeNull()
})

test('an unsent message in an existing conversation survives a full page remount for the same account', async () => {
  beginSession(1)
  claimDrafts(1)
  window.history.replaceState(null, '', '/w/1/conversations/7')
  const chat = conversation(7, 'Trip')
  const calls = fakeFetch({
    'GET /api/workspaces/1/conversations': { body: { conversations: [chat] } },
    'GET /api/workspaces/1/conversations/7': { body: chat },
  })
  const mount = () => render(<Page streams={fakeStreams().factory} />)
  const view = mount()
  fireEvent.change(await screen.findByLabelText('Message'), { target: { value: 'Unsent after reload' } })
  view.unmount()
  claimDrafts(1)
  const restored = mount()
  expect(((await screen.findByLabelText('Message')) as HTMLTextAreaElement).value).toBe('Unsent after reload')
  expect(calls.some((c) => c.method === 'POST' && c.path.endsWith('/messages'))).toBe(false)
  restored.unmount()
  endSession()
  beginSession(2)
  claimDrafts(2)
  mount()
  expect(((await screen.findByLabelText('Message')) as HTMLTextAreaElement).value).toBe('')
  endSession()
})
