import { useCallback, useEffect, useRef, useState } from 'react'
import type { EventSourceFactory } from '../conversations/useConversationStream'
import { beingSaved, closeBoard } from './closing'
import { type BoardState, BoardSync, EMPTY_STATE } from './sync'

const defaultFactory: EventSourceFactory = (url) => new EventSource(url)

export type BoardOptions = {
  name: string
  snapshotUrl: string
  opsUrl: string
  liveUrl: string
  canWrite: boolean
  factory?: EventSourceFactory
}

export function useBoard({ name, snapshotUrl, opsUrl, liveUrl, canWrite, factory = defaultFactory }: BoardOptions) {
  const [board, setBoard] = useState<{ sync: BoardSync | null; state: BoardState }>({ sync: null, state: EMPTY_STATE })
  const factoryRef = useRef(factory)
  factoryRef.current = factory
  const nameRef = useRef(name)
  nameRef.current = name

  useEffect(() => {
    let sync: BoardSync | null = null
    let left = false
    const open = () => {
      if (left) return
      const opened = new BoardSync({
        snapshotUrl,
        opsUrl,
        liveUrl,
        canWrite,
        factory: (url) => factoryRef.current(url),
        onState: (state) => setBoard((b) => (b.sync === opened ? { sync: opened, state } : b)),
      })
      sync = opened
      setBoard({ sync, state: EMPTY_STATE })
    }
    const earlier = beingSaved(opsUrl)
    if (earlier) {
      setBoard({ sync: null, state: { ...EMPTY_STATE, status: 'saving' } })
      void earlier.then(open)
    } else open()
    const hidden = () => {
      if (document.visibilityState === 'hidden') sync?.flush()
    }
    const leaving = () => sync?.leave()
    const beforeUnload = (e: BeforeUnloadEvent) => {
      if (sync?.unsaved()) e.preventDefault()
    }
    document.addEventListener('visibilitychange', hidden)
    window.addEventListener('pagehide', leaving)
    window.addEventListener('beforeunload', beforeUnload)
    return () => {
      document.removeEventListener('visibilitychange', hidden)
      window.removeEventListener('pagehide', leaving)
      window.removeEventListener('beforeunload', beforeUnload)
      left = true
      if (sync) closeBoard(opsUrl, nameRef.current, sync)
    }
  }, [snapshotUrl, opsUrl, liveUrl, canWrite])

  const { sync, state } = board
  const clearNotices = useCallback(() => sync?.clearNotices(), [sync])
  return { ...state, sync, clearNotices }
}
