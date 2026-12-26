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

export type RestartStatus = NonNullable<ServerSettings['restart']>

type Phase = 'stopping' | 'starting' | 'back' | 'left'

const pause = (ms: number) => new Promise<void>((resolve) => setTimeout(resolve, ms))

export const waitsForRestart = (status: RestartStatus | undefined): status is RestartStatus =>
  status !== undefined && (status.pending.length > 0 || status.providers_pending)

const refusedForGood = (e: unknown) => e instanceof ApiError && (e.status === 401 || e.status === 403)

export function ServerRestart({
  workspace,
  status,
  asking,
  locked,
  onAsk,
  onClose,
  onMoved,
  reload = () => window.location.reload(),
}: {
  workspace: number
  status: RestartStatus | undefined
  asking: boolean
  locked: boolean
  onAsk: () => void
  onClose: () => void
  onMoved: () => void
  reload?: () => void
}) {
  const t = useT()
  const format = useFormat()
  const mounted = useMounted()
  const sending = useRef(false)
  const reloadPage = useRef(reload)
  reloadPage.current = reload
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState('')
  const [run, setRun] = useState<{ instance: string; phase: Phase; slow: boolean; left?: RestartStatus } | null>(null)

  const namesOf = (s: RestartStatus) => [
    ...s.pending.map((name) => labelOf(t, name)),
    ...(s.providers_pending ? [t('settings.server.providers.title')] : []),
  ]

  const instance = run?.instance
  const waiting = run?.phase === 'stopping' || run?.phase === 'starting'
  useEffect(() => {
    if (!instance || !waiting) return
    let live = true
    const mine = sameLogin()
    const began = Date.now()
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
          const left = waitsForRestart(now)
          setRun((r) => r && { ...r, phase: left ? 'left' : 'back', left: left ? now : undefined })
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
  }, [instance, waiting, workspace])

  const restart = async () => {
    if (!status || sending.current) return
    sending.current = true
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
      if (e instanceof ApiError && e.params?.reason === 'already') onMoved()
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
          open={asking}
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
            {run.left && <p>{t('settings.server.restarting.left', { names: format.list(namesOf(run.left)) })}</p>}
          </div>
        </Dialog>
      )}
    </>
  )
}
