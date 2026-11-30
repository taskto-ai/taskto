import { type ReactNode, useCallback, useEffect, useRef, useState } from 'react'
import type { Me, Workspace } from '../api'
import { navigate, parseRoute, setFocusedPlace } from '../router'
import { Loading } from '../shell/SectionPage'
import { readState, writeState } from '../uiState'
import { DeskSwitcher } from './DeskSwitcher'
import { activate, findTabByPath, focusedTab, isGroup, type LayoutNode, navigateTab, tabCount } from './layout'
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

const deskChoiceKey = (user: number, workspace: number) => `taskto:desk:${user}:${workspace}`

const DESK_PARAM = 'desk'

function parseDesk(value: string | null): number {
  const id = value !== null && /^[1-9][0-9]{0,15}$/.test(value) ? Number(value) : 0
  return Number.isSafeInteger(id) ? id : 0
}

function chosenDesk(key: string): number {
  const params = new URLSearchParams(window.location.search)
  const linked = params.get(DESK_PARAM)
  if (linked === null) return parseDesk(readState(key))
  const id = parseDesk(linked)
  writeState(key, id === 0 ? null : String(id))
  params.delete(DESK_PARAM)
  const rest = params.toString()
  window.history.replaceState(
    window.history.state,
    '',
    `${window.location.pathname}${rest ? `?${rest}` : ''}${window.location.hash}`,
  )
  return id
}

export function Desk({
  me,
  workspace,
  path,
  failed,
}: {
  me: Me
  workspace: Workspace
  path: string
  failed: ReactNode
}) {
  const key = deskChoiceKey(me.user.id, workspace.id)
  const [open, setOpen] = useState(() => ({ id: chosenDesk(key), landed: true }))
  const choose = useCallback(
    (id: number, landed = false) => {
      writeState(key, id === 0 ? null : String(id))
      setOpen({ id, landed })
    },
    [key],
  )
  return (
    <DeskView
      key={open.id}
      me={me}
      workspace={workspace}
      path={path}
      failed={failed}
      desk={open.id}
      landed={open.landed}
      choose={choose}
    />
  )
}

function DeskView({
  me,
  workspace,
  path,
  failed,
  desk,
  landed,
  choose,
}: {
  me: Me
  workspace: Workspace
  path: string
  failed: ReactNode
  desk: number
  landed: boolean
  choose: (id: number, landed?: boolean) => void
}) {
  const { layout, ready, missing, name, change, copy, rename } = useDesk(workspace.id, path, desk)
  useEffect(() => {
    if (missing) choose(0, landed)
  }, [missing, choose, landed])
  const [titles, setTitles] = useState<Titles>({})
  const setTitle = useCallback(
    (tab: string, at: string, title: string) => setTitles((all) => ({ ...all, [tab]: { path: at, title } })),
    [],
  )
  const [landedOnRoute] = useState(() => landed && parseRoute(window.location.pathname) !== null)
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
    closable: tabCount(layout) > 1,
    titles,
    setTitle,
    change,
    failed,
  }
  return (
    <div className="desk-root">
      <div className="desk-bar">
        <DeskSwitcher workspace={workspace.id} desk={desk} name={name} copy={copy} rename={rename} choose={choose} />
      </div>
      <NodeView node={layout.root} ctx={ctx} />
    </div>
  )
}
