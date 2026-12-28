// @vitest-environment jsdom

import { act, cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { StrictMode } from 'react'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'
import { readDraftAgent, saveDraftAgent } from '../conversations/agentDraft'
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

type Hooks = { put?: (attempt: number) => Response; get?: (path: string) => Response | undefined }

function setup(available = spaces, onPut?: () => void, hooks: Hooks = {}) {
  vi.stubGlobal(
    'MessageChannel',
    class {
      port1: { onmessage?: (event: { data: unknown }) => void; close: () => void }
      port2: { postMessage: (data: unknown) => void }
      constructor() {
        const port1: { onmessage?: (event: { data: unknown }) => void; close: () => void } = { close: () => {} }
        this.port1 = port1
        this.port2 = { postMessage: (data) => port1.onmessage?.({ data }) }
      }
    },
  )
  const postMessage = vi.fn((_msg, [port]) => {
    port.postMessage([{ file: new File([link], 'link.txt', { type: 'text/plain' }), extension: 'txt', link }])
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
    const stored = hooks.get?.(String(input))
    if (stored) {
      calls.push({ method: 'GET', path: String(input), body: undefined, headers: {} } as Call)
      return stored
    }
    if (init?.method !== 'PUT') return other(input, init)
    calls.push({
      method: 'PUT',
      path: String(input),
      body: init.body,
      headers: Object.fromEntries(new Headers(init.headers)),
    })
    onPut?.()
    return hooks.put?.(calls.filter((c) => c.method === 'PUT').length) ?? Response.json({ doc: { version: 'v1' } })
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

test.each([false, true])(
  'a share keeps its agent separate from the regular launch draft (choose: %s)',
  async (choose) => {
    const launch = `${base}/conversations/launch`
    saveDraftAgent(launch, 7)
    const { calls } = setup(spaces, undefined, {
      get: (path) =>
        path === `${base}/agents/available`
          ? Response.json({
              agents: [
                { id: 7, scope: 'user', name: 'writer', title: 'Writer', description: 'Draft', icon: 'file' },
                { id: 9, scope: 'user', name: 'editor', title: 'Editor', description: 'Revise', icon: 'edit' },
              ],
            })
          : undefined,
    })
    await screen.findByText(link)
    const picker = await screen.findByRole('button', { name: /Choose an agent, currently Standard assistant/ })
    if (choose) {
      fireEvent.click(picker)
      fireEvent.click(await screen.findByRole('button', { name: 'Editor' }))
      expect(readDraftAgent(launch)).toBe(7)
    }
    fireEvent.click(send())
    await waitFor(() => expect(window.location.pathname).toBe('/w/1/conversations/20'))
    expect(writes(calls)[1].body).toEqual({ ...(choose && { agent_id: 9 }), cli_permissions: 'ask' })
    expect(readDraftAgent(launch)).toBe(7)
  },
)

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

test('a team space cannot substitute for My files', async () => {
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

const exists = () => Response.json({ code: 'doc_exists', error: 'exists' }, { status: 409 })

test('a lost upload response is recovered on retry when the stored file is the same', async () => {
  let attempts = 0
  const { calls } = setup(spaces, undefined, {
    put: (n) => {
      attempts = n
      return n === 1 ? new Response(null, { status: 500 }) : exists()
    },
    get: (path) =>
      path.includes('?metadata=true')
        ? Response.json({ version: 'kept', size: link.length })
        : path.includes('?raw=true')
          ? new Response(link)
          : undefined,
  })
  await screen.findByText(link)
  fireEvent.click(send())
  await waitFor(() => expect(attempts).toBe(1))
  await waitFor(() => expect(send().disabled).toBe(false))
  fireEvent.click(send())
  await new Promise((r) => setTimeout(r, 300))
  console.log(JSON.stringify(calls.map((c) => [c.method, c.path])))
  await waitFor(() => expect(writes(calls).filter((c) => c.path.endsWith('/messages'))).toHaveLength(1))
  const puts = writes(calls).filter((c) => c.method === 'PUT')
  expect(new Set(puts.map((c) => c.path)).size).toBe(1)
  expect(writes(calls).find((c) => c.path.endsWith('/messages'))?.body).toMatchObject({
    attachments: [{ space: 9, version: 'kept', path: puts[0].path.split('/docs/')[1] }],
  })
})

test('a different file already at the path is never taken as the share', async () => {
  const { calls } = setup(spaces, undefined, {
    put: exists,
    get: (path) =>
      path.includes('?metadata=true')
        ? Response.json({ version: 'other', size: link.length })
        : path.includes('?raw=true')
          ? new Response('x'.repeat(link.length))
          : undefined,
  })
  await screen.findByText(link)
  fireEvent.click(send())
  await screen.findByRole('alert')
  expect(writes(calls).filter((c) => c.path.includes('/conversations'))).toEqual([])
})

test('a share the server refused unread shows its own message and never asks the worker', async () => {
  window.history.replaceState(null, '', '/share?unreceived=1')
  const { postMessage } = setup()
  await screen.findByText(/hasn’t finished updating/)
  expect(postMessage).not.toHaveBeenCalled()
})
