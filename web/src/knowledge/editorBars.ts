import { type RefObject, useLayoutEffect } from 'react'

const pageOf = (el: Element) => el.closest<HTMLElement>('.ui-page')

const roomFor = (form: HTMLElement, bar: string) => {
  const el = form.querySelector<HTMLElement>(bar)
  const pinned = el && getComputedStyle(el).position === 'sticky' ? el.offsetHeight : 0
  return `calc(${pinned}px + var(--space-3))`
}

export function useRoomForBars(form: RefObject<HTMLFormElement | null>) {
  useLayoutEffect(() => {
    const el = form.current
    const page = el && pageOf(el)
    if (!el || !page || typeof ResizeObserver === 'undefined') return
    const measure = () => {
      page.style.scrollPaddingBlockStart = roomFor(el, '.ui-editor-toolbar')
      page.style.scrollPaddingBlockEnd = roomFor(el, '.kb-editor-foot')
    }
    const observer = new ResizeObserver(measure)
    observer.observe(page)
    observer.observe(el)
    const foot = el.querySelector('.kb-editor-foot')
    if (foot) observer.observe(foot)
    measure()
    return () => {
      observer.disconnect()
      page.style.removeProperty('scroll-padding-block-start')
      page.style.removeProperty('scroll-padding-block-end')
    }
  }, [form])
}

export function barsOver(el: Element): { top: number; bottom: number } {
  const page = pageOf(el)
  if (!page) return { top: 0, bottom: 0 }
  const { scrollPaddingBlockStart, scrollPaddingBlockEnd } = getComputedStyle(page)
  return {
    top: Number.parseFloat(scrollPaddingBlockStart) || 0,
    bottom: Number.parseFloat(scrollPaddingBlockEnd) || 0,
  }
}
