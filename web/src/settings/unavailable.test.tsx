// @vitest-environment jsdom

import { cleanup, render, screen, waitFor } from '@testing-library/react'
import { afterEach, expect, test } from 'vitest'
import type { Me, Workspace } from '../api'
import { usePath } from '../router'
import { fakeFetch } from '../test/fakes'
import type { Area } from './areas'
import { SettingsPage } from './SettingsPage'

const member: Workspace = { id: 1, name: 'Example', role: 'member' }
const admin: Workspace = { ...member, role: 'admin' }
const me: Me = {
  user: { id: 1, email: 'person@example.com', name: 'Person' },
  workspaces: [member],
  can_create_workspace: false,
  has_password: true,
  password_login: true,
  is_operator: false,
  has_password: true,
  password_login: true,
}

function Screen({ user, workspace }: { user: Me; workspace: Workspace }) {
  const [, , , area, tab] = usePath().split('/')
  return <SettingsPage me={user} workspace={workspace} area={area as Area} tab={tab} />
}

afterEach(cleanup)

test.each([
  ['/w/1/admin/members', me, member, /Only workspace admins can open this page/],
  ['/w/1/server/status', me, admin, /Only server operators can open this page/],
  ['/w/1/server/status', me, member, /Only server operators can open this page/],
  ['/w/1/server/status', { ...me, is_operator: true }, member, /workspace they administer/],
  ['/w/1/settings/members', me, member, /Only workspace admins can open this page/],
  ['/w/1/settings/status', me, member, /Only server operators can open this page/],
  ['/w/1/settings/computers', me, member, /Paired computers are turned off/],
])('explains %s after replacing the inaccessible route', async (path, user, workspace, message) => {
  window.history.replaceState(null, '', path)
  const calls = fakeFetch({})
  render(<Screen user={user} workspace={workspace} />)
  await waitFor(() => expect(window.location.pathname).toBe('/w/1/settings/profile'))
  expect(screen.getByText(message)).toBeTruthy()
  expect(screen.getByRole('heading', { name: 'Profile' })).toBeTruthy()
  expect(calls.some((call) => /\/members|\/updates/.test(call.path))).toBe(false)
})

test('a shared tab name still explains the unavailable admin area', async () => {
  window.history.replaceState(null, '', '/w/1/admin/providers')
  fakeFetch({})
  render(<Screen user={me} workspace={member} />)
  await waitFor(() => expect(window.location.pathname).toBe('/w/1/settings/providers'))
  expect(screen.getByText(/Only workspace admins can open this page/)).toBeTruthy()
})
