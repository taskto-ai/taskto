// @vitest-environment jsdom

import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'
import { beginSession, endSession } from '../session'
import { type Call, fakeFetch, fakeStreams } from '../test/fakes'
import { ConversationView } from './ConversationView'

const BASE = '/api/workspaces/1/conversations/7'
const OTHER = '/api/workspaces/1/conversations/8'

const conversation = (id: number, role = 'owner', archived = false) => ({
  id,
  workspace_id: 1,
  title: `Talk ${id}`,
  archived_at: archived ? '2026-11-18T10:00:00.000Z' : null,
  created_at: '2026-11-18T10:00:00.000Z',
  updated_at: '2026-11-18T10:00:00.000Z',
  role,
  owner: { id: 1, name: 'Ana' },
})

const asked = (id: number, text = 'Plan the week') => ({
  id,
  kind: 'pi.user',
  model: [{ role: 'user', content: text }],
})
const answered = (id: number, text = 'Here is **the plan**') => ({
  id,
  kind: 'pi.assistant',
  model: [{ role: 'assistant', content: [{ type: 'text', text }] }],
})
const turn = (first: number, last: number, extra: Record<string, unknown> = {}) => ({
  first_entry: first,
  last_entry: last,
  started_at: '2026-12-05T10:00:00Z',
  ended_at: '2026-12-05T10:00:02Z',
  duration_ms: 2400,
  input_tokens: 1200,
  output_tokens: 340,
  cache_read_tokens: 5000,
  cache_write_tokens: 70,
  ...extra,
})

beforeEach(() => window.history.replaceState(null, '', '/w/1/conversations/7'))
afterEach(() => {
  cleanup()
  endSession()
  vi.unstubAllGlobals()
})

type Routes = Parameters<typeof fakeFetch>[0]

function open(options: { role?: string; archived?: boolean; routes?: Routes; turns?: unknown[]; id?: number } = {}) {
  const id = options.id ?? 7
  const base = `/api/workspaces/1/conversations/${id}`
  const calls = fakeFetch({
    [`GET ${base}`]: { body: conversation(id, options.role, options.archived) },
    'GET /api/workspaces/1/models': { body: { providers: [] } },
    [`GET ${base}/model`]: { body: { provider: 'script', model_id: 's' } },
    'GET /api/me/cli-accounts': { body: { enabled: true, accounts: [] } },
    [`GET ${base}/entries`]: { body: { entries: [], turns: options.turns ?? [] } },
    ...options.routes,
  })
  const { sources, factory } = fakeStreams()
  const view = (n: number) => (
    <ConversationView workspace={1} id={n} backHref="/w/1/conversations" onChanged={() => {}} streams={factory} />
  )
  const rendered = render(view(id))
  const send = async (entries: unknown[], docs: unknown = {}, at = 0) => {
    await waitFor(() => expect(sources.length).toBeGreaterThan(at))
    act(() => sources[at].open())
    act(() => sources[at].send({ type: 'value', value: { entries, docs } }))
  }
  return { calls, sources, send, rendered, view }
}

const entriesCalls = (calls: Call[], base = BASE) => calls.filter((c) => c.path === `${base}/entries`)
const talk = [asked(1), answered(2)]
const running = { 'pi.live': { run: { taskId: 9 } } }

test('a finished turn ends with its time, duration and input and output token counts', async () => {
  const { send } = open({ turns: [turn(1, 2)] })
  await send(talk)
  const facts = await waitFor(() => {
    const el = document.querySelector('.ui-chat-footer-facts')
    if (!el) throw new Error('no footer yet')
    return el as HTMLElement
  })
  expect(facts.querySelector('time')?.getAttribute('datetime')).toBe('2026-12-05T10:00:02Z')
  expect(facts.textContent).toContain('2.4s')
  expect(within(facts).getByText('1.2K input tokens')).toBeTruthy()
  expect(within(facts).queryByRole('button')).toBeNull()
})

test('the actions come first under the reply and the numbers follow them, in keyboard order Copy then Answer again', async () => {
  const { send } = open({ turns: [turn(1, 2)] })
  await send(talk)
  const footer = await waitFor(() => {
    const el = document.querySelector('.ui-chat-footer')
    if (!el) throw new Error('no footer yet')
    return el as HTMLElement
  })
  const parts = Array.from(footer.children).map((c) => c.className)
  expect(parts).toEqual(['ui-chat-footer-actions', 'ui-chat-footer-facts'])
  const names = within(footer)
    .getAllByRole('button')
    .map((b) => b.getAttribute('aria-label') ?? b.textContent)
  expect(names).toEqual(['Copy the reply', 'Answer again'])
})

