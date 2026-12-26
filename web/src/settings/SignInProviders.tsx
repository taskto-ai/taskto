import { type FormEvent, type MouseEvent, useEffect, useId, useLayoutEffect, useRef, useState } from 'react'
import {
  ApiError,
  api,
  type SSOProviderInfo,
  type SSOProviderList,
  type SSOProviderSave,
  ssoProvidersPath,
} from '../api'
import { type Key, useT } from '../i18n'
import { useLoad } from '../load'
import { useMounted } from '../mounted'
import { Link, routePath } from '../router'
import { sameLogin } from '../session'
import { Badge, type BadgeTone } from '../ui/Badge'
import { Button } from '../ui/Button'
import { Field } from '../ui/Field'
import { Input } from '../ui/Input'
import { Notice } from '../ui/Notice'
import { Panel } from '../ui/Panel'
import { Switch } from '../ui/Switch'
import { useReauth } from './ComputersTab'
import { requestSettingFocus } from './focusRequest'
import { Alert, CopyField, Loading } from './parts'
import { refusalText } from './ServerEdit'
import { CHANGED_CODE } from './serverSettings'

type Editing = { mode: 'add' } | { mode: 'edit' | 'remove'; id: string }

const SECRET_TONE: Record<string, BadgeTone> = { set: 'success', unusable: 'danger' }
const ID_PATTERN = /^[a-z0-9-]{1,32}$/

const splitScopes = (text: string) => text.split(/\s+/).filter(Boolean)

const saved = (p?: SSOProviderInfo) =>
  p && JSON.stringify([p.name, p.issuer, p.client_id, p.client_secret, p.trust_email, p.scopes])

export function loadProviders(workspace: number): Promise<SSOProviderList> {
  const mine = sameLogin()
  return api<SSOProviderList>(ssoProvidersPath(workspace)).then((list) => (mine() ? list : loadProviders(workspace)))
}

export const providersAnchor = (scope: string) => `${scope}-providers`
export const providersFileAnchor = (scope: string) => `${scope}-providers-file`

export function jumpTo(id: string) {
  return (e: MouseEvent) => {
    e.preventDefault()
    document.getElementById(id)?.scrollIntoView?.({ block: 'start' })
  }
}

