import { useEffect, useState } from 'react'
import { api, ws } from '../api'
import type { ConversationResult, SearchResult } from '../search/Search'
import { sameLogin } from '../session'
import { likelyCredential } from './credentialDetector'

type Found = { key: string; same: () => boolean; documents: SearchResult[]; conversations: ConversationResult[] }

const NONE = { documents: [] as SearchResult[], conversations: [] as ConversationResult[] }
const DELAY = 150
const LIMIT = 5

async function results<T>(path: string, signal: AbortSignal): Promise<T[]> {
  try {
    return (await api<{ results?: T[] }>(path, { signal }))?.results ?? []
  } catch {
    return []
  }
}

export function useMentionSearch(workspace: number, query: string, enabled: boolean) {
  const [found, setFound] = useState<Found | null>(null)
  const wanted = enabled && query.trim() !== '' && !likelyCredential(query)
  const key = `${workspace}\n${query}`
  useEffect(() => {
    if (!wanted) return
    const same = sameLogin()
    const controller = new AbortController()
    const timer = setTimeout(() => {
      const q = encodeURIComponent(query)
      const publish = (part: Partial<Pick<Found, 'documents' | 'conversations'>>) =>
        setFound((all) => ({ ...NONE, ...(all?.key === key ? all : {}), ...part, key, same }))
      results<SearchResult>(`${ws(workspace)}/search?q=${q}&limit=${LIMIT}`, controller.signal).then((documents) =>
        publish({ documents }),
      )
      results<ConversationResult>(
        `${ws(workspace)}/search/conversations?q=${q}&limit=${LIMIT}`,
        controller.signal,
      ).then((conversations) => publish({ conversations }))
    }, DELAY)
    return () => {
      clearTimeout(timer)
      controller.abort()
    }
  }, [wanted, workspace, query, key])
  return wanted && found?.key === key && found.same() ? found : NONE
}
