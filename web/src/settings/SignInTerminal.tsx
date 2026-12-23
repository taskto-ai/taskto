import { type FormEvent, lazy, Suspense, useEffect, useId, useRef, useState } from 'react'
import { ApiError, type ComputerNode, computerTerminalsPath, errorText, forAccount, type OpenedTerminal } from '../api'
import { blockedBy, deskShell, HOME, readTerminals, SIGN_IN } from '../desk/computerTerminals'
import { deskApi, failure } from '../desk/deskApi'
import { TerminalBlocked } from '../desk/TerminalBlocked'
import { useT } from '../i18n'
import { useLoad } from '../load'
import { useMounted } from '../mounted'
import { onSessionChange, sameLogin, sessionUser } from '../session'
import { Button } from '../ui/Button'
import { Notice } from '../ui/Notice'
import { useReauth } from './useReauth'
import '../desk/terminal.css'

const Screen = lazy(() => import('../desk/TerminalScreen'))

type Props = {
  account: string
  node: ComputerNode
  workspace?: number
  onOpening: () => void
  onOver: () => void
}

export function SignInTerminal(props: Props) {
  const user = sessionUser()
  return user === null ? null : <Offer {...props} user={user} />
}

function Offer({ account, node, workspace, onOpening, onOver, user }: Props & { user: number }) {
  const t = useT()
  const panel = useId()
  const mounted = useMounted()
  const reauth = useReauth()
  const toggle = useRef<HTMLButtonElement>(null)
  const inflight = useRef(false)
  const told = useRef('')
  const ending = useRef(false)
  const [shown, setShown] = useState(false)
  const [running, setRunning] = useState<string>()
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<string | null>(null)
  const state = useLoad(() => readTerminals(node.id, user), [node.id, user])
  const why = state.data ? blockedBy(state.data) : null
  const needed = state.data?.password_needed === true
  const ready = state.data !== undefined && (!needed || reauth.ready)

  const forget = useRef(() => {})
  forget.current = () => {
    reauth.clear()
    setRunning(undefined)
    setError(null)
    setShown(false)
    state.reload()
  }
  useEffect(() => {
    if (!shown) return
    const mine = sameLogin()
    const check = () => {
      if (!mine()) forget.current()
    }
    window.addEventListener('storage', check)
    const stop = onSessionChange(check)
    return () => {
      window.removeEventListener('storage', check)
      stop()
    }
  }, [shown])

  if (!shown && (!state.data || why === 'server' || why === 'unsupported')) return null

  const show = () => {
    const open = state.data?.terminals.find((x) => x.kind === SIGN_IN && x.account === account && x.attachable)
    setRunning(open?.id)
    setError(null)
    setShown(true)
  }
  const hide = () => {
    forget.current()
    toggle.current?.focus()
  }
  const over = (id: string) => {
    if (told.current === id) return
    told.current = id
    onOver()
  }
  const start = async (e: FormEvent) => {
    e.preventDefault()
    if (inflight.current || !ready) return
    inflight.current = true
    setBusy(true)
    setError(null)
    onOpening()
    const { password, code } = reauth.take()
    const proof = needed ? { password, ...(code ? { code } : {}) } : {}
    try {
      const { id } = await deskApi<OpenedTerminal>(computerTerminalsPath(node.id), {
        method: 'POST',
        headers: forAccount(user),
        body: { kind: SIGN_IN, account, cols: 80, rows: 24, ...proof },
      })
      if (mounted.current) setRunning(id)
    } catch (e) {
      if (!mounted.current) return
      const unable = e instanceof ApiError && e.code === 'reauth_unavailable'
      setError(unable ? t('desk.computerTerminal.noPassword') : failure(e, true, errorText))
      state.reload()
    } finally {
      inflight.current = false
      if (mounted.current) setBusy(false)
    }
  }

  const screen = (id: string) => {
    const shell = deskShell(t, { node, id, folder: HOME, account }, user)
    const end = async () => {
      ending.current = true
      try {
        await shell.end()
      } finally {
        ending.current = false
      }
      over(id)
    }
    return (
      <div className="settings-cli-terminal">
        <Suspense fallback={<div role="status">{t('desk.terminalConnecting')}</div>}>
          <Screen
            key={id}
            workspace={workspace ?? 0}
            initial={id}
            shell={{ ...shell, end }}
            onDetach={hide}
            onReady={state.reload}
            onOver={() => {
              if (!ending.current) over(id)
            }}
          />
        </Suspense>
      </div>
    )
  }

  return (
    <>
      <p className="settings-text">{t('settings.cliAccounts.onComputer.away', { name: node.name })}</p>
      <div>
        <Button
          ref={toggle}
          icon="terminal"
          aria-expanded={shown}
          aria-controls={shown ? panel : undefined}
          disabled={busy}
          onClick={shown ? hide : show}
        >
          {t('settings.cliAccounts.onComputer.terminal')}
        </Button>
      </div>
      {shown && (
        <div id={panel}>
          {running !== undefined ? (
            screen(running)
          ) : (
            <form className="desk-terminal-form" onSubmit={(e) => void start(e)}>
              {state.error && <Notice tone="danger">{state.error}</Notice>}
              {why && (
                <TerminalBlocked
                  why={why}
                  node={node}
                  settings={workspace === undefined ? undefined : { workspace, onOpen: () => {} }}
                  busy={state.loading === true}
                  onAgain={state.reload}
                />
              )}
              {state.data && !why && (
                <>
                  <p>{t('desk.computerTerminal.kept')}</p>
                  {needed && (
                    <>
                      <p>{t('desk.computerTerminal.password')}</p>
                      {reauth.fields}
                    </>
                  )}
                  <div>
                    <Button type="submit" variant="primary" loading={busy} disabled={!ready}>
                      {t('settings.cliAccounts.onComputer.start')}
                    </Button>
                  </div>
                </>
              )}
              {error && <Notice tone="danger">{error}</Notice>}
            </form>
          )}
        </div>
      )}
    </>
  )
}
