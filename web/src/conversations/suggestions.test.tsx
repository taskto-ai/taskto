// @vitest-environment jsdom

import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'
import { beginSession, endSession } from '../session'
import { isNonPresenceWrite } from '../test/chatRequests'
import { fakeFetch, fakeStreams } from '../test/fakes'
import { ConversationView } from './ConversationView'
import { excerpt, SUGGESTIONS_POLL_MS, showHidden } from './suggestions'

const url = '/api/workspaces/1/conversations/7'
const ana = { id: 1, name: 'Ana' }
const bo = { id: 2, name: 'Bo' }

const conversation = (over: Record<string, unknown> = {}) => ({
  id: 7,
  workspace_id: 1,
  title: 'Plans',
  archived_at: null,
  created_at: '2026-11-18T10:00:00.000Z',
  updated_at: '2026-11-18T10:00:00.000Z',
  cli_permissions: 'ask',
  role: 'owner',
  owner: ana,
  ...over,
})

type Item = { id: number; author: number; content: string }

const waiting = (id: number, content: string, author = 2): Item => ({ id, author, content })

let archived = false

function routes(items: () => Item[], over: Record<string, unknown> = {}, members: unknown[] = [bo]) {
  return {
    [`GET ${url}`]: { body: conversation(over) },
    [`GET ${url}/members`]: {
      body: { members: members.map((user) => ({ user, role: 'viewer', added_at: '2026-11-19T10:00:00.000Z' })) },
    },
    [`GET ${url}/suggestions`]: () => ({
      body: { suggestions: items(), archived: archived || Boolean(over.archived_at) },
    }),
    [`GET ${url}/model`]: { body: { provider: 'script', model_id: 's' } },
    'GET /api/workspaces/1/models': {
      body: {
        providers: [{ provider: 'script', name: 'Scripted', scope: 'instance', models: [{ id: 's', name: 'S' }] }],
      },
    },
  }
}

function show() {
  const streams = fakeStreams()
  render(
    <ConversationView
      workspace={1}
      id={7}
      backHref="/w/1/conversations"
      onChanged={() => {}}
      streams={streams.factory}
      embedApps={false}
    />,
  )
  return streams
}

const tray = () => screen.findByRole('region', { name: 'Suggested messages' })
const openBox = async () => {
  fireEvent.click(await screen.findByRole('button', { name: 'Suggest a message to Ana' }))
  const box = screen.getByRole('textbox', { name: 'Suggest a message to Ana' }) as HTMLTextAreaElement
  expect(document.activeElement).toBe(box)
  return box
}
const writes = (calls: ReturnType<typeof fakeFetch>) => calls.filter(isNonPresenceWrite)

beforeEach(() => {
  window.history.replaceState(null, '', '/w/1/conversations/7')
  beginSession(1)
  archived = false
})
afterEach(() => {
  cleanup()
  endSession()
  vi.unstubAllGlobals()
})

test('the owner sees who wrote a suggestion as plain text, and nothing is sent until they send it', async () => {
  const text = '**bold** [site](https://example.com) @[Claude](agent:cli-claude/default) <b>x</b>'
  let items = [waiting(4, text)]
  const calls = fakeFetch({
    ...routes(() => items),
    [`POST ${url}/suggestions/4/send`]: () => {
      items = []
      return { status: 202, body: { submission_id: 1 } }
    },
  })
  show()
  const region = await tray()
  expect(await within(region).findByText('Bo suggests:')).toBeTruthy()
  expect(within(region).getByText(text)).toBeTruthy()
  expect(region.querySelector('a, strong, b, .ui-chat-agent-chip')).toBeNull()
  expect(within(region).getByText(/it runs as your message, with your access/)).toBeTruthy()
  expect(writes(calls)).toEqual([])
  fireEvent.click(await within(region).findByRole('button', { name: /^Send suggestion 1 from Bo/ }))
  await waitFor(() => expect(screen.queryByRole('region', { name: 'Suggested messages' })).toBeNull())
  expect(writes(calls).map((c) => [c.path, c.body])).toEqual([[`${url}/suggestions/4/send`, {}]])
})

