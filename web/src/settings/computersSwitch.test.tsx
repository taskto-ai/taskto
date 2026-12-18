// @vitest-environment jsdom

import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { afterEach, expect, test, vi } from 'vitest'
import type { ComputerNode, Me, Workspace } from '../api'
import { rememberLogin } from '../offline/pendingSignOut'
import { beginSession, endSession } from '../session'
import { fakeFetch } from '../test/fakes'
import { answer } from '../test/ui'
import { ComputersSwitchPanel } from './ComputersSwitch'
import { SettingsPage } from './SettingsPage'

afterEach(() => {
  cleanup()
  endSession()
  window.localStorage.clear()
  vi.unstubAllGlobals()
})

const LIST = 'GET /api/me/nodes'
const PATCH = 'PATCH /api/workspaces/1'
const home: Workspace = { id: 1, name: 'Home', role: 'admin' }
const team: Workspace = { id: 2, name: 'Team', role: 'member' }
const me = (over: Partial<Me> = {}): Me => ({
  user: { id: 1, email: 'owner@example.com', name: 'Owner' },
  workspaces: [home, team],
  can_create_workspace: false,
  has_password: true,
  password_login: true,
  is_operator: false,
  computers: true,
  ...over,
})
const node = (over: Partial<ComputerNode>): ComputerNode => ({
  id: 7,
  name: 'Studio laptop',
  os: 'linux',
  version: '1.2.3',
  address: '192.0.2.9',
  phrase: 'amber moon pine',
  install: 'protected',
  created_at: '2026-12-03T10:00:00.000Z',
  confirmed: true,
  workspaces: [],
  behind: false,
  online: false,
  last_seen_at: null,
  last_address: null,
  doctor: null,
  ...over,
})
const reads = (calls: { method: string; path: string }[]) =>
  calls.filter((c) => c.method === 'GET' && c.path === '/api/me/nodes').length

test('the switch shows the server state, asks before turning off, and sends the choice', async () => {
  const state = { off: [] as number[] }
  const calls = fakeFetch({
    [LIST]: () => ({ body: { nodes: [], workspaces_off: state.off } }),
    [PATCH]: (call) => {
      state.off = (call.body as { nodes: string }).nodes === 'off' ? [1] : []
      return { body: {} }
    },
  })
  render(<ComputersSwitchPanel workspace={1} user={1} />)
  const toggle = (await screen.findByRole('switch', {
    name: 'Allow members to use their own computers here',
  })) as HTMLInputElement
  expect(toggle.checked).toBe(true)
  fireEvent.click(toggle)
  await answer('Turn off')
  await waitFor(() => expect(toggle.checked).toBe(false))
  expect(calls.find((c) => c.method === 'PATCH')?.body).toEqual({ nodes: 'off' })
  fireEvent.click(toggle)
  await waitFor(() => expect(toggle.checked).toBe(true))
  expect(calls.filter((c) => c.method === 'PATCH').map((c) => c.body)).toEqual([{ nodes: 'off' }, { nodes: 'allowed' }])
})

test('declining the question sends nothing', async () => {
  const calls = fakeFetch({ [LIST]: { body: { nodes: [], workspaces_off: [] } } })
  render(<ComputersSwitchPanel workspace={1} user={1} />)
  fireEvent.click(await screen.findByRole('switch', { name: 'Allow members to use their own computers here' }))
  await answer('Cancel')
  await new Promise((r) => setTimeout(r, 20))
  expect(calls.some((c) => c.method === 'PATCH')).toBe(false)
})

test('a refusal is shown and the switch goes back to what the server holds', async () => {
  const calls = fakeFetch({
    [LIST]: { body: { nodes: [], workspaces_off: [] } },
    [PATCH]: { status: 403, body: { error: 'x', code: 'admin_only' } },
  })
  render(<ComputersSwitchPanel workspace={1} user={1} />)
  const toggle = (await screen.findByRole('switch', {
    name: 'Allow members to use their own computers here',
  })) as HTMLInputElement
  fireEvent.click(toggle)
  await answer('Turn off')
  expect(await screen.findByText('Only a workspace admin can do this.')).toBeTruthy()
  expect(toggle.checked).toBe(true)
  expect(reads(calls)).toBe(1)
})

