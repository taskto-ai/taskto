export const SETTING_GROUPS = ['email', 'signin', 'limits', 'network', 'host'] as const
export type SettingGroup = (typeof SETTING_GROUPS)[number]

export const groupOf = (group: string): SettingGroup =>
  SETTING_GROUPS.find((g) => g === group) ?? (SETTING_GROUPS[SETTING_GROUPS.length - 1] as SettingGroup)

export const SETTING_NAMES = [
  'addr',
  'data_dir',
  'update_status_dir',
  'update_request_dir',
  'insecure_cookies',
  'trusted_proxies',
  'sso_providers',
  'public_url',
  'disable_password_login',
  'workspace_creation',
  'provider_egress_workspace',
  'provider_egress_personal',
  'smtp_host',
  'smtp_port',
  'smtp_security',
  'smtp_from',
  'smtp_username',
  'smtp_password_file',
  'smtp_password',
  'smtp_egress',
  'integration_egress',
  'managed_oauth_url',
  'app_gallery_url',
  'app_gallery_key',
  'app_gallery_egress',
  'agent',
  'agent_node',
  'agent_entry',
  'agent_providers',
  'cli_workers',
  'unsafe_privileged_agents',
  'cli_worker_socket',
  'cli_proxy_listen',
  'cli_proxy_url',
  'browser',
  'paired_computers',
  'browser_chromium',
  'kb_max_file_size',
  'kb_large_file_size',
  'kb_max_repo_size',
  'kb_max_unversioned_size',
  'storage_quota_workspace',
  'storage_quota_user',
  'account_deletion_days',
  'search_vector_cache',
  'dictation_local',
  'dictation_cache',
  'speech_local',
  'speech_cache',
  'addons_dir',
  'audit_retention',
  'app_deleted_retention',
  'push_contact',
  'config',
] as const
export type SettingName = (typeof SETTING_NAMES)[number]

export const isSettingName = (name: string): name is SettingName => (SETTING_NAMES as readonly string[]).includes(name)

export type BlankWord = 'unlimited' | 'foundAtStart' | 'off' | 'none' | 'notSet'

const BLANK_WORDS: Partial<Record<SettingName, BlankWord>> = {
  storage_quota_workspace: 'unlimited',
  storage_quota_user: 'unlimited',
  agent_entry: 'foundAtStart',
  browser_chromium: 'foundAtStart',
  cli_proxy_listen: 'foundAtStart',
  cli_proxy_url: 'foundAtStart',
  sso_providers: 'off',
  smtp_host: 'off',
  managed_oauth_url: 'off',
  app_gallery_url: 'off',
  trusted_proxies: 'none',
  config: 'none',
}

export const blankWord = (name: string): BlankWord => (isSettingName(name) ? BLANK_WORDS[name] : undefined) ?? 'notSet'

const SIZES: readonly string[] = [
  'kb_max_file_size',
  'kb_large_file_size',
  'kb_max_repo_size',
  'kb_max_unversioned_size',
  'storage_quota_workspace',
  'storage_quota_user',
  'search_vector_cache',
]
const DAYS: readonly string[] = ['account_deletion_days', 'audit_retention', 'app_deleted_retention']
const SWITCHES: readonly string[] = [
  'insecure_cookies',
  'disable_password_login',
  'agent',
  'unsafe_privileged_agents',
  'browser',
  'paired_computers',
]

export type ValueKind = 'size' | 'days' | 'switch' | 'text'

export const valueKind = (name: string): ValueKind =>
  SIZES.includes(name) ? 'size' : DAYS.includes(name) ? 'days' : SWITCHES.includes(name) ? 'switch' : 'text'

const SIZE_UNITS: Record<string, number> = { '': 1, KiB: 1024, MiB: 1024 ** 2, GiB: 1024 ** 3 }

export function parseSize(text: string): number | null {
  const m = /^(\d+) ?(KiB|MiB|GiB)?$/.exec(text)
  if (!m) return null
  const bytes = Number(m[1]) * SIZE_UNITS[m[2] ?? '']
  return Number.isSafeInteger(bytes) ? bytes : null
}
