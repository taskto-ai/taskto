import { useEffect, useState } from 'react'
import { api, forLogin } from '../api'
import { onSessionChange, sameLogin } from '../session'
import { INBOX_CHANGED, inboxPath } from './api'

const POLL_MS = 60_000

async function badge(unread: number) {
  try {
    if (unread > 0) await navigator.setAppBadge?.(unread)
    else await navigator.clearAppBadge?.()
  } catch {}
}

export function useUnread(workspace: number | undefined, session?: string): number {
  const [count, setCount] = useState<{ workspace: number; unread: number } | null>(null)
  useEffect(() => {
    setCount(null)
    void badge(0)
    if (workspace === undefined) return
    const current = sameLogin()
    const off = onSessionChange(() => void badge(0))
    let latest = 0
    const ask = () => {
      if (!current()) return
      const request = ++latest
      api<{ unread: number }>(`${inboxPath(workspace)}/count`, { headers: forLogin(session) }).then(
        ({ unread }) => {
          if (request !== latest || !current()) return
          setCount({ workspace, unread })
          void badge(unread)
        },
        () => {},
      )
    }
    ask()
    const visible = () => {
      if (document.visibilityState === 'visible') ask()
    }
    const onMessage = (e: MessageEvent) => {
      if (e.data?.type === 'PUSH_RECEIVED') ask()
    }
    const timer = window.setInterval(visible, POLL_MS)
    document.addEventListener('visibilitychange', visible)
    window.addEventListener('focus', ask)
    window.addEventListener(INBOX_CHANGED, ask)
    navigator.serviceWorker?.addEventListener('message', onMessage)
    return () => {
      off()
      latest++
      window.clearInterval(timer)
      document.removeEventListener('visibilitychange', visible)
      window.removeEventListener('focus', ask)
      window.removeEventListener(INBOX_CHANGED, ask)
      navigator.serviceWorker?.removeEventListener('message', onMessage)
    }
  }, [workspace, session])
  return count && count.workspace === workspace ? count.unread : 0
}
