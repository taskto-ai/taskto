import { useCallback, useState } from 'react'
import { readState, writeState } from '../uiState'

export const SIDEBAR_KEY = 'taskto.sidebar'
const COLLAPSED = 'collapsed'

export function useSidebarCollapsed(): [boolean, () => void] {
  const [collapsed, setCollapsed] = useState(() => readState(SIDEBAR_KEY) === COLLAPSED)
  const toggle = useCallback(() => {
    writeState(SIDEBAR_KEY, collapsed ? null : COLLAPSED)
    setCollapsed(!collapsed)
  }, [collapsed])
  return [collapsed, toggle]
}
