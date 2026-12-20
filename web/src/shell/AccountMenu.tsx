import { useState } from 'react'
import { type Me, pictureURL } from '../api'
import type { Key, T } from '../i18n'
import { useInstall } from '../pwa/install'
import { navigate, routePath, type Section } from '../router'
import type { Theme } from '../theme'
import { Avatar } from '../ui/Avatar'
import type { IconName } from '../ui/Icon'
import { Menu, MenuButton, MenuGroup, MenuItem, MenuList, MenuSeparator } from '../ui/Menu'
import { Tooltip } from '../ui/Tooltip'
import { ProblemReport } from './ProblemReport'

const THEMES = [
  { theme: 'system', icon: 'contrast', label: 'shell.theme.system' },
  { theme: 'light', icon: 'sun', label: 'shell.theme.light' },
  { theme: 'dark', icon: 'moon', label: 'shell.theme.dark' },
] as const satisfies readonly { theme: Theme; icon: IconName; label: Key }[]

export function AccountMenu({
  me,
  section,
  workspace,
  onLogout,
  onDesks,
  t,
  theme,
  setTheme,
}: {
  section: Section
  me: Me
  workspace: number | null
  onLogout: () => void
  onDesks?: () => void
  t: T
  theme: Theme
  setTheme: (theme: Theme) => void
}) {
  const [report, setReport] = useState(false)
  const { name, email } = me.user
  const { installed } = useInstall()

  return (
    <div className="ui-shell-account">
      <Menu align="start">
        <Tooltip content={name} describes={false} side="inline-end">
          <MenuButton label={t('shell.accountLabel')} indicator={null} className="ui-shell-account-button">
            <Avatar name={name} src={pictureURL(me.user.picture)} decorative />
            <span className="ui-shell-account-text">
              <span className="ui-shell-account-name" dir="auto">
                {name}
              </span>{' '}
              <span className="ui-shell-account-email" dir="auto">
                {email}
              </span>
            </span>
          </MenuButton>
        </Tooltip>
        <MenuList>
          {workspace !== null && (
            <MenuItem onSelect={() => navigate(routePath({ workspace, section: 'settings', item: 'profile' }))}>
              {t('shell.yourAccount')}
            </MenuItem>
          )}
          {onDesks && (
            <MenuItem icon="browser" onSelect={onDesks}>
              {t('desk.desks')}
            </MenuItem>
          )}
          <MenuSeparator />
          <MenuGroup label={t('shell.theme.label')}>
            {THEMES.map((o) => (
              <MenuItem key={o.theme} icon={o.icon} checked={theme === o.theme} onSelect={() => setTheme(o.theme)}>
                {t(o.label)}
              </MenuItem>
            ))}
          </MenuGroup>
          <MenuSeparator />
          {!installed && workspace !== null && (
            <MenuItem onSelect={() => navigate(routePath({ workspace, section: 'settings', item: 'install' }))}>
              {t('shell.installApp')}
            </MenuItem>
          )}
          {workspace !== null && <MenuItem onSelect={() => setReport(true)}>{t('shell.report.title')}</MenuItem>}
          <MenuItem onSelect={onLogout}>{t('shell.logOut')}</MenuItem>
        </MenuList>
      </Menu>
      {report && workspace !== null && (
        <ProblemReport
          section={section}
          user={me.user.id}
          workspace={workspace}
          operator={me.is_operator && me.workspaces.some((w) => w.id === workspace && w.role === 'admin')}
          close={() => setReport(false)}
        />
      )}
    </div>
  )
}
