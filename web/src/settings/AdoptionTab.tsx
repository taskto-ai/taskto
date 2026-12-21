import { useState } from 'react'
import {
  type AdoptionExportFormat,
  type AdoptionFigure,
  type AdoptionFigures,
  type AdoptionOverviewGroup,
  type AdoptionReport,
  adoptionExportPath,
  adoptionReportPath,
  api,
  apiBytesResponse,
  errorText,
} from '../api'
import { useClock } from '../clock'
import { type Key, useFormat, useT } from '../i18n'
import { useLoad } from '../load'
import { useMounted } from '../mounted'
import { Link, routePath } from '../router'
import { Button } from '../ui/Button'
import { EmptyState } from '../ui/EmptyState'
import { Field } from '../ui/Field'
import { Notice } from '../ui/Notice'
import { Select } from '../ui/Select'
import { type Column, Table } from '../ui/Table'
import './Adoption.css'
import { AdoptionSettingsPanel } from './AdoptionSettingsPanel'
import { Alert, Loading, Section, SettingsTab } from './parts'

const RANGES = [30, 90] as const
const DEFAULT_RANGE = 30
const DAY = 86_400_000

type Row = { key: string; label: Key; definition: Key; figure: AdoptionFigure }

function useFigureText(minGroup: number) {
  const t = useT()
  const f = useFormat()
  return (figure: AdoptionFigure | undefined): string => {
    if (figure === undefined || figure.status === 'suppressed')
      return t('settings.adoption.fewer', { n: f.number(minGroup) })
    if (figure.status === 'unreported' || figure.value === null) return t('settings.adoption.unreported')
    return f.number(figure.value)
  }
}

function savedName(disposition: string | null, format: AdoptionExportFormat): string {
  return /filename="?([\w.-]+)"?/.exec(disposition ?? '')?.[1] ?? `adoption-report.${format}`
}

export function AdoptionTab({ workspace }: { workspace: number }) {
  const t = useT()
  const clock = useClock()
  const mounted = useMounted()
  const [range, setRange] = useState<(typeof RANGES)[number]>(30)
  const [exporting, setExporting] = useState(false)
  const [exportError, setExportError] = useState<string | null>(null)
  const rangeBody = () =>
    range === DEFAULT_RANGE ? undefined : { from: new Date(clock.now() - (range - 1) * DAY).toISOString().slice(0, 10) }
  const report = useLoad(
    () => api<AdoptionReport>(adoptionReportPath(workspace), { method: 'POST', body: rangeBody() }),
    [workspace, range],
  )
  const data = report.error ? undefined : report.data
  const download = async (format: AdoptionExportFormat) => {
    setExporting(true)
    setExportError(null)
    try {
      const res = await apiBytesResponse(adoptionExportPath(workspace), {
        method: 'POST',
        body: { ...rangeBody(), format },
      })
      const blob = await res.blob()
      if (!mounted.current) return
      const url = URL.createObjectURL(blob)
      const link = document.createElement('a')
      link.href = url
      link.download = savedName(res.headers.get('Content-Disposition'), format)
      document.body.append(link)
      try {
        link.click()
      } finally {
        link.remove()
        window.setTimeout(() => URL.revokeObjectURL(url), 0)
      }
    } catch (e) {
      if (mounted.current) setExportError(errorText(e))
    } finally {
      if (mounted.current) setExporting(false)
    }
  }
  return (
    <SettingsTab
      title={t('settings.tabs.adoption')}
      help={t('settings.adoption.help')}
      actions={
        <>
          <Button disabled={report.loading} onClick={report.reload}>
            {t('settings.adoption.refresh')}
          </Button>
          <Button disabled={exporting} onClick={() => void download('csv')}>
            {t('settings.adoption.export.csv')}
          </Button>
          <Button disabled={exporting} onClick={() => void download('json')}>
            {t('settings.adoption.export.json')}
          </Button>
        </>
      }
    >
      <Alert error={report.error} />
      <Alert error={exportError} />
      <Field label={t('settings.adoption.range.label')} className="adoption-range">
        <Select value={String(range)} onChange={(e) => setRange(Number(e.target.value) as (typeof RANGES)[number])}>
          {RANGES.map((days) => (
            <option key={days} value={String(days)}>
              {t('settings.adoption.range.days', { count: days })}
            </option>
          ))}
        </Select>
      </Field>
      <p className="settings-muted">{t('settings.adoption.export.help')}</p>
      <div aria-busy={report.loading === true}>
        {data === undefined && !report.error && <Loading lines={4} />}
        {data && <Report report={data} workspace={workspace} />}
      </div>
      <AdoptionSettingsPanel key={workspace} workspace={workspace} onSaved={report.reload} />
    </SettingsTab>
  )
}

