// @vitest-environment jsdom

import { cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'
import type { ComputerNode, Me, NodeFolder, Workspace } from '../api'
import { endSession } from '../session'
import { type Call, fakeFetch } from '../test/fakes'
import { SettingsPage } from './SettingsPage'

const home: Workspace = { id: 1, name: 'Home', role: 'member' }
const me: Me = {
  user: { id: 1, email: 'owner@example.com', name: 'Owner' },
  workspaces: [home],
  can_create_workspace: false,
  has_password: true,
  password_login: true,
  is_operator: false,
  computers: true,
}

const node: ComputerNode = {
  id: 7,
  name: 'Studio laptop',
  os: 'linux',
  version: '1.2.3',
  address: '192.0.2.9',
  phrase: 'amber moon pine',
  install: 'user',
  created_at: '2026-12-03T10:00:00.000Z',
  confirmed: true,
  workspaces: [1],
  behind: false,
  online: true,
  last_seen_at: null,
  last_address: null,
  doctor: null,
}

const folder = (over: Partial<NodeFolder>): NodeFolder => ({
  id: '0123456789abcdef',
  label: 'Notes',
  write: false,
  state: 'offered',
  ...over,
})

const path = '/api/me/nodes/7/folders'
const sent = (calls: Call[], method: string, p: string) =>
  calls.filter((c) => c.method === method && c.path === p).map((c) => c.body ?? null)

beforeEach(() => {
  window.history.replaceState(null, '', '/')
  localStorage.clear()
  sessionStorage.clear()
})
afterEach(() => {
  cleanup()
  endSession()
  vi.unstubAllGlobals()
})

async function openFolders() {
  render(<SettingsPage me={me} workspace={home} tab="computers" />)
  fireEvent.click(await screen.findByRole('button', { name: 'Folders Studio laptop' }))
  return screen.findByRole('dialog')
}

test('a folder the computer offers is shown as not shared, with the command that adds one, and nothing is sent', async () => {
  const calls = fakeFetch({
    'GET /api/me/nodes': { body: { nodes: [node] } },
    [`GET ${path}`]: { body: { online: true, folders: [folder({})] } },
  })
  const dialog = await openFolders()
  await within(dialog).findByText('Notes')
  expect(within(dialog).getByText('Not shared')).toBeTruthy()
  expect(within(dialog).getByText('The agent can read it')).toBeTruthy()
  expect(dialog.textContent).toContain('taskto node folder add <path> [--write]')
  expect(calls.filter((c) => c.method !== 'GET')).toEqual([])
})

test('what the dialog promises about a write never leaves out the conversation that turned the questions off, or the computer it runs on', async () => {
  fakeFetch({
    'GET /api/me/nodes': { body: { nodes: [node] } },
    [`GET ${path}`]: { body: { online: true, folders: [folder({ write: true })] } },
  })
  const dialog = await openFolders()
  await within(dialog).findByText('Notes')
  expect(dialog.textContent).toContain(
    'every file it writes is first approved by you, unless you turned off the questions for that conversation',
  )
  expect(dialog.textContent).toContain(
    'only in a conversation that runs on this computer, after your approval unless you turned off the questions for that conversation',
  )
})

test('sharing a folder asks for the password again, sends the folder id and the mode that was shown with it and shows the folder as shared', async () => {
  let listed = [folder({ write: true })]
  const calls = fakeFetch({
    'GET /api/me/nodes': { body: { nodes: [node] } },
    [`GET ${path}`]: () => ({ body: { online: true, folders: listed } }),
    [`POST ${path}`]: () => {
      listed = [folder({ write: true, state: 'shared' })]
      return { status: 204 }
    },
  })
  const dialog = await openFolders()
  fireEvent.click(await within(dialog).findByRole('button', { name: 'Share Notes' }))
  const share = await screen.findByRole('dialog', { name: 'Share Notes' })
  expect(share.textContent).toContain('write files in it')
  expect(share.textContent).toContain(
    'each write waits for your approval, unless you turned the questions off for that conversation',
  )
  expect(share.textContent).toContain('Only in a conversation that runs on Studio laptop')
  const submit = within(share).getByRole('button', { name: 'Share' }) as HTMLButtonElement
  expect(submit.disabled).toBe(true)
  expect(sent(calls, 'POST', path)).toEqual([])
  fireEvent.change(within(share).getByLabelText('Your password'), { target: { value: 'right-pass' } })
  expect(submit.disabled).toBe(false)
  fireEvent.click(submit)
  await waitFor(() =>
    expect(sent(calls, 'POST', path)).toEqual([
      { folder: '0123456789abcdef', write: true, password: 'right-pass', code: '' },
    ]),
  )
  const back = await screen.findByRole('dialog', { name: 'Folders of Studio laptop' })
  await within(back).findByText('Shared')
  expect(within(back).getByRole('button', { name: 'Stop sharing Notes' })).toBeTruthy()
})

test('a refused share keeps the dialog open with the reason, and cancelling it sends nothing', async () => {
  const calls = fakeFetch({
    'GET /api/me/nodes': { body: { nodes: [node] } },
    [`GET ${path}`]: { body: { online: true, folders: [folder({})] } },
    [`POST ${path}`]: { status: 401, body: { error: 'wrong', code: 'current_password_wrong' } },
  })
  const dialog = await openFolders()
  fireEvent.click(await within(dialog).findByRole('button', { name: 'Share Notes' }))
  const share = await screen.findByRole('dialog', { name: 'Share Notes' })
  fireEvent.change(within(share).getByLabelText('Your password'), { target: { value: 'nope' } })
  fireEvent.click(within(share).getByRole('button', { name: 'Share' }))
  await waitFor(() => expect(sent(calls, 'POST', path)).toHaveLength(1))
  await waitFor(() => expect(within(share).getByRole('button', { name: 'Share' })).toBeTruthy())
  expect(screen.getByRole('dialog', { name: 'Share Notes' })).toBeTruthy()
  fireEvent.click(within(share).getByRole('button', { name: 'Cancel' }))
  await screen.findByRole('dialog', { name: 'Folders of Studio laptop' })
  expect(sent(calls, 'POST', path)).toHaveLength(1)
})

test('stopping asks for no password, and a folder the computer no longer has is shown as gone', async () => {
  let listed = [folder({ state: 'shared' }), folder({ id: 'fedcba9876543210', label: 'Old', state: 'missing' })]
  const calls = fakeFetch({
    'GET /api/me/nodes': { body: { nodes: [node] } },
    [`GET ${path}`]: () => ({ body: { online: true, folders: listed } }),
    [`DELETE ${path}/0123456789abcdef`]: () => {
      listed = listed.filter((f) => f.label !== 'Notes')
      return { status: 204 }
    },
  })
  const dialog = await openFolders()
  await within(dialog).findByText('Gone from the computer')
  fireEvent.click(within(dialog).getByRole('button', { name: 'Stop sharing Notes' }))
  await waitFor(() => expect(sent(calls, 'DELETE', `${path}/0123456789abcdef`)).toHaveLength(1))
  await waitFor(() => expect(within(dialog).queryByText('Notes')).toBeNull())
  expect(within(dialog).getByText('Old')).toBeTruthy()
  expect(sent(calls, 'POST', path)).toEqual([])
})

test('a computer that is not connected says so and lists only what is already shared', async () => {
  fakeFetch({
    'GET /api/me/nodes': { body: { nodes: [{ ...node, online: false }] } },
    [`GET ${path}`]: { body: { online: false, folders: [] } },
  })
  const dialog = await openFolders()
  await within(dialog).findByText(/not connected now/)
  expect(within(dialog).getByText('This computer offers no folder yet.')).toBeTruthy()
})

test('a computer that is still waiting to be accepted has no folders button', async () => {
  fakeFetch({ 'GET /api/me/nodes': { body: { nodes: [{ ...node, confirmed: false }] } } })
  render(<SettingsPage me={me} workspace={home} tab="computers" />)
  await screen.findByText('Studio laptop')
  expect(screen.queryByRole('button', { name: 'Folders Studio laptop' })).toBeNull()
})

test('a read-only folder is shared as read-only, saying so', async () => {
  const calls = fakeFetch({
    'GET /api/me/nodes': { body: { nodes: [node] } },
    [`GET ${path}`]: { body: { online: true, folders: [folder({})] } },
    [`POST ${path}`]: { status: 204 },
  })
  const dialog = await openFolders()
  fireEvent.click(await within(dialog).findByRole('button', { name: 'Share Notes' }))
  const share = await screen.findByRole('dialog', { name: 'Share Notes' })
  expect(share.textContent).not.toContain('write files in it')
  fireEvent.change(within(share).getByLabelText('Your password'), { target: { value: 'right-pass' } })
  fireEvent.click(within(share).getByRole('button', { name: 'Share' }))
  await waitFor(() =>
    expect(sent(calls, 'POST', path)).toEqual([
      { folder: '0123456789abcdef', write: false, password: 'right-pass', code: '' },
    ]),
  )
})

test('a folder the computer now offers in another mode is not shared, and the list shows what it offers now', async () => {
  let listed = [folder({})]
  const calls = fakeFetch({
    'GET /api/me/nodes': { body: { nodes: [node] } },
    [`GET ${path}`]: () => ({ body: { online: true, folders: listed } }),
    [`POST ${path}`]: () => {
      listed = [folder({ write: true })]
      return { status: 409, body: { error: 'changed', code: 'node_folder_changed' } }
    },
  })
  const dialog = await openFolders()
  fireEvent.click(await within(dialog).findByRole('button', { name: 'Share Notes' }))
  const share = await screen.findByRole('dialog', { name: 'Share Notes' })
  fireEvent.change(within(share).getByLabelText('Your password'), { target: { value: 'right-pass' } })
  fireEvent.click(within(share).getByRole('button', { name: 'Share' }))
  const back = await screen.findByRole('dialog', { name: 'Folders of Studio laptop' })
  await within(back).findByText(/offers that folder differently now/)
  await within(back).findByText(/write in it, only in a conversation that runs on this computer/)
  expect(within(back).getByText('Not shared')).toBeTruthy()
  expect(sent(calls, 'POST', path)).toHaveLength(1)
})
