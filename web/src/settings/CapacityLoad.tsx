import type { ReactNode } from 'react'
import type { LoadBackup, LoadQueue, LoadQueues, LoadReport } from '../api'
import { type Format, type T, useFormat, useT } from '../i18n'
import { Badge } from '../ui/Badge'
import { Notice } from '../ui/Notice'
import { Panel } from '../ui/Panel'
import { groupRoutes, percentile, requestsPerSecond, slowestBound } from './capacityLoadFigures'
import { Facts, Section } from './parts'

const GROUPS_SHOWN = 8
const JOB_KINDS_SHOWN = 10

type Item = { key: string; label: string; value: ReactNode }

function Reading({ value, stale }: { value: ReactNode | null | undefined; stale: boolean }) {
  const t = useT()
  if (value === null || value === undefined) {
    return <span className="capacity-unavailable">{t('settings.capacity.unavailable')}</span>
  }
  return (
    <span className="capacity-amount">
      {value}
      {stale && <Badge tone="warning">{t('settings.capacity.load.old')}</Badge>}
    </span>
  )
}

function Readings({ items, stale }: { items: Item[]; stale: boolean }) {
  return (
    <Facts
      items={items.map((x) => ({
        key: x.key,
        term: x.label,
        value: <Reading value={x.value} stale={stale} />,
      }))}
    />
  )
}

function Inline({ items, stale }: { items: Item[]; stale: boolean }) {
  return (
    <dl className="capacity-inline">
      {items.map((x) => (
        <div key={x.key}>
          <dt>{x.label}</dt>
          <dd>
            <Reading value={x.value} stale={stale} />
          </dd>
        </div>
      ))}
    </dl>
  )
}

function seconds(f: Format, value: number | null | undefined): string | null {
  return value === null || value === undefined ? null : f.duration(value * 1000)
}

function millis(f: Format, value: number): string {
  return f.number(value, { style: 'unit', unit: 'millisecond', unitDisplay: 'narrow', maximumFractionDigits: 0 })
}

function count(f: Format, value: number | null | undefined): string | null {
  return value === null || value === undefined ? null : f.number(value)
}

export function LoadNotice({ report, stale }: { report: LoadReport; stale: boolean }) {
  const t = useT()
  const f = useFormat()
  if (!stale) return null
  return (
    <Notice tone="warning" title={t('settings.capacity.load.stale.title')}>
      {t('settings.capacity.load.stale.text', { time: f.dateTime(report.now) })}
    </Notice>
  )
}

export function LoadPanel({ report, stale }: { report: LoadReport; stale: boolean }) {
  const t = useT()
  const f = useFormat()
  const rate = requestsPerSecond(report)
  const groups = groupRoutes(report.routes)
  const shown = groups.slice(0, GROUPS_SHOWN)
  const perSecond = (n: number) => f.number(n, { maximumFractionDigits: n < 10 ? 2 : 1 })
  return (
    <Section title={t('settings.capacity.load.title')} help={t('settings.capacity.load.help')}>
      <Panel plain className="settings-panel-body">
        <Readings
          stale={stale}
          items={[
            { key: 'requests', label: t('settings.capacity.load.requests'), value: count(f, report.requests) },
            {
              key: 'rate',
              label: t('settings.capacity.load.rate'),
              value: rate === null ? null : t('settings.capacity.load.perSecond', { rate: perSecond(rate) }),
            },
            { key: 'inFlight', label: t('settings.capacity.load.inFlight'), value: count(f, report.in_flight) },
            {
              key: 'serverErrors',
              label: t('settings.capacity.load.serverErrors'),
              value: count(f, report.classes.server_error),
            },
            { key: 'busy', label: t('settings.capacity.load.busy'), value: count(f, report.sqlite.busy_returns) },
          ]}
        />
        <p className="settings-muted">{t('settings.capacity.load.busyHelp')}</p>
        <p className="settings-muted">{t('settings.capacity.load.since', { time: f.dateTime(report.since) })}</p>
        <h3 className="capacity-subtitle">{t('settings.capacity.load.groups.title')}</h3>
        {shown.length === 0 ? (
          <p className="settings-muted">{t('settings.capacity.load.groups.none')}</p>
        ) : (
          <ul className="capacity-groups">
            {shown.map((g) => {
              const p95 = percentile(g.buckets, 0.95)
              const slowest = slowestBound(g.buckets)
              const latency =
                p95 === null
                  ? null
                  : p95.upToMillis === null
                    ? t('settings.capacity.load.over', { time: slowest === null ? '' : millis(f, slowest) })
                    : t('settings.capacity.load.within', { time: millis(f, p95.upToMillis) })
              return (
                <li key={g.name}>
                  <code>{g.name}</code>
                  <Inline
                    stale={stale}
                    items={[
                      { key: 'requests', label: t('settings.capacity.load.requests'), value: count(f, g.requests) },
                      { key: 'latency', label: t('settings.capacity.load.latency'), value: latency },
                      {
                        key: 'average',
                        label: t('settings.capacity.load.average'),
                        value: g.requests > 0 ? millis(f, g.totalMillis / g.requests) : null,
                      },
                      {
                        key: 'errors',
                        label: t('settings.capacity.load.serverErrors'),
                        value: count(f, g.serverErrors),
                      },
                    ]}
                  />
                </li>
              )
            })}
          </ul>
        )}
        {groups.length > shown.length && (
          <p className="settings-muted">
            {t('settings.capacity.load.groups.more', { count: f.number(groups.length - shown.length) })}
          </p>
        )}
        <p className="settings-muted">{t('settings.capacity.load.groups.help')}</p>
      </Panel>
    </Section>
  )
}

