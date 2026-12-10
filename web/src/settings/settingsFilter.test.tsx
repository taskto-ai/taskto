// @vitest-environment jsdom

import { readFileSync } from 'node:fs'
import { resolve } from 'node:path'
import { cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { afterEach, beforeEach, expect, test } from 'vitest'
import type { Me, Workspace } from '../api'
import { fakeFetch } from '../test/fakes'
import { takeSettingFocus } from './focusRequest'
import { SettingsPage } from './SettingsPage'
import { SETTING_NAMES, settingGroup } from './serverSettings'

const me: Me = {
  user: { id: 1, email: 'owner@example.com', name: 'Owner' },
  workspaces: [{ id: 1, name: 'Home', role: 'admin' }],
  can_create_workspace: false,
  has_password: true,
  password_login: true,
  is_operator: false,
}
const operator: Me = { ...me, is_operator: true }
const admin: Workspace = { id: 1, name: 'Home', role: 'admin' }
const member: Workspace = { id: 1, name: 'Home', role: 'member' }

beforeEach(() => {
  window.history.replaceState(null, '', '/w/1/settings/profile')
  fakeFetch({})
})
afterEach(() => cleanup())

const filter = () => screen.getByRole('searchbox', { name: 'Find a settings page' })
const type = (text: string) => fireEvent.change(filter(), { target: { value: text } })
const results = () => {
  const box = document.querySelector('.settings-results')
  if (!box) throw new Error('no results shown')
  return within(box as HTMLElement)
    .queryAllByRole('link')
    .map((a) => a.textContent ?? '')
}

test('"email" finds the Address and email page and the notification settings for an operator who administers the workspace', () => {
  render(<SettingsPage me={operator} workspace={admin} tab="profile" />)
  type('email')
  const found = results().join(' | ')
  expect(found).toContain('Address and email')
  expect(found).toContain('Notification settings')
  expect(screen.getByRole('status').textContent).toMatch(/pages? match/)
})

test('a member is offered only the pages they can open, so "email" finds no server page', () => {
  render(<SettingsPage me={me} workspace={member} tab="profile" />)
  type('email')
  const found = results().join(' | ')
  expect(found).toContain('Notification settings')
  expect(found).not.toContain('Address and email')
  type('audit')
  expect(screen.getByRole('status').textContent).toContain('No settings page matches “audit”')
  expect(document.querySelector('.settings-results a')).toBeNull()
})

test('an admin who is not an operator finds the workspace pages and no server page or setting', () => {
  render(<SettingsPage me={me} workspace={admin} tab="profile" />)
  type('audit')
  expect(results().map((x) => x.startsWith('Audit log'))).toEqual([true])
  type('smtp')
  expect(screen.getByRole('status').textContent).toContain('No settings page matches')
  type('quota')
  expect(results().join(' | ')).not.toContain('Storage quota')
})

test('a computers page appears only for someone whose server offers them', () => {
  const { unmount } = render(<SettingsPage me={me} workspace={member} tab="profile" />)
  type('computers')
  expect(screen.getByRole('status').textContent).toContain('No settings page matches')
  unmount()
  render(<SettingsPage me={{ ...me, computers: true }} workspace={member} tab="profile" />)
  type('computers')
  expect(results().join(' | ')).toContain('Your computers')
})

test('capitals and accents do not matter, and every word has to match', () => {
  render(<SettingsPage me={operator} workspace={admin} tab="profile" />)
  type('  NOTIFICATIONS  ')
  expect(results().join(' | ')).toContain('Notification settings')
  type('time ZONE')
  expect(results().join(' | ')).toContain('Profile')
  type('time zebra')
  expect(screen.getByRole('status').textContent).toContain('No settings page matches “time zebra”')
})

test('a page is found by the words of its help', () => {
  render(<SettingsPage me={operator} workspace={admin} tab="profile" />)
  type('two-factor')
  expect(results().join(' | ')).toContain('Password and two-factor sign-in')
  type('sessions devices')
  expect(results().join(' | ')).toContain('Sessions')
})

test('in Server admin a setting is found by its name and by its description, and opening it asks for its row', async () => {
  render(<SettingsPage me={operator} workspace={admin} tab="profile" />)
  type('smtp.example.com')
  expect(results().join(' | ')).toContain('SMTP server')
  type('quota')
  fireEvent.click(
    within(document.querySelector('.settings-results') as HTMLElement).getByRole('link', {
      name: 'Storage quota per workspace',
    }),
  )
  await waitFor(() => expect(window.location.pathname).toBe('/w/1/server/retention'))
  expect(takeSettingFocus(1, 'storage_quota_workspace')).toBe(true)
  expect(takeSettingFocus(1, 'storage_quota_workspace')).toBe(false)
})

test('a setting chosen from the filter takes the keyboard to its row when its page is already open', async () => {
  window.history.replaceState(null, '', '/w/1/server/email')
  fakeFetch({
    'GET /api/workspaces/1/server-settings': {
      body: {
        settings: [
          {
            name: 'smtp_host',
            group: 'email',
            value: 'mail.example.com',
            source: 'default',
            secret: false,
            editable: false,
            restart_required: true,
            pending_restart: false,
            saved_ignored: false,
            guarded: false,
          },
        ],
      },
    },
  })
  render(<SettingsPage me={operator} workspace={admin} area="server" tab="email" />)
  await screen.findByText('mail.example.com')
  const row = screen.getByText('smtp_host', { selector: 'code' }).closest('li')
  type('smtp_host')
  fireEvent.click(
    within(document.querySelector('.settings-results') as HTMLElement).getByRole('link', { name: 'SMTP server' }),
  )
  expect(window.location.pathname).toBe('/w/1/server/email')
  await waitFor(() => expect(document.activeElement).toBe(row))
  expect((filter() as HTMLInputElement).value).toBe('')
})

test('opening a page ends the search and brings the navigation back', async () => {
  render(<SettingsPage me={operator} workspace={admin} tab="profile" />)
  type('sessions')
  expect(screen.queryByRole('navigation', { name: 'Settings' })).toBeNull()
  expect(screen.queryByRole('combobox', { name: 'Settings page' })).toBeNull()
  fireEvent.click(
    within(document.querySelector('.settings-results') as HTMLElement).getByRole('link', { name: /Sessions/ }),
  )
  await waitFor(() => expect(window.location.pathname).toBe('/w/1/settings/sessions'))
  expect((filter() as HTMLInputElement).value).toBe('')
  expect(screen.getByRole('navigation', { name: 'Settings' })).toBeTruthy()
  expect(screen.getByRole('combobox', { name: 'Settings page' })).toBeTruthy()
})

test('Escape empties the filter and the navigation comes back, and an empty filter shows no results', () => {
  render(<SettingsPage me={operator} workspace={admin} tab="profile" />)
  type('sessions')
  fireEvent.keyDown(filter(), { key: 'Escape' })
  expect((filter() as HTMLInputElement).value).toBe('')
  expect(document.querySelector('.settings-results')).toBeNull()
  expect(screen.getByRole('navigation', { name: 'Settings' })).toBeTruthy()
  type('   ')
  expect(document.querySelector('.settings-results')).toBeNull()
})

test('Escape on a result closes the filter and the keyboard goes back to the input', () => {
  render(<SettingsPage me={operator} workspace={admin} tab="profile" />)
  type('sessions')
  const link = within(document.querySelector('.settings-results') as HTMLElement).getByRole('link', {
    name: /Sessions/,
  })
  link.focus()
  expect(document.activeElement).toBe(link)
  fireEvent.keyDown(link, { key: 'Escape' })
  expect((filter() as HTMLInputElement).value).toBe('')
  expect(document.querySelector('.settings-results')).toBeNull()
  expect(document.activeElement).toBe(filter())
})

test('Escape with nothing typed leaves the navigation alone', () => {
  render(<SettingsPage me={operator} workspace={admin} tab="profile" />)
  const link = within(screen.getByRole('navigation', { name: 'Settings' })).getAllByRole('link')[0]
  link.focus()
  const event = new KeyboardEvent('keydown', { key: 'Escape', bubbles: true, cancelable: true })
  link.dispatchEvent(event)
  expect(event.defaultPrevented).toBe(false)
  expect(document.activeElement).toBe(link)
})

test('a page is found by help text that its header adds to the scope help', () => {
  render(<SettingsPage me={operator} workspace={admin} tab="profile" />)
  type('glossary.md')
  expect(results().join(' | ')).toContain('Your dictation')
  type('grok build')
  expect(results().join(' | ')).toContain('This workspace’s coding agents')
})

test('a query that differs from the page’s word only by an accent still finds it', () => {
  render(<SettingsPage me={operator} workspace={admin} tab="profile" />)
  type('notificatións')
  expect(results().join(' | ')).toContain('Notification settings')
  type('NOTIFICÁTIONS')
  expect(results().join(' | ')).toContain('Notification settings')
})

test('the filter lists only matches over every area the person can open, grouped under the area', () => {
  render(<SettingsPage me={operator} workspace={admin} tab="profile" />)
  type('email')
  const headings = [...document.querySelectorAll('.settings-results .settings-nav-label')].map((p) => p.textContent)
  expect(headings).toEqual(['Settings', 'Workspace admin', 'Server admin'])
})

test('every setting is in the group the server puts it in', () => {
  const source = readFileSync(resolve(__dirname, '../../../internal/serversettings/registry.go'), 'utf8')
  const ids = new Map([...source.matchAll(/^\s*Group(\w+)\s+Group = "(\w+)"/gm)].map((m) => [m[1], m[2]]))
  const layout = [...source.matchAll(/\{Group(\w+), (?:`([^`]*)`|"([^"]*)")\}/g)].map((m) => ({
    group: ids.get(m[1]) ?? '',
    names: (m[2] ?? m[3]).split(/\s+/).filter(Boolean),
  }))
  expect(layout.map((l) => l.group)).toEqual(['email', 'signin', 'retention', 'network', 'agents', 'speech', 'setup'])
  const listed = new Set<string>()
  for (const { group, names } of layout) {
    for (const name of names) {
      listed.add(name)
      if (name === 'smtp_password_file') continue
      expect(settingGroup(name as (typeof SETTING_NAMES)[number]), name).toBe(group)
    }
  }
  expect(settingGroup('smtp_password')).toBe('email')
  for (const name of SETTING_NAMES) {
    if (name !== 'smtp_password') expect(listed.has(name), name).toBe(true)
  }
})
