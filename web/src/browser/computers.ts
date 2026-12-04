import { createContext, useContext } from 'react'
import type { BrowserStatus } from '../api'

export const ComputersContext = createContext(false)

export const useComputers = () => useContext(ComputersContext)

export type Where =
  | { kind: 'server' }
  | { kind: 'computer'; id?: number; name?: string; online: boolean; gone: boolean }
  | null

export function whereOf(
  status: { data?: BrowserStatus; loading?: boolean; error?: string | null },
  computers: boolean,
): Where {
  if (!computers) return { kind: 'server' }
  if (status.loading || status.error || !status.data) return null
  const location = status.data.location
  if (!location) return { kind: 'server' }
  if (location.kind !== 'computer') return { kind: 'server' }
  return {
    kind: 'computer',
    id: location.node_id,
    name: location.name,
    online: location.online,
    gone: location.gone === true,
  }
}
