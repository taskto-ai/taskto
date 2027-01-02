import { ws } from '../api'
import type { Section } from '../router'

export const WAITING_KINDS = [
  'permission',
  'child_question',
  'assistant_request',
  'routine_acceptance',
  'routine_permission',
  'routine_continue',
  'memory',
  'suggestion',
  'browser',
] as const

export type WaitingKind = (typeof WAITING_KINDS)[number]

export type WaitingTarget = { section: Section; item?: string }

export type WaitingItem = {
  id: string
  kind: WaitingKind
  title: string
  created_at?: string
  count: number
  since: string | null
  until: string | null
  target: WaitingTarget
}

export type WaitingUnread = {
  kind: WaitingKind
  title?: string
  created_at?: string
  computer?: string
  target?: WaitingTarget
}

export type WaitingList = { items: WaitingItem[]; unread: WaitingUnread[] }

export const waitingPath = (workspace: number) => `${ws(workspace)}/waiting`

export const knownKinds = (list: WaitingList): WaitingList => ({
  ...list,
  items: list.items.filter((item) => WAITING_KINDS.includes(item.kind)),
})
