export const SETTING_GROUPS = ['email', 'signin', 'retention', 'network', 'agents', 'speech', 'setup'] as const
export type SettingGroup = (typeof SETTING_GROUPS)[number]

export const groupOf = (group: string): SettingGroup =>
  SETTING_GROUPS.find((g) => g === group) ?? (SETTING_GROUPS[SETTING_GROUPS.length - 1] as SettingGroup)

export const SETTING_NAMES = [
  'addr',
  'data_dir',
  'update_status_dir',
  'update_request_dir',
  'capacity_report_dir',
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
  'cli_files_max_files',
  'cli_files_max_bytes',
  'cli_files_max_file',
  'cli_files_per_person',
  'cli_files_seconds',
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

const GROUPED: Readonly<Record<Exclude<SettingGroup, 'setup'>, readonly SettingName[]>> = {
  email: [
    'public_url',
    'push_contact',
    'smtp_host',
    'smtp_port',
    'smtp_security',
    'smtp_from',
    'smtp_username',
    'smtp_password',
  ],
  signin: ['sso_providers', 'disable_password_login', 'workspace_creation', 'account_deletion_days'],
  retention: [
    'kb_max_file_size',
    'kb_large_file_size',
    'kb_max_repo_size',
    'kb_max_unversioned_size',
    'storage_quota_workspace',
    'storage_quota_user',
    'search_vector_cache',
    'audit_retention',
    'app_deleted_retention',
  ],
  network: [
    'trusted_proxies',
    'provider_egress_workspace',
    'provider_egress_personal',
    'smtp_egress',
    'integration_egress',
    'managed_oauth_url',
    'app_gallery_url',
    'app_gallery_key',
    'app_gallery_egress',
  ],
  agents: [
    'agent',
    'agent_node',
    'agent_entry',
    'agent_providers',
    'cli_workers',
    'unsafe_privileged_agents',
    'cli_worker_socket',
    'cli_proxy_listen',
    'cli_proxy_url',
    'cli_files_max_files',
    'cli_files_max_bytes',
    'cli_files_max_file',
    'cli_files_per_person',
    'cli_files_seconds',
    'browser',
    'browser_chromium',
    'paired_computers',
  ],
  speech: ['dictation_local', 'dictation_cache', 'speech_local', 'speech_cache', 'addons_dir'],
}

export const settingGroup = (name: SettingName): SettingGroup =>
  SETTING_GROUPS.find((g) => g !== 'setup' && GROUPED[g].includes(name)) ?? 'setup'

export const SCREEN_SETTING_NAMES: readonly SettingName[] = SETTING_NAMES.filter((n) => n !== 'smtp_password_file')

export const PASSWORD_SWITCH = 'disable_password_login'

export type BlankWord = 'unlimited' | 'detected' | 'off' | 'none' | 'noProxies' | 'notSet'

const BLANK_WORDS: Partial<Record<SettingName, BlankWord>> = {
  storage_quota_workspace: 'unlimited',
  storage_quota_user: 'unlimited',
  agent_entry: 'detected',
  browser_chromium: 'detected',
  cli_proxy_listen: 'detected',
  cli_proxy_url: 'detected',
  sso_providers: 'off',
  smtp_host: 'off',
  managed_oauth_url: 'off',
  app_gallery_url: 'off',
  trusted_proxies: 'noProxies',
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
  'cli_files_max_bytes',
  'cli_files_max_file',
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

const NUMBERS: readonly string[] = ['smtp_port']

export const CHOICES: Readonly<Record<string, readonly string[]>> = {
  smtp_security: ['starttls', 'tls', 'none'],
  workspace_creation: ['admins', 'anyone', 'off'],
}

export const WORDED: Readonly<Record<string, readonly string[]>> = {
  cli_workers: ['off', 'container', 'local', 'local-unsafe'],
}

export const EGRESS_VALUE_SETTINGS: readonly string[] = [
  'provider_egress_workspace',
  'provider_egress_personal',
  'smtp_egress',
  'integration_egress',
  'app_gallery_egress',
]

export type EgressWords =
  | { kind: 'any' }
  | { kind: 'public' }
  | { kind: 'publicAnd'; others: string[] }
  | { kind: 'only'; entries: string[] }

export function egressWords(value: string): EgressWords | null {
  const entries = value
    .split(',')
    .map((e) => e.trim())
    .filter(Boolean)
  const is = (e: string, word: string) => e.toLowerCase() === word
  if (entries.length === 0) return null
  if (entries.length === 1 && is(entries[0], 'any')) return { kind: 'any' }
  if (entries.some((e) => is(e, 'any'))) return null
  const others = entries.filter((e) => !is(e, 'public'))
  if (others.length === entries.length) return { kind: 'only', entries: others }
  return others.length === 0 ? { kind: 'public' } : { kind: 'publicAnd', others }
}

export const MODEL_CHOICES: Readonly<Record<string, readonly string[]>> = {
  dictation_local: ['parakeet-v3', 'whistle'],
  speech_local: ['supertonic'],
}

export type ValueKind = 'size' | 'days' | 'switch' | 'number' | 'choice' | 'model' | 'text'

export const valueKind = (name: string): ValueKind =>
  name in MODEL_CHOICES
    ? 'model'
    : name in CHOICES
      ? 'choice'
      : SIZES.includes(name)
        ? 'size'
        : DAYS.includes(name)
          ? 'days'
          : SWITCHES.includes(name)
            ? 'switch'
            : NUMBERS.includes(name)
              ? 'number'
              : 'text'

export const COMPANIONS: Readonly<Record<string, readonly string[]>> = {
  smtp_host: ['smtp_from'],
  smtp_from: ['smtp_host'],
  smtp_username: ['smtp_password'],
  smtp_password: ['smtp_username'],
  app_gallery_url: ['app_gallery_key', 'app_gallery_egress'],
  app_gallery_key: ['app_gallery_url', 'app_gallery_egress'],
  app_gallery_egress: ['app_gallery_url', 'app_gallery_key'],
}

export const GALLERY_SETTINGS: readonly string[] = ['app_gallery_url', 'app_gallery_key', 'app_gallery_egress']

export const EGRESS_SETTINGS: readonly string[] = [
  'provider_egress_workspace',
  'provider_egress_personal',
  'integration_egress',
  'app_gallery_egress',
]

export const ignoredTogether = (name: string): string => (name.startsWith('smtp_') ? 'smtp' : name)

export const PHRASE = 'allow private network'

export const IMPACT_PREVIEWED: readonly string[] = [
  'storage_quota_workspace',
  'storage_quota_user',
  'kb_max_repo_size',
  'kb_max_unversioned_size',
  'audit_retention',
  'app_deleted_retention',
  'account_deletion_days',
]

export const RAISE_ONLY: readonly string[] = ['kb_large_file_size']

export const STALE_CODE = 'server_setting_confirmation_required'

export const CHANGED_CODE = 'server_setting_changed'

export const REAUTH_CODES: ReadonlySet<string> = new Set([
  'current_password_required',
  'wrong_password',
  'wrong_two_factor_code',
  'reauth_unavailable',
  'too_many_passwords',
  'too_many_two_factor_codes',
  'password_changed',
])

export const SAVE_REFUSALS = [
  'server_setting_unknown',
  'server_setting_not_editable',
  'server_setting_pinned',
  'server_setting_invalid',
  'server_setting_confirmation',
  STALE_CODE,
  CHANGED_CODE,
  'server_setting_gallery_unverified',
  'quota_unavailable',
  'operator_only',
  'invalid_json',
  ...REAUTH_CODES,
] as const

export const INVALID_REASONS = [
  'rejected',
  'combination',
  'duplicate',
  'nul',
  'control',
  'too_long',
  'secret_unusable',
  'too_big',
  'would_shorten_history',
  'secret_required',
  'public_url',
  'last_provider',
  'provider_sign_in',
] as const

export const GALLERY_REASONS = ['fetch', 'signature', 'expired', 'parse', 'app', 'rollback', 'changed'] as const

export const CONFIRMATION_REASONS = ['phrase', 'address', 'chain'] as const

const SIZE_UNITS: Record<string, number> = { '': 1, KiB: 1024, MiB: 1024 ** 2, GiB: 1024 ** 3 }

export function parseSize(text: string): number | null {
  const m = /^(\d+) ?(KiB|MiB|GiB)?$/.exec(text)
  if (!m) return null
  const bytes = Number(m[1]) * SIZE_UNITS[m[2] ?? '']
  return Number.isFinite(bytes) ? bytes : null
}

export const SIZE_UNIT_NAMES = ['B', 'KiB', 'MiB', 'GiB', 'TiB'] as const
export type SizeUnit = (typeof SIZE_UNIT_NAMES)[number]

export function binarySize(bytes: number): { amount: number; unit: SizeUnit } {
  const sizeOf = (i: number) => 1024 ** i
  let i = SIZE_UNIT_NAMES.length - 1
  while (i > 0 && bytes < sizeOf(i)) i--
  while (i < SIZE_UNIT_NAMES.length - 1 && Math.round((bytes / sizeOf(i)) * 100) / 100 >= 1024) i++
  return { amount: bytes / sizeOf(i), unit: SIZE_UNIT_NAMES[i] }
}
