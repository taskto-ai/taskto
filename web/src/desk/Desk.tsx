import { type ReactNode, useCallback, useEffect, useRef, useState } from 'react'
import type { Me, Workspace } from '../api'
import { askPlace, beforeLeaving, navigate, parseRoute, setFocusedPlace } from '../router'
import { Loading } from '../shell/SectionPage'
import {
  activate,
  besideAt,
  findTabByPath,
  focusedTab,
  isGroup,
  type Layout,
  type LayoutNode,
  navigateTab,
  openBeside,
  tabCount,
} from './layout'
import { NarrowDesk } from './NarrowDesk'
import { setBesideHandler } from './open'
import { type ChangeFn, Pane, type Titles } from './Pane'
import { useDesk } from './useDesk'
import './desk.css'

type Context = {
  me: Me
  workspace: Workspace
  focus: string
  closable: boolean
  titles: Titles
  setTitle: (tab: string, path: string, title: string) => void
  change: ChangeFn
  failed: ReactNode
}

const keyOf = (n: LayoutNode): string => (isGroup(n) ? n.group : keyOf(n.children[0]))

function NodeView({ node, ctx }: { node: LayoutNode; ctx: Context }) {
  if (isGroup(node)) {
    return (
      <Pane
        group={node}
        me={ctx.me}
        workspace={ctx.workspace}
        focused={ctx.focus === node.group}
        closable={ctx.closable}
        titles={ctx.titles}
        setTitle={ctx.setTitle}
        change={ctx.change}
        failed={ctx.failed}
      />
    )
  }
  return (
    <div className="desk-split" data-axis={node.split}>
      {node.children.map((child, i) => (
        <div key={keyOf(child)} className="desk-cell" style={{ flexGrow: node.sizes[i] }}>
          <NodeView node={child} ctx={ctx} />
        </div>
      ))}
    </div>
  )
}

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
  const { layout, ready, change } = useDesk(workspace.id, path)
  const [titles, setTitles] = useState<Titles>({})
  const setTitle = useCallback(
    (tab: string, at: string, title: string) => setTitles((all) => ({ ...all, [tab]: { path: at, title } })),
    [],
  )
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
  const ctx: Context = {
    me,
    workspace,
    focus: layout.focus,
    closable: tabCount(layout) > 1,
    titles,
    setTitle,
    change,
    failed,
  }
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
  return <NodeView node={layout.root} ctx={ctx} />
}
