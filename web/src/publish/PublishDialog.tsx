import { type FormEvent, useEffect, useId, useRef, useState } from 'react'
import { api, forAccount, type Publication, type PublicationCreated, type PublicationList } from '../api'
import type { PublicationAssets } from '../api.gen'
import { useFormat, useT } from '../i18n'
import { useLoad } from '../load'
import { sameLogin, sessionUser } from '../session'
import { Alert, CopyField, useAction } from '../settings/parts'
import { Button } from '../ui/Button'
import { Checkbox } from '../ui/Checkbox'
import { useConfirm } from '../ui/ConfirmDialog'
import { Dialog } from '../ui/Dialog'
import { Field } from '../ui/Field'
import { Input } from '../ui/Input'
import { Notice } from '../ui/Notice'
import { SegmentedControl } from '../ui/SegmentedControl'
import { Skeleton } from '../ui/Skeleton'
import { DomainPanel } from './DomainPanel'
import './publish.css'

export const canPublishFile = (name: string) => /\.(md|html?|pdf|png|jpe?g|webp|avif|gif)$/i.test(name)

export function PublishDialog({
  base,
  path,
  admin = false,
  wholeSite = false,
  existing,
  onClose,
}: {
  base: string
  path: string
  admin?: boolean
  wholeSite?: boolean
  existing?: Publication
  onClose: () => void
}) {
  const t = useT()
  const f = useFormat()
  const url = `${base}/publications`
  const name = path.split('/').pop() ?? path
  const [title, setTitle] = useState(name.replace(/\.md$/i, ''))
  const [access, setAccess] = useState<'public' | 'team' | 'password'>('team')
  const [password, setPassword] = useState('')
  const [automatic, setAutomatic] = useState(false)
  const [indexable, setIndexable] = useState(false)
  const [memberAccess, setMemberAccess] = useState(false)
  const form = useId()
  const [sameAccount] = useState(sameLogin)
  const [user] = useState(sessionUser)
  const headers = user === null ? undefined : forAccount(user)
  const list = useLoad(() => api<PublicationList>(url, { headers }), [url, user])
  const live = list.data?.publications.find((p) =>
    existing ? p.id === existing.id : p.kind === 'document' && p.subject === path,
  )
  const isForm = live?.kind === 'app_form'
  const [site, setSite] = useState(wholeSite)
  const [included, setIncluded] = useState<string[]>([])
  const discover = /\.(md|html?)$/i.test(path) && !!list.data && !live && !existing
  const assets = useLoad(
    () =>
      discover
        ? api<PublicationAssets>(`${url}/assets?subject=${encodeURIComponent(path)}&site=${site}`, { headers })
        : Promise.resolve(null),
    [discover, url, path, site, user],
  )
  const selected = assets.data?.assets.filter((name) => included.includes(name))
  const liveAccess = live?.access
  useEffect(() => {
    if (liveAccess) setAccess(liveAccess as 'public' | 'team' | 'password')
    setAutomatic(!!live?.automatic)
    setIndexable(!!live?.indexable)
    setMemberAccess(!!live?.member_access)
  }, [liveAccess, live?.automatic, live?.indexable, live?.member_access])
  const options = {
    ...(automatic !== !!live?.automatic ? { automatic } : {}),
    ...(access === 'public' && indexable !== !!live?.indexable ? { indexable } : {}),
    ...(access === 'password' && memberAccess !== !!live?.member_access ? { member_access: memberAccess } : {}),
  }
  const optionsChanged = Object.keys(options).length > 0
  const manager = live && !live.ended && sameAccount() && user !== null && (admin || live.created_by === user)
  const link = useLoad(
    () => (live && manager ? api<PublicationCreated>(`${url}/${live.id}`, { headers }) : Promise.resolve(null)),
    [url, live?.id, manager, list.settled, user],
  )
  const detail = manager && link.data?.publication.id === live.id && !link.error ? link.data : undefined
  const action = useAction()
  const sending = useRef(false)
  const [confirmDialog, confirm] = useConfirm()
  const enabled = list.data?.enabled === true
  const available = list.data?.available ?? enabled
  const shown = list.data !== undefined && !list.error && sameAccount()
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
      {!isForm && (
        <>
          {access === 'password' && (
            <Checkbox
              label={t('publish.memberAccess')}
              checked={memberAccess}
              onChange={(e) => setMemberAccess(e.target.checked)}
            />
          )}
          {access === 'public' && (
            <Checkbox
              label={t('publish.indexable')}
              checked={indexable}
              onChange={(e) => setIndexable(e.target.checked)}
            />
          )}
          <Checkbox
            label={t('publish.automatic')}
            checked={automatic}
            onChange={(e) => setAutomatic(e.target.checked)}
          />
          {automatic && <Notice tone="warning">{t('publish.autoHelp')}</Notice>}
        </>
      )}
    </>
  )

  const act = async (change: () => Promise<unknown>) => {
    if (sending.current || !sameAccount()) return
    sending.current = true
    const same = sameLogin()
    try {
      await action.run(change)
      if (same()) list.reload()
    } finally {
      sending.current = false
    }
  }
  const publishSubmissionDisabled =
    !available ||
    (access !== 'team' && !enabled) ||
    action.busy ||
    (discover && (assets.loading || (!assets.data && !assets.error))) ||
    !title.trim() ||
    (access === 'password' && password.length < 8)
  const publish = (e: FormEvent) => {
    e.preventDefault()
    if (publishSubmissionDisabled) return
    void act(async () => {
      await api(url, {
        method: 'POST',
        body: {
          kind: 'document',
          ...options,
          subject: path,
          ...(selected?.length ? { assets: selected } : {}),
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
          body: { access, ...options, ...(access === 'password' && password ? { password } : {}) },
        })
        setPassword('')
      })
  }
  const update = () => live && act(() => api(`${url}/${live.id}/update`, { method: 'POST', body: {} }))
  const withdraw = async () => {
    if (!live) return
    const same = sameLogin()
    const yes = await confirm({
      title: t('publish.withdrawQuestion'),
      body: t(isForm ? 'publish.form.withdrawHelp' : 'publish.withdrawHelp'),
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
          {shown && live && detail && !isForm && (
            <Button
              variant="primary"
              disabled={!available || (live.access !== 'team' && !enabled) || action.busy || list.loading}
              loading={action.busy}
              onClick={update}
            >
              {t('publish.update')}
            </Button>
          )}
          {shown && !live && !existing && (
            <Button
              type="submit"
              form={form}
              variant="primary"
              loading={action.busy}
              disabled={publishSubmissionDisabled}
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
        {shown && existing && !live && <Notice tone="warning">{t('errors.publication_not_found')}</Notice>}
        {shown && !available && <Notice tone="neutral">{t('publish.noAddress')}</Notice>}
        {shown && available && !enabled && <Notice tone="neutral">{t('publish.publicOff')}</Notice>}
        {shown && !live && !existing && (
          <form id={form} className="pub-dialog" aria-label={t('publish.title')} onSubmit={publish}>
            {!automatic && <p>{t('publish.snapshot')}</p>}
            {/\/index\.html$/.test(path) && (
              <Checkbox label={t('publish.folder')} checked={site} onChange={(e) => setSite(e.target.checked)} />
            )}
            {discover && assets.error && <Notice tone="warning">{t('publish.noAssets')}</Notice>}
            {assets.data && assets.data.assets.length > 0 && (
              <fieldset className="pub-dialog">
                <legend>{t('publish.assets')}</legend>
                <p>{t('publish.assetsHelp')}</p>
                {assets.data.assets.map((name) => (
                  <Checkbox
                    key={name}
                    label={name}
                    checked={included.includes(name)}
                    onChange={(e) =>
                      setIncluded(e.target.checked ? [...included, name] : included.filter((x) => x !== name))
                    }
                  />
                ))}
              </fieldset>
            )}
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
            {live.ended && <Notice tone="warning">{t('publish.ended')}</Notice>}
            {detail && !isForm && (
              <p>{t('publish.live', { date: f.dateTime(detail.snapshot_at ?? live.updated_at) })}</p>
            )}
            {detail?.source_changed && <Notice tone="warning">{t('publish.sourceChanged')}</Notice>}
            {detail?.snapshot_at && detail.source_changed === undefined && (
              <Notice tone="neutral">{t('publish.sourceUnknown')}</Notice>
            )}
            {!live.ended && !manager && (
              <Notice tone="neutral">
                {live.created_by_name ? t('publish.byOther', { name: live.created_by_name }) : t('publish.byUnknown')}
              </Notice>
            )}
            {detail && <CopyField value={detail.url} label={t('publish.link')} />}
            {detail && !isForm && live.access === 'public' && user !== null && (
              <DomainPanel key={live.id} url={`${url}/${live.id}/domain`} user={user} />
            )}
            {manager && link.error && <Alert error={link.error} />}
            <p className="pub-detail">{t('publish.views', { count: f.number(live.views) })}</p>
            {!live.ended && !manager && <p>{accessSentence(live.access)}</p>}
            {detail && (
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
                      (access === 'password' && (live.access !== 'password' || password.length > 0)
                        ? password.length < 8
                        : access === live.access && !optionsChanged)
                    }
                  >
                    {t('publish.saveAccess')}
                  </Button>
                </div>
              </form>
            )}
            {detail && !isForm && !detail.source_changed && !automatic && (
              <p className="pub-detail">{t('publish.snapshot')}</p>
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
