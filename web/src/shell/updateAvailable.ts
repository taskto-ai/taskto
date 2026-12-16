import { createContext, useContext, useEffect } from 'react'
import { api, forAccount, type Me, type UpdateStatus, updatesPath } from '../api'
import { type Loaded, useLoad } from '../load'

export type UpdateShare = {
  available: boolean
  workspace?: number
  status?: Loaded<UpdateStatus>
}

export const UpdateAvailable = createContext<UpdateShare>({ available: false })

export function useUpdateAvailable(me: Me, workspace?: number): UpdateShare {
  const enabled = !!workspace && me.is_operator && me.workspaces.some((w) => w.id === workspace && w.role === 'admin')
  const user = me.user.id
  const loaded = useLoad(
    () =>
      enabled && workspace
        ? api<UpdateStatus>(updatesPath(workspace), { headers: forAccount(user) })
        : Promise.resolve(undefined),
    [enabled, user, workspace],
  )
  const { reload } = loaded
  useEffect(() => {
    if (!enabled) return
    window.addEventListener('focus', reload)
    const timer = window.setInterval(reload, 15 * 60 * 1000)
    return () => {
      window.removeEventListener('focus', reload)
      window.clearInterval(timer)
    }
  }, [enabled, reload])
  if (!enabled) return { available: false }
  const report = loaded.error ? undefined : loaded.data
  const next = report?.status?.available?.version
  return {
    available: !!report && !report.stale && !!next && next !== report.running_version,
    workspace,
    status: loaded as Loaded<UpdateStatus>,
  }
}

export function useSharedUpdates(workspace: number): Loaded<UpdateStatus> | undefined {
  const share = useContext(UpdateAvailable)
  return share.workspace === workspace ? share.status : undefined
}
