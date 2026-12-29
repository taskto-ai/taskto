import type { ReactNode } from 'react'
import './ShimmerText.css'

export function ShimmerText({ children }: { children: ReactNode }) {
  return <span className="ui-shimmer-text">{children}</span>
}
