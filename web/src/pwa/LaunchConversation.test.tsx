// @vitest-environment jsdom

import { act, cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { StrictMode } from 'react'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'
import { rememberLogin } from '../offline/pendingSignOut'
import { beginSession, endSession } from '../session'
import { type Call, fakeFetch } from '../test/fakes'
import { claimDrafts, forgetDrafts } from '../uiState'
import { LaunchConversation } from './LaunchConversation'

const me = {
  user: { id: 1, email: 'owner@example.com', name: 'Owner' },
  workspaces: [{ id: 1, name: 'Home', role: 'admin' as const }],
  can_create_workspace: false,
  has_password: true,
  password_login: true,
  is_operator: false,
  session: 'first',
}
const link = 'https://example.org/private?q=abc'
const base = '/api/workspaces/1'
const spaces = [
  { id: 8, kind: 'shared', access: 'write' },
  { id: 9, kind: 'private', access: 'write' },
]

beforeEach(() => {
  vi.stubGlobal('matchMedia', () => ({ matches: true }))
  window.history.replaceState(null, '', '/share')
  beginSession(1)
  rememberLogin(1, me.session)
  claimDrafts(1)
})
afterEach(() => {
  cleanup()
  endSession()
  forgetDrafts()
  vi.unstubAllGlobals()
  Reflect.deleteProperty(navigator, 'serviceWorker')
})

function setup(available = spaces, onPut?: () => void) {
  const postMessage = vi.fn((_msg, [port]) => {
    port.postMessage([{ file: { name: 'link.txt', type: 'text/plain' }, extension: 'txt', link }])
  })
  Object.defineProperty(navigator, 'serviceWorker', { configurable: true, value: { controller: { postMessage } } })
  const calls = fakeFetch({
    [`GET ${base}/models`]: { body: { providers: [] } },
    [`GET ${base}/spaces`]: { body: { spaces: available } },
    [`POST ${base}/conversations`]: { body: { id: 20 } },
    [`POST ${base}/conversations/20/messages`]: { body: { submission_id: 1 } },
  })
  const other = globalThis.fetch
  vi.stubGlobal('fetch', async (input: RequestInfo | URL, init?: RequestInit) => {
    if (init?.method !== 'PUT') return other(input, init)
    calls.push({
      method: 'PUT',
      path: String(input),
      body: init.body,
      headers: Object.fromEntries(new Headers(init.headers)),
    })
    onPut?.()
    return Response.json({ doc: { version: 'v1' } })
  })
  render(
    <StrictMode>
      <LaunchConversation workspace={1} me={me} share />
    </StrictMode>,
  )
  return { calls, postMessage }
}

test('a normal tab never takes a pending share', async () => {
  vi.stubGlobal('matchMedia', () => ({ matches: false }))
  const { calls, postMessage } = setup()
  await screen.findByText(/Couldn’t open this share/)
  expect(postMessage).not.toHaveBeenCalled()
  expect(writes(calls)).toEqual([])
})

const writes = (calls: Call[]) => calls.filter((c) => c.method !== 'GET')
const send = () => screen.getByRole('button', { name: 'Send' }) as HTMLButtonElement

test('one handoff, no stored draft, and only Send uploads to a private space and creates a new conversation', async () => {
  const { calls, postMessage } = setup()
  await screen.findByText(link)
  expect(postMessage).toHaveBeenCalledExactlyOnceWith(
    { type: 'TAKE_SHARE', user: 1, session: 'first' },
    expect.anything(),
  )
  const box = screen.getByLabelText('Message') as HTMLTextAreaElement
  expect(box.value).toBe('')
  fireEvent.change(box, { target: { value: 'review it' } })
  fireEvent.keyDown(box, { key: 'Enter' })
  expect(JSON.stringify(localStorage)).not.toContain('review it')
  expect(JSON.stringify(localStorage)).not.toContain(link)
  expect(writes(calls)).toEqual([])
  fireEvent.click(send())
  await waitFor(() => expect(writes(calls)).toHaveLength(3))
  const [put, create, message] = writes(calls)
  expect(put.path).toMatch(/^\/api\/workspaces\/1\/spaces\/9\/docs\/attachments\/.+\/shared-[a-f0-9-]+\.txt$/)
  expect(create.path).toBe(`${base}/conversations`)
  expect(message.path).toBe(`${base}/conversations/20/messages`)
  expect(message.body).toMatchObject({
    content: 'review it',
    attachments: [{ space: 9, version: 'v1', path: put.path.split('/docs/')[1] }],
  })
  for (const call of writes(calls)) {
    expect(call.headers['x-taskto-expected-user']).toBe('1')
    expect(call.headers['x-taskto-expected-session']).toBe('first')
  }
})

test('a note shortcut in a local share cannot be saved, uploaded or sent', async () => {
  const { calls } = setup()
  await screen.findByText(link)
  const box = screen.getByLabelText('Message')
  fireEvent.change(box, { target: { value: '// private share note' } })
  expect(JSON.stringify(localStorage)).not.toContain('private share note')
  expect((screen.getByRole('button', { name: 'Add note' }) as HTMLButtonElement).disabled).toBe(true)
  fireEvent.keyDown(box, { key: 'Enter' })
  expect(writes(calls)).toEqual([])
})

test('removing the shared link leaves an empty draft and sends nothing', async () => {
  const { calls } = setup()
  fireEvent.click(await screen.findByRole('button', { name: `Remove ${link}` }))
  expect(send().disabled).toBe(true)
  expect(writes(calls)).toEqual([])
})

test('a shared space cannot substitute for My files', async () => {
  const { calls } = setup([spaces[0]])
  await screen.findByText(link)
  fireEvent.click(send())
  await screen.findByText(/My files can’t be reached/)
  expect(writes(calls)).toEqual([])
})

test('a new login during the upload discards the share and cannot create or send', async () => {
  const { calls } = setup(spaces, () => {
    rememberLogin(1, 'second')
    window.dispatchEvent(new Event('storage'))
  })
  await screen.findByText(link)
  fireEvent.click(send())
  await screen.findByText(/Couldn’t open this share/)
  expect(writes(calls).map((c) => c.method)).toEqual(['PUT'])
})

test('ending the session clears an open share', async () => {
  const { calls } = setup()
  await screen.findByText(link)
  act(() => endSession())
  expect(screen.queryByText(link)).toBeNull()
  expect(writes(calls)).toEqual([])
})

test('leaving the page cancels the share without creating an upload or message', async () => {
  const { calls } = setup()
  await screen.findByText(link)
  act(() => {
    window.dispatchEvent(new Event('pagehide'))
  })
  expect(screen.queryByText(link)).toBeNull()
  expect(writes(calls)).toEqual([])
})