export function SignInProviders({
  scope,
  workspace,
  saves,
  locked,
  onBusy,
  onChanged,
  publicURLPending,
}: {
  scope: string
  workspace: number
  publicURLPending: boolean
  saves: number
  locked: boolean
  onBusy: (busy: boolean) => void
  onChanged: () => void
}) {
  const t = useT()
  const order = useRef(0)
  const loaded = useLoad(() => {
    const at = ++order.current
    return loadProviders(workspace).then((answer) => ({ at, answer }))
  }, [workspace])
  const [changed, setChanged] = useState<{ workspace: number; at: number; list: SSOProviderList } | null>(null)
  const [editing, setEditing] = useState<Editing | null>(null)
  const box = useRef<HTMLDivElement>(null)
  const closed = useRef<string | null>(null)
  const list =
    changed?.workspace === workspace && changed.at > (loaded.data?.at ?? 0) ? changed.list : loaded.data?.answer
  const seen = useRef(saves)

  useEffect(() => {
    if (seen.current === saves) return
    seen.current = saves
    loaded.reload()
  }, [saves, loaded.reload])

  useLayoutEffect(() => {
    if (editing !== null || closed.current === null) return
    const id = closed.current
    closed.current = null
    const target =
      box.current?.querySelector<HTMLElement>(`[data-provider-edit="${id}"]`) ??
      box.current?.querySelector<HTMLElement>('[data-provider-add]')
    target?.focus()
  }, [editing])

  const close = (id: string) => {
    closed.current = id
    setEditing(null)
  }
  const keep = (answer: SSOProviderList) => setChanged({ workspace, at: ++order.current, list: answer })
  const done = (id: string, answer: SSOProviderList) => {
    keep(answer)
    close(id)
    onChanged()
  }
  const pinned = list?.pinned_by ?? ''
  const open = (mode: Editing) => !locked && setEditing(mode)

  return (
    <div ref={box} id={providersAnchor(scope)} className="server-providers">
      <Panel plain className="server-providers-body">
        <div className="server-providers-head">
          <h3 className="server-providers-title">{t('settings.server.providers.title')}</h3>
          {pinned === '' && (
            <Button
              size="sm"
              data-provider-add
              disabled={
                locked || editing !== null || list === undefined || !list.public_url_set || loaded.error !== null
              }
              onClick={() => open({ mode: 'add' })}
            >
              {t('settings.server.providers.add')}
            </Button>
          )}
        </div>
        <p className="settings-muted">{t('settings.server.providers.intro')}</p>
        <a href={`#${providersFileAnchor(scope)}`} onClick={jumpTo(providersFileAnchor(scope))}>
          {t('settings.server.providers.fileDetails')}
        </a>
        <Alert error={loaded.error} />
        {loaded.error && (
          <Button size="sm" onClick={loaded.reload}>
            {t('app.tryAgain')}
          </Button>
        )}
        {list === undefined && !loaded.error && <Loading lines={2} />}
        {list && pinned !== '' && (
          <Notice tone="neutral">
            {t('settings.server.providers.pinned', { source: t(`settings.server.providers.source.${pinned}` as Key) })}
          </Notice>
        )}
        {list && pinned === '' && !list.public_url_set && (
          <Notice tone="warning">
            <Link
              href={routePath({ workspace, section: 'server', item: 'email' })}
              onClick={() => requestSettingFocus(workspace, 'public_url')}
            >
              {t('settings.server.providers.needsUrl')}
            </Link>
          </Notice>
        )}
        {list && pinned === '' && publicURLPending && (
          <Notice tone="warning">{t('settings.server.providers.urlPending')}</Notice>
        )}
        {list?.pending_restart && <Badge tone="warning">{t('settings.server.pending')}</Badge>}
        {list && list.providers.length === 0 && pinned === '' && (
          <p className="settings-muted">{t('settings.server.providers.none')}</p>
        )}
        {editing?.mode === 'add' && (
          <ProviderForm
            key="add"
            workspace={workspace}
            publicUrl={list?.public_url ?? ''}
            taken={list?.providers.map((p) => p.id) ?? []}
            onBusy={onBusy}
            onDone={(answer, id) => done(id, answer)}
            onList={keep}
            onCancel={() => close('')}
          />
        )}
        {list && list.providers.length > 0 && (
          <ul className="server-provider-list">
            {list.providers.map((p) => (
              <li key={p.id} className="server-provider">
                {editing?.mode === 'edit' && editing.id === p.id ? (
                  <ProviderForm
                    key={p.id}
                    workspace={workspace}
                    publicUrl={list.public_url}
                    existing={p}
                    onBusy={onBusy}
                    onDone={(answer, id) => done(id, answer)}
                    onList={keep}
                    onCancel={() => close(p.id)}
                  />
                ) : editing?.mode === 'remove' && editing.id === p.id ? (
                  <ProviderRemove
                    workspace={workspace}
                    provider={p}
                    onBusy={onBusy}
                    onDone={(answer, id) => done(id, answer)}
                    onList={keep}
                    onCancel={() => close(p.id)}
                  />
                ) : (
                  <ProviderSummary
                    provider={p}
                    readOnly={pinned !== ''}
                    disabled={locked || editing !== null}
                    onEdit={() => open({ mode: 'edit', id: p.id })}
                    onRemove={() => open({ mode: 'remove', id: p.id })}
                  />
                )}
              </li>
            ))}
          </ul>
        )}
      </Panel>
    </div>
  )
}

