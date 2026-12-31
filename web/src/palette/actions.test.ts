import { afterEach, expect, test, vi } from 'vitest'
import type { Me, Workspace } from '../api'
import { setPreferences, t } from '../i18n'
import { actionMatches, paletteActions } from './actions'

afterEach(async () => {
  await setPreferences({ user: null })
})

const member: Workspace = { id: 1, name: 'Home', role: 'member' }
const admin: Workspace = { ...member, role: 'admin' }
const me: Me = {
  user: { id: 1, email: 'person@example.test', name: 'Person' },
  workspaces: [member],
  can_create_workspace: false,
  has_password: true,
  password_login: true,
  is_operator: false,
}
const personal = [
  'profile',
  'password',
  'sessions',
  'tokens',
  'data',
  'notifications',
  'chat-defaults',
  'memory',
  'providers',
  'cli-accounts',
  'keys',
  'connections',
  'skills',
  'agent-profiles',
  'search',
  'dictation',
  'budgets',
  'agent-activity',
  'storage',
  'install',
  'about',
]
const workspaceTabs = [
  'general',
  'members',
  'spaces',
  'audit',
  'legal-holds',
  'routines',
  'export',
  'starter-packs',
  'providers',
  'cli-accounts',
  'skills',
  'agent-profiles',
  'search',
  'dictation',
  'voice',
  'prices',
  'budgets',
  'storage',
  'agent-policy',
  'agent-activity',
  'adoption',
  'integrations',
  'integration-approvals',
  'integration-events',
]
const server = [
  'status',
  'capacity',
  'workspaces',
  'organization',
  'email',
  'signin',
  'retention',
  'network',
  'agents',
  'speech',
  'setup',
]
const ids = (area: string, tabs: string[]) => tabs.map((tab) => `settings:${area}:${tab}`)

test('settings discovery follows the member, admin and operator gates', () => {
  const settings = (person: Me, workspace: Workspace) =>
    paletteActions(person, workspace, 'home')
      .filter((a) => a.id.startsWith('settings:'))
      .map((a) => a.id)
  expect(settings(me, member)).toEqual(ids('settings', personal))
  expect(settings(me, admin)).toEqual([...ids('settings', personal), ...ids('admin', workspaceTabs)])
  expect(settings({ ...me, is_operator: true, computers: true }, admin)).toEqual([
    ...ids('settings', [...personal.slice(0, 4), 'computers', ...personal.slice(4)]),
    ...ids('admin', workspaceTabs),
    ...ids('server', server),
  ])
  expect(settings({ ...me, is_operator: true }, member)).toEqual(ids('settings', personal))
  expect(settings({ ...me, is_org_admin: true }, member)).toEqual(
    ids('settings', [...personal.slice(0, -2), 'organization-members', ...personal.slice(-2)]),
  )
})

test('settings and sidebar names and former names are searchable in both locales', async () => {
  const actions = paletteActions(me, member, 'home')
  for (const [query, id] of [
    ['library', 'goKnowledge'],
    ['knowledge base', 'goKnowledge'],
    ['inbox', 'goInbox'],
    ['coding agents', 'settings:settings:cli-accounts'],
    ['cloud files', 'settings:settings:connections'],
    ['two-factor', 'settings:settings:password'],
  ]) {
    expect(actions.filter((a) => actionMatches(a, query, t)).map((a) => a.id)).toContain(id)
  }
  await setPreferences({ user: 'pt-BR' })
  for (const [query, id] of [
    ['biblioteca', 'goKnowledge'],
    ['configuracoes', 'goSettings'],
    ['agentes de programação', 'settings:settings:cli-accounts'],
  ]) {
    expect(actions.filter((a) => actionMatches(a, query, t)).map((a) => a.id)).toContain(id)
  }
})

test('Files & Docs searches by its name and opens the landing page', () => {
  const action = paletteActions(me, member, 'home').find((item) => item.id === 'goKnowledge')
  expect(action).toBeDefined()
  if (!action) return
  expect(actionMatches(action, 'library', t)).toBe(true)
  const open = vi.fn()
  action.run({ workspace: 1, section: 'home', open, close: vi.fn(), setTheme: vi.fn() })
  expect(open).toHaveBeenCalledWith('/w/1/knowledge')
})

test('former aliases still find their settings in both locales', async () => {
  const actions = paletteActions(me, admin, 'home')
  const find = (query: string) => actions.filter((a) => actionMatches(a, query, t)).map((a) => a.id)
  expect(find('devices')).toContain('settings:settings:sessions')
  expect(find('keys')).toContain('settings:settings:tokens')
  expect(find('people')).toContain('settings:admin:members')
  expect(find('shared')).toContain('settings:admin:spaces')
  await setPreferences({ user: 'pt-BR' })
  expect(find('dispositivos')).toContain('settings:settings:sessions')
  expect(find('chaves')).toContain('settings:settings:tokens')
  expect(find('pessoas')).toContain('settings:admin:members')
  expect(find('compartilhados')).toContain('settings:admin:spaces')
})

test('the displayed title of a settings action matches as a whole', () => {
  const action = paletteActions(me, member, 'home').find((a) => a.id === 'settings:settings:profile')
  expect(action).toBeDefined()
  if (!action) return
  expect(actionMatches(action, 'Profile (Settings)', t)).toBe(true)
  expect(actionMatches(action, 'Profile (Server admin)', t)).toBe(false)
})

test('a settings action opens its own area and tab', () => {
  const action = paletteActions({ ...me, is_operator: true }, admin, 'home').find(
    (a) => a.id === 'settings:server:email',
  )
  expect(action).toBeDefined()
  if (!action) throw new Error('Missing server email action')
  let path = ''
  action.run({
    workspace: 1,
    section: 'home',
    open: (value) => {
      path = value
    },
    close: () => {},
    setTheme: () => {},
  })
  expect(path).toBe('/w/1/server/email')
})

test('settings actions match old and new names in both languages', async () => {
  for (const [language, queries] of [
    [
      'en',
      [
        ['settings:settings:providers', 'provider', 'AI services', '/w/1/settings/providers'],
        ['settings:settings:cli-accounts', 'CLI', 'Coding agents', '/w/1/settings/cli-accounts'],
        ['settings:settings:connections', 'connections', 'Cloud files', '/w/1/settings/connections'],
      ],
    ],
    [
      'pt-BR',
      [
        ['settings:settings:providers', 'provedor', 'serviços de IA', '/w/1/settings/providers'],
        ['settings:settings:cli-accounts', 'CLI', 'agentes de programação', '/w/1/settings/cli-accounts'],
        ['settings:settings:connections', 'conexões', 'arquivos na nuvem', '/w/1/settings/connections'],
      ],
    ],
  ] as const) {
    await setPreferences({ user: language })
    const actions = paletteActions(me, member, 'home')
    for (const [id, oldName, newName, route] of queries) {
      const action = actions.find((item) => item.id === id)
      if (!action) throw new Error(`Missing action ${id}`)
      expect(actionMatches(action, oldName, t)).toBe(true)
      expect(actionMatches(action, newName, t)).toBe(true)
      const open = vi.fn()
      await action.run({ workspace: 1, section: 'home', open, close: vi.fn(), setTheme: vi.fn() })
      expect(open).toHaveBeenCalledWith(route)
    }
  }
})