test('a change answered after the session ended reads nothing', async () => {
  beginSession(1)
  let release: () => void = () => {}
  const calls = fakeFetch({
    [LIST]: { body: { nodes: [], workspaces_off: [] } },
    [PATCH]: () => new Promise((resolve) => (release = () => resolve({ body: {} }))),
  })
  render(<ComputersSwitchPanel workspace={1} user={1} />)
  fireEvent.click(await screen.findByRole('switch', { name: 'Allow members to use their own computers here' }))
  await answer('Turn off')
  await waitFor(() => expect(calls.some((c) => c.method === 'PATCH')).toBe(true))
  endSession()
  release()
  await new Promise((r) => setTimeout(r, 30))
  expect(reads(calls)).toBe(1)
})

test('a question answered after the session ended sends nothing', async () => {
  beginSession(1)
  const calls = fakeFetch({ [LIST]: { body: { nodes: [], workspaces_off: [] } } })
  render(<ComputersSwitchPanel workspace={1} user={1} />)
  fireEvent.click(await screen.findByRole('switch', { name: 'Allow members to use their own computers here' }))
  const dialog = await screen.findByRole('alertdialog')
  endSession()
  fireEvent.click(within(dialog).getByRole('button', { name: 'Turn off' }))
  await new Promise((r) => setTimeout(r, 30))
  expect(calls.some((c) => c.method === 'PATCH')).toBe(false)
})

test('a list for the workspace left behind, answered after the new one, does not decide the switch', async () => {
  const releases: (() => void)[] = []
  const bodies = [
    { nodes: [], workspaces_off: [] },
    { nodes: [], workspaces_off: [2] },
  ]
  let asked = 0
  fakeFetch({
    [LIST]: () => {
      const mine = bodies[asked++] as unknown
      return new Promise((resolve) => releases.push(() => resolve({ body: mine })))
    },
  })
  const { rerender } = render(<ComputersSwitchPanel workspace={1} user={1} />)
  await waitFor(() => expect(releases).toHaveLength(1))
  rerender(<ComputersSwitchPanel workspace={2} user={1} />)
  await waitFor(() => expect(releases).toHaveLength(2))
  releases[1]?.()
  const toggle = (await screen.findByRole('switch', {
    name: 'Allow members to use their own computers here',
  })) as HTMLInputElement
  expect(toggle.checked).toBe(false)
  releases[0]?.()
  await new Promise((r) => setTimeout(r, 30))
  expect(toggle.checked).toBe(false)
})

test('the switch is on the General page of an admin only when the server has computers on', async () => {
  fakeFetch({
    [LIST]: { body: { nodes: [], workspaces_off: [] } },
    'GET /api/workspaces/1/publications': {
      body: { public_links: 'off', public_form_daily_cap: 500, publications: [] },
    },
  })
  const { unmount } = render(<SettingsPage me={me()} workspace={home} tab="general" />)
  expect(await screen.findByRole('switch', { name: 'Allow members to use their own computers here' })).toBeTruthy()
  unmount()
  render(<SettingsPage me={me({ computers: false })} workspace={home} tab="general" />)
  await screen.findByRole('switch', { name: 'Allow public links' })
  expect(screen.queryByRole('switch', { name: 'Allow members to use their own computers here' })).toBeNull()
})

test('a member of the workspace has no General page, so no switch', () => {
  fakeFetch({ [LIST]: { body: { nodes: [], workspaces_off: [] } } })
  render(
    <SettingsPage
      me={me({ workspaces: [{ ...home, role: 'member' }, team] })}
      workspace={{ ...home, role: 'member' }}
      tab="general"
    />,
  )
  expect(screen.queryByRole('switch', { name: 'Allow members to use their own computers here' })).toBeNull()
})

const row = async () => {
  const name = await screen.findByText('Studio laptop')
  return name.closest('li, tr, div') as HTMLElement
}

