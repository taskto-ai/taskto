import type { ReactNode } from 'react'
import './StatTile.css'

export function StatTile({ label, value }: { label: ReactNode; value: ReactNode }) {
  return (
    <dl className="ui-stat">
      <dt className="ui-stat-label">{label}</dt>
      <dd className="ui-stat-value">{value}</dd>
    </dl>
  )
}
