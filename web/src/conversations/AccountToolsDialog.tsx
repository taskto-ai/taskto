import { useState } from 'react'
import { api, errorText, forAccount } from '../api'
import { useT } from '../i18n'
import { sessionUser } from '../session'
import { Button } from '../ui/Button'
import { Dialog } from '../ui/Dialog'
import { Notice } from '../ui/Notice'

export function AccountToolsDialog({
  url,
  on,
  onChanged,
  onClose,
}: {
  url: string
  on: boolean
  onChanged: () => void
  onClose: () => void
}) {
  const t = useT()
  const [user] = useState(sessionUser)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const change = async () => {
    if (busy) return
    setBusy(true)
    setError('')
    try {
      await api(`${url}/account-tools`, {
        method: 'PUT',
        headers: user === null ? {} : forAccount(user),
        body: { enabled: !on },
      })
      onChanged()
      onClose()
    } catch (e) {
      setError(errorText(e))
      setBusy(false)
    }
  }
  return (
    <Dialog
      open
      onClose={onClose}
      dismissible={!busy}
      size="sm"
      title={t('conversations.accountTools.title')}
      description={t('conversations.accountTools.description')}
      actions={
        <Button variant={on ? 'secondary' : 'primary'} loading={busy} onClick={change}>
          {t(on ? 'conversations.accountTools.turnOff' : 'conversations.accountTools.turnOn')}
        </Button>
      }
    >
      {on && <Notice tone="info">{t('conversations.accountTools.on')}</Notice>}
      <p>{t('conversations.accountTools.private')}</p>
      <p>{t('conversations.accountTools.asks')}</p>
      <p>{t('conversations.accountTools.model')}</p>
      {error && <Notice tone="danger">{error}</Notice>}
    </Dialog>
  )
}
