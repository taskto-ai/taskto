// @vitest-environment jsdom

import { readFileSync } from 'node:fs'
import { resolve } from 'node:path'
import { cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { afterEach, expect, test, vi } from 'vitest'
import type { Me, ServerSetting, Workspace } from '../api'
import { setPreferences } from '../i18n'
import { rememberLogin } from '../offline/pendingSignOut'
import { fakeFetch } from '../test/fakes'
import { readLocale } from '../test/locales'
import { ServerTab } from './ServerTab'
import { SettingsPage } from './SettingsPage'
import { blankWord, SETTING_GROUPS, SETTING_NAMES } from './serverSettings'

const me: Me = {
  user: { id: 1, email: 'owner@example.com', name: 'Owner' },
  workspaces: [],
  can_create_workspace: false,
  has_password: true,
  password_login: true,
  is_operator: true,
}
const admin: Workspace = { id: 1, name: 'Home', role: 'admin' }
const member: Workspace = { id: 1, name: 'Home', role: 'member' }
const route = 'GET /api/workspaces/1/server-settings'

afterEach(() => {
  cleanup()
  window.localStorage.clear()
  vi.unstubAllGlobals()
})

const setting = (over: Partial<ServerSetting> = {}): ServerSetting => ({
  name: 'smtp_host',
  group: 'email',
  value: '',
  source: 'default',
  secret: false,
  editable: false,
  restart_required: true,
  pending_restart: false,
  saved_ignored: false,
  guarded: false,
  ...over,
})

const rowOf = (name: string) => {
  const row = screen.getByText(name, { selector: 'code' }).closest('li')
  if (!row) throw new Error(`no row for ${name}`)
  return row
}
const shownValue = (name: string) => rowOf(name).querySelector('.server-setting-value')?.textContent

test('only an operator who is an admin sees the server area, in the navigation and in the picker', async () => {
  fakeFetch({})
  const seen = (workspace: Workspace, who: Me) => {
    const { unmount } = render(<SettingsPage me={who} workspace={workspace} area="server" />)
    const link = screen.queryByRole('link', { name: 'Address and email' })
    const option = screen.queryByRole('option', { name: 'Address and email' })
    unmount()
    return [link !== null, option !== null]
  }
  expect(seen(admin, me)).toEqual([true, true])
  expect(seen(admin, { ...me, is_operator: false })).toEqual([false, false])
  expect(seen(member, me)).toEqual([false, false])
})

test('someone who is not an operator who opens the address sends no request for the settings', async () => {
  const calls = fakeFetch({})
  render(<SettingsPage me={{ ...me, is_operator: false }} workspace={admin} area="server" tab="email" />)
  await screen.findByRole('heading', { level: 1 })
  expect(screen.queryByRole('heading', { name: 'Address and email' })).toBeNull()
  expect(calls.filter((c) => c.path.includes('server-settings'))).toEqual([])
})

test('an operator on the old server tab address lands on the Email page, reads the list once and writes nothing', async () => {
  const calls = fakeFetch({ [route]: { body: { settings: [setting()] } } })
  window.history.replaceState(null, '', '/w/1/settings/server')
  render(<SettingsPage me={me} workspace={admin} tab="server" />)
  await screen.findByRole('heading', { name: 'Address and email', level: 1 })
  await waitFor(() => expect(window.location.pathname).toBe('/w/1/server/email'))
  await screen.findByText('SMTP server')
  expect(calls.filter((c) => c.path.includes('server-settings')).map((c) => c.method)).toEqual(['GET'])
  expect(calls.filter((c) => c.method !== 'GET')).toEqual([])
})

test.each([
  ['limits', 'retention', 'Storage and retention'],
  ['host', 'setup', 'Installation'],
  ['server', 'email', 'Address and email'],
])('the old server address %s opens the %s page and rewrites the address', async (old, now, heading) => {
  fakeFetch({ [route]: { body: { settings: [setting()] } } })
  window.history.replaceState(null, '', `/w/1/server/${old}`)
  render(<SettingsPage me={me} workspace={admin} area="server" tab={old} />)
  await screen.findByRole('heading', { name: heading, level: 1 })
  await waitFor(() => expect(window.location.pathname).toBe(`/w/1/server/${now}`))
})

test.each([
  ['email', 'Address and email', /mail server it sends email through/],
  ['signin', 'Accounts and sign-in', /how long a deleted account is kept/],
  ['retention', 'Storage and retention', /how long deleted and logged records are kept/],
  ['network', 'Network access', /Which addresses the server may call out to/],
  ['agents', 'AI and voice', /paired computers/],
  ['speech', 'Voice', /speech-to-text and spoken-reply models/],
  ['setup', 'Installation', /They change only where the server is started/],
])('the server tab %s is the page %s, with its own intro', async (tab, heading, intro) => {
  fakeFetch({ [route]: { body: { settings: [setting()] } } })
  window.history.replaceState(null, '', `/w/1/server/${tab}`)
  render(<SettingsPage me={me} workspace={admin} area="server" tab={tab} />)
  await screen.findByRole('heading', { name: heading, level: 1 })
  expect(await screen.findByText(intro)).toBeTruthy()
  expect(window.location.pathname).toBe(`/w/1/server/${tab}`)
})

test('a refusal is a plain notice, not the raw error, and the heading stays', async () => {
  fakeFetch({ [route]: { status: 403, body: { error: 'operators only', code: 'operator_only' } } })
  render(<ServerTab workspace={1} groups={SETTING_GROUPS} />)
  expect(await screen.findByText('Only the server’s operators can see these settings.')).toBeTruthy()
  expect(screen.queryByRole('alert')).toBeNull()
  expect(screen.queryByText(/operators only/)).toBeNull()
})

test('another failure is shown as an error', async () => {
  fakeFetch({ [route]: { status: 500, body: { error: 'the server broke' } } })
  render(<ServerTab workspace={1} groups={SETTING_GROUPS} />)
  expect((await screen.findByRole('alert')).textContent).toContain('Something unexpected happened (error 500)')
})

test('every setting is listed once under its group, in the order the API gave, and an unknown group lands under Installation', async () => {
  fakeFetch({
    [route]: {
      body: {
        settings: [
          setting({ name: 'public_url', group: 'email', value: 'https://tasks.example.com' }),
          setting({ name: 'smtp_host', group: 'email', value: 'mail.example.com' }),
          setting({ name: 'workspace_creation', group: 'signin', value: 'admins' }),
          setting({ name: 'audit_retention', group: 'retention', value: '365' }),
          setting({ name: 'trusted_proxies', group: 'network' }),
          setting({ name: 'agent_entry', group: 'agents' }),
          setting({ name: 'dictation_local', group: 'speech' }),
          setting({ name: 'data_dir', group: 'setup', value: '/data' }),
          setting({ name: 'addons_dir', group: 'somewhere-new', value: '/data/addons' }),
        ],
      },
    },
  })
  render(<ServerTab workspace={1} groups={SETTING_GROUPS} />)
  await screen.findByText('Public address')
  expect(screen.getAllByRole('heading', { level: 2 }).map((h) => h.textContent)).toEqual([
    'Address and email',
    'Accounts and sign-in',
    'Sign-in providers',
    'Storage and retention',
    'Network access',
    'Agents and tools',
    'Voice',
    'Installation',
  ])
  const rows = (heading: string) => {
    const section = screen.getByRole('heading', { name: heading }).closest('section') as HTMLElement
    return within(section)
      .getAllByRole('listitem')
      .map((li) => li.querySelector('.server-setting-key')?.textContent)
  }
  expect(rows('Address and email')).toEqual(['public_url', 'smtp_host'])
  expect(rows('Accounts and sign-in')).toEqual(['workspace_creation'])
  expect(rows('Storage and retention')).toEqual(['audit_retention'])
  expect(rows('Network access')).toEqual(['trusted_proxies'])
  expect(rows('Agents and tools')).toEqual(['agent_entry'])
  expect(rows('Voice')).toEqual(['dictation_local'])
  expect(rows('Installation')).toEqual(['data_dir', 'addons_dir'])
  expect(screen.getAllByRole('listitem')).toHaveLength(9)
})

test('a secret shows only set or not set, and never any other text it was given', async () => {
  const canary = ['hunter', 2, 'canary'].join('')
  fakeFetch({
    [route]: {
      body: {
        settings: [
          setting({ name: 'smtp_password', secret: true, value: 'set' }),
          setting({ name: 'app_gallery_key', secret: true, value: canary }),
          setting({ name: 'smtp_username', secret: true, value: 'not set' }),
        ],
      },
    },
  })
  render(<ServerTab workspace={1} groups={SETTING_GROUPS} />)
  await screen.findByText('SMTP password')
  expect(shownValue('smtp_password')).toBe('Set')
  expect(shownValue('app_gallery_key')).toBe('Not set')
  expect(shownValue('smtp_username')).toBe('Not set')
  expect(document.body.textContent).not.toContain(canary)
})

const goTestFile = resolve(__dirname, '../../../internal/serversettings/defaults_test.go')

const noFixedValue = (() => {
  const match = /noFixedValue := strings\.Fields\(`([^`]*)`\)/.exec(readFileSync(goTestFile, 'utf8'))
  if (!match) throw new Error('the server’s list of settings with no fixed value moved')
  return match[1].split(/\s+/).filter(Boolean)
})()

const WORDS: Record<string, string> = {
  storage_quota_workspace: 'Unlimited',
  storage_quota_user: 'Unlimited',
  agent_entry: 'Detected automatically',
  browser_chromium: 'Detected automatically',
  cli_proxy_listen: 'Detected automatically',
  cli_proxy_url: 'Detected automatically',
  sso_providers: 'Off',
  smtp_host: 'Off',
  managed_oauth_url: 'Off',
  app_gallery_url: 'Off',
  trusted_proxies: 'None (the server trusts no proxy)',
  config: 'None',
  sign_in_hosts: 'None',
  public_url: 'Not set',
  smtp_from: 'Not set',
  smtp_username: 'Not set',
  smtp_password_file: 'Not set',
  app_gallery_key: 'Not set',
  agent_providers: 'Not set',
  local_terminal_folders: 'Not set',
  cli_worker_socket: 'Not set',
  update_status_dir: 'Not set',
  update_request_dir: 'Not set',
  capacity_report_dir: 'Not set',
  restore_drill_dir: 'Not set',
  removals_log_dir: 'Not set',
}

test('every setting the server says has no fixed value has its own word, never an empty cell', async () => {
  expect(noFixedValue.length).toBeGreaterThan(20)
  expect(noFixedValue.filter((name) => !(name in WORDS))).toEqual([])
  expect(Object.keys(WORDS).filter((name) => !noFixedValue.includes(name))).toEqual([])
  fakeFetch({
    [route]: { body: { settings: noFixedValue.map((name) => setting({ name, group: 'setup' })) } },
  })
  render(<ServerTab workspace={1} groups={SETTING_GROUPS} />)
  await screen.findByText('Config file')
  for (const name of noFixedValue) {
    expect(shownValue(name), name).toBe(WORDS[name])
  }
})

test('a blank value of a setting the web app has no word for reads as not set', () => {
  expect(blankWord('a_setting_of_a_later_release')).toBe('notSet')
})

test('a value that is not blank is shown as it is, whatever the setting', async () => {
  fakeFetch({
    [route]: {
      body: {
        settings: [
          setting({ name: 'storage_quota_user', group: 'retention', value: '10GiB' }),
          setting({ name: 'agent_entry', group: 'setup', value: '/opt/agent/main.js' }),
          setting({ name: 'smtp_host', value: 'mail.example.com' }),
        ],
      },
    },
  })
  render(<ServerTab workspace={1} groups={SETTING_GROUPS} />)
  await screen.findByText('Agent runtime entry point')
  expect(shownValue('agent_entry')).toBe('/opt/agent/main.js')
  expect(shownValue('smtp_host')).toBe('mail.example.com')
  expect(shownValue('storage_quota_user')).not.toMatch(/Unlimited/)
})

test('sizes, days and switches are formatted, and what is saved stays in the info panel', async () => {
  fakeFetch({
    [route]: {
      body: {
        settings: [
          setting({ name: 'kb_large_file_size', group: 'retention', value: '50MiB' }),
          setting({ name: 'kb_max_file_size', group: 'retention', value: 'a lot' }),
          setting({ name: 'audit_retention', group: 'retention', value: '365' }),
          setting({ name: 'app_deleted_retention', group: 'retention', value: 'off' }),
          setting({ name: 'account_deletion_days', group: 'retention', value: '1' }),
          setting({ name: 'disable_password_login', group: 'signin', value: 'true' }),
          setting({ name: 'paired_computers', group: 'network', value: 'false' }),
        ],
      },
    },
  })
  render(<ServerTab workspace={1} groups={SETTING_GROUPS} />)
  await screen.findByText('Audit log retention')
  expect(shownValue('kb_large_file_size')).toBe('50 MiB')
  expect(shownValue('kb_max_file_size')).toBe('a lot')
  expect(shownValue('audit_retention')).toBe('365 days')
  expect(shownValue('account_deletion_days')).toBe('1 day')
  expect(shownValue('app_deleted_retention')).toBe('Kept for ever')
  expect(shownValue('disable_password_login')).toBe('Off')
  expect(shownValue('paired_computers')).toBe('Off')
})

const closedText = (name: string) => {
  const copy = rowOf(name).cloneNode(true) as HTMLElement
  for (const d of copy.querySelectorAll('.ui-info-tip-panel, [role="tooltip"]')) d.remove()
  return copy.textContent ?? ''
}
const detailsOf = (name: string) => {
  const d = rowOf(name).querySelector('.ui-info-tip-panel')
  if (!d) throw new Error(`no info panel for ${name}`)
  return d
}

test('a closed row keeps the key, the source and the host facts behind its info button', async () => {
  fakeFetch({
    [route]: {
      body: {
        settings: [
          setting({
            name: 'smtp_host',
            value: 'mail.example.com',
            source: 'host',
            host_source: 'flag',
            flag: 'smtp-host',
          }),
          setting({
            name: 'smtp_port',
            value: '587',
            source: 'host',
            host_source: 'env',
            env: 'TASKTO_SMTP_PORT',
            flag: 'smtp-port',
          }),
          setting({ name: 'smtp_from', value: 'a@example.com', source: 'host', host_source: 'file' }),
          setting({ name: 'public_url', source: 'default', restart_required: false }),
        ],
      },
    },
  })
  render(<ServerTab workspace={1} groups={SETTING_GROUPS} />)
  await screen.findByText('SMTP server')
  for (const name of ['smtp_host', 'smtp_port', 'smtp_from', 'public_url']) {
    expect(detailsOf(name).hasAttribute('data-open')).toBe(false)
    const closed = closedText(name)
    expect(closed).not.toContain(name)
    expect(closed).not.toContain('Can’t be changed here')
    expect(closed).not.toContain('Takes effect after a restart')
    expect(closed).not.toContain('Set on the host')
  }
  expect(detailsOf('smtp_host').textContent).toContain('Set on the host with -smtp-host')
  expect(detailsOf('smtp_host').textContent).not.toContain('Environment variable')
  expect(detailsOf('smtp_port').textContent).toContain('TASKTO_SMTP_PORT')
  expect(detailsOf('smtp_port').textContent).toContain('-smtp-port')
  expect(detailsOf('smtp_port').textContent).toContain(
    'Change it where the server is started: set TASKTO_SMTP_PORT or -smtp-port',
  )
  expect(detailsOf('smtp_from').textContent).toContain('Set on the host in the config file as smtp_from')
  expect(detailsOf('public_url').textContent).toContain('Setting namepublic_url')
  expect(detailsOf('public_url').textContent).not.toContain('Change it where the server is started')
  expect(within(rowOf('smtp_host')).queryByRole('button', { name: /^Edit / })).toBeNull()
})

test('the environment variable the API supplies can be copied from the info panel', async () => {
  const writeText = vi.fn(() => Promise.resolve())
  vi.stubGlobal('navigator', { ...navigator, clipboard: { writeText } })
  fakeFetch({
    [route]: {
      body: {
        settings: [
          setting({ name: 'smtp_port', source: 'host', host_source: 'env', env: 'TASKTO_SMTP_PORT', value: '587' }),
        ],
      },
    },
  })
  render(<ServerTab workspace={1} groups={SETTING_GROUPS} />)
  await screen.findByText('SMTP port')
  fireEvent.click(within(rowOf('smtp_port')).getByRole('button', { name: 'About SMTP port' }))
  fireEvent.click(within(rowOf('smtp_port')).getByRole('button', { name: 'Copy TASKTO_SMTP_PORT' }))
  await waitFor(() => expect(writeText).toHaveBeenCalledWith('TASKTO_SMTP_PORT'))
})

test('the flag in the info panel copies exactly what it shows', async () => {
  const writeText = vi.fn(() => Promise.resolve())
  vi.stubGlobal('navigator', { ...navigator, clipboard: { writeText } })
  fakeFetch({
    [route]: {
      body: {
        settings: [
          setting({
            name: 'smtp_port',
            source: 'host',
            host_source: 'flag',
            flag: 'smtp-port',
            env: 'TASKTO_SMTP_PORT',
            value: '587',
          }),
        ],
      },
    },
  })
  render(<ServerTab workspace={1} groups={SETTING_GROUPS} />)
  await screen.findByText('SMTP port')
  fireEvent.click(within(rowOf('smtp_port')).getByRole('button', { name: 'About SMTP port' }))
  fireEvent.click(within(rowOf('smtp_port')).getByRole('button', { name: 'Copy -smtp-port' }))
  await waitFor(() => expect(writeText).toHaveBeenCalledWith('-smtp-port'))
})

const marksIn = (name: string) =>
  within(rowOf(name))
    .queryAllByRole('img')
    .map((mark) => mark.getAttribute('aria-label'))

const whenIn = (name: string) => rowOf(name).querySelector('.server-setting-when')?.textContent ?? null

test('a row shows its name, its value and its action, and keeps the explanation behind its info button', async () => {
  fakeFetch({
    [route]: {
      body: {
        settings: [
          setting({ name: 'smtp_username', value: 'robot', source: 'screen', editable: true, pending_restart: true }),
          setting({ name: 'smtp_host', value: 'mail.example.com', default: '', editable: true }),
        ],
      },
    },
  })
  render(<ServerTab workspace={1} groups={SETTING_GROUPS} />)
  await screen.findByText('SMTP user')
  const title = rowOf('smtp_username').querySelector('.server-setting-title')
  expect(title?.textContent).toContain('SMTP user')
  expect(title?.textContent).toContain('A saved change waits for a restart')
  expect(closedText('smtp_host')).toBe('SMTP servermail.example.comEdit')
  const info = within(rowOf('smtp_host')).getByRole('button', { name: 'About SMTP server' })
  expect(info.getAttribute('aria-expanded')).toBe('false')
  fireEvent.click(info)
  expect(info.getAttribute('aria-expanded')).toBe('true')
  const about = within(rowOf('smtp_host')).getByRole('region', { name: 'About SMTP server' })
  expect(about.textContent).toContain('DefaultOff')
  expect(about.textContent).toContain('A change needs a restart')
})

const HOST = 'Fixed where the server is started'

test.each([
  [true, false, null],
  [true, true, 'Needs a restart'],
  [false, false, null],
  [false, true, null],
])('editable %s and restart_required %s say %j under the name', async (editable, restart_required, when) => {
  fakeFetch({ [route]: { body: { settings: [setting({ editable, restart_required })] } } })
  render(<ServerTab workspace={1} groups={SETTING_GROUPS} />)
  await screen.findByText('SMTP server')
  expect(whenIn('smtp_host')).toBe(when)
  expect(marksIn('smtp_host')).toEqual([])
  expect(within(rowOf('smtp_host')).queryAllByRole('button', { name: /^Edit / })).toHaveLength(editable ? 1 : 0)
  expect(within(rowOf('smtp_host')).queryByText('A saved change waits for a restart')).toBeNull()
})

test('beside rows that can be edited, a fixed row has a lock where they have Edit', async () => {
  fakeFetch({
    [route]: {
      body: {
        settings: [setting({ name: 'smtp_host', editable: true }), setting({ name: 'smtp_port', editable: false })],
      },
    },
  })
  render(<ServerTab workspace={1} groups={SETTING_GROUPS} />)
  await screen.findByText('SMTP port')
  expect(marksIn('smtp_host')).toEqual([])
  expect(marksIn('smtp_port')).toEqual([HOST])
})

const names = ['smtp_host', 'smtp_port', 'smtp_username', 'smtp_from']
const ALL = /^A change here takes effect after the server restarts/
const MOST = /^Most changes here take effect after the server restarts/

test.each([
  [4, [null, null, null, null], ALL],
  [3, [null, null, null, 'Applies at once'], MOST],
  [2, ['Needs a restart', 'Needs a restart', null, null], null],
])('with %i of four settings that need a restart, it is said once or on the few rows', async (count, rows, line) => {
  const settings = names.map((name, i) => setting({ name, editable: true, restart_required: i < count }))
  fakeFetch({ [route]: { body: { settings } } })
  render(<ServerTab workspace={1} groups={['email']} />)
  await screen.findByText('SMTP port')
  expect(names.map(whenIn)).toEqual(rows)
  expect(screen.queryAllByText(ALL)).toHaveLength(line === ALL ? 1 : 0)
  expect(screen.queryAllByText(MOST)).toHaveLength(line === MOST ? 1 : 0)
})

test('a saved change that waits has its badge apart from the mark, whatever a change needs', async () => {
  fakeFetch({
    [route]: {
      body: { settings: [setting({ editable: true, restart_required: false, pending_restart: true, value: 'a' })] },
    },
  })
  render(<ServerTab workspace={1} groups={SETTING_GROUPS} />)
  await screen.findByText('SMTP server')
  expect(marksIn('smtp_host')).toEqual([])
  expect(within(rowOf('smtp_host')).getByText('A saved change waits for a restart')).toBeTruthy()
})

test('the SMTP password’s reminder and the link to the sign-in providers stay in the row', async () => {
  fakeFetch({
    [route]: {
      body: {
        settings: [
          setting({ name: 'smtp_password', secret: true, value: 'set', source: 'screen', editable: true }),
          setting({ name: 'sso_providers', group: 'signin' }),
        ],
      },
    },
    'GET /api/workspaces/1/server-settings/sso-providers': { body: { providers: [] } },
  })
  render(<ServerTab workspace={1} groups={['email', 'signin']} />)
  await screen.findByText('SMTP password')
  expect(rowOf('smtp_password').querySelector('.server-setting-reminder')?.closest('.ui-info-tip-panel')).toBeNull()
  expect(closedText('smtp_password').length).toBeGreaterThan('SMTP passwordSetEdit'.length)
  const link = rowOf('sso_providers').querySelector('.server-setting-about a')
  expect(link?.closest('.ui-info-tip-panel')).toBeNull()
  expect(link?.getAttribute('href')).toMatch(/^#/)
})

test('a saved value that waits for a restart is shown as saved, apart from the badge for ignored values', async () => {
  fakeFetch({
    [route]: {
      body: {
        settings: [
          setting({ name: 'smtp_username', value: 'robot', source: 'screen', editable: true, pending_restart: true }),
          setting({ name: 'smtp_from', value: 'a@example.com', source: 'screen', editable: true }),
        ],
      },
    },
  })
  render(<ServerTab workspace={1} groups={SETTING_GROUPS} />)
  await screen.findByText('SMTP user')
  expect(shownValue('smtp_username')).toBe('Saved for next restart: robot')
  expect(within(rowOf('smtp_username')).getByText('A saved change waits for a restart')).toBeTruthy()
  expect(within(rowOf('smtp_username')).queryByText('A saved value isn’t used')).toBeNull()
  expect(shownValue('smtp_from')).toBe('a@example.com')
  expect(within(rowOf('smtp_from')).queryByText(/Saved for next restart/)).toBeNull()
  expect(within(rowOf('smtp_username')).getByRole('button', { name: 'Edit SMTP user' })).toBeTruthy()
})

test('a saved value that is not used says why', async () => {
  fakeFetch({
    [route]: {
      body: {
        settings: [
          setting({ name: 'public_url', source: 'default', saved_ignored: true }),
          setting({
            name: 'smtp_host',
            value: 'mail.example.com',
            source: 'host',
            host_source: 'flag',
            flag: 'smtp-host',
          }),
          setting({ name: 'smtp_from', value: 'a@example.com', source: 'screen', editable: true, saved_ignored: true }),
          setting({ name: 'smtp_port', value: '25', source: 'screen', editable: true, saved_ignored: true }),
        ],
      },
    },
  })
  render(<ServerTab workspace={1} groups={SETTING_GROUPS} />)
  await screen.findByText('SMTP server')
  expect(within(rowOf('public_url')).getByText('A saved value isn’t used')).toBeTruthy()
  expect(within(rowOf('public_url')).getByText(/the host sets this setting/)).toBeTruthy()
  expect(within(rowOf('smtp_from')).getByText(/the host sets SMTP server, which this setting depends on/)).toBeTruthy()
  expect(within(rowOf('smtp_port')).getByText(/the host sets SMTP server, which this setting depends on/)).toBeTruthy()
})

test('a saved SMTP login that the unencrypted setting ignores says that, and names the button the editor has', async () => {
  fakeFetch({
    [route]: {
      body: {
        settings: [
          setting({
            name: 'smtp_host',
            value: 'mail.example.com',
            source: 'host',
            host_source: 'flag',
            flag: 'smtp-host',
          }),
          setting({ name: 'smtp_port', value: '25', source: 'host', host_source: 'flag', flag: 'smtp-port' }),
          setting({
            name: 'smtp_security',
            value: 'none',
            source: 'host',
            host_source: 'flag',
            flag: 'smtp-security',
          }),
          setting({
            name: 'smtp_from',
            value: 'a@example.com',
            source: 'host',
            host_source: 'flag',
            flag: 'smtp-from',
          }),
          setting({ name: 'smtp_username', value: 'robot', source: 'screen', editable: true, saved_ignored: true }),
          setting({
            name: 'smtp_password',
            value: 'set',
            secret: true,
            source: 'screen',
            editable: true,
            saved_ignored: true,
          }),
        ],
      },
    },
  })
  render(<ServerTab workspace={1} groups={SETTING_GROUPS} />)
  await screen.findByText('SMTP server')
  for (const name of ['smtp_username', 'smtp_password']) {
    const reason = rowOf(name).querySelector('.server-setting-reason')?.textContent ?? ''
    expect(reason).toContain('set to Not encrypted')
    expect(reason).toContain('credentials are never sent without encryption')
    expect(reason).toContain('“Remove it”')
    expect(reason).not.toContain('SMTP server')
    expect(reason).not.toContain('Use the default')
    fireEvent.click(within(rowOf(name)).getByRole('button', { name: /^Edit / }))
    expect(within(rowOf(name)).getByRole('button', { name: 'Remove it' })).toBeTruthy()
    expect(within(rowOf(name)).queryByRole('button', { name: 'Use the default' })).toBeNull()
    fireEvent.click(within(rowOf(name)).getByRole('button', { name: 'Cancel' }))
  }
})

test('an ignored saved value names the button its own editor offers', async () => {
  fakeFetch({
    [route]: {
      body: {
        settings: [
          setting({
            name: 'smtp_host',
            value: 'mail.example.com',
            source: 'host',
            host_source: 'flag',
            flag: 'smtp-host',
          }),
          setting({ name: 'smtp_username', value: 'robot', source: 'screen', editable: true, saved_ignored: true }),
          setting({ name: 'smtp_port', value: '25', source: 'screen', editable: true, saved_ignored: true }),
        ],
      },
    },
  })
  render(<ServerTab workspace={1} groups={SETTING_GROUPS} />)
  await screen.findByText('SMTP user')
  expect(rowOf('smtp_username').querySelector('.server-setting-reason')?.textContent).toContain('“Remove it”')
  expect(rowOf('smtp_port').querySelector('.server-setting-reason')?.textContent).toContain('“Use the default”')
})

test('a saved value that fails the checks says so when nothing pins it', async () => {
  fakeFetch({
    [route]: {
      body: {
        settings: [setting({ name: 'smtp_port', value: '25', source: 'screen', editable: true, saved_ignored: true })],
      },
    },
  })
  render(<ServerTab workspace={1} groups={SETTING_GROUPS} />)
  await screen.findByText('SMTP port')
  expect(within(rowOf('smtp_port')).getByText(/no longer passes the server’s checks/)).toBeTruthy()
})

test('one info button beside the title explains the lock and the restart and links the plain guide', async () => {
  fakeFetch({ [route]: { body: { settings: [setting({ name: 'smtp_host', editable: false })] } } })
  render(<ServerTab workspace={1} groups={['email']} />)
  await screen.findByText('SMTP server')
  const title = screen.getByRole('heading', { level: 1 })
  const info = screen.getByRole('button', { name: 'About these settings' })
  expect(title.parentElement?.contains(info)).toBe(true)
  expect(title.contains(info)).toBe(false)
  expect(document.querySelector('details')).toBeNull()
  fireEvent.click(info)
  const about = screen.getByRole('region', { name: 'About these settings' })
  expect(within(about).getByText('Fixed where the server is started')).toBeTruthy()
  expect(within(about).getByText('A change needs a restart')).toBeTruthy()
  expect(within(about).getByText(/or with no note about a restart, needs none/)).toBeTruthy()
  const link = within(about).getByRole('link', { name: 'A plain guide to these settings' }) as HTMLAnchorElement
  expect(link.href).toContain('docs/server-settings.md')
})

test('the answer of the workspace that was left never shows under the one that was opened', async () => {
  let release: () => void = () => {}
  const held = new Promise<void>((resolve) => {
    release = resolve
  })
  fakeFetch({
    'GET /api/workspaces/1/server-settings': async () => {
      await held
      return { body: { settings: [setting({ name: 'smtp_host', value: 'first.example.com' })] } }
    },
    'GET /api/workspaces/2/server-settings': {
      body: { settings: [setting({ name: 'smtp_host', value: 'second.example.com' })] },
    },
  })
  const { rerender } = render(<ServerTab workspace={1} groups={SETTING_GROUPS} />)
  rerender(<ServerTab workspace={2} groups={SETTING_GROUPS} />)
  await screen.findByText('second.example.com')
  release()
  await waitFor(() => expect(screen.queryByText('first.example.com')).toBeNull())
  expect(screen.getByText('second.example.com')).toBeTruthy()
})

test('the words and group names are translated', async () => {
  await setPreferences({ user: 'pt-BR' })
  fakeFetch({
    [route]: {
      body: {
        settings: [
          setting({ name: 'storage_quota_user', group: 'retention' }),
          setting({ name: 'smtp_host', value: 'mail.example.com', source: 'host', host_source: 'file' }),
        ],
      },
    },
  })
  render(<ServerTab workspace={1} groups={SETTING_GROUPS} />)
  await screen.findByText('Armazenamento e retenção')
  expect(shownValue('storage_quota_user')).toBe('Ilimitada')
  expect(screen.getByText('Definido no host, no arquivo de configuração, como smtp_host')).toBeTruthy()
  await setPreferences({ user: null })
})

test('the install guide says the screen is there, which settings it changes, with the words that stand for no fixed value', () => {
  const guide = readFileSync(resolve(__dirname, '../../../docs/install.md'), 'utf8').replace(/\s+/g, ' ')
  const section = guide.slice(guide.indexOf('### Server settings screen'))
  expect(section).toContain('The screen, Server admin, lists every setting')
  expect(section).toContain('the settings the [configuration reference](configuration.md#settings) marks')
  for (const word of ['*Unlimited*', '*Detected automatically*', '*Off*', '*None*', '*Not set*']) {
    expect(section).toContain(word)
  }
})

test('the web app names every setting of the configuration reference, and no other', () => {
  const reference = readFileSync(resolve(__dirname, '../../../docs/configuration.md'), 'utf8')
  const names = new Set<string>(['smtp_password'])
  for (const m of reference.matchAll(/^\| `-([a-z-]+)` \| `TASKTO_[A-Z_]+` \| (?:`([a-z_]+)`)?/gm)) {
    names.add(m[2] ?? m[1])
  }
  expect([...names].sort()).toEqual([...SETTING_NAMES].sort())
})

test('an answer held while the login was replaced is asked for again and never shown', async () => {
  rememberLogin(1, 's1', Date.now() - 1000)
  let release: () => void = () => {}
  const held = new Promise<void>((resolve) => {
    release = resolve
  })
  let asked = 0
  fakeFetch({
    [route]: async () => {
      asked += 1
      if (asked === 1) {
        await held
        return { body: { settings: [setting({ name: 'smtp_host', value: 'old-login.example.com' })] } }
      }
      return { body: { settings: [setting({ name: 'smtp_host', value: 'new-login.example.com' })] } }
    },
  })
  render(<ServerTab workspace={1} groups={SETTING_GROUPS} />)
  await waitFor(() => expect(asked).toBe(1))
  rememberLogin(1, 's2', Date.now() + 1)
  release()
  await screen.findByText('new-login.example.com')
  expect(screen.queryByText('old-login.example.com')).toBeNull()
  expect(asked).toBe(2)
})

test('a size the server accepts above the largest exact number is still formatted in binary units', async () => {
  fakeFetch({
    [route]: {
      body: { settings: [setting({ name: 'kb_max_unversioned_size', group: 'retention', value: '8388608GiB' })] },
    },
  })
  render(<ServerTab workspace={1} groups={SETTING_GROUPS} />)
  await screen.findByText('Largest unversioned files per space')
  expect(shownValue('kb_max_unversioned_size')).toBe('8,192 TiB')
})

test('every setting text the web app has in English is in Portuguese too', () => {
  const read = (tag: string) => readLocale(tag).settings.server as Record<string, unknown>
  const keys = (value: unknown, prefix = ''): string[] =>
    typeof value === 'object' && value !== null
      ? Object.entries(value).flatMap(([k, v]) => keys(v, `${prefix}${k}.`))
      : [prefix]
  const bases = (list: string[]) =>
    [...new Set(list.map((k) => k.replace(/_(zero|one|two|few|many|other)\.$/, '.')))].sort()
  expect(bases(keys(read('pt-BR')))).toEqual(bases(keys(read('en'))))
})

test('a refusal held while the login was replaced is never shown: the answer of the new login is', async () => {
  rememberLogin(1, 's1', Date.now() - 1000)
  let release: () => void = () => {}
  const held = new Promise<void>((resolve) => {
    release = resolve
  })
  let asked = 0
  fakeFetch({
    [route]: async () => {
      asked += 1
      if (asked === 1) {
        await held
        return { status: 403, body: { error: 'operators only', code: 'operator_only' } }
      }
      return { body: { settings: [setting({ name: 'smtp_host', value: 'new-login.example.com' })] } }
    },
  })
  render(<ServerTab workspace={1} groups={SETTING_GROUPS} />)
  await waitFor(() => expect(asked).toBe(1))
  rememberLogin(1, 's2', Date.now() + 1)
  release()
  await screen.findByText('new-login.example.com')
  expect(screen.queryByText('Only the server’s operators can see these settings.')).toBeNull()
  expect(asked).toBe(2)
})

test('an admin’s old address of a workspace tab is replaced by the Workspace admin one, and a member’s by their first tab', async () => {
  fakeFetch({})
  window.history.replaceState(null, '', '/w/1/settings/members')
  render(<SettingsPage me={me} workspace={admin} tab="members" />)
  await screen.findByRole('heading', { name: 'Members', level: 1 })
  await waitFor(() => expect(window.location.pathname).toBe('/w/1/admin/members'))
  expect(screen.getByRole('navigation', { name: 'Workspace admin' })).toBeTruthy()
  cleanup()
  window.history.replaceState(null, '', '/w/1/admin/members')
  render(<SettingsPage me={{ ...me, is_operator: false }} workspace={member} area="admin" tab="members" />)
  await screen.findByRole('heading', { name: 'Profile', level: 1 })
  await waitFor(() => expect(window.location.pathname).toBe('/w/1/settings/profile'))
  expect(screen.queryByRole('link', { name: 'Members' })).toBeNull()
})

test('every server setting has nonempty help in both locales', () => {
  for (const locale of ['en', 'pt-BR']) {
    const catalog = readLocale(locale)
    for (const name of SETTING_NAMES) {
      expect(catalog.settings.server.help[name], `${locale}: ${name}`).toEqual(expect.any(String))
      expect(catalog.settings.server.help[name].trim(), `${locale}: ${name}`).not.toBe('')
    }
  }
})

test('setting guidance remains visible in the row and appears in its editor', async () => {
  fakeFetch({ [route]: { body: { settings: [setting({ editable: true })] } } })
  render(<ServerTab workspace={1} groups={['email']} />)
  await screen.findByText('SMTP server')
  const row = rowOf('smtp_host')
  const help =
    'The outgoing mail server, such as smtp.example.com. Without one, the server sends no email; a sender address is also required.'
  expect(within(row).getByText(help)).toBeTruthy()
  fireEvent.click(within(row).getByRole('button', { name: 'Edit SMTP server' }))
  expect(within(row).getByText(help)).toBeTruthy()
  expect(within(row).getByText(new RegExp(help.slice(0, 40)), { selector: '.ui-field-hint' })).toBeTruthy()
})

test('the editor ties its guidance to the control it describes', async () => {
  fakeFetch({ [route]: { body: { settings: [setting({ editable: true })] } } })
  render(<ServerTab workspace={1} groups={['email']} />)
  await screen.findByText('SMTP server')
  fireEvent.click(within(rowOf('smtp_host')).getByRole('button', { name: 'Edit SMTP server' }))
  const input = await screen.findByRole('textbox', { name: 'SMTP server' })
  const described = (input.getAttribute('aria-describedby') ?? '')
    .split(' ')
    .map((id) => document.getElementById(id)?.textContent)
  expect(described.join(' ')).toContain('The outgoing mail server, such as smtp.example.com.')
})

test('the numbers in the guidance are formatted for the language', async () => {
  fakeFetch({
    [route]: {
      body: {
        settings: [
          setting({ name: 'cli_files_max_files', group: 'setup' }),
          setting({ name: 'kb_max_file_size', group: 'retention' }),
        ],
      },
    },
  })
  const { unmount } = render(<ServerTab workspace={1} groups={['setup', 'retention']} />)
  expect(await screen.findByText(/\(default 5,000\)/)).toBeTruthy()
  expect(screen.getByText(/by default 2 GiB\./)).toBeTruthy()
  unmount()
  await setPreferences({ user: 'pt-BR' })
  render(<ServerTab workspace={1} groups={['setup', 'retention']} />)
  expect(await screen.findByText(/\(padrão: 5\.000\)/)).toBeTruthy()
  expect(screen.getByText(/por padrão 2 GiB\./)).toBeTruthy()
  await setPreferences({ user: null })
})

test('the guidance for turning the gallery off and for evicted CLI folders matches the server', () => {
  const catalog = readLocale('en')
  const gallery: string = catalog.settings.server.help.app_gallery_url
  expect(gallery).not.toMatch(/leave empty/i)
  expect(gallery).toContain(catalog.settings.server.gallery.off)
  const folders: string = catalog.settings.server.help.cli_files_per_person
  expect(folders).toMatch(/only to files its owner can still edit/)
})

test.each([
  ['unconfigured', 'default', 'not set', true, 'Set the password here'],
  ['screen configured', 'screen', 'set', true, 'Set the password here'],
  ['host pinned', 'host', 'set', false, 'A password file on the host is in use'],
] as const)('email setup order and password provenance: %s', async (_state, source, value, editable, explanation) => {
  const names = [
    'smtp_from',
    'smtp_password_file',
    'smtp_security',
    'smtp_host',
    'smtp_password',
    'smtp_port',
    'smtp_username',
  ]
  fakeFetch({
    [route]: {
      body: {
        settings: names.map((name) =>
          setting({ name, ...(name === 'smtp_password' ? { source, value, editable, secret: true } : {}) }),
        ),
      },
    },
  })
  render(<ServerTab workspace={1} groups={['email']} />)
  await screen.findByText(explanation, { exact: false })
  expect(screen.getAllByRole('listitem').map((row) => row.querySelector('.server-setting-key')?.textContent)).toEqual([
    'smtp_host',
    'smtp_port',
    'smtp_security',
    'smtp_username',
    'smtp_password',
    'smtp_from',
  ])
  expect(within(rowOf('smtp_password')).queryByRole('button', { name: /Edit/ }) !== null).toBe(editable)
  expect(shownValue('smtp_password')).toBe(value === 'set' ? 'Set' : 'Not set')
  expect(screen.queryByText('smtp_password_file')).toBeNull()
  expect(
    screen.getByRole('button', { name: 'Send a test email' }).compareDocumentPosition(rowOf('smtp_from')) &
      Node.DOCUMENT_POSITION_PRECEDING,
  ).toBeTruthy()
})

test.each([
  ['warn', /Since the last start, people were also signed in at: old\.example\.net/],
  ['refuse', /people also signed in, or tried to, at: old\.example\.net/],
])('with %s, the other addresses people used are named under the setting', async (value, words) => {
  const check = setting({ name: 'sign_in_host_check', group: 'signin', value, other_hosts: ['old.example.net'] })
  fakeFetch({ [route]: { body: { settings: [check, setting({ name: 'sign_in_hosts', group: 'signin' })] } } })
  render(<ServerTab workspace={1} groups={['signin']} />)
  await screen.findByText(words)
  expect(screen.getAllByText(/old\.example\.net/)).toHaveLength(1)
})
