import type { ReactNode } from 'react'
import './VisuallyHidden.css'

export function VisuallyHidden({ children, status = false }: { children: ReactNode; status?: boolean }) {
  return (
    <span className="ui-visually-hidden" {...(status ? { role: 'status', 'aria-live': 'polite' } : {})}>
      {children}
    </span>
  )
}
