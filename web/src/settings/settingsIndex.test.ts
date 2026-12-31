import { expect, test } from 'vitest'
import type { Me, Workspace } from '../api'
import { translatorFor } from '../i18n'
import { readLocale } from '../test/locales'
import { areasFor, tabsOf } from './areas'
import { SCREEN_SETTING_NAMES, SETTING_GROUPS, SETTING_NAMES, settingGroup } from './serverSettings'
import { filterTabs, type SettingHit } from './tabSearch'

const BEFORE_THE_INDEX_WAS_GENERATED: Readonly<Record<string, string>> = {
  addr: 'setup',
  data_dir: 'setup',
  update_status_dir: 'setup',
  update_request_dir: 'setup',
  capacity_report_dir: 'setup',
  restore_drill_dir: 'setup',
  removals_log_dir: 'setup',
  insecure_cookies: 'setup',
  audit_log_stdout: 'retention',
  trusted_proxies: 'network',
  sso_providers: 'signin',
  public_url: 'email',
  disable_password_login: 'signin',
  sign_in_hosts: 'signin',
  sign_in_host_check: 'signin',
  workspace_creation: 'signin',
  provider_egress_workspace: 'network',
  provider_egress_personal: 'network',
  smtp_host: 'email',
  smtp_port: 'email',
  smtp_security: 'email',
  smtp_from: 'email',
  smtp_username: 'email',
  smtp_password_file: 'setup',
  smtp_egress: 'network',
  integration_egress: 'network',
  managed_oauth_url: 'network',
  app_gallery_url: 'network',
  app_gallery_key: 'network',
  app_gallery_egress: 'network',
  agent: 'agents',
  agent_node: 'setup',
  agent_entry: 'setup',
  agent_providers: 'setup',
  cli_workers: 'agents',
  unsafe_privileged_agents: 'setup',
  terminals: 'agents',
  local_terminals: 'setup',
  local_terminal_folders: 'setup',
  cli_worker_socket: 'setup',
  cli_proxy_listen: 'setup',
  cli_proxy_url: 'setup',
  browser: 'agents',
  paired_computers: 'agents',
  computer_terminals: 'agents',
  browser_chromium: 'setup',
  kb_max_file_size: 'retention',
  kb_large_file_size: 'retention',
  kb_max_repo_size: 'retention',
  kb_max_unversioned_size: 'retention',
  storage_quota_workspace: 'retention',
  storage_quota_user: 'retention',
  record_max_kib: 'retention',
  record_page_size: 'retention',
  space_deletion_days: 'retention',
  account_deletion_days: 'signin',
  cli_files_max_files: 'agents',
  cli_files_max_bytes: 'agents',
  cli_files_max_file: 'agents',
  cli_files_per_person: 'agents',
  cli_files_seconds: 'agents',
  search_vector_cache: 'retention',
  dictation_local: 'speech',
  dictation_cache: 'setup',
  speech_local: 'speech',
  speech_cache: 'setup',
  addons_dir: 'setup',
  audit_retention: 'retention',
  app_deleted_retention: 'retention',
  push_contact: 'email',
  config: 'setup',
  smtp_password: 'email',
}

const HIDDEN_FROM_THE_SCREEN = ['smtp_password_file']

const locales = ['en', 'pt-BR'].map((tag) => {
  const catalog = readLocale(tag)
  const lookup = (key: string): unknown =>
    key.split('.').reduce<unknown>((node, part) => (node as Record<string, unknown> | undefined)?.[part], catalog)
  const help = (name: string) => {
    const text = lookup(`settings.server.help.${name}`)
    return typeof text === 'string' ? text : undefined
  }
  return { tag, t: translatorFor(tag, catalog), help }
})

const member: Me = {
  user: { id: 1, email: 'owner@example.com', name: 'Owner' },
  workspaces: [{ id: 1, name: 'Home', role: 'member' }],
  can_create_workspace: false,
  has_password: true,
  password_login: true,
  is_operator: false,
}
const adminWorkspace: Workspace = { id: 1, name: 'Home', role: 'admin' }
const memberWorkspace: Workspace = { id: 1, name: 'Home', role: 'member' }

const visibleTabs = (me: Me, workspace: Workspace) => areasFor(me, workspace).flatMap((area) => tabsOf(area, me))

const settingHits = (me: Me, workspace: Workspace, tag: string, query: string) => {
  const { t, help } = locales.find((l) => l.tag === tag) ?? locales[0]
  return filterTabs(visibleTabs(me, workspace), query, { t, settingHelp: help, workspaceName: workspace.name }).flatMap(
    (hit) => hit.settings.map((s: SettingHit) => ({ ...s, tab: hit.info.tab, area: hit.info.area })),
  )
}

test('the groups are the server’s seven, in the order the screens list them', () => {
  expect([...SETTING_GROUPS]).toEqual(['email', 'signin', 'retention', 'network', 'agents', 'speech', 'setup'])
})

