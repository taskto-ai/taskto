import { type ReactNode, useId } from 'react'
import { Icon, type IconName } from './Icon'
import './SegmentedControl.css'

export interface Segment<V extends string> {
  value: V
  label: ReactNode
  icon?: IconName
  accessibleName?: string
  disabled?: boolean
}

export interface SegmentedControlProps<V extends string> {
  label: string
  labelledBy?: string
  options: readonly Segment<V>[]
  value: V
  onChange: (value: V) => void
  size?: 'md' | 'sm'
  name?: string
  disabled?: boolean
  className?: string
}

export function SegmentedControl<V extends string>({
  label,
  labelledBy,
  options,
  value,
  onChange,
  size = 'md',
  name,
  disabled = false,
  className,
}: SegmentedControlProps<V>) {
  const made = useId()
  const group = name ?? made
  const cls = ['ui-segmented', size === 'sm' ? 'ui-segmented-sm' : '', className ?? ''].filter(Boolean).join(' ')
  return (
    <div
      role="radiogroup"
      aria-label={labelledBy ? undefined : label}
      aria-labelledby={labelledBy}
      aria-disabled={disabled || undefined}
      className={cls}
    >
      {options.map((o) => (
        <label key={o.value} className="ui-segment">
          <input
            type="radio"
            className="ui-control ui-segment-input"
            name={group}
            value={o.value}
            checked={o.value === value}
            disabled={disabled || o.disabled}
            aria-label={o.accessibleName}
            onChange={() => onChange(o.value)}
          />
          <span className="ui-segment-face">
            {o.icon && <Icon name={o.icon} size={16} />}
            {o.label}
          </span>
        </label>
      ))}
    </div>
  )
}