function queueItems(t: T, f: Format, q: LoadQueue): Item[] {
  const n = (value: number) =>
    q.truncated ? t('settings.capacity.queues.atLeast', { count: f.number(value) }) : f.number(value)
  return [
    { key: 'pending', label: t('settings.capacity.queues.pending'), value: n(q.pending) },
    { key: 'running', label: t('settings.capacity.queues.running'), value: n(q.running) },
    { key: 'overdue', label: t('settings.capacity.queues.overdue'), value: n(q.overdue) },
    { key: 'oldest', label: t('settings.capacity.queues.oldest'), value: seconds(f, q.oldest_due_seconds) },
  ]
}

export function QueuesPanel({ queues, stale }: { queues: LoadQueues | null; stale: boolean }) {
  const t = useT()
  const f = useFormat()
  const named: [string, string, LoadQueue][] = queues
    ? [
        ['effects', t('settings.capacity.queues.effects'), queues.app_effects],
        ['events', t('settings.capacity.queues.events'), queues.integration_events],
        ['messages', t('settings.capacity.queues.messages'), queues.integration_messages],
      ]
    : []
  const busyKinds = (queues?.jobs ?? [])
    .filter((j) => j.pending > 0 || j.running > 0 || j.overdue > 0)
    .sort((a, b) => b.overdue - a.overdue || b.pending - a.pending || a.kind.localeCompare(b.kind))
  const anyTruncated = queues ? queues.jobs_truncated || named.some(([, , q]) => q.truncated) : false
  return (
    <Section title={t('settings.capacity.queues.title')} help={t('settings.capacity.queues.help')}>
      <Panel plain className="settings-panel-body">
        {queues === null ? (
          <Notice tone="neutral">{t('settings.capacity.queues.unavailable')}</Notice>
        ) : (
          <>
            <ul className="capacity-groups">
              {named.map(([key, label, q]) => (
                <li key={key}>
                  <span className="capacity-name">{label}</span>
                  <Inline stale={stale} items={queueItems(t, f, q)} />
                </li>
              ))}
            </ul>
            <h3 className="capacity-subtitle">{t('settings.capacity.queues.jobs.title')}</h3>
            {busyKinds.length === 0 ? (
              <p className="settings-muted">{t('settings.capacity.queues.jobs.none')}</p>
            ) : (
              <ul className="capacity-groups">
                {busyKinds.slice(0, JOB_KINDS_SHOWN).map((j) => (
                  <li key={j.kind}>
                    <code>{j.kind}</code>
                    <Inline stale={stale} items={queueItems(t, f, { ...j, truncated: queues.jobs_truncated })} />
                  </li>
                ))}
              </ul>
            )}
            {busyKinds.length > JOB_KINDS_SHOWN && (
              <p className="settings-muted">
                {t('settings.capacity.queues.jobs.more', { count: f.number(busyKinds.length - JOB_KINDS_SHOWN) })}
              </p>
            )}
            {anyTruncated && <p className="settings-muted">{t('settings.capacity.queues.truncated')}</p>}
          </>
        )}
      </Panel>
    </Section>
  )
}

