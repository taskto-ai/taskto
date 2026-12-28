import {
  api,
  type CapacityFigure,
  type CapacityReport,
  type CapacityRestoreDrill,
  capacityLoadPath,
  capacityPath,
  type LoadReport,
} from '../api'
import { useClock } from '../clock'
import { type T, useFormat, useT } from '../i18n'
import { installGuide, useRunningVersion } from '../installGuide'
import { useLoad } from '../load'
import { sameLogin } from '../session'
import { Badge } from '../ui/Badge'
import { Button } from '../ui/Button'
import { Meter } from '../ui/Meter'
import { Notice } from '../ui/Notice'
import { Panel } from '../ui/Panel'
import './Capacity.css'
import { ChatsPanel, LoadNotice, LoadPanel, QueuesPanel, RecoveryPanel } from './CapacityLoad'
import { hostStaleAt, settleHost } from './capacityFreshness'
import { isLoadStale, loadStaleAt, useWakeAt } from './capacityLoadFigures'
import { AboutTip, Alert, Facts, Loading, Section, SettingsTab } from './parts'

export function CapacityTab({ workspace }: { workspace: number }) {
  const t = useT()
  const report = useLoad(async () => {
    const mine = sameLogin()
    const answer = await api<CapacityReport>(capacityPath(workspace))
    return mine() ? answer : null
  }, [workspace])
  const clock = useClock()
  const load = useLoad(async () => {
    const mine = sameLogin()
    const answer = await api<LoadReport>(capacityLoadPath(workspace))
    return mine() ? { report: answer, receivedAt: clock.now() } : null
  }, [workspace, clock])
  const loaded = report.error ? undefined : (report.data ?? undefined)
  const loadedLoad = load.error ? undefined : (load.data ?? undefined)
  useWakeAt(clock, loaded ? hostStaleAt(loaded.host) : null)
  useWakeAt(clock, loadedLoad ? loadStaleAt(loadedLoad.receivedAt) : null)
  const r = loaded ? settleHost(loaded, clock.now()) : undefined
  return (
    <SettingsTab
      title={t('settings.tabs.capacity')}
      help={t('settings.capacity.intro')}
      actions={
        <Button
          disabled={report.loading || load.loading}
          onClick={() => {
            report.reload()
            load.reload()
          }}
        >
          {t('settings.capacity.refresh')}
        </Button>
      }
    >
      <Alert error={report.error} />
      {report.data === undefined && !report.error && <Loading lines={4} />}
      {r && (
        <div className="capacity-overview">
          <DataDisk report={r} />
          <LibraryStorage report={r} />
          <HostFigures report={r} />
        </div>
      )}
      <Alert error={load.error} />
      {load.data === undefined && !load.error && <Loading lines={4} />}
      {loadedLoad && (
        <LoadFigures
          load={loadedLoad.report}
          drill={r?.host.restore_drill}
          receivedAt={loadedLoad.receivedAt}
          stale={isLoadStale(loadedLoad.receivedAt, clock.now())}
        />
      )}
    </SettingsTab>
  )
}

function LoadFigures({
  load,
  drill,
  receivedAt,
  stale,
}: {
  load: LoadReport
  drill: CapacityRestoreDrill | undefined
  receivedAt: number
  stale: boolean
}) {
  return (
    <>
      <LoadNotice receivedAt={receivedAt} stale={stale} />
      <div className="capacity-overview">
        <LoadPanel report={load} stale={stale} />
        <QueuesPanel queues={load.gauges.queues} stale={stale} />
        <ChatsPanel gauges={load.gauges} stale={stale} />
        <RecoveryPanel backup={load.gauges.backup} drill={drill} now={load.now} stale={stale} />
      </div>
    </>
  )
}

function measuredAt(...figures: CapacityFigure[]): string | null {
  return figures.find((x) => x.state === 'measured' && x.measured_at)?.measured_at ?? null
}

function Measured({ at }: { at: string | null }) {
  const t = useT()
  const f = useFormat()
  if (!at) return null
  return <p className="settings-muted">{t('settings.capacity.measuredAt', { time: f.dateTime(at) })}</p>
}

function Amount({ figure, extra }: { figure: CapacityFigure; extra?: string }) {
  const t = useT()
  const f = useFormat()
  if (figure.state === 'not_measured') return <Badge>{t('settings.capacity.notMeasured')}</Badge>
  if (figure.state !== 'measured' || figure.bytes === null) {
    return <span className="capacity-unavailable">{t('settings.capacity.unavailable')}</span>
  }
  return (
    <span className="capacity-amount">
      {f.bytes(figure.bytes)}
      {extra && <span className="capacity-extra">{extra}</span>}
    </span>
  )
}

