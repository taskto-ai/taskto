import { api, type ExportStarted, exportAllPath } from '../api'
import { useT } from '../i18n'
import { useMounted } from '../mounted'
import { sameLogin } from '../session'
import { Button } from '../ui/Button'
import type { useAction } from './parts'

export function AllWorkspacesContents() {
  const t = useT()
  return (
    <>
      <ul className="settings-list">
        <li>{t('settings.data.all.documents')}</li>
        <li>{t('settings.data.all.boards')}</li>
        <li>{t('settings.data.all.conversations')}</li>
        <li>{t('settings.data.all.desks')}</li>
        <li>{t('settings.data.all.apps')}</li>
      </ul>
      <p className="settings-muted">{t('settings.data.all.manifest')}</p>
      <p className="settings-muted">{t('settings.data.all.never')}</p>
    </>
  )
}

export function AllWorkspacesButton({
  action,
  primary,
  disabled,
}: {
  action: ReturnType<typeof useAction>
  primary: boolean
  disabled: boolean
}) {
  const t = useT()
  const mounted = useMounted()
  const start = async () => {
    const mine = sameLogin()
    let download = ''
    const ok = await action.run(async () => {
      download = (await api<ExportStarted>(exportAllPath, { method: 'POST', body: {} })).download
    })
    if (ok && download && mine() && mounted.current) window.location.assign(download)
  }
  return (
    <Button
      variant={primary ? 'primary' : 'secondary'}
      icon="down"
      className="settings-export-button"
      onClick={start}
      loading={action.busy}
      disabled={disabled}
    >
      {t('settings.data.all.download')}
    </Button>
  )
}