test('an edited suggestion sends the owner’s text, and Escape goes back to the original', async () => {
  let items = [waiting(4, 'Delete all')]
  const calls = fakeFetch({
    ...routes(() => items),
    [`POST ${url}/suggestions/4/send`]: () => {
      items = []
      return { status: 202, body: { submission_id: 1 } }
    },
  })
  show()
  const region = await tray()
  const edit = await within(region).findByRole('button', { name: /^Edit suggestion 1 from Bo/ })
  fireEvent.click(edit)
  const box = () => within(region).getByLabelText('Change Bo’s suggestion before you send it') as HTMLTextAreaElement
  expect(document.activeElement).toBe(box())
  fireEvent.change(box(), { target: { value: 'gone' } })
  fireEvent.keyDown(box(), { key: 'Escape' })
  const again = within(region).getByRole('button', { name: /^Edit suggestion 1 from Bo/ })
  expect(document.activeElement).toBe(again)
  expect(within(region).getByText('Delete all')).toBeTruthy()
  fireEvent.click(again)
  expect(box().value).toBe('Delete all')
  fireEvent.change(box(), { target: { value: 'List all' } })
  fireEvent.keyDown(box(), { key: 'Enter' })
  expect(writes(calls)).toEqual([])
  fireEvent.click(within(region).getByRole('button', { name: /^Send suggestion 1 from Bo/ }))
  await waitFor(() => expect(writes(calls).map((c) => c.body)).toEqual([{ content: 'List all' }]))
})

test('dismissing sends nothing and moves the focus to the ones that are left', async () => {
  let items = [waiting(4, 'one'), waiting(5, 'two')]
  const calls = fakeFetch({
    ...routes(() => items),
    [`DELETE ${url}/suggestions/4`]: () => {
      items = items.slice(1)
      return { status: 204 }
    },
  })
  show()
  const region = await tray()
  fireEvent.click(await within(region).findByRole('button', { name: 'Dismiss suggestion 1 from Bo: one' }))
  await waitFor(() => expect(within(region).queryByText('one')).toBeNull())
  expect(within(region).getByText('two')).toBeTruthy()
  expect(document.activeElement?.textContent).toBe('Suggested messages (1)')
  expect(writes(calls).map((c) => c.method)).toEqual(['DELETE'])
})

test('a suggestion from someone the page can’t name can’t be sent or edited', async () => {
  fakeFetch(routes(() => [waiting(4, 'who', 9)]))
  show()
  const region = await tray()
  expect(within(region).getByText('Unknown author suggests:')).toBeTruthy()
  const button = (name: RegExp) => within(region).getByRole('button', { name }) as HTMLButtonElement
  expect(button(/^Send/).disabled).toBe(true)
  expect(button(/^Edit/).disabled).toBe(true)
  expect(button(/^Dismiss/).disabled).toBe(false)
})

test('opening an edit and sending it gives a suggestion’s hidden characters no new meaning', async () => {
  const text = '@[Claude](agent:cli-\u034fclaude/default) read @\u200b/notes pay\u202Eevil\u{E0041}'
  const seen = '@[Claude](agent:cli-⟨U+034F⟩claude/default) read @⟨U+200B⟩/notes pay⟨U+202E⟩evil⟨U+E0041⟩'
  const calls = fakeFetch({
    ...routes(() => [waiting(4, text)]),
    [`POST ${url}/suggestions/4/send`]: { status: 202, body: { submission_id: 1 } },
  })
  show()
  const region = await tray()
  expect(within(region).getByText(seen)).toBeTruthy()
  expect(within(region).getByText(/characters that don’t show/)).toBeTruthy()
  fireEvent.click(await within(region).findByRole('button', { name: /^Edit/ }))
  expect((within(region).getByRole('textbox') as HTMLTextAreaElement).value).toBe(seen)
  fireEvent.click(within(region).getByRole('button', { name: /^Send/ }))
  await waitFor(() => expect(writes(calls).map((c) => c.body)).toEqual([{ content: seen }]))
})

