import {
  type ReactNode,
  type RefObject,
  useCallback,
  useEffect,
  useLayoutEffect,
  useMemo,
  useRef,
  useState,
} from 'react'
import { createPortal } from 'react-dom'
import type { Me, Workspace } from '../api'
import { conversationId, type DeskConversationNavigation } from '../conversations/ConversationsPage'
import { type T, useT } from '../i18n'
import { useMemoBy } from '../memo'
import {
  askPlace,
  type NavigateOptions,
  navigate,
  type Place,
  PlaceContext,
  type PlaceSide,
  PlaceSideContext,
  parseRoute,
  type Route,
} from '../router'
import { isRoutinesItem } from '../routines/RoutinesPage'
import { ErrorBoundary } from '../shell/ErrorBoundary'
import { SECTION_LABEL } from '../shell/nav'
import { SectionPage } from '../shell/SectionPage'
import { PAGE_MOVED } from '../ui/useCutOff'
import { useDeskTerminal } from './DeskTerminal'
import {
  activate,
  type Change,
  closeOthers,
  closeTab,
  focusGroup,
  type GroupNode,
  type Layout,
  navigateTab,
  openInTab,
  openTab,
  setSide,
  splitGroup,
  type Tab,
} from './layout'
import type { DeskMoves } from './moves'
import type { PaneControls } from './paneView'
import { FOCUSED_PANE, panelDomId, SELECTED_TAB, TabStrip, tabDomId } from './TabStrip'

export type Titles = Record<string, { path: string; title: string }>

export type ChangeFn = (fn: (l: Layout) => Change) => unknown

export interface PanelRegistry {
  slots: Map<string, HTMLElement>
  hosts: Map<string, HTMLElement>
  parking: HTMLElement | null
  swapping: boolean
}

export type Panels = RefObject<PanelRegistry>

export function newPanels(): PanelRegistry {
  return { slots: new Map(), hosts: new Map(), parking: null, swapping: false }
}

function placePage(slot: HTMLElement, el: HTMLElement) {
  if (el.parentElement === slot) return
  const parent = slot as HTMLElement & { moveBefore?: (node: Node, child: Node | null) => void }
  const movable = el.isConnected && slot.isConnected && el.getRootNode() === slot.getRootNode()
  if (movable && typeof parent.moveBefore === 'function') parent.moveBefore(el, null)
  else slot.appendChild(el)
  document.dispatchEvent(new Event(PAGE_MOVED))
}

export function usePanelSlot(panels: Panels, groupId: string) {
  const panelsRef = useRef(panels)
  panelsRef.current = panels
  return useCallback(
    (el: HTMLElement | null) => {
      if (!el) return
      const registry = panelsRef.current.current
      registry.slots.set(groupId, el)
      const host = registry.hosts.get(groupId)
      if (host) placePage(el, host)
      return () => {
        const { slots, parking, swapping } = panelsRef.current.current
        if (slots.get(groupId) === el) slots.delete(groupId)
        if (parking && swapping)
          for (const page of el.querySelectorAll<HTMLElement>(':scope > .desk-page')) placePage(parking, page)
      }
    },
    [groupId],
  )
}

export function shownTab(group: GroupNode): Tab {
  return group.tabs.find((x) => x.id === group.active) ?? group.tabs[0]
}

export function tabTitle(t: T, titles: Titles, id: string, path: string): string {
  const reported = titles[id]
  if (reported && reported.path === path) return reported.title
  const at = parseRoute(path)
  if (at?.section === 'conversations' && at.item === 'browser') return t('browser.yours')
  return at ? t(SECTION_LABEL[at.section]) : ''
}

function closeAndFocus(change: ChangeFn, id: string) {
  askPlace(id, () => {
    change((l) => closeTab(l, id))
    requestAnimationFrame(() =>
      (document.querySelector<HTMLElement>(SELECTED_TAB) ?? document.querySelector<HTMLElement>(FOCUSED_PANE))?.focus(),
    )
  })
}

