import type { Section } from '../router'
import type { Tab } from './areas'

export type UndoPlace = { section: Section; item?: Tab | 'routines' }

type Rule = { prefix: string; mine?: UndoPlace; shared?: UndoPlace }

const mine = (item: Tab): UndoPlace => ({ section: 'settings', item })
const admin = (item: Tab): UndoPlace => ({ section: 'admin', item })
const server = (item: Tab): UndoPlace => ({ section: 'server', item })
const both = (place: UndoPlace) => ({ mine: place, shared: place })

export const ENDED_WITH_IT: readonly string[] = [
  'access_token_created',
  'desktop_sign_in_approved',
  'desktop_sign_in_used',
  'login_succeeded',
  'sso_login_succeeded',
]

const RULES: readonly Rule[] = [
  { prefix: 'password_reset_created', ...both(admin('members')) },
  { prefix: 'password_', ...both(mine('password')) },
  { prefix: 'two_factor_requirement_changed', ...both(admin('members')) },
  { prefix: 'two_factor_cleared', ...both(admin('members')) },
  { prefix: 'two_factor_', ...both(mine('password')) },
  { prefix: 'sso_provider_', ...both(server('signin')) },
  { prefix: 'access_token_', ...both(mine('tokens')) },
  { prefix: 'account_deletion_', ...both(mine('data')) },
  { prefix: 'chat_default_permission_changed', ...both(mine('chat-defaults')) },
  { prefix: 'memory_switched', ...both(mine('memory')) },
  { prefix: 'provider_account_', mine: mine('providers'), shared: admin('providers') },
  { prefix: 'shared_cli_account_', ...both(admin('cli-accounts')) },
  { prefix: 'cli_account_modes_changed', ...both(admin('cli-accounts')) },
  { prefix: 'cli_account_', ...both(mine('cli-accounts')) },
  { prefix: 'node_', ...both(mine('computers')) },
  { prefix: 'browser_', ...both(mine('computers')) },
  { prefix: 'personal_key_', ...both(mine('keys')) },
  { prefix: 'shared_key_', ...both(admin('integrations')) },
  { prefix: 'connector_answers_', ...both(admin('integrations')) },
  { prefix: 'agent_private_', ...both({ section: 'knowledge' }) },
  { prefix: 'routine_admin_set', ...both(admin('routines')) },
  { prefix: 'routine_', ...both({ section: 'conversations', item: 'routines' }) },
  { prefix: 'conversation_', ...both({ section: 'conversations' }) },
  { prefix: 'assistant_', ...both({ section: 'conversations' }) },
  { prefix: 'child_account_', ...both({ section: 'conversations' }) },
  { prefix: 'agent_profile_', ...both(admin('agent-profiles')) },
  { prefix: 'skill_', ...both(admin('skills')) },
  { prefix: 'publication_', ...both({ section: 'knowledge' }) },
  { prefix: 'collection_link_', ...both({ section: 'files' }) },
  { prefix: 'app_integration_', ...both(admin('integration-approvals')) },
  { prefix: 'app_data_source_', ...both(admin('integration-approvals')) },
  { prefix: 'app_gallery_', ...both({ section: 'apps' }) },
  { prefix: 'app_agent_consent_', ...both({ section: 'apps' }) },
  { prefix: 'integration_', ...both(admin('integrations')) },
  { prefix: 'invite_', ...both(admin('members')) },
  { prefix: 'member_', ...both(admin('members')) },
  { prefix: 'scim_', ...both(admin('members')) },
  { prefix: 'directory_', ...both(admin('members')) },
  { prefix: 'space_', ...both(admin('spaces')) },
  { prefix: 'agent_policy_', ...both(admin('agent-policy')) },
  { prefix: 'agent_activity_by_name_changed', ...both(admin('agent-activity')) },
  { prefix: 'search_', ...both(admin('search')) },
  { prefix: 'dictation_', ...both(admin('dictation')) },
  { prefix: 'speech_', ...both(admin('voice')) },
  { prefix: 'usage_prices_', ...both(admin('prices')) },
  { prefix: 'usage_', ...both(admin('budgets')) },
  { prefix: 'adoption_settings_', ...both(admin('adoption')) },
  { prefix: 'legal_hold_', ...both(admin('legal-holds')) },
  { prefix: 'audit_retention_', ...both(admin('audit')) },
  { prefix: 'starter_pack_', ...both(admin('starter-packs')) },
  { prefix: 'workspace_updated', ...both(admin('general')) },
  { prefix: 'upload_scan_', ...both(admin('general')) },
  { prefix: 'workspace_deletion_', ...both(server('workspaces')) },
  { prefix: 'organization_', ...both(server('organization')) },
  { prefix: 'server_setting_changed', ...both(server('email')) },
  { prefix: 'session_policy_changed', ...both(server('signin')) },
  { prefix: 'managed_oauth_', ...both(admin('integrations')) },
]

export function undoPlace(action: string, workspaceEvent: boolean): UndoPlace | null {
  const rule = RULES.find((r) => action.startsWith(r.prefix))
  return (workspaceEvent ? rule?.shared : rule?.mine) ?? null
}