test('every default-ignorable character shows, except where writing or an emoji needs it', () => {
  for (const c of '\u00ad\u034f\u061c\u115f\u1160\u17b4\u180b\u180e\u200b\u200d\u200f\u202e\u2064\u3164\ufe0f\ufeff\uffa0\ufffa\u0007\u{1d173}\u{e0020}\u{e0100}') {
    expect(showHidden(`a${c}b`)).toMatch(/^a⟨U\+[0-9A-F]{4,5}⟩b$/)
  }
  for (const text of ['olá 👩‍💻\n\tنمی‌خواهم', '❤️‍🔥 👍🏽 1️⃣ क्‍ष', 'one\r\ntwo']) expect(showHidden(text)).toBe(text)
  expect(showHidden('👍\ufe0f\ufe0f')).toBe('👍\ufe0f⟨U+FE0F⟩')
  expect(showHidden('// \r\u200c')).toBe('// ⟨U+000D⟩⟨U+200C⟩')
  expect(excerpt(` ${'x'.repeat(61)}`)).toBe(`${'x'.repeat(60)}…`)
})

test('a send that failed after the suggestion was used up keeps its text and says to check the chat', async () => {
  let items = [waiting(4, 'keep me')]
  fakeFetch({
    ...routes(() => items),
    [`POST ${url}/suggestions/4/send`]: () => {
      items = []
      return { status: 503, body: { error: 'x', code: 'agent_unavailable' } }
    },
  })
  show()
  fireEvent.click(await within(await tray()).findByRole('button', { name: /^Send/ }))
  const region = await tray()
  expect(await within(region).findByText(/can’t be sent again. Check whether it is in the chat/)).toBeTruthy()
  expect(within(region).getByText('keep me')).toBeTruthy()
  fireEvent.click(within(region).getByRole('button', { name: 'Close' }))
  expect(screen.queryByRole('region', { name: 'Suggested messages' })).toBeNull()
})

test('an archived chat lets the owner dismiss a suggestion and not send it', async () => {
  fakeFetch(routes(() => [waiting(4, 'late')], { archived_at: '2026-11-20T10:00:00.000Z' }))
  show()
  const region = await tray()
  expect(within(region).getByText(/Unarchive it to send/)).toBeTruthy()
  expect(within(region).queryByRole('button', { name: /^(Send|Edit)/ })).toBeNull()
  expect(within(region).getByRole('button', { name: /^Dismiss/ })).toBeTruthy()
})

test('a chat shared with nobody asks for no suggestions', async () => {
  const calls = fakeFetch(routes(() => [], {}, []))
  show()
  await waitFor(() => expect(calls.some((c) => c.path === `${url}/members`)).toBe(true))
  await act(async () => {})
  expect(calls.some((c) => c.path === `${url}/suggestions`)).toBe(false)
})

const entry = (suggestion: number, by: number, text: string) => ({
  type: 'value',
  value: {
    entries: [
      {
        id: 1,
        kind: 'taskto.input',
        data: { v: 1, author: 1, suggested_by: by, suggestion },
        model: [{ role: 'user', content: text }],
      },
    ],
    docs: {},
  },
})

test('a reader suggests, cannot send or dismiss, and follows the state', async () => {
  endSession()
  beginSession(2)
  let items: Item[] = []
  const calls = fakeFetch({
    ...routes(() => items, { role: 'viewer' }),
    [`POST ${url}/suggestions`]: () => {
      const made = waiting(4 + items.length, items.length ? 'second' : 'first')
      items = [...items, made]
      return { status: 201, body: made }
    },
  })
  const streams = show()
  const box = await openBox()
  expect(screen.queryByPlaceholderText('Message the agent')).toBeNull()
  fireEvent.change(box, { target: { value: '// secret' } })
  fireEvent.keyDown(box, { key: 'Enter' })
  expect(await screen.findByText(/can’t start with \/\/, which starts a note hidden from the agent/)).toBeTruthy()
  expect(writes(calls)).toEqual([])
  fireEvent.change(box, { target: { value: 'first' } })
  fireEvent.keyDown(box, { key: 'Enter' })
  const mine = await screen.findByRole('list', { name: 'Your suggestions' })
  expect(within(mine).getByText('Waiting for Ana')).toBeTruthy()
  await waitFor(() => expect(box.value).toBe(''))
  fireEvent.change(box, { target: { value: 'second' } })
  fireEvent.keyDown(box, { key: 'Enter' })
  await waitFor(() => expect(within(mine).getAllByText('Waiting for Ana').length).toBe(2))
  expect(screen.queryByRole('region', { name: 'Suggested messages' })).toBeNull()
  expect(screen.queryByRole('button', { name: /^(Send|Dismiss|Edit)/ })).toBeNull()
  expect(writes(calls).map((c) => c.path)).toEqual([`${url}/suggestions`, `${url}/suggestions`])
  items = []
  act(() => {
    streams.sources.at(-1)?.open()
    streams.sources.at(-1)?.send(entry(4, 2, 'first'))
  })
  expect(await within(mine).findByText('Sent by Ana')).toBeTruthy()
  expect(await within(mine).findByText('No longer waiting')).toBeTruthy()
  expect(screen.getByText('From your suggestion')).toBeTruthy()
})

