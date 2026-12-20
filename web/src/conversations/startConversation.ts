import { api, type Conversation, type ModelRef, ws } from '../api'

export const createConversation = (
  workspace: number,
  model?: ModelRef,
  headers?: Record<string, string>,
  agentId?: number,
) =>
  api<Conversation>(`${ws(workspace)}/conversations`, { method: 'POST', body: { model, agent_id: agentId }, headers })
