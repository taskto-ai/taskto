import { createContext, useEffect, useState } from 'react'
import { api, forAccount, type Me, type UpdateStatus, updatesPath } from '../api'

export const UpdateAvailable = createContext(false)

export function useUpdateAvailable(me: Me, workspace?: number) {
  const [availableFor, setAvailableFor] = useState<string>()
  const enabled = me.is_operator && me.workspaces.some((w) => w.id === workspace && w.role === 'admin')
  const user = me.user.id
  const key = `${user}:${workspace}`
  useEffect(() => {
    setAvailableFor(undefined)
    if (!enabled || !workspace) return
    let latest = 0
    const refresh = async () => {
      const request = ++latest
      try {
        const report = await api<UpdateStatus>(updatesPath(workspace), { headers: forAccount(user) })
        const next = report.status?.available?.version
        if (request === latest)
          setAvailableFor(!report.stale && next && next !== report.running_version ? key : undefined)
      } catch {
        if (request === latest) setAvailableFor(undefined)
      }
    }
    void refresh()
    window.addEventListener('focus', refresh)
    const timer = window.setInterval(refresh, 15 * 60 * 1000)
    return () => {
      latest++
      window.removeEventListener('focus', refresh)
      window.clearInterval(timer)
    }
  }, [enabled, user, workspace, key])
  return enabled && availableFor === key
}
