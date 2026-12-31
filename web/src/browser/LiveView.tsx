import { useEffect, useRef, useState } from 'react'
import { useT } from '../i18n'
import { Button } from '../ui/Button'
import { Spinner } from '../ui/Spinner'
import { type LiveControl, liveControl } from './control'
import { loadRFB, openLive, type RFB, type RFBConstructor } from './novnc'

type State = 'loading' | 'connecting' | 'connected' | 'closed' | 'failed'

const LABEL = {
  loading: 'browser.live.loading',
  connecting: 'browser.live.connecting',
  connected: null,
  closed: 'browser.live.closed',
  failed: 'browser.live.failed',
} as const satisfies Record<State, string | null>

export type ControlState = 'none' | 'asking' | 'held'

const INPUTS = ['keydown', 'pointerdown', 'pointermove', 'wheel'] as const

const STAY = { preventScroll: true } as const

function focusIsFree(screen: HTMLElement, button = false): boolean {
  const active = document.activeElement
  if (!active || active === document.body || screen.contains(active)) return true
  return button && active instanceof HTMLButtonElement
}

type LiveProps = {
  interactive: boolean
  onControl?: (state: ControlState) => void
  onIdle?: () => void
  load?: () => Promise<RFBConstructor>
  onClosed?: () => void
}

export function LiveView(props: LiveProps) {
  const [attempt, setAttempt] = useState(0)
  return <LiveSession key={attempt} {...props} onReconnect={() => setAttempt((n) => n + 1)} />
}

function LiveSession({
  interactive,
  load = loadRFB,
  onClosed,
  onControl,
  onIdle,
  onReconnect,
}: LiveProps & { onReconnect: () => void }) {
  const t = useT()
  const screen = useRef<HTMLDivElement>(null)
  const rfb = useRef<RFB | null>(null)
  const control = useRef<LiveControl | null>(null)
  const [state, setState] = useState<State>('loading')
  const [held, setHeld] = useState(false)
  const told = useRef({ onClosed, onControl, onIdle })
  told.current = { onClosed, onControl, onIdle }

  useEffect(() => {
    let gone = false
    load().then(
      (RFBClient) => {
        const el = screen.current
        if (gone || !el) return
        setState('connecting')
        const socket = openLive()
        control.current = liveControl(socket, {
          onTaken: () => setHeld(true),
          onIdle: () => {
            client.viewOnly = true
            control.current?.release()
            setHeld(false)
            told.current.onIdle?.()
          },
        })
        const client = new RFBClient(el, socket)
        client.viewOnly = true
        client.focusOnClick = false
        client.scaleViewport = true
        client.resizeSession = false
        client.background = 'transparent'
        client.addEventListener('connect', () => setState('connected'))
        client.addEventListener('disconnect', () => {
          if (gone) return
          setState('closed')
          setHeld(false)
          told.current.onClosed?.()
        })
        rfb.current = client
      },
      () => {
        if (!gone) setState('failed')
      },
    )
    return () => {
      gone = true
      rfb.current?.disconnect()
      rfb.current = null
      control.current = null
      told.current.onControl?.('none')
    }
  }, [load])

  useEffect(() => {
    const el = screen.current
    if (!interactive || !el) return
    if (focusIsFree(el, true)) el.focus(STAY)
    const stay = (event: KeyboardEvent) => {
      if (event.target === el && event.key === ' ') event.preventDefault()
    }
    el.addEventListener('keydown', stay)
    return () => el.removeEventListener('keydown', stay)
  }, [interactive])

  const asking = interactive && state === 'connected'
  useEffect(() => {
    if (!asking) return
    control.current?.take()
    return () => {
      if (rfb.current) rfb.current.viewOnly = true
      control.current?.release()
      setHeld(false)
    }
  }, [asking])

  const inControl = asking && held
  useEffect(() => {
    const client = rfb.current
    const el = screen.current
    if (!inControl || !client || !el) return
    client.viewOnly = false
    client.focusOnClick = true
    if (focusIsFree(el)) client.focus(STAY)
    const input = () => control.current?.input()
    for (const name of INPUTS) el.addEventListener(name, input, { capture: true, passive: true })
    return () => {
      client.viewOnly = true
      client.focusOnClick = false
      for (const name of INPUTS) el.removeEventListener(name, input, { capture: true })
    }
  }, [inControl])

  const controlState: ControlState = inControl ? 'held' : asking ? 'asking' : 'none'
  useEffect(() => told.current.onControl?.(controlState), [controlState])

  const label = LABEL[state]
  return (
    <div className="ui-browser-live" data-interactive={inControl || undefined}>
      {label && (
        <p className="ui-browser-note" role="status">
          {(state === 'loading' || state === 'connecting') && (
            <>
              <Spinner size="sm" />{' '}
            </>
          )}
          {t(label)}{' '}
          {(state === 'closed' || state === 'failed') && (
            <Button size="sm" onClick={onReconnect}>
              {t('browser.live.reconnect')}
            </Button>
          )}
        </p>
      )}
      <div
        ref={screen}
        className="ui-browser-screen"
        role="img"
        tabIndex={-1}
        aria-label={inControl ? t('browser.live.yours') : t('browser.live.watching')}
      />
    </div>
  )
}