function share(f: ReturnType<typeof useFormat>, part: CapacityFigure, total: CapacityFigure): string | undefined {
  if (part.bytes === null || total.bytes === null || total.bytes <= 0) return undefined
  return f.number(part.bytes / total.bytes, { style: 'percent', maximumFractionDigits: 1 })
}

function DataDisk({ report }: { report: CapacityReport }) {
  const t = useT()
  const f = useFormat()
  const { total, used, free, available, low_space: low } = report.filesystem
  const known = total.state === 'measured' && total.bytes !== null
  const percent = (n: number) => f.number(n / 100, { style: 'percent' })
  return (
    <Section
      title={t('settings.capacity.disk.title')}
      titleAction={
        <AboutTip name={t('settings.capacity.disk.title')}>
          <p>{t('settings.capacity.disk.freeHelp')}</p>
        </AboutTip>
      }
      help={t('settings.capacity.disk.help')}
    >
      {low && available.bytes !== null && total.bytes !== null && (
        <Notice tone="warning" title={t('settings.capacity.warning.title')}>
          {t('settings.capacity.warning.text', {
            available: f.bytes(available.bytes),
            share: share(f, available, total) ?? '',
            total: f.bytes(total.bytes),
            threshold: percent(report.warning_percent),
          })}
        </Notice>
      )}
      {!known && <Notice tone="neutral">{t('settings.capacity.disk.unavailable')}</Notice>}
      {known && available.state !== 'measured' && (
        <Notice tone="neutral">{t('settings.capacity.disk.availableUnavailable')}</Notice>
      )}
      {known && used.bytes !== null && total.bytes !== null && (
        <Panel plain className="settings-panel-body">
          <span className="settings-meter">
            <span>
              {t('settings.capacity.disk.usedOf', { used: f.bytes(used.bytes), total: f.bytes(total.bytes) })}
            </span>
            <Meter
              value={used.bytes}
              max={total.bytes}
              label={t('settings.capacity.disk.used')}
              tone={low ? 'warning' : 'normal'}
            />
          </span>
          <Facts
            items={[
              { key: 'total', term: t('settings.capacity.disk.total'), value: <Amount figure={total} /> },
              {
                key: 'used',
                term: t('settings.capacity.disk.used'),
                value: <Amount figure={used} extra={share(f, used, total)} />,
              },
              {
                key: 'free',
                term: t('settings.capacity.disk.free'),
                value: <Amount figure={free} extra={share(f, free, total)} />,
              },
              {
                key: 'available',
                term: t('settings.capacity.disk.available'),
                value: <Amount figure={available} extra={share(f, available, total)} />,
              },
            ]}
          />
          <Measured at={measuredAt(total, used, free, available)} />
        </Panel>
      )}
    </Section>
  )
}

const LIBRARY_ROWS = [
  ['versioned', 'settings.capacity.library.versioned'],
  ['unversioned', 'settings.capacity.library.unversioned'],
  ['photos', 'settings.capacity.library.photos'],
  ['total', 'settings.capacity.library.total'],
] as const

function LibraryStorage({ report }: { report: CapacityReport }) {
  const t = useT()
  const lib = report.library
  return (
    <Section
      title={t('settings.capacity.library.title')}
      titleAction={
        <AboutTip name={t('settings.capacity.library.title')}>
          <p>{t('settings.capacity.library.note')}</p>
        </AboutTip>
      }
      help={t('settings.capacity.library.help')}
    >
      <Panel plain className="settings-panel-body">
        <Facts
          items={LIBRARY_ROWS.map(([key, label]) => ({ key, term: t(label), value: <Amount figure={lib[key]} /> }))}
        />
        <Measured at={measuredAt(lib.versioned, lib.unversioned, lib.photos, lib.total)} />
      </Panel>
    </Section>
  )
}

function Old({ figure }: { figure: CapacityFigure }) {
  const t = useT()
  const f = useFormat()
  return figure.measured_at ? (
    <Badge tone="warning">{t('settings.capacity.host.oldAsOf', { time: f.dateTime(figure.measured_at) })}</Badge>
  ) : null
}

function HostAmount({ figure, count }: { figure: CapacityFigure; count?: boolean }) {
  const t = useT()
  const f = useFormat()
  if (figure.state !== 'stale') return <Amount figure={figure} />
  if (figure.bytes === null) return <Amount figure={{ ...figure, state: 'unavailable' }} />
  return (
    <span className="capacity-amount">
      {count && figure.count !== null
        ? t('settings.capacity.host.archiveCount', { count: figure.count, size: f.bytes(figure.bytes) })
        : f.bytes(figure.bytes)}
      <Old figure={figure} />
    </span>
  )
}

