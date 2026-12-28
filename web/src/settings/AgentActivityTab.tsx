import { useEffect, useState } from 'react'
import {
  type AgentActivity,
  type AgentActivityApprovalCount,
  type AgentActivityCloudFileCount,
  type AgentActivityDay,
  type AgentActivityMember,
  type AgentActivitySettings,
  agentActivitySettingsPath,
  agentActivityViewPath,
  api,
} from '../api'
import { useClock } from '../clock'
import { type Key, useFormat, useT } from '../i18n'
import { useLoad } from '../load'
import { Button } from '../ui/Button'
import { Checkbox } from '../ui/Checkbox'
import { ConfirmDialog } from '../ui/ConfirmDialog'
import { EmptyState } from '../ui/EmptyState'
import { Field } from '../ui/Field'
import { Notice } from '../ui/Notice'
import { Select } from '../ui/Select'
import { type Column, Table } from '../ui/Table'
import './AgentActivity.css'
import { AboutTip, Alert, Loading, Section, SettingsTab, useAction } from './parts'

const RANGES = [7, 30, 90] as const
const DAY = 86_400_000

export type Range = (typeof RANGES)[number]

export const firstDay = (now: number, range: Range) => new Date(now - (range - 1) * DAY).toISOString().slice(0, 10)

export function RangeField({ range, onChange }: { range: Range; onChange: (range: Range) => void }) {
  const t = useT()
  return (
    <Field label={t('settings.agentActivity.range.label')} className="agent-activity-range">
      <Select value={String(range)} onChange={(e) => onChange(Number(e.target.value) as Range)}>
        {RANGES.map((days) => (
          <option key={days} value={String(days)}>
            {t('settings.agentActivity.range.days', { count: days })}
          </option>
        ))}
      </Select>
    </Field>
  )
}

type Count = { key: string; label: string; count: number }

const sum = (values: (number | null)[]): number | null => {
  const known = values.filter((v): v is number => v !== null)
  return known.length === 0 ? null : known.reduce((a, b) => a + b, 0)
}

const total = (days: AgentActivityDay[], pick: (d: AgentActivityDay) => number): number =>
  days.reduce((n, d) => n + pick(d), 0)

const tally = (days: AgentActivityDay[], pick: (d: AgentActivityDay) => { name: string; count: number }[]) => {
  const counts = new Map<string, number>()
  for (const d of days) for (const c of pick(d)) counts.set(c.name, (counts.get(c.name) ?? 0) + c.count)
  return counts
}

const toolsOf = (days: AgentActivityDay[]) => tally(days, (d) => d.tools.map((c) => ({ name: c.tool, count: c.calls })))

const denialsOf = (days: AgentActivityDay[]) =>
  tally(days, (d) => d.denials.map((c) => ({ name: c.rule, count: c.count })))

const APPROVAL_CLASSES = ['write', 'destructive', 'external', 'browser', 'computer'] as const

const approvalsOf = (days: AgentActivityDay[]) => {
  const byClass = new Map<string, AgentActivityApprovalCount>()
  for (const d of days)
    for (const a of d.approvals) {
      const sum = byClass.get(a.class) ?? {
        class: a.class,
        asked: 0,
        allowed: 0,
        denied: 0,
        expired: 0,
        unavailable: 0,
        busy: 0,
      }
      byClass.set(a.class, {
        ...sum,
        asked: sum.asked + a.asked,
        allowed: sum.allowed + a.allowed,
        denied: sum.denied + a.denied,
        expired: sum.expired + a.expired,
        unavailable: sum.unavailable + a.unavailable,
        busy: sum.busy + a.busy,
      })
    }
  return byClass
}

const CLOUD_FILE_SOURCES = ['google_drive', 'microsoft_files'] as const

const cloudFilesOf = (days: AgentActivityDay[]) => {
  const bySource = new Map<string, AgentActivityCloudFileCount>()
  for (const d of days)
    for (const c of d.cloud_files) {
      const sum = bySource.get(c.source) ?? { source: c.source, listed: 0, searched: 0, read: 0, sent: 0 }
      bySource.set(c.source, {
        ...sum,
        listed: sum.listed + c.listed,
        searched: sum.searched + c.searched,
        read: sum.read + c.read,
        sent: sum.sent + c.sent,
      })
    }
  return bySource
}

const countOf = (counts: Map<string, number>) => [...counts.values()].reduce((a, b) => a + b, 0)

const byCount = (compare: (a: string, b: string) => number) => (a: Count, b: Count) =>
  b.count - a.count || compare(a.label, b.label)

type Known = { workspace: number; on: boolean }

