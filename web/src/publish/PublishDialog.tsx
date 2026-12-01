import { type FormEvent, useId, useRef, useState } from 'react'
import { api, type PublicationCreated, type PublicationList } from '../api'
import { useFormat, useT } from '../i18n'
import { useLoad } from '../load'
import { sameSession, sessionUser } from '../session'
import { Alert, CopyField, useAction } from '../settings/parts'
import { Button } from '../ui/Button'
import { useConfirm } from '../ui/ConfirmDialog'
import { Dialog } from '../ui/Dialog'
import { Field } from '../ui/Field'
import { Input } from '../ui/Input'
import { Notice } from '../ui/Notice'
import { Select } from '../ui/Select'
import { Skeleton } from '../ui/Skeleton'
import './publish.css'

export function PublishDialog({ base, path, onClose }: { base: string; path: string; onClose: () => void }) {
  const t = useT()
  const f = useFormat()
  const url = `${base}/publications`
  const name = path.split('/').pop() ?? path
  const [title, setTitle] = useState(name)
  const [access, setAccess] = useState<'public' | 'team'>('team')
  const form = useId()
  const list = useLoad(() => api<PublicationList>(url), [url])
  const live = list.data?.publications.find((p) => p.kind === 'document' && p.subject === path)
  const mine = live !== undefined && live.created_by === sessionUser()
  const link = useLoad(
    () => (live && mine ? api<PublicationCreated>(`${url}/${live.id}`) : Promise.resolve(null)),
    [url, live?.id, mine],
  )
  const action = useAction()
  const sending = useRef(false)
  const [confirmDialog, confirm] = useConfirm()
  const enabled = list.data?.enabled === true
  const available = list.data?.available ?? enabled
  const shown = list.data !== undefined && !list.error

  const act = async (change: () => Promise<unknown>) => {
    if (sending.current) return
    sending.current = true
    const same = sameSession()
    try {
      await action.run(change)
      if (same()) list.reload()
    } finally {
      sending.current = false
    }
  }
  const publish = (e: FormEvent) => {
    e.preventDefault()
    void act(() => api(url, { method: 'POST', body: { kind: 'document', subject: path, title: title.trim(), access } }))
  }
  const update = () => live && act(() => api(`${url}/${live.id}/update`, { method: 'POST', body: {} }))
  const withdraw = async () => {
    if (!live) return
    const same = sameSession()
    const yes = await confirm({
      title: t('publish.withdrawQuestion'),
      body: t('publish.withdrawHelp'),
      confirmLabel: t('publish.withdraw'),
      tone: 'danger',
    })
    if (yes && same()) await act(() => api(`${url}/${live.id}`, { method: 'DELETE' }))
  }

  return (
    <Dialog
      open
      title={t('publish.title')}
      onClose={onClose}
      actions={
        <>
          <Button onClick={onClose}>{t('common.close')}</Button>
          {shown && !live && (
            <Button
              type="submit"
              form={form}
              variant="primary"
              loading={action.busy}
              disabled={!available || (access === 'public' && !enabled) || action.busy || !title.trim()}
            >
              {t('publish.publish')}
            </Button>
          )}
        </>
      }
    >
      <div className="pub-dialog">
        <Alert error={list.error ?? action.error} />
        {!list.data && !list.error && <Skeleton width="100%" height="var(--space-10)" />}
        {shown && !available && <Notice tone="neutral">{t('publish.noAddress')}</Notice>}
        {shown && available && !enabled && <Notice tone="neutral">{t('publish.publicOff')}</Notice>}
        {shown && !live && (
          <form id={form} className="pub-dialog" aria-label={t('publish.title')} onSubmit={publish}>
            <p>{t('publish.snapshot')}</p>
            <Field label={t('publish.access')}>
              <Select value={access} onChange={(e) => setAccess(e.target.value as 'public' | 'team')}>
                <option value="team">{t('publish.team')}</option>
                <option value="public" disabled={!enabled}>
                  {t('publish.anyone')}
                </option>
              </Select>
            </Field>
            <Field label={t('publish.pageTitle')}>
              <Input data-autofocus value={title} maxLength={200} onChange={(e) => setTitle(e.target.value)} />
            </Field>
          </form>
        )}
        {shown && live && (
          <>
            <p>
              {t('publish.live', { date: f.dateTime(live.updated_at) })}{' '}
              {live.access === 'team' ? t('publish.team') : t('publish.anyone')}
            </p>
            {!mine && (
              <Notice tone="neutral">
                {live.created_by_name ? t('publish.byOther', { name: live.created_by_name }) : t('publish.byUnknown')}
              </Notice>
            )}
            {mine && link.data && <CopyField value={link.data.url} label={t('publish.link')} />}
            {mine && link.error && <Alert error={link.error} />}
            <p>{t('publish.views', { count: f.number(live.views) })}</p>
            {mine && <p>{t('publish.snapshot')}</p>}
            <div className="pub-actions">
              {mine && (
                <Button
                  disabled={!available || (live.access === 'public' && !enabled) || action.busy}
                  loading={action.busy}
                  onClick={update}
                >
                  {t('publish.update')}
                </Button>
              )}
              <Button variant="danger" disabled={action.busy} onClick={withdraw}>
                {t('publish.withdraw')}
              </Button>
            </div>
          </>
        )}
      </div>
      {confirmDialog}
    </Dialog>
  )
}
