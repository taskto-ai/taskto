import { useEffect, useRef, useState } from 'react'
import { ApiError, api, type ServerRestartStarted, type ServerSettings, serverSettingsPath } from '../api'
import { useFormat, useT } from '../i18n'
import { useMounted } from '../mounted'
import { sameLogin } from '../session'
import { Button } from '../ui/Button'
import { ConfirmDialog } from '../ui/ConfirmDialog'
import { Dialog } from '../ui/Dialog'
import { Notice } from '../ui/Notice'
import { Spinner } from '../ui/Spinner'
import { Alert } from './parts'
import { refusalText } from './ServerEdit'
import { labelOf } from './ServerImpact'

const POLL_MS = 1000
const REPLY_MS = 5000
const SLOW_MS = 120_000
const UNSURE_ANSWERS = 5

export type RestartStatus = NonNullable<ServerSettings['restart']>

const PROVIDERS = 'sso_providers'

type Phase = 'stopping' | 'starting' | 'back' | 'left'

const pause = (ms: number) => new Promise<void>((resolve) => setTimeout(resolve, ms))

export const waitsForRestart = (status: RestartStatus | undefined): status is RestartStatus =>
  status !== undefined && (status.pending.length > 0 || status.providers_pending)

const outcomeUnknown = (e: unknown) => !(e instanceof ApiError) || e.status >= 502 || e.params?.reason === 'already'

const refusedForGood = (e: unknown) => e instanceof ApiError && (e.status === 401 || e.status === 403)

export function ServerRestart({
  workspace,
  status,
  asking,
  locked,
  onAsk,
  onClose,
  reload = () => window.location.reload(),
}: {
  workspace: number
  status: RestartStatus | undefined
  asking: boolean
  locked: boolean
  onAsk: () => void
  onClose: () => void
  reload?: () => void
}) {
  const t = useT()
  const format = useFormat()
  const mounted = useMounted()
  const sending = useRef(false)
  const confirmed = useRef<string[]>([])
  const reloadPage = useRef(reload)
  reloadPage.current = reload
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const [run, setRun] = useState<{
    instance: string
    phase: Phase
    slow: boolean
    unsure?: boolean
    left?: string[]
  } | null>(null)

  const label = (name: string) => (name === PROVIDERS ? t('settings.server.providers.title') : labelOf(t, name))
  const namesOf = (s: RestartStatus) =>
    [...s.pending, ...(s.providers_pending ? [PROVIDERS] : [])].map((name) => label(name))

  const instance = run?.instance
  const unsure = run?.unsure === true
  const waiting = run?.phase === 'stopping' || run?.phase === 'starting'
  useEffect(() => {
    if (!instance || !waiting) return
    let live = true
    const mine = sameLogin()
    const began = Date.now()
    let same = 0
    const watch = async () => {
      while (live && mine()) {
        await pause(POLL_MS)
        if (!live) return
        let answer: ServerSettings | null = null
        try {
          answer = await api<ServerSettings>(serverSettingsPath(workspace), { signal: AbortSignal.timeout(REPLY_MS) })
        } catch (e) {
          if (refusedForGood(e)) {
            if (live) reloadPage.current()
            return
          }
        }
        if (!live || !mine()) return
        if (answer && answer.restart?.instance !== instance) {
          const now = answer.restart
          const ignored = answer.settings.filter((s) => s.saved_ignored && confirmed.current.includes(s.name))
          const left = [...new Set([...(now?.pending ?? []), ...ignored.map((s) => s.name)])]
          const names = [...left, ...(now?.providers_pending ? [PROVIDERS] : [])]
          setRun((r) => r && { ...r, phase: names.length > 0 ? 'left' : 'back', left: names })
          return
        }
        if (answer) same += 1
        if (unsure && same >= UNSURE_ANSWERS) {
          setRun(null)
          return
        }
        const slow = Date.now() - began > SLOW_MS
        setRun((r) => r && { ...r, slow, phase: answer ? r.phase : 'starting' })
      }
    }
    void watch()
    return () => {
      live = false
    }
  }, [instance, waiting, unsure, workspace])

  const restart = async () => {
    if (!status || sending.current) return
    sending.current = true
    confirmed.current = status.pending
    setBusy(true)
    setError('')
    const mine = sameLogin()
    try {
      const started = await api<ServerRestartStarted>(`${serverSettingsPath(workspace)}/restart`, {
        method: 'POST',
        body: { instance: status.instance },
      })
      if (!mine() || !mounted.current) return
      setRun({ instance: started.instance, phase: 'stopping', slow: false })
      onClose()
    } catch (e) {
      if (!mine() || !mounted.current) return
      setError(refusalText(e))
      if (outcomeUnknown(e)) setRun({ instance: status.instance, phase: 'stopping', slow: false, unsure: true })
    } finally {
      sending.current = false
      if (mounted.current) setBusy(false)
    }
  }

  return (
    <>
      {waitsForRestart(status) && (
        <Notice
          tone="warning"
          title={t('settings.server.restarting.waitingTitle')}
          action={
            <Button size="sm" variant="primary" disabled={locked} onClick={onAsk}>
              {t('settings.server.restarting.button')}
            </Button>
          }
        >
          {t('settings.server.restarting.waiting', { names: format.list(namesOf(status)) })}
        </Notice>
      )}
      {status && (
        <ConfirmDialog
          open={asking && !run}
          title={t('settings.server.restarting.title')}
          confirmLabel={t('settings.server.restarting.button')}
          cancelLabel={t('settings.server.restarting.later')}
          busy={busy}
          onConfirm={() => void restart()}
          onCancel={() => {
            setError('')
            onClose()
          }}
        >
          <div className="server-restart">
            {waitsForRestart(status) && (
              <p>{t('settings.server.restarting.applies', { names: format.list(namesOf(status)) })}</p>
            )}
            <p>{t('settings.server.restarting.effect')}</p>
            {status.running_turns > 0 && (
              <p>{t('settings.server.restarting.turns', { count: status.running_turns })}</p>
            )}
            <Alert error={error} />
          </div>
        </ConfirmDialog>
      )}
      {run && (
        <Dialog
          open
          size="sm"
          dismissible={!waiting}
          onClose={() => (waiting ? undefined : reload())}
          title={t(waiting ? 'settings.server.restarting.progressTitle' : 'settings.server.restarting.doneTitle')}
          actions={
            waiting ? undefined : (
              <Button variant="primary" onClick={reload} data-autofocus>
                {t('settings.server.restarting.continue')}
              </Button>
            )
          }
        >
          <div className="server-restart" role="status">
            {waiting && (
              <p className="server-restart-phase">
                <Spinner size="sm" /> {t(`settings.server.restarting.${run.phase as 'stopping' | 'starting'}`)}
              </p>
            )}
            {waiting && (
              <p className="settings-muted">
                {t(run.slow ? 'settings.server.restarting.slow' : 'settings.server.restarting.stay')}
              </p>
            )}
            {run.phase === 'back' && <p>{t('settings.server.restarting.back')}</p>}
            {run.phase === 'left' && (
              <p>{t('settings.server.restarting.left', { names: format.list((run.left ?? []).map(label)) })}</p>
            )}
          </div>
        </Dialog>
      )}
    </>
  )
}