export function AgentActivityTab({ workspace }: { workspace: number }) {
  const t = useT()
  const clock = useClock()
  const [range, setRange] = useState<Range>(30)
  const [version, setVersion] = useState(0)
  const [known, setKnown] = useState<Known | null>(null)
  const switching = useAction()
  const report = useLoad(async () => {
    const from = firstDay(clock.now(), range)
    const read = await api<AgentActivity>(agentActivityViewPath(workspace), { method: 'POST', body: { from } })
    return { workspace, read }
  }, [workspace, range, version])
  const loaded = !report.error && report.data?.workspace === workspace ? report.data.read : undefined
  useEffect(() => {
    if (loaded) setKnown({ workspace, on: loaded.by_name })
  }, [loaded, workspace])
  const on = known?.workspace === workspace ? known.on : loaded?.by_name
  const shown = loaded && !(loaded.by_name && on === false) ? loaded : undefined
  const save = (byName: boolean, told: boolean) =>
    switching.run(async () => {
      const body = byName ? { by_name: true, members_told: told } : { by_name: false }
      const saved = await api<AgentActivitySettings>(agentActivitySettingsPath(workspace), { method: 'PUT', body })
      setKnown({ workspace, on: saved.by_name })
      setVersion((v) => v + 1)
    })
  return (
    <SettingsTab
      title={t('settings.tabs.agentActivity')}
      help={t('settings.agentActivity.help')}
      actions={
        <Button disabled={report.loading} onClick={report.reload}>
          {t('settings.agentActivity.refresh')}
        </Button>
      }
    >
      <Alert error={report.error} />
      <RangeField range={range} onChange={setRange} />
      {on !== undefined && (
        <ByNameSwitch on={on} busy={switching.busy} error={switching.error} code={switching.code} save={save} />
      )}
      {shown === undefined && !report.error && <Loading lines={4} />}
      {shown && <Report report={shown} />}
    </SettingsTab>
  )
}

type SwitchProps = {
  on: boolean
  busy: boolean
  error: string | null
  code: string | undefined
  save: (byName: boolean, told: boolean) => Promise<boolean>
}

function ByNameSwitch({ on, busy, error, code, save }: SwitchProps) {
  const t = useT()
  const [asking, setAsking] = useState(false)
  const [told, setTold] = useState(false)
  const close = () => {
    setAsking(false)
    setTold(false)
  }
  return (
    <Section
      title={t('settings.agentActivity.byName.title')}
      actions={
        <Button disabled={busy} onClick={() => (on ? save(false, false) : setAsking(true))}>
          {on ? t('settings.agentActivity.byName.turnOff') : t('settings.agentActivity.byName.turnOn')}
        </Button>
      }
    >
      <Alert error={error} code={code} />
      <p className="settings-muted">
        {on ? t('settings.agentActivity.byName.on') : t('settings.agentActivity.byName.off')}
      </p>
      <ConfirmDialog
        open={asking}
        title={t('settings.agentActivity.byName.confirmTitle')}
        description={t('settings.agentActivity.byName.confirmBody')}
        confirmLabel={t('settings.agentActivity.byName.confirm')}
        busy={busy}
        disabled={!told}
        onConfirm={() => save(true, told).then(close)}
        onCancel={close}
      >
        <Checkbox
          label={t('settings.agentActivity.byName.told')}
          checked={told}
          onChange={(e) => setTold(e.currentTarget.checked)}
        />
      </ConfirmDialog>
    </Section>
  )
}

export const hasActivity = (m: AgentActivityMember) => m.days.length > 0 || m.routines.active + m.routines.paused > 0

function Report({ report }: { report: AgentActivity }) {
  const t = useT()
  const everyone: AgentActivityMember = {
    id: 0,
    name: t('settings.agentActivity.totals.everyone'),
    routines: report.totals.routines,
    pending_approvals: report.totals.pending_approvals,
    days: report.totals.days,
  }
  const members = report.by_name ? report.members.filter(hasActivity) : []
  const rows = [everyone, ...members]
  const totalsTitle = t('settings.agentActivity.totals.title')
  const membersTitle = t('settings.agentActivity.members.title')
  return (
    <div className="agent-activity">
      <p className="settings-muted">{t('settings.agentActivity.privacy')}</p>
      <Section title={totalsTitle}>
        {hasActivity(everyone) ? (
          <MembersTable members={[everyone]} caption={totalsTitle} />
        ) : (
          <EmptyState title={t('settings.agentActivity.members.empty')} />
        )}
      </Section>
      {members.length > 0 && (
        <Section title={membersTitle}>
          <MembersTable members={members} caption={membersTitle} />
        </Section>
      )}
      <Figures members={rows} tools={report.totals.days} recorded={report.denials_recorded} />
    </div>
  )
}

