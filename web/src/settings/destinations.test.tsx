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

const OUTSIDE: readonly [string, string, string][] = [
  ['integrations', 'Outside services', 'Outside services'],
  ['integration-approvals', 'App requests', 'App requests'],
  ['integration-events', 'Service activity', 'Service activity'],
]

test.each(OUTSIDE)('an admin opens /w/1/admin/%s and sees it as the current page', async (id, _link, title) => {
  open(`/w/1/admin/${id}`, person, admin)
  await heading(title)
  expect(window.location.pathname).toBe(`/w/1/admin/${id}`)
  const current = [...document.querySelectorAll(`a[href="/w/1/admin/${id}"]`)].filter(
    (a) => a.getAttribute('aria-current') === 'page',
  )
  expect(current.length).toBeGreaterThan(0)
  for (const [other] of OUTSIDE.filter(([x]) => x !== id)) {
    expect(document.querySelectorAll(`a[href="/w/1/admin/${other}"]`).length).toBeGreaterThan(0)
  }
})

test('an operator who administers the workspace opens the same three pages', async () => {
  for (const [id, , title] of OUTSIDE) {
    open(`/w/1/admin/${id}`, operator, admin)
    await heading(title)
    expect(window.location.pathname).toBe(`/w/1/admin/${id}`)
    cleanup()
  }
})

test('the three pages are reached by clicking, and Back and Forward walk through them', async () => {
  open('/w/1/admin/general', person, admin)
  await heading('General')
  for (const [id, link, title] of OUTSIDE) {
    fireEvent.click(await screen.findByRole('link', { name: link }))
    await heading(title)
    expect(window.location.pathname).toBe(`/w/1/admin/${id}`)
  }
  for (const [id, , title] of [...OUTSIDE].reverse().slice(1)) {
    await act(async () => {
      window.history.back()
      await new Promise((resolve) => setTimeout(resolve, 20))
    })
    await heading(title)
    expect(window.location.pathname).toBe(`/w/1/admin/${id}`)
  }
  await act(async () => {
    window.history.forward()
    await new Promise((resolve) => setTimeout(resolve, 20))
  })
  await heading('App requests')
  expect(window.location.pathname).toBe('/w/1/admin/integration-approvals')
})

test.each(OUTSIDE)('a member who opens /w/1/admin/%s lands on Profile with the reason', async (id) => {
  open(`/w/1/admin/${id}`, person, member)
  await waitFor(() => expect(window.location.pathname).toBe('/w/1/settings/profile'))
  expect(screen.getByText(/Only workspace admins can open this page/)).toBeTruthy()
  expect(screen.getByRole('heading', { name: 'Profile', level: 1 })).toBeTruthy()
  expect(document.querySelector(`a[href="/w/1/admin/${id}"]`)).toBeNull()
})

test.each(OUTSIDE)('the same pages are named in /w/1/settings/%s only as a redirect for a member', async (id) => {
  open(`/w/1/settings/${id}`, person, member)
  await waitFor(() => expect(window.location.pathname).toBe('/w/1/settings/profile'))
  expect(screen.getByText(/Only workspace admins can open this page/)).toBeTruthy()
})

test('an admin who asks for the pages under Settings is sent to the admin area', async () => {
  for (const [id, , title] of OUTSIDE) {
    open(`/w/1/settings/${id}`, person, admin)
    await waitFor(() => expect(window.location.pathname).toBe(`/w/1/admin/${id}`))
    await heading(title)
    cleanup()
  }
})

test('the page filter finds each of the three pages in English and in Brazilian Portuguese', async () => {
  open('/w/1/admin/general', person, admin)
  const filter = await screen.findByRole('searchbox', { name: 'Find a settings page' })
  for (const [query, id] of [
    ['outside services', 'integrations'],
    ['app requests', 'integration-approvals'],
    ['activity', 'integration-events'],
  ]) {
    fireEvent.change(filter, { target: { value: query } })
    const box = document.querySelector('.settings-results') as HTMLElement
    const hrefs = within(box)
      .getAllByRole('link')
      .map((a) => a.getAttribute('href'))
    expect(hrefs).toContain(`/w/1/admin/${id}`)
  }
  cleanup()
  await act(() => setPreferences({ user: 'pt-BR' }))
  open('/w/1/admin/general', person, admin)
  const filtro = await screen.findByRole('searchbox')
  for (const [query, id] of [
    ['serviços externos', 'integrations'],
    ['solicitações de apps', 'integration-approvals'],
    ['atividade', 'integration-events'],
  ]) {
    fireEvent.change(filtro, { target: { value: query } })
    const box = document.querySelector('.settings-results') as HTMLElement
    const hrefs = within(box)
      .getAllByRole('link')
      .map((a) => a.getAttribute('href'))
    expect(hrefs).toContain(`/w/1/admin/${id}`)
  }
})

