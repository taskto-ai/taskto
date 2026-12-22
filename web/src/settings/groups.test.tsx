// @vitest-environment jsdom

import { act, cleanup, fireEvent, render, screen, waitFor, within } from '@testing-library/react'
import { afterEach, beforeEach, expect, test } from 'vitest'
import type { Me, Workspace } from '../api'
import { setPreferences } from '../i18n'
import { usePath } from '../router'
import { fakeFetch } from '../test/fakes'
import type { Area } from './areas'
import { SettingsPage } from './SettingsPage'

const member: Workspace = { id: 1, name: 'Example', role: 'member' }
const admin: Workspace = { ...member, role: 'admin' }
const person: Me = {
  user: { id: 1, email: 'person@example.com', name: 'Person' },
  workspaces: [member],
  can_create_workspace: false,
  is_operator: false,
  has_password: true,
  password_login: true,
}
const operator: Me = { ...person, is_operator: true }

function Screen({ user, workspace }: { user: Me; workspace: Workspace }) {
  const [, , , area, tab] = usePath().split('/')
  return <SettingsPage me={user} workspace={workspace} area={area as Area} tab={tab} />
}

beforeEach(() => {
  fakeFetch({})
})
afterEach(async () => {
  cleanup()
  await act(() => setPreferences({ user: null }))
})

const open = (path: string, user: Me, workspace: Workspace) => {
  window.history.replaceState(null, '', path)
  render(<Screen user={user} workspace={workspace} />)
}

const heading = (name: string) => screen.findByRole('heading', { name, level: 1 })

type Page = { area: Area; tab: string; title: string; home?: string }

const PAGES: readonly Page[] = [
  { area: 'settings', tab: 'providers', title: 'Your AI services' },
  { area: 'settings', tab: 'cli-accounts', title: 'Your coding agents' },
  { area: 'settings', tab: 'skills', title: 'Your skills' },
  { area: 'settings', tab: 'agent-profiles', title: 'Agents' },
  { area: 'settings', tab: 'dictation', title: 'Your dictation' },
  { area: 'settings', tab: 'budgets', title: 'Your spending limit' },
  { area: 'settings', tab: 'password', title: 'Security' },
  { area: 'settings', tab: 'sessions', title: 'Sessions' },
  { area: 'settings', tab: 'tokens', title: 'Access tokens' },
  { area: 'admin', tab: 'providers', title: 'This workspace’s AI services' },
  { area: 'admin', tab: 'cli-accounts', title: 'This workspace’s coding agents' },
  { area: 'admin', tab: 'skills', title: 'This workspace’s skills' },
  { area: 'admin', tab: 'agent-profiles', title: 'Agents' },
  { area: 'admin', tab: 'dictation', title: 'This workspace’s dictation' },
  { area: 'admin', tab: 'voice', title: 'Spoken replies' },
  { area: 'admin', tab: 'budgets', title: 'This workspace’s spending limits' },
  { area: 'server', tab: 'status', title: 'Server health' },
  { area: 'server', tab: 'capacity', title: 'Capacity' },
  { area: 'server', tab: 'agents', title: 'AI and voice' },
  { area: 'server', tab: 'speech', title: 'Voice' },
]

const roleFor = (area: Area): [Me, Workspace] =>
  area === 'settings' ? [person, member] : area === 'admin' ? [person, admin] : [operator, admin]

test.each(PAGES)('the $area page $tab opens at its own address with its own title', async ({ area, tab, title }) => {
  const [user, workspace] = roleFor(area)
  open(`/w/1/${area}/${tab}`, user, workspace)
  await heading(title)
  expect(window.location.pathname).toBe(`/w/1/${area}/${tab}`)
  const current = [...document.querySelectorAll(`a[href="/w/1/${area}/${tab}"]`)].filter(
    (a) => a.getAttribute('aria-current') === 'page',
  )
  expect(current.length).toBeGreaterThan(0)
})

test.each(PAGES.filter((p) => p.area === 'admin'))(
  'a member who opens the admin page $tab lands on the personal twin, or on Profile when there is none',
  async ({ tab }) => {
    open(`/w/1/admin/${tab}`, person, member)
    const twin = tab !== 'voice'
    await waitFor(() => expect(window.location.pathname).toBe(twin ? `/w/1/settings/${tab}` : '/w/1/settings/profile'))
    expect(screen.getByText(/Only workspace admins can open this page/)).toBeTruthy()
  },
)

