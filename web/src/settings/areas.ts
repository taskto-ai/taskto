import { createContext } from 'react'
import type { Me, Workspace } from '../api'
import type { Key } from '../i18n'
import type { SettingGroup } from './serverSettings'

export type Area = 'settings' | 'admin' | 'server'

export const AREAS: readonly Area[] = ['settings', 'admin', 'server']

export const AreaContext = createContext<Area>('settings')
export const TwinContext = createContext<{ tab: Tab; workspace: number; admin: boolean } | null>(null)
export const SettingsNoticeContext = createContext<string | null>(null)

export type Scope = 'mine' | 'workspace'

export type Tab =
  | 'general'
  | 'members'
  | 'spaces'
  | 'audit'
  | 'legal-holds'
  | 'routines'
  | 'providers'
  | 'integrations'
  | 'integration-approvals'
  | 'integration-events'
  | 'keys'
  | 'connections'
  | 'cli-accounts'
  | 'skills'
  | 'chat-defaults'
  | 'memory'
  | 'agent-profiles'
  | 'search'
  | 'dictation'
  | 'voice'
  | 'notifications'
  | 'profile'
  | 'password'
  | 'sessions'
  | 'data'
  | 'tokens'
  | 'computers'
  | 'storage'
  | 'install'
  | 'about'
  | 'status'
  | 'capacity'
  | 'prices'
  | 'budgets'
  | 'agent-policy'
  | 'agent-activity'
  | 'adoption'
  | 'workspaces'
  | 'organization'
  | 'organization-members'
  | 'export'
  | 'starter-packs'
  | SettingGroup

export const twins: Partial<Record<Tab, { mine: Key; workspace: Key; mineHelp: Key; workspaceHelp: Key }>> = {
  providers: {
    mine: 'settings.scope.yourProviders',
    workspace: 'settings.scope.workspaceProviders',
    mineHelp: 'settings.scope.providersMine',
    workspaceHelp: 'settings.scope.providersWorkspace',
  },
  'cli-accounts': {
    mine: 'settings.scope.yourCliAccounts',
    workspace: 'settings.scope.workspaceCliAccounts',
    mineHelp: 'settings.scope.cliMine',
    workspaceHelp: 'settings.scope.cliWorkspace',
  },
  'agent-profiles': {
    mine: 'settings.agents.title',
    workspace: 'settings.agents.title',
    mineHelp: 'settings.agents.help',
    workspaceHelp: 'settings.agents.help',
  },
  skills: {
    mine: 'settings.scope.yourSkills',
    workspace: 'settings.scope.workspaceSkills',
    mineHelp: 'settings.scope.skillsMine',
    workspaceHelp: 'settings.scope.skillsWorkspace',
  },
  search: {
    mine: 'settings.scope.yourSearch',
    workspace: 'settings.scope.workspaceSearch',
    mineHelp: 'settings.scope.searchMine',
    workspaceHelp: 'settings.scope.searchWorkspace',
  },
  dictation: {
    mine: 'settings.scope.yourDictation',
    workspace: 'settings.scope.workspaceDictation',
    mineHelp: 'settings.scope.dictationMine',
    workspaceHelp: 'settings.scope.dictationWorkspace',
  },
  budgets: {
    mine: 'settings.scope.yourBudgets',
    workspace: 'settings.scope.workspaceBudgets',
    mineHelp: 'settings.scope.budgetsMine',
    workspaceHelp: 'settings.scope.budgetsWorkspace',
  },
  'agent-activity': {
    mine: 'settings.agentActivity.mine.title',
    workspace: 'settings.tabs.agentActivity',
    mineHelp: 'settings.agentActivity.mine.help',
    workspaceHelp: 'settings.agentActivity.help',
  },
  storage: {
    mine: 'settings.scope.yourStorage',
    workspace: 'settings.scope.workspaceStorage',
    mineHelp: 'settings.scope.storageMine',
    workspaceHelp: 'settings.scope.storageWorkspace',
  },
}

export type TabInfo = {
  tab: Tab
  label: Key
  area: Area
  group: Key
  computers?: boolean
  orgAdmin?: boolean
  parent?: Tab
}