test('the list says online or offline with the last connection, and never connected', async () => {
  fakeFetch({
    [LIST]: {
      body: {
        nodes: [
          node({ id: 7, online: true, last_seen_at: '2026-12-04T10:00:00Z', last_address: '203.0.113.7' }),
          node({ id: 8, name: 'Old desktop', online: false, last_seen_at: '2026-12-01T09:00:00Z', last_address: null }),
          node({ id: 9, name: 'New box' }),
        ],
        workspaces_off: [],
      },
    },
  })
  render(<SettingsPage me={me()} workspace={home} tab="computers" />)
  await row()
  expect(screen.getAllByText('Online')).toHaveLength(1)
  expect(screen.getAllByText('Offline')).toHaveLength(2)
  expect(screen.getByText(/Last connected .*from 203\.0\.113\.7/)).toBeTruthy()
  expect(screen.getAllByText(/Last connected/)).toHaveLength(2)
  expect(screen.getByText(/Never connected/)).toBeTruthy()
})

test('a waiting computer has no online state', async () => {
  fakeFetch({ [LIST]: { body: { nodes: [node({ confirmed: false })], workspaces_off: [] } } })
  render(<SettingsPage me={me()} workspace={home} tab="computers" />)
  await screen.findByText('Waiting for you')
  expect(screen.queryByText('Online')).toBeNull()
  expect(screen.queryByText('Offline')).toBeNull()
  expect(screen.queryByText(/Never connected|Last connected/)).toBeNull()
})

test('the computer dialog shows its state and last connection', async () => {
  fakeFetch({
    [LIST]: {
      body: {
        nodes: [node({ online: true, last_seen_at: '2026-12-04T10:00:00Z', last_address: '203.0.113.7' })],
        workspaces_off: [],
      },
    },
  })
  render(<SettingsPage me={me()} workspace={home} tab="computers" />)
  fireEvent.click(await screen.findByRole('button', { name: 'Choose workspaces Studio laptop' }))
  const dialog = await screen.findByRole('dialog')
  expect(within(dialog).getByText(/Last connected .* from 203\.0\.113\.7/)).toBeTruthy()
})

const PUT = 'PUT /api/me/nodes/7/workspaces'

test('a workspace whose admins turned computers off is disabled and never sent', async () => {
  const calls = fakeFetch({
    [LIST]: { body: { nodes: [node({ workspaces: [1] })], workspaces_off: [2] } },
    [PUT]: { status: 204 },
  })
  render(<SettingsPage me={me()} workspace={home} tab="computers" />)
  fireEvent.click(await screen.findByRole('button', { name: 'Choose workspaces Studio laptop' }))
  const dialog = await screen.findByRole('dialog')
  const off = within(dialog).getByRole('checkbox', {
    name: 'Team (its admins turned computers off)',
  }) as HTMLInputElement
  expect(off.disabled).toBe(true)
  expect(off.checked).toBe(false)
  fireEvent.click(within(dialog).getByRole('checkbox', { name: 'Home' }))
  fireEvent.click(within(dialog).getByRole('button', { name: 'Save' }))
  await waitFor(() => expect(calls.some((c) => c.method === 'PUT')).toBe(true))
  expect(calls.find((c) => c.method === 'PUT')?.body).toEqual({ workspaces: [] })
})

