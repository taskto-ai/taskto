// @vitest-environment jsdom

import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { afterEach, beforeEach, expect, test, vi } from 'vitest'
import type { Me } from '../api'
import { t } from '../i18n'
import { navigate } from '../router'
import { TABS } from '../settings/areas'
import { fakeFetch } from '../test/fakes'
import { Shell } from './Shell'

const base: Me = {
  user: { id: 1, email: 'owner@example.com', name: 'Owner' },
  workspaces: [
    { id: 1, name: 'Home', role: 'admin' },
    { id: 4, name: 'Team', role: 'member' },
  ],
  can_create_workspace: false,
  has_password: true,
  password_login: true,
  is_operator: false,
}
const operator: Me = { ...base, is_operator: true, computers: true }

const pages = {
  'GET /api/workspaces/1/conversations': { body: { conversations: [] } },
  'GET /api/workspaces/4/conversations': { body: { conversations: [] } },
  'GET /api/workspaces/1/backup': { body: { health: 'none' } },
  'GET /api/workspaces/1/updates': { body: { configured: false, running_version: 'dev', status: null } },
}

beforeEach(() => {
  window.history.replaceState(null, '', '/')
  localStorage.clear()
})
afterEach(() => {
  cleanup()
  vi.unstubAllGlobals()
})

function open(path: string, me: Me = base) {
  fakeFetch(pages)
  window.history.replaceState(null, '', path)
  return render(<Shell me={me} onLogout={() => undefined} />)
}

const settingsNav = async (area: 'settings' | 'admin' | 'server') =>
  within(await screen.findByRole('navigation', { name: t(`shell.sections.${area}`) }))

const isPage = (link: HTMLElement) => link.getAttribute('aria-current') === 'page'

const current = (nav: ReturnType<typeof within>) => {
  const links = nav.getAllByRole('link')
  const page = links.find(isPage)
  if (page) return page.textContent
  const parent = links.find((link: HTMLElement) => link.getAttribute('aria-current') === 'true')
  if (!parent?.textContent) return undefined
  return within(screen.getByRole('navigation', { name: parent.textContent }))
    .getAllByRole('link')
    .find(isPage)?.textContent
}

test.each(TABS.map((x) => [x.area, x.tab, x.label] as const))(
  'a direct link to /%s/%s opens that tab for an operator who administers the workspace',
  async (area, tab, label) => {
    open(`/w/1/${area}/${tab}`, operator)
    const nav = await settingsNav(area)
    expect(current(nav)).toBe(t(label))
    expect(window.location.pathname).toBe(`/w/1/${area}/${tab}`)
  },
)

test.each([
  ['/w/1/server/server', '/w/1/server/email'],
  ['/w/1/server/limits', '/w/1/server/retention'],
  ['/w/1/server/host', '/w/1/server/setup'],
  ['/w/1/settings/server', '/w/1/server/email'],
  ['/w/1/settings/limits', '/w/1/server/retention'],
  ['/w/1/settings/host', '/w/1/server/setup'],
  ['/w/1/admin/host', '/w/1/server/setup'],
])('the old tab name in %s opens the tab that replaced it, at %s', async (from, to) => {
  open(from, operator)
  await waitFor(() => expect(window.location.pathname).toBe(to))
  const [, , , area, tab] = to.split('/')
  const info = TABS.find((x) => x.area === area && x.tab === tab)
  expect(current(await settingsNav(area as 'server'))).toBe(t(info?.label ?? 'settings.tabs.status'))
})

test.each([
  ['settings', 'settings.tabs.profile'],
  ['admin', 'settings.tabs.general'],
  ['server', 'settings.tabs.status'],
] as const)('/w/1/%s with no tab shows the first tab of its area and keeps the address', async (area, label) => {
  open(`/w/1/${area}`, operator)
  expect(current(await settingsNav(area))).toBe(t(label))
  expect(window.location.pathname).toBe(`/w/1/${area}`)
})

test('a tab name this server does not know falls back to the area and says so', async () => {
  open('/w/1/admin/nonsense', operator)
  await waitFor(() => expect(window.location.pathname).toBe('/w/1/admin/general'))
})

test.each([
  ['a member', 4, base, '/w/4/admin/members', '/w/4/settings/members', /Only workspace admins can open this page/],
  ['a member', 4, base, '/w/4/server/status', '/w/4/settings/status', /Only server operators can open this page/],
  ['an admin who is not an operator', 1, base, '/w/1/server/email', '/w/1/settings/email', /Only server operators/],
  [
    'an operator in a workspace they do not administer',
    4,
    operator,
    '/w/4/server/status',
    '/w/4/settings/status',
    /workspace they administer/,
  ],
])(
  'for %s a link to %#: the page is refused and the settings area explains why',
  async (_who, _workspace, me, path, redirected, message) => {
    open(path, me)
    await waitFor(() => expect(window.location.pathname).not.toBe(path))
    expect(window.location.pathname.startsWith(redirected.slice(0, redirected.lastIndexOf('/')))).toBe(true)
    expect(await screen.findByText(message)).toBeTruthy()
  },
)

const sidebarLink = (name: string) =>
  screen.queryAllByRole('link', { name }).filter((link) => link.classList.contains('ui-shell-link'))

test.each([
  ['an admin', 1, base, true, false],
  ['a member', 4, base, false, false],
  ['an operator who administers the workspace', 1, operator, true, true],
  ['an operator in a workspace they do not administer', 4, operator, false, false],
])('%s is offered the workspace area: %s, the server area: %s', async (_who, workspace, me, admin, server) => {
  open(`/w/${workspace}/settings/profile`, me)
  await settingsNav('settings')
  expect(sidebarLink(t('shell.sections.admin')).length > 0).toBe(admin)
  expect(sidebarLink(t('shell.sections.server')).length > 0).toBe(server)
  expect(screen.queryAllByRole('link', { name: t('settings.tabs.members') }).length > 0).toBe(false)
})

test('moving between the settings, workspace and server areas keeps the shell and lands on the area’s tabs', async () => {
  open('/w/1/settings/profile', operator)
  await settingsNav('settings')
  act(() => navigate('/w/1/admin/members'))
  expect(current(await settingsNav('admin'))).toBe(t('settings.tabs.members'))
  act(() => navigate('/w/1/server/capacity'))
  expect(current(await settingsNav('server'))).toBe(t('settings.tabs.capacity'))
  fireEvent.click((await settingsNav('server')).getByRole('link', { name: t('settings.tabs.status') }))
  await waitFor(() => expect(window.location.pathname).toBe('/w/1/server/status'))
  act(() => navigate('/w/1/home'))
  await waitFor(() => expect(screen.queryByRole('navigation', { name: t('shell.sections.server') })).toBeNull())
  act(() => navigate('/w/1/settings/about'))
  expect(current(await settingsNav('settings'))).toBe(t('settings.tabs.about'))
})
