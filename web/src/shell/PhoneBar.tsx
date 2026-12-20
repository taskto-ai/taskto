import type { ReactNode, Ref } from 'react'
import { BrandLogo } from '../BrandLogo'
import { type T, useFormat } from '../i18n'
import { Button } from '../ui/Button'
import { IconButton } from '../ui/IconButton'
import { keyboardHint } from '../ui/keyboardHint'
import { BRAND, SIDEBAR_ID } from './nav'

export interface PhoneBarProps {
  unread: number
  drawer: boolean
  onToggle: () => void
  menuButton: Ref<HTMLButtonElement>
  t: T
  shortcut: string
  onSearch?: () => void
  trailing?: ReactNode
}

export function PhoneBar({ unread, drawer, onToggle, menuButton, t, shortcut, onSearch, trailing }: PhoneBarProps) {
  const f = useFormat()
  const menu = drawer ? t('shell.closeMenu') : t('shell.openMenu')
  return (
    <header className="ui-shell-bar" aria-label={t('shell.phoneBar')}>
      <span className="ui-shell-phone-menu">
        <IconButton
          ref={menuButton}
          icon="menu"
          label={unread > 0 ? t('notifications.menuUnread', { menu, count: unread }) : menu}
          aria-expanded={drawer}
          aria-controls={SIDEBAR_ID}
          onClick={onToggle}
        />
        {unread > 0 && (
          <span className="ui-shell-count ui-shell-phone-count" aria-hidden="true">
            {unread > 99 ? `${f.number(99)}+` : f.number(unread)}
          </span>
        )}
      </span>
      <span className="ui-shell-bar-mark">
        <BrandLogo name={BRAND} />
      </span>
      {onSearch && (
        <Button
          variant="ghost"
          size="sm"
          icon="search"
          className="ui-shell-bar-search"
          onClick={onSearch}
          inert={drawer || undefined}
        >
          <span className="ui-shell-search-label">{t('palette.open')}</span>
          <kbd className={keyboardHint('ui-shell-search-keys')}>{t('palette.shortcut', { keys: shortcut })}</kbd>
        </Button>
      )}
      {trailing}
    </header>
  )
}
