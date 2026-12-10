// @vitest-environment jsdom

import { readFileSync } from 'node:fs'
import { join } from 'node:path'
import { cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'
import type { DeletionStatus, Me, Workspace } from '../api'
import { ackDeletion } from '../auth/deleted'
import { rememberLogin } from '../offline/pendingSignOut'
import { beginSession, endSession, resetSession } from '../session'
import { type Call, fakeFetch } from '../test/fakes'
import { SettingsPage } from './SettingsPage'

const home: Workspace = { id: 1, name: 'Home', role: 'member' }
const team: Workspace = { id: 2, name: 'Team', role: 'member' }

const person = (workspaces: Workspace[]): Me => ({
  user: { id: 1, email: 'owner@example.com', name: 'Owner' },
  workspaces,
  can_create_workspace: false,
  has_password: true,
  password_login: true,
  is_operator: false,
})

const status: DeletionStatus = { grace_days: 14, method: 'password', two_factor: false, fresh: false, blockers: [] }
const started = { download: '/api/me/export/ticket', expires_in: 60 }
const ALL = 'Download my data from all workspaces'

const sent = (calls: Call[], method: string, path: string) =>
  calls.filter((c) => c.method === method && c.path === path)

function stubAssign() {
  const assign = vi.fn()
  const { pathname, search, hash, href } = window.location
  vi.stubGlobal('location', { pathname, search, hash, href, assign })
  return assign
}

beforeEach(() => {
  window.history.replaceState(null, '', '/')
  localStorage.clear()
  sessionStorage.clear()
  ackDeletion()
  resetSession()
})
afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
})

test('a person in two workspaces downloads their data from all of them from Your data, listing what is in it', async () => {
  const assign = stubAssign()
  const calls = fakeFetch({ 'POST /api/me/export': { body: started } })
  render(<SettingsPage me={person([home, team])} workspace={home} tab="data" />)
  screen.getByRole('heading', { name: 'Your data from all workspaces' })
  screen.getByText(/The documents and files of My files in each workspace/)
  screen.getByText(/not a complete backup of your account/)
  screen.getByText(/Your data in your other workspaces is not in it/)
  expect(calls).toEqual([])
  fireEvent.click(screen.getByRole('button', { name: ALL }))
  await waitFor(() => expect(assign).toHaveBeenCalledWith('/api/me/export/ticket'))
  expect(calls).toEqual([{ method: 'POST', path: '/api/me/export', body: {} }])
})

test('the all-workspaces download is the one primary button and the workspace download is beside it', () => {
  render(<SettingsPage me={person([home, team])} workspace={home} tab="data" />)
  const all = screen.getByRole('button', { name: ALL })
  const one = screen.getByRole('button', { name: 'Download my data' })
  expect(all.className).toContain('ui-button-primary')
  expect(one.className).not.toContain('ui-button-primary')
})

test('the per-workspace download of Your data still posts to its own workspace only', async () => {
  const assign = stubAssign()
  const calls = fakeFetch({ 'POST /api/workspaces/1/export': { body: { download: '/api/workspaces/1/export/x' } } })
  render(<SettingsPage me={person([home, team])} workspace={home} tab="data" />)
  fireEvent.click(screen.getByRole('button', { name: 'Download my data' }))
  await waitFor(() => expect(assign).toHaveBeenCalledWith('/api/workspaces/1/export/x'))
  expect(sent(calls, 'POST', '/api/me/export')).toHaveLength(0)
})

test('a person in one workspace has no all-workspaces download on either screen', async () => {
  fakeFetch({ 'GET /api/me/deletion': { body: status } })
  render(<SettingsPage me={person([home])} workspace={home} tab="data" />)
  expect(screen.queryByRole('button', { name: ALL })).toBeNull()
  expect(screen.queryByRole('heading', { name: 'Your data from all workspaces' })).toBeNull()
  screen.getByRole('button', { name: 'Download my data' })
  fireEvent.click(screen.getByRole('button', { name: 'Delete my account…' }))
  await screen.findByRole('button', { name: 'Download data from this workspace' })
  expect(screen.queryByRole('button', { name: ALL })).toBeNull()
  screen.getByText(/Each download is the data of one workspace/)
})

