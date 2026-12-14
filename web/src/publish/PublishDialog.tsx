import { type FormEvent, useEffect, useId, useRef, useState } from 'react'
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
import { SegmentedControl } from '../ui/SegmentedControl'
import { Skeleton } from '../ui/Skeleton'
import './publish.css'

export function PublishDialog({ base, path, onClose }: { base: string; path: string; onClose: () => void }) {
  const t = useT()
  const f = useFormat()
  const url = `${base}/publications`
  const name = path.split('/').pop() ?? path
  const [title, setTitle] = useState(name.replace(/\.md$/i, ''))
  const [access, setAccess] = useState<'public' | 'team' | 'password'>('team')
  const [password, setPassword] = useState('')
  const form = useId()
  const list = useLoad(() => api<PublicationList>(url), [url])
  const live = list.data?.publications.find((p) => p.kind === 'document' && p.subject === path)
  const liveAccess = live?.access
  useEffect(() => {
    if (liveAccess) setAccess(liveAccess as 'public' | 'team' | 'password')
  }, [liveAccess])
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
  const accessSentence = (mode: string) =>
    t(mode === 'team' ? 'publish.team' : mode === 'password' ? 'publish.passwordMode' : 'publish.anyone')
  const accessControl = (
    <>
      <SegmentedControl
        label={t('publish.access')}
        value={access}
        onChange={setAccess}
        disabled={action.busy}
        options={[
          { value: 'team', label: t('publish.teamOption') },
          { value: 'public', label: t('publish.publicOption'), disabled: !enabled },
          { value: 'password', label: t('publish.passwordOption'), disabled: !enabled },
        ]}
      />
      <p>{accessSentence(access)}</p>
    </>
  )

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
    void act(async () => {
      await api(url, {
        method: 'POST',
        body: {
          kind: 'document',
          subject: path,
          title: title.trim(),
          access,
          ...(access === 'password' ? { password } : {}),
        },
      })
      setPassword('')
    })
  }
  const changeAccess = (e: FormEvent) => {
    e.preventDefault()
    if (live)
      void act(async () => {
        await api(`${url}/${live.id}`, {
          method: 'PATCH',
          body: { access, ...(access === 'password' && password ? { password } : {}) },
        })
        setPassword('')
      })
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
              disabled={
                !available ||
                (access !== 'team' && !enabled) ||
                action.busy ||
                !title.trim() ||
                (access === 'password' && password.length < 8)
              }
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
            {accessControl}
            {access === 'password' && (
              <Field label={t('publish.password')}>
                <Input
                  type="password"
                  autoComplete="new-password"
                  value={password}
                  minLength={8}
                  maxLength={128}
                  onChange={(e) => setPassword(e.target.value)}
                />
              </Field>
            )}
            <Field label={t('publish.pageTitle')} hint={t('publish.pageTitleHint')}>
              <Input data-autofocus value={title} maxLength={200} onChange={(e) => setTitle(e.target.value)} />
            </Field>
          </form>
        )}
        {shown && live && (
          <>
            <p>{t('publish.live', { date: f.dateTime(live.updated_at) })}</p>
            {!mine && (
              <Notice tone="neutral">
                {live.created_by_name ? t('publish.byOther', { name: live.created_by_name }) : t('publish.byUnknown')}
              </Notice>
            )}
            {mine && link.data && <CopyField value={link.data.url} label={t('publish.link')} />}
            {mine && link.error && <Alert error={link.error} />}
            <p className="pub-detail">{t('publish.views', { count: f.number(live.views) })}</p>
            {!mine && <p>{accessSentence(live.access)}</p>}
            {mine && (
              <form className="pub-dialog" onSubmit={changeAccess}>
                {accessControl}
                {access === 'password' && (
                  <Field label={t('publish.password')}>
                    <Input
                      type="password"
                      autoComplete="new-password"
                      value={password}
                      minLength={8}
                      maxLength={128}
                      onChange={(e) => setPassword(e.target.value)}
                    />
                  </Field>
                )}
                <div className="pub-actions">
                  <Button
                    type="submit"
                    disabled={
                      action.busy ||
                      (access !== 'team' && !enabled) ||
                      (access === 'password' ? password.length < 8 : access === live.access)
                    }
                  >
                    {t('publish.saveAccess')}
                  </Button>
                </div>
              </form>
            )}
            {mine && (
              <div className="pub-dialog">
                <div className="pub-actions">
                  <Button
                    disabled={!available || (live.access !== 'team' && !enabled) || action.busy}
                    loading={action.busy}
                    onClick={update}
                  >
                    {t('publish.update')}
                  </Button>
                </div>
                <p className="pub-detail">{t('publish.snapshot')}</p>
              </div>
            )}
            <div className="pub-actions pub-danger">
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
