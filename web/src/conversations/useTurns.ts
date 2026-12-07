import { useCallback, useEffect, useRef, useState } from 'react'
import { api, forAccount } from '../api'
import { sameSession, sessionUser } from '../session'
import { mergeTurns, parseTurns, type TurnMetrics } from './transcript'

type Kept = { base: string; turns: TurnMetrics[] }

export function useTurns(base: string, loaded: boolean, running: boolean, newest: number | undefined) {
  const [kept, setKept] = useState<Kept>({ base, turns: [] })
  const current = useRef(base)
  current.current = base

  const addTurns = useCallback((forBase: string, value: unknown) => {
    if (forBase !== current.current) return
    const more = parseTurns(value)
    if (more.length === 0) return
    setKept((k) => ({ base: forBase, turns: mergeTurns(k.base === forBase ? k.turns : [], more) }))
  }, [])

  useEffect(() => {
    if (!loaded || running || newest === undefined) return
    const same = sameSession()
    const user = sessionUser()
    api<{ turns?: unknown }>(`${base}/entries`, user === null ? {} : { headers: forAccount(user) }).then(
      (page) => {
        if (same()) addTurns(base, page.turns)
      },
      () => {},
    )
  }, [base, loaded, running, newest, addTurns])

  return { turns: kept.base === base ? kept.turns : [], addTurns }
}
