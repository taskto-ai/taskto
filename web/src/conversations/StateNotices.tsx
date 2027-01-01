import { useEffect, useState } from 'react'
import { useT } from '../i18n'
import { ButtonLink } from '../ui/Button'
import { Notice } from '../ui/Notice'
import { VisuallyHidden } from '../ui/VisuallyHidden'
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

export function StreamState({ status, unreadable }: { status: StreamStatus; unreadable: boolean }) {
  const t = useT()
  const lost = useAfter(status === 'reconnecting' && !unreadable, RECONNECT_NOTICE_MS)
  const [told, setTold] = useState(false)
  useEffect(() => {
    if (status !== 'live') setTold(lost)
  }, [lost, status])
  return (
    <div className="ui-chat-stream" role="status">
      {lost ? (
        <p className="ui-chat-stream-line">
          <strong>{t('conversations.reconnecting.title')}</strong> <span>{t('conversations.reconnecting.safe')}</span>{' '}
          <span className="ui-chat-stream-more">{t('conversations.reconnecting.working')}</span>
        </p>
      ) : told && status === 'live' ? (
        <VisuallyHidden>{t('conversations.status.live')}</VisuallyHidden>
      ) : null}
    </div>
  )
}

export function StateNotices({ unreadable, backHref }: { unreadable: boolean; backHref: string }) {
  const t = useT()
  if (!unreadable) return null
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