test('a refusal because computers were turned off meanwhile is shown and the list is read again', async () => {
  let off: number[] = []
  const calls = fakeFetch({
    [LIST]: () => ({ body: { nodes: [node({ workspaces: [1] })], workspaces_off: off } }),
    [PUT]: () => {
      off = [2]
      return { status: 409, body: { error: 'x', code: 'nodes_off' } }
    },
  })
  render(<SettingsPage me={me()} workspace={home} tab="computers" />)
  fireEvent.click(await screen.findByRole('button', { name: 'Choose workspaces Studio laptop' }))
  const dialog = await screen.findByRole('dialog')
  fireEvent.click(within(dialog).getByRole('checkbox', { name: 'Team' }))
  fireEvent.change(within(dialog).getByLabelText('Your password'), { target: { value: 'right-pass' } })
  fireEvent.click(within(dialog).getByRole('button', { name: 'Save' }))
  expect(await within(dialog).findByText(/turned computers off/)).toBeTruthy()
  await waitFor(() => expect(reads(calls)).toBe(2))
  await act(async () => {})
  expect((within(dialog).getByRole('checkbox', { name: /Team/ }) as HTMLInputElement).disabled).toBe(true)
  fireEvent.click(within(dialog).getByRole('button', { name: 'Save' }))
  await waitFor(() => expect(calls.filter((c) => c.method === 'PUT')).toHaveLength(2))
  expect(calls.filter((c) => c.method === 'PUT')[1]?.body).toEqual({ workspaces: [1] })
})

test('a question answered after the same account signed in again elsewhere sends nothing', async () => {
  const calls = fakeFetch({ [LIST]: { body: { nodes: [], workspaces_off: [] } }, [PATCH]: { body: {} } })
  beginSession(1)
  rememberLogin(1, 'first-login')
  render(<ComputersSwitchPanel workspace={1} user={1} />)
  fireEvent.click(await screen.findByRole('switch', { name: 'Allow members to use their own computers here' }))
  const dialog = await screen.findByRole('alertdialog')
  rememberLogin(1, 'second-login', Date.now() + 1000)
  fireEvent.click(within(dialog).getByRole('button', { name: 'Turn off' }))
  await new Promise((r) => setTimeout(r, 30))
  expect(calls.some((c) => c.method === 'PATCH')).toBe(false)
})

test('a confirmation retried after the workspace was turned off does not send it', async () => {
  let off: number[] = []
  const calls = fakeFetch({
    [LIST]: () => ({ body: { nodes: [node({ confirmed: false })], workspaces_off: off } }),
    'POST /api/me/nodes/7/confirm': () => {
      off = [2]
      return { status: 409, body: { error: 'x', code: 'nodes_off' } }
    },
  })
  render(<SettingsPage me={me()} workspace={home} tab="computers" />)
  fireEvent.click(await screen.findByRole('button', { name: 'Check and accept Studio laptop' }))
  const dialog = await screen.findByRole('dialog')
  fireEvent.click(within(dialog).getByRole('checkbox', { name: 'Team' }))
  fireEvent.change(within(dialog).getByLabelText('Your password'), { target: { value: 'right-pass' } })
  fireEvent.click(within(dialog).getByRole('button', { name: 'Accept this computer' }))
  expect(await within(dialog).findByText(/turned computers off/)).toBeTruthy()
  await waitFor(() => expect(reads(calls)).toBe(2))
  await act(async () => {})
  expect((within(dialog).getByRole('checkbox', { name: /Team/ }) as HTMLInputElement).disabled).toBe(true)
  fireEvent.change(within(dialog).getByLabelText('Your password'), { target: { value: 'right-pass' } })
  fireEvent.click(within(dialog).getByRole('button', { name: 'Accept this computer' }))
  await waitFor(() => expect(calls.filter((c) => c.method === 'POST')).toHaveLength(2))
  const retry = calls.filter((c) => c.method === 'POST')[1]
  expect(retry?.body).toMatchObject({ workspaces: [] })
})

test('a question answered after the screen moved to another workspace sends nothing', async () => {
  const calls = fakeFetch({ [LIST]: { body: { nodes: [], workspaces_off: [] } }, [PATCH]: { body: {} } })
  const { rerender } = render(<ComputersSwitchPanel workspace={1} user={1} />)
  fireEvent.click(await screen.findByRole('switch', { name: 'Allow members to use their own computers here' }))
  const dialog = await screen.findByRole('alertdialog')
  rerender(<ComputersSwitchPanel workspace={2} user={1} />)
  fireEvent.click(within(dialog).getByRole('button', { name: 'Turn off' }))
  await new Promise((r) => setTimeout(r, 30))
  expect(calls.some((c) => c.method === 'PATCH')).toBe(false)
})
