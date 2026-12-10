// @vitest-environment jsdom

import { act, cleanup, fireEvent, render, screen, waitFor } from '@testing-library/react'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'
import type { Me, ServerSetting, SSOProviderList, Workspace } from '../api'
import { setPreferences } from '../i18n'
import { parseRoute, usePath } from '../router'
import { beginSession, endSession } from '../session'
import { fakeFetch } from '../test/fakes'
import { requestSettingFocus } from './focusRequest'
import { SettingsPage } from './SettingsPage'

const me: Me = {
  user: { id: 1, email: 'owner@example.com', name: 'Owner' },
  workspaces: [],
  can_create_workspace: false,
  has_password: true,
  password_login: true,
  is_operator: true,
  has_password: true,
  password_login: true,
}
const admin: Workspace = { id: 1, name: 'Home', role: 'admin' }

const row = (name: string, group: string, value = ''): ServerSetting => ({
  name,
  group,
  value,
  source: 'default',
  secret: false,
  editable: true,
  restart_required: false,
  pending_restart: false,
  saved_ignored: false,
  guarded: false,
})
const providers: SSOProviderList = {
  providers: [],
  pinned_by: '',
  public_url_set: false,
  pending_restart: false,
  password_only_members: 0,
}

function Routed() {
  const route = parseRoute(usePath())
  return (
    <SettingsPage
      me={me}
      workspace={admin}
      area={route?.section === 'server' ? 'server' : 'settings'}
      tab={route?.item}
    />
  )
}

beforeEach(async () => {
  await setPreferences({ user: null, workspace: null })
  beginSession(1)
  window.history.replaceState(null, '', '/w/1/server/signin')
  fakeFetch({
    'GET /api/workspaces/1/server-settings': {
      body: { settings: [row('sso_providers', 'signin'), row('public_url', 'email'), row('smtp_host', 'email')] },
    },
    'GET /api/workspaces/1/server-settings/sso-providers': { body: providers },
  })
})
afterEach(() => {
  cleanup()
  endSession()
  vi.unstubAllGlobals()
  vi.restoreAllMocks()
})

test('the public address link moves within the app and puts focus on the address row', async () => {
  const load = vi.fn()
  window.addEventListener('beforeunload', load)
  render(<Routed />)
  const link = await screen.findByRole('link', { name: 'Set the public address first' })
  expect(link.getAttribute('href')).toBe('/w/1/server/email')
  fireEvent.click(link)
  const destination = (await screen.findByText('public_url', { selector: 'code' })).closest('li') as HTMLElement
  expect(window.location.pathname).toBe('/w/1/server/email')
  expect(window.location.hash).toBe('')
  await waitFor(() => expect(document.activeElement).toBe(destination))
  expect(destination.getAttribute('tabindex')).toBe('-1')
  expect(load).not.toHaveBeenCalled()
  window.removeEventListener('beforeunload', load)
})

test('opening the email page on its own leaves focus where it was', async () => {
  window.history.replaceState(null, '', '/w/1/server/email')
  render(<Routed />)
  const address = (await screen.findByText('public_url', { selector: 'code' })).closest('li') as HTMLElement
  await act(async () => {})
  expect(document.activeElement).not.toBe(address)
})

test('a focus request that nobody took is not used later', async () => {
  const real = Date.now()
  requestSettingFocus(1, 'public_url')
  vi.spyOn(Date, 'now').mockReturnValue(real + 60_000)
  window.history.replaceState(null, '', '/w/1/server/email')
  render(<Routed />)
  const address = (await screen.findByText('public_url', { selector: 'code' })).closest('li') as HTMLElement
  await act(async () => {})
  expect(document.activeElement).not.toBe(address)
})
