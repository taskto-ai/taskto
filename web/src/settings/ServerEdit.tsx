import { type FormEvent, useEffect, useId, useRef, useState } from 'react'
import {
  ApiError,
  api,
  errorText,
  type Me,
  type ServerSetting,
  type ServerSettings,
  type ServerSettingsImpact,
  type ServerSettingsSave,
  type SettingsReceipt,
  serverSettingsImpactPath,
  serverSettingsPath,
} from '../api'
import { has, type Key, t as translate, useT } from '../i18n'
import { useMounted } from '../mounted'
import { browserLogin } from '../offline/pendingSignOut'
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
import { ImpactBody, labelOf, needsAsk, shortens } from './ServerImpact'
import { notInstalled } from './ServerInstall'
import { choicesOf, firstSave, infoOf, ModelNote, ModelRows, useOptionLabel } from './ServerModels'
import { useSizeText, useValueWords } from './ServerValue'
import { useServerHelp } from './serverHelp'
import {
  CHANGED_CODE,
  CHOICES,
  EGRESS_SETTINGS,
  GALLERY_SETTINGS,
  IMPACT_PREVIEWED,
  PHRASE,
  parseSize,
  RAISE_ONLY,
  REAUTH_CODES,
  STALE_CODE,
  valueKind,
} from './serverSettings'

const REASONED = [
  'server_setting_invalid',
  'server_setting_confirmation',
  'server_setting_gallery_unverified',
  'server_restart_refused',
]

export function refusalText(e: unknown): string {
  if (e instanceof ApiError && e.code !== undefined && REASONED.includes(e.code)) {
    const key = `errors.${e.code}_reason.${String(e.params?.reason)}`
    if (has(key)) return translate(key as Key, e.params)
  }
  return errorText(e)
}

type Failure = { code?: string; text: string; setting?: string; reason?: string }
type Fresh = { replaced: true } | { replaced: false; failure?: Failure; moved?: { name: string; value: string } }

const failureOf = (e: unknown): Failure => ({
  code: e instanceof ApiError ? e.code : undefined,
  text: refusalText(e),
  setting: e instanceof ApiError && typeof e.params?.setting === 'string' ? e.params.setting : undefined,
  reason: e instanceof ApiError && typeof e.params?.reason === 'string' ? e.params.reason : undefined,
})

const DAYS_HINTS: Readonly<Record<string, Key>> = {
  account_deletion_days: 'settings.server.graceHint',
  access_token_max_days: 'settings.server.tokenCapHint',
}

const REMOVAL_TITLES: Readonly<Record<string, Key>> = {
  accounts: 'settings.server.impact.accountsTitle',
  sessions: 'settings.server.impact.sessionsTitle',
  access_tokens: 'settings.server.impact.tokensTitle',
}

const removalTitle = (impact: ServerSettingsImpact): Key => {
  const [first] = impact.removals
  const same = first !== undefined && impact.removals.every((r) => r.unit === first.unit)
  return (same ? REMOVAL_TITLES[first.unit] : undefined) ?? 'settings.server.impact.removeTitle'
}

const draftOf = (m: ServerSetting) => (m.secret ? '' : m.value)
const changedIn = (m: ServerSetting, draft: string, opened: string) =>
  m.secret ? draft !== '' : (draft !== opened && draft.trim() !== opened) || firstSave(m, draft)
const clearable = (m: ServerSetting) => (m.secret ? m.value === 'set' : m.source === 'screen') || m.saved_ignored
const choiceValues = (m: ServerSetting) => [...new Set([...(CHOICES[m.name] ?? []), m.value])]
const nameOf = (t: ReturnType<typeof useT>, m: ServerSetting) => labelOf(t, m.name)

