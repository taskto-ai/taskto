// @vitest-environment jsdom

import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'
import { ComputersContext } from '../browser/computers'
import { rememberLogin } from '../offline/pendingSignOut'
import { beginSession, endSession } from '../session'
import { type Call, fakeFetch, fakeStreams } from '../test/fakes'
import { ConversationStart } from './ConversationStart'
import { ConversationView } from './ConversationView'
import { replyFailure } from './replyFailure'
import { RECONNECT_NOTICE_MS, StreamState } from './StateNotices'
import { transcript } from './transcript'

const BASE = '/api/workspaces/1/conversations/7'
const ARCHIVED =
  'This conversation is archived: it is out of the main list and nothing can be added. Unarchive it to write in it again.'

const conversation = (over: Record<string, unknown> = {}) => ({
  id: 7,
  workspace_id: 1,
  title: 'Talk',
  archived_at: null,
  created_at: '2026-11-18T10:00:00.000Z',
  updated_at: '2026-11-18T10:00:00.000Z',
  role: 'owner',
  owner: { id: 1, name: 'Ana' },
  ...over,
})

const MODELS = {
  'GET /api/workspaces/1/models': {
    body: {
      providers: [{ provider: 'script', name: 'Scripted', scope: 'instance', models: [{ id: 's', name: 'S' }] }],
    },
  },
  [`GET ${BASE}/model`]: { body: { provider: 'script', model_id: 's' } },
}

beforeEach(() => window.history.replaceState(null, '', '/w/1/conversations/7'))
afterEach(() => {
  cleanup()
  endSession()
  vi.useRealTimers()
  vi.unstubAllGlobals()
})

type Routes = Record<string, Parameters<typeof fakeFetch>[0][string]>

async function show(
  routes: Routes,
  entries: unknown[] = [],
  options: { computers?: boolean; buildHref?: string } = {},
) {
  const calls = fakeFetch({ ...MODELS, ...routes })
  const { sources, factory } = fakeStreams()
  render(
    <ComputersContext value={options.computers === true}>
      <ConversationView
        workspace={1}
        id={7}
        backHref="/w/1/conversations"
        buildHref={options.buildHref}
        onChanged={() => {}}
        streams={factory}
      />
    </ComputersContext>,
  )
  await waitFor(() => expect(sources).toHaveLength(1))
  act(() => sources[0].open())
  act(() => sources[0].send({ type: 'value', value: { entries, docs: {} } }))
  return { calls, sources }
}

test.each([
  ['the conversation is too long for the model', 'This model supports a context window of 8192 tokens', 'too_long'],
  ['a usage limit', 'rate limit reached', 'limit'],
  ['a refused key', '401 Unauthorized: invalid x-api-key', 'sign_in'],
  ['a service that is down', '503 Service Unavailable', 'unavailable'],
  ['text it cannot place', 'weird upstream boom', 'other'],
  ['no text', undefined, 'other'],
] as const)('a reply that failed on %s is told apart as %s', (_name, said, kind) => {
  expect(replyFailure(said)).toBe(kind)
})

test.each([
  ['context length', 'too_long'],
  ['rate limit', 'limit'],
  ['unauthorized', 'sign_in'],
  ['unavailable', 'unavailable'],
] as const)(
  'the neutral phrase %s the server gives a shared reader in the provider’s place is told apart as %s',
  (said, kind) => {
    expect(replyFailure(said)).toBe(kind)
  },
)

test.each([
  ['limit', 'limit'],
  ['too_long', 'too_long'],
  ['sign_in', 'sign_in'],
  ['unavailable', 'unavailable'],
] as const)(
  'a reason of %s that the server carried is the reply failure %s, whatever the stored text says',
  (code, kind) => {
    expect(replyFailure('401: {"message":"upstream [redacted] from [redacted]"}', code)).toBe(kind)
  },
)

test.each([['rate_limit'], ['other'], [''], [429], [null], ['<b>limit</b>']])(
  'a reason of %j that is not in the closed set is ignored and the old classifier decides',
  (code) => {
    expect(replyFailure('401: {"message":"upstream [redacted]"}', code)).toBe('sign_in')
  },
)

