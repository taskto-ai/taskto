import { useCallback, useEffect, useRef, useState } from 'react'
import { ApiError, api, type DeskChanged, type Desk as DeskReply } from '../api'
import { useT } from '../i18n'
import { beforeLeaving, whenNoGuards } from '../router'
import { sameSession } from '../session'
import { toast } from '../ui/Toast'
import { type Change, focusedTab, type Layout, type Reason, readLayout, single, storable } from './layout'

export const SAVE_DELAY_MS = 800

export type DeskState = {
  layout: Layout
  ready: boolean
  replaced: number
  change: (fn: (l: Layout) => Change) => Reason | undefined
}

export function useDesk(workspace: number, path: string): DeskState {
  const t = useT()
  const say = useRef(t)
  say.current = t
  const [same] = useState(sameSession)
  const [layout, setLayout] = useState<Layout>(() => single(path))
  const [ready, setReady] = useState(false)
  const [replaced, setReplaced] = useState(0)
  const latest = useRef(layout)
  const isLoaded = useRef(false)
  const version = useRef(0)
  const dirty = useRef(false)
  const held = useRef(false)
  const inflight = useRef(0)
  const timer = useRef<ReturnType<typeof setTimeout> | undefined>(undefined)
  const alive = useRef(false)
  const flushRef = useRef<(keepalive: boolean) => void>(() => {})
  const unwait = useRef<() => void>(() => {})
  const base = `/api/workspaces/${workspace}/desks/main`

  const show = useCallback((next: Layout) => {
    latest.current = next
    setLayout(next)
  }, [])

  const install = useCallback(
    (next: Layout) => {
      show(next)
      setReplaced((n) => n + 1)
    },
    [show],
  )

  const ok = useCallback(() => alive.current && same(), [same])

  const flush = useCallback(
    (keepalive: boolean) => {
      clearTimeout(timer.current)
      if (!dirty.current || held.current || (inflight.current > 0 && !keepalive) || !same()) return
      const body = { version: version.current, layout: storable(latest.current) }
      inflight.current += 1
      dirty.current = false
      let retry = true
      api<DeskReply>(`${base}/layout`, { method: 'PUT', body, keepalive })
        .then((saved) => {
          if (same()) version.current = Math.max(version.current, saved.version)
        })
        .catch((e: unknown) => {
          if (!same()) return
          if (e instanceof ApiError && e.code === 'desk_changed') {
            const current = (e.body as DeskChanged).current
            version.current = Math.max(version.current, current.version)
            dirty.current = true
            const theirs = readLayout(current.layout, workspace)
            if (inflight.current > 1 || !theirs) return
            held.current = true
            if (!ok()) return
            const adopt = () => {
              if (!ok() || !held.current) return
              install(theirs.root ? theirs : single(focusedTab(latest.current)?.path ?? path))
              dirty.current = false
              held.current = false
            }
            beforeLeaving(adopt)
            unwait.current()
            unwait.current = whenNoGuards(adopt)
            return
          }
          retry = false
          dirty.current = true
          if (alive.current) toast({ tone: 'danger', message: say.current('desk.saveFailed') })
        })
        .finally(() => {
          inflight.current -= 1
          if (!same() || !dirty.current || !retry || held.current) return
          if (alive.current) timer.current = setTimeout(() => flushRef.current(false), SAVE_DELAY_MS)
          else flushRef.current(false)
        })
    },
    [base, install, ok, path, same, workspace],
  )
  flushRef.current = flush

  useEffect(() => {
    alive.current = true
    const controller = new AbortController()
    api<DeskReply>(base, { signal: controller.signal })
      .then((desk) => {
        if (!ok()) return
        version.current = desk.version
        const saved = readLayout(desk.layout, workspace)
        if (saved?.root) install(saved)
        isLoaded.current = true
        setReady(true)
      })
      .catch((e: unknown) => {
        if (!ok() || controller.signal.aborted) return
        setReady(true)
        if (e instanceof ApiError || e instanceof TypeError) {
          toast({ tone: 'danger', message: say.current('desk.loadFailed') })
        }
      })
    const leaving = () => flushRef.current(true)
    window.addEventListener('pagehide', leaving)
    return () => {
      window.removeEventListener('pagehide', leaving)
      controller.abort()
      unwait.current()
      flushRef.current(false)
      alive.current = false
      clearTimeout(timer.current)
      isLoaded.current = false
    }
  }, [base, install, ok, workspace])

  const change = useCallback(
    (fn: (l: Layout) => Change): Reason | undefined => {
      const { layout: next, reason } = fn(latest.current)
      if (next === latest.current) return reason
      show(next)
      if (!isLoaded.current) return reason
      dirty.current = true
      clearTimeout(timer.current)
      timer.current = setTimeout(() => flushRef.current(false), SAVE_DELAY_MS)
      return reason
    },
    [show],
  )

  return { layout, ready, replaced, change }
}
