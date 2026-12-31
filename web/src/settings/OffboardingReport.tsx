import {
  api,
  CLI_PRODUCTS,
  isCliName,
  type OffboardingAppSchedule,
  offboardingPath,
  type OffboardingReport as Report,
} from '../api'
import { type Format, type T, useFormat, useT } from '../i18n'
import { useLoad } from '../load'
import { Alert, Loading } from './parts'
import './OffboardingReport.css'

export type OffboardingAction = 'remove' | 'disable'

const ITEMS = [
  'routines',
  'appSchedules',
  'accessTokens',
  'connections',
  'sharedByThem',
  'sharedWithThem',
  'computers',
  'reminders',
  'memoryNotes',
  'skills',
  'agentProfiles',
  'cliAccounts',
  'providerAccounts',
] as const

type Item = (typeof ITEMS)[number]

type Line = { item: Item; count: number; names: string[]; params: Record<string, number> }

export function OffboardingReport({
  workspace,
  member,
  action,
}: {
  workspace: number
  member: number
  action: OffboardingAction
}) {
  const t = useT()
  const f = useFormat()
  const report = useLoad(() => api<Report>(offboardingPath(workspace, member), { method: 'POST' }), [workspace, member])
  if (report.error) return <Alert error={report.error} />
  if (!report.data) return <Loading lines={2} />
  const shown = lines(report.data, action, t).filter((l) => l.count > 0)
  return (
    <section className="offboarding" aria-label={t(`settings.offboarding.heading.${action}`)}>
      <h3 className="offboarding-title">{t(`settings.offboarding.heading.${action}`)}</h3>
      {shown.length === 0 ? (
        <p className="settings-muted">{t('settings.offboarding.nothing')}</p>
      ) : (
        <ul className="offboarding-list">
          {shown.map((line) => (
            <li key={line.item} className="offboarding-item">
              <span className="offboarding-item-title">
                {t(`settings.offboarding.items.${line.item}`, { count: line.count })}
              </span>
              <span className="offboarding-item-effect">
                {t(`settings.offboarding.${action}.${line.item}`, { count: line.count, ...formatted(line.params, f) })}
              </span>
              {line.names.length > 0 && <span className="offboarding-item-names">{f.list(line.names)}</span>}
            </li>
          ))}
        </ul>
      )}
      <p className="settings-muted">{t('settings.offboarding.metadataOnly')}</p>
    </section>
  )
}

function formatted(params: Record<string, number>, f: Format): Record<string, string> {
  return Object.fromEntries(Object.entries(params).map(([k, v]) => [k, f.number(v)]))
}

function lines(r: Report, action: OffboardingAction, t: T): Line[] {
  const of = (item: Item, count: number, names: string[] = [], params: Record<string, number> = {}): Line => ({
    item,
    count,
    names,
    params,
  })
  return [
    of(
      'routines',
      r.routines.length,
      r.routines.map((x) => (x.paused ? t('settings.offboarding.paused', { name: x.title }) : x.title)),
    ),
    of(
      'appSchedules',
      r.app_schedules.length,
      r.app_schedules.map((s) => scheduleName(s, t)),
    ),
    of('accessTokens', r.access_tokens.count, [], { assistants: r.access_tokens.assistants }),
    of(
      'connections',
      r.connections.length,
      r.connections.map((c) => c.name),
    ),
    of('sharedByThem', r.conversations.shared_by_them, [], { readers: r.conversations.readers }),
    of('sharedWithThem', r.conversations.shared_with_them),
    of('computers', action === 'remove' ? r.computers.granted : r.computers.paired),
    of('reminders', r.reminders),
    of('memoryNotes', r.memory_notes),
    of('skills', r.skills),
    of('agentProfiles', r.agent_profiles),
    of(
      'cliAccounts',
      r.cli_accounts.reduce((n, a) => n + a.count, 0),
      r.cli_accounts.map((a) =>
        t('settings.offboarding.cliCount', { cli: isCliName(a.cli) ? CLI_PRODUCTS[a.cli] : a.cli, count: a.count }),
      ),
    ),
    of('providerAccounts', r.provider_accounts),
  ]
}

function scheduleName(s: OffboardingAppSchedule, t: T): string {
  const space = s.space_name ?? t('settings.offboarding.personalSpace')
  const name =
    s.app_name && s.schedule
      ? t('settings.offboarding.scheduleIn', { app: s.app_name, schedule: s.schedule, space })
      : t('settings.offboarding.unreadableSchedule', { space })
  return s.paused ? t('settings.offboarding.paused', { name }) : name
}
