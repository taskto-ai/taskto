// @vitest-environment jsdom

import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { afterEach, expect, test, vi } from 'vitest'
import type { BackupStatus, Me, UpdateStatus, Workspace } from '../api'
import { setPreferences } from '../i18n'
import { type Call, fakeFetch } from '../test/fakes'
import { SettingsPage } from './SettingsPage'

const me: Me = {
  user: { id: 1, email: 'owner@example.com', name: 'Owner' },
  workspaces: [],
  can_create_workspace: false,
  has_password: true,
  password_login: true,
  is_operator: true,
}
const notOperator: Me = { ...me, is_operator: false }
const admin: Workspace = { id: 1, name: 'Home', role: 'admin' }
const member: Workspace = { id: 1, name: 'Home', role: 'member' }

afterEach(() => {
  cleanup()
  setPreferences({ user: null })
  vi.useRealTimers()
  vi.unstubAllGlobals()
})

const hour = 3600_000
const ago = (h: number) => new Date(Date.now() - h * hour).toISOString()

function failing(over: Partial<BackupStatus> = {}): BackupStatus {
  return {
    health: 'failing',
    at: '03:15',
    retries: 6,
    retry_every_seconds: 3600,
    last_success: ago(30),
    last_snapshot: '0123abcd4567ef89',
    last_duration_seconds: 312,
    last_bytes: 5_000_000_000,
    last_added_bytes: 2_000_000,
    last_attempt: ago(1),
    last_error: 'the repository didn’t answer, so nothing was backed up: connection refused',
    last_error_at: ago(1),
    next_attempt: ago(-1),
    due_by: ago(-2),
    ...over,
  }
}

const noUpdater = {
  'GET /api/workspaces/1/updates': { body: { configured: false, running_version: 'dev', status: null } },
}
const noBackups = { 'GET /api/workspaces/1/backup': { body: { health: 'none' } } }

const asked = (calls: Call[]) => calls.filter((c) => c.path === '/api/workspaces/1/backup')

test('admins see when the last backup succeeded, the error since, and the schedule', async () => {
  fakeFetch({ ...noUpdater, 'GET /api/workspaces/1/backup': { body: failing() } })
  render(<SettingsPage me={me} workspace={admin} area="server" tab="status" />)
  expect(
    await screen.findByText(/^The last backup failed\. Check the error and confirm that the next attempt succeeds\./),
  ).toBeTruthy()
  expect(screen.getByText(/connection refused/).tagName).toBe('CODE')
  expect(screen.getByText('0123abcd')).toBeTruthy()
  expect(screen.getByText('5m 12s')).toBeTruthy()
  expect(screen.getByText('5 GB')).toBeTruthy()
  expect(screen.getByText('2 MB')).toBeTruthy()
  expect(
    screen.getByText(/Every night at 03:15 UTC\. A failed backup is tried again up to 6 times, every 60 minutes\./),
  ).toBeTruthy()
  expect(screen.queryByText(/has been running/)).toBeNull()
})

test('an hourly schedule says how often it runs, not every night', async () => {
  fakeFetch({
    ...noUpdater,
    'GET /api/workspaces/1/backup': { body: failing({ every_seconds: 3600, retries: 3, retry_every_seconds: 300 }) },
  })
  render(<SettingsPage me={me} workspace={admin} area="server" tab="status" />)
  expect(
    await screen.findByText(
      /Every 60 minutes, counted from 03:15 UTC\. A failed backup is tried again up to 3 times, every 5 minutes\./,
    ),
  ).toBeTruthy()
  expect(screen.queryByText(/Every night/)).toBeNull()
})

test('a success from before the figures were kept says unknown, never zero', async () => {
  fakeFetch({
    ...noUpdater,
    'GET /api/workspaces/1/backup': {
      body: failing({
        health: 'ok',
        last_error: undefined,
        last_error_at: undefined,
        last_duration_seconds: undefined,
        last_bytes: undefined,
        last_added_bytes: undefined,
      }),
    },
  })
  render(<SettingsPage me={me} workspace={admin} area="server" tab="status" />)
  expect(await screen.findByText('How long the last backup took')).toBeTruthy()
  expect(screen.getAllByText('Unknown')).toHaveLength(3)
  expect(screen.queryByText(/^0 /)).toBeNull()
})

test('a missed night is an alert; a later success hides an old error; a running backup says so', async () => {
  fakeFetch({ ...noUpdater, 'GET /api/workspaces/1/backup': { body: failing({ health: 'late', due_by: ago(1) }) } })
  render(<SettingsPage me={me} workspace={admin} area="server" tab="status" />)
  expect((await screen.findByRole('alert')).textContent).toMatch(/A scheduled backup was missed/)
  cleanup()

  fakeFetch({
    ...noUpdater,
    'GET /api/workspaces/1/backup': {
      body: failing({
        health: 'ok',
        last_success: ago(0.5),
        last_attempt: ago(0.1),
        attempt_deadline: ago(-1),
        last_error_at: ago(2),
      }),
    },
  })
  render(<SettingsPage me={me} workspace={admin} area="server" tab="status" />)
  await screen.findByText(/A result has not been reported yet/)
  expect(screen.queryByText(/connection refused/)).toBeNull()
  expect(screen.queryByText('Backups are on time.')).toBeNull()
})

test('a backup that saved damaged repositories as they are says which, and is not silent', async () => {
  fakeFetch({
    ...noUpdater,
    'GET /api/workspaces/1/backup': {
      body: failing({
        health: 'ok',
        last_success: ago(0.5),
        last_attempt: ago(0.6),
        last_error_at: ago(30),
        reported_at: ago(0.5),
        damaged_repositories: ['workspaces/1/spaces/2/.git'],
      }),
    },
  })
  render(<SettingsPage me={me} workspace={admin} area="server" tab="status" />)
  expect(await screen.findByText(/saved these repositories as they are/)).toBeTruthy()
  expect(screen.getByText('workspaces/1/spaces/2/.git')).toBeTruthy()
})

test('a backup without a good copy of the removals log is not shown as a success', async () => {
  fakeFetch({
    ...noUpdater,
    'GET /api/workspaces/1/backup': {
      body: failing({
        health: 'incomplete',
        last_success: ago(0.5),
        last_attempt: ago(0.6),
        last_error: undefined,
        last_error_at: undefined,
        reported_at: ago(0.5),
        removals_log_problem: 'removals_log_missing',
      }),
    },
  })
  render(<SettingsPage me={me} workspace={admin} area="server" tab="status" />)
  expect(await screen.findByText(/not a good copy of the removals log/)).toBeTruthy()
  expect(screen.getByText('removals_log_missing')).toBeTruthy()
  expect(screen.queryByText('Backup succeeded')).toBeNull()
})

