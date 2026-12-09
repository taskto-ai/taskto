import { useState } from 'react'
import { useT } from '../i18n'
import { IconButton } from '../ui/IconButton'

export function DeskHint({ user }: { user: number }) {
  const t = useT()
  const key = `taskto:desk-hint:${user}`
  const [dismissed, setDismissed] = useState(() => {
    try {
      return localStorage.getItem(key) === '1'
    } catch {
      return false
    }
  })
  if (dismissed) return null
  return (
    <div className="desk-hint">
      <span>
        {t('desk.description')} {t('desk.hint')}
      </span>
      <IconButton
        icon="close"
        size="sm"
        label={t('desk.dismissHint')}
        onClick={() => {
          setDismissed(true)
          try {
            localStorage.setItem(key, '1')
          } catch {}
        }}
      />
    </div>
  )
}
