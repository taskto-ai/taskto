import { useFormat, useT } from '../i18n'
import { Avatar } from '../ui/Avatar'
import type { Member } from './presence'
import './Presence.css'

export const VISIBLE_PEOPLE = 4

export function PresenceBar({ members }: { members: readonly Member[] }) {
  const t = useT()
  const f = useFormat()
  const shown = members.slice(0, VISIBLE_PEOPLE)
  const rest = members.length - shown.length
  return (
    <ul className="wb-presence" aria-label={t('whiteboard.presence.label')}>
      {shown.map((m) => {
        const name = m.name || t('whiteboard.presence.someone')
        return (
          <li key={m.user} className="wb-presence-person" title={t('whiteboard.presence.here', { name })}>
            <Avatar name={name} hue={m.color} size="sm" />
          </li>
        )
      })}
      {rest > 0 && (
        <li className="wb-presence-more" aria-label={t('whiteboard.presence.more', { n: rest })}>
          <span aria-hidden="true">{t('whiteboard.presence.overflow', { n: f.number(rest) })}</span>
        </li>
      )}
    </ul>
  )
}
