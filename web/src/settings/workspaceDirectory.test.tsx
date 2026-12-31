// @vitest-environment jsdom

import { cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { afterEach, expect, test, vi } from 'vitest'
import type { CLIWorkerTurns, Me, Workspace, WorkspaceDirectory } from '../api'
import { setPreferences } from '../i18n'
import { forgetLogin } from '../offline/pendingSignOut'
import { resetSession } from '../session'
import { fakeFetch } from '../test/fakes'
import { SettingsPage } from './SettingsPage'

const me: Me = {
  user: { id: 1, email: 'owner@example.com', name: 'Owner' },
  workspaces: [],
  can_create_workspace: false,
  has_password: true,
  password_login: true,
  is_operator: true,
}
const admin: Workspace = { id: 1, name: 'Home', role: 'admin' }
const path = '/api/workspaces/1/workspace-directory'
const turnsPath = '/api/workspaces/1/cli-worker/turns'
const noTurns: CLIWorkerTurns = { turns: 0, workspaces: 0, on_computers: 0, worker: 'answers', unconfirmed: false }

afterEach(() => {
  cleanup()
  resetSession()
  forgetLogin(1, 'first')
  window.localStorage.clear()
  setPreferences({ user: null })
  vi.unstubAllGlobals()
})

function show(body: WorkspaceDirectory) {
  const calls = fakeFetch({ [`GET ${path}`]: { body }, [`GET ${turnsPath}`]: { body: noTurns } })
  render(<SettingsPage me={me} workspace={admin} area="server" tab="workspaces" />)
  return calls
}

test('the operator sees each workspace with its date, members and team spaces', async () => {
  show({
    workspaces: [
      {
        id: 1,
        name: 'Home',
        created_at: '2026-12-01T09:00:00.000Z',
        is_setup: true,
        members: 12,
        shared_spaces: 4,
        deletion: null,
      },
      {
        id: 2,
        name: 'Finance',
        created_at: '2026-12-10T12:00:00.000Z',
        is_setup: false,
        members: 3,
        shared_spaces: 0,
        deletion: null,
      },
    ],
  })
  const table = await screen.findByRole('table', { name: 'Workspaces on this server' })
  const headers = within(table)
    .getAllByRole('columnheader')
    .map((h) => h.textContent)
  expect(headers).toEqual(['Workspace', 'Created', 'Members', 'Team spaces', 'Status', 'Actions'])
  const rows = within(table)
    .getAllByRole('row')
    .slice(1)
    .map((r) => within(r).getAllByRole('cell', { hidden: true }).length + within(r).getAllByRole('rowheader').length)
  expect(rows).toEqual([6, 6])
  const finance = within(table).getByRole('rowheader', { name: 'Finance' }).closest('tr') as HTMLElement
  expect(
    within(finance)
      .getAllByRole('cell')
      .map((c) => c.textContent),
  ).toEqual(['Dec 10, 2026', '3', '0', 'Active', 'Delete'])
})

test('a server with no workspaces says so', async () => {
  show({ workspaces: [] })
  expect(await screen.findByText('This server has no workspaces.')).toBeTruthy()
  expect(screen.queryByRole('table')).toBeNull()
})

test('the page is in Brazilian Portuguese too', async () => {
  setPreferences({ user: 'pt-BR' })
  show({
    workspaces: [
      {
        id: 3,
        name: 'Home',
        created_at: '2026-12-01T09:00:00.000Z',
        is_setup: false,
        members: 1,
        shared_spaces: 1,
        deletion: null,
      },
    ],
  })
  const table = await screen.findByRole('table', { name: 'Espaços de trabalho deste servidor' })
  expect(
    within(table)
      .getAllByRole('columnheader')
      .map((h) => h.textContent),
  ).toEqual(['Espaço de trabalho', 'Criado em', 'Membros', 'Espaços de equipe', 'Situação', 'Ações'])
})

test('a refused request shows its error and no table', async () => {
  fakeFetch({ [`GET ${path}`]: { status: 403, body: { error: 'operator only', code: 'operator_only' } } })
  render(<SettingsPage me={me} workspace={admin} area="server" tab="workspaces" />)
  expect(await screen.findByRole('alert')).toBeTruthy()
  expect(screen.queryByRole('table')).toBeNull()
})

test('a refresh refused after a load, then tried again, never shows the old directory', async () => {
  const answers = [
    () =>
      Promise.resolve(
        json(200, {
          workspaces: [
            {
              id: 4,
              name: 'Home',
              created_at: '2026-12-01T12:00:00.000Z',
              is_setup: false,
              members: 1,
              shared_spaces: 0,
              deletion: null,
            },
          ],
        }),
      ),
    () => Promise.resolve(json(403, { error: 'operator only', code: 'operator_only' })),
    () => new Promise<Response>(() => {}),
  ]
  vi.stubGlobal(
    'fetch',
    vi.fn((input: RequestInfo | URL) =>
      String(input) === turnsPath
        ? Promise.resolve(json(200, noTurns))
        : (answers.shift() ?? answers[answers.length - 1])(),
    ),
  )
  render(<SettingsPage me={me} workspace={admin} area="server" tab="workspaces" />)
  await screen.findByRole('table', { name: 'Workspaces on this server' })
  fireEvent.click(screen.getByRole('button', { name: 'Refresh' }))
  expect(await screen.findByRole('alert')).toBeTruthy()
  expect(screen.queryByRole('table')).toBeNull()
  await waitFor(() =>
    expect((screen.getByRole('button', { name: 'Refresh' }) as HTMLButtonElement).disabled).toBe(false),
  )
  fireEvent.click(screen.getByRole('button', { name: 'Refresh' }))
  await waitFor(() =>
    expect((screen.getByRole('button', { name: 'Refresh' }) as HTMLButtonElement).disabled).toBe(true),
  )
  expect(screen.queryByRole('table')).toBeNull()
})

function json(status: number, body: unknown) {
  return new Response(JSON.stringify(body), { status, headers: { 'Content-Type': 'application/json' } })
}
