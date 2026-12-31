// @vitest-environment jsdom

import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'
import { setPreferences } from '../i18n'
import { beginSession, endSession } from '../session'
import { isNonPresenceWrite } from '../test/chatRequests'
import { fakeFetch, fakeStreams } from '../test/fakes'
import { ptBR } from '../test/locales'
import { ConversationsPage } from './ConversationsPage'
import { ConversationView } from './ConversationView'

const owner = { id: 1, name: 'Ana' }

const conversation = (over: Record<string, unknown> = {}) => ({
  id: 7,
  workspace_id: 1,
  title: 'Plans',
  archived_at: null,
  created_at: '2026-11-18T10:00:00.000Z',
  updated_at: '2026-11-18T10:00:00.000Z',
  cli_permissions: 'ask',
  role: 'owner',
  owner,
  ...over,
})

const person = (id: number, name: string, extra: Record<string, unknown> = {}) => ({
  id,
  email: `${name.toLowerCase()}@example.com`,
  name,
  role: 'member',
  joined_at: '2026-11-01T10:00:00.000Z',
  ...extra,
})

const workspaceMembers = {
  members: [person(1, 'Ana'), person(2, 'Bo'), person(3, 'Cy'), person(4, 'Di', { disabled: true })],
}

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

const view = (factory: ReturnType<typeof fakeStreams>['factory']) => (
  <ConversationView
    workspace={1}
    id={7}
    backHref="/w/1/conversations"
    onChanged={() => {}}
    streams={factory}
    embedApps={false}
  />
)

test('the owner shares with a member of the workspace and stops sharing again', async () => {
  let shared: { user: { id: number; name: string }; role: string; added_at: string }[] = [
    { user: { id: 3, name: 'Cy' }, role: 'viewer', added_at: '2026-11-19T10:00:00.000Z' },
  ]
  const calls = fakeFetch({
    ...MODELS,
    'GET /api/workspaces/1/conversations/7': { body: conversation() },
    'GET /api/workspaces/1/conversations/7/members': () => ({ body: { members: shared } }),
    'GET /api/workspaces/1/members': { body: workspaceMembers },
    'PUT /api/workspaces/1/conversations/7/members/2': () => {
      shared = [...shared, { user: { id: 2, name: 'Bo' }, role: 'viewer', added_at: '2026-11-19T11:00:00.000Z' }]
      return { body: shared[1] }
    },
    'DELETE /api/workspaces/1/conversations/7/members/3': () => {
      shared = shared.filter((m) => m.user.id !== 3)
      return { status: 204 }
    },
  })
  render(view(fakeStreams().factory))
  fireEvent.click(await screen.findByRole('button', { name: 'Share' }))
  const dialog = await screen.findByRole('dialog', { name: 'Share this conversation' })

  const people = await within(dialog).findByRole('list', { name: 'People it is shared with' })
  expect(within(people).getByText('Cy')).toBeTruthy()
  const picker = within(dialog).getByLabelText('Add a person') as HTMLSelectElement
  await waitFor(() => expect([...picker.options].map((o) => o.textContent)).toEqual(['Choose a member', 'Bo']))
  expect((within(dialog).getAllByRole('button', { name: 'Share' }).at(-1) as HTMLButtonElement).disabled).toBe(true)

  await waitFor(() => expect(picker.disabled).toBe(false))
  fireEvent.change(picker, { target: { value: '2' } })
  fireEvent.click(within(dialog).getAllByRole('button', { name: 'Share' }).at(-1) as HTMLElement)
  await waitFor(() => expect(within(dialog).getByText('Bo')).toBeTruthy())
  expect(calls.find((c) => c.method === 'PUT')?.body).toEqual({ role: 'viewer', private_reads: 'none' })
  expect(await within(dialog).findByText('There is no one else to add.')).toBeTruthy()
  expect(within(dialog).queryByText(/can already read/)).toBeNull()

  fireEvent.click(within(dialog).getByRole('button', { name: 'Stop sharing with Cy' }))
  await waitFor(() =>
    expect(within(within(dialog).getByRole('list', { name: 'People it is shared with' })).queryByText('Cy')).toBeNull(),
  )
  expect(calls.some((c) => c.method === 'DELETE' && c.path.endsWith('/members/3'))).toBe(true)
})

