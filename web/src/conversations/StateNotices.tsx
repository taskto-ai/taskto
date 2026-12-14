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
      <Notice tone="warning" title={t('conversations.reconnecting.title')}>
        {t('conversations.reconnecting.text')}
      </Notice>
    )
  }
  return null
}
