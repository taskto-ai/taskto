import { useCallback, useEffect, useState } from 'react'
import { draftKey, readDraftJson, writeDraft } from '../uiState'

export const MAX_SEEN = 500

export type Seen = { baseline: string; seen: Record<string, string> }

type Row = { id: number; updated_at: string }

export function seenKey(workspace: number): string | null {
  return draftKey('seen', workspace)
}

function valid(value: unknown): value is Seen {
  if (typeof value !== 'object' || value === null) return false
  const v = value as { baseline?: unknown; seen?: unknown }
  if (typeof v.baseline !== 'string' || typeof v.seen !== 'object' || v.seen === null) return false
  return Object.values(v.seen).every((x) => typeof x === 'string')
}

export function readSeen(key: string | null): Seen | null {
  const value = readDraftJson<unknown>(key)
  return valid(value) ? value : null
}

export function firstSeen(rows: readonly Row[]): Seen {
  return {
    baseline:
      rows
        .map((r) => r.updated_at)
        .sort()
        .at(-1) ?? '',
    seen: {},
  }
}

export function isUnread(state: Seen | null, row: Row): boolean {
  if (state === null) return false
  return row.updated_at > (state.seen[String(row.id)] ?? state.baseline)
}

export function markSeen(state: Seen, row: Row): Seen {
  if (!isUnread(state, row)) return state
  const seen = { ...state.seen, [String(row.id)]: row.updated_at }
  let baseline = state.baseline
  const entries = Object.entries(seen)
  if (entries.length > MAX_SEEN) {
    entries.sort((a, b) => (a[1] < b[1] ? -1 : a[1] > b[1] ? 1 : 0))
    for (const [id, at] of entries.slice(0, entries.length - MAX_SEEN)) {
      delete seen[id]
      if (at > baseline) baseline = at
    }
  }
  return { baseline, seen }
}

export function useSeen(workspace: number, rows: readonly Row[] | undefined, openId: number | null, first: boolean) {
  const key = seenKey(workspace)
  const [state, setState] = useState<Seen | null>(() => readSeen(key))
  const [keyOfState, setKeyOfState] = useState(key)
  if (keyOfState !== key) {
    setKeyOfState(key)
    setState(readSeen(key))
  }
  const save = useCallback(
    (next: Seen) => {
      setState(next)
      writeDraft(key, JSON.stringify(next))
    },
    [key],
  )
  useEffect(() => {
    if (key === null || rows === undefined) return
    const stored = readSeen(key)
    let next = stored
    if (next === null) {
      if (!first) return
      next = firstSeen(rows)
    }
    const open = openId === null ? undefined : rows.find((r) => r.id === openId)
    if (open) next = markSeen(next, open)
    if (next !== stored) save(next)
  }, [key, rows, openId, first, save])
  useEffect(() => {
    if (key === null) return
    const changed = (e: StorageEvent) => {
      if (e.key === key) setState(readSeen(key))
    }
    window.addEventListener('storage', changed)
    return () => window.removeEventListener('storage', changed)
  }, [key])
  return state
}
