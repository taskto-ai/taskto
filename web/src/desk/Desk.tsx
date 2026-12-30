import { type ReactNode, useCallback, useEffect, useLayoutEffect, useRef, useState } from 'react'
import { createPortal } from 'react-dom'
import type { Me, Workspace } from '../api'
import { useBrand } from '../BrandLogo'
import { useT } from '../i18n'
import { askPlace, beforeLeaving, navigate, parseRoute, type Section, setFocusedPlace } from '../router'
import { sameSession } from '../session'
import { SECTION_LABEL } from '../shell/nav'
import { Loading } from '../shell/SectionPage'
import { Button } from '../ui/Button'
import { toast } from '../ui/Toast'
import { readState, writeState } from '../uiState'
import { useDeskItems } from './DeskItems'
import { DeskControls, DeskMenuPlaceholder, type TabActions } from './DeskSwitcher'
import { DeskTerminals } from './DeskTerminal'
import { DeskTip } from './DeskTip'
import {
  activate,
  barsOf,
  besideAt,
  findTabByPath,
  focusedTab,
  gridOf,
  groupsOf,
  type Layout,
  navigateTab,
  openBeside,
  openInTab,
  openTab,
  resize,
  shownGroup,
  splitGroup,
  tabCount,
} from './layout'
import { useDeskMoves } from './moves'
import { NarrowDesk } from './NarrowDesk'
import { setBesideHandler, setTabHandler } from './open'
import { DeskPages, newPanels, Pane, type PanelRegistry, shownTab, type Titles, tabTitle } from './Pane'
import { usePaneView } from './paneView'
import { Resizer } from './Resizer'
import { SELECTED_TAB } from './TabStrip'
import { useDesk } from './useDesk'
import './desk.css'

const deskChoiceKey = (user: number, workspace: number) => `taskto:desk:${user}:${workspace}`
const deskBarKey = (user: number, workspace: number) => `taskto:desk-bar:${user}:${workspace}`

const DESK_PARAM = 'desk'

function parseDesk(value: string | null): number {
  const id = value !== null && /^[1-9][0-9]{0,15}$/.test(value) ? Number(value) : 0
  return Number.isSafeInteger(id) ? id : 0
}

function chosenDesk(key: string): { id: number; linked: boolean } {
  const params = new URLSearchParams(window.location.search)
  const linked = params.get(DESK_PARAM)
  if (linked === null) return { id: parseDesk(readState(key)), linked: false }
  const id = parseDesk(linked)
  writeState(key, id === 0 ? null : String(id))
  params.delete(DESK_PARAM)
  const rest = params.toString()
  window.history.replaceState(
    window.history.state,
    '',
    `${window.location.pathname}${rest ? `?${rest}` : ''}${window.location.hash}`,
  )
  return { id, linked: true }
}

const TITLED_SECTIONS: readonly Section[] = ['home', 'apps']