test.each(PAGES.filter((p) => p.area === 'server'))(
  'a workspace admin who is not the operator opens the server page $tab and is sent to Profile with the reason',
  async ({ tab }) => {
    open(`/w/1/server/${tab}`, person, admin)
    await waitFor(() => expect(window.location.pathname).toBe('/w/1/settings/profile'))
    expect(screen.getByText(/Only server operators can open this page/)).toBeTruthy()
  },
)

test('an admin who asks for the personal pages by their address gets the personal ones', async () => {
  for (const { tab, title } of PAGES.filter((p) => p.area === 'settings')) {
    open(`/w/1/settings/${tab}`, person, admin)
    await heading(title)
    expect(window.location.pathname).toBe(`/w/1/settings/${tab}`)
    cleanup()
  }
})

test('the personal and the workspace pages stay separate and each links to the other', async () => {
  for (const tab of ['providers', 'cli-accounts', 'skills', 'agent-profiles', 'dictation', 'budgets']) {
    open(`/w/1/settings/${tab}`, person, admin)
    await screen.findByRole('link', { name: 'Change these in Workspace admin' })
    expect(document.querySelector(`a[href="/w/1/admin/${tab}"]`)).toBeTruthy()
    cleanup()
    open(`/w/1/admin/${tab}`, person, admin)
    await screen.findByRole('link', { name: 'Open your settings' })
    expect(document.querySelector(`a[href="/w/1/settings/${tab}"]`)).toBeTruthy()
    cleanup()
  }
})

test('the filter finds every moved page by its own name, in English and in Brazilian Portuguese', async () => {
  const hrefsFor = (query: string) => {
    const filter = screen.getByRole('searchbox')
    fireEvent.change(filter, { target: { value: query } })
    const box = document.querySelector('.settings-results') as HTMLElement
    return within(box)
      .getAllByRole('link')
      .map((a) => a.getAttribute('href'))
  }
  open('/w/1/settings/profile', operator, admin)
  await screen.findByRole('searchbox', { name: 'Find a settings page' })
  for (const [query, href] of [
    ['coding agents', '/w/1/settings/cli-accounts'],
    ['coding agents', '/w/1/admin/cli-accounts'],
    ['skills', '/w/1/settings/skills'],
    ['dictation', '/w/1/admin/dictation'],
    ['spoken replies', '/w/1/admin/voice'],
    ['sessions', '/w/1/settings/sessions'],
    ['access tokens', '/w/1/settings/tokens'],
    ['two-factor', '/w/1/settings/password'],
    ['capacity', '/w/1/server/capacity'],
    ['updates and backups', '/w/1/server/status'],
    ['agents and tools', '/w/1/server/agents'],
  ]) {
    expect(hrefsFor(query)).toContain(href)
  }
  cleanup()
  await act(() => setPreferences({ user: 'pt-BR' }))
  open('/w/1/settings/profile', operator, admin)
  await screen.findByRole('searchbox')
  for (const [query, href] of [
    ['agentes de programação', '/w/1/settings/cli-accounts'],
    ['habilidades', '/w/1/admin/skills'],
    ['sessões', '/w/1/settings/sessions'],
    ['capacidade', '/w/1/server/capacity'],
  ]) {
    expect(hrefsFor(query)).toContain(href)
  }
})

test('a member is never offered an admin or a server page by the filter', async () => {
  open('/w/1/settings/profile', person, member)
  const filter = await screen.findByRole('searchbox', { name: 'Find a settings page' })
  for (const query of ['spoken replies', 'capacity', 'updates and backups', 'agents and tools']) {
    fireEvent.change(filter, { target: { value: query } })
    const box = document.querySelector('.settings-results') as HTMLElement | null
    expect(box?.querySelector('a[href*="/admin/"], a[href*="/server/"]') ?? null).toBeNull()
  }
})

const topLevel = (name: string) =>
  within(screen.getByRole('navigation', { name }))
    .getAllByRole('link')
    .map((a) => [a.textContent, a.getAttribute('href')])

type Group = { area: Area; start: string; nav: string; label: string; pages: [string, string][] }