test('in Portuguese the picker with no one left to add does not say everyone can read it', async () => {
  fakeFetch({
    ...MODELS,
    'GET /api/workspaces/1/conversations/7': { body: conversation() },
    'GET /api/workspaces/1/conversations/7/members': {
      body: { members: [{ user: { id: 2, name: 'Bo' }, role: 'viewer', added_at: '2026-11-19T10:00:00.000Z' }] },
    },
    'GET /api/workspaces/1/members': { body: { members: [person(1, 'Ana'), person(2, 'Bo')] } },
  })
  await act(() => setPreferences({ user: 'pt-BR' }))
  try {
    render(view(fakeStreams().factory))
    fireEvent.click(await screen.findByRole('button', { name: ptBR.conversations.share.button }))
    const dialog = await screen.findByRole('dialog', { name: ptBR.conversations.share.title })
    expect(await within(dialog).findByText(ptBR.conversations.share.noOthers)).toBeTruthy()
    expect(ptBR.conversations.share.noOthers).toBe('Não há mais ninguém para adicionar.')
    expect(within(dialog).queryByText(/já podem/)).toBeNull()
  } finally {
    await act(() => setPreferences({ user: null }))
  }
})

test('a refused share says why and the list stays as it was', async () => {
  fakeFetch({
    ...MODELS,
    'GET /api/workspaces/1/conversations/7': { body: conversation() },
    'GET /api/workspaces/1/conversations/7/members': { body: { members: [] } },
    'GET /api/workspaces/1/members': { body: workspaceMembers },
    'PUT /api/workspaces/1/conversations/7/members/2': {
      status: 409,
      body: { error: 'too many', code: 'conversation_members_limit', params: { max: 50 } },
    },
  })
  render(view(fakeStreams().factory))
  fireEvent.click(await screen.findByRole('button', { name: 'Share' }))
  const dialog = await screen.findByRole('dialog', { name: 'Share this conversation' })
  const picker = within(dialog).getByLabelText('Add a person') as HTMLSelectElement
  await waitFor(() => expect(picker.options.length).toBe(3))
  await waitFor(() => expect(picker.disabled).toBe(false))
  fireEvent.change(picker, { target: { value: '2' } })
  fireEvent.click(within(dialog).getAllByRole('button', { name: 'Share' }).at(-1) as HTMLElement)
  expect(await within(dialog).findByText('A conversation can be shared with at most 50 people.')).toBeTruthy()
  expect(within(dialog).getByText('It isn’t shared with anyone.')).toBeTruthy()
})

test('a person it is shared with sees it read only: no composer, no rename, no share, and a notice', async () => {
  const calls = fakeFetch({
    ...MODELS,
    'GET /api/workspaces/1/conversations/7': { body: conversation({ role: 'viewer', owner: { id: 5, name: 'Eve' } }) },
  })
  const { sources, factory } = fakeStreams()
  render(view(factory))
  await screen.findByRole('heading', { name: 'Plans' })
  expect(await screen.findByText('Shared by Eve, read only')).toBeTruthy()
  await waitFor(() => expect(sources).toHaveLength(1))
  act(() => sources[0].open())

  expect(screen.queryByLabelText('Message')).toBeNull()
  expect(screen.queryByRole('button', { name: 'Send' })).toBeNull()
  expect(screen.queryByRole('button', { name: 'Share' })).toBeNull()
  expect(screen.queryByRole('button', { name: 'Rename' })).toBeNull()
  expect(screen.queryByRole('button', { name: 'Archive' })).toBeNull()
  expect(screen.queryByLabelText('Model')).toBeNull()
  expect(calls.some((c) => c.path.includes('cli-permissions'))).toBe(false)
  expect(calls.some((c) => c.method !== 'GET')).toBe(false)
})

test('nothing can be typed until the conversation says who it belongs to', async () => {
  let release: () => void = () => {}
  const held = new Promise<void>((resolve) => {
    release = resolve
  })
  fakeFetch({
    ...MODELS,
    'GET /api/workspaces/1/conversations/7': async () => {
      await held
      return { body: conversation({ role: 'viewer', owner: { id: 5, name: 'Eve' } }) }
    },
  })
  render(view(fakeStreams().factory))
  await screen.findByRole('region', { name: 'Conversation' })
  expect(screen.queryByLabelText('Message')).toBeNull()
  release()
  await screen.findByText('Shared by Eve, read only')
  expect(screen.queryByLabelText('Message')).toBeNull()
})

