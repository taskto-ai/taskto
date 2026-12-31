import { useEffect } from 'react'
import type { RoutineRun } from '../api'
import type { useLoad } from '../load'
import { sameLogin } from '../session'

const OPEN_EVERY = 3_000
const IDLE_EVERY = 30_000

export const isOpen = (run: Pick<RoutineRun, 'state'>) => run.state === 'starting' || run.state === 'running'

type Refreshed = Pick<ReturnType<typeof useLoad>, 'loading' | 'error' | 'reload'>

export function useRunRefresh({ loading, error, reload }: Refreshed, open: boolean) {
  useEffect(() => {
    if (loading || error) return
    const mine = sameLogin()
    const timer = setInterval(
      () => {
        if (mine() && document.visibilityState === 'visible') reload()
      },
      open ? OPEN_EVERY : IDLE_EVERY,
    )
    return () => clearInterval(timer)
  }, [open, loading, error, reload])
}
