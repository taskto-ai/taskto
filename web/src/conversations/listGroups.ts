import { useEffect, useState } from 'react'
import type { ConversationListItem } from '../api'
import { draftKey, readDraftJson } from '../uiState'
import { maxListEntries, saveListState } from './listStorage'
import { isUnread, type Seen } from './seen'

const order = ['waiting', 'running', 'unread', 'pinned', 'yours', 'routines', 'done'] as const
type Group = (typeof order)[number]

function groupOf(c: ConversationListItem, seen: Seen | null, pinned: boolean): Group {
  if (c.role === 'owner' && c.pending_questions > 0) return 'waiting'
  if (c.running) return 'running'
  if (isUnread(seen, c)) return 'unread'
  if (c.completed && !c.state_unknown) return 'done'
  if (pinned) return 'pinned'
  return c.origin?.kind === 'routine' ? 'routines' : 'yours'
}

export function listGroups(rows: ConversationListItem[], seen: Seen | null, pins: number[]) {
  const groups = new Map<Group, ConversationListItem[]>(order.map((name) => [name, []]))
  const ids = new Set(rows.map((c) => c.id))
  const nested = new Map<number, ConversationListItem[]>()
  for (const c of rows) {
    if (!c.parent_id || !ids.has(c.parent_id)) continue
    const children = nested.get(c.parent_id) ?? []
    children.push(c)
    nested.set(c.parent_id, children)
  }
  const remaining = new Map(rows.filter((c) => !c.parent_id || !ids.has(c.parent_id)).map((c) => [c.id, c]))
  for (const id of pins) {
    const c = remaining.get(id)
    if (!c) continue
    groups.get(groupOf(c, seen, true))?.push(c)
    remaining.delete(id)
  }
  for (const c of remaining.values()) groups.get(groupOf(c, seen, false))?.push(c)
  return Array.from(groups, ([name, items]) => ({
    name,
    items: items.flatMap((item) => [item, ...(nested.get(item.id) ?? [])]),
  })).filter((g) => g.items.length)
}

function readPins(key: string | null): number[] {
  const ids = readDraftJson<unknown>(key)
  return Array.isArray(ids) && ids.every(Number.isSafeInteger) ? [...new Set<number>(ids)] : []
}

export function usePins(workspace: number) {
  const key = draftKey('conversation-list', workspace, 'pins')
  const [pins, setPins] = useState(() => readPins(key))
  useEffect(() => {
    const changed = (event: StorageEvent) => {
      if (event.key === key) setPins(readPins(key))
    }
    window.addEventListener('storage', changed)
    return () => window.removeEventListener('storage', changed)
  }, [key])
  const save = (next: number[]) => {
    if (!saveListState(key, next.length ? next : null)) return false
    setPins(next)
    return true
  }
  const pin = (items: ConversationListItem[], value: boolean) => {
    const ids = new Set(items.map((c) => c.id))
    const current = readPins(key)
    const next = value ? Array.from(new Set([...current, ...ids])) : current.filter((id) => !ids.has(id))
    if (next.length > maxListEntries && next.length > current.length) return false
    return save(next)
  }
  const swap = (id: number, other: number) => {
    const current = readPins(key)
    if (!current.includes(id) || !current.includes(other)) return false
    return save(current.map((p) => (p === id ? other : p === other ? id : p)))
  }
  return { pins, pin, swap }
}
