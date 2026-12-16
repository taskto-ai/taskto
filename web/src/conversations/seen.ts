import { useCallback, useEffect, useRef, useState } from 'react'
import { draftKey, readDraftJson } from '../uiState'
import { maxListEntries, saveListState } from './listStorage'

export const MAX_SEEN = 500

export type Seen = { baseline: string; seen: Record<string, string>; marked?: Record<string, string> }

type Row = { id: number; updated_at: string }

export function seenKey(workspace: number): string | null {
  return draftKey('seen', workspace)
}

function valid(value: unknown): value is Seen {
  if (typeof value !== 'object' || value === null) return false
  const v = value as Partial<Seen>
  if (typeof v.baseline !== 'string' || typeof v.seen !== 'object' || v.seen === null) return false
  return (
    Object.values(v.seen).every((x) => typeof x === 'string') &&
    (v.marked === undefined ||
      (typeof v.marked === 'object' &&
        v.marked !== null &&
        Object.values(v.marked).every((x) => typeof x === 'string')))
  )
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
  return row.updated_at > (state.marked?.[row.id] ?? state.seen[String(row.id)] ?? state.baseline)
}

export function markSeen(state: Seen, row: Row): Seen {
  if (!isUnread(state, row)) return state
  const marked = { ...state.marked }
  delete marked[row.id]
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
  return { baseline, seen, marked }
}

export function markRows(state: Seen, rows: readonly Row[], unread: boolean): Seen {
  const marked = { ...state.marked }
  for (const row of rows) {
    delete marked[row.id]
    const automatic = row.updated_at > (state.seen[row.id] ?? state.baseline)
    if (automatic !== unread) marked[row.id] = unread ? '' : row.updated_at
  }
  return { ...state, marked }
}

export function useSeen(
  workspace: number,
  rows: readonly Row[] | undefined,
  openIds: readonly number[],
  first: boolean,
) {
  const key = seenKey(workspace)
  const [state, setState] = useState<Seen | null>(() => readSeen(key))
  const [keyOfState, setKeyOfState] = useState(key)
  if (keyOfState !== key) {
    setKeyOfState(key)
    setState(readSeen(key))
  }
  const save = useCallback(
    (next: Seen) => {
      if (!saveListState(key, next)) return false
      setState(next)
      return true
    },
    [key],
  )
  const opened = useRef({ key, versions: new Map<number, string>() })
  useEffect(() => {
    if (key === null || rows === undefined) return
    const stored = readSeen(key)
    let next = stored
    if (next === null) {
      if (!first) return
      next = firstSeen(rows)
    }
    const versions = new Map<number, string>()
    const open = new Set(openIds)
    for (const row of rows) {
      if (!open.has(row.id)) continue
      versions.set(row.id, row.updated_at)
      if (opened.current.key !== key || opened.current.versions.get(row.id) !== row.updated_at)
        next = markSeen(next, row)
    }
    opened.current = { key, versions }
    if (next !== stored) save(next)
  }, [key, rows, openIds, first, save])
  useEffect(() => {
    if (key === null) return
    const changed = (e: StorageEvent) => {
      if (e.key === key) setState(readSeen(key))
    }
    window.addEventListener('storage', changed)
    return () => window.removeEventListener('storage', changed)
  }, [key])
  const mark = (selected: readonly Row[], unread: boolean) => {
    if (!rows || !first) return false
    const current = readSeen(key) ?? state ?? firstSeen(rows)
    const next = markRows(current, selected, unread)
    const size = Object.keys(next.marked ?? {}).length
    if (size > maxListEntries && size > Object.keys(current.marked ?? {}).length) return false
    return save(next)
  }
  return { state, mark }
}
