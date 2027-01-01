import { useMemo, useRef, useState } from 'react'
import { type AuditEntry, type AuditPage, api, type Member, ws } from '../api'
import { type Format, has, type Key, useFormat, useT } from '../i18n'
import { useLoad } from '../load'
import { Button } from '../ui/Button'
import { EmptyState } from '../ui/EmptyState'
import { Field } from '../ui/Field'
import { Input } from '../ui/Input'
import { Panel } from '../ui/Panel'
import { Select } from '../ui/Select'
import { Table } from '../ui/Table'
import { AuditRetention } from './AuditRetention'
import { AboutTip, Alert, FormActions, Loading, SettingsTab, useAction } from './parts'

export const AUDIT_ACTIONS = [
  'setup_completed',
  'password_reset_created',
  'workspace_created',
  'workspace_updated',
  'invite_created',
  'invite_emailed',
  'invite_revoked',
  'invite_accepted',
  'member_role_changed',
  'member_removed',
  'member_disabled',
  'member_enabled',
  'account_deletion_requested',
  'account_deletion_cancelled',
  'account_purged',
  'access_token_created',
  'access_token_scope_changed',
  'assistant_request_decided',
  'assistant_conversation_managed',
  'access_token_revoked',
  'access_token_used',
  'audit_exported',
  'space_created',
  'space_updated',
  'space_member_added',
  'space_member_role_changed',
  'space_member_removed',
  'document_versions_removed',
  'record_field_erased',
  'agent_private_set',
  'agent_private_cleared',
  'conversation_published',
  'conversation_republished',
  'conversation_withdrawn',
  'child_account_chosen',
  'child_account_withdrawn',
  'conversation_shared',
  'conversation_permissions_changed',
  'conversation_account_tools_changed',
  'chat_default_permission_changed',
  'conversation_share_changed',
  'conversation_unshared',
  'conversation_held_parts_shown',
  'memory_switched',
  'memory_note_saved',
  'memory_note_changed',
  'memory_notes_removed',
  'chat_defaults_changed',
  'conversation_trashed',
  'conversation_restored',
  'provider_account_created',
  'provider_account_updated',
  'provider_account_removed',
  'shared_cli_account_created',
  'shared_cli_account_updated',
  'shared_cli_account_removed',
  'cli_account_modes_changed',
  'search_embeddings_changed',
  'search_consent_changed',
  'dictation_settings_changed',
  'speech_settings_changed',
  'shared_key_added',
  'shared_key_removed',
  'shared_key_changed',
  'connector_answers_changed',
  'integration_created',
  'integration_updated',
  'integration_removed',
  'integration_disabled',
  'integration_enabled',
  'integration_spaces_changed',
  'integration_spaces_kept',
  'integration_new_link_allowed',
  'integration_connection_created',
  'integration_connection_removed',
  'integration_event_retried',
  'app_integration_requested',
  'app_integration_approved',
  'app_integration_rejected',
  'app_integration_revoked',
  'app_data_source_requested',
  'app_data_source_approved',
  'app_data_source_rejected',
  'app_data_source_revoked',
  'app_agent_consent_granted',
  'app_agent_consent_revoked',
  'agent_profile_created',
  'agent_profile_updated',
  'agent_profile_removed',
  'skill_created',
  'skill_updated',
  'skill_removed',
  'folder_skill_allowed',
  'folder_skill_withdrawn',
  'node_workspaces_changed',
  'node_folder_shared',
  'node_folder_unshared',
  'node_wait_created',
  'node_wait_canceled',
  'node_job_started',
  'node_job_stopped',
  'publication_access_changed',
  'publication_created',
  'publication_updated',
  'publication_revoked',
  'collection_link_created',
  'collection_link_revoked',
  'personal_key_saved',
  'personal_key_deleted',
  'routine_created',
  'routine_updated',
  'routine_removed',
  'routine_coding_accepted',
  'routine_run_continued',
  'routine_admin_set',
  'usage_prices_changed',
  'usage_budget_changed',
  'usage_group_budget_changed',
  'usage_invoice_changed',
  'adoption_settings_changed',
  'adoption_report_viewed',
  'adoption_report_exported',
  'upload_scan_changed',
  'cli_worker_turns_gone',
  'organization_created',
  'organization_workspace_added',
  'organization_workspace_removed',
  'organization_admin_granted',
  'organization_admin_removed',
  'organization_defaults_changed',
  'scim_token_created',
  'scim_token_rotated',
  'scim_token_revoked',
  'scim_user_created',
  'scim_user_updated',
  'scim_user_removed',
  'scim_user_adopted',
  'scim_user_enabled',
  'scim_sync_refused',
  'scim_group_created',
  'scim_group_changed',
  'scim_group_removed',
  'scim_group_mapped',
  'scim_group_applied',
  'legal_hold_placed',
  'legal_hold_released',
  'space_retention_changed',
  'audit_retention_changed',
  'space_deletion_requested',
  'space_deletion_cancelled',
  'space_deleted',
  'workspace_deletion_requested',
  'workspace_deletion_cancelled',
  'workspace_purged',
  'removals_replayed',
  'restore_without_removals_log',
  'admin_granted_by_host',
  'routines_paused_by_restore',
  'directory_connected',
  'directory_disconnected',
  'agent_policy_changed',
  'agent_activity_viewed',
  'agent_activity_by_name_changed',
  'offboarding_report_viewed',
  'agent_policy_group_changed',
  'agent_tool_approval_answered',
  'starter_pack_applied',
  'data_export_started',
  'all_data_export_started',
  'workspace_export_started',
  'server_update_requested',
  'gallery_reviewed',
  'gallery_skill_submitted',
  'app_gallery_refreshed',
  'server_setting_changed',
  'server_restart_requested',
  'session_policy_changed',
  'sso_provider_saved',
  'sso_provider_removed',
  'managed_oauth_credential_set',
  'managed_oauth_credential_cleared',
  'two_factor_cleared',
  'two_factor_requirement_changed',
] as const

