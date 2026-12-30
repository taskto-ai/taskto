// @vitest-environment jsdom
import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'
import { isNonPresencePost } from '../test/chatRequests'
import { fakeFetch, fakeStreams } from '../test/fakes'
import { forgetDrafts } from '../uiState'
import { ConversationView } from './ConversationView'

const base = '/api/workspaces/1/conversations/7'
const owner = { id: 1, name: 'Ana' }
const conversation = (role: string) => ({ id: 7, workspace_id: 1, title: 'Talk 7', role, owner })
const noModel = {
  status: 409,
  body: { error: 'conversation has no model', code: 'conversation_no_model' },
}
const choice = { provider: 'script', model_id: 's' }
const withModels = {
  providers: [
    { provider: 'script', name: 'Script', scope: 'instance', models: ['s', 't'].map((id) => ({ id, name: id })) },
  ],
}
const withoutModels = { providers: [] }
const chip = () => screen.getByRole('button', { name: /^Model:/ })
const box = () => screen.getByLabelText('Message') as HTMLTextAreaElement

beforeEach(() => window.history.replaceState(null, '', '/w/1/conversations/7'))
afterEach(() => {
  cleanup()
  forgetDrafts()
  vi.unstubAllGlobals()
})

function setup(routes: Parameters<typeof fakeFetch>[0], role = 'owner') {
  const calls = fakeFetch({ [`GET ${base}`]: { body: conversation(role) }, ...routes })
  render(
    <ConversationView
      workspace={1}
      id={7}
      backHref="/w/1/conversations"
      onChanged={() => {}}
      streams={fakeStreams().factory}
    />,
  )
  return calls
}

test('while the model is still being read, no recovery is offered', async () => {
  setup({
    'GET /api/workspaces/1/models': { body: withModels },
    [`GET ${base}/model`]: () => new Promise(() => {}),
  })
  await screen.findByRole('heading', { name: 'Talk 7' })
  expect(screen.queryByRole('button', { name: /^Model:/ })).toBeNull()
  expect(screen.queryByText(/has no model/)).toBeNull()
  expect(screen.queryByText(/Couldn’t read/)).toBeNull()
})

test('a conversation with no model offers a picker with no selection, and choosing saves it and keeps the draft', async () => {
  let saved: unknown = null
  let accept = false
  const calls = setup({
    'GET /api/workspaces/1/models': { body: withModels },
    [`GET ${base}/model`]: () => (saved ? { body: saved } : noModel),
    [`PUT ${base}/model`]: (call) => {
      saved = call.body
      return { body: call.body }
    },
    [`POST ${base}/messages`]: () => (accept ? { status: 202, body: { submission_id: 3 } } : noModel),
  })
  const picker = await screen.findByRole('button', { name: 'Model: Choose a model' })
  expect(picker.textContent).toContain('Choose a model')
  expect(await screen.findByText(/This conversation has no model yet/)).toBeTruthy()

  fireEvent.change(box(), { target: { value: 'hello there' } })
  fireEvent.click(screen.getByRole('button', { name: 'Send' }))
  await screen.findByText('This conversation has no model: choose one.')
  expect(box().value).toBe('hello there')

  fireEvent.click(picker)
  fireEvent.click(await screen.findByRole('menuitemradio', { name: 's' }))
  await waitFor(() => expect(chip().textContent).toContain('s'))
  expect(chip().textContent).not.toContain('Choose a model')
  expect(calls.filter((c) => c.method === 'PUT').map((c) => c.body)).toEqual([choice])
  expect(box().value).toBe('hello there')
  await waitFor(() => expect(screen.queryByText(/This conversation has no model yet/)).toBeNull())

  accept = true
  fireEvent.click(screen.getByRole('button', { name: 'Send' }))
  await waitFor(() => expect(box().value).toBe(''))
  const posts = calls.filter(isNonPresencePost)
  expect(posts).toHaveLength(2)
  expect(posts[0].body).toMatchObject({ content: 'hello there' })
  expect(posts[1].body).toMatchObject({ content: 'hello there' })
  expect((posts[1].body as { request_id: string }).request_id).toBe(
    (posts[0].body as { request_id: string }).request_id,
  )
})

