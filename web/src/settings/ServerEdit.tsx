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
import { Alert } from './parts'
import { CHOICES, isSettingName, parseSize, phraseFor, REAUTH_CODES, valueKind } from './serverSettings'

export function refusalText(e: unknown): string {
  if (e instanceof ApiError && (e.code === 'server_setting_invalid' || e.code === 'server_setting_confirmation')) {
    const key = `errors.${e.code}_reason.${String(e.params?.reason)}`
    if (has(key)) return translate(key as Key, e.params)
  }
  return errorText(e)
}

type Failure = { code?: string; text: string }

export function SettingEditor({
  setting: s,
  workspace,
  onBusy,
  onSaved,
  onCancel,
}: {
  setting: ServerSetting
  workspace: number
  onBusy: (busy: boolean) => void
  onSaved: (list: ServerSettings, saved: ServerSetting | undefined) => void
  onCancel: () => void
}) {
  const t = useT()
  const f = useFormat()
  const mounted = useMounted()
  const inflight = useRef(false)
  const form = useRef<HTMLFormElement>(null)
  const reauth = useReauth()
  const [confirmDialog, confirm] = useConfirm()
  const [draft, setDraft] = useState(s.secret ? '' : s.value)
  const [phrase, setPhrase] = useState('')
  const [askPhrase, setAskPhrase] = useState(false)
  const [busy, setBusy] = useState(false)
  const [failure, setFailure] = useState<Failure | null>(null)
  const kind = valueKind(s.name)
  const label = isSettingName(s.name) ? t(`settings.server.names.${s.name}`) : s.name

  useEffect(() => {
    form.current?.querySelector<HTMLElement>('select, input')?.focus()
  }, [])

  const send = async (value: string | null) => {
    if (inflight.current) return
    inflight.current = true
    const mine = sameLogin()
    try {
      if (s.name === 'public_url') {
        const yes = await confirm({
          title: t('settings.server.publicUrl.title'),
          body: t('settings.server.publicUrl.body'),
          confirmLabel: t('settings.server.publicUrl.confirm'),
        })
        if (!yes || !mine() || !mounted.current) return
      }
      const body: ServerSettingsSave = { changes: [{ name: s.name, value }] }
      if (s.guarded) {
        const { password, code } = reauth.take()
        body.password = password
        if (code) body.code = code
        if (phrase) body.confirm = phrase
      }
      if (s.secret) setDraft('')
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
          const code = e instanceof ApiError ? e.code : undefined
          if (code === 'server_setting_confirmation') setAskPhrase(true)
          setFailure({ code, text: refusalText(e) })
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
    void send(kind === 'switch' ? draft : s.secret ? draft : draft.trim())
  }

  const atPrompt = failure !== null && failure.code !== undefined && REAUTH_CODES.has(failure.code)
  const atPhrase = failure?.code === 'server_setting_confirmation'
  const atValue = failure !== null && !atPrompt && !atPhrase ? failure.text : undefined
  const changed = s.secret ? draft !== '' : draft.trim() !== s.value
  const proven = !s.guarded || reauth.ready
  const canClear = s.secret ? s.value === 'set' : s.source === 'screen'
  const parsed = kind === 'size' ? parseSize(draft.trim()) : null
  const hint = [
    s.secret ? t('settings.server.secretHint') : null,
    kind === 'size' ? (parsed !== null ? f.bytes(parsed) : t('settings.server.sizeHint')) : null,
    kind === 'days' ? t('settings.server.daysHint') : null,
    s.restart_required ? t('settings.server.restart') : null,
  ]
    .filter(Boolean)
    .join(' ')

  return (
    <>
      <form ref={form} className="server-edit" onSubmit={submit} noValidate>
        {kind === 'switch' ? (
          <Switch label={label} checked={draft === 'true'} onChange={(e) => setDraft(String(e.target.checked))} />
        ) : (
          <Field label={label} hint={hint || undefined} error={atValue}>
            {kind === 'choice' ? (
              <Select value={draft} onChange={(e) => setDraft(e.target.value)}>
                {(CHOICES[s.name] ?? []).map((v) => (
                  <option key={v} value={v}>
                    {t(`settings.server.choice.${v}` as Key)}
                  </option>
                ))}
              </Select>
            ) : (
              <Input
                type={s.secret ? 'password' : kind === 'number' ? 'number' : 'text'}
                inputMode={kind === 'number' || kind === 'days' ? 'numeric' : undefined}
                value={draft}
                onChange={(e) => setDraft(e.target.value)}
                autoComplete={s.secret ? 'new-password' : 'off'}
                autoCapitalize="none"
                spellCheck={false}
              />
            )}
          </Field>
        )}
        {kind === 'switch' && atValue && <Alert error={atValue} />}
        {s.guarded && (
          <div className="server-edit-prove">
            <p className="settings-muted">{t('settings.server.proveHint')}</p>
            {reauth.fields}
            {askPhrase && (
              <Field
                label={t('settings.server.phraseLabel')}
                hint={t('settings.server.phraseHint', { phrase: phraseFor(s.name) })}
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
            {atPrompt && <Alert error={failure?.text} />}
          </div>
        )}
        <div className="server-edit-actions">
          <Button type="submit" variant="primary" loading={busy} disabled={!changed || !proven}>
            {t('settings.server.save')}
          </Button>
          {canClear && (
            <Button type="button" disabled={busy || !proven} onClick={() => void send(null)}>
              {t(s.secret ? 'settings.server.clearSecret' : 'settings.server.useDefault')}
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
