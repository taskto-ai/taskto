import { lazy, type ReactNode, Suspense, useEffect, useRef, useState } from 'react'
import type { Me, Workspace } from '../api'
import { parseRunPath } from '../apps/route'
import { AppWindows } from '../appWindows/useAppWindows'
import { Desk } from '../desk/Desk'
import { setPreferences, useT } from '../i18n'
import { RAIL, useMediaQuery, WIDE } from '../media'
import { EMAIL_CONFIRM_PATH, parseNotificationPath } from '../notifications/api'
import { ConfirmEmail } from '../notifications/ConfirmEmail'
import { OpenNotification } from '../notifications/NotificationsPage'
import { usePushSync } from '../notifications/usePushSync'
import { useUnread } from '../notifications/useUnread'
import { ShellOutbox } from '../offline/ShellOutbox'
import { Palette } from '../palette/Palette'
import { shortcutKeys } from '../palette/shortcut'
import { LaunchConversation } from '../pwa/LaunchConversation'
import { beforeLeaving, navigate, parseRoute, type Route, routePath, usePath, whenNoGuards } from '../router'
import { useTheme } from '../theme'
import { Button } from '../ui/Button'
import { modalOpen } from '../ui/layers'
import { Notice } from '../ui/Notice'
import { Page as PageFrame } from '../ui/Page'
import { Toaster } from '../ui/Toast'
import { useWaiting, WaitingContext } from '../waiting/useWaiting'
import { ErrorBoundary } from './ErrorBoundary'
import { liveWorkspaces } from './liveWorkspace'
import type { StartWorkspace } from './NewWorkspace'
import { NoWorkspace } from './NoWorkspace'
import { MAIN_ID } from './nav'
import { OfflineLine } from './OfflineLine'
import { PhoneBar } from './PhoneBar'
import { Loading, SectionPage } from './SectionPage'
import { Sidebar } from './Sidebar'
import { SuspendedWorkspace } from './SuspendedWorkspace'
import { useSidebarCollapsed } from './sidebarCollapsed'
import { TwoFactorGate } from './TwoFactorGate'
import { UpdateAvailable, useUpdateAvailable } from './updateAvailable'
import { useRoleRefresh } from './useRoleRefresh'
import './Shell.css'

const StandaloneApp = lazy(() => import('../apps/StandaloneApp').then((m) => ({ default: m.StandaloneApp })))

const LAST_WORKSPACE = 'taskto.workspace'

function lastWorkspace(): number | null {
  try {
    return Number(localStorage.getItem(LAST_WORKSPACE)) || null
  } catch {
    return null
  }
}

function homeWorkspace(me: Me): Workspace | undefined {
  const live = liveWorkspaces(me)
  const pool = live.length > 0 ? live : me.workspaces
  return pool.find((w) => w.id === lastWorkspace()) ?? pool[0]
}

function rememberWorkspace(id: number) {
  try {
    localStorage.setItem(LAST_WORKSPACE, String(id))
  } catch {}
}

export function Shell({ me, onLogout, onMe }: { me: Me; onLogout: () => void; onMe?: (me: Me) => void }) {
  const publish = useRoleRefresh(me, onMe)
  return (
    <>
      <Toaster />
      <ShellRoute me={me} onLogout={onLogout} onMe={publish} />
    </>
  )
}

function ShellRoute({ me, onLogout, onMe }: { me: Me; onLogout: () => void; onMe?: StartWorkspace }) {
  const path = usePath()
  const opening = parseNotificationPath(path)
  const first = homeWorkspace(me)?.id ?? null
  const running = parseRunPath(path)
  if (running) {
    return (
      <ErrorBoundary fallback={<PageFailed />} resetKey={path}>
        <Suspense fallback={<Loading />}>
          <StandaloneApp
            key={path}
            me={me}
            workspace={running.workspace}
            space={running.space}
            app={running.app}
            screen={running.screen}
          />
        </Suspense>
      </ErrorBoundary>
    )
  }
  if (first && (path === '/new' || path === '/share')) {
    const page = (
      <LaunchConversation
        key={`${first}:${me.user.id}:${me.session}`}
        workspace={first}
        me={me}
        share={path === '/share'}
      />
    )
    return (
      <Frame me={me} onLogout={onLogout} onMe={onMe} special={{ section: 'conversations', workspace: first, page }} />
    )
  }
  if (path === EMAIL_CONFIRM_PATH) {
    const page = <ConfirmEmail token={window.location.hash.slice(1)} workspace={first} />
    return <Frame me={me} onLogout={onLogout} onMe={onMe} special={{ section: 'settings', workspace: first, page }} />
  }
  if (opening !== null) {
    const page = <OpenNotification id={opening} fallbackWorkspace={first} />
    return (
      <Frame me={me} onLogout={onLogout} onMe={onMe} special={{ section: 'notifications', workspace: first, page }} />
    )
  }
  return <Frame me={me} onLogout={onLogout} onMe={onMe} />
}