test('every setting that was searchable before is still named, and in the same group when the screen offers it', () => {
  for (const [name, group] of Object.entries(BEFORE_THE_INDEX_WAS_GENERATED)) {
    expect(SETTING_NAMES as readonly string[], name).toContain(name)
    if (HIDDEN_FROM_THE_SCREEN.includes(name)) continue
    expect(settingGroup(name as (typeof SETTING_NAMES)[number]), name).toBe(group)
  }
})

test('the settings screen offers every named setting except the one the host pins', () => {
  const offered: readonly string[] = SCREEN_SETTING_NAMES
  for (const name of Object.keys(BEFORE_THE_INDEX_WAS_GENERATED)) {
    expect(offered.includes(name), name).toBe(!HIDDEN_FROM_THE_SCREEN.includes(name))
  }
  expect(offered.length).toBe(SETTING_NAMES.length - HIDDEN_FROM_THE_SCREEN.length)
})

test('no setting is named twice', () => {
  expect(new Set(SETTING_NAMES).size).toBe(SETTING_NAMES.length)
})

for (const { tag, t } of locales) {
  test(`every setting has its label in ${tag}`, () => {
    for (const name of SETTING_NAMES) {
      const label = t(`settings.server.names.${name}` as never)
      expect(label, name).not.toBe(`settings.server.names.${name}`)
      expect(label.trim(), name).not.toBe('')
    }
  })

  test(`an operator finds each setting by its ${tag} label, on its group’s page, and by its name`, () => {
    for (const name of SCREEN_SETTING_NAMES) {
      const label = t(`settings.server.names.${name}` as never)
      for (const query of [label, name]) {
        const found = settingHits({ ...member, is_operator: true }, adminWorkspace, tag, query).filter(
          (s) => s.name === name,
        )
        expect(
          found.map((s) => [s.area, s.tab]),
          `${name} by "${query}"`,
        ).toEqual([['server', settingGroup(name)]])
        expect(found[0].label).toBe(label)
      }
    }
  })

  test(`${tag}: the setting the host pins is never offered`, () => {
    const found = settingHits({ ...member, is_operator: true }, adminWorkspace, tag, 'smtp_password_file')
    expect(found.map((s) => s.name)).toEqual([])
  })

  test(`${tag}: only an operator who administers the workspace is offered settings`, () => {
    const operator = { ...member, is_operator: true }
    const people: [string, Me, Workspace, boolean][] = [
      ['a member', member, memberWorkspace, false],
      ['an admin who is not an operator', member, adminWorkspace, false],
      ['an operator who is only a member', operator, memberWorkspace, false],
      ['an operator who administers the workspace', operator, adminWorkspace, true],
    ]
    for (const [who, me, workspace, offered] of people) {
      for (const name of SCREEN_SETTING_NAMES) {
        const label = t(`settings.server.names.${name}` as never)
        const found = settingHits(me, workspace, tag, label).some((s) => s.name === name)
        expect(found, `${who}: ${name}`).toBe(offered)
      }
    }
  })
}

const OLD_OPENING_WORDS: [string, string, string, string][] = [
  ['recognise', 'settings', 'sessions', 'en'],
  ['last used', 'settings', 'sessions', 'en'],
  ['browsers', 'settings', 'sessions', 'en'],
  ['teammates', 'settings', 'data', 'en'],
  ['navegadores', 'settings', 'sessions', 'pt-BR'],
  ['microsoft files', 'settings', 'connections', 'en'],
  ['read-only', 'settings', 'connections', 'en'],
  ['glossary', 'settings', 'dictation', 'en'],
  ['microphone', 'settings', 'dictation', 'en'],
  ['member list', 'settings', 'profile', 'en'],
  ['recovery', 'settings', 'password', 'en'],
  ['create tokens', 'settings', 'tokens', 'en'],
  ['skills', 'settings', 'skills', 'en'],
  ['emails and roles', 'admin', 'export', 'en'],
  ['listed here', 'admin', 'spaces', 'en'],
  ['plain words', 'admin', 'integration-approvals', 'en'],
  ['their own values', 'admin', 'integration-approvals', 'en'],
  ['file activity', 'admin', 'integration-events', 'en'],
  ['grok build', 'admin', 'cli-accounts', 'en'],
  ['sign in', 'settings', 'cli-accounts', 'en'],
  ['conversations', 'settings', 'cli-accounts', 'en'],
  ['microfone', 'settings', 'dictation', 'pt-BR'],
  ['reconhecer', 'settings', 'sessions', 'pt-BR'],
  ['somente para leitura', 'settings', 'connections', 'pt-BR'],
]

test.each(OLD_OPENING_WORDS)('the words "%s" still find the %s page %s in %s', (query, area, tab, tag) => {
  const { t, help } = locales.find((l) => l.tag === tag) ?? locales[0]
  const me = { ...member, is_operator: true }
  const hits = filterTabs(visibleTabs(me, adminWorkspace), query, {
    t,
    settingHelp: help,
    workspaceName: adminWorkspace.name,
  })
  expect(hits.map((h) => `${h.info.area}/${h.info.tab}`)).toContain(`${area}/${tab}`)
})
