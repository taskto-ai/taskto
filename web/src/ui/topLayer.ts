import { type RefObject, useCallback, useEffect, useLayoutEffect } from 'react'
import { onModalChange, topModal } from './layers'

const canPopover = () => typeof HTMLElement !== 'undefined' && 'showPopover' in HTMLElement.prototype

export function useUnderModal(anchor: RefObject<Element | null>): () => boolean {
  return useCallback(() => {
    const top = topModal()
    return top !== null && !top.contains(anchor.current)
  }, [anchor])
}

function visible(el: HTMLElement): boolean {
  if (typeof el.checkVisibility === 'function') return el.checkVisibility()
  return getComputedStyle(el).display !== 'none'
}

export function useTopLayer({
  open,
  anchor,
  panel,
  place,
  follow = place,
  close,
}: {
  open: boolean
  anchor: RefObject<Element | null>
  panel: RefObject<HTMLElement | null>
  place: () => void
  follow?: () => void
  close: () => void
}) {
  const underModal = useUnderModal(anchor)

  useEffect(() => {
    if (!open) return
    const key = (e: KeyboardEvent) => {
      if (e.key !== 'Escape') return
      if (panel.current && visible(panel.current)) e.preventDefault()
      close()
    }
    document.addEventListener('keydown', key, true)
    return () => document.removeEventListener('keydown', key, true)
  }, [open, panel, close])

  useEffect(() => {
    if (!open) return
    if (underModal()) close()
    return onModalChange(() => {
      if (underModal()) close()
    })
  }, [open, underModal, close])

  useLayoutEffect(() => {
    const el = panel.current
    if (!el || !canPopover()) return
    try {
      if (open) el.showPopover()
      else el.hidePopover()
    } catch {}
  }, [open, panel])

  useLayoutEffect(() => {
    if (open) place()
  })

  useLayoutEffect(() => {
    if (!open) return
    const scrolled = (e: Event) => {
      if (e.target instanceof Node && panel.current?.contains(e.target)) return
      follow()
    }
    window.addEventListener('scroll', scrolled, { capture: true, passive: true })
    window.addEventListener('resize', place)
    return () => {
      window.removeEventListener('scroll', scrolled, { capture: true })
      window.removeEventListener('resize', place)
    }
  }, [open, panel, place, follow])
}
