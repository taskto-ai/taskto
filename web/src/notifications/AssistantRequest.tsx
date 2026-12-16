import { useState } from 'react'
import { api, errorText, ws } from '../api'
import { useT } from '../i18n'
import { Button } from '../ui/Button'
import { Notice } from '../ui/Notice'
import { INBOX_CHANGED, type NotificationItem } from './api'

export function AssistantRequest({ item, done }: { item: NotificationItem; done: () => void }) {
  const t = useT()
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const p = item.params ?? {}
  const decide = async (accept: boolean) => {
    if (busy) return
    setBusy(true)
    try {
      await api(`${ws(item.workspace_id)}/assistant-requests/${p.request}`, { method: 'POST', body: { accept } })
      window.dispatchEvent(new Event(INBOX_CHANGED))
      done()
    } catch (e) {
      setError(errorText(e))
      setBusy(false)
    }
  }
  return (
    <div className="ui-assistant-request">
      <p>{t('notifications.requestFrom', { client: p.client, host: p.host || t('settings.tokens.local') })}</p>
      <p>{[p.title, p.provider, p.model, p.effort].filter(Boolean).join(' · ')}</p>
      <blockquote dir="auto">{p.prompt}</blockquote>
      <p>{t('notifications.requestHint')}</p>
      {error && <Notice tone="danger">{error}</Notice>}
      <Button variant="primary" disabled={busy} onClick={() => void decide(true)}>
        {t('notifications.start')}
      </Button>
      <Button disabled={busy} onClick={() => void decide(false)}>
        {t('notifications.decline')}
      </Button>
    </div>
  )
}