function Control({
  member: m,
  draft,
  error,
  frozen,
  onChange,
}: {
  member: ServerSetting
  draft: string
  error: string | undefined
  frozen: boolean
  onChange: (value: string) => void
}) {
  const t = useT()
  const sizeText = useSizeText()
  const optionLabel = useOptionLabel()
  const words = useValueWords()
  const kind = valueKind(m.name)
  const label = nameOf(t, m)
  const help = useServerHelp()(m.name)
  const helpId = useId()
  if (kind === 'model') {
    return (
      <>
        <Field label={label} hint={help} error={error}>
          <Select value={draft} disabled={frozen} onChange={(e) => onChange(e.target.value)}>
            {choicesOf(m).map((v) => (
              <option key={v} value={v} disabled={infoOf(m, v)?.state === 'unavailable' && v !== m.value}>
                {optionLabel(v, infoOf(m, v))}
              </option>
            ))}
          </Select>
        </Field>
        <ModelRows setting={m} />
        <ModelNote setting={m} draft={draft} />
      </>
    )
  }
  if (kind === 'switch') {
    return (
      <>
        <Switch
          label={label}
          checked={draft === 'true'}
          disabled={frozen}
          aria-describedby={help ? helpId : undefined}
          onChange={(e) => onChange(String(e.target.checked))}
        />
        {help && (
          <p className="ui-field-hint" id={helpId}>
            {help}
          </p>
        )}
        {m.restart_required && <p className="ui-field-hint">{t('settings.server.restart')}</p>}
        <Alert error={error} />
      </>
    )
  }
  const parsed = kind === 'size' ? parseSize(draft.trim()) : null
  const hint = [
    help ?? null,
    m.secret ? t('settings.server.secretHint') : null,
    kind === 'size' ? (parsed !== null ? sizeText(parsed) : t('settings.server.sizeHint')) : null,
    kind === 'days' ? t(DAYS_HINTS[m.name] ?? 'settings.server.daysHint') : null,
    kind === 'count' ? t('settings.server.countHint') : null,
    kind === 'minutes'
      ? t(m.name === 'session_idle_timeout' ? 'settings.server.idleHint' : 'settings.server.lifetimeHint')
      : null,
    RAISE_ONLY.includes(m.name) ? t('settings.server.raiseOnly') : null,
    EGRESS_SETTINGS.includes(m.name) ? t('settings.server.egressHint') : null,
    m.name === 'app_gallery_url' ? t('settings.server.gallery.hint') : null,
    m.restart_required ? t('settings.server.restart') : null,
  ]
    .filter(Boolean)
    .join(' ')
  return (
    <Field label={label} hint={hint || undefined} error={error}>
      {kind === 'choice' ? (
        <Select value={draft} disabled={frozen} onChange={(e) => onChange(e.target.value)}>
          {choiceValues(m).map((v) => (
            <option key={v} value={v} disabled={v === 'container' && notInstalled(m) && v !== m.value}>
              {words({ ...m, value: v }) ?? v}
            </option>
          ))}
        </Select>
      ) : (
        <Input
          type={m.secret ? 'password' : kind === 'number' ? 'number' : 'text'}
          inputMode={
            kind === 'number' || kind === 'minutes' || kind === 'count' || m.name === 'account_deletion_days'
              ? 'numeric'
              : undefined
          }
          value={draft}
          readOnly={frozen}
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
  const [frozen, setFrozen] = useState(false)
  const seen = useRef<Record<string, string>>(Object.fromEntries(members.map((m) => [m.name, m.value])))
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

  const checkFresh = async (changes: { name: string }[]): Promise<Fresh> => {
    const marker = browserLogin()?.session
    let read: ServerSettings | null = null
    let failed: unknown
    try {
      read = await api<ServerSettings>(serverSettingsPath(workspace))
    } catch (e) {
      failed = e
    }
    if (marker) {
      try {
        const me = await api<Me>('/api/me')
        if (me.session !== undefined && me.session !== marker) return { replaced: true }
      } catch (e) {
        failed ??= e
      }
    }
    if (failed !== undefined || read === null) return { replaced: false, failure: failureOf(failed) }
    for (const c of changes) {
      const current = read.settings.find((x) => x.name === c.name)?.value
      if (current !== undefined && current !== seen.current[c.name]) {
        return {
          replaced: false,
          moved: { name: c.name, value: current },
          failure: {
            text: t('settings.server.changedElsewhere', { name: labelOf(t, c.name), value: current }),
            setting: c.name,
          },
        }
      }
    }
    return { replaced: false }
  }

  const refused = (e: unknown): Failure => {
    const current = e instanceof ApiError ? e.params?.current : undefined
    const failure = failureOf(e)
    if (failure.code !== CHANGED_CODE || failure.setting === undefined || typeof current !== 'string') return failure
    seen.current[failure.setting] = current
    return {
      ...failure,
      text: t('settings.server.changedSince', { name: labelOf(t, failure.setting), value: current }),
    }
  }

  const typed = (drafts[s.name] ?? '').trim()
  const shown = proxy.check?.forClear || proxy.check?.value === typed ? proxy.check : null
  const forSave = shown && !shown.forClear ? shown : null
  const forClear = shown?.forClear ? shown : null
  const needPhrase = askPhrase || (shown?.preview.widens ?? false)

  const dropPhrase = () => {
    setPhrase('')
    setAskPhrase(false)
  }

  const send = async (clear: boolean) => {
    if (inflight.current || locked) return
    const kept = clear ? forClear : forSave
    const checked = kept?.mine() ? kept : null
    if (proxies && !checked) {
      setFailure(null)
      dropPhrase()
      await proxy.run(clear ? '' : typed, clear)
      return
    }
    if (checked && unusableChain(checked)) return
    inflight.current = true
    setFrozen(true)
    const mine = sameLogin()
    try {
      const changes = (clear ? clearing : members)
        .filter((m) => (clear ? clearable(m) : changedIn(m, drafts[m.name] ?? '', opened[m.name] ?? '')))
        .map((m) => ({
          name: m.name,
          value: clear ? null : m.secret ? (drafts[m.name] ?? '') : (drafts[m.name] ?? '').trim(),
          ...(seen.current[m.name] !== undefined ? { expected: seen.current[m.name] } : {}),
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
            if (mine()) setFailure(refused(e))
            return
          }
          setBusy(false)
          onBusy(false)
          if (!mine() || !mounted.current) return
          if (stale && !shortens(impact)) return
          if (needsAsk(impact)) {
            const removes = shortens(impact)
            const yes = await confirm({
              title: t(removes ? removalTitle(impact) : 'settings.server.impact.overTitle'),
              body: <ImpactBody impact={impact} stale={stale} />,
              confirmLabel: t(removes ? 'settings.server.impact.removeConfirm' : 'settings.server.impact.overConfirm'),
              tone: removes ? 'danger' : 'primary',
            })
            if (!yes || !mine()) return
          }
          if (shortens(impact)) receipts = impact.receipts
          else {
            const fresh = await checkFresh(changes)
            if (!mine() || !mounted.current) return
            if (fresh.replaced) return
            if (fresh.failure) {
              if (fresh.moved) seen.current[fresh.moved.name] = fresh.moved.value
              setFailure(fresh.failure)
              return
            }
          }
        }
        const body: ServerSettingsSave = { changes }
        if (receipts) body.receipts = receipts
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
          const next = refused(e)
          if (next.code === 'server_setting_confirmation') {
            if (next.reason === 'phrase' && (!proxies || shown?.preview.widens)) setAskPhrase(true)
            else proxy.forget()
          }
          setFailure(next)
          return
        }
      }
    } finally {
      inflight.current = false
      onBusy(false)
      if (mounted.current) {
        setBusy(false)
        setFrozen(false)
      }
    }
  }

  const retryModel = async () => {
    if (inflight.current || locked) return
    inflight.current = true
    setBusy(true)
    onBusy(true)
    const mine = sameLogin()
    try {
      const list = await api<ServerSettings>(`${serverSettingsPath(workspace)}/model-retry`, {
        method: 'POST',
        body: { setting: s.name, model: s.value },
      })
      if (mine() && mounted.current)
        onSaved(
          list,
          list.settings.find((x) => x.name === s.name),
        )
    } catch (e) {
      if (mine() && mounted.current)
        setFailure(
          e instanceof ApiError && e.code === CHANGED_CODE
            ? { text: t('settings.server.model.retryChanged') }
            : failureOf(e),
        )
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

  const showProof = guarded && (!proxies || shown !== null)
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
    : gallery && members.some((m) => m.name === 'app_gallery_url')
      ? 'settings.server.gallery.off'
      : proxies && forClear
        ? 'settings.server.proxies.confirmDefault'
        : 'settings.server.useDefault'
  const canClear = members.some(clearable)
  const alsoCleared = withIgnored ? ignoredWith.map((m) => nameOf(t, m)).join(', ') : ''

  return (
    <>
      <form ref={form} className="server-edit" onSubmit={submit} noValidate>
        {proxies && <p className="settings-muted">{t('settings.server.proxies.intro')}</p>}
        {s.name === 'public_url' && <p className="settings-muted">{t('settings.server.publicUrl.body')}</p>}
        {members.map((m) => (
          <Control
            key={m.name}
            member={m}
            draft={drafts[m.name] ?? ''}
            error={errorAt(m)}
            frozen={frozen}
            onChange={(value) => {
              if (inflight.current) return
              if (proxies && m === s) {
                proxy.forget()
                dropPhrase()
              }
              setDrafts((was) => ({ ...was, [m.name]: value }))
            }}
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
        {showProof && (
          <div className="server-edit-prove">
            <p className="settings-muted">{t('settings.server.proveHint')}</p>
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
            {reauth.fields}
          </div>
        )}
        {(atPrompt || (atPhrase && !(showProof && atPhraseBox))) && <Alert error={failure?.text} />}
        {infoOf(s, s.value)?.state === 'failed' && drafts[s.name] === s.value && (
          <Button type="button" disabled={busy || locked} onClick={() => void retryModel()}>
            {t('settings.server.model.retryButton')}
          </Button>
        )}
        {!changed && <p className="settings-muted">{t('settings.server.nothingChanged')}</p>}
        {changed && guarded && !proven && (!proxies || forSave) && (
          <p className="settings-muted">{t('settings.server.proofNeeded')}</p>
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
