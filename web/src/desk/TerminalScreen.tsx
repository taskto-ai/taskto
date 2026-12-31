import { FitAddon } from '@xterm/addon-fit'
import { WebglAddon } from '@xterm/addon-webgl'
import { Terminal } from '@xterm/xterm'
import { type PointerEvent, useEffect, useId, useRef, useState } from 'react'
import { errorText, liveSocket, terminalSocket } from '../api'
import type { DeskTerminalEvent, TerminalEvent } from '../api.gen'
import { useT } from '../i18n'
import { useMounted } from '../mounted'
import { sameLogin } from '../session'
import { Button } from '../ui/Button'
import { useConfirm } from '../ui/ConfirmDialog'
import { IconButton } from '../ui/IconButton'
import { Spinner } from '../ui/Spinner'
import { readState, writeState } from '../uiState'
import { failure } from './deskApi'
import '@xterm/xterm/css/xterm.css'

const READ_ALOUD = 'taskto:terminal-read-aloud'

export type DeskShell = {
  id: string
  live: string
  name: string
  about: string
  end: () => Promise<void>
  endWarning: string
  detached: string
  gone: string
  endings: Partial<Record<string, string>>
}

function theme(el: HTMLElement) {
  const { color, backgroundColor } = getComputedStyle(el)
  return { foreground: color, background: backgroundColor, cursor: color, cursorAccent: backgroundColor }
}

