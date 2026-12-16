import { useEffect, useLayoutEffect, useRef, useState } from 'react'
import { beforeLeaving } from '../router'
import { sameLogin } from '../session'
import { onModalChange, topModal } from '../ui/layers'
import { readState, writeState } from '../uiState'
import { closePane, focusGroup, groupsOf, type Layout } from './layout'
import { FOCUSED_PANE, SELECTED_TAB } from './TabStrip'
import type { DeskState } from './useDesk'

export type PaneAction = 'maximize' | 'collapse' | 'restore' | 'close' | 'keep'
export type PaneControls = { maximized: boolean; act: (action: PaneAction) => void }

function project(layout: Layout, value: string | null) {
  const groups = groupsOf(layout)
  if (groups.length < 2 || !value) return null
  const target = groups.find((g) => value === `maximize:${g.group}` || value === `collapse:${g.group}`)
  if (!target) return null
  const focused = layout.focus === target.group
  if (value.startsWith('maximize:')) return focused ? { layout: { ...layout, root: target }, collapsed: null } : null
  if (focused) return null
  const smaller = closePane(layout, target.group)
  return smaller.reason ? null : { layout: smaller.layout, collapsed: target }
}

function focusShown() {
  requestAnimationFrame(() =>
    (document.querySelector<HTMLElement>(SELECTED_TAB) ?? document.querySelector<HTMLElement>(FOCUSED_PANE))?.focus(),
  )
}

export function usePaneView(key: string, layout: Layout, change: DeskState['change'], enabled: boolean) {
  const [value, setValue] = useState(() => readState(key))
  const current = useRef(layout)
  current.current = layout
  const view = enabled ? project(layout, value) : null
  const active = view ? value : null
  useEffect(() => {
    if (!enabled) return
    if (value !== active) setValue(active)
    writeState(key, active)
  }, [key, value, active, enabled])
  useLayoutEffect(() => {
    if (!active) return
    return onModalChange(() => {
      if (topModal()?.closest('.desk-cell[hidden]')) setValue(null)
    })
  }, [active])

  const act = (id: string, action: PaneAction) => {
    if (action === 'restore' || action === 'maximize' || action === 'collapse') {
      const next = action === 'collapse' ? groupsOf(layout).find((g) => g.group !== id)?.group : id
      if (!next) return
      setValue(action === 'restore' ? null : `${action}:${id}`)
      change((l) => focusGroup(l, next))
      focusShown()
      return
    }
    const mine = sameLogin()
    const affected = (l: Layout) => groupsOf(l).filter((g) => (g.group === id) === (action === 'close'))
    const closing = () => affected(current.current).map((g) => g.active)
    const keeping = () =>
      groupsOf(current.current)
        .filter((g) => !closing().includes(g.active))
        .map((g) => g.active)
    setValue(null)
    beforeLeaving(
      () => {
        if (!mine()) return
        change((l) => closePane(l, id, action === 'keep'))
        focusShown()
      },
      closing,
      keeping,
    )
  }
  return { visible: view?.layout ?? layout, collapsed: view?.collapsed, act, adjusted: !!view }
}