test('nothing can be typed while the role is unknown, even with the stream live, and a retry finds it', async () => {
  let owned = false
  const calls = fakeFetch({
    ...MODELS,
    'GET /api/workspaces/1/conversations/7': () =>
      owned
        ? { body: conversation({ role: 'viewer', owner: { id: 5, name: 'Eve' } }) }
        : { status: 500, body: { error: 'database is down', code: 'internal' } },
  })
  const { sources, factory } = fakeStreams()
  render(view(factory))
  await waitFor(() => expect(sources).toHaveLength(1))
  act(() => sources[0].open())
  await screen.findByRole('button', { name: 'Try again' })
  expect(screen.queryByLabelText('Message')).toBeNull()
  expect(screen.queryByRole('button', { name: 'Send' })).toBeNull()

  owned = true
  fireEvent.click(screen.getByRole('button', { name: 'Try again' }))
  await screen.findByText('Shared by Eve, read only')
  expect(screen.queryByLabelText('Message')).toBeNull()
  expect(calls.some((c) => c.method !== 'GET')).toBe(false)
})

test('the dialog reads who it is shared with each time it opens', async () => {
  let shared: unknown[] = []
  const calls = fakeFetch({
    ...MODELS,
    'GET /api/workspaces/1/conversations/7': { body: conversation() },
    'GET /api/workspaces/1/conversations/7/members': () => ({ body: { members: shared } }),
    'GET /api/workspaces/1/members': { body: workspaceMembers },
  })
  render(view(fakeStreams().factory))
  fireEvent.click(await screen.findByRole('button', { name: 'Share' }))
  const first = await screen.findByRole('dialog', { name: 'Share this conversation' })
  await within(first).findByText('It isn’t shared with anyone.')
  fireEvent.click(within(first).getByRole('button', { name: 'Done' }))
  await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())

  shared = [{ user: { id: 3, name: 'Cy' }, role: 'viewer', added_at: '2026-11-19T10:00:00.000Z' }]
  fireEvent.click(screen.getByRole('button', { name: 'Share' }))
  const again = await screen.findByRole('dialog', { name: 'Share this conversation' })
  expect(await within(again).findByRole('button', { name: 'Stop sharing with Cy' })).toBeTruthy()
  expect(calls.filter((c) => c.path === '/api/workspaces/1/conversations/7/members')).toHaveLength(3)
})

test('the owner has the composer and no read only notice', async () => {
  fakeFetch({ ...MODELS, 'GET /api/workspaces/1/conversations/7': { body: conversation() } })
  render(view(fakeStreams().factory))
  expect(await screen.findByLabelText('Message')).toBeTruthy()
  expect(screen.queryByText(/read only/)).toBeNull()
  expect(screen.getByRole('button', { name: 'Plans' })).toBeTruthy()
})

test('the list switches to what others have shared, with their names', async () => {
  const calls = fakeFetch({
    'GET /api/workspaces/1/conversations': { body: { conversations: [conversation({ id: 1, title: 'Own' })] } },
    'GET /api/workspaces/1/conversations?shared=true': {
      body: {
        conversations: [conversation({ id: 9, title: 'Theirs', role: 'viewer', owner: { id: 5, name: 'Eve' } })],
      },
    },
  })
  window.history.replaceState(null, '', '/w/1/conversations')
  render(<ConversationsPage workspace={1} />)
  await screen.findByText('Own')
  expect(screen.queryByText(/Shared by/)).toBeNull()

  fireEvent.click(screen.getByRole('radio', { name: 'Shared with me' }))
  await screen.findByText('Theirs')
  expect(screen.queryByText('Own')).toBeNull()
  expect(screen.getByText(/Shared by Eve/)).toBeTruthy()
  expect(screen.getByRole('heading', { name: 'Shared with me' })).toBeTruthy()
  expect(calls.some((c) => c.path === '/api/workspaces/1/conversations?shared=true')).toBe(true)
})

