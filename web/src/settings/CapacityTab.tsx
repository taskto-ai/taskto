import { api, type CapacityFigure, type CapacityReport, capacityPath } from '../api'
import { type T, useFormat, useT } from '../i18n'
import { useLoad } from '../load'
import { sameLogin } from '../session'
import { Badge } from '../ui/Badge'
import { Button } from '../ui/Button'
import { Notice } from '../ui/Notice'
import { Panel } from '../ui/Panel'
import './Capacity.css'
import { Alert, Facts, Loading, Section, SettingsTab } from './parts'

export function CapacityTab({ workspace }: { workspace: number }) {
  const t = useT()
  const report = useLoad(async () => {
    const mine = sameLogin()
    const answer = await api<CapacityReport>(capacityPath(workspace))
    return mine() ? answer : null
  }, [workspace])
  const r = report.error ? undefined : (report.data ?? undefined)
  return (
    <SettingsTab
      title={t('settings.tabs.capacity')}
      help={t('settings.capacity.intro')}
      actions={
        <Button disabled={report.loading} onClick={report.reload}>
          {t('settings.capacity.refresh')}
        </Button>
      }
    >
      <Alert error={report.error} />
      {report.data === undefined && !report.error && <Loading lines={4} />}
      {r && (
        <>
          <DataDisk report={r} />
          <LibraryStorage report={r} />
          <HostFigures report={r} />
        </>
      )}
    </SettingsTab>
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
    <Section title={t('settings.capacity.disk.title')} help={t('settings.capacity.disk.help')}>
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
        <Panel padded className="settings-panel-body">
          <span className="settings-meter">
            <span>
              {t('settings.capacity.disk.usedOf', { used: f.bytes(used.bytes), total: f.bytes(total.bytes) })}
            </span>
            <progress value={used.bytes} max={total.bytes} aria-label={t('settings.capacity.disk.used')} />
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
          <p className="settings-muted">{t('settings.capacity.disk.freeHelp')}</p>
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
    <Section title={t('settings.capacity.library.title')} help={t('settings.capacity.library.help')}>
      <Panel padded className="settings-panel-body">
        <Facts
          items={LIBRARY_ROWS.map(([key, label]) => ({ key, term: t(label), value: <Amount figure={lib[key]} /> }))}
        />
        <p className="settings-muted">{t('settings.capacity.library.note')}</p>
        <Measured at={measuredAt(lib.versioned, lib.unversioned, lib.photos, lib.total)} />
      </Panel>
    </Section>
  )
}

function hostRows(t: T, report: CapacityReport) {
  const h = report.host
  return [
    { key: 'archives', term: t('settings.capacity.host.updateArchives'), value: <Amount figure={h.update_archives} /> },
    { key: 'images', term: t('settings.capacity.host.images'), value: <Amount figure={h.images} /> },
    { key: 'backup', term: t('settings.capacity.host.backupHost'), value: <Amount figure={h.backup_host} /> },
  ]
}

function HostFigures({ report }: { report: CapacityReport }) {
  const t = useT()
  return (
    <Section title={t('settings.capacity.host.title')} help={t('settings.capacity.host.help')}>
      <Panel padded className="settings-panel-body">
        <Facts items={hostRows(t, report)} />
        <p className="settings-muted">{t('settings.capacity.host.backupHelp')}</p>
      </Panel>
    </Section>
  )
}