test('deleting the account offers the all-workspaces download, the list of what is in it and each workspace beside it', async () => {
  const assign = stubAssign()
  const calls = fakeFetch({
    'GET /api/me/deletion': { body: status },
    'POST /api/me/export': { body: started },
    'POST /api/workspaces/2/export': { body: { download: '/api/workspaces/2/export/y' } },
  })
  render(<SettingsPage me={person([home, team])} workspace={home} tab="data" />)
  fireEvent.click(await screen.findByRole('button', { name: 'Delete my account…' }))
  await screen.findByText(/download your data from every workspace you belong to in one step/)
  const section = screen.getByRole('heading', { name: 'Delete your account' }).closest('section') as HTMLElement
  expect(section.textContent).toContain('Your desk layouts and your own skills in each workspace.')
  expect(section.textContent).not.toContain('Download once for each workspace')
  screen.getByRole('button', { name: 'Download data from Home (this workspace)' })
  screen.getByText(/The download of all workspaces has its own limit/)
  const buttons = screen.getAllByRole('button', { name: ALL })
  fireEvent.click(buttons[buttons.length - 1])
  await waitFor(() => expect(assign).toHaveBeenCalledWith('/api/me/export/ticket'))
  expect(sent(calls, 'POST', '/api/me/export')).toHaveLength(1)
  expect(sent(calls, 'POST', '/api/workspaces/2/export')).toHaveLength(0)
  assign.mockClear()
  fireEvent.click(screen.getByRole('button', { name: 'Download data from Team' }))
  await waitFor(() => expect(assign).toHaveBeenCalledWith('/api/workspaces/2/export/y'))
  expect(sent(calls, 'POST', '/api/me/export')).toHaveLength(1)
})

test('while one download is starting, the others on Your data and on the delete screen are off', async () => {
  let release: () => void = () => {}
  const held = new Promise<void>((resolve) => {
    release = resolve
  })
  stubAssign()
  fakeFetch({
    'GET /api/me/deletion': { body: status },
    'POST /api/me/export': async () => {
      await held
      return { body: started }
    },
  })
  render(<SettingsPage me={person([home, team])} workspace={home} tab="data" />)
  fireEvent.click(await screen.findByRole('button', { name: 'Delete my account…' }))
  await screen.findByRole('button', { name: 'Download data from Team' })
  const alls = screen.getAllByRole('button', { name: ALL })
  fireEvent.click(alls[alls.length - 1])
  await waitFor(() =>
    expect((screen.getByRole('button', { name: 'Download data from Team' }) as HTMLButtonElement).disabled).toBe(true),
  )
  expect(
    (screen.getByRole('button', { name: 'Download data from Home (this workspace)' }) as HTMLButtonElement).disabled,
  ).toBe(true)
  release()
  await waitFor(() =>
    expect((screen.getByRole('button', { name: 'Download data from Team' }) as HTMLButtonElement).disabled).toBe(false),
  )
})

test.each([
  [409, 'export_running', 'You already have an export running. Wait for it to finish.'],
  [
    429,
    'export_rate_limited',
    'You exported a few times in the last hour, or the server is busy making other exports. Wait a little and try again.',
  ],
])('a refused all-workspaces start (%i %s) is explained and goes nowhere', async (statusCode, code, text) => {
  const assign = stubAssign()
  fakeFetch({ 'POST /api/me/export': { status: statusCode, body: { error: 'x', code } } })
  render(<SettingsPage me={person([home, team])} workspace={home} tab="data" />)
  fireEvent.click(screen.getByRole('button', { name: ALL }))
  await screen.findByText(text)
  expect(assign).not.toHaveBeenCalled()
  expect((screen.getByRole('button', { name: ALL }) as HTMLButtonElement).disabled).toBe(false)
})

