import { type FormEvent, useEffect, useRef, useState } from 'react'
import {
  ApiError,
  api,
  errorText,
  type ServerSetting,
  type ServerSettings,
  type ServerSettingsSave,
  serverSettingsPath,
} from '../api'
import { has, type Key, t as translate, useFormat, useT } from '../i18n'
import { useMounted } from '../mounted'
import { sameLogin } from '../session'
import { Button } from '../ui/Button'
import { useConfirm } from '../ui/ConfirmDialog'
import { Field } from '../ui/Field'
import { Input } from '../ui/Input'
import { Select } from '../ui/Select'
import { Switch } from '../ui/Switch'
import { useReauth } from './ComputersTab'
import { ProxyResult, unusableChain, useProxyCheck } from './ProxyPreview'
import { Alert } from './parts'
import {
  CHOICES,
  EGRESS_SETTINGS,
  GALLERY_SETTINGS,
  isSettingName,
  PHRASE,
  parseSize,
  REAUTH_CODES,
  valueKind,
} from './serverSettings'

const REASONED = ['server_setting_invalid', 'server_setting_confirmation', 'server_setting_gallery_unverified']

export function refusalText(e: unknown): string {
  if (e instanceof ApiError && e.code !== undefined && REASONED.includes(e.code)) {
    const key = `errors.${e.code}_reason.${String(e.params?.reason)}`
    if (has(key)) return translate(key as Key, e.params)
  }
  return errorText(e)
}

type Failure = { code?: string; text: string; setting?: string; reason?: string }

const failureOf = (e: unknown): Failure => ({
  code: e instanceof ApiError ? e.code : undefined,
  text: refusalText(e),
  setting: e instanceof ApiError && typeof e.params?.setting === 'string' ? e.params.setting : undefined,
  reason: e instanceof ApiError && typeof e.params?.reason === 'string' ? e.params.reason : undefined,
})

const draftOf = (m: ServerSetting) => (m.secret ? '' : m.value)
const changedIn = (m: ServerSetting, draft: string, opened: string) =>
  m.secret ? draft !== '' : draft !== opened && draft.trim() !== opened
const clearable = (m: ServerSetting) => (m.secret ? m.value === 'set' : m.source === 'screen') || m.saved_ignored
const nameOf = (t: ReturnType<typeof useT>, m: ServerSetting) =>
  isSettingName(m.name) ? t(`settings.server.names.${m.name}`) : m.name

function Control({
  member: m,
  draft,
  error,
  onChange,
}: {
  member: ServerSetting
  draft: string
  error: string | undefined
  onChange: (value: string) => void
}) {
  const t = useT()
  const f = useFormat()
  const kind = valueKind(m.name)
  const label = nameOf(t, m)
  if (kind === 'switch') {
    return (
      <>
        <Switch label={label} checked={draft === 'true'} onChange={(e) => onChange(String(e.target.checked))} />
        <Alert error={error} />
      </>
    )
  }
  const parsed = kind === 'size' ? parseSize(draft.trim()) : null
  const hint = [
    m.secret ? t('settings.server.secretHint') : null,
    kind === 'size' ? (parsed !== null ? f.bytes(parsed) : t('settings.server.sizeHint')) : null,
    kind === 'days' ? t('settings.server.daysHint') : null,
    EGRESS_SETTINGS.includes(m.name) ? t('settings.server.egressHint') : null,
    m.name === 'app_gallery_url' ? t('settings.server.gallery.hint') : null,
    m.restart_required ? t('settings.server.restart') : null,
  ]
    .filter(Boolean)
    .join(' ')
  return (
    <Field label={label} hint={hint || undefined} error={error}>
      {kind === 'choice' ? (
        <Select value={draft} onChange={(e) => onChange(e.target.value)}>
          {(CHOICES[m.name] ?? []).map((v) => (
            <option key={v} value={v}>
              {t(`settings.server.choice.${v}` as Key)}
            </option>
          ))}
        </Select>
      ) : (
        <Input
          type={m.secret ? 'password' : kind === 'number' ? 'number' : 'text'}
          inputMode={kind === 'number' || kind === 'days' ? 'numeric' : undefined}
          value={draft}
          onChange={(e) => onChange(e.target.value)}
          autoComplete={m.secret ? 'new-password' : 'off'}
          autoCapitalize="none"
          spellCheck={false}
        />
      )}
    </Field>
  )
}