export function Pane({
  group,
  workspace,
  focused,
  controls,
  multi,
  closable,
  strip,
  titles,
  change,
  moves,
  panels,
}: {
  group: GroupNode
  workspace: Workspace
  focused: boolean
  controls?: PaneControls
  multi: boolean
  closable: boolean
  strip: boolean
  titles: Titles
  change: ChangeFn
  moves: DeskMoves
  panels: Panels
}) {
  const t = useT()
  const terminal = useDeskTerminal()
  const active = shownTab(group)
  const home = `/w/${workspace.id}/home`
  const titleOf = (id: string, path: string) => tabTitle(t, titles, id, path)
  const groupId = group.group
  const panelRef = usePanelSlot(panels, groupId)
  const sectionRef = useRef<HTMLElement>(null)
  const changeRef = useRef(change)
  changeRef.current = change
  const groupRef = useRef(groupId)
  groupRef.current = groupId
  useEffect(() => {
    const el = sectionRef.current
    if (!el) return
    const take = (e: Event) => {
      const target = e.target
      if (target instanceof Element && target.closest('dialog')) return
      changeRef.current((l) => focusGroup(l, groupRef.current))
    }
    el.addEventListener('pointerdown', take, true)
    el.addEventListener('focusin', take, true)
    return () => {
      el.removeEventListener('pointerdown', take, true)
      el.removeEventListener('focusin', take, true)
    }
  }, [])

  const { drag } = moves
  const zone = drag.hover?.group === group.group && typeof drag.hover.at === 'string' ? drag.hover : null

  return (
    <section
      className="desk-pane"
      data-place={active.id}
      data-pane={group.group}
      data-focused={focused}
      data-multi={multi || undefined}
      aria-current={multi && focused ? 'true' : undefined}
      data-dragging={drag.dragging}
      data-crowded={moves.crowded}
      aria-label={titleOf(active.id, active.path)}
      tabIndex={-1}
      ref={sectionRef}
      onDragOver={(e) => drag.overBody(e, group.group)}
      onDrop={(e) => drag.dropOnBody(e, group.group)}
      onDragLeave={drag.leave}
    >
      {!strip && terminal.button && <div className="desk-terminal-launch">{terminal.button}</div>}
      {strip && (
        <TabStrip
          terminal={terminal.button}
          group={group.group}
          controls={controls}
          onBrowser={() =>
            askPlace(active.id, () =>
              change((l) => openInTab(l, group.group, `/w/${workspace.id}/conversations/browser`)),
            )
          }
          tabs={group.tabs.map((x) => ({ id: x.id, title: titleOf(x.id, x.path) }))}
          active={active.id}
          closable={closable}
          moves={moves}
          onActivate={(id) => id !== active.id && askPlace(active.id, () => change((l) => activate(l, id)))}
          onClose={(id) => closeAndFocus(change, id)}
          onCloseOthers={(id) => {
            const go = () => {
              change((l) => closeOthers(l, id))
              requestAnimationFrame(() =>
                (document.getElementById(tabDomId(id)) ?? document.querySelector<HTMLElement>(FOCUSED_PANE))?.focus(),
              )
            }
            if (id === active.id) go()
            else askPlace(active.id, go)
          }}
          onNew={() => askPlace(active.id, () => change((l) => openTab(l, group.group, home)))}
          onSplit={(axis) => change((l) => splitGroup(l, group.group, home, axis))}
        />
      )}
      <div
        className="desk-panel"
        id={panelDomId(group.group)}
        {...(strip ? { role: 'tabpanel', 'aria-labelledby': tabDomId(active.id) } : {})}
        ref={panelRef}
      />
      {terminal.panel}
      {zone && zone.at !== 'end' && (
        <div
          className="desk-drop-zone"
          aria-hidden="true"
          data-zone={zone.at}
          data-refused={zone.refused || undefined}
        />
      )}
    </section>
  )
}

