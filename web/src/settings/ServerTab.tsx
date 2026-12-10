import { useId, useLayoutEffect, useRef, useState } from 'react'
import { ApiError, api, errorText, type ServerSetting, type ServerSettings, serverSettingsPath } from '../api'
import { type Key, useFormat, useT } from '../i18n'
import { useLoad } from '../load'
import { sameLogin } from '../session'
import { Badge } from '../ui/Badge'
import { Button } from '../ui/Button'
import { Notice } from '../ui/Notice'
import { Panel } from '../ui/Panel'
import { onSettingFocusRequest, takeSettingFocus } from './focusRequest'
import { PasswordSwitch } from './PasswordSwitch'
import { Alert, Loading, Section, SettingsTab } from './parts'
import { SettingEditor } from './ServerEdit'
import { ServerMailTest } from './ServerMailTest'
import { chosenNotReady, infoOf, isDownloading, ModelValue, type Polled, useModelRefresh } from './ServerModels'
import { jumpTo, providersAnchor, providersFileAnchor, SignInProviders } from './SignInProviders'
import { useServerHelp } from './serverHelp'
import {
  blankWord,
  CHOICES,
  COMPANIONS,
  groupOf,
  ignoredTogether,
  isSettingName,
  parseSize,
  type SettingGroup,
  valueKind,
} from './serverSettings'
import './Server.css'

const PASSWORD_SWITCH = 'disable_password_login'
const EMAIL_ORDER = [
  'public_url',
  'push_contact',
  'smtp_host',
  'smtp_port',
  'smtp_security',
  'smtp_username',
  'smtp_password',
  'smtp_from',
]

function loadSettings(workspace: number): Promise<ServerSettings | 'forbidden'> {
  const mine = sameLogin()
  return api<ServerSettings>(serverSettingsPath(workspace)).then(
    (answer) => (mine() ? answer : loadSettings(workspace)),
    (e: unknown) => {
      if (!mine()) return loadSettings(workspace)
      if (e instanceof ApiError && e.status === 403) return 'forbidden' as const
      throw e
    },
  )
}

type Note = { name: string; restart: boolean }

export function ServerTab({
  workspace,
  session,
  groups,
}: {
  workspace: number
  session?: string
  groups: readonly SettingGroup[]
}) {
  const t = useT()
  const scope = useId()
  const settings = useLoad(() => loadSettings(workspace), [workspace])
  const [saved, setSaved] = useState<{ workspace: number; list: ServerSettings; count: number } | null>(null)
  const [saving, setSaving] = useState(false)
  const [note, setNote] = useState<Note | null>(null)
  const [polled, setPolled] = useState<Polled | null>(null)
  const [watching, setWatching] = useState(false)
  const generation = useRef(0)
  const fresh = saved?.workspace === workspace ? saved : null
  const loaded = fresh ? fresh.list.settings : settings.data === 'forbidden' ? undefined : settings.data?.settings
  const models = polled?.workspace === workspace ? polled.models : undefined
  const list = models ? loaded?.map((s) => (s.models && models[s.name] ? { ...s, models: models[s.name] } : s)) : loaded
  useModelRefresh({
    workspace,
    on: watching || (list !== undefined && isDownloading(list)),
    generation,
    onRefreshed: (answer) => {
      setPolled(answer)
      setWatching(false)
    },
  })
  const onSaved = (answer: ServerSettings, item: ServerSetting | undefined) => {
    generation.current += 1
    setSaved((was) => ({ workspace, list: answer, count: (was?.count ?? 0) + 1 }))
    setNote(item ? { name: item.name, restart: item.pending_restart } : null)
    setPolled(null)
    setWatching(chosenNotReady(item))
  }
  const only = groups.length === 1 ? groups[0] : undefined
  const publicURL = list?.find((s) => s.name === 'public_url')
  const hasHost = list?.some((s) => s.name === 'smtp_host' && s.value !== '') ?? false
  return (
    <SettingsTab
      title={only ? t(`settings.server.groups.${only}`) : t('settings.server.title')}
      help={only ? t(`settings.server.intros.${only}`) : t('settings.server.intro')}
    >
      <Alert error={settings.error} />
      {settings.data === undefined && !settings.error && <Loading lines={6} />}
      {settings.data === 'forbidden' && <Notice tone="neutral">{t('settings.server.forbidden')}</Notice>}
      {list &&
        groups.map((group) => {
          const rows = list.filter(
            (s) =>
              groupOf(s.group) === group &&
              !(group === 'email' && s.name === 'smtp_password_file' && list.some((x) => x.name === 'smtp_password')),
          )
          if (group === 'email')
            rows.sort(
              (a, b) =>
                (EMAIL_ORDER.indexOf(a.name) < 0 ? EMAIL_ORDER.length : EMAIL_ORDER.indexOf(a.name)) -
                (EMAIL_ORDER.indexOf(b.name) < 0 ? EMAIL_ORDER.length : EMAIL_ORDER.indexOf(b.name)),
            )
          if (rows.length === 0 && !only) return null
          return (
            <Section key={group} title={only ? undefined : t(`settings.server.groups.${group}`)}>
              <Panel>
                <ul className="server-settings">
                  {rows.map((s) => (
                    <SettingRow
                      key={s.name}
                      setting={s}
                      companions={(COMPANIONS[s.name] ?? [])
                        .map((name) => list.find((x) => x.name === name))
                        .filter((x): x is ServerSetting => x?.editable === true)}
                      ignoredWith={list.filter(
                        (x) =>
                          ignoredTogether(x.name) === ignoredTogether(s.name) &&
                          x.name !== s.name &&
                          x.saved_ignored &&
                          x.editable &&
                          !(COMPANIONS[s.name] ?? []).includes(x.name),
                      )}
                      scope={scope}
                      workspace={workspace}
                      session={session}
                      locked={saving}
                      note={note?.name === s.name ? note : null}
                      onBusy={setSaving}
                      onSaved={onSaved}
                    />
                  ))}
                </ul>
                {group === 'email' && (
                  <ServerMailTest key={fresh?.count ?? 0} workspace={workspace} configured={hasHost} />
                )}
              </Panel>
              {group === 'signin' && (
                <SignInProviders
                  scope={scope}
                  workspace={workspace}
                  saves={fresh?.count ?? 0}
                  locked={saving}
                  onBusy={setSaving}
                  publicURLPending={Boolean(publicURL?.value && publicURL.pending_restart)}
                />
              )}
            </Section>
          )
        })}
    </SettingsTab>
  )
}

