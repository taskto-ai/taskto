import { ws } from '../api'
import { routePath } from '../router'
import { onSessionChange } from '../session'
import { draftKey, readDraftJson, writeDraft } from '../uiState'
import { requestId } from './sendMessage'

export const firstBase = (workspace: number, item?: string) =>
  `${ws(workspace)}/conversations/start${item ? `/${item}` : ''}`
export const isAgentDraft = (item?: string) => item !== undefined && /^new-[a-z0-9-]+$/.test(item)
let handoff: { base: string; id: number } | undefined
onSessionChange(() => {
  handoff = undefined
})

export function saveDraftAgent(base: string, id?: number) {
  const key = draftKey('message', base, 'agent')
  writeDraft(key, id ? String(id) : null)
  if (handoff?.base === base) handoff = undefined
  if (id && readDraftJson<number>(key) !== id) handoff = { base, id }
}

export function readDraftAgent(base: string) {
  return handoff?.base === base ? handoff.id : readDraftJson<number>(draftKey('message', base, 'agent'))
}

export function startAgentDraft(workspace: number, agentId?: number) {
  const item = `new-${requestId()}`
  saveDraftAgent(firstBase(workspace, item), agentId)
  return routePath({ workspace, section: 'conversations', item })
}
