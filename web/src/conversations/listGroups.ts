import { useEffect, useState } from 'react'
import type { ConversationListItem } from '../api'
import { draftKey, readDraftJson, writeDraft } from '../uiState'
import { isUnread, type Seen } from './seen'

const order = ['waiting', 'running', 'unread', 'pinned', 'yours', 'routines'] as const
type Group = (typeof order)[number]

function groupOf(c: ConversationListItem, seen: Seen | null, pinned: boolean): Group {
  if (c.role === 'owner' && c.pending_questions > 0) return 'waiting'
  if (c.running) return 'running'
  if (isUnread(seen, c)) return 'unread'
  if (pinned) return 'pinned'
  return c.origin?.kind === 'routine' ? 'routines' : 'yours'
}

export function listGroups(rows: ConversationListItem[], seen: Seen | null, pins: number[]) {
  const groups = new Map<Group, ConversationListItem[]>(order.map((name) => [name, []]))
  const remaining = new Map(rows.map((c) => [c.id, c]))
  for (const id of pins) {
    const c = remaining.get(id)
    if (!c) continue
    groups.get(groupOf(c, seen, true))?.push(c)
    remaining.delete(id)
  }
  for (const c of remaining.values()) groups.get(groupOf(c, seen, false))?.push(c)
  return Array.from(groups, ([name, items]) => ({ name, items })).filter((g) => g.items.length)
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
    setPins(next)
    writeDraft(key, next.length ? JSON.stringify(next) : null)
  }
  const pin = (items: ConversationListItem[], value: boolean) => {
    const ids = new Set(items.map((c) => c.id))
    save(value ? Array.from(new Set([...pins, ...ids])) : pins.filter((id) => !ids.has(id)))
  }
  const swap = (id: number, other: number) => {
    save(pins.map((p) => (p === id ? other : p === other ? id : p)))
  }
  return { pins, pin, swap }
}
