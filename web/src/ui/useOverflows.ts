import { useEffect, useState } from 'react'

export type Reach = { overflows: boolean; start: boolean; end: boolean }

export function moreFrom(reach: Reach): 'both' | 'start' | 'end' | undefined {
  return reach.start && reach.end ? 'both' : reach.start ? 'start' : reach.end ? 'end' : undefined
}

export function useOverflows(el: HTMLElement | null): Reach {
  const [reach, setReach] = useState<Reach>({ overflows: false, start: false, end: false })
  useEffect(() => {
    if (!el || typeof ResizeObserver === 'undefined') return
    const check = () => {
      const room = el.scrollWidth - el.clientWidth
      const at = Math.abs(el.scrollLeft)
      const next = { overflows: room > 1, start: room > 1 && at > 1, end: room > 1 && at < room - 1 }
      setReach((cur) =>
        cur.overflows === next.overflows && cur.start === next.start && cur.end === next.end ? cur : next,
      )
    }
    const observer = new ResizeObserver(check)
    observer.observe(el)
    if (el.firstElementChild) observer.observe(el.firstElementChild)
    el.addEventListener('scroll', check, { passive: true })
    check()
    return () => {
      observer.disconnect()
      el.removeEventListener('scroll', check)
    }
  }, [el])
  return reach
}
