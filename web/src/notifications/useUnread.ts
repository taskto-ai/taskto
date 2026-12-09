import { useEffect, useState } from 'react'
import { api } from '../api'
import { INBOX_CHANGED, inboxPath } from './api'

const POLL_MS = 60_000

export function useUnread(workspace: number | undefined): number {
  const [count, setCount] = useState<{ workspace: number; unread: number } | null>(null)
  useEffect(() => {
    setCount(null)
    if (workspace === undefined) return
    let latest = 0
    const ask = () => {
      const request = ++latest
      api<{ unread: number }>(`${inboxPath(workspace)}/count`).then(
        ({ unread }) => {
          if (request === latest) setCount({ workspace, unread })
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
      latest++
      window.clearInterval(timer)
      document.removeEventListener('visibilitychange', visible)
      window.removeEventListener('focus', ask)
      window.removeEventListener(INBOX_CHANGED, ask)
      navigator.serviceWorker?.removeEventListener('message', onMessage)
    }
  }, [workspace])
  return count && count.workspace === workspace ? count.unread : 0
}
