// @vitest-environment jsdom

import { cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'
import type { ServerSetting } from '../api'
import { setPreferences } from '../i18n'
import { routePath } from '../router'
import { fakeFetch } from '../test/fakes'
import { ServerTab } from './ServerTab'

const route = '/api/workspaces/1/server-settings'

beforeEach(async () => {
  await setPreferences({ user: null, workspace: null })
})
afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
})

const setting = (over: Partial<ServerSetting>): ServerSetting => ({
  name: 'cli_workers',
  group: 'agents',
  value: 'off',
  default: 'off',
  source: 'default',
  secret: false,
  editable: true,
  restart_required: true,
  pending_restart: false,
  saved_ignored: false,
  guarded: true,
  ...over,
})

const rowOf = (label: string) =>
  screen.getByText(label, { selector: '.server-setting-label' }).closest('li') as HTMLElement
const show = async (
  settings: ServerSetting[],
  label: string,
  groups: ('agents' | 'setup' | 'retention')[] = ['agents'],
) => {
  const calls = fakeFetch({ [`GET ${route}`]: { body: { settings } } })
  render(<ServerTab workspace={1} groups={groups} />)
  await screen.findByText(label, { selector: '.server-setting-label' })
  return calls
}

test('a row says the value, its info button the default and whether a change needs a restart', async () => {
  await show(
    [
      setting({ name: 'audit_retention', group: 'retention', value: '30', default: '365', restart_required: false }),
      setting({ name: 'audit_log_stdout', group: 'retention', value: 'true', default: 'false' }),
      setting({
        name: 'app_deleted_retention',
        group: 'retention',
        value: '90',
        default: '90',
        source: 'host',
        editable: false,
      }),
    ],
    'Audit log retention',
    ['retention'],
  )
  const live = rowOf('Audit log retention')
  expect(live.querySelector('.server-setting-value')?.textContent).toBe('30 days')
  expect(live.textContent).toContain('Default365 days')
  expect(live.textContent).not.toContain('A change needs a restart')
  const waits = rowOf('Audit events on standard output')
  expect(waits.querySelector('.server-setting-value')?.textContent).toBe('On')
  expect(waits.textContent).toContain('DefaultOff')
  expect(waits.textContent).toContain('A change needs a restart')
  const fixed = rowOf('Deleted app records retention')
  expect(fixed.textContent).toContain('Fixed where the server is started')
  expect(fixed.textContent).toContain('A change needs a restart')
  expect(fixed.textContent).not.toContain('applies at once')
  expect(within(live).getByRole('button', { name: 'About Audit log retention' }).getAttribute('aria-expanded')).toBe(
    'false',
  )
})

test('a worker that is not installed shows its commands and no Edit button, and Check again unlocks the switch', async () => {
  let install = 'missing'
  fakeFetch({ [`GET ${route}`]: () => ({ body: { settings: [setting({ install })] } }) })
  render(<ServerTab workspace={1} groups={['agents']} />)
  await screen.findByText('Not installed')
  const row = rowOf('CLI workers')
  expect(within(row).getByText('docker compose --profile cli up -d')).toBeTruthy()
  expect(within(row).getByText('sudo deploy/worker-firewall.sh add')).toBeTruthy()
  expect(within(row).queryByRole('button', { name: /^Edit / })).toBeNull()
  fireEvent.click(within(row).getByRole('button', { name: 'Check again' }))
  expect(await within(row).findByText(/Still not found/)).toBeTruthy()
  install = 'ready'
  fireEvent.click(within(row).getByRole('button', { name: 'Check again' }))
  await waitFor(() => expect(screen.queryByText('Not installed')).toBeNull())
  fireEvent.click(within(row).getByRole('button', { name: 'Edit CLI workers' }))
  const options = [...within(row).getByRole('combobox').querySelectorAll('option')]
  expect(options.map((o) => [o.value, o.disabled])).toEqual([
    ['off', false],
    ['container', false],
  ])
})

