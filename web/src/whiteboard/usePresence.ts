import { useCallback, useEffect, useRef, useState } from 'react'
import { api } from '../api'
import type { EventSourceFactory } from '../conversations/useConversationStream'
import { onSessionChange, sameSession, sessionUser } from '../session'
import { CURSOR_EVERY_MS, CURSOR_IDLE_MS, EMPTY_PRESENCE, type PresenceState, reduce } from './presence'

export const RECONNECT_MS = 3000
export const RECONNECT_MAX_MS = 60_000

const defaultFactory: EventSourceFactory = (url) => new EventSource(url)

export type PresenceOptions = {
  liveUrl: string
  cursorUrl: string
  factory?: EventSourceFactory
}

export function usePresence({ liveUrl, cursorUrl, factory = defaultFactory }: PresenceOptions) {
  const [state, setState] = useState<PresenceState>(EMPTY_PRESENCE)
  const [now, setNow] = useState(() => Date.now())
  const factoryRef = useRef(factory)
  factoryRef.current = factory
  const sendRef = useRef<(x: number, y: number) => void>(() => undefined)

  useEffect(() => {
    const same = sameSession()
    const me = sessionUser()
    let source: ReturnType<EventSourceFactory> | null = null
    let retry: ReturnType<typeof setTimeout> | undefined
    let tick: ReturnType<typeof setTimeout> | undefined
    let lastSent = Number.NEGATIVE_INFINITY
    let pending: { x: number; y: number } | null = null
    let stopped = false
    let refusals = 0
    setState(EMPTY_PRESENCE)

    const stop = () => {
      stopped = true
      clearTimeout(retry)
      clearTimeout(tick)
      pending = null
      source?.close()
      source = null
      setState(EMPTY_PRESENCE)
    }
    const alive = () => !stopped && same()

    const connect = () => {
      if (!alive() || me === null) return
      const es = factoryRef.current(liveUrl)
      source = es
      es.onmessage = (ev) => {
        if (!alive() || es !== source) return
        let event: { type?: string; data?: unknown }
        try {
          event = JSON.parse(ev.data)
        } catch {
          return
        }
        if (typeof event.type !== 'string') return
        refusals = 0
        const at = Date.now()
        setNow(at)
        setState((s) => reduce(s, { type: event.type as string, data: event.data }, me, at))
        if (event.type === 'resync') {
          es.close()
          source = null
          retry = setTimeout(connect, RECONNECT_MS)
        }
      }
      es.onerror = () => {
        if (es !== source) return
        setState(EMPTY_PRESENCE)
        if (es.readyState === 2) {
          clearTimeout(retry)
          retry = setTimeout(connect, Math.min(RECONNECT_MS * 2 ** refusals, RECONNECT_MAX_MS))
          refusals++
        }
      }
    }

    const post = (x: number, y: number) => {
      lastSent = Date.now()
      api(cursorUrl, { method: 'POST', body: { x, y } }).catch(() => undefined)
    }
    sendRef.current = (x, y) => {
      if (!alive()) return
      const wait = lastSent + CURSOR_EVERY_MS - Date.now()
      if (wait <= 0 && tick === undefined) {
        post(x, y)
        return
      }
      pending = { x, y }
      if (tick === undefined) {
        tick = setTimeout(
          () => {
            tick = undefined
            const p = pending
            pending = null
            if (p && alive()) post(p.x, p.y)
          },
          Math.max(wait, 0),
        )
      }
    }

    const unwatch = onSessionChange(() => {
      if (!same()) stop()
    })
    connect()
    return () => {
      unwatch()
      stop()
      sendRef.current = () => undefined
    }
  }, [liveUrl, cursorUrl])

  const watching = state.cursors.length > 0
  useEffect(() => {
    if (!watching) return
    const id = setInterval(() => setNow(Date.now()), Math.min(1000, CURSOR_IDLE_MS))
    return () => clearInterval(id)
  }, [watching])

  const sendCursor = useCallback((x: number, y: number) => sendRef.current(x, y), [])
  return { members: state.members, cursors: state.cursors, now, sendCursor }
}