test('a failed reply whose redacted text lost its 429 still says the usage limit was reached, from the carried reason', () => {
  const failed = (extra: object) =>
    transcript({
      entries: [
        {
          id: 1,
          kind: 'pi.assistant',
          model: [
            {
              role: 'assistant',
              content: [],
              stopReason: 'error',
              errorMessage: '401: {"message":"upstream [redacted] from [redacted]"}',
              ...extra,
            },
          ],
        },
      ],
    }).messages[0]
  expect(failed({ failureReason: 'limit' }).error).toMatch(/usage limit was reached/)
  expect(failed({}).error).toMatch(/refused the sign-in/)
})

test('a failed reply says why in our words and keeps the provider text as detail, never as the headline', () => {
  const failed = (errorMessage: string) =>
    transcript({
      entries: [
        { id: 1, kind: 'pi.assistant', model: [{ role: 'assistant', content: [], stopReason: 'error', errorMessage }] },
      ],
    }).messages[0]
  const known = failed('429 too many requests')
  expect(known.error).toMatch(/usage limit was reached/)
  expect(known.detail).toBe('429 too many requests')
  const unknown = failed('weird upstream boom')
  expect(unknown.error).toBe('The model didn’t answer. Try again, or ask a different model to answer the same message.')
  expect(unknown.error).not.toContain('weird')
  expect(unknown.detail).toBe('weird upstream boom')
})

test('a reply the person stopped says what to do next and has no provider detail', () => {
  const stopped = transcript({
    entries: [
      {
        id: 1,
        kind: 'pi.assistant',
        model: [{ role: 'assistant', content: [], stopReason: 'aborted', errorMessage: 'Request was aborted' }],
      },
    ],
  }).messages[0]
  expect(stopped.stopped).toBe(true)
  expect(stopped.error).toBeUndefined()
  expect(stopped.detail).toBeUndefined()
})

test('a failed reply shows the reason and the provider text, and the continue bar says what another model does', async () => {
  await show(
    {
      [`GET ${BASE}`]: { body: conversation() },
      [`GET ${BASE}/continue-models`]: { body: { providers: [] } },
    },
    [
      { id: 1, kind: 'pi.user', model: [{ role: 'user', content: 'Plan the week' }] },
      {
        id: 2,
        kind: 'pi.assistant',
        model: [{ role: 'assistant', content: [], stopReason: 'error', errorMessage: 'rate limit reached' }],
      },
    ],
  )
  await screen.findByText(/usage limit was reached/)
  expect(screen.getByText('The model said: rate limit reached')).toBeTruthy()
  expect(await screen.findByLabelText('Answer with another model…')).toBeTruthy()
  expect(
    screen.getByText('Another model answers the same message again. The conversation’s history is kept.'),
  ).toBeTruthy()
  expect(screen.queryByText('Continue on…')).toBeNull()
})

test.each(['viewer', 'participant'])(
  'a failed reply shows %s only our sentence, never the provider text with an address or a URL',
  async (role) => {
    const said = 'connect ECONNREFUSED 10.1.2.3:9000 at http://models.corp.internal/v1'
    await show({ [`GET ${BASE}`]: { body: conversation({ role, owner: { id: 5, name: 'Eve' } }) } }, [
      { id: 1, kind: 'pi.user', model: [{ role: 'user', content: 'Plan the week' }] },
      {
        id: 2,
        kind: 'pi.assistant',
        model: [{ role: 'assistant', content: [], stopReason: 'error', errorMessage: said }],
      },
    ])
    await screen.findByText(/service isn’t answering right now/)
    expect(screen.queryByText(/The model said/)).toBeNull()
    expect(document.body.textContent).not.toContain('10.1.2.3')
    expect(document.body.textContent).not.toContain('corp.internal')
  },
)

const everything = { reader: false, workspace: 1, providers: undefined, buildApps: true, browse: true, attach: true }

