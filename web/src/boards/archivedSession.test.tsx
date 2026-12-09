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
const second = {
  ...first,
  user: { id: 2, email: 'second@example.com', name: 'Second' },
  session: 's2',
} as unknown as Me

const B = '/api/workspaces/1/spaces/3/boards'
const C = `${B}/7/cards`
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
const archivedCard = {
  id: 5,
  board_id: 7,
  title: 'First private plan',
  body: '',
  column: 'archived',
  rank: 'V',
  archived_from: 'doing',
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

beforeEach(() => {
  window.history.replaceState(null, '', '/w/1/boards')
})
afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
})

for (const next of ['someone else', 'the same person on a newer login'] as const) {
  test(`an archived list still on its way when a person signs out never reaches ${next} signing in`, async () => {
    let me: Me = first
    let release = () => {}
    const gate = new Promise<void>((resolve) => {
      release = resolve
    })
    let archivedAsked = 0
    fakeFetch({
      'GET /api/setup': { body: { needed: false } },
      'GET /api/me': () => ({ body: me }),
      'GET /api/login/methods': { body: { password: true, sso: [] } },
      'POST /api/logout': { status: 204 },
      'POST /api/login': () => {
        me = next === 'someone else' ? second : { ...first, session: 's3' }
        return { body: me }
      },
      'GET /api/workspaces/1/spaces': { body: { spaces: [space] } },
      [`GET ${B}`]: { body: { boards: [board] } },
      [`GET ${C}`]: async (call) => {
        if (call.path !== `${C}?column=archived`) return { body: { cards: [] } }
        archivedAsked++
        if (archivedAsked > 1) return { body: { cards: [] } }
        await gate
        return { body: { cards: [archivedCard] } }
      },
    })
    render(<App />)
    const filters = await screen.findByRole('group', { name: 'Filter the cards' })
    fireEvent.click(within(filters).getByRole('checkbox', { name: 'Show archived cards instead of the board' }))
    await waitFor(() => expect(archivedAsked).toBe(1))

    fireEvent.click(await screen.findByRole('button', { name: /^Account: First/ }))
    fireEvent.click(within(screen.getByRole('menu')).getByRole('menuitem', { name: 'Sign out' }))
    await screen.findByLabelText('Password', {}, { timeout: 5000 })
    fireEvent.change(screen.getByLabelText('Email'), { target: { value: 'person@example.com' } })
    fireEvent.change(screen.getByLabelText('Password'), { target: { value: 'fake-password-123' } })
    fireEvent.click(screen.getByRole('button', { name: 'Sign in' }))
    await screen.findByRole('button', { name: /^Account: (First|Second)/ }, { timeout: 5000 })
    const again = await screen.findByRole('group', { name: 'Filter the cards' })
    fireEvent.click(within(again).getByRole('checkbox', { name: 'Show archived cards instead of the board' }))
    const archived = await screen.findByRole('region', { name: 'Archived cards' })
    await within(archived).findByText('No archived cards.')

    await act(async () => release())
    await new Promise((r) => setTimeout(r, 50))
    expect(screen.queryByText('First private plan')).toBeNull()
    expect(within(archived).getByText('No archived cards.')).toBeTruthy()
  })
}

test('an archived list asked under the previous login is not shown when another tab signs into the same account', async () => {
  let release = () => {}
  const gate = new Promise<void>((resolve) => {
    release = resolve
  })
  let me: Me = first
  let archivedAsked = 0
  const calls = fakeFetch({
    'GET /api/setup': { body: { needed: false } },
    'GET /api/me': () => ({ body: me }),
    'GET /api/workspaces/1/spaces': { body: { spaces: [space] } },
    [`GET ${B}`]: { body: { boards: [board] } },
    [`GET ${C}`]: { body: { cards: [] } },
    [`GET ${C}?column=archived`]: async () => {
      archivedAsked++
      if (archivedAsked > 1) return { body: { cards: [] } }
      await gate
      return { body: { cards: [archivedCard] } }
    },
  })
  render(<App />)
  const filters = await screen.findByRole('group', { name: 'Filter the cards' })
  expect(browserLogin()).toMatchObject({ user: 1, session: 's1' })
  fireEvent.click(within(filters).getByRole('checkbox', { name: 'Show archived cards instead of the board' }))
  const archived = await screen.findByRole('region', { name: 'Archived cards' })
  const asked = () => calls.find((call) => call.path === `${C}?column=archived`)
  await waitFor(() => expect(asked()).toBeDefined())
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
    await asked()?.read
  })
  await waitFor(() => expect(within(archived).getByText('No archived cards.')).toBeTruthy())
  expect(within(archived).queryByText('First private plan')).toBeNull()
})

test('an archived list asked again after a newer login never carries another account’s list before this tab hears the switch', async () => {
  let release = () => {}
  const gate = new Promise<void>((resolve) => {
    release = resolve
  })
  let me: Me = first
  let archivedAsked = 0
  const calls = fakeFetch({
    'GET /api/setup': { body: { needed: false } },
    'GET /api/me': () => ({ body: me }),
    'GET /api/workspaces/1/spaces': { body: { spaces: [space] } },
    [`GET ${B}`]: { body: { boards: [board] } },
    [`GET ${C}`]: { body: { cards: [] } },
    [`GET ${C}?column=archived`]: async (call) => {
      if (++archivedAsked === 1) {
        await gate
        return { body: { cards: [archivedCard] } }
      }
      const expected = call.headers['x-taskto-expected-user']
      if (expected && expected !== String(me.user.id)) {
        return { status: 409, body: { code: 'session_account_changed' } }
      }
      return { body: { cards: [{ ...archivedCard, id: 8, title: 'Second session plan' }] } }
    },
  })
  render(<App />)
  const filters = await screen.findByRole('group', { name: 'Filter the cards' })
  expect(browserLogin()).toMatchObject({ user: 1, session: 's1' })
  fireEvent.click(within(filters).getByRole('checkbox', { name: 'Show archived cards instead of the board' }))
  const asked = () => calls.find((call) => call.path === `${C}?column=archived`)
  await waitFor(() => expect(asked()).toBeDefined())
  me = second
  expect(rememberLogin(2, 's2')).toBe('ok')
  expect(browserLogin()).toMatchObject({ user: 2, session: 's2' })
  expect(screen.getByRole('button', { name: /^Account: First/ })).toBeTruthy()
  await act(async () => {
    release()
    await asked()?.read
  })
  await new Promise((r) => setTimeout(r, 50))
  expect(screen.queryByText('Second session plan')).toBeNull()
})
