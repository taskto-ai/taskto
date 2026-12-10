// @vitest-environment jsdom

import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'
import type { Me } from '../api'
import { browserLogin, rememberLogin } from '../offline/pendingSignOut'
import { fakeFetch } from '../test/fakes'

const { App } = await import('../App')

const first = {
  user: { id: 1, email: 'first@example.com', name: 'First' },
  workspaces: [{ id: 1, name: 'Home', role: 'admin' }],
  session: 's1',
} as unknown as Me

const B = '/api/workspaces/1/spaces/3/boards'
const C = `${B}/7/cards`
const D = '/api/workspaces/1/spaces/3/docs'
const space = {
  id: 3,
  workspace_id: 1,
  kind: 'shared',
  name: 'Team',
  archived_at: null,
  role: 'editor',
  access: 'write',
}
const board = { id: 7, space_id: 3, kind: 'team', name: 'Launch', archived_at: null, version: 1 }
const card = {
  id: 1,
  board_id: 7,
  title: 'Write the post',
  body: '',
  column: 'todo',
  rank: 'V',
  archived_from: null,
  assignee: null,
  blocked: false,
  blocked_reason: null,
  blocked_by: [],
  docs: [],
  conversations: [],
  due: null,
  labels: [],
  version: 1,
  updated_at: '2026-01-01T00:00:00Z',
  updated_by: { id: 2, name: 'Ann', agent: false },
}
const docs = (...paths: string[]) => ({
  docs: paths.map((path) => ({ path, version: 'v1', size: 1, versioned: true })),
})

beforeEach(() => {
  window.history.replaceState(null, '', '/w/1/boards')
})
afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
})

test('a document list asked under the previous login is not shown when another tab signs into the same account', async () => {
  let release = () => {}
  const gate = new Promise<void>((resolve) => {
    release = resolve
  })
  let me: Me = first
  let asked = 0
  const calls = fakeFetch({
    'GET /api/setup': { body: { needed: false } },
    'GET /api/me': () => ({ body: me }),
    'GET /api/workspaces/1/spaces': { body: { spaces: [space] } },
    [`GET ${B}`]: { body: { boards: [board] } },
    [`GET ${C}`]: { body: { cards: [card] } },
    [`GET ${C}/1`]: { body: { ...card, comments: [] } },
    'GET /api/workspaces/1/spaces/3/members': { body: { members: [] } },
    'GET /api/workspaces/1/conversations': { body: { conversations: [] } },
    'GET /api/workspaces/1/conversations?archived=true': { body: { conversations: [] } },
    [`GET ${D}`]: async () => {
      asked++
      if (asked > 1) return { body: docs('new-login.md') }
      await gate
      return { body: docs('old-login.md') }
    },
  })
  render(<App />)
  fireEvent.click(await screen.findByRole('button', { name: /^Write the post/ }))
  const view = await screen.findByRole('region', { name: 'Write the post' })
  fireEvent.click(await within(view).findByRole('button', { name: 'Link a document…' }))
  const picker = within(view).getByRole('group', { name: 'Link a document' })
  const held = () => calls.find((call) => call.path.startsWith(D))
  await waitFor(() => expect(held()).toBeDefined())
  act(() => {
    me = { ...first, session: 's3' } as unknown as Me
    expect(rememberLogin(1, 's3')).toBe('ok')
    window.dispatchEvent(
      new StorageEvent('storage', { key: 'taskto:offline-last', newValue: JSON.stringify({ id: 1, name: 'First' }) }),
    )
  })
  expect(browserLogin()).toMatchObject({ user: 1, session: 's3' })
  await act(async () => {
    release()
    await held()?.read
  })
  await within(picker).findByRole('button', { name: 'Link new-login.md' })
  expect(within(picker).queryByRole('button', { name: 'Link old-login.md' })).toBeNull()
})