export const TABS: readonly TabInfo[] = [
  { tab: 'profile', label: 'settings.tabs.profile', area: 'settings', group: 'settings.groups.account' },
  { tab: 'password', label: 'settings.tabs.password', area: 'settings', group: 'settings.groups.account' },
  {
    tab: 'sessions',
    label: 'settings.tabs.sessions',
    area: 'settings',
    group: 'settings.groups.account',
    parent: 'password',
  },
  {
    tab: 'tokens',
    label: 'settings.tabs.tokens',
    area: 'settings',
    group: 'settings.groups.account',
    parent: 'password',
  },
  {
    tab: 'computers',
    label: 'settings.tabs.computers',
    area: 'settings',
    group: 'settings.groups.account',
    computers: true,
  },
  { tab: 'data', label: 'settings.tabs.data', area: 'settings', group: 'settings.groups.account' },
  {
    tab: 'notifications',
    label: 'settings.tabs.notifications',
    area: 'settings',
    group: 'settings.groups.yourWorkspace',
  },
  {
    tab: 'chat-defaults',
    label: 'settings.chatDefaults.title',
    area: 'settings',
    group: 'settings.groups.yourWorkspace',
  },
  { tab: 'memory', label: 'settings.memory.title', area: 'settings', group: 'settings.groups.yourWorkspace' },
  { tab: 'providers', label: 'settings.scope.yourProviders', area: 'settings', group: 'settings.groups.yourWorkspace' },
  {
    tab: 'cli-accounts',
    label: 'settings.scope.yourCliAccounts',
    area: 'settings',
    group: 'settings.groups.yourWorkspace',
    parent: 'providers',
  },
  { tab: 'keys', label: 'settings.keys.title', area: 'settings', group: 'settings.groups.yourWorkspace' },
  { tab: 'connections', label: 'settings.tabs.connections', area: 'settings', group: 'settings.groups.yourWorkspace' },
  {
    tab: 'skills',
    label: 'settings.scope.yourSkills',
    area: 'settings',
    group: 'settings.groups.yourWorkspace',
    parent: 'providers',
  },
  {
    tab: 'agent-profiles',
    label: 'settings.agents.title',
    area: 'settings',
    group: 'settings.groups.yourWorkspace',
    parent: 'providers',
  },
  { tab: 'search', label: 'settings.scope.yourSearch', area: 'settings', group: 'settings.groups.yourWorkspace' },
  {
    tab: 'dictation',
    label: 'settings.scope.yourDictation',
    area: 'settings',
    group: 'settings.groups.yourWorkspace',
    parent: 'providers',
  },
  {
    tab: 'budgets',
    label: 'settings.scope.yourBudgets',
    area: 'settings',
    group: 'settings.groups.yourWorkspace',
    parent: 'providers',
  },
  {
    tab: 'agent-activity',
    label: 'settings.agentActivity.mine.title',
    area: 'settings',
    group: 'settings.groups.yourWorkspace',
    parent: 'providers',
  },
  { tab: 'storage', label: 'settings.scope.yourStorage', area: 'settings', group: 'settings.groups.yourWorkspace' },
  {
    tab: 'organization-members',
    label: 'settings.tabs.organization',
    area: 'settings',
    group: 'settings.groups.yourWorkspace',
    orgAdmin: true,
  },
  { tab: 'install', label: 'settings.tabs.install', area: 'settings', group: 'settings.groups.help' },
  { tab: 'about', label: 'settings.tabs.about', area: 'settings', group: 'settings.groups.help' },
  { tab: 'general', label: 'settings.tabs.general', area: 'admin', group: 'settings.groups.workspace' },
  { tab: 'members', label: 'settings.tabs.members', area: 'admin', group: 'settings.groups.workspace' },
  { tab: 'spaces', label: 'settings.tabs.spaces', area: 'admin', group: 'settings.groups.workspace' },
  { tab: 'audit', label: 'settings.tabs.audit', area: 'admin', group: 'settings.groups.workspace' },
  {
    tab: 'legal-holds',
    label: 'settings.tabs.legalHolds',
    area: 'admin',
    group: 'settings.groups.workspace',
    parent: 'audit',
  },
  { tab: 'routines', label: 'settings.tabs.routines', area: 'admin', group: 'settings.groups.workspace' },
  { tab: 'export', label: 'settings.tabs.export', area: 'admin', group: 'settings.groups.workspace' },
  {
    tab: 'starter-packs',
    label: 'settings.tabs.starterPacks',
    area: 'admin',
    group: 'settings.groups.workspace',
  },
  { tab: 'providers', label: 'settings.scope.workspaceProviders', area: 'admin', group: 'settings.groups.features' },
  {
    tab: 'cli-accounts',
    label: 'settings.scope.workspaceCliAccounts',
    area: 'admin',
    group: 'settings.groups.features',
    parent: 'providers',
  },
  {
    tab: 'skills',
    label: 'settings.scope.workspaceSkills',
    area: 'admin',
    group: 'settings.groups.features',
    parent: 'providers',
  },
  {
    tab: 'agent-profiles',
    label: 'settings.agents.title',
    area: 'admin',
    group: 'settings.groups.features',
    parent: 'providers',
  },
  { tab: 'search', label: 'settings.scope.workspaceSearch', area: 'admin', group: 'settings.groups.features' },
  {
    tab: 'dictation',
    label: 'settings.scope.workspaceDictation',
    area: 'admin',
    group: 'settings.groups.features',
    parent: 'providers',
  },
  { tab: 'voice', label: 'settings.tabs.voice', area: 'admin', group: 'settings.groups.features', parent: 'providers' },
  {
    tab: 'prices',
    label: 'settings.tabs.prices',
    area: 'admin',
    group: 'settings.groups.features',
    parent: 'providers',
  },
  {
    tab: 'budgets',
    label: 'settings.scope.workspaceBudgets',
    area: 'admin',
    group: 'settings.groups.features',
    parent: 'providers',
  },
  { tab: 'storage', label: 'settings.scope.workspaceStorage', area: 'admin', group: 'settings.groups.features' },
  { tab: 'agent-policy', label: 'settings.tabs.agentPolicy', area: 'admin', group: 'settings.groups.features' },
  {
    tab: 'agent-activity',
    label: 'settings.tabs.agentActivity',
    area: 'admin',
    group: 'settings.groups.features',
    parent: 'agent-policy',
  },
  { tab: 'adoption', label: 'settings.tabs.adoption', area: 'admin', group: 'settings.groups.features' },
  { tab: 'integrations', label: 'settings.tabs.integrations', area: 'admin', group: 'settings.groups.integrations' },
  {
    tab: 'integration-approvals',
    label: 'settings.tabs.integrationApprovals',
    area: 'admin',
    group: 'settings.groups.integrations',
    parent: 'integrations',
  },
  {
    tab: 'integration-events',
    label: 'settings.tabs.integrationEvents',
    area: 'admin',
    group: 'settings.groups.integrations',
    parent: 'integrations',
  },
  { tab: 'status', label: 'settings.tabs.status', area: 'server', group: 'settings.groups.running' },
  {
    tab: 'capacity',
    label: 'settings.tabs.capacity',
    area: 'server',
    group: 'settings.groups.running',
    parent: 'status',
  },
  { tab: 'workspaces', label: 'settings.tabs.workspaceDirectory', area: 'server', group: 'settings.groups.running' },
  { tab: 'organization', label: 'settings.tabs.organization', area: 'server', group: 'settings.groups.running' },
  { tab: 'email', label: 'settings.server.groups.email', area: 'server', group: 'settings.groups.configuration' },
  { tab: 'signin', label: 'settings.server.groups.signin', area: 'server', group: 'settings.groups.configuration' },
  {
    tab: 'retention',
    label: 'settings.server.groups.retention',
    area: 'server',
    group: 'settings.groups.configuration',
  },
  { tab: 'network', label: 'settings.server.groups.network', area: 'server', group: 'settings.groups.configuration' },
  { tab: 'agents', label: 'settings.server.groups.agents', area: 'server', group: 'settings.groups.configuration' },
  {
    tab: 'speech',
    label: 'settings.server.groups.speech',
    area: 'server',
    group: 'settings.groups.configuration',
    parent: 'agents',
  },
  { tab: 'setup', label: 'settings.server.groups.setup', area: 'server', group: 'settings.groups.configuration' },
]

