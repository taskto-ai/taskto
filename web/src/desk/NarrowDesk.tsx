import { type ReactNode, useCallback, useEffect, useMemo, useRef, useState } from 'react'
import { createPortal } from 'react-dom'
import type { Me, Workspace } from '../api'
import { useT } from '../i18n'
import { PHONE, useMediaQuery, WIDE } from '../media'
import { askPlace, navigate, type Place, PlaceContext, type PlaceSide, PlaceSideContext, parseRoute } from '../router'
import { ErrorBoundary } from '../shell/ErrorBoundary'
import { SECTION_ICON } from '../shell/nav'
import { SectionPage } from '../shell/SectionPage'
import { Button } from '../ui/Button'
import { Drawer } from '../ui/Drawer'
import { Icon } from '../ui/Icon'
import { IconButton } from '../ui/IconButton'
import { Row, Rows } from '../ui/Rows'
import { DeskDialogs, DeskMenu, type SwitcherArgs, useDeskSwitcher } from './DeskSwitcher'
import { useDeskTerminal } from './DeskTerminal'
import { DeskTip } from './DeskTip'
import { activate, closeTab, groupsOf, type Layout, openInTab, setSide, tabCount } from './layout'
import { type ChangeFn, type Titles, tabTitle } from './Pane'

export function NarrowDesk({
  layout,
  me,
  workspace,
  titles,
  setTitle,
  change,
  failed,
  barSlot,
  switcher,
  desksOpen = false,
  onDesksClose,
}: {
  layout: Layout
  me: Me
  workspace: Workspace
  titles: Titles
  setTitle: (tab: string, path: string, title: string) => void
  change: ChangeFn
  failed: ReactNode
  barSlot: HTMLElement | null
  switcher: Omit<SwitcherArgs, 'leaving'>
  desksOpen?: boolean
  onDesksClose?: () => void
}) {
  const t = useT()
  const terminal = useDeskTerminal()
  const phone = useMediaQuery(PHONE)
  const wide = useMediaQuery(WIDE)
  const [tabsOpen, setTabsOpen] = useState(false)
  const open = tabsOpen || desksOpen
  const opener = useRef<HTMLButtonElement>(null)
  const page = useRef<HTMLElement>(null)
  const list = useRef<HTMLDivElement>(null)
  const menu = useRef<HTMLDivElement>(null)
  const wasOpen = useRef(false)
  const closeDesks = useRef(onDesksClose)
  closeDesks.current = onDesksClose
  const shut = useCallback(() => {
    setTabsOpen(false)
    closeDesks.current?.()
  }, [])
  const desks = useDeskSwitcher({ ...switcher, leaving: shut })
  const groups = groupsOf(layout)
  const group = groups.find((g) => g.group === layout.focus) ?? groups[0]
  const active = group.tabs.find((x) => x.id === group.active) ?? group.tabs[0]
  const route = parseRoute(active.path)
  const count = tabCount(layout)
  const title = tabTitle(t, titles, active.id, active.path)
  const place = useMemo<Place>(
    () => ({
      tabKey: active,
      id: active.id,
      path: active.path,
      navigate,
      setTitle: (next) => {
        if (next !== null) setTitle(active.id, active.path, next)
      },
      desk: switcher.desk,
    }),
    [active, setTitle, switcher.desk],
  )

  const activeId = active.id
  const side = useMemo<PlaceSide>(
    () => ({ side: active.side, setSide: (next) => change((l) => setSide(l, activeId, next)) }),
    [active.side, activeId, change],
  )

  useEffect(() => {
    if (wide) shut()
  }, [wide, shut])

  const hasButton = count > 1
  const hadButton = useRef(hasButton)
  useEffect(() => {
    const active = document.activeElement
    if (hadButton.current && !hasButton && !open && (!active || active === document.body)) page.current?.focus()
    hadButton.current = hasButton
  }, [hasButton, open])

  useEffect(() => {
    if (!open && wasOpen.current) {
      const active = document.activeElement
      if (opener.current) opener.current.focus()
      else if (!active || active === document.body) page.current?.focus()
    }
    wasOpen.current = open
  }, [open])

  const choose = (id: string) => {
    shut()
    if (id !== active.id) askPlace(active.id, () => change((l) => activate(l, id)))
  }

  const close = (id: string) => {
    if (id === active.id) shut()
    askPlace(id, () => {
      change((l) => closeTab(l, id))
      requestAnimationFrame(() =>
        (list.current?.querySelector<HTMLElement>('[aria-current]') ?? menu.current?.querySelector('button'))?.focus(),
      )
    })
  }

  const button = (
    <Button
      ref={opener}
      icon="browser"
      variant="ghost"
      className="desk-narrow-button"
      aria-label={t('desk.tabsButton', { count })}
      aria-haspopup="dialog"
      aria-expanded={open}
      onClick={() => setTabsOpen(true)}
    >
      {t('desk.tabs')}
      <span className="desk-narrow-count" aria-hidden="true">
        {count}
      </span>
    </Button>
  )

  return (
    <div className="desk-narrow">
      {hasButton &&
        (phone ? barSlot && createPortal(button, barSlot) : <div className="desk-narrow-bar">{button}</div>)}
      <section
        ref={page}
        className="desk-pane"
        data-place={active.id}
        data-focused="true"
        aria-label={title}
        tabIndex={-1}
        inert={open || undefined}
      >
        {terminal.button && <div className="desk-terminal-launch">{terminal.button}</div>}
        <div className="desk-panel">
          <PlaceContext.Provider value={place}>
            <PlaceSideContext.Provider value={side}>
              <ErrorBoundary fallback={failed} resetKey={active.path}>
                {route ? (
                  <SectionPage key={`${active.id}/${route.section}`} route={route} me={me} workspace={workspace} />
                ) : (
                  failed
                )}
              </ErrorBoundary>
            </PlaceSideContext.Provider>
          </PlaceContext.Provider>
        </div>
        {terminal.panel}
      </section>
      <Drawer modal open={open} onClose={shut} title={count > 1 ? t('desk.tabs') : t('desk.desks')}>
        <div ref={menu} className="desk-narrow-switcher">
          <DeskMenu
            switcher={desks}
            narrow
            browser={() => {
              shut()
              askPlace(active.id, () =>
                change((l) => openInTab(l, group.group, `/w/${workspace.id}/conversations/browser`)),
              )
            }}
          />
          {count > 1 && (
            <DeskTip
              user={me.user.id}
              narrow
              onDismiss={(hadFocus) =>
                hadFocus &&
                (
                  list.current?.querySelector<HTMLElement>('[aria-current]') ??
                  list.current?.querySelector<HTMLElement>('button')
                )?.focus()
              }
            />
          )}
        </div>
        {count > 1 && (
          <div ref={list} className="desk-narrow-list">
            {groups.map((g, i) => (
              <div key={g.group} className="desk-narrow-group">
                <h3 className="desk-narrow-pane-title">{t('desk.paneNumber', { n: i + 1 })}</h3>
                <Rows label={t('desk.paneNumber', { n: i + 1 })}>
                  {g.tabs.map((tab) => {
                    const name = tabTitle(t, titles, tab.id, tab.path)
                    const at = parseRoute(tab.path)
                    return (
                      <Row
                        key={tab.id}
                        title={name}
                        leading={at && <Icon name={SECTION_ICON[at.section]} size={18} />}
                        current={tab.id === active.id}
                        onOpen={() => choose(tab.id)}
                        actions={
                          g.tabs.length > 1 && (
                            <IconButton
                              icon="close"
                              size="sm"
                              label={t('desk.closeTab', { title: name })}
                              onClick={() => close(tab.id)}
                            />
                          )
                        }
                      />
                    )
                  })}
                </Rows>
              </div>
            ))}
          </div>
        )}
      </Drawer>
      {createPortal(<DeskDialogs switcher={desks} />, document.body)}
    </div>
  )
}