test('a worker that stopped says so, and the switch can still be turned off', async () => {
  await show(
    [setting({ name: 'terminals', value: 'true', default: 'false', source: 'screen', install: 'missing' })],
    'Desktop terminals',
  )
  const row = rowOf('Desktop terminals')
  expect(within(row).getByText('Not running')).toBeTruthy()
  expect(within(row).getByRole('button', { name: 'Check again' })).toBeTruthy()
  expect(within(row).getByRole('button', { name: 'Edit Desktop terminals' })).toBeTruthy()
})

test('terminals whose container isn’t there point to the update that brings it, and give no command', async () => {
  let install = 'missing'
  fakeFetch({
    [`GET ${route}`]: () => ({
      body: { settings: [setting({ name: 'terminals', value: 'false', default: 'false', install })] },
    }),
  })
  render(<ServerTab workspace={1} groups={['agents']} />)
  await screen.findByText('Not installed')
  const row = rowOf('Desktop terminals')
  expect(row.textContent).toContain(
    'If it isn’t there yet, the next update of taskto.ai starts it. If it is already running',
  )
  expect(row.textContent).not.toContain('docker')
  expect(within(row).getByRole('link', { name: 'Go to Updates and backups' }).getAttribute('href')).toBe(
    routePath({ workspace: 1, section: 'server', item: 'status' }),
  )
  expect(within(row).queryByRole('button', { name: /^Edit / })).toBeNull()
  install = 'ready'
  fireEvent.click(within(row).getByRole('button', { name: 'Check again' }))
  expect(await within(row).findByRole('button', { name: 'Edit Desktop terminals' })).toBeTruthy()
})

test('an install that can’t run a feature says why and gives no command', async () => {
  await show(
    [
      setting({ install: 'unsupported' }),
      setting({ name: 'agent', value: 'false', default: 'false', install: 'unsupported' }),
    ],
    'CLI workers',
  )
  expect(rowOf('CLI workers').textContent).toContain('It needs the Docker Compose install')
  expect(rowOf('Built-in agent').textContent).toContain('Node.js or the agent’s program is missing')
  expect(screen.queryByRole('button', { name: 'Check again' })).toBeNull()
  expect(screen.queryByRole('button', { name: /^Edit / })).toBeNull()
})

test('a proxy address that can’t be used is named, and not taken for a missing install', async () => {
  await show([setting({ install: 'proxy_blocked' })], 'CLI workers')
  const row = rowOf('CLI workers')
  expect(row.textContent).toContain('Fix TASKTO_CLI_PROXY_LISTEN where the server is started')
  expect(row.textContent).not.toContain('It needs the Docker Compose install')
  expect(within(row).queryByRole('button', { name: /^Edit / })).toBeNull()
})

test('a mode the host chose stays in the list, and the container can’t be picked before it is installed', async () => {
  await show([setting({ value: 'local', default: 'local', install: 'unsupported' })], 'CLI workers')
  const row = rowOf('CLI workers')
  expect(row.textContent).not.toContain('It needs the Docker Compose install')
  fireEvent.click(within(row).getByRole('button', { name: 'Edit CLI workers' }))
  const options = [...within(row).getByRole('combobox').querySelectorAll('option')]
  expect(options.map((o) => [o.value, o.textContent, o.disabled])).toEqual([
    ['off', 'Off', false],
    ['container', 'In a worker container of its own', true],
    ['local', 'On this server, for one person', false],
  ])
})

test('the Installation page is a short read-only list, with the explanation behind the info button', async () => {
  await show(
    [
      setting({
        name: 'data_dir',
        group: 'setup',
        value: '/data',
        default: './data',
        source: 'host',
        editable: false,
        guarded: false,
      }),
    ],
    'Data directory',
    ['setup'],
  )
  const row = rowOf('Data directory')
  expect(row.textContent).toContain('Default./data')
  expect(within(row).queryByRole('button', { name: /^Edit / })).toBeNull()
  expect(
    within(row)
      .getByText(/The folder holding the server database/)
      .closest('.ui-info-tip-panel'),
  ).not.toBeNull()
  const facts = within(row)
    .getAllByRole('img')
    .map((mark) => mark.getAttribute('aria-label'))
  expect(facts).toContain('Fixed where the server is started')
  expect(facts).toContain('A change needs a restart')
})
