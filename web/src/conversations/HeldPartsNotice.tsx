import { useState } from 'react'
import { api, type Conversation, errorText } from '../api'
import { useT } from '../i18n'
import { useMounted } from '../mounted'
import { steps } from '../session'
import { Button } from '../ui/Button'
import { useConfirm } from '../ui/ConfirmDialog'
import { Notice } from '../ui/Notice'

type Choice = 'show' | 'stop_sharing'

export function HeldPartsNotice({ base, onChanged }: { base: string; onChanged: () => void }) {
  const t = useT()
  const mounted = useMounted()
  const [dialog, confirm] = useConfirm()
  const [busy, setBusy] = useState<Choice | null>(null)
  const [error, setError] = useState<string | null>(null)
  const choose = async (choice: Choice) => {
    const session = steps(mounted)
    const sure =
      choice === 'show'
        ? await confirm({
            title: t('conversations.share.held.showTitle'),
            body: t('conversations.share.held.showBody'),
            confirmLabel: t('conversations.share.held.showConfirm'),
          })
        : await confirm({
            title: t('conversations.share.held.stopTitle'),
            body: t('conversations.share.held.stopBody'),
            confirmLabel: t('conversations.share.held.stopConfirm'),
            tone: 'danger',
          })
    if (!sure || !session.ok()) return
    setBusy(choice)
    setError(null)
    try {
      await api<Conversation>(`${base}/held-parts`, { method: 'POST', body: { choice } })
      if (!session.ok()) return
      onChanged()
    } catch (e) {
      if (session.ok()) setError(errorText(e))
    } finally {
      if (mounted.current) setBusy(null)
    }
  }
  return (
    <>
      <Notice
        tone="warning"
        title={t('conversations.share.held.title')}
        action={
          <div className="ui-chat-guest-actions">
            <Button
              size="sm"
              variant="secondary"
              loading={busy === 'stop_sharing'}
              disabled={busy !== null}
              onClick={() => choose('stop_sharing')}
            >
              {t('conversations.share.held.stop')}
            </Button>
            <Button size="sm" loading={busy === 'show'} disabled={busy !== null} onClick={() => choose('show')}>
              {t('conversations.share.held.show')}
            </Button>
          </div>
        }
      >
        <p>{t('conversations.share.held.body')}</p>
      </Notice>
      {error && <Notice tone="danger">{error}</Notice>}
      {dialog}
    </>
  )
}
