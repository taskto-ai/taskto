// @vitest-environment jsdom

import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'
import { beginSession, endSession } from '../session'
import { isNonPresenceWrite } from '../test/chatRequests'
import { fakeFetch, fakeStreams } from '../test/fakes'
import { ConversationView } from './ConversationView'
import { showHidden, withoutHidden } from './suggestions'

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

function routes(items: () => Item[], over: Record<string, unknown> = {}, members: unknown[] = [bo]) {
  return {
    [`GET ${url}`]: { body: conversation(over) },
    [`GET ${url}/members`]: {
      body: { members: members.map((user) => ({ user, role: 'viewer', added_at: '2026-11-19T10:00:00.000Z' })) },
    },
    [`GET ${url}/suggestions`]: () => ({ body: { suggestions: items() } }),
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
  fireEvent.click(await within(region).findByRole('button', { name: 'Send the suggestion from Bo' }))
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
  const edit = await within(region).findByRole('button', { name: 'Edit the suggestion from Bo' })
  fireEvent.click(edit)
  const box = () => within(region).getByLabelText('Change Bo’s suggestion before you send it') as HTMLTextAreaElement
  expect(document.activeElement).toBe(box())
  fireEvent.change(box(), { target: { value: 'gone' } })
  fireEvent.keyDown(box(), { key: 'Escape' })
  const again = within(region).getByRole('button', { name: 'Edit the suggestion from Bo' })
  expect(document.activeElement).toBe(again)
  expect(within(region).getByText('Delete all')).toBeTruthy()
  fireEvent.click(again)
  expect(box().value).toBe('Delete all')
  fireEvent.change(box(), { target: { value: 'List all' } })
  fireEvent.keyDown(box(), { key: 'Enter' })
  expect(writes(calls)).toEqual([])
  fireEvent.click(within(region).getByRole('button', { name: 'Send the suggestion from Bo' }))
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
  const buttons = await within(region).findAllByRole('button', { name: 'Dismiss the suggestion from Bo' })
  fireEvent.click(buttons[0])
  await waitFor(() => expect(within(region).queryByText('one')).toBeNull())
  expect(within(region).getByText('two')).toBeTruthy()
  expect(document.activeElement?.textContent).toBe('Suggested messages')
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

test('hidden characters show as codes and are left out of an edit', async () => {
  const text = 'pay\u202Eevil\u{E0041}'
  fakeFetch(routes(() => [waiting(4, text)]))
  show()
  const region = await tray()
  expect(within(region).getByText('pay[U+202E]evil[U+E0041]')).toBeTruthy()
  expect(within(region).getByText(/contains hidden characters/)).toBeTruthy()
  fireEvent.click(await within(region).findByRole('button', { name: /^Edit/ }))
  expect((within(region).getByRole('textbox') as HTMLTextAreaElement).value).toBe('payevil')
  expect(showHidden('olá 👩‍💻\n\tنمی‌خواهم')).toBe('olá 👩‍💻\n\tنمی‌خواهم')
  expect(withoutHidden('a\u200bb')).toBe('ab')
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
  expect(await screen.findByText(/can’t start with \/\//)).toBeTruthy()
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