export function ChatsPanel({ gauges, stale }: { gauges: LoadReport['gauges']; stale: boolean }) {
  const t = useT()
  const f = useFormat()
  const { turns, cli_turns: cli, streams, browsers } = gauges
  const of = (value: number, max: number) =>
    t('settings.capacity.chats.of', { value: f.number(value), max: f.number(max) })
  return (
    <Section title={t('settings.capacity.chats.title')} help={t('settings.capacity.chats.help')}>
      <Panel plain className="settings-panel-body">
        <Readings
          stale={stale}
          items={[
            { key: 'running', label: t('settings.capacity.chats.running'), value: count(f, turns?.running) },
            { key: 'queued', label: t('settings.capacity.chats.queued'), value: count(f, turns?.queued) },
            {
              key: 'cliRunning',
              label: t('settings.capacity.chats.cliRunning'),
              value: cli ? of(cli.running, cli.max_turns) : null,
            },
            { key: 'cliWaiting', label: t('settings.capacity.chats.cliWaiting'), value: count(f, cli?.waiting) },
            {
              key: 'busiest',
              label: t('settings.capacity.chats.busiest'),
              value: cli ? of(cli.busiest_person, cli.max_turns_per_person) : null,
            },
            {
              key: 'browsers',
              label: t('settings.capacity.chats.browsers'),
              value: browsers ? of(browsers.running, browsers.max) : null,
            },
            { key: 'streams', label: t('settings.capacity.chats.streams'), value: count(f, streams?.open) },
            { key: 'topics', label: t('settings.capacity.chats.topics'), value: count(f, streams?.topics) },
            { key: 'refused', label: t('settings.capacity.chats.refused'), value: count(f, streams?.refused) },
            {
              key: 'perPerson',
              label: t('settings.capacity.chats.perPerson'),
              value: count(f, streams?.max_per_person),
            },
          ]}
        />
        <p className="settings-muted">{t('settings.capacity.chats.streamsHelp')}</p>
        <p className="settings-muted">{t('settings.capacity.chats.cliHelp')}</p>
      </Panel>
    </Section>
  )
}

function Health({ health }: { health: string }) {
  const t = useT()
  switch (health) {
    case 'ok':
      return <Badge tone="success">{t('settings.capacity.recovery.health.ok')}</Badge>
    case 'pending':
      return <Badge tone="info">{t('settings.capacity.recovery.health.pending')}</Badge>
    case 'failing':
      return <Badge tone="danger">{t('settings.capacity.recovery.health.failing')}</Badge>
    case 'late':
      return <Badge tone="warning">{t('settings.capacity.recovery.health.late')}</Badge>
    case 'none':
      return <Badge>{t('settings.capacity.recovery.health.none')}</Badge>
    default:
      return <span className="capacity-unavailable">{t('settings.capacity.unavailable')}</span>
  }
}

export function RecoveryPanel({ backup, now, stale }: { backup: LoadBackup | null; now: string; stale: boolean }) {
  const t = useT()
  const f = useFormat()
  const at = Date.parse(now)
  const lastSuccess =
    backup?.last_success_age_seconds == null || Number.isNaN(at)
      ? null
      : t('settings.capacity.recovery.lastSuccessValue', {
          time: f.dateTime(at - backup.last_success_age_seconds * 1000),
          age: f.duration(backup.last_success_age_seconds * 1000),
        })
  const due = backup?.due_in_seconds ?? null
  const next =
    due === null || Number.isNaN(at)
      ? null
      : due >= 0
        ? t('settings.capacity.recovery.nextValue', {
            time: f.dateTime(at + due * 1000),
            wait: f.duration(due * 1000),
          })
        : t('settings.capacity.recovery.lateBy', { late: f.duration(-due * 1000) })
  return (
    <Section title={t('settings.capacity.recovery.title')} help={t('settings.capacity.recovery.help')}>
      <Panel plain className="settings-panel-body">
        {backup === null ? (
          <Notice tone="neutral">{t('settings.capacity.recovery.unavailable')}</Notice>
        ) : (
          <>
            {backup.health === 'none' && <Notice tone="neutral">{t('settings.capacity.recovery.none')}</Notice>}
            <Readings
              stale={stale}
              items={[
                {
                  key: 'health',
                  label: t('settings.capacity.recovery.status'),
                  value: <Health health={backup.health} />,
                },
                { key: 'last', label: t('settings.capacity.recovery.lastSuccess'), value: lastSuccess },
                {
                  key: 'duration',
                  label: t('settings.capacity.recovery.duration'),
                  value: seconds(f, backup.last_duration_seconds),
                },
                {
                  key: 'size',
                  label: t('settings.capacity.recovery.size'),
                  value: backup.last_bytes === null ? null : f.bytes(backup.last_bytes),
                },
                {
                  key: 'added',
                  label: t('settings.capacity.recovery.added'),
                  value: backup.last_added_bytes === null ? null : f.bytes(backup.last_added_bytes),
                },
                {
                  key: 'loss',
                  label: t('settings.capacity.recovery.loss'),
                  value: seconds(f, backup.worst_case_loss_seconds),
                },
                { key: 'next', label: t('settings.capacity.recovery.next'), value: next },
              ]}
            />
            <p className="settings-muted">{t('settings.capacity.recovery.lossHelp')}</p>
          </>
        )}
      </Panel>
    </Section>
  )
}