function ArchiveAmount({ figure }: { figure: CapacityFigure }) {
  const t = useT()
  const f = useFormat()
  if (figure.state !== 'measured' || figure.bytes === null || figure.count === null) {
    return <HostAmount figure={figure} count />
  }
  return (
    <span className="capacity-amount">
      {t('settings.capacity.host.archiveCount', { count: figure.count, size: f.bytes(figure.bytes) })}
    </span>
  )
}

function ReportStatus({ report }: { report: CapacityReport }) {
  const t = useT()
  const version = useRunningVersion()
  const f = useFormat()
  const { state, collected_at: at } = report.host.report
  const when = at ? f.dateTime(at) : ''
  if (state === 'current')
    return <p className="settings-muted">{t('settings.capacity.host.collectedAt', { time: when })}</p>
  if (state === 'stale') {
    return (
      <Notice tone="warning" title={t('settings.capacity.host.stale.title')}>
        {t('settings.capacity.host.stale.text', { time: when })}
      </Notice>
    )
  }
  if (state === 'invalid') return <Notice tone="warning">{t('settings.capacity.host.invalid')}</Notice>
  if (state === 'unavailable') return <Notice tone="neutral">{t('settings.capacity.host.unreadable')}</Notice>
  return (
    <Notice tone="neutral">
      {t.rich('settings.capacity.host.missing', { link: installGuide(version, 'capacity-report') })}
    </Notice>
  )
}

function ArchiveDisk({ report }: { report: CapacityReport }) {
  const t = useT()
  const f = useFormat()
  const { total, available, low_space: low } = report.host.archive_filesystem
  const percent = f.number(report.warning_percent / 100, { style: 'percent' })
  return (
    <>
      {low && available.bytes !== null && total.bytes !== null && (
        <Notice tone="warning" title={t('settings.capacity.host.archiveWarning.title')}>
          {t('settings.capacity.host.archiveWarning.text', {
            available: f.bytes(available.bytes),
            share: share(f, available, total) ?? '',
            total: f.bytes(total.bytes),
            threshold: percent,
          })}
        </Notice>
      )}
      <Facts
        items={[
          {
            key: 'archive-total',
            term: t('settings.capacity.host.archiveDiskTotal'),
            value: <HostAmount figure={total} />,
          },
          {
            key: 'archive-available',
            term: t('settings.capacity.host.archiveDiskAvailable'),
            value: <HostAmount figure={available} />,
          },
        ]}
      />
    </>
  )
}

function hostRows(t: T, report: CapacityReport) {
  const h = report.host
  const rows = [
    {
      key: 'archives',
      term: t('settings.capacity.host.updateArchives'),
      value: <ArchiveAmount figure={h.update_archives} />,
    },
  ]
  const unfinished = h.unfinished_archives
  if (unfinished.state !== 'measured' || (unfinished.count ?? 0) > 0) {
    rows.push({
      key: 'unfinished',
      term: t('settings.capacity.host.unfinishedArchives'),
      value: <ArchiveAmount figure={unfinished} />,
    })
  }
  rows.push(
    { key: 'images', term: t('settings.capacity.host.images'), value: <HostAmount figure={h.images} /> },
    { key: 'backup', term: t('settings.capacity.host.backupHost'), value: <Amount figure={h.backup_host} /> },
  )
  return rows
}

function HostFigures({ report }: { report: CapacityReport }) {
  const t = useT()
  const diskKnown = report.host.archive_filesystem.total.state !== 'not_measured'
  return (
    <>
      <Section title={t('settings.capacity.host.title')} help={t('settings.capacity.host.help')}>
        <ReportStatus report={report} />
        <Panel plain className="settings-panel-body">
          <Facts items={hostRows(t, report)} />
          <p className="settings-muted">{t('settings.capacity.host.archivesHelp')}</p>
          <p className="settings-muted">{t('settings.capacity.host.imagesHelp')}</p>
          <p className="settings-muted">{t('settings.capacity.host.backupHelp')}</p>
        </Panel>
      </Section>
      {diskKnown && (
        <Section
          title={t('settings.capacity.host.archiveDiskTitle')}
          help={t('settings.capacity.host.archiveDiskHelp')}
        >
          <Panel plain className="settings-panel-body">
            <ArchiveDisk report={report} />
          </Panel>
        </Section>
      )}
    </>
  )
}
