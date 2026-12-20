import { useCallback, useEffect, useRef } from 'react'
import {
  ACCESS_LOST,
  type AccessLostScope,
  api,
  forAccount,
  ME_CHANGED,
  ME_STALE,
  type Me,
  type NameChange,
  newestNameStamp,
  type PictureChange,
  WORKSPACE_REFUSED,
  WORKSPACE_RENAMED,
  type WorkspaceRefusal,
} from '../api'
import { loginIsCurrent } from '../offline/pendingSignOut'
import { sameSession } from '../session'
import type { StartWorkspace } from './NewWorkspace'

const shownAsAdmin = (me: Me, workspace: number) => me.workspaces.find((w) => w.id === workspace)?.role === 'admin'

type Read = { kind: 'accepted' } | { kind: 'failed'; error: unknown } | { kind: 'replaced' }

type Waiter = { read?: Read }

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
    let unclaimed: Waiter[] = []
    let bound: () => boolean = () => false
    let namesApplied = 0
    let pictureStamp = 0

    const ticket = () => {
      const held = latest.current
      const same = sameSession()
      return {
        user: held.user.id,
        session: held.session,
        current: () => same() && loginIsCurrent(held.user.id, held.session),
      }
    }

    const readOnce = async (): Promise<Read> => {
      const mine = ticket()
      const namesBefore = namesApplied
      const picturesBefore = pictureStamp
      let next: Me
      try {
        next = await api<Me>('/api/me', { headers: forAccount(mine.user) })
      } catch (error) {
        return { kind: 'failed', error }
      }
      if (!alive || !mine.current()) return { kind: 'replaced' }
      if (next.user.id !== mine.user || next.session !== mine.session) return { kind: 'replaced' }
      if (namesApplied !== namesBefore) next = { ...next, user: { ...next.user, name: latest.current.user.name } }
      if (pictureStamp !== picturesBefore)
        next = { ...next, user: { ...next.user, picture: latest.current.user.picture } }
      if (JSON.stringify(next) !== JSON.stringify(latest.current)) {
        latest.current = next
        deliver.current?.(next)
      }
      return { kind: 'accepted' }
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
          const asking = unclaimed.splice(0)
          const read = await readOnce()
          for (const waiter of asking) waiter.read = read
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

    const changed = (e: Event) => {
      const change = (e as CustomEvent<NameChange | PictureChange | undefined>).detail
      const held = latest.current
      if (!alive || !deliver.current || !change) return
      if (change.user !== held.user.id || change.session !== held.session) return
      if ('picture' in change) {
        if (change.stamp <= pictureStamp) return
        pictureStamp = change.stamp
        if (change.picture === held.user.picture) return
        const next = { ...held, user: { ...held.user, picture: change.picture } }
        latest.current = next
        deliver.current(next)
        return
      }
      if (change.stamp < newestNameStamp()) return
      if (change.name === held.user.name) return
      const next = { ...held, user: { ...held.user, name: change.name } }
      namesApplied += 1
      latest.current = next
      deliver.current(next)
    }

    begin.current = () => {
      const mine = ticket()
      return async (workspace) => {
        const waiter: Waiter = {}
        const settled = new Promise<void>((resolve) => idle.push(resolve))
        unclaimed.push(waiter)
        again = true
        admit(mine.current)
        await settled
        unclaimed = unclaimed.filter((other) => other !== waiter)
        if (!alive || !mine.current() || !waiter.read || waiter.read.kind === 'replaced') return 'dropped'
        if (waiter.read.kind === 'failed') throw waiter.read.error
        return latest.current.workspaces.some((known) => known.id === workspace.id) ? 'shown' : 'unseen'
      }
    }

    const renamed = () => {
      again = true
      admit(sameSession())
    }
    const lost = (e: Event) => {
      const scope = (e as CustomEvent<AccessLostScope | null>).detail
      if (scope?.workspace !== undefined && scope.space === undefined) renamed()
    }
    window.addEventListener(WORKSPACE_RENAMED, renamed)
    window.addEventListener(ME_STALE, renamed)
    window.addEventListener(ACCESS_LOST, lost)
    window.addEventListener(WORKSPACE_REFUSED, refused)
    window.addEventListener(ME_CHANGED, changed)
    return () => {
      alive = false
      window.removeEventListener(WORKSPACE_RENAMED, renamed)
      window.removeEventListener(ME_STALE, renamed)
      window.removeEventListener(ACCESS_LOST, lost)
      window.removeEventListener(WORKSPACE_REFUSED, refused)
      window.removeEventListener(ME_CHANGED, changed)
      for (const done of idle.splice(0)) done()
    }
  }, [])

  return onMe ? start : undefined
}