const GROUPS: readonly Group[] = [
  {
    area: 'settings',
    start: 'providers',
    nav: 'Settings',
    label: 'AI and voice',
    pages: [
      ['AI services', 'providers'],
      ['Coding agents', 'cli-accounts'],
      ['Skills', 'skills'],
      ['Agents', 'agent-profiles'],
      ['Dictation', 'dictation'],
      ['Spending limits', 'budgets'],
      ['Activity', 'agent-activity'],
    ],
  },
  {
    area: 'settings',
    start: 'password',
    nav: 'Settings',
    label: 'Security',
    pages: [
      ['Password and two-factor', 'password'],
      ['Sessions', 'sessions'],
      ['Access tokens', 'tokens'],
    ],
  },
  {
    area: 'admin',
    start: 'providers',
    nav: 'Workspace admin',
    label: 'AI and voice',
    pages: [
      ['AI services', 'providers'],
      ['Coding agents', 'cli-accounts'],
      ['Skills', 'skills'],
      ['Agents', 'agent-profiles'],
      ['Dictation', 'dictation'],
      ['Spoken replies', 'voice'],
      ['Model prices', 'prices'],
      ['Spending limits', 'budgets'],
    ],
  },
  {
    area: 'admin',
    start: 'agent-policy',
    nav: 'Workspace admin',
    label: 'Agent policy',
    pages: [
      ['Policy', 'agent-policy'],
      ['Activity', 'agent-activity'],
    ],
  },
  {
    area: 'server',
    start: 'status',
    nav: 'Server admin',
    label: 'Server health',
    pages: [
      ['Updates and backups', 'status'],
      ['Capacity', 'capacity'],
    ],
  },
  {
    area: 'server',
    start: 'agents',
    nav: 'Server admin',
    label: 'AI and voice',
    pages: [
      ['Agents and tools', 'agents'],
      ['Voice', 'speech'],
    ],
  },
]

test.each(GROUPS)(
  'the $area $label group is one link whose pages are a row of links, current on each of them',
  async ({ area, start, nav, label, pages }) => {
    const [user, workspace] = roleFor(area)
    for (const [text, tab] of pages) {
      open(`/w/1/${area}/${tab}`, user, workspace)
      const row = within(await screen.findByRole('navigation', { name: label }))
      expect(row.getAllByRole('link').map((a) => [a.textContent, a.getAttribute('href')])).toEqual(
        pages.map(([name, id]) => [name, `/w/1/${area}/${id}`]),
      )
      expect(row.getByRole('link', { name: text }).getAttribute('aria-current')).toBe('page')
      const links = topLevel(nav)
      const head = links.filter(([name]) => name === label)
      expect(head.map(([, href]) => href)).toEqual([`/w/1/${area}/${start}`])
      for (const [, id] of pages.filter(([, id]) => id !== start)) {
        expect(links.map(([, href]) => href)).not.toContain(`/w/1/${area}/${id}`)
      }
      const link = within(screen.getByRole('navigation', { name: nav })).getByRole('link', { name: label })
      expect(link.getAttribute('aria-current')).toBe(tab === start ? 'page' : 'true')
      cleanup()
    }
  },
)

test('the personal and the workspace rows of a group stay in their own areas', async () => {
  open('/w/1/admin/cli-accounts', person, admin)
  const admins = within(await screen.findByRole('navigation', { name: 'AI and voice' }))
  expect(admins.getAllByRole('link').every((a) => a.getAttribute('href')?.startsWith('/w/1/admin/'))).toBe(true)
  cleanup()
  open('/w/1/settings/cli-accounts', person, admin)
  const own = within(await screen.findByRole('navigation', { name: 'AI and voice' }))
  expect(own.getAllByRole('link').every((a) => a.getAttribute('href')?.startsWith('/w/1/settings/'))).toBe(true)
  expect(own.queryByRole('link', { name: 'Spoken replies' })).toBeNull()
})

test('a page that is alone in its group has no row', async () => {
  for (const [area, tab] of [
    ['settings', 'profile'],
    ['settings', 'connections'],
    ['settings', 'search'],
    ['admin', 'search'],
    ['admin', 'storage'],
    ['server', 'email'],
    ['server', 'setup'],
  ] as const) {
    const [user, workspace] = roleFor(area)
    open(`/w/1/${area}/${tab}`, user, workspace)
    await screen.findByRole('heading', { level: 1 })
    expect(document.querySelector('.settings-subnav')).toBeNull()
    cleanup()
  }
})

