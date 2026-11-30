import { useCallback, useEffect, useRef } from 'react'
import { api, forAccount, type Me, WORKSPACE_REFUSED, type WorkspaceRefusal } from '../api'
import { loginIsCurrent } from '../offline/pendingSignOut'
import { sameSession } from '../session'
import type { WorkspaceCreated } from './NewWorkspace'

const shownAsAdmin = (me: Me, workspace: number) => me.workspaces.find((w) => w.id === workspace)?.role === 'admin'

export function useRoleRefresh(me: Me, onMe?: (me: Me) => void): WorkspaceCreated | undefined {
  const latest = useRef(me)
  latest.current = me
  const deliver = useRef(onMe)
  deliver.current = onMe
  const created = useRef<WorkspaceCreated>(() => undefined)
  const publishCreated = useCallback<WorkspaceCreated>(
    (snapshot, workspace) => created.current(snapshot, workspace),
    [],
  )

  useEffect(() => {
    let alive = true
    let reading = false
    let stale = false
    let covered = new Set<number>()
    let queued = new Set<number>()

    const readOnce = async (): Promise<boolean> => {
      const held = latest.current
      const asked = held.user.id
      const same = sameSession()
      stale = false
      let next: Me
      try {
        next = await api<Me>('/api/me', { headers: forAccount(asked) })
      } catch {
        return false
      }
      if (!alive || !same()) return false
      if (stale) return true
      if (next.user.id !== asked || next.session !== held.session || !loginIsCurrent(asked, held.session)) return false
      if (JSON.stringify(next) === JSON.stringify(latest.current)) return false
      latest.current = next
      deliver.current?.(next)
      return false
    }

    const run = async () => {
      reading = true
      try {
        let again = true
        while (alive && again) {
          if (queued.size > 0) {
            covered = queued
            queued = new Set()
          }
          again = await readOnce()
          queued = new Set([...queued].filter((id) => shownAsAdmin(latest.current, id)))
          again = again || queued.size > 0
        }
      } finally {
        reading = false
      }
    }

    const refused = (e: Event) => {
      const { workspace } = (e as CustomEvent<WorkspaceRefusal>).detail
      if (!deliver.current || !shownAsAdmin(latest.current, workspace)) return
      if (reading && covered.has(workspace)) return
      queued.add(workspace)
      if (!reading) void run()
    }

    created.current = (snapshot, workspace) => {
      const held = latest.current
      if (snapshot.user.id !== held.user.id) return
      const next: Me = {
        ...snapshot,
        workspaces: held.workspaces.some((known) => known.id === workspace.id)
          ? held.workspaces
          : [...held.workspaces, workspace],
      }
      stale = true
      latest.current = next
      deliver.current?.(next)
    }

    window.addEventListener(WORKSPACE_REFUSED, refused)
    return () => {
      alive = false
      window.removeEventListener(WORKSPACE_REFUSED, refused)
    }
  }, [])

  return onMe ? publishCreated : undefined
}
