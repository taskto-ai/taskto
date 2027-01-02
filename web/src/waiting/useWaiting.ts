import { createContext, useCallback, useContext, useEffect, useMemo, useRef, useState } from 'react'
import { ApiError, api, forLogin } from '../api'
import { INBOX_CHANGED } from '../notifications/api'
import { sameLogin } from '../session'
import { knownKinds, type WaitingList, waitingPath } from './api'

const POLL_MS = 30_000
const WAITING_CHANGED = 'taskto:waiting-changed'

export const waitingChanged = () => window.dispatchEvent(new Event(WAITING_CHANGED))

export type Waiting = {
  workspace?: number
  list: WaitingList | null
  failed: boolean
  loading: boolean
  settled: boolean
  reload: () => void
}

const NOTHING: Waiting = { list: null, failed: false, loading: false, settled: false, reload: () => {} }

export const WaitingContext = createContext<Waiting>(NOTHING)

export function useWaitingHere(workspace: number): Waiting {
  const waiting = useContext(WaitingContext)
  return waiting.workspace === workspace ? waiting : NOTHING
}

const same = (a: WaitingList | null, b: WaitingList | null) => JSON.stringify(a) === JSON.stringify(b)

const refused = (e: unknown) => e instanceof ApiError && [401, 403, 404].includes(e.status)

export function useWaiting(workspace: number | undefined, session?: string): Waiting {
  const [state, setState] = useState<Waiting>(NOTHING)
  const ask = useRef(() => {})
  const reload = useCallback(() => {
    setState((s) => (s.settled ? { ...s, loading: true } : s))
    ask.current()
  }, [])
  useEffect(() => {
    setState({ ...NOTHING, workspace, loading: workspace !== undefined })
    if (workspace === undefined) return
    const current = sameLogin()
    let latest = 0
    const settle = (next: (before: Waiting) => Pick<Waiting, 'list' | 'failed'>) =>
      setState((s) => {
        const { list, failed } = next(s)
        const kept = same(s.list, list)
        if (kept && s.settled && !s.loading && s.failed === failed) return s
        return { ...s, list: kept ? s.list : list, failed, workspace, loading: false, settled: true }
      })
    const read = () => {
      if (!current()) return
      const request = ++latest
      const mine = () => request === latest && current()
      api<WaitingList>(waitingPath(workspace), { headers: forLogin(session) }).then(
        (list) => {
          if (mine()) settle(() => ({ list: knownKinds(list), failed: false }))
        },
        (e) => {
          if (mine()) settle((s) => (refused(e) ? { list: null, failed: false } : { list: s.list, failed: true }))
        },
      )
    }
    ask.current = read
    read()
    const visible = () => {
      if (document.visibilityState === 'visible') read()
    }
    const pushed = (e: MessageEvent) => {
      if (e.data?.type === 'PUSH_RECEIVED') read()
    }
    const timer = window.setInterval(visible, POLL_MS)
    const events = ['focus', 'online', INBOX_CHANGED, WAITING_CHANGED]
    document.addEventListener('visibilitychange', visible)
    for (const event of events) window.addEventListener(event, read)
    navigator.serviceWorker?.addEventListener('message', pushed)
    return () => {
      latest++
      ask.current = () => {}
      window.clearInterval(timer)
      document.removeEventListener('visibilitychange', visible)
      for (const event of events) window.removeEventListener(event, read)
      navigator.serviceWorker?.removeEventListener('message', pushed)
    }
  }, [workspace, session])
  return useMemo(() => ({ ...state, reload }), [state, reload])
}