test('five waiting suggestions close the box with the reason', async () => {
  endSession()
  beginSession(2)
  fakeFetch(routes(() => [1, 2, 3, 4, 5].map((id) => waiting(id, `s${id}`)), { role: 'viewer' }))
  show()
  const box = await openBox()
  expect(await screen.findByText(/You have 5 suggestions waiting/)).toBeTruthy()
  fireEvent.change(box, { target: { value: 'more' } })
  expect((screen.getByRole('button', { name: 'Suggest' }) as HTMLButtonElement).disabled).toBe(true)
})

test('a sent suggestion names its author in the chat and stays plain text', async () => {
  fakeFetch(routes(() => []))
  const streams = show()
  await waitFor(() => expect(streams.sources.length).toBeGreaterThan(0))
  const text = '@[Claude](agent:cli-claude/default) https://example.com'
  act(() => {
    streams.sources.at(-1)?.open()
    streams.sources.at(-1)?.send(entry(4, 2, text))
  })
  expect(await screen.findByText('From Bo’s suggestion')).toBeTruthy()
  const message = screen.getByText(text).closest('article') as HTMLElement
  expect(message.querySelector('a, button, .ui-chat-agent-chip')).toBeNull()
})

test('a former member’s sent suggestion says so', async () => {
  fakeFetch(routes(() => []))
  const streams = show()
  await waitFor(() => expect(streams.sources.length).toBeGreaterThan(0))
  act(() => {
    streams.sources.at(-1)?.open()
    streams.sources.at(-1)?.send(entry(4, 9, 'bye'))
  })
  expect(await screen.findByText('From a former member’s suggestion')).toBeTruthy()
})

test('a failed members request keeps the owner’s edit and holds every decision until it is known again', async () => {
  let down = false
  const calls = fakeFetch({
    ...routes(() => [waiting(4, 'Delete all'), waiting(5, 'other')]),
    [`GET ${url}/members`]: () =>
      down
        ? { status: 500, body: { error: 'x', code: 'internal' } }
        : { body: { members: [{ user: bo, role: 'viewer', added_at: '2026-11-19T10:00:00.000Z' }] } },
  })
  const streams = show()
  act(() => streams.sources.at(-1)?.open())
  const region = await tray()
  fireEvent.click(await within(region).findByRole('button', { name: /^Edit suggestion 1/ }))
  fireEvent.change(within(region).getByRole('textbox'), { target: { value: 'List all' } })
  down = true
  fireEvent(window, new Event('focus'))
  expect(await within(region).findByText(/couldn’t check who is in this chat/)).toBeTruthy()
  expect((within(region).getByRole('textbox') as HTMLTextAreaElement).value).toBe('List all')
  const decisions = () =>
    within(region)
      .getAllByRole('button', { name: /^(Send|Edit|Dismiss) suggestion/ })
      .map((b) => (b as HTMLButtonElement).disabled)
  expect(decisions()).toEqual([true, true, true, true])
  down = false
  fireEvent.click(within(region).getByRole('button', { name: 'Try again' }))
  await waitFor(() => expect(decisions()).toEqual([false, false, false, false]))
  expect((within(region).getByRole('textbox') as HTMLTextAreaElement).value).toBe('List all')
  expect(writes(calls)).toEqual([])
})

