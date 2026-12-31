import { type RefObject, useEffect } from 'react'
import { api } from '../api'

export function useChatPresence(base: string, owner: boolean, chat: RefObject<HTMLElement | null>) {
  useEffect(() => {
    if (!owner) return
    const tab = crypto.getRandomValues(new Uint32Array(4)).join('-')
    let seq = 0
    let reported = false
    let sending = false
    let pending: boolean | undefined
    const flush = async () => {
      sending = true
      while (pending !== undefined) {
        const visible = pending
        pending = undefined
        await api(`${base}/foreground`, {
          method: 'POST',
          body: { visible, tab, seq: ++seq },
          signal: AbortSignal.timeout(5000),
        }).catch(() => {})
      }
      sending = false
    }
    const report = (visible: boolean) => {
      if (!visible && !reported) return
      reported = visible
      pending = visible
      if (!sending) void flush()
    }
    const refresh = () =>
      report(
        document.visibilityState === 'visible' &&
          document.hasFocus() &&
          !!chat.current &&
          chat.current.checkVisibility?.() !== false &&
          !chat.current.closest('[inert],[hidden]'),
      )
    const leave = () => report(false)
    refresh()
    const timer = window.setInterval(refresh, 10000)
    window.addEventListener('focus', refresh)
    window.addEventListener('blur', leave)
    window.addEventListener('pagehide', leave)
    document.addEventListener('visibilitychange', refresh)
    return () => {
      window.clearInterval(timer)
      window.removeEventListener('focus', refresh)
      window.removeEventListener('blur', leave)
      window.removeEventListener('pagehide', leave)
      document.removeEventListener('visibilitychange', refresh)
      leave()
    }
  }, [base, owner, chat])
}
