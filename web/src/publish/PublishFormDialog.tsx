import { type FormEvent, useState } from 'react'
import {
  ApiError,
  type App,
  api,
  forAccount,
  type Publication,
  type PublicationCreated,
  type PublicationList,
  type PublicFormList,
} from '../api'
import { has, type Key, t as translate, useFormat, useT } from '../i18n'
import { useLoad } from '../load'
import { useMounted } from '../mounted'
import { sameLogin, sessionUser } from '../session'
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

type Audience = 'team' | 'public' | 'password'

async function scoped<T>(load: () => Promise<T>, keepsSuccess = false): Promise<T> {
  const same = sameLogin()
  const ended = new Error(translate('errors.session_account_changed'))
  const done = await load().catch((refusal) => Promise.reject(same() ? refusal : ended))
  if (!same() && !keepsSuccess) throw ended
  return done
}

function FormRow({
  screen,
  appId,
  url,
  live,
  enabled,
  available,
  defaultTitle,
  onChanged,
}: {
  screen: string
  appId: number
  url: string
  live: Publication | undefined
  enabled: boolean
  available: boolean
  defaultTitle: string
  onChanged: (sameLogin: boolean) => void
}) {
  const t = useT()
  const f = useFormat()
  const [title, setTitle] = useState(defaultTitle)
  const [access, setAccess] = useState<Audience>('team')
  const [password, setPassword] = useState('')
  const action = useAction()
  const mounted = useMounted()
  const [confirmDialog, confirm] = useConfirm()
  const link = useLoad(
    () =>
      live
        ? scoped(() => api<PublicationCreated>(`${url}/${live.id}`)).catch((e) =>
            e instanceof ApiError && e.status === 404 ? null : Promise.reject(e),
          )
        : Promise.resolve<PublicationCreated | null>(null),
    [url, live?.id],
  )
  const run = async (change: () => Promise<unknown>) => {
    if (action.busy) return
    const same = sameLogin()
    await action.run(() => scoped(change, true).then(() => mounted.current && onChanged(same())))
  }
  const publish = (e: FormEvent) => {
    e.preventDefault()
    void run(() =>
      api(url, {
        method: 'POST',
        body: {
          kind: 'app_form',
          subject: `${appId}:${screen}`,
          title: title.trim(),
          access,
          ...(access === 'password' ? { password } : {}),
        },
      }),
    )
  }
  const withdraw = async () => {
    if (!live) return
    const same = sameLogin()
    const yes = await confirm({
      title: t('publish.withdrawQuestion'),
      body: t('publish.form.withdrawHelp'),
      confirmLabel: t('publish.withdraw'),
      tone: 'danger',
    })
    if (yes && same()) await run(() => api(`${url}/${live.id}`, { method: 'DELETE' }))
  }
  const mode = (a: string) =>
    t(a === 'team' ? 'publish.form.team' : a === 'password' ? 'publish.passwordMode' : 'publish.anyone')
  return (
    <section className="pub-dialog" aria-label={screen}>
      <h3>{screen}</h3>
      <Alert error={action.error} />
      <div role="status">
        {live && (
          <p>
            {t('publish.form.liveLine', {
              title: live.title,
              mode: mode(live.access),
              views: t('publish.views', { count: f.number(live.views) }),
            })}
          </p>
        )}
      </div>
      {live ? (
        <>
          {link.data && <CopyField value={link.data.url} label={t('publish.link')} />}
          {link.error && (
            <>
              <Alert error={link.error} />
              <Button onClick={link.reload}>{t('app.tryAgain')}</Button>
            </>
          )}
          <div className="pub-actions">
            <Button variant="danger" disabled={action.busy} onClick={withdraw}>
              {t('publish.withdraw')}
            </Button>
          </div>
        </>
      ) : (
        <form className="pub-dialog" onSubmit={publish}>
          <Field label={t('publish.form.formTitle')}>
            <Input value={title} maxLength={200} onChange={(e) => setTitle(e.target.value)} />
          </Field>
          <SegmentedControl
            label={t('publish.form.audience')}
            value={access}
            onChange={setAccess}
            disabled={action.busy}
            options={[
              { value: 'team', label: t('publish.teamOption') },
              { value: 'public', label: t('publish.publicOption'), disabled: !enabled },
              { value: 'password', label: t('publish.passwordOption'), disabled: !enabled },
            ]}
          />
          <p>{mode(access)}</p>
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
          </div>
        </form>
      )}
      {confirmDialog}
    </section>
  )
}

export function PublishFormDialog({
  base,
  spaceBase,
  app,
  onClose,
}: {
  base: string
  spaceBase: string
  app: App
  onClose: () => void
}) {
  const t = useT()
  const user = sessionUser()
  const forms = useLoad(
    () => scoped(() => api<PublicFormList>(`${base}/public-forms`, user === null ? {} : { headers: forAccount(user) })),
    [base, user],
  )
  const url = `${spaceBase}/publications`
  const publications = useLoad(() => scoped(() => api<PublicationList>(url)), [url, user])
  const problems = Object.entries(forms.data?.problems ?? {})
  const data = publications.data
  const ready = forms.data !== undefined && data !== undefined
  return (
    <Dialog
      open
      title={t('publish.form.title')}
      onClose={onClose}
      actions={<Button onClick={onClose}>{t('common.close')}</Button>}
    >
      <div className="pub-dialog">
        <p>{t('publish.form.intro')}</p>
        <Alert error={forms.error ?? publications.error} />
        {!ready && !forms.error && !publications.error && <Skeleton width="100%" height="var(--space-10)" />}
        {ready && data && !data.available && <Notice tone="neutral">{t('publish.noAddress')}</Notice>}
        {ready && data?.available && !data.enabled && <Notice tone="neutral">{t('publish.publicOff')}</Notice>}
        {ready && forms.data?.screens.length === 0 && problems.length === 0 && (
          <Notice tone="neutral">{t('publish.form.needsRelease')}</Notice>
        )}
        {ready &&
          publications.data &&
          forms.data?.screens.map((screen) => (
            <FormRow
              key={screen}
              screen={screen}
              appId={app.id}
              url={url}
              live={publications.data?.publications.find(
                (p) => p.kind === 'app_form' && p.subject === `${app.id}:${screen}`,
              )}
              enabled={publications.data?.enabled === true}
              available={publications.data?.available === true}
              defaultTitle={app.name}
              onChanged={(same) => (same ? publications.reload() : onClose())}
            />
          ))}
        {problems.length > 0 && (
          <ul className="apps-list">
            {problems.map(([screen, code]) => {
              const key = `publish.form.problem.${code}`
              return (
                <li key={screen}>
                  {t('publish.form.cantBe', {
                    screen,
                    reason: has(key) ? t(key as Key) : t('publish.form.problem.unknown'),
                  })}
                </li>
              )
            })}
          </ul>
        )}
      </div>
    </Dialog>
  )
}
