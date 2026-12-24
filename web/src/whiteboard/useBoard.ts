import { useCallback, useEffect, useRef, useState } from 'react'
import type { EventSourceFactory } from '../conversations/useConversationStream'
import { type BoardState, BoardSync, EMPTY_STATE } from './sync'

const defaultFactory: EventSourceFactory = (url) => new EventSource(url)

export type BoardOptions = {
  snapshotUrl: string
  opsUrl: string
  liveUrl: string
  canWrite: boolean
  factory?: EventSourceFactory
}

export function useBoard({ snapshotUrl, opsUrl, liveUrl, canWrite, factory = defaultFactory }: BoardOptions) {
  const [board, setBoard] = useState<{ sync: BoardSync | null; state: BoardState }>({ sync: null, state: EMPTY_STATE })
  const factoryRef = useRef(factory)
  factoryRef.current = factory

  useEffect(() => {
    const sync = new BoardSync({
      snapshotUrl,
      opsUrl,
      liveUrl,
      canWrite,
      factory: (url) => factoryRef.current(url),
      onState: (state) => setBoard((b) => (b.sync === sync ? { sync, state } : b)),
    })
    setBoard({ sync, state: EMPTY_STATE })
    const hidden = () => {
      if (document.visibilityState === 'hidden') sync.flush()
    }
    const leaving = () => sync.leave()
    const beforeUnload = (e: BeforeUnloadEvent) => {
      if (sync.unsaved()) e.preventDefault()
    }
    document.addEventListener('visibilitychange', hidden)
    window.addEventListener('pagehide', leaving)
    window.addEventListener('beforeunload', beforeUnload)
    return () => {
      document.removeEventListener('visibilitychange', hidden)
      window.removeEventListener('pagehide', leaving)
      window.removeEventListener('beforeunload', beforeUnload)
      sync.end()
    }
  }, [snapshotUrl, opsUrl, liveUrl, canWrite])

  const { sync, state } = board
  const clearNotices = useCallback(() => sync?.clearNotices(), [sync])
  return { ...state, sync, clearNotices }
}
