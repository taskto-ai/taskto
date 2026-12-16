import { useState } from 'react'
import { api, forAccount, ws } from '../api'
import type { ServerDiagnostics } from '../api.gen'
import { useT } from '../i18n'
import { useMounted } from '../mounted'
import { appVersion } from '../pwa/update'
import type { Section } from '../router'
import { sameLogin } from '../session'
import { Checkbox } from '../ui/Checkbox'
import { ConfirmDialog } from '../ui/ConfirmDialog'
import { Notice } from '../ui/Notice'
import { diagnosticZip } from './diagnostics'

export function ProblemReport({
  user,
  workspace,
  section,
  operator,
  close,
}: {
  user: number
  workspace: number
  section: Section
  operator: boolean
  close: () => void
}) {
  const t = useT()
  const [include, setInclude] = useState(false)
  const [busy, setBusy] = useState(false)
  const [failed, setFailed] = useState(false)
  const mounted = useMounted()
  async function download() {
    const same = sameLogin()
    setBusy(true)
    setFailed(false)
    try {
      const server =
        operator && include
          ? await api<ServerDiagnostics>(`${ws(workspace)}/diagnostics`, {
              headers: forAccount(user),
              signal: AbortSignal.timeout(10000),
              referrerPolicy: 'no-referrer',
            })
          : undefined
      const bytes = await diagnosticZip(section, appVersion(), server)
      if (!mounted.current || !same()) return
      const link = document.createElement('a')
      const url = URL.createObjectURL(new Blob([bytes], { type: 'application/zip' }))
      try {
        link.href = url
        link.download = 'taskto-diagnostics.zip'
        link.click()
        close()
      } finally {
        window.setTimeout(() => URL.revokeObjectURL(url), 60000)
      }
    } catch {
      if (mounted.current && same()) setFailed(true)
    } finally {
      if (mounted.current) setBusy(false)
    }
  }
  return (
    <ConfirmDialog
      open
      title={t('shell.report.title')}
      description={t('shell.report.description')}
      busy={busy}
      onCancel={close}
      onConfirm={() => void download()}
      confirmLabel={t('shell.report.download')}
    >
      <p>{t('shell.report.privacy')}</p>
      {operator && (
        <Checkbox
          checked={include}
          disabled={busy}
          onChange={(event) => setInclude(event.target.checked)}
          label={t('shell.report.server')}
        />
      )}
      {failed && <Notice tone="danger">{t('shell.report.failed')}</Notice>}
    </ConfirmDialog>
  )
}
