import { useEffect, useRef } from 'react'
import type { Me, Workspace } from '../api'
import type { EventSourceFactory } from '../conversations/useConversationStream'
import { useT } from '../i18n'
import { paletteActions } from '../palette/actions'
import { isRoutePath } from '../routePath'
import { type Section, useOpenInTab } from '../router'
import { onSessionChange, sameSession } from '../session'
import type { Theme } from '../theme'
import { toast } from '../ui/Toast'

export const RECONNECT_MS = 3000
export const RECONNECT_MAX_MS = 60_000

export const AGENT_COMMANDS: readonly string[] = [
  'newConversation',
  'buildApp',
  'browseTemplates',
  'themeLight',
  'themeDark',
  'themeSystem',
]

const defaultFactory: EventSourceFactory = (url) => new EventSource(url)

export const appWindowsUrl = (workspace: number) => `/api/workspaces/${workspace}/app-windows/live`

export type AppWindowsOptions = {
  me: Me
  workspace: Workspace
  section: Section
  setTheme: (theme: Theme) => void
  factory?: EventSourceFactory
}

export function useAppWindows({ me, workspace, section, setTheme, factory = defaultFactory }: AppWindowsOptions) {
  const t = useT()
  const openInTab = useOpenInTab()
  const latest = useRef({ me, workspace, section, setTheme, factory, t, openInTab })
  latest.current = { me, workspace, section, setTheme, factory, t, openInTab }
  const id = workspace.id
  const off = workspace.suspended === true

  useEffect(() => {
    if (off || (latest.current.factory === defaultFactory && typeof EventSource === 'undefined')) return
    const same = sameSession()
    let source: ReturnType<EventSourceFactory> | null = null
    let retry: ReturnType<typeof setTimeout> | undefined
    let refusals = 0
    let stopped = false

    const open = (path: unknown) => {
      if (typeof path !== 'string' || !isRoutePath(path, id)) return
      latest.current.openInTab(path)
      toast(latest.current.t('desk.agentOpened'))
    }

    const run = (command: unknown) => {
      if (typeof command !== 'string' || !AGENT_COMMANDS.includes(command)) return
      const now = latest.current
      const action = paletteActions(now.me, now.workspace, now.section).find((a) => a.id === command)
      if (!action) return
      const name = now.t(action.label, action.params)
      Promise.resolve()
        .then(() =>
          action.run({
            workspace: id,
            section: now.section,
            open: now.openInTab,
            close: () => {},
            setTheme: now.setTheme,
          }),
        )
        .then(
          () => toast(latest.current.t('desk.agentRan', { command: name })),
          () => toast({ tone: 'danger', message: latest.current.t('desk.agentFailed', { command: name }) }),
        )
    }

    const close = () => {
      clearTimeout(retry)
      source?.close()
      source = null
    }

    const connect = () => {
      if (stopped || source || document.visibilityState !== 'visible') return
      const es = latest.current.factory(appWindowsUrl(id))
      source = es
      es.onmessage = (ev) => {
        if (es !== source || !same()) return
        let event: { type?: unknown; data?: { path?: unknown; id?: unknown } }
        try {
          event = JSON.parse(ev.data)
        } catch {
          return
        }
        refusals = 0
        if (event.type === 'open') open(event.data?.path)
        if (event.type === 'command') run(event.data?.id)
        if (event.type === 'resync') {
          close()
          retry = setTimeout(connect, RECONNECT_MS)
        }
      }
      es.onerror = () => {
        if (es !== source || es.readyState !== 2) return
        close()
        retry = setTimeout(connect, Math.min(RECONNECT_MS * 2 ** refusals, RECONNECT_MAX_MS))
        refusals++
      }
    }

    const visibility = () => {
      if (document.visibilityState === 'visible') connect()
      else close()
    }
    const unwatch = onSessionChange(() => {
      if (!same()) {
        stopped = true
        close()
      }
    })
    document.addEventListener('visibilitychange', visibility)
    connect()
    return () => {
      stopped = true
      unwatch()
      document.removeEventListener('visibilitychange', visibility)
      close()
    }
  }, [id, off])
}

export function AppWindows(options: AppWindowsOptions) {
  useAppWindows(options)
  return null
}