function DeskView({
  me,
  workspace,
  path,
  failed,
  desk,
  landed,
  linked,
  choose,
  narrow,
  barSlot,
  deskSlot,
  desksOpen,
  onDesksClose,
}: {
  me: Me
  workspace: Workspace
  path: string
  failed: ReactNode
  desk: number
  landed: boolean
  linked: boolean
  choose: (id: number, landed?: boolean) => void
  narrow: boolean
  barSlot: HTMLElement | null
  deskSlot: HTMLElement | null
  desksOpen: boolean
  onDesksClose: () => void
}) {
  const { layout, ready, missing, name, replaced, change, copy, rename } = useDesk(workspace.id, path, desk)
  useDeskItems(workspace.id, desk, layout, ready && !!name)
  const box = useRef<HTMLDivElement>(null)
  const [barMenu, setBarMenu] = useState<HTMLElement | null>(null)
  const [registry] = useState(newPanels)
  const panels = useRef<PanelRegistry>(registry)
  const lastNarrow = useRef(narrow)
  panels.current.swapping = lastNarrow.current !== narrow
  useLayoutEffect(() => {
    lastNarrow.current = narrow
    panels.current.swapping = false
  }, [narrow])
  const parking = useCallback((el: HTMLElement | null) => {
    panels.current.parking = el
  }, [])
  const focusedBar = useRef<string | null>(null)
  useLayoutEffect(() => {
    const key = focusedBar.current
    if (replaced === 0 || key === null || box.current === null) return
    let host: HTMLElement | null = null
    for (const el of box.current.querySelectorAll<HTMLElement>('[data-resize-key]')) {
      if (el.getAttribute('data-resize-key') === key) host = el
    }
    const next = host?.querySelector<HTMLElement>('hr') ?? null
    if (next === null) {
      focusedBar.current = null
      return
    }
    if (document.activeElement === next) return
    const active = document.activeElement
    const lost = active === null || active === document.body || active === document.documentElement
    if (lost) next.focus()
    else focusedBar.current = null
  }, [replaced])
  const [same] = useState(sameSession)
  const t = useT()
  const say = useRef(t)
  say.current = t
  useEffect(() => {
    if (!missing) return
    if (!ready) {
      if (linked) toast({ tone: 'danger', message: say.current('desk.unavailable') })
      return choose(0, landed)
    }
    beforeLeaving(() => same() && choose(0, landed))
  }, [missing, ready, choose, landed, linked, same])
  const [titles, setTitles] = useState<Titles>({})
  const setTitle = useCallback(
    (tab: string, at: string, title: string) => setTitles((all) => ({ ...all, [tab]: { path: at, title } })),
    [],
  )
  const moves = useDeskMoves({ layout, change, titles, enabled: ready && !narrow })
  const [landedOnRoute] = useState(() => landed && parseRoute(window.location.pathname) !== null)
  const focused = focusedTab(layout)
  const focusedId = focused?.id ?? null
  const focusedPath = focused?.path ?? path
  const section = parseRoute(focusedPath)?.section
  const brand = useBrand()
  const pageTitle =
    section === 'conversations'
      ? t(SECTION_LABEL.conversations)
      : focused
        ? tabTitle(t, titles, focused.id, focusedPath)
        : section
          ? t(SECTION_LABEL[section])
          : ''
  useEffect(() => {
    const before = document.title
    return () => {
      document.title = before
    }
  }, [])
  useEffect(() => {
    if (ready) document.title = [pageTitle, workspace.name, brand.name].filter(Boolean).join(' – ')
  }, [ready, pageTitle, workspace.name, brand.name])
  const current = useRef<Layout>(layout)
  current.current = layout
  const seen = useRef<{ url: string | null; focus: string | null; ready: boolean }>({
    url: null,
    focus: null,
    ready: false,
  })

  useEffect(() => {
    setFocusedPlace(focusedId, (at) => {
      const found = findTabByPath(layout, at)
      return found && found.covered !== found.tabId ? found.covered : null
    })
    return () => setFocusedPlace(null)
  }, [focusedId, layout])

  useEffect(() => {
    if (narrow || !ready) return
    setBesideHandler((to, focusStays) => {
      const from = current.current.focus
      const at = besideAt(current.current, from, to, focusStays)
      if (!at) return navigate(to)
      const replaced = at.kind === 'split' ? null : at.replaces
      const ask =
        at.kind === 'split'
          ? beforeLeaving
          : replaced === null
            ? (go: () => void) => go()
            : (go: () => void) => askPlace(replaced, go)
      ask(() => {
        if (change((l) => openBeside(l, from, to, focusStays))) navigate(to)
      })
    })
    return () => setBesideHandler(null)
  }, [narrow, ready, change])

  useEffect(() => {
    if (narrow || !ready) return
    setTabHandler((to, pane, opened) => {
      const l = current.current
      const group = groupsOf(l).find((g) => g.group === (pane ?? l.focus))
      const tried = group ? openInTab(l, group.group, to) : null
      if (!group || !tried || tried.reason || tried.layout === l) return false
      askPlace(group.active, () => {
        if (change((x) => openInTab(x, group.group, to))) navigate(to)
        else opened?.()
      })
      return true
    })
    return () => setTabHandler(null)
  }, [narrow, ready, change])

  useEffect(() => {
    const s = seen.current
    if (s.ready !== ready) {
      s.ready = ready
      s.url = landedOnRoute ? null : path
    }
    if (path !== s.url) {
      s.url = path
      s.focus = focusedPath
      if (path === focusedPath || focusedId === null) return
      const found = findTabByPath(layout, path)
      change((l) => (found ? activate(l, found.tabId) : navigateTab(l, focusedId, path)))
      return
    }
    if (focusedPath !== s.focus) {
      s.focus = focusedPath
      if (focusedPath !== path) navigate(focusedPath, { replace: true })
    }
  }, [path, focusedPath, focusedId, ready, layout, change, landedOnRoute])

  const hasTabs = ready && layout.root !== null && tabCount(layout) > 1
  const hasPanes = ready && layout.root !== null && groupsOf(layout).length > 1
  const [taught, setTaught] = useState(false)
  const before = useRef<{ tabs: boolean; panes: boolean } | null>(null)
  const barKey = deskBarKey(me.user.id, workspace.id)
  useEffect(() => {
    if (ready) writeState(barKey, hasTabs ? '1' : null)
  }, [ready, hasTabs, barKey])
  useEffect(() => {
    if (!ready) return
    const was = before.current
    if (was && ((!was.tabs && hasTabs) || (!was.panes && hasPanes))) setTaught(true)
    before.current = { tabs: hasTabs, panes: hasPanes }
  }, [ready, hasTabs, hasPanes])

  const view = usePaneView(`${deskChoiceKey(me.user.id, workspace.id)}:view:${desk}`, layout, change, ready && !narrow)
  const opening = parseRoute(path)
  const loadingTitle =
    opening && !opening.item && TITLED_SECTIONS.includes(opening.section)
      ? t(SECTION_LABEL[opening.section])
      : undefined
  if (!ready) {
    return (
      <>
        {!narrow &&
          deskSlot &&
          readState(barKey) !== '1' &&
          createPortal(<DeskMenuPlaceholder main={desk === 0} />, deskSlot)}
        <Loading title={loadingTitle} />
      </>
    )
  }
  if (!layout.root) return null
  const switcher = { workspace: workspace.id, desk, name, copy, rename, choose }
  const pages = (
    <>
      <DeskPages
        groups={narrow ? [shownGroup(layout)] : groupsOf(layout)}
        visibleGroups={narrow ? [shownGroup(layout)] : groupsOf(view.visible)}
        me={me}
        workspace={workspace}
        desk={desk}
        focus={layout.focus}
        setTitle={setTitle}
        change={change}
        failed={failed}
        panels={panels}
        narrow={narrow}
      />
      <div ref={parking} hidden />
    </>
  )
  if (narrow) {
    return (
      <>
        <NarrowDesk
          layout={layout}
          me={me}
          workspace={workspace}
          titles={titles}
          change={change}
          barSlot={barSlot}
          switcher={switcher}
          desksOpen={desksOpen}
          onDesksClose={onDesksClose}
          panels={panels}
        />
        {pages}
      </>
    )
  }
  const grid = gridOf(view.visible)
  const closable = tabCount(layout) > 1
  const chrome = closable
  const home = `/w/${workspace.id}/home`
  const focusShownTab = () => requestAnimationFrame(() => document.querySelector<HTMLElement>(SELECTED_TAB)?.focus())
  const tabActions: TabActions = {
    newTab: () =>
      askPlace(focusedId ?? '', () => {
        change((l) => openTab(l, l.focus, home))
        focusShownTab()
      }),
    browser: () =>
      askPlace(focusedId ?? '', () => {
        change((l) => openInTab(l, l.focus, `/w/${workspace.id}/conversations/browser`))
        focusShownTab()
      }),
    split: (axis) => {
      change((l) => splitGroup(l, l.focus, home, axis))
      focusShownTab()
    },
  }
  const groups = groupsOf(layout)
  const multi = groups.length > 1
  const collapsed = view.collapsed
  const board = (
    <div
      ref={box}
      className="desk-grid"
      style={{
        gridTemplateColumns: grid.columns.map((n) => `minmax(min-content, ${n}fr)`).join(' '),
        gridTemplateRows: grid.rows.map((n) => `minmax(0, ${n}fr)`).join(' '),
      }}
    >
      {groups.map((group) => {
        const cell = grid.cells[group.group]
        const { column, row } = cell ?? { column: [1, 2], row: [1, 2] }
        return (
          <div
            key={group.group}
            className="desk-cell"
            hidden={!cell}
            data-after-x={column[0] > 1}
            data-after-y={row[0] > 1}
            style={{ gridColumn: `${column[0]} / ${column[1]}`, gridRow: `${row[0]} / ${row[1]}` }}
          >
            <Pane
              group={group}
              workspace={workspace}
              focused={layout.focus === group.group}
              multi={multi}
              controls={
                multi
                  ? { maximized: view.adjusted && !view.collapsed, act: (action) => view.act(group.group, action) }
                  : undefined
              }
              closable={closable}
              strip={chrome}
              titles={titles}
              change={change}
              moves={moves}
              panels={panels}
            />
          </div>
        )
      })}
      {!view.adjusted &&
        barsOf(layout).map((bar) => (
          <div
            key={`${replaced}/${bar.key}`}
            className="desk-resize-bar"
            data-axis={bar.axis}
            data-resize-key={bar.key}
            style={{ gridColumn: `${bar.column[0]} / ${bar.column[1]}`, gridRow: `${bar.row[0]} / ${bar.row[1]}` }}
          >
            <Resizer
              axis={bar.axis}
              sizes={bar.sizes}
              index={bar.index}
              container={box}
              extent={bar.extent}
              onResize={(sizes) => change((l) => resize(l, bar.path, sizes))}
              onFocusBar={() => {
                focusedBar.current = bar.key
              }}
              onBlurBar={() => {
                const key = bar.key
                queueMicrotask(() => {
                  if (focusedBar.current !== key) return
                  const active = document.activeElement
                  const host = active instanceof HTMLElement ? active.closest('[data-resize-key]') : null
                  if (host?.getAttribute('data-resize-key') === key) return
                  focusedBar.current = null
                })
              }}
            />
          </div>
        ))}
      {moves.live}
    </div>
  )
  return (
    <>
      <div className="desk-root">
        <DeskControls {...switcher} target={chrome ? barMenu : deskSlot} tabs={chrome ? undefined : tabActions} />
        {chrome && (
          <div className="desk-bar">
            <span ref={setBarMenu} className="desk-bar-menu" />
            {taught && <DeskTip user={me.user.id} onDismiss={(hadFocus) => hadFocus && focusShownTab()} />}
          </div>
        )}
        <div className="desk-work">
          {board}
          {collapsed && (
            <div className="desk-collapsed">
              <Button variant="ghost" icon="chevron-updown" onClick={() => view.act(collapsed.group, 'restore')}>
                {t('desk.expandPane', { title: tabTitle(t, titles, collapsed.active, shownTab(collapsed).path) })}
              </Button>
            </div>
          )}
        </div>
      </div>
      {pages}
    </>
  )
}

