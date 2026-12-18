// @vitest-environment jsdom

import { cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'
import type { ComputerNode, Me, NodeJob, Workspace } from '../api'
import { endSession } from '../session'
import { type Call, fakeFetch } from '../test/fakes'
import { answer } from '../test/ui'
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

const laptop: ComputerNode = {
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
  doctor: null,
}

const job = (over: Partial<NodeJob>): NodeJob => ({
  id: 1,
  node: 7,
  node_name: 'Studio laptop',
  workspace: 1,
  conversation: 4,
  command: 'make build',
  state: 'running',
  exit: null,
  created_at: '2026-12-16T09:00:00.000Z',
  deadline_at: '2026-12-17T09:00:00.000Z',
  ended_at: null,
  truncated: false,
  tail: '',
  stopping: false,
  waiting: false,
  ...over,
})

const sent = (calls: Call[], method: string, path: string) =>
  calls.filter((c) => c.method === method && c.path === path)

beforeEach(() => {
  window.history.replaceState(null, '', '/')
  localStorage.clear()
  sessionStorage.clear()
})
afterEach(() => {
  cleanup()
  endSession()
  vi.useRealTimers()
  vi.unstubAllGlobals()
})

const open = () => render(<SettingsPage me={me} workspace={home} tab="computers" />)

test('the list names each job by its command, computer, state, start and exit code', async () => {
  fakeFetch({
    'GET /api/me/nodes': { body: { nodes: [laptop], workspaces_off: [] } },
    'GET /api/me/jobs': {
      body: {
        jobs: [
          job({ id: 3, command: 'make build', state: 'running' }),
          job({ id: 2, command: 'sync photos', state: 'exited', exit: 0, ended_at: '2026-12-16T10:00:00.000Z' }),
          job({ id: 1, command: 'bad script', state: 'exited', exit: 2, ended_at: '2026-12-16T10:00:00.000Z' }),
          job({ id: 4, command: 'long wait', state: 'lost' }),
        ],
      },
    },
  })
  open()
  const jobs = await screen.findByRole('list', { name: 'Background jobs' })
  const rows = within(jobs).getAllByRole('listitem')
  expect(rows).toHaveLength(4)
  expect(within(rows[0] as HTMLElement).getByText('make build')).toBeTruthy()
  expect(within(rows[0] as HTMLElement).getByText('Running')).toBeTruthy()
  expect(within(rows[0] as HTMLElement).getByText(/Studio laptop/)).toBeTruthy()
  expect(within(rows[0] as HTMLElement).getByText(/Started/)).toBeTruthy()
  expect(within(rows[1] as HTMLElement).getByText('Finished')).toBeTruthy()
  expect(within(rows[1] as HTMLElement).getByText(/Exit code 0/)).toBeTruthy()
  expect(within(rows[2] as HTMLElement).getByText(/Exit code 2/)).toBeTruthy()
  expect(within(rows[1] as HTMLElement).getByText('Finished').className).toContain('ui-badge-success')
  expect(within(rows[2] as HTMLElement).getByText('Finished').className).toContain('ui-badge-danger')
  expect(within(rows[3] as HTMLElement).getByText('Lost')).toBeTruthy()
})

test('no job list is asked for while no computer is confirmed', async () => {
  const calls = fakeFetch({
    'GET /api/me/nodes': { body: { nodes: [{ ...laptop, confirmed: false }], workspaces_off: [] } },
    'GET /api/me/jobs': { body: { jobs: [] } },
  })
  open()
  await screen.findByText('Studio laptop')
  expect(screen.queryByText('Background jobs')).toBeNull()
  expect(sent(calls, 'GET', '/api/me/jobs')).toHaveLength(0)
})

test('an empty job list says there are no jobs', async () => {
  fakeFetch({
    'GET /api/me/nodes': { body: { nodes: [laptop], workspaces_off: [] } },
    'GET /api/me/jobs': { body: { jobs: [] } },
  })
  open()
  await screen.findByText('No background jobs.')
})

test('Stop asks first, sends nothing when declined and stops the job when confirmed', async () => {
  let listed = [job({ id: 3 })]
  const calls = fakeFetch({
    'GET /api/me/nodes': { body: { nodes: [laptop], workspaces_off: [] } },
    'GET /api/me/jobs': () => ({ body: { jobs: listed } }),
    'POST /api/me/jobs/3/stop': () => {
      listed = [job({ id: 3, stopping: true })]
      return { body: listed[0] }
    },
  })
  open()
  fireEvent.click(await screen.findByRole('button', { name: 'Stop make build' }))
  await answer('Cancel')
  expect(sent(calls, 'POST', '/api/me/jobs/3/stop')).toHaveLength(0)
  fireEvent.click(screen.getByRole('button', { name: 'Stop make build' }))
  await answer('Stop')
  await screen.findByText('Stopping')
  expect(sent(calls, 'POST', '/api/me/jobs/3/stop')).toHaveLength(1)
  expect(screen.queryByRole('button', { name: 'Stop make build' })).toBeNull()
})

test('a finished job has no Stop, and a job a conversation waits for can stop waiting', async () => {
  let listed = [
    job({ id: 5, command: 'done already', state: 'exited', exit: 0 }),
    job({ id: 6, command: 'overnight', state: 'running', waiting: true }),
  ]
  const calls = fakeFetch({
    'GET /api/me/nodes': { body: { nodes: [laptop], workspaces_off: [] } },
    'GET /api/me/jobs': () => ({ body: { jobs: listed } }),
    'DELETE /api/me/jobs/6/wait': () => {
      listed = [listed[0] as NodeJob, job({ id: 6, command: 'overnight', state: 'running', waiting: false })]
      return { status: 204 }
    },
  })
  open()
  await screen.findByText('overnight')
  expect(screen.queryByRole('button', { name: 'Stop done already' })).toBeNull()
  expect(screen.getAllByRole('button', { name: /Stop waiting/ })).toHaveLength(1)
  fireEvent.click(screen.getByRole('button', { name: 'Stop waiting overnight' }))
  await waitFor(() => expect(sent(calls, 'DELETE', '/api/me/jobs/6/wait')).toHaveLength(1))
  await waitFor(() => expect(screen.queryByRole('button', { name: /Stop waiting/ })).toBeNull())
})

test('a refused stop shows the server error and the list keeps the job', async () => {
  fakeFetch({
    'GET /api/me/nodes': { body: { nodes: [laptop], workspaces_off: [] } },
    'GET /api/me/jobs': { body: { jobs: [job({ id: 3 })] } },
    'POST /api/me/jobs/3/stop': { status: 409, body: { error: 'x', code: 'node_job_unavailable' } },
  })
  open()
  fireEvent.click(await screen.findByRole('button', { name: 'Stop make build' }))
  await answer('Stop')
  await screen.findByRole('alert')
  expect(screen.getByText('make build')).toBeTruthy()
})

test('a running job is read again on its own, and a list with none running is not', async () => {
  vi.useFakeTimers({ shouldAdvanceTime: true })
  let state = 'running'
  const calls = fakeFetch({
    'GET /api/me/nodes': { body: { nodes: [laptop], workspaces_off: [] } },
    'GET /api/me/jobs': () => ({ body: { jobs: [job({ id: 3, state, exit: state === 'exited' ? 0 : null })] } }),
  })
  open()
  await screen.findByText('Running')
  state = 'exited'
  await vi.advanceTimersByTimeAsync(10_500)
  await screen.findByText('Finished')
  const before = sent(calls, 'GET', '/api/me/jobs').length
  await vi.advanceTimersByTimeAsync(30_000)
  expect(sent(calls, 'GET', '/api/me/jobs')).toHaveLength(before)
})
