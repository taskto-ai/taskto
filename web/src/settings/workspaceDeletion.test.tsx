// @vitest-environment jsdom

import { cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { afterEach, expect, test, vi } from 'vitest'
import type {
  CLIWorkerTurns,
  Me,
  Workspace,
  WorkspaceDeletion,
  WorkspaceDirectory,
  WorkspaceDirectoryEntry,
} from '../api'
import { setPreferences } from '../i18n'
import { forgetLogin } from '../offline/pendingSignOut'
import { resetSession } from '../session'
import { fakeFetch } from '../test/fakes'
import { resetToasts } from '../ui/Toast'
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
const DIRECTORY = 'GET /api/workspaces/1/workspace-directory'
const DELETION = '/api/workspaces/2/deletion'
const FINANCE_CREATED = '2026-12-10T12:00:00.000Z'

afterEach(() => {
  cleanup()
  resetSession()
  resetToasts()
  forgetLogin(1, 'first')
  window.localStorage.clear()
  setPreferences({ user: null })
  vi.unstubAllGlobals()
})

const setup: WorkspaceDirectoryEntry = {
  id: 1,
  name: 'Home',
  created_at: '2026-12-01T09:00:00.000Z',
  is_setup: true,
  members: 12,
  shared_spaces: 4,
  deletion: null,
}
const finance = (deletion: WorkspaceDirectoryEntry['deletion'] = null): WorkspaceDirectoryEntry => ({
  id: 2,
  name: 'Finance',
  created_at: FINANCE_CREATED,
  is_setup: false,
  members: 3,
  shared_spaces: 0,
  deletion,
})
const NO_TURNS: CLIWorkerTurns = { turns: 0, workspaces: 0, on_computers: 0, worker: 'answers', unconfirmed: false }
const pending = {
  state: 'requested',
  purge_after: '2027-01-19T09:00:00.000Z',
  purge_blocked: null,
  purge_checked_at: null,
} as const
const request = (extra: Partial<WorkspaceDeletion> = {}): WorkspaceDeletion => ({
  id: 9,
  workspace_id: 2,
  workspace_created_at: FINANCE_CREATED,
  state: 'requested',
  requested_at: '2026-12-20T09:00:00.000Z',
  requested_by: { id: 1, name: 'Ann' },
  purge_after: pending.purge_after,
  cancelled_at: null,
  cancelled_by: null,
  purge_blocked: null,
  purge_checked_at: null,
  ...extra,
})

function server(initial: WorkspaceDirectoryEntry['deletion'], routes: Record<string, object> = {}) {
  let current = initial
  const calls = fakeFetch({
    [DIRECTORY]: () => ({ body: { workspaces: [setup, finance(current)] } satisfies WorkspaceDirectory }),
    'GET /api/workspaces/1/cli-worker/turns': { body: NO_TURNS },
    [`GET ${DELETION}`]: () =>
      current
        ? { body: request({ state: current.state }) }
        : { status: 404, body: { error: 'none', code: 'workspace_deletion_not_found' } },
    [`POST ${DELETION}`]: () => {
      current = pending
      return { status: 201, body: request() }
    },
    [`DELETE ${DELETION}`]: () => {
      current = null
      return { body: request({ state: 'cancelled' }) }
    },
    ...routes,
  })
  render(<SettingsPage me={me} workspace={admin} area="server" tab="workspaces" />)
  return calls
}

async function openDelete() {
  fireEvent.click(await screen.findByRole('button', { name: 'Delete Finance' }))
  return screen.findByRole('dialog', { name: 'Delete Finance?' })
}

function fill(dialog: HTMLElement, name: string, password: string, code = '') {
  fireEvent.change(within(dialog).getByLabelText(/Type the workspace’s name/), { target: { value: name } })
  fireEvent.change(within(dialog).getByLabelText(/Your password/), { target: { value: password } })
  if (code) fireEvent.change(within(dialog).getByLabelText(/Second-step code/), { target: { value: code } })
}

test('the setup workspace has no Delete, and every other workspace has one', async () => {
  server(null)
  await screen.findByRole('rowheader', { name: 'Finance' })
  expect(screen.getByRole('button', { name: 'Delete Finance' })).toBeTruthy()
  expect(screen.queryByRole('button', { name: 'Delete Home' })).toBeNull()
  expect(screen.getAllByRole('button', { name: /^Delete / })).toHaveLength(1)
})

test('the confirm button waits for the exact name and the password, and closing sends nothing', async () => {
  const calls = server(null)
  const dialog = await openDelete()
  const confirm = within(dialog).getByRole('button', { name: 'Delete workspace' }) as HTMLButtonElement
  expect(confirm.disabled).toBe(true)
  fill(dialog, 'finance', 'secret')
  expect(confirm.disabled).toBe(true)
  fill(dialog, 'Finance', '')
  expect(confirm.disabled).toBe(true)
  fill(dialog, 'Finance', 'secret')
  expect(confirm.disabled).toBe(false)
  fireEvent.click(within(dialog).getByRole('button', { name: 'Cancel' }))
  await waitFor(() => expect(screen.queryByRole('dialog', { name: 'Delete Finance?' })).toBeNull())
  expect(calls.filter((c) => c.method !== 'GET')).toEqual([])
})

test('confirming sends the name, the creation time, the password and the code, then lists the request', async () => {
  const calls = server(null)
  const dialog = await openDelete()
  fill(dialog, 'Finance', 'secret', ' 123456 ')
  fireEvent.click(within(dialog).getByRole('button', { name: 'Delete workspace' }))
  await waitFor(() =>
    expect(calls.find((c) => c.method === 'POST')?.body).toEqual({
      name: 'Finance',
      created_at: FINANCE_CREATED,
      password: 'secret',
      code: '123456',
    }),
  )
  await waitFor(() => expect(screen.queryByRole('dialog', { name: 'Delete Finance?' })).toBeNull())
  expect(await screen.findByText('Suspended: deletion requested')).toBeTruthy()
  expect(screen.getByText(/Can be deleted from .*2027/)).toBeTruthy()
  expect(await screen.findByText(/Requested by Ann on/)).toBeTruthy()
  expect(screen.queryByRole('button', { name: 'Delete Finance' })).toBeNull()
  expect(screen.getByRole('button', { name: 'Cancel deletion of Finance' })).toBeTruthy()
})

test.each([
  ['wrong_password', 403, 'The current password is wrong.'],
  [
    'workspace_deletion_held',
    409,
    'A legal hold is in force in this workspace, so it can’t be deleted until every hold is released.',
  ],
  [
    'workspace_deletion_pending',
    409,
    'The deletion of this workspace is already requested. Cancel it first to ask again.',
  ],
  ['operator_only', 403, 'Only the people who run this server can do this.'],
  ['workspace_deletion_name', 400, 'The name you typed is not the name of this workspace.'],
  [
    'workspace_deletion_identity',
    409,
    'This isn’t the workspace you meant: it was removed and its number was used again. Reload and try again.',
  ],
])('a refusal %s is shown translated, the dialog stays and the password is cleared', async (code, status, text) => {
  server(null, { [`POST ${DELETION}`]: { status, body: { error: 'refused', code } } })
  const dialog = await openDelete()
  fill(dialog, 'Finance', 'secret')
  fireEvent.click(within(dialog).getByRole('button', { name: 'Delete workspace' }))
  expect(await within(dialog).findByText(text)).toBeTruthy()
  expect((within(dialog).getByLabelText(/Your password/) as HTMLInputElement).value).toBe('')
  expect(screen.getByRole('dialog', { name: 'Delete Finance?' })).toBeTruthy()
})

test('a pending request shows its date and who asked, with Cancel and no Delete', async () => {
  server(pending)
  const row = (await screen.findByRole('rowheader', { name: 'Finance' })).closest('tr') as HTMLElement
  expect(within(row).getByText('Suspended: deletion requested')).toBeTruthy()
  expect(within(row).getByText(/Can be deleted from .*2027/)).toBeTruthy()
  expect(await within(row).findByText(/Requested by Ann on/)).toBeTruthy()
  expect(within(row).getByRole('button', { name: 'Cancel deletion of Finance' })).toBeTruthy()
  expect(within(row).queryByRole('button', { name: 'Delete Finance' })).toBeNull()
})

const REASONS: [string, string, string][] = [
  ['legal_hold', 'a legal hold is in force in this workspace', 'uma retenção legal em vigor'],
  ['no_backup_schedule', 'the server has no backup schedule', 'o servidor não tem agendamento de backup'],
  [
    'backup_pending',
    'no scheduled backup has both started after the request',
    'nenhum backup agendado começou depois do pedido',
  ],
  ['backup_unreadable', 'the backup schedule’s status can’t be read', 'não foi possível ler o status do agendamento'],
  [
    'files_not_removed',
    'some of the workspace’s files could not be removed',
    'alguns arquivos do espaço de trabalho ainda não',
  ],
  ['cleanups_pending', 'has not confirmed it stopped', 'ainda não confirmou que parou'],
  [
    'cli_worker_away',
    'nothing can confirm that it ended: coding agents are off, or their CLI worker doesn’t answer',
    'nada consegue confirmar que ele terminou',
  ],
  ['setup_workspace', 'workspace the server was set up with', 'com que o servidor foi configurado'],
  ['purge_failed', 'the last pass failed for another reason', 'a última tentativa falhou por outro motivo'],
]

test.each(REASONS)('a purge that waits for %s says why, in plain words, and when it was checked', async (code, en) => {
  server({ ...pending, state: 'purging', purge_blocked: code, purge_checked_at: '2027-01-19T09:15:00.000Z' })
  const row = (await screen.findByRole('rowheader', { name: 'Finance' })).closest('tr') as HTMLElement
  expect(await within(row).findByText(new RegExp(`^Waiting: .*${en}`))).toBeTruthy()
  expect(within(row).getByText(/Last checked .*2027/)).toBeTruthy()
})

test.each(REASONS)('the reason %s is in Brazilian Portuguese too', async (code, _en, pt) => {
  setPreferences({ user: 'pt-BR' })
  server({ ...pending, state: 'purging', purge_blocked: code, purge_checked_at: '2027-01-19T09:15:00.000Z' })
  const row = (await screen.findByRole('rowheader', { name: 'Finance' })).closest('tr') as HTMLElement
  expect(await within(row).findByText(new RegExp(`^Em espera: .*${pt}`))).toBeTruthy()
  expect(within(row).getByText(/Última verificação em .*2027/)).toBeTruthy()
})

test.each(['from_the_future', 'constructor', 'toString'])(
  'a code this version does not know, %s, is shown as an unknown reason',
  async (code) => {
    server({ ...pending, purge_blocked: code, purge_checked_at: '2027-01-19T09:15:00.000Z' })
    expect(await screen.findByText(/^Waiting: a reason this version of the app doesn’t know/)).toBeTruthy()
  },
)

test('with nothing holding the purge back no reason is shown, and the last check still is', async () => {
  server({ ...pending, state: 'purging', purge_checked_at: '2027-01-19T09:15:00.000Z' })
  const row = (await screen.findByRole('rowheader', { name: 'Finance' })).closest('tr') as HTMLElement
  expect(await within(row).findByText(/Last checked .*2027/)).toBeTruthy()
  expect(within(row).queryByText(/^Waiting:/)).toBeNull()
})

test('before the first pass neither a reason nor a check time is shown', async () => {
  server(pending)
  const row = (await screen.findByRole('rowheader', { name: 'Finance' })).closest('tr') as HTMLElement
  expect(await within(row).findByText(/Requested by Ann on/)).toBeTruthy()
  expect(within(row).queryByText(/^Waiting:/)).toBeNull()
  expect(within(row).queryByText(/Last checked/)).toBeNull()
})

test('cancelling asks for the password again, sends it, and the workspace is active again with Delete', async () => {
  const calls = server(pending)
  fireEvent.click(await screen.findByRole('button', { name: 'Cancel deletion of Finance' }))
  const dialog = await screen.findByRole('dialog', { name: 'Cancel the deletion of Finance?' })
  const go = within(dialog).getByRole('button', { name: 'Cancel deletion' }) as HTMLButtonElement
  expect(go.disabled).toBe(true)
  fireEvent.change(within(dialog).getByLabelText(/Your password/), { target: { value: 'secret' } })
  expect(go.disabled).toBe(false)
  fireEvent.click(go)
  await waitFor(() => expect(calls.find((c) => c.method === 'DELETE')?.body).toEqual({ password: 'secret', code: '' }))
  await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
  expect(await screen.findByRole('button', { name: 'Delete Finance' })).toBeTruthy()
  const row = screen.getByRole('rowheader', { name: 'Finance' }).closest('tr') as HTMLElement
  expect(within(row).getByText('Active')).toBeTruthy()
  expect(within(row).queryByText('Suspended: deletion requested')).toBeNull()
})

test('a refused cancel is shown translated and the request stays', async () => {
  server(pending, {
    [`DELETE ${DELETION}`]: { status: 409, body: { error: 'purging', code: 'workspace_deletion_purging' } },
  })
  fireEvent.click(await screen.findByRole('button', { name: 'Cancel deletion of Finance' }))
  const dialog = await screen.findByRole('dialog', { name: 'Cancel the deletion of Finance?' })
  fireEvent.change(within(dialog).getByLabelText(/Your password/), { target: { value: 'secret' } })
  fireEvent.click(within(dialog).getByRole('button', { name: 'Cancel deletion' }))
  expect(
    await within(dialog).findByText('The purge of this workspace has started, so the deletion can’t be cancelled.'),
  ).toBeTruthy()
  expect(await screen.findByText('Suspended: deletion requested')).toBeTruthy()
})

test('a wrong password on a cancel is shown translated', async () => {
  server(pending, { [`DELETE ${DELETION}`]: { status: 403, body: { error: 'nope', code: 'wrong_password' } } })
  fireEvent.click(await screen.findByRole('button', { name: 'Cancel deletion of Finance' }))
  const dialog = await screen.findByRole('dialog', { name: 'Cancel the deletion of Finance?' })
  fireEvent.change(within(dialog).getByLabelText(/Your password/), { target: { value: 'secret' } })
  fireEvent.click(within(dialog).getByRole('button', { name: 'Cancel deletion' }))
  expect(await within(dialog).findByText('The current password is wrong.')).toBeTruthy()
})

test('a purge that has started says so and offers neither Cancel nor Delete', async () => {
  server({ ...pending, state: 'purging' })
  expect(await screen.findByText('Being deleted')).toBeTruthy()
  expect(screen.queryByRole('button', { name: /^Cancel deletion of/ })).toBeNull()
  expect(screen.queryByRole('button', { name: 'Delete Finance' })).toBeNull()
})

test('the dialog is in Brazilian Portuguese too', async () => {
  setPreferences({ user: 'pt-BR' })
  server(null)
  fireEvent.click(await screen.findByRole('button', { name: 'Excluir Finance' }))
  const dialog = await screen.findByRole('dialog', { name: 'Excluir Finance?' })
  expect(within(dialog).getByLabelText(/Digite o nome do espaço de trabalho/)).toBeTruthy()
  expect(within(dialog).getByRole('button', { name: 'Excluir espaço de trabalho' })).toBeTruthy()
})

const TURNS = '/api/workspaces/1/cli-worker/turns'
const left = (extra: Partial<CLIWorkerTurns> = {}): CLIWorkerTurns => ({
  turns: 3,
  workspaces: 2,
  on_computers: 0,
  worker: 'away',
  unconfirmed: true,
  ...extra,
})

async function openGone() {
  fireEvent.click(await screen.findByRole('button', { name: 'Declare runs gone' }))
  const dialog = await screen.findByRole('dialog', { name: 'Declare these runs gone?' })
  fireEvent.change(within(dialog).getByLabelText(/Your password/), { target: { value: 'secret' } })
  return dialog
}

test('turns nobody can confirm are shown as counts, and declaring them gone sends the count and the password', async () => {
  let gone = false
  const calls = server(pending, {
    [`GET ${TURNS}`]: () => ({ body: gone ? NO_TURNS : left() }),
    [`POST ${TURNS}/gone`]: () => {
      gone = true
      return { body: { turns: 3 } }
    },
  })
  expect(await screen.findByText(/not confirmed as ended: 3\. Workspaces: 2\./)).toBeTruthy()
  const dialog = await openGone()
  expect(within(dialog).getByText(/^Stop and remove the worker’s container on the host first\./)).toBeTruthy()
  expect(within(dialog).getByText(/only when the worker was removed for good/)).toBeTruthy()
  expect(within(dialog).getByText(/recorded as work that may have run/)).toBeTruthy()
  fireEvent.click(within(dialog).getByRole('button', { name: 'Declare gone' }))
  await waitFor(() =>
    expect(calls.find((c) => c.method === 'POST')).toMatchObject({
      path: `${TURNS}/gone`,
      body: { turns: 3, password: 'secret', code: '' },
    }),
  )
  await waitFor(() => expect(screen.queryByText('Coding agent runs nobody can confirm')).toBeNull())
  expect(screen.queryByRole('dialog')).toBeNull()
})

test('closing the dialog declares nothing', async () => {
  const calls = server(pending, { [`GET ${TURNS}`]: { body: left() } })
  const dialog = await openGone()
  fireEvent.click(within(dialog).getByRole('button', { name: 'Cancel' }))
  await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
  expect(calls.filter((c) => c.method !== 'GET')).toEqual([])
})

test.each([
  ['answers', 'their CLI worker still answers'],
  ['unknown', 'can’t tell whether the worker still answers'],
] as const)('a worker whose state is %s offers no declaration and says why', async (worker, text) => {
  server(pending, { [`GET ${TURNS}`]: { body: left({ worker }) } })
  expect(await screen.findByText(new RegExp(text))).toBeTruthy()
  expect(screen.queryByRole('button', { name: 'Declare runs gone' })).toBeNull()
})

test('turns the worker can still confirm need nobody, so nothing is shown', async () => {
  server(pending, { [`GET ${TURNS}`]: { body: left({ worker: 'answers', unconfirmed: false }) } })
  await screen.findByRole('rowheader', { name: 'Finance' })
  expect(screen.queryByText('Coding agent runs nobody can confirm')).toBeNull()
})

test('a refused declaration is shown translated and the count is read again', async () => {
  let reads = 0
  server(pending, {
    [`GET ${TURNS}`]: () => {
      reads++
      return { body: left({ turns: reads === 1 ? 3 : 4 }) }
    },
    [`POST ${TURNS}/gone`]: { status: 409, body: { error: 'changed', code: 'cli_worker_turns_changed' } },
  })
  const dialog = await openGone()
  fireEvent.click(within(dialog).getByRole('button', { name: 'Declare gone' }))
  expect(await within(dialog).findByText(/More runs are waiting than were shown/)).toBeTruthy()
  expect(await within(dialog).findByText(/Runs: 4\./)).toBeTruthy()
})

test.each([
  ['cli_worker_answers', left({ worker: 'answers', unconfirmed: false }), /still answers/],
  ['cli_worker_turns_none', NO_TURNS, /^No coding agent run waits/],
] as const)('a declaration refused with %s keeps its dialog and says why', async (code, after, why) => {
  let refused = false
  server(pending, {
    [`GET ${TURNS}`]: () => ({ body: refused ? after : left() }),
    [`POST ${TURNS}/gone`]: () => {
      refused = true
      return { status: 409, body: { error: 'refused', code } }
    },
  })
  const dialog = await openGone()
  fireEvent.click(within(dialog).getByRole('button', { name: 'Declare gone' }))
  await waitFor(() => expect(screen.queryByText('Coding agent runs nobody can confirm')).toBeNull())
  expect(within(screen.getByRole('dialog')).getByText(why)).toBeTruthy()
  fireEvent.click(within(dialog).getByRole('button', { name: 'Cancel' }))
  await waitFor(() => expect(screen.queryByRole('dialog')).toBeNull())
})

test('the declaration is in Brazilian Portuguese too', async () => {
  setPreferences({ user: 'pt-BR' })
  server(pending, { [`GET ${TURNS}`]: { body: left() } })
  fireEvent.click(await screen.findByRole('button', { name: 'Declarar execuções perdidas' }))
  const dialog = await screen.findByRole('dialog', { name: 'Declarar estas execuções perdidas?' })
  expect(within(dialog).getByRole('button', { name: 'Declarar perdidas' })).toBeTruthy()
  expect(within(dialog).getByText(/^Primeiro pare e remova o contêiner do worker no host\./)).toBeTruthy()
})