export const AUDIT_TARGETS = [
  'user',
  'node',
  'workspace',
  'invite',
  'space',
  'conversation',
  'access_token',
  'provider_account',
  'shared_cli_account',
  'integration',
  'app_integration_approval',
  'app_data_source_approval',
  'agent_profile',
  'skill',
  'publication',
  'collection_link',
  'personal_key',
  'routine',
  'organization',
  'scim_group',
  'legal_hold',
] as const

export const AUDIT_DETAILS = [
  'notes',
  'delegation',
  'changed',
  'mapping',
  'role_granted',
  'role_withdrawn',
  'skipped_manual',
  'members_added',
  'members_removed',
  'space_members_removed',
  'accounts_disabled',
  'deletions_requested',
  'deletions_delayed',
  'new_member',
  'invites',
  'integrations',
  'replaced',
  'account_disabled',
  'manual_spaces_removed',
  'org_admin',
  'open',
  'files',
  'write_docs',
  'change',
  'shared',
  'routines',
  'questions',
  'turn_files',
  'attach',
  'attachments',
  'propose_accounts',
  'account_chosen',
  'waiting',
  'load',
  'accepted',
  'request_id',
  'routine_id',
  'run',
  'sending',
  'action',
  'collection_id',
  'install',
  'app',
  'password_changed',
  'access',
  'access_grants',
  'automatic',
  'domain_connected',
  'indexable',
  'member_access',
  'account',
  'added',
  'allowed',
  'allowed_by',
  'confirmed',
  'app_id',
  'already_member',
  'api_key_changed',
  'api_key_set',
  'node',
  'slot',
  'archived',
  'base_host',
  'cap',
  'cascade',
  'channel',
  'cleanups_pending',
  'cli',
  'cli_accounts',
  'client_secret_changed',
  'client_secret_set',
  'connections_removed',
  'conversations',
  'created',
  'pack',
  'pack_version',
  'applied_before',
  'skipped',
  'refused',
  'created_account',
  'default_mode',
  'documents_anonymized',
  'effect_id',
  'event_id',
  'email',
  'emailed',
  'enabled',
  'engine',
  'expires',
  'required',
  'read_conversations',
  'audit_read',
  'file_tools',
  'app_control',
  'events',
  'first_at',
  'last_at',
  'more',
  'via',
  'fields',
  'paused',
  'folder',
  'freed_bytes',
  'from',
  'held_spaces_rewritten',
  'integration_id',
  'kept',
  'kind',
  'language',
  'locale',
  'logins_ended',
  'desktop_logins_ended',
  'access_ended',
  'entry',
  'members',
  'members_changed',
  'members_signed_out',
  'mentions_anonymized',
  'method',
  'mode',
  'name',
  'notice_confirmed',
  'offline_downloads',
  'on_computer',
  'private_spaces',
  'provider',
  'purge_days',
  'boards',
  'apps',
  'collections',
  'skills',
  'pins',
  'publications',
  'whiteboards',
  'turns',
  'workspaces',
  'sequence',
  'submission',
  'decision',
  'class',
  'tool',
  'push_subscriptions',
  'reason',
  'removed',
  'routed',
  'writable',
  'on',
  'minutes',
  'role',
  'origin_gallery',
  'scope',
  'sealed',
  'secret_replaced',
  'setting',
  'space_allowed',
  'space_id',
  'spaces',
  'to',
  'uploads_removed',
  'user_id',
  'versions',
  'version',
  'currency',
  'effective_from',
  'workspace_default',
  'cleared',
  'days',
  'by_name',
  'members_told',
  'format',
  'keep_days',
  'server_shortened',
  'min_group_size',
  'minutes',
  'minutes_per_turn_set',
  'audit_events',
  'deleted_records',
  'history_rows',
  'publication_copies',
  'month',
  'unlimited',
  'models',
  'webhook_secret_changed',
  'webhook_secret_set',
  'widened',
  'version',
  'denied_classes',
  'allowed_models',
  'deny_personal_providers',
  'deny_personal_cli_logins',
  'allow_all',
  'permissions',
  'denied_spaces',
  'storage_quota_workspace',
  'storage_quota_user',
  'workspace_creation',
] as const