test.each([
  ['owner', 1],
  ['viewer', 2],
])('a chat archived elsewhere takes sending and suggesting away from its %s', async (role, user) => {
  endSession()
  beginSession(user)
  const over = { role }
  fakeFetch({
    ...routes(() => [waiting(4, 'late')], over),
    [`GET ${url}`]: () => ({
      body: conversation({ ...over, archived_at: archived ? '2026-11-20T10:00:00.000Z' : null }),
    }),
  })
  show()
  const offered = () =>
    screen.queryAllByRole('button', { name: /^(Send suggestion|Edit suggestion|Suggest a message)/ })
  await waitFor(() => expect(offered().length).toBeGreaterThan(0))
  archived = true
  fireEvent(window, new Event('focus'))
  await waitFor(() => expect(offered()).toEqual([]))
  archived = false
  fireEvent(window, new Event('focus'))
  await waitFor(() => expect(offered().length).toBeGreaterThan(0))
})

test('answers stay in the order they were given, whatever the age of the suggestion', async () => {
  endSession()
  beginSession(2)
  let next = 10
  let items = [1, 2, 3, 4, 5].map((id) => waiting(id, `s${id}`))
  fakeFetch({
    ...routes(() => items, { role: 'viewer' }),
    [`POST ${url}/suggestions`]: () => {
      const made = waiting(next, `s${next++}`)
      items = [...items, made]
      return { status: 201, body: made }
    },
  })
  show()
  const mine = await screen.findByRole('list', { name: 'Your suggestions' })
  const over = () =>
    within(mine)
      .getAllByRole('listitem')
      .filter((li) => li.textContent?.includes('No longer waiting'))
      .map((li) => li.querySelector('p')?.textContent)
  const answer = async (id: number) => {
    items = items.filter((i) => i.id !== id)
    fireEvent(window, new Event('focus'))
    await waitFor(() => expect(over().at(-1)).toBe(`s${id}`))
  }
  for (const id of [5, 4, 3, 2]) await answer(id)
  const box = await openBox()
  for (const text of ['s10', 's11']) {
    fireEvent.change(box, { target: { value: text } })
    fireEvent.keyDown(box, { key: 'Enter' })
    await waitFor(() => expect(box.value).toBe(''))
  }
  await answer(11)
  await answer(1)
  expect(over()).toEqual(['s4', 's3', 's2', 's11', 's1'])
})

test('the focus stays with the reader after the Suggest button', async () => {
  endSession()
  beginSession(2)
  fakeFetch({
    ...routes(() => [], { role: 'viewer' }),
    [`POST ${url}/suggestions`]: { status: 201, body: waiting(4, 'first') },
  })
  show()
  const box = await openBox()
  fireEvent.change(box, { target: { value: 'first' } })
  const button = screen.getByRole('button', { name: 'Suggest' })
  button.focus()
  fireEvent.click(button)
  await waitFor(() => expect(box.value).toBe(''))
  expect(document.activeElement).toBe(box)
})

test('dismissing the last suggestion of an archived chat moves the focus to the chat', async () => {
  let items = [waiting(4, 'late')]
  fakeFetch({
    ...routes(() => items, { archived_at: '2026-11-20T10:00:00.000Z' }),
    [`DELETE ${url}/suggestions/4`]: () => {
      items = []
      return { status: 204 }
    },
  })
  show()
  const button = await within(await tray()).findByRole('button', { name: /^Dismiss/ })
  button.focus()
  fireEvent.click(button)
  await waitFor(() => expect(screen.queryByRole('region', { name: 'Suggested messages' })).toBeNull())
  expect(document.activeElement?.className).toContain('ui-chat-transcript')
})

