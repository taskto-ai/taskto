import type { ReactNode } from 'react'
import { Icon, type IconName } from './Icon'
import './Badge.css'

export type BadgeTone = 'success' | 'warning' | 'danger' | 'info' | 'neutral'

const TONE_CLASS = {
  success: 'ui-badge-success',
  warning: 'ui-badge-warning',
  danger: 'ui-badge-danger',
  info: 'ui-badge-info',
  neutral: 'ui-badge-neutral',
} as const

const TONE_MARK: Record<BadgeTone, IconName | undefined> = {
  success: 'check',
  warning: 'alert',
  danger: 'block',
  info: 'clock',
  neutral: undefined,
}

export interface BadgeProps {
  tone?: BadgeTone
  icon?: IconName
  className?: string
  children: ReactNode
}

export function Badge({ tone = 'neutral', icon = TONE_MARK[tone], className, children }: BadgeProps) {
  return (
    <span className={['ui-badge', TONE_CLASS[tone], className ?? ''].filter(Boolean).join(' ')}>
      {icon && <Icon name={icon} size={12} />}
      {children}
    </span>
  )
}