function SettingRow({
  setting: s,
  companions,
  ignoredWith,
  scope,
  workspace,
  session,
  locked,
  note,
  onBusy,
  onSaved,
}: {
  setting: ServerSetting
  companions: ServerSetting[]
  ignoredWith: ServerSetting[]
  scope: string
  workspace: number
  session?: string
  locked: boolean
  note: Note | null
  onBusy: (busy: boolean) => void
  onSaved: (list: ServerSettings, saved: ServerSetting | undefined) => void
}) {
  const t = useT()
  const [open, setOpen] = useState(false)
  const [retrying, setRetrying] = useState(false)
  const [retryError, setRetryError] = useState('')
  const retry = async () => {
    if (locked || retrying) return
    setRetrying(true)
    setRetryError('')
    onBusy(true)
    const mine = sameLogin()
    try {
      const list = await api<ServerSettings>(`${serverSettingsPath(workspace)}/model-retry`, {
        method: 'POST',
        body: { setting: s.name, model: s.value },
      })
      if (mine())
        onSaved(
          list,
          list.settings.find((item) => item.name === s.name),
        )
    } catch (e) {
      if (mine())
        setRetryError(
          e instanceof ApiError && e.code === 'server_setting_changed'
            ? t('settings.server.model.retryChanged')
            : errorText(e),
        )
    } finally {
      setRetrying(false)
      onBusy(false)
    }
  }

  const edit = useRef<HTMLButtonElement>(null)
  const wasOpen = useRef(false)
  useLayoutEffect(() => {
    if (wasOpen.current && !open) edit.current?.focus()
    wasOpen.current = open
  }, [open])
  const help = useServerHelp()(s.name)
  const row = useRef<HTMLLIElement>(null)
  useLayoutEffect(() => {
    const focusIfAsked = () => {
      if (!takeSettingFocus(workspace, s.name)) return
      row.current?.scrollIntoView?.()
      row.current?.focus()
    }
    focusIfAsked()
    let later: ReturnType<typeof setTimeout> | undefined
    const stop = onSettingFocusRequest(() => {
      clearTimeout(later)
      later = setTimeout(focusIfAsked, 0)
    })
    return () => {
      stop()
      clearTimeout(later)
    }
  }, [workspace, s.name])
  const label = isSettingName(s.name) ? t(`settings.server.names.${s.name}`) : s.name
  const notes = [
    sourceText(t, s),
    s.name === 'smtp_password' &&
      t(s.source === 'host' ? 'settings.server.mailPassword.host' : 'settings.server.mailPassword.screen'),
    !s.editable && t('settings.server.readOnly'),
    s.name === PASSWORD_SWITCH && s.source === 'host' && !s.editable && t('settings.server.passwordSwitch.hostOwned'),
    s.restart_required && t('settings.server.restart'),
  ].filter((x): x is string => typeof x === 'string')
  return (
    <li
      ref={row}
      tabIndex={-1}
      id={s.name === 'sso_providers' ? providersFileAnchor(scope) : undefined}
      className="server-setting"
      data-open={open || undefined}
    >
      <div className="server-setting-name">
        <span className="server-setting-label">{label}</span>
        {help && <p className="server-setting-help">{help}</p>}
        {s.name === 'sso_providers' && (
          <a href={`#${providersAnchor(scope)}`} onClick={jumpTo(providersAnchor(scope))}>
            {t('settings.server.providers.editList')}
          </a>
        )}
        <div className="server-setting-meta">
          <code className="server-setting-key">{s.name}</code>
          {notes.map((n, i) => (
            <span key={n} className={i === 0 ? 'server-setting-source' : 'server-setting-fact'}>
              {n}
            </span>
          ))}
          {s.pending_restart && <Badge tone="warning">{t('settings.server.pending')}</Badge>}
          {s.saved_ignored && <Badge tone="warning">{t('settings.server.ignored')}</Badge>}
        </div>
      </div>
      {!open && (
        <div className="server-setting-value">
          <Value setting={s} />
        </div>
      )}
      {!open && (
        <div className="server-setting-action">
          {!s.editable && infoOf(s, s.value)?.state === 'failed' && (
            <Button size="sm" disabled={locked} loading={retrying} onClick={() => void retry()}>
              {t('settings.server.model.retryButton')}
            </Button>
          )}
          {s.editable && (
            <Button
              ref={edit}
              size="sm"
              variant="ghost"
              icon="edit"
              disabled={locked}
              aria-label={t('settings.server.editSetting', { name: label })}
              onClick={() => setOpen(true)}
            >
              {t('settings.server.edit')}
            </Button>
          )}
        </div>
      )}
      {retryError && <Alert error={retryError} />}
      {open && (
        <div className="server-setting-editor">
          {s.name === PASSWORD_SWITCH ? (
            <PasswordSwitch
              setting={s}
              workspace={workspace}
              session={session}
              locked={locked}
              onBusy={onBusy}
              onCancel={() => setOpen(false)}
              onSaved={(list, item) => {
                setOpen(false)
                onSaved(list, item)
              }}
            />
          ) : (
            <SettingEditor
              setting={s}
              companions={companions}
              ignoredWith={ignoredWith}
              workspace={workspace}
              locked={locked}
              onBusy={onBusy}
              onCancel={() => setOpen(false)}
              onSaved={(list, item) => {
                setOpen(false)
                onSaved(list, item)
              }}
            />
          )}
        </div>
      )}
      {note && (
        <div className="server-setting-note">
          <Notice tone="success">{t(note.restart ? 'settings.server.savedRestart' : 'settings.server.saved')}</Notice>
        </div>
      )}
    </li>
  )
}