test('an answer that arrives after the session ended starts no download', async () => {
  const assign = stubAssign()
  let release: () => void = () => {}
  const held = new Promise<void>((resolve) => {
    release = resolve
  })
  const calls = fakeFetch({
    'POST /api/me/export': async () => {
      await held
      return { body: started }
    },
  })
  beginSession(1)
  render(<SettingsPage me={person([home, team])} workspace={home} tab="data" />)
  fireEvent.click(screen.getByRole('button', { name: ALL }))
  await waitFor(() => expect(sent(calls, 'POST', '/api/me/export')).toHaveLength(1))
  endSession()
  release()
  await calls[0].read
  await new Promise((resolve) => setTimeout(resolve, 0))
  expect(assign).not.toHaveBeenCalled()
})

test('the copy names the content classes and never promises a complete backup', () => {
  const read = (file: string) =>
    JSON.parse(readFileSync(join(__dirname, '../i18n/locales', file), 'utf8')) as {
      settings: { data: { all: Record<string, string> } }
    }
  const en = read('en.json').settings.data.all
  for (const word of ['documents', 'board', 'conversations', 'desk layouts', 'skills', 'apps']) {
    expect(Object.values(en).join(' ')).toContain(word)
  }
  expect(en.never).toContain('not a complete backup')
  expect(en.never).toContain('access tokens')
  expect(en.manifest).toContain('manifest')
  const pt = read('pt-BR.json').settings.data.all
  expect(Object.keys(pt).sort()).toEqual(Object.keys(en).sort())
  expect(pt.never).toContain('não é um backup completo')
})

function holdWorkspaceDownloads() {
  let release: () => void = () => {}
  const held = new Promise<void>((resolve) => {
    release = resolve
  })
  stubAssign()
  fakeFetch({
    'GET /api/me/deletion': { body: status },
    'POST /api/workspaces/1/export': async () => {
      await held
      return { body: { download: '/api/workspaces/1/export/x' } }
    },
    'POST /api/workspaces/2/export': async () => {
      await held
      return { body: { download: '/api/workspaces/2/export/y' } }
    },
  })
  return release
}

const allDisabled = () => (screen.getByRole('button', { name: ALL }) as HTMLButtonElement).disabled

test('while the workspace download of Your data is starting, the all-workspaces download is off', async () => {
  const release = holdWorkspaceDownloads()
  render(<SettingsPage me={person([home, team])} workspace={home} tab="data" />)
  fireEvent.click(screen.getByRole('button', { name: 'Download my data' }))
  await waitFor(() => expect(allDisabled()).toBe(true))
  release()
  await waitFor(() => expect(allDisabled()).toBe(false))
})

test('while a workspace download of the delete screen is starting, the all-workspaces download there is off', async () => {
  const release = holdWorkspaceDownloads()
  render(<SettingsPage me={person([home, team])} workspace={home} tab="data" />)
  fireEvent.click(await screen.findByRole('button', { name: 'Delete my account…' }))
  fireEvent.click(await screen.findByRole('button', { name: 'Download data from Team' }))
  await waitFor(() => {
    const [, inDelete] = screen.getAllByRole('button', { name: ALL }) as HTMLButtonElement[]
    expect(inDelete.disabled).toBe(true)
  })
  release()
  await waitFor(() => {
    const [, inDelete] = screen.getAllByRole('button', { name: ALL }) as HTMLButtonElement[]
    expect(inDelete.disabled).toBe(false)
  })
})

function heldAll() {
  let release: () => void = () => {}
  const held = new Promise<void>((resolve) => {
    release = resolve
  })
  const calls = fakeFetch({
    'GET /api/me/deletion': { body: status },
    'POST /api/me/export': async () => {
      await held
      return { body: started }
    },
    'POST /api/workspaces/1/export': async () => {
      await held
      return { body: { download: '/api/workspaces/1/export/x' } }
    },
  })
  return { calls, release }
}