test('with no AI service, guidance links to Settings, and checking again offers the picker once one is added', async () => {
  let providers: unknown = withoutModels
  setup({
    'GET /api/workspaces/1/models': () => ({ body: providers }),
    [`GET ${base}/model`]: noModel,
    [`PUT ${base}/model`]: (call) => ({ body: call.body }),
  })
  const guidance = await screen.findByText(/no AI service is set up/)
  expect(guidance.querySelector('a')?.getAttribute('href')).toBe('/w/1/settings/providers')
  expect(screen.queryByRole('button', { name: /^Model:/ })).toBeNull()

  providers = withModels
  fireEvent.click(screen.getByRole('button', { name: 'Check again' }))
  await screen.findByRole('button', { name: 'Model: Choose a model' })
  expect(screen.queryByText(/no AI service is set up/)).toBeNull()
})

test('a failed model read is not a missing model: it offers a retry, and the retry restores the picker', async () => {
  let fail = true
  setup({
    'GET /api/workspaces/1/models': { body: withModels },
    [`GET ${base}/model`]: () => (fail ? { status: 500, body: { error: 'boom' } } : { body: choice }),
  })
  await screen.findByText('Couldn’t read this conversation’s model.')
  expect(screen.queryByText(/This conversation has no model yet/)).toBeNull()
  expect(screen.queryByRole('button', { name: /^Model:/ })).toBeNull()

  fail = false
  const notice = screen.getByText('Couldn’t read this conversation’s model.').closest('.ui-notice') as HTMLElement
  fireEvent.click(notice.querySelector('button') as HTMLButtonElement)
  await waitFor(() => expect(chip().textContent).toContain('s'))
  expect(screen.queryByText('Couldn’t read this conversation’s model.')).toBeNull()
})

test('a shared viewer of a conversation with no model gets no picker, no guidance and no way to change it', async () => {
  const calls = setup(
    {
      'GET /api/workspaces/1/models': { body: withModels },
      [`GET ${base}/model`]: noModel,
    },
    'viewer',
  )
  await screen.findByText('Shared by Ana, read only')
  await waitFor(() => expect(calls.some((c) => c.path === `${base}/model`)).toBe(true))
  expect(screen.queryByRole('button', { name: /^Model:/ })).toBeNull()
  expect(screen.queryByText(/This conversation has no model yet/)).toBeNull()
  expect(screen.queryByText(/no AI service is set up/)).toBeNull()
  expect(screen.queryByLabelText('Message')).toBeNull()
  expect(calls.filter((c) => c.method === 'PUT')).toEqual([])
})

test('a model read the server refuses as gone raises no second alert beside the page’s own state', async () => {
  const calls = setup({
    'GET /api/workspaces/1/models': { body: withModels },
    [`GET ${base}/model`]: { status: 404, body: { error: 'not found', code: 'conversation_not_found' } },
  })
  await screen.findByRole('heading', { name: 'Talk 7' })
  await waitFor(() => expect(calls.some((c) => c.path === `${base}/model`)).toBe(true))
  expect(screen.queryByText('Couldn’t read this conversation’s model.')).toBeNull()
  expect(screen.queryByRole('button', { name: /^Model:/ })).toBeNull()
})

test('a provider that has only endpoint-listed models still gets the picker, not the setup guidance', async () => {
  setup({
    'GET /api/workspaces/1/models': {
      body: {
        providers: [
          {
            provider: 'script',
            name: 'Script',
            scope: 'instance',
            models: [],
            listed: [{ id: 'g', name: 'g' }],
          },
        ],
      },
    },
    [`GET ${base}/model`]: noModel,
  })
  await screen.findByRole('button', { name: 'Model: Choose a model' })
  expect(screen.queryByText(/no AI service is set up/)).toBeNull()
})
