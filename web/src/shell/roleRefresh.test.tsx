// @vitest-environment jsdom

import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { useState } from 'react'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'
import { ApiError, api, type Me, type ProviderAccount, type Workspace } from '../api'
import { rememberLogin } from '../offline/pendingSignOut'
import { navigate } from '../router'
import { beginSession, resetSession } from '../session'
import { type Call, fakeFetch } from '../test/fakes'
import { resetToasts, Toaster } from '../ui/Toast'
import { Shell } from './Shell'
import '../settings/SettingsPage'

const owner = { id: 1, email: 'owner@example.com', name: 'Owner' }
const asAdmin: Me = {
  user: owner,
  workspaces: [
    { id: 1, name: 'Home', role: 'admin' },
    { id: 4, name: 'Team', role: 'member' },
  ],
  can_create_workspace: false,
  has_password: true,
  password_login: true,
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

function Holder({ first, onMe }: { first: Me; onMe?: (me: Me) => void }) {
  const [me, setMe] = useState(first)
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
  window.history.replaceState(null, '', '/w/1/admin/search')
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
  const form = await screen.findByRole('form', { name: 'Search by meaning' })
  expect(screen.getByRole('navigation', { name: 'Workspace admin' })).toBeTruthy()
  const sections = screen.getByRole('navigation', { name: 'Sections' })
  expect(within(sections).getByRole('link', { name: 'Workspace admin' })).toBeTruthy()
  expect(reads(calls)).toHaveLength(0)

  fireEvent.change(within(form).getByLabelText('Model'), { target: { value: 'embed-model' } })
  fireEvent.click(within(form).getByRole('button', { name: 'Save' }))

  await waitFor(() => expect(screen.queryByRole('form', { name: 'Search by meaning' })).toBeNull())
  expect(within(sections).queryByRole('link', { name: 'Workspace admin' })).toBeNull()
  await waitFor(() => expect(window.location.pathname).toBe('/w/1/settings/search'))
  const nav = await screen.findByRole('navigation', { name: 'Settings' })
  expect(within(nav).getByRole('link', { name: 'Your search' })).toBeTruthy()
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

const held = () => {
  const waiting: ((answer: { status?: number; body: unknown }) => void)[] = []
  const wait = () => new Promise<{ status?: number; body: unknown }>((resolve) => waiting.push(resolve))
  return { waiting, wait }
}

const sessionOf = (me: Me, session: string): Me => ({ ...me, session })

test.each([
  ['the shared login moved to another login of the same account', 'login-a', 'login-b'],
  ['the answer is for another login of the same account', 'login-b', 'login-a'],
])('a read is not taken when %s', async (_name, answeredAs, markerAfter) => {
  const gate = held()
  const calls = fakeFetch({
    ...quiet,
    'PUT /api/workspaces/1/search/settings': refused,
    'GET /api/me': () => gate.wait(),
  })
  const heard = vi.fn()
  rememberLogin(1, 'login-a', 1)
  render(<Holder first={sessionOf(asAdmin, 'login-a')} onMe={heard} />)
  await screen.findByRole('navigation', { name: 'Sections' })
  await refuseOnce()
  await waitFor(() => expect(reads(calls)).toHaveLength(1))
  rememberLogin(1, markerAfter, 2)
  await act(async () => gate.waiting[0]({ body: sessionOf(demoted, answeredAs) }))
  await act(async () => {})
  expect(heard).not.toHaveBeenCalled()
})

test('a read asks as the account the shell shows', async () => {
  const calls = fakeFetch({
    ...quiet,
    'PUT /api/workspaces/1/search/settings': refused,
    'GET /api/me': { body: demoted },
  })
  render(<Holder first={asAdmin} />)
  await screen.findByRole('navigation', { name: 'Sections' })
  await refuseOnce()
  await waitFor(() => expect(reads(calls)).toHaveLength(1))
  expect(reads(calls)[0].headers).toMatchObject({ 'x-taskto-expected-user': String(owner.id) })
})

test('a refusal in a second workspace while the read for the first is in flight is read after it', async () => {
  const gets = held()
  let readsMade = 0
  const bothAdmin: Me = { ...asAdmin, workspaces: [asAdmin.workspaces[0], { id: 4, name: 'Team', role: 'admin' }] }
  const calls = fakeFetch({
    ...quiet,
    'PUT /api/workspaces/1/search/settings': refused,
    'PUT /api/workspaces/4/search/settings': refused,
    'GET /api/me': () => {
      readsMade += 1
      return readsMade === 1 ? gets.wait() : Promise.resolve({ body: { ...bothAdmin, workspaces: demoted.workspaces } })
    },
  })
  const heard = vi.fn()
  render(<Holder first={bothAdmin} onMe={heard} />)
  await screen.findByRole('navigation', { name: 'Sections' })
  await refuseOnce('/api/workspaces/1/search/settings')
  await waitFor(() => expect(gets.waiting).toHaveLength(1))
  await refuseOnce('/api/workspaces/4/search/settings')
  await act(async () =>
    gets.waiting[0]({ body: { ...bothAdmin, workspaces: [demoted.workspaces[0], bothAdmin.workspaces[1]] } }),
  )
  await waitFor(() => expect(reads(calls)).toHaveLength(2))
  await waitFor(() => expect(roles(heard)).toEqual(['1:member', '4:member']))
})

const bothAdmin: Me = { ...asAdmin, workspaces: [asAdmin.workspaces[0], { id: 4, name: 'Team', role: 'admin' }] }
const bothMembers: Me = { ...bothAdmin, workspaces: [demoted.workspaces[0], { id: 4, name: 'Team', role: 'member' }] }

test('a queued refusal makes no read once a newer login of the same account has replaced the one it was queued under', async () => {
  const gets = held()
  const calls = fakeFetch({
    ...quiet,
    'PUT /api/workspaces/1/search/settings': refused,
    'PUT /api/workspaces/4/search/settings': refused,
    'GET /api/me': () => gets.wait(),
  })
  const heard = vi.fn()
  rememberLogin(1, 'login-a', 1)
  render(<Holder first={sessionOf(bothAdmin, 'login-a')} onMe={heard} />)
  await screen.findByRole('navigation', { name: 'Sections' })
  await refuseOnce('/api/workspaces/1/search/settings')
  await waitFor(() => expect(gets.waiting).toHaveLength(1))
  await refuseOnce('/api/workspaces/4/search/settings')
  rememberLogin(1, 'login-b', 2)
  await act(async () => gets.waiting[0]({ body: sessionOf(bothAdmin, 'login-a') }))
  await act(async () => {})
  expect(reads(calls)).toHaveLength(1)
  expect(heard).not.toHaveBeenCalled()
})

test('a refusal queued for a workspace the first answer already shows as a member makes no second read', async () => {
  const gets = held()
  const calls = fakeFetch({
    ...quiet,
    'PUT /api/workspaces/1/search/settings': refused,
    'PUT /api/workspaces/4/search/settings': refused,
    'GET /api/me': () => gets.wait(),
  })
  const heard = vi.fn()
  render(<Holder first={bothAdmin} onMe={heard} />)
  await screen.findByRole('navigation', { name: 'Sections' })
  await refuseOnce('/api/workspaces/1/search/settings')
  await waitFor(() => expect(gets.waiting).toHaveLength(1))
  await refuseOnce('/api/workspaces/4/search/settings')
  await act(async () => gets.waiting[0]({ body: bothMembers }))
  await waitFor(() => expect(roles(heard)).toEqual(['1:member', '4:member']))
  await act(async () => {})
  expect(reads(calls)).toHaveLength(1)
})

const side: Workspace = { id: 9, name: 'Side project', role: 'admin' }
const creator: Me = { ...asAdmin, can_create_workspace: true }
const withSide = (me: Me): Me => ({ ...me, workspaces: [...me.workspaces, side] })
const staleReply = {
  ...withSide({ ...creator, workspaces: [asAdmin.workspaces[0], { id: 4, name: 'Team', role: 'admin' }] }),
  session: 'login-b',
  workspace: side,
}
const createdToast = '“Side project” was created.'
const shownToasts = () => within(screen.getByRole('region', { name: 'Notifications' }))

async function createWorkspace() {
  fireEvent.click(await screen.findByRole('button', { name: 'Workspace: Home' }))
  fireEvent.click(within(screen.getByRole('menu')).getByRole('menuitem', { name: 'New workspace' }))
  const dialog = await screen.findByRole('dialog', { name: 'New workspace' })
  fireEvent.change(within(dialog).getByLabelText(/^Name of the new workspace/), { target: { value: 'Side project' } })
  fireEvent.click(within(dialog).getByRole('button', { name: 'Create workspace' }))
}

const roles = (heard: ReturnType<typeof vi.fn>) =>
  (heard.mock.calls.at(-1)?.[0] as Me | undefined)?.workspaces.map((w) => `${w.id}:${w.role}`)

const sideConversations = { 'GET /api/workspaces/9/conversations': { body: { conversations: [] } } }

test('a creation answered while a read that started after it is in flight ends with the newest roles and the person in the new workspace', async () => {
  const posts = held()
  const gets = held()
  let readsMade = 0
  const calls = fakeFetch({
    ...quiet,
    ...sideConversations,
    'PUT /api/workspaces/1/search/settings': refused,
    'POST /api/workspaces': () => posts.wait(),
    'GET /api/me': () => {
      readsMade += 1
      return readsMade === 1
        ? gets.wait()
        : Promise.resolve({ body: withSide({ ...demoted, can_create_workspace: true }) })
    },
  })
  const heard = vi.fn()
  render(<Holder first={creator} onMe={heard} />)
  await screen.findByRole('navigation', { name: 'Sections' })
  await createWorkspace()
  await waitFor(() => expect(posts.waiting).toHaveLength(1))
  await refuseOnce()
  await waitFor(() => expect(gets.waiting).toHaveLength(1))
  await act(async () => posts.waiting[0]({ status: 201, body: staleReply }))
  await act(async () => gets.waiting[0]({ body: { ...demoted, can_create_workspace: true } }))
  await waitFor(() => expect(window.location.pathname).toBe('/w/9/conversations'))
  expect(roles(heard)).toEqual(['1:member', '4:member', '9:admin'])
  expect(reads(calls)).toHaveLength(2)
})

test('a creation answered after a read that started after it was taken ends with the newest roles and the person in the new workspace', async () => {
  const posts = held()
  const gets = held()
  const teamAdmin: Me = { ...creator, workspaces: [asAdmin.workspaces[0], { id: 4, name: 'Team', role: 'admin' }] }
  const calls = fakeFetch({
    ...quiet,
    ...sideConversations,
    'PUT /api/workspaces/1/search/settings': refused,
    'POST /api/workspaces': () => posts.wait(),
    'GET /api/me': () => gets.wait(),
  })
  const heard = vi.fn()
  render(<Holder first={teamAdmin} onMe={heard} />)
  await screen.findByRole('navigation', { name: 'Sections' })
  await createWorkspace()
  await waitFor(() => expect(posts.waiting).toHaveLength(1))
  await refuseOnce()
  await waitFor(() => expect(gets.waiting).toHaveLength(1))
  await act(async () =>
    gets.waiting[0]({ body: { ...teamAdmin, workspaces: [demoted.workspaces[0], teamAdmin.workspaces[1]] } }),
  )
  expect(roles(heard)).toEqual(['1:member', '4:admin'])
  await act(async () => posts.waiting[0]({ status: 201, body: staleReply }))
  await waitFor(() => expect(gets.waiting).toHaveLength(2))
  expect(window.location.pathname).toBe('/w/1/conversations')
  await act(async () =>
    gets.waiting[1]({ body: withSide({ ...creator, workspaces: [demoted.workspaces[0], demoted.workspaces[1]] }) }),
  )
  await waitFor(() => expect(window.location.pathname).toBe('/w/9/conversations'))
  expect(roles(heard)).toEqual(['1:member', '4:member', '9:admin'])
  expect(reads(calls)).toHaveLength(2)
})

test('a creation publishes nothing itself: the shell hears only the fresh read, and the person moves after it', async () => {
  const posts = held()
  const gets = held()
  const calls = fakeFetch({
    ...quiet,
    ...sideConversations,
    'POST /api/workspaces': () => posts.wait(),
    'GET /api/me': () => gets.wait(),
  })
  const heard = vi.fn()
  render(<Holder first={creator} onMe={heard} />)
  await screen.findByRole('navigation', { name: 'Sections' })
  await createWorkspace()
  await waitFor(() => expect(posts.waiting).toHaveLength(1))
  await act(async () => posts.waiting[0]({ status: 201, body: staleReply }))
  await waitFor(() => expect(gets.waiting).toHaveLength(1))
  expect(heard).not.toHaveBeenCalled()
  expect(window.location.pathname).toBe('/w/1/conversations')
  expect(reads(calls)[0].headers).toMatchObject({ 'x-taskto-expected-user': String(owner.id) })

  await act(async () => gets.waiting[0]({ body: withSide(creator) }))
  await waitFor(() => expect(window.location.pathname).toBe('/w/9/conversations'))
  expect(heard).toHaveBeenCalledTimes(1)
  expect(roles(heard)).toEqual(['1:admin', '4:member', '9:admin'])
  expect(reads(calls)).toHaveLength(1)
})

test('a creation whose login was replaced before the answer reads nothing, publishes nothing and opens nothing', async () => {
  const posts = held()
  const calls = fakeFetch({
    ...quiet,
    ...sideConversations,
    'POST /api/workspaces': () => posts.wait(),
    'GET /api/me': { body: withSide(creator) },
  })
  const heard = vi.fn()
  rememberLogin(1, 'login-a', 1)
  render(<Holder first={sessionOf(creator, 'login-a')} onMe={heard} />)
  await screen.findByRole('navigation', { name: 'Sections' })
  await createWorkspace()
  await waitFor(() => expect(posts.waiting).toHaveLength(1))
  rememberLogin(1, 'login-b', 2)
  await act(async () => posts.waiting[0]({ status: 201, body: { ...staleReply, session: 'login-b' } }))
  await act(async () => {})
  expect(reads(calls)).toHaveLength(0)
  expect(heard).not.toHaveBeenCalled()
  expect(window.location.pathname).toBe('/w/1/conversations')
  expect(screen.queryByText(createdToast)).toBeNull()
})

test('a creation whose login was replaced while its read was in flight publishes nothing and opens nothing', async () => {
  const posts = held()
  const gets = held()
  const calls = fakeFetch({
    ...quiet,
    ...sideConversations,
    'POST /api/workspaces': () => posts.wait(),
    'GET /api/me': () => gets.wait(),
  })
  const heard = vi.fn()
  rememberLogin(1, 'login-a', 1)
  render(<Holder first={sessionOf(creator, 'login-a')} onMe={heard} />)
  await screen.findByRole('navigation', { name: 'Sections' })
  await createWorkspace()
  await waitFor(() => expect(posts.waiting).toHaveLength(1))
  await act(async () => posts.waiting[0]({ status: 201, body: staleReply }))
  await waitFor(() => expect(gets.waiting).toHaveLength(1))
  rememberLogin(1, 'login-b', 2)
  await act(async () => gets.waiting[0]({ body: sessionOf(withSide(creator), 'login-a') }))
  await act(async () => {})
  expect(reads(calls)).toHaveLength(1)
  expect(heard).not.toHaveBeenCalled()
  expect(window.location.pathname).toBe('/w/1/conversations')
  expect(screen.queryByText(createdToast)).toBeNull()
})

test('a creation answer that names another login of the same account is never taken', async () => {
  const posts = held()
  const gets = held()
  fakeFetch({
    ...quiet,
    ...sideConversations,
    'POST /api/workspaces': () => posts.wait(),
    'GET /api/me': () => gets.wait(),
  })
  const heard = vi.fn()
  rememberLogin(1, 'login-a', 1)
  render(<Holder first={sessionOf(creator, 'login-a')} onMe={heard} />)
  await screen.findByRole('navigation', { name: 'Sections' })
  await createWorkspace()
  await waitFor(() => expect(posts.waiting).toHaveLength(1))
  await act(async () => posts.waiting[0]({ status: 201, body: staleReply }))
  await waitFor(() => expect(gets.waiting).toHaveLength(1))
  await act(async () => gets.waiting[0]({ body: sessionOf(withSide(creator), 'login-b') }))
  await act(async () => {})
  expect(heard).not.toHaveBeenCalled()
  expect(window.location.pathname).toBe('/w/1/conversations')
})

test('a creation whose fresh read fails says it was made, closes the dialog, offers no Open action and opens nothing, with no earlier read', async () => {
  const posts = held()
  fakeFetch({
    ...quiet,
    ...sideConversations,
    'POST /api/workspaces': () => posts.wait(),
    'GET /api/me': { status: 500, body: { error: 'down' } },
  })
  const heard = vi.fn()
  render(<Holder first={creator} onMe={heard} />)
  await screen.findByRole('navigation', { name: 'Sections' })
  await createWorkspace()
  await waitFor(() => expect(posts.waiting).toHaveLength(1))
  await act(async () => posts.waiting[0]({ status: 201, body: staleReply }))
  expect(await shownToasts().findByText(createdToast)).toBeTruthy()
  expect(screen.queryByRole('dialog')).toBeNull()
  expect(screen.queryByRole('button', { name: 'Open it' })).toBeNull()
  expect(heard).not.toHaveBeenCalled()
  expect(window.location.pathname).toBe('/w/1/conversations')
})

test('a second click after the creation answered 201 and its fresh read failed sends no second creation', async () => {
  const posts = held()
  const calls = fakeFetch({
    ...quiet,
    ...sideConversations,
    'POST /api/workspaces': () => posts.wait(),
    'GET /api/me': { status: 500, body: { error: 'down' } },
  })
  render(<Holder first={creator} onMe={vi.fn()} />)
  await screen.findByRole('navigation', { name: 'Sections' })
  await createWorkspace()
  await waitFor(() => expect(posts.waiting).toHaveLength(1))
  await act(async () => posts.waiting[0]({ status: 201, body: staleReply }))
  await waitFor(() => expect(reads(calls)).toHaveLength(1))
  await act(async () => {})
  const again = screen.queryByRole('button', { name: 'Create workspace' })
  if (again) fireEvent.click(again)
  await act(async () => {})
  expect(calls.filter((c) => c.method === 'POST' && c.path === '/api/workspaces')).toHaveLength(1)
})

async function createWhileReadIsInFlight(first: Me, session?: string) {
  const posts = held()
  const gets = held()
  const calls = fakeFetch({
    ...quiet,
    ...sideConversations,
    'PUT /api/workspaces/1/search/settings': refused,
    'POST /api/workspaces': () => posts.wait(),
    'GET /api/me': () => gets.wait(),
  })
  const heard = vi.fn()
  render(<Holder first={session ? sessionOf(first, session) : first} onMe={heard} />)
  await screen.findByRole('navigation', { name: 'Sections' })
  await createWorkspace()
  await waitFor(() => expect(posts.waiting).toHaveLength(1))
  await refuseOnce()
  await waitFor(() => expect(gets.waiting).toHaveLength(1))
  await act(async () => posts.waiting[0]({ status: 201, body: staleReply }))
  return { gets, heard, calls }
}

test('a creation whose fresh read fails after an earlier read showed the workspace says it was made and opens nothing', async () => {
  const { gets, heard, calls } = await createWhileReadIsInFlight(creator)
  await act(async () => gets.waiting[0]({ body: withSide({ ...demoted, can_create_workspace: true }) }))
  await waitFor(() => expect(gets.waiting).toHaveLength(2))
  await act(async () => gets.waiting[1]({ status: 500, body: { error: 'down' } }))
  expect(await shownToasts().findByText(createdToast)).toBeTruthy()
  expect(screen.queryByRole('dialog')).toBeNull()
  expect(screen.queryByRole('button', { name: 'Open it' })).toBeNull()
  expect(window.location.pathname).toBe('/w/1/conversations')
  expect(heard).toHaveBeenCalledTimes(1)
  expect(reads(calls)).toHaveLength(2)
})

test('a creation whose fresh read answers for a replacement login after an earlier read showed the workspace opens nothing', async () => {
  rememberLogin(1, 'login-a', 1)
  const { gets, heard } = await createWhileReadIsInFlight(creator, 'login-a')
  await act(async () =>
    gets.waiting[0]({ body: sessionOf(withSide({ ...demoted, can_create_workspace: true }), 'login-a') }),
  )
  await waitFor(() => expect(gets.waiting).toHaveLength(2))
  await act(async () => gets.waiting[1]({ body: sessionOf(withSide(creator), 'login-b') }))
  await act(async () => {})
  expect(heard).toHaveBeenCalledTimes(1)
  expect(screen.queryByText(createdToast)).toBeNull()
  expect(window.location.pathname).toBe('/w/1/conversations')
})

test('a creation whose only fresh read answers for a replacement login shows no notice and opens nothing', async () => {
  const posts = held()
  const gets = held()
  fakeFetch({
    ...quiet,
    ...sideConversations,
    'POST /api/workspaces': () => posts.wait(),
    'GET /api/me': () => gets.wait(),
  })
  const heard = vi.fn()
  rememberLogin(1, 'login-a', 1)
  render(<Holder first={sessionOf(creator, 'login-a')} onMe={heard} />)
  await screen.findByRole('navigation', { name: 'Sections' })
  await createWorkspace()
  await waitFor(() => expect(posts.waiting).toHaveLength(1))
  await act(async () => posts.waiting[0]({ status: 201, body: staleReply }))
  await waitFor(() => expect(gets.waiting).toHaveLength(1))
  await act(async () => gets.waiting[0]({ body: sessionOf(withSide(creator), 'login-b') }))
  await act(async () => {})
  expect(heard).not.toHaveBeenCalled()
  expect(screen.queryByText(createdToast)).toBeNull()
  expect(window.location.pathname).toBe('/w/1/conversations')
})

test('a creation whose shell went away while its read was in flight says nothing to the next one', async () => {
  const posts = held()
  const gets = held()
  fakeFetch({
    ...quiet,
    ...sideConversations,
    'POST /api/workspaces': () => posts.wait(),
    'GET /api/me': () => gets.wait(),
  })
  const heard = vi.fn()
  const { unmount } = render(<Holder first={creator} onMe={heard} />)
  await screen.findByRole('navigation', { name: 'Sections' })
  await createWorkspace()
  await waitFor(() => expect(posts.waiting).toHaveLength(1))
  await act(async () => posts.waiting[0]({ status: 201, body: staleReply }))
  await waitFor(() => expect(gets.waiting).toHaveLength(1))
  unmount()
  await act(async () => gets.waiting[0]({ body: withSide(creator) }))
  render(<Toaster />)
  await act(async () => {})
  expect(screen.queryByText(createdToast)).toBeNull()
  expect(heard).not.toHaveBeenCalled()
})

test('a workspace rename refreshes the switcher', async () => {
  beginSession(1)
  const renamed = { ...asAdmin, workspaces: [{ ...asAdmin.workspaces[0], name: 'Studio' }, asAdmin.workspaces[1]] }
  fakeFetch({ ...quiet, 'GET /api/me': { body: renamed } })
  render(<Holder first={asAdmin} />)
  await screen.findByRole('button', { name: 'Workspace: Home' })
  act(() => window.dispatchEvent(new Event('taskto:workspace-renamed')))
  expect(await screen.findByRole('button', { name: 'Workspace: Studio' })).toBeTruthy()
})

test('the admin entry shows waiting approvals and clears after a decision', async () => {
  let count = 2
  fakeFetch({
    ...quiet,
    'GET /api/workspaces/1/approval-count': () => ({ body: { count } }),
  })
  render(<Holder first={asAdmin} />)
  expect(await screen.findByRole('link', { name: 'Workspace admin, 2 requests waiting' })).toBeTruthy()
  count = 0
  act(() => window.dispatchEvent(new Event('taskto:approvals-changed')))
  await waitFor(() => expect(screen.getByRole('link', { name: 'Workspace admin' })).toBeTruthy())
})

test.each([
  [403, 'workspace_suspended', true],
  [404, 'workspace_not_found', false],
])('a %s %s refusal on a read refreshes the account whatever the role', async (status, code, kept) => {
  beginSession(1)
  const next: Me = {
    ...asAdmin,
    workspaces: [asAdmin.workspaces[0], ...(kept ? [{ ...asAdmin.workspaces[1], suspended: true }] : [])],
  }
  const calls = fakeFetch({
    ...quiet,
    'GET /api/me': { body: next },
    'GET /api/workspaces/4/things': { status, body: { error: 'refused', code } },
  })
  render(<Holder first={asAdmin} />)
  await screen.findByRole('button', { name: 'Workspace: Home' })
  await act(async () => {
    await api('/api/workspaces/4/things').catch(() => undefined)
  })
  await waitFor(() => expect(reads(calls)).toHaveLength(1))
  fireEvent.click(screen.getByRole('button', { name: 'Workspace: Home' }))
  const menu = await screen.findByRole('menu')
  expect(within(menu).queryAllByRole('menuitemradio').length).toBe(kept ? 2 : 1)
  expect(within(menu).queryAllByText('Suspended').length).toBe(kept ? 1 : 0)
})

test('a refusal that only concerns a space does not refresh the account', async () => {
  beginSession(1)
  const calls = fakeFetch({
    ...quiet,
    'GET /api/me': { body: asAdmin },
    'GET /api/workspaces/4/spaces/9/things': { status: 404, body: { error: 'gone', code: 'space_not_found' } },
  })
  render(<Holder first={asAdmin} />)
  await screen.findByRole('button', { name: 'Workspace: Home' })
  await act(async () => {
    await api('/api/workspaces/4/spaces/9/things').catch(() => undefined)
  })
  await act(async () => {})
  expect(reads(calls)).toHaveLength(0)
})

test('requesting and cancelling a workspace deletion update the switcher and the shell with no reload', async () => {
  beginSession(1)
  window.history.replaceState(null, '', '/w/1/server/workspaces')
  const operator: Me = {
    ...asAdmin,
    is_operator: true,
    workspaces: [asAdmin.workspaces[0], { id: 2, name: 'Finance', role: 'member' }],
  }
  let suspended = false
  const created = '2026-12-10T12:00:00.000Z'
  const pending = {
    state: 'requested',
    purge_after: '2027-01-19T09:00:00.000Z',
    purge_blocked: null,
    purge_checked_at: null,
  }
  const record = {
    id: 9,
    workspace_id: 2,
    workspace_created_at: created,
    state: 'requested',
    requested_at: '2026-12-20T09:00:00.000Z',
    requested_by: { id: 1, name: 'Owner' },
    purge_after: pending.purge_after,
    cancelled_at: null,
    cancelled_by: null,
  }
  const calls = fakeFetch({
    ...quiet,
    'GET /api/me': () => ({
      body: { ...operator, workspaces: [operator.workspaces[0], { ...operator.workspaces[1], suspended }] },
    }),
    'GET /api/workspaces/1/workspace-directory': () => ({
      body: {
        workspaces: [
          {
            id: 1,
            name: 'Home',
            created_at: '2026-12-01T09:00:00.000Z',
            is_setup: true,
            members: 1,
            shared_spaces: 0,
            deletion: null,
          },
          {
            id: 2,
            name: 'Finance',
            created_at: created,
            is_setup: false,
            members: 1,
            shared_spaces: 0,
            deletion: suspended ? pending : null,
          },
        ],
      },
    }),
    'GET /api/workspaces/1/deletion': { status: 404, body: { error: 'none', code: 'workspace_deletion_not_found' } },
    'GET /api/workspaces/2/deletion': () => ({ body: record }),
    'POST /api/workspaces/2/deletion': () => {
      suspended = true
      return { status: 201, body: record }
    },
    'DELETE /api/workspaces/2/deletion': () => {
      suspended = false
      return { body: { ...record, state: 'cancelled' } }
    },
  })
  render(<Holder first={operator} />)
  fireEvent.click(await screen.findByRole('button', { name: 'Delete Finance' }))
  let dialog = await screen.findByRole('dialog', { name: 'Delete Finance?' })
  fireEvent.change(within(dialog).getByLabelText(/Type the workspace’s name/), { target: { value: 'Finance' } })
  fireEvent.change(within(dialog).getByLabelText(/Your password/), { target: { value: 'secret' } })
  fireEvent.click(within(dialog).getByRole('button', { name: 'Delete workspace' }))
  await waitFor(() => expect(reads(calls)).toHaveLength(1))
  fireEvent.click(await screen.findByRole('button', { name: 'Workspace: Home' }))
  let menu = await screen.findByRole('menu')
  await waitFor(() => expect(within(menu).queryAllByText('Suspended')).toHaveLength(1))
  fireEvent.keyDown(menu, { key: 'Escape' })
  act(() => navigate('/w/2/conversations'))
  expect(await screen.findByRole('heading', { name: 'Finance is suspended' })).toBeTruthy()
  act(() => navigate('/w/1/server/workspaces'))
  fireEvent.click(await screen.findByRole('button', { name: 'Cancel deletion of Finance' }))
  dialog = await screen.findByRole('dialog', { name: 'Cancel the deletion of Finance?' })
  fireEvent.change(within(dialog).getByLabelText(/Your password/), { target: { value: 'secret' } })
  fireEvent.click(within(dialog).getByRole('button', { name: 'Cancel deletion' }))
  await waitFor(() => expect(reads(calls)).toHaveLength(2))
  fireEvent.click(await screen.findByRole('button', { name: 'Workspace: Home' }))
  menu = await screen.findByRole('menu')
  await waitFor(() => expect(within(menu).queryAllByText('Suspended')).toHaveLength(0))
  fireEvent.keyDown(menu, { key: 'Escape' })
  act(() => navigate('/w/2/conversations'))
  await act(async () => {})
  expect(screen.queryByRole('heading', { name: 'Finance is suspended' })).toBeNull()
})
