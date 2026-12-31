import type { Section } from '../router'
import type { Tab } from './areas'

export type UndoPlace = { section: Section; item?: Tab | 'routines' }

type Rule = { prefix: string; mine?: UndoPlace; shared?: UndoPlace; personal?: UndoPlace }

const both = (place: UndoPlace) => ({ mine: place, shared: place })

export const CHAT_PERMISSION = 'conversation_permissions_changed'

export const ENDED_WITH_IT: readonly string[] = [
  'access_token_created',
  'desktop_sign_in_approved',
  'desktop_sign_in_used',
  'login_succeeded',
  'sso_login_succeeded',
]

const RULES: readonly Rule[] = [
  { prefix: 'password_reset_created', ...both({ section: 'admin', item: 'members' }) },
  { prefix: 'password_', ...both({ section: 'settings', item: 'password' }) },
  { prefix: 'two_factor_requirement_changed', ...both({ section: 'admin', item: 'members' }) },
  { prefix: 'two_factor_cleared', ...both({ section: 'admin', item: 'members' }) },
  { prefix: 'two_factor_', ...both({ section: 'settings', item: 'password' }) },
  { prefix: 'sso_provider_', ...both({ section: 'server', item: 'signin' }) },
  { prefix: 'access_token_', ...both({ section: 'settings', item: 'tokens' }) },
  { prefix: 'account_deletion_', ...both({ section: 'settings', item: 'data' }) },
  { prefix: 'chat_default', ...both({ section: 'settings', item: 'chat-defaults' }) },
  { prefix: 'memory_', ...both({ section: 'settings', item: 'memory' }) },
  {
    prefix: 'provider_account_',
    mine: { section: 'settings', item: 'providers' },
    shared: { section: 'admin', item: 'providers' },
  },
  { prefix: 'shared_cli_account_', ...both({ section: 'admin', item: 'cli-accounts' }) },
  { prefix: 'cli_account_modes_changed', ...both({ section: 'admin', item: 'cli-accounts' }) },
  { prefix: 'cli_account_', ...both({ section: 'settings', item: 'cli-accounts' }) },
  { prefix: 'node_', ...both({ section: 'settings', item: 'computers' }) },
  { prefix: 'browser_', ...both({ section: 'settings', item: 'computers' }) },
  { prefix: 'personal_key_', ...both({ section: 'settings', item: 'keys' }) },
  { prefix: 'shared_key_', ...both({ section: 'admin', item: 'integrations' }) },
  { prefix: 'connector_answers_', ...both({ section: 'admin', item: 'integrations' }) },
  { prefix: 'agent_private_', ...both({ section: 'knowledge' }) },
  { prefix: 'routine_admin_set', ...both({ section: 'admin', item: 'routines' }) },
  { prefix: 'routine_', ...both({ section: 'conversations', item: 'routines' }) },
  { prefix: 'conversation_', ...both({ section: 'conversations' }) },
  { prefix: 'assistant_', ...both({ section: 'conversations' }) },
  { prefix: 'child_account_', ...both({ section: 'conversations' }) },
  {
    prefix: 'agent_profile_',
    ...both({ section: 'admin', item: 'agent-profiles' }),
    personal: { section: 'settings', item: 'agent-profiles' },
  },
  {
    prefix: 'skill_',
    ...both({ section: 'admin', item: 'skills' }),
    personal: { section: 'settings', item: 'skills' },
  },
  { prefix: 'folder_skill_', ...both({ section: 'settings', item: 'skills' }) },
  { prefix: 'publication_', ...both({ section: 'knowledge' }) },
  { prefix: 'collection_link_', ...both({ section: 'files' }) },
  { prefix: 'app_integration_', ...both({ section: 'admin', item: 'integration-approvals' }) },
  { prefix: 'app_data_source_', ...both({ section: 'admin', item: 'integration-approvals' }) },
  { prefix: 'app_gallery_', ...both({ section: 'apps' }) },
  { prefix: 'app_agent_consent_', ...both({ section: 'apps' }) },
  { prefix: 'integration_', ...both({ section: 'admin', item: 'integrations' }) },
  { prefix: 'invite_', ...both({ section: 'admin', item: 'members' }) },
  { prefix: 'member_', ...both({ section: 'admin', item: 'members' }) },
  { prefix: 'scim_', ...both({ section: 'admin', item: 'members' }) },
  { prefix: 'directory_', ...both({ section: 'admin', item: 'members' }) },
  { prefix: 'space_', ...both({ section: 'admin', item: 'spaces' }) },
  { prefix: 'agent_policy_', ...both({ section: 'admin', item: 'agent-policy' }) },
  { prefix: 'agent_activity_by_name_changed', ...both({ section: 'admin', item: 'agent-activity' }) },
  { prefix: 'search_', ...both({ section: 'admin', item: 'search' }) },
  { prefix: 'dictation_', ...both({ section: 'admin', item: 'dictation' }) },
  { prefix: 'speech_', ...both({ section: 'admin', item: 'voice' }) },
  { prefix: 'usage_prices_', ...both({ section: 'admin', item: 'prices' }) },
  { prefix: 'usage_', ...both({ section: 'admin', item: 'budgets' }) },
  { prefix: 'adoption_settings_', ...both({ section: 'admin', item: 'adoption' }) },
  { prefix: 'legal_hold_', ...both({ section: 'admin', item: 'legal-holds' }) },
  { prefix: 'audit_retention_', ...both({ section: 'admin', item: 'audit' }) },
  { prefix: 'starter_pack_', ...both({ section: 'admin', item: 'starter-packs' }) },
  { prefix: 'workspace_updated', ...both({ section: 'admin', item: 'general' }) },
  { prefix: 'upload_scan_', ...both({ section: 'admin', item: 'general' }) },
  { prefix: 'workspace_deletion_', ...both({ section: 'server', item: 'workspaces' }) },
  { prefix: 'organization_', ...both({ section: 'server', item: 'organization' }) },
  { prefix: 'server_setting_changed', ...both({ section: 'server', item: 'email' }) },
  { prefix: 'session_policy_changed', ...both({ section: 'server', item: 'signin' }) },
  { prefix: 'managed_oauth_', ...both({ section: 'admin', item: 'integrations' }) },
]

export function undoPlace(action: string, workspaceEvent: boolean, personal = false): UndoPlace | null {
  const rule = RULES.find((r) => action.startsWith(r.prefix))
  if (personal && rule?.personal) return rule.personal
  return (workspaceEvent ? rule?.shared : rule?.mine) ?? null
}