export function DeskPages({
  groups,
  visibleGroups,
  me,
  workspace,
  desk,
  focus,
  setTitle,
  change,
  failed,
  panels,
  narrow = false,
}: {
  groups: GroupNode[]
  visibleGroups: GroupNode[]
  me: Me
  workspace: Workspace
  desk: number
  focus: string
  setTitle: (tab: string, path: string, title: string) => void
  change: ChangeFn
  failed: ReactNode
  panels: Panels
  narrow?: boolean
}) {
  const [changes] = useState(() => new EventTarget())
  const pages = groups.map((group) => {
    const tab = shownTab(group)
    const route = parseRoute(tab.path)
    const chat =
      route?.section === 'conversations' && route.item !== 'browser' && !isRoutinesItem(route.item)
        ? { id: conversationId(route.item) }
        : null
    return { group, tab, route, chat }
  })
  const allChats = pages.filter(({ chat }) => chat !== null)
  const chats = allChats.filter(({ group }) => visibleGroups.some((g) => g.group === group.group))
  const listOwner = allChats.find(({ chat }) => chat?.id === null) ?? allChats[0]
  const shownOwner = chats.find(({ chat }) => chat?.id === null) ?? chats[0]
  const visibleIds = chats.flatMap(({ chat }) => (chat?.id ? [chat.id] : []))
  const openIds = useMemoBy(() => visibleIds, visibleIds)
  const closable = pages.length > 1 || pages.some(({ group }) => group.tabs.length > 1)

  return pages.map((page) => {
    const { group, tab, route, chat } = page
    return (
      <HeldPage
        key={tab.id}
        tab={tab}
        route={route}
        conversationNavigation={
          chat && !narrow ? { showList: page === listOwner || page === shownOwner, openIds, changes } : undefined
        }
        closable={closable}
        groupId={group.group}
        focused={focus === group.group}
        narrow={narrow}
        me={me}
        workspace={workspace}
        desk={desk}
        setTitle={setTitle}
        change={change}
        failed={failed}
        panels={panels}
      />
    )
  })
}

function HeldPage({
  tab,
  route,
  conversationNavigation,
  closable,
  groupId,
  focused,
  narrow,
  me,
  workspace,
  desk,
  setTitle,
  change,
  failed,
  panels,
}: {
  tab: Tab
  route: Route | null
  conversationNavigation?: DeskConversationNavigation
  closable: boolean
  groupId: string
  focused: boolean
  narrow: boolean
  me: Me
  workspace: Workspace
  desk: number
  setTitle: (tab: string, path: string, title: string) => void
  change: ChangeFn
  failed: ReactNode
  panels: Panels
}) {
  const host = useRef<HTMLDivElement | null>(null)
  if (host.current === null) {
    const el = document.createElement('div')
    el.className = 'desk-page'
    host.current = el
  }
  useLayoutEffect(() => {
    const el = host.current
    if (!el) return
    const registry = panels.current
    registry.hosts.set(groupId, el)
    const next = registry.slots.get(groupId)
    if (next) placePage(next, el)
    return () => {
      if (registry.hosts.get(groupId) === el) registry.hosts.delete(groupId)
    }
  }, [groupId, panels])
  useLayoutEffect(() => {
    const el = host.current
    return () => el?.remove()
  }, [])
  const place = useMemo<Place>(() => {
    const replaceHere = (path: string, opts?: NavigateOptions) => {
      opts?.onCommit?.()
      change((l) => navigateTab(l, tab.id, path))
    }
    return narrow
      ? {
          tabKey: tab,
          id: tab.id,
          path: tab.path,
          navigate: (path, opts) => (opts?.replace ? replaceHere(path, opts) : navigate(path, opts)),
          setTitle: (title) => {
            if (title !== null) setTitle(tab.id, tab.path, title)
          },
          desk,
        }
      : {
          tabKey: tab,
          id: tab.id,
          path: tab.path,
          navigate: (path, opts) =>
            opts?.replace
              ? replaceHere(path, opts)
              : focused
                ? navigate(path, opts)
                : askPlace(tab.id, () => replaceHere(path, opts)),
          setTitle: (title) => {
            if (title !== null) setTitle(tab.id, tab.path, title)
          },
          close: closable ? () => closeAndFocus(change, tab.id) : undefined,
          pane: groupId,
          desk,
        }
  }, [tab, focused, change, setTitle, groupId, desk, closable, narrow])
  const tabId = tab.id
  const side = useMemo<PlaceSide>(
    () => ({ side: tab.side, setSide: (next) => change((l) => setSide(l, tabId, next)) }),
    [tab.side, tabId, change],
  )
  return createPortal(
    <PlaceContext.Provider value={place}>
      <PlaceSideContext.Provider value={side}>
        <ErrorBoundary fallback={failed} resetKey={tab.path}>
          {route ? (
            <SectionPage
              key={`${tab.id}/${route.section === 'files' ? 'knowledge' : route.section}`}
              route={route}
              me={me}
              workspace={workspace}
              conversationNavigation={conversationNavigation}
            />
          ) : (
            failed
          )}
        </ErrorBoundary>
      </PlaceSideContext.Provider>
    </PlaceContext.Provider>,
    host.current,
  )
}
