import { api, type Conversation, ws } from '../api'

export const createConversation = (workspace: number, headers?: Record<string, string>) =>
  api<Conversation>(`${ws(workspace)}/conversations`, { method: 'POST', body: {}, headers })
