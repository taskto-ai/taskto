import { type RefObject, useCallback, useContext, useLayoutEffect, useState } from 'react'
import { PlaceContext } from '../router'

export function useCardDrawer(
  boardRoot: RefObject<HTMLDivElement | null>,
  keepFocus: (el: HTMLElement | null) => void,
) {
  const [drawer, setDrawer] = useState<HTMLElement | null>(null)
  const paneId = useContext(PlaceContext)?.pane
  useLayoutEffect(() => {
    const board = boardRoot.current
    const panel = board?.closest('.desk-panel')
    const pane = panel?.closest('[data-pane]')
    const grid = pane?.closest('.desk-grid')
    if (!paneId || !drawer || !board || !panel || !pane || !grid) return

    const place = () => {
      const split = pane.hasAttribute('data-multi')
      drawer.toggleAttribute('data-pane-bound', split)
      if (!split) return
      const box = panel.getBoundingClientRect()
      const style = getComputedStyle(board)
      const room = Number.parseFloat(style.getPropertyValue('--board-drawer-room'))
      const end = style.direction === 'rtl' ? box.left : window.innerWidth - box.right
      drawer.style.setProperty('--card-drawer-end', `${end}px`)
      drawer.style.setProperty('--card-drawer-top', `${box.top}px`)
      drawer.style.setProperty('--card-drawer-width', `${room || box.width}px`)
      drawer.style.setProperty('--card-drawer-height', `${box.height}px`)
    }
    const resize = typeof ResizeObserver === 'undefined' ? null : new ResizeObserver(place)
    const observe = () => {
      resize?.disconnect()
      for (const el of [board, panel, grid, ...grid.children]) resize?.observe(el)
      place()
    }
    observe()
    const layout = new MutationObserver(observe)
    layout.observe(grid, { childList: true })
    layout.observe(pane, { attributes: true, attributeFilter: ['data-multi'] })
    layout.observe(document.documentElement, { attributes: true, attributeFilter: ['dir'] })
    window.addEventListener('resize', place)
    return () => {
      resize?.disconnect()
      layout.disconnect()
      window.removeEventListener('resize', place)
      drawer.removeAttribute('data-pane-bound')
    }
  }, [boardRoot, drawer, paneId])

  return useCallback(
    (el: HTMLElement | null) => {
      setDrawer(el)
      keepFocus(el)
    },
    [keepFocus],
  )
}