function ProviderSummary({
  provider: p,
  readOnly,
  disabled,
  onEdit,
  onRemove,
}: {
  provider: SSOProviderInfo
  readOnly: boolean
  disabled: boolean
  onEdit: () => void
  onRemove: () => void
}) {
  const t = useT()
  const secret = p.client_secret === 'set' || p.client_secret === 'unusable' ? p.client_secret : 'notSet'
  return (
    <>
      <div className="server-provider-name">
        <span className="server-setting-label">{p.name}</span>
        <code className="server-setting-key">{p.id}</code>
      </div>
      <dl className="server-provider-facts">
        <dt>{t('settings.server.providers.issuer')}</dt>
        <dd>
          <code className="server-setting-text">{p.issuer}</code>
        </dd>
        <dt>{t('settings.server.providers.clientId')}</dt>
        <dd>
          <code className="server-setting-text">{p.client_id}</code>
        </dd>
        {p.callback_url && (
          <>
            <dt>{t('settings.server.providers.callback')}</dt>
            <dd>
              <code className="server-setting-text">{p.callback_url}</code>
            </dd>
          </>
        )}
      </dl>
      <div className="server-setting-meta">
        <Badge tone={SECRET_TONE[secret] ?? 'neutral'}>{t(`settings.server.providers.secret.${secret}` as Key)}</Badge>
        {p.active && <Badge tone="success">{t('settings.server.providers.active')}</Badge>}
        {!readOnly && (
          <>
            <Button
              size="sm"
              data-provider-edit={p.id}
              disabled={disabled}
              aria-label={t('settings.server.providers.editNamed', { name: p.name })}
              onClick={onEdit}
            >
              {t('settings.server.edit')}
            </Button>
            <Button
              size="sm"
              disabled={disabled}
              aria-label={t('settings.server.providers.removeNamed', { name: p.name })}
              onClick={onRemove}
            >
              {t('settings.server.providers.remove')}
            </Button>
          </>
        )}
      </div>
    </>
  )
}

function useProviderSend(
  workspace: number,
  onBusy: (busy: boolean) => void,
  onDone: (list: SSOProviderList, id: string) => void,
  onList?: (list: SSOProviderList) => void,
  reviewed?: SSOProviderInfo,
  named = reviewed?.name,
) {
  const t = useT()
  const mounted = useMounted()
  const inflight = useRef(false)
  const [busy, setBusy] = useState(false)
  const [error, setError] = useState<{ code?: string; text: string } | null>(null)
  const send = async (id: string, method: 'PUT' | 'DELETE', body: Record<string, unknown>) => {
    if (inflight.current) return
    inflight.current = true
    const mine = sameLogin()
    setBusy(true)
    onBusy(true)
    setError(null)
    try {
      if (reviewed) {
        const now = await loadProviders(workspace)
        if (saved(now.providers.find((p) => p.id === id)) !== saved(reviewed)) {
          onList?.(now)
          if (mine() && mounted.current)
            setError({ text: t('settings.server.providers.changedElsewhere', { name: reviewed.name }) })
          return
        }
      }
      const list = await api<SSOProviderList>(`${ssoProvidersPath(workspace)}/${id}`, { method, body })
      if (mine() && mounted.current) onDone(list, id)
    } catch (e) {
      const code = e instanceof ApiError ? e.code : undefined
      if (code === CHANGED_CODE && onList) {
        const now = await loadProviders(workspace).catch(() => null)
        if (now && mine()) onList(now)
      }
      if (mine() && mounted.current)
        setError({
          code,
          text:
            code === CHANGED_CODE && named
              ? t('settings.server.providers.changedElsewhere', { name: named })
              : refusalText(e),
        })
    } finally {
      inflight.current = false
      onBusy(false)
      if (mounted.current) setBusy(false)
    }
  }
  return { busy, error, send }
}

