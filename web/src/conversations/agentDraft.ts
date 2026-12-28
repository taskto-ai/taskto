import { ws } from '../api'
import { routePath } from '../router'
import { onSessionChange } from '../session'
import { draftKey, readDraftJson, writeDraft } from '../uiState'
import { requestId } from './sendMessage'

export const STANDARD_AGENT = 'standard'
export type DraftAgent = number | typeof STANDARD_AGENT

export const firstBase = (workspace: number, item?: string) =>
  `${ws(workspace)}/conversations/start${item ? `/${item}` : ''}`
export const isAgentDraft = (item?: string) => item !== undefined && /^new-[a-z0-9-]+$/.test(item)
let handoff: { base: string; agent: DraftAgent } | undefined
onSessionChange(() => {
  handoff = undefined
})

export function saveDraftAgent(base: string, agent?: DraftAgent) {
  const key = draftKey('message', base, 'agent')
  writeDraft(key, agent ? JSON.stringify(agent) : null)
  if (handoff?.base === base) handoff = undefined
  if (agent && readDraftJson<DraftAgent>(key) !== agent) handoff = { base, agent }
}

export function readDraftAgent(base: string) {
  return handoff?.base === base ? handoff.agent : readDraftJson<DraftAgent>(draftKey('message', base, 'agent'))
}

export function startAgentDraft(workspace: number, agent: DraftAgent) {
  const item = `new-${requestId()}`
  saveDraftAgent(firstBase(workspace, item), agent)
  return routePath({ workspace, section: 'conversations', item })
}
