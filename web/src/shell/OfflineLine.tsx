import { useOnline } from '../connection'
import { useT } from '../i18n'
import { Icon } from '../ui/Icon'
import './OfflineLine.css'

export function OfflineLine() {
  const t = useT()
  const online = useOnline()
  if (online) return null
  return (
    <p className="ui-shell-offline" role="status">
      <span className="ui-shell-offline-icon" aria-hidden="true">
        <Icon name="alert" />
      </span>
      {t('shell.offline')}
    </p>
  )
}
