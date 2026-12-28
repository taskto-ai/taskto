// @vitest-environment jsdom
import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'
import { fakeFetch } from '../test/fakes'
import { forgetDrafts } from '../uiState'
import { HomeComposer } from './HomeComposer'

const noModel = {
  status: 409,
  body: { error: 'conversation has no model', code: 'conversation_no_model' },
}
const withModels = {
  providers: [
    { provider: 'script', name: 'Script', scope: 'instance', models: ['s', 't'].map((id) => ({ id, name: id })) },
  ],
}
const box = () => screen.getByLabelText('Message') as HTMLTextAreaElement

beforeEach(() => window.history.replaceState(null, '', '/w/1'))
afterEach(() => {
  cleanup()
  forgetDrafts()
  window.localStorage.clear()
  vi.unstubAllGlobals()
})

function setup(routes: Parameters<typeof fakeFetch>[0]) {
  let created = 0
  const calls = fakeFetch({
    'GET /api/workspaces/1/models': { body: withModels },
    'POST /api/workspaces/1/conversations': () => ({ status: 201, body: { id: 40 + ++created } }),
    'GET /api/workspaces/1/conversations/41': { body: { id: 41, workspace_id: 1, cli_permissions: 'ask' } },
    ...routes,
  })
  render(<HomeComposer workspace={1} />)
  return calls
}

const send = (text: string) => {
  fireEvent.change(box(), { target: { value: text } })
  fireEvent.click(screen.getByRole('button', { name: 'Send' }))
}

test('a first message that is accepted opens its conversation, creating it once', async () => {
  const calls = setup({
    'POST /api/workspaces/1/conversations/41/messages': { status: 202, body: { submission_id: 1 } },
  })
  send('hello')
  await waitFor(() => expect(window.location.pathname).toBe('/w/1/conversations/41'))
  expect(calls.filter((c) => c.method === 'POST' && c.path === '/api/workspaces/1/conversations')).toHaveLength(1)
  expect(calls.filter((c) => c.path.endsWith('/messages'))).toHaveLength(1)
  expect(calls.some((c) => c.path.endsWith('/model'))).toBe(false)
})

test('a first message refused for lack of a model keeps the draft and conversation, and choosing a model lets the same message through', async () => {
  let saved: unknown = null
  const calls = setup({
    'POST /api/workspaces/1/conversations/41/messages': () =>
      saved ? { status: 202, body: { submission_id: 1 } } : noModel,
    'PUT /api/workspaces/1/conversations/41/model': (call) => {
      saved = call.body
      return { body: call.body }
    },
  })
  expect(screen.queryByRole('button', { name: /^Model:/ })).toBeNull()
  send('hello')
  await screen.findByText(/This conversation has no model yet/)
  const picker = screen.getByRole('button', { name: 'Model: Choose a model' })
  expect(box().value).toBe('hello')
  expect(window.location.pathname).toBe('/w/1')

  fireEvent.click(picker)
  fireEvent.click(await screen.findByRole('menuitemradio', { name: 't' }))
  await waitFor(() => expect(saved).toEqual({ provider: 'script', model_id: 't' }))
  await waitFor(() => expect(screen.getByRole('button', { name: /^Model:/ }).textContent).toContain('t'))
  expect(window.location.pathname).toBe('/w/1')
  expect(calls.filter((c) => c.path.endsWith('/messages'))).toHaveLength(1)

  fireEvent.click(screen.getByRole('button', { name: 'Send' }))
  await waitFor(() => expect(window.location.pathname).toBe('/w/1/conversations/41'))

  const created = calls.filter((c) => c.method === 'POST' && c.path === '/api/workspaces/1/conversations')
  expect(created).toHaveLength(1)
  const posts = calls.filter((c) => c.path.endsWith('/messages'))
  expect(posts.map((c) => c.path)).toEqual([
    '/api/workspaces/1/conversations/41/messages',
    '/api/workspaces/1/conversations/41/messages',
  ])
  expect(posts[1].body).toMatchObject({ content: 'hello' })
  expect((posts[1].body as { request_id: string }).request_id).toBe(
    (posts[0].body as { request_id: string }).request_id,
  )
  const putAt = calls.findIndex((c) => c.method === 'PUT')
  const lastPostAt = calls.findLastIndex((c) => c.path.endsWith('/messages'))
  expect(putAt).toBeGreaterThan(-1)
  expect(putAt).toBeLessThan(lastPostAt)
})

test('a double click on Send while the first message is in flight sends it once', async () => {
  let release!: () => void
  const held = new Promise<void>((resolve) => {
    release = resolve
  })
  const calls = setup({
    'POST /api/workspaces/1/conversations/41/messages': async () => {
      await held
      return { status: 202, body: { submission_id: 1 } }
    },
  })
  fireEvent.change(box(), { target: { value: 'hello' } })
  const button = screen.getByRole('button', { name: 'Send' })
  fireEvent.click(button)
  fireEvent.click(button)
  release()
  await waitFor(() => expect(window.location.pathname).toBe('/w/1/conversations/41'))
  expect(calls.filter((c) => c.path.endsWith('/messages'))).toHaveLength(1)
})

test('with no AI service, a refused first message shows guidance and no picker, and checking again offers one', async () => {
  let providers: unknown = { providers: [] }
  setup({
    'GET /api/workspaces/1/models': () => ({ body: providers }),
    'POST /api/workspaces/1/conversations/41/messages': noModel,
  })
  await waitFor(() => expect(screen.getByRole('button', { name: 'Send' })).toBeTruthy())
  send('hello')
  const guidance = await screen.findByText(/no AI service is set up/)
  expect(guidance.querySelector('a')?.getAttribute('href')).toBe('/w/1/settings/providers')
  expect(screen.queryByRole('button', { name: /^Model:/ })).toBeNull()
  expect(box().value).toBe('hello')

  providers = withModels
  fireEvent.click(screen.getByRole('button', { name: 'Check again' }))
  await screen.findByRole('button', { name: 'Model: Choose a model' })
  expect(screen.queryByText(/no AI service is set up/)).toBeNull()
})

test('another refusal keeps the draft and offers no model step', async () => {
  setup({
    'POST /api/workspaces/1/conversations/41/messages': { status: 500, body: { error: 'boom' } },
  })
  send('hello')
  await waitFor(() => expect(screen.getByRole('alert')).toBeTruthy())
  expect(box().value).toBe('hello')
  expect(screen.queryByRole('button', { name: /^Model:/ })).toBeNull()
  expect(screen.queryByText(/This conversation has no model yet/)).toBeNull()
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
    'POST /api/workspaces/1/conversations/41/messages': noModel,
  })
  await waitFor(() => expect(screen.getByRole('button', { name: 'Send' })).toBeTruthy())
  send('hello')
  await screen.findByRole('button', { name: 'Model: Choose a model' })
  expect(screen.queryByText(/no AI service is set up/)).toBeNull()
  expect(box().value).toBe('hello')
})