test.each([
  ['browse', 'Look something up in the agent’s browser'],
  ['buildApps', 'Build a small app for you'],
] as const)('an example needs its capability: %s is offered only when this setup has it', (key, line) => {
  const { rerender } = render(<ConversationStart {...everything} />)
  expect(screen.getByText(line)).toBeTruthy()
  rerender(<ConversationStart {...everything} {...{ [key]: false }} />)
  expect(screen.queryByText(line)).toBeNull()
  expect(screen.getByText('Find something in Files & Docs and summarise it')).toBeTruthy()
  expect(screen.getByText('Add a card to a board')).toBeTruthy()
})

test('attaching is mentioned only when files can be attached', () => {
  const { rerender } = render(<ConversationStart {...everything} />)
  expect(screen.getByText(/Use the attach button/)).toBeTruthy()
  rerender(<ConversationStart {...everything} attach={false} />)
  expect(screen.queryByText(/attach button/)).toBeNull()
  expect(screen.getByText('Mention a document, a person or another conversation with @.')).toBeTruthy()
})

test('a reader is offered no examples, and a setup with no model says to ask an admin', () => {
  const { rerender } = render(<ConversationStart {...everything} reader />)
  expect(screen.getByText('Nothing has been said in this conversation yet.')).toBeTruthy()
  expect(screen.queryByRole('list')).toBeNull()
  rerender(<ConversationStart {...everything} providers={[]} />)
  expect(screen.getByText('No AI service is set up for the agent yet.')).toBeTruthy()
  expect(screen.getByText('No agent is available yet. Ask a workspace admin to connect one.')).toBeTruthy()
  expect(screen.queryByRole('list')).toBeNull()
})

test('a new conversation of its owner shows examples, with the browser line only when the browser is on', async () => {
  const routes = {
    [`GET ${BASE}`]: { body: conversation() },
    [`GET ${BASE}/members`]: { body: { members: [] } },
    'GET /api/workspaces/1/spaces': { body: { spaces: [] } },
  }
  await show({ ...routes, 'GET /api/me/browser': { body: { enabled: false, browsers: null } } })
  await screen.findByText('Add a card to a board')
  expect(screen.queryByText('Look something up in the agent’s browser')).toBeNull()
  cleanup()
  await show({ ...routes, 'GET /api/me/browser': { body: { enabled: true, browsers: null } } })
  expect(await screen.findByText('Look something up in the agent’s browser')).toBeTruthy()
})

const BROWSE = 'Look something up in the agent’s browser'
const BUILD = 'Build a small app for you'
const ATTACH = /Use the attach button/

const startRoutes = (over: Routes = {}): Routes => ({
  [`GET ${BASE}`]: { body: conversation() },
  [`GET ${BASE}/members`]: { body: { members: [] } },
  'GET /api/workspaces/1/spaces': { body: { spaces: [] } },
  'GET /api/me/browser': { body: { enabled: false, browsers: null } },
  ...over,
})

const privateSpace = { id: 3, workspace_id: 1, kind: 'private', name: 'Mine', archived_at: null, access: 'write' }

test('paired computers alone do not offer the browser example: the agent browser must be on', async () => {
  await show(startRoutes(), [], { computers: true })
  await screen.findByText('Add a card to a board')
  expect(screen.queryByText(BROWSE)).toBeNull()
  cleanup()
  await show(startRoutes({ 'GET /api/me/browser': { body: { enabled: true, browsers: null } } }), [], {
    computers: true,
  })
  expect(await screen.findByText(BROWSE)).toBeTruthy()
})

test('the view offers the build example only with the app builder reachable', async () => {
  await show(startRoutes())
  await screen.findByText('Add a card to a board')
  expect(screen.queryByText(BUILD)).toBeNull()
  cleanup()
  await show(startRoutes(), [], { buildHref: '/w/1/apps/new' })
  expect(await screen.findByText(BUILD)).toBeTruthy()
})

test('the view mentions attaching only where the owner has a private space to attach into', async () => {
  await show(startRoutes())
  await screen.findByText('Add a card to a board')
  expect(screen.queryByText(ATTACH)).toBeNull()
  cleanup()
  await show(startRoutes({ 'GET /api/workspaces/1/spaces': { body: { spaces: [privateSpace] } } }))
  expect(await screen.findByText(ATTACH)).toBeTruthy()
})

