import { useState } from 'react'
import { api, type Conversation, errorText } from '../api'
import { useT } from '../i18n'
import { useMounted } from '../mounted'
import { routePath, useNavigate, useOpenInTab } from '../router'
import { sessionUser, steps } from '../session'
import { Button } from '../ui/Button'
import { useConfirm } from '../ui/ConfirmDialog'
import { Notice } from '../ui/Notice'

export function GuestNotice({
  conversation,
  base,
  backHref,
  onChanged,
}: {
  conversation: Conversation
  base: string
  backHref: string
  onChanged: () => void
}) {
  const t = useT()
  const mounted = useMounted()
  const open = useOpenInTab()
  const go = useNavigate()
  const [dialog, confirm] = useConfirm()
  const [busy, setBusy] = useState<'copy' | 'leave' | null>(null)
  const [error, setError] = useState<string | null>(null)
  const user = sessionUser()
  const run = async (action: 'copy' | 'leave') => {
    const session = steps(mounted)
    if (action === 'leave') {
      if (user === null) return
      const leave = await confirm({
        title: t('conversations.share.leaveTitle'),
        body: t('conversations.share.leaveBody'),
        confirmLabel: t('conversations.share.leave'),
        tone: 'danger',
      })
      if (!leave || !session.ok()) return
    }
    setBusy(action)
    setError(null)
    try {
      if (action === 'copy') {
        const copy = await api<Conversation>(`${base}/copy`, { method: 'POST', body: {} })
        if (!session.ok()) return
        onChanged()
        open(routePath({ workspace: conversation.workspace_id, section: 'conversations', item: String(copy.id) }))
      } else {
        await api(`${base}/members/${user}`, { method: 'DELETE' })
        if (!session.ok()) return
        onChanged()
        go(backHref)
      }
    } catch (e) {
      if (session.ok()) setError(errorText(e))
    } finally {
      if (mounted.current) setBusy(null)
    }
  }
  return (
    <>
      <Notice
        action={
          <div className="ui-chat-guest-actions">
            <Button
              size="sm"
              icon="copy"
              loading={busy === 'copy'}
              disabled={busy !== null}
              onClick={() => run('copy')}
            >
              {t('conversations.share.copy')}
            </Button>
            {user !== null && (
              <Button
                size="sm"
                variant="ghost"
                loading={busy === 'leave'}
                disabled={busy !== null}
                onClick={() => run('leave')}
              >
                {t('conversations.share.leave')}
              </Button>
            )}
          </div>
        }
      >
        <p>
          {t(conversation.role === 'viewer' ? 'conversations.sharedReadOnly' : 'conversations.share.participating', {
            owner: conversation.owner.name,
          })}
        </p>
        <p>{t('conversations.share.copyHint')}</p>
      </Notice>
      {error && <Notice tone="danger">{error}</Notice>}
      {dialog}
    </>
  )
}