function Report({ report, workspace }: { report: AdoptionReport; workspace: number }) {
  const t = useT()
  const f = useFormat()
  const n = f.number(report.min_group)
  return (
    <div className="adoption">
      <p className="settings-muted">
        {t('settings.adoption.window', { from: f.calendarDate(report.from), to: f.calendarDate(report.to) })}
      </p>
      <p className="settings-muted">{t('settings.adoption.never')}</p>
      {report.suppressed || report.workspace === null ? (
        <Notice tone="neutral" title={t('settings.adoption.suppressed.title')}>
          {t('settings.adoption.suppressed.body', { n })}
        </Notice>
      ) : (
        <>
          <Figures report={report} />
          <Estimate usage={report.workspace.usage} />
          <Groups groups={report.groups} minGroup={report.min_group} workspace={workspace} />
        </>
      )}
    </div>
  )
}

function rowsOf(report: AdoptionReport): Row[] {
  const w = report.workspace
  if (w === null) return []
  const row = (key: string, figure: AdoptionFigure, name: string): Row => ({
    key,
    figure,
    label: `settings.adoption.figures.${name}.label` as Key,
    definition: `settings.adoption.figures.${name}.definition` as Key,
  })
  return [
    row('members', w.usage.members, 'members'),
    row('agent_users', w.usage.agent_users, 'agentUsers'),
    row('turns', w.usage.turns, 'turns'),
    row('input_tokens', w.usage.input_tokens, 'inputTokens'),
    row('output_tokens', w.usage.output_tokens, 'outputTokens'),
    row('apps', w.created.apps.total, 'apps'),
    row('apps_agent', w.created.apps.by_agent, 'appsByAgent'),
    row('apps_person', w.created.apps.by_person, 'appsByPerson'),
    row('cards', w.created.cards.total, 'cards'),
    row('cards_agent', w.created.cards.by_agent, 'cardsByAgent'),
    row('cards_person', w.created.cards.by_person, 'cardsByPerson'),
    row('conversations', w.conversations.total, 'conversations'),
    row('conversations_manual', w.conversations.manual, 'manual'),
    row('conversations_app', w.conversations.app, 'app'),
    row('conversations_routine', w.conversations.routine, 'routine'),
  ]
}

function Figures({ report }: { report: AdoptionReport }) {
  const t = useT()
  const text = useFigureText(report.min_group)
  const n = useFormat().number(report.min_group)
  return (
    <Section title={t('settings.adoption.workspace.title')} help={t('settings.adoption.workspace.help', { n })}>
      <dl className="adoption-figures">
        {rowsOf(report).map((r) => (
          <div key={r.key} className="adoption-figure" data-status={r.figure.status}>
            <dt>{t(r.label)}</dt>
            <dd className="adoption-value">{text(r.figure)}</dd>
            <dd className="adoption-definition">{t(r.definition)}</dd>
          </div>
        ))}
      </dl>
    </Section>
  )
}