test('an empty archived conversation does not point at an attach button that is off', async () => {
  await show(
    archivedRoutes('owner', {
      [`GET ${BASE}/members`]: { body: { members: [] } },
      'GET /api/workspaces/1/spaces': { body: { spaces: [privateSpace] } },
      'GET /api/me/browser': { body: { enabled: false, browsers: null } },
    }),
  )
  await screen.findByText(ARCHIVED)
  const attach = await screen.findByRole('button', { name: 'Attach files' })
  expect(attach.getAttribute('aria-disabled')).toBe('true')
  expect(screen.queryByText(ATTACH)).toBeNull()
})

test('a conversation shared to read shows no examples to its viewer', async () => {
  await show({ [`GET ${BASE}`]: { body: conversation({ role: 'viewer', owner: { id: 5, name: 'Eve' } }) } })
  await screen.findByText('Nothing has been said in this conversation yet.')
  expect(screen.queryByText('Add a card to a board')).toBeNull()
})

test('a lost connection says nothing is lost, only after it lasted, and goes when the stream is back', () => {
  vi.useFakeTimers()
  const { rerender } = render(<StreamState status="live" unreadable={false} />)
  rerender(<StreamState status="reconnecting" unreadable={false} />)
  act(() => vi.advanceTimersByTime(RECONNECT_NOTICE_MS - 1))
  expect(screen.queryByText(/Nothing is lost/)).toBeNull()
  act(() => vi.advanceTimersByTime(1))
  expect(screen.getByText('Reconnecting…')).toBeTruthy()
  expect(screen.getByText(/The agent keeps working/)).toBeTruthy()
  expect(screen.getAllByRole('status')).toHaveLength(1)
  rerender(<StreamState status="live" unreadable={false} />)
  expect(screen.queryByText(/Nothing is lost/)).toBeNull()
  expect(screen.getByRole('status').textContent).toBe('Live')
})

test('a blink after a told recovery does not say the recovery again', () => {
  vi.useFakeTimers()
  const { rerender } = render(<StreamState status="reconnecting" unreadable={false} />)
  act(() => vi.advanceTimersByTime(RECONNECT_NOTICE_MS))
  rerender(<StreamState status="live" unreadable={false} />)
  expect(screen.getByRole('status').textContent).toBe('Live')
  rerender(<StreamState status="reconnecting" unreadable={false} />)
  rerender(<StreamState status="live" unreadable={false} />)
  expect(screen.getByRole('status').textContent).toBe('')
})

test('a blink of reconnecting that ends before the delay says nothing', () => {
  vi.useFakeTimers()
  const { rerender } = render(<StreamState status="reconnecting" unreadable={false} />)
  act(() => vi.advanceTimersByTime(RECONNECT_NOTICE_MS - 100))
  rerender(<StreamState status="live" unreadable={false} />)
  act(() => vi.advanceTimersByTime(RECONNECT_NOTICE_MS))
  expect(screen.getByRole('status').textContent).toBe('')
})

test('a browser that is offline keeps the one reconnecting line and leaves the offline line to the shell', () => {
  vi.useFakeTimers()
  const online = vi.spyOn(window.navigator, 'onLine', 'get').mockReturnValue(false)
  render(<StreamState status="reconnecting" unreadable={false} />)
  act(() => vi.advanceTimersByTime(RECONNECT_NOTICE_MS))
  expect(screen.getByText('Reconnecting…')).toBeTruthy()
  expect(screen.getByText(/Nothing is lost/)).toBeTruthy()
  expect(screen.queryByText(/offline/)).toBeNull()
  online.mockRestore()
})

test('a conversation that is gone says why and links back to the list, once', async () => {
  await show({ [`GET ${BASE}`]: { status: 404, body: { error: 'no', code: 'conversation_not_found' } } })
  const alert = await screen.findByRole('alert')
  expect(within(alert).getByText('You can’t open this conversation any more')).toBeTruthy()
  expect(within(alert).getByText(/deleted, or its owner may have stopped sharing/)).toBeTruthy()
  expect(within(alert).getByRole('link', { name: 'Back to conversations' }).getAttribute('href')).toBe(
    '/w/1/conversations',
  )
  expect(screen.getAllByRole('alert')).toHaveLength(1)
})