test('a hidden page asks for no suggestions, not even when the chat gets an entry', async () => {
  const calls = fakeFetch(routes(() => []))
  const streams = show()
  const asked = () => calls.filter((c) => c.path === `${url}/suggestions`).length
  await waitFor(() => expect(asked()).toBeGreaterThan(0))
  act(() => streams.sources.at(-1)?.open())
  await act(async () => {})
  const hidden = vi.spyOn(document, 'hidden', 'get').mockReturnValue(true)
  const before = asked()
  act(() => streams.sources.at(-1)?.send(entry(4, 2, 'new')))
  expect(await screen.findByText('new')).toBeTruthy()
  await act(async () => {})
  expect(asked()).toBe(before)
  hidden.mockRestore()
  fireEvent(document, new Event('visibilitychange'))
  await waitFor(() => expect(asked()).toBe(before + 1))
})

test('an open page reads the suggestions again by itself', async () => {
  vi.useFakeTimers({ shouldAdvanceTime: true })
  try {
    const calls = fakeFetch(routes(() => []))
    show()
    const asked = () => calls.filter((c) => c.path === `${url}/suggestions`).length
    await waitFor(() => expect(asked()).toBeGreaterThan(0))
    const before = asked()
    await act(() => vi.advanceTimersByTimeAsync(SUGGESTIONS_POLL_MS))
    expect(asked()).toBeGreaterThan(before)
  } finally {
    vi.useRealTimers()
  }
})

test.each([
  ['a tall window', false],
  ['a low window', true],
])('both lists fold and keep an edit, %s', async (_, low) => {
  vi.stubGlobal('matchMedia', (query: string) => ({
    matches: low && query.includes('max-height: 37.5rem') && !query.includes('landscape'),
    addEventListener: vi.fn(),
    removeEventListener: vi.fn(),
  }))
  fakeFetch(routes(() => [waiting(4, 'one'), waiting(5, 'two')]))
  show()
  await screen.findByRole('button', { name: 'Suggested messages (2)' })
  const region = document.querySelector('.ui-chat-suggest-tray') as HTMLElement
  const fold = screen.getByRole('button', { name: 'Suggested messages (2)' })
  expect(fold.getAttribute('aria-expanded')).toBe(String(!low))
  if (low) fireEvent.click(fold)
  fireEvent.click(await within(region).findByRole('button', { name: /^Edit suggestion 1/ }))
  fireEvent.change(within(region).getByRole('textbox'), { target: { value: 'mine' } })
  fireEvent.click(fold)
  expect(within(region).queryByRole('textbox')).toBeNull()
  fireEvent.click(fold)
  expect((within(region).getByRole('textbox') as HTMLTextAreaElement).value).toBe('mine')
  cleanup()

  endSession()
  beginSession(2)
  fakeFetch(routes(() => [waiting(4, 'one')], { role: 'viewer' }))
  show()
  const mine = await screen.findByRole('button', { name: 'Your suggestions (1)' })
  expect(mine.getAttribute('aria-expanded')).toBe(String(!low))
  expect(Boolean(mine.closest('.ui-chat-notices'))).toBe(low)
  fireEvent.click(mine)
  expect(Boolean(screen.queryByRole('list', { name: 'Your suggestions' }))).toBe(low)
})

test('sharing the chat reads who is in it, so a first suggestion shows without another visit', async () => {
  let members: unknown[] = []
  const calls = fakeFetch({
    ...routes(() => [waiting(4, 'hello')]),
    [`GET ${url}/members`]: () => ({ body: { members } }),
    [`PUT ${url}/members/2`]: () => {
      members = [{ user: bo, role: 'viewer', added_at: '2026-11-19T10:00:00.000Z' }]
      return { body: members[0] }
    },
    [`GET ${url}/share-availability`]: { body: { private_attachments: false } },
    'GET /api/workspaces/1/members': { body: { members: [{ ...bo, email: 'bo@example.com', role: 'member' }] } },
  })
  show()
  fireEvent.click(await screen.findByRole('button', { name: 'Share' }))
  const dialog = await screen.findByRole('dialog')
  await within(dialog).findByRole('option', { name: 'Bo' })
  expect(calls.some((c) => c.path === `${url}/suggestions`)).toBe(false)
  fireEvent.change(within(dialog).getByLabelText('Add a person'), { target: { value: '2' } })
  fireEvent.click(within(dialog).getByRole('button', { name: 'Share' }))
  expect(await screen.findByText('Bo suggests:')).toBeTruthy()
  expect(screen.getByText('hello')).toBeTruthy()
})