function mount(el: HTMLElement, leave: () => void) {
  const term = new Terminal({
    theme: theme(el),
    fontFamily: getComputedStyle(el).fontFamily,
    fontSize: 14,
    cursorBlink: true,
    scrollback: 2000,
    minimumContrastRatio: 4.5,
    screenReaderMode: readState(READ_ALOUD) !== null,
    linkHandler: { activate: () => {} },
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
    if (event.ctrlKey && event.shiftKey && event.key === 'Enter') {
      event.preventDefault()
      if (event.type === 'keydown') leave()
      return false
    }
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

const KEYS = [
  { label: 'Esc', data: '\x1b' },
  { label: 'Tab', data: '\t' },
  { label: 'Ctrl+C', data: '\x03' },
] as const
const ARROWS = [
  { label: 'desk.keyLeft', icon: 'chevron-start', letter: 'D' },
  { label: 'desk.keyUp', icon: 'up', letter: 'A' },
  { label: 'desk.keyDown', icon: 'down', letter: 'B' },
  { label: 'desk.keyRight', icon: 'chevron-end', letter: 'C' },
] as const
const keepFocus = (event: PointerEvent) => event.preventDefault()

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
  shell,
  onDetach,
  onReady,
  onOver,
}: {
  workspace: number
  initial: string
  shell?: DeskShell
  onDetach: () => void
  onReady: () => void
  onOver?: () => void
}) {
  const t = useT()
  const helpId = useId()
  const host = useRef<HTMLDivElement>(null)
  const terminal = useRef<Terminal>(null)
  const hideButton = useRef<HTMLButtonElement>(null)
  const [dialog, confirm] = useConfirm()
  const [state, setState] = useState<State>('connecting')
  const [id, setID] = useState(initial)
  const [gap, setGap] = useState(false)
  const [reason, setReason] = useState<string>()
  const [aloud, setAloud] = useState(() => readState(READ_ALOUD) !== null)
  const [ending, setEnding] = useState(false)
  const [problem, setProblem] = useState<string | null>(null)
  const mounted = useMounted()
  const live = shell?.live
  const over = useRef(onOver)
  over.current = onOver
  const reconnect = useRef<() => void>(() => {})
  const close = useRef<() => void>(() => {})
  useEffect(() => {
    if (!host.current) return
    const { term, dispose } = mount(host.current, () => hideButton.current?.focus())
    terminal.current = term
    const mine = sameLogin()
    let current = initial
    let cursor = 0
    let socket: WebSocket | undefined
    let attached = false
    let pending = 0
    const send = (body: object) => {
      if (mine() && socket?.readyState === WebSocket.OPEN) socket.send(JSON.stringify(body))
    }
    const dims = () => ({ cols: Math.min(1000, term.cols), rows: Math.min(1000, term.rows) })
    term.onResize(() => {
      if (attached) send({ op: 'resize', ...dims() })
    })
    term.onData((data) => {
      if (!attached) return
      for (const piece of inputPieces(data)) send({ op: 'input', data: piece })
    })
    const connect = () => {
      if (!mine()) return
      const ws = live === undefined ? terminalSocket(workspace) : liveSocket(live)
      socket = ws
      attached = false
      setState('connecting')
      ws.onopen = () => {
        if (socket !== ws) return
        if (live === undefined) send({ op: current ? 'attach' : 'open', id: current, after: cursor, ...dims() })
        else send({ op: 'attach', after: cursor, ...dims() })
      }
      ws.onmessage = ({ data }) => {
        if (socket !== ws || !mine()) return
        const event: TerminalEvent & DeskTerminalEvent = JSON.parse(data)
        if (event.type === 'ready' && event.id) {
          attached = true
          current = event.id
          setID(current)
          setState('ready')
          send({ op: 'resize', ...dims() })
          term.focus()
          onReady()
        } else if (event.type === 'output' && attached && event.data) {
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
          attached = false
          setReason(event.reason)
          setState(event.type)
          ws.close()
          onReady()
          if (event.type === 'ended' || event.type === 'gone') over.current?.()
        }
      }
      ws.onclose = () => {
        if (socket !== ws || !mine()) return
        attached = false
        setState(current ? 'offline' : 'unavailable')
      }
    }
    reconnect.current = connect
    close.current = () => send({ op: 'close' })
    connect()
    return () => {
      const ws = socket
      socket = undefined
      terminal.current = null
      ws?.close()
      dispose()
    }
  }, [workspace, initial, live, onReady])

  useEffect(() => {
    if (terminal.current) terminal.current.options.screenReaderMode = aloud
    writeState(READ_ALOUD, aloud ? 'on' : null)
  }, [aloud])
  useEffect(() => {
    Object.assign(Terminal.strings, { promptLabel: t('desk.terminal'), tooMuchOutput: t('desk.terminalTooMuch') })
    const textarea = terminal.current?.textarea
    textarea?.setAttribute('aria-label', shell?.name ?? t('desk.terminal'))
    textarea?.setAttribute('aria-describedby', helpId)
  }, [t, shell?.name, helpId])

  const status = () => {
    if (state === 'ready') return gap ? t('desk.terminalGap') : shell ? '' : t('desk.terminalTemporary')
    if (state === 'offline' && shell) return shell.detached
    if (state === 'gone' && shell) return shell.gone
    const ending = state === 'ended' && reason && Object.hasOwn(shell?.endings ?? {}, reason)
    return (ending && shell?.endings[reason]) || t(messages[state])
  }

  const end = async () => {
    if (
      await confirm({
        title: t('desk.endTerminal'),
        body: shell?.endWarning ?? t('desk.endTerminalWarning'),
        confirmLabel: t('desk.endTerminal'),
        tone: 'danger',
      })
    )
      await finish()
  }
  const finish = async () => {
    if (!shell) {
      close.current()
      onDetach()
      return
    }
    setEnding(true)
    setProblem(null)
    try {
      await shell.end()
      if (mounted.current) onDetach()
    } catch (e) {
      setProblem(failure(e, true, errorText))
    } finally {
      setEnding(false)
    }
  }
  return (
    <section className="desk-terminal" aria-label={shell?.name ?? t('desk.terminal')}>
      <div className="desk-terminal-bar">
        <div className="desk-terminal-title">
          <span className="desk-terminal-name">
            {shell?.name ?? (id ? t('desk.terminalName', { id: id.slice(0, 6) }) : t('desk.terminal'))}
          </span>
          <span role="status">
            {state === 'connecting' && (
              <>
                <Spinner size="sm" />{' '}
              </>
            )}
            {status()}
          </span>
          {problem && (
            <span role="alert" className="desk-terminal-problem">
              {problem}
            </span>
          )}
        </div>
        {state === 'offline' && (
          <Button size="sm" onClick={() => reconnect.current()}>
            {t('desk.reconnectTerminal')}
          </Button>
        )}
        <IconButton
          size="sm"
          label={t('desk.terminalScreenReader')}
          icon="conversations"
          aria-pressed={aloud}
          onClick={() => setAloud((on) => !on)}
        />
        {(state === 'ready' || (shell && state === 'offline')) && (
          <IconButton
            size="sm"
            label={t('desk.endTerminal')}
            icon="trash"
            disabled={ending}
            onClick={() => void end()}
          />
        )}
        <IconButton ref={hideButton} size="sm" label={t('desk.hideTerminal')} icon="close" onClick={onDetach} />
      </div>
      <p className="desk-terminal-about" id={helpId}>
        {shell && <span>{shell.about}</span>} <span className="desk-terminal-leave">{t('desk.leaveTerminal')}</span>
      </p>
      <div className="desk-terminal-host" dir="ltr" ref={host} />
      {state === 'ready' && (
        <fieldset className="desk-terminal-keys" aria-label={t('desk.terminalKeys')} dir="ltr">
          {KEYS.map(({ label, data }) => (
            <Button key={label} size="sm" onPointerDown={keepFocus} onClick={() => terminal.current?.input(data)}>
              {label}
            </Button>
          ))}
          {ARROWS.map(({ label, icon, letter }) => (
            <IconButton
              key={label}
              size="sm"
              icon={icon}
              label={t(label)}
              onPointerDown={keepFocus}
              onClick={() => {
                const term = terminal.current
                term?.input(`\x1b${term.modes.applicationCursorKeysMode ? 'O' : '['}${letter}`)
              }}
            />
          ))}
        </fieldset>
      )}
      {dialog}
    </section>
  )
}
