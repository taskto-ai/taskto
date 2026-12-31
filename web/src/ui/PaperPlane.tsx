import { useId } from 'react'
import './PaperPlane.css'

const ROUTE = 'M4 19C16 22 25 20 32 15C40 9 36 3 31 5C25 8 31 17 42 16C53 15 60 10 68 6'

export function PaperPlane({ landing = false, compact = false }: { landing?: boolean; compact?: boolean }) {
  const mask = useId()
  return (
    <svg
      className={`ui-plane${landing ? ' ui-plane-landing' : ''}${compact ? ' ui-plane-compact' : ''}`}
      viewBox="0 0 72 24"
      fill="none"
      aria-hidden="true"
      focusable="false"
    >
      <mask id={mask} maskUnits="userSpaceOnUse" x="0" y="0" width="72" height="24">
        <path className="ui-plane-flown" d={ROUTE} pathLength="100" />
      </mask>
      <path className="ui-plane-trail" d={ROUTE} mask={`url(#${mask})`} />
      <g className="ui-plane-body">
        <path className="ui-plane-wing" d="M9 0-7-6-3 .5Z" />
        <path className="ui-plane-fold" d="M9 0-3 .5-4 6Z" />
      </g>
    </svg>
  )
}
