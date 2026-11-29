import { useEffect, useRef } from 'react'
import { api, type Me, WORKSPACE_REFUSED, type WorkspaceRefusal } from '../api'
import { sameSession } from '../session'

export function useRoleRefresh(me: Me, onMe?: (me: Me) => void) {
  const current = useRef(me)
  current.current = me
  const deliver = useRef(onMe)
  deliver.current = onMe

  useEffect(() => {
    let alive = true
    let reading = false
    const refused = (e: Event) => {
      const { workspace } = (e as CustomEvent<WorkspaceRefusal>).detail
      const offered = current.current.workspaces.find((w) => w.id === workspace)
      if (offered?.role !== 'admin' || !deliver.current || reading) return
      reading = true
      const same = sameSession()
      const held = current.current
      const asked = held.user.id
      api<Me>('/api/me')
        .then((next) => {
          if (!alive || !same() || next.user.id !== asked || current.current !== held) return
          if (JSON.stringify(next) === JSON.stringify(current.current)) return
          deliver.current?.(next)
        })
        .catch(() => {})
        .finally(() => {
          reading = false
        })
    }
    window.addEventListener(WORKSPACE_REFUSED, refused)
    return () => {
      alive = false
      window.removeEventListener(WORKSPACE_REFUSED, refused)
    }
  }, [])
}
