// @vitest-environment jsdom

import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { useState } from 'react'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'
import { ApiError, api, type Me, type ProviderAccount } from '../api'
import { beginSession, resetSession } from '../session'
import { type Call, fakeFetch } from '../test/fakes'
import { resetToasts } from '../ui/Toast'
import { Shell } from './Shell'

const owner = { id: 1, email: 'owner@example.com', name: 'Owner' }
const asAdmin: Me = {
  user: owner,
  workspaces: [
    { id: 1, name: 'Home', role: 'admin' },
    { id: 4, name: 'Team', role: 'member' },
  ],
  can_create_workspace: false,
  is_operator: false,
}
const demoted: Me = { ...asAdmin, workspaces: [{ id: 1, name: 'Home', role: 'member' }, asAdmin.workspaces[1]] }

const gateway: ProviderAccount = {
  id: 4,
  scope: 'workspace',
  provider: 'ws1-gateway',
  name: 'gateway',
  display_name: 'Team gateway',
  kind: 'openai-compatible',
  base_url: 'https://llm.example.com/v1',
  api_key: 'set',
  models: [{ id: 'chat-model', name: 'Chat model', context_window: 32768, reasoning: true }],
  created_at: '',
  updated_at: '',
}

const refused = { status: 403, body: { error: 'only admins', code: 'admin_only' } }

const reads = (calls: Call[]) => calls.filter((c) => c.method === 'GET' && c.path === '/api/me')

function Holder({
  first,
  onMe,
  publish,
}: {
  first: Me
  onMe?: (me: Me) => void
  publish?: { current: (me: Me) => void }
}) {
  const [me, setMe] = useState(first)
  if (publish) publish.current = setMe
  return (
    <Shell
      me={me}
      onLogout={() => undefined}
      onMe={(next) => {
        onMe?.(next)
        setMe(next)
      }}
    />
  )
}

const refuseOnce = (path = '/api/workspaces/1/search/settings', method = 'PUT') =>
  api(path, { method, body: {} }).catch((e) => e)

beforeEach(() => {
  window.history.replaceState(null, '', '/w/1/conversations')
  localStorage.clear()
})
afterEach(() => {
  cleanup()
  resetSession()
  act(() => resetToasts())
  vi.unstubAllGlobals()
})

const quiet = {
  'GET /api/workspaces/1/conversations': { body: { conversations: [] } },
  'GET /api/workspaces/4/conversations': { body: { conversations: [] } },
}

test('a demoted admin whose change is refused on the search tab loses its controls and the admin-only tabs', async () => {
  window.history.replaceState(null, '', '/w/1/settings/search')
  const calls = fakeFetch({
    ...quiet,
    'GET /api/workspaces/1/search/settings': { body: { embeddings: null, documents: 3, pending: 0 } },
    'GET /api/workspaces/1/providers': { body: { providers: [gateway] } },
    'GET /api/workspaces/1/spaces': { body: { spaces: [] } },
    'GET /api/workspaces/1/members': { body: { members: [] } },
    'PUT /api/workspaces/1/search/settings': refused,
    'GET /api/me': { body: demoted },
  })
  render(<Holder first={asAdmin} />)
  const form = await screen.findByRole('form', { name: 'Embeddings model' })
  const nav = screen.getByRole('navigation', { name: 'Settings' })
  expect(within(nav).getByRole('link', { name: 'Members' })).toBeTruthy()
  expect(reads(calls)).toHaveLength(0)

  fireEvent.change(within(form).getByLabelText('Model'), { target: { value: 'embed-model' } })
  fireEvent.click(within(form).getByRole('button', { name: 'Save' }))

  await waitFor(() => expect(screen.queryByRole('form', { name: 'Embeddings model' })).toBeNull())
  expect(within(nav).queryByRole('link', { name: 'Members' })).toBeNull()
  expect(within(nav).queryByRole('link', { name: 'Audit log' })).toBeNull()
  expect(within(nav).getByRole('link', { name: 'Search' })).toBeTruthy()
  expect(reads(calls)).toHaveLength(1)
})

test('a member refused in a workspace the shell already shows as theirs as a member reads nothing again', async () => {
  const calls = fakeFetch({ ...quiet, 'POST /api/workspaces/4/skills': refused, 'GET /api/me': { body: asAdmin } })
  window.history.replaceState(null, '', '/w/4/conversations')
  render(<Holder first={asAdmin} />)
  await screen.findByRole('navigation', { name: 'Sections' })

  expect(await refuseOnce('/api/workspaces/4/skills', 'POST')).toBeInstanceOf(ApiError)
  await act(async () => {})
  expect(reads(calls)).toHaveLength(0)
})

test('a normal flow with no refusal makes no read of the caller', async () => {
  const calls = fakeFetch({ ...quiet, 'POST /api/workspaces/1/skills': { body: {} }, 'GET /api/me': { body: asAdmin } })
  render(<Holder first={asAdmin} />)
  await screen.findByRole('navigation', { name: 'Sections' })
  await api('/api/workspaces/1/skills', { method: 'POST', body: {} })
  await act(async () => {})
  expect(reads(calls)).toHaveLength(0)
})

test.each([
  ['a read', 'GET', '/api/workspaces/1/audit'],
  ['a change in a space', 'PUT', '/api/workspaces/1/spaces/2/files/a.md'],
  ['a change outside a workspace', 'POST', '/api/me/providers'],
])('a refusal of %s makes no read of the caller', async (_name, method, path) => {
  const calls = fakeFetch({ ...quiet, [`${method} ${path}`]: refused, 'GET /api/me': { body: demoted } })
  render(<Holder first={asAdmin} />)
  await screen.findByRole('navigation', { name: 'Sections' })
  expect(await refuseOnce(path, method)).toBeInstanceOf(ApiError)
  await act(async () => {})
  expect(reads(calls)).toHaveLength(0)
})