const archivedRoutes = (role: string, extra: Routes = {}): Routes => ({
  [`GET ${BASE}`]: {
    body: conversation({ role, archived_at: '2026-11-18T11:00:00.000Z', owner: { id: 1, name: 'Ana' } }),
  },
  ...extra,
})

const patches = (calls: Call[]) => calls.filter((c) => c.method === 'PATCH')

test('an archived conversation gives its owner an Unarchive button that sends one request while it is held', async () => {
  let release: () => void = () => {}
  const { calls } = await show(
    archivedRoutes('owner', {
      [`PATCH ${BASE}`]: () =>
        new Promise((done) => {
          release = () => done({ body: conversation() })
        }),
    }),
  )
  await screen.findByText(ARCHIVED)
  const button = await screen.findByRole('button', { name: 'Unarchive' })
  fireEvent.click(button)
  await waitFor(() => expect(patches(calls)).toHaveLength(1))
  expect(screen.getByRole('button', { name: /Unarchive/ }).getAttribute('aria-busy')).toBe('true')
  fireEvent.click(screen.getByRole('button', { name: /Unarchive/ }))
  expect(patches(calls)).toHaveLength(1)
  expect(patches(calls)[0].body).toEqual({ archived: false })
  await act(async () => release())
})

test('an Unarchive that fails says why in the shared words and can be tried again', async () => {
  let fail = true
  const { calls } = await show(
    archivedRoutes('owner', {
      [`PATCH ${BASE}`]: () => (fail ? { status: 503, body: { error: 'down' } } : { body: conversation() }),
    }),
  )
  fireEvent.click(await screen.findByRole('button', { name: 'Unarchive' }))
  await screen.findByText(/The server answered, but the service is unavailable/)
  fail = false
  fireEvent.click(screen.getByRole('button', { name: 'Unarchive' }))
  await waitFor(() => expect(patches(calls)).toHaveLength(2))
  await waitFor(() => expect(screen.queryByText(/The server answered, but the service is unavailable/)).toBeNull())
})

test('a person who may write but does not own an archived conversation is told whom to ask and gets no button', async () => {
  await show(archivedRoutes('participant'))
  await screen.findByText('This conversation is archived. Ask Ana to unarchive it if you want to write in it again.')
  expect(screen.queryByRole('button', { name: 'Unarchive' })).toBeNull()
})

const replacements = [
  [
    'another account signs in',
    () => {
      endSession()
      beginSession(2)
    },
  ],
  [
    'the same account signs in again',
    () => {
      rememberLogin(1, 'second', 2)
    },
  ],
] as const

const outcomes = [
  ['succeeds', () => ({ body: conversation() })],
  ['fails', () => ({ status: 503, body: { error: 'down' } })],
] as const

test.each(replacements.flatMap(([who, replace]) => outcomes.map(([how, answer]) => ({ who, how, replace, answer }))))(
  'an Unarchive that $how after $who changes nothing for the new login',
  async ({ replace, answer }) => {
    rememberLogin(1, 'first', 1)
    beginSession(1)
    let release: () => void = () => {}
    const changed = vi.fn()
    const calls = fakeFetch({
      ...MODELS,
      ...archivedRoutes('owner', {
        [`PATCH ${BASE}`]: () =>
          new Promise((done) => {
            release = () => done(answer())
          }),
      }),
    })
    const { sources, factory } = fakeStreams()
    render(
      <ConversationView workspace={1} id={7} backHref="/w/1/conversations" onChanged={changed} streams={factory} />,
    )
    await waitFor(() => expect(sources).toHaveLength(1))
    act(() => sources[0].open())
    fireEvent.click(await screen.findByRole('button', { name: 'Unarchive' }))
    await waitFor(() => expect(patches(calls)).toHaveLength(1))
    replace()
    await act(async () => release())
    expect(changed).not.toHaveBeenCalled()
    expect(screen.queryByText(/The server answered, but the service is unavailable/)).toBeNull()
    expect(screen.getByRole('button', { name: /Unarchive/ }).getAttribute('aria-busy')).toBe('true')
    localStorage.removeItem('taskto:login')
  },
)
