import { type FormEvent, useId, useState } from 'react'
import {
  api,
  type WorkspaceDeletion as DeletionReply,
  type WorkspaceDirectoryDeletion,
  type WorkspaceDirectoryEntry,
  workspaceDeletionPath,
} from '../api'
import { useFormat, useT } from '../i18n'
import { useLoad } from '../load'
import { Button } from '../ui/Button'
import { Dialog } from '../ui/Dialog'
import { Field } from '../ui/Field'
import { Input } from '../ui/Input'
import { Notice } from '../ui/Notice'
import { toast } from '../ui/Toast'
import { FormError, useAction } from './parts'
import { useReauth } from './useReauth'
import './WorkspaceDeletion.css'

const PURGE_BLOCKED = {
  legal_hold: 'settings.workspaceDirectory.deletion.purge.blocked.legal_hold',
  no_backup_schedule: 'settings.workspaceDirectory.deletion.purge.blocked.no_backup_schedule',
  backup_pending: 'settings.workspaceDirectory.deletion.purge.blocked.backup_pending',
  backup_unreadable: 'settings.workspaceDirectory.deletion.purge.blocked.backup_unreadable',
  files_not_removed: 'settings.workspaceDirectory.deletion.purge.blocked.files_not_removed',
  cleanups_pending: 'settings.workspaceDirectory.deletion.purge.blocked.cleanups_pending',
  cli_worker_away: 'settings.workspaceDirectory.deletion.purge.blocked.cli_worker_away',
  setup_workspace: 'settings.workspaceDirectory.deletion.purge.blocked.setup_workspace',
  purge_failed: 'settings.workspaceDirectory.deletion.purge.blocked.purge_failed',
} as const

function purgeBlockedKey(code: string) {
  return Object.hasOwn(PURGE_BLOCKED, code)
    ? PURGE_BLOCKED[code as keyof typeof PURGE_BLOCKED]
    : 'settings.workspaceDirectory.deletion.purge.blocked.unknown'
}

export function PendingDeletion({ workspace, pending }: { workspace: number; pending: WorkspaceDirectoryDeletion }) {
  const t = useT()
  const f = useFormat()
  const request = useLoad(() => api<DeletionReply>(workspaceDeletionPath(workspace)), [workspace, pending.state])
  const by = request.data?.requested_by
  return (
    <div className="workspace-deletion-status">
      <strong>
        {t(
          pending.state === 'purging'
            ? 'settings.workspaceDirectory.deletion.purging'
            : 'settings.workspaceDirectory.deletion.suspended',
        )}
      </strong>
      {pending.state === 'requested' && (
        <span>{t('settings.workspaceDirectory.deletion.purgeAfter', { date: f.dateTime(pending.purge_after) })}</span>
      )}
      {by && request.data && (
        <span className="workspace-deletion-muted">
          {t('settings.workspaceDirectory.deletion.requestedBy', {
            name: by.name,
            date: f.dateTime(request.data.requested_at),
          })}
        </span>
      )}
      {pending.purge_blocked && (
        <span>
          {t('settings.workspaceDirectory.deletion.purge.waiting', {
            reason: t(purgeBlockedKey(pending.purge_blocked)),
          })}
        </span>
      )}
      {pending.purge_checked_at && (
        <span className="workspace-deletion-muted">
          {t('settings.workspaceDirectory.deletion.purge.checked', { date: f.dateTime(pending.purge_checked_at) })}
        </span>
      )}
      {request.error && !request.loading && (
        <span className="workspace-deletion-muted">{t('settings.workspaceDirectory.deletion.requestedByUnknown')}</span>
      )}
    </div>
  )
}

export function DeleteWorkspaceDialog({
  entry,
  onClose,
  onDone,
}: {
  entry: WorkspaceDirectoryEntry
  onClose: () => void
  onDone: () => void
}) {
  const t = useT()
  const formId = useId()
  const [typed, setTyped] = useState('')
  const reauth = useReauth()
  const action = useAction()
  const ready = typed === entry.name && reauth.ready

  const close = () => {
    reauth.clear()
    onClose()
  }
  const submit = async (e: FormEvent) => {
    e.preventDefault()
    if (!ready) return
    const body = { name: typed, created_at: entry.created_at, ...reauth.take() }
    if (await action.run(() => api(workspaceDeletionPath(entry.id), { method: 'POST', body }))) {
      toast({ message: t('settings.workspaceDirectory.deletion.requested', { name: entry.name }), tone: 'success' })
      onDone()
    }
  }

  return (
    <Dialog
      open
      onClose={action.busy ? () => {} : close}
      title={t('settings.workspaceDirectory.deletion.title', { name: entry.name })}
      actions={
        <>
          <Button onClick={close} disabled={action.busy}>
            {t('common.cancel')}
          </Button>
          <Button type="submit" form={formId} variant="danger" loading={action.busy} disabled={!ready}>
            {t('settings.workspaceDirectory.deletion.confirm')}
          </Button>
        </>
      }
    >
      <form id={formId} className="settings-form" onSubmit={submit}>
        <Notice tone="warning">{t('settings.workspaceDirectory.deletion.warning')}</Notice>
        <ul className="settings-list">
          <li>{t('settings.workspaceDirectory.deletion.suspendedAtOnce')}</li>
          <li>{t('settings.workspaceDirectory.deletion.afterGrace')}</li>
          <li>{t('settings.workspaceDirectory.deletion.legalHold')}</li>
        </ul>
        <Field label={t('settings.workspaceDirectory.deletion.typeName', { name: entry.name })} required>
          <Input value={typed} onChange={(e) => setTyped(e.target.value)} autoComplete="off" spellCheck={false} />
        </Field>
        {reauth.fields}
        <FormError error={action.error} code={action.code} />
      </form>
    </Dialog>
  )
}

export function CancelWorkspaceDeletionDialog({
  entry,
  onClose,
  onDone,
}: {
  entry: WorkspaceDirectoryEntry
  onClose: () => void
  onDone: () => void
}) {
  const t = useT()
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
    const body = reauth.take()
    if (await action.run(() => api(workspaceDeletionPath(entry.id), { method: 'DELETE', body }))) {
      toast({ message: t('settings.workspaceDirectory.deletion.cancelled', { name: entry.name }), tone: 'success' })
      onDone()
    }
  }

  return (
    <Dialog
      open
      onClose={action.busy ? () => {} : close}
      title={t('settings.workspaceDirectory.deletion.cancelTitle', { name: entry.name })}
      actions={
        <>
          <Button onClick={close} disabled={action.busy}>
            {t('settings.workspaceDirectory.deletion.keepRequest')}
          </Button>
          <Button type="submit" form={formId} variant="primary" loading={action.busy} disabled={!reauth.ready}>
            {t('settings.workspaceDirectory.deletion.cancelConfirm')}
          </Button>
        </>
      }
    >
      <form id={formId} className="settings-form" onSubmit={submit}>
        <p className="settings-text">{t('settings.workspaceDirectory.deletion.cancelBody')}</p>
        {reauth.fields}
        <FormError error={action.error} code={action.code} />
      </form>
    </Dialog>
  )
}