test('a server without scheduled backups shows versioned setup guidance in the admin language', async () => {
  fakeFetch({
    ...noUpdater,
    ...noBackups,
    'GET /healthz': { body: { status: 'ok', version: 'v1.2.3', database: 'ok', agent: 'off' } },
  })
  await act(() => setPreferences({ user: 'pt-BR' }))
  render(<SettingsPage me={me} workspace={admin} area="server" tab="status" />)
  expect(await screen.findByText(/Nenhum backup agendado foi informado/)).toBeTruthy()
  await waitFor(() => {
    const links = screen.getAllByRole<HTMLAnchorElement>('link', { name: 'guia de instalação' })
    expect(links.map((link) => link.getAttribute('href'))).toEqual([
      'https://github.com/taskto-ai/taskto/blob/v1.2.3/docs/install.md#automatic-updates',
      'https://github.com/taskto-ai/taskto/blob/v1.2.3/docs/install.md#backups',
    ])
  })
  expect(screen.queryByText('Último backup bem-sucedido')).toBeNull()
  await act(() => setPreferences({ user: null }))
})

test('members can page through installed changelogs without asking for operator status', async () => {
  const first = { version: 'v2.0.0', highlights: { en: 'New words' } }
  const second = { version: 'v1.0.0', highlights: { en: 'Older words', 'pt-BR': 'Palavras antigas' } }
  const calls = fakeFetch({
    'GET /api/workspaces/1/releases?history&before=': { body: { notes: [first], before: first.version } },
    'GET /api/workspaces/1/releases?history&before=v2.0.0': { body: { notes: [second] } },
  })
  render(<SettingsPage me={notOperator} workspace={member} tab="about" />)
  fireEvent.click(await screen.findByText('What’s new in v2.0.0'))
  expect(screen.getByText(first.highlights.en)).toBeTruthy()
  fireEvent.click(screen.getByRole('button', { name: 'Older releases' }))
  await screen.findByText(second.highlights.en)
  fireEvent.click(screen.getByRole('button', { name: 'Latest releases' }))
  await screen.findByText(first.highlights.en)
  expect(calls.some((c) => c.path.endsWith('/updates'))).toBe(false)
})

test('installed changelogs are formatted in the person’s language, with no HTML and no remote image', async () => {
  await act(() => setPreferences({ user: 'pt-BR' }))
  const highlights = {
    en: '**Boards**\n- Tasks in one place.',
    'pt-BR':
      '**Quadros**\n- Tarefas em um só lugar.\n- <img src="https://example.invalid/a.png">\n- ![Um quadro](https://example.invalid/b.png)\n- Veja [o guia](docs/install.md).',
  }
  fakeFetch({
    'GET /api/workspaces/1/releases?history&before=': { body: { notes: [{ version: 'v1.0.0', highlights }] } },
  })
  const { container } = render(<SettingsPage me={notOperator} workspace={member} tab="about" />)
  expect((await screen.findByText('Quadros')).tagName).toBe('STRONG')
  const text = container.querySelector('.ui-release-text') as HTMLElement
  const items = [...text.querySelectorAll('li')].map((item) => item.textContent)
  expect(items.slice(0, 2)).toEqual(['Tarefas em um só lugar.', '<img src="https://example.invalid/a.png">'])
  expect(text.querySelector('img')).toBeNull()
  expect(items[3]).toBe('Veja o guia.')
  expect([...text.querySelectorAll('a')].every((a) => a.href.startsWith('https://'))).toBe(true)
  expect(text.textContent).not.toContain('**')
  await act(() => setPreferences({ user: null }))
})

test('the About page shows no backups, even to an operator, and doesn’t ask for them', async () => {
  const calls = fakeFetch({})
  render(<SettingsPage me={me} workspace={admin} tab="about" />)
  await screen.findByText(/No dictation models or runtimes that need a credit are in use here/)
  expect(screen.queryByRole('heading', { name: 'Backups' })).toBeNull()
  expect(screen.queryByRole('heading', { name: 'Updates' })).toBeNull()
  expect(asked(calls)).toEqual([])
  expect(calls.filter((c) => c.path === '/api/workspaces/1/updates')).toEqual([])
})

test('members don’t see backups, and don’t ask for them', async () => {
  const calls = fakeFetch({})
  render(<SettingsPage me={me} workspace={member} area="server" tab="status" />)
  await screen.findByRole('heading', { name: 'Profile', level: 1 })
  expect(screen.queryByRole('link', { name: 'Updates and backups' })).toBeNull()
  expect(screen.queryByRole('heading', { name: 'Backups' })).toBeNull()
  expect(asked(calls)).toEqual([])
})

const updates = (
  over: Partial<UpdateStatus> = {},
  status: Partial<NonNullable<UpdateStatus['status']>> = {},
): UpdateStatus => ({
  configured: true,
  running_version: 'v0.3.0',
  request: { available: true },
  status: {
    version: 1,
    checked: ago(2),
    looked: ago(2),
    channel: 'release',
    recorded_version: 'v0.3.0',
    last_run: {
      at: ago(3),
      finished: ago(2.9),
      result: 'up-to-date',
      from: 'v0.3.0',
    },
    last_change: {
      at: ago(100),
      finished: ago(99),
      result: 'updated',
      from: 'v0.2.0',
      to: 'v0.3.0',
      backed_up: true,
    },
    needs_person: null,
    running: null,
    requests: { supported: true, last: null },
    available: null,
    ...status,
  },
  ...over,
})

test('admins see the running version, the last run and change, and the version on record', async () => {
  fakeFetch({ ...noBackups, 'GET /api/workspaces/1/updates': { body: updates() } })
  render(<SettingsPage me={me} workspace={admin} area="server" tab="status" />)
  expect(await screen.findByText(/Already up to date/)).toBeTruthy()
  expect(screen.queryByText('Updates are working.')).toBeNull()
  expect(screen.queryByText('Working')).toBeNull()
  expect(screen.getByText('v0.3.0').tagName).toBe('CODE')
  expect(screen.queryByText('Version on record')).toBeNull()
  expect(screen.getByText(/^Updated,/)).toBeTruthy()
  expect(screen.getByText(/v0\.2\.0 → v0\.3\.0/)).toBeTruthy()
  expect(screen.getByText(/A backup was made before it, on the host\./)).toBeTruthy()
  expect(screen.queryByRole('alert')).toBeNull()
})

