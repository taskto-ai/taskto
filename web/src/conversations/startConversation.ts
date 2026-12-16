import { api, type Conversation, type ModelRef, ws } from '../api'

export const createConversation = (workspace: number, model?: ModelRef) =>
  api<Conversation>(`${ws(workspace)}/conversations`, { method: 'POST', body: model ? { model } : {} })
