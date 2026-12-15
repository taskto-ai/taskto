import { useEffect } from 'react'
import { type App, api, type ConversationDetail, ws } from '../api'
import { useLoad } from '../load'
import { onSessionChange } from '../session'
import { draftKey, readDraft, readDraftJson, writeDraft } from '../uiState'

export type BuilderSessionRecord = {
  space: number
  app?: number
  appCreatedAt?: string
  conversationCreatedAt?: string
  since?: number
}

const memory = new Map<string, BuilderSessionRecord>()
onSessionChange(() => memory.clear())

const sessionKey = (workspace: number, conversation: number) => draftKey('builder', workspace, conversation)
const lastKey = (workspace: number) => draftKey('builder', workspace, 'last')

export function readBuilderSession(workspace: number, conversation: number): BuilderSessionRecord | null {
  const key = sessionKey(workspace, conversation)
  const record = (key ? memory.get(key) : undefined) ?? readDraftJson<BuilderSessionRecord>(key)
  if (!record || !Number.isSafeInteger(record.space) || record.space <= 0) return null
  if (record.app !== undefined && (!Number.isSafeInteger(record.app) || record.app <= 0)) return null
  if (record.appCreatedAt !== undefined && typeof record.appCreatedAt !== 'string') return null
  if (record.since !== undefined && (!Number.isSafeInteger(record.since) || record.since < 0)) return null
  return record
}

export function keepBuilderSession(workspace: number, conversation: number, record: BuilderSessionRecord) {
  const key = sessionKey(workspace, conversation)
  if (key) memory.set(key, record)
  writeDraft(key, JSON.stringify(record))
  rememberBuilderConversation(workspace, conversation)
}

export function rememberBuilderConversation(workspace: number, conversation: number) {
  writeDraft(lastKey(workspace), String(conversation))
}

export function lastBuilderConversation(workspace: number): number | null {
  const id = Number(readDraft(lastKey(workspace)))
  return Number.isSafeInteger(id) && id > 0 && readBuilderSession(workspace, id) ? id : null
}

export function useRecheck(reload: () => void, enabled: boolean) {
  useEffect(() => {
    if (!enabled) return
    const timer = window.setInterval(reload, 30_000)
    window.addEventListener('focus', reload)
    return () => {
      window.clearInterval(timer)
      window.removeEventListener('focus', reload)
    }
  }, [enabled, reload])
}

export function useBuilderConversation(workspace: number, conversation: number | null) {
  const base = conversation === null ? null : `${ws(workspace)}/conversations/${conversation}`
  const check = useLoad(() => (base ? api<ConversationDetail>(base) : Promise.resolve(null)), [base])
  useRecheck(check.reload, base !== null)
  const data = check.data
  const owner =
    !check.error && data?.id === conversation && data.workspace_id === workspace && data.role === 'owner'
      ? data
      : undefined
  return { owner, loading: check.loading }
}

export function matchesResult(app: App, space: number, id: number, createdAt: string) {
  return app.space_id === space && app.id === id && app.created_at === createdAt
}

export function mayOpenBuilderResult(app: App) {
  return app.access.design || app.access.publish || Boolean(app.live && app.access.view && !app.archived_at)
}
