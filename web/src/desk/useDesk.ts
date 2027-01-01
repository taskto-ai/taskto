import { useCallback, useEffect, useRef, useState } from 'react'
import { ApiError, api, type DeskChanged, type Desk as DeskReply } from '../api'
import { isOnline, onReconnect } from '../connection'
import { useT } from '../i18n'
import { beforeLeaving, whenNoGuards } from '../router'
import { SessionEnded, sameLogin, sameSession } from '../session'
import { toast } from '../ui/Toast'
import { deskApi, deskLoad } from './deskApi'
import { type Change, focusedTab, type Layout, type Reason, readLayout, single, storable } from './layout'

export const SAVE_DELAY_MS = 800

type Refusal = { sent: number; current: DeskReply }

export type DeskState = {
  layout: Layout
  ready: boolean
  missing: boolean
  name: string
  replaced: number
  change: (fn: (l: Layout) => Change) => Reason | undefined
  copy: () => Layout
  rename: (name: string) => Promise<DeskReply>
}

export function useDesk(workspace: number, path: string, desk = 0): DeskState {
  const t = useT()
  const say = useRef(t)
  say.current = t
  const [same] = useState(sameSession)
  const [layout, setLayout] = useState<Layout>(() => single(path))
  const [ready, setReady] = useState(false)
  const [missing, setMissing] = useState(false)
  const [name, setName] = useState('')
  const [replaced, setReplaced] = useState(0)
  const latest = useRef(layout)
  const isLoaded = useRef(false)
  const version = useRef(0)
  const dirty = useRef(false)
  const held = useRef(false)
  const inflight = useRef(0)
  const newest = useRef(0)
  const accepted = useRef('')
  const refused = useRef<Refusal | null>(null)
  const timer = useRef<ReturnType<typeof setTimeout> | undefined>(undefined)
  const alive = useRef(false)
  const stopWaiting = useRef(() => {})
  const flushRef = useRef<(keepalive: boolean) => void>(() => {})
  const unwait = useRef<() => void>(() => {})
  const base = `/api/workspaces/${workspace}/desks/${desk === 0 ? 'main' : desk}`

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

  const settle = useCallback(() => {
    const refusal = refused.current
    refused.current = null
    if (!refusal) return
    const { sent, current } = refusal
    const overtaken = sent < version.current && current.version <= version.current
    if (overtaken) return
    version.current = current.version
    const theirs = readLayout(current.layout, workspace)
    if (!theirs || JSON.stringify(current.layout) === accepted.current) return
    held.current = true
    if (!alive.current) return
    const adopt = () => {
      if (!ok() || !held.current) return
      install(theirs.root ? theirs : single(focusedTab(latest.current)?.path ?? path))
      dirty.current = false
      held.current = false
    }
    beforeLeaving(adopt)
    unwait.current()
    unwait.current = whenNoGuards(adopt)
  }, [install, ok, path, workspace])

  const flush = useCallback(
    (keepalive: boolean) => {
      clearTimeout(timer.current)
      if (!dirty.current || held.current || (inflight.current > 0 && !keepalive) || !same()) return
      const body = { version: version.current, layout: storable(latest.current) }
      inflight.current += 1
      newest.current += 1
      const order = newest.current
      dirty.current = false
      let retry = true
      const mine = sameLogin()
      api<DeskReply>(`${base}/layout`, { method: 'PUT', body, keepalive })
        .then((saved) => {
          if (!same() || saved.version <= version.current) return
          version.current = saved.version
          accepted.current = JSON.stringify(saved.layout)
        })
        .catch((e: unknown) => {
          if (!mine()) return
          if (order === newest.current) dirty.current = true
          if (e instanceof ApiError && e.code === 'desk_changed') {
            const { current } = e.body as DeskChanged
            if (!refused.current || current.version >= refused.current.current.version) {
              refused.current = { sent: body.version, current }
            }
            return
          }
          retry = false
          if (desk !== 0 && e instanceof ApiError && e.status === 404) {
            if (alive.current) setMissing(true)
            return
          }
          if (!isOnline()) {
            stopWaiting.current()
            const off = onReconnect(() => {
              off()
              flushRef.current(false)
            })
            stopWaiting.current = off
            return
          }
          if (alive.current) toast({ tone: 'danger', message: say.current('desk.saveFailed') })
        })
        .finally(() => {
          inflight.current -= 1
          if (!same()) return
          if (inflight.current === 0) settle()
          if (!dirty.current || !retry || held.current) return
          if (alive.current) timer.current = setTimeout(() => flushRef.current(false), SAVE_DELAY_MS)
          else flushRef.current(false)
        })
    },
    [base, desk, same, settle],
  )
  flushRef.current = flush

  useEffect(() => {
    alive.current = true
    const controller = new AbortController()
    deskLoad<DeskReply>(base, { signal: controller.signal }, () => !controller.signal.aborted && same())
      .then((loaded) => {
        if (!alive.current) return
        version.current = loaded.version
        setName(loaded.name)
        const saved = readLayout(loaded.layout, workspace)
        if (saved?.root) install(saved)
        isLoaded.current = true
        setReady(true)
      })
      .catch((e: unknown) => {
        if (!alive.current || controller.signal.aborted || e instanceof SessionEnded) return
        if (desk !== 0 && e instanceof ApiError && e.status === 404) {
          setMissing(true)
          return
        }
        setReady(true)
        if (e instanceof ApiError || e instanceof TypeError) {
          toast({ tone: 'danger', message: say.current('desk.loadFailed') })
        }
      })
    const leaving = () => flushRef.current(true)
    window.addEventListener('pagehide', leaving)
    return () => {
      window.removeEventListener('pagehide', leaving)
      stopWaiting.current()
      controller.abort()
      unwait.current()
      flushRef.current(false)
      alive.current = false
      clearTimeout(timer.current)
      isLoaded.current = false
    }
  }, [base, desk, install, same, workspace])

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

  const copy = useCallback(() => storable(latest.current), [])

  const rename = useCallback(
    async (next: string): Promise<DeskReply> => {
      const send = (at: number) => deskApi<DeskReply>(base, { method: 'PATCH', body: { version: at, name: next } })
      let saved: DeskReply
      try {
        saved = await send(version.current)
      } catch (e) {
        if (!(e instanceof ApiError) || e.code !== 'desk_changed' || !alive.current) throw e
        saved = await send((e.body as DeskChanged).current.version)
      }
      if (alive.current) setName(saved.name)
      return saved
    },
    [base],
  )

  return { layout, ready, missing, name, replaced, change, copy, rename }
}