test('there is no footer while the reply is pending, nor under the last turn while the run goes on', async () => {
  const { send } = open({ turns: [turn(1, 2)] })
  const live = {
    ...running,
    'pi.live': { run: { taskId: 9 }, generation: { message: { role: 'assistant', content: 'half' } } },
  }
  await send([...talk, asked(3, 'Third question')], live)
  await screen.findByText('Third question')
  await waitFor(() => expect(document.querySelectorAll('.ui-chat-footer:not(.ui-chat-hold-shape *)')).toHaveLength(1))
  await send([...talk, asked(3, 'Third question')], running)
  expect(document.querySelectorAll('.ui-chat-footer:not(.ui-chat-hold-shape *)')).toHaveLength(1)
  await send([...talk, asked(3, 'Third question'), answered(4, 'Second')], {})
  await waitFor(() => expect(document.querySelectorAll('.ui-chat-footer:not(.ui-chat-hold-shape *)')).toHaveLength(2))
})

test('copy puts the reply as Markdown on the clipboard', async () => {
  const writeText = vi.fn().mockResolvedValue(undefined)
  vi.stubGlobal('navigator', { ...navigator, clipboard: { writeText } })
  const { send } = open({ turns: [turn(1, 2)] })
  await send(talk)
  fireEvent.click(await screen.findByRole('button', { name: 'Copy the reply' }))
  expect(writeText).toHaveBeenCalledWith('Here is **the plan**')
  await screen.findByRole('button', { name: 'Copied' })
})

const sendsOf = (calls: Call[]) => calls.filter((c) => c.method === 'POST' && c.path === `${BASE}/messages`)

test('the owner can send the last message again, once, and only on the last turn', async () => {
  let release!: () => void
  const held = new Promise<void>((r) => {
    release = r
  })
  const { calls, send } = open({
    turns: [turn(1, 2), turn(3, 4)],
    routes: {
      [`POST ${BASE}/messages`]: async () => {
        await held
        return { status: 202, body: { submission_id: 5 } }
      },
    },
  })
  await send([...talk, asked(3, 'Second question'), answered(4, 'Second answer')])
  const again = await screen.findByRole('button', { name: 'Answer again' })
  expect(screen.getAllByRole('button', { name: 'Answer again' })).toHaveLength(1)
  fireEvent.click(again)
  fireEvent.click(again)
  await waitFor(() => expect(sendsOf(calls)).toHaveLength(1))
  expect((again as HTMLButtonElement).disabled).toBe(true)
  act(() => release())
  await waitFor(() => expect((again as HTMLButtonElement).disabled).toBe(false))
  expect(sendsOf(calls)).toHaveLength(1)
  expect(sendsOf(calls)[0].body).toMatchObject({ content: 'Second question' })
})

test('a send carries the account that is signed in', async () => {
  beginSession(1)
  const { calls, send } = open({
    turns: [turn(1, 2)],
    routes: { [`POST ${BASE}/messages`]: { status: 202, body: { submission_id: 5 } } },
  })
  await send(talk)
  fireEvent.click(await screen.findByRole('button', { name: 'Answer again' }))
  await waitFor(() => expect(sendsOf(calls)).toHaveLength(1))
  expect(sendsOf(calls)[0].headers['x-taskto-expected-user']).toBe('1')
})

test('a send that failed can be tried again with the same request id, and says why', async () => {
  let fail = true
  const { calls, send } = open({
    turns: [turn(1, 2)],
    routes: {
      [`POST ${BASE}/messages`]: () =>
        fail ? { status: 500, body: { error: 'the server is busy' } } : { status: 202, body: { submission_id: 5 } },
    },
  })
  await send(talk)
  fireEvent.click(await screen.findByRole('button', { name: 'Answer again' }))
  await screen.findByText(/Something unexpected happened \(error 500\)/)
  fail = false
  fireEvent.click(screen.getByRole('button', { name: 'Answer again' }))
  await waitFor(() => expect(sendsOf(calls)).toHaveLength(2))
  const ids = sendsOf(calls).map((c) => (c.body as { request_id: string }).request_id)
  expect(ids[0]).toBe(ids[1])
  await waitFor(() => expect(screen.queryByText(/Something unexpected happened \(error 500\)/)).toBeNull())
})

