// @vitest-environment jsdom

import { cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'
import type { ComputerDoctor, ComputerNode, Me, Workspace } from '../api'
import { endSession } from '../session'
import { fakeFetch } from '../test/fakes'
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

const doctor = (over: Partial<ComputerDoctor> = {}): ComputerDoctor => ({
  read_at: '2026-12-17T10:00:00.000Z',
  stale: false,
  checks: [
    { check: 'program', state: 'ok' },
    { check: 'chrome', state: 'not-checked' },
    { check: 'credential', state: 'needs-admin' },
    { check: 'service', state: 'failed' },
  ],
  ...over,
})

const laptop = (over: Partial<ComputerNode> = {}): ComputerNode => ({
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
  last_seen_at: '2026-12-03T10:00:00.000Z',
  last_address: null,
  doctor: doctor(),
  ...over,
})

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

const open = () => render(<SettingsPage me={me} workspace={home} tab="computers" />)

async function checks() {
  fireEvent.click(await screen.findByRole('button', { name: 'Checks Studio laptop' }))
  return screen.findByRole('dialog')
}

test('each line of the computer is shown with a translated name and state, never a raw code', async () => {
  fakeFetch({ 'GET /api/me/nodes': { body: { nodes: [laptop()] } }, 'GET /api/me/jobs': { body: { jobs: [] } } })
  open()
  const dialog = await checks()
  const text = dialog.textContent ?? ''
  expect(within(dialog).getByText('The installed program is the right one')).toBeTruthy()
  expect(within(dialog).getByText('Chrome is found')).toBeTruthy()
  for (const word of ['OK', 'Not checked', 'Needs an administrator', 'Failed']) {
    expect(within(dialog).getByText(word)).toBeTruthy()
  }
  for (const raw of ['not-checked', 'needs-admin']) expect(text).not.toContain(raw)
})

test('a check or state the server sends that this build does not know is shown as unknown, not as its code', async () => {
  const unknown = doctor({ checks: [{ check: 'x-new-check', state: 'x-new-state' }] })
  fakeFetch({
    'GET /api/me/nodes': { body: { nodes: [laptop({ doctor: unknown })] } },
    'GET /api/me/jobs': { body: { jobs: [] } },
  })
  open()
  const dialog = await checks()
  expect(within(dialog).getByText('A check this version doesn’t know')).toBeTruthy()
  expect(within(dialog).getByText('Unknown')).toBeTruthy()
  expect(dialog.textContent).not.toContain('x-new')
})

test('a computer that has sent nothing says so, and an offline or old result says it is old', async () => {
  fakeFetch({
    'GET /api/me/nodes': {
      body: {
        nodes: [laptop({ doctor: null }), laptop({ id: 8, name: 'Old desktop', online: false, doctor: doctor() })],
      },
    },
    'GET /api/me/jobs': { body: { jobs: [] } },
  })
  open()
  let dialog = await checks()
  expect(within(dialog).getByText(/has not reported its checks yet/)).toBeTruthy()
  fireEvent.click(within(dialog).getByRole('button', { name: 'Done' }))
  fireEvent.click(await screen.findByRole('button', { name: 'Checks Old desktop' }))
  dialog = await screen.findByRole('dialog')
  expect(within(dialog).getByText(/These are the results from its last connection/)).toBeTruthy()
  expect(within(dialog).getByRole('button', { name: 'Check again' }).hasAttribute('disabled')).toBe(true)
})

test('checking again asks the server for the owner’s computer and shows what it answers', async () => {
  const fresh = doctor({ checks: [{ check: 'program', state: 'failed' }] })
  const calls = fakeFetch({
    'GET /api/me/nodes': { body: { nodes: [laptop({ doctor: doctor({ stale: true }) })] } },
    'GET /api/me/jobs': { body: { jobs: [] } },
    'POST /api/me/nodes/7/doctor': { body: fresh },
  })
  open()
  const dialog = await checks()
  expect(within(dialog).getByText(/This result is old/)).toBeTruthy()
  fireEvent.click(within(dialog).getByRole('button', { name: 'Check again' }))
  await waitFor(() => expect(within(dialog).queryByText('Chrome is found')).toBeNull())
  expect(calls.filter((c) => c.method === 'POST' && c.path === '/api/me/nodes/7/doctor')).toHaveLength(1)
})

test('a refusal of the server is shown in words', async () => {
  fakeFetch({
    'GET /api/me/nodes': { body: { nodes: [laptop()] } },
    'GET /api/me/jobs': { body: { jobs: [] } },
    'POST /api/me/nodes/7/doctor': { status: 502, body: { error: 'x', code: 'node_doctor_unavailable' } },
  })
  open()
  const dialog = await checks()
  fireEvent.click(within(dialog).getByRole('button', { name: 'Check again' }))
  await within(dialog).findByText(/didn’t send its checks/)
})

test('after checking again, closing and opening the dialog shows the new report even while the list is old', async () => {
  const fresh = doctor({ read_at: '2026-12-17T11:00:00.000Z', checks: [{ check: 'git', state: 'failed' }] })
  fakeFetch({
    'GET /api/me/nodes': { body: { nodes: [laptop()] } },
    'GET /api/me/jobs': { body: { jobs: [] } },
    'POST /api/me/nodes/7/doctor': { body: fresh },
  })
  open()
  let dialog = await checks()
  fireEvent.click(within(dialog).getByRole('button', { name: 'Check again' }))
  await within(dialog).findByText('Git for Windows is found')
  fireEvent.click(within(dialog).getByRole('button', { name: 'Done' }))
  fireEvent.click(await screen.findByRole('button', { name: 'Checks Studio laptop' }))
  dialog = await screen.findByRole('dialog')
  expect(within(dialog).getByText('Git for Windows is found')).toBeTruthy()
  expect(within(dialog).queryByText('Chrome is found')).toBeNull()
})
