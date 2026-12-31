import type { Key, Params } from '../i18n'
import { fold } from '../palette/fold'
import { BRAND, SECTION_LABEL } from '../shell/nav'
import { type Area, destinationLabel, type Tab, type TabInfo, twins } from './areas'
import { GLOSSARY_FILE } from './glossary'
import { SCREEN_SETTING_NAMES, type SettingName, settingGroup } from './serverSettings'

export type Text = (key: Key, params?: Params) => string

export const TAB_WORDS: Partial<Record<Tab, Key>> = {
  sessions: 'palette.keywords.settingsSessions',
  tokens: 'palette.keywords.settingsTokens',
  members: 'palette.keywords.settingsMembers',
  spaces: 'palette.keywords.settingsSpaces',
  providers: 'palette.keywords.providers',
  'cli-accounts': 'palette.keywords.cliAccounts',
  connections: 'palette.keywords.connections',
  password: 'palette.keywords.password',
  profile: 'palette.keywords.profile',
  notifications: 'palette.keywords.notifications',
  data: 'palette.keywords.data',
  email: 'palette.keywords.email',
}

const HELP: Partial<Record<Tab, Key>> = {
  general: 'settings.help.general',
  members: 'settings.help.members',
  spaces: 'settings.help.spaces',
  audit: 'settings.help.audit',
  'legal-holds': 'settings.legalHolds.help',
  'starter-packs': 'settings.starterPacks.help',
  export: 'settings.data.workspace.intro',
  voice: 'settings.voice.intro',
  prices: 'settings.prices.intro',
  'agent-policy': 'settings.agentPolicy.help',
  adoption: 'settings.adoption.help',
  integrations: 'settings.help.integrations',
  'integration-approvals': 'settings.approvals.intro',
  'integration-events': 'settings.events.intro',
  keys: 'settings.keys.intro',
  connections: 'settings.connections.intro',
  notifications: 'notifications.settings.inbox',
  'chat-defaults': 'settings.chatDefaults.help',
  memory: 'settings.memory.help',
  profile: 'settings.help.profile',
  password: 'settings.help.password',
  sessions: 'settings.sessions.intro',
  computers: 'settings.help.computers',
  data: 'settings.help.data',
  about: 'settings.about.licence',
  install: 'pwa.install.intro',
  status: 'settings.status.intro',
  capacity: 'settings.capacity.intro',
  workspaces: 'settings.workspaceDirectory.intro',
  organization: 'settings.organization.intro',
  'organization-members': 'settings.organization.membersIntro',
  email: 'settings.server.intros.email',
  signin: 'settings.server.intros.signin',
  retention: 'settings.server.intros.retention',
  network: 'settings.server.intros.network',
  agents: 'settings.server.intros.agents',
  speech: 'settings.server.intros.speech',
  setup: 'settings.server.intros.setup',
}

const ALSO_INDEXED: Partial<Record<Tab, { key: Key; params?: Params }[]>> = {
  profile: [{ key: 'settings.profile.hint', params: { max: 100 } }],
  password: [{ key: 'settings.password.intro' }, { key: 'settings.password.recovery' }],
  tokens: [
    { key: 'settings.tokens.intro' },
    { key: 'settings.tokens.readConversations' },
    { key: 'settings.tokens.fileTools' },
    { key: 'settings.tokens.appControl' },
  ],
  data: [{ key: 'settings.data.never' }, { key: 'settings.data.scope' }],
  export: [{ key: 'settings.data.workspace.contents' }],
  spaces: [{ key: 'settings.spaces.privateNote' }],
  audit: [{ key: 'settings.audit.help' }],
  'chat-defaults': [
    { key: 'settings.chatDefaults.agent.about' },
    { key: 'settings.chatDefaults.model.about' },
    { key: 'settings.chatDefaults.effort.about' },
    { key: 'settings.chatDefaults.permissions.about' },
    { key: 'settings.chatDefaults.activity.label' },
    { key: 'settings.chatDefaults.activity.about' },
  ],
  memory: [{ key: 'settings.memory.sharing' }],
  connections: [{ key: 'settings.connections.aboutText' }],
  'agent-profiles': [{ key: 'settings.agents.help' }],
  skills: [{ key: 'settings.skills.intro' }],
  search: [{ key: 'settings.search.sends' }],
  dictation: [{ key: 'settings.dictation.intro', params: { file: GLOSSARY_FILE } }],
  'integration-approvals': [
    { key: 'settings.approvals.dataSources.intro' },
    { key: 'settings.approvals.seen' },
    { key: 'settings.approvals.connectHint' },
    { key: 'settings.approvals.dataSources.ownValues' },
  ],
  'integration-events': [{ key: 'settings.events.list.intro' }],
}

function helpOf(info: TabInfo, t: Text, workspaceName: string): string {
  const twin = twins[info.tab]
  const own = twin
    ? t(info.area === 'admin' ? twin.workspaceHelp : twin.mineHelp)
    : info.tab === 'tokens'
      ? t('settings.help.tokens', { workspace: workspaceName })
      : HELP[info.tab]
        ? t(HELP[info.tab] as Key, { brand: BRAND })
        : ''
  const also = (ALSO_INDEXED[info.tab] ?? []).map((x) => t(x.key, x.params))
  return [own, ...also].join(' ')
}

export type SettingHit = { name: SettingName; label: string }
export type TabHit = { info: TabInfo; settings: SettingHit[] }

export type FilterText = { t: Text; settingHelp: (name: string) => string | undefined; workspaceName: string }

export const terms = (query: string): string[] => fold(query).split(/\s+/).filter(Boolean)

const matches = (haystack: string, wanted: readonly string[]) => wanted.every((w) => haystack.includes(w))

export function filterTabs(infos: readonly TabInfo[], query: string, text: FilterText): TabHit[] {
  const wanted = terms(query)
  if (wanted.length === 0) return []
  const { t } = text
  const hits: TabHit[] = []
  for (const info of infos) {
    const words = TAB_WORDS[info.tab]
    const own = fold(
      [
        t(info.label),
        t(destinationLabel(info)),
        t(info.group),
        t(SECTION_LABEL[info.area]),
        helpOf(info, t, text.workspaceName),
        words ? t(words) : '',
      ].join(' '),
    )
    const settings: SettingHit[] =
      info.area === 'server'
        ? SCREEN_SETTING_NAMES.filter((name) => settingGroup(name) === info.tab)
            .map((name) => ({ name, label: t(`settings.server.names.${name}`) }))
            .filter(({ name, label }) => matches(fold(`${label} ${name} ${text.settingHelp(name) ?? ''}`), wanted))
        : []
    if (matches(own, wanted) || settings.length > 0) hits.push({ info, settings })
  }
  return hits
}

export function inAreas(hits: readonly TabHit[], areas: readonly Area[]): { area: Area; hits: TabHit[] }[] {
  return areas
    .map((area) => ({ area, hits: hits.filter((h) => h.info.area === area) }))
    .filter((x) => x.hits.length > 0)
}