test.each(['viewer', 'participant'])('a %s sees the footer and copy, but cannot send again', async (role) => {
  const { send } = open({ role, turns: [turn(1, 2)] })
  await send(talk)
  await screen.findByRole('button', { name: 'Copy the reply' })
  expect(document.querySelector('.ui-chat-footer-facts')?.textContent).toContain('2.4s')
  expect(screen.queryByRole('button', { name: 'Answer again' })).toBeNull()
})

test('nothing is offered to send again when the conversation is archived', async () => {
  const { send } = open({ archived: true, turns: [turn(1, 2)] })
  await send(talk)
  await screen.findByRole('button', { name: 'Copy the reply' })
  expect(screen.queryByRole('button', { name: 'Answer again' })).toBeNull()
})

test('a failed reply offers Try again of its own, not a second way to send', async () => {
  const failed = { id: 2, kind: 'pi.assistant', model: [{ role: 'assistant', content: [], stopReason: 'error' }] }
  const { send } = open({ turns: [turn(1, 2)] })
  await send([asked(1), failed])
  await screen.findByRole('button', { name: 'Try again' })
  expect(screen.getAllByRole('button', { name: 'Try again' })).toHaveLength(1)
})

test('the numbers are read again when a run ends, once, and not while it runs', async () => {
  const { calls, send } = open({ turns: [turn(1, 2)] })
  await send(talk)
  await waitFor(() => expect(entriesCalls(calls)).toHaveLength(1))
  await send([...talk, asked(3)], running)
  await send([...talk, asked(3)], running)
  expect(entriesCalls(calls)).toHaveLength(1)
  await send([...talk, asked(3), answered(4)], {})
  await waitFor(() => expect(entriesCalls(calls)).toHaveLength(2))
})

test('an answer that comes after the conversation was switched is dropped', async () => {
  let release!: (a: { body: unknown }) => void
  const held = new Promise<{ body: unknown }>((r) => {
    release = r
  })
  const { calls, send, rendered, view } = open({
    routes: {
      [`GET ${BASE}/entries`]: () => held,
      [`GET ${OTHER}`]: { body: conversation(8) },
      [`GET ${OTHER}/model`]: { body: { provider: 'script', model_id: 's' } },
      [`GET ${OTHER}/entries`]: { body: { entries: [], turns: [] } },
    },
  })
  await send(talk)
  await waitFor(() => expect(entriesCalls(calls)).toHaveLength(1))
  rendered.rerender(view(8))
  await send(talk, {}, 1)
  await waitFor(() => expect(entriesCalls(calls, OTHER).length).toBeGreaterThan(0))
  await act(async () => {
    release({ body: { entries: [], turns: [turn(1, 2)] } })
    await Promise.resolve()
  })
  await screen.findByRole('button', { name: 'Copy the reply' })
  expect(document.querySelector('.ui-chat-footer-facts:not([data-waiting])')).toBeNull()
})

test('an answer that comes after another person signed in is dropped', async () => {
  beginSession(1)
  let release!: (a: { body: unknown }) => void
  const held = new Promise<{ body: unknown }>((r) => {
    release = r
  })
  const { calls, send } = open({ routes: { [`GET ${BASE}/entries`]: () => held } })
  await send(talk)
  await waitFor(() => expect(entriesCalls(calls)).toHaveLength(1))
  expect(entriesCalls(calls)[0].headers['x-taskto-expected-user']).toBe('1')
  act(() => beginSession(2))
  await act(async () => {
    release({ body: { entries: [], turns: [turn(1, 2)] } })
    await Promise.resolve()
  })
  await screen.findByRole('button', { name: 'Copy the reply' })
  expect(document.querySelector('.ui-chat-footer-facts:not([data-waiting])')).toBeNull()
})

test('the pages of earlier messages bring their numbers with them', async () => {
  const older = [asked(5, 'Old question'), answered(6, 'Old answer')]
  const { sources } = open({
    turns: [turn(9, 10)],
    routes: {
      [`GET ${BASE}/entries?before=9`]: { body: { entries: older, turns: [turn(5, 6, { output_tokens: 77 })] } },
    },
  })
  await waitFor(() => expect(sources).toHaveLength(1))
  act(() => sources[0].open())
  act(() => sources[0].send({ type: 'value', value: { entries: [asked(9), answered(10)], before: 8, docs: {} } }))
  fireEvent.click(await screen.findByRole('button', { name: 'Load earlier messages' }))
  await screen.findByText('Old question')
  await waitFor(() => expect(document.querySelectorAll('.ui-chat-footer-facts:not([data-waiting])')).toHaveLength(2))
  expect(screen.getByText(/77 output tokens/, { selector: '.ui-chat-footer-tokens' })).toBeTruthy()
})

