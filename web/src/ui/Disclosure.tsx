import { type ReactNode, useId, useState } from 'react'
import './Disclosure.css'
import { Icon } from './Icon'

export function useDisclosure(opensByItself = false) {
  const [chosen, setChosen] = useState<boolean | null>(null)
  const open = chosen ?? opensByItself
  return {
    open,
    toggle: () => setChosen(!open),
    keep: () => setChosen((was) => was ?? open),
    show: () => setChosen(true),
  }
}

export interface DisclosureButtonProps {
  open: boolean
  onToggle: () => void
  controls?: string
  icon?: ReactNode
  label?: string
  end?: ReactNode
  children: ReactNode
}

export function DisclosureButton({ open, onToggle, controls, icon, label, end, children }: DisclosureButtonProps) {
  return (
    <button
      type="button"
      className="ui-disclosure-button"
      aria-expanded={open}
      aria-controls={controls}
      aria-label={label}
      onClick={onToggle}
    >
      {icon && <span className="ui-disclosure-icon">{icon}</span>}
      <span className="ui-disclosure-summary">{children}</span>
      {end && <span className="ui-disclosure-end">{end}</span>}
      <Icon name="chevron-down" size={14} className="ui-disclosure-chevron" />
    </button>
  )
}

export interface DisclosureProps {
  summary: ReactNode
  look?: 'line' | 'text'
  icon?: ReactNode
  end?: ReactNode
  label?: string
  action?: ReactNode
  opensByItself?: boolean
  state?: Pick<ReturnType<typeof useDisclosure>, 'open' | 'toggle'>
  className?: string
  children: ReactNode
}

export function Disclosure({
  summary,
  look = 'line',
  icon,
  end,
  label,
  action,
  opensByItself = false,
  state,
  className,
  children,
}: DisclosureProps) {
  const body = useId()
  const own = useDisclosure(opensByItself)
  const { open, toggle } = state ?? own
  return (
    <div className={className ? `ui-disclosure ${className}` : 'ui-disclosure'} data-look={look}>
      <div className="ui-disclosure-head">
        <DisclosureButton
          open={open}
          onToggle={toggle}
          controls={open ? body : undefined}
          icon={icon}
          label={label}
          end={end}
        >
          {summary}
        </DisclosureButton>
        {action}
      </div>
      {open && (
        <div id={body} className="ui-disclosure-body">
          {children}
        </div>
      )}
    </div>
  )
}