test('refusals while the read is in flight make one read, and a later refusal reads again', async () => {
  let release: () => void = () => undefined
  let answers = 0
  const calls = fakeFetch({
    ...quiet,
    'PUT /api/workspaces/1/search/settings': refused,
    'GET /api/me': async () => {
      answers += 1
      if (answers === 1) await new Promise<void>((resolve) => (release = resolve))
      return { body: asAdmin }
    },
  })
  render(<Holder first={asAdmin} />)
  await screen.findByRole('navigation', { name: 'Sections' })

  await Promise.all([refuseOnce(), refuseOnce(), refuseOnce()])
  await waitFor(() => expect(reads(calls)).toHaveLength(1))
  await act(async () => release())
  await act(async () => {})
  expect(reads(calls)).toHaveLength(1)

  await refuseOnce()
  await waitFor(() => expect(reads(calls)).toHaveLength(2))
})

test('an answer equal to what the shell holds is not delivered again', async () => {
  const calls = fakeFetch({
    ...quiet,
    'PUT /api/workspaces/1/search/settings': refused,
    'GET /api/me': { body: asAdmin },
  })
  const heard = vi.fn()
  render(<Holder first={asAdmin} onMe={heard} />)
  await screen.findByRole('navigation', { name: 'Sections' })
  await refuseOnce()
  await waitFor(() => expect(reads(calls)).toHaveLength(1))
  await act(async () => {})
  expect(heard).not.toHaveBeenCalled()
})

test('a read that lands after the session ended or another account signed in changes nothing', async () => {
  let release: () => void = () => undefined
  const calls = fakeFetch({
    ...quiet,
    'PUT /api/workspaces/1/search/settings': refused,
    'GET /api/me': async () => {
      await new Promise<void>((resolve) => (release = resolve))
      return { body: demoted }
    },
  })
  const heard = vi.fn()
  beginSession(1)
  render(<Holder first={asAdmin} onMe={heard} />)
  await screen.findByRole('navigation', { name: 'Sections' })
  await refuseOnce()
  await waitFor(() => expect(reads(calls)).toHaveLength(1))
  beginSession(2)
  await act(async () => release())
  await act(async () => {})
  expect(heard).not.toHaveBeenCalled()
  expect(screen.getByRole('navigation', { name: 'Sections' })).toBeTruthy()
})

test('an older answer does not overwrite a newer snapshot published while the read was in flight', async () => {
  let release: () => void = () => undefined
  const calls = fakeFetch({
    ...quiet,
    'PUT /api/workspaces/1/search/settings': refused,
    'GET /api/me': async () => {
      await new Promise<void>((resolve) => (release = resolve))
      return { body: demoted }
    },
  })
  const heard = vi.fn()
  const publish = { current: (_me: Me) => undefined }
  render(<Holder first={asAdmin} onMe={heard} publish={publish} />)
  await screen.findByRole('navigation', { name: 'Sections' })
  await refuseOnce()
  await waitFor(() => expect(reads(calls)).toHaveLength(1))
  const created = { ...asAdmin, workspaces: [...asAdmin.workspaces, { id: 9, name: 'Side project', role: 'admin' }] }
  act(() => publish.current(created as Me))
  await act(async () => release())
  await act(async () => {})
  expect(heard).not.toHaveBeenCalled()
})

test('a read that lands after the shell went away changes nothing', async () => {
  let release: () => void = () => undefined
  const calls = fakeFetch({
    ...quiet,
    'PUT /api/workspaces/1/search/settings': refused,
    'GET /api/me': async () => {
      await new Promise<void>((resolve) => (release = resolve))
      return { body: demoted }
    },
  })
  const heard = vi.fn()
  const { unmount } = render(<Holder first={asAdmin} onMe={heard} />)
  await screen.findByRole('navigation', { name: 'Sections' })
  await refuseOnce()
  await waitFor(() => expect(reads(calls)).toHaveLength(1))
  unmount()
  await act(async () => release())
  await act(async () => {})
  expect(heard).not.toHaveBeenCalled()
})

test('a refusal that arrives after the session changed announces nothing', async () => {
  let release: () => void = () => undefined
  const calls = fakeFetch({
    ...quiet,
    'PUT /api/workspaces/1/search/settings': async () => {
      await new Promise<void>((resolve) => (release = resolve))
      return refused
    },
    'GET /api/me': { body: demoted },
  })
  beginSession(1)
  render(<Holder first={asAdmin} />)
  await screen.findByRole('navigation', { name: 'Sections' })
  const sent = refuseOnce()
  await waitFor(() => expect(calls.some((c) => c.method === 'PUT')).toBe(true))
  beginSession(2)
  release()
  await sent
  await act(async () => {})
  expect(reads(calls)).toHaveLength(0)
})

test('an answer for another user is not taken, and a failed read leaves the screen as it was', async () => {
  let answer: { status?: number; body: unknown } = { body: { ...demoted, user: { ...owner, id: 2 } } }
  const calls = fakeFetch({
    ...quiet,
    'PUT /api/workspaces/1/search/settings': refused,
    'GET /api/me': () => answer,
  })
  const heard = vi.fn()
  render(<Holder first={asAdmin} onMe={heard} />)
  await screen.findByRole('navigation', { name: 'Sections' })

  await refuseOnce()
  await waitFor(() => expect(reads(calls)).toHaveLength(1))
  await act(async () => {})
  answer = { status: 500, body: { error: 'down' } }
  await refuseOnce()
  await waitFor(() => expect(reads(calls)).toHaveLength(2))
  await act(async () => {})
  expect(heard).not.toHaveBeenCalled()
})
