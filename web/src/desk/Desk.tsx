import { type ReactNode, useCallback, useEffect, useRef, useState } from 'react'
import type { Me, Workspace } from '../api'
import { navigate, parseRoute, setFocusedPlace } from '../router'
import { Loading } from '../shell/SectionPage'
import {
  activate,
  findTabByPath,
  focusedTab,
  groupsOf,
  isGroup,
  type LayoutNode,
  navigateTab,
  tabCount,
} from './layout'
import { NarrowDesk } from './NarrowDesk'
import { type ChangeFn, Pane, type Titles } from './Pane'
import { Split } from './Split'
import { useDesk } from './useDesk'
import './desk.css'

type Context = {
  me: Me
  workspace: Workspace
  focus: string
  multi: boolean
  closable: boolean
  titles: Titles
  setTitle: (tab: string, path: string, title: string) => void
  change: ChangeFn
  failed: ReactNode
}

function NodeView({ node, ctx, path = [] }: { node: LayoutNode; ctx: Context; path?: number[] }) {
  if (isGroup(node)) {
    return (
      <Pane
        group={node}
        me={ctx.me}
        workspace={ctx.workspace}
        focused={ctx.focus === node.group}
        multi={ctx.multi}
        closable={ctx.closable}
        titles={ctx.titles}
        setTitle={ctx.setTitle}
        change={ctx.change}
        failed={ctx.failed}
      />
    )
  }
  return (
    <Split
      node={node}
      path={path}
      change={ctx.change}
      renderChild={(child, i) => <NodeView node={child} ctx={ctx} path={[...path, i]} />}
    />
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
    multi: groupsOf(layout).length > 1,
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