test('nothing shared says so', async () => {
  fakeFetch({
    'GET /api/workspaces/1/conversations': { body: { conversations: [] } },
    'GET /api/workspaces/1/conversations?shared=true': { body: { conversations: [] } },
  })
  window.history.replaceState(null, '', '/w/1/conversations')
  render(<ConversationsPage workspace={1} />)
  await screen.findByRole('heading', { name: 'Ask the agent' })
  fireEvent.click(screen.getByRole('radio', { name: 'Shared with me' }))
  expect(await screen.findByText('Nobody has shared a conversation with you.')).toBeTruthy()
})

test('shared and archived together say nothing archived is shared', async () => {
  fakeFetch({
    'GET /api/workspaces/1/conversations': { body: { conversations: [] } },
    'GET /api/workspaces/1/conversations?shared=true': { body: { conversations: [] } },
    'GET /api/workspaces/1/conversations?archived=true&shared=true': { body: { conversations: [] } },
  })
  window.history.replaceState(null, '', '/w/1/conversations')
  render(<ConversationsPage workspace={1} />)
  await screen.findByRole('heading', { name: 'Ask the agent' })
  fireEvent.click(screen.getByRole('radio', { name: 'Shared with me' }))
  fireEvent.click(screen.getByRole('button', { name: 'Shared archive' }))
  expect(await screen.findByText('No archived conversations shared with you.')).toBeTruthy()
  expect(screen.queryByText('Nobody has shared a conversation with you.')).toBeNull()
})

test('a participant can mention a conversation reader in a message', async () => {
  fakeFetch({
    ...MODELS,
    'GET /api/workspaces/1/conversations/7': { body: conversation({ role: 'participant' }) },
    'GET /api/workspaces/1/conversations/7/members': {
      body: { members: [{ user: { id: 2, name: 'Bo' }, role: 'viewer', added_at: '2026-11-19T10:00:00.000Z' }] },
    },
  })
  render(view(fakeStreams().factory))
  fireEvent.click(await screen.findByRole('button', { name: 'Mention a person, agent, document or conversation' }))
  fireEvent.click(await screen.findByRole('option', { name: 'Bo' }))
  expect((screen.getByLabelText('Message') as HTMLTextAreaElement).value).toBe('@[Bo](user:2) ')
  expect(screen.queryByText('This conversation is read-only.')).toBeNull()
  expect(screen.queryByLabelText('Model')).toBeNull()
})

test('a participant who sends a mention to someone outside the conversation makes no owner-only read and sees no name', async () => {
  const calls = fakeFetch({
    ...MODELS,
    'GET /api/workspaces/1/conversations/7': { body: conversation({ role: 'participant' }) },
    'GET /api/workspaces/1/conversations/7/members': {
      body: { members: [{ user: { id: 2, name: 'Bo' }, role: 'viewer', added_at: '2026-11-19T10:00:00.000Z' }] },
    },
    'GET /api/workspaces/1/members': { body: workspaceMembers },
    'POST /api/workspaces/1/conversations/7/messages': { status: 202, body: { submission_id: 1, not_notified: [3] } },
  })
  render(view(fakeStreams().factory))
  await screen.findByLabelText('Message')
  fireEvent.change(screen.getByLabelText('Message'), { target: { value: 'hi @[Cy](user:3)' } })
  fireEvent.click(screen.getByRole('button', { name: 'Send' }))
  expect(await screen.findByText(/1 mentioned person can’t see this conversation/)).toBeTruthy()
  expect(screen.getByText(/only its owner can share it/)).toBeTruthy()
  expect(screen.queryByText(/Cy/)).toBeNull()
  expect(screen.queryByRole('button', { name: 'Share with them' })).toBeNull()
  expect(calls.filter((c) => c.path === '/api/workspaces/1/members' || c.path.endsWith('/share-availability'))).toEqual(
    [],
  )
})

