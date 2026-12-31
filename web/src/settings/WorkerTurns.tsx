import { type FormEvent, useId, useState } from 'react'
import { api, type CLIWorkerTurns, type CLIWorkerTurnsGone, cliWorkerTurnsPath } from '../api'
import { useFormat, useT } from '../i18n'
import type { Loaded } from '../load'
import { Button } from '../ui/Button'
import { Dialog } from '../ui/Dialog'
import { Notice } from '../ui/Notice'
import { toast } from '../ui/Toast'
import { Alert, FormError, useAction } from './parts'
import { useReauth } from './useReauth'

const WORKER = {
  answers: 'settings.workspaceDirectory.workerTurns.answers',
  away: 'settings.workspaceDirectory.workerTurns.away',
  unknown: 'settings.workspaceDirectory.workerTurns.unknown',
} as const

export function WorkerTurns({
  workspace,
  turns,
  onDone,
}: {
  workspace: number
  turns: Loaded<CLIWorkerTurns>
  onDone: () => void
}) {
  const t = useT()
  const f = useFormat()
  const [asked, setAsked] = useState<CLIWorkerTurns | null>(null)
  const now = turns.data ?? asked
  if (!now) return <Alert error={turns.error} />
  const counts = { turns: f.number(now.turns), workspaces: f.number(now.workspaces) }
  return (
    <>
      {now.turns > 0 && now.unconfirmed && (
        <Notice
          tone="warning"
          title={t('settings.workspaceDirectory.workerTurns.title')}
          action={
            now.worker === 'away' && (
              <Button size="sm" onClick={() => setAsked(now)}>
                {t('settings.workspaceDirectory.workerTurns.declare')}
              </Button>
            )
          }
        >
          <p>{t('settings.workspaceDirectory.workerTurns.counts', counts)}</p>
          <p>{t(WORKER[now.worker])}</p>
          {now.on_computers > 0 && (
            <p>{t('settings.workspaceDirectory.workerTurns.onComputers', { turns: f.number(now.on_computers) })}</p>
          )}
        </Notice>
      )}
      {asked && (
        <TurnsGoneDialog
          workspace={workspace}
          turns={now.turns}
          counts={counts}
          onClose={() => setAsked(null)}
          onRefused={turns.reload}
          onDone={() => {
            setAsked(null)
            onDone()
          }}
        />
      )}
    </>
  )
}

function TurnsGoneDialog({
  workspace,
  turns,
  counts,
  onClose,
  onRefused,
  onDone,
}: {
  workspace: number
  turns: number
  counts: { turns: string; workspaces: string }
  onClose: () => void
  onRefused: () => void
  onDone: () => void
}) {
  const t = useT()
  const f = useFormat()
  const formId = useId()
  const reauth = useReauth()
  const action = useAction()

  const close = () => {
    reauth.clear()
    onClose()
  }
  const submit = async (e: FormEvent) => {
    e.preventDefault()
    if (!reauth.ready) return
    const body = { turns, ...reauth.take() }
    let settled = 0
    const done = await action.run(async () => {
      settled = (await api<CLIWorkerTurnsGone>(`${cliWorkerTurnsPath(workspace)}/gone`, { method: 'POST', body })).turns
    })
    if (!done) {
      onRefused()
      return
    }
    toast({
      message: t('settings.workspaceDirectory.workerTurns.done', { turns: f.number(settled) }),
      tone: 'success',
    })
    onDone()
  }

  return (
    <Dialog
      open
      onClose={action.busy ? () => {} : close}
      title={t('settings.workspaceDirectory.workerTurns.dialogTitle')}
      actions={
        <>
          <Button onClick={close} disabled={action.busy}>
            {t('common.cancel')}
          </Button>
          <Button type="submit" form={formId} variant="danger" loading={action.busy} disabled={!reauth.ready}>
            {t('settings.workspaceDirectory.workerTurns.confirm')}
          </Button>
        </>
      }
    >
      <form id={formId} className="settings-form" onSubmit={submit}>
        <Notice tone="warning">{t('settings.workspaceDirectory.workerTurns.warning')}</Notice>
        <p>{t('settings.workspaceDirectory.workerTurns.takes')}</p>
        <ul className="settings-list">
          <li>{t('settings.workspaceDirectory.workerTurns.scope', counts)}</li>
          <li>{t('settings.workspaceDirectory.workerTurns.effects')}</li>
          <li>{t('settings.workspaceDirectory.workerTurns.comesBack')}</li>
        </ul>
        {reauth.fields}
        <FormError error={action.error} code={action.code} />
      </form>
    </Dialog>
  )
}
