import { SETTING_GROUP_OF, SETTING_GROUPS, SETTING_NAMES } from './serverSettings.gen'

export { EDITABLE_SETTING_NAMES, SCREEN_SETTING_NAMES, SETTING_GROUPS, SETTING_NAMES } from './serverSettings.gen'

export type SettingGroup = (typeof SETTING_GROUPS)[number]
export type SettingName = (typeof SETTING_NAMES)[number]

export const groupOf = (group: string): SettingGroup =>
  SETTING_GROUPS.find((g) => g === group) ?? (SETTING_GROUPS[SETTING_GROUPS.length - 1] as SettingGroup)

export const isSettingName = (name: string): name is SettingName => (SETTING_NAMES as readonly string[]).includes(name)

export const settingGroup = (name: SettingName): SettingGroup => SETTING_GROUP_OF[name]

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
  sign_in_hosts: 'none',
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
const DAYS: readonly string[] = [
  'account_deletion_days',
  'audit_retention',
  'app_deleted_retention',
  'access_token_max_days',
]
const MINUTES: readonly string[] = ['session_lifetime', 'session_idle_timeout']
const SWITCHES: readonly string[] = [
  'insecure_cookies',
  'audit_log_stdout',
  'disable_password_login',
  'agent',
  'unsafe_privileged_agents',
  'terminals',
  'local_terminals',
  'browser',
  'paired_computers',
  'computer_terminals',
]

const NUMBERS: readonly string[] = [
  'smtp_port',
  'record_max_kib',
  'record_page_size',
  'space_deletion_days',
  'cli_files_max_files',
  'cli_files_per_person',
  'cli_files_seconds',
]
const COUNTS: readonly string[] = ['max_concurrent_turns', 'max_open_streams', 'search_max_documents']

export const CHOICES: Readonly<Record<string, readonly string[]>> = {
  smtp_security: ['starttls', 'tls', 'none'],
  workspace_creation: ['admins', 'anyone', 'off'],
  cli_workers: ['off', 'container'],
  sign_in_host_check: ['warn', 'refuse'],
}

export const WORDED: Readonly<Record<string, readonly string[]>> = {
  cli_workers: ['off', 'container', 'local', 'local-unsafe'],
}

export const INSTALL_COMMANDS: Readonly<Record<string, readonly string[]>> = {
  cli_workers: ['sudo deploy/worker-firewall.sh add', 'docker compose --profile cli up -d'],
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

export type ValueKind = 'size' | 'days' | 'minutes' | 'count' | 'switch' | 'number' | 'choice' | 'model' | 'text'

export const valueKind = (name: string): ValueKind =>
  name in MODEL_CHOICES
    ? 'model'
    : name in CHOICES
      ? 'choice'
      : SIZES.includes(name)
        ? 'size'
        : DAYS.includes(name)
          ? 'days'
          : MINUTES.includes(name)
            ? 'minutes'
            : COUNTS.includes(name)
              ? 'count'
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
  'session_lifetime',
  'session_idle_timeout',
  'access_token_max_days',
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
  'needs_computers',
  'terminals_on',
  'needs_cli_workers',
  'needs_container',
  'desk_terminals_on',
  'browser_on',
  'not_installed',
  'proxy_blocked',
  'agent_unavailable',
  'this_address',
] as const

export const RESTART_REASONS = ['program', 'host_config', 'address', 'already', 'unavailable'] as const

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
