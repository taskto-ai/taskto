// @vitest-environment jsdom
import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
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

async function open(patch: Parameters<typeof fakeFetch>[0][string] = { body: {} }) {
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
    'PATCH /api/workspaces/1/members/2': patch,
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
  expect(within(dialog).getByText(/Admins can manage members/)).toBeTruthy()
  expect(calls.filter((c) => c.method === 'PATCH')).toHaveLength(0)
  fireEvent.click(within(dialog).getByRole('button', { name: 'Make admin' }))
  await waitFor(() => expect(calls.filter((c) => c.method === 'PATCH')).toHaveLength(1))
})

test('the role explanation is on the page once, at the invite, and describes every role choice', async () => {
  await open()
  const help = screen.getAllByText(/Admins manage members, spaces and settings/)
  expect(help).toHaveLength(1)
  expect(help[0].id).toBe('invite-role-help')
  expect(screen.getByLabelText('Role of Bea').getAttribute('aria-describedby')).toBe('invite-role-help')
  expect(screen.getByLabelText('Role of Alex').getAttribute('aria-describedby')).toBe('own-role-help')
  expect(document.getElementById('own-role-help')?.textContent).toMatch(/can’t change your own role/)
  expect(screen.getAllByLabelText('Role')[0].getAttribute('aria-describedby')).toBe('invite-role-help')
})

test.each([
  ['Disable account', /signed out everywhere/, 'POST'],
  ['Remove from workspace', /personal space is kept/, 'DELETE'],
  ['Create password reset link', /Using it signs them out everywhere/, 'POST'],
])('%s describes its effect and cancellation sends nothing', async (label, consequence, method) => {
  const calls = await open()
  menu()
  fireEvent.click(screen.getByRole('menuitem', { name: label }))
  const dialog = await screen.findByRole('alertdialog')
  expect(within(dialog).getByText(consequence)).toBeTruthy()
  fireEvent.click(within(dialog).getByRole('button', { name: 'Cancel' }))
  await waitFor(() => expect(screen.queryByRole('alertdialog')).toBeNull())
  expect(calls.filter((c) => c.method === method && !c.path.endsWith('/offboarding/view'))).toHaveLength(0)
})

test('confirming a role change keeps keyboard focus on the role selector while the request runs and after', async () => {
  let finish: () => void = () => {}
  await open(
    () =>
      new Promise((done) => {
        finish = () => done({ body: {} })
      }),
  )
  const select = screen.getByLabelText('Role of Bea') as HTMLSelectElement
  select.focus()
  fireEvent.change(select, { target: { value: 'admin' } })
  const dialog = await screen.findByRole('alertdialog')
  fireEvent.click(within(dialog).getByRole('button', { name: 'Make admin' }))
  await waitFor(() => expect(screen.queryByRole('alertdialog')).toBeNull())
  await waitFor(() => expect(select.getAttribute('aria-busy')).toBe('true'))
  expect(select.disabled).toBe(false)
  expect(document.activeElement).toBe(select)
  await act(async () => finish())
  await waitFor(() => expect(select.getAttribute('aria-busy')).toBeNull())
  expect(document.activeElement).toBe(select)
})

test('a role change attempted while another request runs asks nothing and sends nothing', async () => {
  let finish: () => void = () => {}
  const calls = await open(
    () =>
      new Promise((done) => {
        finish = () => done({ body: {} })
      }),
  )
  const select = screen.getByLabelText('Role of Bea') as HTMLSelectElement
  fireEvent.change(select, { target: { value: 'admin' } })
  fireEvent.click(within(await screen.findByRole('alertdialog')).getByRole('button', { name: 'Make admin' }))
  await waitFor(() => expect(select.getAttribute('aria-busy')).toBe('true'))
  fireEvent.change(select, { target: { value: 'member' } })
  expect(screen.queryByRole('alertdialog')).toBeNull()
  await act(async () => finish())
  expect(calls.filter((c) => c.method === 'PATCH')).toHaveLength(1)
})

test('withdrawing an invite says the old link stops working, and sends only after confirmation', async () => {
  const calls = fakeFetch({
    'GET /api/workspaces/1/members': {
      body: { members: [{ id: 1, name: 'Alex', email: 'alex@example.com', role: 'admin' }] },
    },
    'GET /api/workspaces/1/invites': {
      body: {
        invites: [
          {
            id: 4,
            email: 'pending@example.com',
            role: 'member',
            created_at: '2026-11-10T00:00:00.000Z',
            expires_at: '2026-11-17T00:00:00.000Z',
          },
        ],
      },
    },
    'GET /api/login/methods': { body: { password: true } },
    'GET /api/workspaces/1/mail': { body: {} },
    'DELETE /api/workspaces/1/invites/4': { status: 204 },
  })
  render(<MembersTab workspace={1} me={1} />)
  fireEvent.click(await screen.findByRole('button', { name: 'Withdraw the invite for pending@example.com' }))
  const dialog = await screen.findByRole('alertdialog')
  expect(within(dialog).getByText(/invite link stops working at once/)).toBeTruthy()
  expect(calls.filter((c) => c.method === 'DELETE')).toHaveLength(0)
  fireEvent.click(within(dialog).getByRole('button', { name: 'Withdraw invite' }))
  await waitFor(() => expect(calls.filter((c) => c.method === 'DELETE')).toHaveLength(1))
})