test('a stop that needs a person links to recovery without offering a clear command', async () => {
  fakeFetch({
    ...noBackups,
    'GET /api/workspaces/1/updates': {
      body: updates(
        {},
        {
          last_run: {
            finished: ago(1),
            result: 'stopped',
            from: 'v0.3.0',
            to: 'v0.4.0',
            code: 'stopped',
          },
          needs_person: { kind: 'blocked', code: 'stopped' },
        },
      ),
    },
  })
  render(<SettingsPage me={me} workspace={admin} area="server" tab="status" />)
  expect((await screen.findByRole('alert')).textContent).toMatch(/An update needs a person/)
  expect(screen.queryByDisplayValue('taskto-update --clear-block')).toBeNull()
  expect(screen.getByRole('link', { name: 'Read the recovery steps' }).getAttribute('href')).toContain(
    '#when-an-update-fails',
  )
  expect(screen.getAllByText(/Why: The new server failed after it started, so the stack was stopped/).length).toBe(2)
  expect(screen.getByDisplayValue('journalctl -u taskto-update')).toBeTruthy()
  expect(screen.getByText(/Failed, and the server was stopped/)).toBeTruthy()
})

test('a fresh failed run is not reported as working, even when nothing waits for a person', async () => {
  fakeFetch({
    ...noBackups,
    'GET /api/workspaces/1/updates': {
      body: updates({}, { last_run: { finished: ago(1), result: 'failed', from: 'v0.3.0', code: 'disk' } }),
    },
  })
  render(<SettingsPage me={me} workspace={admin} area="server" tab="status" />)
  expect(await screen.findByText(/The last update run failed/)).toBeTruthy()
  expect(screen.getByText(/Why: There wasn’t enough free disk/)).toBeTruthy()
})

test('a release that needs manual steps says so, and a version that is not on record is called out', async () => {
  fakeFetch({
    ...noBackups,
    'GET /api/workspaces/1/updates': {
      body: updates(
        { running_version: 'v0.3.1' },
        { needs_person: { kind: 'manual-upgrade', code: 'manual-upgrade' } },
      ),
    },
  })
  render(<SettingsPage me={me} workspace={admin} area="server" tab="status" />)
  expect(await screen.findByText(/A new release needs steps by hand/)).toBeTruthy()
  expect(screen.queryByDisplayValue('taskto-update --to VERSION')).toBeNull()
  const sentence = screen.getByText(/This is not the version the install records/)
  expect(sentence.closest('.ui-badge')).toBeNull()
  expect(sentence.closest('.ui-notice')?.getAttribute('data-tone')).toBe('warning')
  expect(screen.getByText('Not the recorded version').closest('.ui-badge')).toBeTruthy()
})

test('a stale status, a hold, and a server with no updater each say so, in the admin language', async () => {
  fakeFetch({ ...noBackups, 'GET /api/workspaces/1/updates': { body: updates({ stale: true }) } })
  render(<SettingsPage me={me} workspace={admin} area="server" tab="status" />)
  expect(await screen.findByText(/The updater hasn’t reported for days/)).toBeTruthy()
  cleanup()

  fakeFetch({ ...noBackups, 'GET /api/workspaces/1/updates': { body: updates({}, { hold: true }) } })
  render(<SettingsPage me={me} workspace={admin} area="server" tab="status" />)
  expect(await screen.findByText(/Updates are on hold/)).toBeTruthy()
  cleanup()

  fakeFetch({ ...noBackups, ...noUpdater })
  await act(() => setPreferences({ user: 'pt-BR' }))
  render(<SettingsPage me={me} workspace={admin} area="server" tab="status" />)
  expect(await screen.findByText(/não está configurado para mostrar o estado do atualizador/)).toBeTruthy()
  await act(() => setPreferences({ user: null }))
  cleanup()

  fakeFetch({
    ...noBackups,
    'GET /api/workspaces/1/updates': { body: { configured: true, running_version: 'dev', status: null } },
  })
  render(<SettingsPage me={me} workspace={admin} area="server" tab="status" />)
  expect(await screen.findByText(/The updater hasn’t reported yet/)).toBeTruthy()
})

test('a release whose updater has written nothing is told its updater is too old to report', async () => {
  fakeFetch({
    ...noBackups,
    'GET /api/workspaces/1/updates': {
      body: { configured: true, running_version: 'v0.9.0', expects_status: true, status: null },
    },
  })
  render(<SettingsPage me={me} workspace={admin} area="server" tab="status" />)
  expect(await screen.findByText(/The updater on this host is too old to report/)).toBeTruthy()
  expect(screen.getByDisplayValue('taskto-update --publish-status')).toBeTruthy()
  expect(screen.queryByText(/The updater hasn’t reported yet/)).toBeNull()
})

test('the updater only gives words from a list: an unknown code or result is shown as a general one', async () => {
  fakeFetch({
    ...noBackups,
    'GET /api/workspaces/1/updates': {
      body: updates(
        {},
        { last_run: { finished: ago(1), result: 'surprise', from: 'v0.3.0', code: '/var/backups/taskto/x.tar.gz' } },
      ),
    },
  })
  render(<SettingsPage me={me} workspace={admin} area="server" tab="status" />)
  expect(await screen.findByText(/Unknown, /)).toBeTruthy()
  expect(screen.getByText(/Why: The updater gave no more specific reason/)).toBeTruthy()
  expect(screen.queryByText(/backups\/taskto/)).toBeNull()
})

test('an admin who doesn’t run the server doesn’t see updates or ask for them', async () => {
  const calls = fakeFetch({})
  render(<SettingsPage me={notOperator} workspace={admin} area="server" tab="status" />)
  await screen.findByRole('heading', { name: 'Profile', level: 1 })
  expect(screen.queryByRole('link', { name: 'Updates and backups' })).toBeNull()
  expect(screen.queryByRole('heading', { name: 'Updates' })).toBeNull()
  expect(calls.filter((c) => c.path === '/api/workspaces/1/updates')).toEqual([])
})

test('members don’t see updates, and don’t ask for them', async () => {
  const calls = fakeFetch({})
  render(<SettingsPage me={me} workspace={member} area="server" tab="status" />)
  await screen.findByRole('heading', { name: 'Profile', level: 1 })
  expect(screen.queryByRole('link', { name: 'Updates and backups' })).toBeNull()
  expect(screen.queryByRole('heading', { name: 'Updates' })).toBeNull()
  expect(calls.filter((c) => c.path === '/api/workspaces/1/updates')).toEqual([])
})

test('an admin of a workspace they made, who doesn’t run the server, doesn’t see backups or ask for them', async () => {
  const calls = fakeFetch({})
  render(<SettingsPage me={notOperator} workspace={admin} area="server" tab="status" />)
  await screen.findByRole('heading', { name: 'Profile', level: 1 })
  expect(screen.queryByRole('link', { name: 'Updates and backups' })).toBeNull()
  expect(screen.queryByRole('heading', { name: 'Backups' })).toBeNull()
  expect(asked(calls)).toEqual([])
})

const requestRoute = 'POST /api/workspaces/1/updates/request'

