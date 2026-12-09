// @vitest-environment jsdom
import { cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'
import { setPreferences } from '../i18n'
import { fakeFetch } from '../test/fakes'
import { MembersTab } from './MembersTab'

beforeEach(async () => {
  await setPreferences({ user: null, workspace: null })
})
afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
})

async function open() {
  const calls = fakeFetch({
    'GET /api/workspaces/1/members': {
      body: {
        members: [
          { id: 1, name: 'Alex', email: 'alex@example.com', role: 'admin' },
          { id: 2, name: 'Bea', email: 'bea@example.com', role: 'member' },
        ],
      },
    },
    'GET /api/workspaces/1/invites': { body: { invites: [] } },
    'GET /api/login/methods': { body: { password: true } },
    'GET /api/workspaces/1/mail': { body: {} },
    'PATCH /api/workspaces/1/members/2': { body: {} },
    'POST /api/workspaces/1/members/2/password-reset': { body: { token: 'test', expires_at: '2027-01-01T00:00:00Z' } },
    'POST /api/workspaces/1/members/2/disable': { body: {} },
    'DELETE /api/workspaces/1/members/2': { body: {} },
  })
  render(<MembersTab workspace={1} me={1} />)
  await screen.findByLabelText('Role of Bea')
  return calls
}

const menu = () => fireEvent.click(screen.getByRole('button', { name: /more.*Bea/i }))

test('role change explains permissions and sends only after confirmation', async () => {
  const calls = await open()
  fireEvent.change(screen.getByLabelText('Role of Bea'), { target: { value: 'admin' } })
  const dialog = await screen.findByRole('alertdialog')
  expect(within(dialog).getByText(/Admins manage members/)).toBeTruthy()
  expect(calls.filter((c) => c.method === 'PATCH')).toHaveLength(0)
  fireEvent.click(within(dialog).getByRole('button', { name: 'Change role' }))
  await waitFor(() => expect(calls.filter((c) => c.method === 'PATCH')).toHaveLength(1))
})

test.each([
  ['Disable account', /signed out everywhere/, 'POST'],
  ['Remove from workspace', /private space is kept/, 'DELETE'],
  ['Create password reset link', /Using it signs them out everywhere/, 'POST'],
])('%s describes its effect and cancellation sends nothing', async (label, consequence, method) => {
  const calls = await open()
  menu()
  fireEvent.click(screen.getByRole('menuitem', { name: label }))
  const dialog = await screen.findByRole('alertdialog')
  expect(within(dialog).getByText(consequence)).toBeTruthy()
  fireEvent.click(within(dialog).getByRole('button', { name: 'Cancel' }))
  await waitFor(() => expect(screen.queryByRole('alertdialog')).toBeNull())
  expect(calls.filter((c) => c.method === method)).toHaveLength(0)
})
