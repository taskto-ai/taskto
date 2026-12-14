import { useState } from 'react'
import { useT } from '../i18n'
import { IconButton } from '../ui/IconButton'
import { keyboardHint } from '../ui/keyboardHint'

export function DeskHint({ user, beside, onDismiss }: { user: number; beside: boolean; onDismiss: () => void }) {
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
        {t('desk.description')} {t(beside ? 'desk.hint' : 'desk.hintNarrow')}
        {beside && <span className={keyboardHint('desk-hint-keys')}> {t('desk.hintShift')}</span>}
      </span>
      <IconButton
        icon="close"
        size="sm"
        label={t('desk.dismissHint')}
        onClick={() => {
          onDismiss()
          setDismissed(true)
          try {
            localStorage.setItem(key, '1')
          } catch {}
        }}
      />
    </div>
  )
}