test('a member is never offered the three pages by the filter', async () => {
  open('/w/1/settings/profile', person, member)
  const filter = await screen.findByRole('searchbox', { name: 'Find a settings page' })
  for (const query of ['outside services', 'app requests', 'activity']) {
    fireEvent.change(filter, { target: { value: query } })
    const box = document.querySelector('.settings-results') as HTMLElement
    expect(box.querySelector('a[href*="/admin/integration"]')).toBeNull()
  }
})

const topLevel = (name: string) =>
  within(screen.getByRole('navigation', { name }))
    .getAllByRole('link')
    .map((a) => a.getAttribute('href'))

test('the admin area lists Outside services once, and its three pages are a sub-navigation', async () => {
  open('/w/1/admin/integration-events', person, admin)
  await heading('Service activity')
  const top = topLevel('Workspace admin')
  expect(top).toContain('/w/1/admin/integrations')
  expect(top).not.toContain('/w/1/admin/integration-approvals')
  expect(top).not.toContain('/w/1/admin/integration-events')
  expect(top).toHaveLength(13)
  const parent = within(screen.getByRole('navigation', { name: 'Workspace admin' })).getByRole('link', {
    name: 'Outside services',
  })
  expect(parent.getAttribute('aria-current')).toBe('page')
  const sub = within(screen.getByRole('navigation', { name: 'Outside services' }))
  expect(sub.getAllByRole('link').map((a) => [a.textContent, a.getAttribute('href')])).toEqual([
    ['Services', '/w/1/admin/integrations'],
    ['App requests', '/w/1/admin/integration-approvals'],
    ['Service activity', '/w/1/admin/integration-events'],
  ])
  expect(sub.getByRole('link', { name: 'Service activity' }).getAttribute('aria-current')).toBe('page')
  expect(sub.getByRole('link', { name: 'Services' }).getAttribute('aria-current')).toBeNull()
})

test('the sub-navigation is reached by keyboard with the arrow keys, Home and End', async () => {
  open('/w/1/admin/integrations', person, admin)
  await heading('Outside services')
  const sub = within(screen.getByRole('navigation', { name: 'Outside services' }))
  const [first, second, third] = sub.getAllByRole('link')
  first.focus()
  fireEvent.keyDown(first, { key: 'ArrowRight' })
  expect(document.activeElement).toBe(second)
  fireEvent.keyDown(second, { key: 'End' })
  expect(document.activeElement).toBe(third)
  fireEvent.keyDown(third, { key: 'ArrowRight' })
  expect(document.activeElement).toBe(first)
  fireEvent.keyDown(first, { key: 'ArrowLeft' })
  expect(document.activeElement).toBe(third)
  fireEvent.keyDown(third, { key: 'Home' })
  expect(document.activeElement).toBe(first)
})

test('pages with no siblings have no sub-navigation', async () => {
  open('/w/1/admin/members', person, admin)
  await heading('Members')
  expect(screen.queryByRole('navigation', { name: 'Outside services' })).toBeNull()
  cleanup()
  open('/w/1/settings/profile', person, admin)
  await heading('Profile')
  expect(screen.queryByRole('navigation', { name: 'Outside services' })).toBeNull()
})

test('the phone picker offers Outside services once and keeps it chosen on its sub-pages', async () => {
  open('/w/1/admin/integration-approvals', person, admin)
  await heading('App requests')
  const picker = screen.getByRole('combobox', { name: 'Workspace admin page' }) as HTMLSelectElement
  expect(picker.value).toBe('integrations')
  const options = [...picker.options].map((o) => o.value)
  expect(options).toContain('integrations')
  expect(options).not.toContain('integration-approvals')
  expect(options).not.toContain('integration-events')
  fireEvent.change(picker, { target: { value: 'general' } })
  await heading('General')
  expect(window.location.pathname).toBe('/w/1/admin/general')
})

test('the top-level pages per role', async () => {
  const counts: [Me, Workspace, string, string, number][] = [
    [person, member, '/w/1/settings/profile', 'Settings', 15],
    [person, admin, '/w/1/admin/general', 'Workspace admin', 13],
    [operator, admin, '/w/1/server/status', 'Server admin', 9],
  ]
  for (const [user, workspace, path, name, count] of counts) {
    open(path, user, workspace)
    await waitFor(() => expect(topLevel(name)).toHaveLength(count))
    cleanup()
  }
})

test('the sub-navigation is translated', async () => {
  await act(() => setPreferences({ user: 'pt-BR' }))
  open('/w/1/admin/integration-approvals', person, admin)
  const sub = within(await screen.findByRole('navigation', { name: 'Serviços externos' }))
  expect(sub.getAllByRole('link').map((a) => a.textContent)).toEqual([
    'Serviços',
    'Solicitações de apps',
    'Atividade dos serviços',
  ])
  expect(sub.getByRole('link', { name: 'Solicitações de apps' }).getAttribute('aria-current')).toBe('page')
})
