import { type Ref, useEffect, useState } from 'react'
import type { Me, Workspace } from '../api'
import { api, ws } from '../api'
import type { ApprovalCount } from '../api.gen'
import { BrandLogo } from '../BrandLogo'
import { PinnedNav } from '../home/PinnedNav'
import { type T, useFormat } from '../i18n'
import { ShellOutbox } from '../offline/ShellOutbox'
import { type Route, routePath } from '../router'
import { areasFor } from '../settings/areas'
import type { Theme } from '../theme'
import { Button } from '../ui/Button'
import { Icon } from '../ui/Icon'
import { IconButton } from '../ui/IconButton'
import { keyboardHint } from '../ui/keyboardHint'
import { Tooltip } from '../ui/Tooltip'
import { VisuallyHidden } from '../ui/VisuallyHidden'
import { AccountMenu } from './AccountMenu'
import { ErrorBoundary } from './ErrorBoundary'
import { liveWorkspaces, serverWorkspace } from './liveWorkspace'
import { NavLink } from './NavLink'
import type { StartWorkspace } from './NewWorkspace'
import { NAV, navSection, SECTION_ICON, SECTION_LABEL, SIDEBAR_ID } from './nav'
import { WorkspaceSwitcher } from './WorkspaceSwitcher'

export interface SidebarProps {
  me: Me
  workspace: Workspace
  updateAvailable?: boolean
  unread: number
  waiting: number
  route: Route
  path: string
  onLogout: () => void
  onMe?: StartWorkspace
  sidebarRef: Ref<HTMLDivElement>
  deskSlot?: Ref<HTMLDivElement>
  onDesks?: () => void
  railMenu?: { open: boolean; onToggle: () => void; buttonRef: Ref<HTMLButtonElement> }
  collapse?: { collapsed: boolean; onToggle: () => void }
  compact: boolean
  t: T
  shortcut: string
  onSearch: () => void
  theme: Theme
  setTheme: (theme: Theme) => void
}

