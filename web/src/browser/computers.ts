import { createContext, useContext } from 'react'
import type { BrowserStatus } from '../api'

export const ComputersContext = createContext(false)

export const useComputers = () => useContext(ComputersContext)

export type Where = { kind: 'server' } | { kind: 'computer'; name?: string; online: boolean; gone: boolean } | null

export function whereOf(
  status: { data?: BrowserStatus; loading?: boolean; error?: string | null },
  computers: boolean,
): Where {
  if (!computers) return { kind: 'server' }
  const location = status.data?.location
  if (!location || status.loading || status.error) return null
  if (location.kind !== 'computer') return { kind: 'server' }
  return { kind: 'computer', name: location.name, online: location.online, gone: location.gone === true }
}
