// @vitest-environment jsdom

import { act, cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'
import { endSession } from '../session'
import { isNonPresencePost, isNonPresenceWrite } from '../test/chatRequests'
import { type Call, fakeFetch, fakeStreams } from '../test/fakes'
import { ConversationView } from './ConversationView'

const BASE = '/api/workspaces/1/conversations/7'
const WAITS = '/api/me/nodes/waits?workspace=1&conversation=7'

const conversation = (role = 'owner') => ({
  id: 7,
  workspace_id: 1,
  title: 'Talk',
  archived_at: null,
  created_at: '2026-11-18T10:00:00.000Z',
  updated_at: '2026-11-18T10:00:00.000Z',
  role,
  owner: { id: 1, name: 'Ana' },
})

const models = {
  providers: [
    { provider: 'cli-claude', name: 'Claude Code', scope: 'cli', models: [{ id: 'default', name: 'Default' }] },
  ],
}

const asked = { id: 1, kind: 'pi.user', model: [{ role: 'user', content: 'Plan the week' }] }
const failed = {
  id: 2,
  kind: 'pi.assistant',
  model: [{ role: 'assistant', content: [], stopReason: 'error', errorMessage: 'your computer is offline' }],
}

const offer = { waits: [], offer: { node: 4, name: 'Studio' } }
const waiting = {
  waits: [
    {
      id: 9,
      node: 4,
      node_name: 'Studio',
      workspace: 1,
      conversation: 7,
      entry: 2,
      created_at: '2026-12-16T10:00:00Z',
      expires_at: '2026-12-17T10:00:00Z',
    },
  ],
  offer: null,
}

beforeEach(() => {
  window.history.replaceState(null, '', '/w/1/conversations/7')
})
afterEach(() => {
  cleanup()
  endSession()
  vi.unstubAllGlobals()
})

async function show(
  extra: Record<string, Parameters<typeof fakeFetch>[0][string]>,
  role = 'owner',
  first: unknown = asked,
) {
  const calls = fakeFetch({
    [`GET ${BASE}`]: { body: conversation(role) },
    'GET /api/workspaces/1/models': { body: models },
    [`GET ${BASE}/model`]: { body: { provider: 'cli-claude', model_id: 'default' } },
    'GET /api/me/cli-accounts': { body: { enabled: true, accounts: [] } },
    [`GET ${BASE}/continue-models`]: { body: { providers: [] } },
    ...extra,
  })
  const { sources, factory } = fakeStreams()
  render(<ConversationView workspace={1} id={7} backHref="/w/1/conversations" onChanged={() => {}} streams={factory} />)
  await screen.findByRole('heading', { name: 'Talk' })
  await waitFor(() => expect(sources).toHaveLength(1))
  act(() => sources[0].open())
  act(() => sources[0].send({ type: 'value', value: { entries: [first, failed], docs: {} } }))
  return calls
}

const writes = (calls: Call[]) => calls.filter(isNonPresenceWrite).map((c) => `${c.method} ${c.path}`)

test('a failed message of an offline computer offers to run when it connects, and sends the message once', async () => {
  const calls = await show({
    [`GET ${WAITS}`]: { body: offer },
    'POST /api/me/nodes/4/waits': { status: 201, body: waiting.waits[0] },
  })
  fireEvent.click(await screen.findByRole('button', { name: 'Run when Studio connects' }))
  await waitFor(() => expect(writes(calls)).toEqual(['POST /api/me/nodes/4/waits']))
  expect(calls.find(isNonPresencePost)?.body).toEqual({
    workspace: 1,
    conversation: 7,
    entry: 2,
    content: 'Plan the week',
    hours: 24,
  })
})

test('a message that is waiting says so, and the wait can be canceled', async () => {
  const calls = await show({
    [`GET ${WAITS}`]: { body: waiting },
    'DELETE /api/me/nodes/4/waits/9': { status: 204 },
  })
  await screen.findByText(/Waiting for Studio/)
  expect(screen.queryByRole('button', { name: 'Run when Studio connects' })).toBeNull()
  fireEvent.click(screen.getByRole('button', { name: 'Cancel the wait' }))
  await waitFor(() => expect(writes(calls)).toEqual(['DELETE /api/me/nodes/4/waits/9']))
})

test('nothing is offered when no computer is waited for', async () => {
  await show({ [`GET ${WAITS}`]: { body: { waits: [], offer: null } } })
  await screen.findByText(/your computer is offline/)
  expect(screen.queryByRole('button', { name: /Run when/ })).toBeNull()
  expect(screen.queryByText(/Waiting for/)).toBeNull()
})

test('a person it is shared with to read is offered no wait and nothing is asked', async () => {
  const calls = await show({ [`GET ${WAITS}`]: { body: offer } }, 'viewer')
  await screen.findByText('Plan the week')
  expect(screen.queryByRole('button', { name: /Run when/ })).toBeNull()
  expect(calls.filter((c) => c.path.startsWith('/api/me/nodes'))).toEqual([])
})

test('a refused wait says why and leaves the offer', async () => {
  await show({
    [`GET ${WAITS}`]: { body: offer },
    'POST /api/me/nodes/4/waits': { status: 409, body: { error: 'x', code: 'node_wait_limit' } },
  })
  fireEvent.click(await screen.findByRole('button', { name: 'Run when Studio connects' }))
  await screen.findByText(/Twenty messages are already waiting/)
  expect(screen.getByRole('button', { name: 'Run when Studio connects' })).toBeTruthy()
})

test('a message sent from a suggestion is not offered again as the owner’s own', async () => {
  const suggested = { ...asked, kind: 'taskto.input', data: { v: 1, author: 1, suggested_by: 2, suggestion: 5 } }
  const calls = await show({ [`GET ${WAITS}`]: { body: offer } }, 'owner', suggested)
  await screen.findByText(/your computer is offline/)
  expect(screen.queryByRole('button', { name: /Run when/ })).toBeNull()
  expect(calls.filter((c) => c.path.startsWith('/api/me/nodes'))).toEqual([])
})
