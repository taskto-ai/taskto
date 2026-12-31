// @vitest-environment jsdom

import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'
import { setPreferences } from '../i18n'
import { fakeFetch, fakeStreams } from '../test/fakes'
import { readLocale } from '../test/locales'
import { forgetDrafts } from '../uiState'
import { ConversationView } from './ConversationView'
import { Message } from './Message'
import { transcript } from './transcript'

const conversation = (id: number) => ({
  id,
  workspace_id: 1,
  title: `Talk ${id}`,
  archived_at: null,
  created_at: '2026-11-18T10:00:00.000Z',
  updated_at: '2026-11-18T10:00:00.000Z',
  role: 'owner',
  owner: { id: 1, name: 'Ana' },
})

beforeEach(() => window.history.replaceState(null, '', '/w/1/conversations/7'))
afterEach(async () => {
  cleanup()
  forgetDrafts()
  vi.unstubAllGlobals()
  await act(() => setPreferences({ user: null }))
})

function view(id: number) {
  return (
    <ConversationView
      workspace={1}
      id={id}
      backHref="/w/1/conversations"
      onChanged={() => {}}
      streams={fakeStreams().factory}
    />
  )
}

const ref = (id: number) => `#${id}`

const box = () => screen.getByLabelText('Message') as HTMLTextAreaElement

test('a user message with attached conversations shows what was typed and a chip for each', () => {
  const { messages } = transcript({
    entries: [
      {
        id: 1,
        kind: 'taskto.input',
        data: {
          v: 1,
          author: 3,
          text: 'continue from there',
          attached: [
            { conversation: 12, title: 'Earlier' },
            { conversation: 13, title: '' },
          ],
        },
        model: [
          {
            role: 'user',
            content: 'continue from there\n\n---\nContext from the conversation "Earlier" (12): long hidden text',
          },
        ],
      },
    ],
  })
  render(<Message message={messages[0]} workspace={1} apps={new Set()} />)

  expect(screen.getByText('continue from there')).toBeTruthy()
  expect(screen.queryByText(/long hidden text/)).toBeNull()
  const chips = within(screen.getByRole('list', { name: 'Conversations attached to this message' })).getAllByRole(
    'link',
  )
  expect(chips.map((chip) => [chip.textContent, chip.getAttribute('href')])).toEqual([
    ['Attached: Earlier', '/w/1/conversations/12'],
    [`Attached: ${ref(13)}`, '/w/1/conversations/13'],
  ])
})

test('a user message with nothing attached shows no chips', () => {
  render(<Message message={{ key: 'a', role: 'user', text: 'hello', tools: [] }} workspace={1} apps={new Set()} />)
  expect(screen.queryByRole('list')).toBeNull()
})

test('skipped links are named in a notice after the send, and the notice goes away with the next send', async () => {
  let reply: unknown = {
    submission_id: 5,
    skipped: [
      { conversation: 12, reason: 'unavailable' },
      { conversation: 13, reason: 'too_large' },
    ],
  }
  fakeFetch({
    'GET /api/workspaces/1/conversations/7': { body: conversation(7) },
    'POST /api/workspaces/1/conversations/7/messages': () => ({ status: 202, body: reply }),
  })
  render(view(7))
  await screen.findByRole('heading', { name: 'Talk 7' })

  fireEvent.change(box(), { target: { value: 'from /w/1/conversations/12 and /w/1/conversations/13' } })
  fireEvent.click(screen.getByRole('button', { name: 'Send' }))

  await screen.findByText(
    `The agent didn’t get the linked conversation ${ref(12)}: it can’t be read, or it has no text.`,
  )
  expect(
    screen.getByText(
      `The agent didn’t get the linked conversation ${ref(13)}: the message or the linked conversations are too long.`,
    ),
  ).toBeTruthy()

  reply = { submission_id: 6 }
  fireEvent.change(box(), { target: { value: 'next' } })
  fireEvent.click(screen.getByRole('button', { name: 'Send' }))
  await waitFor(() => expect(screen.queryByText(/didn’t get the linked conversation/)).toBeNull())
})

test('a notice for one conversation never shows in another', async () => {
  let release: (() => void) | undefined
  fakeFetch({
    'GET /api/workspaces/1/conversations/7': { body: conversation(7) },
    'GET /api/workspaces/1/conversations/8': { body: conversation(8) },
    'POST /api/workspaces/1/conversations/7/messages': () =>
      new Promise((done) => {
        release = () =>
          done({ status: 202, body: { submission_id: 5, skipped: [{ conversation: 12, reason: 'unavailable' }] } })
      }),
  })
  const { rerender } = render(view(7))
  await screen.findByRole('heading', { name: 'Talk 7' })
  fireEvent.change(box(), { target: { value: 'from /w/1/conversations/12' } })
  fireEvent.click(screen.getByRole('button', { name: 'Send' }))
  await waitFor(() => expect(release).toBeDefined())

  rerender(view(8))
  await screen.findByRole('heading', { name: 'Talk 8' })
  release?.()
  await waitFor(() => expect(box().value).toBe(''))
  expect(screen.queryByText(/didn’t get the linked conversation/)).toBeNull()
})