const MOVED: Readonly<Record<string, Tab>> = { server: 'email', limits: 'retention', host: 'setup' }

export function areasFor(me: Me, workspace: Workspace): Area[] {
  const admin = workspace.role === 'admin'
  return AREAS.filter((a) => a === 'settings' || (admin && (a === 'admin' || me.is_operator === true)))
}

const offered = (x: TabInfo, me: Me) =>
  (!x.computers || me.computers === true) && (!x.orgAdmin || me.is_org_admin === true)

export function tabsOf(area: Area, me: Me): TabInfo[] {
  return TABS.filter((x) => x.area === area && offered(x, me))
}

export function navTabsOf(area: Area, me: Me): TabInfo[] {
  return tabsOf(area, me).filter((x) => x.parent === undefined)
}

export const destinationOf = (info: TabInfo): Tab => info.parent ?? info.tab

export const SUBTAB_LABELS: Partial<Record<Tab, Key>> = {
  integrations: 'settings.tabs.integrationServices',
  providers: 'settings.tabs.providers',
  'cli-accounts': 'settings.tabs.cliAccounts',
  skills: 'settings.tabs.skills',
  'agent-profiles': 'settings.agents.title',
  dictation: 'settings.tabs.dictation',
  voice: 'settings.tabs.voice',
  prices: 'settings.tabs.prices',
  budgets: 'settings.tabs.budgets',
  audit: 'settings.tabs.auditSubtab',
  'legal-holds': 'settings.tabs.legalHolds',
  'agent-policy': 'settings.tabs.agentPolicySubtab',
  'agent-activity': 'settings.tabs.agentActivitySubtab',
  password: 'settings.tabs.passwordSubtab',
  sessions: 'settings.tabs.sessions',
  tokens: 'settings.tabs.tokens',
  status: 'settings.tabs.status',
  capacity: 'settings.tabs.capacity',
  agents: 'settings.server.groups.agents',
  speech: 'settings.server.groups.speech',
}

