import { useRef, useState } from 'react'
import { useT } from '../i18n'
import { IconButton } from '../ui/IconButton'
import { keyboardHint } from '../ui/keyboardHint'

export function DeskExplanation({ narrow }: { narrow: boolean }) {
  const t = useT()
  return (
    <>
      {t('desk.description')} {t(narrow ? 'desk.hintNarrow' : 'desk.hint')}
      {!narrow && <span className={keyboardHint('desk-hint-keys')}> {t('desk.hintShift')}</span>}
    </>
  )
}

const seenKey = (user: number) => `taskto:desk-hint:${user}`

function wasSeen(user: number): boolean {
  try {
    return localStorage.getItem(seenKey(user)) === '1'
  } catch {
    return false
  }
}

export function DeskTip({
  user,
  narrow = false,
  onDismiss,
}: {
  user: number
  narrow?: boolean
  onDismiss: (hadFocus: boolean) => void
}) {
  const t = useT()
  const box = useRef<HTMLDivElement>(null)
  const [dismissed, setDismissed] = useState(() => wasSeen(user))
  if (dismissed) return null
  return (
    <div className="desk-hint" role="status" ref={box}>
      <span>
        <DeskExplanation narrow={narrow} />
      </span>
      <IconButton
        icon="close"
        size="sm"
        label={t('desk.dismissHint')}
        onClick={() => {
          onDismiss(box.current?.contains(document.activeElement) ?? false)
          setDismissed(true)
          try {
            localStorage.setItem(seenKey(user), '1')
          } catch {}
        }}
      />
    </div>
  )
}
