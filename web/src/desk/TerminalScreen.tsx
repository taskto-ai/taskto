import { FitAddon } from '@xterm/addon-fit'
import { WebglAddon } from '@xterm/addon-webgl'
import { Terminal } from '@xterm/xterm'
import { useEffect, useRef, useState } from 'react'
import { terminalSocket } from '../api'
import type { TerminalEvent } from '../api.gen'
import { useT } from '../i18n'
import { sameLogin } from '../session'
import { Button } from '../ui/Button'
import { useConfirm } from '../ui/ConfirmDialog'
import { IconButton } from '../ui/IconButton'
import '@xterm/xterm/css/xterm.css'

function theme(el: HTMLElement) {
  const { color, backgroundColor } = getComputedStyle(el)
  return { foreground: color, background: backgroundColor, cursor: color, cursorAccent: backgroundColor }
}

function mount(el: HTMLElement) {
  const term = new Terminal({
    theme: theme(el),
    fontFamily: getComputedStyle(el).fontFamily,
    fontSize: 14,
    cursorBlink: true,
    scrollback: 2000,
    minimumContrastRatio: 4.5,
  })
  const fit = new FitAddon()
  term.loadAddon(fit)
  term.open(el)
  try {
    const gl = new WebglAddon()
    gl.onContextLoss(() => gl.dispose())
    term.loadAddon(gl)
  } catch {}
  const repaint = () => {
    term.options.theme = theme(el)
  }
  const media = window.matchMedia('(prefers-color-scheme: dark)')
  media.addEventListener('change', repaint)
  const observer = new MutationObserver(repaint)
  observer.observe(document.documentElement, { attributes: true, attributeFilter: ['data-theme', 'data-brand'] })
  const resize = new ResizeObserver(() => fit.fit())
  resize.observe(el)
  fit.fit()
  term.attachCustomKeyEventHandler((event) => {
    const paste = event.ctrlKey && !event.altKey && !event.metaKey && event.key.toLowerCase() === 'v'
    return !paste || /mac|iphone|ipad|ipod/i.test(navigator.platform)
  })
  return {
    term,
    dispose: () => {
      media.removeEventListener('change', repaint)
      resize.disconnect()
      observer.disconnect()
      term.dispose()
    },
  }
}

export function inputPieces(data: string) {
  const parts: string[] = []
  for (let i = 0; i < data.length; ) {
    let end = Math.min(i + 8192, data.length)
    if (end < data.length && data.charCodeAt(end - 1) >= 0xd800 && data.charCodeAt(end - 1) <= 0xdbff) end--
    parts.push(data.slice(i, end))
    i = end
  }
  return parts
}

type State = 'connecting' | 'ready' | 'offline' | 'ended' | 'limit' | 'unavailable' | 'gone'
const messages = {
  connecting: 'desk.terminalConnecting',
  offline: 'desk.terminalOffline',
  ended: 'desk.terminalEnded',
  limit: 'desk.terminalLimit',
  unavailable: 'desk.terminalUnavailable',
  gone: 'desk.terminalGone',
} as const

export default function TerminalScreen({
  workspace,
  initial,
  onDetach,
  onReady,
}: {
  workspace: number
  initial: string
  onDetach: () => void
  onReady: () => void
}) {
  const t = useT()
  const host = useRef<HTMLDivElement>(null)
  const [dialog, confirm] = useConfirm()
  const [state, setState] = useState<State>('connecting')
  const [id, setID] = useState(initial)
  const [gap, setGap] = useState(false)
  const reconnect = useRef<() => void>(() => {})
  const close = useRef<() => void>(() => {})
  useEffect(() => {
    if (!host.current) return
    const { term, dispose } = mount(host.current)
    const mine = sameLogin()
    let current = initial
    let cursor = 0
    let socket: WebSocket | undefined
    let live = false
    let pending = 0
    const send = (body: object) => {
      if (mine() && socket?.readyState === WebSocket.OPEN) socket.send(JSON.stringify(body))
    }
    const dims = () => ({ cols: Math.min(1000, term.cols), rows: Math.min(1000, term.rows) })
    term.onResize(() => {
      if (live) send({ op: 'resize', ...dims() })
    })
    term.onData((data) => {
      if (!live) return
      for (const piece of inputPieces(data)) send({ op: 'input', data: piece })
    })
    const connect = () => {
      if (!mine()) return
      const ws = terminalSocket(workspace)
      socket = ws
      live = false
      setState('connecting')
      ws.onopen = () => {
        if (socket === ws) send({ op: current ? 'attach' : 'open', id: current, after: cursor, ...dims() })
      }
      ws.onmessage = ({ data }) => {
        if (socket !== ws || !mine()) return
        const event: TerminalEvent = JSON.parse(data)
        if (event.type === 'ready' && event.id) {
          live = true
          current = event.id
          setID(current)
          setState('ready')
          send({ op: 'resize', ...dims() })
          term.focus()
          onReady()
        } else if (event.type === 'output' && live && event.data) {
          const start = event.start ?? 0
          if (start !== cursor) {
            term.reset()
            setGap(true)
          }
          const bytes = Uint8Array.from(atob(event.data), (ch) => ch.charCodeAt(0))
          if (pending + bytes.length > 1024 * 1024) {
            ws.close()
            return
          }
          pending += bytes.length
          term.write(bytes, () => {
            pending -= bytes.length
          })
          cursor = start + bytes.length
        } else if (
          event.type === 'gone' ||
          event.type === 'limit' ||
          event.type === 'unavailable' ||
          event.type === 'ended'
        ) {
          socket = undefined
          live = false
          setState(event.type)
          ws.close()
          onReady()
        }
      }
      ws.onclose = () => {
        if (socket !== ws || !mine()) return
        live = false
        setState(current ? 'offline' : 'unavailable')
      }
    }
    reconnect.current = connect
    close.current = () => send({ op: 'close' })
    connect()
    return () => {
      const ws = socket
      socket = undefined
      ws?.close()
      dispose()
    }
  }, [workspace, initial, onReady])

  const end = async () => {
    if (
      await confirm({
        title: t('desk.endTerminal'),
        body: t('desk.endTerminalWarning'),
        confirmLabel: t('desk.endTerminal'),
        tone: 'danger',
      })
    ) {
      close.current()
      onDetach()
    }
  }
  return (
    <section className="desk-terminal" aria-label={t('desk.terminal')}>
      <div className="desk-terminal-bar">
        <span className="desk-terminal-name">
          {id ? t('desk.terminalName', { id: id.slice(0, 6) }) : t('desk.terminal')}
        </span>
        <span role="status">
          {state !== 'ready' ? t(messages[state]) : gap ? t('desk.terminalGap') : t('desk.terminalTemporary')}
        </span>
        {state === 'offline' && (
          <Button size="sm" onClick={() => reconnect.current()}>
            {t('desk.reconnectTerminal')}
          </Button>
        )}
        {state === 'ready' && (
          <IconButton size="sm" label={t('desk.endTerminal')} icon="trash" onClick={() => void end()} />
        )}
        <IconButton size="sm" label={t('desk.hideTerminal')} icon="close" onClick={onDetach} />
      </div>
      <div className="desk-terminal-host" dir="ltr" ref={host} />
      {dialog}
    </section>
  )
}
