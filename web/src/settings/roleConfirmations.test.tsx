// @vitest-environment jsdom

import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { afterEach, beforeEach, describe, expect, test, vi } from 'vitest'
import type { Me, Space, SpaceMember, Workspace } from '../api'
import { fakeFetch } from '../test/fakes'
import { answer } from '../test/ui'
import { resetToasts } from '../ui/Toast'
import { SettingsPage } from './SettingsPage'

const me: Me = {
  user: { id: 1, email: 'owner@example.com', name: 'Owner' },
  workspaces: [{ id: 1, name: 'Home', role: 'admin' }],
  can_create_workspace: false,
  is_operator: false,
  has_password: true,
  password_login: true,
}
const admin: Workspace = { id: 1, name: 'Home', role: 'admin' }

const people = [
  { id: 1, email: 'owner@example.com', name: 'Owner', role: 'admin', joined_at: '2026-11-01T00:00:00.000Z' },
  { id: 2, email: 'alice@example.com', name: 'Alice', role: 'admin', joined_at: '2026-11-02T00:00:00.000Z' },
]

const settle = () => act(() => new Promise((resolve) => setTimeout(resolve, 30)))

beforeEach(() => {
  window.history.replaceState(null, '', '/')
  localStorage.clear()
})
afterEach(() => {
  cleanup()
  act(() => resetToasts())
  vi.unstubAllGlobals()
})

describe('demoting a workspace admin', () => {
  const routes = {
    'GET /api/workspaces/1/members': { body: { members: people } },
    'GET /api/workspaces/1/invites': { body: { invites: [] } },
    'GET /api/login/methods': { body: { password: true } },
    'PATCH /api/workspaces/1/members/2': { body: {} },
  }
  const patches = (calls: { method: string; path: string; body?: unknown }[]) =>
    calls.filter((c) => c.method === 'PATCH' && c.path === '/api/workspaces/1/members/2')

  test('asks first and says what the person loses', async () => {
    const calls = fakeFetch(routes)
    render(<SettingsPage me={me} workspace={admin} tab="members" />)
    fireEvent.change(await screen.findByLabelText('Role of Alice'), { target: { value: 'member' } })
    const dialog = await screen.findByRole('alertdialog', { name: 'Make Alice a member?' })
    expect(dialog.textContent).toContain('no longer be able to manage members, spaces or settings')
    expect(patches(calls)).toEqual([])
    await answer('Cancel')
    await waitFor(() => expect(screen.queryByRole('alertdialog')).toBeNull())
    await settle()
    expect(patches(calls)).toEqual([])
    expect((screen.getByLabelText('Role of Alice') as HTMLSelectElement).value).toBe('admin')
  })

  test('the named action sends the change once', async () => {
    const calls = fakeFetch(routes)
    render(<SettingsPage me={me} workspace={admin} tab="members" />)
    fireEvent.change(await screen.findByLabelText('Role of Alice'), { target: { value: 'member' } })
    await answer('Make member')
    await waitFor(() => expect(patches(calls)).toHaveLength(1))
    await settle()
    expect(patches(calls).map((c) => c.body)).toEqual([{ role: 'member' }])
  })
})

describe('changing a space member to editor', () => {
  const viewer: SpaceMember[] = [{ id: 2, email: 'alice@example.com', name: 'Alice', role: 'viewer', added_at: '' }]
  const space = (archived_at: string | null): Space => ({
    id: 4,
    workspace_id: 1,
    kind: 'shared',
    name: 'Team',
    archived_at,
    access: 'none',
  })
  const routes = (archived_at: string | null) => ({
    'GET /api/workspaces/1/spaces?all=true': { body: { spaces: [space(archived_at)] } },
    'GET /api/workspaces/1/members': { body: { members: people } },
    'GET /api/workspaces/1/spaces/4/members': { body: { members: viewer } },
  })
  const ask = async () => {
    fireEvent.click(await screen.findByRole('button', { name: 'Manage Team' }))
    const dialog = await screen.findByRole('dialog', { name: 'Team' })
    fireEvent.change(await within(dialog).findByLabelText('Space role of Alice'), { target: { value: 'editor' } })
    return screen.findByRole('alertdialog')
  }

  test('in an active space an editor can make changes', async () => {
    fakeFetch(routes(null))
    render(<SettingsPage me={me} workspace={admin} tab="spaces" />)
    const text = (await ask()).textContent
    expect(text).toContain('An editor can read and make changes in this space')
    expect(text).not.toContain('archived')
  })

  test('in an archived space an editor can only read until it is unarchived', async () => {
    fakeFetch(routes('2026-11-30T00:00:00.000Z'))
    render(<SettingsPage me={me} workspace={admin} tab="spaces" />)
    const text = (await ask()).textContent
    expect(text).toContain('This space is archived, so an editor can only read it until it is unarchived.')
    expect(text).not.toContain('An editor can read and make changes')
  })
})

describe('archiving a space', () => {
  test('says what happens to access requests and published pages', async () => {
    fakeFetch({
      'GET /api/workspaces/1/spaces?all=true': {
        body: {
          spaces: [{ id: 4, workspace_id: 1, kind: 'shared', name: 'Team', archived_at: null, access: 'none' }],
        },
      },
      'GET /api/workspaces/1/members': { body: { members: people } },
      'GET /api/workspaces/1/spaces/4/members': { body: { members: [] } },
    })
    render(<SettingsPage me={me} workspace={admin} tab="spaces" />)
    fireEvent.click(await screen.findByRole('button', { name: 'Manage Team' }))
    const dialog = await screen.findByRole('dialog', { name: 'Team' })
    fireEvent.click(within(dialog).getByRole('button', { name: 'Archive' }))
    const text = (await screen.findByRole('alertdialog')).textContent
    expect(text).toContain('Pending access requests are deleted and do not come back')
    expect(text).toContain('pages published from this space stop working while it is archived')
  })
})
