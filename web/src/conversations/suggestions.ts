import { useEffect, useRef } from 'react'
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

export function useSuggestions(base: string, enabled: boolean, live: boolean, trigger: unknown): SuggestionList {
  const count = useRef(0)
  const { data, error, reload } = useLoad(async () => {
    const read = ++count.current
    if (!enabled) return null
    const { suggestions, archived } = await api<ConversationSuggestions>(`${base}/suggestions`)
    return { base, read, items: suggestions, archived }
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
  const current = enabled && data?.base === base ? data : null
  return {
    items: current?.items ?? [],
    archived: current?.archived ?? null,
    read: current?.read ?? 0,
    reads: () => count.current,
    error: enabled && live ? error : null,
    reload,
  }
}

const JOINING =
  '[\\p{scx=Arab}\\p{scx=Syrc}\\p{scx=Mong}\\p{scx=Deva}\\p{scx=Beng}\\p{scx=Guru}\\p{scx=Gujr}\\p{scx=Orya}\\p{scx=Taml}\\p{scx=Telu}\\p{scx=Knda}\\p{scx=Mlym}\\p{scx=Sinh}\\p{scx=Khmr}\\p{scx=Mymr}]'
const PICTURE = '\\p{Extended_Pictographic}'
const NEEDED = [
  `(?<=${JOINING})[\\u200c\\u200d](?=${JOINING})`,
  `(?<=${PICTURE}(?:\\ufe0f|\\p{Emoji_Modifier})?)\\u200d(?=${PICTURE})`,
  `(?<=${PICTURE})[\\ufe0e\\ufe0f]`,
  '(?<=[0-9#*])\\ufe0f(?=\\u20e3)',
].join('|')
const UNSEEN = '\\p{Default_Ignorable_Code_Point}|[\\ufff9-\\ufffb]|\\r(?!\\n)|(?![\\t\\n\\r])\\p{Cc}'
const HIDDEN = new RegExp(`(?!${NEEDED})(?:${UNSEEN})`, 'gu')

export const showHidden = (text: string) =>
  text.replace(HIDDEN, (c) => `⟨U+${(c.codePointAt(0) ?? 0).toString(16).toUpperCase().padStart(4, '0')}⟩`)

const EXCERPT = 60

export function excerpt(text: string): string {
  const chars = [...showHidden(text).replace(/\s+/g, ' ').trim()]
  return chars.length > EXCERPT ? `${chars.slice(0, EXCERPT).join('')}…` : chars.join('')
}

export const tooLong = (text: string) => new TextEncoder().encode(text).length > MAX_BYTES