export function SettingEditor({
  setting: s,
  companions,
  ignoredWith,
  workspace,
  locked,
  onBusy,
  onSaved,
  onCancel,
}: {
  setting: ServerSetting
  companions: ServerSetting[]
  ignoredWith: ServerSetting[]
  workspace: number
  locked: boolean
  onBusy: (busy: boolean) => void
  onSaved: (list: ServerSettings, saved: ServerSetting | undefined) => void
  onCancel: () => void
}) {
  const t = useT()
  const mounted = useMounted()
  const inflight = useRef(false)
  const form = useRef<HTMLFormElement>(null)
  const reauth = useReauth()
  const [confirmDialog, confirm] = useConfirm()
  const members = [s, ...companions]
  const [drafts, setDrafts] = useState<Record<string, string>>(() =>
    Object.fromEntries(members.map((m) => [m.name, draftOf(m)])),
  )
  const [opened] = useState<Record<string, string>>(() => Object.fromEntries(members.map((m) => [m.name, draftOf(m)])))
  const [phrase, setPhrase] = useState('')
  const [askPhrase, setAskPhrase] = useState(false)
  const [busy, setBusy] = useState(false)
  const [failure, setFailure] = useState<Failure | null>(null)
  const proxies = s.name === 'trusted_proxies'
  const gallery = GALLERY_SETTINGS.includes(s.name)
  const proxy = useProxyCheck(workspace, (e) => setFailure(failureOf(e)))
  const guarded = members.some((m) => m.guarded)
  const withIgnored = members.some((m) => m.saved_ignored)
  const clearing = withIgnored ? [...members, ...ignoredWith] : members

  useEffect(() => {
    form.current?.querySelector<HTMLElement>('select, input')?.focus()
  }, [])

  const typed = (drafts[s.name] ?? '').trim()
  const shown = proxy.check?.forClear || proxy.check?.value === typed ? proxy.check : null
  const forSave = shown && !shown.forClear ? shown : null
  const forClear = shown?.forClear ? shown : null
  const needPhrase = askPhrase || (shown?.preview.widens ?? false)

  const send = async (clear: boolean) => {
    if (inflight.current || locked) return
    const checked = clear ? forClear : forSave
    if (proxies && !checked) {
      setFailure(null)
      await proxy.run(clear ? '' : typed, clear)
      return
    }
    if (checked && unusableChain(checked)) return
    inflight.current = true
    const mine = sameLogin()
    try {
      const changes = (clear ? clearing : members)
        .filter((m) => (clear ? clearable(m) : changedIn(m, drafts[m.name] ?? '', opened[m.name] ?? '')))
        .map((m) => ({
          name: m.name,
          value: clear ? null : m.secret ? (drafts[m.name] ?? '') : (drafts[m.name] ?? '').trim(),
        }))
      if (changes.length === 0) return
      if (changes.some((c) => c.name === 'public_url')) {
        const yes = await confirm({
          title: t('settings.server.publicUrl.title'),
          body: t('settings.server.publicUrl.body'),
          confirmLabel: t('settings.server.publicUrl.confirm'),
        })
        if (!yes || !mine() || !mounted.current) return
      }
      const body: ServerSettingsSave = { changes }
      if (guarded) {
        const { password, code } = reauth.take()
        body.password = password
        if (code) body.code = code
        if (phrase) body.confirm = phrase
      }
      if (checked) body.confirm_address = checked.preview.address
      setDrafts(Object.fromEntries(members.map((m) => [m.name, m.secret ? '' : (drafts[m.name] ?? '')])))
      setBusy(true)
      onBusy(true)
      setFailure(null)
      try {
        const list = await api<ServerSettings>(serverSettingsPath(workspace), { method: 'PATCH', body })
        if (mine() && mounted.current)
          onSaved(
            list,
            list.settings.find((x) => x.name === s.name),
          )
      } catch (e) {
        if (mine() && mounted.current) {
          const next = failureOf(e)
          if (next.code === 'server_setting_confirmation') {
            if (next.reason === 'phrase') setAskPhrase(true)
            else proxy.forget()
          }
          setFailure(next)
        }
      }
    } finally {
      inflight.current = false
      onBusy(false)
      if (mounted.current) setBusy(false)
    }
  }

  const submit = (e: FormEvent) => {
    e.preventDefault()
    void send(false)
  }

  const atPrompt = failure !== null && failure.code !== undefined && REAUTH_CODES.has(failure.code)
  const atPhrase = failure?.code === 'server_setting_confirmation'
  const atPhraseBox = atPhrase && failure?.reason === 'phrase' && needPhrase
  const atValue = failure !== null && !atPrompt && !atPhrase ? failure : null
  const errorAt = (m: ServerSetting) =>
    atValue && (atValue.setting === m.name || (m === s && !members.some((x) => x.name === atValue.setting)))
      ? atValue.text
      : undefined
  const changed = members.some((m) => changedIn(m, drafts[m.name] ?? '', opened[m.name] ?? ''))
  const proven = !guarded || reauth.ready
  const blocked = (checked: typeof shown) =>
    checked !== null && (unusableChain(checked) || !proven || (checked.preview.widens && phrase === ''))
  const saveLabel = proxies && !forSave ? 'settings.server.proxies.check' : 'settings.server.save'
  const clearLabel = members.some((m) => m.secret && clearable(m))
    ? 'settings.server.clearSecret'
    : gallery
      ? 'settings.server.gallery.off'
      : proxies && forClear
        ? 'settings.server.proxies.confirmDefault'
        : 'settings.server.useDefault'
  const canClear = members.some(clearable)
  const alsoCleared = withIgnored ? ignoredWith.map((m) => nameOf(t, m)).join(', ') : ''

  return (
    <>
      <form ref={form} className="server-edit" onSubmit={submit} noValidate>
        {members.map((m) => (
          <Control
            key={m.name}
            member={m}
            draft={drafts[m.name] ?? ''}
            error={errorAt(m)}
            onChange={(value) => setDrafts((was) => ({ ...was, [m.name]: value }))}
          />
        ))}
        {alsoCleared && (
          <p className="settings-muted">{t('settings.server.clearIgnoredHint', { names: alsoCleared })}</p>
        )}
        {shown && <ProxyResult check={shown} />}
        {busy && gallery && (
          <p className="settings-muted" role="status">
            {t('settings.server.gallery.checking')}
          </p>
        )}
        {guarded && (
          <div className="server-edit-prove">
            <p className="settings-muted">{t('settings.server.proveHint')}</p>
            {reauth.fields}
            {needPhrase && (
              <Field
                label={t('settings.server.phraseLabel')}
                hint={
                  shown?.preview.widens
                    ? t('settings.server.proxies.phraseHint', { phrase: shown.preview.phrase })
                    : t('settings.server.phraseHint', { phrase: PHRASE })
                }
                error={atPhraseBox ? failure?.text : undefined}
              >
                <Input
                  value={phrase}
                  onChange={(e) => setPhrase(e.target.value)}
                  autoComplete="off"
                  autoCapitalize="none"
                  spellCheck={false}
                />
              </Field>
            )}
            {(atPrompt || (atPhrase && !atPhraseBox)) && <Alert error={failure?.text} />}
          </div>
        )}
        <div className="server-edit-actions">
          <Button
            type="submit"
            variant="primary"
            loading={busy || (proxy.checking && !forClear)}
            disabled={!changed || locked || proxy.checking || (forSave ? blocked(forSave) : !proxies && !proven)}
          >
            {t(saveLabel)}
          </Button>
          {canClear && (
            <Button
              type="button"
              disabled={busy || locked || proxy.checking || (forClear ? blocked(forClear) : !proxies && !proven)}
              onClick={() => void send(true)}
            >
              {t(clearLabel)}
            </Button>
          )}
          <Button type="button" variant="ghost" disabled={busy} onClick={onCancel}>
            {t('common.cancel')}
          </Button>
        </div>
      </form>
      {confirmDialog}
    </>
  )
}
