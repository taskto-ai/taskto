import { useCallback, useEffect, useRef, useState } from 'react'
import {
  ApiError,
  type WhiteboardOp,
  type WhiteboardShape,
  type WhiteboardSnapshot,
  whiteboardOps,
  whiteboardSnapshot,
} from '../api'
import type { EventSourceFactory } from '../conversations/useConversationStream'
import { onSessionChange, sameSession, sessionUser } from '../session'
import { applyOps, type LiveEvent, type OpsEvent, parseOpsEvent, parseReplacedEvent, type ReplacedEvent } from './ops'
import { RECONNECT_MAX_MS, RECONNECT_MS } from './usePresence'

export type BoardStatus = 'connecting' | 'live' | 'retrying' | 'gone' | 'invalid'
export type ReplacedNote = ReplacedEvent
export type BoardState = {
  status: BoardStatus
  shapes: WhiteboardShape[]
  seq: number
  replaced: ReplacedNote | null
  refused: ApiError | null
}

const EMPTY: BoardState = { status: 'connecting', shapes: [], seq: 0, replaced: null, refused: null }

const defaultFactory: EventSourceFactory = (url) => new EventSource(url)

export type BoardOptions = {
  snapshotUrl: string
  opsUrl: string
  liveUrl: string
  factory?: EventSourceFactory
}

export function useBoard({ snapshotUrl, opsUrl, liveUrl, factory = defaultFactory }: BoardOptions) {
  const [state, setState] = useState<BoardState>(EMPTY)
  const factoryRef = useRef(factory)
  factoryRef.current = factory
  const sendRef = useRef<(ops: WhiteboardOp[]) => void>(() => undefined)
  const clearRef = useRef<() => void>(() => undefined)

  useEffect(() => {
    const same = sameSession()
    const me = sessionUser()
    let source: ReturnType<EventSourceFactory> | null = null
    let retry: ReturnType<typeof setTimeout> | undefined
    let stopped = false
    let refusals = 0
    let generation = 0
    let readGeneration = 0
    let reading = false
    let buffered: OpsEvent[] = []
    let seq = 0
    let first = true
    setState(EMPTY)

    const stop = () => {
      stopped = true
      generation++
      clearTimeout(retry)
      source?.close()
      source = null
      sendRef.current = () => undefined
      clearRef.current = () => undefined
    }

    const reconnect = () => {
      if (stopped) return
      source?.close()
      source = null
      setState((s) => ({ ...s, status: 'retrying' }))
      retry = setTimeout(connect, Math.min(RECONNECT_MS * 2 ** refusals, RECONNECT_MAX_MS))
      refusals++
    }

    const land = (snap: WhiteboardSnapshot, note: ReplacedNote | null) => {
      reading = false
      let shapes = snap.shapes
      let at = snap.seq
      for (const ev of buffered) {
        if (ev.seq > at) {
          shapes = applyOps(shapes, ev.ops)
          at = ev.seq
        }
      }
      buffered = []
      seq = Math.max(seq, at)
      const fromRead = first || snap.discarded <= 0 ? null : { seq: snap.seq, discarded: snap.discarded }
      first = false
      setState((s) => ({ ...s, status: 'live', shapes, seq, replaced: s.replaced ?? note ?? fromRead }))
    }

    const readSnapshot = (note: ReplacedNote | null) => {
      if (reading) {
        if (note) setState((s) => ({ ...s, replaced: note }))
        return
      }
      reading = true
      const gen = readGeneration
      whiteboardSnapshot(snapshotUrl)
        .then((snap) => {
          if (stopped || gen !== readGeneration) return
          land(snap, note)
        })
        .catch((e: unknown) => {
          if (stopped || gen !== readGeneration) return
          reading = false
          buffered = []
          if (e instanceof ApiError && e.status === 404) {
            stop()
            setState((s) => ({ ...s, status: 'gone' }))
            return
          }
          if (e instanceof ApiError && e.status === 400) {
            stop()
            setState((s) => ({ ...s, status: 'invalid' }))
            return
          }
          reconnect()
        })
    }

    const connect = () => {
      if (stopped || me === null) return
      const es = factoryRef.current(liveUrl)
      source = es
      es.onmessage = (ev) => {
        if (es !== source) return
        let event: LiveEvent
        try {
          event = JSON.parse(ev.data)
        } catch {
          return
        }
        if (typeof event.type !== 'string') return
        refusals = 0
        switch (event.type) {
          case 'ready':
            readSnapshot(null)
            break
          case 'ops': {
            const ops = parseOpsEvent(event.data)
            if (!ops) {
              reconnect()
              break
            }
            if (reading) buffered.push(ops)
            else if (ops.seq > seq) {
              seq = ops.seq
              setState((s) => ({ ...s, shapes: applyOps(s.shapes, ops.ops), seq }))
            }
            break
          }
          case 'replaced': {
            const note = parseReplacedEvent(event.data)
            if (!note) {
              reconnect()
              break
            }
            if (reading) {
              readGeneration++
              reading = false
              buffered = []
            }
            if (note.seq > seq) seq = note.seq
            setState((s) => ({ ...s, replaced: note }))
            readSnapshot(note)
            break
          }
          case 'resync':
            reconnect()
            break
        }
      }
      es.onerror = () => {
        if (es !== source) return
        if (es.readyState === 2) reconnect()
      }
    }

    sendRef.current = (ops: WhiteboardOp[]) => {
      if (stopped) return
      setState((s) => ({ ...s, shapes: applyOps(s.shapes, ops) }))
      const gen = generation
      whiteboardOps(opsUrl, ops)
        .then(() => {
          if (stopped || gen !== generation) return
          setState((s) => ({ ...s, refused: null }))
        })
        .catch((e: unknown) => {
          if (stopped || gen !== generation) return
          if (e instanceof ApiError) setState((s) => ({ ...s, refused: e }))
          readSnapshot(null)
        })
    }

    clearRef.current = () => setState((s) => ({ ...s, replaced: null, refused: null }))

    const unwatch = onSessionChange(() => {
      if (!same()) stop()
    })
    connect()
    return () => {
      unwatch()
      stop()
    }
  }, [snapshotUrl, opsUrl, liveUrl])

  const send = useCallback((ops: WhiteboardOp[]) => sendRef.current(ops), [])
  const clearNotices = useCallback(() => clearRef.current(), [])
  return { ...state, send, clearNotices }
}