function sourceText(t: ReturnType<typeof useT>, s: ServerSetting): string {
  if (s.source === 'screen') return t('settings.server.source.screen')
  if (s.source !== 'host') return t('settings.server.source.default')
  if (s.host_source === 'flag' && s.flag) return t('settings.server.source.hostFlag', { name: `-${s.flag}` })
  if (s.host_source === 'env' && s.env) return t('settings.server.source.hostEnv', { name: s.env })
  if (s.host_source === 'file')
    return t('settings.server.source.hostFile', { name: s.flag?.replaceAll('-', '_') ?? s.name })
  return t('settings.server.source.host')
}

function Value({ setting: s }: { setting: ServerSetting }) {
  const t = useT()
  const f = useFormat()
  if (s.secret) return <>{t(s.value === 'set' ? 'settings.server.value.set' : 'settings.server.value.notSet')}</>
  if (valueKind(s.name) === 'model') return <ModelValue setting={s} />
  if (s.value === '') return <>{t(`settings.server.words.${blankWord(s.name)}`)}</>
  const kind = valueKind(s.name)
  if (kind === 'size') {
    const bytes = parseSize(s.value)
    if (bytes !== null) {
      return (
        <>
          {f.bytes(bytes)} <code className="server-setting-raw">{s.value}</code>
        </>
      )
    }
  }
  if (kind === 'days') {
    if (s.value === 'off') return <>{t('settings.server.value.forever')}</>
    if (/^\d+$/.test(s.value))
      return <>{f.number(Number(s.value), { style: 'unit', unit: 'day', unitDisplay: 'long' })}</>
  }
  if (kind === 'choice' && CHOICES[s.name]?.includes(s.value))
    return <>{t(`settings.server.choice.${s.value}` as Key)}</>
  if (kind === 'switch' && (s.value === 'true' || s.value === 'false')) {
    const on = s.name === PASSWORD_SWITCH ? s.value === 'false' : s.value === 'true'
    return <>{t(on ? 'settings.server.value.on' : 'settings.server.value.off')}</>
  }
  return <code className="server-setting-text">{s.value}</code>
}
