import type { ChatPreferences } from '../api'

export const PREFERENCES = 'GET /api/workspaces/1/chat-preferences'
export const SAVE_PREFERENCES = 'PUT /api/workspaces/1/chat-preferences'

export function chatPreferences({
  effective,
  ...saved
}: Partial<Omit<ChatPreferences, 'effective'>> & {
  effective?: Partial<ChatPreferences['effective']>
} = {}): ChatPreferences {
  const all = {
    agent_id: null,
    model: null,
    effort: null,
    agent_activity: 'collapsed' as const,
    cli_permissions: 'ask' as const,
    ...saved,
  }
  const { agent_id, model, effort, cli_permissions } = all
  return { ...all, effective: { agent_id, model, effort, cli_permissions, notes: [], ...effective } }
}
