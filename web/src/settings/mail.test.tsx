// @vitest-environment jsdom

import { act, cleanup, fireEvent, render, screen } from '@testing-library/react'
import { afterEach, expect, test, vi } from 'vitest'
import type { Me, ServerSetting, Workspace } from '../api'
import { setPreferences } from '../i18n'
import { beginSession, endSession } from '../session'
import { fakeFetch } from '../test/fakes'
import { resetToasts } from '../ui/Toast'
import { SettingsPage } from './SettingsPage'

const me: Me = {
  user: { id: 1, email: 'owner@example.com', name: 'Owner' },
  workspaces: [],
  can_create_workspace: false,
  is_operator: true,
}
const notOperator: Me = { ...me, is_operator: false }
const admin: Workspace = { id: 1, name: 'Home', role: 'admin' }
const member: Workspace = { id: 1, name: 'Home', role: 'member' }

afterEach(() => {
  act(() => resetToasts())
  cleanup()
  vi.unstubAllGlobals()
})

const settingsRoute = 'GET /api/workspaces/1/server-settings'
const hostRow = (value: string): ServerSetting => ({
  name: 'smtp_host',
  group: 'email',
  value,
  source: value ? 'host' : 'default',
  secret: false,
  editable: true,
  restart_required: false,
  pending_restart: false,
  saved_ignored: false,
  guarded: false,
})
const fromRow = (value: string): ServerSetting => ({ ...hostRow(value), name: 'smtp_from' })
const withHost = {
  [settingsRoute]: { body: { settings: [hostRow('smtp.example.com'), fromRow('sender@example.com')] } },
}
const emailPage = (who: Me = me, workspace: Workspace = admin) => (
  <SettingsPage me={who} workspace={workspace} area="server" tab="email" />
)

test('operators send a test email from the Email page, to their own address', async () => {
  const calls = fakeFetch({
    ...withHost,
    'POST /api/workspaces/1/mail/test': { body: { sent_to: 'owner@example.com' } },
  })
  render(emailPage())
  await screen.findByRole('heading', { name: 'Email and address', level: 1 })
  fireEvent.click(await screen.findByRole('button', { name: 'Send a test email' }))
  expect(await screen.findByText(/Test email sent to owner@example.com/)).toBeTruthy()
  expect(calls.filter((c) => c.method === 'POST').map((c) => [c.path, c.body])).toEqual([
    ['/api/workspaces/1/mail/test', {}],
  ])
})

test('a failed test says at which step, in the admin language, never the server text', async () => {
  fakeFetch({
    ...withHost,
    'POST /api/workspaces/1/mail/test': {
      status: 502,
      body: { error: 'the SMTP server refused the sign-in', code: 'mail_auth_failed' },
    },
  })
  render(emailPage())
  fireEvent.click(await screen.findByRole('button', { name: 'Send a test email' }))
  expect(await screen.findByText(/The SMTP server refused the sign-in\. Check the user name/)).toBeTruthy()
  expect(screen.queryByText('the SMTP server refused the sign-in')).toBeNull()

  cleanup()
  fakeFetch(withHost)
  await act(() => setPreferences({ user: 'pt-BR' }))
  render(emailPage())
  expect(await screen.findByText('Enviar e-mail de teste')).toBeTruthy()
  await act(() => setPreferences({ user: null }))
})

test('a server without an SMTP server says so, and its test button is off', async () => {
  const calls = fakeFetch({ [settingsRoute]: { body: { settings: [hostRow('')] } } })
  render(emailPage())
  expect(await screen.findByText('Set an SMTP server first.')).toBeTruthy()
  expect((screen.getByRole('button', { name: 'Send a test email' }) as HTMLButtonElement).disabled).toBe(true)
  expect(calls.filter((c) => c.method === 'POST')).toEqual([])
})

test("members don't get the Email page, and don't ask for the server's email or settings", async () => {
  const calls = fakeFetch({})
  render(emailPage(me, member))
  await screen.findByRole('heading', { name: 'Profile', level: 1 })
  expect(screen.queryByRole('heading', { name: 'Email and address' })).toBeNull()
  expect(calls.filter((c) => c.path.includes('/mail') || c.path.includes('server-settings'))).toEqual([])
})

test("an admin who doesn't run the server doesn't get the Email page or ask for it", async () => {
  const calls = fakeFetch({})
  render(emailPage(notOperator))
  await screen.findByRole('heading', { name: 'Profile', level: 1 })
  expect(screen.queryByRole('heading', { name: 'Email and address' })).toBeNull()
  expect(screen.queryByRole('button', { name: 'Send a test email' })).toBeNull()
  expect(calls.filter((c) => c.path.includes('/mail') || c.path.includes('server-settings'))).toEqual([])
})

test('a test email sent after the person left the page is not said: it may be the next person’s screen', async () => {
  let answer: () => void = () => {}
  fakeFetch({
    ...withHost,
    'POST /api/workspaces/1/mail/test': () =>
      new Promise((done) => {
        answer = () => done({ body: { sent_to: 'owner@example.com' } })
      }),
  })
  const { unmount } = render(emailPage())
  fireEvent.click(await screen.findByRole('button', { name: 'Send a test email' }))
  unmount()
  await act(async () => answer())
  await new Promise((r) => setTimeout(r, 20))
  expect(screen.queryByText(/Test email sent to/)).toBeNull()
})

test('a test email sent after the session ended, the page still showing, is not said', async () => {
  let answer: () => void = () => {}
  fakeFetch({
    ...withHost,
    'POST /api/workspaces/1/mail/test': () =>
      new Promise((done) => {
        answer = () => done({ body: { sent_to: 'owner@example.com' } })
      }),
  })
  beginSession(1)
  render(emailPage())
  fireEvent.click(await screen.findByRole('button', { name: 'Send a test email' }))
  endSession()
  await act(async () => answer())
  await new Promise((r) => setTimeout(r, 20))
  expect(screen.queryByText(/Test email sent to/)).toBeNull()
})

test('a missing sender and pending restart explain why the test is disabled', async () => {
  fakeFetch({
    [settingsRoute]: { body: { settings: [hostRow('smtp.example.com'), { ...fromRow(''), pending_restart: true }] } },
  })
  render(emailPage())
  expect(await screen.findByText('Set a sender address first.')).toBeTruthy()
  expect(screen.getByText('Restart the server to apply the mail settings.')).toBeTruthy()
  expect(screen.getByText(/The test is sent to your own email address/)).toBeTruthy()
  expect((screen.getByRole('button', { name: 'Send a test email' }) as HTMLButtonElement).disabled).toBe(true)
})
