import { useRef, useState } from 'react'
import { api, errorText, type MailTestResult, mailPath } from '../api'
import { useT } from '../i18n'
import { useMounted } from '../mounted'
import { sameLogin } from '../session'
import { Button } from '../ui/Button'
import { Notice } from '../ui/Notice'

type Outcome = { to: string } | { error: string }

export function ServerMailTest({
  workspace,
  hasHost,
  hasFrom,
  pending,
}: {
  workspace: number
  hasHost: boolean
  hasFrom: boolean
  pending: boolean
}) {
  const configured = hasHost && hasFrom && !pending
  const t = useT()
  const mounted = useMounted()
  const inflight = useRef(false)
  const [busy, setBusy] = useState(false)
  const [outcome, setOutcome] = useState<Outcome | null>(null)

  const send = async () => {
    if (inflight.current) return
    inflight.current = true
    const mine = sameLogin()
    setBusy(true)
    setOutcome(null)
    try {
      const sent = await api<MailTestResult>(`${mailPath(workspace)}/test`, { method: 'POST', body: {} })
      if (mine() && mounted.current) setOutcome({ to: sent.sent_to })
    } catch (e) {
      if (mine() && mounted.current) setOutcome({ error: errorText(e) })
    } finally {
      inflight.current = false
      if (mounted.current) setBusy(false)
    }
  }

  return (
    <div className="server-mail-test">
      <div className="server-mail-test-row">
        <Button loading={busy} disabled={!configured} onClick={() => void send()}>
          {t('settings.general.mail.test')}
        </Button>
        {!hasHost && <span className="settings-muted">{t('settings.server.mailTest.needsHost')}</span>}
        {!hasFrom && <span className="settings-muted">{t('settings.server.mailTest.needsFrom')}</span>}
        {pending && <span className="settings-muted">{t('settings.server.mailTest.needsRestart')}</span>}
      </div>
      <p className="settings-muted">{t('settings.server.mailTest.destination')}</p>
      {outcome && 'to' in outcome && (
        <Notice tone="success">{t('settings.general.mail.sent', { email: outcome.to })}</Notice>
      )}
      {outcome && 'error' in outcome && <Notice tone="danger">{outcome.error}</Notice>}
    </div>
  )
}
