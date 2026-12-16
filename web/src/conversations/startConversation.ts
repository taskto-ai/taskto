import { api, type Conversation, type ModelRef, ws } from '../api'

export const createConversation = (workspace: number, model?: ModelRef, headers?: Record<string, string>) =>
  api<Conversation>(`${ws(workspace)}/conversations`, { method: 'POST', body: model ? { model } : {}, headers })
