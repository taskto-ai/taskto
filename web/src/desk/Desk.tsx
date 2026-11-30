import { type ReactNode, useCallback, useEffect, useRef, useState } from 'react'
import type { Me, Workspace } from '../api'
import { askPlace, beforeLeaving, navigate, parseRoute, setFocusedPlace } from '../router'
import { Loading } from '../shell/SectionPage'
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
  resize,
  tabCount,
} from './layout'
import { useDeskMoves } from './moves'
import { NarrowDesk } from './NarrowDesk'
import { setBesideHandler } from './open'
import { Pane, type Titles } from './Pane'
import { Resizer } from './Resizer'
import { useDesk } from './useDesk'
import './desk.css'

export function Desk({
  me,
  workspace,
  path,
  failed,
  narrow = false,
  barSlot = null,
}: {
  me: Me
  workspace: Workspace
  path: string
  failed: ReactNode
  narrow?: boolean
  barSlot?: HTMLElement | null
}) {
  const { layout, ready, replaced, change } = useDesk(workspace.id, path)
  const box = useRef<HTMLDivElement>(null)
  const [titles, setTitles] = useState<Titles>({})
  const setTitle = useCallback(
    (tab: string, at: string, title: string) => setTitles((all) => ({ ...all, [tab]: { path: at, title } })),
    [],
  )
  const moves = useDeskMoves({ layout, change, titles, enabled: ready && !narrow })
  const [landedOnRoute] = useState(() => parseRoute(window.location.pathname) !== null)
  const focused = focusedTab(layout)
  const focusedId = focused?.id ?? null
  const focusedPath = focused?.path ?? path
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

  if (!ready) return <Loading />
  if (!layout.root) return null
  if (narrow) {
    return (
      <NarrowDesk
        layout={layout}
        me={me}
        workspace={workspace}
        titles={titles}
        setTitle={setTitle}
        change={change}
        failed={failed}
        barSlot={barSlot}
      />
    )
  }
  const grid = gridOf(layout)
  const closable = tabCount(layout) > 1
  const groups = groupsOf(layout)
  const multi = groups.length > 1
  return (
    <div
      ref={box}
      className="desk-grid"
      style={{
        gridTemplateColumns: grid.columns.map((n) => `minmax(min-content, ${n}fr)`).join(' '),
        gridTemplateRows: grid.rows.map((n) => `minmax(0, ${n}fr)`).join(' '),
      }}
    >
      {groups.map((group) => {
        const { column, row } = grid.cells[group.group]
        return (
          <div
            key={group.group}
            className="desk-cell"
            data-after-x={column[0] > 1}
            data-after-y={row[0] > 1}
            style={{ gridColumn: `${column[0]} / ${column[1]}`, gridRow: `${row[0]} / ${row[1]}` }}
          >
            <Pane
              group={group}
              me={me}
              workspace={workspace}
              focused={layout.focus === group.group}
              multi={multi}
              closable={closable}
              titles={titles}
              setTitle={setTitle}
              change={change}
              moves={moves}
              failed={failed}
            />
          </div>
        )
      })}
      {barsOf(layout).map((bar) => (
        <div
          key={`${replaced}/${bar.key}`}
          className="desk-bar"
          data-axis={bar.axis}
          style={{ gridColumn: `${bar.column[0]} / ${bar.column[1]}`, gridRow: `${bar.row[0]} / ${bar.row[1]}` }}
        >
          <Resizer
            axis={bar.axis}
            sizes={bar.sizes}
            index={bar.index}
            container={box}
            extent={bar.extent}
            onResize={(sizes) => change((l) => resize(l, bar.path, sizes))}
          />
        </div>
      ))}
      {moves.live}
    </div>
  )
}