export function Sidebar({
  me,
  workspace,
  updateAvailable,
  unread,
  waiting,
  route,
  path,
  onLogout,
  onMe,
  sidebarRef,
  deskSlot,
  onDesks,
  railMenu,
  collapse,
  compact,
  t,
  shortcut,
  onSearch,
  theme,
  setTheme,
}: SidebarProps) {
  const closed = workspace.suspended === true
  const showAdmin = !closed && areasFor(me, workspace).includes('admin')
  const server = closed ? serverWorkspace(me) : undefined
  const accountWorkspace = closed ? (liveWorkspaces(me)[0]?.id ?? null) : workspace.id
  const [pending, setPending] = useState(0)
  useEffect(() => {
    let live = true
    setPending(0)
    if (!showAdmin) return
    let latest = 0
    const refresh = () => {
      const request = ++latest
      return api<ApprovalCount>(`${ws(workspace.id)}/approval-count`).then(
        (r) => {
          if (live && request === latest) setPending(r.count)
        },
        () => {
          if (live && request === latest) setPending(0)
        },
      )
    }
    refresh()
    const timer = window.setInterval(refresh, 30000)
    window.addEventListener('focus', refresh)
    window.addEventListener('taskto:approvals-changed', refresh)
    return () => {
      live = false
      window.clearInterval(timer)
      window.removeEventListener('focus', refresh)
      window.removeEventListener('taskto:approvals-changed', refresh)
    }
  }, [workspace.id, showAdmin])
  return (
    <div id={SIDEBAR_ID} ref={sidebarRef} className="ui-shell-sidebar">
      {railMenu && (
        <IconButton
          ref={railMenu.buttonRef}
          icon="menu"
          label={railMenu.open ? t('shell.closeMenu') : t('shell.openMenu')}
          aria-expanded={railMenu.open}
          aria-controls={SIDEBAR_ID}
          className="ui-shell-rail-menu"
          onClick={railMenu.onToggle}
        />
      )}
      <div className="ui-shell-head">
        <span className="ui-shell-logo ui-brand-sidebar">
          <BrandLogo compact={compact} height={compact ? undefined : 'var(--space-8)'} />
        </span>
        {collapse && (
          <IconButton
            icon="sidebar"
            label={collapse.collapsed ? t('shell.expandSidebar') : t('shell.collapseSidebar')}
            tooltipSide="inline-end"
            aria-expanded={!collapse.collapsed}
            aria-controls={SIDEBAR_ID}
            className="ui-shell-collapse"
            onClick={collapse.onToggle}
          />
        )}
      </div>
      <WorkspaceSwitcher me={me} workspace={workspace} section={route.section} onMe={onMe} t={t} />
      {!closed && (
        <Tooltip
          content={
            <span className="ui-shell-search-tip">
              {t('palette.open')}
              <kbd className="ui-shell-search-tip-keys">{t('palette.shortcut', { keys: shortcut })}</kbd>
            </span>
          }
          describes={false}
          side="inline-end"
        >
          <Button variant="secondary" icon="search" className="ui-shell-search" onClick={onSearch}>
            <span className="ui-shell-search-label">{t('palette.open')}</span>
            <kbd className={keyboardHint('ui-shell-search-keys')}>{t('palette.shortcut', { keys: shortcut })}</kbd>
          </Button>
        </Tooltip>
      )}
      <div ref={deskSlot} className="ui-shell-desk-slot" />
      <nav className="ui-shell-nav" aria-label={t('shell.sectionsNav')}>
        {(closed ? [] : NAV).map((n) => (
          <NavLink
            key={n.section}
            href={routePath({ workspace: workspace.id, section: n.section })}
            current={n.section === navSection(route.section)}
            leading={<Icon name={n.icon} size={18} />}
            label={t(n.label)}
            {...(n.section === 'conversations' && waiting > 0
              ? { name: t('shell.waitingCount', { count: waiting }), trailing: <NavCount count={waiting} /> }
              : {})}
          />
        ))}
        <ShellOutbox user={me.user.id} workspaces={me.workspaces} phone={compact} />
        {!closed && (
          <InboxLink workspace={workspace.id} unread={unread} current={route.section === 'notifications'} t={t} />
        )}
        <ErrorBoundary fallback={null} resetKey={workspace.id}>
          {!closed && <PinnedNav workspace={workspace.id} path={path} />}
        </ErrorBoundary>
        <span className="ui-shell-nav-end">
          {(closed ? (server ? (['server'] as const) : []) : areasFor(me, workspace)).map((area) => (
            <NavLink
              key={area}
              href={routePath({ workspace: closed && server ? server.id : workspace.id, section: area })}
              current={route.section === area}
              leading={<Icon name={SECTION_ICON[area]} size={18} />}
              label={t(SECTION_LABEL[area])}
              description={t(`shell.areaDescriptions.${area}`)}
              name={area === 'admin' && pending > 0 ? t('shell.approvalCount', { count: pending }) : undefined}
              trailing={
                area === 'server' && updateAvailable ? (
                  <span className="ui-shell-update" title={t('home.release.available')}>
                    <VisuallyHidden>{t('home.release.available')}</VisuallyHidden>
                  </span>
                ) : area === 'admin' && pending > 0 ? (
                  <NavCount count={pending} />
                ) : undefined
              }
            />
          ))}
        </span>
      </nav>
      <AccountMenu
        key={`${me.user.id}:${workspace.id}`}
        section={route.section}
        me={me}
        workspace={accountWorkspace}
        onLogout={onLogout}
        onDesks={onDesks}
        t={t}
        theme={theme}
        setTheme={setTheme}
      />
    </div>
  )
}

function NavCount({ count }: { count: number }) {
  const f = useFormat()
  return (
    <span className="ui-shell-count" aria-hidden="true">
      {count > 99 ? `${f.number(99)}+` : f.number(count)}
    </span>
  )
}

function InboxLink({ workspace, unread, current, t }: { workspace: number; unread: number; current: boolean; t: T }) {
  return (
    <NavLink
      href={routePath({ workspace, section: 'notifications' })}
      current={current}
      leading={<Icon name="bell" size={18} />}
      label={t('notifications.title')}
      name={unread > 0 ? t('notifications.bellUnread', { count: unread }) : undefined}
      trailing={unread > 0 && <NavCount count={unread} />}
    />
  )
}