test('the row of a group is reached by keyboard with the arrow keys, Home and End', async () => {
  open('/w/1/admin/providers', person, admin)
  const row = within(await screen.findByRole('navigation', { name: 'AI and voice' }))
  const links = row.getAllByRole('link')
  links[0].focus()
  fireEvent.keyDown(links[0], { key: 'End' })
  expect(document.activeElement).toBe(links[links.length - 1])
  fireEvent.keyDown(links[links.length - 1], { key: 'ArrowRight' })
  expect(document.activeElement).toBe(links[0])
  fireEvent.keyDown(links[0], { key: 'ArrowLeft' })
  expect(document.activeElement).toBe(links[links.length - 1])
  fireEvent.keyDown(links[links.length - 1], { key: 'Home' })
  expect(document.activeElement).toBe(links[0])
})

test('clicking through a row and Back return to the pages visited', async () => {
  open('/w/1/settings/profile', person, member)
  await heading('Profile')
  fireEvent.click(screen.getByRole('link', { name: 'Security' }))
  await heading('Security')
  fireEvent.click(within(screen.getByRole('navigation', { name: 'Security' })).getByRole('link', { name: 'Sessions' }))
  await heading('Sessions')
  expect(window.location.pathname).toBe('/w/1/settings/sessions')
  await act(async () => {
    window.history.back()
    await new Promise((resolve) => setTimeout(resolve, 20))
  })
  await heading('Security')
  expect(window.location.pathname).toBe('/w/1/settings/password')
})

test('the phone picker offers each group once and keeps it chosen on its pages', async () => {
  open('/w/1/server/capacity', operator, admin)
  await heading('Capacity')
  const picker = screen.getByRole('combobox', { name: 'Server admin page' }) as HTMLSelectElement
  expect(picker.value).toBe('status')
  const options = [...picker.options].map((o) => o.value)
  expect(options).toEqual([
    'status',
    'workspaces',
    'organization',
    'email',
    'signin',
    'retention',
    'network',
    'agents',
    'setup',
  ])
  fireEvent.change(picker, { target: { value: 'agents' } })
  await heading('AI and voice')
  expect(window.location.pathname).toBe('/w/1/server/agents')
})

test('the rows and links of the groups are translated', async () => {
  await act(() => setPreferences({ user: 'pt-BR' }))
  open('/w/1/admin/voice', person, admin)
  const row = within(await screen.findByRole('navigation', { name: 'IA e voz' }))
  expect(row.getAllByRole('link').map((a) => a.textContent)).toEqual([
    'Serviços de IA',
    'Agentes de programação',
    'Habilidades',
    'Agentes',
    'Ditado',
    'Respostas faladas',
    'Preços dos modelos',
    'Limites de gastos',
  ])
  cleanup()
  open('/w/1/settings/tokens', person, member)
  const security = within(await screen.findByRole('navigation', { name: 'Segurança' }))
  expect(security.getAllByRole('link').map((a) => a.textContent)).toEqual([
    'Senha e dois fatores',
    'Sessões',
    'Tokens de acesso',
  ])
  cleanup()
  open('/w/1/server/status', operator, admin)
  const health = within(await screen.findByRole('navigation', { name: 'Saúde do servidor' }))
  expect(health.getAllByRole('link').map((a) => a.textContent)).toEqual(['Atualizações e backups', 'Capacidade'])
})

test('the filter finds a group by its name and lists each of its pages', async () => {
  open('/w/1/settings/profile', operator, admin)
  const filter = await screen.findByRole('searchbox', { name: 'Find a settings page' })
  for (const [query, hrefs] of [
    ['security', ['/w/1/settings/password', '/w/1/settings/sessions', '/w/1/settings/tokens']],
    ['server health', ['/w/1/server/status', '/w/1/server/capacity']],
  ] as const) {
    fireEvent.change(filter, { target: { value: query } })
    const box = document.querySelector('.settings-results') as HTMLElement
    const found = within(box)
      .getAllByRole('link')
      .map((a) => a.getAttribute('href'))
    for (const href of hrefs) expect(found).toContain(href)
  }
})
