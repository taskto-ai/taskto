import { type RefObject, useCallback, useContext, useEffect, useState, useSyncExternalStore } from 'react'
import { PlaceContext } from './router'

export const NARROW = '(max-width: 37.5rem)'

export const PHONE = '(max-width: 48rem)'

export const SHORT_LANDSCAPE = '(orientation: landscape) and (max-height: 30rem)'

export const LOW = '(max-height: 37.5rem)'

export const RAIL = '(min-width: 48.0001rem) and (max-width: 56.25rem)'

export const WIDE = '(width > 56.25rem)'

export const COARSE = '(pointer: coarse)'

export const REDUCED_MOTION = '(prefers-reduced-motion: reduce)'

export const NARROW_WIDTH = 600

export const PLACE_ROOT = '[data-place]'

export function useMediaQuery(query: string): boolean {
  const subscribe = useCallback(
    (onChange: () => void) => {
      const list = window.matchMedia?.(query)
      list?.addEventListener?.('change', onChange)
      return () => list?.removeEventListener?.('change', onChange)
    },
    [query],
  )
  return useSyncExternalStore(
    subscribe,
    () => window.matchMedia?.(query).matches ?? false,
    () => false,
  )
}

export function useSmallScreen(): boolean {
  const phone = useMediaQuery(PHONE)
  const short = useMediaQuery(SHORT_LANDSCAPE)
  return phone || short
}

function useContainerNarrow(ref: RefObject<Element | null>, on: boolean, pane: string, maxWidth: number): boolean {
  const [narrow, setNarrow] = useState(false)
  useEffect(() => {
    const el = ref.current
    if (!on || !el) return
    const marked = pane === '' ? null : el.closest(`[data-pane="${pane}"]`)
    const root = marked ?? el.closest(PLACE_ROOT) ?? el
    const measure = (width: number) => setNarrow(width > 0 && width <= maxWidth)
    measure(root.getBoundingClientRect().width)
    if (typeof ResizeObserver === 'undefined') return
    const observer = new ResizeObserver((entries) => {
      const last = entries.at(-1)
      if (last) measure(last.contentRect.width)
    })
    observer.observe(root)
    return () => observer.disconnect()
  }, [ref, on, pane, maxWidth])
  return narrow
}

export function usePageNarrow(ref: RefObject<Element | null>, maxWidth = NARROW_WIDTH): boolean {
  const place = useContext(PlaceContext)
  const inPlace = place !== null
  const viewport = useMediaQuery(maxWidth === NARROW_WIDTH ? NARROW : `(max-width: ${maxWidth}px)`)
  const container = useContainerNarrow(ref, inPlace, place?.pane ?? '', maxWidth)
  return inPlace ? container : viewport
}
