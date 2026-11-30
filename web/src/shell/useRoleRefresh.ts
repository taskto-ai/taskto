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
  const begin = useRef<StartWorkspace>(() => () => undefined)
  const start = useCallback<StartWorkspace>(() => begin.current(), [])

  useEffect(() => {
    let alive = true
    let reading = false
    let again = false
    let started = 0
    let published = 0
    let covered = new Set<number>()
    let queued = new Set<number>()
    let bound: () => boolean = () => false

    const ticket = () => {
      const held = latest.current
      const same = sameSession()
      return {
        n: ++started,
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
      if (!alive || !mine.current() || mine.n < published) return
      if (next.user.id !== mine.user || next.session !== mine.session) return
      if (JSON.stringify(next) === JSON.stringify(latest.current)) return
      published = mine.n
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
      const wasReading = reading
      const startedBefore = started
      return (snapshot, workspace) => {
        if (!mine.current() || snapshot.user.id !== mine.user) return
        const held = latest.current
        if (mine.n > published) {
          published = mine.n
          latest.current = snapshot
          deliver.current?.(snapshot)
          if (wasReading || started !== startedBefore) {
            again = true
            admit(mine.current)
          }
          return
        }
        if (held.workspaces.some((known) => known.id === workspace.id)) return
        const next: Me = { ...held, workspaces: [...held.workspaces, workspace] }
        latest.current = next
        deliver.current?.(next)
      }
    }

    window.addEventListener(WORKSPACE_REFUSED, refused)
    return () => {
      alive = false
      window.removeEventListener(WORKSPACE_REFUSED, refused)
    }
  }, [])

  return onMe ? start : undefined
}