test('a roster refresh stops offering removed members and drops stale results on failure', async () => {
  let roster: 'initial' | 'changed' | 'failed' = 'initial'
  fakeFetch({
    ...MODELS,
    'GET /api/workspaces/1/conversations/7': { body: conversation() },
    'GET /api/workspaces/1/conversations/7/members': () => {
      if (roster === 'failed') return { status: 500, body: { error: 'unavailable', code: 'internal' } }
      return {
        body: {
          members: [
            { user: { id: 2, name: roster === 'initial' ? 'Bo' : 'Beatrice' }, role: 'viewer', added_at: '2026-11-19' },
            ...(roster === 'initial' ? [{ user: { id: 3, name: 'Cy' }, role: 'viewer', added_at: '2026-11-19' }] : []),
          ],
        },
      }
    },
  })
  const { sources, factory } = fakeStreams()
  render(view(factory))
  act(() => sources[0].open())
  fireEvent.click(await screen.findByRole('button', { name: 'Mention a person, agent, document or conversation' }))
  expect(await screen.findByRole('option', { name: 'Cy' })).toBeTruthy()

  roster = 'changed'
  fireEvent.focus(window)
  expect(await screen.findByRole('option', { name: 'Beatrice' })).toBeTruthy()
  expect(screen.queryByRole('option', { name: 'Cy' })).toBeNull()

  roster = 'failed'
  fireEvent.focus(window)
  await waitFor(() => expect(screen.queryByRole('option', { name: 'Beatrice' })).toBeNull())
})

test.each(['viewer', 'participant'])('a %s can continue privately without sending a turn', async (role) => {
  beginSession(2)
  const calls = fakeFetch({
    ...MODELS,
    'GET /api/workspaces/1/conversations/7': { body: conversation({ role }) },
    'POST /api/workspaces/1/conversations/7/copy': {
      status: 201,
      body: conversation({ id: 8, owner: { id: 2, name: 'Bo' } }),
    },
  })
  render(view(fakeStreams().factory))
  fireEvent.click(await screen.findByRole('button', { name: 'Continue in my own copy' }))
  await waitFor(() => expect(window.location.pathname).toBe('/w/1/conversations/8'))
  expect(calls.filter((c) => c.method !== 'GET')).toEqual([
    { method: 'POST', path: '/api/workspaces/1/conversations/7/copy', body: {} },
  ])
})

test('a failed copy leaves the guest in place with the translated reason', async () => {
  const calls = fakeFetch({
    ...MODELS,
    'GET /api/workspaces/1/conversations/7': { body: conversation({ role: 'viewer' }) },
    'POST /api/workspaces/1/conversations/7/copy': {
      status: 409,
      body: { code: 'conversation_copy_empty', error: 'empty' },
    },
  })
  render(view(fakeStreams().factory))
  fireEvent.click(await screen.findByRole('button', { name: 'Continue in my own copy' }))
  expect(await screen.findByText('There are no messages or replies to copy yet.')).toBeTruthy()
  expect(window.location.pathname).toBe('/w/1/conversations/7')
  expect(calls.filter((c) => c.method !== 'GET')).toHaveLength(1)
})

test('a guest confirms leaving and only removes their own membership', async () => {
  beginSession(2)
  const calls = fakeFetch({
    ...MODELS,
    'GET /api/workspaces/1/conversations/7': { body: conversation({ role: 'participant' }) },
    'DELETE /api/workspaces/1/conversations/7/members/2': { status: 204 },
  })
  render(view(fakeStreams().factory))
  fireEvent.click(await screen.findByRole('button', { name: 'Leave' }))
  const dialog = await screen.findByRole('alertdialog')
  expect(calls.filter((c) => c.method !== 'GET')).toHaveLength(0)
  fireEvent.click(within(dialog).getByRole('button', { name: 'Leave' }))
  await waitFor(() => expect(window.location.pathname).toBe('/w/1/conversations'))
  expect(calls.filter((c) => c.method !== 'GET')).toEqual([
    { method: 'DELETE', path: '/api/workspaces/1/conversations/7/members/2', body: undefined },
  ])
})