test('an operator confirms Update now, and the request carries nothing', async () => {
  const calls = fakeFetch({
    ...noBackups,
    'GET /api/workspaces/1/updates': { body: updates() },
    [requestRoute]: { status: 202, body: { requested_at: new Date().toISOString() } },
  })
  render(<SettingsPage me={me} workspace={admin} area="server" tab="status" />)
  fireEvent.click(await screen.findByRole('button', { name: 'Update now' }))
  expect(screen.getByText(/A backup is made first and kept on the host\./)).toBeTruthy()
  expect(calls.filter((c) => c.method === 'POST')).toEqual([])
  fireEvent.click(screen.getByRole('button', { name: 'Yes, update now' }))
  expect(await screen.findByText(/Update requested\. Waiting for the host to start it/)).toBeTruthy()
  const posts = calls.filter((c) => c.method === 'POST')
  expect(posts.length).toBe(1)
  expect(posts[0]?.path).toBe('/api/workspaces/1/updates/request')
  expect(posts[0]?.body).toEqual({})
  expect(screen.queryByRole('button', { name: 'Update now' })).toBeNull()
})

test('while an update runs the page says so, and the failed reads of its restart are not errors', async () => {
  let answer: { status?: number; body?: unknown } = {
    body: updates({}, { running: { since: ago(0.01), requested: true } }),
  }
  fakeFetch({ ...noBackups, 'GET /api/workspaces/1/updates': () => answer })
  render(<SettingsPage me={me} workspace={admin} area="server" tab="status" />)
  const updating = await screen.findByText(/Updating\. The server restarts during this/)
  const flight = updating.closest('.ui-notice')?.querySelector('.ui-plane')
  expect(flight).toBeTruthy()
  expect(screen.queryByRole('button', { name: 'Update now' })).toBeNull()
  answer = { status: 502, body: { error: 'bad gateway' } }
  await act(async () => {
    await new Promise((r) => setTimeout(r, 3300))
  })
  expect(await screen.findByText(/The server isn’t answering/)).toBeTruthy()
  expect(updating.isConnected).toBe(true)
  expect(updating.closest('.ui-notice')?.querySelector('.ui-plane')).toBe(flight)
  expect(screen.queryByRole('alert')).toBeNull()
  answer = {
    body: updates(
      { running_version: 'v0.4.0' },
      {
        recorded_version: 'v0.4.0',
        requests: { supported: true, last: { at: ago(0.2), finished: ago(0.01), result: 'updated' } },
      },
    ),
  }
})

test('the first status read after Update now may take longer than the polling interval', async () => {
  let reads = 0
  let finish!: (reply: { body: UpdateStatus }) => void
  const slow = new Promise<{ body: UpdateStatus }>((resolve) => {
    finish = resolve
  })
  fakeFetch({
    ...noBackups,
    'GET /api/workspaces/1/updates': () => {
      reads++
      return reads === 1 ? { body: updates() } : slow
    },
    [requestRoute]: { status: 202, body: { requested_at: new Date().toISOString() } },
  })
  render(<SettingsPage me={me} workspace={admin} area="server" tab="status" />)
  fireEvent.click(await screen.findByRole('button', { name: 'Update now' }))
  vi.useFakeTimers()
  await act(async () => {
    fireEvent.click(screen.getByRole('button', { name: 'Yes, update now' }))
  })
  expect(reads).toBe(2)
  await act(() => vi.advanceTimersByTimeAsync(4000))
  expect(reads).toBe(2)
  await act(async () => {
    const at = new Date().toISOString()
    finish({ body: updates({}, { requests: { supported: true, last: { at, finished: at, result: 'updated' } } }) })
  })
  expect(screen.getByText(/The update you asked for: Updated/)).toBeTruthy()
})

test('Update now’s refusals are said in words, with the way on for the host', async () => {
  fakeFetch({
    ...noBackups,
    'GET /api/workspaces/1/updates': {
      body: updates({ request: { available: false, reason: 'unsupported' } }),
    },
  })
  render(<SettingsPage me={me} workspace={admin} area="server" tab="status" />)
  expect(await screen.findByText(/The host’s updater cannot take an update request yet/)).toBeTruthy()
  expect(screen.queryByRole('button', { name: 'Update now' })).toBeNull()
  cleanup()

  fakeFetch({
    ...noBackups,
    'GET /api/workspaces/1/updates': {
      body: updates({ request: { available: false, reason: 'off' } }, { channel: 'off' }),
    },
  })
  render(<SettingsPage me={me} workspace={admin} area="server" tab="status" />)
  expect(await screen.findByText(/Update now is off while automatic updates are off/)).toBeTruthy()
  cleanup()

  fakeFetch({
    ...noBackups,
    'GET /api/workspaces/1/updates': { body: updates() },
    [requestRoute]: { status: 409, body: { error: 'running', code: 'update_running' } },
  })
  render(<SettingsPage me={me} workspace={admin} area="server" tab="status" />)
  fireEvent.click(await screen.findByRole('button', { name: 'Update now' }))
  fireEvent.click(screen.getByRole('button', { name: 'Yes, update now' }))
  expect((await screen.findByRole('alert')).textContent).toMatch(/An update is running now/)
})

test('an update a gate turned away says why, and points to the host', async () => {
  const at = ago(0.5)
  fakeFetch({
    ...noBackups,
    'GET /api/workspaces/1/updates': {
      body: updates({}, { requests: { supported: true, last: { at, finished: at, result: 'skipped', code: 'hold' } } }),
    },
    [requestRoute]: { status: 202, body: { requested_at: ago(1) } },
  })
  render(<SettingsPage me={me} workspace={admin} area="server" tab="status" />)
  fireEvent.click(await screen.findByRole('button', { name: 'Update now' }))
  fireEvent.click(screen.getByRole('button', { name: 'Yes, update now' }))
  expect(await screen.findByText(/The update you asked for: Nothing done\./)).toBeTruthy()
  expect(screen.getAllByText(/Why: Updates are on hold\./).length).toBeGreaterThanOrEqual(1)
  expect(screen.queryByDisplayValue('taskto-update --to VERSION')).toBeNull()
})

test('an admin who doesn’t run the server never sees Update now', async () => {
  fakeFetch({})
  render(<SettingsPage me={notOperator} workspace={admin} area="server" tab="status" />)
  await screen.findByRole('heading', { name: 'Profile', level: 1 })
  expect(screen.queryByRole('link', { name: 'Updates and backups' })).toBeNull()
  expect(screen.queryByRole('button', { name: 'Update now' })).toBeNull()
})