const nowhere = () => new Promise((resolve) => setTimeout(resolve, 20))

test('while the workspace download of Your data is starting, the all-workspaces download of the delete screen is not sent', async () => {
  const { calls, release } = heldAll()
  stubAssign()
  render(<SettingsPage me={person([home, team])} workspace={home} tab="data" />)
  fireEvent.click(await screen.findByRole('button', { name: 'Delete my account…' }))
  await screen.findByRole('button', { name: 'Download data from Team' })
  fireEvent.click(screen.getByRole('button', { name: 'Download my data' }))
  await waitFor(() => expect(sent(calls, 'POST', '/api/workspaces/1/export')).toHaveLength(1))
  const alls = screen.getAllByRole('button', { name: ALL }) as HTMLButtonElement[]
  expect(alls.map((b) => b.disabled)).toEqual([true, true])
  fireEvent.click(alls[1])
  await nowhere()
  expect(sent(calls, 'POST', '/api/me/export')).toHaveLength(0)
  release()
})

test('while the all-workspaces download of the delete screen is starting, every other download on the page is off', async () => {
  const { calls, release } = heldAll()
  stubAssign()
  render(<SettingsPage me={person([home, team])} workspace={home} tab="data" />)
  fireEvent.click(await screen.findByRole('button', { name: 'Delete my account…' }))
  await screen.findByRole('button', { name: 'Download data from Team' })
  const alls = screen.getAllByRole('button', { name: ALL }) as HTMLButtonElement[]
  fireEvent.click(alls[1])
  await waitFor(() => expect(sent(calls, 'POST', '/api/me/export')).toHaveLength(1))
  expect((screen.getByRole('button', { name: 'Download my data' }) as HTMLButtonElement).disabled).toBe(true)
  expect((screen.getAllByRole('button', { name: ALL })[0] as HTMLButtonElement).disabled).toBe(true)
  fireEvent.click(screen.getByRole('button', { name: 'Download my data' }))
  await nowhere()
  expect(sent(calls, 'POST', '/api/workspaces/1/export')).toHaveLength(0)
  release()
})

test('while the all-workspaces download of Your data is starting, the workspace download beside it and those of the delete screen are off', async () => {
  const { calls, release } = heldAll()
  stubAssign()
  render(<SettingsPage me={person([home, team])} workspace={home} tab="data" />)
  fireEvent.click(await screen.findByRole('button', { name: 'Delete my account…' }))
  await screen.findByRole('button', { name: 'Download data from Team' })
  fireEvent.click(screen.getAllByRole('button', { name: ALL })[0])
  await waitFor(() => expect(sent(calls, 'POST', '/api/me/export')).toHaveLength(1))
  expect((screen.getByRole('button', { name: 'Download my data' }) as HTMLButtonElement).disabled).toBe(true)
  expect((screen.getByRole('button', { name: 'Download data from Team' }) as HTMLButtonElement).disabled).toBe(true)
  const rest = screen.getAllByRole('button', { name: ALL }) as HTMLButtonElement[]
  expect(rest).toHaveLength(1)
  expect(rest[0].disabled).toBe(true)
  release()
})

test('with one workspace, while the download of Your data is starting, the one on the delete screen is not sent', async () => {
  const { calls, release } = heldAll()
  stubAssign()
  render(<SettingsPage me={person([home])} workspace={home} tab="data" />)
  fireEvent.click(await screen.findByRole('button', { name: 'Delete my account…' }))
  await screen.findByRole('button', { name: 'Download data from this workspace' })
  fireEvent.click(screen.getByRole('button', { name: 'Download my data' }))
  await waitFor(() => expect(sent(calls, 'POST', '/api/workspaces/1/export')).toHaveLength(1))
  const inDelete = screen.getByRole('button', { name: 'Download data from this workspace' }) as HTMLButtonElement
  expect(inDelete.disabled).toBe(true)
  fireEvent.click(inDelete)
  await nowhere()
  expect(sent(calls, 'POST', '/api/workspaces/1/export')).toHaveLength(1)
  release()
})