test('a link to a chat with mail or a calendar in it is refused in words, in both languages, and the draft stays', async () => {
  fakeFetch({
    'GET /api/workspaces/1/conversations/7': { body: conversation(7) },
    'POST /api/workspaces/1/conversations/7/messages': {
      status: 409,
      body: { error: 'x', code: 'conversation_account_link' },
    },
  })
  render(view(7))
  await screen.findByRole('heading', { name: 'Talk 7' })
  fireEvent.change(box(), { target: { value: 'from /w/1/conversations/12' } })
  fireEvent.click(screen.getByRole('button', { name: 'Send' }))
  expect(await screen.findByText(/looked at mail or a calendar can’t be linked in another chat/)).toBeTruthy()
  expect(box().value).toBe('from /w/1/conversations/12')
  cleanup()
  await act(() => setPreferences({ user: 'pt-BR' }))
  render(view(7))
  await screen.findByRole('heading', { name: 'Talk 7' })
  fireEvent.change(screen.getByLabelText('Mensagem'), { target: { value: 'de /w/1/conversations/12' } })
  fireEvent.click(await screen.findByRole('button', { name: 'Enviar' }))
  expect(await screen.findByText(/não pode ser vinculada a outra conversa/)).toBeTruthy()
})

const ownerOnly = readLocale('en').conversations.share.ownerOnly

function ownerOnlyAfterSend(send: () => { status: number; body: unknown }) {
  let marked = false
  fakeFetch({
    'GET /api/workspaces/1/conversations/7': () => ({ body: { ...conversation(7), owner_only: marked || undefined } }),
    'GET /api/workspaces/1/conversations/7/members': { body: { members: [] } },
    'GET /api/workspaces/1/conversations/8': { body: conversation(8) },
    'GET /api/workspaces/1/conversations/8/members': { body: { members: [] } },
    'POST /api/workspaces/1/conversations/7/messages': () => {
      marked = true
      return send()
    },
  })
}

test.each([
  ['is sent', { status: 202, body: { submission_id: 5 } }],
  ['fails after the mark', { status: 503, body: { error: 'down', code: 'agent_not_ready' } }],
])('a conversation that became owner-only says so when the message %s, and only there', async (_, answer) => {
  ownerOnlyAfterSend(() => answer)
  const { rerender } = render(view(7))
  await screen.findByRole('heading', { name: 'Talk 7' })
  expect(screen.queryByText(ownerOnly)).toBeNull()
  fireEvent.change(box(), { target: { value: 'from /w/1/conversations/12' } })
  fireEvent.click(screen.getByRole('button', { name: 'Send' }))
  await screen.findByText(ownerOnly)

  rerender(view(8))
  await screen.findByRole('heading', { name: 'Talk 8' })
  expect(screen.queryByText(ownerOnly)).toBeNull()
})

test('a conversation that became owner-only while the agent worked says so when the turn ends', async () => {
  let marked = false
  fakeFetch({
    'GET /api/workspaces/1/conversations/7': () => ({ body: { ...conversation(7), owner_only: marked || undefined } }),
    'GET /api/workspaces/1/conversations/7/members': { body: { members: [] } },
  })
  const { sources, factory } = fakeStreams()
  render(<ConversationView workspace={1} id={7} backHref="/w/1/conversations" onChanged={() => {}} streams={factory} />)
  await screen.findByRole('heading', { name: 'Talk 7' })
  const source = sources.at(-1)
  act(() => source?.open())
  act(() => source?.send({ type: 'value', value: { entries: [], docs: { 'pi.live': { run: { taskId: 3 } } } } }))
  await screen.findByRole('button', { name: /Stop/ })
  expect(screen.queryByText(ownerOnly)).toBeNull()
  marked = true
  act(() => source?.send({ type: 'value', value: { entries: [], docs: {} } }))
  expect(await screen.findByText(ownerOnly)).toBeTruthy()
})

test('in Portuguese the notice uses the translated words', async () => {
  ownerOnlyAfterSend(() => ({ status: 202, body: { submission_id: 5 } }))
  await act(() => setPreferences({ user: 'pt-BR' }))
  try {
    render(view(7))
    await screen.findByRole('heading', { name: 'Talk 7' })
    fireEvent.change(screen.getByLabelText('Mensagem'), { target: { value: 'de /w/1/conversations/12' } })
    fireEvent.click(screen.getByRole('button', { name: 'Enviar' }))
    expect(await screen.findByText(/^Só você pode ler esta conversa/)).toBeTruthy()
  } finally {
    await act(() => setPreferences({ user: null }))
  }
})
