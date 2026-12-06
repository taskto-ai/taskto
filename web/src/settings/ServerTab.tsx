import { ApiError, api, type ServerSetting, type ServerSettings, serverSettingsPath } from '../api'
import { useFormat, useT } from '../i18n'
import { useLoad } from '../load'
import { sameLogin } from '../session'
import { Badge, type BadgeTone } from '../ui/Badge'
import { Notice } from '../ui/Notice'
import { Panel } from '../ui/Panel'
import { Alert, Loading, Section, SettingsTab } from './parts'
import { blankWord, groupOf, isSettingName, parseSize, SETTING_GROUPS, valueKind } from './serverSettings'
import './Server.css'

const SOURCE_TONE: Record<string, BadgeTone> = { default: 'neutral', host: 'info', screen: 'success' }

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

export function ServerTab({ workspace }: { workspace: number }) {
  const t = useT()
  const settings = useLoad(() => loadSettings(workspace), [workspace])
  const list = settings.data === 'forbidden' ? undefined : settings.data?.settings
  return (
    <SettingsTab title={t('settings.server.title')} help={t('settings.server.intro')}>
      <Alert error={settings.error} />
      {settings.data === undefined && !settings.error && <Loading lines={6} />}
      {settings.data === 'forbidden' && <Notice tone="neutral">{t('settings.server.forbidden')}</Notice>}
      {list &&
        SETTING_GROUPS.map((group) => {
          const rows = list.filter((s) => groupOf(s.group) === group)
          if (rows.length === 0) return null
          return (
            <Section key={group} title={t(`settings.server.groups.${group}`)}>
              <Panel>
                <ul className="server-settings">
                  {rows.map((s) => (
                    <SettingRow key={s.name} setting={s} />
                  ))}
                </ul>
              </Panel>
            </Section>
          )
        })}
    </SettingsTab>
  )
}

function SettingRow({ setting: s }: { setting: ServerSetting }) {
  const t = useT()
  return (
    <li className="server-setting">
      <div className="server-setting-name">
        <span className="server-setting-label">
          {isSettingName(s.name) ? t(`settings.server.names.${s.name}`) : s.name}
        </span>
        <code className="server-setting-key">{s.name}</code>
      </div>
      <div className="server-setting-value">
        <Value setting={s} />
      </div>
      <div className="server-setting-meta">
        <Badge tone={SOURCE_TONE[s.source] ?? 'neutral'} className="server-setting-source">
          {sourceText(t, s)}
        </Badge>
        <span className="settings-muted">
          {t(s.editable ? 'settings.server.editable' : 'settings.server.readOnly')}
        </span>
        {s.restart_required && <span className="settings-muted">{t('settings.server.restart')}</span>}
        {s.pending_restart && <Badge tone="warning">{t('settings.server.pending')}</Badge>}
        {s.saved_ignored && <Badge tone="warning">{t('settings.server.ignored')}</Badge>}
      </div>
    </li>
  )
}

function sourceText(t: ReturnType<typeof useT>, s: ServerSetting): string {
  if (s.source === 'screen') return t('settings.server.source.screen')
  if (s.source !== 'host') return t('settings.server.source.default')
  if (s.host_source === 'flag' && s.flag) return t('settings.server.source.hostFlag', { name: `-${s.flag}` })
  if (s.host_source === 'env' && s.env) return t('settings.server.source.hostEnv', { name: s.env })
  if (s.host_source === 'file') return t('settings.server.source.hostFile', { name: s.name })
  return t('settings.server.source.host')
}

function Value({ setting: s }: { setting: ServerSetting }) {
  const t = useT()
  const f = useFormat()
  if (s.secret) return <>{t(s.value === 'set' ? 'settings.server.value.set' : 'settings.server.value.notSet')}</>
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
  if (kind === 'switch' && (s.value === 'true' || s.value === 'false')) {
    return <>{t(s.value === 'true' ? 'settings.server.value.on' : 'settings.server.value.off')}</>
  }
  return <code className="server-setting-text">{s.value}</code>
}