test('a page of the conversation that was left does not take the numbers of the one now open', async () => {
  let release!: (a: { body: unknown }) => void
  const held = new Promise<{ body: unknown }>((r) => {
    release = r
  })
  const { sources, send, rendered, view } = open({
    routes: {
      [`GET ${BASE}/entries?before=9`]: () => held,
      [`GET ${OTHER}`]: { body: conversation(8) },
      [`GET ${OTHER}/model`]: { body: { provider: 'script', model_id: 's' } },
      [`GET ${OTHER}/entries`]: { body: { entries: [], turns: [turn(1, 2, { output_tokens: 11 })] } },
    },
  })
  await waitFor(() => expect(sources).toHaveLength(1))
  act(() => sources[0].open())
  act(() => sources[0].send({ type: 'value', value: { entries: [asked(9), answered(10)], before: 8, docs: {} } }))
  fireEvent.click(await screen.findByRole('button', { name: 'Load earlier messages' }))
  rendered.rerender(view(8))
  await send(talk, {}, 1)
  await screen.findByText(/11 output tokens/, { selector: '.ui-chat-footer-tokens' })
  await act(async () => {
    release({ body: { entries: [asked(5)], turns: [turn(5, 6, { output_tokens: 77 })] } })
    await Promise.resolve()
  })
  expect(screen.getByText(/11 output tokens/, { selector: '.ui-chat-footer-tokens' })).toBeTruthy()
  expect(screen.queryByText(/77 output tokens/, { selector: '.ui-chat-footer-tokens' })).toBeNull()
})

test('a footer that arrives under a reader at the bottom is followed', async () => {
  let release!: (a: { body: unknown }) => void
  const held = new Promise<{ body: unknown }>((r) => {
    release = r
  })
  const { send } = open({ routes: { [`GET ${BASE}/entries`]: () => held } })
  await send(talk)
  await screen.findByText('Plan the week')
  const height = vi.spyOn(HTMLElement.prototype, 'scrollHeight', 'get').mockReturnValue(777)
  try {
    await act(async () => {
      release({ body: { entries: [], turns: [turn(1, 2)] } })
      await Promise.resolve()
    })
    await waitFor(() => expect((document.querySelector('.ui-chat-transcript') as HTMLElement).scrollTop).toBe(777))
  } finally {
    height.mockRestore()
  }
})

const withDay = (iso: string) => turn(1, 2, { started_at: iso })

test.each([
  ['UTC', 2],
  ['America/Los_Angeles', 1],
])('the days of the dividers are the days of the viewer, in %s', async (zone, dividers) => {
  const was = process.env.TZ
  process.env.TZ = zone
  try {
    const { send } = open({
      turns: [withDay('2026-12-05T22:00:00Z'), turn(3, 4, { started_at: '2026-12-06T02:00:00Z' })],
    })
    await send([...talk, asked(3, 'Next'), answered(4, 'Later')])
    await screen.findAllByRole('button', { name: 'Copy the reply' })
    await waitFor(() => expect(document.querySelectorAll('.ui-chat-day')).toHaveLength(dividers))
  } finally {
    if (was === undefined) delete process.env.TZ
    else process.env.TZ = was
  }
})

test('a copy that finishes after another person signed in shows nothing to them', async () => {
  beginSession(1)
  let release!: () => void
  const held = new Promise<void>((r) => {
    release = r
  })
  vi.stubGlobal('navigator', { ...navigator, clipboard: { writeText: () => held } })
  const { send } = open({ turns: [turn(1, 2)] })
  await send(talk)
  fireEvent.click(await screen.findByRole('button', { name: 'Copy the reply' }))
  act(() => beginSession(2))
  await act(async () => {
    release()
    await Promise.resolve()
  })
  expect(screen.queryByRole('button', { name: 'Copied' })).toBeNull()
})