function Estimate({ usage }: { usage: AdoptionFigures }) {
  const t = useT()
  const f = useFormat()
  if (usage.turns.status !== 'shown') return null
  const estimate = usage.estimate
  return (
    <Section title={t('settings.adoption.estimate.title')}>
      {estimate ? (
        <div className="adoption-estimate">
          <p className="adoption-estimate-value">
            {t(estimate.at_least ? 'settings.adoption.estimate.atLeast' : 'settings.adoption.estimate.value', {
              count: estimate.minutes,
            })}
            <span className="adoption-estimate-label">{t('settings.adoption.estimate.label')}</span>
          </p>
          <p className="settings-muted">
            {t('settings.adoption.estimate.basis', {
              turns: f.number(estimate.turns),
              minutes: f.number(estimate.minutes_per_turn),
            })}
          </p>
        </div>
      ) : (
        <p className="settings-muted">{t('settings.adoption.estimate.unset')}</p>
      )}
    </Section>
  )
}

function Groups({
  groups,
  minGroup,
  workspace,
}: {
  groups: AdoptionOverviewGroup[]
  minGroup: number
  workspace: number
}) {
  const t = useT()
  const text = useFigureText(minGroup)
  const f = useFormat()
  const n = f.number(minGroup)
  const shownEstimate = (g: AdoptionOverviewGroup) =>
    g.status === 'shown' && g.usage?.turns.status === 'shown' ? g.usage.estimate : undefined
  const withEstimate = groups.some((g) => shownEstimate(g) !== undefined)
  const cell = (pick: (g: AdoptionOverviewGroup) => AdoptionFigure | undefined) => (g: AdoptionOverviewGroup) =>
    text(g.status === 'shown' ? pick(g) : undefined)
  const columns: Column<AdoptionOverviewGroup>[] = [
    {
      key: 'group',
      header: t('settings.adoption.groups.group'),
      rowHeader: true,
      cell: (g) => {
        if (g.status !== 'shown') return t('settings.adoption.groups.hidden', { n })
        return g.name ?? t('settings.adoption.groups.unnamed')
      },
    },
    {
      key: 'members',
      header: t('settings.adoption.groups.members'),
      numeric: true,
      cell: cell((g) => g.usage?.members),
    },
    {
      key: 'agent_users',
      header: t('settings.adoption.groups.agentUsers'),
      numeric: true,
      cell: cell((g) => g.usage?.agent_users),
    },
    {
      key: 'turns',
      header: t('settings.adoption.groups.turns'),
      numeric: true,
      cell: cell((g) => g.usage?.turns),
    },
    {
      key: 'apps',
      header: t('settings.adoption.groups.apps'),
      numeric: true,
      cell: cell((g) => g.created?.apps.total),
    },
    {
      key: 'cards',
      header: t('settings.adoption.groups.cards'),
      numeric: true,
      cell: cell((g) => g.created?.cards.total),
    },
  ]
  if (withEstimate)
    columns.push({
      key: 'estimate',
      header: t('settings.adoption.estimate.columnLabel'),
      numeric: true,
      cell: (g) => {
        const e = shownEstimate(g)
        if (e === undefined) return text(undefined)
        return t(e.at_least ? 'settings.adoption.estimate.atLeast' : 'settings.adoption.estimate.value', {
          count: e.minutes,
        })
      },
    })
  return (
    <Section title={t('settings.adoption.groups.title')} help={t('settings.adoption.groups.help')}>
      {groups.length === 0 ? (
        <EmptyState title={t('settings.adoption.groups.none')}>
          {t('settings.adoption.groups.noneHelp')}{' '}
          <Link href={routePath({ workspace, section: 'admin', item: 'members' })}>
            {t('settings.adoption.groups.goToMembers')}
          </Link>
        </EmptyState>
      ) : (
        <Table
          caption={t('settings.adoption.groups.title')}
          columns={columns}
          rows={groups}
          rowKey={(g) => g.position}
        />
      )}
    </Section>
  )
}