export function Desk({
  me,
  workspace,
  path,
  failed,
  narrow = false,
  barSlot = null,
  deskSlot = null,
  desksOpen = false,
  onDesksClose = () => {},
}: {
  me: Me
  workspace: Workspace
  path: string
  failed: ReactNode
  narrow?: boolean
  barSlot?: HTMLElement | null
  deskSlot?: HTMLElement | null
  desksOpen?: boolean
  onDesksClose?: () => void
}) {
  const key = deskChoiceKey(me.user.id, workspace.id)
  const [open, setOpen] = useState(() => ({ ...chosenDesk(key), landed: true }))
  const choose = useCallback(
    (id: number, landed = false) => {
      writeState(key, id === 0 ? null : String(id))
      setOpen({ id, landed, linked: false })
    },
    [key],
  )
  return (
    <DeskTerminals workspace={workspace.id} user={me.user.id} computers={me.computers === true} key={key}>
      <DeskView
        key={open.id}
        me={me}
        workspace={workspace}
        path={path}
        failed={failed}
        desk={open.id}
        landed={open.landed}
        linked={open.linked}
        choose={choose}
        narrow={narrow}
        barSlot={barSlot}
        deskSlot={deskSlot}
        desksOpen={desksOpen}
        onDesksClose={onDesksClose}
      />
    </DeskTerminals>
  )
}