interface SpecialPage {
  section: Route['section']
  workspace: number | null
  page: ReactNode
}

function Frame({
  me,
  onLogout,
  onMe,
  special,
}: {
  me: Me
  onLogout: () => void
  onMe?: StartWorkspace
  special?: SpecialPage
}) {
  const path = usePath()
  usePushSync(me.user.id, me.workspaces.length > 0)
  const parsed = parseRoute(path)
  const member = (id: number) => me.workspaces.some((w) => w.id === id)
  const fallback = homeWorkspace(me)
  const route: Route | null = special
    ? special.workspace !== null
      ? { workspace: special.workspace, section: special.section }
      : null
    : parsed && member(parsed.workspace)
      ? parsed
      : fallback
        ? { workspace: fallback.id, section: path === '/library' ? 'knowledge' : (parsed?.section ?? 'conversations') }
        : null
  const [drawer, setDrawer] = useState(false)
  const [palette, setPalette] = useState(false)
  const [theme, setTheme] = useTheme()
  const keys = shortcutKeys()
  const closedNow = useRef(false)
  const drawerOpen = useRef(false)
  drawerOpen.current = drawer
  const menuButton = useRef<HTMLButtonElement>(null)
  const railMenuButton = useRef<HTMLButtonElement>(null)
  const sidebar = useRef<HTMLDivElement>(null)
  const main = useRef<HTMLElement>(null)
  const t = useT()
  const wide = useMediaQuery(WIDE)
  const rail = useMediaQuery(RAIL)
  const [collapsed, toggleCollapsed] = useSidebarCollapsed()
  const compact = (rail && !drawer) || (wide && collapsed)
  const [wideDesk, setWideDesk] = useState(wide)
  const [barSlot, setBarSlot] = useState<HTMLElement | null>(null)
  const [deskSlot, setDeskSlot] = useState<HTMLElement | null>(null)
  const [desksOpen, setDesksOpen] = useState(false)
  const deskGone = wideDesk || Boolean(special)
  useEffect(() => {
    if (deskGone) setDesksOpen(false)
  }, [deskGone])
  useEffect(() => {
    if (wide) setDrawer(false)
  }, [wide])
  const wideNow = useRef(wide)
  wideNow.current = wide
  useEffect(() => {
    if (wide === wideDesk) return
    const apply = () => setWideDesk(wideNow.current)
    beforeLeaving(apply)
    return whenNoGuards(apply)
  }, [wide, wideDesk])

  const target = route && !special ? routePath(route) : null
  useEffect(() => {
    if (target && target !== path) navigate(target, { replace: true })
  }, [target, path])
  const shown = route?.workspace
  const closed = me.workspaces.some((w) => w.id === shown && w.suspended)
  closedNow.current = closed
  const unread = useUnread(closed ? undefined : shown, me.session)
  const waiting = useWaiting(closed ? undefined : shown, me.session)
  const updates = useUpdateAvailable(me, closed ? undefined : shown)
  useEffect(() => {
    if (shown && !closed) rememberWorkspace(shown)
  }, [shown, closed])
  const workspaceLocale = me.workspaces.find((w) => w.id === shown)?.locale ?? null
  useEffect(() => {
    void setPreferences({ workspace: workspaceLocale })
  }, [workspaceLocale])
  const focusPage = useRef(false)
  const followedFrom = useRef<string | null>(null)
  const shownPage = special ? path : target
  const drawnAt = useRef(shownPage)
  useEffect(() => {
    if (drawnAt.current === shownPage) return
    drawnAt.current = shownPage
    if (drawerOpen.current) focusPage.current = true
    setDrawer(false)
  }, [shownPage])
  useEffect(() => {
    if (drawer || !focusPage.current) return
    main.current?.focus({ preventScroll: true })
    if (followedFrom.current !== null && followedFrom.current === shownPage) return
    focusPage.current = false
    followedFrom.current = null
  }, [drawer, shownPage])
  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      if (e.defaultPrevented || e.repeat || modalOpen()) return
      if ((e.metaKey || e.ctrlKey) && e.key.toLowerCase() === 'k') {
        e.preventDefault()
        if (!closedNow.current) setPalette(true)
      }
    }
    document.addEventListener('keydown', onKey)
    return () => document.removeEventListener('keydown', onKey)
  }, [])
  useEffect(() => {
    if (!drawer) return
    focusPage.current = false
    followedFrom.current = null
    ;(
      sidebar.current?.querySelector<HTMLElement>('[aria-current="page"]') ??
      sidebar.current?.querySelector<HTMLElement>('a')
    )?.focus()
    const onKey = (e: KeyboardEvent) => {
      if (e.key !== 'Escape' || e.defaultPrevented || modalOpen()) return
      setDrawer(false)
      ;(railMenuButton.current ?? menuButton.current)?.focus()
    }
    const onClick = (e: MouseEvent) => {
      if (e.button !== 0 || e.metaKey || e.ctrlKey || e.shiftKey || e.altKey) return
      const link = e.target instanceof Element ? e.target.closest('a[href]') : null
      if (!link || !sidebar.current?.contains(link)) return
      focusPage.current = true
      followedFrom.current = drawnAt.current
      setDrawer(false)
    }
    document.addEventListener('keydown', onKey)
    window.addEventListener('click', onClick, true)
    return () => {
      document.removeEventListener('keydown', onKey)
      window.removeEventListener('click', onClick, true)
    }
  }, [drawer])

  if (!route) return special ? special.page : <NoWorkspace me={me} onLogout={onLogout} onMe={onMe} />

  const workspace = me.workspaces.find((w) => w.id === route.workspace) ?? me.workspaces[0]
  if (workspace.two_factor_enrolment_required)
    return <TwoFactorGate me={me} workspace={workspace} onLogout={onLogout} />
  const desk = !special
  return (
    <div className="ui-shell" data-drawer={drawer ? 'open' : 'closed'} data-sidebar={compact ? 'compact' : 'full'}>
      <Button className="ui-shell-skip" onClick={() => main.current?.focus()} inert={drawer || undefined}>
        {t('shell.skipToContent')}
      </Button>
      <PhoneBar
        unread={unread}
        drawer={drawer}
        onToggle={() => setDrawer((d) => !d)}
        menuButton={menuButton}
        t={t}
        shortcut={keys}
        onSearch={workspace.suspended ? undefined : () => setPalette(true)}
        trailing={
          <>
            <ShellOutbox user={me.user.id} workspaces={me.workspaces} phone />
            <span ref={setBarSlot} className="ui-shell-bar-trailing" inert={drawer || undefined} />
          </>
        }
      />
      <Sidebar
        waiting={waiting.list?.items.length ?? 0}
        updateAvailable={updates.available}
        me={me}
        workspace={workspace}
        unread={unread}
        route={route}
        path={path}
        onLogout={onLogout}
        onMe={onMe}
        sidebarRef={sidebar}
        deskSlot={setDeskSlot}
        railMenu={rail ? { open: drawer, onToggle: () => setDrawer((d) => !d), buttonRef: railMenuButton } : undefined}
        collapse={wide ? { collapsed, onToggle: toggleCollapsed } : undefined}
        compact={compact}
        onDesks={
          desk && !wideDesk
            ? () => {
                setDrawer(false)
                setDesksOpen(true)
              }
            : undefined
        }
        theme={theme}
        setTheme={setTheme}
        t={t}
        shortcut={keys}
        onSearch={() => setPalette(true)}
      />
      {drawer && <div className="ui-shell-scrim" aria-hidden="true" onClick={() => setDrawer(false)} />}
      <AppWindows key={workspace.id} me={me} workspace={workspace} section={route.section} setTheme={setTheme} />
      {palette && !workspace.suspended && (
        <Palette
          key={workspace.id}
          me={me}
          workspace={workspace}
          section={route.section}
          setTheme={setTheme}
          onClose={() => setPalette(false)}
        />
      )}
      <div className="ui-shell-column">
        <OfflineLine />
        <main
          id={MAIN_ID}
          ref={main}
          tabIndex={-1}
          className={desk ? 'ui-shell-main desk-main' : 'ui-shell-main'}
          inert={drawer || undefined}
          key={special ? path : desk ? `desk/${workspace.id}` : `${workspace.id}/${route.section}`}
        >
          <WaitingContext.Provider value={waiting}>
            <UpdateAvailable.Provider value={updates}>
              <ErrorBoundary fallback={<PageFailed />} resetKey={path}>
                {workspace.suspended ? (
                  <SuspendedWorkspace name={workspace.name} />
                ) : special ? (
                  special.page
                ) : desk && target ? (
                  <Desk
                    me={me}
                    workspace={workspace}
                    path={target}
                    failed={<PageFailed />}
                    narrow={!wideDesk}
                    barSlot={barSlot}
                    deskSlot={deskSlot}
                    desksOpen={desksOpen}
                    onDesksClose={() => setDesksOpen(false)}
                  />
                ) : (
                  <SectionPage route={route} me={me} workspace={workspace} />
                )}
              </ErrorBoundary>
            </UpdateAvailable.Provider>
          </WaitingContext.Provider>
        </main>
      </div>
    </div>
  )
}

function PageFailed() {
  const t = useT()
  return (
    <PageFrame>
      <Notice tone="danger" action={<Button onClick={() => window.location.reload()}>{t('shell.reload')}</Button>}>
        {t('shell.pageFailed')}
      </Notice>
    </PageFrame>
  )
}
