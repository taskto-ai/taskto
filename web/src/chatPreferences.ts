import { useCallback, useEffect, useSyncExternalStore } from 'react'
import { api, type ChatPreferences, errorText, forAccount, ws } from './api'
import { useLoad } from './load'
import { onSessionChange, SessionEnded, sameLogin, sessionUser } from './session'
import { toast } from './ui/Toast'

export type ChatPreferencesChange = Partial<Omit<ChatPreferences, 'effective'>>

const pathOf = (workspace: number) => `${ws(workspace)}/chat-preferences`
const asMe = () => {
  const user = sessionUser()
  return user === null ? {} : forAccount(user)
}

let clock = 0
const known = new Map<number, { at: number; preferences: ChatPreferences }>()
const reading = new Map<number, Promise<unknown>>()
const readers = new Set<() => void>()
const savers = new Set<(workspace: number) => void>()

function keep(workspace: number, at: number, preferences: ChatPreferences) {
  if ((known.get(workspace)?.at ?? 0) > at) return
  known.set(workspace, { at, preferences })
  for (const tell of readers) tell()
}

onSessionChange(() => {
  known.clear()
  reading.clear()
  for (const tell of readers) tell()
})

function subscribe(tell: () => void) {
  readers.add(tell)
  return () => {
    readers.delete(tell)
  }
}

export function onChatPreferencesSaved(tell: (workspace: number) => void) {
  savers.add(tell)
}

function readChatPreferences(workspace: number) {
  const same = sameLogin()
  const at = ++clock
  const read = api<ChatPreferences>(pathOf(workspace), { headers: asMe() }).then((preferences) => {
    if (same()) keep(workspace, at, preferences)
  })
  reading.set(workspace, read)
  return read
}

const savedPart = ({ effective: _, ...saved }: ChatPreferences) => JSON.stringify(saved)

export async function rereadChatPreferences(workspace: number) {
  if (!reading.has(workspace)) return
  const same = sameLogin()
  const before = known.get(workspace)?.preferences
  await readChatPreferences(workspace).catch(() => {})
  const now = known.get(workspace)?.preferences
  if (!same() || !now || (before && savedPart(before) === savedPart(now))) return
  for (const tell of savers) tell(workspace)
}

export function useChatPreferences(workspace: number) {
  const { error, loading, reload } = useLoad(() => readChatPreferences(workspace), [workspace])
  const read = useCallback(() => known.get(workspace)?.preferences, [workspace])
  const data = useSyncExternalStore(subscribe, read)
  return { data, error, loading, reload }
}

export async function settledChatPreferences(workspace: number) {
  if (!known.has(workspace)) await reading.get(workspace)?.catch(() => {})
  return known.get(workspace)?.preferences
}

export function useReloadOnReturn(reload: () => void) {
  useEffect(() => {
    const returned = () => {
      if (!document.hidden) reload()
    }
    window.addEventListener('focus', returned)
    document.addEventListener('visibilitychange', returned)
    return () => {
      window.removeEventListener('focus', returned)
      document.removeEventListener('visibilitychange', returned)
    }
  }, [reload])
}

export async function saveChatPreferences(workspace: number, change: ChatPreferencesChange) {
  const same = sameLogin()
  const saved = await api<ChatPreferences>(pathOf(workspace), { method: 'PUT', body: change, headers: asMe() })
  if (!same()) throw new SessionEnded()
  keep(workspace, ++clock, saved)
  for (const tell of savers) tell(workspace)
}

export async function keepForNewChats(workspace: number, change: ChatPreferencesChange, message: string) {
  const same = sameLogin()
  try {
    await saveChatPreferences(workspace, change)
    toast({ message, tone: 'success' })
  } catch (e) {
    if (same()) toast({ message: errorText(e), tone: 'danger' })
  }
}