const PAGE = 50

type Filters = { action: string; actor: string; target: string; from: string; to: string }
const NONE: Filters = { action: '', actor: '', target: '', from: '', to: '' }

function dayStart(day: string, plus = 0): string {
  const [y, m, d] = day.split('-').map(Number)
  const date = new Date(2000, 0, 1)
  date.setFullYear(y, m - 1, d + plus)
  return date.toISOString()
}

function queryOf(f: Filters): string {
  const q = new URLSearchParams({ limit: String(PAGE) })
  if (f.action) q.set('action', f.action)
  if (f.actor) q.set('actor', f.actor)
  if (f.target) q.set('target_type', f.target)
  if (f.from) q.set('from', dayStart(f.from))
  if (f.to) q.set('to', dayStart(f.to, 1))
  return q.toString()
}

export function AuditTab({ workspace }: { workspace: number }) {
  const t = useT()
  const base = ws(workspace)
  const [filters, setFilters] = useState<Filters>(NONE)
  const query = useMemo(() => queryOf(filters), [filters])
  const members = useLoad(() => api<{ members: Member[] }>(`${base}/members`).then((r) => r.members), [base])
  const first = useLoad(() => api<AuditPage>(`${base}/audit?${query}`), [base, query])
  const [older, setOlder] = useState<{ query: string; events: AuditEntry[]; next: string } | null>(null)
  const action = useAction()

  const shown = older && older.query === query ? older : null
  const events = [...(first.data?.events ?? []), ...(shown?.events ?? [])]
  const next = shown ? shown.next : (first.data?.next ?? '')

  const generation = useRef(0)
  const change = (patch: Partial<Filters>) => {
    generation.current++
    setOlder(null)
    setFilters((cur) => ({ ...cur, ...patch }))
  }
  const refresh = () => {
    generation.current++
    setOlder(null)
    first.reload()
  }
  const more = () =>
    action.run(async () => {
      const asked = generation.current
      const page = await api<AuditPage>(`${base}/audit?${query}&cursor=${encodeURIComponent(next)}`)
      if (asked !== generation.current) return
      setOlder({ query, events: [...(shown?.events ?? []), ...page.events], next: page.next })
    })

  const actions = useMemo(
    () => [...AUDIT_ACTIONS].sort((a, b) => t(actionKey(a)).localeCompare(t(actionKey(b)), t.locale)),
    [t],
  )
  const activeFilters = Object.values(filters).filter(Boolean).length
  const filtered = activeFilters > 0

  return (
    <SettingsTab
      title={t('settings.audit.title')}
      titleAction={
        <AboutTip size="md" name={t('settings.audit.title')}>
          <p>{t('settings.audit.help')}</p>
        </AboutTip>
      }
      help={t('settings.help.audit')}
    >
      <AuditRetention workspace={workspace} />
      <Panel plain>
        <details
          className="settings-audit-filters"
          open={typeof window === 'undefined' || !window.matchMedia?.('(max-width: 600px)').matches}
        >
          <summary>
            {activeFilters > 0
              ? t('settings.audit.filters.titleActive', { count: activeFilters })
              : t('settings.audit.filters.title')}
          </summary>
          <form
            className="settings-form"
            onSubmit={(e) => e.preventDefault()}
            aria-label={t('settings.audit.filters.title')}
          >
            <div className="settings-filters">
              <Field label={t('settings.audit.filters.action')}>
                <Select value={filters.action} onChange={(e) => change({ action: e.target.value })}>
                  <option value="">{t('settings.audit.filters.any')}</option>
                  {actions.map((a) => (
                    <option key={a} value={a}>
                      {t(actionKey(a))}
                    </option>
                  ))}
                </Select>
              </Field>
              <Field label={t('settings.audit.filters.actor')}>
                <Select value={filters.actor} onChange={(e) => change({ actor: e.target.value })}>
                  <option value="">{t('settings.audit.filters.anyone')}</option>
                  {(members.data ?? []).map((m) => (
                    <option key={m.id} value={m.id}>
                      {m.name}
                    </option>
                  ))}
                </Select>
              </Field>
              <Field label={t('settings.audit.filters.target')}>
                <Select value={filters.target} onChange={(e) => change({ target: e.target.value })}>
                  <option value="">{t('settings.audit.filters.any')}</option>
                  {AUDIT_TARGETS.map((x) => (
                    <option key={x} value={x}>
                      {t(targetKey(x))}
                    </option>
                  ))}
                </Select>
              </Field>
              <Field label={t('settings.audit.filters.from')}>
                <Input
                  type="date"
                  value={filters.from}
                  max={filters.to || undefined}
                  onChange={(e) => change({ from: e.target.value })}
                />
              </Field>
              <Field label={t('settings.audit.filters.to')}>
                <Input
                  type="date"
                  value={filters.to}
                  min={filters.from || undefined}
                  onChange={(e) => change({ to: e.target.value })}
                />
              </Field>
            </div>
            <FormActions>
              <Button variant="ghost" disabled={!filtered} onClick={() => change(NONE)}>
                {t('settings.audit.filters.clear')}
              </Button>
              <Button icon="restart" onClick={refresh}>
                {t('settings.audit.refresh')}
              </Button>
            </FormActions>
          </form>
        </details>
      </Panel>
      <Alert error={first.error ?? members.error ?? action.error} />
      {!first.data && !first.error && <Loading lines={5} />}
      {first.data && events.length === 0 && (
        <EmptyState title={t(filtered ? 'settings.audit.noMatches' : 'settings.audit.empty')} />
      )}
      {events.length > 0 && (
        <Panel>
          <Table
            caption={t('settings.audit.title')}
            rows={events}
            rowKey={(e) => e.id}
            columns={[
              { key: 'event', header: t('settings.audit.event'), cell: (e) => <Event e={e} /> },
              { key: 'when', header: t('settings.audit.when'), cell: (e) => <When e={e} /> },
            ]}
          />
        </Panel>
      )}
      {next && (
        <FormActions>
          <Button loading={action.busy} onClick={more}>
            {t('settings.audit.more')}
          </Button>
        </FormActions>
      )}
    </SettingsTab>
  )
}