test('sharing defaults to read only and an owner can grant or withdraw participation', async () => {
  let role = ''
  const calls = fakeFetch({
    ...MODELS,
    'GET /api/workspaces/1/conversations/7': { body: conversation() },
    'GET /api/workspaces/1/members': { body: workspaceMembers },
    'GET /api/workspaces/1/conversations/7/members': () => ({
      body: { members: role ? [{ user: { id: 2, name: 'Bo' }, role }] : [] },
    }),
    'PUT /api/workspaces/1/conversations/7/members/2': (call) => {
      role = (call.body as { role: string }).role
      return { body: { role, user: { id: 2, name: 'Bo' } } }
    },
  })
  render(view(fakeStreams().factory))
  fireEvent.click(await screen.findByRole('button', { name: 'Share' }))
  const dialog = within(await screen.findByRole('dialog'))
  await dialog.findByRole('option', { name: 'Bo' })
  const choice = dialog.getByLabelText('Access') as HTMLSelectElement
  expect(choice.value).toBe('viewer')
  await waitFor(() => expect(choice.disabled).toBe(false))
  fireEvent.change(dialog.getByLabelText('Add a person'), { target: { value: '2' } })
  fireEvent.change(choice, { target: { value: 'participant' } })
  fireEvent.click(dialog.getByRole('button', { name: 'Share' }))
  const access = (await dialog.findByLabelText('Access for Bo')) as HTMLSelectElement
  expect(choice.value).toBe('viewer')
  expect(access.value).toBe('participant')
  fireEvent.change(access, { target: { value: 'viewer' } })
  await waitFor(() => expect(access.value).toBe('viewer'))
  expect(calls.filter((c) => c.method === 'PUT').map((c) => c.body)).toEqual([
    { role: 'participant', private_reads: 'none' },
    { role: 'viewer', private_reads: 'none' },
  ])
})

test('a shared message shows who wrote it and copied history cannot be sent again', async () => {
  beginSession(1)
  fakeFetch({
    ...MODELS,
    'GET /api/workspaces/1/conversations/7': { body: conversation() },
    'GET /api/workspaces/1/conversations/7/members': {
      body: { members: [{ user: { id: 2, name: 'Bo Dale' }, role: 'participant' }] },
    },
  })
  const { sources, factory } = fakeStreams()
  render(view(factory))
  await screen.findByRole('heading', { name: 'Plans' })
  await waitFor(() => expect(sources).toHaveLength(1))
  act(() => {
    sources[0].open()
    sources[0].send({
      type: 'value',
      value: {
        entries: [
          { id: 1, kind: 'taskto.input', data: { v: 1, author: 2 }, model: [{ role: 'user', content: 'hello' }] },
          {
            id: 2,
            kind: 'taskto.copy',
            model: [{ role: 'user', content: 'Hi @[Original](user:2) and @[Other](user:4)' }],
          },
          { id: 3, kind: 'taskto.copy', model: [{ role: 'assistant', content: [{ type: 'text', text: 'answer' }] }] },
        ],
      },
    })
  })
  const article = (await screen.findByText('hello')).closest('article') as HTMLElement
  expect(within(article).getByText('Bo Dale')).toBeTruthy()
  expect(within(article).getByText('BD')).toBeTruthy()
  expect(screen.getByText('Copied message')).toBeTruthy()
  expect(screen.getByText('Copied reply')).toBeTruthy()
  const copied = screen.getByText('Hi @Original and @Other')
  expect(copied.querySelector('.tt-mention')).toBeNull()
  expect(screen.queryByRole('button', { name: 'Send again' })).toBeNull()
})

test.each([
  ['conversation_busy', /try again when it has finished/],
  ['conversation_shared_cli', /Choose another model first/],
] as const)('a refused participant change keeps the viewer role for %s', async (code, message) => {
  const calls = fakeFetch({
    ...MODELS,
    'GET /api/workspaces/1/conversations/7': { body: conversation() },
    'GET /api/workspaces/1/members': { body: workspaceMembers },
    'GET /api/workspaces/1/conversations/7/members': {
      body: { members: [{ user: { id: 2, name: 'Bo' }, role: 'viewer' }] },
    },
    'PUT /api/workspaces/1/conversations/7/members/2': { status: 409, body: { code, error: 'refused' } },
  })
  render(view(fakeStreams().factory))
  fireEvent.click(await screen.findByRole('button', { name: 'Share' }))
  const access = (await screen.findByLabelText('Access for Bo')) as HTMLSelectElement
  await waitFor(() => expect(access.disabled).toBe(false))
  fireEvent.change(access, { target: { value: 'participant' } })
  expect(await screen.findByText(message)).toBeTruthy()
  expect(access.value).toBe('viewer')
  expect(calls.filter(isNonPresenceWrite).map((c) => c.body)).toEqual([{ role: 'participant', private_reads: 'none' }])
})

