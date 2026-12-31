// @vitest-environment jsdom

import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'
import { setPreferences } from '../i18n'
import { endSession } from '../session'
import { isNonPresencePost } from '../test/chatRequests'
import { fakeFetch, fakeStreams } from '../test/fakes'
import { ptBR } from '../test/locales'
import { ConversationView } from './ConversationView'

const conversation = (over: Record<string, unknown> = {}) => ({
  id: 7,
  workspace_id: 1,
  title: 'Plans',
  archived_at: null,
  created_at: '2026-11-18T10:00:00.000Z',
  updated_at: '2026-11-18T10:00:00.000Z',
  cli_permissions: 'ask',
  role: 'owner',
  owner: { id: 1, name: 'Ana' },
  held_parts_pending: true,
  ...over,
})

const MODELS = {
  'GET /api/workspaces/1/conversations/7/share-availability': {
    body: { private_attachments: false, private_reads: 'none', private_reads_causes: [] },
  },
  'GET /api/workspaces/1/models': {
    body: {
      providers: [{ provider: 'script', name: 'Scripted', scope: 'instance', models: [{ id: 's', name: 'S' }] }],
    },
  },
  'GET /api/workspaces/1/conversations/7/model': { body: { provider: 'script', model_id: 's' } },
}

beforeEach(() => window.history.replaceState(null, '', '/w/1/conversations/7'))
afterEach(() => {
  cleanup()
  endSession()
  vi.unstubAllGlobals()
})

const view = () => (
  <ConversationView
    workspace={1}
    id={7}
    backHref="/w/1/conversations"
    onChanged={() => {}}
    streams={fakeStreams().factory}
    embedApps={false}
  />
)

const choose =
  (pending: { value: boolean }, status = 200) =>
  () => {
    if (status === 200) pending.value = false
    return status === 200
      ? { body: conversation({ held_parts_pending: undefined }) }
      : { status, body: { error: 'x', code: 'conversation_no_held_parts' } }
  }

test('the owner confirms before the hidden replies are shown, and the notice goes away once they are', async () => {
  const pending = { value: true }
  const calls = fakeFetch({
    ...MODELS,
    'GET /api/workspaces/1/conversations/7': () => ({
      body: conversation({ held_parts_pending: pending.value || undefined }),
    }),
    'POST /api/workspaces/1/conversations/7/held-parts': choose(pending),
  })
  render(view())
  expect(await screen.findByText('Some of this conversation is hidden from the people you shared it with')).toBeTruthy()

  fireEvent.click(screen.getByRole('button', { name: 'Show them…' }))
  const dialog = await screen.findByRole('alertdialog', { name: 'Show the hidden replies to its readers?' })
  expect(within(dialog).getByText(/will see the agent’s replies that are hidden from them now/)).toBeTruthy()
  expect(within(dialog).getByText(/public link stays off/)).toBeTruthy()
  fireEvent.click(within(dialog).getByRole('button', { name: 'Cancel' }))
  await waitFor(() => expect(screen.queryByRole('alertdialog')).toBeNull())
  expect(calls.some(isNonPresencePost)).toBe(false)

  fireEvent.click(screen.getByRole('button', { name: 'Show them…' }))
  fireEvent.click(within(await screen.findByRole('alertdialog')).getByRole('button', { name: 'Show the replies' }))
  await waitFor(() =>
    expect(screen.queryByText('Some of this conversation is hidden from the people you shared it with')).toBeNull(),
  )
  expect(calls.filter(isNonPresencePost).map((c) => c.body)).toEqual([{ choice: 'show' }])
})

test('stopping the sharing asks first and sends the other choice', async () => {
  const pending = { value: true }
  const calls = fakeFetch({
    ...MODELS,
    'GET /api/workspaces/1/conversations/7': () => ({
      body: conversation({ held_parts_pending: pending.value || undefined }),
    }),
    'POST /api/workspaces/1/conversations/7/held-parts': choose(pending),
  })
  render(view())
  fireEvent.click(await screen.findByRole('button', { name: 'Stop sharing' }))
  const dialog = await screen.findByRole('alertdialog', { name: 'Stop sharing this conversation?' })
  expect(calls.some(isNonPresencePost)).toBe(false)
  fireEvent.click(within(dialog).getByRole('button', { name: 'Stop sharing' }))
  await waitFor(() => expect(calls.filter(isNonPresencePost).map((c) => c.body)).toEqual([{ choice: 'stop_sharing' }]))
})

test('a choice that is no longer waiting says so and keeps the notice', async () => {
  const pending = { value: true }
  fakeFetch({
    ...MODELS,
    'GET /api/workspaces/1/conversations/7': { body: conversation() },
    'POST /api/workspaces/1/conversations/7/held-parts': choose(pending, 409),
  })
  render(view())
  fireEvent.click(await screen.findByRole('button', { name: 'Show them…' }))
  fireEvent.click(within(await screen.findByRole('alertdialog')).getByRole('button', { name: 'Show the replies' }))
  expect(await screen.findByText('Nothing in this conversation is waiting for your choice any more.')).toBeTruthy()
  expect(screen.getByRole('button', { name: 'Show them…' })).toBeTruthy()
})

test('a reader is never offered the choice', async () => {
  fakeFetch({
    ...MODELS,
    'GET /api/workspaces/1/conversations/7': { body: conversation({ role: 'viewer', owner: { id: 2, name: 'Bo' } }) },
  })
  render(view())
  await screen.findByRole('button', { name: 'Continue in my own copy' })
  expect(screen.queryByRole('button', { name: 'Show them…' })).toBeNull()
  expect(screen.queryByRole('button', { name: 'Stop sharing' })).toBeNull()
})

test('in Portuguese the notice and the dialog use the translated words', async () => {
  fakeFetch({ ...MODELS, 'GET /api/workspaces/1/conversations/7': { body: conversation() } })
  await act(() => setPreferences({ user: 'pt-BR' }))
  try {
    render(view())
    const held = ptBR.conversations.share.held
    expect(await screen.findByText(held.title)).toBeTruthy()
    fireEvent.click(screen.getByRole('button', { name: held.show }))
    const dialog = await screen.findByRole('alertdialog', { name: held.showTitle })
    expect(within(dialog).getByText(held.showBody)).toBeTruthy()
  } finally {
    await act(() => setPreferences({ user: null }))
  }
})