const actionKey = (a: string) => `settings.audit.actions.${a}` as Key
const targetKey = (x: string) => `settings.audit.targets.${x}` as Key
const detailKey = (d: string) => `settings.audit.details.${d}` as Key
const valueKey = (v: string) => `settings.audit.values.${v}` as Key

const CODED = new Set([
  'class',
  'via',
  'mapping',
  'action',
  'open',
  'allowed_by',
  'role',
  'from',
  'to',
  'default_mode',
  'method',
  'scope',
  'reason',
  'fields',
  'mode',
  'kind',
  'decision',
  'denied_classes',
  'allow_all',
  'permissions',
  'workspace_creation',
])

function Event({ e }: { e: AuditEntry }) {
  const t = useT()
  const f = useFormat()
  const label = has(`settings.audit.actions.${e.action}`) ? t(actionKey(e.action)) : e.action
  return (
    <div className="settings-audit-event">
      <strong>{label}</strong>
      <span>{who(e, t)}</span>
      {e.target_id !== null || e.target_type ? <span className="settings-muted">{what(e, t)}</span> : null}
      <Details e={e} f={f} />
    </div>
  )
}

function When({ e }: { e: AuditEntry }) {
  const f = useFormat()
  const t = useT()
  return (
    <div className="settings-audit-when">
      <time dateTime={e.at}>{f.dateTime(e.at)}</time>
      {e.client_addr && <span>{t('settings.audit.clientAddress', { address: e.client_addr })}</span>}
    </div>
  )
}

