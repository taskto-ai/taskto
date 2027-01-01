import type { ReactNode, Ref } from 'react'
import { ButtonLink, type ButtonLinkProps } from './Button'
import { Heading } from './Heading'
import { Menu, MenuButton, MenuList } from './Menu'
import './PaneHead.css'
import './Rows.css'

export interface PaneHeadProps {
  title: ReactNode
  level?: 1 | 2
  titleRef?: Ref<HTMLHeadingElement>
  actions?: ReactNode
  children?: ReactNode
}

export function PaneHead({ title, level = 1, titleRef, actions, children }: PaneHeadProps) {
  return (
    <header className="ui-pane-head">
      <div className="ui-pane-bar">
        <Heading ref={titleRef} level={level} size="title" tabIndex={-1} className="ui-pane-title">
          {title}
        </Heading>
        {actions && <div className="ui-pane-actions">{actions}</div>}
      </div>
      {children}
    </header>
  )
}

export function PaneMore({ label, children }: { label: string; children: ReactNode }) {
  return (
    <Menu>
      <MenuButton label={label} size="sm" />
      <MenuList>{children}</MenuList>
    </Menu>
  )
}

export function PaneLink({ children, ...rest }: Omit<ButtonLinkProps, 'variant' | 'size' | 'className'>) {
  return (
    <div className="ui-pane-row">
      <ButtonLink {...rest} variant="ghost" size="sm" className="ui-pane-row-open">
        <span className="ui-pane-row-name">{children}</span>
      </ButtonLink>
    </div>
  )
}