test('while a workspace download of the delete screen is starting, the all-workspaces download of Your data is not sent', async () => {
  const { calls, release } = heldAll()
  stubAssign()
  render(<SettingsPage me={person([home, team])} workspace={home} tab="data" />)
  fireEvent.click(await screen.findByRole('button', { name: 'Delete my account…' }))
  fireEvent.click(await screen.findByRole('button', { name: 'Download data from Home (this workspace)' }))
  await waitFor(() => expect(sent(calls, 'POST', '/api/workspaces/1/export')).toHaveLength(1))
  const alls = screen.getAllByRole('button', { name: ALL }) as HTMLButtonElement[]
  expect(alls.map((b) => b.disabled)).toEqual([true, true])
  fireEvent.click(alls[0])
  await nowhere()
  expect(sent(calls, 'POST', '/api/me/export')).toHaveLength(0)
  release()
})

test('an answer that arrives after the same account signed in again elsewhere starts no download', async () => {
  const assign = stubAssign()
  const { calls, release } = heldAll()
  beginSession(1)
  rememberLogin(1, 'first-login')
  render(<SettingsPage me={person([home, team])} workspace={home} tab="data" />)
  fireEvent.click(screen.getByRole('button', { name: ALL }))
  await waitFor(() => expect(sent(calls, 'POST', '/api/me/export')).toHaveLength(1))
  rememberLogin(1, 'second-login', Date.now() + 1000)
  release()
  await calls[0].read
  await nowhere()
  expect(assign).not.toHaveBeenCalled()
})

test('Cancel on the delete screen stops a pending all-workspaces download from starting', async () => {
  const assign = stubAssign()
  const { calls, release } = heldAll()
  render(<SettingsPage me={person([home, team])} workspace={home} tab="data" />)
  fireEvent.click(await screen.findByRole('button', { name: 'Delete my account…' }))
  await screen.findByRole('button', { name: 'Download data from Team' })
  fireEvent.click(screen.getAllByRole('button', { name: ALL })[1])
  await waitFor(() => expect(sent(calls, 'POST', '/api/me/export')).toHaveLength(1))
  fireEvent.click(screen.getByRole('button', { name: 'Cancel' }))
  expect(screen.getAllByRole('button', { name: ALL })).toHaveLength(1)
  release()
  await nowhere()
  expect(assign).not.toHaveBeenCalled()
})

test('leaving Your data stops a pending all-workspaces download from starting', async () => {
  const assign = stubAssign()
  const { calls, release } = heldAll()
  const view = render(<SettingsPage me={person([home, team])} workspace={home} tab="data" />)
  fireEvent.click(screen.getAllByRole('button', { name: ALL })[0])
  await waitFor(() => expect(sent(calls, 'POST', '/api/me/export')).toHaveLength(1))
  view.unmount()
  release()
  await nowhere()
  expect(assign).not.toHaveBeenCalled()
})

test('the export buttons keep the touch height on a coarse pointer', () => {
  const css = readFileSync(join(__dirname, 'Settings.css'), 'utf8')
  const coarse = css.match(/@media \(pointer: coarse\)\s*\{\s*\.settings-export-button\s*\{([^}]*)\}/)?.[1] ?? ''
  expect(coarse).toMatch(/min-block-size:\s*var\(--control-touch\)/)
})

test('the manifest is described as the last entry, never as the first', () => {
  const read = (file: string) =>
    JSON.parse(readFileSync(join(__dirname, '../i18n/locales', file), 'utf8')) as {
      settings: { data: { all: { manifest: string } } }
    }
  expect(read('en.json').settings.data.all.manifest).toContain('manifest.json')
  expect(read('en.json').settings.data.all.manifest).not.toMatch(/at the top|first/)
  expect(read('pt-BR.json').settings.data.all.manifest).toContain('manifest.json')
  expect(read('pt-BR.json').settings.data.all.manifest).not.toMatch(/no início|primeiro/)
})
