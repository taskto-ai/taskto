import { useEffect, useRef } from 'react'
import { api } from '../api'
import type { ConversationSuggestion, ConversationSuggestions } from '../api.gen'
import { useLoad } from '../load'
import { useChanged } from '../memo'

export const SUGGESTIONS_POLL_MS = 10_000
export const MAX_WAITING = 5
const MAX_BYTES = 8192

export type Refusal = 'note' | 'tooLong'

export type SuggestionList = {
  items: ConversationSuggestion[]
  read: number
  reads: () => number
  error: string | null
  reload: () => void
}

export function useSuggestions(base: string, enabled: boolean, live: boolean, trigger: unknown): SuggestionList {
  const count = useRef(0)
  const { data, error, reload } = useLoad(() => {
    const read = ++count.current
    if (!enabled) return Promise.resolve({ base, read, items: [] })
    return api<ConversationSuggestions>(`${base}/suggestions`).then((r) => ({ base, read, items: r.suggestions }))
  }, [base, enabled])
  if (useChanged(trigger)) reload()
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
  const current = enabled && data?.base === base ? data : undefined
  return {
    items: current?.items ?? [],
    read: current?.read ?? 0,
    reads: () => count.current,
    error: enabled && live ? error : null,
    reload,
  }
}

const HIDDEN =
  /[\u00ad\u061c\u180e\u200b\u200e\u200f\u202a-\u202e\u2060-\u206f\ufeff\u{e0000}-\u{e0fff}]|(?![\t\n\r])\p{Cc}/gu

export const showHidden = (text: string) =>
  text.replace(HIDDEN, (c) => `[U+${(c.codePointAt(0) ?? 0).toString(16).toUpperCase().padStart(4, '0')}]`)

export const withoutHidden = (text: string) => text.replace(HIDDEN, '')

export const tooLong = (text: string) => new TextEncoder().encode(text).length > MAX_BYTES
