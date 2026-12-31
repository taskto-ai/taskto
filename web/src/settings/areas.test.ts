import { expect, test } from 'vitest'
import type { Me, Workspace } from '../api'
import {
  type Area,
  areasFor,
  destinationOf,
  findTab,
  navTabsOf,
  requestedTab,
  subTabsOf,
  TABS,
  tabsOf,
  whyUnavailable,
} from './areas'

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
const withComputers = (me: Me): Me => ({ ...me, computers: true })

const MAP: readonly [Area, string, string][] = [
  ['settings', 'profile', 'settings.groups.account'],
  ['settings', 'password', 'settings.groups.account'],
  ['settings', 'sessions', 'settings.groups.account'],
  ['settings', 'tokens', 'settings.groups.account'],
  ['settings', 'computers', 'settings.groups.account'],
  ['settings', 'data', 'settings.groups.account'],
  ['settings', 'notifications', 'settings.groups.yourWorkspace'],
  ['settings', 'chat-defaults', 'settings.groups.yourWorkspace'],
  ['settings', 'memory', 'settings.groups.yourWorkspace'],
  ['settings', 'providers', 'settings.groups.yourWorkspace'],
  ['settings', 'cli-accounts', 'settings.groups.yourWorkspace'],
  ['settings', 'keys', 'settings.groups.yourWorkspace'],
  ['settings', 'connections', 'settings.groups.yourWorkspace'],
  ['settings', 'skills', 'settings.groups.yourWorkspace'],
  ['settings', 'agent-profiles', 'settings.groups.yourWorkspace'],
  ['settings', 'search', 'settings.groups.yourWorkspace'],
  ['settings', 'dictation', 'settings.groups.yourWorkspace'],
  ['settings', 'budgets', 'settings.groups.yourWorkspace'],
  ['settings', 'agent-activity', 'settings.groups.yourWorkspace'],
  ['settings', 'storage', 'settings.groups.yourWorkspace'],
  ['settings', 'organization-members', 'settings.groups.yourWorkspace'],
  ['settings', 'install', 'settings.groups.help'],
  ['settings', 'about', 'settings.groups.help'],
  ['admin', 'general', 'settings.groups.workspace'],
  ['admin', 'members', 'settings.groups.workspace'],
  ['admin', 'spaces', 'settings.groups.workspace'],
  ['admin', 'audit', 'settings.groups.workspace'],
  ['admin', 'legal-holds', 'settings.groups.workspace'],
  ['admin', 'routines', 'settings.groups.workspace'],
  ['admin', 'export', 'settings.groups.workspace'],
  ['admin', 'starter-packs', 'settings.groups.workspace'],
  ['admin', 'providers', 'settings.groups.features'],
  ['admin', 'cli-accounts', 'settings.groups.features'],
  ['admin', 'skills', 'settings.groups.features'],
  ['admin', 'agent-profiles', 'settings.groups.features'],
  ['admin', 'search', 'settings.groups.features'],
  ['admin', 'dictation', 'settings.groups.features'],
  ['admin', 'voice', 'settings.groups.features'],
  ['admin', 'prices', 'settings.groups.features'],
  ['admin', 'budgets', 'settings.groups.features'],
  ['admin', 'storage', 'settings.groups.features'],
  ['admin', 'agent-policy', 'settings.groups.features'],
  ['admin', 'agent-activity', 'settings.groups.features'],
  ['admin', 'adoption', 'settings.groups.features'],
  ['admin', 'integrations', 'settings.groups.integrations'],
  ['admin', 'integration-approvals', 'settings.groups.integrations'],
  ['admin', 'integration-events', 'settings.groups.integrations'],
  ['server', 'status', 'settings.groups.running'],
  ['server', 'capacity', 'settings.groups.running'],
  ['server', 'workspaces', 'settings.groups.running'],
  ['server', 'organization', 'settings.groups.running'],
  ['server', 'email', 'settings.groups.configuration'],
  ['server', 'signin', 'settings.groups.configuration'],
  ['server', 'retention', 'settings.groups.configuration'],
  ['server', 'network', 'settings.groups.configuration'],
  ['server', 'agents', 'settings.groups.configuration'],
  ['server', 'speech', 'settings.groups.configuration'],
  ['server', 'setup', 'settings.groups.configuration'],
]

const ids = (area: Area, tabs: readonly { tab: string }[]) => tabs.map((x) => `${area}:${x.tab}`)

test('every destination keeps its area, id and group', () => {
  expect(TABS.map((x) => [x.area, x.tab, x.group])).toEqual(MAP)
})

test('the areas each role sees', () => {
  expect(areasFor(person, member)).toEqual(['settings'])
  expect(areasFor(person, admin)).toEqual(['settings', 'admin'])
  expect(areasFor(operator, member)).toEqual(['settings'])
  expect(areasFor(operator, admin)).toEqual(['settings', 'admin', 'server'])
})

test('the organization page is offered only to an org admin, in every area they can reach', () => {
  const orgAdmin: Me = { ...person, is_org_admin: true }
  expect(tabsOf('settings', person).map((x) => x.tab)).not.toContain('organization-members')
  expect(tabsOf('settings', orgAdmin).map((x) => x.tab)).toContain('organization-members')
  expect(findTab('organization-members', 'settings', ['settings'], person)).toBeUndefined()
  expect(findTab('organization-members', 'settings', ['settings'], orgAdmin)?.tab).toBe('organization-members')
  expect(
    whyUnavailable(person, 'settings', 'organization-members', requestedTab('settings', 'organization-members')),
  ).toBe('orgAdmin')
})

