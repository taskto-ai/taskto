import type { Doc } from '../api'
import { sessionUser } from '../session'
import { readJson, writeState } from '../uiState'

export const RECENT_FILES = 10

export type Viewed = { path: string; time: string }
export type RecentFile = Viewed & { kind: 'edited' | 'viewed' }

const viewedKey = (workspace: number, space: number) => {
  const user = sessionUser()
  return user === null ? null : `taskto:viewed:${user}:${workspace}:${space}`
}

function isViewed(value: unknown): value is Viewed {
  if (!value || typeof value !== 'object') return false
  const { path, time } = value as Viewed
  return typeof path === 'string' && typeof time === 'string' && !Number.isNaN(Date.parse(time))
}

export function readViewed(workspace: number, space: number): Viewed[] {
  const key = viewedKey(workspace, space)
  const raw = key && readJson<unknown>(key)
  return Array.isArray(raw) ? raw.filter(isViewed).slice(0, RECENT_FILES) : []
}

export function rememberViewed(workspace: number, space: number, path: string): void {
  const key = viewedKey(workspace, space)
  if (!key) return
  const others = readViewed(workspace, space).filter((v) => v.path !== path)
  const next = [{ path, time: new Date().toISOString() }, ...others].slice(0, RECENT_FILES)
  writeState(key, JSON.stringify(next))
}

export function recentFiles(edited: Viewed[], viewed: Viewed[], docs: Doc[]) {
  const listed = new Set(docs.map((d) => d.path))
  const latest = new Map<string, RecentFile>()
  const all: RecentFile[] = [
    ...edited.map(({ path, time }) => ({ path, time, kind: 'edited' as const })),
    ...viewed.map(({ path, time }) => ({ path, time, kind: 'viewed' as const })),
  ]
  for (const file of all) {
    if (!listed.has(file.path)) continue
    const known = latest.get(file.path)
    if (!known || Date.parse(file.time) > Date.parse(known.time)) latest.set(file.path, file)
  }
  return [...latest.values()].sort((a, b) => Date.parse(b.time) - Date.parse(a.time)).slice(0, RECENT_FILES)
}