export function Figures({
  members,
  tools,
  recorded,
  own = false,
}: {
  members: AgentActivityMember[]
  tools: AgentActivityDay[]
  recorded: boolean
  own?: boolean
}) {
  const t = useT()
  const help = (part: 'approvals' | 'cloudFiles' | 'tools') =>
    own ? t(`settings.agentActivity.mine.${part}`) : t(`settings.agentActivity.${part}.help`)
  return (
    <>
      <Section title={t('settings.agentActivity.refused.title')} help={t('settings.agentActivity.refused.help')}>
        {recorded ? (
          <Refused members={members} />
        ) : (
          <Notice tone="neutral">{t('settings.agentActivity.refused.notRecorded')}</Notice>
        )}
      </Section>
      <Section
        title={t('settings.agentActivity.approvals.title')}
        titleAction={
          <AboutTip name={t('settings.agentActivity.approvals.title')}>
            <p>{t('settings.agentActivity.approvals.unavailableHelp')}</p>
            <p>{t('settings.agentActivity.approvals.busyHelp')}</p>
          </AboutTip>
        }
        help={help('approvals')}
      >
        <Approvals members={members} />
      </Section>
      <Section title={t('settings.agentActivity.cloudFiles.title')} help={help('cloudFiles')}>
        <CloudFiles members={members} />
      </Section>
      <Section title={t('settings.agentActivity.tools.title')} help={help('tools')}>
        <ToolsTable days={tools} />
      </Section>
    </>
  )
}

export function MembersTable({ members, caption }: { members: AgentActivityMember[]; caption: string }) {
  const t = useT()
  const f = useFormat()
  const tokens = (value: number | null) => (value === null ? t('settings.agentActivity.unknown') : f.number(value))
  const columns: Column<AgentActivityMember>[] = [
    { key: 'name', header: t('settings.agentActivity.members.name'), rowHeader: true, cell: (m) => m.name },
    {
      key: 'turns',
      header: t('settings.agentActivity.members.turns'),
      numeric: true,
      cell: (m) => f.number(total(m.days, (d) => d.turns)),
    },
    {
      key: 'input',
      header: t('settings.agentActivity.members.input'),
      numeric: true,
      cell: (m) => tokens(sum(m.days.map((d) => d.input_tokens))),
    },
    {
      key: 'output',
      header: t('settings.agentActivity.members.output'),
      numeric: true,
      cell: (m) => tokens(sum(m.days.map((d) => d.output_tokens))),
    },
    {
      key: 'tools',
      header: t('settings.agentActivity.members.tools'),
      numeric: true,
      cell: (m) => f.number(countOf(toolsOf(m.days))),
    },
    {
      key: 'refused',
      header: t('settings.agentActivity.members.refused'),
      numeric: true,
      cell: (m) => f.number(countOf(denialsOf(m.days))),
    },
    {
      key: 'waiting',
      header: t('settings.agentActivity.members.waiting'),
      numeric: true,
      cell: (m) => f.number(m.pending_approvals),
    },
    {
      key: 'routines',
      header: t('settings.agentActivity.members.routines'),
      cell: (m) =>
        t('settings.agentActivity.members.routinesState', {
          active: f.number(m.routines.active),
          paused: f.number(m.routines.paused),
        }),
    },
  ]
  return <Table caption={caption} columns={columns} rows={members} rowKey={(m) => m.id} />
}

function Refused({ members }: { members: AgentActivityMember[] }) {
  const t = useT()
  const f = useFormat()
  const rows: (Count & { member: string })[] = members.flatMap((m) =>
    [...denialsOf(m.days)].map(([rule, count]) => ({
      key: `${m.id}:${rule}`,
      member: m.name,
      label: t(`settings.agentActivity.rules.${rule}` as Key),
      count,
    })),
  )
  if (rows.length === 0) return <EmptyState title={t('settings.agentActivity.refused.none')} />
  rows.sort(byCount(f.compare))
  const columns: Column<Count & { member: string }>[] = [
    { key: 'member', header: t('settings.agentActivity.members.name'), rowHeader: true, cell: (r) => r.member },
    { key: 'rule', header: t('settings.agentActivity.refused.rule'), cell: (r) => r.label },
    { key: 'count', header: t('settings.agentActivity.refused.count'), numeric: true, cell: (r) => f.number(r.count) },
  ]
  return (
    <Table caption={t('settings.agentActivity.refused.title')} columns={columns} rows={rows} rowKey={(r) => r.key} />
  )
}

type ApprovalRow = AgentActivityApprovalCount & { key: string; member: string }

