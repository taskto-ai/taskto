import type { ReactNode } from 'react'
import './GroupLabel.css'

export function GroupLabel({
  as: Tag = 'p',
  id,
  className,
  role,
  children,
}: {
  as?: 'p' | 'h2' | 'div'
  id?: string
  className?: string
  role?: 'presentation'
  children: ReactNode
}) {
  return (
    <Tag id={id} role={role} className={className ? `ui-group-label ${className}` : 'ui-group-label'}>
      {children}
    </Tag>
  )
}
