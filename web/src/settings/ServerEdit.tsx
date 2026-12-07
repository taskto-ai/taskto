import { type FormEvent, useEffect, useRef, useState } from 'react'
import {
  ApiError,
  api,
  errorText,
  type ServerSetting,
  type ServerSettings,
  type ServerSettingsImpact,
  type ServerSettingsSave,
  type SettingsReceipt,
  serverSettingsImpactPath,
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
import { Alert } from './parts'
import { ImpactBody, labelOf, needsAsk, shortens } from './ServerImpact'
import {
  CHOICES,
  IMPACT_PREVIEWED,
  PHRASE,
  parseSize,
  RAISE_ONLY,
  REAUTH_CODES,
  STALE_CODE,
  valueKind,
} from './serverSettings'

export function refusalText(e: unknown): string {
  if (e instanceof ApiError && (e.code === 'server_setting_invalid' || e.code === 'server_setting_confirmation')) {
    const key = `errors.${e.code}_reason.${String(e.params?.reason)}`
    if (has(key)) return translate(key as Key, e.params)
  }
  return errorText(e)
}

type Failure = { code?: string; text: string; setting?: string }

const failureOf = (e: unknown): Failure => ({
  code: e instanceof ApiError ? e.code : undefined,
  text: refusalText(e),
  setting: e instanceof ApiError && typeof e.params?.setting === 'string' ? e.params.setting : undefined,
})

const draftOf = (m: ServerSetting) => (m.secret ? '' : m.value)
const changedIn = (m: ServerSetting, draft: string, opened: string) =>
  m.secret ? draft !== '' : draft !== opened && draft.trim() !== opened
const clearable = (m: ServerSetting) => (m.secret ? m.value === 'set' : m.source === 'screen') || m.saved_ignored
const nameOf = (t: ReturnType<typeof useT>, m: ServerSetting) => labelOf(t, m.name)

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
    kind === 'days'
      ? t(m.name === 'account_deletion_days' ? 'settings.server.graceHint' : 'settings.server.daysHint')
      : null,
    RAISE_ONLY.includes(m.name) ? t('settings.server.raiseOnly') : null,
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
  const guarded = members.some((m) => m.guarded)
  const withIgnored = members.some((m) => m.saved_ignored)
  const clearing = withIgnored ? [...members, ...ignoredWith] : members

  useEffect(() => {
    form.current?.querySelector<HTMLElement>('select, input')?.focus()
  }, [])

  const send = async (clear: boolean) => {
    if (inflight.current || locked) return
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
      const previewed = changes.some((c) => IMPACT_PREVIEWED.includes(c.name))
      let stale = false
      setFailure(null)
      for (;;) {
        let receipts: SettingsReceipt[] | undefined
        if (previewed) {
          setBusy(true)
          onBusy(true)
          let impact: ServerSettingsImpact
          try {
            impact = await api<ServerSettingsImpact>(serverSettingsImpactPath(workspace), {
              method: 'POST',
              body: { changes },
            })
          } catch (e) {
            if (mine()) setFailure(failureOf(e))
            return
          }
          setBusy(false)
          onBusy(false)
          if (!mine() || !mounted.current) return
          if (needsAsk(impact)) {
            const removes = shortens(impact)
            const yes = await confirm({
              title: t(removes ? 'settings.server.impact.removeTitle' : 'settings.server.impact.overTitle'),
              body: <ImpactBody impact={impact} stale={stale} />,
              confirmLabel: t(removes ? 'settings.server.impact.removeConfirm' : 'settings.server.impact.overConfirm'),
              tone: removes ? 'danger' : 'primary',
            })
            if (!yes || !mine()) return
          }
          if (shortens(impact)) receipts = impact.receipts
        }
        const body: ServerSettingsSave = { changes }
        if (receipts) body.receipts = receipts
        if (guarded) {
          const { password, code } = reauth.take()
          body.password = password
          if (code) body.code = code
          if (phrase) body.confirm = phrase
        }
        setDrafts(Object.fromEntries(members.map((m) => [m.name, m.secret ? '' : (drafts[m.name] ?? '')])))
        setBusy(true)
        onBusy(true)
        try {
          const list = await api<ServerSettings>(serverSettingsPath(workspace), { method: 'PATCH', body })
          if (mine() && mounted.current)
            onSaved(
              list,
              list.settings.find((x) => x.name === s.name),
            )
          return
        } catch (e) {
          if (!mine() || !mounted.current) return
          if (previewed && e instanceof ApiError && e.code === STALE_CODE) {
            stale = true
            setFailure(failureOf(e))
            continue
          }
          if (e instanceof ApiError && e.code === 'server_setting_confirmation' && e.params?.reason === 'phrase')
            setAskPhrase(true)
          setFailure(failureOf(e))
          return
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
  const atValue = failure !== null && !atPrompt && !atPhrase ? failure : null
  const errorAt = (m: ServerSetting) =>
    atValue && (atValue.setting === m.name || (m === s && !members.some((x) => x.name === atValue.setting)))
      ? atValue.text
      : undefined
  const changed = members.some((m) => changedIn(m, drafts[m.name] ?? '', opened[m.name] ?? ''))
  const proven = !guarded || reauth.ready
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
        {guarded && (
          <div className="server-edit-prove">
            <p className="settings-muted">{t('settings.server.proveHint')}</p>
            {reauth.fields}
            {askPhrase && (
              <Field
                label={t('settings.server.phraseLabel')}
                hint={t('settings.server.phraseHint', { phrase: PHRASE })}
                error={atPhrase ? failure?.text : undefined}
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
            {(atPrompt || (atPhrase && !askPhrase)) && <Alert error={failure?.text} />}
          </div>
        )}
        <div className="server-edit-actions">
          <Button type="submit" variant="primary" loading={busy} disabled={!changed || !proven || locked}>
            {t('settings.server.save')}
          </Button>
          {canClear && (
            <Button type="button" disabled={busy || !proven || locked} onClick={() => void send(true)}>
              {t(
                members.some((m) => m.secret && clearable(m))
                  ? 'settings.server.clearSecret'
                  : 'settings.server.useDefault',
              )}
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