function Approvals({ members }: { members: AgentActivityMember[] }) {
  const t = useT()
  const f = useFormat()
  const rows: ApprovalRow[] = members.flatMap((m) =>
    APPROVAL_CLASSES.flatMap((c) => {
      const a = approvalsOf(m.days).get(c)
      return a ? [{ ...a, key: `${m.id}:${c}`, member: m.name }] : []
    }),
  )
  if (rows.length === 0) return <EmptyState title={t('settings.agentActivity.approvals.none')} />
  const number = (pick: (r: ApprovalRow) => number) => (r: ApprovalRow) => f.number(pick(r))
  const columns: Column<ApprovalRow>[] = [
    { key: 'member', header: t('settings.agentActivity.members.name'), rowHeader: true, cell: (r) => r.member },
    {
      key: 'class',
      header: t('settings.agentActivity.approvals.class'),
      cell: (r) => t(`settings.agentActivity.approvals.classes.${r.class}` as Key),
    },
    { key: 'asked', header: t('settings.agentActivity.approvals.asked'), numeric: true, cell: number((r) => r.asked) },
    {
      key: 'allowed',
      header: t('settings.agentActivity.approvals.allowed'),
      numeric: true,
      cell: number((r) => r.allowed),
    },
    {
      key: 'denied',
      header: t('settings.agentActivity.approvals.denied'),
      numeric: true,
      cell: number((r) => r.denied),
    },
    {
      key: 'expired',
      header: t('settings.agentActivity.approvals.expired'),
      numeric: true,
      cell: number((r) => r.expired),
    },
    {
      key: 'unavailable',
      header: t('settings.agentActivity.approvals.unavailable'),
      numeric: true,
      cell: number((r) => r.unavailable),
    },
    {
      key: 'busy',
      header: t('settings.agentActivity.approvals.busy'),
      numeric: true,
      cell: number((r) => r.busy),
    },
  ]
  return (
    <>
      <Table
        caption={t('settings.agentActivity.approvals.title')}
        columns={columns}
        rows={rows}
        rowKey={(r) => r.key}
      />
    </>
  )
}

type CloudFileRow = AgentActivityCloudFileCount & { key: string; member: string }

function CloudFiles({ members }: { members: AgentActivityMember[] }) {
  const t = useT()
  const f = useFormat()
  const rows: CloudFileRow[] = members.flatMap((m) =>
    CLOUD_FILE_SOURCES.flatMap((source) => {
      const c = cloudFilesOf(m.days).get(source)
      return c ? [{ ...c, key: `${m.id}:${source}`, member: m.name }] : []
    }),
  )
  if (rows.length === 0) return <EmptyState title={t('settings.agentActivity.cloudFiles.none')} />
  const number = (pick: (r: CloudFileRow) => number) => (r: CloudFileRow) => f.number(pick(r))
  const columns: Column<CloudFileRow>[] = [
    { key: 'member', header: t('settings.agentActivity.members.name'), rowHeader: true, cell: (r) => r.member },
    {
      key: 'source',
      header: t('settings.agentActivity.cloudFiles.source'),
      cell: (r) => t(`settings.agentActivity.cloudFiles.sources.${r.source}` as Key),
    },
    {
      key: 'listed',
      header: t('settings.agentActivity.cloudFiles.listed'),
      numeric: true,
      cell: number((r) => r.listed),
    },
    {
      key: 'searched',
      header: t('settings.agentActivity.cloudFiles.searched'),
      numeric: true,
      cell: number((r) => r.searched),
    },
    { key: 'read', header: t('settings.agentActivity.cloudFiles.read'), numeric: true, cell: number((r) => r.read) },
    { key: 'sent', header: t('settings.agentActivity.cloudFiles.sent'), numeric: true, cell: number((r) => r.sent) },
  ]
  return (
    <Table caption={t('settings.agentActivity.cloudFiles.title')} columns={columns} rows={rows} rowKey={(r) => r.key} />
  )
}

function ToolsTable({ days }: { days: AgentActivityDay[] }) {
  const t = useT()
  const f = useFormat()
  const rows: Count[] = [...toolsOf(days)].map(([tool, count]) => ({ key: tool, label: tool, count }))
  if (rows.length === 0) return <EmptyState title={t('settings.agentActivity.tools.none')} />
  rows.sort(byCount(f.compare))
  const columns: Column<Count>[] = [
    { key: 'tool', header: t('settings.agentActivity.tools.tool'), rowHeader: true, cell: (r) => r.label },
    { key: 'calls', header: t('settings.agentActivity.tools.calls'), numeric: true, cell: (r) => f.number(r.count) },
  ]
  return <Table caption={t('settings.agentActivity.tools.title')} columns={columns} rows={rows} rowKey={(r) => r.key} />
}
