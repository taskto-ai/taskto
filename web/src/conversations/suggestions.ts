import { useCallback, useEffect, useRef } from 'react'
import { api } from '../api'
import type { ConversationSuggestion, ConversationSuggestions } from '../api.gen'
import { useLoad } from '../load'
import { useChanged } from '../memo'

export const SUGGESTIONS_POLL_MS = 10_000
export const MAX_WAITING = 5
const MAX_BYTES = 8192

export type SuggestionList = {
  items: ConversationSuggestion[]
  archived: boolean | null
  read: number
  reads: () => number
  error: string | null
  reload: () => void
}

type Read = { base: string; read: number; items: ConversationSuggestion[]; archived: boolean }

export function useSuggestions(base: string, enabled: boolean, live: boolean, trigger: unknown): SuggestionList {
  const count = useRef(0)
  const last = useRef<Read | null>(null)
  const { data, error, loading, reload } = useLoad(async () => {
    if (!enabled) return null
    if (document.hidden) return last.current?.base === base ? last.current : null
    const read = ++count.current
    const { suggestions, archived } = await api<ConversationSuggestions>(`${base}/suggestions`)
    const now = { base, read, items: suggestions, archived }
    if (now.read > (last.current?.read ?? 0)) last.current = now
    return now
  }, [base, enabled])
  if (useChanged(trigger) && !document.hidden) reload()
  useEffect(() => {
    if (!enabled) return
    const refresh = () => {
      if (!document.hidden) reload()
    }
    const timer = window.setInterval(refresh, SUGGESTIONS_POLL_MS)
    window.addEventListener('focus', refresh)
    document.addEventListener('visibilitychange', refresh)
    return () => {
      window.clearInterval(timer)
      window.removeEventListener('focus', refresh)
      document.removeEventListener('visibilitychange', refresh)
    }
  }, [enabled, reload])
  const problem = useRef({ base, error })
  if (!loading || problem.current.base !== base) problem.current = { base, error }
  const current = enabled && data?.base === base ? data : null
  return {
    items: current?.items ?? [],
    archived: current?.archived ?? null,
    read: current?.read ?? 0,
    reads: () => count.current,
    error: enabled && live ? problem.current.error : null,
    reload,
  }
}

const HIDDEN =
  /(?!\p{Variation_Selector}|\u200c|\u200d|\t|\n|\r\n)(?:\p{Default_Ignorable_Code_Point}|\p{Bidi_Control}|\p{Cc})/gu

export const showHidden = (text: string) =>
  text.replace(HIDDEN, (c) => `⟨U+${(c.codePointAt(0) ?? 0).toString(16).toUpperCase().padStart(4, '0')}⟩`)

const EXCERPT = 60

export function excerpt(text: string): string {
  const chars = [...showHidden(text).replace(/\s+/g, ' ').trim()]
  return chars.length > EXCERPT ? `${chars.slice(0, EXCERPT).join('')}…` : chars.join('')
}

export const tooLong = (text: string) => new TextEncoder().encode(text).length > MAX_BYTES

export function useLineFocus(open: boolean, onGone: () => void) {
  const button = useRef<HTMLButtonElement | null>(null)
  const lost = useRef(false)
  const wasOpen = useRef(open)
  useEffect(() => {
    const settle = !open && (wasOpen.current || lost.current)
    wasOpen.current = open
    lost.current = false
    if (!settle) return
    if (button.current) button.current.focus()
    else onGone()
  })
  return useCallback((el: HTMLButtonElement) => {
    button.current = el
    return () => {
      lost.current = document.activeElement === el
      button.current = null
    }
  }, [])
}