function ProviderForm({
  workspace,
  publicUrl,
  existing,
  taken = [],
  onBusy,
  onDone,
  onList,
  onCancel,
}: {
  workspace: number
  publicUrl: string
  existing?: SSOProviderInfo
  taken?: string[]
  onBusy: (busy: boolean) => void
  onDone: (list: SSOProviderList, id: string) => void
  onList: (list: SSOProviderList) => void
  onCancel: () => void
}) {
  const t = useT()
  const reauth = useReauth()
  const trustHint = useId()
  const form = useRef<HTMLFormElement>(null)
  const [id, setId] = useState('')
  const [name, setName] = useState(existing?.name ?? '')
  const [issuer, setIssuer] = useState(existing?.issuer ?? '')
  const [clientId, setClientId] = useState(existing?.client_id ?? '')
  const [secret, setSecret] = useState('')
  const savedScopes = existing?.scopes.join(' ') ?? ''
  const [scopes, setScopes] = useState(savedScopes)
  const [trustEmail, setTrustEmail] = useState(existing?.trust_email ?? false)
  const [reviewed] = useState(existing)
  const [rotating, setRotating] = useState(false)
  const sending = useProviderSend(workspace, onBusy, onDone, onList, reviewed)

  useLayoutEffect(() => {
    form.current?.querySelector<HTMLElement>('input:not([readonly])')?.focus()
  }, [])

  const target = existing?.id ?? id.trim()
  const callback = publicUrl && ID_PATTERN.test(target) ? `${publicUrl}/api/sso/${target}/callback` : ''
  const scopeList = existing && scopes === savedScopes ? existing.scopes : splitScopes(scopes)
  const idTaken = !existing && taken.includes(target)
  const secretNeeded =
    rotating ||
    existing?.client_secret !== 'set' ||
    issuer.trim() !== existing.issuer ||
    clientId.trim() !== existing.client_id
  const edited =
    !existing ||
    secret !== '' ||
    name.trim() !== existing.name ||
    issuer.trim() !== existing.issuer ||
    clientId.trim() !== existing.client_id ||
    scopeList.join(' ') !== savedScopes ||
    trustEmail !== existing.trust_email
  const filled =
    name.trim() !== '' &&
    issuer.trim() !== '' &&
    clientId.trim() !== '' &&
    (existing || (ID_PATTERN.test(target) && !idTaken))
  const ready = Boolean(filled) && reauth.ready && edited && (!secretNeeded || secret !== '')

  const submit = (e: FormEvent) => {
    e.preventDefault()
    if (!ready) return
    const { password, code } = reauth.take()
    const sent = secret
    if (sent !== '') setRotating(true)
    setSecret('')
    const body: SSOProviderSave = {
      name: name.trim(),
      issuer: issuer.trim(),
      client_id: clientId.trim(),
      trust_email: trustEmail,
      password,
      revision: reviewed?.revision ?? '',
      ...(code ? { code } : {}),
      ...(scopeList.length > 0 ? { scopes: scopeList } : {}),
      ...(sent !== '' ? { client_secret: sent } : {}),
    }
    void sending.send(target, 'PUT', body)
  }

  return (
    <form ref={form} className="server-edit server-provider-form" onSubmit={submit} noValidate>
      <div>
        <p className="server-setting-label">{t('settings.server.providers.callback')}</p>
        <p className="settings-muted">
          {t(existing ? 'settings.server.providers.callbackEditHint' : 'settings.server.providers.callbackHint')}
        </p>
        {callback && <CopyField value={callback} label={t('settings.server.providers.callback')} />}
      </div>
      {!existing && (
        <Field
          label={t('settings.server.providers.id')}
          hint={t('settings.server.providers.idHint')}
          error={idTaken ? t('settings.server.providers.idTaken') : undefined}
        >
          <Input
            value={id}
            onChange={(e) => setId(e.target.value)}
            autoCapitalize="none"
            autoComplete="off"
            spellCheck={false}
          />
        </Field>
      )}
      <Field label={t('settings.server.providers.name')}>
        <Input value={name} onChange={(e) => setName(e.target.value)} autoComplete="off" />
      </Field>
      <Field label={t('settings.server.providers.issuer')} hint={t('settings.server.providers.issuerHint')}>
        <Input
          value={issuer}
          onChange={(e) => setIssuer(e.target.value)}
          autoCapitalize="none"
          autoComplete="off"
          spellCheck={false}
        />
      </Field>
      <Field label={t('settings.server.providers.clientId')} hint={t('settings.server.providers.clientIdHint')}>
        <Input
          value={clientId}
          onChange={(e) => setClientId(e.target.value)}
          autoCapitalize="none"
          autoComplete="off"
          spellCheck={false}
        />
      </Field>
      <Field
        label={t('settings.server.providers.clientSecret')}
        hint={t(secretNeeded ? 'settings.server.providers.secretRequired' : 'settings.server.providers.secretKept')}
      >
        <Input
          type="password"
          value={secret}
          onChange={(e) => setSecret(e.target.value)}
          autoComplete="new-password"
          autoCapitalize="none"
          spellCheck={false}
        />
      </Field>
      <Field label={t('settings.server.providers.scopes')} hint={t('settings.server.providers.scopesHint')}>
        <Input
          value={scopes}
          onChange={(e) => setScopes(e.target.value)}
          autoCapitalize="none"
          autoComplete="off"
          spellCheck={false}
        />
      </Field>
      <Switch
        label={t('settings.server.providers.trustEmail')}
        checked={trustEmail}
        aria-describedby={trustHint}
        onChange={(e) => setTrustEmail(e.target.checked)}
      />
      <p id={trustHint} className="settings-muted">
        {t('settings.server.providers.trustEmailHint')}
      </p>
      <div className="server-edit-prove">
        <p className="settings-muted">{t('settings.server.proveHint')}</p>
        {reauth.fields}
        <Alert error={sending.error?.text} />
      </div>
      <div className="server-edit-actions">
        <Button type="submit" variant="primary" loading={sending.busy} disabled={!ready}>
          {t('settings.server.save')}
        </Button>
        <Button variant="ghost" disabled={sending.busy} onClick={onCancel}>
          {t('common.cancel')}
        </Button>
      </div>
    </form>
  )
}