test('every tab of every area stays listed for a member, an admin and an operator', () => {
  const listed = (me: Me, workspace: Workspace) =>
    areasFor(me, workspace).flatMap((area) => ids(area, tabsOf(area, me)))
  const expected = (areas: readonly Area[], computers: boolean) =>
    MAP.filter(
      ([area, tab]) => areas.includes(area) && (tab !== 'computers' || computers) && tab !== 'organization-members',
    ).map(([area, tab]) => `${area}:${tab}`)
  expect(listed(person, member)).toEqual(expected(['settings'], false))
  expect(listed(withComputers(person), member)).toEqual(expected(['settings'], true))
  expect(listed(person, admin)).toEqual(expected(['settings', 'admin'], false))
  expect(listed(operator, admin)).toEqual(expected(['settings', 'admin', 'server'], false))
  expect(listed(withComputers(operator), admin)).toEqual(expected(['settings', 'admin', 'server'], true))
  expect(listed(operator, member)).toEqual(expected(['settings'], false))
})

test('every tab id resolves in its own area for the roles that may open it', () => {
  for (const [area, tab] of MAP) {
    const roles: [Me, Workspace][] =
      area === 'settings'
        ? [[{ ...withComputers(person), is_org_admin: true }, member]]
        : area === 'admin'
          ? [[withComputers(person), admin]]
          : [[withComputers(operator), admin]]
    for (const [me, workspace] of roles) {
      const found = findTab(tab, area, areasFor(me, workspace), me)
      expect([found?.area, found?.tab]).toEqual([area, tab])
      const asked = requestedTab(area, tab)
      expect([asked?.area, asked?.tab]).toEqual([area, tab])
    }
  }
})

test('a name shared by the personal and workspace areas opens the area that was asked for', () => {
  const areas = areasFor(person, admin)
  for (const tab of [
    'providers',
    'cli-accounts',
    'skills',
    'agent-profiles',
    'search',
    'dictation',
    'budgets',
    'agent-activity',
    'storage',
  ]) {
    expect(findTab(tab, 'settings', areas, person)?.area).toBe('settings')
    expect(findTab(tab, 'admin', areas, person)?.area).toBe('admin')
    expect(findTab(tab, 'server', areas, person)?.area).toBe('settings')
  }
  expect(findTab('providers', 'admin', ['settings'], person)?.area).toBe('settings')
})

test('former tab names still open their tabs', () => {
  const areas = areasFor(operator, admin)
  for (const [old, now] of [
    ['server', 'email'],
    ['limits', 'retention'],
    ['host', 'setup'],
  ]) {
    expect(findTab(old, 'server', areas, operator)?.tab).toBe(now)
    expect(requestedTab('server', old)?.tab).toBe(now)
    expect(findTab(old, 'server', ['settings'], person)).toBeUndefined()
  }
})

test('a tab the role cannot open is not found, and the reason says why', () => {
  const settingsOnly = areasFor(person, member)
  expect(findTab('members', 'admin', settingsOnly, person)).toBeUndefined()
  expect(findTab('integration-approvals', 'admin', settingsOnly, person)).toBeUndefined()
  expect(findTab('integration-events', 'admin', areasFor(operator, member), operator)).toBeUndefined()
  expect(findTab('status', 'server', areasFor(person, admin), person)).toBeUndefined()
  expect(findTab('computers', 'settings', settingsOnly, person)).toBeUndefined()
  expect(findTab('nothing', 'settings', settingsOnly, person)).toBeUndefined()
  expect(findTab(undefined, 'settings', settingsOnly, person)).toBeUndefined()
  const why = (me: Me, area: Area, tab: string | undefined) => whyUnavailable(me, area, tab, requestedTab(area, tab))
  expect(why(person, 'admin', 'integration-approvals')).toBe('admin')
  expect(why(person, 'admin', 'integration-events')).toBe('admin')
  expect(why(person, 'server', 'status')).toBe('operator')
  expect(why(operator, 'server', 'status')).toBe('operatorMember')
  expect(why(person, 'settings', 'computers')).toBe('computers')
  expect(why(person, 'settings', 'nothing')).toBe('unknown')
})

test('every page is a top-level link or a page of exactly one top-level link, for every role', () => {
  const roles: [Me, readonly Area[]][] = [
    [withComputers(person), ['settings']],
    [withComputers(operator), ['settings', 'admin', 'server']],
  ]
  for (const [me, areas] of roles) {
    for (const area of areas) {
      const nav = navTabsOf(area, me)
      const covered = nav.flatMap((x) => {
        const pages = subTabsOf(area, x.tab)
        return pages.length === 0 ? [x] : pages
      })
      expect(covered.map((x) => x.tab).sort()).toEqual(
        tabsOf(area, me)
          .map((x) => x.tab)
          .sort(),
      )
      for (const x of tabsOf(area, me)) expect(nav.some((n) => n.tab === destinationOf(x))).toBe(true)
    }
  }
})