test('a send that fails after another person signed in leaves no notice for them and no stuck button', async () => {
  beginSession(1)
  let release!: (a: { status: number; body: unknown }) => void
  const held = new Promise<{ status: number; body: unknown }>((r) => {
    release = r
  })
  const { calls, send } = open({
    turns: [turn(1, 2)],
    routes: { [`POST ${BASE}/messages`]: () => held },
  })
  await send(talk)
  fireEvent.click(await screen.findByRole('button', { name: 'Answer again' }))
  await waitFor(() => expect(sendsOf(calls)).toHaveLength(1))
  act(() => beginSession(2))
  await act(async () => {
    release({ status: 500, body: { error: 'the server is busy' } })
    await Promise.resolve()
  })
  expect(screen.queryByText(/Something unexpected happened \(error 500\)/)).toBeNull()
  const again = await screen.findByRole('button', { name: 'Answer again' })
  await waitFor(() => expect((again as HTMLButtonElement).disabled).toBe(false))
})

const olderTalk = [asked(5, 'Old question'), answered(6, 'Old answer')]
const newestPage = { entries: [asked(9), answered(10)], before: 8, docs: {} }

test('the request for an earlier page carries the account that is signed in', async () => {
  beginSession(1)
  const { calls, sources } = open({
    turns: [turn(9, 10)],
    routes: {
      [`GET ${BASE}/entries?before=9`]: { body: { entries: olderTalk, turns: [turn(5, 6)] } },
    },
  })
  await waitFor(() => expect(sources).toHaveLength(1))
  act(() => sources[0].open())
  act(() => sources[0].send({ type: 'value', value: newestPage }))
  fireEvent.click(await screen.findByRole('button', { name: 'Load earlier messages' }))
  await screen.findByText('Old question')
  const page = calls.find((c) => c.path === `${BASE}/entries?before=9`)
  expect(page?.headers['x-taskto-expected-user']).toBe('1')
})

test('numbers of an earlier page that answers after another person signed in are dropped', async () => {
  beginSession(1)
  let release!: (a: { body: unknown }) => void
  const held = new Promise<{ body: unknown }>((r) => {
    release = r
  })
  const { calls, sources } = open({
    turns: [turn(9, 10)],
    routes: { [`GET ${BASE}/entries?before=9`]: () => held },
  })
  await waitFor(() => expect(sources).toHaveLength(1))
  act(() => sources[0].open())
  act(() => sources[0].send({ type: 'value', value: newestPage }))
  fireEvent.click(await screen.findByRole('button', { name: 'Load earlier messages' }))
  await waitFor(() => expect(calls.some((c) => c.path === `${BASE}/entries?before=9`)).toBe(true))
  act(() => beginSession(2))
  await act(async () => {
    release({ body: { entries: olderTalk, turns: [turn(5, 6, { output_tokens: 77 })] } })
    await Promise.resolve()
  })
  expect(screen.queryByText(/77 output tokens/, { selector: '.ui-chat-footer-tokens' })).toBeNull()
})

test.each([
  ['a suggestion', { suggested_by: 2, suggestion: 4 }, false, 'Answer again'],
  ['a stopped suggestion', { suggested_by: 2, suggestion: 4 }, true, 'Try again'],
  ['a text that was sent again', { plain: true }, false, 'Answer again'],
])('%s is sent again as plain text', async (_, data, stopped, name) => {
  const text = '@[Other](agent:other/m) ask @[Bo](user:2)'
  const { calls, send } = open({
    turns: [turn(1, 2)],
    routes: { [`POST ${BASE}/messages`]: { status: 202, body: { submission_id: 5 } } },
  })
  const reply = answered(2)
  const model = stopped ? [{ ...reply.model[0], stopReason: 'aborted' }] : reply.model
  await send([
    { ...asked(1, text), kind: 'taskto.input', data: { v: 1, author: 1, ...data } },
    { ...reply, model },
  ])
  expect(await screen.findByText(text)).toBeTruthy()
  fireEvent.click(await screen.findByRole('button', { name }))
  await waitFor(() => expect(sendsOf(calls)).toHaveLength(1))
  expect(sendsOf(calls)[0].body).toMatchObject({ content: text, plain: true })
})

test('an ordinary message is sent again with its mentions', async () => {
  const { calls, send } = open({
    turns: [turn(1, 2)],
    routes: { [`POST ${BASE}/messages`]: { status: 202, body: { submission_id: 5 } } },
  })
  await send(talk)
  fireEvent.click(await screen.findByRole('button', { name: 'Answer again' }))
  await waitFor(() => expect(sendsOf(calls)).toHaveLength(1))
  expect(sendsOf(calls)[0].body).not.toHaveProperty('plain')
})