function ProviderRemove({
  workspace,
  provider: p,
  onBusy,
  onDone,
  onList,
  onCancel,
}: {
  workspace: number
  provider: SSOProviderInfo
  onBusy: (busy: boolean) => void
  onDone: (list: SSOProviderList, id: string) => void
  onList: (list: SSOProviderList) => void
  onCancel: () => void
}) {
  const t = useT()
  const reauth = useReauth()
  const sending = useProviderSend(workspace, onBusy, onDone, onList, undefined, p.name)
  const submit = (e: FormEvent) => {
    e.preventDefault()
    if (!reauth.ready) return
    const { password, code } = reauth.take()
    void sending.send(p.id, 'DELETE', { password, revision: p.revision, ...(code ? { code } : {}) })
  }
  return (
    <form className="server-edit server-provider-form" onSubmit={submit} noValidate>
      <p className="server-setting-label">{t('settings.server.providers.removeTitle', { name: p.name })}</p>
      <p className="settings-muted">{t('settings.server.providers.removeBody')}</p>
      <div className="server-edit-prove">
        <p className="settings-muted">{t('settings.server.proveHint')}</p>
        {reauth.fields}
        <Alert error={sending.error?.text} />
      </div>
      <div className="server-edit-actions">
        <Button type="submit" variant="danger" loading={sending.busy} disabled={!reauth.ready}>
          {t('settings.server.providers.remove')}
        </Button>
        <Button variant="ghost" disabled={sending.busy} onClick={onCancel}>
          {t('common.cancel')}
        </Button>
      </div>
    </form>
  )
}
