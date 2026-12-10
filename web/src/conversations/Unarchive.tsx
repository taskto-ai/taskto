import { useState } from 'react'
import { api, errorText } from '../api'
import { useT } from '../i18n'
import { sameSession } from '../session'
import { Button } from '../ui/Button'
import { Notice } from '../ui/Notice'

export function Unarchive({ base, onDone }: { base: string; onDone: () => void }) {
  const t = useT()
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<string | null>(null)
  const unarchive = async () => {
    if (busy) return
    setBusy(true)
    setError(null)
    const same = sameSession()
    try {
      await api(base, { method: 'PATCH', body: { archived: false } })
      if (same()) onDone()
    } catch (e) {
      if (same()) setError(errorText(e))
    } finally {
      if (same()) setBusy(false)
    }
  }
  return (
    <>
      <div className="ui-chat-archived-action">
        <Button size="sm" onClick={unarchive} loading={busy}>
          {t('conversations.unarchive')}
        </Button>
      </div>
      {error && <Notice tone="danger">{error}</Notice>}
    </>
  )
}