test('an owner picks a new reader by name and confirms read-only access only after sending', async () => {
  const calls = fakeFetch({
    ...MODELS,
    'GET /api/workspaces/1/conversations/7': { body: conversation() },
    'GET /api/workspaces/1/conversations/7/members': {
      body: { members: [{ user: { id: 2, name: 'Bo' }, role: 'participant' }], viewing: [1, 2, 3] },
    },
    'GET /api/workspaces/1/members': { body: workspaceMembers },
    'POST /api/workspaces/1/conversations/7/messages': { status: 202, body: { submission_id: 1, not_notified: [3] } },
    'PUT /api/workspaces/1/conversations/7/members/3': { status: 204 },
  })
  const { sources, factory } = fakeStreams()
  render(view(factory))
  act(() => sources[0].open())
  await screen.findByText('Owned by Ana')
  await screen.findByText('Viewing now (Ana and Bo)')
  const box = (await screen.findByLabelText('Message')) as HTMLTextAreaElement
  fireEvent.change(box, { target: { value: 'Ask @Cy' } })
  fireEvent.click(await screen.findByRole('option', { name: /Cy.*Invite to read after sending/ }))
  expect(box.value).toBe('Ask @[Cy](user:3) ')
  fireEvent.click(screen.getByRole('button', { name: 'Send' }))
  fireEvent.click(await screen.findByRole('button', { name: 'Share with them' }))
  const dialog = within(await screen.findByRole('dialog'))
  await dialog.findByText(/let them read the entire conversation/)
  expect(calls.some((c) => c.method === 'PUT')).toBe(false)
  const confirm = dialog.getByRole('button', { name: 'Share with them' }) as HTMLButtonElement
  await waitFor(() => expect(confirm.disabled).toBe(false))
  fireEvent.click(confirm)
  await waitFor(() =>
    expect(calls.filter((c) => c.method === 'PUT')).toEqual([
      {
        method: 'PUT',
        path: '/api/workspaces/1/conversations/7/members/3',
        body: { role: 'viewer', if_new: true, private_reads: 'none' },
      },
    ]),
  )
})

test('an admin owner reviews each public snapshot before creating, updating and withdrawing the link', async () => {
  beginSession(1)
  const url = '/api/workspaces/1/conversations/7/publication'
  const link = 'https://example.test/p/chat.test'
  let version = 0
  const calls = fakeFetch({
    ...MODELS,
    'GET /api/workspaces/1/conversations/7': { body: conversation() },
    'GET /api/workspaces/1/conversations/7/members': { body: { members: [] } },
    'GET /api/workspaces/1/members': { body: { members: [person(1, 'Ana', { role: 'admin' })] } },
    [`GET ${url}`]: () => ({
      body: {
        version,
        enabled: true,
        ...(version === 1 || version === 2 ? { url: link, updated_at: '2026-11-29T10:00:00Z' } : {}),
      },
    }),
    [`POST ${url}/preview`]: () => ({
      body: { messages: [{ role: 'user', text: `Question ${version}` }], proof: `approved-${version}` },
    }),
    [`PUT ${url}`]: () => {
      version++
      return { status: 204 }
    },
    [`DELETE ${url}`]: () => {
      version++
      return { status: 204 }
    },
  })
  render(view(fakeStreams().factory))
  fireEvent.click(await screen.findByRole('button', { name: 'Share' }))
  const panel = within(await screen.findByRole('region', { name: 'Public conversation link' }))
  for (const label of ['Publish snapshot', 'Update snapshot']) {
    const before = version
    const review = (await panel.findByRole('button', { name: 'Review snapshot' })) as HTMLButtonElement
    await waitFor(() => expect(review.disabled).toBe(false))
    fireEvent.click(review)
    await panel.findByText(`Question ${before}`)
    expect(version).toBe(before)
    fireEvent.click(panel.getByRole('button', { name: label }))
    await waitFor(() => expect(version).toBe(before + 1))
    await panel.findByDisplayValue(link)
  }
  const withdraw = panel.getByRole('button', { name: 'Withdraw' }) as HTMLButtonElement
  await waitFor(() => expect(withdraw.disabled).toBe(false))
  fireEvent.click(withdraw)
  await waitFor(() => expect(panel.queryByDisplayValue(link)).toBeNull())
  expect(calls.filter((c) => c.method === 'PUT' || c.method === 'DELETE').map((c) => c.body)).toEqual([
    { version: 0, proof: 'approved-0', private_reads: 'none' },
    { version: 1, proof: 'approved-1', private_reads: 'none' },
    { version: 2 },
  ])
})
