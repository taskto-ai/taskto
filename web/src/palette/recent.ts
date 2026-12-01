import { readJson, writeState } from '../uiState'

export const RECENT_LIMIT = 5

export const PALETTE_GROUPS = ['apps', 'boards', 'spaces', 'documents', 'cards', 'records', 'conversations'] as const

export type PaletteGroup = (typeof PALETTE_GROUPS)[number]

export type RecentItem = {
  id: string
  group: PaletteGroup
  title: string
  detail: string
  path: string
}

const groups = new Set<string>(PALETTE_GROUPS)

export function recentKey(user: number, workspace: number): string {
  return `taskto:palette:${user}:${workspace}`
}

function isRecent(value: unknown): value is RecentItem {
  if (!value || typeof value !== 'object') return false
  const item = value as RecentItem
  return (
    typeof item.id === 'string' &&
    groups.has(item.group) &&
    typeof item.title === 'string' &&
    typeof item.detail === 'string' &&
    typeof item.path === 'string' &&
    item.path.startsWith('/')
  )
}

export function readRecent(user: number, workspace: number): RecentItem[] {
  const raw = readJson<unknown>(recentKey(user, workspace))
  if (!Array.isArray(raw)) return []
  return raw.filter(isRecent).slice(0, RECENT_LIMIT)
}

export function rememberRecent(user: number, workspace: number, item: RecentItem): void {
  const next = [item, ...readRecent(user, workspace).filter((r) => r.id !== item.id)].slice(0, RECENT_LIMIT)
  writeState(recentKey(user, workspace), JSON.stringify(next))
}
