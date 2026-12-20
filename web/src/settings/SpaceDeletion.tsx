import { type FormEvent, useId, useState } from 'react'
import {
  type AgentPolicySpaces,
  ApiError,
  agentPolicyPath,
  api,
  type Space,
  type SpaceDeletion as SpaceDeletionReply,
  spaceDeletionPath,
} from '../api'
import { useFormat, useT } from '../i18n'
import { useLoad } from '../load'
import { Button } from '../ui/Button'
import { Dialog } from '../ui/Dialog'
import { Field } from '../ui/Field'
import { Input } from '../ui/Input'
import { Notice } from '../ui/Notice'
import { toast } from '../ui/Toast'
import { Alert, FormError, useAction } from './parts'
import { useReauth } from './useReauth'

export function useSpaceDeletion(workspace: number, space: number) {
  return useLoad(
    () =>
      api<SpaceDeletionReply>(spaceDeletionPath(workspace, space)).catch((e: unknown) => {
        if (e instanceof ApiError && e.code === 'space_deletion_not_found') return null
        throw e
      }),
    [workspace, space],
  )
}

export function holdsSpace(deletion: SpaceDeletionReply | null | undefined) {
  return deletion?.state === 'requested' || deletion?.state === 'purging'
}

export function SpaceDeletion({
  workspace,
  space,
  deletion,
  error,
  onChange,
}: {
  workspace: number
  space: Space
  deletion: SpaceDeletionReply | null | undefined
  error: string | null
  onChange: () => void
}) {
  const t = useT()
  const f = useFormat()
  const [asking, setAsking] = useState<'delete' | 'cancel' | null>(null)
  const done = () => {
    setAsking(null)
    onChange()
  }

  return (
    <>
      <Alert error={error} />
      {deletion?.state === 'requested' && (
        <Notice
          tone="warning"
          title={t('settings.spaces.deletion.pendingTitle')}
          action={
            <Button size="sm" onClick={() => setAsking('cancel')}>
              {t('settings.spaces.deletion.cancel')}
            </Button>
          }
        >
          <p>{t('settings.spaces.deletion.pendingBody', { date: f.dateTime(deletion.purge_after) })}</p>
          {deletion.requested_by && (
            <p className="settings-muted">
              {t('settings.spaces.deletion.requestedBy', {
                name: deletion.requested_by.name,
                date: f.dateTime(deletion.requested_at),
              })}
            </p>
          )}
        </Notice>
      )}
      {deletion?.state === 'purging' && (
        <Notice tone="danger" title={t('settings.spaces.deletion.purgingTitle')}>
          <p>{t('settings.spaces.deletion.purgingBody')}</p>
        </Notice>
      )}
      {!holdsSpace(deletion) && !error && deletion !== undefined && (
        <div className="settings-actions">
          <Button variant="danger" icon="trash" onClick={() => setAsking('delete')}>
            {t('settings.spaces.deletion.start')}
          </Button>
        </div>
      )}
      {asking === 'delete' && (
        <DeleteDialog workspace={workspace} space={space} onClose={() => setAsking(null)} onDone={done} />
      )}
      {asking === 'cancel' && (
        <CancelDialog workspace={workspace} space={space} onClose={() => setAsking(null)} onDone={done} />
      )}
    </>
  )
}

function DeleteDialog({
  workspace,
  space,
  onClose,
  onDone,
}: {
  workspace: number
  space: Space
  onClose: () => void
  onDone: () => void
}) {
  const t = useT()
  const formId = useId()
  const [typed, setTyped] = useState('')
  const reauth = useReauth()
  const action = useAction()
  const choices = useLoad(() => api<AgentPolicySpaces>(`${agentPolicyPath(workspace)}/spaces`), [workspace])
  const generation = choices.data?.spaces.find((s) => s.id === space.id)?.generation
  const ready = typed === space.name && reauth.ready && generation !== undefined

  const close = () => {
    reauth.clear()
    onClose()
  }
  const submit = async (e: FormEvent) => {
    e.preventDefault()
    if (!ready) return
    const body = { name: typed, generation, ...reauth.take() }
    if (await action.run(() => api(spaceDeletionPath(workspace, space.id), { method: 'POST', body }))) {
      toast({ message: t('settings.spaces.deletion.requested'), tone: 'success' })
      onDone()
    }
  }

  return (
    <Dialog
      open
      onClose={action.busy ? () => {} : close}
      title={t('settings.spaces.deletion.title', { name: space.name })}
      actions={
        <>
          <Button onClick={close} disabled={action.busy}>
            {t('common.cancel')}
          </Button>
          <Button type="submit" form={formId} variant="danger" loading={action.busy} disabled={!ready}>
            {t('settings.spaces.deletion.confirm')}
          </Button>
        </>
      }
    >
      <form id={formId} className="settings-form" onSubmit={submit}>
        <Notice tone="warning">{t('settings.spaces.deletion.warning')}</Notice>
        <ul className="settings-list">
          <li>{t('settings.spaces.deletion.archivedAtOnce')}</li>
          <li>{t('settings.spaces.deletion.afterGrace')}</li>
          <li>{t('settings.spaces.deletion.legalHold')}</li>
        </ul>
        <Field label={t('settings.spaces.deletion.typeName', { name: space.name })} required>
          <Input value={typed} onChange={(e) => setTyped(e.target.value)} autoComplete="off" spellCheck={false} />
        </Field>
        {reauth.fields}
        <Alert error={choices.error} />
        <FormError error={action.error} code={action.code} />
      </form>
    </Dialog>
  )
}

function CancelDialog({
  workspace,
  space,
  onClose,
  onDone,
}: {
  workspace: number
  space: Space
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
    if (await action.run(() => api(spaceDeletionPath(workspace, space.id), { method: 'DELETE', body }))) {
      toast({ message: t('settings.spaces.deletion.cancelled'), tone: 'success' })
      onDone()
    }
  }

  return (
    <Dialog
      open
      onClose={action.busy ? () => {} : close}
      title={t('settings.spaces.deletion.cancelTitle', { name: space.name })}
      actions={
        <>
          <Button onClick={close} disabled={action.busy}>
            {t('settings.spaces.deletion.keepRequest')}
          </Button>
          <Button type="submit" form={formId} variant="primary" loading={action.busy} disabled={!reauth.ready}>
            {t('settings.spaces.deletion.cancelConfirm')}
          </Button>
        </>
      }
    >
      <form id={formId} className="settings-form" onSubmit={submit}>
        <p className="settings-text">{t('settings.spaces.deletion.cancelBody')}</p>
        {reauth.fields}
        <FormError error={action.error} code={action.code} />
      </form>
    </Dialog>
  )
}
