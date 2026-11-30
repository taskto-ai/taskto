import { useT } from '../i18n'
import { hueClass } from '../ui/Label'
import { type Cursor, isIdle, type Member } from './presence'
import './Presence.css'

export type View = { x: number; y: number; scale: number }

export type CursorLayerProps = {
  cursors: readonly Cursor[]
  members: readonly Member[]
  now: number
  view?: View
}

export function CursorLayer({ cursors, members, now, view = { x: 0, y: 0, scale: 1 } }: CursorLayerProps) {
  const t = useT()
  return (
    <div className="wb-cursors" aria-hidden="true">
      {cursors.map((c) => {
        const member = members.find((m) => m.user === c.user)
        if (!member) return null
        const name = member.name || t('whiteboard.presence.someone')
        const left = (c.x - view.x) * view.scale
        const top = (c.y - view.y) * view.scale
        return (
          <div
            key={c.user}
            className={`wb-cursor ${hueClass(member.color)}`}
            data-idle={isIdle(c, now) ? 'true' : 'false'}
            style={{ '--wb-x': `${left}px`, '--wb-y': `${top}px` } as React.CSSProperties}
          >
            <svg
              className="wb-cursor-arrow"
              viewBox="0 0 16 16"
              width="16"
              height="16"
              role="img"
              aria-label={name}
              focusable="false"
            >
              <path d="M1 1 L1 13 L4.5 9.5 L7.5 15 L9.5 14 L6.5 8.5 L11.5 8.5 Z" fill="currentColor" />
            </svg>
            <span className="wb-cursor-name">{name}</span>
          </div>
        )
      })}
    </div>
  )
}
