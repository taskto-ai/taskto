import type { Me, Workspace } from '../api'

export const liveWorkspaces = (me: Me): Workspace[] => me.workspaces.filter((w) => !w.suspended)

export function serverWorkspace(me: Me): Workspace | undefined {
  if (!me.is_operator) return undefined
  return liveWorkspaces(me).find((w) => w.role === 'admin')
}
