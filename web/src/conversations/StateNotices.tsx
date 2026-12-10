import { useEffect, useState } from 'react'
import { useT } from '../i18n'
import { ButtonLink } from '../ui/Button'
import { Notice } from '../ui/Notice'
import type { StreamStatus } from './useConversationStream'

export const RECONNECT_NOTICE_MS = 2500

function useAfter(active: boolean, ms: number) {
  const [elapsed, setElapsed] = useState(false)
  useEffect(() => {
    setElapsed(false)
    if (!active) return
    const timer = window.setTimeout(() => setElapsed(true), ms)
    return () => window.clearTimeout(timer)
  }, [active, ms])
  return active && elapsed
}

function useOnline() {
  const [online, setOnline] = useState(() => navigator.onLine)
  useEffect(() => {
    const update = () => setOnline(navigator.onLine)
    window.addEventListener('online', update)
    window.addEventListener('offline', update)
    return () => {
      window.removeEventListener('online', update)
      window.removeEventListener('offline', update)
    }
  }, [])
  return online
}

export function StateNotices({
  status,
  unreadable,
  backHref,
}: {
  status: StreamStatus
  unreadable: boolean
  backHref: string
}) {
  const t = useT()
  const online = useOnline()
  const lost = useAfter(status === 'reconnecting' && !unreadable, RECONNECT_NOTICE_MS)
  if (unreadable) {
    return (
      <Notice
        tone="danger"
        title={t('conversations.unavailable.title')}
        action={
          <ButtonLink href={backHref} size="sm">
            {t('conversations.unavailable.back')}
          </ButtonLink>
        }
      >
        {t('conversations.unavailable.text')}
      </Notice>
    )
  }
  if (lost) {
    return (
      <Notice
        tone="warning"
        title={t(online ? 'conversations.reconnecting.title' : 'conversations.reconnecting.offline')}
      >
        {t('conversations.reconnecting.text')}
      </Notice>
    )
  }
  return null
}