test('a request the host never took says so after a while, instead of waiting for ever', async () => {
  fakeFetch({
    ...noBackups,
    'GET /api/workspaces/1/updates': {
      body: updates({ request: { available: false, reason: 'pending', pending_since: ago(0.5) } }),
    },
  })
  render(<SettingsPage me={me} workspace={admin} area="server" tab="status" />)
  expect(await screen.findByText(/The host hasn’t started the update/)).toBeTruthy()
  expect(screen.queryByText(/Update requested\. Waiting/)).toBeNull()
  cleanup()

  fakeFetch({
    ...noBackups,
    'GET /api/workspaces/1/updates': {
      body: updates({ request: { available: false, reason: 'pending', pending_since: ago(0.01) } }),
    },
  })
  render(<SettingsPage me={me} workspace={admin} area="server" tab="status" />)
  expect(await screen.findByText(/Update requested\. Waiting/)).toBeTruthy()
  expect(screen.queryByText(/The host hasn’t started the update/)).toBeNull()
})

test('an update that waits shows its version, when it was published and its release notes, next to Update now', async () => {
  fakeFetch({
    ...noBackups,
    'GET /api/workspaces/1/updates': {
      body: updates(
        { notes_url: 'https://github.com/taskto-ai/taskto/releases/tag/v0.4.0' },
        {
          looked: ago(1),
          available: {
            version: 'v0.4.0',
            sha: 'a'.repeat(40),
            published: '2026-11-20T10:00:00Z',
            manual_upgrade: false,
          },
        },
      ),
    },
  })
  render(<SettingsPage me={me} workspace={admin} area="server" tab="status" />)
  const line = await screen.findByText(/^Update available:/)
  expect(line.closest('.ui-notice')?.querySelector('.ui-plane-landing')).toBeTruthy()
  expect(line.textContent).toMatch(/Update available: v0\.4\.0 \(published .*2026/)
  expect(screen.getByText('v0.4.0').tagName).toBe('CODE')
  const notes = screen.getByRole('link', { name: 'Release notes' })
  expect(notes.getAttribute('href')).toBe('https://github.com/taskto-ai/taskto/releases/tag/v0.4.0')
  expect(notes.getAttribute('rel')).toContain('noopener')
  expect(screen.queryByText('Needs a person')).toBeNull()
  expect(screen.getByRole('button', { name: 'Update now' })).toBeTruthy()
  expect(screen.getByText('Last checked for updates')).toBeTruthy()
  expect(screen.queryByText(/Up to date: nothing newer/)).toBeNull()
})

test('a release that needs a person is badged, with the command that installs it', async () => {
  fakeFetch({
    ...noBackups,
    'GET /api/workspaces/1/updates': {
      body: updates(
        { notes_url: 'https://github.com/taskto-ai/taskto/releases/tag/v0.4.0' },
        {
          looked: ago(1),
          needs_person: { kind: 'manual-upgrade', code: 'manual-upgrade' },
          available: { version: 'v0.4.0', published: '2026-11-20T10:00:00Z', manual_upgrade: true },
        },
      ),
    },
  })
  render(<SettingsPage me={me} workspace={admin} area="server" tab="status" />)
  const badge = await screen.findByText('Needs a person')
  expect(badge.closest('.ui-badge')).toBeTruthy()
  expect(screen.getByDisplayValue('taskto-update --to v0.4.0')).toBeTruthy()
  expect(screen.getByRole('link', { name: 'Release notes' })).toBeTruthy()
})

test('on the main channel a waiting commit is shown short, with what changed since the running one', async () => {
  const sha = '0123456789abcdef0123456789abcdef01234567'
  fakeFetch({
    ...noBackups,
    'GET /api/workspaces/1/updates': {
      body: updates(
        {
          running_version: 'f'.repeat(40),
          notes_url: `https://github.com/taskto-ai/taskto/compare/${'f'.repeat(40)}...${sha}`,
        },
        {
          channel: 'main',
          recorded_version: 'f'.repeat(40),
          looked: ago(1),
          available: { version: sha, sha, published: '2026-11-18T10:00:00Z', manual_upgrade: false },
        },
      ),
    },
  })
  render(<SettingsPage me={me} workspace={admin} area="server" tab="status" />)
  expect((await screen.findByText(/^Update available:/)).textContent).toMatch(
    /^Update available: 01234567 \(merged .*2026\)$/,
  )
  expect(screen.getByText('01234567').getAttribute('title')).toBe(sha)
  expect(screen.getByRole('link', { name: 'What changed' }).getAttribute('href')).toMatch(/\/compare\/f{40}\.\.\.0123/)
})

test('with nothing newer it says up to date, and an updater that never looked says nothing of it', async () => {
  fakeFetch({ ...noBackups, 'GET /api/workspaces/1/updates': { body: updates({}, { looked: ago(1) }) } })
  render(<SettingsPage me={me} workspace={admin} area="server" tab="status" />)
  expect(await screen.findByText(/No update found at the last check,/)).toBeTruthy()
  expect(screen.queryByText(/^Update available/)).toBeNull()
  cleanup()

  fakeFetch({ ...noBackups, 'GET /api/workspaces/1/updates': { body: updates({}, { looked: undefined }) } })
  render(<SettingsPage me={me} workspace={admin} area="server" tab="status" />)
  await screen.findByText(/no successful update check is recorded yet/)
  expect(screen.queryByText(/No update found at the last check/)).toBeNull()
  expect(screen.queryByText('Last checked for updates')).toBeNull()
})

test('operators see when the CLI worker lost its authority, with the command that hands it over to this server', async () => {
  const boot = 'ab'.repeat(16)
  const installation = 'cd'.repeat(16)
  fakeFetch({
    ...noUpdater,
    ...noBackups,
    'GET /api/workspaces/1/cli-worker': {
      body: { mode: 'container', reachable: true, authority_lost: true, other_installation: false, boot, installation },
    },
  })
  render(<SettingsPage me={me} workspace={admin} area="server" tab="status" />)
  expect(await screen.findByText(/The CLI worker lost its history of this server’s starts/)).toBeTruthy()
  expect(
    screen.getByDisplayValue(
      `taskto cli-worker trust-server -homes /homes -boot ${boot} -installation ${installation}`,
    ),
  ).toBeTruthy()
  cleanup()

  fakeFetch({
    ...noUpdater,
    ...noBackups,
    'GET /api/workspaces/1/cli-worker': {
      body: { mode: 'container', reachable: true, authority_lost: false, other_installation: false },
    },
  })
  render(<SettingsPage me={me} workspace={admin} area="server" tab="status" />)
  await screen.findByText(/No scheduled backup reported/)
  expect(screen.queryByText(/lost its history/)).toBeNull()
})

test('operators see when the CLI worker belongs to another installation, with the command that moves it to this one', async () => {
  const boot = 'ab'.repeat(16)
  const installation = 'cd'.repeat(16)
  fakeFetch({
    ...noUpdater,
    ...noBackups,
    'GET /api/workspaces/1/cli-worker': {
      body: { mode: 'container', reachable: true, authority_lost: false, other_installation: true, boot, installation },
    },
  })
  render(<SettingsPage me={me} workspace={admin} area="server" tab="status" />)
  expect(await screen.findByText(/belongs to another taskto.ai installation/)).toBeTruthy()
  expect(
    screen
      .getAllByRole('link', { name: 'install guide' })
      .some((link) => link.getAttribute('href')?.endsWith('/docs/install.md#one-installation-per-cli-worker')),
  ).toBe(true)
  expect(
    screen.getByDisplayValue(
      `taskto cli-worker trust-server -homes /homes -boot ${boot} -installation ${installation}`,
    ),
  ).toBeTruthy()
})

test('stale and failed reports do not claim a current check verdict', async () => {
  for (const report of [updates({ stale: true }), updates({}, { last_run: { finished: ago(1), result: 'failed' } })]) {
    fakeFetch({ ...noBackups, 'GET /api/workspaces/1/updates': { body: report } })
    render(<SettingsPage me={me} workspace={admin} area="server" tab="status" />)
    await screen.findByText(/Last checked for updates/)
    expect(screen.queryByText(/No update found at the last check/)).toBeNull()
    cleanup()
  }
})

test('an expired backup attempt has no reported result and can be refreshed', async () => {
  const calls = fakeFetch({
    ...noUpdater,
    'GET /api/workspaces/1/backup': {
      body: failing({
        health: 'late',
        last_attempt: ago(5),
        last_success: ago(30),
        last_error_at: ago(6),
        attempt_deadline: ago(3),
        reported_at: ago(5),
      }),
    },
  })
  render(<SettingsPage me={me} workspace={admin} area="server" tab="status" />)
  expect(await screen.findByText(/No result was reported/)).toBeTruthy()
  expect(screen.getByText(/Backup report:/)).toBeTruthy()
  fireEvent.click(screen.getByRole('button', { name: 'Check backup status again' }))
  await screen.findByText(/No result was reported/)
  expect(asked(calls).length).toBeGreaterThanOrEqual(2)
})

test('the last requested update is shown after a reload', async () => {
  const at = ago(1)
  fakeFetch({
    ...noBackups,
    'GET /api/workspaces/1/updates': {
      body: updates({}, { requests: { supported: true, last: { at, finished: at, result: 'skipped', code: 'hold' } } }),
    },
  })
  render(<SettingsPage me={me} workspace={admin} area="server" tab="status" />)
  expect(await screen.findByText(/Last requested update: Nothing done,/)).toBeTruthy()
  expect(screen.getByText(/Why: Updates are on hold/)).toBeTruthy()
})

test('the new status messages are translated in Portuguese', async () => {
  const at = ago(1)
  fakeFetch({
    'GET /api/workspaces/1/updates': {
      body: updates({}, { requests: { supported: true, last: { at, result: 'skipped' } } }),
    },
    'GET /api/workspaces/1/backup': {
      body: failing({ last_attempt: ago(5), last_error_at: ago(6), reported_at: ago(5), attempt_deadline: ago(3) }),
    },
  })
  await act(() => setPreferences({ user: 'pt-BR' }))
  render(<SettingsPage me={me} workspace={admin} area="server" tab="status" />)
  expect(await screen.findByText(/Nenhum resultado foi informado/)).toBeTruthy()
  expect(screen.getByText(/Última atualização solicitada:/)).toBeTruthy()
  await act(() => setPreferences({ user: null }))
})

test('the Update now dialog says what happens, and names no version it will install', async () => {
  const sha = '0123456789abcdef0123456789abcdef01234567'
  const calls = fakeFetch({
    ...noBackups,
    'GET /api/workspaces/1/updates': {
      body: updates({}, { looked: ago(1), available: { version: 'v0.4.0', sha, manual_upgrade: false } }),
    },
  })
  render(<SettingsPage me={me} workspace={admin} area="server" tab="status" />)
  fireEvent.click(await screen.findByRole('button', { name: 'Update now' }))
  expect(screen.getByText(/The host installs the newest version its updater finds when it runs/)).toBeTruthy()
  expect(screen.getByText(/nothing changes and the server doesn’t restart/)).toBeTruthy()
  expect(screen.getByText('A backup is made first and kept on the host.')).toBeTruthy()
  expect(
    screen.getByText(
      /Everyone is disconnected for a few minutes, and anything running \(agent replies, uploads\) stops/,
    ),
  ).toBeTruthy()
  expect(screen.getByText('The last check found v0.4.0; the host looks again when it runs.')).toBeTruthy()
  expect(screen.queryByText(/Install v0\.4\.0/)).toBeNull()
  expect(screen.queryByText(/its channel|nightly run\. Update now/)).toBeNull()
  expect(calls.filter((c) => c.method === 'POST')).toEqual([])
  cleanup()

  fakeFetch({ ...noBackups, 'GET /api/workspaces/1/updates': { body: updates() } })
  render(<SettingsPage me={me} workspace={admin} area="server" tab="status" />)
  fireEvent.click(await screen.findByRole('button', { name: 'Update now' }))
  expect(screen.getByText('A backup is made first and kept on the host.')).toBeTruthy()
  expect(screen.queryByText(/The last check found/)).toBeNull()
})

test('Update now is offered when a request can run, and hidden with its reason in every other state', async () => {
  fakeFetch({ ...noBackups, 'GET /api/workspaces/1/updates': { body: updates() } })
  render(<SettingsPage me={me} workspace={admin} area="server" tab="status" />)
  expect(await screen.findByRole('button', { name: 'Update now' })).toBeTruthy()
  expect(screen.queryByText(/Update now is off|cannot take an update request/)).toBeNull()
  cleanup()

  const states: Record<string, [UpdateStatus, RegExp]> = {
    'updates on hold': [
      updates({}, { hold: true }),
      /Update now is off while updates are on hold\. Remove the hold on the host first\./,
    ],
    'a stop that needs a person': [
      updates({}, { needs_person: { kind: 'blocked', code: 'stopped' } }),
      /Update now is off until the installation is put right on the host/,
    ],
    'a newer release that needs steps by hand': [
      updates(
        {},
        {
          needs_person: { kind: 'manual-upgrade', code: 'manual-upgrade' },
          available: { version: 'v0.4.0', manual_upgrade: true },
        },
      ),
      /Update now can’t install a release that needs steps by hand/,
    ],
    'the channel off': [
      updates({ request: { available: false, reason: 'off' } }, { channel: 'off' }),
      /Update now is off while automatic updates are off/,
    ],
    'an updater that stopped reporting': [
      updates({ stale: true, request: { available: false, reason: 'stale' } }),
      /Update now is off while the updater isn’t reporting\./,
    ],
    'a stale status from a server that still calls it available': [
      updates({ stale: true }),
      /Update now is off while the updater isn’t reporting\./,
    ],
    'a host that cannot take a request': [
      updates({ request: { available: false, reason: 'unsupported' } }),
      /The host’s updater cannot take an update request yet/,
    ],
  }
  for (const [name, [body, text]] of Object.entries(states)) {
    const calls = fakeFetch({ ...noBackups, 'GET /api/workspaces/1/updates': { body } })
    render(<SettingsPage me={me} workspace={admin} area="server" tab="status" />)
    expect(await screen.findByText(text), name).toBeTruthy()
    expect(screen.queryByRole('button', { name: 'Update now' }), name).toBeNull()
    expect(
      calls.filter((c) => c.method === 'POST'),
      name,
    ).toEqual([])
    cleanup()
  }
})

test('Update now is offered whenever the server says a request can run, even beside a manual-steps marker from an earlier release check', async () => {
  const sha = 'b'.repeat(40)
  fakeFetch({
    ...noBackups,
    'GET /api/workspaces/1/updates': {
      body: updates(
        { request: { available: true } },
        {
          channel: 'main',
          needs_person: { kind: 'manual-upgrade', code: 'manual-upgrade' },
          available: { version: sha, sha, published: '2026-11-18T10:00:00Z', manual_upgrade: false },
        },
      ),
    },
  })
  render(<SettingsPage me={me} workspace={admin} area="server" tab="status" />)
  expect(await screen.findByRole('button', { name: 'Update now' })).toBeTruthy()
  expect(screen.queryByText(/Update now can’t install a release that needs steps by hand/)).toBeNull()
})

test('a status that stopped reporting is not blamed on the host’s setup', async () => {
  fakeFetch({
    ...noBackups,
    'GET /api/workspaces/1/updates': { body: updates({ stale: true, request: { available: false, reason: 'stale' } }) },
  })
  render(<SettingsPage me={me} workspace={admin} area="server" tab="status" />)
  expect(await screen.findByText(/Update now is off while the updater isn’t reporting/)).toBeTruthy()
  expect(screen.getByText(/The updater hasn’t reported for days/)).toBeTruthy()
  expect(screen.queryByText(/cannot take an update request yet/)).toBeNull()
  expect(screen.queryByRole('link', { name: 'Set up Update now' })).toBeNull()
})

test('Update now answers a status that went quiet in words, and the page can be read again', async () => {
  fakeFetch({
    ...noBackups,
    'GET /api/workspaces/1/updates': { body: updates() },
    [requestRoute]: { status: 409, body: { error: 'stale', code: 'update_status_stale' } },
  })
  render(<SettingsPage me={me} workspace={admin} area="server" tab="status" />)
  fireEvent.click(await screen.findByRole('button', { name: 'Update now' }))
  fireEvent.click(screen.getByRole('button', { name: 'Yes, update now' }))
  expect((await screen.findByRole('alert')).textContent).toMatch(
    /The updater hasn’t reported for days, so Update now is off/,
  )
})

test('the facts show a version on record, the last run and the last report only when they say something', async () => {
  fakeFetch({ ...noBackups, 'GET /api/workspaces/1/updates': { body: updates() } })
  render(<SettingsPage me={me} workspace={admin} area="server" tab="status" />)
  await screen.findByText('Running version')
  expect(screen.getByText('Updates', { selector: 'dt' })).toBeTruthy()
  expect(screen.getByText(/Releases only/)).toBeTruthy()
  expect(screen.getByText('Set on the host with TASKTO_UPDATE_CHANNEL.')).toBeTruthy()
  expect(screen.getByText('Last update')).toBeTruthy()
  expect(screen.getByText('Last run')).toBeTruthy()
  expect(screen.queryByText('Version on record')).toBeNull()
  expect(screen.queryByText('Last report from the updater')).toBeNull()
  cleanup()

  const change = { at: ago(5), finished: ago(4.9), result: 'updated', from: 'v0.2.0', to: 'v0.3.0' }
  fakeFetch({
    ...noBackups,
    'GET /api/workspaces/1/updates': { body: updates({}, { last_run: change, last_change: change }) },
  })
  render(<SettingsPage me={me} workspace={admin} area="server" tab="status" />)
  await screen.findByText('Last update')
  expect(screen.queryByText('Last run')).toBeNull()
  cleanup()

  fakeFetch({
    ...noBackups,
    'GET /api/workspaces/1/updates': { body: updates({ running_version: 'v0.3.1' }) },
  })
  render(<SettingsPage me={me} workspace={admin} area="server" tab="status" />)
  expect(await screen.findByText('Version on record')).toBeTruthy()
  cleanup()

  fakeFetch({ ...noBackups, 'GET /api/workspaces/1/updates': { body: updates({ stale: true }) } })
  render(<SettingsPage me={me} workspace={admin} area="server" tab="status" />)
  expect(await screen.findByText('Last report from the updater')).toBeTruthy()
})

test('a backup failure is said in words, the tool message is behind Show details, and the restore guide is linked', async () => {
  fakeFetch({ ...noUpdater, 'GET /api/workspaces/1/backup': { body: failing() } })
  render(<SettingsPage me={me} workspace={admin} area="server" tab="status" />)
  const summary = await screen.findByText('Show details')
  const details = summary.closest('details')
  expect(details?.open).toBe(false)
  expect(within(details as HTMLElement).getByText(/connection refused/).tagName).toBe('CODE')
  expect(screen.getByText('Last failure')).toBeTruthy()
  expect(screen.queryByText('Last error')).toBeNull()
  expect(screen.getByText('Latest backup id (for restoring)')).toBeTruthy()
  expect(screen.getByText(/Backups are sent to the backup host you set up/)).toBeTruthy()
  expect(screen.getByRole('link', { name: 'restore guide' }).getAttribute('href')).toMatch(/docs\/install\.md#restore$/)
})

test('the new update and backup wording is translated in Portuguese', async () => {
  fakeFetch({
    'GET /api/workspaces/1/updates': { body: updates({}, { hold: true }) },
    'GET /api/workspaces/1/backup': { body: failing() },
  })
  await act(() => setPreferences({ user: 'pt-BR' }))
  render(<SettingsPage me={me} workspace={admin} area="server" tab="status" />)
  expect(
    await screen.findByText(/Atualizar agora fica desativado enquanto as atualizações estiverem em espera/),
  ).toBeTruthy()
  expect(await screen.findByText('Mostrar detalhes')).toBeTruthy()
  expect(screen.getByText('Id do backup mais recente (para restaurar)')).toBeTruthy()
  expect(screen.getByRole('link', { name: 'guia de restauração' })).toBeTruthy()
  await act(() => setPreferences({ user: null }))
})

test('refresh reads the three server reports and preserves the operator’s disclosure choices', async () => {
  const sha = 'abcdef01'.repeat(5)
  const calls = fakeFetch({
    'GET /api/workspaces/1/updates': {
      body: updates(
        { running_version: sha },
        { recorded_version: sha, requests: { supported: true, last: { at: ago(3), result: 'updated' } } },
      ),
    },
    'GET /api/workspaces/1/backup': {
      body: { health: 'ok', reported_at: ago(2), last_success: ago(2), next_attempt: ago(-22), at: '03:15' },
    },
    'GET /api/workspaces/1/cli-worker': { body: { mode: 'container' } },
  })
  render(<SettingsPage me={me} workspace={admin} area="server" tab="status" />)
  const software = (await screen.findByText('Software is up to date')).closest('details')
  const backup = screen.getByText('Backup succeeded').closest('details')
  expect(software?.open).toBe(false)
  expect(backup?.open).toBe(false)
  expect(screen.getByText('Retention and recovery').closest('details')?.open).toBe(false)
  expect(screen.getByText(sha).closest('details')).toBe(software)
  expect(screen.getByText(/Last requested update: Updated/).closest('details')).toBe(software)
  expect(screen.getByText(/Next backup on/).closest('summary')).toBeTruthy()
  expect(screen.getByText(/Backup report:/).closest('summary')).toBeTruthy()
  fireEvent.click(screen.getByText('Backup succeeded'))
  fireEvent.click(screen.getByRole('button', { name: 'Refresh' }))
  await waitFor(() => expect(asked(calls)).toHaveLength(2))
  for (const path of ['updates', 'cli-worker']) expect(calls.filter((c) => c.path.endsWith(`/${path}`))).toHaveLength(2)
  expect(calls.every((c) => c.method === 'GET')).toBe(true)
  expect(backup?.open).toBe(true)
  expect(software?.open).toBe(false)
})

test('overlapping host warnings, failure reasons and recovery actions stay outside routine details', async () => {
  fakeFetch({
    'GET /api/workspaces/1/updates': {
      body: updates(
        { stale: true, running_version: 'v0.3.1' },
        {
          hold: true,
          last_run: { result: 'failed', code: 'disk', at: ago(80) },
          needs_person: { kind: 'blocked', code: 'version-mismatch' },
          available: { version: 'v0.4.0', manual_upgrade: true },
        },
      ),
    },
    'GET /api/workspaces/1/backup': {
      body: failing({ health: 'late', reported_at: ago(60), next_attempt: ago(35), due_by: ago(30) }),
    },
  })
  render(<SettingsPage me={me} workspace={admin} area="server" tab="status" />)
  await screen.findByText(/The updater hasn’t reported for days/)
  for (const text of [
    /The updater hasn’t reported for days/,
    /Updates are on hold while/,
    /An update needs a person/,
    /This is not the version/,
    /Why: There wasn’t enough free disk/,
    /Update available:/,
    /A scheduled backup was missed/,
    /The backup report is out of date/,
    'Last failure',
    'restore guide',
  ]) {
    expect(screen.getByText(text).closest('details')).toBeNull()
  }
  expect(screen.getByDisplayValue('taskto-update --to v0.4.0').closest('details')).toBeNull()
  expect(screen.queryByText(/Next backup on/)).toBeNull()
  expect(screen.queryByText('Software is up to date')).toBeNull()
  expect(screen.queryByText('Backup succeeded')).toBeNull()
})

test('a pending attempt loses its in-progress message at its deadline even with the details closed', async () => {
  vi.useFakeTimers()
  fakeFetch({
    ...noUpdater,
    'GET /api/workspaces/1/backup': {
      body: {
        health: 'ok',
        reported_at: ago(1),
        last_attempt: ago(1),
        last_success: ago(25),
        attempt_deadline: ago(-1),
        next_attempt: ago(1),
      },
    },
  })
  await act(async () => {
    render(<SettingsPage me={me} workspace={admin} area="server" tab="status" />)
  })
  expect(screen.getByText(/A result has not been reported yet/).closest('details')).toBeNull()
  expect(screen.queryByText('Backup succeeded')).toBeNull()
  await act(() => vi.advanceTimersByTimeAsync(hour + 1))
  expect(screen.getByText(/No result was reported/).closest('details')).toBeNull()
  expect(screen.queryByText(/A result has not been reported yet/)).toBeNull()
})

test('an unreachable CLI worker needs attention without suggesting a handover', async () => {
  fakeFetch({
    ...noUpdater,
    ...noBackups,
    'GET /api/workspaces/1/cli-worker': { body: { mode: 'container', reachable: false } },
  })
  render(<SettingsPage me={me} workspace={admin} area="server" tab="status" />)
  expect((await screen.findByText(/CLI worker status is unavailable/)).closest('details')).toBeNull()
  expect(screen.queryByDisplayValue(/trust-server/)).toBeNull()
})

test('operators mark and clear their host checklist independently of workspace setup', async () => {
  let done: string[] = []
  const path = '/api/workspaces/1/host-checklist'
  const calls = fakeFetch({
    ...noUpdater,
    ...noBackups,
    [`GET ${path}`]: () => ({ body: { done } }),
    [`PUT ${path}/ssh`]: () => {
      done = ['ssh']
      return { status: 204 }
    },
    [`DELETE ${path}/ssh`]: () => {
      done = []
      return { status: 204 }
    },
  })
  render(<SettingsPage me={me} workspace={admin} area="server" tab="status" />)
  fireEvent.click(await screen.findByText('Host setup'))
  const box = await screen.findByRole<HTMLInputElement>('checkbox', { name: /second SSH session/ })
  expect(screen.getAllByRole('checkbox')).toHaveLength(5)
  box.focus()
  fireEvent.click(box)
  expect(box.disabled).toBe(false)
  await screen.findByText('1 of 5 complete')
  expect(box.checked).toBe(true)
  expect(document.activeElement).toBe(box)
  fireEvent.click(box)
  expect(box.disabled).toBe(false)
  await screen.findByText('0 of 5 complete')
  expect(box.checked).toBe(false)
  expect(document.activeElement).toBe(box)
  expect(calls.filter((c) => c.method !== 'GET').map((c) => c.path)).toEqual([`${path}/ssh`, `${path}/ssh`])
  cleanup()
  calls.length = 0
  render(<SettingsPage me={notOperator} workspace={admin} area="server" tab="status" />)
  expect(screen.queryByText('Host setup')).toBeNull()
  expect(calls.some((c) => c.path === path)).toBe(false)
})
