import { type RefObject, useEffect, useState } from 'react'

export function useNearScreen(ref: RefObject<HTMLElement | null>, wanted: boolean): boolean {
  const [near, setNear] = useState(false)
  useEffect(() => {
    const el = ref.current
    if (!wanted || !el) return
    if (typeof IntersectionObserver === 'undefined') {
      setNear(true)
      return
    }
    const root = el.closest('.ui-chat-transcript')
    const observer = new IntersectionObserver((seen) => setNear(seen.at(-1)?.isIntersecting ?? false), {
      root,
      rootMargin: '100% 0px',
    })
    observer.observe(el)
    return () => {
      observer.disconnect()
      setNear(false)
    }
  }, [ref, wanted])
  return near
}
