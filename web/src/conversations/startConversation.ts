import { api, type Conversation, ws } from '../api'

export const createConversation = (workspace: number) =>
  api<Conversation>(`${ws(workspace)}/conversations`, { method: 'POST', body: {} })
