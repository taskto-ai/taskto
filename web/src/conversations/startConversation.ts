import { api, type CliPermission, type Conversation, type Effort, type ModelRef, ws } from '../api'

export type ConversationStartRequest = {
  defaults?: 'all' | 'model'
  agent_id?: number
  standard_agent?: true
  model?: ModelRef
  effort?: Effort | 'default'
  cli_permissions?: Extract<CliPermission, 'ask'>
}

export const createConversation = (
  workspace: number,
  start: ConversationStartRequest,
  headers?: Record<string, string>,
) => api<Conversation>(`${ws(workspace)}/conversations`, { method: 'POST', body: start, headers })
