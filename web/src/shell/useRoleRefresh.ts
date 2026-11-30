import { useCallback, useEffect, useRef } from 'react'
import { api, forAccount, type Me, WORKSPACE_REFUSED, type WorkspaceRefusal } from '../api'
import { loginIsCurrent } from '../offline/pendingSignOut'
import { sameSession } from '../session'
import type { StartWorkspace } from './NewWorkspace'

const shownAsAdmin = (me: Me, workspace: number) => me.workspaces.find((w) => w.id === workspace)?.role === 'admin'

export function useRoleRefresh(me: Me, onMe?: (me: Me) => void): StartWorkspace | undefined {
  const latest = useRef(me)
  latest.current = me
  const deliver = useRef(onMe)
  deliver.current = onMe
  const begin = useRef<StartWorkspace>(() => async () => 'dropped')
  const start = useCallback<StartWorkspace>(() => begin.current(), [])

  useEffect(() => {
    let alive = true
    let reading = false
    let again = false
    let covered = new Set<number>()
    let queued = new Set<number>()
    const idle: (() => void)[] = []
    let bound: () => boolean = () => false

    const ticket = () => {
      const held = latest.current
      const same = sameSession()
      return {
        user: held.user.id,
        session: held.session,
        current: () => same() && loginIsCurrent(held.user.id, held.session),
      }
    }

    const readOnce = async () => {
      const mine = ticket()
      let next: Me
      try {
        next = await api<Me>('/api/me', { headers: forAccount(mine.user) })
      } catch {
        return
      }
      if (!alive || !mine.current()) return
      if (next.user.id !== mine.user || next.session !== mine.session) return
      if (JSON.stringify(next) === JSON.stringify(latest.current)) return
      latest.current = next
      deliver.current?.(next)
    }

    const admitted = () => alive && bound() && loginIsCurrent(latest.current.user.id, latest.current.session)

    const run = async () => {
      reading = true
      try {
        while (queued.size > 0 || again) {
          if (!admitted()) {
            queued = new Set()
            again = false
            return
          }
          if (queued.size > 0) {
            covered = queued
            queued = new Set()
          }
          again = false
          await readOnce()
          queued = new Set([...queued].filter((id) => shownAsAdmin(latest.current, id)))
        }
      } finally {
        reading = false
        for (const done of idle.splice(0)) done()
      }
    }

    const admit = (same: () => boolean) => {
      if (reading) return
      bound = same
      void run()
    }

    const refused = (e: Event) => {
      const { workspace } = (e as CustomEvent<WorkspaceRefusal>).detail
      if (!deliver.current || !shownAsAdmin(latest.current, workspace)) return
      if (reading && covered.has(workspace)) return
      queued.add(workspace)
      admit(sameSession())
    }

    begin.current = () => {
      const mine = ticket()
      return async (workspace) => {
        const settled = new Promise<void>((resolve) => idle.push(resolve))
        again = true
        admit(mine.current)
        await settled
        if (!alive || !mine.current()) return 'dropped'
        return latest.current.workspaces.some((known) => known.id === workspace.id) ? 'shown' : 'unseen'
      }
    }

    window.addEventListener(WORKSPACE_REFUSED, refused)
    return () => {
      alive = false
      window.removeEventListener(WORKSPACE_REFUSED, refused)
      for (const done of idle.splice(0)) done()
    }
  }, [])

  return onMe ? start : undefined
}