const DESTINATION_LABELS: Partial<Record<Tab, Key>> = {
  integrations: 'settings.tabs.integrations',
  providers: 'settings.tabs.aiAndVoice',
  agents: 'settings.tabs.aiAndVoice',
  password: 'settings.tabs.security',
  status: 'settings.tabs.serverHealth',
}

export const destinationLabel = (info: TabInfo): Key => DESTINATION_LABELS[destinationOf(info)] ?? info.label

export function subTabsOf(area: Area, tab: Tab): TabInfo[] {
  const destination = TABS.find((x) => x.area === area && x.tab === tab)
  if (!destination) return []
  const head = destination.parent ?? destination.tab
  const members = TABS.filter((x) => x.area === area && (x.tab === head || x.parent === head))
  return members.length > 1 ? members : []
}

export function findTab(name: string | undefined, area: Area, areas: readonly Area[], me: Me): TabInfo | undefined {
  if (name === undefined) return undefined
  const wanted = MOVED[name] ?? name
  const found = TABS.filter((x) => x.tab === wanted && areas.includes(x.area) && offered(x, me))
  return found.find((x) => x.area === area) ?? found[0]
}

export type Unavailable = 'admin' | 'operator' | 'operatorMember' | 'computers' | 'orgAdmin' | 'unknown'

export function requestedTab(area: Area, tab: string | undefined): TabInfo | undefined {
  if (tab === undefined) return undefined
  const name = MOVED[tab] ?? tab
  const named = TABS.filter((x) => x.tab === name)
  return named.find((x) => x.area === area) ?? named[0]
}

export function whyUnavailable(
  me: Me,
  area: Area,
  tab: string | undefined,
  requested: TabInfo | undefined,
): Unavailable {
  if (tab !== undefined && !requested) return 'unknown'
  if (requested?.computers && !me.computers) return 'computers'
  if (requested?.orgAdmin && !me.is_org_admin) return 'orgAdmin'
  const gate = requested?.area ?? area
  if (gate === 'server') return me.is_operator === true ? 'operatorMember' : 'operator'
  return gate === 'admin' ? 'admin' : 'unknown'
}