type Translate = ReturnType<typeof useT>

const OPERATOR_ACTIONS = new Set(['organization_workspace_added', 'organization_workspace_removed'])

function who(e: AuditEntry, t: Translate): string {
  if (e.actor_kind === 'provisioning') return t('settings.audit.byProvisioning')
  if (e.actor) return t('settings.audit.by', { name: e.actor.name })
  if (e.actor_deleted) return t('settings.audit.by', { name: t('common.deletedUser') })
  if (e.actor_id !== null && OPERATOR_ACTIONS.has(e.action)) return t('settings.audit.byOperator', { id: e.actor_id })
  if (e.actor_id !== null) return t('settings.audit.byFormer', { id: e.actor_id })
  return t('settings.audit.byNobody')
}

function what(e: AuditEntry, t: Translate): string {
  const type = has(`settings.audit.targets.${e.target_type}`) ? t(targetKey(e.target_type)) : e.target_type
  const name = e.target_user?.name ?? e.target_name ?? (e.target_deleted ? t('common.deletedUser') : null)
  if (name) return t('settings.audit.target', { type, name })
  if (e.target_id !== null) return t('settings.audit.targetGone', { type, id: e.target_id })
  return type
}

const DETAIL_ORDER = ['user_id', 'space_id', 'app_id', 'integration_id', 'name', 'email', 'from', 'to']

function Details({ e, f }: { e: AuditEntry; f: Format }) {
  const t = useT()
  const details = e.details
  const rank = (name: string) => {
    const i = DETAIL_ORDER.indexOf(name)
    return i < 0 ? DETAIL_ORDER.length : i
  }
  const names = Object.keys(details).sort((a, b) => rank(a) - rank(b) || a.localeCompare(b))
  if (names.length === 0) return null
  const code = (name: string, v: string) => (CODED.has(name) && has(`settings.audit.values.${v}`) ? t(valueKey(v)) : v)
  const value = (name: string, v: AuditEntry['details'][string]): string => {
    if (name === 'expires' && v === false) return t('settings.audit.never')
    if (typeof v === 'boolean') return t(v ? 'settings.audit.yes' : 'settings.audit.no')
    if ((name === 'first_at' || name === 'last_at') && typeof v === 'string') return f.dateTime(v)
    if (name === 'user_id' && e.target_type === 'user' && v === e.target_id) {
      if (e.target_deleted) return t('common.deletedUser')
      if (e.target_user) return e.target_user.name
    }
    if (name === 'space_id' && e.target_type === 'space' && v === e.target_id && e.target_name) return e.target_name
    if (name === 'integration_id' && e.target_type === 'integration' && v === e.target_id && e.target_name)
      return e.target_name
    if (typeof v === 'number') return f.number(v)
    if (Array.isArray(v)) return f.list(v.map((x) => code(name, x)))
    return code(name, v)
  }
  return (
    <dl className="settings-audit-details">
      {names.map((n) => (
        <div key={n}>
          <dt>
            {n === 'user_id' &&
            e.target_type === 'user' &&
            details[n] === e.target_id &&
            (e.target_user || e.target_deleted)
              ? t('settings.audit.targets.user')
              : n === 'space_id' && e.target_type === 'space' && details[n] === e.target_id && e.target_name
                ? t('settings.audit.targets.space')
                : n === 'integration_id' &&
                    e.target_type === 'integration' &&
                    details[n] === e.target_id &&
                    e.target_name
                  ? t('settings.audit.targets.integration')
                  : has(`settings.audit.details.${n}`)
                    ? t(detailKey(n))
                    : n}
          </dt>
          <dd>{value(n, details[n])}</dd>
        </div>
      ))}
    </dl>
  )
}
