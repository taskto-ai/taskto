import { type RefObject, useLayoutEffect } from 'react'

export const PAGE_MOVED = 'ui:page-moved'

export function useCutOff(body: RefObject<HTMLElement | null>, frame: RefObject<HTMLElement | null>, shown: boolean) {
  useLayoutEffect(() => {
    const el = body.current
    const mark = frame.current
    if (!shown || !el || !mark || typeof ResizeObserver === 'undefined') return
    const check = () => {
      const room = el.scrollHeight - el.clientHeight
      mark.toggleAttribute('data-cut-above', room > 1 && el.scrollTop > 1)
      mark.toggleAttribute('data-cut-below', room > 1 && el.scrollTop < room - 1)
    }
    const sizes = new ResizeObserver(check)
    const watch = () => {
      sizes.disconnect()
      sizes.observe(el)
      for (const part of el.children) sizes.observe(part)
      check()
    }
    const parts = new MutationObserver(watch)
    parts.observe(el, { childList: true })
    el.addEventListener('scroll', check, { passive: true })
    document.addEventListener(PAGE_MOVED, check)
    watch()
    return () => {
      parts.disconnect()
      sizes.disconnect()
      el.removeEventListener('scroll', check)
      document.removeEventListener(PAGE_MOVED, check)
      mark.removeAttribute('data-cut-above')
      mark.removeAttribute('data-cut-below')
    }
  }, [body, frame, shown])
}
